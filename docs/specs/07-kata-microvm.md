# Specification 07: sandboxes in Kata microVMs

Status: proposal. The owner asked for this specification on 2026-11-28. The design and the open items of section 9 need the approval of the owner.

The owner decided on 2026-11-29 that a specification describes the permanent design, and not a temporary one. Thus this document has no configuration that is only for a first test.

## 1. Purpose

Without a runtime class, all sandboxes use the kernel of their node (`threat-model.md`, section 4.2).
An error in that kernel can let code of a sandbox get to the node.

Kata Containers starts each pod in a small virtual machine with its own kernel. Code that breaks the kernel of the virtual machine is still in the virtual machine.

Warren can already give a runtime class to a sandbox. This work makes Kata a tested and documented configuration, and corrects three weak points that the review found.

## 2. What exists

| Item | Where |
|---|---|
| The policy key `runtimeClassName`. It is also possible in `defaults`. | `policies.md`, section 4 |
| Warren copies the value to the pod. | `internal/kube/objects.go`, `buildPod` |
| The parser examines only the form of the name. | `internal/policy/policy.go`, `Validate` |
| One sentence about gVisor and Kata Containers. | `isolation.md`, section 2.3 |

No test starts a sandbox with a runtime class on a cluster. The kind cluster of `test/cluster/` cannot start a virtual machine.

## 3. Facts

Sources, all read on 2026-11-28:

- The repository `github.com/kata-containers/kata-containers`, branch `main`: `docs/Limitations.md`, `docs/design/architecture/networking.md`, `docs/design/architecture/storage.md`.
- `kata-containers.github.io/kata-containers/kata-deploy-runtimeclasses/`.
- `kubernetes.io/docs/concepts/containers/runtime-class/` and `kubernetes.io/docs/concepts/workloads/pods/user-namespaces/`.

| No. | Fact | Source |
|---|---|---|
| F1 | The program `kata-deploy` installs Kata on the nodes and makes RuntimeClass objects. | `kata-deploy-runtimeclasses` |
| F2 | For general use, the documentation recommends the class `kata-qemu-runtime-rs`. The default installation also has classes for Cloud Hypervisor and Dragonball. | Same |
| F3 | The class `kata-fc` (Firecracker) needs a devmapper snapshotter that the operator of the cluster configures. | Same |
| F4 | Kata connects the `veth` interface of the pod to a `tap` interface of the virtual machine with traffic control rules. The `veth` interface that the network plugin made stays on the host. | `networking.md` |
| F5 | Kata does not support the network of the host, and it does not support `subPath` in a volume mount. A privileged container is different from a usual one. | `Limitations.md` |
| F6 | With the block modes of `emptyDir`, Kata does not use `emptyDir.sizeLimit` as the size of the device. A pod with a small limit can exceed the limit with no data of its own. | `Limitations.md` |
| F7 | Without a block driver, Kata shares the files of a container with the virtual machine through `virtio-fs`. One daemon on the host does this for each virtual machine. | `storage.md` |
| F8 | If the RuntimeClass of a pod does not exist, or the node cannot use its handler, the pod gets the phase `Failed`. | `runtime-class` |
| F9 | A RuntimeClass can have a node selector and tolerations (`scheduling`). Kubernetes adds them to the pod. | Same |
| F10 | A RuntimeClass can have an `overhead`. Kubernetes adds it to the resources of the pod for the scheduler and for a ResourceQuota. | Same |
| F11 | The page about user namespaces applies to runtimes that use Linux namespaces. It names Kata as a runtime that uses virtual machines. | `user-namespaces` |

Results for warren:

1. A sandbox pod uses no host network, no `subPath`, and no privileged container (`buildPod`). F5 causes no conflict.
2. Inference from F4: the network plugin applies the network policies on the host side, as for a usual pod. A test on a cluster must make sure of this (section 6).
3. A policy with ephemeral storage has an `emptyDir` with a size limit for the home directory. F6 can stop such a pod. This depends on the Kata configuration of the cluster. The cluster check must show the result.
4. Because of F8, a wrong class name gives a pod that fails immediately. Refer to section 5.3.
5. Because of F11, the result of `userNamespace: true` together with a Kata class is not defined. Refer to section 5.4.
6. Because of F10, each sandbox uses more memory than its limit. A ResourceQuota for the sandbox namespace counts the overhead.

### 3.1 The cluster of the owner

The owner said on 2026-11-28 that the cluster is K3s on hardware with no hypervisor below it.
The owner gave the infrastructure repositories of the cluster as a reference. This section has only facts that the public repository `github.com/coderpunch/h3xinfra` shows, read on 2026-11-29. It has no addresses and no host names.

Other sources, read on 2026-11-28: `kata-containers.github.io/kata-containers/installation/`.

| No. | Fact | Source |
|---|---|---|
| K1 | Kata operates on hardware, or in a virtual machine that permits a second level of virtual machines. The CPU must have its virtualization function on in the firmware, and the device `/dev/kvm` must exist on each node. | Kata installation guide |
| K2 | The cluster already has Kata. A playbook installs a Kata release on selected nodes, with QEMU, `virtiofsd`, and the `runtime-rs` shim. It does not use `kata-deploy`. | `playbooks/01-k3s/kata-ci.yml` |
| K3 | The playbook makes one runtime of the container runtime with the name `kata-ci`. It is for the pods of the CI system. | Same |
| K4 | The Kata configuration of that runtime sets `emptydir_mode` to `block-plain`: an `emptyDir` is a disk image on the node. It also permits no pod annotation to change the virtual machine. | `playbooks/01-k3s/tasks/kata-ci.yml` |
| K5 | The network plugin is Cilium. | `playbooks/02-cilium` |
| K6 | The storage is Longhorn. | `playbooks/09-longhorn` |
| K7 | The cluster has IPv4 and IPv6. The pods get public IPv6 addresses. | `inventory/production/group_vars/all/network.yml` |

Results for this cluster:

1. Kata is possible, and it operates there at this time (K1, K2). The hypervisor is QEMU with the `runtime-rs` shim. This is the configuration that the Kata documentation recommends for general use (F2).
2. Do not use the runtime `kata-ci` for sandboxes. Because of K4, fact F6 applies to it. A sandbox has an `emptyDir` for `/tmp`, and a policy with ephemeral storage has a second one for the home directory. The data of the disk image counts for the `ephemeral-storage` limit of the pod, which is `2Gi` by default. Kubernetes can then stop a sandbox that wrote no data.
3. Thus the sandboxes get a runtime of their own with a Kata configuration that does not set a block mode for `emptyDir`, and a RuntimeClass object for it. This document uses the name `kata-sandbox` for the two. The Kata release on the nodes is the same: only the runtime entry and its configuration file are new. The work is in the infrastructure repository, not in warren. Section 5.7 gives the requirements.
4. A sandbox pod is not privileged, and it needs no container runtime of its own. The second configuration can thus be more strict than the configuration for the CI system.
5. Cilium applies standard NetworkPolicy objects. The test of the network plugin shows the result at each start of warren. Warren cannot see the policies that are Cilium objects (`threat-model.md`, section 4.3).
6. Longhorn makes a volume with a fixed size. Thus it enforces the size that `policies.md`, section 7.2, needs. Each policy must name the storage class, unless it is the default class of the cluster.
7. Because of K7, the flag `--egress-blocked-cidrs` must have the IPv6 network of the site. Without it, warren stops at its start, because the address of its own pod is not in a blocked network (`isolation.md`, section 5). It also stops each sandbox with the reason `public_address` (`isolation.md`, section 7).
8. If the sandbox namespace gets a network policy that warren did not make, for example a general policy of the cluster for each namespace, the flag `--accepted-network-policies` must name it (`isolation.md`, section 3.6). If not, warren starts no sandbox.
9. If the cluster has nodes with different processor types, the RuntimeClass object must select the nodes that have Kata (F9), and the image of warren must exist for the processor type of the node of warren. The release of specification 02 makes the image for two types.
10. The cluster of the owner can do the cluster check of section 6.2.

## 4. Requirements

| No. | Requirement |
|---|---|
| R1 | An administrator can run the sandboxes of one policy, of all policies, and of all templates of users in Kata microVMs. No new policy key is necessary. |
| R2 | The test of the network plugin proves each runtime class that a policy uses. A sandbox starts only when its class has the proof. |
| R7 | The sandboxes have a runtime class of their own. They do not share a runtime class with a different type of workload. |
| R3 | When Kubernetes cannot start a pod with the runtime class of its policy, the log of warren gives the cause, and warren does not start and delete pods with no end. |
| R4 | The cluster checks pass on a cluster with Kata, with a Kata class in `defaults`. |
| R5 | The documents give the requirements, the configuration, and the limits. |
| R6 | A policy file with no runtime class gives the same behaviour as before. |

## 5. Design

### 5.1 Configuration

No change of the policy file form. The three places for the value are:

```yaml
defaults:
  runtimeClassName: kata-sandbox   # all policies of the file

policies:
  - id: personal
    name: Personal sandbox
    scope: user
    runtimeClassName: kata-sandbox # one policy

templates:
  base:
    runtimeClassName: kata-sandbox # all templates of users (specification 06)
```

A user cannot change the value of `templates.base`. A template of a user then always starts in a microVM.

The name is the name of a RuntimeClass object of the cluster. With `kata-deploy`, a usual name is `kata-qemu-runtime-rs` (F2). The examples use the name of section 3.1.

Put the node selector and the tolerations of the Kata nodes into the RuntimeClass object (F9), and not into each policy. Put the overhead of a virtual machine there also (F10).

### 5.2 Test of the network plugin

At this time, the test pod gets the pull secrets, the node selector, and the tolerations of one policy (`internal/kube/canary.go`). It does not get the runtime class.
Thus the test shows the network isolation of a usual container, also when all sandboxes are microVMs.
A different runtime connects a pod to the network in a different way (F4). The proof for one runtime is not the proof for a different one.

Change: warren does the test one time for each different value of `runtimeClassName` in the policies. No value is also one value.

- The test pod of a class gets that `runtimeClassName`. It gets the pull secrets, the node selector, and the tolerations of one policy of that class, with the rule of this time.
- Warren keeps one result for each class, as it keeps one result at this time (`isolation.md`, section 4). The times are the same: each hour with a proof, each minute with no proof.
- The tests of two classes do not operate at the same time. One test pod must not be the cause of a failure of the other test.
- A sandbox starts only when the class of its policy has the proof. A request for a policy whose class has no proof gets the result that all requests get at this time when warren is not ready: the status 503, or the close code 1013.
- A class with no proof does not stop the sandboxes of a class that has the proof. If the Kata nodes do not operate, the policies with no Kata class continue.
- Warren is ready when one class or more has the proof. The readiness address gives the classes that have no proof, and the cause.
- A new class in a changed policy file has no proof at first. Its sandboxes start after its first test.
- The templates of users (specification 06) have the class of `templates.base`. That class is in the list also when no template exists.

### 5.3 A pod that fails immediately

At this time, `tryAcquire` deletes a pod with the phase `Failed` and starts a new one (`internal/kube/manager.go`, case `podTerminal`).
It writes no message of Kubernetes to the log, and it does not wait between two starts.
With a wrong class name, or on a node with no Kata, each request thus makes and deletes pods until its time limit. The user gets the status 503, and the log has no cause.

Changes:

1. Before warren deletes a pod with the phase `Failed`, it writes one log record with `status.reason` and `status.message` of the pod, the policy, and the runtime class.
2. Warren counts the pods of one sandbox that fail before they are ready, one after the other. After 2 such pods, it waits before the next start. The wait and its maximum are those of a sandbox that refuses its key (`badKey.backoff`).
3. In that wait, a request gets the status 502 with a text for the user, and the log names the policy.
4. A pod that becomes ready sets the count to zero.

The count is in the memory of warren, as the count of refused keys is.

### 5.4 User namespace together with a runtime class

`userNamespace: true` gives the pod `hostUsers: false`. The Kubernetes documentation does not define this for Kata (F11).

- Warren does not refuse the combination. A different runtime class, for example a second `runc` class, can support it.
- Warren writes one warning to its log when it reads a policy that has the two keys. The warning says that the cluster check did not prove the combination.
- If the Kubernetes API ignores `hostUsers`, the code of this time already deletes the pod and reports an error (`createObjects`).

### 5.5 Resources

- Kata makes the virtual machine with the CPU and the memory of the limits of the pod. A warren sandbox always has these limits (`policies.md`, section 6).
- The memory request of a policy is less than its limit by default. A virtual machine can use all the memory of its limit. With many microVMs, set the request near the limit, so that the scheduler puts on a node only the microVMs that the node has memory for.
- The start of a microVM takes more time than the start of a container. The time limits of warren (50 seconds for a request, `--start-timeout` for the pod) need no change. The metric `warren_sandbox_cold_start_seconds` shows the real time.

### 5.6 Chart

The chart of specification 02 needs no new value. The installation document gets one paragraph that refers to `isolation.md`.

### 5.7 The runtime for sandboxes

This section gives the requirements for the runtime that the sandboxes use. The administrator of the cluster makes it. Warren cannot examine most of these settings, thus the cluster check of section 6.2 must prove them.

| No. | Requirement | Cause |
|---|---|---|
| S1 | The runtime and its RuntimeClass object are only for sandboxes (R7). | A change for a different workload must not change the sandboxes of the users. |
| S2 | The Kata configuration sets no block mode for `emptyDir`. | F6. The size limits of `policies.md`, sections 6 and 7.3, must have their usual effect. |
| S3 | No pod annotation can change the virtual machine. | A sandbox is hostile. Warren sets no such annotation, and a different client of the Kubernetes API must not get more than the policy gives. |
| S4 | The configuration permits no privileged container and no device of the host. | A sandbox pod is never privileged (`isolation.md`, section 2). |
| S5 | The guest has no debug console, and no second level of virtual machines. | Less code that a sandbox can get to. |
| S6 | The RuntimeClass object selects the nodes that have the runtime (F9). | A pod on a node with no Kata fails (F8). |
| S7 | The RuntimeClass object has an overhead that a measurement gives, with a margin (F10). | The scheduler and the ResourceQuota of the sandbox namespace then count the real memory. |
| S8 | The memory overhead of S7 is in the sum that the ResourceQuota of the sandbox namespace permits. | `threat-model.md`, section 6, item 9. |

On the cluster of the owner, the runtime `kata-ci` already has the settings S3 and S5 (K4, and the same file). The runtime for sandboxes keeps them, and it is different in S2 and S4.

## 6. Tests

### 6.1 Unit tests

| Test | Package | What it shows |
|---|---|---|
| Policies with two classes and one policy with no class: warren does three tests, one after the other. Each test pod has its class. | `internal/kube` | R2 |
| The test of one class fails: a sandbox of that class does not start, and a sandbox of a different class starts. | `internal/kube` | R2 |
| A changed policy file adds a class: its sandboxes start only after its test. | `internal/kube` | R2 |
| The readiness address names the classes that have no proof. | `internal/kube`, `cmd/warren` | R2 |
| A policy file with no runtime class: one test, with the behaviour of this time. | `internal/kube` | R6 |
| A pod with the phase `Failed`: the log has the reason and the message one time. | `internal/kube` | R3 |
| Three pods that fail in sequence: the third start waits, and the request gets an error with no new pod. | `internal/kube` | R3 |
| After a pod that became ready, a failed pod does not cause a wait. | `internal/kube` | R3 |
| A policy with `userNamespace: true` and a runtime class is valid, and the log has one warning. | `internal/policy`, `cmd/warren` | Section 5.4 |

### 6.2 Cluster check with Kata

The kind cluster cannot do this check. It needs a cluster whose nodes can start virtual machines.

- `test/cluster/run.sh` gets the variable `RUNTIME_CLASS`. With a value, the script puts it into `defaults.runtimeClassName` of the policy file.
- The script copies its images into a kind cluster at this time. It gets a mode for a cluster that exists: the variable `KUBE_CONTEXT` selects the cluster, and `WARREN_IMAGE` is then an image in a registry that the cluster can get. The script uses two namespaces that have nothing else, and it removes them at its end.
- The three scripts `lifecycle.py`, `storage.py`, and `isolation.py` run with no other change.
- `isolation.py` gets one more check with `RUNTIME_CLASS`: the kernel version in the sandbox is different from the kernel version of the node.

The checks that matter most for Kata:

| Subject | Why |
|---|---|
| The network rules of `isolation.py` | Result 2 of section 3 is an inference. |
| A write to a persistent home directory, a stop, and a new start with the same files | The volume goes through `virtio-fs` (F7). The group of the files must be correct. |
| A policy with ephemeral storage and a small size: the sandbox operates for 30 minutes with no data, and Kubernetes stops it when it writes more than its size | S2 |
| A pod in the sandbox namespace with an annotation that asks for more memory for the virtual machine gets no more memory | S3 |
| The read-only root file system and the writes to `/tmp` | The security settings in the virtual machine |
| The memory limit: what occurs when a process uses more, and if the sandbox stays usable | The limit is the size of the virtual machine. The result can be different from a usual container. |
| A terminal WebSocket, the port proxy, and a file transfer of 64 MiB | The data path through the `tap` interface |
| The time of a cold start | Section 5.5 |

The check is manual. The CI does not have such a cluster. Record the Kata version, the class, the Kubernetes version, and the result in `isolation.md`.

## 7. Changes

| File | Change |
|---|---|
| `internal/kube/canary.go`, `internal/kube/manager.go` | One test and one result for each runtime class (section 5.2). The check of the class in the start of a sandbox. The readiness report. |
| `internal/kube/manager.go` | The log record and the count for pods that fail (section 5.3). |
| `internal/policy/policy.go` or `cmd/warren/main.go` | The warning of section 5.4. |
| `test/cluster/run.sh`, `isolation.py`, `README.md` | The variable `RUNTIME_CLASS` and the kernel check. |
| `docs/isolation.md`, section 2.3 | Refer to section 8. |
| `docs/threat-model.md`, section 4.2 | The row about an error of the kernel refers to the new section. |
| `docs/policies.md`, section 4 | The row of `runtimeClassName` refers to `isolation.md`. |

## 8. Documentation

`isolation.md`, section 2.3, becomes a full section "Runtime class and Kata Containers" with these parts:

1. What a microVM adds, and what it does not add. The network rules, the limits, and the rules for the response of a sandbox continue to be necessary.
2. Requirements of the cluster: nodes that can start virtual machines, an installation of Kata, and a RuntimeClass object.
3. Which class to use (F2), why Firecracker is not the first selection (F3), and the requirements for the runtime of the sandboxes (section 5.7).
4. The three places for the key (section 5.1).
5. Resources: the overhead (F10), the memory request, and the ResourceQuota.
6. Limits: the user namespace (section 5.4), ephemeral storage (F6), and the functions that the cluster check did not prove.
7. The versions and the result of the cluster check.

## 9. Open items

| No. | Item |
|---|---|
| O1 | Answered on 2026-11-28: K3s on hardware. Refer to section 3.1. |
| O2 | Decided on 2026-11-29: the sandboxes get a runtime and a RuntimeClass object of their own (R7, section 5.7). The hypervisor is QEMU with the `runtime-rs` shim, as the cluster has it. This document does not describe the use of the CI runtime for sandboxes. The change in the infrastructure repository is necessary before the cluster check. |
| O3 | Decided on 2026-11-29, from the rule of the owner for a permanent design: warren does one test for each runtime class (section 5.2). |
| O4 | Answered in part on 2026-11-29: the runtime `kata-ci` of the cluster has a block mode for `emptyDir`, thus F6 applies to it (section 3.1). Fact to get from the cluster check: the result with the second runtime. |
| O5 | Fact to get from the cluster check: if the default image and the default start command operate in a Kata virtual machine with no change. |
| O6 | Answered on 2026-11-28: fact K1 of section 3.1. |
| O7 | Answered on 2026-11-29: the storage is Longhorn (section 3.1). |
| O8 | Fact to get from the cluster check: with Cilium, a sandbox in the `internet` mode cannot connect to a pod, a node, or a service of the cluster, over IPv4 and over IPv6. `isolation.py` examines this. |

## 10. Acceptance

1. The unit tests of section 6.1 pass.
2. On a cluster with Kata, the three cluster checks pass with `RUNTIME_CLASS` set to the class for sandboxes, and the kernel check shows a different kernel.
3. On a cluster with no Kata, a policy with a Kata class gives one clear log record, an error for the user, and no sequence of pods with no end.
4. `isolation.md` has the new section with the versions of the check.
5. With no runtime class in the policy file, all tests of this time pass with no change.
