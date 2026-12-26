# Feature parity with the Open WebUI enterprise orchestrator

Status: research record and proposal. The owner of the project must approve the "Plan" column.

## 1. Sources and rules

| Item | Value |
|---|---|
| Source | Public documentation only: `docs.openwebui.com`, from the repository `github.com/open-webui/docs` |
| Commit | `1bcfdcdbf33f6dce876c1d6cdb4ad92cb71f4188` (2026-11-25) |
| Main pages | `/features/open-terminal/terminals/` and the pages below it |
| Other pages | `/features/open-terminal/setup/connecting`, `/features/open-terminal/setup/updating`, `/features/open-terminal/advanced/multi-user`, `/features/open-terminal/advanced/security`, `/reference/env-configuration`, `/reference/server-side-tool-calling` |
| Second read | The website `docs.openwebui.com` on 2026-11-28: the page `/features/open-terminal/terminals/`, the page `/features/open-terminal/terminals/orchestration`, and the pages below that page. The record of this read has no commit of the documentation repository. |
| Third read | The website `docs.openwebui.com` on 2026-12-04: `/features/open-terminal/terminals/orchestration`, `/features/open-terminal/terminals/orchestration/environment-variables`, `/features/open-terminal/terminals/orchestration/system-prompts`, and `/features/open-terminal/advanced/configuration`. The record of this read has no commit of the documentation repository. |

Clean-room rules that apply to this document:

- This document lists features only. It contains no code and no configuration that came from the documentation.
- No person read the `open-webui/terminals` repository for this document. The public documentation refers to the README of that repository for some settings. This document does not use that README.
- Names of settings, headers, and fields are facts. This document gives them where they are necessary to identify a feature.

The owner made decisions about the open work on 2026-11-28 and on 2026-11-29. The documents in [specs/](specs/README.md) describe that work.
A note with the words "Not in the code at this time" marks a row whose work is planned and not complete.
When a colon comes after these words, they apply only to the part of the note that the sentence names.
Section 19 has the open items of this document.

In this document, "the orchestrator" means the enterprise product that the public documentation describes.
"The documentation" means the public documentation.

## 2. Words that the documentation uses

| Word | Meaning |
|---|---|
| Terminal | A named workspace definition that a user makes in Open WebUI. |
| Template | The same object, as the orchestrator stores it. |
| Instance | One container or pod that the orchestrator starts from a template. |
| Policy | The old object (before orchestrator version 0.4.0). A policy belonged to a connection. The documentation says that templates replaced policies. |
| Machine | The word for a terminal on some pages of the documentation of 2026-11-28, for example the page `creating-terminals`. Other pages of that date use the word "terminal". |

The warren specification uses the word "policy" for a named set of sandbox settings.
One warren policy has the same function as one template.
The warren word for an instance is "sandbox".
A "file policy" is a policy that an administrator defines in the policy file (`specs/06-writable-templates.md`, section 2).
A "user template" is a template that a user makes in Open WebUI (`specs/06-writable-templates.md`, section 2).

## 3. Plan values

| Value | Meaning |
|---|---|
| v1 | In the first release. |
| Later | Not in the first release. Possible in a subsequent release. |
| Won't do | Not planned. The note gives the reason. |
| Not applicable | Open WebUI or Open Terminal supplies the feature. Warren has no work to do. |

## 4. Architecture

| Feature in the documentation | Plan | Note |
|---|---|---|
| The orchestrator is between Open WebUI and the instances. All traffic goes through it. | v1 | Same flow in warren. This includes port previews, the browser view, and the desktop view. Refer to `open-terminal-api.md`, section 7. |
| The orchestrator has the same tool interface as Open Terminal. Open WebUI uses it as a terminal server. | v1 | Warren is a reverse proxy for the Open Terminal API. |
| One instance has its own files, processes, packages, limits, and network profile. | v1 | One pod for each scope key. |
| A template ID and a context ID identify an instance. The context ID is `default`, `user:<id>`, `chat:<id>`, or `model:<id>`. | v1 | Warren uses the same context ID forms. Open WebUI reads them. Refer to `protocol.md`, section 4.6. |
| The orchestrator makes a private API key for each instance. | v1 | Warren keeps the key in a Secret. |
| Open WebUI finds the server type `orchestrator` when the administrator saves the connection. | v1 | Refer to `protocol.md`, section 3.1. Warren must answer the template list call. |

## 5. Backends

| Feature in the documentation | Plan | Note |
|---|---|---|
| Docker backend on one host. It needs the Docker socket. | Won't do | Warren is for Kubernetes only. The documentation says that Docker instances on a shared network can connect to the ports of other instances. |
| Kubernetes backend. The orchestrator makes pods, volumes, and services directly. | v1 | This is the warren model. |
| Kubernetes operator backend with a custom resource and a second controller. | Won't do | Warren is the controller. Warren keeps its state in labels and annotations. A custom resource is not necessary. |
| Instance phases in the status of the custom resource. | Won't do | Warren shows the state in pod annotations, metrics, and the instance list. |
| OpenShift restricted mode (pods that are not root). | Later | Warren always applies the restricted Pod Security Standard. A test on OpenShift is not in the first release. |
| A kubeconfig setting for an orchestrator that is not in the cluster. | Later | The flag `--kubeconfig` is in the code (`cmd/warren/main.go`). Only the tests of that package use it, and no other document describes it. For a warren that is not a pod, the flag `--ingress-cidrs` is also necessary (`isolation.md`, section 6). In that mode, two checks at the start of warren do less (`internal/kube/network.go`, `SelfCheck`). Warren examines its own pod only when `--pod-name` and `--warren-namespace` have values. Warren examines the address of the Kubernetes API only when the variable `KUBERNETES_SERVICE_HOST` has an address. The plan value is not decided. Refer to open item O2 of section 19. |
| Deployment as a subchart of the Open WebUI Helm chart, with a key that the chart makes. | Won't do | Warren has its own Helm chart. The chart makes no key. Refer to `install.md`. |

## 6. Instance scopes

| Feature in the documentation | Plan | Note |
|---|---|---|
| Shared scope: one instance for all users of a terminal. | v1 | |
| User scope: one instance for each user. | v1 | |
| Chat scope: one instance for each saved chat. A temporary chat cannot use it. | v1 | |
| Model scope: one instance for each model. All users of the model share it. | v1 | Only possible with an orchestrator connection. Refer to `protocol.md`, section 9.2. |
| The scope cannot change while instances exist. | v1 | For a file policy, warren does not prevent the change. After a change, warren stops the pods of the previous scope and keeps their volumes. Refer to `policies.md`, section 11. For a user template, warren refuses the change with the status 409 while the template has a pod or a volume (`specs/06-writable-templates.md`, section 5.3). |
| Per-automation scope. The documentation describes none. | Later | The warren specification puts it in a subsequent release. |

## 7. Lifecycle

| Feature in the documentation | Plan | Note |
|---|---|---|
| The orchestrator makes an instance on the first request and uses it again for subsequent requests. | v1 | |
| On Kubernetes, the proxy starts after the pod is ready. | v1 | A readiness gate on the Open Terminal health route. |
| A slow start shows in Open WebUI as a timeout message. The remedy is a larger Open WebUI timeout (default 60 seconds). | v1 | Warren holds the first request until the pod is ready or a deadline occurs. Open WebUI has shorter limits for some calls. Refer to `protocol.md`, section 9.4. |
| Idle timeout. The orchestrator stops the instance and keeps the files. The environment default is "off". The Helm chart default is 30 minutes. | v1 | Warren has an idle timeout that an administrator can set. The default is "on". |
| The activity time of an instance is the time of the last proxied request. | v1 | Warren also counts an open WebSocket as activity. The documentation does not define this case. |
| Idle timeout for each template (`idle_timeout_minutes`). | v1 | Field in a policy. A change applies also to the pods that operate. Warren gives the value in effect in the field `idle_timeout_minutes` of the template data (`protocol.md`, section 4.6). |
| Maximum lifetime, for the orchestrator and for each template. The orchestrator stops the instance, also during use. The files stay. The orchestrator setting is `TERMINALS_MAX_LIFETIME_MINUTES`. The default is 0, which turns the function off. The time counts from the start of the instance. A terminal can have its own value, `max_lifetime_minutes`, and its own idle time, `idle_timeout_minutes`. The value of a terminal replaces the value of the server, and the value 0 turns the function off for that terminal. Source: `docs.openwebui.com/features/open-terminal/terminals/orchestration/`, section "Idle Cleanup, Lifetime and Scheduled Resets", read on 2026-11-28 and on 2026-12-04. | v1 | The flag `--max-lifetime` and the policy key `maxLifetime` (`policies.md`, section 4.2). The default is 0, which turns the function off. The age counts from the creation of the pod. The volume stays. Warren gives the values in effect in the fields `max_lifetime_minutes` and `idle_timeout_minutes` of the template data (`protocol.md`, section 4.6). Addition in warren: before the stop, warren closes the open WebSockets with the code 1012 and a text that gives the cause (`isolation.md`, section 7.2). The documentation describes no notice. Refer to `specs/04-maximum-lifetime.md`. |
| Scheduled reset. The orchestrator clears the files at one date and time, each week (`@weekly`), each month (`@monthly`), or on a cron schedule, with an optional time zone. It also refreshes the instances that are in use. An administrator sets it in the orchestrator interface. | v1 | The policy key `reset` with `schedule` and `timeZone` (`policies.md`, section 4.3). Different in warren: the schedule is a key of a policy. Each sandbox with persistent storage keeps an empty volume and stays in the instance list. A sandbox that has no volume is not in the instance list after the reset (`policies.md`, section 10). Warren does a reset that it missed. Warren refuses a schedule with more than one time in each hour. The public documentation names no field of the template data for the reset schedule. It names only `idle_timeout_minutes` and `max_lifetime_minutes` (`docs.openwebui.com/features/open-terminal/terminals/orchestration/`, section "Idle Cleanup, Lifetime and Scheduled Resets", read on 2026-12-04). Thus warren gives no field for the schedule, and the name of the policy must tell the users about it. Refer to `specs/05-scheduled-reset.md`. |
| Instance operations: start, stop, restart, delete. | v1 | Warren implements the instance calls. Refer to `protocol.md`, section 9.5. |
| Restart stops an instance and starts it again with the current template settings. | v1 | |
| Instance operation: reset (clear the files and start again). | v1 | Warren deletes the pod and the volume, and makes a new, empty volume. The instance stays in the instance list. Warren does not start the instance again: the next request of a user does that. Open WebUI 0.13.4 has no control for this operation. |
| A deleted instance keeps its volume on the operator backend. A deleted terminal removes its instances and files. | v1 | Different in warren: the delete operation for an instance removes the pod and the volume. The Open WebUI user interface tells the person that the delete removes the instance and its files. The stop operation keeps the volume. A file policy is part of the warren configuration, thus Open WebUI cannot delete it. When an administrator removes a policy from the file, warren keeps its volumes. Only an explicit cleanup operation deletes them. Refer to `policies.md`, section 11.1. The delete of a user template stops its sandboxes and deletes their volumes (`policies.md`, section 4.4, and `specs/06-writable-templates.md`, section 5.4). |
| A template change applies only to instances that start after the change. | v1 | Warren reads the policy file again with no restart. The idle time, the maximum lifetime, the retention time, and the user list apply immediately. Refer to `policies.md`, section 11. |
| Setup script that runs at each start of an instance. Open Terminal reads it from an environment variable. | v1 | Warren passes the variable. A setup script that needs root or a network download can fail in a restricted sandbox. |
| A setting for the image pull policy. | v1 | |
| Docker backend: when the orchestrator stops, open sessions stop and the containers continue. The orchestrator finds the containers again when it starts. | v1 | Warren reads its state from Kubernetes at start-up. Open WebSockets stop when warren stops. |

## 8. Storage

| Feature in the documentation | Plan | Note |
|---|---|---|
| Only the home directory stays after a restart. | v1 | The PVC is the home directory. |
| An optional PVC for each instance, with a storage class and a size (default `1Gi`). The default is "on". | v1 | One PVC for each scope key. The default is "on" for the scopes `user` and `shared`, and "off" for the scopes `chat` and `model`. Refer to `policies.md`, section 7. |
| The PVC stays when the pod stops because of the idle timeout. | v1 | |
| A retention time for a volume that no instance uses. The documentation describes none. | v1 | Addition in warren. It is necessary for a policy with the scope `chat` or `model` and persistent storage. |
| Limits on the number of volumes, for each user and in total. The documentation describes none. | v1 | Addition in warren. |
| The Secret with the instance key also stays when the pod stops. | Won't do | Warren makes a new key at each pod start. A key then has a shorter life. |
| Storage modes with the names `per-user`, `shared`, and `shared-rwo`. The documentation does not define them. | Later | |
| Orchestrator state in SQLite or PostgreSQL. | Won't do | Warren keeps its state in Kubernetes objects. |
| Docker bind mounts and extra mounts for all instances. | Won't do | Docker only. |

## 9. Template fields and policy fields

| Feature in the documentation | Plan | Note |
|---|---|---|
| Name. | v1 | |
| Scope. | v1 | |
| Image, with an orchestrator default. A second default for Kubernetes backends. | v1 | One default image in warren. |
| CPU and memory. The documentation says that the orchestrator sets limits only, not requests. | v1 | Warren sets requests and limits. |
| Storage size. | v1 | |
| Network profile: a name that selects one network configuration that an administrator defined. | v1 | In warren, the network settings are the key `network` of a policy. Warren shows them to Open WebUI as `internet`, `none`, or `custom`. Refer to `policies.md`, section 14. A user template selects a network profile by its name, and an administrator defines the profiles (`specs/06-writable-templates.md`, sections 4 and 5.1). |
| Environment variables as raw strings. | v1 | Warren does not show the variables of a file policy to Open WebUI. For a user template, warren shows the variables that the user set (`specs/06-writable-templates.md`, section 5.5). |
| Start directory. Open Terminal reads it from an environment variable. | v1 | Warren passes the variable. |
| Runtime class (gVisor or Kata). The documentation describes none. | v1 | Addition in warren: the policy key `runtimeClassName`. The key is in the code. Warren does one test of the network plugin for each runtime class in use, and starts a sandbox only when its class has the proof (`isolation.md`, section 4). The check `runtimeclass` starts a sandbox with a runtime class on the kind cluster. That check passed on 2026-12-25. The requirements of a Kata configuration are in `isolation.md`, section 2.3. The Kata configuration is "tested" only after the record of the cluster check with Kata exists (`isolation.md`, section 2.3.9). No such record exists at this time. The owner decided on 2026-11-29 that the sandboxes get a runtime class of their own. Refer to `specs/07-kata-microvm.md`. |
| Changes to the security context and the pod template of an instance. | Won't do | Warren has a fixed restricted security context. A policy can set the runtime class, the node selector, the tolerations, the user ID, a user namespace, and the start command. Refer to `isolation.md`, section 2. |
| Node selector and tolerations. In the documentation these are orchestrator settings, not template fields. | v1 | Keys of a policy, and of the `defaults` of the policy file. |
| Users make and change templates in the Open WebUI user interface. A user needs the Write permission on the connection. A new template is private until a person shares it. | v1 | An administrator defines file policies in a YAML file or a ConfigMap, and warren shows each file policy to Open WebUI as a read-only template. With `templates.enabled: true`, Open WebUI can also make, change, and delete user templates. Warren keeps each user template in a ConfigMap. Refer to `templates.md`. |

The Open WebUI user interface accepts a decimal number for CPU, for example `0.5`. It accepts a size such as `512Mi` or `2Gi` for memory and storage (`protocol.md`, section 4.6).
Warren must show values in these forms.

## 10. Limits

| Feature in the documentation | Plan | Note |
|---|---|---|
| Maximum CPU, memory, and storage that a template can request. | v1 | The key `templates.limits` of the policy file. The maximum applies also to a field that the user does not set. Refer to `templates.md`, section 3. |
| Image allowlist with glob patterns. In the orchestrator, an empty list permits each image. | v1 | Different in warren: an empty list permits no image. A user template can then use only the default image. The status call cannot show this difference: an empty `allowed_images` means "each image" for the orchestrator. Also different: the first part of a pattern must be a registry host: a name with a `.` or a `:`, or `localhost`. It must have no `*`. Thus warren refuses a pattern such as `myorg/app:*`, and an image of Docker Hub needs the full form `docker.io/<namespace>/<name>`. Refer to `templates.md`, sections 3.1 and 3.5. |
| Restricted mode that applies restricted security settings. | v1 | Always on in warren. There is no setting to turn it off. |
| In restricted mode, the orchestrator rejects a template that sets the in-container egress filter or package installation at start-up. | v1 | These Open Terminal functions need root or `NET_ADMIN`. Warren rejects a policy that sets them. |
| Limit on the number of instances for each user. The documentation describes none. | v1 | Addition in warren. |

## 11. Environment variables

| Feature in the documentation | Plan | Note |
|---|---|---|
| The orchestrator passes the template variables to each instance. | v1 | For a user template, each instance also gets the variables of `defaults.env` and of `templates.base.env` of the policy file. A user template can replace a variable of `defaults.env`. It cannot set a name of `templates.base.env` or of `templates.base.lockedEnv` (`templates.md`, section 5). |
| The orchestrator removes the Open Terminal API key variable from a template. | v1 | Different in warren: warren makes a new key for each pod. A file policy cannot set the variable. Warren refuses a user template that has it with the status 422, and does not remove it with no message (`templates.md`, section 5.1). |
| The orchestrator adds variables that give the CPU and memory limits to the processes in the instance: `OPEN_TERMINAL_CPU_LIMIT`, `OPEN_TERMINAL_CPU_COUNT`, `OPEN_TERMINAL_MEMORY_LIMIT`, and `OPEN_TERMINAL_MEMORY_BYTES` (page `orchestration/environment-variables`). | v1 | The documentation says that a system prompt or a tool can read them. In warren, a command in the sandbox reads them from the environment of the first process (`policies.md`, section 8). Open Terminal 0.18.1 does not use them (`open-terminal-api.md`, section 8.6). Warren gives them to no system prompt. Refer to `specs/03-limit-variables.md`. |
| A system prompt variable in the orchestrator environment becomes the default for all instances. The variable is `OPEN_TERMINAL_SYSTEM_PROMPT` (page `orchestration/environment-variables`). | v1 | The key `defaults.env` of the policy file gives a variable to all sandboxes. A policy can replace it (`policies.md`, section 4.1). Warren does not refuse the name `OPEN_TERMINAL_SYSTEM_PROMPT` (`internal/policy/policy.go`, `reservedEnv`). The settings page of Open Terminal says that this variable replaces the generated prompt with a template (page `/features/open-terminal/advanced/configuration`, read on 2026-12-04). Open Terminal 0.18.1 reads `OPEN_TERMINAL_SYSTEM_PROMPT`. `GET /system` then gives the value with the placeholders `os`, `kernel`, `arch`, `hostname`, `user`, `shell`, `python_version`, and `home` replaced, and without the text of `OPEN_TERMINAL_INFO` (`open-terminal-api.md`, section 8.6). |
| The documentation warns that all users of a terminal can see its environment variables. | Not applicable | The warren documentation gives the same warning. A policy is not a place for secrets (`policies.md`, section 1). `templates.md`, section 1.2, names each reader of the variables of a user template. |

## 12. Authentication and access

| Feature in the documentation | Plan | Note |
|---|---|---|
| Open WebUI sends one static API key to the orchestrator as a bearer token. | v1 | The warren specification calls this the static API key mode. |
| The orchestrator trusts all requests that have the key. Open WebUI gives the identity in headers. | v1 | Warren logs a warning in this mode. Refer to `protocol.md`, section 9.3. |
| Terminals from an orchestrator connection always use the static key. The documentation describes no token verification in the current version. | v1 | Warren uses the same model. The current protocol sends no user token to an orchestrator. Thus warren does not verify user tokens. Refer to `protocol.md`, section 9.5. |
| If no key is set, the orchestrator makes one at each start and prints it. | Won't do | Warren does not start without a key from a Secret. |
| The same key opens the administrator interface and the template API. | v1 | The paths that Open WebUI calls must accept the connection key. A second key is possible only for direct administrator calls. |
| Connection access grants in Open WebUI: read and write, for users and groups. | Not applicable | Open WebUI applies them before it calls warren. |
| A user can share one terminal with users and groups in Open WebUI. | Not applicable | Open WebUI keeps the grants. This is the primary method to give a policy to users or groups. Cases E3, E4, and E8 of the end-to-end test (`test/e2e/`) examine this method for a file policy. They passed on 2026-12-25 with Open WebUI 0.13.4: before a share, a user with only the Read permission on the connection does not see a file policy. An administrator can share it with a user, and a share sends only a read call to warren. The source of that version gives two more facts: a share with a group is possible, and a share for all users is not possible. Refer to `protocol.md`, section 9.5. |
| A person with write access to the connection can open the files and the system data of each instance on it. | Not applicable | Open WebUI applies it. Warren gets only the ID of the instance owner, and not the ID of the manager. Refer to `protocol.md`, section 6.1. Open WebUI 0.13.4 keeps no owner of a template: such a person can also change and delete each user template of the connection (`protocol.md`, section 4.6, and `templates.md`, section 1.1). |
| Selection of a policy by user or group in the orchestrator. The documentation describes none. | v1 | Open WebUI selects by user and group with its access grants. For a file policy, cases E3, E4, and E8 of the end-to-end test examine this with shares for users. They passed on 2026-12-25 with Open WebUI 0.13.4: the access grants operate for a file policy (`protocol.md`, section 9.5). Addition in warren: an optional list of permitted user IDs in a policy. |

## 13. Administrator interface and API

| Feature in the documentation | Plan | Note |
|---|---|---|
| Web interface at `/` with template and instance views, and a setting to turn it off. | Later | The warren specification puts the administrator interface in a subsequent release. |
| Template API. The documentation does not list its paths. | v1 | Read calls, status call, instance calls, and the write calls for user templates (`specs/06-writable-templates.md`, section 5). File policies are read-only. A delete that is not complete after 60 seconds gets the status 200 with `{"id": ..., "deleted": false, "pending": true}`, and the reaper continues the delete (`policies.md`, section 4.4). Warren uses only the client behaviour in `protocol.md`, section 4.6. |
| Instance list with state, and system information for each instance. | v1 | Open Terminal supplies the system information through the proxy. |

## 14. Network and isolation

| Feature in the documentation | Plan | Note |
|---|---|---|
| Optional NetworkPolicy objects for the orchestrator and the instance pods. The default is "off". | v1 | The policies of the sandboxes are always on in warren. The sandbox namespace has a policy that refuses all connections, and each sandbox has its own policy. Ingress is possible only from warren. Warren tests that the cluster applies the policies. Refer to `isolation.md`, sections 3 and 4. The Helm chart makes a NetworkPolicy for the warren pod, and the value `networkPolicy.enabled`, with the default `true`, can turn it off (`install.md`, section 5.1). Warren does one test for each runtime class in use (`isolation.md`, section 4). |
| Egress control with the in-container domain filter of Open Terminal. It needs `NET_ADMIN`. | Won't do | It conflicts with the restricted Pod Security Standard. |
| Egress control with Kubernetes NetworkPolicy. | v1 | The modes `internet` and `none`, and a list of permitted networks or pods in each policy. The `internet` mode blocks private networks and the addresses of the cluster. Refer to `isolation.md`, section 3.3. |
| Egress control by domain name in a network policy. The documentation describes none. | Later | Standard NetworkPolicy has no domain rules. Some CNI plug-ins have them. |
| Namespace setting for instances. | v1 | One dedicated namespace for sandboxes. |
| Labels on instance pods. A setting of the orchestrator adds more labels to the objects that it makes (`TERMINALS_KUBERNETES_LABELS`, page `orchestration`, read on 2026-12-04). | Later | Warren puts its own labels and annotations on the objects of a sandbox. They hold the state of warren. Warren has no setting for more labels, and no specification describes one. A label of an administrator must not replace a label that holds the state of warren. Thus such a setting needs a design. The plan value is not decided. Refer to open item O1 of section 19. |
| One Service for each instance, with a setting for the Service type. | Won't do | Warren connects to the pod IP address. Fewer objects and fewer permissions are necessary. |
| The setting for the root of the file browser is visual only and is not a security control. | Not applicable | Open Terminal behaviour. The threat model must include this fact. |

## 15. Observability

| Feature in the documentation | Plan | Note |
|---|---|---|
| Logs with a level setting. | v1 | Structured JSON logs. |
| Metrics. The documentation describes none. | v1 | Addition in warren: Prometheus metrics. |
| Audit log. The documentation describes none. | v1 | Addition in warren: a record of each new sandbox and each access. On an orchestrator connection, the record contains the instance owner. Warren cannot know if a manager is the real caller. |
| Tracing. The documentation describes none. | Later | |

## 16. Scale

| Feature in the documentation | Plan | Note |
|---|---|---|
| More than one worker process or replica. | Later | Warren v1 operates with one active replica. State in Kubernetes makes a restart safe. |
| More than one orchestrator connection in Open WebUI. | Not applicable | Open WebUI function. More than one warren deployment is possible. |
| Multi-cluster operation. The documentation describes none. | Later | The warren specification puts it in a subsequent release. |
| Quota interface. The documentation describes none. | Later | The warren specification puts it in a subsequent release. |

## 17. Version compatibility

The documentation says that the current orchestrator needs Open WebUI 0.13.4 or later.
Warren v1 has the same minimum: Open WebUI 0.13.4.

The end-to-end test of `specs/01-end-to-end-test.md` is the proof of the minimum version. The minimum version is the version of the Open WebUI image in `test/e2e/manifests.yaml`. At this time it is 0.13.4.
The workflow `e2e.yml` runs that test each night and on a manual start. The release workflow `release.yml` also calls it for the commit of each release tag (`specs/02-helm-chart-and-image.md`, section 6.2). The first complete run was on 2026-12-25, and each case passed.
When a person approves a new version of that image, the minimum version in this section and in `protocol.md`, section 9.5, decision 1, moves with it (`specs/01-end-to-end-test.md`, section 6).

The documentation of 2026-12-04 calls the setting names of `protocol.md` the older names of new names: `TERMINAL_SERVER_CONNECTIONS` (new: `MACHINE_CONNECTIONS`), `AIOHTTP_CLIENT_TIMEOUT_TERMINAL` (new: `AIOHTTP_CLIENT_TIMEOUT_MACHINE`), and `TERMINAL_PROXY_HEADERS` (new: `MACHINE_PROXY_HEADERS`). Fact P15 of `specs/01-end-to-end-test.md`, section 3.1, has the page.
Version 0.13.4 has none of the new names (`protocol.md`, section 10). The documentation gives no version for the change. Open item O4 of `specs/01-end-to-end-test.md` applies.

## 18. Items that the documentation does not define

Warren must make its own decision for each of these items. No public source gives the behaviour of the orchestrator.

1. If an open WebSocket with no messages counts as activity for the idle timeout. Warren proposal: it counts.
2. The maximum wait and the error reply for a request that arrives while a pod starts.
3. The health route of the orchestrator.
4. The format of the instance ID. The context ID has a defined form (section 4).
5. The limits on the number of instances.
6. The behaviour with more than one replica.
7. The storage modes (section 8).

## 19. Open items

Each item needs a decision of the owner. The specifications have their own open items (`specs/README.md`).

| No. | Item |
|---|---|
| O1 | Not decided: the plan value of the row "Labels on instance pods" (section 14). The orchestrator has a setting that adds more labels to the objects that it makes. Warren has no such setting, and no specification describes one. Option (a): the plan value is "v1". A specification gets the work: a key `labels` in `defaults` and in a policy. Warren refuses a name that it uses for its state: a name with the prefix `warren.coderpunch.io/`, and `app.kubernetes.io/managed-by`. Consequence: an administrator can mark the sandbox objects, for example for a cost report. The first release has more work. Option (b): the plan value is "Later", and the gap is in `specs/README.md`, section 2. Consequence: the first release has no such work. An administrator who needs more labels has no method. Recommendation: option (b), because Open WebUI does not read these labels, no user data depends on them, and each new source of labels is a risk for the labels that hold the state of warren. The text of section 14 uses option (b) until the owner decides. |
| O2 | Not decided: the plan value of the row about the kubeconfig setting (section 5). The question is if a warren process that is not a pod of the cluster is a supported mode. The flag `--kubeconfig` is in the code. Only the tests of `cmd/warren` use it, and no other document describes it. Option (a): the mode is supported, and the plan value is "v1". `isolation.md`, sections 5 and 6, get the flag and its conditions: `--ingress-cidrs` is necessary, and the administrator must set `--egress-blocked-cidrs`, because warren does not examine the address of the Kubernetes API in this mode. `threat-model.md`, section 4.3, says that each host of an ingress network can connect to a sandbox. One more test operates warren outside the cluster. Consequence: more documents and one test. The protection of a sandbox then depends on networks that the administrator names. Option (b): the mode is not supported, and the plan value is "Later". The flag stays in the code for development, and the note says that only the tests of `cmd/warren` use it. Consequence: no work. A person who operates warren outside the cluster gets no help from the documents. Recommendation: option (b), because the start checks that protect the addresses of the cluster do less in this mode, and the chart of `specs/02-helm-chart-and-image.md` installs warren only as a pod. The text of section 5 uses option (b) until the owner decides. |
| O3 | Not decided: the source of the fact for the row about the system prompt variable (section 11). The row has the plan value "v1" because `defaults.env` gives a variable to all sandboxes. Before the work of `specs/03-limit-variables.md`, no record showed that Open Terminal 0.18.1 reads `OPEN_TERMINAL_SYSTEM_PROMPT`. Option (a): a read of the source code of Open Terminal 0.18.1. `CONTRIBUTING.md`, section 1, permits this source. The work of `specs/03-limit-variables.md`, section 3.5, does this read. Its fact F5 gives the variables that the code of `GET /system` uses. That work records the file and the line in `open-terminal-api.md`, section 8.6, which is a new section. It then puts the result in the place of the last three sentences of the note in section 11. Consequence: the record is for the version of the default image (`cmd/warren/main.go`, `defaultImage`). Option (b): the public documentation is the only source (section 11 has the page). Consequence: no more work. The page describes the current version of Open Terminal, and not version 0.18.1. If version 0.18.1 does not read the variable, the row promises a function that has no effect. Option (c): a cluster check sets the variable in `defaults.env` and reads the reply of `GET /system`. Consequence: each run of the checks proves the function with the real image. A specification must get this check. Recommendation: option (a), because `open-terminal-api.md` is the record for version 0.18.1, and this read is small. The text of section 11 uses option (a): it has the result of that read (`open-terminal-api.md`, section 8.6). |
