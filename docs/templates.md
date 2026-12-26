# User templates

This document describes the user templates of warren: the templates that a person makes, changes, and deletes in the Open WebUI user interface.
Open WebUI calls a template a "terminal". The design is in [specs/06-writable-templates.md](specs/06-writable-templates.md).

There are two types of templates:

| Type | Who makes it | Where warren keeps it | Can Open WebUI change it? |
|---|---|---|---|
| File policy | An administrator, in the policy file ([policies.md](policies.md)) | The policy file | No. A change call and a delete call get the status 403. |
| User template | A person in Open WebUI, with the management API | One ConfigMap in the sandbox namespace (section 9) | Yes, inside the template rules of section 3 |

For the proxy and for the start of a sandbox, a usable user template is a policy. Only its source is different.
The function is off by default. With the function off, warren has only file policies.

## 1. Warnings

Read these warnings before you turn the function on.

1. **The Write permission is trust in all templates.** In Open WebUI, a person makes templates with the Write permission on the connection. Such a person can read, change, and delete each user template of the connection, also the templates of other persons. Such a person can also stop, start, restart, reset, and delete each instance of each template of the connection, and open the files and the system data of each instance, also of the file policies. Open WebUI keeps no owner of a template (section 1.1). Give the Write permission only to persons who can see all sandboxes of the connection. For a separate group of template makers, use a second warren installation with its own connection.
2. **The person who makes a template runs code in the sandbox of each user of the template.** The methods are the setup script (`OPEN_TERMINAL_SETUP_SCRIPT`), the variables, and the image. That person also sets the text that the model of each user reads, for example `OPEN_TERMINAL_SYSTEM_PROMPT` and `OPEN_TERMINAL_INFO`. Each user of a user template trusts each person who has the Write permission, also when each user has a sandbox of their own.
3. **The delete of a user template deletes the files of all its users.** Warren stops each sandbox of the template and deletes each volume of the template, in each scope. Warren asks for no confirmation. This is different from a file policy: the removal of a file policy keeps its volumes ([policies.md](policies.md), section 11.1).
4. **A variable is not a place for a secret.** Section 1.2 names the readers of the variables of a user template.
5. **An image pattern is a trust decision.** Each image that a pattern of `allowedImages` permits is trusted software ([threat-model.md](threat-model.md), section 4.2). A pattern with `*` permits each new tag of a repository. A `*` also agrees with `/`: the pattern `registry.example/team*` permits `registry.example/team-b/x`. A `*` after the tag also agrees with `@sha256:` and a digest: such a pattern permits each image of the repository. Each pattern starts with a registry host, thus the registry of each permitted image is exact (section 3.5). The start command must be correct for each image that the patterns permit ([isolation.md](isolation.md), section 2.1).
6. **A network profile is for each user.** A person with the Write permission can give each profile of `networkProfiles` to a template. Put only profiles there that each user can have.
7. **The name of a template is not unique.** Warren does not compare the name of a user template with the names of other templates and policies. A person can give a user template the name of a file policy, or a name with characters that look the same. Open WebUI shows the names.
8. **Do not give a file policy an ID in the form of a UUID.** Open WebUI makes the ID of each user template as a UUID. A file policy with the same ID has priority, and the user template is then not in use (section 8.4). When the file policy goes away, the user template cannot use the sandboxes of that policy (section 8.5).
9. **A schedule of `defaults` or of `templates.base` clears the files of each user template.** The template data does not show it. Section 3.3 gives the rule.
10. **A template that cannot start uses the sandbox places of its users.** An image or a setup script that never becomes ready holds one place of a user for a maximum of `--start-timeout` at each attempt. The reaper stops such a pod after 2 minutes for a start error, or with the reason `not_ready`. After 2 such start failures of one sandbox, each next start of that sandbox has a wait of 5 seconds to 5 minutes ([isolation.md](isolation.md), section 7.3). The count is for one sandbox. Warren has no count of start failures for each template.

### 1.1 What Open WebUI permits with the Write permission

Facts from the source code of Open WebUI 0.13.4 (2026-12-05). These are the answers to the second fact of open item O3 of the specification. [protocol.md](protocol.md), section 4.6, has the same facts.

- Open WebUI keeps no owner of a template. After a make call, it stores only one access grant `read` for the person who made the template (`backend/open_webui/routers/templates.py:86-89`).
- Each template call examines only the Write permission on the connection, and not the person who made the template. These are the read of one template, the change, the delete, the read and the write of the shares, the instance list, and each instance operation (`routers/templates.py:97-118`, `:121-145`, `:169-176`, `:194-204`, and `utils/terminals.py:140-148`).
- Thus a person with the Write permission can change and delete a user template that a different person made, and can replace its shares.
- An instance operation uses the `user_id` of the request body, or else the ID of the caller. Open WebUI does not examine that the caller is the owner of the instance (`routers/templates.py:196`).
- A person with the Write permission sees each template of the connection in the terminal list (`utils/terminals.py:164`, `:173-183`).
- A person with only the Read permission cannot read one template, change it, delete it, share it, or send an instance operation. Open WebUI replies with the status 403 "Terminal connection write access required" before it calls warren (`utils/terminals.py:143-145`).

### 1.2 Who can read the variables of a user template

- Each user of a sandbox of the template, each model that uses it, and the setup script. They read all variables of the pod, also those of `defaults.env` and `templates.base.env`, and also the locked variables.
- Each person with the Write permission on the connection, through the read calls of the management API. A read reply has only the variables that the user set. It has no variable of `defaults.env` or of `templates.base.env`.
- Each account of the cluster that can read the ConfigMaps or the pods of the sandbox namespace.

Facts from the source code of Open WebUI 0.13.4 (2026-12-05) for the accounts of Open WebUI. These are the answers to the third fact of open item O3 of the specification:

- Open WebUI gives the template data with `env` to its client only in the read of one template, and in the replies of the make call and of the change call. Each of these routes needs the Write permission on the connection (`routers/templates.py:77-108`, `utils/terminals.py:140-148`).
- The terminal list gives each user only the selector, the URL of the connection, the name, the template ID, the scope, and the setting for the files of a chat. It has no `env` (`routers/terminals.py:282-290`, `utils/terminals.py:184-197`).
- Thus a user with only the Read permission and a share of the template gets no variable from Open WebUI. That user can read the variables in the sandbox.

## 2. Turn the function on

1. Add the key `templates` with `enabled: true` to the policy file (section 3).
2. Give the service account of warren the permission for the ConfigMaps of the sandbox namespace (section 9.2).
   - With the Helm chart and the value `policies`, the chart gives the permission when `policies.templates.enabled` is `true`.
   - With `existingPolicyConfigMap`, the chart cannot read the file. Set the value `templates.rbac: true` ([install.md](install.md), section 5.3).
3. Start warren again. Warren reads `templates.enabled` only at its start. With the Helm chart and the value `policies`, a change of the switch makes a new warren pod. With `existingPolicyConfigMap`, a change of `templates.rbac` makes a new warren pod. Change the ConfigMap before `helm upgrade`. If you change only the ConfigMap, start warren again yourself:

   ```bash
   kubectl -n warren-system rollout restart deploy/warren
   ```

4. Set `--max-volumes`, or a ResourceQuota for the sandbox namespace. With the function on and `--max-volumes` at 0, warren writes a warning at its start.

With the function on and no permission, warren does not start. The message names each absent verb.

Warren reads the policy file again each 30 seconds ([policies.md](policies.md), section 11). The other keys of `templates` apply at that read. If the read finds a different value of `enabled`, the function does not change, and warren keeps the template rules that it had before that read. Warren writes this error to its log one time for each change of the file that it reads with a different value: "templates.enabled changed in the policy file. Start warren again to apply the change." A read of a file with no change writes no record. The file policies and the `defaults` of the new file apply.

In development mode (`--dev-upstream-url`), the function is always off. If the file has `enabled: true`, warren writes a warning at its start.

## 3. Template rules

The key `templates` of the policy file has the template rules. The parser examines the key also when `enabled` is `false`. A file with an error in this key is not valid.

```yaml
templates:
  enabled: true
  maxTemplates: 200
  scopes: [user, chat, shared]
  limits:
    cpu: 2
    memory: 4Gi
    storage: 10Gi
  allowedImages:
    - "ghcr.io/open-webui/open-terminal:0.18.1-openshift"
    - "registry.example/terminals/*"
  networkProfiles:
    internet: {egress: internet}
    none: {egress: none}
    databases:
      egress: none
      dns: true
      allow:
        - namespace: databases
          podLabels: {app: postgres}
          ports: [5432]
  defaultNetworkProfile: internet
  base:
    runtimeClassName: gvisor
    idleTimeout: 30m
    storage: {retention: 30d}
```

| Key | Default | Function |
|---|---|---|
| `enabled` | `false` | Turns the function on. Warren reads this key only at its start. |
| `maxTemplates` | `100` | The maximum number of user templates. A template in deletion and a template that warren cannot read count. |
| `scopes` | `[user, chat, shared]` | The scopes that a user template can have. `model` is possible. It is not in the default, because Open WebUI does not examine each model ID ([protocol.md](protocol.md), section 6.1). |
| `limits.cpu`, `limits.memory`, `limits.storage` | The default limits of a policy ([policies.md](policies.md), section 6), and `1Gi` for storage | The maximum of the CPU limit, the memory limit, and the storage size of a user template. The maximum applies also to a field that the user does not set. |
| `allowedImages` | Empty | Patterns for the images that a user template can set. Empty means that a user template cannot set an image. In the orchestrator, an empty list permits each image. |
| `networkProfiles` | `internet` and `none` | Names with network settings. A value has the keys of `network` ([policies.md](policies.md), section 14). A file that sets this key gives all names: the two default names are then not there unless the file has them. A maximum of 32 names. |
| `defaultNetworkProfile` | `internet` | The profile of a user template that sets none. It must be a name of `networkProfiles`. |
| `base` | Empty | Settings that each user template gets (section 3.2). |
| `base.lockedEnv` | Empty | More names of variables that a user template cannot set. A maximum of 64 names. |

Other rules:

- The key `policies` stays necessary, with a minimum of one policy.
- If `defaults.network` has `egress: none`, the file must set `defaultNetworkProfile`. Thus an administrator with strict defaults selects the network of the user templates explicitly.
- An error of `base` has the line of the key `base`.

### 3.1 The status call

Open WebUI shows the limits in its dialog. Warren gives them in the status call:

| Field | Value |
|---|---|
| `allowed_images` | The patterns of `allowedImages`, with commas. The Open WebUI user interface ignores an item that contains `*`. An empty list gives the empty string. |
| `max_cpu` | `limits.cpu`, as a JSON number |
| `max_memory`, `max_storage` | `limits.memory`, `limits.storage`, for example `4Gi` |
| `network_profiles` | The names of `networkProfiles` |

The field `allowed_images` cannot say that the server permits no image. Thus the dialog can accept an image that warren refuses. The make call then gets the status 422.
A file policy shows `internet`, `none`, or `custom` in its field `network_profile`. The name rules of section 3.4 keep these three words exact.

### 3.2 The key `base`

- `base` can have each key of `defaults` ([policies.md](policies.md), section 4.1), and the key `lockedEnv`. This includes `maxLifetime` and `reset`.
- These keys are not permitted in `base`: `image`, `network`, `resources.limits`, and `storage.type`.
- The values of `defaults` apply first, then the values of `base`, then the fields of the user template.
- A user template can replace only the storage size of `base`.
- The parser examines `base` as it examines `defaults`. Then it examines the merge of `defaults` and `base` in the same way. Thus a reserved name in `base.env` is an error of the file. `defaults.env` and `base.env` together have a maximum of 64 names.
- The storage type of a user template is the default of its scope ([policies.md](policies.md), section 5): persistent for `user` and shared, and ephemeral for `chat` and `model`. Thus a user template of the scope `chat` or `model` makes no volume.
- The limit for `ephemeral-storage` comes from `defaults.resources.limits`, or it is the default of a policy.
- The requests of the pod come from `defaults` and `base`. If a request for CPU or memory is more than the limit of the template, warren makes the request equal to the limit.
- The start command comes from `base.command`, then from `defaults.command`, or it is the default command of warren.
- The runtime class of the user templates is the value of `runtimeClassName` after the merge of `defaults` and `base`.

### 3.3 The times and the schedule

- A user cannot set the idle time, the maximum lifetime, and the reset schedule. They come from `defaults`, then from `base`, then from the flags.
- The template data shows the idle time and the maximum lifetime in the output fields `idle_timeout_minutes` and `max_lifetime_minutes`. A write call ignores these two fields.
- The template data has no field for the schedule. Thus a schedule of `defaults` or of `base` deletes the files of each user template, and Open WebUI does not show it.
- Tell the users about each schedule of `defaults` and of `base`. The notice at the reset gives the cause: "The terminal restarts: scheduled reset".
- Warren writes the warning about a maximum lifetime that is less than the idle time also for `base`. The field `policy` of that record has the value `templates.base`.
- The warning of a schedule ([policies.md](policies.md), section 4.3.4) has one record for all user templates. Its field `policy` has the value `templates.base`.

### 3.4 The network profiles

- A profile name has 1 to 63 characters: lower-case letters, digits, and `-`.
- The name `custom` is not permitted.
- A profile with the name `internet` must have `egress: internet` and no `allow` list, and must not turn DNS off. A profile with the name `none` must have `egress: none`, no `dns: true`, and no `allow` list.
- A profile is the complete network setting of a user template. It replaces the `network` value of `defaults`. A user template gets no `dns` value and no `allow` list from `defaults`.
- A profile with no `egress` key has `egress: internet`, as a policy has.
- The parser examines each profile with the rules of the key `network` of a policy.

If you remove a profile from the file, each template with that profile becomes blocked (section 6). Its network setting is then `egress: none` with no DNS. If the removed profile permitted more, warren stops the sandboxes of these templates with the reason `network_changed` ([isolation.md](isolation.md), section 7.1). If the removed profile permitted nothing, the sandboxes continue.

### 3.5 The image patterns

- A pattern is the complete image reference. The character `*` agrees with each sequence of characters, also `/` and `:`. No other character is special.
- A pattern has a maximum of 512 bytes. It has only the characters of an image reference and `*`.
- A pattern must have a `/`, and the part before the first `/` must have no `*`. Thus the first part of each permitted image is exact.
- The first part of a pattern must be a registry host: a name with a `.` or a `:`, or the name `localhost`. If not, the file is not valid. Examples of correct patterns: `registry.example.com/terminals/*`, `registry:5000/terminals/*`, `localhost/terminals/*`, and `docker.io/myorg/*`.
- The container runtime reads a first part with no `.`, no `:`, and not `localhost` as a namespace on Docker Hub. For example, the image `registry/terminals/app:1` is the image `docker.io/registry/terminals/app:1`, and the owner of the namespace `registry` on Docker Hub can publish such an image. Usually that owner is not your organization. Thus the parser refuses the patterns `registry/terminals/*` and `myorg/app:*`.
- For an image of Docker Hub, write the full form `docker.io/<namespace>/<name>`, in the pattern and in the field `image` of the template. Warren adds no default registry. For an official image of Docker Hub, the namespace is `library`, for example `docker.io/library/python:*`.
- For a registry whose name has no `.`, write the name with its port, for example `registry:5000/terminals/*`. The field `image` of the template must then have the same first part.
- Upgrade: a file of a previous version can have a pattern such as `myorg/app:*`. This version refuses that file. At its start, warren then does not start. At a change of the file, warren keeps the previous policies ([policies.md](policies.md), section 11). Before the upgrade, change each such pattern to the full form, for example `docker.io/myorg/app:*`. Also change the field `image` of each user template that has the short form. If not, such a template becomes blocked (section 6).
- A `*` also agrees with `@sha256:` and a digest. Kubernetes then pulls the image of the digest, and the tag has no effect. Thus the pattern `registry.example/app:1.*` permits each image of the repository `registry.example/app`, also an image with a different tag or with no tag. To permit only one image, write the pattern with no `*`, or with its digest.
- Warren compares the pattern and the image as texts. It adds no default registry and no default tag. An image reference with no `/` agrees with no pattern: the user must write the reference with its registry.

## 4. Fields of a user template

A user template can set only these eight fields.

| Field | Rule | Value of `null`, or of a field that is not in the data |
|---|---|---|
| `name` | Necessary. A JSON string of 1 to 128 bytes of UTF-8. No white space at the start or the end. No control character. | Not possible |
| `scope` | `user`, `chat`, `model`, or `null` (shared). It must be in `scopes`. | The shared scope |
| `image` | A JSON string of a maximum of 512 bytes that agrees with one pattern of `allowedImages`. It must be an image reference. | The image of `defaults`, or the flag `--sandbox-image` |
| `cpu_limit` | A decimal number as a JSON string or a JSON number. A maximum of three digits after the `.`. No sign, no exponent, no unit, and no zero before a different digit. From `0.001` to `limits.cpu`. | The CPU limit of `defaults`, or `2`. A maximum of `limits.cpu`. |
| `memory_limit` | A size as a JSON string. From `16Mi` to `limits.memory`. | The memory limit of `defaults`, or `2Gi`. A maximum of `limits.memory`. |
| `storage` | A size as a JSON string. From `1Mi` to `limits.storage`. | The storage size of `base`, then of `defaults`, or `1Gi`. A maximum of `limits.storage`. |
| `network_profile` | A JSON string with a name of `networkProfiles`. | `defaultNetworkProfile` |
| `env` | An object with text values (section 5). | Only the variables of `defaults` and `base` |

- A size is a quantity of Kubernetes with the rules of [policies.md](policies.md), section 6. A size with no unit is a number of bytes. Thus `512` is less than each minimum, and it is an error. The text of a size has a maximum of 64 bytes.
- The dialog of Open WebUI 0.13.4 accepts some texts that warren refuses with the status 422 (`UserTerminalsModal.svelte:145-161`). These are units in lower-case letters (`2gi`), a space or a `B` (`2 Gi`, `2GB`), `m` for megabytes, and a CPU value such as `.5`. For Kubernetes, `512m` is 0.512 bytes. Use the units `Ki`, `Mi`, `Gi`, `Ti`, `k`, `M`, `G`, or `T`, for example `512Mi`, and a CPU value such as `0.5`.
- Warren keeps the text of the request for `cpu_limit`, `memory_limit`, and `storage`. A read call gives that text as a JSON string. For example, `0.50` stays `0.50`, and the pod has the CPU limit `500m`.
- Warren ignores a field that it does not know, and it does not keep it. `idle_timeout_minutes` and `max_lifetime_minutes` are such fields in a request.
- A user template has no user list. Open WebUI selects the users with its access grants.

## 5. Variables

- A maximum of 64 variables. A name has a maximum of 128 bytes and the form of a C identifier.
- One value has a maximum of 16 KiB, and it has no NUL character.
- All names and values of the template together have a maximum of 32 KiB.
- The variables of `defaults.env` and `base.env` are in each sandbox of each user template. A user template can replace a variable of `defaults.env` whose name is not in `base.env` and not in `base.lockedEnv`.
- `OPEN_TERMINAL_EXECUTE_TIMEOUT` must be a number of seconds from 1 to 300.
- A locked variable is not a hidden variable. Each process of the sandbox can read each variable of the pod.

### 5.1 Names that a user template cannot set

| Names | Cause |
|---|---|
| The names of `templates.base.env` | An administrator set them. Each name of `base.env` is locked. |
| The names of `templates.base.lockedEnv` | An administrator locked them. Example: `lockedEnv: [OPEN_TERMINAL_SETUP_SCRIPT]` refuses the setup script for each user template. |
| `OPEN_TERMINAL_API_KEY`, `OPEN_TERMINAL_API_KEY_FILE` | Warren makes a new key for each pod. |
| `OPEN_TERMINAL_ISOLATED`, `OPEN_TERMINAL_MULTI_USER`, `OPEN_TERMINAL_USER_PREFIX` | Warren sets the isolation mode. One sandbox for each scope key gives the isolation. |
| `OPEN_TERMINAL_PACKAGES`, `OPEN_TERMINAL_PIP_PACKAGES`, `OPEN_TERMINAL_NPM_PACKAGES`, `OPEN_TERMINAL_ALLOWED_DOMAINS` | They need root privilege or a network download at each start. |
| `OPEN_TERMINAL_UVICORN_TIMEOUT_KEEP_ALIVE` | It has no effect: warren uses a new connection for each request. |
| `OPEN_TERMINAL_CPU_LIMIT`, `OPEN_TERMINAL_CPU_COUNT`, `OPEN_TERMINAL_MEMORY_LIMIT`, `OPEN_TERMINAL_MEMORY_BYTES` | Warren sets them from the limits of the template. |
| `HOME`, `XDG_CONFIG_HOME`, `XDG_STATE_HOME`, `XDG_CACHE_HOME`, `XDG_DATA_HOME` | Warren mounts the home directory at a fixed path. |
| `PATH`, `LD_PRELOAD`, `LD_LIBRARY_PATH`, `LD_AUDIT`, `PYTHONPATH`, `PYTHONHOME`, `PYTHONSTARTUP`, `PYTHONUSERBASE`, `BASH_ENV`, `ENV` | They select the programs and libraries that the server loads. |

The reserved names are the names of a file policy ([policies.md](policies.md), section 8). A make call or a change call with such a name gets the status 422. The text names the variable and says that the server is the cause. Warren does not remove a variable with no message: the person must see that the variable has no effect.

The public documentation of the orchestrator describes these variables for a terminal (`docs.openwebui.com/features/open-terminal/terminals/orchestration/environment-variables`, read on 2026-12-04). Warren refuses them:

| Variable | Orchestrator | Warren |
|---|---|---|
| `OPEN_TERMINAL_API_KEY` | Removes it from the variables of a terminal, with no error. | Status 422 |
| `OPEN_TERMINAL_ALLOWED_DOMAINS`, `OPEN_TERMINAL_PACKAGES`, `OPEN_TERMINAL_PIP_PACKAGES`, `OPEN_TERMINAL_NPM_PACKAGES` | Usual variables of a terminal | Status 422 |

`OPEN_TERMINAL_LOG_DIR` is not a reserved name. A template that sets it to a path with no write access breaks only the commands of its own sandboxes ([open-terminal-api.md](open-terminal-api.md), section 8.4).

### 5.2 The start directory and the setup script

The dialog of Open WebUI has a field for `OPEN_TERMINAL_START_DIR` and a field for `OPEN_TERMINAL_SETUP_SCRIPT`. Facts for Open Terminal 0.18.1 ([open-terminal-api.md](open-terminal-api.md), section 8.4.1):

- The two variables have an effect with the start command of warren.
- The script runs at each start of the sandbox, in the start directory, before the server listens. Thus the sandbox is not ready until the script ends. There is no time limit for the script.
- A request waits a maximum of 50 seconds for a start. Kubernetes starts the container again after 300 seconds with no answer. Warren stops the pod after the time of `--start-timeout`. Thus a long script can cause a start that fails.
- The script does not get the variables with the prefix `OPEN_TERMINAL_`.
- A failure of the script does not stop the server. The log of the script is in `.open-terminal/setup.log` of the home directory.
- A start directory outside the home directory has no effect.
- A script that needs root privilege or a download can fail in a sandbox. The network profile of the template applies to the script.

## 6. States of a user template

| State | Condition | Result |
|---|---|---|
| Usable | The stored data agrees with the template rules of this time. | A sandbox can start. The template is in the template list. |
| Blocked | The stored data violates the template rules of this time, for example after an administrator made a limit smaller. | No sandbox starts. The pods that operate continue, until a time limit stops them. The template is in the template list, and its read call gets the status 200. A person can change it: a change with valid data makes it usable. |
| Held | Warren cannot read the ConfigMap: the key `template.json` is absent, is not a JSON object, has a JSON error, or has a `version` that is not 1. Or its `data` is absent or is not a JSON object, or a field has the wrong JSON type, a wrong or empty name, or a scope that is not one of the four values. | No person can use it. Its pods and its volumes stay. It is not in the template list. Warren writes one error record to its log, with the ID and the cause. |
| In deletion | A delete call came, and the ConfigMap is not gone yet (section 7.3). | It is not in the template list. No sandbox starts. Warren stops its pods and deletes its volumes. |

What a person and a client see:

| Call | Usable | Blocked | Held | In deletion |
|---|---|---|---|---|
| Read of the template | 200 | 200 | 503 with `Retry-After: 30` | 404 |
| HTTP request to a sandbox | Route | Route to a pod that operates. With no pod: 409 "This terminal cannot start. Its settings do not agree with the rules of the server." | 503 with `Retry-After: 30` | 404 |
| WebSocket | Route | Route to a pod that operates. With no pod: close code 4003 with the same text | Close code 1013 | Close code 4004 |
| Start and restart operations | As for a file policy | 409, with the text and the field of the violation. The restart does not stop the pod. | 503 with `Retry-After: 30` | 404 |

- A blocked template gets the network setting of its profile. If its profile name is not in `networkProfiles`, the setting is `egress: none` with no DNS (section 3.4).
- The scheduled reset applies to a blocked template. It does not apply to a held template and to a template in deletion.
- The retention time of the volumes applies to a blocked template. It does not apply to a held template. When a person repairs a held template, or makes a removed ConfigMap again, the retention time starts again ([policies.md](policies.md), section 7.1).
- The warning record of a blocked template has the ID and the name of the field. Warren writes it when the template becomes blocked.

## 7. The management API

Open WebUI calls these routes with the connection key ([protocol.md](protocol.md), section 4.6). The design of each reply is in the specification, sections 5.2 to 5.6.

| Call | Success | Important refusals |
|---|---|---|
| `POST /api/v1/terminals/templates` | 200 with `{"id": ..., "data": {...}}` | 403 with the function off. 409 for an ID that exists, or for pods or volumes with the ID. 422 for a field that is not valid, or for an ID that is not a lower-case UUID. 429 at `maxTemplates`. |
| `PATCH /api/v1/terminals/templates/{id}` | 200 with the complete template | 403 for a file policy. 404 for an unknown ID. 409 for a scope change while the template has a pod, a volume, or a start in progress. 409 for a change at the same time. 422 for a field that is not valid. |
| `DELETE /api/v1/terminals/templates/{id}` | 200 with `{"id": ..., "deleted": true}`. If pods or volumes stay after 60 seconds: 200 with `{"id": ..., "deleted": false, "pending": true}`. | 403 for a file policy. 404 for an unknown ID. |
| `GET /api/v1/terminals/templates`, `GET /api/v1/terminals/templates/{id}` | The file policies and the user templates | 503 with `Retry-After: 5` before warren read the ConfigMaps |

- A change call can have all fields or only the changed fields. A field in the body replaces the value, and `null` means "the default of the server". Open WebUI 0.13.4 sends all eight fields.
- A body has a maximum of 256 KiB. A larger body gets the status 400.
- A read reply has the data that the user set: `null` for a field with no value, the name of the network profile, and only the variables of the user. It also has the output fields of section 3.3.
- Each error text is a fixed text. It has no value of the request and no text of Kubernetes. The text for a field error has the form `<field>: <text>`. The Open WebUI user interface shows the text.
- A write that Kubernetes refuses gets the status 502 with the text "Warren cannot save the terminal. Try again later." The text of Kubernetes is only in the log of warren.
- Before each change call and each delete call of a person, Open WebUI 0.13.4 reads the template ([protocol.md](protocol.md), section 4.6). It sends the write call only after a success of that read. The one exception is a delete that Open WebUI sends with no read: it deletes a new template when it cannot keep the access grant of that template (`routers/templates.py:86-92`). Thus a person in Open WebUI cannot delete a held template, and cannot send a second delete call for a template in deletion. An administrator uses the procedures of section 8 for a held template.
- The status call, the limits, and the readiness: refer to sections 3.1 and 10.

### 7.1 Audit records

A management call has no user identity. Thus the log of warren is the only record in warren of a write call. Warren writes the records `template created`, `template changed`, `template delete started`, `template deleted`, and `template write refused` ([policies.md](policies.md), section 13).
No record has the name of a template, the text of its image, or the value of a variable.

### 7.2 Limits for persons and users

- Warren does not know which user made a template. It cannot limit the number of templates for one user. `maxTemplates` limits the total. The count reads the cache: calls at the same time can make some more templates than the maximum.
- The limit for the sandboxes of a user (`--max-sandboxes-per-user`) applies at each start, as for a file policy.
- A volume of a user template counts for the volume limit of the user that started its sandbox first, in each scope ([policies.md](policies.md), section 7.4). A volume of a file policy counts only in the scopes `chat` and `model`.
- The read calls answer from memory. The template list has a maximum size of approximately `maxTemplates` times 200 KiB. The JSON escapes can make the variables of a template 6 times longer than their 32 KiB: warren writes most control characters, `<`, `>`, and `&` as 6 bytes. That is approximately 20 MiB with the default of 100 templates. Make `maxTemplates` smaller to limit it.

## 8. Procedures

### 8.1 Turn the function off

1. Set `enabled: false`, or remove the key `templates`.
2. Start warren again (section 2, step 3). With `existingPolicyConfigMap`, you can then remove the value `templates.rbac: true`.

With the function off:

- Warren does not read the ConfigMaps of the user templates. They stay.
- The pods of the user templates have no policy. The reaper stops them with the reason `no_policy`. Warren keeps their volumes. The log record about volumes with no policy counts them.
- A delete that was in progress does not continue. It continues when the function is on again.
- When the function is on again, the templates, their sandboxes, and their volumes are there again.

To remove the user templates and their files, do this cleanup. The label `source` keeps the volumes of a file policy that had the same ID (section 8.5):

```bash
kubectl -n <sandbox namespace> get configmap -l warren.coderpunch.io/kind=template
kubectl -n <sandbox namespace> delete pvc -l 'warren.coderpunch.io/template=<template id>,warren.coderpunch.io/source=template'
kubectl -n <sandbox namespace> delete configmap warren-template-<template id>
```

### 8.2 Repair a held template

The error record "warren cannot read a user template" has the ID and the cause.

1. Read the ConfigMap:

   ```bash
   kubectl -n <sandbox namespace> get configmap warren-template-<template id> -o yaml
   ```

2. If the ConfigMap came from a different version of warren (a `version` that is not 1), use that version of warren, or delete the template.
3. To correct it, write a valid JSON object `{"version": 1, "data": {...}}` with the eight fields of section 4 to the key `template.json`:

   ```bash
   kubectl -n <sandbox namespace> edit configmap warren-template-<template id>
   ```

4. To delete it with its sandboxes and volumes, write the annotation of a delete. The reaper then stops the pods, deletes the volumes, and deletes the ConfigMap, as for a delete call (section 9.1):

   ```bash
   kubectl -n <sandbox namespace> annotate configmap warren-template-<template id> \
     warren.coderpunch.io/deleting="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
   ```

Open WebUI cannot delete a held template (section 7). A client that is not Open WebUI can send the delete call for a held template.

### 8.3 Old objects with the ID of a new template

A make call gets the status 409 with the text "Sandboxes or volumes of a previous terminal with this ID exist. Tell an administrator." when a pod or a volume has the label `warren.coderpunch.io/template` with that ID.
Such objects can exist after a person removed a ConfigMap with `kubectl`, or after an administrator removed a file policy with that ID. Warren refuses the call for the objects of a user template and for the objects of a file policy. The users of the new template would get the files of an old user template. They could not start a sandbox that has a volume of a file policy (section 8.5).

1. Find the objects. The column `SOURCE` shows `template` for an object of a user template. Each other value, and no value, is an object of a file policy:

   ```bash
   kubectl -n <sandbox namespace> get pods,pvc -L warren.coderpunch.io/source -l warren.coderpunch.io/template=<template id>
   ```

2. Keep the data that you need. A volume of a file policy has the files that its users get again if you put the policy back. Then delete the objects:

   ```bash
   kubectl -n <sandbox namespace> delete pods,pvc -l warren.coderpunch.io/template=<template id>
   ```

3. Send the make call again, or let Open WebUI send a new ID.

The delete of a user template deletes only the objects of the user template. If other objects have the ID, warren writes a warning after the record `template deleted`: "sandboxes or volumes with the ID of a deleted user template stay". The fields `pods` and `volumes` have their numbers. Steps 1 and 2 apply.

### 8.4 A file policy and a ConfigMap with the same ID

Warren uses the file policy. The ConfigMap has no effect, but it counts for `maxTemplates`. Warren writes this error when the cache of the templates is complete and after each read of a changed policy file: "a file policy and the ConfigMap of a user template have the same ID. Warren uses the file policy. If the user template is necessary, change the ID of the policy, and keep the ConfigMap. If it is not necessary, delete the ConfigMap. With a new ID of the policy, its sandboxes start with new, empty volumes (docs/templates.md, section 8.4)."

While the file policy has the ID:

- Warren stops the pods of the user template with the reason `no_policy`. Files in a home directory with no volume go away with the pod.
- The volumes of the user template are volumes of the file policy. When a user of the file policy starts a sandbox that has such a volume, warren changes the label `warren.coderpunch.io/source` of the volume to `file`. The volume then stays when a person deletes the user template. That user gets the files of the volume. A volume that no such user starts keeps the value `template`.
- The reaper does not continue a delete of the user template. It deletes nothing, and writes one error record.

Warren refuses a make call with the ID of a file policy. Thus the user template is usually older than the ID of the policy: an administrator added a policy, or changed its ID, and persons already used the template.

**The user template is necessary.** Change the ID of the policy to a text that is not a UUID, and keep the ConfigMap:

- The user template is in use again, with the volumes that have the source `template`. If the template is in deletion, its delete continues, and deletes these volumes.
- The sandboxes of the policy start with new, empty volumes. The volumes that the policy used keep the old ID and the source `file`. The user template cannot use them. Section 8.5 applies to them.

Do not delete the ConfigMap in this case. A template that a person makes again in Open WebUI gets a new ID, and its users do not find their volumes.

**The user template is not necessary.** Do these steps in this sequence:

1. Save the ConfigMap, then delete it. The image, the variables, and the setup script of the template are only in the ConfigMap:

   ```bash
   kubectl -n <sandbox namespace> get configmap warren-template-<template id> -o yaml > warren-template-<template id>.yaml
   kubectl -n <sandbox namespace> delete configmap warren-template-<template id>
   ```

2. Find the volumes that only the user template used. If they are not necessary, delete them with `delete` in place of `get`:

   ```bash
   kubectl -n <sandbox namespace> get pvc -l 'warren.coderpunch.io/template=<template id>,warren.coderpunch.io/source=template'
   ```

3. If it is necessary, change the ID of the policy to a text that is not a UUID. The sandboxes of the policy then start with new, empty volumes. The old volumes keep the old ID ([policies.md](policies.md), section 11.1).

### 8.5 A user template with the ID of a previous file policy

Each pod and each volume has the label `warren.coderpunch.io/source`. The value is `file` for an object of a file policy, and `template` for an object of a user template. Warren reads an object with no such label, or with a different value, as an object of a file policy.

When the file policy goes away, or gets a new ID, a user template with the same ID never gets the objects of that policy:

- Warren stops the pods of the file policy with the reason `no_policy`. It keeps the volumes with no time limit, as for each removed policy ([policies.md](policies.md), section 11.1).
- The delete, the retention time, and the reset schedule of the user template do not apply to these volumes.
- A user whose sandbox has such a volume cannot start the sandbox of the user template. The request gets the status 502 with the text `The terminal cannot start. Tell an administrator.` The reset and delete operations of the management API get the status 502. The stop operation gets it only while the pod of the file policy exists. With no pod, the stop operation is successful. These operations change nothing.
- Warren writes this warning, one time in 10 minutes for each sandbox: "a user template has the ID of a previous file policy, and a sandbox of that policy has this name. Warren refuses the request, and changes no object." The field `sandbox` has the name of the volume, and the field `template` has the ID.

Do one of these procedures:

- Put the policy back into the file with its ID. Its users then find their files. Then do the procedure of section 8.4 for a user template that is not necessary.
- Make a new template in Open WebUI. It gets a new ID. Then delete the old template. The volumes of the file policy stay.
- If the files are not necessary, delete the volume: `kubectl -n <sandbox namespace> delete pvc <sandbox>`. The next request makes a new, empty volume.
- If the files are files of the user template, give the volume back to it: `kubectl -n <sandbox namespace> label --overwrite pvc <sandbox> warren.coderpunch.io/source=template`. An example is a file policy that had the ID for a short time and whose pod did not start (section 8.4). Do this only if you are sure that no user of the file policy wrote a file: the users of the template get the files, and the delete of the template deletes them.

**Volumes with no label.** A development version of warren made volumes with no label `source`. Such a volume of a user template is a volume of a file policy for this version. The user template cannot start its sandbox, and the delete of the template does not delete the volume. An administrator can add the label. Do this only if no file policy had this ID at any time: with the label, the users of the template get the files, and the delete of the template deletes them.

```bash
kubectl -n <sandbox namespace> get pods,pvc -l 'warren.coderpunch.io/template=<template id>,!warren.coderpunch.io/source'
kubectl -n <sandbox namespace> label pvc -l 'warren.coderpunch.io/template=<template id>,!warren.coderpunch.io/source' warren.coderpunch.io/source=template
```

Warren stops the pods with no label one time after the upgrade, with the reason `no_policy`. To prevent that, add the label to the pods with the previous version, before the upgrade: use `pods,pvc` in place of `pvc` in the second command.

## 9. Storage in Kubernetes

### 9.1 The ConfigMap

| Property | Value |
|---|---|
| Name | `warren-template-<id>` |
| Namespace | The sandbox namespace |
| Labels | `app.kubernetes.io/managed-by=warren`, `warren.coderpunch.io/kind=template` |
| Data key `template.json` | `{"version": 1, "data": {...}}` with the eight fields of section 4 |
| Annotation `warren.coderpunch.io/deleting` | Only on a template in deletion. The value is the time of the delete call, in the form of RFC 3339. |

- The ID of a template is the part of the name after `warren-template-`. The store ignores a ConfigMap with the label whose name gives no ID in the form of a UUID, and writes one warning for it.
- A template is in deletion when the annotation is present, with each value.
- A ConfigMap is not a place for secrets (section 1.2).
- `helm uninstall` does not delete these ConfigMaps ([install.md](install.md), section 8).

### 9.2 The permission

With the function on, the service account of warren needs this permission in the sandbox namespace:

| Resource | Verbs |
|---|---|
| `configmaps` | `get`, `list`, `watch`, `create`, `update`, `delete` |

Warren examines the permission only at its start. If an administrator removes the permission while warren operates, the cache of the templates keeps its last content, and a write call gets the status 502.

### 9.3 The delete

1. Warren writes the annotation `warren.coderpunch.io/deleting` to the ConfigMap.
2. Warren stops each pod and deletes each volume that has the label `warren.coderpunch.io/template` with the ID and the label `warren.coderpunch.io/source=template`, in each scope. An object of a file policy with the ID stays (section 8.5). The reason is `template_deleted`. An open terminal gets the close code 1012 with the text "The terminal stops: a person deleted it". The delete delay of the volumes (`--volume-delete-delay`) does not apply.
3. The reaper deletes the ConfigMap when no pod, no volume, and no start of the template is left, for 2 minutes, and after a list from the API server finds no object of the template.

- The delete call waits a maximum of 60 seconds for step 2. The reaper continues step 2 at each run. Thus a stop of warren in the middle loses no step.
- A pod with a volume on a node that does not answer can hold the delete ([policies.md](policies.md), section 7.5). After 10 minutes, warren writes a warning with the ID and the number of pods and volumes.

## 10. Start of warren and readiness

- Warren is not ready until it read the ConfigMaps of the user templates. The body of `/readyz` is then "the cache of the user templates is not ready".
- In that time, warren stops no pod and deletes no volume. The reaper does its first run after the read.
- In that time, the template list, the read of an ID that is not a file policy, each write call, and each instance call get the status 503 with `Retry-After: 5`. The read of a file policy answers.
- Open WebUI 0.13.4 does not show that error for the template list. It writes a warning and leaves out all templates of the connection, also the file policies. The terminal list of Open WebUI then has the status 200 ([protocol.md](protocol.md), section 4.6).
- A new start of warren, and a rollout of the chart, stop no sandbox of a user template. The exception is a pod of a development version with no label `source` (section 8.5).
- In a rollout with two warren processes, a read can go to the process that did not get the event of a write yet. A read of a new template can then get the status 404 one time.
