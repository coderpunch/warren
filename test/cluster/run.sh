#!/bin/bash
# Build warren, put it into the cluster of setup.sh, install it with the Helm
# chart, and do the cluster checks.
# Use: run.sh [isolation] [storage] [lifecycle] [lifetime] [templates] [chart]   (default: all six)
# Set WARREN_IMAGE to use a warren image that Docker already has.
# Necessary programs: docker, kind, Helm 4, python3. The checks lifecycle,
# lifetime, templates, and chart also need the Python package "websockets".
set -uo pipefail
cd "$(dirname "$0")"

NODE=warren-dev-control-plane
K="docker exec -i $NODE kubectl"
PYTHON="${PYTHON:-python3}"
TERMINAL=ghcr.io/open-webui/open-terminal:0.18.1
CHART=../../deploy/helm/warren
checks=("$@")
[ ${#checks[@]} -eq 0 ] && checks=(isolation storage lifecycle lifetime templates chart)

# The chart needs Helm 4.0 or later.
helm_version="$(helm version --template '{{.Version}}' 2>/dev/null)"
helm_major="${helm_version#v}"
helm_major="${helm_major%%.*}"
if ! [[ "$helm_major" =~ ^[0-9]+$ ]] || [ "$helm_major" -lt 4 ]; then
  echo "run.sh needs Helm 4.0 or later. Found: ${helm_version:-no Helm}"
  exit 1
fi

# Helm runs on the host. Its kubeconfig file uses the address of the node,
# which the checks also use, in place of the name of the node.
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
address="$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$NODE")"
[ -n "$address" ] || { echo "no address for the node $NODE"; exit 1; }
kind get kubeconfig --name warren-dev --internal | sed "s|https://$NODE:|https://$address:|" > "$tmp/kubeconfig" || exit 1
export KUBECONFIG="$tmp/kubeconfig"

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
# arguments are more values for Helm.
deploy() {
  $K -n warren-sandboxes delete pods,pvc --all --wait=true --timeout=120s >/dev/null 2>&1 </dev/null
  $K -n warren-sandboxes delete configmap -l warren.coderpunch.io/kind=template --wait=true --timeout=60s >/dev/null 2>&1 </dev/null
  $K get namespace warren-system >/dev/null 2>&1 </dev/null || $K create namespace warren-system >/dev/null </dev/null || exit 1
  # The policy file is in a ConfigMap that Helm does not own. The checks
  # storage, isolation, lifetime, and templates change it.
  "$PYTHON" -c 'import json, sys; print(json.dumps({"apiVersion": "v1", "kind": "ConfigMap",
    "metadata": {"name": "warren-test-policies", "namespace": "warren-system"},
    "data": {"policies.yaml": open(sys.argv[1]).read()}}))' policies.yaml | $K apply -f - >/dev/null || exit 1
  $K apply -f - >/dev/null < key.yaml || exit 1
  if ! helm upgrade --install warren "$CHART" --namespace warren-system -f values.yaml "$@" >/dev/null; then
    echo "helm upgrade --install failed. A cluster from an earlier run.sh without the chart has objects that Helm does not own. Refer to README.md, section 3."
    exit 1
  fi
  $K apply -f - >/dev/null < nodeport.yaml || exit 1
  $K -n warren-system rollout restart deploy/warren >/dev/null </dev/null
  $K -n warren-system rollout status deploy/warren --timeout=240s >/dev/null </dev/null || exit 1
  sleep 5
}

if [ -n "${WARREN_IMAGE:-}" ]; then
  docker tag "$WARREN_IMAGE" warren:dev || exit 1
else
  docker build -q -t warren:dev ../.. >/dev/null || exit 1
fi
load warren:dev
for tag in openshift slim alpine; do
  docker image inspect "$TERMINAL-$tag" >/dev/null 2>&1 || docker pull -q "$TERMINAL-$tag" >/dev/null || exit 1
  load "$TERMINAL-$tag"
done

result=0
for check in "${checks[@]}"; do
  case "$check" in
    # The lifecycle check tests the sandbox limit of a user with a limit of 2.
    lifecycle) deploy --set limits.maxSandboxesPerUser=2 ;;
    # The lifetime check adds a policy with a maximum lifetime of 2 minutes.
    # The base values set no maximum lifetime.
    lifetime) deploy ;;
    storage) deploy ;;
    # The templates check adds the key templates to the policy file. The
    # chart cannot read that ConfigMap, thus the value templates.rbac gives
    # the permission for the ConfigMaps of the user templates.
    templates) deploy --set templates.rbac=true ;;
    # The address is the constant PUBLIC_BLOCKED of isolation.py.
    isolation) deploy --set limits.maxSandboxesPerUser=10 --set 'network.egressBlockedCIDRs={203.0.113.20/32}' ;;
    chart) deploy -f values-chart.yaml ;;
    *) echo "unknown check: $check"; exit 2 ;;
  esac
  "$PYTHON" "$check.py" > "$check.out" 2>&1
  code=$?
  echo "$check: exit $code, $(grep -c '^PASS' "$check.out") passed"
  grep -E '^(FAIL|FAILED|Traceback)' "$check.out" | cut -c1-400
  [ $code -ne 0 ] && result=1
done
exit $result
