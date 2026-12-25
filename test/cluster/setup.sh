#!/bin/bash
# Make a kind cluster that enforces NetworkPolicy, for the cluster checks.
# Necessary programs: docker, kind, curl, sha256sum.
set -euo pipefail
cd "$(dirname "$0")"

NAME=warren-dev
NODE="$NAME-control-plane"
CALICO_VERSION="${CALICO_VERSION:-v3.33.1}"
# The SHA-256 value of manifests/calico.yaml of CALICO_VERSION. The release
# workflow runs this script, thus the manifest must be the expected file.
# Change this value together with CALICO_VERSION. For a different version,
# set the two variables.
CALICO_SHA256="${CALICO_SHA256:-3368e62807b949438842e31f46c9b6df741731b4c755d0a622dd062b2cb20495}"
# Set CALICO_REGISTRY=docker.io when the network cannot connect to quay.io.
CALICO_REGISTRY="${CALICO_REGISTRY:-quay.io}"
K="docker exec -i $NODE kubectl"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
curl -fsSL -o "$tmp/calico.yaml" "https://raw.githubusercontent.com/projectcalico/calico/$CALICO_VERSION/manifests/calico.yaml"
if ! echo "${CALICO_SHA256}  $tmp/calico.yaml" | sha256sum -c - >/dev/null; then
  echo "calico.yaml of $CALICO_VERSION does not have the SHA-256 value $CALICO_SHA256."
  echo "For a different Calico version, set CALICO_SHA256 to the value of its calico.yaml."
  exit 1
fi

kind create cluster --name "$NAME" --config kind.yaml

# isolation.py makes a sandbox with its own user namespace. Its pod needs a
# mount of sysfs, and the kernel refuses that mount while each sysfs of the
# node has a file that a different mount hides. On a computer with DMI data,
# kind hides /sys/class/dmi/id/product_name and product_uuid, and the pod gets
# the event FailedCreatePodSandBox. One more sysfs with no hidden file is
# sufficient. A usual node does not need it. Remove these lines when kind
# corrects the problem: https://github.com/kubernetes-sigs/kind/issues/3436
docker exec "$NODE" mkdir -p /run/warren-sysfs
docker exec "$NODE" mount -t sysfs -o ro,nosuid,nodev,noexec sysfs /run/warren-sysfs

# Calico, with the pod network of kind.yaml and with no encapsulation.
sed -e "s|quay.io/calico/|$CALICO_REGISTRY/calico/|" \
    -e '/- name: CALICO_IPV4POOL_IPIP/{n;s|"Always"|"Never"|}' \
    -e 's|# - name: CALICO_IPV4POOL_CIDR|- name: CALICO_IPV4POOL_CIDR|' \
    -e 's|#   value: "192.168.0.0/16"|  value: "10.244.0.0/16"|' \
    "$tmp/calico.yaml" \
  | $K apply -f - >/dev/null

echo "Waiting for the node and the system pods."
$K wait --for=condition=Ready node --all --timeout=300s
$K -n kube-system wait --for=condition=Ready pod --all --timeout=300s
