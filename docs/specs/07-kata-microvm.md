# Specification 07: sandboxes in Kata microVMs

Status: approved. The owner asked for this specification on 2026-11-28. Open items O1 to O3, O6, O7, and O17 of section 9 record the answers and the decisions of 2026-11-28 and 2026-11-29. The owner approved the design on 2026-12-04, with the recommended option of each open item of section 9 of that date (O9 to O16, and O19 to O22). Open items O4, O5, O8, and O18 are facts that a run must give. Open items O23 to O26 were found on 2026-12-05 during the implementation. The owner decided them on 2026-12-08: option (b) for O23 and O24, and option (a) for O25 and O26. Open items O27 and O28 were found after the implementation. The owner decided O27 on 2026-12-25: option (b). The owner decided O28 on 2026-12-26: option (b). The code uses these options.
The work is implemented: the code and the unit tests of sections 6.1 and 7, the cluster checks of sections 6.2, 6.4, and 6.5 in `test/cluster/`, the time of the check `runtimeclass` in the key `timeout-minutes` of `e2e.yml`, and the documents of section 8. The check `runtimeclass` of section 6.4 passed on 2026-12-25 in run 51797728508 of `e2e.yml` (acceptance item 3 of section 10). That run also gave the fact of O18. Kubernetes refused the pod whose RuntimeClass object does not exist. The pod whose handler is not on the node stayed in the phase `Pending`, with the event `FailedCreatePodSandBox`. No person and no workflow ran the cluster checks of section 6.2 on a cluster with Kata, and the inspections and the record of section 6.3 yet. `isolation.md`, section 2.3.9, has the record as an empty form. Thus acceptance items 2, 4, 6, 8, and 9 of section 10 need these runs.

The owner decided on 2026-11-29 that a specification describes the permanent design, and not a temporary one. Thus this document has no configuration that is only for a first test.

## 1. Purpose

Without a runtime class, all sandboxes use the kernel of their node (`threat-model.md`, section 4.2).
An error in that kernel can let code of a sandbox get to the node.

Kata Containers starts each pod in a small virtual machine with its own kernel. Code that breaks the kernel of the virtual machine is still in the virtual machine.
This document calls the virtual machine of a sandbox a microVM. The words "virtual machine" stay for the general sense.

Warren can already give a runtime class to a sandbox. This work makes Kata a tested and documented configuration.
It also corrects three faults that the review found (sections 5.2, 5.3, and 5.4).

## 2. What existed before this work

| Item | Where |
|---|---|
| The policy key `runtimeClassName`. It was also possible in `defaults`. | `policies.md`, section 4 |
| Warren copied the value to the pod. | `internal/kube/objects.go`, `buildPod` |
| The parser examined only the form of the name. | `internal/policy/policy.go`, `Policy.Validate` through `Spec.validate` |
| Two sentences. One of them named gVisor and Kata Containers. | `isolation.md`, section 2.3 |

This section describes warren before the work of this specification. In this document, the words "at this time" and "of this time" have the same meaning. Section 7 gives the changes. `isolation.md`, section 2.3, describes the result.

No test started a sandbox with a runtime class on a cluster. The kind cluster of `test/cluster/` had no installation of Kata.

## 3. Facts

Sources, read on 2026-11-28:

- The repository `github.com/kata-containers/kata-containers`, branch `main`: `docs/Limitations.md`, `docs/design/architecture/networking.md`, `docs/design/architecture/storage.md`.
- `kata-containers.github.io/kata-containers/kata-deploy-runtimeclasses/`.
- `kubernetes.io/docs/concepts/containers/runtime-class/` and `kubernetes.io/docs/concepts/workloads/pods/user-namespaces/`.

The files of the branch `main` have no version. The facts F1 to F7 are thus the facts of that date.

Sources, read on 2026-12-04:

- The repository `github.com/kata-containers/kata-containers`, release `4.4.0`: `docs/how-to/how-to-use-virtio-fs-with-kata.md`, `docs/how-to/how-to-use-seccomp-with-runtime-rs.md`, and `docs/how-to/how-to-set-sandbox-config-kata.md`.
- The same release: `docs/how-to/how-to-size-sandbox-overhead-runtime-rs.md`, `docs/how-to/privileged.md`, `docs/design/host-cgroups.md`, and `docs/design/architecture/storage.md`.
- The same release: the configuration file `src/runtime-rs/config/configuration-qemu-runtime-rs.toml.in`, with the default values of `src/runtime-rs/Makefile`.
- The same release: the configuration file `src/runtime/config/configuration-qemu.toml.in` of the Go shim, only for the key of S2.
- `kubernetes.io/docs/concepts/workloads/pods/pod-lifecycle/` and `kubernetes.io/docs/concepts/scheduling-eviction/pod-overhead/`.
- A second read of `kubernetes.io/docs/concepts/containers/runtime-class/` and of `kata-containers.github.io/kata-containers/kata-deploy-runtimeclasses/`.

| No. | Fact | Source |
|---|---|---|
| F1 | The program `kata-deploy` installs Kata on the nodes and makes RuntimeClass objects. | `kata-deploy-runtimeclasses` |
| F2 | For general use, the documentation recommends the class `kata-qemu-runtime-rs`. The default installation also has classes for Cloud Hypervisor and Dragonball. From Kata Containers 4.0, `runtime-rs` is the default runtime. | Same |
| F3 | The class `kata-fc` (Firecracker) needs a devmapper snapshotter that the operator of the cluster configures. | Same |
| F4 | Kata connects the `veth` interface of the pod to a `tap` interface of the virtual machine with traffic control rules. The `veth` interface that the network plugin made stays on the host. | `networking.md` |
| F5 | Kata does not support the network of the host, and it does not support `subPath` in a volume mount. A privileged container is different from a usual one. | `Limitations.md` |
| F6 | With the block modes of `emptyDir`, Kata does not use `emptyDir.sizeLimit` as the size of the device. A pod with a small limit can exceed the limit with no data of its own. | `Limitations.md` |
| F7 | Without a block driver, Kata shares the files of a container with the virtual machine through `virtio-fs`: the image, the volumes, the Secrets, and the ConfigMaps. One daemon (`virtiofsd`) on the host does this for each virtual machine. The release `4.4.0` says the same. | `storage.md`, `how-to-use-virtio-fs-with-kata.md` |
| F8 | The page names two faults: the RuntimeClass of a pod does not exist, or the node cannot use its handler. It says that the pod then gets the phase `Failed`, and that an event gives the message. This is a statement of the page, and not the result of a test. Refer to result 4. | `runtime-class` |
| F9 | A RuntimeClass can have a node selector and tolerations (`scheduling`). Kubernetes adds them to the pod. | Same |
| F10 | A RuntimeClass can have an `overhead`. Kubernetes adds it to the resources of the pod for the scheduler and for a ResourceQuota. The kubelet adds it to the limit of the pod cgroup: that limit is the sum of the container limits and the overhead. The kubelet also uses it for the eviction order. | Same, `pod-overhead` |
| F11 | The page about user namespaces applies to runtimes that use Linux namespaces. It names Kata as a runtime that uses virtual machines. | `user-namespaces` |
| F12 | Kubernetes adds the node selector and the tolerations of a RuntimeClass to the pod at admission. If the node selector conflicts with the node selector of the pod, Kubernetes rejects the pod. | `runtime-class` |
| F13 | The kubelet sets the pod condition `PodReadyToStartContainers` to `True` after it made the pod sandbox and configured its network. It pulls the images and starts the containers after that. The condition is `False` while the pod has no pod sandbox. | `pod-lifecycle` |
| F14 | The key `disable_guest_seccomp` of the Kata configuration has the default `true`. Kata then does not apply the seccomp profile of a container in the virtual machine. The pod annotation `io.katacontainers.config.runtime.disable_guest_seccomp` can change the value. | The configuration file, `how-to-set-sandbox-config-kata.md` |
| F15 | With QEMU, the seccomp filter of the hypervisor process is off by default. The key `seccomp_sandbox` turns it on. The documentation gives the value `on,obsolete=deny,elevateprivileges=deny,spawn=deny,resourcecontrol=deny`. | `how-to-use-seccomp-with-runtime-rs.md`, `kata-deploy-runtimeclasses` |
| F16 | With QEMU, `virtio-fs`, and no huge pages, the memory of each virtual machine is a file in `/dev/shm` of the node. The default size of `/dev/shm` is half of the memory of the node. When `/dev/shm` is full, a new virtual machine does not start, and a virtual machine that operates stops with the signal `SIGBUS`. The kubelet does not know the size of `/dev/shm`. | `how-to-use-virtio-fs-with-kata.md` |
| F17 | With the `runtime-rs` shim and QEMU, Kata sets the size of the virtual machine before its start (`static_sandbox_resource_mgmt`, default `true`). The memory is the memory limit of the pod plus the key `overhead_memory`. The number of processors is the CPU limit plus the key `overhead_vcpus`, rounded up, with a minimum of 1. The defaults of the two keys are 32 MiB and 0.2. Kata does not read the overhead of the RuntimeClass object. That overhead must be more than the two keys, because it also includes the Kata processes on the node. | `how-to-size-sandbox-overhead-runtime-rs.md`, the configuration file |
| F18 | With `sandbox_cgroup_only = true`, all Kata processes of a pod are in the cgroup of the pod. The limits of the pod plus the overhead then apply to them. With the value `false`, the Kata processes that are not processor threads of the virtual machine are in the cgroup `/kata_overhead`. Kata gives no limit to that cgroup. The build file of the release gives `true` for the QEMU configuration of `runtime-rs`. The general documents give `false` as the default. The pod annotation `io.katacontainers.config.runtime.sandbox_cgroup_only` can change the value. | `host-cgroups.md`, the configuration file, `how-to-set-sandbox-config-kata.md` |
| F19 | The key `enable_annotations` of the Kata configuration controls only the annotations for the hypervisor. Its default permits `default_memory`, `default_vcpus`, `kernel_params`, and two more names. No key of the Kata configuration controls the annotations for the runtime and for the agent. Examples are `io.katacontainers.config.runtime.disable_guest_seccomp` and `io.katacontainers.config.agent.kernel_modules`. The container runtime sends an annotation to Kata only when its keys `pod_annotations` and `container_annotations` permit the name. | `how-to-set-sandbox-config-kata.md`, the configuration file |
| F20 | Kata can make a privileged container. The page gives one control: the key `privileged_without_host_devices` of the container runtime. With it, a privileged container gets no device of the host. The page names no key that refuses a privileged container. | `privileged.md` |

Results for warren:

1. A sandbox pod uses no host network, no `subPath`, and no privileged container (`buildPod`). F5 causes no conflict.
2. Inference from F4: the network plugin applies the network policies on the host side, as for a usual pod. A test on a cluster must make sure of this (section 6).
3. Each sandbox has an `emptyDir` for `/tmp`. A policy with ephemeral storage has a second one, with a size limit, for the home directory. The test pod has two. With a block mode, F6 can stop each of these pods (result 2 of section 3.1). This depends on the Kata configuration of the cluster. The cluster check must show the result.
4. F8 is the statement of the documentation. A review of this specification on 2026-12-04 reported two different results, with no documentation page as the source:
   - The API server refuses the create request of a pod whose RuntimeClass object does not exist.
   - A pod on a node that does not have the handler stays in the phase `Pending`, with the event `FailedCreatePodSandBox`. `isolation.md`, section 2.2, records the same result for a node that cannot make a user namespace.

   Thus the real result is a fact to get (O18). The design is correct for each of the three results: a refused create request, a pod that stays `Pending`, and a pod with the phase `Failed`. Refer to sections 5.2.4, 5.2.7, and 5.3.
5. Because of F11, the result of `userNamespace: true` together with a Kata class is not defined. Refer to section 5.4.
6. A microVM uses more memory on its node than the limit of the sandbox (F17). With an overhead in the RuntimeClass object, Kubernetes counts and permits that memory (F10). A ResourceQuota for the sandbox namespace counts the overhead.
7. Because of F14, the setting `seccompProfile: RuntimeDefault` of a sandbox (`isolation.md`, section 2) has no effect in a Kata virtual machine with the default configuration. Refer to S9.
8. Because of F15, a runtime with the default configuration has no seccomp filter for the hypervisor process. Refer to S10.
9. Because of F16, the size of `/dev/shm` of a node is a limit for the memory of all microVMs of that node. One sandbox can then stop other sandboxes. Refer to section 5.5 and to S11.
10. Because of F7, a persistent home directory goes through `virtio-fs`. The Kata documentation does not say if the group that `fsGroup` sets stays correct there. Check C4 must show the result.
11. Because of F18, the limits of a sandbox apply to the Kata processes on the node only with `sandbox_cgroup_only = true`. Refer to S12.
12. Because of F19, the Kata key `enable_annotations` alone does not stop each annotation. Refer to S3.
13. Because of F20, no setting of the runtime refuses a privileged container. The Pod Security Standard of the sandbox namespace refuses it. Refer to S4.

### 3.1 The cluster of the owner

The owner said on 2026-11-28 that the cluster is K3s on hardware with no hypervisor below it.
The owner said on 2026-11-29 that the CI runners of the cluster already use Kata, with the runtime `kata-ci`. Refer to O17.
The owner gave the infrastructure repositories of the cluster as a reference. Apart from these two statements of the owner, this section has only facts that the public repository `github.com/coderpunch/h3xinfra` shows. The dates of the reads are 2026-11-29 and 2026-12-04. The section has no addresses and no host names.

Other sources, read on 2026-11-28: `kata-containers.github.io/kata-containers/installation/`.

In this document, a "runtime" is one runtime entry of the container runtime on a node, with its Kata configuration file.
A "runtime class", or a "class", is a RuntimeClass object of Kubernetes. Its handler is the name of a runtime.

| No. | Fact | Source |
|---|---|---|
| K1 | Kata operates on hardware, or in a virtual machine that permits a second level of virtual machines. The CPU must have its virtualization function on in the firmware, and the device `/dev/kvm` must exist on each node that has Kata pods. | Kata installation guide |
| K2 | The repository has a playbook that installs a Kata release on each node that the inventory selects, with QEMU, `virtiofsd`, and the `runtime-rs` shim. It does not use `kata-deploy`. The default selects no node, and the public inventory selects none. A document of the repository records a pod with the RuntimeClass `kata-ci` in operation on 2026-11-27. | `playbooks/01-k3s/kata-ci.yml`, `inventory/production/group_vars/k3s_cluster/main.yml`, `playbooks/02-cilium/KUBE-PROXY-REPLACEMENT.md` |
| K3 | The playbook adds one runtime entry with the name `kata-ci` to the container runtime. It is for the pods of the CI system. | `playbooks/01-k3s/kata-ci.yml` |
| K4 | The Kata configuration of that runtime sets `emptydir_mode` to `block-plain`: an `emptyDir` is a disk image on the node. It permits no annotation for the hypervisor (`enable_annotations = []`). It sets the seccomp filter of QEMU to the value of F15, and it turns the debug console off. It removes the function `vmx` from the processor of the guest. It does not set `disable_guest_seccomp`, `sandbox_cgroup_only`, `overhead_vcpus`, and `overhead_memory`. The entry of the container runtime sets `privileged_without_host_devices`. It sends no pod annotation and no container annotation to Kata (`pod_annotations = []`, `container_annotations = []`). | `playbooks/01-k3s/tasks/kata-ci.yml` |
| K5 | The network plugin is Cilium. | `playbooks/02-cilium` |
| K6 | The storage is Longhorn. | `playbooks/09-longhorn` |
| K7 | The cluster has IPv4 and IPv6. The pods get public IPv6 addresses. | `inventory/production/group_vars/all/network.yml` |
| K8 | Cilium replaces kube-proxy. Its socket load balancer applies only in the network namespace of the host (`socketLB.hostNamespaceOnly: true`). The repository gives the cause: with the full socket load balancer, a pod with the RuntimeClass `kata-ci` got to no Service address, and thus not to the DNS service. | `playbooks/02-cilium/cilium-values.yaml`, `playbooks/02-cilium/KUBE-PROXY-REPLACEMENT.md` |
| K9 | The Kata settings of K4 are in a drop-in file. The file is in the directory `config.d` next to the configuration file of the Kata release. The shim reads each file of that directory at each pod start. Thus each configuration file in the directory of the release gets these settings. | `playbooks/01-k3s/kata-ci.yml`, `playbooks/01-k3s/tasks/kata-ci.yml` |
| K10 | The repository has tasks for nodes of two processor types: `x86_64` and `aarch64`. The Kata playbook refuses a node that is not `x86_64`, and a node with no `/dev/kvm`. | `playbooks/00-prep/standup.yml`, `playbooks/01-k3s/tasks/kata-ci.yml` |
| K11 | With the default configuration, Cilium does not compare an `ipBlock` rule of a NetworkPolicy with the address of a pod or of a node of the cluster. The value `policyCIDRMatchMode` changes this. The repository does not set that value. | `docs.cilium.io/en/stable/network/kubernetes/policy/`, read on 2026-12-04. `playbooks/02-cilium/cilium-values.yaml` |

Results for this cluster:

1. Kata is possible on this cluster (K1, K2). By the statement of the owner of 2026-11-29, it operates there at this time for the CI runners. The hypervisor is QEMU with the `runtime-rs` shim. This is the configuration that the Kata documentation recommends for general use (F2). The repository gives the release `4.4.0` only as an example value. The cluster check records the release that the nodes have.
2. Do not use the runtime `kata-ci` for sandboxes. Because of K4, fact F6 applies to it. A sandbox has an `emptyDir` for `/tmp`, and a policy with ephemeral storage has a second one for the home directory. The data of the disk image counts for the `ephemeral-storage` limit of the pod, which is `2Gi` by default. Kubernetes can then stop a sandbox that wrote no data.
3. Thus the sandboxes get a runtime of their own, and a RuntimeClass object for it. The Kata configuration of that runtime sets no block mode for `emptyDir`. This document uses the name `kata-sandbox` for the two.
   - The Kata release on the nodes is the same. The new items are the runtime entry, and a configuration file in a directory of its own.
   - A configuration file in the directory of the release gets the drop-in file of `kata-ci`, and thus its block mode (K9).
   - The new directory needs its own copy of the other settings of K4. They are also in the drop-in file of `kata-ci`.
   - The work is in the infrastructure repository, not in warren. Section 5.7 gives the requirements.
4. A sandbox pod is not privileged, and it starts no containers in the sandbox. The configuration of the runtime for sandboxes can thus be more strict than the configuration for the CI system. Refer to S9.
5. Cilium applies standard NetworkPolicy objects. The test of the network plugin shows the result at each start of warren. Warren cannot see the policies that are Cilium objects (`threat-model.md`, section 4.3).
6. Longhorn makes a volume with a fixed size. Thus it enforces the size that `policies.md`, section 7.2, needs. Each policy must name the storage class, unless it is the default class of the cluster. The cluster check gets the class from the variable `STORAGE_CLASS` (section 6.2.1).
7. Because of K7, the flag `--egress-blocked-cidrs` must have the IPv6 network of the site.
   - Without it, a warren that can read its own pod stops at its start. The address of that pod is not in a blocked network (`isolation.md`, section 5).
   - A warren that cannot read its own pod writes a warning and continues. It then stops each sandbox with the reason `public_address` (`isolation.md`, section 7).
   - The cluster check gets the networks from the variable `EGRESS_BLOCKED_CIDRS`. The value is not in the repository.
8. The sandbox namespace can get a network policy that warren did not make. An example is a general policy of the cluster for each namespace. The flag `--accepted-network-policies` must then name it (`isolation.md`, section 3.6). If not, warren starts no sandbox. The policy must also not permit warren to connect to the test pod (section 5.2.9). The cluster check gets the names from the variable `ACCEPTED_NETWORK_POLICIES`.
9. The repository shows nodes of two processor types, and Kata only on `x86_64` nodes that the inventory selects (K2, K10). Thus the RuntimeClass object must select the nodes that have Kata (F9, S6). The image of warren must exist for the processor type of the node of warren. The release of specification 02 makes the image for two types.
10. The cluster of the owner can do the cluster checks of section 6.2 in the mode for a cluster that exists. Two conditions apply: the runtime for sandboxes exists (O2), and the operator gives the inputs of results 6 to 8. The owner approved the check on that cluster on 2026-12-04 (O9).
11. With Cilium as the replacement of kube-proxy, a Kata sandbox gets to the DNS service only with the setting of K8. The cluster of the owner has it.
    - The test of the network plugin does not show a fault of this setting. The test pod makes no DNS request, and warren connects to the address of the pod.
    - The check `alice can use the DNS of the cluster` of `isolation.py` shows the fault (row C3 of section 6.2.5).
    - Without the setting, the probes of `isolation.py` to a Service address get no connection for a wrong cause. Thus the DNS check must pass before these probes are a proof.
12. Because of K11, a `cidr` item of `allow` permits no pod of the cluster (`isolation.md`, section 3.5). A check that permits a pod uses the form with `namespace` and `podLabels`.

## 4. Requirements

| No. | Requirement |
|---|---|
| R1 | An administrator can run the sandboxes of one policy, of all policies, and of all user templates (specification 06) in Kata microVMs. No new policy key is necessary. |
| R2 | Warren does the test of the network plugin for each runtime class in use (section 5.2.1). The proof of a class is this: the cluster refuses connections to a pod of that class. A sandbox starts only when the class of its policy has the proof. A sandbox gets a request only when the class of its pod has the proof. The cluster checks prove the connections from a sandbox (section 5.2.8). |
| R3 | When Kubernetes cannot start a pod of a sandbox, the log of warren gives three items. The items are the cause that warren can read, the policy ID, and the runtime class. For one sandbox, warren makes a maximum of 2 start attempts that fail with no wait. After that, it makes a maximum of one attempt in each wait time (section 5.3). For a class whose test pod cannot start, warren starts no sandbox. It makes a maximum of one test pod in each retry wait (section 5.2.4). |
| R4 | The cluster checks pass on a cluster with Kata, with the class for sandboxes in `defaults`. The lines `SKIP` and `INFO` of section 6.2.4 are not failures. |
| R5 | The documents give the requirements, the configuration, and the limits. |
| R6 | Condition: the policy file has no runtime class, and no pod of warren has a runtime class. Warren then does one test of the network plugin, and the readiness has the replies of this time. The changes of section 5.3 apply to all sandboxes. Section 5.8 lists each change for such an installation. |
| R7 | The sandboxes have a runtime class of their own. They do not share a runtime class with a different type of workload. This is a requirement for the administrator of the cluster (section 5.7, S1). Warren cannot examine it. Inspection I1 of section 6.3 examines it. |
| R8 | On a cluster that exists, the cluster checks change no node. They make only namespaces of their own and objects in those namespaces. They use no key and no address that is in the repository (section 6.2.2). |

## 5. Design

### 5.1 Configuration

No change of the policy file form. The three places for the value are:

```yaml
defaults:
  runtimeClassName: kata-sandbox   # all file policies, and all user templates

policies:
  - id: personal
    name: Personal sandbox
    scope: user
    runtimeClassName: kata-sandbox # one policy

templates:
  base:
    runtimeClassName: kata-sandbox # all user templates (specification 06)
```

The class of the user templates is the value after the merge of `defaults` and then `templates.base` (specification 06, section 4).
Thus a value in `defaults` also applies to the user templates, unless `templates.base` has a different value.
A user cannot change the class. With a Kata class there, a user template always starts in a microVM.

The name is the name of the RuntimeClass object for sandboxes (R7, section 5.7). The examples use the name of section 3.1.

- Do not give a general class of `kata-deploy` to a policy, for example `kata-qemu-runtime-rs`. F2 shows only which hypervisor and which shim to select.
- Other workloads use such a class, and its default configuration permits annotations for the hypervisor (F19). It does not obey S1 and S3.
- On a cluster with `kata-deploy`, make a second runtime and a second RuntimeClass object with the settings of section 5.7.

Put the node selector and the tolerations of the Kata nodes into the RuntimeClass object (F9), and not into each policy. Put the overhead of a microVM there also (F10, S7).

A change of the value applies to the pods that start after the change (`policies.md`, section 11).
A pod that operates keeps its class, also when the policy file gives a different class. Warren cannot know which of two classes is the stronger one.
A restart operation moves one sandbox to the new class. The maximum lifetime of specification 04 gives a time limit to the pods of the previous class.
After its start and after each change of the policies, warren writes warnings for each policy whose pods operate with a different class.
The new function `reportClasses` in `internal/kube/reaper.go` writes the records. It uses the rule of `reportVolumes`: one time for each value of `policiesSince()`. Refer to O15.

- The record has the level `warn` and the message `sandboxes operate with a different runtime class than their policy`.
- Its fields are `template`, `pod_class`, `policy_class`, and `sandboxes`. The values are the policy ID, the class of the pods, the class of the policy, and the number of the pods.
- Warren writes one record for each pair of a policy ID and a class of its pods. An empty value is the class "no value".
- The function counts the pods of the cache that are not in deletion. It counts a pod only when `Lookup` gives the status usable, blocked, or held for its policy ID. For a held template, the class of the policy is the class of the base policy (specification 06, section 7.3).
- A pod whose class is not a valid name of a Kubernetes object (DNS-1123 subdomain) gives no record (section 5.2.1).
- The records are in the order of the policy IDs, and then in the order of the classes of the pods.

### 5.2 Test of the network plugin

At this time, the test pod gets the pull secrets, the node selector, and the tolerations of one policy (`internal/kube/canary.go`). It does not get the runtime class.
Thus the test shows the network isolation of a usual container, also when all sandboxes are microVMs.
A different runtime connects a pod to the network in a different way (F4). The proof for one runtime is not the proof for a different one.

Change: warren does the test one time for each runtime class in use. No value is also one class. This document calls it the class "no value".

#### 5.2.1 The classes in use

The list of the classes has these values:

- The value `runtimeClassName` of each file policy, after the merge with `defaults`.
- The class of the user templates (section 5.1), when the function of specification 06 is on (`templates.enabled`). It is in the list also when no user template exists. With the function off, it is not in the list.
- The value `spec.runtimeClassName` of each pod of warren in the pod cache. This includes a pod that a previous version of warren made.

A pod keeps its class when its policy gets a different class (section 5.1). Thus the list has the classes of the policies and the classes of the pods.

- New function: `func (m *Manager) classList() []string` in `canary.go`. The class "no value" is in the list when a file policy, the base policy of the user templates, or a pod of the cache has no runtime class. It is then the first class, and the names follow in sorted order.
- Thus, when each policy and each pod has a runtime class, the list has no class "no value". `/readyz` then has no line for it, and the metrics have no series with an empty label. A policy file has one policy or more, thus the list always has one class or more. If no source gives a value, the list has only the class "no value".
- A value that is not a valid name of a Kubernetes object (DNS-1123 subdomain) is not in the list. The API server and `Policy.Validate` refuse such a name. This check is a second protection, because the name goes into the log, into `/readyz`, and into the label of the metric.
- The policy source gets the optional method `RuntimeClasses() []string`. The interface `Policies` of `internal/kube` does not change: `classList` finds the method with a type assertion, as `buildCanary` finds `List` at this time.
- `policy.Store` implements the method with the classes of all file policies.
- `template.Source` (specification 06, section 7.3) implements it with the same classes. With the function on, it adds the class of the base policy.
- The base policy is the policy of `defaults` and `templates.base` with no data of a user: `Rules.Base` of specification 06, section 7.2.
- `template.Source` also gets the method `Base() (policy.Policy, bool)`. It returns the base policy and `true` with the function on. `policy.Store` does not have this method.
- `Base` calls `Rules.Base` with the ID `templates.base`, with the rules of `Source.Rules()`. It returns `false` when `Source.Rules()` returns `false`. Thus the base policy has that ID in the log records of section 5.4.
- A user template has the class of the base policy (specification 06, section 7.2). Thus a user template adds no class to the list.
- Warren reads the switch `templates.enabled` only at its start (specification 06, section 4.1). Thus this source of the list does not change while warren operates.
- Warren keeps the result of a class while the class is in the list. Warren compares the list with its records at each run of the reaper (each 30 seconds) and before each selection of a test (section 5.2.4). When a class is not in the list at such a time, warren removes its result. A class that comes back after that has no proof. A class that goes out of the list and comes back between two such times keeps its result. The readiness report and the metrics always use the current list.

#### 5.2.2 One result for each class

Warren keeps one record for each class. The map `classes map[string]*classState` in the `Manager` replaces the fields `enforcement` and `testProblem`. A new mutex `classMu` protects the map. It also protects the field `proof` of the `Manager`: the network policies of the last test with the proof (section 5.2.9). That field is one value for all classes.

| Field | Content |
|---|---|
| `result` | `enforcementUnknown`, `enforcementProven`, or `enforcementAbsent`. The meaning is the meaning of this time. |
| `problem` | The cause for which the last test had no result. It is empty after a test with a result. The readiness report uses it. Warren replaces each line feed in the text with a space. |
| `resultAt` | The time of the last test with a result. A metric uses it (section 5.2.6). |
| `due` | The time of the next test (section 5.2.4). |
| `misses` | The number of tests in sequence in which the test pod did not start. Section 5.2.4 gives the three results that count. |
| `logged`, `loggedAt` | The last problem text that warren wrote to its log for this class, and the time of that record. |

- Each class has the results of the table in `isolation.md`, section 4. A test that is not possible keeps the result of the previous test of that class.
- A test in which a network policy possibly permitted warren has no result. It also keeps the result of the previous test (section 5.2.9).
- The result "the cluster does not apply network policies" (`errNotEnforced`) changes only the class of its test. That test used the data path of one runtime (F4).
- After that result, the next test of each other class that has the proof is due immediately. This applies also when the class of the test went out of the list during the test. A different class keeps its proof until its own test ends. A class with no proof keeps the time of its next test. Thus two classes with no proof do not do their tests one after the other with no pause. This is a change of the rule of 2026-12-04: refer to O26.
- Thus a network plugin that stopped takes the proof from each class after one test for each class, and not after one hour. This applies only while no network policy of the sandbox namespace can permit warren (section 5.2.9).
- With the flag `--skip-network-policy-test`, warren makes no test pod, and each class has the proof at once. This is the only exception to R2.
- New function: `func (m *Manager) classProven(class string) bool`. With the skip flag, it returns true for each value.

#### 5.2.3 The test pod of a class

- `checkEnforcement`, `examineEnforcement`, and `buildCanary` get the parameter `class string`.
- The test pod of a named class has that value in `spec.runtimeClassName`. The test pod of the class "no value" has no such field.
- The test pod gets the pull secrets, the node selector, and the tolerations of one policy of its class. The rule of this time selects the policy: the image of the flag `--sandbox-image`, then the smallest node selector, then the first ID.
- The policies for this rule are the policies of `List`. For a named class, the base policy of `Base` (section 5.2.1) is also a policy for this rule when its class and image match. It comes after each other policy in the order of the IDs. Thus the rule selects the base policy only when its node selector has fewer entries than the node selector of each policy of `List` with the class and the image. An empty image counts as the image of the flag. For the class "no value", the base policy is a policy for this rule only in one condition (see below).
- `List` also has the usable and the blocked user templates (specification 06, section 7.3). A user template has the class and the three settings of the base policy. Thus a user template with the image of the flag, or with no image, can be the policy that the rule selects, also before a file policy of the same class. The test pod then gets the three settings of the base policy. This part of the rule is the rule of this time. Thus it does not change the test pod of the class "no value" (R6).
- For the class "no value", the base policy is a policy for this rule only when the list of the classes (section 5.2.1) also has a named class. The function `namedClassInUse` in `canary.go` examines this: the last class of `classList` has a name. The named class can come from the policy file or from a pod of the cache. The rule of selection is then the rule of a named class: the base policy comes after each policy of `List`, and it wins only with a node selector that has fewer entries. Refer to O24.
- Example: each file policy has a named class, `defaults` and `templates.base` give no class, and the sandbox nodes need the node selector and the tolerations of `defaults` and `templates.base`. The class "no value" is then in the list only because of the base policy. Its test pod gets the three settings of the base policy, and it can start on the sandbox nodes.
- With no named class in the list, the test pod of the class "no value" gets the settings of a policy of `List`, or none, as at this time. Thus with no runtime class, the base policy does not change the test pod (R6).
- The test pod of the class "no value" can change when the first named class comes into the list, for example after a change of the policy file. The next test of the class "no value" then uses the new settings.
- A user cannot set the three settings. Each user template has the three settings of the base policy (specification 06, section 4).
- A named class can be a class that only the user templates have. Its test pod then gets the three settings of `defaults` and `templates.base`, also when no user template exists.
- If no policy of the class has that image, and the base policy is not a policy for this rule or does not match, the test pod gets none of the three settings. This is also the case for a class that only pods have.
- Such a test pod can start on a wrong node. Thus the node selector and the tolerations of the Kata nodes must be in the RuntimeClass object (section 5.1, S6).
- The test pod of a named class has a memory request that is equal to its memory limit (`512Mi`). Thus it obeys the policy rule of section 5.5.
- The test pod of the class "no value" keeps the request of this time (`128Mi`). All other resource values of the test pod stay.
- For a named class, the error text for a test pod that does not become ready starts with `the test pod of the runtime class <name> did not become ready.` in place of `the test pod did not become ready.`. The text that tells what to examine then ends with ` and the runtime class <name>`. For the class "no value", the text is the text of this time.
- Each log record of the test has the field `runtime_class`. The value is empty for the class "no value".

#### 5.2.4 The sequence of the tests

- In one process, the tests of two classes do not operate at the same time. One test pod must not be the cause of a failure of a different test, for example through a ResourceQuota.
- A second warren process can do its tests at the same time, for example during a rollout (`isolation.md`, section 4).
- Each class has the time `due`:

| Event | New value of `due` |
|---|---|
| The class comes into the list. | The time when warren adds the class to its records (section 5.2.1) |
| A test of the class ends, and the class then has the proof. | The end of the test plus `CanaryInterval` (one hour). Exception: 15 times `CanaryRetry` (15 minutes) after a test in which a network policy possibly permitted warren (section 5.2.9). A shorter `CanaryInterval` stays. |
| A test of the class ends, and the class then has no proof. | The end of the test plus the retry wait |
| A test of a different class ends with `errNotEnforced`, and the class has the proof. | The time of the event |

- The retry wait is `CanaryRetry` (one minute), as at this time.
- Exception: the test pod did not start. This means one of three results:
  - Kubernetes refused the create request with the status 403 or 422 (`apierrors.IsForbidden`, `apierrors.IsInvalid`), as for event A of section 5.3. A different error of the create request is not such a result. Examples are a connection error, a time limit, and the status 429 or 500. That test is only not possible.
  - The pod did not become ready in `canaryStartTimeout`.
  - The pod stopped before it was ready (`podTerminal`, with the error text `the test pod stopped`).
- These are the three rows of the table in section 5.2.7. A test pod that stops after it was ready is not such a result.
- The retry wait then becomes 2 times longer with each such test in sequence: 1, 2, 4, and 8 minutes. The maximum is 15 minutes. The field `misses` has the number of these tests.
- A test with a different result sets `misses` to zero.
- `dueClass` selects the class with the oldest value of `due` that is not in the future. `enforcementStep` calls it in each pass of the loop `runEnforcementTests`. For two equal values, the order of section 5.2.1 applies.
- If no class is due, the loop waits until the next value of `due`, with a maximum of `ReapInterval` (30 seconds). Thus a new class of a changed policy file gets its first test a short time after the change.
- A new class is due at the time when warren adds it to its records (section 5.2.1). A class whose test failed comes before the new class only when its retry time is before that time. Thus each class whose test pod cannot start adds a maximum of one test time to the first test of each other class.
- One test takes a maximum of `canaryMaxTime` (7 minutes). A test with a correct result usually takes less than one minute.
- Warren writes the warning `warren cannot test if the cluster applies network policies` for a class only in two conditions: the problem text is different from `logged`, or one hour passed since `loggedAt`.
- Before the comparison, warren replaces the name of the test pod in the text with `warren-canary`. That name has a random part.
- The warning has the level ERROR when the last test with the proof had the same network policies that can permit warren (section 5.2.9).
- The error record of this time for the result of step 2 of the test does not change. The record for the result of step 4 gets a longer text (section 5.2.9).

#### 5.2.5 The class that a request needs

The code of this time calls `m.Ready()` in six places, and the reaper reads the result of the test in one place. Each place gets a rule.
The new function `readyFor(class string) bool` is true when condition 1 of section 5.2.6 is true and `classProven(class)` is true.

| Place | Class | Result with no proof |
|---|---|---|
| `Acquire`, the check at the start of each step | The class of the pod, when the cache has a pod of the sandbox that is not in deletion and did not stop. If not, the class of the policy. | `backend.ErrNotReady` |
| `tryAcquire`, the check before it gives the lease | The class of the pod | `backend.ErrNotReady` |
| `start` | The class of the policy | `backend.ErrNotReady` |
| `startBy` (the start operation of the management API) | The class of the policy. The check comes before the delete of a failed pod. | `backend.ErrNotReady` |
| `Restart` | The class of the policy. The check comes before the delete of the pod. A restart must not stop a sandbox whose class has no proof. The check of the wait of section 5.3 also comes before the delete of the pod, after this check (section 5.3, item 10, O23). | `backend.ErrNotReady` |
| `Reap`, the stop of a pod of a previous version (reason `no_network_policy`) | The class of each pod that a previous version of warren made. Warren examines the class for each such pod. | Warren does not stop that pod with the reason `no_network_policy`. |
| `Run`, the log record `sandbox backend ready` | None. It uses `Ready()` (section 5.2.6). | |
| `Stop` and `clear` (stop, delete, and reset) | None. They need only `Synced()`, as at this time. | |

- The class of a pod is `pod.Spec.RuntimeClassName`. The class of a policy is `pol.RuntimeClassName`.
- For `startBy` and `Restart`, the policy of a request is in the source when `Lookup` gives the status usable, blocked, or held. For a held template, `Lookup` gives the base policy (specification 06, section 7.3), thus the class of the base policy applies. For the statuses in deletion, not known, and absent, no class of a policy applies. The management API refuses a held template, a template in deletion, and a template that is not known before it calls `startBy` or `Restart`.
- For `Acquire`, the policy is in the source when `Get` gives it: a file policy, a usable template, or a blocked template. `start` examines the status of `Lookup` before `readyFor` (specification 06, sections 7.3 and 7.5). It refuses a held template with `backend.ErrNotReady`, and each status other than usable with its error. Thus `readyFor` in `start` always has the class of a usable policy.
- After the work of specification 06, `startBy` and `Restart` read the policy with `Lookup` (specification 06, section 7.5). The sequence is then: `Lookup`, the check `readyFor` with the class of that policy, and then the check for a blocked template.
- Thus a sandbox that operates with the class of a previous policy file continues while the class of its pod has the proof. Only a new start needs the proof of the new class.
- If the policy of a request is not in the source, no class of a policy applies. The check then uses `Ready()` (section 5.2.6), as at this time. This is a change of the rule of 2026-12-04: refer to O25. This applies also when the sandbox has a pod. Exception: a step of `Acquire` for a sandbox with a pod that is not in deletion and did not stop uses the class of that pod (first row of the table).
- If warren is ready, `start` then returns its error of this time. With only the class "no value", `Ready()` is the readiness of this time. Thus the reply does not change (R6).
- Thus, when warren is ready, the sandbox is not in the wait of section 5.3, and `restartRefusal` gives no error, `Restart` of a sandbox whose policy is not in the source stops the pod and then returns the error of `start`, as at this time. The rule of the `Restart` row applies to a policy that is in the source.
- `backend.ErrNotReady` gives the replies of this time (`isolation.md`, section 4). An HTTP request gets the status 503 with `Retry-After: 5`. A WebSocket gets the close code 1013. The management API gives the status 503. Refer to O12.
- A request that waits for a start gets the same result as a new request, as at this time.
- Warren does not refuse `GET /openapi.json`, as at this time.

#### 5.2.6 Readiness and the readiness address

This section is the one definition of "ready" for more than one runtime class. Specification 02, section 4.6, and specification 06 refer to it.

Warren is ready when these two conditions are true:

1. Each case of `NotReadyReason` that comes before the proof of a class is true. The cache is complete, also the template cache of specification 06, section 7.6. The sandbox namespace has its policy. Warren examined the other network policies of the namespace.
   - The code of this time has four such cases. The second case is the case of specification 06, section 7.6: with the function on, the template cache is complete.
   - This work keeps each of them with its text.
2. One class or more of the list has the proof.

- A class with no proof does not stop the sandboxes of a class that has the proof. If the Kata nodes do not operate, the policies with no Kata class continue.
- A new class in a changed policy file has no proof at first. It does not make warren not ready. Its sandboxes start after its first test.
- Result for a rollout: a new warren process has no proof for each class. It becomes ready after the first class has the proof. Kubernetes then stops the old pod (specification 02, section 4.6).
- From that time, a request for a class with no proof gets the status 503 or the close code 1013. This continues until the first test of that class ends. The clients try again (`protocol.md`, section 4.2.3).
- The order of section 5.2.4 keeps this time short. It is one test for each class, and a maximum of 7 minutes for each class before it whose test pod cannot start. Refer to O14.

Functions:

- `Ready()` and `NotReadyReason()` keep their names. They use the two conditions above.
- New: `func (m *Manager) Readiness() (ready bool, lines []string)`. It returns the lines of the table below. A line in the result has no line feed.
- When condition 1 is not true, `Readiness()` returns `false` and one line: the text of the first case of condition 1 that is not true.
- `Ready()` returns the first value of `Readiness()`.
- `NotReadyReason()` returns an empty text when warren is ready. If not, it returns the lines of `Readiness()` with one line feed between two lines and no line feed at the end.
- With only the class "no value", the text of `NotReadyReason()` is the text of this time, with two exceptions. Each line feed in a cause of condition 1 and in a problem text becomes a space (E3 of section 5.8). The text for the result "not applied" can also have a problem text (E8).
- The handler of `/readyz` in `cmd/warren/main.go` is a closure in `run` at this time. It becomes the function `readyzHandler`, so that a unit test can call it.

`GET /readyz` on the admin port:

| Condition | Status | Body |
|---|---|---|
| Warren stops. | 503 | `warren stops`, as at this time |
| Condition 1 is not true. This includes the condition of specification 06, section 7.6. | 503 | The text of that condition |
| No class has the proof. | 503 | One line for each class of the list |
| One class or more has the proof. | 200 | The line `ok`, and then one line for each class that has no proof, or whose last test had no result |

The line of a class (`classReport`):

- The proof, and no problem text: the class has no line.
- The proof, and a problem text: `the last test of the network policies had no result: ` and that text. The class keeps its proof, but a new warren process does not have it. Without the line, the administrator finds the problem only after the next new start.
- Result "not applied": `the cluster does not apply network policies`. If the class has a problem text, the line continues with `. The last test had no result: ` and that text.
- No result: `the test of the network policies is not complete`. If the class has a problem text, the line continues with `: ` and that text.
- For a named class, the line then has the text ` (runtime class <name>)`.

The rule for a problem text applies to each cause of a test with no result. With the flag `--skip-network-policy-test`, no class has a line.

The lines are in the order of section 5.2.1. `readyzHandler` writes each line of `Readiness()` with a line feed at its end. With only the class "no value", the replies are thus the replies of this time, with the exceptions E3 and E8 of section 5.8.

New metric: the gauge `warren_network_test_proven{runtime_class}` in `internal/metrics/metrics.go`.

- The value is 1 for a class that has the proof, and 0 for a class that has none. The label is empty for the class "no value".
- With one class or more that has the proof, `/readyz` has the status 200. Thus an alert for a class with no proof must use this metric.

New metric: the gauge `warren_network_test_last_result_timestamp_seconds{runtime_class}` in the same file.

- The value is the time of the last test of the class with a result (`resultAt`), in seconds since 1970. A class with no such test has no series. With the flag `--skip-network-policy-test`, the metric has no series.
- While its tests have no result, a class with the proof keeps the proof, and the first metric keeps the value 1. Thus an alert for this condition must use the second metric.
- A class with the proof gets a test each hour. Thus a time that is older than 2 hours shows that the tests have no result.

#### 5.2.7 A class whose test pod cannot start

A class name with no RuntimeClass object, and a class whose handler a node does not have, are faults of the configuration.
The test pod of the class has the fault first. Thus the class gets no proof, no sandbox pod of the class starts, and section 5.3 does not apply.

| Result of Kubernetes (result 4 of section 3) | Result of the test | Problem text |
|---|---|---|
| Kubernetes refuses the create request of the test pod. | The test is not possible. | `make the test pod: ` and the message of the Kubernetes API, as at this time |
| The test pod has a node, and the node does not make the pod sandbox. The pod stays in the phase `Pending`. | The test is not possible after `canaryStartTimeout` (4 minutes). | The text of this time, and the new text of `canaryProblem` below |
| The test pod gets the phase `Failed`. | The test is not possible. | `the test pod stopped`, with `status.reason` as at this time, and then `status.message` |

Changes of `canaryProblem`:

- New case, after the two cases of this time: the pod has a value in `spec.nodeName`, the pod did not stop (`podTerminal` is false), and its condition `PodReadyToStartContainers` has the status `False` (F13).
- The kubelet destroys the pod sandbox of a pod that stopped, and the condition then has the status `False`. Thus a pod that stopped does not get the text of the new case.
- The text of that case is the format ` The node %s did not make the pod sandbox. Examine the handler of the runtime class on that node. For the cause: kubectl -n %s get events --field-selector reason=FailedCreatePodSandBox.`
- The text starts with one space, as the two texts of this time. The two values are `spec.nodeName` and the namespace of the pod.
- This document calls the last part of the text, from `kubectl` to `FailedCreatePodSandBox`, the command of section 5.2.7.
- A pod with no such condition gets the text of this time. An older Kubernetes version does not set the condition.
- For a pod that stopped and has a value in `status.message`, the text ends with ` The message of Kubernetes: ` and that value. The value has a maximum of 256 bytes. Warren cuts it at the start of a character. It comes after each other part of the text of `canaryProblem`.

Warren does not read the events of Kubernetes, and its service account gets no permission for them. Refer to O11.

What each party gets:

- A user gets the status 503, or the close code 1013 (section 5.2.5).
- The administrator gets the line of the class in the body of `/readyz`, and the value 0 of the metric (section 5.2.6). The log has the records of section 5.2.4.
- A class that had the proof before the fault keeps it, and the first metric keeps the value 1. The line in the body of `/readyz` and the second metric then show the fault. The next test of such a class comes one hour after the last test (section 5.2.4). The line stays until that test.
- The cluster gets one test pod for each test. After 5 such tests in sequence, this is a maximum of one test pod in each 15 minutes for that class.
- Warren deletes each test pod. Kubernetes stops a test pod after 900 seconds if warren does not delete it, as at this time.

The longer retry wait also applies to a fault that goes away. Examples are a ResourceQuota that is full at the start of warren, and nodes that start again. A third example is an image that is not available for some minutes.

- After the administrator corrects the fault, a class with no proof gets it at the next test. That test comes after a maximum of 15 minutes.
- A new start of warren (`kubectl rollout restart`) does the test immediately.
- Until that test, the users of the class get the status 503 or the close code 1013. If the class is the only class of the list, warren is not ready in that time (section 5.2.6).
- At this time, the maximum is 1 minute. Change E1 of section 5.8 gives this result for an installation with no runtime class.

#### 5.2.8 What the test of a class proves

- The test of a class examines connections to a pod of that class, on one node. It does not examine connections from a pod. This is the limit of this time (`isolation.md`, section 4).
- With Kata, the two directions use the same `veth` interface on the host (F4). Result 2 of section 3 is thus an inference for the connections from a microVM.
- The cluster checks prove that direction. Row C3 of section 6.2.5 sends each probe of `isolation.py` from a sandbox of the class.
- Warren gets no test for that direction. Such a test needs a control step: the test pod must first get a connection to a destination in the cluster.
- The control step needs a rule that permits connections from a pod of the sandbox namespace to that destination. Each such rule makes the isolation of the sandbox namespace weaker.
- Without the control step, a destination that does not answer has the same result as a refused connection. That is not a proof.
- Thus the rules of section 6.2 tell when to do the cluster checks again. Refer to O19.

#### 5.2.9 A network policy that permits warren

Network policies only add permissions. On a correct cluster, a NetworkPolicy object of a different owner can thus permit the connections of step 4 of the test (`isolation.md`, section 4).
One example is a policy that a platform puts into each namespace. A policy that the flag `--accepted-network-policies` names can also do this. Refer to O27.

- Such a test has no result. The result of the previous test stays, thus the sandboxes that operate continue.
- With no previous result, the class has no proof, and its sandboxes do not start. This applies to three cases: a new start of warren, a new class of a changed policy file, and a class that comes back into the list.
- Warren gives the names of the policies in its warning and in the readiness report (sections 5.2.4 and 5.2.6). The text has a maximum of 5 names in sorted order, and it tells how to correct the policies. It also says that the cluster possibly does not apply network policies.
- Only successful connections ask the question. Refused connections stay a full proof, also with such a policy in the namespace.

The new file `internal/kube/permit.go` has the code. The method `permittedBy` of `canaryConnection` decides if one policy can permit warren. All conditions of this table must be true:

| Part of the policy | Condition |
|---|---|
| The object | Each NetworkPolicy object of the sandbox namespace. The name, the labels, the owner, the flag `--accepted-network-policies`, and the policy types are not important. Some network plugins apply an ingress rule also without the type `Ingress`. |
| `podSelector` | It selects the test pod with the labels that the pod has in the cluster. An admission webhook can add a label. |
| `ports` of an ingress rule | They include the TCP port of the test pod: no item, an item with no port, the number of the port, or a range with `endPort`. An item with no protocol is a TCP port. |
| `from` of the same rule | It has no item, or one item can include warren. |

An item of `from` can include warren in these conditions:

- A `podSelector` with no `namespaceSelector`: never. The item has only pods of the sandbox namespace, and warren is not in that namespace.
- A `namespaceSelector`: it matches the labels of the namespace of warren, and the `podSelector` of the item matches the labels of the pod of warren. If warren is not a pod of the cluster, the answer is no.
- Warren reads its Namespace object and its pod after each list request for the policies (`read`), with the permissions of `isolation.md`, section 9. The labels can change at each time. Refer to O28.
- If one of these reads fails, warren knows only some labels: the label `kubernetes.io/metadata.name` of its namespace, or the labels of the flag `--warren-pod-labels` of its pod. A requirement on a different label then counts as a match, and the text of the test gives the error of the read. This also applies when a read fails at only one of the two times of a test.
- An `ipBlock`: the network has the address from which warren connects to the test pod, or an address of the flag `--ingress-cidrs`. No `except` item must contain that complete address or network.
- Warren gets its address from a UDP socket that is connected to the address of the test pod (`sourceAddress`). That operation sends no packet.

A policy that warren cannot exclude counts as a policy that can permit warren. The result "not applied" stops all sandboxes of the class. Thus the connections must have no other cause that warren can see:

- A selector for a label that warren does not know, because warren could not read its namespace or its pod.
- A selector for a label that the network plugin adds itself (`pluginLabels`). This applies to the `podSelector` of the policy and to an item of `from`. Calico, Cilium, and Antrea have such labels, for example `projectcalico.org/name`. The objects of the Kubernetes API do not have them. Calico also gives a pod the labels of its namespace with the prefix `pcns.`, and the labels of its service account with the prefix `pcsa.`.
- The name of a TCP port. The test pod has no port with a name, but some network plugins then permit the number of a different pod, or all ports.
- The TCP ports 15008 and 4143. On such a port, the proxy of a service mesh gets the connections for all ports of a pod.
- A selector, or a network, that warren cannot read. An `except` item that warren cannot read excludes nothing.
- Each `ipBlock`, when warren cannot find its address.

The search (`permitSearch`) in `checkEnforcement`:

- Warren lists the policies before it deletes the policy of the test pod, and again after the last successful connection. It uses the two lists, because a network plugin applies a change some seconds later.
- Warren compares each policy of the two lists with the labels of the two times (`found`), and not only with the labels of the same time. A policy, a label of the namespace of warren, and a label of its pod can change in the same step 4, and a network plugin does not always apply the changes in sequence. An example is a label that gets a new name in the policy and in the namespace of warren. The old state and the new state do not permit warren, but the new policy permits it together with the old labels.
- In the first list, the policy of the test pod does not count, because it always permits warren. In the second list, that policy exists only with a finalizer. The test then has no result, and the text gives the finalizers.
- An error of the second list request: the test was not possible. An error of the first list request has this result only when each policy of the second list that can permit warren was in the last test with the proof, or when there is no such policy.
- The error of these conditions is a `maybePermittedError`, and not `errNotEnforced`. Thus the other classes do not become due. For a class with the proof, the next test comes after 15 minutes (section 5.2.4), because the network plugin possibly stopped.

The policies of the last test with the proof (`keepPolicies`):

- A policy that warren cannot exclude does not always permit warren. An example is a rule with the name of a port. The tests then have the proof.
- When the connections of a later test are successful with the same policies, one of these causes applies. Warren cannot know which one:
  - The network plugin stopped.
  - A policy permits warren now, after a new label of the namespace or of the pod of warren that warren cannot read.
  - A policy permitted warren from its start, but the network plugin applied it only after the test with the proof.
  - A cause that warren cannot see, for example a cluster-wide policy of the network plugin.
- Thus the test has no result, as for each other policy that warren cannot exclude. With the result "not applied", a network plugin that applies one policy late stops all sandboxes of a correct cluster. Option (b) of O27 does not permit this.
- The policies of that proof change only the text and the log level of such a test. When the two lists have only policies of the last test with the proof, the text tells the administrator to examine the network plugin first, and the record in the log has the level ERROR in place of WARN.
- The field `proof` of the `Manager` has the UID and the generation of each policy of the first list of that test that warren could not exclude, and the address and the labels of warren in that test. The API server changes the generation with each change of the rules. For a policy with a different UID or generation, and for a different address or label of warren at one of the two times, the usual text applies. A label that warren could read in only one of the two tests counts as a different label.
- The field is for all classes, because what a policy permits does not depend on the class. Only a test with the proof writes it. If the first list request of that test fails, the previous value stays. A new warren process has no value.
- The field does not prove that a policy does not permit warren. A network plugin can also apply a new policy later than the delete of the policy of the test pod, and thus after the test.
- One limit stays: such a policy hides a network plugin that stopped, for each class. The limit ends when the administrator excludes the test pod from the policy (`isolation.md`, section 3.6).

The log:

- The record for the result "not applied" gives causes that warren cannot see. The first one is a policy that is not a NetworkPolicy object of the API group `networking.k8s.io` in the sandbox namespace. The second one is a pod of warren that uses the network of the node of the test pod. The third one is a network plugin that applies a change only after more than 20 seconds.
- Warren writes the record `the cluster applies network policies` also for a test with the proof that comes after a test with no result.

### 5.3 A sandbox pod that does not start

This section applies after section 5.2: the class of the policy has the proof, and a pod of a sandbox then does not start. Examples:

- One node of the class does not have the handler (S6 is not true), and the test pod was on a different node.
- A person deleted the RuntimeClass object after the test of the class.
- Kubernetes stops the pod before its first use, for example because its node has no free disk space.
- The image or the command of a policy cannot start. Specification 06 lets a user set the image of a template.

At this time:

- Three callers delete a pod with the phase `Failed` or `Succeeded`: `tryAcquire`, `Reap`, and `startBy`. Each one calls `deletePod` with the reason `failed`. None of them writes the message of Kubernetes to the log.
- The reaper deletes a pod that does not become ready. The reason is `start_error` after 2 minutes, or `not_ready` after the time of `--start-timeout`.
- When Kubernetes refuses the create request of the pod, `createObjects` removes the new Secret, the new network policy, and the new volume. The log has the message of the API, and the request gets the status 502.
- In each of the three cases, the next request starts a new attempt immediately. Only a sandbox that refuses its key has a wait (`badKeys`).

Changes:

1. A start failure of a sandbox is one of the two events of this table.

   | Event | Condition | Place in the code |
   |---|---|---|
   | A | Kubernetes refuses the create request of the pod with the status 403 or 422 (`apierrors.IsForbidden`, `apierrors.IsInvalid`). | `createObjects` returns an error that matches the new value `errPodRefused` (`errors.Is`). The text of that error is the message of the Kubernetes API. The goroutine of `start` examines it. |
   | B | Warren deletes a pod with the reason `failed`, `start_error`, or `not_ready`, and the pod gave no lease in this process. | `deletePod`, after the caller got the delete mark (`st.deleting`) |

   - Event A includes each refusal of an admission step. Examples are a RuntimeClass that does not exist, the Pod Security Standard, a LimitRange, and a ResourceQuota that is full. Each of them gives the status 403.
   - Warren cannot know the admission step from the status. Thus after 2 such refusals, a sandbox has the wait also when the cause is a full quota.
   - A full ResourceQuota is a usual load condition (`threat-model.md`, section 6, item 9, and S8). The user then gets the replies of the wait below.
   - After the quota has free space again, the sandbox starts at the first request after the end of its wait. The wait has a maximum of 5 minutes.
   - The limits `--max-sandboxes` and `--max-sandboxes-per-user` of warren are not event A. They give `backend.ErrCapacity` or `backend.ErrLimit` before the create request, as at this time. Refer to O13.
2. The state of a sandbox gets the field `leased types.UID`. `tryAcquire` sets it to the UID of the pod at the place where it adds the lease to the set `st.leases`. A pod "gave no lease" when the field does not have its UID.
3. Two functions in `internal/kube/manager.go` record a start failure. `countStartFailureLocked` adds 1 to the count. `logStartFailure` writes the log record. `logStartFailure` gets the name of the sandbox, the policy ID, the class, the node, the reason, the new count, and the fields of the cause. Event A has the reason `refused`.
   - For event A, the goroutine of `start` adds 1 to the count in the hold of `m.mu` in which it ends the start (`st.starting` becomes false). For event B, `beginStop` adds 1 in the hold of `m.mu` in which it sets the delete mark.
   - For event B, `podStartFailed` gets the fields of the cause from the pod, and then calls `logStartFailure`.
   - The log record comes after the unlock. A slow log thus does not stop the other callers, and a caller that sees the end of a start also sees its count.
   - The function `startFailed` calls `countStartFailureLocked` and then `logStartFailure`. Only the unit tests call it.
4. `deletePod` gives the delete mark to one caller only. Thus each pod is one start failure, for each of the three callers. After the work of specification 04, the place is the function `beginStop` of that specification.
   - A delete request can fail. The delete mark then goes away, and a later stop of the same pod gets it again. Thus the state of a sandbox also gets the field `failed types.UID`: the UID of the last pod that counted. A pod with that UID does not count again.
   - A stop of a pod also does not count when the cache does not have the pod with the same UID, when the pod is in deletion, or when the pod has the annotation of the stop reason (`stopDecided`). In each of these cases, a stop of that pod occurred before. The annotation also covers a stop that a previous warren process decided.
5. A start failure adds 1 to the count of the sandbox. Warren writes one log record with the level `warn` and the message `a sandbox did not start`.

   | Field of the record | Value |
   |---|---|
   | `sandbox`, `template`, `runtime_class`, `node`, `reason`, `count` | The name of the sandbox, the policy ID, the class of the pod, the node of the pod, the reason, and the new count. Event A has the class of the policy and no node. |
   | `pod_reason`, `pod_message` | `status.reason` and `status.message` of the pod. Only for the reason `failed`. The two values can be empty. |
   | `conditions` | Only for the reason `not_ready`: each condition of the pod that does not have the status `True`, in the form `type=reason: message`. |
   | `waiting` | Only for the reason `not_ready`: the reasons of the containers that wait. |
   | `error` | Only for event A: the message of the Kubernetes API. |

   - Each text value has a maximum of 256 bytes.
   - The values of `conditions` and `waiting` are lists of texts. Each text of a list has a maximum of 256 bytes. `waiting` also has the init containers that wait. For the reason `not_ready`, the record always has the two fields. A list can be empty.
   - For event A, the field `node` has an empty value.
   - The record has the policy ID, and not the policy name. A user can set the name of a template (specification 06).
   - For the reason `start_error`, the record of `startError` of this time gives the cause. That record gets the field `runtime_class`.
6. The count is in the new map `startFailures map[string]startFailure` of the `Manager`. A record has the fields `count` and `last`, as a record of `badKeys` has. The mutex `m.mu` protects the map.
7. The wait is the wait of a sandbox that refuses its key. A count of less than 2 gives no wait. The count 2 gives 5 seconds, and each more failure makes the wait 2 times longer. The maximum is 5 minutes.
8. The method `badKey.backoff` becomes the function `backoff(count int) time.Duration`. The two counts use it.
9. `tryAcquire` examines the wait in the case `pod == nil`, after the check of `badKeys`. In the wait, it returns the new value `backend.ErrStartFailed`, and it makes no pod.
10. `startBy` examines the wait before it calls `start`. Thus the start and restart operations of the management API obey the wait.
    - `startBy` first deletes a pod of the sandbox that stopped (the reason `failed`). It then examines the wait before each call of `start`. That delete can be the second start failure. The operation then gets the reply of the wait, and the sandbox has no pod.
    - `Restart` examines the wait before it stops the pod, as it examines the class of the policy (section 5.2.5). The sequence is: the check of the class, the check for a blocked template, the check of the wait, the checks of `restartRefusal`, the stop of the pod, and `startBy`. Refer to O23.
    - `restartRefusal` applies the rule of O23 to the other conditions that make `start` refuse: a network policy of a different owner in the sandbox namespace, the limit of all sandboxes (without the pod of the restart), and the limit of all volumes when the start would make a volume. `Restart` then returns the error of `start` and stops no pod. `start` examines the conditions again.
    - In the wait, `Restart` returns `backend.ErrStartFailed`, which is the reply of `startBy`. It stops no pod. The pod continues, warren makes no pod, and the log has no record with the reason `api_restart`. Thus a restart does not stop a sandbox that cannot start again.
    - In the wait, `Restart` also does not delete a pod that stopped (the phase `Failed`). That pod stays until the next run of the reaper (30 seconds) or the next request deletes it.
    - After the wait, a restart stops the pod and starts the sandbox again. `startBy` examines the wait again before each start.
    - `start` also examines the wait, in the hold of `m.mu` in which it examines `st.starting`. In the wait, it returns `backend.ErrStartFailed` and keeps no state record. Thus a caller that read the count before the end of a start makes no pod. The checks of items 9 and 10 are only a short cut.
11. A lease on a pod of the sandbox removes the record of the sandbox. `Reap` removes a record whose last failure is more than one hour old. The place is the place where it removes the records of `badKeys`.
12. The count is in the memory of one process, as the count of refused keys is. A restart of warren sets each count to zero. After a restart, a pod that gave a lease to the previous process counts as a pod with no lease.
13. A pod that has a node and no pod sandbox gets one more log record, before warren stops it. The new function `warnNoSandbox` in `internal/kube/reaper.go` writes it, with the rule of `warnUnschedulable`: one record for each pod.
    - Condition: the pod has a value in `spec.nodeName`, it did not stop (`podTerminal` is false), no warren process decided to stop it (`stopDecided` is false), and its condition `PodReadyToStartContainers` has the status `False` for more than one minute (F13).
    - The kubelet destroys the pod sandbox of a pod that stopped, and then sets that condition to `False`. Thus a pod that stopped gets no such record.
    - The record has the level `warn` and the message `the node of a sandbox does not make the pod sandbox`.
    - Its fields are `sandbox`, `template`, `runtime_class`, `node`, and `command`. The field `command` has the command of section 5.2.7, with the sandbox namespace.
    - The times of this time do not change. Warren stops that pod with the reason `not_ready` after the time of `--start-timeout`.

Replies in the wait:

| Caller | Reply |
|---|---|
| HTTP request | The status 502 with the text `The terminal cannot start. Tell an administrator.` The metric `warren_proxy_errors_total` gets the kind `backend`, as for each other failure of the backend. The log record `access` has the detail `sandbox start failed`. Warren writes no warning `cannot get a sandbox` for this reply. |
| WebSocket | The close code 1011 with the same text. The browser client tries again after this code (`protocol.md`, section 4.2.3). Each attempt in the wait gets the same reply, and warren makes no pod. The metric `warren_proxy_errors_total` gets the kind `backend`. The log record `access` has the status 101 and the detail `sandbox start failed`. |
| Start or restart operation of the management API | The status 502 with the text `The sandbox did not start. Examine the log of warren.` The detail of the log record `access` is `instance operation: start: start failed` or `instance operation: restart: start failed`. |

- The request of event A gets the reply of this time: the status 502 with the text `The terminal is not available`, or the close code 1011.
- A request that waits while a pod of event B fails gets the result of its next step in `Acquire`.
- If the count then gives a wait, the request gets `backend.ErrStartFailed`, with the replies of the table above.
- If the count gives no wait, the step starts a new pod, and the request continues to wait.
- If the time of the request ends first, it gets the reply of this time: the status 503, or the close code 1013.

The limit for R3:

- For one sandbox, warren makes a maximum of 2 attempts that fail with no wait. After that, it makes a maximum of one attempt in each wait time. The wait time is 5 seconds at first and 5 minutes at its maximum.
- An attempt can give a pod that is not ready. Such an attempt also uses the times of this time. The times are 2 minutes for `start_error`, and the time of `--start-timeout` for `not_ready`.
- The count is for one sandbox. With the scope `chat` or `model`, each new chat ID or model ID is a new sandbox with a count of its own. The limits `--max-sandboxes-per-user` and `--max-sandboxes` then limit the pods that did not stop. Refer to O13.

### 5.4 User namespace together with a runtime class

`userNamespace: true` gives the pod `hostUsers: false`. The Kubernetes documentation does not define this for Kata (F11).

- Warren does not refuse the combination. A different runtime class, for example a second `runc` class, can support it.
- Warren writes a warning to its log when it reads a policy file in which a policy has the two keys. It writes one record for each such policy, at each read of the file that warren accepts.
- The places are `run` and `watchPolicies` in `cmd/warren/main.go`: the read at the start, and each read of a changed file. A read of one policy (`Get`, the reaper, a request) writes no such record.
- New method in `internal/policy/policy.go`: `func (p Policy) ClassWarning() string`. It returns the text below when the policy has `userNamespace: true` and a runtime class. If not, it returns an empty text.
- New function in `cmd/warren/main.go`: `warnUserNamespaceClass(logger, policies)`. It writes one record with the level `warn` for each policy with a text. The record has the field `template` with the policy ID.
- With the function of specification 06 on, the callers also give the base policy to the function (specification 06, section 4). The value of its field `template` is `templates.base`. A user template gets no record of its own.
- The text of the warning stays true after each cluster check. The message of the record is this text, with no marks around `userNamespace: true`: `The policy has userNamespace: true and a runtime class. The cluster checks of warren do not prove this combination. With a runtime that uses virtual machines, the user IDs in the sandbox show nothing about the user IDs on the node.`
- If the Kubernetes API ignores `hostUsers`, the code of this time already deletes the pod and reports an error (`createObjects`).
- With a Kata class, a check in the sandbox reads the kernel of the virtual machine. It cannot show the user IDs on the node. Thus the cluster check with `RUNTIME_CLASS` records the result of the policy `userns` as a fact, and not as a proof (section 6.2.4). Refer to O10.
- The documents tell the administrator not to rely on `userNamespace: true` together with a class for virtual machines (section 8).

### 5.5 Resources

- With the `runtime-rs` shim, Kata sets the size of the microVM before its start (F17). The size does not change while the pod operates.
- The memory of the microVM is the memory limit of the pod plus the Kata key `overhead_memory`. The number of processors is the CPU limit plus `overhead_vcpus`, rounded up, with a minimum of 1.
- A warren sandbox always has these limits (`policies.md`, section 6). The limits of the container apply in the microVM.
- The overhead of the RuntimeClass object (S7) is a different value. Kata does not read it. It must be more than the two Kata keys, because it also includes the Kata processes on the node.
- The kubelet limits the cgroup of the pod to the limits plus that overhead (F10). With S12, each Kata process of the sandbox is in that cgroup. An overhead that is too small then stops the microVM.
- The memory request of a policy is less than its limit by default. A microVM can use all the memory of its limit.
- With QEMU and `virtio-fs`, the memory of each microVM is a file in `/dev/shm` of its node (F16). The scheduler and the kubelet do not know this limit.
- When `/dev/shm` is full, a new sandbox does not start, and a sandbox that operates stops. One sandbox that uses its memory can thus stop other sandboxes of the node.
- Thus two rules apply to a cluster with this configuration. The node rule is S11. The policy rule is: each policy with a Kata class sets `resources.requests.memory` to the value of `resources.limits.memory`.
- For the user templates, the administrator sets `templates.base.resources.requests.memory` to the value of `templates.limits.memory`. Warren makes a request that is more than the limit of a user template equal to that limit (specification 06, section 7.2, step 8 of `Rules.Policy`). Thus the memory request of each user template is its memory limit.
- With the two rules and the overhead of S7, the scheduler gives a node only the microVMs that fit in `/dev/shm` of that node.
- The test pod of a named class obeys the policy rule: its memory request is its memory limit (section 5.2.3).
- Warren cannot enforce the policy rule: it does not know which class is a Kata class. The documents give the rule (section 8).
- The start of a microVM takes more time than the start of a container. The time limits of warren (50 seconds for a request, `--start-timeout` for the pod) need no change. The metric `warren_sandbox_cold_start_seconds` shows the real time.

### 5.6 Chart

The chart of specification 02 needs no new value. Its Role in the sandbox namespace needs no new rule. The Role `<release>-self` gets one rule for the Namespace object of the release namespace (O28). The installation document gets one paragraph that refers to `isolation.md`.

### 5.7 The runtime for sandboxes

This section gives the requirements for the runtime that the sandboxes use. The administrator of the cluster makes it. Warren can examine none of these settings.
Thus each requirement has a check. The column "Check" gives it: a row of the table in section 6.2.5, or an inspection of section 6.3.

| No. | Requirement | Cause | Check |
|---|---|---|---|
| S1 | The runtime, its Kata configuration file, and its RuntimeClass object are only for sandboxes (R7). Kubernetes does not limit a RuntimeClass object to a namespace. Thus S1 is a rule for the administrator of the cluster. Refer to O21. | A change for a different workload must not change the sandboxes of the users. | I1 |
| S2 | The Kata configuration sets no block mode for `emptyDir`: the key `emptydir_mode` has the value `shared-fs`, which is the default. The configuration file is in a directory of its own, with a directory `config.d` of its own. No drop-in file of a different runtime applies to it (K9). | F6. The size limits of `policies.md`, sections 6 and 7.3, must have their usual effect. | C5, I1 |
| S3 | No pod annotation can change the microVM. The entry of the container runtime has `pod_annotations = []` and `container_annotations = []`. The Kata configuration has `enable_annotations = []`. | A sandbox is hostile. Warren sets no such annotation, and a different client of the Kubernetes API must not get more than the policy gives. The Kata key alone is not sufficient: it controls only the annotations for the hypervisor (F19). | C6, I2 |
| S4 | The entry of the container runtime sets `privileged_without_host_devices`, and the sandbox namespace enforces the "restricted" Pod Security Standard. Thus no container is privileged, and no container gets a device of the host. | A sandbox pod is never privileged (`isolation.md`, section 2). No setting of the runtime refuses a privileged container (F20). | I2, and the check of the namespace label in `isolation.py` |
| S5 | The guest has no debug console (`debug_console_enabled = false`). The key `cpu_features` removes the virtualization function of the processor from the guest: `vmx=off` on an Intel processor, `svm=off` on an AMD processor. | Less code that a sandbox can get to. | C9, I2 |
| S6 | The RuntimeClass object selects the nodes that have the runtime (F9). | A pod on a node with no Kata does not start (result 4 of section 3). | C10 |
| S7 | The RuntimeClass object has an overhead that a measurement gives, with a margin (F10). Each of its two values is more than its Kata key: `overhead_memory` and `overhead_vcpus` (F17). | The scheduler and the ResourceQuota of the sandbox namespace then count the real memory. The kubelet limits the cgroup of the pod to the limits plus the overhead. With S12, an overhead that is too small stops the microVM. | C10, C11, I6 |
| S8 | The memory overhead of S7 is in the sum that the ResourceQuota of the sandbox namespace permits. | `threat-model.md`, section 6, item 9. | I5 |
| S9 | The Kata configuration sets `disable_guest_seccomp = false`, and the agent of the guest image applies seccomp profiles. | F14. Each sandbox has the default seccomp profile (`isolation.md`, section 2). Without the setting, that profile has no effect in the virtual machine. | C8 |
| S10 | The Kata configuration sets the seccomp filter of the hypervisor process to the value of F15. | F15. The hypervisor process operates on the node, and a sandbox is hostile. | I3 |
| S11 | On each node of the runtime, `/dev/shm` has a minimum size: the allocatable memory of the node minus the sum of the memory requests of the pods on that node that have no Kata class. Its size is not more than the allocatable memory of the node. | F16. Without it, one sandbox can stop other sandboxes of the node. The minimum is the memory that the scheduler can give to Kata pods on that node. | I4 |
| S12 | The Kata configuration sets `sandbox_cgroup_only = true`. | F18. A sandbox is hostile, and it controls the input and the output that the Kata processes on the node do. With the value `false`, these processes have no limit (`threat-model.md`, section 4.4). | I6 |

- The sum of S11 changes with the pods of the node. A size of `/dev/shm` that is equal to the allocatable memory of the node obeys S11 for each sum.
- S2 names the key of the `runtime-rs` shim. The Go shim has a different key for `emptyDir`, `disable_guest_empty_dir`. This document does not examine it. Check C5 must pass on the runtime in use.
- The release already has values for the two Kata keys of S7. S7 does not tell the administrator to change them.
- The release gives `true` for the key of S12 with QEMU and `runtime-rs` (F18). S12 makes the value explicit, because the general Kata documents give a different default. Refer to O22.

On the cluster of the owner, the runtime `kata-ci` already has four of these settings: S3, S10, the first part of S4, and S5 for an Intel processor (K4).
The runtime for sandboxes keeps them, in its own directory `config.d` (result 3 of section 3.1). It is different in S1, S2, and S9, and it sets the key of S12. Refer to O16 for S9 and S10.

### 5.8 Changes for an installation with no runtime class

This section gives the changes of R6. Condition: the policy file has no runtime class, and no pod of warren has a runtime class. The installation then gets only these changes.
The policy file includes `defaults` and `templates.base`. A pod of the cache that has a class adds that class to the list (section 5.2.1), and sections 5.2.1 to 5.2.6 then apply.
With the condition, the list of the classes has no named class. Thus the base policy of the user templates is not a source of the settings of the test pod (section 5.2.3, O24).

| No. | Change | Section |
|---|---|---|
| E1 | When the test pod does not start, the retry wait becomes longer: 1, 2, 4, 8, and then 15 minutes. At this time, it is always one minute. This applies to each of the three results of section 5.2.4: a refused create request, a test pod that does not become ready, and a test pod that stops before it is ready. It also applies to a fault that goes away, for example a ResourceQuota that is full, or nodes that start again. After the administrator corrects the fault, the class gets its proof at the next test. That test comes after a maximum of 15 minutes. A new start of warren (`kubectl rollout restart`) does the test immediately. | 5.2.4, 5.2.7 |
| E2 | Warren writes the warning for a test that is not possible only when the text changes, or after one hour. At this time, it writes the warning after each such test. | 5.2.4 |
| E3 | The problem text of a test pod has the new case of `canaryProblem`, and `status.message` for a test pod that stopped. Each line feed in a problem text of the test, and in the cause of condition 1 of section 5.2.6, becomes a space. A line of `Readiness()` has no line feed. Thus a body of `/readyz`, and the text of `NotReadyReason()`, with such a cause have a space in place of the line feed. An example of such a cause is the message of an admission webhook. | 5.2.2, 5.2.6, 5.2.7 |
| E4 | A sandbox whose pods do not start, or whose pod Kubernetes refuses, gets a count, the log record `a sandbox did not start`, and a wait. In the wait, a request gets the replies of section 5.3, and warren makes no pod. A restart operation in the wait stops no pod. | 5.3 |
| E5 | A pod that has a node and no pod sandbox gets the log record of `warnNoSandbox`. | 5.3 |
| E6 | The log records of the test and the record of `startError` get the field `runtime_class`, with an empty value. | 5.2.3, 5.3 |
| E7 | The new metric `warren_network_test_proven` has one series, with an empty label. | 5.2.6 |
| E8 | A test with successful connections in step 4 has no result when a network policy of the sandbox namespace possibly permitted them. At this time, the result is "the cluster does not apply network policies". In each test, warren reads its Namespace object and its pod. It writes one warning at its start if it cannot read its Namespace object (O28). For a class with the proof, the next test then comes after 15 minutes. The warning of such a test has the level ERROR when the last test with the proof had the same policies. The body of `/readyz` gives the cause of each test with no result, also after the line `ok` and for the result "not applied". The log record for that result has a longer text. The log record `the cluster applies network policies` also comes after a test with no result. The new metric `warren_network_test_last_result_timestamp_seconds` has one series, with an empty label. | 5.2.4, 5.2.6, 5.2.9 |

All other behaviour stays. Warren has one class, one test at the start, and one test each hour. The body of `/readyz` and the replies of a warren that is not ready do not change. The exceptions are E3 for a line feed in a cause, and E8.

## 6. Tests

### 6.1 Unit tests

The test helpers of this time change, because the one result of the test becomes one result for each class:

- The tests of `internal/kube` read and write the field `m.enforcement` in 43 lines at this time. They call `buildCanary`, `checkEnforcement`, and `examineEnforcement` with no class.
- The policy set of these tests has the policy `tuned` with the class `gvisor` (`manager_test.go`). Thus the set has two classes.
- The helpers `newManager` and `startManager` of `testEnv` (`manager_test.go`) give the proof to each class of the policy set of the test, with `setEnforcement` (`classes_helpers_test.go`).
- New helpers in the test files read and set the result of one class. The tests of this time use them in place of the field.
- Some tests count test pods or connection attempts. Other tests examine `Ready()` and then a request for the class "no value". With two classes, the class `gvisor` can get the proof first, and warren is then ready (section 5.2.6). Such a test sets the number of classes of its policy set, or it uses a set with one class (`oneClass`).
- The simulated policy source with user templates of `internal/kube` (`templatePolicies` in `templates_test.go`) gets the method `RuntimeClasses`. It returns the classes of its file policies and of its user templates. In `template.Source`, a user template has the class of the base policy (section 5.2.1).
- These changes are changes of the test code only. The condition and the result of each test of this time stay, with the exceptions of section 5.8.

The classes and the test of the network plugin:

| Test | Package | What it shows |
|---|---|---|
| Policies with two classes and one policy with no class: `classList` gives three classes, with the class "no value" first. Warren does three tests, one after the other. Each test pod has its class. The test pod of a named class has a memory request of `512Mi`. The test pod of the class "no value" has the request of this time, `128Mi`. | `internal/kube` | R2, sections 5.2.1 and 5.2.3 |
| A class that only a pod of the cache gives is in the list. | `internal/kube` | Section 5.2.1 |
| `template.Source` with the function on, a class in `defaults`, no class in `templates.base`, and a different class in each file policy: `RuntimeClasses` has the class of `defaults`, also with no user template. With a class in `templates.base`, it has that class. | `internal/template`, `internal/kube` | R1, section 5.2.1 |
| `template.Source` with the function off: `RuntimeClasses` has only the classes of the file policies, and `Base` returns `false`. | `internal/template` | Section 5.2.1 |
| A named class that only the user templates have: its test pod gets the pull secrets, the node selector, and the tolerations of the base policy. The test pod of a class that only a pod has gets none of the three settings. With the user templates on and no user template, the base policy comes after a file policy of the class whose node selector has the same number of entries, and before one with more entries. With no named class in the list, the test pod of the class "no value" does not get the settings of the base policy: with a file policy that has a different image, it gets none of the three settings. Thus with no runtime class, the test pod has the settings of this time. | `internal/kube` | Sections 5.2.3 and 5.8 |
| Each file policy has the named class `kata-sandbox`. The base policy has no class, and it has the pull secrets, the node selector, and the tolerations. The test pod of the class "no value" gets the three settings of the base policy. The test pod of `kata-sandbox` keeps the settings of its file policy. A file policy of the class "no value" with a node selector that has more entries loses to the base policy. With the same number of entries, the file policy wins. A file policy with no class and no named class in the list: the test pod gets the settings of the file policy. After a pod with the class `kata-sandbox` is in the cache, the test pod gets the settings of the base policy. | `internal/kube` | Section 5.2.3, O24 |
| The pod of a user template has the class of the base policy in `spec.runtimeClassName`. Its start needs the proof of that class. | `internal/kube` | R1, section 5.2.5 |
| A class goes out of the list, and the reaper runs: warren removes its result. The class comes back: it has no proof. | `internal/kube` | Section 5.2.1 |
| The test of one class fails: a sandbox of that class does not start, and a sandbox of a different class starts. | `internal/kube` | R2 |
| The result `errNotEnforced` for one class: only that class loses the proof, and each other class that has the proof is due at once. This applies also when the class of the test went out of the list during the test. | `internal/kube` | Section 5.2.2 |
| With the flag `--skip-network-policy-test`: warren makes no test pod, and each class has the proof. | `internal/kube` | Section 5.2.2 |
| A changed policy file adds a class: its sandboxes start only after its test. The test starts 30 seconds or less after the change. | `internal/kube` | R2, section 5.2.4 |
| The test pod of a class does not start 5 times in sequence: the retry waits are 1, 2, 4, 8, and 15 minutes. The test has one sub-case for each of the three results of section 5.2.4: a refused create request, a pod that does not become ready, and a pod with the phase `Failed`. A test with a different result sets the wait to 1 minute again. A create request that fails with the status 429 or 500, or with a connection error, keeps the wait of 1 minute. | `internal/kube` | R3, section 5.2.4 |
| Two classes, and the test pod of the first class cannot start: the second class has the proof after one test of the first class. | `internal/kube` | Sections 5.2.4 and 5.2.6 |
| Three tests in sequence with the same problem text give one warning. A different text gives a second warning. The same text after one hour gives one more. A different name of the test pod is not a different text. | `internal/kube` | Section 5.2.4 |
| `canaryProblem`: a pod with a node, that did not stop, and with the condition `PodReadyToStartContainers` with the status `False` gives the text of section 5.2.7. The text has the name of the node and the namespace of the pod. A pod with no such condition gives the text of this time. A pod that stopped gives its `status.message`, with a maximum of 256 bytes, and not the text of the new case. | `internal/kube` | Section 5.2.7 |
| A policy file with no runtime class, and no pod with a class: one test, with the behaviour of this time and the changes of section 5.8. | `internal/kube` | R6 |

The class that a request needs, and the readiness:

| Test | Package | What it shows |
|---|---|---|
| A policy gets a new class while its pod operates: a request gets a lease while the class of the pod has the proof. A new start needs the proof of the new class. | `internal/kube` | Section 5.2.5 |
| `Restart` and `startBy` with no proof for the class of the policy: the result is `backend.ErrNotReady`, and warren deletes no pod. | `internal/kube` | Section 5.2.5 |
| Only the class "no value", no proof, and a policy that left the file: `Restart`, `startBy`, and `Acquire` give `backend.ErrNotReady`, with a pod and with no pod. Warren deletes no pod and makes no pod. | `internal/kube` | R6, section 5.2.5 |
| `Reap` with two pods of a previous version and two classes: warren stops only the pod whose class has the proof, with the reason `no_network_policy`. | `internal/kube` | Section 5.2.5 |
| `Stop` and `clear` operate when no class has the proof. | `internal/kube` | Section 5.2.5 |
| `readyzHandler`, no class with the proof: the status 503, and one line for each class. | `cmd/warren`, `internal/kube` | Section 5.2.6 |
| `readyzHandler`, one class with the proof and one without: the status 200, the line `ok`, and the line of the second class with its name. | `cmd/warren`, `internal/kube` | Section 5.2.6 |
| `readyzHandler`, only the class "no value": the replies of this time, byte for byte. `NotReadyReason` returns the text of this time for each condition. A cause with a line feed gives a space in place of the line feed (E3). | `cmd/warren`, `internal/kube` | R6 |
| `NotReadyReason` with two classes and no proof: the two lines of `Readiness`, with one line feed between them and none at the end. With one class that has the proof: an empty text. | `internal/kube` | Section 5.2.6 |
| With the function of specification 06 on and a template cache that is not complete: `Readiness` returns `false` and the one line of specification 06, section 7.6. `/readyz` gives the status 503 with that text. | `internal/kube`, `cmd/warren` | Section 5.2.6 |
| The gauge `warren_network_test_proven` has the value 1 or 0 for each class of the list. It has no series for a class that went out of the list. | `internal/kube`, `internal/metrics` | Section 5.2.6 |
| `Readiness` with a problem text for each of the three results, for a named class and for the class "no value": the lines of section 5.2.6, with no line feed. A test with a result removes the text. With the flag `--skip-network-policy-test`, the body has only the line `ok`. | `internal/kube` | Section 5.2.6 |
| The gauge `warren_network_test_last_result_timestamp_seconds` has the time of the last test with a result: the proof, or "not applied". A test with no result does not change it. A class with no such test, and a class that is not in the list, has no series. | `internal/kube`, `internal/metrics` | Section 5.2.6 |
| `reportClasses`: one warning for a policy whose pods have a different class, one time for each value of `policiesSince()`. The record has the message and the four fields of section 5.1. | `internal/kube` | Section 5.1 |

A network policy that permits warren. The simulated cluster of these tests applies the network policies of the namespace:

| Test | Package | What it shows |
|---|---|---|
| A policy of a different owner permits each connection. The flag `--accepted-network-policies` names it, or not. The test has no result. With an earlier proof, the proof stays, a sandbox that operates gives a lease, and the readiness report has the line after `ok`. With no earlier proof, warren is not ready. The warning and the readiness report have the name of the policy. | `internal/kube` | Section 5.2.9, O27 |
| The same policy goes away, excludes the test pod, or permits only a different namespace: the next test has the proof. | `internal/kube` | Section 5.2.9 |
| The cluster applies no network policy. The namespace has no policy of a different owner, or one that cannot permit warren: for pods of the namespace, for a different namespace by its name, for a different port, or for a different pod. The result is "not applied". The log record gives the causes that warren cannot see. | `internal/kube` | Section 5.2.9 |
| `permittedBy`, with one row for each rule of section 5.2.9 | `internal/kube` | Section 5.2.9 |
| An admission webhook adds a label to the test pod, and a policy selects that label. Each of the two lists uses the labels of the pod in the cluster and the address from which warren connects. | `internal/kube` | Section 5.2.9 |
| A policy goes away, changes, or comes in the middle of step 4: the test has no result, and the text has the names of the two lists. A policy that goes away at the time of the delete request for the policy of the test pod is in the first list. | `internal/kube` | Section 5.2.9 |
| One of the two list requests fails. With successful connections, the test was not possible, and the next test of a class with the proof comes after 15 minutes. With refused connections, the class gets the proof. | `internal/kube` | Sections 5.2.4 and 5.2.9 |
| A finalizer keeps the policy of the test pod: the test has no result, and the problem text gives the finalizer. The next test of a class with the proof comes after 15 minutes. | `internal/kube` | Sections 5.2.4 and 5.2.9 |
| A policy permits the namespaces with one label. The namespace of warren does not have that label, or it has a different value. The network plugin then stops: the result is "not applied". When the namespace has the label, the test has no result, and the text has the name of the policy. This also applies when the label comes or goes away in the middle of step 4. | `internal/kube` | Section 5.2.9, O28 |
| Two of these change in the middle of step 4: a policy, a label of the namespace of warren, and a label of its pod. A policy then permits warren only with labels of the other time, or of two different times. The network plugin is correct: the test has no result, and the text has the name of the policy. | `internal/kube` | Section 5.2.9 |
| A policy that warren cannot exclude is in a test with the proof: a rule with the name of a port, or a rule for a namespace label while warren cannot read its namespace. Then the network plugin stops, or the namespace of warren gets the label. In each case, the test has no result, also for a second class with no proof. A class with the proof keeps it, and its sandbox continues. The text and the level ERROR of the log record tell to examine the network plugin first. The text also gives the error of the read. After the policy excludes the test pod, the next test has the correct result: "not applied" or the proof. | `internal/kube` | Section 5.2.9, O27, O28 |
| Warren cannot read its namespace, or its pod, or the two. The network plugin then stops. A policy that the known labels exclude does not hide this: the result is "not applied". For each other policy, the test has no result, and the text gives the error of each read that failed. | `internal/kube` | Section 5.2.9, O28 |
| Without the permission for its namespace, warren writes one warning at its start and continues. It reads no other namespace. With the test of the network plugin off, it reads no namespace. The checks of the pod of warren come before this read: with a wrong pod, warren stops and does not read its namespace. | `internal/kube` | O28 |
| The text about the network plugin also applies after a new label of the policy object, after a test with no result, and after a test with the proof whose first list request failed. The usual text applies for a new policy, for a new policy with the same name, for new rules, for a new address of warren, and for a new label of its namespace or of its pod. New rules and a new label can also come in the middle of the test, and the new label can go away in it. The usual text also applies when the earlier test had no proof, or when the policy was narrower only in the middle of that test. | `internal/kube` | Section 5.2.9 |
| A policy permits the pods with a label that the pod of warren does not have, for example those of a monitoring system. The network plugin then stops. The result is "not applied", because warren read its pod. When warren cannot read its pod at one of the two times, or does not have its name, the test has no result, and the text gives the cause. If the read of the namespace fails at the other time, the text gives the two causes. When the pod of warren gets the label, the test has no result, with the usual text. This also applies when the label comes or goes away in the middle of step 4, and when the read after step 4 then fails. | `internal/kube` | Section 5.2.9 |
| A policy permits a label that the network plugin gives to the namespace or to the pod of warren in its own memory. The network plugin is correct. The test has no result, and the text has the name of the policy. | `internal/kube` | Section 5.2.9 |
| Warren examines the pod with the name of the flag `--pod-name` at its start. With a kubeconfig file, the host name does not count as the name of the pod. | `cmd/warren` | `isolation.md`, section 5 |
| The same names of the policies give one warning in one hour. Different names give a new warning. The text has a maximum of 5 names. | `internal/kube` | Sections 5.2.4 and 5.2.9 |
| The next test comes after 15 minutes for a class with the proof, and after one minute for a class with no proof. This applies after each of three tests in sequence. The time of a different class does not change. | `internal/kube` | Section 5.2.4 |

A sandbox pod that does not start:

| Test | Package | What it shows |
|---|---|---|
| A pod with the phase `Failed` and no lease. The test has one sub-case for each of the three callers `tryAcquire`, `Reap`, and `startBy`. The log has one record `a sandbox did not start` with `pod_reason` and `pod_message`. The count gets 1 more. | `internal/kube` | R3 |
| Two callers delete one failed pod at the same time: the log has one record, and the count gets 1 more. A later stop of the pod that is not in the cache does not count. | `internal/kube` | Section 5.3 |
| The delete request of a failed pod fails one time, and a second stop of the same pod follows: the count gets 1 more one time only, and the log has one record. A failed pod with the annotation of the stop reason from a previous warren process does not count. | `internal/kube` | Section 5.3, item 4 |
| Warren deletes a pod with the reason `start_error` or `not_ready` and no lease: the count gets 1 more. The record for `not_ready` has the conditions and the reasons of the containers that wait. | `internal/kube` | Section 5.3 |
| Kubernetes refuses the create request with the status 403 or 422: the count gets 1 more, and the record has the reason `refused`. A refusal with the status 409 or 500 does not count. | `internal/kube` | Section 5.3 |
| A refusal with the status 403 and the text of a full quota (`exceeded quota`) counts as event A. After 2 such refusals, the next request gets `backend.ErrStartFailed`. | `internal/kube` | Section 5.3 |
| A request waits in `Acquire`, and two pods of its sandbox fail in sequence with the phase `Failed`: the request gets `backend.ErrStartFailed`. Warren makes no third pod. | `internal/kube` | Section 5.3 |
| Two start failures in sequence: the next request in the wait gets `backend.ErrStartFailed`, and warren makes no pod. The wait is 5 seconds after 2 failures, and its maximum is 5 minutes. | `internal/kube` | R3 |
| `startBy` in the wait returns `backend.ErrStartFailed`, and warren makes no pod. | `internal/kube` | Section 5.3 |
| `Restart` in the wait, for a sandbox with a pod: `Restart` returns `backend.ErrStartFailed`. Warren sends no delete request. The pod continues with the same UID, with no deletion time, and with no stop annotation. Warren makes no new pod, and the log has no record with the reason `api_restart`. After the wait, `Restart` stops the pod with one delete request, and a new pod starts. | `internal/kube` | Section 5.3, item 10, O23 |
| `Restart` of a sandbox with a pod, while a network policy of a different owner is in the namespace, or while the limit of all sandboxes or of all volumes refuses the start: `Restart` returns the error of `start`, and the pod continues with the same UID. With the limit 1 and one sandbox, the restart is successful. | `internal/kube` | Section 5.3, item 10 |
| The log record of the second refusal of event A is held, and a third request comes in that time: the request gets `backend.ErrStartFailed`, and warren sends 2 create requests only. `start` in the wait makes no pod and keeps no state record. | `internal/kube` | R3, section 5.3 |
| `backend.ErrStartFailed`: an HTTP request gets the status 502 with the text of section 5.3, and the metric `warren_proxy_errors_total` gets the kind `backend`. A WebSocket gets the close code 1011 with the same text. The test is in `internal/server`, with the other tests of the proxy through the HTTP server. The file `internal/proxy/ws_internal_test.go` says that the tests of the relay are there. | `internal/server` | Section 5.3 |
| `backend.ErrStartFailed`: the start and restart operations of the management API get the status 502 with the text of section 5.3. | `internal/api` | Section 5.3 |
| After a pod that gave a lease, a failed pod does not add to the count. A lease removes the record of the sandbox. | `internal/kube` | R3 |
| `Reap` removes a record whose last failure is more than one hour old. | `internal/kube` | Section 5.3 |
| The function `backoff` gives the waits of this time for a sandbox that refuses its key. | `internal/kube` | R6 |
| `warnNoSandbox`: one record for a pod that has a node and no pod sandbox for more than one minute. The record has the message and the five fields of section 5.3. A second call for the same pod gives no record. A pod that stopped, or that a warren process decided to stop, gives no record. | `internal/kube` | Section 5.3 |
| A policy with `userNamespace: true` and a runtime class is valid. `ClassWarning` gives the text of section 5.4 for it, and an empty text for a policy with only one of the two keys. | `internal/policy` | Section 5.4 |
| `watchPolicies` with a file in which two policies have the two keys: the log has two records with the text and the policy IDs. A second accepted read gives two more. A call of `Get` gives none. With the function of specification 06 on, the base policy gives one record. | `cmd/warren` | Section 5.4 |

### 6.2 Cluster checks on a cluster with Kata

The kind cluster has no installation of Kata. Thus the cluster checks get a second mode, for a cluster that exists.

- The checks of this time cannot do this. They use `docker exec` for `kubectl`, the address of the kind node, node ports, and addresses that they add to the node. They use a fixed key and fixed namespace names.
- This section builds on the layout of specification 02, section 7.3: the checks install warren with the chart. The work of specification 02 comes first.
- The workflow `e2e.yml` of specification 01 does the checks of the kind mode each night, and before a release. This includes the checks `runtimeclass` and `faults`. Sections 6.4 and 6.5 give the times of these checks.
- The checks of the cluster mode are manual. The CI has no cluster with Kata, and it gets no credential for a cluster of users.

Rules for the manual checks. Refer to O20.

| No. | Rule |
|---|---|
| N1 | The administrator of the cluster with Kata does the checks of the cluster mode and the inspections of section 6.3. The person who makes the record can be the same person. |
| N2 | The first run comes before `feature-parity.md` and `isolation.md` call the Kata configuration "tested" (section 7). |
| N3 | Do the checks and the inspections again after each change of one of four items on the cluster. The items are the Kata release, the configuration of the runtime for sandboxes, the network plugin with its configuration, and the minor version of Kubernetes. |
| N4 | Do the checks again for a release of warren that changes one of three parts. The parts are the pod of a sandbox (`buildPod`), the network policies (`internal/kube/network.go`), and the test of the network plugin (`internal/kube/canary.go` and `internal/kube/permit.go`). |
| N5 | A release of warren does not wait for these checks. The release gate of specification 02 uses only the workflows of the CI. |
| N6 | The record of section 6.3 gives the commit of warren and the date. Thus a reader can see which version has the proof. |

#### 6.2.1 The two modes and the inputs

| Mode | Selection | Cluster |
|---|---|---|
| kind | The variable `KUBE_CONTEXT` is empty. | The kind cluster `warren-dev` of `setup.sh`, with the steps of specification 02, section 7.3 |
| cluster | `KUBE_CONTEXT` has the name of a context in the kubeconfig file of the operator. | A cluster that exists |

The inputs of `test/cluster/run.sh` are environment variables. The repository has no value for them.

| Variable | Function |
|---|---|
| `KUBE_CONTEXT` | Selects the cluster mode. `run.sh` then uses `kubectl --context` and `helm --kube-context` with the value. |
| `WARREN_IMAGE` | Necessary in the cluster mode: an image in a registry that the nodes can pull with no pull secret. `run.sh` puts its parts into `image.repository`, and into `image.tag` or `image.digest`. It builds and copies no image. |
| `RUNTIME_CLASS` | The name of a RuntimeClass object. `run.sh` puts it into `defaults.runtimeClassName` of the policy file. The check `kata` needs it. |
| `STORAGE_CLASS` | The name of a StorageClass object. `run.sh` puts it into `defaults.storage.storageClassName` of the policy file. With no value, the default class of the cluster applies. |
| `EGRESS_BLOCKED_CIDRS` | A list of networks with commas. `run.sh` puts it into the value `network.egressBlockedCIDRs` of the chart. |
| `ACCEPTED_NETWORK_POLICIES` | A list of names with commas. `run.sh` puts it into the value `network.acceptedNetworkPolicies` of the chart. |
| `PUBLIC_OK_ADDRESS`, `PUBLIC_BLOCKED_ADDRESS` | Only for the cluster mode. Each value is an address and a TCP port, for example `192.0.2.10:443`. The two servers are outside of the cluster and accept a TCP connection. An IPv6 address is in square brackets. |
| `TIME_FACTOR` | A number more than 0. The default is 1. The check programs multiply their wait times by it: the time limit of each wait for a state, the time limits of the rollouts, the observation time of row C5, and the client time limit of `lifecycle.py` (section 6.2.3). Sections 6.2.2, 6.2.5, and 6.4 give the times that do not change. |

- In the cluster mode, `run.sh` adds the address of `PUBLIC_BLOCKED_ADDRESS` to `network.egressBlockedCIDRs` for the check `isolation`. In the kind mode, the address is the constant of specification 02, section 7.3.
- The address of `PUBLIC_OK_ADDRESS` must not be in a network of `EGRESS_BLOCKED_CIDRS`.
- `run.sh` writes the policy file of the run into a temporary directory. The file is `policies.yaml` (specification 02, section 7.3) with new lines after the line `defaults:`.
- The new lines are: `runtimeClassName` when `RUNTIME_CLASS` has a value, and `storage: {storageClassName: ...}` when `STORAGE_CLASS` has a value.
- With `RUNTIME_CLASS`, a third new line is `resources: {requests: {memory: 2Gi}}`. The memory request of each check policy is then its memory limit, as the policy rule of section 5.5 tells. The policy `tuned` keeps its own request, because `storage.py` examines it.
- `run.sh` stops with an error if `defaults` in `policies.yaml` already has one of these keys.
- The ConfigMap `warren-test-policies` gets the policy file of the run. A program that reads `policies.yaml` reads the policy file of the run.

`run.sh` gives these variables to each check program:

| Variable | Kind mode | Cluster mode |
|---|---|---|
| `KUBECTL` | `docker exec -i warren-dev-control-plane kubectl` | `kubectl --context <KUBE_CONTEXT>` |
| `WARREN_URL`, `WARREN_ADMIN_URL` | The address of the node with the node ports 30080 and 30090 | `http://127.0.0.1:` and a free local port, for each of the two |
| `WARREN_KEY` | The key of `key.yaml` (specification 02, section 7.3) | The key of the run (section 6.2.2) |
| `WARREN_NAMESPACE`, `SANDBOX_NAMESPACE`, `TARGET_NAMESPACE` | `warren-system`, `warren-sandboxes`, `wtarget` | The three namespaces of the run (section 6.2.2) |
| `POLICY_FILE` | The path of the policy file of the run | The same |
| `CHECK_MODE` | `kind` | `cluster` |
| `RUNTIME_CLASS`, `PUBLIC_OK_ADDRESS`, `PUBLIC_BLOCKED_ADDRESS`, `TIME_FACTOR` | With no change | With no change |

The new file `test/cluster/common.py` reads these variables. It has the functions that the three programs have as copies at this time: `kubectl`, `call`, `check`, and `wait`.

- It also has `skip` and `info` (section 6.2.4), and `restart_warren`.
- `run.sh` also uses `common.py` as a helper program. The helper examines the inputs, and writes the policy file of the run. It also writes a values file of the run with the lists of `EGRESS_BLOCKED_CIDRS` and `ACCEPTED_NETWORK_POLICIES`, and in the cluster mode the parts of `WARREN_IMAGE`. It finds the two free local ports, examines the storage class of rule M11, examines the label of rule M5, and lists the PersistentVolumes of rule M13.
- In the cluster mode, `common.py` starts `kubectl port-forward --address 127.0.0.1` to the warren pod, with the two local ports. It stops the command when the program ends.
- A port forward ends when its pod stops. Thus `restart_warren` starts warren again, waits for the rollout, and starts a new port forward. The programs call it in place of their `kubectl rollout` commands.

The check names and the default list:

| Mode | Valid names | Default list |
|---|---|---|
| kind | Each name of this time, and `runtimeclass`, `faults`, and `kata` | The list of this time, and then `runtimeclass` and `faults` |
| cluster | `isolation`, `storage`, `lifecycle`, `templates`, and `kata` | `isolation`, `storage`, `lifecycle`, and then `kata` and `templates` when `RUNTIME_CLASS` has a value |

- The names of this time are the names of specification 02, section 7.3, and `lifetime` (specification 04) and `templates` (specification 06). Those specifications come before this work.
- `run.sh` refuses the name `kata` when `RUNTIME_CLASS` is empty.
- In the kind mode, `run.sh` accepts the name `kata` when `RUNTIME_CLASS` has a value. The kind cluster of `setup.sh` has no Kata. Thus on that cluster the check gives `FAIL` lines, for example C2, and it is not a proof. The proof of section 10, item 2, comes only from the cluster mode.
- In the cluster mode, it refuses the names `chart` and `runtimeclass`. These two checks make objects that are not in a namespace of the run.
- In the cluster mode, it also refuses the name `faults`. That check changes the Role of warren and the firewall of the node.
- In the cluster mode, it also refuses the name `lifetime`. That check examines no function that depends on the runtime.
- The check `templates` is the program `templates.py` of specification 06, section 10.1. In the cluster mode, it shows R1 for the user templates (row C18 of section 6.2.5).
- For that check, `run.sh` gives the value `templates.rbac=true` in the two modes, as specification 06 tells. In the cluster mode, the nodes pull the image of its `allowedImages` from the public registry.

#### 6.2.2 Rules for the cluster mode

These rules give R8. Refer to O9.

| No. | Rule |
|---|---|
| M1 | Each run has an ID: 8 random hexadecimal characters. |
| M2 | `run.sh` makes three namespaces: `warren-check-<ID>-system`, `warren-check-<ID>-sandboxes`, and `warren-check-<ID>-target`. Each namespace comes from one create request that already has the labels of M3: `kubectl create namespace --dry-run=client -o json`, then `kubectl label --local -f - -o json`, then `kubectl create -f -`. Thus no namespace of the run exists without the label, and the guard of M5 and the delete of M12 find each one. If a name exists, the create request fails, and `run.sh` stops. |
| M3 | Each of the three namespaces has the label `warren.coderpunch.io/check-run: <ID>`. The sandbox namespace also has the two Pod Security labels of specification 02, section 4.3. The chart gets `sandboxNamespace.create: false`. |
| M4 | Each write of `run.sh` and of a check program is in one of the three namespaces. The programs only read these objects outside of them: Node, RuntimeClass, StorageClass, PersistentVolume, and the Services and the EndpointSlice of the API server and of the DNS. |
| M5 | Before a delete with `--all`, `common.py` reads the label of M3 on the namespace. It stops if the label is absent. This applies to the deletes of the check programs (`delete_all`) and to the delete of `run.sh` before each installation (the helper `common.py guard`). |
| M6 | The key of the run is the output of `openssl rand -hex 32`. `run.sh` writes it to a file in the temporary directory, and makes the Secret `warren-check-key` from the file. The chart gets `connectionKey.existingSecret.name`. The key is not in a command line and not in an output file. |
| M7 | Warren has only the `ClusterIP` Service of the chart. `run.sh` does not apply `nodeport.yaml`. The programs connect through the port forward of section 6.2.1, on the loopback address of the computer of the operator. |
| M8 | `networkPolicy.enabled` is `true`. `openWebUI.namespaceSelector` selects the first namespace of the run by the label `kubernetes.io/metadata.name`. `openWebUI.podSelector` has the label `warren.coderpunch.io/check-client: none`, which no pod has. `metrics.allowFrom` is empty. Thus no pod of the cluster can connect to warren. A port forward continues to operate (specification 02, section 4.7). |
| M9 | `logLevel` is `info`. The records that the checks read have the level `info` or `warn`. |
| M10 | The checks change no node: no address on a node, no pod with the network of the host, and no `docker` command. |
| M11 | `run.sh` stops if the storage class of the run does not have the reclaim policy `Delete`. The storage system then removes each PersistentVolume of the run with its volume. |
| M12 | At its end, `run.sh` saves the log of warren in the file `warren-<ID>.out`, removes the release with `helm uninstall`, and deletes the three namespaces by the label of M3. A `trap` does this also after an error and after an interrupt signal. The delete by the label applies from the first create request of a namespace: kubectl can report an error after the API server made the namespace. The log and `helm uninstall` apply only when the run made the first namespace. |
| M13 | After M12, `run.sh` lists each PersistentVolume whose claim was in the sandbox namespace of the run. The storage system removes a volume some time after the delete of its claim. Thus `run.sh` reads the list each 10 seconds, a maximum of 60 times (10 minutes). `TIME_FACTOR` does not change this time. The list must be empty at one of these reads. If it is not empty at the last read, or if kubectl cannot list the PersistentVolumes at the last read, `run.sh` writes a `FAIL` line and ends with the exit code 1. |

- The values of M3 and M6 to M9 are in the new file `test/cluster/values-cluster.yaml`. `run.sh` gives the names of the run with `--set-string`. The lists and the image are in the values file of the run (section 6.2.1).
- The release name is `warren`, as in the kind mode. The release namespace is the first namespace of the run.
- The times and the limits are the values of `values.yaml` of specification 02, section 7.3.
- The operator needs these permissions: make and delete namespaces, all operations in the three namespaces, and read the objects of M4.
- The `.out` files of a run have addresses of the cluster. Do not put them into the repository or into a public report. The record of section 6.3 has no addresses.

#### 6.2.3 Changes of the files in `test/cluster/`

The line numbers are approximate. They are the lines of the files before the changes of specifications 02 to 06: most are lines of commit 557e29b, and lines 54 and 74 of `lifecycle.py` are lines of commit a1b76b1 (specification 03). The changes of specifications 02 to 07 moved the lines. The subject of each row identifies the place. This also applies to the line numbers of sections 6.2.4 and 6.2.5. The changes of specifications 02 to 06 apply first.

- Specifications 03 and 05 add parts to `storage.py` and `lifecycle.py`. Specifications 04 and 06 add the programs `lifetime.py` and `templates.py`.
- The rules of the rows for `storage.py` and `lifecycle.py` also apply to the parts that specifications 03 and 05 add. The constants and the functions come from `common.py`, and each namespace name comes from a variable.
- In those parts, `restart_warren` replaces each `kubectl rollout` command, and the policy file of the run replaces `policies.yaml`.
- `lifetime.py` operates only in the kind mode (section 6.2.1). The values of that mode are the values of this time. Thus the program needs no change.

| File and lines | Change |
|---|---|
| `run.sh`, lines 10-11 and 17-47 | The two modes, the inputs, and the variables of section 6.2.1. The image build and the image copy are only for the kind mode. |
| `run.sh`, lines 28-36 and 49-62 | The policy file of the run, the rules of section 6.2.2, and the names `kata`, `runtimeclass`, and `faults`. The names and the default list of each mode (section 6.2.1). The result line of a check also has the number of `SKIP` lines. |
| `common.py` | New. Refer to section 6.2.1. |
| `isolation.py`, lines 5-7, 14-23, and 63-64; `storage.py`, lines 5-8, 13-15, and 31-35; `lifecycle.py`, lines 6-9, 13-15, 32, and 35 | The constants and the functions come from `common.py`. Each namespace name comes from a variable. |
| `lifecycle.py`, line 99 | The WebSocket address comes from `WARREN_URL`. |
| `isolation.py`, lines 80-81 and 90 | Only in the kind mode: the two addresses on the node, and the pod `onnode`. In the cluster mode, the two public addresses come from the variables. |
| `isolation.py`, lines 85-87 | The pod `inside` gets the security settings of the "restricted" Pod Security Standard. A cluster can enforce that standard in each namespace. |
| `isolation.py`, lines 82-89 | The listener of the pod `inside` listens on each address family of the pod, on its two ports. One server is for `0.0.0.0`. A second server is for `::`, with `AF_INET6` and the socket option `IPV6_V6ONLY`. If the bind to `::` fails, the listener continues with the first server only. |
| `isolation.py`, lines 88 and 92 | The pods are in the namespace of `TARGET_NAMESPACE`. In the cluster mode, the program does not make the namespace (rule M2), and it waits for 1 pod. In the kind mode, it makes the namespace and waits for 2 pods, as at this time. |
| `isolation.py`, line 109 | In the kind mode, the policy `database` gets one `cidr` entry for each address of `status.podIPs` of the pod `inside`. The prefix is `/32` for IPv4 and `/128` for IPv6. Each entry has the port 8000. In the cluster mode, it gets one entry of the pods form (`policies.md`, section 14.1): `namespace` is the value of `TARGET_NAMESPACE`, `podLabels` is `app: inside`, and `ports` is `[8000]`. The pod `inside` already has that label (line 85). Cause: K11. |
| `isolation.py`, lines 93, 148-151, and 160 | The program reads each address: `status.podIPs` of a pod and `spec.clusterIPs` of a Service. |
| `isolation.py`, lines 186-187 | The probes do not use the address of the kind node. They use each address and the port of the EndpointSlice `kubernetes`. They also use the port 10250 on each `InternalIP` and `ExternalIP` of each Node. |
| `isolation.py`, lines 180-190, 201, 208, 219, 222-223, 269, and 273 | Each probe runs for each address of its destination, thus for IPv4 and for IPv6. The name of a check gets the family, and not the address. The program prints one line for each address family of the destination. A destination with no address gives a `FAIL` line. The check of line 209 becomes two checks: one for the Kubernetes API, and one for the address of `PUBLIC_OK_ADDRESS`, which can be a `SKIP` line (section 6.2.4). |
| `isolation.py`, lines 57-61, 193, and 225 | `resolve` uses `getaddrinfo`. The check compares the result with all `clusterIPs` of the Service. |
| `isolation.py`, lines 198-200 | `from_pod` selects the address family from the address, as `probe` does. |
| `isolation.py`, lines 174-177 | The command gets `--dry-run=server`. A cluster that does not refuse the pod then makes no privileged pod. |
| `isolation.py`, lines 194-195, 209, 217, 224, 276, and 285 | The public addresses come from `common.py`. Refer to section 6.2.4 for a run with no such address. |
| `isolation.py`, lines 236-239 | With `RUNTIME_CLASS`, the two results are `INFO` lines (section 6.2.4). |
| `isolation.py`, lines 142-145 and 277-281; `storage.py`, lines 218-219 and 234-241; `lifecycle.py`, lines 134-135 | `restart_warren`, the policy file of the run, and the namespace variables. |
| `storage.py`, lines 225-226 | The check counts only the PersistentVolume objects whose `spec.claimRef.namespace` is the sandbox namespace. |
| `isolation.py`, line 170; `lifecycle.py`, line 74 | The check for the key in the sandbox does not look for the fixed text of the kind key. The sandbox prints the SHA-256 digest of each value of its environment, and of each part of 16 characters or more of such a value (`common.ENV_DIGESTS`). The program compares them with the digest of the key of the run. Only a full result line counts (`common.key_in_digests`): the text of an error is no result, and the check then fails. A value that is not UTF-8 gets the digest of its bytes. The key does not go into the sandbox. |
| `lifecycle.py`, line 54 | The client time limit is 60 seconds, multiplied by `TIME_FACTOR`. Warren waits a maximum of 50 seconds for a start before it gives 503. A cold start with Kata and a new volume can take more than 10 seconds (row C16). |
| `templates.py` (specification 06) | The constants and the functions come from `common.py`. Each namespace name comes from a variable. `restart_warren` replaces the `kubectl rollout` commands. With `RUNTIME_CLASS`, step 5 also does the reads of row C18 (section 6.2.5). |
| `kata.py` | New. Refer to section 6.2.5. |
| `runtimeclass.py` | New. Refer to section 6.4. |
| `faults.py` | New. Refer to section 6.5. |
| `values-cluster.yaml` | New. Refer to section 6.2.2. |
| `README.md` | The two modes, the variables, the rules of section 6.2.2, the lines `SKIP` and `INFO`, the inspections of section 6.3, and the limits. The rules N1 to N6 of section 6.2 for the manual checks. |

#### 6.2.4 The lines `SKIP` and `INFO`

A check program prints one line for each check. The line type `SKIP` is new, and the line type `INFO` gets a fixed form:

- `SKIP <name>: <cause>`. The program did not do the check.
- `INFO <name>: <fact>`. The program recorded a fact, and the fact is not a failure.

The programs also print progress lines `INFO <text>` with no colon after a name, for example `INFO wait for the idle reaper (about 2.5 minutes)`. Such a line is not a fact. The command `common.py record` of section 6.3 copies only the `INFO` lines that have the text `: `.

A program with `SKIP` and `INFO` lines and no `FAIL` line has the exit code 0. A check with a `SKIP` line is not a proof. The record of section 6.3 names each `SKIP` line.

| Checks | Condition | Result |
|---|---|---|
| `isolation.py`, lines 194, 209 (second part), 217, 224, 276, and 285 | Cluster mode, and `PUBLIC_OK_ADDRESS` is empty | `SKIP` |
| `isolation.py`, line 195 | Cluster mode, and `PUBLIC_BLOCKED_ADDRESS` is empty | `SKIP` |
| `isolation.py`, lines 236-239 (the policy `userns`) | `RUNTIME_CLASS` has a value | `INFO`: if the sandbox started, and the content of `/proc/self/uid_map`. Refer to section 5.4 and to O10. |
| Each probe for IPv6 | The cluster has no IPv6 address | No line for the probe. One `INFO` line gives the address families of the cluster. |
| C12 and C16 of section 6.2.5 | Always | One `INFO` line with the measured result, and the `PASS` or `FAIL` line |
| C4, C5, and C10 of section 6.2.5 | Always | One `INFO` line each: the owner of the file and the groups of the sandbox (C4), the time from the write to the stop of the pod (C5), and `overhead.podFixed` of the RuntimeClass object (C10) |

#### 6.2.5 The checks for Kata

The check `kata` is the new program `test/cluster/kata.py`. It needs `RUNTIME_CLASS`.

- It adds its policies to the ConfigMap `warren-test-policies` before the marker of `isolation.py`, as that program does. `policies.yaml` keeps its five policies.
- Its policies are `kata-small` and `kata-memory`. The two have `scope: user` and ephemeral storage.
- For row C4, it uses the policy `personal` of `policies.yaml`, which has a persistent home directory. Its user `kata-user` is a user that no other check has.
- `kata-small` has a home directory of `64Mi` and an idle time of 1 hour. Thus the idle time of the base values does not stop its pod in the wait of row C5. `kata-memory` has a memory limit and a memory request of `512Mi`.
- With `TIME_FACTOR`, these times of the table become longer: the 30 minutes and the 5 minutes of C5, the 2 minutes of C6, and the 60 seconds of C12.
- Two times do not change. The limit of 50 seconds of C16 is the time that warren waits for a start before it gives 503, a constant of warren. A longer limit does not examine warren. The interval of 30 seconds of C5 keeps the sandbox in use.

For the check `kata`, `run.sh` installs warren with the base values of specification 02, section 7.3, and no more values. The values file of the run also applies (section 6.2.1). In the cluster mode, `values-cluster.yaml` also applies (section 6.2.2).

| No. | Subject | Program | Procedure | `PASS` rule | Shows |
|---|---|---|---|---|---|
| C1 | The class of the pods | `kata.py` | Send one request to a sandbox of the run, so that one sandbox operates. Read each sandbox pod, and the log of warren. | Each pod has `RUNTIME_CLASS` in `spec.runtimeClassName`. The log has the record `the cluster applies network policies` with that class in `runtime_class`. | R1, R2 |
| C2 | The kernel | `kata.py` | Run `uname -r` in a sandbox. Read `status.nodeInfo.kernelVersion` of the node of its pod. | The two values are different. | The sandbox is in a microVM. |
| C3 | The network rules | `isolation.py` | The full program, with the probes of section 6.2.3. | No `FAIL` line. This includes the check `alice can use the DNS of the cluster`. | Result 2 of section 3, result 11 of section 3.1, O8, K11, the connections from a sandbox (section 5.2.8) |
| C4 | A persistent home directory | `storage.py`, `kata.py` | The full program `storage.py`. Then `kata.py` uses the policy `personal` with a user of its own (`kata-user`). That policy has a persistent home directory. `kata.py` writes a file, stops the sandbox, starts it again, and changes the file. | No `FAIL` line. The file has its content after the start, and the change is successful. | F7, result 10 of section 3: the group of the files is correct through `virtio-fs` |
| C5 | Ephemeral storage with a small size | `kata.py` | Start a sandbox of `kata-small`. Send one request each 30 seconds for 30 minutes, and write no data. Then write 128 MiB to the home directory. | After the 30 minutes, the pod has the same UID. After the write, that pod is gone in 5 minutes or less. The cause is the size limit: the pod has the status reason `Evicted`, or the log of warren has the record `sandbox deleted` with the reason `failed`. | S2, O4 |
| C6 | Annotations | `kata.py` | Make three pods in the sandbox namespace with the class, the "restricted" settings, and the same limits. The second pod has the annotation that asks for 4096 MiB of memory. The third pod has the annotation that asks for no seccomp in the guest. Read `/proc/meminfo` and `/proc/self/status` in each pod. | The second pod has one of two results. It does not start in 2 minutes. Or its `MemTotal` value is different from the value of the first pod by less than 64 MiB. The third pod starts, and it has `Seccomp: 2`. | S3 |
| C7 | The root file system and `/tmp` | `isolation.py`, lines 166-168 | No change | The `PASS` lines of this time | The security settings apply in the microVM. |
| C8 | Seccomp in the guest | `isolation.py`, line 169 | No change | A process of the sandbox has `Seccomp: 2`. | S9 |
| C9 | Virtual machines in the guest | `kata.py` | In a sandbox, look for `/dev/kvm`, and for `vmx` and `svm` in `/proc/cpuinfo`. | The device is absent, and the two words are absent. | S5 |
| C10 | The RuntimeClass object | `kata.py` | Read the object and a sandbox pod with its node. | `scheduling.nodeSelector` has one entry or more, and the node has those labels. `overhead.podFixed` has `cpu` and `memory`, and the pod has the same values in `spec.overhead`. | S6, S7 |
| C11 | The overhead in a ResourceQuota | `kata.py` | Make a ResourceQuota with a large `requests.memory` in the sandbox namespace. Start a sandbox. Read `status.used`. Delete the ResourceQuota, also after an error. `run.sh` also deletes it before each installation. | The used value is the sum of the memory requests and the memory overheads of the pods of the namespace. | F10, S7 |
| C12 | The memory limit | `kata.py` | In a sandbox of `kata-memory`, a process writes to 768 MiB of memory. Then send the command `echo ok`. | The command gets the status 200 in 60 seconds or less. The `INFO` line tells if the pod is the same pod. | Section 5.5 |
| C13 | A terminal WebSocket | `lifecycle.py` | The full program | No `FAIL` line | The data path through the `tap` interface |
| C14 | The port proxy | `kata.py` | Start an HTTP server on a port in a sandbox. Get a file with `/proxy/{port}/{path}`. | The status 200, and the content of the file | The same |
| C15 | A file transfer | `kata.py` | Send 64 MiB of random data with `POST /files/upload`. Get the file with `GET /files/view`. | The two SHA-256 values are the same. | The same |
| C16 | The time of a cold start | `kata.py` | Measure the first request of a second user. Then read the events of the pod. | Less than 50 seconds. The `INFO` line gives the time. It also tells if the node of the pod had the image: the event `Pulled` with the text `already present`. | Section 5.5 |
| C17 | The images | `isolation.py`, lines 155-156 and 228-232 | No change | The `PASS` lines of this time | O5 |
| C18 | A user template | `templates.py` | The full program of specification 06, section 10.1. In step 5, read the pod of the template. Run `uname -r` in its sandbox, and read `status.nodeInfo.kernelVersion` of its node. | No `FAIL` line. The pod has `RUNTIME_CLASS` in `spec.runtimeClassName`. The two kernel values are different. | R1 for the user templates |

- The annotations of C6 are `io.katacontainers.config.hypervisor.default_memory` and `io.katacontainers.config.runtime.disable_guest_seccomp` (F14).
- The first one is an annotation for the hypervisor, and the second one is an annotation for the runtime (F19). Each one has a pod of its own.
- The Kata key of S3 stops only the first one. Thus the third pod fails for a runtime that has only the Kata key, and not the two keys of the container runtime.
- The three pods of C6 use the sandbox image with the command `sleep`. The policy of the namespace refuses their connections. `kata.py` deletes them.

### 6.3 Inspections and the record

A check program has no access to a node. Thus the administrator of the cluster does these inspections, and gives the results to the person who makes the record.

| No. | Inspection | Correct result | Shows |
|---|---|---|---|
| I1 | List the RuntimeClass objects, and the pods of all namespaces that have the class for sandboxes. Read the entries of the container runtime on a node. List the directory `config.d` next to the Kata configuration file of the runtime. | No other RuntimeClass object has the same handler. Only pods of a sandbox namespace have the class. No other entry uses the same Kata configuration file. The directory has only files of the runtime for sandboxes. | R7, S1, S2 |
| I2 | Read the entry of the container runtime, and the Kata configuration file of the runtime with its drop-in files. | The entry has `privileged_without_host_devices = true`, `pod_annotations = []`, and `container_annotations = []`. The configuration has `enable_annotations = []` and `debug_console_enabled = false`. | S3, S4, S5 |
| I3 | Read `seccomp_sandbox` in the Kata configuration file. On a node, read the line `Seccomp` in `/proc/<PID>/status` of the hypervisor process of a sandbox. | The key has the value of F15. The line has the value 2. | S10 |
| I4 | On each node of the runtime, read the size of `/dev/shm`, and the allocatable memory of the Node object. Read also the sum of the memory requests of the pods on that node that do not have a Kata class. | The size of `/dev/shm` is not less than the allocatable memory minus that sum, and not more than the allocatable memory. | S11 |
| I5 | Read the ResourceQuota of the sandbox namespace of the installation. | The memory sum includes the overhead of S7 for the maximum number of sandboxes. | S8 |
| I6 | Read `sandbox_cgroup_only`, `overhead_memory`, and `overhead_vcpus` in the Kata configuration. Read `overhead.podFixed` of the RuntimeClass object. On a node, read `/proc/<PID>/cgroup` of the hypervisor process and of the `virtiofsd` process of a sandbox. | The first key has the value `true`. Each value of `podFixed` is more than its Kata key. Each of the two processes is in the cgroup of the pod of the sandbox, and not in `/kata_overhead`. | S7, S12 |

The record is in `isolation.md`, in the new section of section 8 (section 2.3.9 of that document). It has:

- The date and the commit of warren (rule N6 of section 6.2).
- The Kata release of the nodes, the hypervisor, the name of the class, the Kubernetes version, the network plugin, and the storage system.
- For each check: the numbers of the `PASS`, `FAIL`, and `SKIP` lines, and each `SKIP` line with its cause.
- The result of each row C1 to C18 and of each inspection I1 to I6.
- The values of `overhead.podFixed`, `overhead_memory`, and `overhead_vcpus`.
- The `INFO` facts: each `INFO` line of the five checks that has the text `: ` (section 6.2.4). Examples are the policy `userns`, C4, C5, C10, the memory limit (C12), and the time of a cold start (C16).
- No address, no host name, and no key.

The command `python3 test/cluster/common.py record` prints the form of the record. It fills in the date, the commit, and the lines of the `.out` files of the five checks. It does not use a file of the kind mode, a file of a run with no runtime class, and a file with a different commit or a different runtime class than the newest file. It shows a check whose program stopped before its end as not complete. It replaces each address with `<address>`. The person who makes the record adds the facts of the cluster and the results of the inspections.

### 6.4 The check `runtimeclass`

The new program `test/cluster/runtimeclass.py` operates only in the kind mode. It proves sections 5.2.7 and 5.3 on a cluster, with no Kata. It also gives the fact of O18.
For this check, `run.sh` installs warren with the base values of specification 02, section 7.3, and no more values.

The program makes two RuntimeClass objects, and it adds three policies to the ConfigMap `warren-test-policies`:

| Policy | `runtimeClassName` | RuntimeClass object |
|---|---|---|
| `no-class` | `warren-check-absent` | None |
| `no-handler` | `warren-check-no-handler` | It has the handler `warren-check-none`. No node has that handler. |
| `class-ok` | `warren-check-runc` | It has the handler `runc`, which the node of kind has. |

Part 1, section 5.2.7. The program waits a maximum of 10 minutes for the value 1 of the metric for the class `warren-check-runc`. `TIME_FACTOR` multiplies these 10 minutes. It does not change the 15 minutes of the next table, because the `PASS` rules count the log records and the test pods in that time.

| Check | `PASS` rule |
|---|---|
| The metric `warren_network_test_proven` | The value 1 for the empty label and for `warren-check-runc`. The value 0 for the two other classes. |
| `GET /readyz` | The status 200. The body has the line `ok`, and one line for each of the two other classes with the name of the class. |
| A request with the policy `class-ok` | The status 200 |
| A request with the policy `no-class`, and one with `no-handler` | The status 503 with the header `Retry-After`. A WebSocket gets the close code 1013. |
| The pods of the sandbox namespace | No sandbox pod has one of the two classes. |
| The log of warren after 15 more minutes | For each of the two classes: 1 or 2 records with the message `warren cannot test if the cluster applies network policies`. |
| The test pods. The program lists them each 10 seconds in the two wait times. | The program sees 6 different test pods or less for each of the two classes. No test pod is older than 7 minutes. |
| `INFO`, class `warren-check-absent` | The problem text of the class. It tells if Kubernetes refused the create request. |
| `INFO`, class `warren-check-no-handler` | The phase of the test pod, the status of its condition `PodReadyToStartContainers`, and the reasons of its events |

Part 2, section 5.3. The class `warren-check-runc` has the proof. The program then deletes its RuntimeClass object. Each request of this part has the policy `class-ok` and one user who had no sandbox before.

| Check | `PASS` rule |
|---|---|
| The requests before the wait | Each one fails. The program sends 2 such requests or less. Warren has no pod for the sandbox after the record with the count 2. |
| The next request, less than 5 seconds after the record with the count 2 | The status 502 with the text `The terminal cannot start. Tell an administrator.` |
| A WebSocket in the same wait | The close code 1011 with the same text |
| The start operation of the management API in the same wait | The status 502 with the text `The sandbox did not start. Examine the log of warren.` |
| The log of warren | Exactly 2 records `a sandbox did not start` for the sandbox, with `runtime_class` = `warren-check-runc` and the counts 1 and 2 |
| The pods of the sandbox namespace during the wait | Warren makes no pod for the sandbox. |

- The program sends one request, and it then waits until warren has no pod for the sandbox. It does this again until the log of warren has the record with the count 2.
- If Kubernetes refuses the create request, the two failures are events A of section 5.3, and each takes less than one second. The program sends 2 requests.
- If Kubernetes makes the pod and the pod does not start, the two failures are events B. The program then waits for the times of section 5.3.
- If the pod gets the phase `Failed`, one request can get the two failures (section 5.3). The program then sends 1 request.
- The wait after the second failure is 5 seconds (section 5.3). `TIME_FACTOR` does not change it.
- Thus the program sends the three calls of the wait at the same time, immediately after the log has the record with the count 2.
- The three calls are the next request, the WebSocket, and the start operation of the management API.
- At its end, the program deletes its RuntimeClass objects and removes its policies.

The time of the check:

- The check takes approximately 25 minutes when Kubernetes refuses the create request. These are the two wait times of part 1.
- It takes a maximum of approximately 50 minutes when Kubernetes makes the pod. Part 2 then waits 2 times for the time of `--start-timeout`, which is 10 minutes with the base values (the default of the flag). Thus part 1 takes a maximum of approximately 25 minutes, and part 2 approximately 20 minutes more.
- The time limit of the job of specification 01, section 7, must include this time (`timeout-minutes`). This work changed that value from 150 to 200 (section 7).

### 6.5 The check `faults`

`test/cluster/faults.py` is a check for the kind mode only. It examines warren while something around it is wrong. `run.sh` runs it as the last check of the default list, with the base values and `limits.idleTimeout=10m`. In part 1, alice sends no request while the new process of warren waits for its next test. With the idle time of the base values (90 seconds), that process can stop her sandbox in this time. The check takes approximately 10 minutes. It needs no Kata and no runtime class.

It is in this document because part 1 examines the result of O27. Parts 2 and 3 examine the rules of `isolation.md`, section 10, for an address that a different pod can get.

| Part | Steps | Expected result |
|---|---|---|
| 1 | Alice has a sandbox. A network policy of a different owner selects all pods of the sandbox namespace and permits each source. Warren starts again. | The new process of warren is not ready. Its readiness page and its log give the name of the policy. The process with an earlier result continues, and its log also gives the name of the policy. After that record, alice uses her sandbox. A new sandbox does not start, because the configuration does not accept the policy. |
| 1 | The policy gets the exception for the test pod (`isolation.md`, section 3.6). | The new process becomes ready, and alice has the same sandbox. |
| 2 | The Role of warren loses `list` and `watch` for pods, and a reset ends the connections of warren to the API server. | Alice uses her sandbox that operates, and her open terminal operates. |
| 2 | The pods of alice and bob go away, and two pods of a different namespace get their addresses. Alice sends a read and a write. Bob opens a terminal. | The two different pods get no request, no key, and no text of alice. |
| 2 | The Role gets its verbs again. | Alice gets a new sandbox with her files. |
| 3 | The API server refuses the connections of warren for 40 seconds, and then gives no answer for 80 seconds. | Each request of alice gets the status 200, and none takes 5 seconds. Alice keeps the same sandbox. The log of warren shows that her requests use the last known address of the sandbox. Her open terminal operates, and also a new terminal that opens after that record, in that time and after it. |

Part 2 needs Calico: the annotation `cni.projectcalico.org/ipAddrs` gives a pod the address. `setup.sh` installs Calico.

Part 2 needs two users. After the answer that a pod is gone, warren sends nothing more to that pod. The requests of alice give that answer, thus a terminal of alice after them examines nothing. The two different pods also get a control request of the program. Without it, an empty log does not show that no request came.

Each part corrects the cluster at its end, also after Ctrl+C and after the signal `TERM`. If the program cannot do that, for example after the signal `KILL`, `run.sh` corrects the cluster before the next check. It removes the network policy, the namespace, and the firewall rule, and Helm corrects the Role.

## 7. Changes

Code:

| File | Change |
|---|---|
| `internal/kube/canary.go` | `classList` and the record of a class (sections 5.2.1 and 5.2.2). The parameter `class` of `checkEnforcement`, `examineEnforcement`, and `buildCanary`, the base policy as a source of the settings of the test pod of a named class, and of the class "no value" when the list of the classes also has a named class (`namedClassInUse`, section 5.2.3, O24). In `buildCanary`, the memory request of the test pod of a named class is its memory limit, `512Mi` (section 5.2.3). `enforcementStep`, `dueClass`, `retryWait`, `syncClasses`, and the warning rule in `examineEnforcement` (section 5.2.4). The new case and the message in `canaryProblem` (section 5.2.7). `classReport` (section 5.2.6), and the calls of `permitSearch` in `checkEnforcement` (section 5.2.9). |
| `internal/kube/permit.go` | New file: `canaryConnection`, `permitSearch`, `maybePermittedError`, `proofPolicies`, and `sourceAddress` (section 5.2.9). |
| `internal/kube/manager.go` | The map `classes` in place of the fields `enforcement` and `testProblem`. The field `proof` (section 5.2.9). The loop `runEnforcementTests` calls `enforcementStep` (section 5.2.4). `classProven`, `readyFor`, and the class in `Acquire`, `tryAcquire`, `start`, `startBy`, and `Restart` (section 5.2.5). `Ready`, `NotReadyReason`, `Readiness`, and `lastResults` (section 5.2.6). |
| `internal/kube/manager.go` | `countStartFailureLocked`, `logStartFailure`, `podStartFailed`, `startWait`, `startFailures`, `backoff`, `errPodRefused`, the fields `leased` and `failed`, and the wait in `tryAcquire`, `start`, `startBy`, and `Restart`. `Restart` examines the wait before it stops the pod (section 5.3, item 10, O23). `startFailed`, which only the unit tests call. |
| `internal/kube/reaper.go` | The stop of a pod of a previous version needs the proof of the class of that pod (section 5.2.5). The call of `syncClasses` in each run (section 5.2.1). The removal of old records, `warnNoSandbox`, and the field `runtime_class` in `startError` (section 5.3). `reportClasses` (section 5.1). |
| `internal/backend/backend.go` | The new error value `ErrStartFailed`. |
| `internal/proxy/proxy.go`, `internal/proxy/ws.go` | The replies for `ErrStartFailed` (section 5.3). |
| `internal/api/api.go` | The reply for `ErrStartFailed` (section 5.3). |
| `internal/metrics/metrics.go` | The gauges `warren_network_test_proven` and `warren_network_test_last_result_timestamp_seconds` (section 5.2.6). |
| `internal/policy/policy.go` | The method `RuntimeClasses` of `policy.Store` (section 5.2.1). The method `Policy.ClassWarning` (section 5.4). |
| `internal/template/` (specification 06) | The methods `RuntimeClasses` and `Base` of `template.Source` (section 5.2.1). |
| `cmd/warren/main.go` | The function `readyzHandler` (section 5.2.6). The function `warnUserNamespaceClass`, and its calls in `run` and in `watchPolicies` after each read of the policy file that warren accepts (section 5.4). |
| The test files of these packages | The tests of section 6.1, and the changes of the test helpers that section 6.1 gives. |

Cluster checks, in `test/cluster/`:

| File | Change |
|---|---|
| `run.sh`, `isolation.py`, `storage.py`, `lifecycle.py`, `templates.py`, `README.md` | The changes of section 6.2.3. |
| `common.py`, `kata.py`, `runtimeclass.py`, `faults.py`, `values-cluster.yaml` | New files (sections 6.2.1, 6.2.2, 6.2.5, 6.4, and 6.5). |

Documents:

| File | Change |
|---|---|
| `docs/isolation.md`, section 1 | The row "Proof": warren does the test for each runtime class in use. It starts no sandbox of a class that has no proof. |
| `docs/isolation.md`, section 2.2 | The limit of `userNamespace: true` together with a class for virtual machines (section 5.4). |
| `docs/isolation.md`, section 2.3 | The new section of section 8 of this specification. |
| `docs/isolation.md`, section 3.6 | What an accepted network policy must not permit, and an example that excludes the test pod. Exclude it from each policy of a different owner (section 5.2.9). |
| `docs/isolation.md`, section 4 | One test, one test pod, and one result for each class. The settings of the test pod of a class. The retry wait and the rule for the warning. The retry wait has a maximum of 15 minutes when the test pod does not start, also with no runtime class (E1 of section 5.8). A new start of warren does the test immediately. The replies for a class with no proof. The definition of "ready", the body of `/readyz`, and the metrics. The network policies that can permit warren (section 5.2.9). The limits of the test. The effect of `--skip-network-policy-test` on each class. |
| `docs/isolation.md`, section 5 | The last condition of "not ready": no class has the proof. |
| `docs/isolation.md`, section 7 | The count and the wait for a sandbox that does not start (section 5.3), for the reasons `failed`, `start_error`, and `not_ready`. |
| `docs/isolation.md`, section 8 | The condition "the new version has the proof" becomes "the runtime class of the pod has the proof". Warren examines the two conditions for each pod (section 5.2.5). While one condition is not true for a pod, the new version does not use the reason `no_network_policy` for that pod. Without the policy of the namespace, the new version is not ready. A class with no proof alone does not make it not ready (section 5.2.6). |
| `docs/isolation.md`, section 9 | Warren can make one test pod for each class, one after the other. The permissions in the sandbox namespace do not change. The Role `<release>-self` gets one more permission (O28). |
| `docs/threat-model.md`, section 3 | Item 3: warren tests each runtime class in use. Item 5: with a Kata class, the runtime has the settings of section 5.7. |
| `docs/threat-model.md`, section 4.2 | The row about an error of the kernel refers to the new section, and it gives what a microVM does not protect. |
| `docs/threat-model.md`, section 4.3 | The row "The cluster ignores network policies": the test is for each class. What stays open: the test examines one node for each class, and no connections from a pod. The cluster checks prove that direction, with the rules N1 to N6 (sections 5.2.8 and 6.2). This row and the row on a policy of a different program: while such a policy permits warren, warren cannot find that the network plugin stopped (section 5.2.9). |
| `docs/threat-model.md`, section 4.4 | A new row: with Kata, the size of `/dev/shm` of a node limits the memory of all microVMs (section 5.5, S11). A second new row: the Kata processes on the node have the limits of the pod only with `sandbox_cgroup_only = true` (S12). The row of a user template that never becomes ready: the count and the wait of section 5.3 are a protection. What stays open: the count is for one sandbox. Thus each sandbox of the template gets 2 attempts with no wait: for the scope `user`, each user; for the scope `chat` or `model`, each new chat ID or model ID; for the shared scope, all users together. The limits for the sandboxes of each user and for all sandboxes limit the pods. |
| `docs/threat-model.md`, section 6 | Item 3: read the result for each class. Item 8 refers to the new section. Item 9: the ResourceQuota includes the overhead (S8). |
| `docs/templates.md`, section 1, item 10 | After 2 start failures of one sandbox, each next start of that sandbox has a wait (section 5.3). The count is for one sandbox, and not for each template. |
| `docs/policies.md`, section 4 | The row of `runtimeClassName` refers to `isolation.md`. It tells that the value of `defaults` also applies to the user templates (section 5.1), and it gives the warning of section 5.4. |
| `docs/policies.md`, section 6 | The rule for the memory request of a policy with a Kata class (section 5.5). The last line: after 2 start failures, the next start has a wait (section 5.3). A start failure includes each refusal of an admission step: a RuntimeClass that does not exist, the Pod Security Standard, a LimitRange, and a ResourceQuota that is full. After 2 such refusals, a sandbox has the wait also when the cause is a full quota. |
| `docs/policies.md`, section 10 | A start or restart operation in the wait gets the status 502 (section 5.3). A restart needs the proof of the class of the policy. |
| `docs/policies.md`, section 11 | A change of the class: the pods that operate keep their class, and warren writes a warning (section 5.1). |
| `docs/policies.md`, section 13 | The metrics `warren_network_test_proven` and `warren_network_test_last_result_timestamp_seconds`. |
| `docs/install.md` (specification 02) | One paragraph: the runtime class, the result for each class in `/readyz`, and the metrics for an alert. It refers to `isolation.md`. Sections 3.4, 6, 6.1, and 9.1: the network policies that permit warren, and the read of `/readyz` before an upgrade (section 5.2.9). The file `NOTES.txt` of the chart also tells about a line after `ok`. |
| `docs/feature-parity.md`, section 9, row "Runtime class" | Remove the sentence "No test starts a sandbox with a runtime class on a cluster." Remove the sentence that starts with "Not in the code at this time:". Say that warren does one test of the network plugin for each runtime class in use, and that the check `runtimeclass` starts a sandbox with a runtime class on the kind cluster. The Kata configuration is "tested" only after the record of section 6.3 exists. The row then gives the date and the commit of the record (rule N6). |
| `docs/feature-parity.md`, section 14, row of the NetworkPolicy objects | Remove the last three sentences of the note. The first of them is "The test pod has no runtime class at this time." Write in their place: "Warren does one test for each runtime class in use (`isolation.md`, section 4)." |
| `docs/specs/01-end-to-end-test.md`, section 7 | The value 200 of `timeout-minutes`, and the times of the checks `runtimeclass` and `faults` (sections 6.4 and 6.5). The rule for the default list of `run.sh` has the exception of the check `kata` (section 6.2.1). |
| `docs/specs/02-helm-chart-and-image.md`, section 7.3 | Steps 3 and 4 refer to the policy file and the values file of the run (section 6.2.1). The row `isolation` gives the blocked address in the values file of the run. The rows `runtimeclass`, `faults`, and `kata`. The default sequence ends with `faults`. The section refers to the second mode of section 6.2. The rule for a new check has the exception of the check `kata`. |
| `docs/specs/README.md`, section 1, and `docs/specs/06-writable-templates.md`, the status line and sections 4, 7.6, 9, and 13 (O13) | The texts that said that the work of 07 comes later now describe the result: the warning of section 5.4 for `templates.base`, the readiness of section 5.2.6, and the count and the functions of section 5.3. |
| `.github/workflows/e2e.yml` (specification 01) | The key `timeout-minutes` gets a value that includes the times of the check `runtimeclass`, a maximum of 50 minutes more (section 6.4), and of the check `faults`, approximately 10 minutes more (section 6.5). The rule is in specification 01, section 7. |

## 8. Documentation

In this section, a section number with no document name is a section of this specification.

`isolation.md`, section 2.3, becomes a full section "Runtime class and Kata Containers" with these parts:

1. What a microVM adds, and what it does not add. The network rules, the limits, and the rules for the response of a sandbox continue to be necessary.
2. Requirements of the cluster: nodes that can start virtual machines, an installation of Kata, and a runtime and a RuntimeClass object that are only for sandboxes.
   - With Cilium as the replacement of kube-proxy, the text also gives the setting `socketLB.hostNamespaceOnly`. Without it, a Kata sandbox has no DNS (result 11 of section 3.1).
   - The text has no address and no host name of a cluster.
3. Which hypervisor and which shim to use (F2), and why Firecracker is not the first selection (F3).
   - The requirements S1 to S12 for the runtime of the sandboxes (section 5.7). The text tells that warren cannot examine them.
   - The text tells the administrator not to give a general class of `kata-deploy` to a policy (section 5.1).
   - The Kata facts F14 to F20 with their sources. The facts of section 3 are for the release `4.4.0`. Read the sources again for the Kata release of the nodes, and record that release.
4. The three places for the key (section 5.1), the class of the user templates, and the result of a change of the class.
5. Resources: the size of a microVM (F17), the overhead (F10, S7), the cgroup of the Kata processes (S12), and the ResourceQuota (S8). Also the size of `/dev/shm` (S11), and the rule for the memory request of a policy and of the user templates (section 5.5).
6. Seccomp: the two settings S9 and S10, and the result of the default configuration of Kata (F14, F15).
7. Limits: the user namespace (section 5.4), ephemeral storage (F6), and the functions that the cluster check did not prove.
   - The text tells the administrator not to rely on `userNamespace: true` together with a class for virtual machines.
   - With a block mode for `emptyDir`, F6 applies to each sandbox and to the test pod (result 3 of section 3). Such a class can get no proof, because Kubernetes stops the test pod.
8. A class that does not operate: the result for the users, the body of `/readyz`, the metric, and the log records (sections 5.2.7 and 5.3).
   - After the administrator corrects the fault, the class gets its proof at the next test. That test comes after a maximum of 15 minutes. The next test of a class that kept its proof comes one hour after its last test.
   - A new start of warren (`kubectl rollout restart`) does the test immediately.
   - The text tells that a full ResourceQuota is also a start failure of a sandbox (section 5.3).
9. The record of the cluster check and of the inspections (section 6.3), and the rules N1 to N6 for the manual checks (section 6.2).

`isolation.md`, section 4, describes the test for each runtime class. It gets these parts:

1. The classes in use, and the test pod of a class (sections 5.2.1 and 5.2.3).
2. The sequence of the tests, the retry wait, and the rule for the warning (section 5.2.4).
3. The class that a request needs, and the replies for a class with no proof (section 5.2.5).
4. The definition of "ready", the body of `/readyz`, and the metrics (section 5.2.6).
5. The limits of the test: it examines one node for each class, and only the first address of the test pod. It does not examine connections from a pod. The cluster checks examine that direction (section 5.2.8). The limits also give the network policies that warren cannot exclude, and the causes that it cannot see (section 5.2.9).

Section 7 gives each other document change.

## 9. Open items

| No. | Item |
|---|---|
| O1 | The question was the platform of the nodes. The owner answered on 2026-11-28: K3s on hardware. Refer to section 3.1. |
| O2 | The owner decided on 2026-11-29: the sandboxes get a runtime and a RuntimeClass object of their own (R7, section 5.7). The hypervisor is QEMU with the `runtime-rs` shim, as the cluster has it. This document does not describe the use of the CI runtime for sandboxes. The change in the infrastructure repository is necessary before the cluster check. |
| O3 | The owner gave the rule for a permanent design on 2026-11-29. From that rule, the owner decided: warren does one test of the network plugin for each runtime class in use, and a sandbox starts only when its class has the proof (R2, section 5.2). |
| O4 | The public repository answered one part on 2026-11-29: the runtime `kata-ci` of the cluster has a block mode for `emptyDir`, thus F6 applies to it (section 3.1). Fact to get from the cluster check: the result with the runtime for sandboxes. |
| O5 | Fact to get from the cluster check: if the default image and the default start command operate in a Kata virtual machine with no change. |
| O6 | The question was the exact requirements of a node for Kata. The Kata installation guide answered on 2026-11-28: fact K1 of section 3.1. For the cluster of the owner, K10 shows that the playbook installs Kata only on an `x86_64` node with `/dev/kvm`. |
| O7 | The question was the storage class of the cluster. The public repository answered on 2026-11-29: the storage is Longhorn (K6, result 6 of section 3.1). |
| O8 | Fact to get from the cluster check, with Cilium: a sandbox in the `internet` mode cannot connect to a pod, a node, or a service of the cluster. The fact is for IPv4 and for IPv6. At this time, `isolation.py` examines only the first address of each object. The work of section 6.2.3 adds the probes for each address of the two families. It also makes the listener of the pod `inside` operate for the two families. In the cluster mode, the policy `database` uses the pods form (K11), which applies to the two families. |
| O9 | Decided on 2026-12-04 (the recommended option): the cluster check on the cluster of the owner. Option (a): the check runs there in the cluster mode with the rules of section 6.2.2, and the owner gives the two addresses outside of the cluster. Consequence: each check runs; for the time of the run, the cluster has three more namespaces with test pods and volumes. Option (b): as option (a), with no outside addresses. Consequence: the checks of the public addresses are `SKIP` lines, and the `internet` mode has no full proof with Kata. Option (c): the check runs only on a second cluster with Kata. Consequence: the cluster of the users gets no load; the owner must make that cluster, and the proof is for a different cluster. Recommendation: option (a), because the rules keep the check in namespaces of its own, and the proof is for the cluster that the users have. The text of section 6.2 uses option (a). |
| O10 | Decided on 2026-12-04 (the recommended option): the checks of the policy `userns` in a run with a runtime class. Option (a): the two results are `INFO` lines, and the warning of section 5.4 stays. Consequence: the combination stays "not proven", and the record has the facts. Option (b): the two checks stay `PASS` or `FAIL` and are the proof, and the warning gets a different text. Consequence: a check that reads the kernel of the virtual machine becomes the proof for the user IDs on the node, which it cannot show. Option (c): the program does not do the two checks. Consequence: the record has no fact. Recommendation: option (a), because the check in the sandbox cannot see the node. The text of sections 5.4 and 6.2.4 uses option (a). |
| O11 | Decided on 2026-12-04 (the recommended option): how the administrator gets the cause when a node cannot make a pod sandbox. The cause is only in the events of Kubernetes. Option (a): the Role of warren gets the permission to list events in the sandbox namespace, and warren writes the event message to its log. Consequence: the cause is in the log of warren; the Role gets one more rule. Option (b): no new permission. The log record names the node and gives a `kubectl` command. Consequence: the administrator does one more step; the Role does not change. Recommendation: option (b), because the Role stays as small as possible, and `isolation.md`, section 2.2, uses the same method. The text of sections 5.2.7 and 5.3 uses option (b). |
| O12 | Decided on 2026-12-04 (the recommended option): the reply to a user whose runtime class has no proof. Option (a): the status 503 with `Retry-After`, or the close code 1013, as for a warren that is not ready. Consequence: one rule for "no proof"; the terminal of the user tries again with no message while the class has a fault. Option (b): after 2 tests in sequence whose test pod did not start, the reply is the status 502 or the close code 1011. The text is `The terminal cannot start. Tell an administrator.` Consequence: the user gets a text; a class with a short fault, for example nodes that start again, gives that text also. Recommendation: option (a), because the administrator gets the fault from `/readyz` and from the metric, and the replies do not change for clients. The text of section 5.2.5 uses option (a). |
| O13 | Decided on 2026-12-04 (the recommended option), with open item O13 of specification 06: which events count as a start failure. Option (a): only a pod with the phase `Failed`. Consequence: a pod that stays not ready, or a create request that Kubernetes refuses, gives a new attempt at each request with no wait. Option (b): a refused create request, and a pod that warren deletes with `failed`, `start_error`, or `not_ready` before its first lease. The count is for one sandbox. Consequence: each cause of section 5.3 has the wait; with the scope `chat`, each new chat has a new count. A refused create request includes each refusal of an admission step, also a ResourceQuota that is full. After 2 such refusals, a user gets this text: `The terminal cannot start. Tell an administrator.` The sandbox can then wait a maximum of 5 more minutes after the quota has free space again. Option (c): as option (b), and a second count for each policy. Consequence: fewer pods with the scope `chat`; a fault of one sandbox, for example its volume, can stop the starts of all users of the policy. Option (d): as option (b), but a refusal whose message has the text `exceeded quota` does not count. Consequence: a full quota gives no wait, and each request makes a new create attempt, as at this time. Warren then depends on a message text of Kubernetes. Recommendation: option (b), because the limits for sandboxes already limit the pods of the scope `chat`. With a full quota, the wait also limits the create attempts that one user can cause. The text of section 5.3 uses option (b). Specification 06 uses the same function. Open item O13 of specification 06 is the same decision, and that document follows this one. |
| O14 | Decided on 2026-12-04 (the recommended option), with open item O14 of specification 06 and open item O10 of specification 02: when warren is ready with more than one runtime class. Option 1: ready when one class or more has the proof. Consequence: the policies of the other classes continue when the Kata nodes do not operate. After a rollout, a request for a class with no proof gets the status 503 or the code 1013 until its test ends. Option 2: ready only after each class had its first test. Consequence: no such time after a rollout; a class whose test pod cannot start adds a maximum of 7 minutes to each rollout. Recommendation: option 1, because a fault of one runtime must not stop the sandboxes of a different runtime. Open item O10 of specification 02 and open item O14 of specification 06 are the same decision, with the same recommendation. The text of section 5.2.6 uses option 1. |
| O15 | Decided on 2026-12-04 (the recommended option): the pods that operate when their policy gets a different class. Option (a): a pod keeps its class. Warren writes a warning, and a restart operation or the maximum lifetime moves the sandbox. Consequence: after a change to a Kata class, a sandbox can operate with no virtual machine until its next start. Option (b): warren stops each such pod with a new reason, with the notice of specification 04. Consequence: the change applies in minutes; each open terminal of the policy closes one time, also after a change to a weaker class. Recommendation: option (a), because `policies.md`, section 11, has this rule for each setting of a pod, and warren cannot know which class is stronger. The text of sections 5.1 and 5.2.5 uses option (a). |
| O16 | Decided on 2026-12-04 (the recommended option): seccomp with Kata. The default configuration of Kata applies no seccomp profile in the guest, and it has no seccomp filter for the hypervisor process (F14, F15). Option (a): S9 and S10 are requirements, and check C8 fails without S9. Consequence: the runtime for sandboxes needs two more settings and a guest image whose agent applies seccomp. Option (b): the defaults of Kata are accepted, and C8 is an `INFO` line with a runtime class. Consequence: no more work on the nodes. Code in a sandbox can use each system call of the guest kernel, and the hypervisor process has no filter on the node. Option (c): only S10 is a requirement. Consequence: the node has its filter; the guest has none. Recommendation: option (a), because a sandbox is hostile, and the runtime of the CI system already has the setting of S10. The text of sections 5.7 and 6.2.5 uses option (a). |
| O17 | The question was the statement about Kata on the cluster in section 3.1. The owner decided on 2026-11-29: section 3.1 can contain a statement of the owner that the text marks as such. The statement of 2026-11-29 that the CI runners use Kata stays, with its date. K2 gives the public facts: the playbook, and a public document that records a pod with the RuntimeClass `kata-ci` in operation on 2026-11-27. |
| O18 | Fact to get from the check `runtimeclass` (section 6.4): the result of Kubernetes for two pods. The RuntimeClass object of the first pod does not exist. The node of the second pod does not have the handler. Refer to result 4 of section 3. The design is correct for each result. |
| O19 | Decided on 2026-12-04 (the recommended option): what the test of a class must prove (R2). The test of this time examines only connections to a pod. A hostile sandbox makes connections from a pod. Option (a): the test stays as it is. R2 says exactly what the test proves, and the cluster checks prove the connections from a sandbox, with the rules N1 to N6. Consequence: no new rule for the sandbox namespace; between two cluster checks, a fault of only that direction has no automatic test. Option (b): the test pod also makes a connection attempt, and warren does this test at each start and each hour. Consequence: an automatic proof for the two directions. The test needs a control step. Thus it needs a rule that permits connections from a pod of the sandbox namespace to a destination in the cluster. Recommendation: option (a), because a test with no control step is not a proof. A permit rule from the sandbox namespace also makes the isolation weaker for each installation. The text of sections 4 and 5.2.8 uses option (a). |
| O20 | Decided on 2026-12-04 (the recommended option): who does the cluster checks with Kata, and when. Specification 01 does the checks of the kind mode each night and before a release. Before 2026-12-04, no decision of the owner permitted a check that is always manual. Option (a): the checks of the cluster mode are manual, with the rules N1 to N6 of section 6.2. A release of warren does not wait for them. Consequence: the proof is for the cluster that the users have. A release can come out with a Kata proof of an older commit, and the record shows that commit. Option (b): a job of the CI installs Kata in the kind cluster on a hosted runner and does the check `kata` each night. Consequence: an automatic check for each commit; it needs a fact that the review did not get: if Kata operates in a kind node on a hosted runner. The proof is then for kind, and not for the network plugin, the storage, and the runtime configuration of the cluster of the users. Option (c): the CI gets a credential for a cluster with Kata. Consequence: a full automatic check; a credential of that cluster is then in the CI. Recommendation: option (a), because only a check on the real cluster proves its network plugin and its runtime. The CI must also not have a credential for a cluster of users. The text of section 6.2 uses option (a). |
| O21 | Decided on 2026-12-04 (the recommended option): how the cluster keeps the runtime class of the sandboxes only for sandboxes (S1). Kubernetes lets a pod of each namespace name each RuntimeClass object. Option (a): S1 is a rule for the administrator. Inspection I1 examines it, and the documents say that Kubernetes does not enforce it. Consequence: no new object on the cluster; a pod of a different namespace can use the class until an inspection finds it. Option (b): an admission policy of the cluster refuses a pod with the class outside of the sandbox namespace, and S1 names it as a requirement. Consequence: Kubernetes enforces the rule. The administrator must make one more object for the full cluster, and the chart of warren cannot make it with the permissions of a namespace. Recommendation: option (a), because a pod of a different namespace with the class does not change the runtime or a sandbox. The runtime entry and the configuration file of their own already give the protection that S1 needs. The text of section 5.7 uses option (a). |
| O22 | Decided on 2026-12-04 (the recommended option): a requirement for the cgroup of the Kata processes and for the Kata overhead keys. The Kata documents do not agree about the default of `sandbox_cgroup_only`. The build file of release `4.4.0` gives `true` for QEMU with `runtime-rs` (F18). Option (a): S12 is a requirement, S7 compares the overhead with the two Kata keys, and inspection I6 examines the two. Consequence: one more explicit setting and one more inspection; the limits of a sandbox then always apply to the Kata processes on the node. Option (b): no requirement. The documents record the default of the release. Consequence: no more work; a different shim, a different release, or a changed file can remove the limit with no message. Recommendation: option (a), because a sandbox is hostile, and the setting is one line in the configuration that the administrator already makes. The text of sections 5.5, 5.7, and 6.3 uses option (a). |
| O23 | Decided on 2026-12-08 by the owner: option (b). Found on 2026-12-05 during the implementation. The question is the order of the wait of section 5.3 and the stop in a restart operation. Section 5.2.5 examines the class of the policy before `Restart` stops the pod: a restart must not stop a sandbox whose class has no proof. `startBy` examines the wait of section 5.3 only after `Restart` stopped the pod (section 5.3, item 10). Option (a): `Restart` stops the pod, and `startBy` then examines the wait. Consequence: no new code. In one process, warren makes no pod in the wait, thus the only pod in the wait is the pod whose stop gave the count. Warren already stops that pod with a reason of a start failure, thus no usable pod is lost. The count is in the memory of one process (section 5.3, item 12). With two warren processes, for example during a rollout, a process in its wait can stop a usable pod that the other process made, and then give the status 502. The sandbox then has no pod until the wait ends, with a maximum of 5 minutes. Option (b): `Restart` also examines the wait before it stops the pod, as it does for the class (section 5.2.5). In the wait, it gives the status 502 and stops no pod. Consequence: one rule for a restart: a restart does not stop a sandbox that cannot start again. A failed pod stays until the next run of the reaper (30 seconds) or the next request deletes it. One more check and one more unit test. Recommendation: option (b), because it gives the rule of section 5.2.5 also for the wait, and its cost is small. The text of sections 5.2.5, 5.3, and 5.8 uses option (b). The code has it: `Restart` in `internal/kube/manager.go`, with the unit test of section 6.1. |
| O24 | Decided on 2026-12-08 by the owner: option (b). Found on 2026-12-05 during the implementation. The question is whether the base policy of the user templates is a source of the settings of the test pod of the class "no value" (section 5.2.3). The text of 2026-12-04 made the base policy a source for each class: "The policies for this rule are the policies of `List` and the base policy of `Base`", and "A class can be a class that only the user templates have". That rule changes the test pod of an installation with no runtime class and with the user templates on, when no file policy of the class "no value" has the image of the flag `--sandbox-image`, or when the base policy has fewer node selector entries. Thus it conflicts with R6 (section 5.8). Option (a): the base policy is a source only for a named class. Consequence: R6 holds. A fault stays: each file policy has a named class, `defaults` and `templates.base` give no class, and the sandbox nodes need the node selector or the tolerations of `defaults` and `templates.base`. The class "no value" is then in the list only because of the base policy, and its test pod gets none of the three settings. If no node without a taint can run the test pod, the class gets no proof, and no user template starts. This continues until a user template with the image of the flag, or with no image, is in `List`. A RuntimeClass object cannot help, because the class "no value" has none. Option (b): the base policy is a source for the class "no value" only when the list also has a named class. Consequence: R6 holds, because R6 applies only when no class exists. The fault of option (a) does not occur. The test pod of the class "no value" can change when a change of the policy file adds the first named class. A small change of `buildCanary` and one more unit test. Option (c): the rule of 2026-12-04, with no change. Consequence: R6 does not hold for an installation with no runtime class and with the user templates on. R6 and section 5.8 then need one more change. Recommendation: option (b), because it keeps R6 and it removes the fault of option (a). The text of sections 5.2.3 and 5.8 uses option (b). The code has it: `buildCanary` and `namedClassInUse` in `internal/kube/canary.go`, with the unit tests of section 6.1. |
| O25 | Decided on 2026-12-08 by the owner: option (a). Found on 2026-12-05 during the implementation. The question is the check for a request whose policy is not in the source (section 5.2.5). The text of 2026-12-04 said: "If the policy of a request is not in the file and the sandbox has no pod, the check uses only condition 1. `start` then returns its error of this time." Before this work, that check was `Ready()`: condition 1 and the proof of the test. Thus condition 1 alone changes the reply of an installation with no runtime class while the test has no proof: the request gets the error of a policy that does not exist, in place of the reply of a warren that is not ready. That conflicts with R6. Option (a): the check uses `Ready()`, also for a sandbox with a pod, with the exception of a step of `Acquire` for a sandbox with a pod (section 5.2.5). Consequence: R6 holds. With two classes or more, one class with the proof is sufficient for the error of a policy that does not exist. Option (b): the check uses only condition 1, as the text of 2026-12-04 said. Consequence: R6 does not hold, and section 5.8 needs one more change. Before the first test result, such a request gets the error of a policy that does not exist. Recommendation: option (a), because it keeps R6, and the request cannot succeed with either option. The text of section 5.2.5 uses option (a). The code has no change for this item. |
| O26 | Decided on 2026-12-08 by the owner: option (a). Found on 2026-12-05 during the implementation. The question is which classes become due after a test that ends with `errNotEnforced` (sections 5.2.2 and 5.2.4). The text of 2026-12-04 said: "After that result, the next test of each other class is due immediately." Option (a): only each other class that has the proof becomes due. A class with no proof keeps the time of its next test. Consequence: a class with the proof loses it after one more test, as the rule of 2026-12-04 intends. A class with no proof has no proof to lose, and it keeps its retry wait (a maximum of 15 minutes). The code has it: one condition in `examineEnforcement`. Option (b): the rule of 2026-12-04: each other class becomes due. Consequence: when the tests of two classes each end with `errNotEnforced`, each test makes the other class due. The two classes then do their tests one after the other with no pause and with no end: one test pod after the other. With one class, the two options are equal, thus R6 holds with each option. Recommendation: option (a), because option (b) can make test pods with no pause. The text of sections 5.2.2 and 5.2.4 uses option (a). The code has no change for this item. |
| O27 | Decided on 2026-12-25 by the owner: option (b). Found after the implementation. The question is the result of a test with successful connections in step 4, while a NetworkPolicy object of a different owner can permit warren. Network policies only add permissions, thus the connections are successful on a correct cluster. Option (a): the result is "the cluster does not apply network policies", as before this decision. Consequence: one policy of a platform stops all sandboxes of the class, also a policy that `--accepted-network-policies` names. The log tells the administrator to install a network plugin that the cluster already has. Option (b): the test has no result, and warren gives the names of the policies in its log and in the readiness report. Consequence: an earlier proof stays, and the sandboxes that operate continue. While such a policy exists, warren cannot find a network plugin that stopped. If warren accepts the policy, new sandboxes then also start with no isolation. This also applies to a policy that does not permit warren, but that warren cannot exclude, and also when an earlier test with the proof had that policy (section 5.2.9). After a new start of warren, no class has the proof. No sandbox can then be used until the policy is narrower or gone, or until the test is off. `isolation.md`, section 4, tells not to turn the test off. The same applies to a new class of a changed policy file, and to a class that comes back into the list. Option (c): a second test pod as a control step. Consequence: a result is possible also with such a policy, thus warren can find a network plugin that stopped. Each test needs one more pod, and the test gets more steps. Recommendation: option (b), because warren must not give a wrong cause, and one policy must not stop the sandboxes that operate. Option (c) is not part of this work. It can come later, and it does not conflict with option (b). The text of sections 5.2.2, 5.2.4, 5.2.6, 5.2.9, and 5.8 uses option (b). The code has it: `permitSearch` in `internal/kube/permit.go` and `examineEnforcement` in `internal/kube/canary.go`, with the unit tests of section 6.1. |
| O28 | Decided on 2026-12-26 by the owner: option (b). Found on 2026-12-26 in the review of the work for O27. The question is whether warren can read the labels of its own namespace. A rule with a `namespaceSelector` permits warren only when the namespace of warren has the labels of that rule. Option (a): warren gets no new permission. It then knows only the label `kubernetes.io/metadata.name` of its namespace. Consequence: each policy for a different namespace label counts as a policy that can permit warren. Many platforms have such a policy, for example for their router. While such a policy selects the test pod, warren only reports a network plugin that stopped, and does not stop the sandboxes. If warren accepts the policy, new sandboxes also start with no isolation. The administrator must exclude the test pod from each such policy. Option (b): the Role `<release>-self` permits `get` on the Namespace object of the release namespace, and on no other one. Consequence: warren knows if such a policy permits it. A policy that does not permit warren hides nothing, thus the sandboxes stop again when the network plugin stops. The chart has one more rule, and each list request for the policies has one more read request. Without the permission, for example with a Role that an administrator wrote before this change, warren writes one warning at its start and operates as with option (a). Recommendation: option (b), because it removes most of the limit of O27, and the permission shows only the labels and the annotations of one namespace. The text of sections 5.2.9 and 6.1 uses option (b). The code has it: `readLabels` in `internal/kube/permit.go`, `SelfCheck` in `internal/kube/network.go`, and `rbac.yaml` in the Helm chart. |

## 10. Acceptance

1. The unit tests of section 6.1 pass.
2. On a cluster with Kata, five checks run in the cluster mode: `isolation`, `storage`, `lifecycle`, `kata`, and `templates`. `RUNTIME_CLASS` has the class for sandboxes. No check has a `FAIL` line. Each row C1 to C18 of section 6.2.5 has the result `PASS` (R1, R4).
3. On the kind cluster, the check `runtimeclass` of section 6.4 has no `FAIL` line. Thus a class that cannot start gives the status 503 or the close code 1013. It gives 2 log records or less in 15 minutes, and 6 test pods or less. A sandbox whose pod cannot start gets the wait after 2 failures.
4. `isolation.md` has the new section with the record of section 6.3 (R5). The record has the result of each inspection I1 to I6, each `SKIP` line with its cause, and the `INFO` facts. It has the date and the commit of warren.
5. Condition: the policy file has no runtime class, and no pod of warren has a runtime class. The only changes of behaviour are then the changes E1 to E8 of section 5.8 (R6). The tests of this time change only in the helpers that section 6.1 gives, and where a test examines one of these changes. The condition and the result of each other test stay.
6. Each requirement S1 to S12 has a result in the record: a `PASS` row of section 6.2.5, or a correct result of an inspection. The result of inspection I1 is the result for R7.
7. With two classes of which one has the proof, `/readyz` gives the status 200 with the line of the other class. The metric `warren_network_test_proven` has the values 1 and 0.
8. The run of item 2 obeys R8. After the run, the cluster has no namespace with the label of the run, and no PersistentVolume of the run.
9. The facts of O4, O5, O8, and O18 are in the record or in this document.
