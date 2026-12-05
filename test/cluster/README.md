# Cluster checks

These scripts test warren on a real Kubernetes cluster. They use a kind cluster on your computer, the published Open Terminal images, and a build of warren from this repository.
They install warren with the Helm chart of `deploy/helm/warren`.

You can do the checks on your computer. The workflow `.github/workflows/e2e.yml` also does them each night and on a manual start. It runs `run.sh` with no argument, and then the end-to-end test. A pull request does not run them.
The checks call warren directly and do not use Open WebUI. For the test with a real Open WebUI, refer to [test/e2e/README.md](../e2e/README.md).

## 1. What the checks cover

| Script | Subject |
|---|---|
| `lifecycle.py` | The start, the stop, the idle time, and the limits of a sandbox. The authentication of each request. |
| `lifetime.py` | The maximum lifetime of a sandbox pod, and the notice to an open terminal before the stop. |
| `templates.py` | User templates: the status call, the make call, the change call, and the delete call of the management API, a template that the template rules block, and a new start of warren with a sandbox of a user template. |
| `storage.py` | Volumes, the policy file, the instance operations, the retention time, the user list of a policy, and the scheduled reset. |
| `isolation.py` | The network rules of a sandbox, the security settings of the pod, and the separation between two users. |
| `chart.py` | The Helm chart: the value `policies`, the network policy of warren, the version of the build, `helm upgrade` with and without a rollout, and `helm uninstall`. |

Each script prints one line for each check. A line starts with `PASS` or `FAIL`. The last line gives the list of the checks that failed.

## 2. Requirements

- Docker
- kind 0.33 or later. The workflow `e2e.yml` uses the version of its variable `KIND_VERSION`.
- Helm 4.0 or later. The CI uses the version of the variable `HELM_VERSION` in `.github/workflows/ci.yml` and in `.github/workflows/e2e.yml`.
- Python 3.11 or later
- The Python package `websockets`, for `lifecycle.py`, `lifetime.py`, `templates.py`, and `chart.py`. The file `test/e2e/requirements.txt` gives the version and the hashes. Install it with `pip install --require-hashes -r test/e2e/requirements.txt`.
- A network connection to `ghcr.io`, to `raw.githubusercontent.com`, and to the registry of the Calico images

## 3. Make the cluster

```bash
test/cluster/setup.sh
```

The script makes a kind cluster with the name `warren-dev` and installs Calico. Calico is necessary because the default network plugin of kind does not enforce NetworkPolicy on all kernels. If a cluster does not enforce NetworkPolicy, warren does not become ready.

The script examines the SHA-256 value of the Calico manifest before it uses the manifest. The release workflow also runs this script. For a different Calico version, set `CALICO_VERSION` and `CALICO_SHA256` together.

An earlier version of `run.sh` installed warren with the file `manifests.yaml` and not with the chart. A cluster from that version has objects of warren that Helm does not own, and Helm refuses to install the chart. Delete such a cluster and make it again:

```bash
kind delete cluster --name warren-dev
test/cluster/setup.sh
```

If your network cannot connect to `quay.io`, use the Calico images from Docker Hub:

```bash
CALICO_REGISTRY=docker.io test/cluster/setup.sh
```

## 4. Do the checks

```bash
test/cluster/run.sh
```

The script does these steps:

1. It stops if Helm is absent or older than version 4.0.
2. It writes a kubeconfig file for Helm into a temporary directory, with the address of the node. It sets `KUBECONFIG` for Helm and for `chart.py`.
3. It builds the warren image from the repository, and copies it and three Open Terminal images into the cluster.
4. For each check, it does these steps:
   1. It deletes all pods and all volumes in the namespace `warren-sandboxes`. It also deletes the ConfigMaps of the user templates there: the ConfigMaps with the label `warren.coderpunch.io/kind=template`.
   2. It makes the namespace `warren-system` if it is absent.
   3. It makes the ConfigMap `warren-test-policies` from `policies.yaml`, and applies `key.yaml`.
   4. It runs `helm upgrade --install warren` with `values.yaml` and the values of the check (table below).
   5. It applies `nodeport.yaml`.
   6. It starts warren again with `kubectl rollout restart`, and waits for the rollout.
5. It writes the output of each check to a file with the extension `.out` in this directory.

| Check | More values |
|---|---|
| `isolation` | `limits.maxSandboxesPerUser=10`, and `network.egressBlockedCIDRs` with the address `PUBLIC_BLOCKED` of `isolation.py` |
| `storage` | None |
| `lifecycle` | `limits.maxSandboxesPerUser=2` |
| `lifetime` | None |
| `templates` | `templates.rbac=true` |
| `chart` | The file `values-chart.yaml` |

With no argument, the script does the six checks in the sequence `isolation`, `storage`, `lifecycle`, `lifetime`, `templates`, `chart`.
The Helm commands run on your computer. The `kubectl` commands run in the node container.

To do only some checks, give their names:

```bash
test/cluster/run.sh isolation storage
```

The checks `isolation`, `storage`, and `lifecycle` together take approximately 40 minutes. Most of that time is a wait for the end of an idle time, a retention time, or the time of a reset schedule. The part of `storage` for the scheduled reset takes approximately 10 minutes. The checks `lifetime`, `templates`, and `chart` take some more minutes. The check `templates` takes approximately 15 minutes.

To use a warren image that Docker already has, give its name. The script then does not build an image:

```bash
WARREN_IMAGE=warren:local test/cluster/run.sh
```

If Python is in a virtual environment, give its path:

```bash
PYTHON=/path/to/venv/bin/python test/cluster/run.sh
```

## 5. Remove the cluster

```bash
kind delete cluster --name warren-dev
```

## 6. Limits

- The cluster has one node. The checks do not cover a volume or a network rule across two nodes.
- The default storage class of kind does not enforce the size of a volume.
- The files of this directory are only for these checks. Do not use them for a real installation. [docs/install.md](../../docs/install.md) gives the installation.
- `values.yaml` has the base values of the chart for all checks: short times, low limits, and the log level `debug`. It turns the network policy of warren off, because the checks connect from the host. The check `chart` turns it on.
- `values-chart.yaml` has the values of the check `chart`. The chart then makes the policy ConfigMap from the value `policies`.
- `policies.yaml` is the policy file of the other checks. It must keep exactly its five policies: `lifecycle.py` and `templates.py` count them, and `storage.py`, `isolation.py`, and `lifetime.py` find parts of its text.
- `policies.yaml` has no key `templates`. Thus each check except `templates` operates with the user templates off. `templates.py` adds the key `templates` to the ConfigMap and starts warren again, because warren reads `templates.enabled` only at its start. It uses the user `frank` and template IDs in the form of a UUID. No other check uses that user.
- `lifetime.py` adds the policy `short-life` with `maxLifetime: 2m` to the ConfigMap, and uses the user `erin`. No other check uses that policy or that user. The base values set no maximum lifetime, thus no pod of a different check stops because of its age.
- At its end, `storage.py` adds the policy `scheduled` to the ConfigMap, and uses the user `dave`. The schedule of the policy is one date and time, 8 minutes after the start of that part. No other check uses that policy or that user.
- `key.yaml` has the Secret `warren-key` with a fixed connection key. The check programs have the same key in the constant `KEY`.
- `nodeport.yaml` has the Service `warren-test` with the node ports 30080 and 30090. It is not a part of the chart.
- After the check `chart`, the cluster has no release of warren. The next check installs warren again.
