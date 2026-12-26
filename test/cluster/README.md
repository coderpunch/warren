# Cluster checks

These scripts test warren on a real Kubernetes cluster. They install warren with the Helm chart of `deploy/helm/warren`, and they use the published Open Terminal images.
The checks call warren directly and do not use Open WebUI. For the test with a real Open WebUI, refer to [test/e2e/README.md](../e2e/README.md).

The checks have two modes (`docs/specs/07-kata-microvm.md`, section 6.2):

| Mode | Selection | Cluster |
|---|---|---|
| kind | The variable `KUBE_CONTEXT` is empty. | The kind cluster `warren-dev` of `setup.sh`, on your computer, with a build of warren from this repository |
| cluster | `KUBE_CONTEXT` has the name of a context in your kubeconfig file. | A cluster that exists, for example a cluster with Kata Containers |

The workflow `.github/workflows/e2e.yml` does the checks of the kind mode each night, on a manual start, and before a release. It runs `run.sh` with no argument, and then the end-to-end test. A pull request does not run them.
The checks of the cluster mode are manual. The CI has no cluster with Kata, and it gets no credential for a cluster of users. Section 6 gives the rules.

## 1. What the checks cover

| Script | Subject | Modes |
|---|---|---|
| `lifecycle.py` | The start, the stop, the idle time, and the limits of a sandbox. The authentication of each request. A terminal WebSocket. | kind, cluster |
| `lifetime.py` | The maximum lifetime of a sandbox pod, and the notice to an open terminal before the stop. | kind |
| `templates.py` | User templates: the status call, the make call, the change call, and the delete call of the management API, a template that the template rules block, and a new start of warren with a sandbox of a user template. With `RUNTIME_CLASS`: the class and the kernel of the pod of a user template (row C18). | kind, cluster |
| `storage.py` | Volumes, the policy file, the instance operations, the retention time, the user list of a policy, and the scheduled reset. | kind, cluster |
| `isolation.py` | The network rules of a sandbox for each address family, the security settings of the pod, and the separation between two users. | kind, cluster |
| `chart.py` | The Helm chart: the value `policies`, the network policy of warren, the version of the build, `helm upgrade` with and without a rollout, and `helm uninstall`. | kind |
| `runtimeclass.py` | A runtime class whose test pod cannot start, and a sandbox whose pod cannot start (`docs/specs/07-kata-microvm.md`, section 6.4). It needs no Kata. | kind |
| `faults.py` | Warren while something around it is wrong: a network policy of a different owner permits warren (`docs/isolation.md`, sections 3.6 and 4), the watch of the pods is broken while the address of a removed sandbox goes to a different pod, and the API server does not answer (`docs/isolation.md`, section 10). | kind |
| `kata.py` | Sandboxes in Kata microVMs: the rows C1, C2, C4 to C6, C9 to C12, and C14 to C16 of `docs/specs/07-kata-microvm.md`, section 6.2.5. It needs `RUNTIME_CLASS`. | kind, cluster |

`common.py` has the constants and the functions of the check programs. It reads the variables that `run.sh` gives (section 5.2). `run.sh` also uses it as a helper.

Each script prints one line for each check. A line starts with `PASS`, `FAIL`, `SKIP`, or `INFO`. The last line gives the list of the checks that failed. Section 7 gives the lines `SKIP` and `INFO`.

## 2. Requirements

Kind mode:

- Docker
- kind 0.33 or later. The workflow `e2e.yml` uses the version of its variable `KIND_VERSION`.
- Helm 4.0 or later. The CI uses the version of the variable `HELM_VERSION` in `.github/workflows/ci.yml` and in `.github/workflows/e2e.yml`.
- Python 3.11 or later
- The Python package `websockets`, for `isolation.py`, `lifecycle.py`, `lifetime.py`, `templates.py`, `chart.py`, `runtimeclass.py`, and `faults.py`. The file `test/e2e/requirements.txt` gives the version and the hashes. Install it with `pip install --require-hashes -r test/e2e/requirements.txt`.
- A network connection to `ghcr.io`, to `raw.githubusercontent.com`, and to the registry of the Calico images

Cluster mode:

- `kubectl`, Helm 4.0 or later, Python 3.11 or later with the package `websockets`, and `openssl`
- A context in your kubeconfig file with these permissions: make and delete namespaces, all operations in the three namespaces of the run, and read the objects of rule M4 (section 6)
- A warren image in a registry that the nodes can pull with no pull secret. The nodes also pull the Open Terminal images from `ghcr.io`.

## 3. Make the kind cluster

```bash
test/cluster/setup.sh
```

The script makes a kind cluster with the name `warren-dev` and installs Calico. Calico is necessary because the default network plugin of kind does not enforce NetworkPolicy on all kernels. If a cluster does not enforce NetworkPolicy, warren does not become ready.

The script also mounts one more sysfs in the node. Without it, a pod with its own user namespace cannot start on a computer with DMI data, for example a GitHub runner. The cause is a problem of kind ([kind issue 3436](https://github.com/kubernetes-sigs/kind/issues/3436)), and not of warren. The mount is gone after a restart of the node container: then make the cluster again.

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

## 4. Do the checks in the kind mode

```bash
test/cluster/run.sh
```

The script does these steps:

1. It stops if Helm is absent or older than version 4.0, or if a variable of section 5.1 has a wrong value.
2. It writes a kubeconfig file for Helm into a temporary directory, with the address of the node. It sets `KUBECONFIG` for Helm and for `chart.py`.
3. It writes the policy file of the run into the temporary directory (section 5.1).
4. It builds the warren image from the repository, and copies it and three Open Terminal images into the cluster.
5. For each check, it does these steps:
   1. It deletes all pods and all volumes in the namespace `warren-sandboxes`. It also deletes the ConfigMaps of the user templates there: the ConfigMaps with the label `warren.coderpunch.io/kind=template`. It also deletes the ResourceQuota `warren-check-quota` of the check `kata` there, if that check stopped before it deleted the quota. It also removes the network policy, the namespace, and the firewall rule of the check `faults` (section 10), if that check stopped before it corrected the cluster.
   2. It makes the namespace `warren-system` if it is absent.
   3. It makes the ConfigMap `warren-test-policies` from the policy file of the run, and applies `key.yaml`.
   4. It runs `helm upgrade --install warren` with `values.yaml`, a values file of the run, and the values of the check (table below). The values file of the run has the lists of `EGRESS_BLOCKED_CIDRS` and `ACCEPTED_NETWORK_POLICIES`, when they have a value.
   5. It applies `nodeport.yaml`.
   6. It starts warren again with `kubectl rollout restart`, and waits for the rollout.
6. It writes the output of each check to a file with the extension `.out` in this directory. The first line starts with `RUN`. It gives the time, the mode, the ID of the run, the commit of the repository, and the runtime class. At its start, the script deletes the files of the selected checks from an earlier run. It prints one result line for each check, with the numbers of the `PASS` lines and of the `SKIP` lines, and each `FAIL` line.
7. When a check fails, it also writes the log of warren to `<check>-warren.out`, and the Kubernetes events to `<check>-events.out`.

| Check | More values |
|---|---|
| `isolation` | `limits.maxSandboxesPerUser=10`, and `network.egressBlockedCIDRs` with the address `203.0.113.20/32`: the address of the constant `KIND_PUBLIC_BLOCKED` of `common.py`, with the prefix /32 |
| `storage` | None |
| `lifecycle` | `limits.maxSandboxesPerUser=2` |
| `lifetime` | None |
| `templates` | `templates.rbac=true` |
| `chart` | The file `values-chart.yaml` |
| `runtimeclass` | None: the base values only |
| `faults` | `limits.idleTimeout=10m` |
| `kata` | None |

With no argument, the script does eight checks in the sequence `isolation`, `storage`, `lifecycle`, `lifetime`, `templates`, `chart`, `runtimeclass`, `faults`.
The Helm commands run on your computer. The `kubectl` commands run in the node container.

To do only some checks, give their names:

```bash
test/cluster/run.sh isolation storage
```

The check `kata` is not in the default list. It needs `RUNTIME_CLASS` and a node with Kata. In the kind mode, `run.sh` accepts the name `kata` when `RUNTIME_CLASS` has a value. The kind cluster of `setup.sh` has no installation of Kata. Thus on that cluster the check gives `FAIL` lines, for example C2, and it is not a proof. The proof comes only from the cluster mode (section 6).

The checks `isolation`, `storage`, and `lifecycle` together take approximately 40 minutes. Most of that time is a wait for the end of an idle time, a retention time, or the time of a reset schedule. The part of `storage` for the scheduled reset takes approximately 10 minutes. The checks `lifetime`, `templates`, and `chart` take some more minutes. The check `templates` takes approximately 15 minutes.
The check `runtimeclass` takes approximately 25 minutes when Kubernetes refuses the pod of a RuntimeClass that does not exist. It takes a maximum of 50 minutes when Kubernetes makes such a pod: part 2 then waits two times for the time of `--start-timeout`.
The check `faults` takes approximately 10 minutes.

To use a warren image that Docker already has, give its name. The script then does not build an image:

```bash
WARREN_IMAGE=warren:local test/cluster/run.sh
```

If Python is in a virtual environment, give its path:

```bash
PYTHON=/path/to/venv/bin/python test/cluster/run.sh
```

## 5. Variables

### 5.1 The inputs of `run.sh`

The inputs of `run.sh` are environment variables. The repository has no value for them. Do not put a value of your cluster into a file of the repository.

| Variable | Function |
|---|---|
| `KUBE_CONTEXT` | Selects the cluster mode. `run.sh` then uses `kubectl --context` and `helm --kube-context` with the value. |
| `WARREN_IMAGE` | Necessary in the cluster mode: an image in a registry that the nodes can pull with no pull secret, with a tag or a digest. `run.sh` puts its parts into `image.repository`, and into `image.tag` or `image.digest`. It builds and copies no image. In the kind mode: a warren image that Docker already has. |
| `RUNTIME_CLASS` | The name of a RuntimeClass object. `run.sh` puts it into `defaults.runtimeClassName` of the policy file. The check `kata` needs it. |
| `STORAGE_CLASS` | The name of a StorageClass object. `run.sh` puts it into `defaults.storage.storageClassName` of the policy file. With no value, the default class of the cluster applies. |
| `EGRESS_BLOCKED_CIDRS` | A list of networks with commas. `run.sh` puts it into the value `network.egressBlockedCIDRs` of the chart. On a cluster whose pods have public IPv6 addresses, it must have the IPv6 network of the site. |
| `ACCEPTED_NETWORK_POLICIES` | A list of names with commas. `run.sh` puts it into the value `network.acceptedNetworkPolicies` of the chart. |
| `PUBLIC_OK_ADDRESS`, `PUBLIC_BLOCKED_ADDRESS` | Only for the cluster mode. Each value is an address and a TCP port, for example `192.0.2.10:443`. The two servers are outside of the cluster and accept a TCP connection. An IPv6 address is in square brackets, for example `[2001:db8::10]:443`. The address of `PUBLIC_OK_ADDRESS` must not be in a network of `EGRESS_BLOCKED_CIDRS`. |
| `TIME_FACTOR` | A number more than 0. The default is 1. The check programs multiply their wait times by it: the time limit of each wait for a state, the time limits of the rollouts, the observation time of row C5 of `kata.py`, and the client time limit of `lifecycle.py`. Some times do not change: the limit of 50 seconds of C16 and the interval of 30 seconds of C5 of `kata.py`, the 15 minutes of part 1 of `runtimeclass.py`, and the reads of rule M13. |

- For the check `isolation`, `run.sh` adds the address of `PUBLIC_BLOCKED_ADDRESS` to `network.egressBlockedCIDRs`. In the kind mode, the address is the constant `203.0.113.20/32`.
- The policy file of the run is `policies.yaml` with new lines after the line `defaults:`: `runtimeClassName` when `RUNTIME_CLASS` has a value, and `storage: {storageClassName: ...}` when `STORAGE_CLASS` has a value.
- With `RUNTIME_CLASS`, a third new line is `resources: {requests: {memory: 2Gi}}`. The memory request of each check policy is then its memory limit, as the policy rule for a Kata class tells (`docs/specs/07-kata-microvm.md`, section 5.5). The policy `tuned` keeps its own request, because `storage.py` examines it.
- `run.sh` stops with an error if `defaults` in `policies.yaml` already has one of these keys.

### 5.2 The variables of the check programs

`run.sh` gives these variables to each check program. `common.py` reads them.

| Variable | Kind mode | Cluster mode |
|---|---|---|
| `KUBECTL` | `docker exec -i warren-dev-control-plane kubectl` | `kubectl --context <KUBE_CONTEXT>` |
| `WARREN_URL`, `WARREN_ADMIN_URL` | The address of the node with the node ports 30080 and 30090 | `http://127.0.0.1:` and a free local port, for each of the two |
| `WARREN_KEY` | The key of `key.yaml` | The key of the run (rule M6) |
| `WARREN_NAMESPACE`, `SANDBOX_NAMESPACE`, `TARGET_NAMESPACE` | `warren-system`, `warren-sandboxes`, `wtarget` | The three namespaces of the run (rule M2) |
| `POLICY_FILE` | The path of the policy file of the run | The same |
| `CHECK_MODE` | `kind` | `cluster` |
| `RUNTIME_CLASS`, `PUBLIC_OK_ADDRESS`, `PUBLIC_BLOCKED_ADDRESS`, `TIME_FACTOR` | With no change | With no change |

In the cluster mode, `common.py` starts `kubectl port-forward --address 127.0.0.1` to the warren pod, with the two local ports. It stops the command when the program ends. A port forward ends when its pod stops. Thus the function `restart_warren` starts warren again, waits for the rollout, and starts a new port forward. The programs call it in place of their `kubectl rollout` commands.

## 6. The cluster mode

### 6.1 Procedure

```bash
KUBE_CONTEXT=<context> \
WARREN_IMAGE=<registry>/<repository>:<tag> \
RUNTIME_CLASS=<class for sandboxes> \
STORAGE_CLASS=<storage class> \
EGRESS_BLOCKED_CIDRS=<networks> \
ACCEPTED_NETWORK_POLICIES=<names> \
PUBLIC_OK_ADDRESS=<address:port> \
PUBLIC_BLOCKED_ADDRESS=<address:port> \
test/cluster/run.sh
```

| Check names | Default list |
|---|---|
| `isolation`, `storage`, `lifecycle`, `templates`, and `kata` | `isolation`, `storage`, `lifecycle`, and then `kata` and `templates` when `RUNTIME_CLASS` has a value |

- `run.sh` refuses the name `kata` when `RUNTIME_CLASS` is empty.
- It refuses the names `chart` and `runtimeclass`. These two checks make objects that are not in a namespace of the run.
- It refuses the name `faults`. That check changes the Role of warren and the firewall of the node.
- It refuses the name `lifetime`. That check examines no function that depends on the runtime.
- For the check `templates`, the nodes pull the image of its `allowedImages` from the public registry.

The checks `isolation`, `storage`, `lifecycle`, `kata`, and `templates` together take approximately 2 hours. The check `kata` has a part of 30 minutes (row C5).

### 6.2 Rules

These rules give requirement R8 of `docs/specs/07-kata-microvm.md`: the checks change no node, and they make only namespaces of their own and objects in those namespaces.

| No. | Rule |
|---|---|
| M1 | Each run has an ID: 8 random hexadecimal characters. `run.sh` prints it. |
| M2 | `run.sh` makes three namespaces: `warren-check-<ID>-system`, `warren-check-<ID>-sandboxes`, and `warren-check-<ID>-target`. Each namespace comes from one create request that already has the labels of M3: `kubectl create namespace --dry-run=client -o json`, then `kubectl label --local -f - -o json`, then `kubectl create -f -`. Thus no namespace of the run exists without the label, and the guard of M5 and the delete of M12 find each one. If a name exists, the create request fails, and `run.sh` stops. |
| M3 | Each of the three namespaces has the label `warren.coderpunch.io/check-run: <ID>`. The sandbox namespace also has the Pod Security labels `pod-security.kubernetes.io/enforce: restricted` and `pod-security.kubernetes.io/enforce-version: latest`. The chart gets `sandboxNamespace.create: false`. |
| M4 | Each write of `run.sh` and of a check program is in one of the three namespaces. The programs only read these objects outside of them: Node, RuntimeClass, StorageClass, PersistentVolume, and the Services and the EndpointSlice of the API server and of the DNS. |
| M5 | Before a delete with `--all`, `common.py` reads the label of M3 on the namespace. It stops if the label is absent. This applies to the deletes of the check programs (`delete_all`) and to the delete of `run.sh` before each installation (the helper `common.py guard`). |
| M6 | The key of the run is the output of `openssl rand -hex 32`. `run.sh` writes it to a file in the temporary directory, and makes the Secret `warren-check-key` from the file. The chart gets `connectionKey.existingSecret.name`. The key is not in a command line and not in an output file. |
| M7 | Warren has only the `ClusterIP` Service of the chart. `run.sh` does not apply `nodeport.yaml`. The programs connect through the port forward of section 5.2, on the loopback address of your computer. |
| M8 | `networkPolicy.enabled` is `true`. `openWebUI.namespaceSelector` selects the first namespace of the run by the label `kubernetes.io/metadata.name`. `openWebUI.podSelector` has the label `warren.coderpunch.io/check-client: none`, which no pod has. `metrics.allowFrom` is empty. Thus no pod of the cluster can connect to warren. A port forward continues to operate. |
| M9 | `logLevel` is `info`. The records that the checks read have the level `info` or `warn`. |
| M10 | The checks change no node: no address on a node, no pod with the network of the host, and no `docker` command. |
| M11 | `run.sh` stops if the storage class of the run does not have the reclaim policy `Delete`. The storage system then removes each PersistentVolume of the run with its volume. |
| M12 | At its end, `run.sh` saves the log of warren in the file `warren-<ID>.out`, removes the release with `helm uninstall`, and deletes the three namespaces by the label of M3. A `trap` does this also after an error and after an interrupt signal. The delete by the label applies from the first create request of a namespace: kubectl can report an error after the API server made the namespace. The log and `helm uninstall` apply only when the run made the first namespace. |
| M13 | After M12, `run.sh` lists each PersistentVolume whose claim was in the sandbox namespace of the run. The storage system removes a volume some time after the delete of its claim. Thus `run.sh` reads the list each 10 seconds, a maximum of 60 times (10 minutes). `TIME_FACTOR` does not change this time. The list must be empty at one of these reads. If it is not empty at the last read, or if kubectl cannot list the PersistentVolumes at the last read, `run.sh` prints a `FAIL` line and ends with the status 1. |

- The values of M3 and M6 to M9 are in `values-cluster.yaml`. `run.sh` gives the names of the run with `--set-string`. The lists of `EGRESS_BLOCKED_CIDRS` and `ACCEPTED_NETWORK_POLICIES` and the parts of `WARREN_IMAGE` are in a values file of the run in a temporary directory (section 5.1).
- The release name is `warren`, as in the kind mode. The release namespace is the first namespace of the run.
- The times and the limits are the values of `values.yaml`.
- The `.out` files of a run have addresses of the cluster. Do not put them into the repository or into a public report. The record of section 8 has no addresses.

### 6.3 Who does the checks, and when

| No. | Rule |
|---|---|
| N1 | The administrator of the cluster with Kata does the checks of the cluster mode and the inspections of section 8. The person who makes the record can be the same person. |
| N2 | The first run comes before `feature-parity.md` and `isolation.md` call the Kata configuration "tested". |
| N3 | Do the checks and the inspections again after each change of one of four items on the cluster. The items are the Kata release, the configuration of the runtime for sandboxes, the network plugin with its configuration, and the minor version of Kubernetes. |
| N4 | Do the checks again for a release of warren that changes one of three parts. The parts are the pod of a sandbox (`buildPod`), the network policies (`internal/kube/network.go`), and the test of the network plugin (`internal/kube/canary.go` and `internal/kube/permit.go`). |
| N5 | A release of warren does not wait for these checks. The release gate uses only the workflows of the CI. |
| N6 | The record of section 8 gives the commit of warren and the date. Thus a reader can see which version has the proof. |

## 7. The lines `SKIP` and `INFO`

- `SKIP <name>: <cause>`. The program did not do the check.
- `INFO <name>: <fact>`. The program recorded a fact, and the fact is not a failure.

The programs also print progress lines `INFO <text>` with no colon after a name, for example `INFO wait for the idle reaper (about 2.5 minutes)`. Such a line is not a fact. The command `common.py record` of section 8 copies only the `INFO` lines that have the text `: `.

A program with `SKIP` and `INFO` lines and no `FAIL` line has the exit code 0. A check with a `SKIP` line is not a proof. The record names each `SKIP` line.

| Checks | Condition | Result |
|---|---|---|
| The checks of `isolation.py` with a public address that is not blocked | Cluster mode, and `PUBLIC_OK_ADDRESS` is empty | `SKIP` |
| The check of `isolation.py` with the blocked public address | Cluster mode, and `PUBLIC_BLOCKED_ADDRESS` is empty | `SKIP` |
| The two checks of the policy `userns` in `isolation.py` | `RUNTIME_CLASS` has a value | `INFO`: if the sandbox started, and the content of `/proc/self/uid_map`. A check in a virtual machine reads the kernel of the virtual machine. It cannot show the user IDs on the node. |
| Each probe of `isolation.py` for IPv6 | The cluster has no IPv6 address | No line for the probe. One `INFO` line gives the address families of the cluster. |
| C12 and C16 of `kata.py` | Always | One `INFO` line with the measured result, and the `PASS` or `FAIL` line |
| C4, C5, and C10 of `kata.py` | Always | One `INFO` line each: the owner of the file and the groups of the sandbox (C4), the time from the write to the stop of the pod (C5), and `overhead.podFixed` of the RuntimeClass object (C10) |
| Part 1 of `runtimeclass.py` | Always | One `INFO` line for each of the classes `warren-check-absent` and `warren-check-no-handler` |
| Part 2 of `faults.py` | Always | One `INFO` line: the time from the repair of the Role to the new sandbox |

In `isolation.py`, each probe runs for each address of its destination. The name of a check gets the address family, for example `(IPv4)`, and not the address.

## 8. Inspections and the record

A check program has no access to a node. Thus the administrator of the cluster does these inspections (`docs/specs/07-kata-microvm.md`, section 6.3), and gives the results to the person who makes the record.

| No. | Inspection | Correct result |
|---|---|---|
| I1 | List the RuntimeClass objects, and the pods of all namespaces that have the class for sandboxes. Read the entries of the container runtime on a node. List the directory `config.d` next to the Kata configuration file of the runtime. | No other RuntimeClass object has the same handler. Only pods of a sandbox namespace have the class. No other entry uses the same Kata configuration file. The directory has only files of the runtime for sandboxes. |
| I2 | Read the entry of the container runtime, and the Kata configuration file of the runtime with its drop-in files. | The entry has `privileged_without_host_devices = true`, `pod_annotations = []`, and `container_annotations = []`. The configuration has `enable_annotations = []` and `debug_console_enabled = false`. |
| I3 | Read `seccomp_sandbox` in the Kata configuration file. On a node, read the line `Seccomp` in `/proc/<PID>/status` of the hypervisor process of a sandbox. | The key has the value `on,obsolete=deny,elevateprivileges=deny,spawn=deny,resourcecontrol=deny`. The line has the value 2. |
| I4 | On each node of the runtime, read the size of `/dev/shm`, and the allocatable memory of the Node object. Read also the sum of the memory requests of the pods on that node that do not have a Kata class. | The size of `/dev/shm` is not less than the allocatable memory minus that sum, and not more than the allocatable memory. |
| I5 | Read the ResourceQuota of the sandbox namespace of the installation. | The memory sum includes the overhead of the RuntimeClass object for the maximum number of sandboxes. |
| I6 | Read `sandbox_cgroup_only`, `overhead_memory`, and `overhead_vcpus` in the Kata configuration. Read `overhead.podFixed` of the RuntimeClass object. On a node, read `/proc/<PID>/cgroup` of the hypervisor process and of the `virtiofsd` process of a sandbox. | The first key has the value `true`. Each value of `podFixed` is more than its Kata key. Each of the two processes is in the cgroup of the pod of the sandbox, and not in `/kata_overhead`. |

The record goes into `docs/isolation.md`, in the section "Runtime class and Kata Containers". This command prints the form of the record with the results of the `.out` files of the five checks:

```bash
python3 test/cluster/common.py record
```

The command examines the first line of each file, and does not use these files. The table of the form gives the cause:

- A file that is not a result of the cluster mode, or whose run had no runtime class.
- A file with a different commit or a different runtime class than the newest file.

A check whose program stopped before its end gets the text "not complete" in the place of the numbers. If the files are from more than one run, the form gives the ID of the run for each check.

The command replaces each address with `<address>`. The form has these parts. The person who makes the record fills in the parts that the `.out` files do not give:

- The date and the commit of warren (rule N6).
- The Kata release of the nodes, the hypervisor, the name of the class, the Kubernetes version, the network plugin, and the storage system.
- For each check: the numbers of the `PASS`, `FAIL`, and `SKIP` lines, and each `SKIP` line with its cause.
- The result of each row C1 to C18 of `docs/specs/07-kata-microvm.md`, section 6.2.5, and of each inspection I1 to I6.
- The values of `overhead.podFixed`, `overhead_memory`, and `overhead_vcpus`.
- The `INFO` facts: each `INFO` line of the five checks that has the text `: ` (section 7). Examples are the policy `userns`, C4, C5, C10, the memory limit (C12), and the time of a cold start (C16).
- No address, no host name, and no key.

## 9. Remove the kind cluster

```bash
kind delete cluster --name warren-dev
```

## 10. Limits

- The kind cluster has one node. The checks do not cover a volume or a network rule across two nodes.
- The default storage class of kind does not enforce the size of a volume.
- The files of this directory are only for these checks. Do not use them for a real installation. [docs/install.md](../../docs/install.md) gives the installation.
- `values.yaml` has the base values of the chart for all checks: short times, low limits, and the log level `debug`. It turns the network policy of warren off, because the checks of the kind mode connect from the host. The check `chart` turns it on. In the cluster mode, `values-cluster.yaml` turns it on and sets the log level `info`.
- `values-chart.yaml` has the values of the check `chart`. The chart then makes the policy ConfigMap from the value `policies`.
- `policies.yaml` is the policy file of the other checks. It must keep exactly its five policies: `lifecycle.py` and `templates.py` count them, and `storage.py`, `isolation.py`, and `lifetime.py` find parts of its text.
- `policies.yaml` has no key `templates`. Thus each check except `templates` operates with the user templates off. `templates.py` adds the key `templates` to the ConfigMap and starts warren again, because warren reads `templates.enabled` only at its start. It uses the user `frank` and template IDs in the form of a UUID. No other check uses that user.
- `lifetime.py` adds the policy `short-life` with `maxLifetime: 2m` to the ConfigMap, and uses the user `erin`. No other check uses that policy or that user. The base values set no maximum lifetime, thus no pod of a different check stops because of its age.
- At its end, `storage.py` adds the policy `scheduled` to the ConfigMap, and uses the user `dave`. The schedule of the policy is one date and time, 8 minutes after the start of that part. No other check uses that policy or that user.
- `kata.py` adds the policies `kata-small` and `kata-memory` to the ConfigMap before the policy `tuned`. It uses the users `kata-a`, `kata-b`, `kata-m`, `kata-q`, `kata-s`, and `kata-user`. No other check uses them. It makes three pods and one ResourceQuota in the sandbox namespace, and deletes them.
- `runtimeclass.py` makes the RuntimeClass objects `warren-check-no-handler` and `warren-check-runc`, and adds the policies `no-class`, `no-handler`, and `class-ok` to the ConfigMap. It uses the users `rc-ok`, `rc-no-class`, `rc-no-handler`, and `rc-new`. No other check uses them. At its end, it deletes the objects and removes the policies.
- `faults.py` uses the users `alice` and `bob`. It makes the network policy `warren-check-allow` in the sandbox namespace, and the namespace `warren-check-outside` with two pods. It removes two verbs from the Role of warren, and it adds firewall rules on the node for the packets of warren to the API server. At the end of each part, it corrects all of this, also after Ctrl+C and after the signal `TERM`. If the program cannot do that, for example after the signal `KILL` or after a second Ctrl+C, the next `run.sh` corrects the cluster before its first check. The check is the last one of the default list.
- `key.yaml` has the Secret `warren-key` with a fixed connection key, for the kind mode. `common.py` has the same key in the constant `KIND_KEY`.
- `nodeport.yaml` has the Service `warren-test` with the node ports 30080 and 30090, for the kind mode. It is not a part of the chart.
- After the check `chart`, the cluster has no release of warren. The next check installs warren again.
- The cluster mode proves the connections from a sandbox for the cluster that the users have. It does not examine a node directly: the inspections of section 8 do that.
- The checks of the cluster mode do not prove `userNamespace: true` together with a runtime class for virtual machines. The two results of the policy `userns` are `INFO` lines.
