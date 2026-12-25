#!/bin/bash
# The end-to-end test of warren with a real Open WebUI (specification 01,
# section 4.7). It uses the kind cluster of test/cluster/setup.sh, installs
# warren with the Helm chart, and runs the test program openwebui.py.
# Use: run.sh
# Set WARREN_IMAGE to use a warren image that Docker already has.
# Necessary programs: docker, kind, Helm 4, openssl, python3 with the
# package of requirements.txt.
set -uo pipefail
cd "$(dirname "$0")"

NODE=warren-dev-control-plane
K="docker exec -i $NODE kubectl"
PYTHON="${PYTHON:-python3}"
# The Open Terminal image, with its tag and its digest. The digest makes
# sure that the test uses the code of the recorded version, also if the tag
# moves. The node gets the image with the tag only, because that is the
# default of --sandbox-image. Renovate changes the tag and the digest together.
TERMINAL_PINNED=ghcr.io/open-webui/open-terminal:0.18.1-openshift@sha256:998a9703f7676396a0da9ac2354046cb397ef611038443428e585f8907a3858e
TERMINAL="${TERMINAL_PINNED%@*}"
TERMINAL_DIGEST="${TERMINAL_PINNED#*@}"
CHART=../../deploy/helm/warren
RELEASE=warren
NS=warren-system

# The chart needs Helm 4.0 or later.
helm_version="$(helm version --template '{{.Version}}' 2>/dev/null)"
helm_major="${helm_version#v}"
helm_major="${helm_major%%.*}"
if ! [[ "$helm_major" =~ ^[0-9]+$ ]] || [ "$helm_major" -lt 4 ]; then
  echo "run.sh needs Helm 4.0 or later. Found: ${helm_version:-no Helm}"
  exit 1
fi

# Helm runs on the host. Its kubeconfig file uses the address of the node
# (specification 02, section 7.3). Each kubectl command runs in the node.
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
address="$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$NODE")"
[ -n "$address" ] || { echo "no address for the node $NODE"; exit 1; }
kind get kubeconfig --name warren-dev --internal | sed "s|https://$NODE:|https://$address:|" > "$tmp/kubeconfig" || exit 1
export KUBECONFIG="$tmp/kubeconfig"

step() { echo "== $*"; }
fail() { echo "run.sh: $*"; exit 1; }

# Copy one image from Docker into the node, as test/cluster/run.sh does.
load() {
  local tar; tar="$(mktemp)"
  docker save --platform linux/amd64 "$1" -o "$tar" 2>/dev/null || docker save "$1" -o "$tar"
  docker cp "$tar" "$NODE:/image.tar"
  docker exec "$NODE" ctr -n k8s.io images import --platform linux/amd64 /image.tar >/dev/null 2>&1 || fail "cannot load $1"
  docker exec "$NODE" rm /image.tar
  rm -f "$tar"
}

# Write one object with "kubectl apply". The arguments are the arguments of
# "kubectl create" for the object. Standard input goes to "kubectl create"
# (for a value from /dev/stdin), thus a secret value is not an argument of
# a command.
apply_created() {
  $K create "$@" --dry-run=client -o yaml | $K apply -f - >/dev/null
}

step "1. Build the image warren:dev and load the images into the node"
if [ -n "${WARREN_IMAGE:-}" ]; then
  docker tag "$WARREN_IMAGE" warren:dev || exit 1
else
  docker build -q -t warren:dev ../.. >/dev/null || fail "docker build failed"
fi
load warren:dev
docker pull -q "${TERMINAL%:*}@$TERMINAL_DIGEST" >/dev/null || fail "cannot pull ${TERMINAL%:*}@$TERMINAL_DIGEST"
docker tag "${TERMINAL%:*}@$TERMINAL_DIGEST" "$TERMINAL" || fail "cannot tag $TERMINAL"
load "$TERMINAL"

step "2. Remove the state of an earlier run"
if helm status "$RELEASE" --namespace "$NS" >/dev/null 2>&1; then
  helm uninstall "$RELEASE" --namespace "$NS" --wait --cascade foreground --timeout 300s >/dev/null || fail "helm uninstall failed"
fi
if $K get namespace warren-sandboxes >/dev/null 2>&1 </dev/null; then
  $K -n warren-sandboxes delete pods,pvc --all --wait=true --timeout=300s >/dev/null </dev/null || fail "cannot remove the sandboxes"
  # The ConfigMaps of the user templates of an earlier run (specification
  # 06, section 8). helm uninstall does not delete them.
  $K -n warren-sandboxes delete configmap -l warren.coderpunch.io/kind=template --wait=true --timeout=120s >/dev/null </dev/null || fail "cannot remove the ConfigMaps of the user templates"
fi
$K delete namespace openwebui --ignore-not-found --wait=true --timeout=300s >/dev/null </dev/null || fail "cannot remove the namespace openwebui"
# The objects of the cluster checks (test/cluster/run.sh). The Service
# warren-test selects each release warren and publishes the ports 8080 and
# 9090 on node ports: a path to warren that does not come from Open WebUI.
$K -n "$NS" delete service warren-test --ignore-not-found </dev/null >/dev/null || fail "cannot remove the Service warren-test"
$K -n "$NS" delete configmap warren-test-policies --ignore-not-found </dev/null >/dev/null || fail "cannot remove the ConfigMap warren-test-policies"

step "3. Write a new connection key into the Secret warren-key"
$K get namespace "$NS" >/dev/null 2>&1 </dev/null || $K create namespace "$NS" >/dev/null </dev/null || exit 1
E2E_KEY="$(openssl rand -hex 32)" || fail "openssl failed"
[ ${#E2E_KEY} -eq 64 ] || fail "no connection key"
export E2E_KEY
printf '%s\n' "$E2E_KEY" | apply_created secret generic warren-key --namespace "$NS" --from-file=key=/dev/stdin || fail "cannot write the Secret warren-key"

step "4. Make the namespace openwebui and the Secret e2e-connections"
$K create namespace openwebui >/dev/null </dev/null || exit 1
# The value of TERMINAL_SERVER_CONNECTIONS (specification 01, section 4.2).
"$PYTHON" -I -c 'import json, os
print(json.dumps([{"id": "warren", "name": "Warren", "enabled": True,
  "url": "http://warren.warren-system.svc:8080", "key": os.environ["E2E_KEY"],
  "auth_type": "bearer", "server_type": "orchestrator",
  "config": {"access_grants": [{"principal_type": "user", "principal_id": "*", "permission": "read"}],
             "chat_uploads": "filesystem"}}]))' \
  | apply_created secret generic e2e-connections --namespace openwebui --from-file=connections=/dev/stdin \
  || fail "cannot write the Secret e2e-connections"

step "5. Make the ConfigMap e2e-model"
apply_created configmap e2e-model --namespace openwebui --from-file=model.py=/dev/stdin < model.py || fail "cannot write the ConfigMap e2e-model"

step "6. Start Open WebUI and the model server"
$K apply -f - >/dev/null < manifests.yaml || fail "cannot apply manifests.yaml"
$K -n openwebui rollout status deploy/model --timeout=300s >/dev/null </dev/null || fail "the model server is not ready"
$K -n openwebui rollout status deploy/open-webui --timeout=600s >/dev/null </dev/null || fail "Open WebUI is not ready"

step "7. Make the accounts"
# The passwords of the test accounts. They are only in the environment of
# the test program.
E2E_PASSWORD="$(openssl rand -hex 16)" || fail "openssl failed"
export E2E_PASSWORD
accounts="$("$PYTHON" openwebui.py accounts)" || { echo "$accounts"; fail "openwebui.py accounts failed"; }
echo "$accounts"
alice="$(printf '%s\n' "$accounts" | awk '$1 == "ACCOUNT" && $2 == "alice" {print $3}')"
[[ "$alice" =~ ^[A-Za-z0-9-]+$ ]] || fail "no user ID for alice"

step "8. Write the policy file with the user ID of alice"
sed "s/E2E_ALICE_ID/$alice/g" policies.yaml > "$tmp/policies.yaml"
apply_created configmap warren-e2e-policies --namespace "$NS" --from-file=policies.yaml=/dev/stdin < "$tmp/policies.yaml" \
  || fail "cannot write the ConfigMap warren-e2e-policies"

step "9. Install warren with the chart"
helm upgrade --install "$RELEASE" "$CHART" --namespace "$NS" -f values.yaml >/dev/null || fail "helm upgrade --install failed"
$K -n "$NS" rollout status "deploy/$RELEASE" --timeout=240s >/dev/null </dev/null || fail "warren is not ready"

step "10. Run the test cases"
rm -f e2e.out warren-before-restart.log
"$PYTHON" openwebui.py cases 2>&1 | tee e2e.out
code=${PIPESTATUS[0]}

step "11. Result"
passed="$(grep -c '^PASS' e2e.out)"
# The space is necessary: the last line of the program starts with "FAILED:".
failed="$(grep -c '^FAIL ' e2e.out)"
echo "openwebui.py: exit $code, $passed passed, $failed failed"
[ "$code" -eq 0 ] && [ "$failed" -eq 0 ] || exit 1
exit 0
