# Isolation of a sandbox

This document describes how warren isolates a sandbox from the cluster, from warren, and from other sandboxes.
The threat model is in [threat-model.md](threat-model.md). The policy file is in [policies.md](policies.md).

## 1. Summary

A sandbox runs code of a user or of a model. Warren treats that code as hostile.

| Subject | What warren does |
|---|---|
| Namespace | All sandboxes are in one namespace that has no other pods. Warren is in a different namespace. |
| Pod security | Each pod has the settings of the "restricted" Pod Security Standard. A policy cannot make them weaker. |
| Start command | A fixed command starts the server. It does not use files of the home directory. |
| Kubernetes API | A sandbox has no service account token. |
| Key | Each pod has its own random API key in its own Secret. The key is valid for that pod only. |
| Network, ingress | Only the pods of warren can connect to a sandbox, and only to the port of the server. |
| Address | Warren sends a request only to the address of the pod of that user. While warren knows that it gets no changes of the pods from Kubernetes, it reads the pod before each request. Section 10 gives the exceptions. |
| Network, egress | A sandbox can connect to public addresses, or to nothing. It cannot connect to the cluster. |
| Proof | Warren tests at its start, and each hour, that the cluster applies network policies. It does the test one time for each runtime class in use. It starts no sandbox of a class that has no proof (section 4). |

## 2. Pod security

Each sandbox pod has these settings. They are the same for all policies.

| Setting | Value |
|---|---|
| `runAsNonRoot` | `true` |
| `runAsUser` | `1001`, or the key `runAsUser` of the policy |
| `runAsGroup`, `fsGroup` | `1001` |
| `seccompProfile` | `RuntimeDefault` |
| `allowPrivilegeEscalation` | `false` |
| `capabilities` | all capabilities dropped |
| `readOnlyRootFilesystem` | `true` |
| `automountServiceAccountToken` | `false` |
| Host network, host process IDs, host IPC | Not used |

The sandbox can write to two directories only: the home directory `/home/user` and the temporary directory `/tmp`.

The user ID and the group ID are numbers. Thus they do not depend on the image.
The server of Open Terminal operates with each user ID. The user has no name in the image, thus a shell can show `I have no name!`.

Give the sandbox namespace the label `pod-security.kubernetes.io/enforce: restricted`.
Kubernetes then refuses each pod in the namespace that does not have these settings.

### 2.1 Start command

The default command is:

```text
/usr/bin/tini -- /usr/local/bin/python3 -I -u -m open_terminal run --host 0.0.0.0 --port 8000
```

- The command does not use the entry point of the image.
- Each program has an absolute path. The home directory is in the `PATH` of the image, and the user can write to it.
- The option `-I` makes Python ignore the modules of the home directory.

Thus a file in a persistent home directory cannot replace the server at the next start.

The key `command` of a policy replaces the default command. Use it for an image with a different layout.
The first item must be an absolute path. Warren adds the arguments `run --host 0.0.0.0 --port 8000`.
Do not use a script of the image or the program `open-terminal` as the command: they find programs through `PATH`.

| Image | Command |
|---|---|
| `open-terminal:<version>-openshift` (the default) | The default command |
| `open-terminal:<version>-slim` | The default command |
| `open-terminal:<version>-alpine` | `["/sbin/tini", "--", "/usr/local/bin/python3", "-I", "-u", "-m", "open_terminal"]` |

The fixed command protects the start of the server only.
After the start, the server and the user have the same user ID. The server starts programs of the home directory when the user asks for them.
Warren does not trust a sandbox at any time. Refer to section 3 of the threat model.

### 2.2 User namespace

The key `userNamespace: true` of a policy gives the pod its own user namespace (`hostUsers: false`).
The user IDs of the sandbox are then different user IDs on the node, and each sandbox has a different range.
If code gets out of the container, it has no user ID of a different sandbox and no user ID of the node.

The cluster must support user namespaces: the Kubernetes API (the feature `UserNamespacesSupport`), the container runtime, the kernel, and the file system of the volumes.

- If the Kubernetes API ignores the setting, warren deletes the pod, and the request gets an error. The log of warren gives the cause. Kubernetes before version 1.33 ignores the setting by default.
- If a node cannot make the user namespace, the pod does not become ready. Warren stops the pod after the time of the flag `--start-timeout`. Warren does not read the events of Kubernetes: `kubectl describe pod` shows the cause (`FailedCreatePodSandBox`).
- If the container cannot start in the user namespace, warren writes the message of Kubernetes to its log and stops the pod (section 7, `start_error`).

Kubernetes gives a pod 65536 user IDs by default. With `userNamespace: true`, use a `runAsUser` value from 1 to 65535.

Limit with a runtime class that uses virtual machines, for example Kata Containers:

- The Kubernetes documentation about user namespaces applies to runtimes that use Linux namespaces. It names Kata as a runtime that uses virtual machines (`kubernetes.io/docs/concepts/workloads/pods/user-namespaces/`, read on 2026-11-28). Thus the result of `userNamespace: true` together with such a class is not defined.
- Warren does not refuse the combination. A different runtime class, for example a second `runc` class, can support it.
- Warren writes a warning to its log for each policy with the two keys, at its start and at each read of a changed policy file that it accepts. The field `template` has the policy ID. With the user templates on, the base policy of the user templates gets the value `templates.base`. The text is: "The policy has userNamespace: true and a runtime class. The cluster checks of warren do not prove this combination. With a runtime that uses virtual machines, the user IDs in the sandbox show nothing about the user IDs on the node."
- A check in a microVM reads the kernel of the microVM. It cannot show the user IDs on the node. Thus the cluster check with a runtime class records the result of the policy `userns` only as a fact (section 2.3.7).
- Do not rely on `userNamespace: true` together with a class for virtual machines.

### 2.3 Runtime class and Kata Containers

The key `runtimeClassName` of a policy selects a container runtime with a stronger boundary, for example gVisor or Kata Containers.
Use it when the users are not known persons.

This section describes Kata Containers. Kata starts each pod in a small virtual machine with its own kernel. This document calls the virtual machine of a sandbox a microVM.
The design is in [specs/07-kata-microvm.md](specs/07-kata-microvm.md). In this section, a fact with a number, for example F17, is a fact of section 3 of that document.

- A "runtime" is one runtime entry of the container runtime on a node, with its Kata configuration file.
- A "runtime class", or a "class", is a RuntimeClass object of Kubernetes. Its handler is the name of a runtime.

The Kata configuration is not tested at this time. No record of the cluster check exists (section 2.3.9).

#### 2.3.1 What a microVM adds

- Without a runtime class, all sandboxes use the kernel of their node. An error in that kernel can let code of a sandbox get to the node.
- Code that breaks the kernel of a microVM is still in the microVM.
- A microVM does not replace a different protection. The pod security settings (section 2), the network policies (section 3), the limits ([policies.md](policies.md), section 6), and the rules for the responses of a sandbox ([threat-model.md](threat-model.md), sections 4.1 and 4.4) continue to be necessary.
- Kata connects the `veth` interface of the pod to a `tap` interface of the microVM with traffic control rules. The `veth` interface that the network plugin made stays on the host (F4). Thus the network plugin applies the network policies on the host side, as for a usual pod. This is an inference. Warren tests connections to a pod of each class (section 4). The cluster check proves the connections from a microVM (section 2.3.9).
- Some processes of Kata operate on the node for each microVM, for example the hypervisor and `virtiofsd`. A sandbox is hostile, and it controls the input of these processes. Requirements S10 and S12 of section 2.3.3 limit them.

#### 2.3.2 Requirements of the cluster

- Nodes that can start virtual machines. Kata operates on hardware, or in a virtual machine that permits a second level of virtual machines. The CPU must have its virtualization function on in the firmware, and the device `/dev/kvm` must exist on each node that has Kata pods (`kata-containers.github.io/kata-containers/installation/`, read on 2026-11-28).
- An installation of Kata on these nodes. The program `kata-deploy` installs Kata on the nodes and makes RuntimeClass objects (F1). A different method of installation is also possible.
- A runtime and a RuntimeClass object that are only for sandboxes (requirement S1 of section 2.3.3).
- A network plugin that applies NetworkPolicy objects to a pod of the class. Warren tests this for each class (section 4).
- With Cilium as the replacement of kube-proxy: the setting `socketLB.hostNamespaceOnly: true`. With the full socket load balancer, a pod with a Kata class got to no Service address, and thus not to the DNS service (specification 07, section 3.1, fact K8). Without the setting, a Kata sandbox has no DNS.
  - The test of the network plugin does not show this fault: the test pod makes no DNS request, and warren connects to the address of the pod.
  - The check `alice can use the DNS of the cluster` of the cluster check `isolation` shows it.
- With the default configuration, Cilium does not compare an `ipBlock` rule with the address of a pod or of a node of the cluster (`docs.cilium.io/en/stable/network/kubernetes/policy/`, read on 2026-12-04). Thus use the form with `namespace` and `podLabels` for a pod of the cluster (section 3.5).

#### 2.3.3 Hypervisor, shim, and the runtime for sandboxes

Use QEMU with the `runtime-rs` shim. For general use, the Kata documentation recommends the class `kata-qemu-runtime-rs`. From Kata Containers 4.0, `runtime-rs` is the default runtime (F2).
Firecracker (the class `kata-fc`) needs a devmapper snapshotter that the operator of the cluster configures (F3). Thus it is not the first selection.

Do not give a general class of `kata-deploy` to a policy, for example `kata-qemu-runtime-rs`. F2 shows only which hypervisor and which shim to select.

- Other workloads use such a class, and its default configuration permits annotations for the hypervisor (F19). It does not obey S1 and S3.
- On a cluster with `kata-deploy`, make a second runtime and a second RuntimeClass object with the settings of the table below.

The administrator of the cluster makes the runtime for sandboxes. It must obey these requirements. Warren cannot examine them. The column "Check" gives the row of the cluster check (`specs/07-kata-microvm.md`, section 6.2.5) or the inspection ([test/cluster/README.md](../test/cluster/README.md), section 8) that examines each one.

| No. | Requirement | Cause | Check |
|---|---|---|---|
| S1 | The runtime, its Kata configuration file, and its RuntimeClass object are only for sandboxes. Kubernetes does not limit a RuntimeClass object to a namespace, and it does not enforce this rule. | A change for a different workload must not change the sandboxes of the users. | I1 |
| S2 | The Kata configuration sets no block mode for `emptyDir`: the key `emptydir_mode` has the value `shared-fs`, which is the default. The configuration file is in a directory of its own, with a directory `config.d` of its own. No drop-in file of a different runtime applies to it. | F6. The shim reads each file of the directory `config.d` next to the configuration file. The size limits of [policies.md](policies.md), sections 6 and 7.3, must have their usual effect. | C5, I1 |
| S3 | No pod annotation can change the microVM. The entry of the container runtime has `pod_annotations = []` and `container_annotations = []`. The Kata configuration has `enable_annotations = []`. | A sandbox is hostile. Warren sets no such annotation, and a different client of the Kubernetes API must not get more than the policy gives. The Kata key alone is not sufficient: it controls only the annotations for the hypervisor (F19). | C6, I2 |
| S4 | The entry of the container runtime sets `privileged_without_host_devices`, and the sandbox namespace enforces the "restricted" Pod Security Standard. | A sandbox pod is never privileged (section 2). No setting of the runtime refuses a privileged container (F20). | I2, and the check of the namespace label in the cluster check `isolation` |
| S5 | The guest has no debug console (`debug_console_enabled = false`). The key `cpu_features` removes the virtualization function of the processor from the guest: `vmx=off` on an Intel processor, `svm=off` on an AMD processor. | Less code that a sandbox can get to. | C9, I2 |
| S6 | The RuntimeClass object selects the nodes that have the runtime: `scheduling.nodeSelector`, and `scheduling.tolerations` for a taint. Kubernetes adds them to the pod (F9). | A pod on a node with no Kata does not start. The test pod of a class gets the node selector of a policy only when a policy of the class has the image of the test pod (section 4.1). | C10 |
| S7 | The RuntimeClass object has an overhead (`overhead.podFixed`) that a measurement gives, with a margin. Each of its two values is more than its Kata key: `overhead_memory` and `overhead_vcpus` (F17). | The scheduler and the ResourceQuota of the sandbox namespace then count the real memory (F10). The kubelet limits the cgroup of the pod to the limits plus the overhead. With S12, an overhead that is too small stops the microVM. | C10, C11, I6 |
| S8 | The memory overhead of S7 is in the sum that the ResourceQuota of the sandbox namespace permits. | [threat-model.md](threat-model.md), section 6, item 9. | I5 |
| S9 | The Kata configuration sets `disable_guest_seccomp = false`, and the agent of the guest image applies seccomp profiles. | F14. Each sandbox has the default seccomp profile (section 2). Without the setting, that profile has no effect in the microVM. | C8 |
| S10 | The Kata configuration sets the seccomp filter of the hypervisor process (`seccomp_sandbox`) to the value of F15. | F15. The hypervisor process operates on the node, and a sandbox is hostile. | I3 |
| S11 | On each node of the runtime, `/dev/shm` has a minimum size: the allocatable memory of the node minus the sum of the memory requests of the pods on that node that have no Kata class. Its size is not more than the allocatable memory of the node. | F16. Without it, one sandbox can stop other sandboxes of the node. The minimum is the memory that the scheduler can give to Kata pods on that node. | I4 |
| S12 | The Kata configuration sets `sandbox_cgroup_only = true`. | F18. A sandbox controls the input and the output that the Kata processes on the node do. With the value `false`, these processes have no limit. | I6 |

- The sum of S11 changes with the pods of the node. A size of `/dev/shm` that is equal to the allocatable memory of the node obeys S11 for each sum.
- S2 names the key of the `runtime-rs` shim. The Go shim has a different key for `emptyDir`, `disable_guest_empty_dir`. Check C5 must pass on the runtime in use.
- The release already has values for the two Kata keys of S7. S7 does not tell the administrator to change them.
- The release `4.4.0` gives `true` for the key of S12 with QEMU and `runtime-rs` (F18). S12 makes the value explicit, because the general Kata documents give a different default.

The Kata facts:

| No. | Fact | Source |
|---|---|---|
| F2 | For general use, the documentation recommends the class `kata-qemu-runtime-rs`. The default installation also has classes for Cloud Hypervisor and Dragonball. From Kata Containers 4.0, `runtime-rs` is the default runtime. | `kata-containers.github.io/kata-containers/kata-deploy-runtimeclasses/`, read on 2026-11-28 and on 2026-12-04 |
| F3 | The class `kata-fc` (Firecracker) needs a devmapper snapshotter that the operator of the cluster configures. | The same |
| F4 | Kata connects the `veth` interface of the pod to a `tap` interface of the virtual machine with traffic control rules. The `veth` interface that the network plugin made stays on the host. | `docs/design/architecture/networking.md`, branch `main`, read on 2026-11-28 |
| F5 | Kata does not support the network of the host, and it does not support `subPath` in a volume mount. A privileged container is different from a usual one. | `docs/Limitations.md`, branch `main`, read on 2026-11-28 |
| F6 | With the block modes of `emptyDir`, Kata does not use `emptyDir.sizeLimit` as the size of the device. A pod with a small limit can exceed the limit with no data of its own. | The same |
| F7 | Without a block driver, Kata shares the files of a container with the virtual machine through `virtio-fs`: the image, the volumes, the Secrets, and the ConfigMaps. One daemon (`virtiofsd`) on the host does this for each virtual machine. | `docs/design/architecture/storage.md`, branch `main`, read on 2026-11-28. `docs/how-to/how-to-use-virtio-fs-with-kata.md`, release `4.4.0`, read on 2026-12-04 |
| F14 | The key `disable_guest_seccomp` of the Kata configuration has the default `true`. Kata then does not apply the seccomp profile of a container in the virtual machine. The pod annotation `io.katacontainers.config.runtime.disable_guest_seccomp` can change the value. | Release `4.4.0`, read on 2026-12-04: `src/runtime-rs/config/configuration-qemu-runtime-rs.toml.in` with `src/runtime-rs/Makefile`, and `docs/how-to/how-to-set-sandbox-config-kata.md` |
| F15 | With QEMU, the seccomp filter of the hypervisor process is off by default. The key `seccomp_sandbox` turns it on. The documentation gives the value `on,obsolete=deny,elevateprivileges=deny,spawn=deny,resourcecontrol=deny`. | Release `4.4.0`, read on 2026-12-04: `docs/how-to/how-to-use-seccomp-with-runtime-rs.md`. `kata-deploy-runtimeclasses`, read on 2026-12-04 |
| F16 | With QEMU, `virtio-fs`, and no huge pages, the memory of each virtual machine is a file in `/dev/shm` of the node. The default size of `/dev/shm` is half of the memory of the node. When `/dev/shm` is full, a new virtual machine does not start, and a virtual machine that operates stops with the signal `SIGBUS`. The kubelet does not know the size of `/dev/shm`. | Release `4.4.0`, read on 2026-12-04: `docs/how-to/how-to-use-virtio-fs-with-kata.md` |
| F17 | With the `runtime-rs` shim and QEMU, Kata sets the size of the virtual machine before its start (`static_sandbox_resource_mgmt`, default `true`). The memory is the memory limit of the pod plus the key `overhead_memory`. The number of processors is the CPU limit plus the key `overhead_vcpus`, rounded up, with a minimum of 1. The defaults of the two keys are 32 MiB and 0.2. Kata does not read the overhead of the RuntimeClass object. | Release `4.4.0`, read on 2026-12-04: `docs/how-to/how-to-size-sandbox-overhead-runtime-rs.md`, and the configuration file of F14 |
| F18 | With `sandbox_cgroup_only = true`, all Kata processes of a pod are in the cgroup of the pod. The limits of the pod plus the overhead then apply to them. With the value `false`, the Kata processes that are not processor threads of the virtual machine are in the cgroup `/kata_overhead`. Kata gives no limit to that cgroup. The build file of the release gives `true` for the QEMU configuration of `runtime-rs`. The general documents give `false` as the default. The pod annotation `io.katacontainers.config.runtime.sandbox_cgroup_only` can change the value. | Release `4.4.0`, read on 2026-12-04: `docs/design/host-cgroups.md`, the configuration file of F14, and `docs/how-to/how-to-set-sandbox-config-kata.md` |
| F19 | The key `enable_annotations` of the Kata configuration controls only the annotations for the hypervisor. Its default permits `default_memory`, `default_vcpus`, `kernel_params`, and two more names. No key of the Kata configuration controls the annotations for the runtime and for the agent. Examples are `io.katacontainers.config.runtime.disable_guest_seccomp` and `io.katacontainers.config.agent.kernel_modules`. The container runtime sends an annotation to Kata only when its keys `pod_annotations` and `container_annotations` permit the name. | Release `4.4.0`, read on 2026-12-04: `docs/how-to/how-to-set-sandbox-config-kata.md`, and the configuration file of F14 |
| F20 | Kata can make a privileged container. The page gives one control: the key `privileged_without_host_devices` of the container runtime. With it, a privileged container gets no device of the host. The page names no key that refuses a privileged container. | Release `4.4.0`, read on 2026-12-04: `docs/how-to/privileged.md` |

The facts F14 to F20 are for the release `4.4.0`. The facts of the branch `main` are for the date of the read. Read the sources again for the Kata release of your nodes, and record that release (section 2.3.9).

#### 2.3.4 The policy file

No key of the policy file is only for Kata. The three places for the class are:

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
    runtimeClassName: kata-sandbox # all user templates
```

- The name is the name of the RuntimeClass object for sandboxes (S1). `kata-sandbox` is an example.
- The class of the user templates is the value after the merge of `defaults` and then `templates.base` ([templates.md](templates.md), section 3.2). Thus a value in `defaults` also applies to the user templates, unless `templates.base` has a different value. A user cannot change the class.
- Put the node selector, the tolerations, and the overhead of the Kata nodes into the RuntimeClass object (S6, S7), and not into each policy.

A change of the class applies to the pods that start after the change ([policies.md](policies.md), section 11).

- A pod that operates keeps its class, also when the policy file gives a different class. Warren cannot know which of two classes is the stronger one.
- A restart operation moves one sandbox to the new class. The maximum lifetime ([policies.md](policies.md), section 4.2) gives a time limit to the pods of the previous class.
- After its start, and after each change of the policies, warren writes the warning `sandboxes operate with a different runtime class than their policy`. It writes one record for each pair of a policy ID and a class of its pods.
- The fields of the record are `template` (the policy ID), `pod_class`, `policy_class`, and `sandboxes` (the number of the pods). An empty value is the class "no value": a pod or a policy with no runtime class.
- The count has the pods that are not in deletion. A pod whose policy is not in the policy source does not count.

#### 2.3.5 Resources

- With the `runtime-rs` shim, Kata sets the size of the microVM before its start. The size does not change while the pod operates (F17).
- The memory of the microVM is the memory limit of the pod plus the Kata key `overhead_memory`. The number of processors is the CPU limit plus `overhead_vcpus`, rounded up, with a minimum of 1.
- A sandbox always has these limits ([policies.md](policies.md), section 6). The limits of the container apply in the microVM.
- The overhead of the RuntimeClass object (S7) is a different value. Kata does not read it. It must be more than the two Kata keys, because it also includes the Kata processes on the node.
- Kubernetes adds the overhead to the resources of the pod for the scheduler and for a ResourceQuota (F10). The kubelet limits the cgroup of the pod to the sum of the container limits and the overhead. With S12, each Kata process of the sandbox is in that cgroup. An overhead that is too small then stops the microVM.
- A ResourceQuota for the sandbox namespace counts the overhead of each pod. Its memory sum must include the overhead for the maximum number of sandboxes (S8).

The size of `/dev/shm`:

- With QEMU and `virtio-fs`, the memory of each microVM is a file in `/dev/shm` of its node (F16). The scheduler and the kubelet do not know this limit.
- When `/dev/shm` is full, a new sandbox does not start, and a sandbox that operates stops. One sandbox that uses its memory can thus stop other sandboxes of the node.
- Thus two rules apply to a cluster with this configuration. The node rule is S11. The policy rule is: each policy with a Kata class sets `resources.requests.memory` to the value of `resources.limits.memory`.
- With the two rules and the overhead of S7, the scheduler gives a node only the microVMs that fit in `/dev/shm` of that node.
- Warren cannot enforce the policy rule: it does not know which class is a Kata class.
- For the user templates, set `templates.base.resources.requests.memory` to the value of `templates.limits.memory`. Warren makes a request that is more than the memory limit of a user template equal to that limit ([templates.md](templates.md), section 3.2). Thus the request of each user template is its limit.
- The test pod of a named class obeys the policy rule: its memory request is its memory limit, `512Mi` (section 4.1).

The start of a microVM takes more time than the start of a container. The time limits of warren need no change: 50 seconds for a request, and the time of `--start-timeout` for the pod. The metric `warren_sandbox_cold_start_seconds` shows the real time.

#### 2.3.6 Seccomp

- Each sandbox has the setting `seccompProfile: RuntimeDefault` (section 2). With the default configuration of Kata, Kata does not apply that profile in the microVM (F14). Requirement S9 turns it on.
- With the default configuration, the hypervisor process on the node has no seccomp filter (F15). Requirement S10 turns it on.
- The cluster check `isolation` reads the line `Seccomp` of the processes of a sandbox. It must have the value 2 (row C8). Inspection I3 reads the same line for the hypervisor process on the node.

#### 2.3.7 Limits

- The user namespace: the result of `userNamespace: true` together with a class for virtual machines is not defined (section 2.2). Do not rely on that combination. The cluster check records the result of the policy `userns` with a runtime class as an `INFO` line, and not as a proof.
- Ephemeral storage: with a block mode for `emptyDir`, Kata does not use `emptyDir.sizeLimit` as the size of the device (F6). Each sandbox has an `emptyDir` for `/tmp`. A policy with ephemeral storage has a second one, with a size limit, for the home directory. The data of the disk image counts for the `ephemeral-storage` limit of the pod. Kubernetes can then stop a sandbox that wrote no data.
- This also applies to the test pod, which has two such volumes. Thus a class with a block mode can get no proof, because Kubernetes stops the test pod.
- Kata does not support the network of the host and `subPath`, and a privileged container is different (F5). A sandbox pod uses none of these.
- Warren does not test connections from a pod (section 4.5). For a Kata class, the cluster check proves that direction.
- Until a record of section 2.3.9 exists, no cluster check proves a function of warren with Kata.

#### 2.3.8 A class that does not operate

A class name with no RuntimeClass object, and a class whose handler a node does not have, are faults of the configuration. The test pod of the class has the fault first. Thus the class gets no proof, and no sandbox of the class starts.

- A user of the class gets the status 503 with `Retry-After: 5`, or the close code 1013 (section 4.3). The clients try again.
- The body of `/readyz` has one line for the class, with the name of the class (section 4.4). If a different class has the proof, `/readyz` has the status 200. Thus use the metric `warren_network_test_proven` for an alert: it has the value 0 for the class.
- If the class had the proof before the fault, it keeps the proof, and that metric keeps the value 1. The line of `/readyz` and the second metric of section 4.4 then show the fault.
- The log has the warning `warren cannot test if the cluster applies network policies`, with the field `runtime_class` (section 4.2).
- When the test pod has a node and its node did not make the pod sandbox, the problem text names the node. It gives the command for the cause: `kubectl -n <sandbox namespace> get events --field-selector reason=FailedCreatePodSandBox`. Warren does not read the events of Kubernetes.
- After each test in sequence whose test pod did not start, the retry wait becomes 2 times longer: 1, 2, 4, 8, and then 15 minutes. Thus from the fifth such test in sequence, the cluster gets a maximum of one test pod in each 15 minutes for that class.
- After you correct the fault, the class gets its proof at the next test. That test comes after a maximum of 15 minutes. A new start of warren (`kubectl rollout restart`) does the test immediately.
- The next test of a class that kept its proof comes one hour after its last test. The line of `/readyz` stays until that test.

A sandbox pod of a class with the proof can also not start, for example on a node that does not have the handler, or after a person deleted the RuntimeClass object. Section 7.3 gives the count and the wait for such a sandbox.

- After 2 start failures, a user gets the status 502 with the text `The terminal cannot start. Tell an administrator.`, or the close code 1011 with the same text.
- The log has the warning `a sandbox did not start` for each failure, with the fields `runtime_class` and `node`.
- A pod whose node does not make the pod sandbox for more than one minute, and that did not stop, gets the warning `the node of a sandbox does not make the pod sandbox`. The field `command` has the command above.
- A ResourceQuota that is full is also a start failure of a sandbox. Kubernetes refuses the pod with the status 403. Thus after 2 such refusals, a sandbox has the wait, for a maximum of 5 minutes after the quota has free space again.

#### 2.3.9 Cluster check, inspections, and the record

The cluster check of a cluster with Kata is the mode "cluster" of [test/cluster/README.md](../test/cluster/README.md). It runs the checks `isolation`, `storage`, `lifecycle`, `kata`, and `templates`, with the class for sandboxes in `defaults`. It makes only namespaces of its own and objects in those namespaces, and it changes no node.
A check program has no access to a node. Thus the administrator of the cluster also does the inspections I1 to I6 of [test/cluster/README.md](../test/cluster/README.md), section 8.

The check `runtimeclass` of the kind cluster needs no Kata. It examines a class whose test pod cannot start, and a sandbox whose pod cannot start (sections 2.3.8 and 7.3). The workflow `e2e.yml` runs it with the other checks of the kind cluster.

Rules for the cluster check with Kata:

| No. | Rule |
|---|---|
| N1 | The administrator of the cluster with Kata does the checks of the cluster mode and the inspections. The person who makes the record can be the same person. |
| N2 | The first run comes before [feature-parity.md](feature-parity.md) and this document call the Kata configuration "tested". |
| N3 | Do the checks and the inspections again after each change of one of four items on the cluster. The items are the Kata release, the configuration of the runtime for sandboxes, the network plugin with its configuration, and the minor version of Kubernetes. |
| N4 | Do the checks again for a release of warren that changes one of three parts. The parts are the pod of a sandbox (`buildPod`), the network policies (`internal/kube/network.go`), and the test of the network plugin (`internal/kube/canary.go` and `internal/kube/permit.go`). |
| N5 | A release of warren does not wait for these checks. The release gate uses only the workflows of the CI. |
| N6 | The record gives the commit of warren and the date. Thus a reader can see which version has the proof. |

The command `python3 test/cluster/common.py record` prints the form of the record with the results of the `.out` files of the five checks. It replaces each address with `<address>`. The person who makes the record adds the facts of the cluster and the results of the inspections. The record has no address, no host name, and no key.

The record:

No run on a cluster with Kata exists yet. Thus the form below has no values.

- Date: (no run)
- Commit of warren: (no run)
- Kata release of the nodes: (no run)
- Hypervisor: (no run)
- Name of the runtime class: (no run)
- Kubernetes version: (no run)
- Network plugin: (no run)
- Storage system: (no run)
- `overhead.podFixed`, `overhead_memory`, `overhead_vcpus`: (no run)

| Check | `PASS` | `FAIL` | `SKIP` |
|---|---|---|---|
| `isolation` | | | |
| `storage` | | | |
| `lifecycle` | | | |
| `kata` | | | |
| `templates` | | | |

- `SKIP` lines, each with its cause: (no run)
- `INFO` facts, the policy `userns`: (no run)
- `INFO` facts, the owner of the file and the groups (row C4): (no run)
- `INFO` facts, the time from the write to the stop of the pod (row C5): (no run)
- `INFO` facts, `overhead.podFixed` (row C10): (no run)
- `INFO` facts, the memory limit (row C12): (no run)
- `INFO` facts, the time of a cold start (row C16): (no run)
- Other `INFO` facts: (no run)

| Row | Subject | Result |
|---|---|---|
| C1 | The class of the pods | |
| C2 | The kernel | |
| C3 | The network rules | |
| C4 | A persistent home directory | |
| C5 | Ephemeral storage with a small size | |
| C6 | Annotations | |
| C7 | The root file system and `/tmp` | |
| C8 | Seccomp in the guest | |
| C9 | Virtual machines in the guest | |
| C10 | The RuntimeClass object | |
| C11 | The overhead in a ResourceQuota | |
| C12 | The memory limit | |
| C13 | A terminal WebSocket | |
| C14 | The port proxy | |
| C15 | A file transfer | |
| C16 | The time of a cold start | |
| C17 | The images | |
| C18 | A user template | |
| I1 | The runtime class is only for sandboxes (S1, S2) | |
| I2 | The entry of the container runtime and the Kata configuration (S3, S4, S5) | |
| I3 | The seccomp filter of the hypervisor (S10) | |
| I4 | The size of `/dev/shm` (S11) | |
| I5 | The ResourceQuota (S8) | |
| I6 | The cgroup of the Kata processes and the overhead (S7, S12) | |

## 3. Network policies

### 3.1 Policy of the namespace

Warren makes the policy `warren-default-deny` in the sandbox namespace. It selects all pods, and it permits no connection in the two directions.
A pod that has no policy of its own can thus open no connection, and no pod can connect to it.

Warren makes this policy only when the namespace has no pods of a different owner. The policy would stop all their connections.
Warren examines the policy each 30 seconds. If a person changes or deletes it, warren repairs it.
If warren cannot repair it, warren is not ready and starts no sandbox until the policy is correct again.

### 3.2 Policy of each sandbox

Each start of a sandbox has its own policy. It has the name of the Secret of that start, and it selects the pod of that start only.
Warren makes the policy before the pod. Kubernetes deletes it with the pod.

Ingress: the pods that have the labels of warren, in the namespace of warren, on TCP port 8000. No other source.

Egress: refer to the key `network` of the policy, in [policies.md](policies.md), section 14.

| `egress` | Permitted connections |
|---|---|
| `internet` (default) | The DNS service of the cluster, and all addresses that are not in a blocked network (section 3.3). |
| `none` | No connection. With `dns: true`, the DNS service of the cluster. |

The items of `allow` add destinations in the two modes.

### 3.3 Blocked networks

The `internet` mode does not permit these networks:

| Networks | Cause |
|---|---|
| `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `100.64.0.0/10`, `fc00::/7` | Private networks. The pods, the services, and the nodes of most clusters are here. |
| `169.254.0.0/16`, `fe80::/10` | Addresses of the same link. The metadata service of a cloud is here. |
| `168.63.129.16/32` | The platform service of Azure. |
| `127.0.0.0/8`, `::1/128`, `0.0.0.0/8`, `192.0.0.0/24`, `198.18.0.0/15`, `224.0.0.0/4`, `240.0.0.0/4`, `ff00::/8` | Special networks. |
| `64:ff9b:1::/48`, `2002::/16`, and the NAT64 form of each blocked IPv4 network | IPv6 addresses that contain an IPv4 address. |
| The address of each node that has a sandbox, if it is not in one of the networks above | A node can have a public address. Refer to the limits below. |
| The networks of the flag `--egress-blocked-cidrs` | Refer to the text below. |

Your cluster can have addresses that are not in these networks. Add them with the flag `--egress-blocked-cidrs`:

- The pod network or the service network, if it is not a private network.
- The addresses of the nodes, if they are public. Warren finds only the nodes that have a sandbox, and only the address in the field `status.hostIPs` of the pod. That is usually the internal address of the node, not an external address that a cloud gives to it. Warren does not find the control plane.
  Warren knows the node of a new sandbox only after Kubernetes selected it. Warren adds the address to the policy of the sandbox before the first request gets to the sandbox. It adds the address to the policies of the other sandboxes immediately after that. If your nodes have public addresses, do not rely on this function only: set the flag.
- A public address of the Kubernetes API.
- A NAT64 network that is not `64:ff9b::/96`.

At its start, warren examines its own pod address and the service address of the Kubernetes API.
If one of them is not in a blocked network, warren stops (section 5).
Warren also stops a sandbox whose pod address is not in a blocked network. The log gives the flag to set.

### 3.4 DNS

A sandbox with DNS can ask the DNS service of the cluster. The default selects the pods with the label `k8s-app=kube-dns` in the namespace `kube-system`, on port 53.

| Flag | Use |
|---|---|
| `--dns-namespace`, `--dns-pod-labels` | A DNS service with a different namespace or different labels. |
| `--dns-ports` | The port of the DNS pods, not of the service. On OpenShift it is `5353`. |
| `--dns-cidrs` | A DNS cache on each node, for example `169.254.20.10/32`. |

With DNS, a sandbox can find the names of the services of the cluster. It cannot connect to them.
A DNS server sends questions to the internet. Thus `egress: none` with `dns: true` is not "no connection": data can go out in DNS questions.

### 3.5 Destinations in the cluster

A `cidr` item is for a destination that is not in the cluster.
For pods of the cluster, use the form with `namespace` and `podLabels`. The addresses of pods change, and some network plugins do not compare a network with the address of a pod.

Most network plugins examine a connection after the change from the service address to the pod address.
Thus give the port of the pod, not the port of the service.

### 3.6 Other policies in the namespace

A network policy can only permit connections. A policy of a different owner in the sandbox namespace can thus permit what warren refuses.
Some platforms make such policies in each namespace.

Warren examines the namespace each 30 seconds. It looks for policies that it did not make and that have a rule.
If it finds one, it starts no new sandbox and writes an error to its log.
A sandbox that operates continues. A restart operation then gets an error and does not stop the pod.
To accept such a policy, give its name in the flag `--accepted-network-policies`. Before that, exclude the test pod from the policy, as this section shows.

An accepted policy must also not permit warren to connect to the test pod of section 4. If it does, the test of the network plugin has no result:

- Warren cannot find a network plugin that stopped.
- After a new start of warren, no class has the proof. Thus no sandbox can be used until you correct the policy.

An example is a policy that selects all pods and has an ingress rule with no `from`. To correct such a policy, use one of these two methods:

- Exclude the test pod from the `podSelector` of the policy. The test pod has the label `warren.coderpunch.io/canary`, and no sandbox has that label.
- Change the ingress rules of the policy. The `from` of each rule must not include warren.

The first method is better:

- A policy that does not permit warren can permit it after a new label of the namespace of warren.
- Some policies do not permit warren, but warren cannot know it (section 4.5). An example is a rule with the name of a port. Such a policy also hides a network plugin that stopped.

Thus exclude the test pod from each policy of a different owner, also when the policy does not permit warren.

A platform can write its policy again after your change. An example is a policy in each namespace that permits all namespaces of the same group, as the network isolation of the projects of Rancher does. Then put warren in a namespace that is not in the group of the sandbox namespace. The policy does not permit warren there, and the test has a result. With Rancher, that namespace must also not be in the project System: the policy permits that project in each namespace.

This `podSelector` excludes the test pod. The policy continues to apply to the other pods of the namespace:

```yaml
spec:
  podSelector:
    matchExpressions:
      - {key: warren.coderpunch.io/canary, operator: DoesNotExist}
```

- Keep the `matchLabels` and the other `matchExpressions` of the policy.
- A program of the platform can write its policy again and remove your change. In that case, change the configuration of that program, or exclude the sandbox namespace from it.
- The item does not replace the flag. The policy still has a rule, thus warren must also accept it.

Warren sees only the NetworkPolicy objects of the API group `networking.k8s.io` in the sandbox namespace. It cannot see a policy of a different type, for example a cluster-wide policy of the network plugin.

## 4. Test of the network plugin

A network policy is a request to the network plugin of the cluster. Some plugins ignore it, and Kubernetes gives no error.
A different runtime connects a pod to the network in a different way. Thus the proof for one runtime class is not the proof for a different one.
Warren thus makes a test for each runtime class in use (section 4.1), at its start, and again each hour:

1. Warren starts one small pod of the class in the sandbox namespace, with a network policy as a sandbox has it.
2. Warren connects to the pod. The connection must be successful. This shows that the namespace and the pod labels in the configuration of warren are correct.
3. Warren deletes the policy of the pod. Only the policy of the namespace applies now, and each policy of a different owner that selects the pod (section 3.6).
4. Warren connects again, 3 times or more. The connection must fail 3 times, one after the other. One failure is not sufficient: a connection can fail one time for a different cause.
5. Warren makes the policy again and connects again. The connection must be successful. This shows that the network policy was the cause of the failures in step 4. A pod that went away, or a fault of warren, was not the cause.
6. Warren deletes the pod.

A connection is successful only when the HTTP server of the test pod answers with the status 200. An open TCP connection is not sufficient.
A proxy of a service mesh on the pod of warren can accept a connection that does not get to the test pod.

Warren keeps one result for each class. A class has the proof when its last test with a result showed that the cluster applies network policies.

| Result | What warren does |
|---|---|
| Step 2 fails | The result of the previous test of the class stays, and warren writes an error to its log. With no previous test, the class has no proof. The log names the flags `--warren-namespace` and `--warren-pod-labels`. |
| A connection in step 4 is still successful after 20 seconds, and no network policy of the sandbox namespace can permit warren | The cluster does not apply network policies to a pod of this class. The class has no proof. Warren writes an error to its log. The next test of each other class that has the proof is due immediately. That class keeps its proof until its own test ends. |
| A connection in step 4 is still successful after 20 seconds, and a network policy of the sandbox namespace can permit warren | The test has no result, because that policy can be the cause on a correct cluster. The result of the previous test of the class stays. With no previous test, the class has no proof. The log and the line of the class in `/readyz` give the names of the policies. Section 3.6 tells how to correct them. |
| Step 5 fails, or the test is not possible | The result of the previous test of the class stays. With no previous test, the class has no proof. |

Thus a network plugin that stopped takes the proof from each class after one test for each class, and not after one hour. This applies only while no network policy of the sandbox namespace can permit warren (section 4.5).

A network policy can permit warren when these three conditions are true:

1. The `podSelector` of the policy selects the test pod.
2. An ingress rule of the policy includes the TCP port of the test pod.
3. The `from` of that rule is empty, or it can include warren.

Warren examines each NetworkPolicy object of the sandbox namespace, in its state before step 3 and in its state after step 4:

- The name and the owner of a policy are not important. A policy that warren accepts also counts.
- Warren compares the `from` of a rule with the labels that its namespace and its pod have at these two times. It reads them with the permissions of section 9.
- The policies and the labels can change between these two times, and a network plugin does not always apply the changes in sequence. Thus warren compares each policy with the labels of the two times, and not only with the labels of the same time.
- Warren does not have all data for the three conditions. A policy that warren cannot exclude counts as a policy that can permit warren (section 4.5).
- Such a policy also counts when it was in an earlier test with the proof. The cluster refused warren in that test, but the policy can permit warren now, for example because the network plugin applied it only after that test. Warren cannot know if this is the cause, or if the network plugin stopped.
- In that case, the problem text tells you to examine the network plugin first, and the log record has the level ERROR. The condition is that warren could not exclude these policies in the last test with the proof, and that their rules and the address and the labels of warren did not change. A label that warren could read in only one of the two tests counts as a change. The class of that test is not important. Warren keeps the data for this in its memory. It has no such data after a new start.

The test is not possible in these conditions, for example:

- Kubernetes refuses the test pod.
- The test pod does not become ready in 4 minutes.
- The test pod stops before it is ready, or it goes away before the end of the test.
- The policy of the namespace (section 3.1) is absent, or it changes before the end of step 4. Only that policy refuses the connections of step 4.
- The connections of step 4 are successful, and the policy of the test pod still exists after its delete, because it has a finalizer.
- The connections of step 4 are successful, and warren cannot list the network policies of the namespace.

A second warren process can do its tests at the same time, for example during a rollout. Warren thus removes a test pod of a different test only when it stopped or when it is older than 7 minutes.

Each log record of the test has the field `runtime_class`. The value is empty for the class "no value" (section 4.1). Warren writes the record `the cluster applies network policies` when a test shows the proof, and one of these two conditions is true: the class had no proof, or the previous test of the class had no result.

The flag `--skip-network-policy-test` turns the test off. Warren then makes no test pod, and each class has the proof at once. Do not use the flag on a cluster with users.

### 4.1 The classes in use, and the test pod of a class

The list of the classes in use has these values:

- The value `runtimeClassName` of each file policy, after the merge with `defaults`. A policy with no value gives the class "no value": a pod with no runtime class.
- The class of the user templates, when the user templates are on (`templates.enabled`): the value after the merge of `defaults` and `templates.base`. It is in the list also when no user template exists. Warren reads `templates.enabled` only at its start.
- The runtime class of each pod of warren in the pod cache, also a pod of a previous version of warren. A pod keeps its class when its policy gets a different class (section 2.3.4).

The class "no value" is in the list when a policy, the base policy of the user templates, or a pod has no runtime class. It is then the first class, and the names follow in sorted order. When each policy and each pod has a runtime class, the list has no class "no value", and `/readyz` and the metrics have no line or series for it. A name that is not a valid name of a Kubernetes object is not in the list.
A new class in a changed policy file gets its first test a maximum of 30 seconds after warren reads the file. A test of a different class that is in progress ends first.
Warren keeps the result of a class while the class is in the list. Warren compares the list with its records at each run of the reaper (each 30 seconds) and before each selection of a test. When a class is not in the list at such a time, warren removes its result. A class that comes back after that has no proof. A class that goes out of the list and comes back between two such times keeps its result. The readiness report and the metrics always use the current list.
While a network policy of a different owner permits warren (section 3.6), the tests have no result. A new class, and a class that comes back, then get no proof, and their sandboxes do not start.

The test pod:

- It uses the image of the flag `--sandbox-image`, and the program `/usr/local/bin/python3` of that image. It does not use the `command` of a policy.
- The test pod of a named class has that class in `spec.runtimeClassName`. The test pod of the class "no value" has no runtime class.
- It gets the `imagePullSecrets`, the node selector, and the tolerations of one policy of its class that uses the image of the test pod. Warren selects the policy with the smallest number of node selector labels. If two policies have that number, warren selects the first one in the order of the IDs.
- With the user templates on, the base policy of the user templates is also a policy for this rule: the policy of `defaults` and `templates.base` with no data of a user. The class and the image of the base policy must match. The base policy comes after each file policy in the order of the IDs. Thus a file policy of the class with the same number of node selector labels comes before the base policy. A named class that only the user templates have gets the three settings of `defaults` and `templates.base`.
- For the class "no value", the base policy is a policy for this rule only when the list of the classes also has a named class. Example: each file policy has a runtime class, and `defaults` and `templates.base` have no runtime class and the node selector of the sandbox nodes. The class "no value" is then in the list only because of the base policy, and its test pod gets the three settings of `defaults` and `templates.base`.
- With no named class in the list, the test pod of the class "no value" does not get the settings of the base policy. It gets the settings of a file policy or of a user template, or none, as in a version with no runtime classes. Thus the first named class in the policy file, or in the pod cache, can change the test pod of the class "no value".
- If no policy of the class uses that image, the test pod gets none of the three settings. This is also the case for a class that only pods have. Such a test pod can start on a wrong node. Thus put the node selector and the tolerations of the nodes of a class into its RuntimeClass object (section 2.3.3, S6).
- The memory limit of the test pod is `512Mi`. The test pod of a named class also has a memory request of `512Mi` (section 2.3.5). The test pod of the class "no value" has a memory request of `128Mi`.
- If the test pod cannot start, the test is not possible. The log of warren then gives the cause of Kubernetes. The text for a test pod that does not become ready names its class.
- When the test pod has a node, did not stop, and its condition `PodReadyToStartContainers` has the status `False`, the node did not make the pod sandbox. The text then names the node and gives a command for the cause: `kubectl -n <sandbox namespace> get events --field-selector reason=FailedCreatePodSandBox`. Warren does not read the events of Kubernetes. An older Kubernetes version does not set the condition.
- For a test pod that stopped, the text also has the message of Kubernetes, with a maximum of 256 bytes.

### 4.2 The sequence of the tests, the retry wait, and the warning

In one process, the tests of two classes do not operate at the same time. A test pod must not be the cause of a failure of a different test, for example through a ResourceQuota.

Each class has the time of its next test:

| Event | Time of the next test |
|---|---|
| The class comes into the list. | The time when warren adds the class to its records (section 4.1): a maximum of 30 seconds after the class comes into the list |
| A test of the class ends, and the class then has the proof. | One hour after the end of the test. Exception: 15 minutes after a test in which a network policy possibly permitted the connections of step 4 |
| A test of the class ends, and the class then has no proof. | The end of the test plus the retry wait |
| A test of a different class shows that the cluster does not apply network policies, and the class has the proof. | Immediately |

- The exception of 15 minutes applies because the network plugin possibly stopped. After you correct the network policy, the next test comes after a maximum of 15 minutes.
- The retry wait is one minute.
- Exception: the test pod did not start. This means that Kubernetes refused the test pod with the status 403 or 422, that the test pod did not become ready in 4 minutes, or that it stopped before it was ready.
- After each such test in sequence, the retry wait becomes 2 times longer: 1, 2, 4, 8, and then 15 minutes. A test with a different result sets the retry wait to one minute again.
- Warren first does the test of the class whose test is due for the longest time. For two equal times, the order of section 4.1 applies.
- A new class is due at the time when warren adds it to its records. A class whose test failed comes before the new class only when its retry time is before that time. Thus each class whose test pod cannot start adds a maximum of one test time to the first test of each other class.
- One test takes a maximum of 7 minutes. A test with a result usually takes less than one minute.
- A new start of warren (`kubectl rollout restart`) does the test of each class immediately. The new process does not have the results of the old process. Thus read `/readyz` before a new start (section 4.4).

When a test is not possible, or when a network policy possibly permitted the connections of step 4, warren writes the warning `warren cannot test if the cluster applies network policies`. It writes the warning for the class only in two conditions:

- The problem text is different from the text of the last such warning of the class. A different name of the test pod is not a different text.
- One hour passed since the last such warning of the class.

The record has the level WARN. It has the level ERROR when the problem text tells you to examine the network plugin first (section 4).

The two error records come after each test with such a result: for step 2, and for the result "the cluster does not apply network policies".

### 4.3 The class that a request needs

A sandbox starts only when the class of its policy has the proof. A sandbox gets a request only when the class of its pod has the proof.

| Operation | Class |
|---|---|
| A request to a sandbox | The class of the pod, when the sandbox has a pod that is not in deletion and did not stop. If not, the class of the policy. |
| A new pod for a request | The class of the policy |
| The start and the restart operations of the management API | The class of the policy. Warren examines it before it deletes a pod. A restart thus does not stop a sandbox whose class has no proof. A restart also examines the wait after start failures before it stops the pod: in the wait, it gets the status 502 and stops no pod (section 7.3). |
| The stop, the delete, and the reset operations | None |

- A sandbox that operates with the class of a previous policy file continues while the class of its pod has the proof. Only a new start needs the proof of the new class.
- If the policy of a request is not in the policy file, no class of a policy applies. Warren must then be ready (section 4.4): one class or more must have the proof. If warren is ready, the request gets the error of a policy that does not exist. A request to a sandbox whose pod operates still needs the class of that pod.
- With no proof for the class, the reply is the reply of a warren that is not ready (section 4.4). An HTTP request gets the status 503 with the header `Retry-After: 5`. A WebSocket gets the close code 1013. The management API gives the status 503.

### 4.4 Readiness, the readiness address, and the metrics

Warren is ready when these two conditions are true:

1. The cache of the pods and of the volumes is complete. With the user templates on, the cache of the user templates is also complete. The sandbox namespace has its policy (section 3.1). Warren examined the other network policies of the namespace (section 3.6).
2. One class or more of the list has the proof.

- A class with no proof does not stop the sandboxes of a class that has the proof. For example, if the nodes of a Kata class do not operate, the policies of the other classes continue.
- A new class in a changed policy file has no proof at first. It does not make warren not ready.
- After a rollout, the new warren process becomes ready when the first class has the proof. Kubernetes then stops the old pod. From that time, a request for a class with no proof gets the status 503 or the close code 1013 until the first test of that class ends. The clients try again ([protocol.md](protocol.md), section 4.2.3).

The readiness address (`GET /readyz` on the admin port):

| Condition | Status | Body |
|---|---|---|
| Warren stops. | 503 | `warren stops` |
| Condition 1 is not true. | 503 | The text of the first part of condition 1 that is not true |
| No class has the proof. | 503 | One line for each class of the list |
| One class or more has the proof. | 200 | The line `ok`, and then one line for each class that has no proof, or whose last test had no result |

The line of a class. The problem text is the cause for which the last test had no result:

- The class has the proof, and its last test had no result: `the last test of the network policies had no result: ` and the problem text. The sandboxes of the class continue to operate.
- The test showed that the cluster does not apply network policies: `the cluster does not apply network policies`. If a later test had no result, the line continues with `. The last test had no result: ` and the problem text.
- No test of the class had a result: `the test of the network policies is not complete`. If the class has a problem text, the line continues with `: ` and that text.
- For a named class, the line then has the text ` (runtime class <name>)`.

A class with the proof has no line when its last test had a result. The lines are in the order of section 4.1. With only the class "no value", the body has no name of a class.

A line after `ok` is important before each new start and each upgrade of warren. The new process has no result of an earlier test. If the cause of the line stays, the new process gets no proof for that class. If no class gets the proof, the new process does not become ready. After the stop of the old process, no sandbox can then be used. Correct the cause first.

- A line with the text `the test of the network policies is not complete` and no problem text shows no fault. It stays only until the end of the first test of the class.
- The body shows the last test of each class, which can be one hour old. For a class with no line, the second metric of the next table gives the time of that test. Before a new start, also examine each network policy that came or changed after that time: `kubectl -n <sandbox namespace> get networkpolicy`.

With one class or more that has the proof, `/readyz` has the status 200. Thus an alert must use these two metrics:

| Metric | Value | Alert |
|---|---|---|
| `warren_network_test_proven{runtime_class}` | 1 for a class with the proof, and 0 for a class with no proof. Each class of the list has a series. | The value is 0: no sandbox of the class can be used. |
| `warren_network_test_last_result_timestamp_seconds{runtime_class}` | The time of the last test of the class that had a result, in seconds since 1970 (Unix time). A class with no such test since the start of warren has no series. | The time is older than 2 hours: the tests of the class have no result. The expression is `time() - warren_network_test_last_result_timestamp_seconds > 7200`. |

- The label is empty for the class "no value". A class that went out of the list has no series.
- With the flag `--skip-network-policy-test`, the first metric has the value 1 for each class, and the second metric has no series.
- The second alert is necessary because a class keeps its proof while its tests have no result. The first metric then keeps the value 1.

While warren is not ready, it continues to stop idle sandboxes and to repair the network policies of the sandboxes that operate.
The management API of warren still stops and deletes sandboxes. A start and a restart are not possible.
Warren also refuses each new request to a sandbox, also when the sandbox operates. A terminal that is open stays open.
There is one exception: a stop that warren decides also applies while warren is not ready, for example the maximum lifetime ([policies.md](policies.md), section 4.2). An open terminal of such a pod closes with the notice of section 7.2. The sandbox starts again only when warren is ready for its class.

- An HTTP request gets the status 503.
- A new WebSocket does not get the status 503. Warren accepts it with the status 101, and then closes it with the close code 1013. The browser client of Open WebUI tries again after that code. The log record `access` of the WebSocket has the status 101 and the detail `sandbox not ready`.
- An HTTP request or a WebSocket that waits for the start of a sandbox gets the same result as a new one. It gets no sandbox after warren became not ready, or after the class of the sandbox lost its proof. The result can come some seconds later.
- Warren does not refuse `GET /openapi.json`. It replies with the status 200 and its complete tool list, and it sends no request to the sandbox.

These replies also apply to a request for a class with no proof while warren is ready (section 4.3).

But a request must get to warren first. If the readiness probe of the warren pod uses `/readyz`, Kubernetes sends no request to a warren that is not ready. In that condition, stop the sandboxes with `kubectl delete pod`.

### 4.5 Limits of the test

- It examines connections to a pod, not connections from a pod. A test of the connections from a pod needs a control step: the test pod must first get a connection to a destination in the cluster. That needs a rule that permits connections from the sandbox namespace, and such a rule makes the isolation weaker. Without the control step, a destination that does not answer gives the same result as a refused connection. Thus warren has no such test. The cluster check examines that direction (section 2.3.9).
- It examines one node for each class, and only the first address of the test pod.
- While a network policy of the sandbox namespace can permit warren (section 4), the test cannot find a network plugin that stopped. Each class with the proof keeps it for all that time. If the network plugin stopped, the sandboxes thus continue with no isolation. If warren accepts the policy (`--accepted-network-policies`), new sandboxes also start, and they also have no isolation. Exclude the test pod from the policy (section 3.6).
- Warren cannot exclude the network policies of the next list. They count as policies that can permit warren, also when they do not permit it:
  - A `from` with a namespace label, while warren cannot read its own namespace. Warren then knows only the label `kubernetes.io/metadata.name`.
  - A `from` with a pod label that is not in the flag `--warren-pod-labels`, while warren cannot read its own pod.
  - A rule with the name of a TCP port in place of its number. The test pod has no port with a name, but some network plugins then permit a port of a different pod, or all ports.
  - A rule for the TCP port 15008 or 4143. On such a port, the proxy of a service mesh gets the connections for all ports of a pod. Examples are Istio in the ambient mode, and Linkerd.
  - A rule with a network that has a form that warren cannot compare, for example `10.0.0.0/08`.
  - A `podSelector` or a `from` with a label that the network plugin adds itself. Some network plugins give such labels to each namespace or pod in their own memory, and the objects of the Kubernetes API do not have them. Examples are `projectcalico.org/name` (Calico) and `io.cilium.k8s.policy.cluster` (Cilium). In a rule for the namespace of warren, use the label `kubernetes.io/metadata.name`.
- The first two items of that list apply only when a permission of the namespace of warren is absent (section 9), or when a read fails. The Helm chart gives the two permissions. The problem text gives the error of the read.
- A policy that did not permit warren in an earlier test can permit it after one of three changes: a new label of the namespace of warren, a new label of the pod of warren, or a new address of warren. The network plugin can also apply a new policy only after a test. That test then has the proof, although the policy permits warren.
- Warren reads the network policies two times: before step 3 and after step 4. It does not see a policy that comes and goes away between these times. The same applies to a label of the namespace or of the pod of warren that comes and goes away. If the policy, or a policy for the label, permits warren, the result is "the cluster does not apply network policies".
- A fault of the network in step 4 can look like a refused connection. The fault must continue for a minimum of 8 seconds, because 3 connections with 4 seconds between them must fail. If the fault stops before the end of step 5, the test shows the proof, also on a cluster that does not apply network policies, and also while a network policy permits warren. The next test comes after one hour.
- Warren cannot see some causes of a successful connection in step 4. The result is then "the cluster does not apply network policies" on a correct cluster, and the log record names these causes:
  - A policy of a different type permits warren, for example a cluster-wide policy of the network plugin.
  - The pod of warren uses the network of the node of the test pod. Some network plugins permit each connection from the node of a pod.
  - The network plugin applies the delete of step 3, or a changed label of the namespace or of the pod of warren, only after more than 20 seconds. An example is a program of the network plugin that starts again on the node at that time. Cilium 1.18 and later can need approximately 35 seconds for a changed label. The next test comes after one minute, and it then shows the proof.
- A network plugin can ignore a label. An example is the pod label `pod-template-hash`, which Cilium ignores. If a policy permits only the pods that do not have such a label, it can permit warren, and warren does not see it. The result is then also "the cluster does not apply network policies".
- Some network plugins apply a policy to a new pod some seconds after its start. In that time the pod has no isolation. Warren writes a warning if a connection in step 4 is successful 3 seconds or more after the delete of the policy. Warren waits 4 seconds between two attempts, thus it does not find a shorter delay. On the AWS VPC CNI, use the strict mode.

## 5. Checks at the start of warren

Warren stops with an error message in these conditions:

- Warren operates in the sandbox namespace.
- The service account of warren does not have all necessary permissions in the sandbox namespace. The message names them.
- A namespace or a pod label in the flags is not a name that Kubernetes accepts.
- The service address of the Kubernetes API is not in a blocked network.

Warren also stops in these conditions, if it can read its own pod:

- The pod of warren does not have the labels of the flag `--warren-pod-labels`.
- The pod of warren uses the network of its node (`hostNetwork`). A network policy cannot select such a pod.
- The pod address of warren is not in a blocked network.

To read its pod, warren needs the permission of section 9 and the name of the pod.
Set the variable `WARREN_POD_NAME` from the field `metadata.name` of the pod:

```yaml
env:
  - name: WARREN_POD_NAME
    valueFrom: {fieldRef: {fieldPath: metadata.name}}
```

Without the variable, warren uses its host name. The host name is not the pod name in these conditions:

- The pod uses the network of its node. The host name is then the name of the node.
- The pod name has more than 63 characters.
- The pod sets a different host name.

If warren cannot read its pod, it writes a warning and does not do these three checks. It then also does not know each label of its pod, thus a policy for a pod label can hide a network plugin that stopped (section 4.5).
The test of the network plugin (section 4) then finds the first two conditions, and warren is not ready. A network policy that permits warren (section 3.6) can hide these two conditions. Warren is then also not ready.

Warren also reads its Namespace object at its start, after these checks. If it cannot, it writes a warning and continues. It then does not know each label of its namespace, thus a policy for a namespace label can hide a network plugin that stopped (section 4.5). Without the test of the network plugin, warren does not read the object.

Warren is not ready, and writes the cause to its log, in these conditions:

- The sandbox namespace has pods of a different owner, and the policy of the namespace does not exist. This applies at the start, and also after a person deleted the policy. The flag `--allow-other-pods` accepts the pods.
- Warren cannot make or repair the policy of the namespace.
- No runtime class in use has the proof of the test of the network plugin (section 4.4).

## 6. Flags

| Flag | Default | Function |
|---|---|---|
| `--warren-namespace` | The namespace of the pod | The namespace of the warren pods. |
| `--warren-pod-labels` | `app.kubernetes.io/name=warren` | The labels of the warren pods. |
| `--pod-name` | The host name | The name of the pod of warren. Refer to section 5. |
| `--ingress-cidrs` | None | More sources that can connect to a sandbox. Only for a warren that is not a pod, on a network where the pod addresses are reachable. |
| `--egress-blocked-cidrs` | None | More networks that the `internet` mode does not permit. |
| `--dns-namespace`, `--dns-pod-labels`, `--dns-ports`, `--dns-cidrs` | Refer to section 3.4 | The DNS service of the cluster. |
| `--accepted-network-policies` | None | Names of policies of a different owner that you accept. Section 3.6 tells what such a policy must not permit. |
| `--allow-other-pods` | Off | Accept pods of a different owner in the sandbox namespace. |
| `--skip-network-policy-test` | Off | Do not test the network plugin. |

Each flag has an environment variable: `WARREN_` and the name of the flag in upper-case letters, with `_` in place of `-`.
The flag `--version` is an exception: it has no environment variable.
The variables of the first two flags are `WARREN_NAMESPACE` and `WARREN_POD_LABELS`.

## 7. What stops a sandbox

Warren stops a pod in these conditions, in addition to the conditions of [policies.md](policies.md):

| Reason in the log and the metrics | Condition |
|---|---|
| `network_changed` | The policy file removed a network permission of the sandbox. Section 7.1 gives the changes that remove a permission. A network plugin can let an open connection continue, thus only a stop closes it. |
| `no_policy` | The policy of the sandbox is not in the file, or it has a different scope. This includes a pod of a file policy whose ID only a user template has, and a pod of a user template whose ID a file policy has ([templates.md](templates.md), sections 8.4 and 8.5). An open connection does not prevent the stop. It gets the notice of section 7.2. |
| `unreachable` | The pod is ready, and the key check of warren fails for more than 60 seconds. In the key check, warren sends one request with the key of the pod to the pod. Warren makes the check only when a request needs the sandbox. It makes the check at the first use of the pod, and again after a restart of warren or of the container. A time of more than 60 seconds with no check starts the count again. A refused key is not such a failure: warren stops that pod immediately with the reason `bad_key`. A failed read of the Secret with the key is also not such a failure, because warren cannot make the check. The pod stays, its requests wait and then get the status 503, and warren writes a warning, with a maximum of one each minute for each sandbox. A pod that goes away or gets a new address during the check is also not such a failure (section 10). After a successful check, warren makes no new check, and a connection that fails does not stop the pod. An HTTP request then gets the status 502 or 504. Each such request is a use of the sandbox, thus the idle time starts only when the requests stop. |
| `start_error` | The container cannot start, for example because the command is not in the image. The log has the message of Kubernetes. Warren stops the pod when the condition stays for 2 minutes. An image that Kubernetes cannot pull is not such a condition: warren writes the message, and the 2 minutes start at the first cause that is such a condition. |
| `public_address` | An address of the pod is not in a blocked network. |
| `no_network_policy` | A version of warren before the network policies started the pod. Warren uses this reason only in the conditions of section 8. |
| `template_deleted` | A person deleted the user template of the sandbox ([policies.md](policies.md), section 4.4). Warren also deletes the volume of the sandbox. |

A stop with the reason `start_error`, `failed`, or `not_ready` can be a start failure of the sandbox. After 2 start failures, the next start of the sandbox has a wait (section 7.3).

### 7.1 Changes of the network settings

Warren compares the network settings that a sandbox has with the settings of the new policy file.

Only these changes are a new permission. A new permission needs no stop. Warren changes the network policy of the pod a maximum of 30 seconds after it reads the new file.

- A new item of `allow`.
- `egress` changes from `none` to `internet`.
- `dns` changes from `false` to `true`.

These changes remove a permission. Warren stops the sandboxes of the policy, also when the same change of the file adds a permission. It stops them also when Kubernetes refuses the change of the network policy of the pod. The next pod gets a new network policy.

- `egress` changes from `internet` to `none`.
- `dns` changes from `true` to `false`.
- An item of `allow` that the sandbox has is not in the new file, or it is there with a change.

For `dns`, the default is a value: `true` for `internet`, and `false` for `none`.

Warren compares complete items of `allow`. It does not calculate which of two items permits more.
Thus each change of an item that exists stops the sandboxes: a change of `ports`, `cidr`, `namespace`, or `podLabels`.
This is also the case for a change that makes the item wider. Examples are one more port, an item with no `ports` key, a larger network, and fewer labels.
The same ports in a different sequence are also a change. A different sequence of the items is not a change.

To add a port or a network with no stop, add a second item and keep the first item:

```yaml
allow:
  - cidr: 203.0.113.0/24
    ports: [443]
  - cidr: 203.0.113.0/24
    ports: [8443]
```

### 7.2 Notice before a stop

Before each stop that warren decides, warren gives a notice to the open connections of the pod. This applies to each reason: the reasons of this section, of [policies.md](policies.md), section 13, and the instance operations.
An idle pod has no open connection in the warren process that stops it.

- An open WebSocket closes with the code 1012 and a text that gives the cause. Warren then sends the code 1001 to the sandbox.
- A WebSocket for which warren has a ready pod, and that does not relay messages yet, gets the same code and text. In that time, warren connects to the sandbox and sends the first message.
- An HTTP request in progress gets the status 503, the header `Retry-After: 5`, and the same text, if warren sent no part of the response. If warren sent a part of the response, the response stops.
- The log record `access` and the audit text of the WebSocket have the detail `sandbox stopped: ` and the text. The metric `warren_proxy_errors_total` counts the kind `stopped`.
- Warren waits a maximum of 2 seconds for the notice, and then deletes the pod. A client that does not read cannot keep the pod. One run of the reaper waits a maximum of 2 seconds for all pods that it stops.

| Reason | Text for the client |
|---|---|
| `max_lifetime` | The terminal restarts: maximum lifetime |
| `scheduled_reset` | The terminal restarts: scheduled reset |
| `api` | The terminal stops: a management operation |
| `api_restart` | The terminal restarts: a management operation |
| `no_policy`, `network_changed` | The terminal stops: its configuration changed |
| `template_deleted` | The terminal stops: a person deleted it |
| Each other reason. Also a pod that a person or Kubernetes deleted, and a pod that got a new address (section 10). | The terminal stops |

The texts have no data of a user and no name of a Kubernetes object.

Before the delete request, warren writes the reason to the annotation `warren.coderpunch.io/stop-reason` on the pod. The idle stop writes no annotation.
In a rollout, two warren processes operate for a short time. Each process gives the notice to its own connections when its pod cache shows the annotation or the deletion time of the pod.
A process that reads a reason that it does not know uses the text "The terminal stops", and the reason `other` in the metrics and in the audit record.
Warren gives no new connection to a pod with the annotation. If the delete request fails, the next run of the reaper sends it again.
A sandbox cannot write the annotation, because its pod has no credential for Kubernetes (section 2).

Limit for a connection of a different warren process: the process that decides the stop does not wait for that connection.
If the sandbox closes the connection with a close code before the pod cache of the other process shows the stop, the client gets the code of the sandbox.
If the connection to the sandbox breaks, the other process waits 1 second for its pod cache. After that second, the client gets the code 1011.
While its pod watch does not operate (section 10), the other process sees the stop later.

The code and the text are information for the user. They are not proof that warren decided a stop.
Warren passes a close code and a text of a sandbox to the client. Thus a sandbox can also send the code 1012 with each text.
The proof for an administrator is the log of warren. The audit text of a WebSocket starts with `sandbox stopped: ` for a notice, and with `closed by sandbox` for a close message of the sandbox.

### 7.3 A sandbox that does not start

Warren counts the start failures of each sandbox. After 2 start failures, it waits before the next start of that sandbox. Thus a sandbox whose pods cannot start does not make warren start and delete pods with no end.
Examples of a cause are a node that does not have the handler of the runtime class, a RuntimeClass object that a person deleted, a node with no free disk space, and an image or a command that cannot start.

A start failure is one of these two events:

| Event | Condition |
|---|---|
| A refused pod | Kubernetes refuses the create request of the pod with the status 403 or 422. The record has the reason `refused`. |
| A pod that did not start | Warren stops a pod with the reason `failed`, `start_error`, or `not_ready`, and the pod gave no lease in this warren process. A pod gave a lease when a request of this process got the use of the pod. |

- The status 403 includes each refusal of an admission step. Examples are a RuntimeClass that does not exist, the Pod Security Standard, a LimitRange, and a ResourceQuota that is full. Warren cannot know the admission step from the status.
- Thus after 2 refusals of a full ResourceQuota, a sandbox has the wait. After the quota has free space again, the sandbox starts at the first request after the end of its wait.
- The limits `--max-sandboxes` and `--max-sandboxes-per-user` of warren are not a start failure. Warren examines them before the create request.
- Each pod counts one time, also when two parts of warren stop it at the same time, and also when its delete request fails and warren stops it again.

The count and the wait:

- A count of less than 2 gives no wait. The count 2 gives a wait of 5 seconds after the last failure. Each more failure makes the wait 2 times longer. The maximum is 5 minutes. This is the wait of a sandbox that refuses its key (`bad_key`).
- A lease on a pod of the sandbox removes the count. Warren removes a count whose last failure is more than one hour old.
- The count is for one sandbox. With the scope `chat` or `model`, each new chat ID or model ID is a new sandbox with a count of its own. The limits for the sandboxes of each user and for all sandboxes then limit the pods.
- The count is in the memory of the warren process. A restart of warren sets each count to zero. After a restart, a pod that gave a lease to the previous process counts as a pod with no lease.

In the wait, warren makes no pod for the sandbox:

| Caller | Reply |
|---|---|
| HTTP request | The status 502 with the text `The terminal cannot start. Tell an administrator.` The metric `warren_proxy_errors_total` counts the kind `backend`. The log record `access` has the detail `sandbox start failed`. |
| WebSocket | The close code 1011 with the same text. The browser client tries again after this code ([protocol.md](protocol.md), section 4.2.3). Each attempt in the wait gets the same reply. The metric `warren_proxy_errors_total` counts the kind `backend`. The log record `access` has the status 101 and the detail `sandbox start failed`. |
| Start or restart operation of the management API | The status 502 with the text `The sandbox did not start. Examine the log of warren.` The log record `access` has the detail `instance operation: start: start failed` or `instance operation: restart: start failed`. A restart operation examines the wait before it stops the pod of the sandbox. In the wait, the pod continues. A start operation first deletes a pod of the sandbox that stopped, and then examines the wait. |

- A start of a user template whose sandbox has a volume of a previous file policy also gets the replies of the table. This is not a start failure, and it does not change the count. Warren writes a different warning ([templates.md](templates.md), section 8.5).
- The request of a refused pod gets the status 502 with the text `The terminal is not available`, or the close code 1011.
- A request that waits while a pod of its sandbox fails continues. If the count then gives a wait, the request gets the replies of the table. If not, warren starts a new pod. If the time of the request ends first, it gets the status 503, or the close code 1013.

The log records:

- For each start failure, warren writes the warning `a sandbox did not start`. Its fields are `sandbox`, `template` (the policy ID), `runtime_class`, `node`, `reason`, and `count`. A refused pod has the class of the policy and no node.
- For the reason `failed`, the record also has `pod_reason` and `pod_message`: the reason and the message of the pod. For the reason `not_ready`, it has `conditions`, with each condition of the pod that is not true, and `waiting`, with the reasons of the containers that wait. For a refused pod, it has `error`: the message of the Kubernetes API. For the reason `start_error`, the earlier record of the container that cannot start gives the cause (section 7).
- Each text value has a maximum of 256 bytes. The record has the policy ID, and not the policy name: a user can set the name of a user template.
- A pod that has a node, that did not stop, that no warren process decided to stop, and whose condition `PodReadyToStartContainers` has the status `False` for more than one minute, gets one warning `the node of a sandbox does not make the pod sandbox`. Its fields are `sandbox`, `template`, `runtime_class`, `node`, and `command`. The field `command` has the command that shows the cause: `kubectl -n <sandbox namespace> get events --field-selector reason=FailedCreatePodSandBox`. Warren stops that pod with the reason `not_ready` after the time of `--start-timeout`, as each pod that does not become ready.
- The record of a container that cannot start (reason `start_error`) has the field `runtime_class`.

## 8. Upgrade from a version with no network policies

- The upgrade stops all sandboxes. Their volumes stay. Files of a sandbox with ephemeral storage are lost.
- The new version stops the sandboxes of the previous version with the reason `no_network_policy` only when these two conditions are true:
  - The sandbox namespace has its policy (section 3.1).
  - The runtime class of the pod has the proof that the cluster applies network policies (section 4). With the flag `--skip-network-policy-test`, the new version does not wait for a test.
- While one of the two conditions is not true, the new version does not use that reason for the pod. It makes no network policy for those sandboxes. Without the policy of the namespace, the new version is not ready.
  It stops them with these reasons, as it stops a sandbox of the new version: `idle`, `failed`, `not_ready`, `volume_gone`, `no_policy`, and `start_error`.
- If warren and the sandboxes are in one namespace, warren does not start. Keep the namespace with the volumes as the sandbox namespace, and move warren to a new namespace.
- To go back to the previous version: stop the new version, then delete the network policies of warren:

```bash
kubectl -n <sandbox namespace> delete networkpolicy -l app.kubernetes.io/managed-by=warren
```

## 9. Kubernetes objects and permissions

| Object | Name | Life |
|---|---|---|
| NetworkPolicy | `warren-default-deny` | As long as warren operates. |
| NetworkPolicy | The name of the Secret of the same start | The same as its pod. |
| Pod, NetworkPolicy | `warren-canary-` and 8 hexadecimal characters | Some seconds, during the test of the network plugin. Warren makes one test pod for each runtime class in use, one after the other (section 4.2). |

Permissions of the service account of warren in the sandbox namespace, in addition to the permissions of [policies.md](policies.md), section 12.
The Helm chart puts them in the Role `<release>` of the sandbox namespace ([install.md](install.md), section 9.2):

| Resource | Verbs |
|---|---|
| `networkpolicies` (`networking.k8s.io`) | `get`, `list`, `create`, `update`, `patch`, `delete` |

The runtime classes need no other permission. Warren does not read RuntimeClass objects and the events of Kubernetes.

With `templates.enabled: true` in the policy file, warren also needs the permission for the ConfigMaps of the user templates in the sandbox namespace ([policies.md](policies.md), section 12, and [templates.md](templates.md), section 9.2):

| Resource | Verbs |
|---|---|
| `configmaps` | `get`, `list`, `watch`, `create`, `update`, `delete` |

With this permission, warren can read and change each ConfigMap of the sandbox namespace. A sandbox has no credential for the Kubernetes API. Thus put no other ConfigMap in the sandbox namespace.

Optional permissions in the namespace of warren. The Helm chart puts them in the Role `<release>-self` of the release namespace:

| Resource | Verbs | Use |
|---|---|---|
| `pods` | `get` | Warren examines its own pod (section 5), and it reads the labels of that pod in each test of the network plugin (section 4). |
| `namespaces`, with the `resourceNames` item `<namespace of warren>` | `get` | Warren reads the labels of its own namespace in each test of the network plugin. |

A Role can permit the read of only one Namespace object: that of its own namespace. Thus warren cannot read a different namespace, and it cannot get a list of the namespaces.

## 10. The address of a sandbox

When a pod is gone, Kubernetes can give its address to a different pod. A request to the old address then goes to the sandbox of a different user.
That sandbox gets the request, the content of the files, and the key of the pod. It can also send a false reply.
Thus warren must know that the address still belongs to the pod of the user.
Warren makes a new connection to the sandbox for each request, and it sends the request one time only.

Warren has a cache of the pods. The Kubernetes API sends each change of a pod to warren. This is the pod watch.
While the pod watch operates, the cache is correct. Warren then uses the address in the cache.

The pod watch can stop:

| Condition | Time until warren knows it |
|---|---|
| The connection closes, or the Kubernetes API ends the pod watch. | None |
| The connection is lost, and warren gets no sign of it. An example is a node or a network device that stops. | Approximately 45 seconds with HTTP/2, which is usual. The maximum is 75 seconds. |
| An instance of the Kubernetes API loses its database, and it keeps the pod watch open with no changes. | Warren does not find this condition. |

Warren then starts a new pod watch. The Kubernetes API first sends the changes that warren did not get. Thus warren uses its cache again 2 seconds after the start of the new pod watch.
Each pod watch also has a normal end after 5 to 10 minutes. The same 2 seconds then apply.

If the Kubernetes API does not accept the new pod watch or does not answer, warren tries again. After some failed attempts, the time between two attempts is 30 to 60 seconds. Thus after an outage of more than one minute, the pod watch can start up to 60 seconds after the end of the outage. Until then, the sandboxes that operate continue (section 10.1), and a new sandbox waits.

The changes that warren did not get can also come after these 2 seconds. The cache is then old until they come. An example is an instance of the Kubernetes API that is behind the other instances.
Warren finds this condition only for a sandbox about which it has a newer reply of the Kubernetes API (section 10.1). Warren then does not use the older state in its cache. It reads the pod before each request to that sandbox until its cache has the changes.

### 10.1 Requests while the pod watch does not operate

Before each request, warren reads the pod from the Kubernetes API. The result depends on the reply:

| Reply | Result |
|---|---|
| The pod is ready. | The request goes to the address in the reply. If the container started again, warren first examines the key of the pod. |
| The pod is gone, is not ready, or is in deletion. Or a different pod has its name. | The request waits. Warren does not stop the pod and does not start a new pod because of this reply. |
| The Kubernetes API refuses the read, for example with the status 401 or 403. | The request waits. Warren writes a warning. |
| The Kubernetes API does not answer. | Warren uses the last known address, and writes a warning. |

Warren makes this read only for a pod that its cache shows as ready. A request for a different pod, for example for a new sandbox, waits until warren gets the changes of the pods again.

- A request that waits operates as a request that waits for the start of its sandbox. At the end of its time, it gets the status 503 or the close code 1013.
- These results are "does not answer": no connection, no reply in 2 seconds, the status 429, and each status of 500 or more. A reply that is not from the Kubernetes API is also such a result, for example a page of a proxy.
- The requests to one sandbox share one read. The reply counts for 1 second.
- After a read with no reply, no request waits for a read for 5 seconds. In that time, warren uses the last known address for all sandboxes. It does a maximum of one read each second to find the end of the outage.
- This applies while the Kubernetes API answers no read. If it answers only some reads, warren continues to read, and each request can have a delay of up to 2 seconds.
- A request that comes before the end of the first read with no reply waits a maximum of 2 seconds. The same applies to a request that comes more than 5 seconds after the end of the last read with no reply. All other requests have no delay.
- Warren uses the last known address only for a pod whose key it examined before. If not, warren would send the key to an address that nothing confirms. If the container started again before the outage, and no request came after that, a request waits until the Kubernetes API answers.
- Warren does not see a restart of the container in the outage. It then uses the key that it examined before.
- If warren starts again in the outage, it is not ready: each request to a sandbox gets the status 503 until the Kubernetes API answers (section 4.4).
- The last known address can come from the last reply. If that reply showed that the pod is gone, the request waits. It also waits if a newer reply showed that address for the pod of a different sandbox.
- An open connection stays open. But a reply or the pod watch can show that the pod is gone, stops, or failed, or that it has a new address. The connection then gets the notice of section 7.2. A pod gets a new address when its node starts again.
- Two types of connections have no confirmation of their address:
  - A connection that started on the last known address.
  - A connection from the time before the pod watch stopped. Warren can find that stop late, and its cache is old in that time. This applies when the pod watch does not operate for 10 seconds or more.
- Warren tries to read the pod of such a connection each 10 seconds, also with no new request. It continues until a reply shows that the pod is ready, or until the connection gets the notice. It reads a maximum of 20 pods at the same time. With very many connections and a slow Kubernetes API, the time between two attempts is thus longer.
- Warren stays ready. The readiness address (section 4.4) does not show this condition.

The rule for an API that does not answer is a decision of the owner of the project ([protocol.md](protocol.md), section 9.5, decision 8). An outage of the Kubernetes API thus does not stop the terminals.
The risk that stays is in [threat-model.md](threat-model.md), section 4.3.

### 10.2 The log records

Warren writes each of the two last warnings a maximum of one time each minute, for all sandboxes together.

| Start of the message | Condition | What to do |
|---|---|---|
| `the pod watch does not operate` | The pod watch does not operate for more than 1 minute. | Examine the Kubernetes API and the connection of warren to it. |
| `the pod watch operates again` | The condition of the first row ended. The field `duration` gives its time. | Nothing |
| `the Kubernetes API refuses to show the pod of a sandbox` | The Kubernetes API refuses the read. The field `error` gives the cause. | Examine the Role, the RoleBinding, and the service account of warren. Warren needs the verbs `get`, `list`, and `watch` for `pods` ([policies.md](policies.md), section 12). |
| `the Kubernetes API does not answer` | Warren uses the last known address of a sandbox. | Examine the Kubernetes API. |

Do not remove the permissions for `pods` while warren operates. The open pod watch continues for a maximum of 10 minutes. After that, each request to a sandbox waits until warren has the permissions again.
