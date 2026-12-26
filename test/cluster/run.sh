#!/bin/bash
# Do the cluster checks. README.md gives the procedure, the two modes, the
# variables, and the rules of the cluster mode
# (docs/specs/07-kata-microvm.md, section 6.2).
# - kind mode (KUBE_CONTEXT is empty): build warren, put it into the cluster
#   of setup.sh, install it with the Helm chart, and do the checks.
# - cluster mode (KUBE_CONTEXT has the name of a context): install the image
#   of WARREN_IMAGE with the Helm chart into three new namespaces of a
#   cluster that exists, do the checks, and remove the namespaces.
# Use: run.sh [check ...]
#   kind mode:    isolation storage lifecycle lifetime templates chart
#                 runtimeclass faults kata (default: all except kata)
#   cluster mode: isolation storage lifecycle templates kata (default:
#                 isolation storage lifecycle, and then kata and templates
#                 when RUNTIME_CLASS has a value)
# In the kind mode, set WARREN_IMAGE to use a warren image that Docker
# already has.
# Necessary programs: kind mode: docker, kind, Helm 4, python3. Cluster
# mode: kubectl, Helm 4, python3, openssl. The checks isolation, lifecycle,
# lifetime, templates, chart, runtimeclass, and faults also need the
# Python package "websockets".
set -uo pipefail
cd "$(dirname "$0")"

PYTHON="${PYTHON:-python3}"
TERMINAL=ghcr.io/open-webui/open-terminal:0.18.1
CHART=../../deploy/helm/warren
NODE=warren-dev-control-plane
export KUBE_CONTEXT="${KUBE_CONTEXT:-}" RUNTIME_CLASS="${RUNTIME_CLASS:-}" STORAGE_CLASS="${STORAGE_CLASS:-}"
export EGRESS_BLOCKED_CIDRS="${EGRESS_BLOCKED_CIDRS:-}" ACCEPTED_NETWORK_POLICIES="${ACCEPTED_NETWORK_POLICIES:-}"
export PUBLIC_OK_ADDRESS="${PUBLIC_OK_ADDRESS:-}" PUBLIC_BLOCKED_ADDRESS="${PUBLIC_BLOCKED_ADDRESS:-}"
export TIME_FACTOR="${TIME_FACTOR:-1}" WARREN_IMAGE="${WARREN_IMAGE:-}"
if [ -n "$KUBE_CONTEXT" ]; then MODE=cluster; else MODE=kind; fi
export CHECK_MODE="$MODE"

checks=("$@")
if [ ${#checks[@]} -eq 0 ]; then
  if [ "$MODE" = kind ]; then
    checks=(isolation storage lifecycle lifetime templates chart runtimeclass faults)
  else
    checks=(isolation storage lifecycle)
    [ -n "$RUNTIME_CLASS" ] && checks+=(kata templates)
  fi
fi
for check in "${checks[@]}"; do
  case "$MODE:$check" in
    kind:isolation|kind:storage|kind:lifecycle|kind:lifetime|kind:templates|kind:chart|kind:runtimeclass|kind:faults|kind:kata) ;;
    cluster:isolation|cluster:storage|cluster:lifecycle|cluster:templates|cluster:kata) ;;
    cluster:chart|cluster:runtimeclass)
      echo "the check $check makes objects that are not in a namespace of the run. It is only for the kind mode."; exit 2 ;;
    cluster:faults)
      echo "the check faults changes the Role of warren and the firewall of the node. It is only for the kind mode."; exit 2 ;;
    cluster:lifetime)
      echo "the check lifetime examines no function that depends on the runtime. It is only for the kind mode."; exit 2 ;;
    *) echo "unknown check: $check"; exit 2 ;;
  esac
  if [ "$check" = kata ] && [ -z "$RUNTIME_CLASS" ]; then
    echo "the check kata needs RUNTIME_CLASS: the name of the RuntimeClass object for the sandboxes"; exit 2
  fi
done

# The chart needs Helm 4.0 or later.
helm_version="$(helm version --template '{{.Version}}' 2>/dev/null)"
helm_major="${helm_version#v}"
helm_major="${helm_major%%.*}"
if ! [[ "$helm_major" =~ ^[0-9]+$ ]] || [ "$helm_major" -lt 4 ]; then
  echo "run.sh needs Helm 4.0 or later. Found: ${helm_version:-no Helm}"
  exit 1
fi
"$PYTHON" common.py inputs || exit 2
rollout_timeout="$("$PYTHON" -c 'import sys; print(int(240 * float(sys.argv[1])))' "$TIME_FACTOR")" || exit 2

# Remove the results of an earlier run. If this run stops before a check, the
# command "common.py record" must not find an old result of that check.
for check in "${checks[@]}"; do
  rm -f "$check.out" "$check-warren.out" "$check-events.out"
done
commit="$(git rev-parse HEAD 2>/dev/null)" || commit=""

tmp="$(mktemp -d)"
result=0
# made: the run can have made a namespace. The cleanup then deletes each
# namespace with the label of the run, and examines the volumes. owned: the
# run made the namespace of warren. Only then does the cleanup save the log
# and remove the Helm release: a namespace that exists is not of this run.
made=0
owned=0
RUN_ID=""

# Rules M12 and M13 of the cluster mode: save the log of warren, remove the
# release and the namespaces of the run, and examine the volumes. The trap
# does this also after an error and after an interrupt signal.
cleanup() {
  local code=$?
  trap - EXIT INT TERM
  if [ "$MODE" = cluster ] && [ "$made" -eq 1 ]; then
    echo "Removing the namespaces of the run $RUN_ID."
    if [ "$owned" -eq 1 ]; then
      "${K[@]}" -n "$SYS_NS" logs deploy/warren --all-containers --timestamps > "warren-$RUN_ID.out" 2>&1 </dev/null || true
      "${H[@]}" uninstall warren --namespace "$SYS_NS" >/dev/null 2>&1 </dev/null || true
    fi
    # Only a namespace of this run has the label with this ID (rules M2
    # and M3).
    "${K[@]}" delete namespace -l "warren.coderpunch.io/check-run=$RUN_ID" --wait=true --timeout=900s >/dev/null </dev/null || result=1
    # The helper exits with 0 when no volume of the run remains, 1 when
    # volumes remain, and 2 when it cannot list the volumes.
    left="" rc=1
    for _ in $(seq 60); do
      left="$("$PYTHON" common.py volumes "$SBX_NS")"
      rc=$?
      [ "$rc" -eq 0 ] && break
      sleep 10
    done
    if [ "$rc" -ne 0 ]; then
      echo "FAIL PersistentVolumes of the run remain, or warren cannot list them (rule M13): $left"
      result=1
    fi
  fi
  rm -rf "$tmp"
  [ "$result" -ne 0 ] && code=$result
  exit "$code"
}
trap cleanup EXIT
trap 'result=130; exit 130' INT TERM

if [ "$MODE" = kind ]; then
  K=(docker exec -i "$NODE" kubectl)
  H=(helm)
  export KUBECTL="docker exec -i $NODE kubectl"
  SYS_NS=warren-system SBX_NS=warren-sandboxes TGT_NS=wtarget
  # Helm runs on the host. Its kubeconfig file uses the address of the node,
  # which the checks also use, in place of the name of the node.
  address="$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$NODE")"
  [ -n "$address" ] || { echo "no address for the node $NODE"; exit 1; }
  kind get kubeconfig --name warren-dev --internal | sed "s|https://$NODE:|https://$address:|" > "$tmp/kubeconfig" || exit 1
  export KUBECONFIG="$tmp/kubeconfig"
  export WARREN_URL="http://$address:30080" WARREN_ADMIN_URL="http://$address:30090"
  WARREN_KEY="$(sed -n 's/^  key: //p' key.yaml)"
  export WARREN_KEY
else
  K=(kubectl --context "$KUBE_CONTEXT")
  H=(helm --kube-context "$KUBE_CONTEXT")
  KUBECTL="kubectl --context $(printf '%q' "$KUBE_CONTEXT")"
  export KUBECTL
  # Rule M1: the ID of the run.
  RUN_ID="$(openssl rand -hex 4)" || exit 1
  SYS_NS="warren-check-$RUN_ID-system" SBX_NS="warren-check-$RUN_ID-sandboxes" TGT_NS="warren-check-$RUN_ID-target"
  # Rule M11.
  "$PYTHON" common.py storage-class || exit 1
  # Rules M2 and M3: the three namespaces, each with the label of the run.
  # The command fails if a name exists. The flag comes before the first
  # create request: kubectl can report an error after the API server made
  # the namespace, and a signal can come before the next line.
  made=1
  for ns in "$SYS_NS" "$SBX_NS" "$TGT_NS"; do
    labels=("warren.coderpunch.io/check-run=$RUN_ID")
    if [ "$ns" = "$SBX_NS" ]; then
      labels+=(pod-security.kubernetes.io/enforce=restricted pod-security.kubernetes.io/enforce-version=latest)
    fi
    "${K[@]}" create namespace "$ns" --dry-run=client -o json </dev/null \
      | "${K[@]}" label --local -f - "${labels[@]}" -o json \
      | "${K[@]}" create -f - >/dev/null || { echo "cannot make the namespace $ns"; exit 1; }
    [ "$ns" = "$SYS_NS" ] && owned=1
  done
  # Rule M6: the key of the run. It is only in a file of the temporary
  # directory, in the Secret, and in the environment of the check programs.
  (umask 077; openssl rand -hex 32 > "$tmp/key") || exit 1
  "${K[@]}" -n "$SYS_NS" create secret generic warren-check-key --from-file=key="$tmp/key" >/dev/null </dev/null || exit 1
  WARREN_KEY="$(cat "$tmp/key")"
  export WARREN_KEY
  read -r port admin_port < <("$PYTHON" common.py ports) || exit 1
  export WARREN_URL="http://127.0.0.1:$port" WARREN_ADMIN_URL="http://127.0.0.1:$admin_port"
  echo "The ID of the run is $RUN_ID."
fi
export WARREN_NAMESPACE="$SYS_NS" SANDBOX_NAMESPACE="$SBX_NS" TARGET_NAMESPACE="$TGT_NS"

# The policy file of the run: policies.yaml with the lines of RUNTIME_CLASS
# and STORAGE_CLASS after the line "defaults:".
export POLICY_FILE="$tmp/policies.yaml"
"$PYTHON" common.py policy-file policies.yaml "$POLICY_FILE" || exit 1

# Copy one image from Docker into the node. The command "kind load" cannot
# copy an image that has more than one platform.
load() {
  local tar; tar="$(mktemp)"
  docker save --platform linux/amd64 "$1" -o "$tar" 2>/dev/null || docker save "$1" -o "$tar"
  docker cp "$tar" "$NODE:/image.tar"
  docker exec "$NODE" ctr -n k8s.io images import --platform linux/amd64 /image.tar >/dev/null 2>&1 || exit 1
  docker exec "$NODE" rm /image.tar
  rm -f "$tar"
}

# Remove all sandboxes and the ConfigMaps of the user templates, install
# warren with the chart and the base values, and start warren again. The
# first argument is the check. The other arguments are more values for Helm.
deploy() {
  local check="$1"; shift
  # Rule M5: in the cluster mode, a delete with --all only in a namespace
  # with the label of the run.
  if [ "$MODE" = cluster ]; then
    "$PYTHON" common.py guard "$SBX_NS" || exit 1
  fi
  "${K[@]}" -n "$SBX_NS" delete pods,pvc --all --wait=true --timeout=120s >/dev/null 2>&1 </dev/null
  # The quota of row C11 of kata.py, if that program stopped before it
  # removed the quota.
  "${K[@]}" -n "$SBX_NS" delete resourcequota warren-check-quota --ignore-not-found --wait=true >/dev/null 2>&1 </dev/null
  "${K[@]}" -n "$SBX_NS" delete configmap -l warren.coderpunch.io/kind=template --wait=true --timeout=60s >/dev/null 2>&1 </dev/null
  if [ "$MODE" = kind ]; then
    # The changes of faults.py, if that program stopped before it corrected the
    # cluster. With that network policy, warren does not become ready. Helm
    # corrects the Role.
    "${K[@]}" -n "$SBX_NS" delete networkpolicy warren-check-allow --ignore-not-found >/dev/null 2>&1 </dev/null
    "${K[@]}" delete namespace warren-check-outside --ignore-not-found --wait=false >/dev/null 2>&1 </dev/null
    docker exec "$NODE" nft delete table inet warren_check >/dev/null 2>&1 </dev/null
    "${K[@]}" get namespace "$SYS_NS" >/dev/null 2>&1 </dev/null || "${K[@]}" create namespace "$SYS_NS" >/dev/null </dev/null || exit 1
  fi
  # The policy file is in a ConfigMap that Helm does not own. The checks
  # storage, isolation, lifetime, templates, kata, and runtimeclass change it.
  "$PYTHON" -c 'import json, sys; print(json.dumps({"apiVersion": "v1", "kind": "ConfigMap",
    "metadata": {"name": "warren-test-policies", "namespace": sys.argv[2]},
    "data": {"policies.yaml": open(sys.argv[1]).read()}}))' "$POLICY_FILE" "$SYS_NS" | "${K[@]}" apply -f - >/dev/null || exit 1
  # The values of the run that are lists or the image (section 6.2.1).
  "$PYTHON" common.py values "$check" "$tmp/values-run.json" || exit 1
  local values=(-f values.yaml)
  if [ "$MODE" = kind ]; then
    "${K[@]}" apply -f - >/dev/null < key.yaml || exit 1
  else
    # Rules M3 and M6 to M9, with the names of the run.
    values+=(-f values-cluster.yaml --set-string "sandboxNamespace.name=$SBX_NS"
      --set-string "openWebUI.namespaceSelector.matchLabels.kubernetes\.io/metadata\.name=$SYS_NS")
  fi
  values+=(-f "$tmp/values-run.json")
  if ! "${H[@]}" upgrade --install warren "$CHART" --namespace "$SYS_NS" "${values[@]}" "$@" >/dev/null; then
    if [ "$MODE" = kind ]; then
      echo "helm upgrade --install failed. A cluster from an earlier run.sh without the chart has objects that Helm does not own. Refer to README.md, section 3."
    else
      echo "helm upgrade --install failed."
    fi
    exit 1
  fi
  # Rule M7: no node port in the cluster mode.
  if [ "$MODE" = kind ]; then
    "${K[@]}" apply -f - >/dev/null < nodeport.yaml || exit 1
  fi
  "${K[@]}" -n "$SYS_NS" rollout restart deploy/warren >/dev/null </dev/null
  "${K[@]}" -n "$SYS_NS" rollout status deploy/warren --timeout="${rollout_timeout}s" >/dev/null </dev/null || exit 1
  sleep 5
}

# The image build and the image copy are only for the kind mode. In the
# cluster mode, the nodes pull WARREN_IMAGE and the Open Terminal images.
if [ "$MODE" = kind ]; then
  if [ -n "$WARREN_IMAGE" ]; then
    docker tag "$WARREN_IMAGE" warren:dev || exit 1
  else
    docker build -q -t warren:dev ../.. >/dev/null || exit 1
  fi
  load warren:dev
  for tag in openshift slim alpine; do
    docker image inspect "$TERMINAL-$tag" >/dev/null 2>&1 || docker pull -q "$TERMINAL-$tag" >/dev/null || exit 1
    load "$TERMINAL-$tag"
  done
fi

for check in "${checks[@]}"; do
  case "$check" in
    # The lifecycle check tests the sandbox limit of a user with a limit of 2.
    lifecycle) deploy "$check" --set limits.maxSandboxesPerUser=2 ;;
    # The lifetime check adds a policy with a maximum lifetime of 2 minutes.
    # The base values set no maximum lifetime.
    lifetime) deploy "$check" ;;
    storage) deploy "$check" ;;
    # The templates check adds the key templates to the policy file. The
    # chart cannot read that ConfigMap, thus the value templates.rbac gives
    # the permission for the ConfigMaps of the user templates.
    templates) deploy "$check" --set templates.rbac=true ;;
    # The values file of the run has the address of PUBLIC_BLOCKED in
    # network.egressBlockedCIDRs: the constant KIND_PUBLIC_BLOCKED of
    # common.py in the kind mode, PUBLIC_BLOCKED_ADDRESS in the cluster mode.
    isolation) deploy "$check" --set limits.maxSandboxesPerUser=10 ;;
    chart) deploy "$check" -f values-chart.yaml ;;
    # The base values and no more values (section 6.4).
    runtimeclass) deploy "$check" ;;
    # It is the last check: it stops the packets from warren to the API server.
    # In part 1, alice sends no request while a new process of warren waits for
    # its next test. With the idle time of the base values, that process can
    # stop her sandbox.
    faults) deploy "$check" --set limits.idleTimeout=10m ;;
    kata) deploy "$check" ;;
  esac
  # The first line tells "common.py record" which run made the file. The sign
  # - is an empty value.
  echo "RUN time=$(date -u +%Y-%m-%dT%H:%M:%SZ) mode=$MODE id=${RUN_ID:--} commit=${commit:--} runtime_class=${RUNTIME_CLASS:--}" > "$check.out"
  "$PYTHON" "$check.py" >> "$check.out" 2>&1 </dev/null
  code=$?
  # The next check installs warren again. Thus save the cause of a failure
  # now: the log of warren, and the events of the pods. In the cluster mode,
  # the cleanup saves the log, and the events can have the names of nodes.
  if [ "$code" -ne 0 ] && [ "$MODE" = kind ]; then
    "${K[@]}" -n "$SYS_NS" logs -l app.kubernetes.io/name=warren --tail=-1 --prefix --timestamps > "$check-warren.out" 2>&1 </dev/null || true
    "${K[@]}" get events --all-namespaces --sort-by=.lastTimestamp > "$check-events.out" 2>&1 </dev/null || true
  fi
  echo "$check: exit $code, $(grep -c '^PASS' "$check.out") passed, $(grep -c '^SKIP' "$check.out") skipped"
  grep -E '^(FAIL|FAILED|Traceback)' "$check.out" | cut -c1-400
  [ $code -ne 0 ] && result=1
done
exit $result
