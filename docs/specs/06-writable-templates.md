# Specification 06: templates that a user makes in Open WebUI

Status: approved. The owner decided on 2026-11-28 that warren gets this function. Open items O1, O4, O5, and O6 of section 13 record the decisions of that date. The owner approved the design on 2026-12-04, with the recommended option of each open item of section 13 of that date (O7 to O24). Open items O25 to O28 were found later. The owner decided them on 2026-12-08, with option (a) of each item. Open item O29 was found after that. The owner decided it on 2026-12-25.
Phases 1 to 3 of section 11 are implemented. Phase 4 is implemented in part: the cluster check `templates` (section 10.1), cases E80 to E86 (section 10.2), the facts of open item O3, and the documents of section 12, with `docs/templates.md`. The cluster check `templates` and cases E80 to E86 passed in run 51797728508 of `e2e.yml` on 2026-12-25.
The answers to questions Q1 and Q2 of specification 01 were source predictions at the time of the work (`protocol.md`, sections 3.3 and 9.5). The work used them, because open item O3 says that they do not change the design. Cases E3, E4, and E8 confirmed them on 2026-12-25.
Specification 07 came after this work. Its code completes two parts of this document for the user templates (`docs/specs/README.md`, section 1): the readiness with more than one runtime class (07, section 5.2.6), and the count of start failures (07, section 5.3).

This work changes decision 6 of `protocol.md`, section 9.5: "Templates are read-only."
It also moves a trust boundary. Refer to section 9.

This work comes after specifications 01 to 05 in the sequence of work (`docs/specs/README.md`, section 1).
It uses the answers of specification 01 (open items O2 and O3 of section 13).
It uses the chart design of specification 02, section 4.9, and the notice of specification 04, section 3.7.

## 1. Purpose

In the enterprise orchestrator, a user makes and changes a terminal in the Open WebUI user interface (`feature-parity.md`, section 9).
Before this work, only an administrator defined policies, in a file. The make call of Open WebUI got the status 403. A change call or a delete call got the status 403 for the ID of a policy, and the status 404 for each other ID. With the function off, these replies stay (R1). The functions are `createTemplate`, `changeTemplate`, and `deleteTemplate` in `internal/api/api.go`, with the text `textReadOnly`.

The public documentation gives these facts (`docs.openwebui.com/features/open-terminal/terminals/orchestration/` and its page `creating-terminals`, read on 2026-11-28). The current documentation uses the word "machine" for a terminal.

- The connection has two permissions. Read lets a user see and use the terminals that a person shared with that user. Write lets a user make and manage terminals on the server, and see each terminal on it.
- A person with the Write permission can also open the files and the system data of each instance on the connection (`feature-parity.md`, section 12). Warren gets only the ID of the instance owner for such a request (`protocol.md`, section 6.1).
- A new terminal is private. The person who made it shares it with users and groups. An administrator can make it public.
- The dialog has these fields: name, scope, start directory, setup script, image, CPU, memory, storage, network, and environment variables. An empty field uses the default of the server. The orchestrator examines the values against the maximums of the server.
- The orchestrator does not let the scope change while instances exist.
- The delete of a terminal removes the terminal, its instances, and its files.
- The server settings are the maximum CPU, memory, and storage, a list of image patterns, and named network profiles. An empty image list permits each image.
- A terminal can have its own idle time, maximum lifetime, and reset schedule. An administrator sets them in the interface of the orchestrator, not in the dialog of Open WebUI.

The public documentation does not describe Open WebUI 0.13.4 in each point. Open WebUI 0.13.4 refuses a share for all users (`principal_id` `*`) with the status 400 and the text "Public terminal sharing is not allowed" (`routers/templates.py:132-138`, `protocol.md`, sections 9.5 and 10.4). Thus in that version a terminal cannot be public.

This work adds templates that Open WebUI makes with the management API. An administrator sets the limits for them in the policy file.
The file policies stay. They stay read-only.

## 2. Words

| Word | Meaning |
|---|---|
| Terminal | The word of Open WebUI for a template. This document uses it only for a fact about Open WebUI, and in a text that a person reads in Open WebUI. |
| File policy | A policy of the policy file. Before this work, it was the only type. |
| User template | A template that Open WebUI made with the management API. Warren keeps it in a ConfigMap. |
| Template rules | The key `templates` of the policy file. It says what a user template can have. |
| Template cache | The copy of the ConfigMaps of the user templates that warren has in memory (section 7.2). |
| Usable template | A user template whose stored data agrees with the template rules of this time. |
| Blocked template | A user template whose stored data violates the template rules of this time. It cannot start a sandbox. Its pods continue. |
| Held template | A user template whose ConfigMap warren cannot read. No person can use it until the ConfigMap is correct. |
| Template in deletion | A user template for which a delete call came, until its ConfigMap is gone (section 5.4). |

For the proxy and the backend, a usable template is a policy. Only its source is different.
Section 7.3 gives the behaviour for the other states.

## 3. Requirements

| No. | Requirement |
|---|---|
| R1 | The function is off unless the policy file has the key `templates` with `enabled: true` at the start of warren (section 4.1). With the function off, the behaviour is the behaviour of this time. |
| R2 | Warren implements `POST`, `PATCH`, and `DELETE` for templates, with the request data and the response rules of `protocol.md`, section 4.6. |
| R3 | The status call gives the limits of the template rules in the forms that the Open WebUI user interface reads. |
| R4 | A user template can set only the eight fields of section 6. They are the name, the scope, the image, the two limits, the storage size, the network profile, and the variables. |
| R5 | Warren examines each value against the template rules when Open WebUI writes the template, and again at each start of a sandbox. |
| R6 | A user template cannot make the security settings of a pod weaker. The settings of `isolation.md`, section 2, are fixed. |
| R7 | User templates are in Kubernetes objects. Warren has no database. |
| R8 | The template read calls answer from memory (`protocol.md`, section 9.4, item 1). |
| R9 | A file policy cannot change through the management API. |
| R10 | The delete of a user template stops its sandboxes and deletes their volumes. |
| R11 | Before the template cache is complete, warren is not ready. In that time it stops no pod and deletes no volume because it finds no policy. |
| R12 | Warren does not stop the pods and does not delete the volumes of a blocked template or of a held template because of that state. Section 7.3 has one exception for a network profile (open item O7). |
| R13 | A read call for a user template returns the data that the user set. It returns no variable and no limit of `defaults` or of `base`. |
| R14 | Each error text for a client is a fixed text. It has no value of the request and no text of Kubernetes (section 5.6). |
| R15 | Warren writes one audit record for each write call that changes a template. The record has no value of a variable (section 5.7). |
| R16 | A new user template gets no pod and no volume that exists from before with its ID (section 5.2). |

## 4. Template rules in the policy file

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
| `enabled` | `false` | Turns the function on. Warren reads this key only at its start (section 4.1). |
| `maxTemplates` | `100` | The maximum number of user templates. A whole number from 1 to 2147483647. |
| `scopes` | `[user, chat, shared]` | The scopes that a user template can have. `model` is possible, and it is not in the default: Open WebUI does not examine each model ID (`protocol.md`, section 6.1). |
| `limits.cpu`, `limits.memory`, `limits.storage` | The default limits of a policy (`policies.md`, section 6), and `1Gi` for storage | The maximum of the CPU limit, the memory limit, and the storage size of a user template. The maximum applies also to a field that the user does not set (section 6). The parser examines `limits.cpu` as it examines a CPU value of a policy. Thus the maximum of specification 03, section 3.1, applies to it: `1000000`. The parser examines `limits.memory` as a memory limit of a policy, and `limits.storage` as a storage size of a policy. Thus the minimums of section 6 apply also to `limits`: `1m` (0.001) for CPU, `16Mi` for memory, and `1Mi` for storage. A size is a whole number of bytes, with a maximum of `1Ei`. Each maximum then permits a minimum value of section 6. |
| `allowedImages` | Empty | Patterns for the images that a user template can set. Empty means that a user template cannot set an image. This is different from the orchestrator, where an empty list permits each image. |
| `networkProfiles` | `internet` and `none` | Names with network settings. A value has the keys of `network` (`policies.md`, section 14). A file that sets this key gives all names: the two default names are then not there unless the file has them. A maximum of 32 names. |
| `defaultNetworkProfile` | `internet` | The profile of a user template that sets none. It must be a name of `networkProfiles`. The key is necessary when `defaults.network` has `egress: none` (open item O18). |
| `base` | Empty | Settings that each user template gets. A user template can replace only the storage size (open item O20). |
| `base.lockedEnv` | Empty | More names of variables that a user template cannot set. Each name of `base.env` is locked with no entry in this list. A maximum of 64 names. |

Rules for `base`:

- `base` can have each key of `defaults` (`policies.md`, section 4.1) and the key `lockedEnv`.
- These keys are not permitted in `base`: `image`, `network`, and `resources.limits`. The key `storage.type` is also not permitted, as in `defaults`. Open item O10 applies.
- The keys that specifications 04 and 05 add to `defaults` are also keys of `base`: `maxLifetime` and `reset`. They apply to each user template.
- The values of `defaults` apply first, then the values of `base`, then the fields of the user template (section 6).
- The storage type of a user template is the default of its scope (`policies.md`, section 5). That is persistent for `user` and shared, and ephemeral for `chat` and `model`.
- Thus a user template of the scope `chat` or `model` makes no volume. The retention rule of `policies.md`, section 7.1, has no effect on `base`.
- The limit for `ephemeral-storage` comes from `defaults.resources.limits`, or it is the default of a policy. `limits` has no value for it.
- The parser examines `base` as it examines `defaults` (`Spec.validate`). Then it examines the merge of `defaults` and `base` in the same way.
- Thus a reserved name in `base.env` is an error of the file. `defaults.env` and `base.env` together have a maximum of 64 names.
- An error of one key in `base` has the line of that key, as in `defaults`. The errors for `resources.limits` and `storage.type`, an error of `Spec.validate` for `base`, and an error of the merge have the line of the key `base`.

Rules for the variables of `defaults` and `base`:

- A user template cannot set a variable whose name is in `base.env` or in `base.lockedEnv`. Open item O20 applies.
- A name of `lockedEnv` has the form of a variable name (section 6). A name of `lockedEnv` that `base.env` does not have is permitted: no sandbox gets a value from the file, and a user template cannot set that name.
- Example: `lockedEnv: [OPEN_TERMINAL_SETUP_SCRIPT]` refuses the setup script for each user template.
- A user template can replace a variable of `defaults.env` whose name is not in `base.env` and not in `lockedEnv`.
- The variables of `defaults.env` and of `base.env` are in each sandbox of each user template. Open item O19 applies.
- A locked variable is not a hidden variable. Each process of the sandbox can read each variable of the pod (`policies.md`, section 1).

Rules for the times and the schedule of `base`:

- A user cannot set the idle time, the maximum lifetime, and the reset schedule. They come from `defaults`, then from `base`, then from the flags.
- The template data shows the two times (section 5.5). It has no field for the schedule (specification 05, section 4.6).
- Thus a schedule of `defaults` or of `base` deletes the files of each user template, and the template data does not show it.
- `docs/templates.md` tells the administrator to give the schedule to the users. Open item O15 applies.
- Warren writes the warning of specification 04, section 3.1, also for `base`.
- The place is `cmd/warren/main.go`, at the start and after each change of the file that warren accepts. It gives the policy of `Rules.Base` to `warnShortLifetime`.
- The call is `Rules.Base("templates.base")`. Thus the field `policy` of the record of specification 04 has the value `templates.base`.
- Warren also writes the warning of specification 07, section 5.4, for `base`, in the same place. That record has the value `templates.base` in its field `template`.
- `Rules.Policy` and the store write no such warning. They operate for each template at each change.

Rules for `networkProfiles`:

- A profile name has 1 to 63 characters: lower-case letters, digits, and `-`.
- The name `custom` is not permitted. A file policy that has destinations shows that word (`Network.Profile` in `internal/policy/policy.go`).
- A profile with the name `internet` must give `internet` from `Network.Profile`. A profile with the name `none` must give `none`.
- Thus one word has one meaning in the template list, for a file policy and for a user template.
- A profile is the complete network setting of a user template. It replaces the `network` value of `defaults`.
- Thus a user template gets no `dns` value and no `allow` list from `defaults`. The merge rule of `policies.md`, section 14.3, does not apply to a profile.
- A profile with no `egress` key has `egress: internet`, as a policy has.
- The parser examines each profile with the rules of the key `network` of a policy.

Other rules:

- A pattern of `allowedImages` is the complete image reference. The character `*` agrees with each sequence of characters, also `/` and `:`. No other character is special.
- A pattern has a maximum of 512 bytes. It has only the characters of an image reference (`imagePattern` in `internal/policy/policy.go`) and `*`.
- A pattern must have a `/`, and the part before the first `/` must have no `*`. Thus the first part of each permitted image is exact. Open item O22 applies.
- The first part of a pattern must be a registry host: a name with a `.` or a `:`, or the name `localhost`. If not, the file is not valid. Open item O26 applies.
- The cause: the container runtime reads a first part with no `.`, no `:`, and not `localhost` as a namespace on Docker Hub. Example: the image `registry/terminals/app:1` is the image `docker.io/registry/terminals/app:1`. The owner of the namespace `registry` on Docker Hub can publish such an image. Thus the parser refuses the patterns `registry/terminals/*` and `myorg/app:*`.
- Thus the registry host of each permitted image is exact: it is the text that the administrator wrote.
- An image of Docker Hub needs the full form `docker.io/<namespace>/<name>`, in the pattern and in the field `image` of the template. For a registry whose name has no `.`, the administrator writes the name with its port, for example `registry:5000/terminals/*`.
- The error text names the first part and the form `docker.io/<namespace>/<name>` (`validImagePattern` in `internal/policy/decode.go`).
- A file of a previous version with a pattern such as `myorg/app:*` is not valid after the upgrade. `docs/templates.md`, section 3.5, tells the administrator to change such patterns, and the field `image` of such user templates, before the upgrade.
- Warren compares the pattern and the image as texts. It adds no default registry and no default tag.
- A `*` after the tag also agrees with `@sha256:` and a digest. Kubernetes then pulls the image of the digest, and ignores the tag. Thus a pattern with `*` after the repository name permits each image of the repository. To permit one image, the administrator writes the pattern with no `*`, or with its digest. Open item O27 applies.
- The parser applies the strict rules of `policies.md`, section 3, to the new key.
- An empty list for `scopes`, `allowedImages`, or `base.lockedEnv`, and an empty mapping for `networkProfiles`, are errors of the file. Remove the key to use the default. Thus a file cannot write the default of `allowedImages` as `[]`.
- A scope that occurs two times in `scopes`, and a name that occurs two times in `lockedEnv`, are errors of the file. A pattern that occurs two times in `allowedImages` is permitted.
- The parser examines `templates` also when `enabled` is `false`. A file with an error in this key is not valid.
- The key `policies` stays necessary, with a minimum of one policy, also with `enabled: true`. This is the rule of this time (`newSet`). Open item O17 applies.
- A file that has the key `templates` and `egress: none` in `defaults.network` must set `defaultNetworkProfile`. If not, the file is not valid.
- Thus an administrator with strict defaults selects the network of the user templates explicitly. Open item O18 applies.

An image is trusted software (`threat-model.md`, section 4.2). A pattern must permit only images that the administrator trusts.
The start command comes from `base.command`, then from `defaults.command`, or it is the default command of warren.
It must be correct for each image that the patterns permit (`isolation.md`, section 2.1).

### 4.1 The switch `enabled` and changes of the file

Warren reads `templates.enabled` one time, at its start. Open item O8 applies.

- With the value `true` at the start, warren examines the permission of section 7.1. Then it makes the store and the source (sections 7.2 and 7.3).
- With the value `false` at the start, warren makes no store. The function is off until the next start.
- Warren reads the policy file again each 30 seconds (`policies.md`, section 11). The other keys of `templates` apply at that read, as a change of a policy does.
- Section 7.2 gives the result for a template that violates the new rules.

A file that warren reads again can have a different value of `enabled`:

- The function does not change. Warren keeps all template rules that it had before that read. These rules include the `defaults` of the file of that time (`policy.TemplateRules`, section 7.2).
- Thus the policies of the user templates do not change at that read.
- The file policies of the new file apply, with the `defaults` of the new file.
- Warren writes one log record with the level error for each read of a changed file with a different value. A read of a file with no change writes no record. The text is: "templates.enabled changed in the policy file. Start warren again to apply the change."
- The chart starts warren again when the switch changes in its values (specification 02, section 4.9).

A start with the function off, when user templates exist from before:

- Warren does not read the ConfigMaps of the templates. They stay.
- The pods of these templates have no policy. The reaper stops them with the reason `no_policy`, as for a removed policy (`policies.md`, section 11).
- Warren keeps their volumes, as it keeps the volumes of a removed policy (`policies.md`, section 11.1). The log record about volumes with no policy counts them.
- A delete of section 5.4 that was in progress does not continue. It continues when the function is on again.
- The make call gets the status 403. A change call and a delete call for the ID of a user template get the status 404 (sections 5.3 and 5.4). The read calls show only the file policies.
- When the function is on again, the templates, their sandboxes, and their volumes are there again. A sandbox name comes from the template ID and the scope key.

The cleanup procedure is a task of the administrator. `docs/templates.md` gives it:

```bash
kubectl -n <sandbox namespace> get configmap -l warren.coderpunch.io/kind=template
kubectl -n <sandbox namespace> delete pvc -l 'warren.coderpunch.io/template=<template id>,warren.coderpunch.io/source=template'
kubectl -n <sandbox namespace> delete configmap warren-template-<template id>
```

Development mode (`--dev-upstream-url`): warren has no Kubernetes client, and the function is always off.
If the file has `enabled: true` in that mode, warren writes one warning at its start. The make call gets the status 403. A change call and a delete call for an ID that is not a file policy get the status 404.

## 5. Management API

All calls keep the rules of this time. The connection key is necessary: a request with no key or with a wrong key gets the status 401.
A request with an identity header gets the status 403. A path with an encoded character (`%`) gets the status 404. Each reply has a JSON body.
These checks come before each condition of the tables below, and such a request writes nothing.
An error reply has the field `detail`. Open WebUI reads it (`protocol.md`, section 4.6). Section 5.6 has the rules for its text.
The user interface of Open WebUI 0.13.4 shows that text for each status that is not from 200 to 299, when `detail` is a JSON string (open item O2, fact (c)). Each `detail` of warren is a JSON string.
The body of a make call and of a change call has a maximum of 256 KiB (the new constant `maxTemplateBody` in `internal/api/api.go`).
The limit of 64 KiB of the instance operations is too small: a JSON escape can make a variable of 32 KiB longer than 64 KiB.
The words "the template cache is not complete" refer to the condition of section 7.6.

With the function on, a method that a template path does not have gets the status 405 with the text "Method not allowed". The header `Allow` is `GET, POST` for `/api/v1/terminals/templates`. It is `GET, PATCH, DELETE` for `/api/v1/terminals/templates/{id}`, for each ID. With the function off, these replies are the replies of warren before this work (R1).

### 5.1 Status call

`GET /api/v1/terminals/status`, with the function on. The handler reads the template rules through `Templates.Rules()` (section 7.3).

| Field | Value | Form |
|---|---|---|
| `allowed_images` | The patterns of `allowedImages`, with commas | String. The Open WebUI user interface ignores an item that contains `*`. |
| `max_cpu` | `limits.cpu` | JSON number. Before this work, the field had the Go type `*string`. Now it has the type `*json.Number`. The dialog of Open WebUI 0.13.4 accepts a number or a string (`Number(max)`, `protocol.md`, section 4.6). |
| `max_memory`, `max_storage` | `limits.memory`, `limits.storage` | String, for example `4Gi` |
| `network_profiles` | The names of `networkProfiles`, in the order of the names | List of strings |

- With an empty list of `allowedImages`, `allowed_images` is the empty string.
- The field cannot say that the server permits no image. The orchestrator uses the empty value for "each image" (`feature-parity.md`, section 10).
- No recorded fact says what the dialog does with the list. Thus the dialog can accept an image that warren refuses. The make call then gets the status 422 with the text of section 5.6.
- The same applies to a list that has only patterns with `*`.
- `network_profiles` has only the names that a user template can select. It does not have the word `custom`.
- A file policy shows `internet`, `none`, or `custom` in its field `network_profile`, as at this time. The name rules of section 4 keep the three words exact.

With the function off, the reply is the reply of this time.

### 5.2 Make a template

`POST /api/v1/terminals/templates` with the body `{"id": "<UUID>", "data": {...}}`.

Warren examines the conditions in the sequence of the table. The first condition that is true gives the reply.

| Condition | Status |
|---|---|
| The function is off | 403, with the text of this time |
| The template cache, the pod cache, or the volume cache is not complete | 503 with `Retry-After: 5` |
| The body is not a JSON object, `data` is absent or is not a JSON object, or the body has more than 256 KiB | 400 |
| The ID does not have the text form of a UUID: 36 characters, with lower-case hexadecimal digits and hyphens in groups of 8, 4, 4, 4, and 12 | 422. Open WebUI 0.13.4 always sends this form (open item O2, fact (d), `protocol.md`, section 4.6.1). Thus only a client that is not Open WebUI can get this reply. |
| A file policy has the ID, or the template cache has a ConfigMap for the ID. A template in deletion and a held template have a ConfigMap. | 409 |
| A pod or a volume has the label `warren.coderpunch.io/template` with the ID, or a start for the ID is in progress. The source of the object has no effect (`Manager.ObjectsWithID`, section 7.7). | 409, with its own text (section 5.6) |
| The number of ConfigMaps in the template cache is `maxTemplates` or more. A template in deletion and a held template count. | 429 |
| A value of `data` is not valid (section 6) | 422. The `detail` names the field and the limit (section 5.6). |
| Kubernetes reports that a ConfigMap with the name exists | 409 |
| Kubernetes refuses the write for a different cause | 502, with a fixed text |
| Success | 200 with `{"id": ..., "data": {...}}`. `data` is the stored data (section 5.5). The `id` is the `id` of the request: Open WebUI makes the selector from the `id` of the reply (`protocol.md`, section 4.6.1). |

- The count for `maxTemplates` reads the cache. Calls that come at the same time can make more templates than the maximum, by the number of these calls. The limit prevents growth with no end. It is not an exact count.
- The ID becomes a part of the name of a ConfigMap, and it is the value of the label `warren.coderpunch.io/template` of each pod and volume. The form of a UUID is a correct value for the two.
- The handler never makes the name of an object from an ID that fails the form check.

Objects that exist with the ID (R16):

- The name of a sandbox and of its volume comes from the template ID and the context (`internal/scope`). A new template with an old ID finds the old volumes.
- Such volumes can exist after a person removed a ConfigMap with `kubectl`, or after an administrator removed a file policy with that ID (`policies.md`, section 11.1).
- Without the check, the users of the new template get the files of a previous user template, and the delete of the new template deletes them. For the volumes of a file policy, the source label prevents that (section 7.3.1), but the sandboxes with such a volume cannot start.
- Thus warren refuses the make call. An administrator does the procedure of `docs/templates.md`, section 8.3, first, or Open WebUI sends a new ID. That procedure deletes the objects of the two sources. The cleanup of section 4.1 deletes only the volumes of the user template.
- The check reads the caches of this process. A different warren process can make an object in the same moment. The check is a protection against an old ID, and not against that sequence.

### 5.3 Change a template

`PATCH /api/v1/terminals/templates/{id}` with the data fields as the body.

- A field that is in the body replaces the value of the template. A field that is not in the body keeps its value. The value `null` means "the default of the server".
- Thus the result is correct for a body with all fields and for a body with only the changed fields (open item O2, fact (b)).
- Open WebUI 0.13.4 sends all eight fields, with `null` for each field that is empty in the dialog. It sends no `id` and no `data` wrapper (`protocol.md`, section 4.6.1). Thus with Open WebUI, each empty field gets the default of the server.
- Warren examines the complete result, as for a new template.
- A person can change a blocked template. This is the method to correct it.

Warren examines the conditions in the sequence of the table.

| Condition | Status |
|---|---|
| A file policy has the ID | 403, with the text of this time |
| The function is off, and no file policy has the ID | 404 |
| The template cache, the pod cache, or the volume cache is not complete | 503 with `Retry-After: 5` |
| No template has the ID, or the template is in deletion | 404 |
| The template is a held template | 503 with `Retry-After: 30` |
| The body is not a JSON object, or it has more than 256 KiB | 400 |
| A value of the result is not valid (section 6) | 422 |
| The scope of the result is different, and the template has an object | 409 |
| The ConfigMap changed after warren read it (a conflict of the resource version) | 409. The person sends the change again. |
| Kubernetes reports that the ConfigMap does not exist. It went away after warren read the cache. | 404, with the text "Template not found" |
| Kubernetes refuses the write for a different cause | 502, with a fixed text |
| Success | 200 with the complete template: `{"id": ..., "data": {...}}` with the stored data |

The scope rule:

- An object of a template is a pod or a volume that has the label `warren.coderpunch.io/template` with the ID and the label `warren.coderpunch.io/source=template`. The scope label has no effect. An object in deletion counts. An object of a file policy with the ID does not count: a person cannot remove it with the template (section 7.3.1).
- A start request in progress for a sandbox of the template is also an object.
- The new function `Manager.TemplateObjects(id)` gives three numbers: the pods, the volumes, and the starts in progress (section 7.7). The number of objects is their sum.
- The function reads the caches of this process, and it needs complete caches. The table has the status 503 for caches that are not complete.
- A start in a different warren process is not visible to this check. The second read of section 7.5 removes what such a start makes.
- The documentation of the orchestrator has the same rule for the scope (`feature-parity.md`, section 6).

A change applies as a change of the policy file does (`policies.md`, section 11).
The image, the limits, the storage, and the variables apply to pods that start after the change.
The rules for a network change apply to the network profile. A different profile, or a changed profile in the file, can remove a permission. Warren then stops the sandboxes of the template with the reason `network_changed`.

### 5.4 Delete a template

`DELETE /api/v1/terminals/templates/{id}`.

The delete has three steps. Section 7.7 gives the functions.

1. Warren writes the annotation `warren.coderpunch.io/deleting` to the ConfigMap of the template. The value is the time of the call. From this point the template is in deletion.
2. Warren stops each pod and deletes each volume that has the label `warren.coderpunch.io/template` with the ID and the label `warren.coderpunch.io/source=template`. The scope label has no effect. The reason of each stop and of each volume delete is `template_deleted`, in the call and in the reaper.
3. Warren deletes the ConfigMap. Only the reaper does this step, after the hold time of section 7.7.

A template in deletion:

- It is not in the template list. Each call for it gets the status 404, with the exception of the delete call.
- No sandbox of it starts. A request for it through the proxy gets the status 404, or the close code 4004.
- It keeps its ID until step 3. A make call with the same ID gets the status 409. It counts for `maxTemplates`.

Warren examines the conditions in the sequence of the table.

| Condition | Status |
|---|---|
| A file policy has the ID | 403, with the text of this time |
| The function is off, and no file policy has the ID | 404 |
| The template cache, the pod cache, or the volume cache is not complete | 503 with `Retry-After: 5` |
| No template has the ID | 404 |
| Kubernetes reports in step 1 that the ConfigMap does not exist: at the write, or at the second read after a conflict of the resource version. It went away after warren read the cache. | 404, with the text "Template not found" |
| Kubernetes refuses the write of step 1 for a different cause | 502, with a fixed text. For a conflict of the resource version, warren reads the ConfigMap again from the API server, and not from the cache: the cache can have the old version. Then it tries one more time. If that read finds the annotation, warren writes nothing, and the call continues as a second delete call. A second conflict gets the status 502. |
| The write of step 1 gives an error, but Kubernetes stored the annotation, for example after a timeout. Warren reads the ConfigMap again to examine this (`MarkDeleting`, section 7.2). | The call continues with step 2. |
| Step 2 is complete in 60 seconds: no pod and no volume has the label, and no start is in progress | 200 with `{"id": ..., "deleted": true}` |
| Step 2 is not complete after 60 seconds | 200 with `{"id": ..., "deleted": false, "pending": true}` |

- The delete call is possible for a usable template, a blocked template, a held template, and a template in deletion. The delete needs only the ID.
- Open WebUI 0.13.4 reads the template before each change call and each delete call (`protocol.md`, section 4.6). The read of a held template gets the status 503, and the read of a template in deletion gets the status 404 (section 5.5). Thus through Open WebUI a person cannot delete a held template, and cannot send a second delete call for a template in deletion. Only a client that is not Open WebUI, or an administrator with `kubectl`, can delete a held template. The repair procedure of a held template in `docs/templates.md` gives the delete with `kubectl`. Open item O25 applies.
- A second delete call for a template in deletion does step 2 again and gives the reply of the table.
- After step 3, a delete call gets the status 404.
- The call does step 2 again and again for a maximum of 60 seconds. Between two attempts it waits for an event of a pod or a volume, or for 1 second.
- The reaper continues step 2 at each run, and then does step 3. Thus a stop of warren in the middle loses no step.
- The delay of `--volume-delete-delay` does not apply, also when the reaper continues the delete after a start of warren. The delete of a template is an explicit operation of a person, as the delete of an instance.
- An open WebSocket of a sandbox of the template gets the close code 1012 with the text of the reason `template_deleted`. The text is "The terminal stops: a person deleted it" (specification 04, section 3.7.7).
- The normal case of the reaper for a pod with no policy (`no_policy`) does not apply to a template in deletion (section 7.3). Thus one delete gives one reason.

Why the status is 200 when step 2 is not complete:

- Open WebUI reads no field of this reply, and a status of 300 or more is an error for it (`protocol.md`, section 4.6).
- After step 1, the delete always continues. A reply with an error status tells the person that nothing changed, and that is not true.
- The body and the audit record give the true state. Warren also writes a warning with the number of pods and volumes that stay.
- The handler writes that warning. The record has the ID and the first two numbers that `DeleteTemplate` returns (section 7.7).
- A pod with a volume on a node that does not answer can hold the delete with no time limit (`policies.md`, section 7.5). The warning of `forceDelete` names the node.

### 5.5 Read calls

- The template list has the file policies, the usable templates, and the blocked templates, in the order of the IDs.
- A held template and a template in deletion are not in the list.
- For a user template, `data` is the stored data (`Entry.Data`, section 7.2). The reply does not come from the policy.
- Thus a field that the user did not set is `null`, `network_profile` has the name of the profile, and `env` has only the variables of the user. The user interface needs these values to change the template.
- `cpu_limit`, `memory_limit`, and `storage` have the text of the request, with no change. A `null` stays `null`.
- Thus such a text can be different from the text of the limit variables of the pod (specification 03, section 3.1). Example: the template has `0.50`, and the pod has `0.5`.
- The reply has no variable of `defaults.env` or of `base.env`, and no limit of `defaults` (R13). Each person with the Write permission reads the reply.
- Warren adds two output fields to the `data` of each user template: `idle_timeout_minutes` and `max_lifetime_minutes` (specification 04, section 3.6).
- The two fields come from `Entry.Policy` and from the fields `IdleTimeout` and `MaxLifetime` of `api.Handler`, with the rules of that section. They are JSON integers, and they are never `null`.
- The two fields are in the list, in the read of one template, and in the success reply of a make call and of a change call.
- The two fields are not a part of the stored data. A write call ignores them (section 6).
- A file policy does not show `env`, as at this time.
- The limit of 32 KiB for the variables counts the bytes before the JSON encoding (section 6). The JSON encoding of a reply writes each control character except `\b`, `\t`, `\n`, `\f`, and `\r`, and also `<`, `>`, `&`, U+2028, and U+2029, as 6 bytes. Thus the variables of one template can have approximately 192 KiB in a reply.
- The maximum size of the list is approximately `maxTemplates` times 200 KiB. That is approximately 20 MiB with the default of 100 templates. Open items O21 and O28 apply.

The read of one template, `GET /api/v1/terminals/templates/{id}`:

| State of the ID (section 7.3) | Status |
|---|---|
| File policy, usable template, or blocked template | 200 |
| Held template | 503 with `Retry-After: 30` |
| Template in deletion, or no template | 404 |
| Not known: the template cache is not complete, and no file policy has the ID | 503 with `Retry-After: 5` |

Before the template cache is complete:

- The template list gets the status 503 with `Retry-After: 5`. A list with no user templates is wrong in that time.
- Open WebUI 0.13.4 writes a warning for that reply. Its terminal list then has no terminal of the warren connection, also no file policy, and it has the status 200 (`utils/terminals.py:167-171`, `protocol.md`, section 4.6). Thus in that time a user sees no terminal of warren. The status 503 stays correct: a list from warren with no user templates is wrong in that time.
- The read of a file policy answers as at this time. The source looks in the file first.
- Each call for an ID that is not a file policy gets the status 503. Open WebUI reads a template for each user request, and a "not found" reply is wrong in that time.
- Each instance call gets the status 503, also for a file policy. `Manager.Synced` includes the template cache (section 7.6).
- Warren is not ready in that time (section 7.6). Thus in a rollout Kubernetes sends no request to a process in this condition.
- No recorded fact says that Open WebUI sends a call again after the status 503. With one warren pod, a user request can fail in the first seconds after a start.

### 5.6 Error texts

Rules for the `detail` of each reply of sections 5.2 to 5.5, and for each text that a user of a sandbox gets:

- Each text is a constant of warren, or a constant with the values of the list below. A text has a maximum of 256 bytes.
- A text never has a value of the request: no name of a terminal, no image, no value of a variable, and no ID.
- A text never has an error text of Kubernetes. That text goes only to the log, with a maximum of 256 bytes (`maxErrorText`).
- A `detail` for the status 422 of a field has the form `<field>: <text>`. `<field>` is one of the eight field names of section 6. The ID error of the make call has its fixed text with no field name.
- The text can have a value of the template rules: a maximum of `limits`, or the list of `scopes`. The administrator sets these values.
- The text can have the name of one variable. Warren examines the form and the length of the name first (section 6). A name that fails that check is not in the text.
- A name of more than 64 bytes is also not in the text. The words `a variable` then replace the words `the variable` and the name.
- Thus the longest text is the management text of a blocked start with a name of 64 bytes. It has less than 256 bytes.
- `internal/template` makes its own texts. It does not put the error text of a check of `internal/policy` into a reply: those texts repeat the value (`validateEnv`, `Spec.validate`).
- The audit record of a call has the status and the field name. It has no value of a variable (section 5.7).

Fixed texts for the conditions that are not a field error:

| Condition | Text |
|---|---|
| The template cache is not complete | The text of this time: "The server starts. Try again in a short time." |
| The body is not a JSON object, `data` is absent or is not a JSON object, or the body is too large (status 400) | "The body must be a JSON object of a maximum of 256 KiB." |
| The ID does not have the form of section 5.2 (status 422) | "The ID of the terminal must be a UUID in lower-case letters." |
| No template has the ID (status 404) | The text of this time: "Template not found" |
| Held template | "Warren cannot read this terminal. Tell an administrator." |
| The ID exists | "A terminal with this ID exists." |
| Objects exist with the ID (section 5.2) | "Sandboxes or volumes of a previous terminal with this ID exist. Tell an administrator." |
| The maximum number of templates | "The server has the maximum number of terminals. Delete one, or ask an administrator." |
| Scope change with objects | "The scope cannot change while the terminal has instances. Delete the instances first." |
| Conflict of the resource version | "The terminal changed at the same time. Try again." |
| Kubernetes refuses a write | "Warren cannot save the terminal. Try again later." |
| A start of a blocked template, for a user of the sandbox (section 7.5) | "This terminal cannot start. Its settings do not agree with the rules of the server." |
| A start of a blocked template, for a management call (section 7.5) | The text of the row above, then one space, then the field text in the form `<field>: <text>` |

Texts for a field error. Each text comes after `<field>: ` in the `detail` of the status 422, and in `Violation.Text`:

| Field | Condition | Text |
|---|---|---|
| Each field | The value has the wrong JSON type | "the value has the wrong type" |
| `name` | The name violates its rule | "the name must have 1 to 128 bytes, no white space at the start or the end, and no control character" |
| `scope` | The scope is not in `scopes` | "the server permits these scopes: " and the list of `scopes`, with `shared` for the shared scope |
| `image` | `allowedImages` is empty | "the server permits no image for a terminal of a user. Use the default image." |
| `image` | The image agrees with no pattern, or it is not an image reference | "the server does not permit this image" |
| `cpu_limit`, `memory_limit`, `storage` | The text does not have the form of section 6 | "the value is not a number of the correct form" |
| `cpu_limit`, `memory_limit`, `storage` | The value is less than the minimum or more than the maximum | "the value must be from " the minimum " to " the maximum |
| `network_profile` | The name is not in `networkProfiles` | "the server does not have this network profile" |
| `env` | More than 64 variables, or more than 32 KiB | "the maximum is 64 variables and 32 KiB" |
| `env` | A name does not have the form of a variable name | "a variable name is not correct" |
| `env` | A reserved name | "a terminal cannot set the variable " the name ". The server reserves it." |
| `env` | A name of `base.env` or of `lockedEnv` | "a terminal cannot set the variable " the name ". An administrator set it." |
| `env` | A value has more than 16 KiB, or it has a NUL character | "the value of the variable " the name " is not correct. The maximum is 16 KiB." |
| `env` | `OPEN_TERMINAL_EXECUTE_TIMEOUT` is not a number from 1 to 300 | "OPEN_TERMINAL_EXECUTE_TIMEOUT must be a number of seconds from 1 to 300" |

- A person in Open WebUI reads these texts. They do not use the causes of `reservedEnv`: those causes tell an administrator to change the policy or the image.
- The public documentation of the orchestrator names five of the reserved variables for the dialog (section 6). The text for a reserved name tells the person that the server is the cause.

The status 409 has these meanings in the management API. Each one has its own text:

| Call | Meaning |
|---|---|
| Make | The ID exists, or objects exist with the ID. |
| Change | The scope cannot change, or the ConfigMap changed at the same time. |
| Start, restart | The template is blocked (section 7.5). |
| Each instance call | The context of the terminal is not complete. This is the rule of this time (`instanceRef`). |

### 5.7 Audit records

A management call has no user identity (section 7.4). Thus the log of warren is the only record in warren of a write call.
Each record has `"log":"audit"`, as the records of the sandboxes and the volumes have (`policies.md`, section 13).

| Message | When | Fields |
|---|---|---|
| `template created` | A make call is successful. | `template`: the ID. `scope`. `image`: `true` if the template sets an image. `network_profile`: the name, or empty. `variables`: the names of the variables of the template, in the order of the names. |
| `template changed` | A change call is successful. | The fields of `template created`, and `changed`: the names of the fields that have a new value. |
| `template delete started` | A delete call writes the annotation of step 1 (section 5.4). | `template`. `pods` and `volumes`: the first two numbers of `TemplateObjects` (section 7.7). The handler reads them after `MarkDeleting` and before `DeleteTemplate`. |
| `template deleted` | The reaper deletes the ConfigMap (section 7.7). | `template`. |
| `template write refused` | With the function on, a write call gets a status of 400 or more, after the checks of the first paragraph of section 5. | `template`: the ID, only if it has the form of section 5.2. `operation`: `create`, `change`, or `delete`. `status`. `field`: the field name, for the status 422 of a field. The value is `id` for the ID error of the make call. |

- The record `template write refused` has the level warning. The other four records have the level info.
- With the function off, warren writes no record of this table. The replies are the replies of warren before this work (R1).
- No record has the name of the template, the text of the image, or the value of a variable. A user selects these texts.
- A name of a variable is in a record only after the checks of its form and its length (section 6).
- The access record of each request stays as it is (`internal/server/server.go`). It has the request ID.
- A sandbox stop and a volume delete of a template delete have the records of this time, with the reason `template_deleted` (section 7.7).
- The handler in `internal/api/api.go` writes the first three records and the last one. `api.Handler` gets the field `Logger` for them.

## 6. Fields of a user template

| Field | Rule | Maps to |
|---|---|---|
| `name` | Necessary. A JSON string of 1 to 128 bytes of UTF-8. No white space at the start or the end. No control character: no character below U+0020, and not U+007F. | `Policy.Name` |
| `scope` | `user`, `chat`, `model`, or `null` (shared). It must be in `scopes`. | `Policy.Scope` |
| `image` | `null`, or a JSON string that agrees with one pattern of `allowedImages`. A maximum of 512 bytes. It must be an image reference (`imagePattern`). | `Spec.Image` |
| `cpu_limit` | `null`, or a decimal number as a JSON string or a JSON number. The dialog of Open WebUI 0.13.4 always sends a JSON string or `null`. The backend of Open WebUI sends `data` with no change, thus a different client can send a JSON number (open item O2, fact (a), `protocol.md`, section 4.6.1). The form is the form of `plainNumber` in `internal/policy/decode.go`, with a maximum of three digits after the `.`. It has no sign, no exponent, no unit, and no zero before a different digit. Not less than `0.001`, and not more than `limits.cpu`. | The CPU limit |
| `memory_limit` | `null`, or a size as a JSON string. Not less than `16Mi`, and not more than `limits.memory`. | The memory limit |
| `storage` | `null`, or a size as a JSON string. Not less than `1Mi`, and not more than `limits.storage`. | `Storage.Size` |
| `network_profile` | `null`, or a JSON string with a name of `networkProfiles`. | `Spec.Network` |
| `env` | `null`, or an object with text values. Refer to the rules below. | `Spec.Env` |

These rules are the rules of `Policy.Validate` for a file policy, and the limits of the template rules. Thus each policy that `Rules.Policy` returns with no violation passes `Policy.Validate`.

- The name rule is the rule of a file policy (`Policy.Validate`). Warren refuses a name with white space at an end. It does not remove the white space.
- In a make call, a name that is absent or `null` is the empty name. In a change call, the value `null` gives the empty name. The empty name violates the name rule, with the text of the name rule of section 5.6, and not the text of a wrong type. Stored data with the empty name is held (section 7.2).
- Warren does not compare the name with the names of other templates and policies. Open item O24 applies.
- A size is a quantity of Kubernetes with the rules of `policies.md`, section 6. It is a whole number of bytes, with a maximum of `1Ei`, and not in the exponent form.
- A size has no sign: its first character is a digit.
- The text of `cpu_limit`, `memory_limit`, and `storage` has a maximum of 64 bytes. Warren examines the length and the exponent of a text before it gives the text to the parser of Kubernetes. For a very long text or a large exponent, that parser uses seconds and hundreds of MB.
- Warren examines a size in this sequence: the form (a maximum of 64 bytes, a digit first, and not the exponent form), the maximum, a whole number of bytes, and the minimum. The first check that fails gives the violation. The check of the form and the check of a whole number of bytes give the text of the form of section 5.6. The maximum and the minimum give the text of the range.
- A size that is not a whole number of bytes, for example `1500m`, gets the text of the form. A size above the maximum gets the text of the range.
- A size with no unit is a number of bytes. Thus `512` is less than each minimum, and it is an error.
- Warren reads a JSON number of `cpu_limit` as its text (`json.Number`). It does not change the number to a floating-point value.
- Warren keeps the text of the request for `cpu_limit`, `memory_limit`, and `storage`. A read call gives that text as a JSON string (section 5.5).
- This is necessary: the dialog of Open WebUI 0.13.4 calls `.trim()` on these values of a read reply. A JSON number causes a failure in the dialog. The same applies to `name`, `image`, and `network_profile` (`protocol.md`, section 4.6.1).
- The minimum of `0.001` and the three digits agree with the minimum CPU quantity of Kubernetes, `1m` (`minCPU`).
- A value with a different JSON type is an error of that field.

The value of a field that is `null`, or that is not in the data:

| Field | Value |
|---|---|
| `scope` | The shared scope. `null` is a value of this field, and not "no value". |
| `image` | The image of `defaults`, or the default image of warren (`--sandbox-image`). |
| `cpu_limit` | The CPU limit of `defaults.resources.limits`, or the default of a policy (2). If that value is more than `limits.cpu`, the value is `limits.cpu`. |
| `memory_limit` | The memory limit of `defaults.resources.limits`, or the default of a policy (`2Gi`). If that value is more than `limits.memory`, the value is `limits.memory`. |
| `storage` | The `storage.size` of `base`, then of `defaults`, or the default of a policy (`1Gi`). If that value is more than `limits.storage`, the value is `limits.storage`. |
| `network_profile` | The profile `defaultNetworkProfile`. |
| `env` | Only the variables of `defaults` and `base`. |

- Thus no user template has a limit or a storage size that is more than the maximum of the status call (R5). Open item O9 applies to this rule.
- `Rules.Policy` examines the complete policy that it makes against `limits`, and not only the fields of the data.

Rules for `env`:

- The rules of a file policy apply: the reserved names of `reservedEnv`, and the limits of `OPEN_TERMINAL_EXECUTE_TIMEOUT` (`policies.md`, section 8).
- A maximum of 64 variables. A name has a maximum of 128 bytes and the form of a C identifier (`envNamePattern`).
- One value has a maximum of 16 KiB, and it has no NUL character. These are the rules of `validateEnv`.
- All names and values of the template together have a maximum of 32 KiB. The count is in bytes of UTF-8, after warren reads the JSON text.
- The limits of 64 variables and 32 KiB are for the variables of the template, before the merge with `defaults.env` and `base.env`.
- `defaults.env` and `base.env` together have a maximum of 64 names (section 4). Thus the policy of a user template has a maximum of 128 variables.
- `Policy.Validate` permits 128 variables for a policy with `UserTemplate` at `true`. For a file policy, the maximum stays 64.
- A user template cannot set a name of `base.env` or of `base.lockedEnv` (section 4). The value in the request has no effect on this rule: the same value as in `base.env` is also an error.
- `OPEN_TERMINAL_START_DIR` and `OPEN_TERMINAL_SETUP_SCRIPT` are permitted. The user interface has fields for them (`protocol.md`, section 4.6).
- The public documentation gives the two names. It says that the script operates in the start directory at each start of an instance, before the instance is ready.
- The page is `docs.openwebui.com/features/open-terminal/terminals/orchestration/creating-terminals`, read on 2026-12-04. Open item O23 applies.
- The script operates before the server of the sandbox listens (`open-terminal-api.md`, section 6). Thus its time is a part of the start time of the sandbox.
- A request waits a maximum of 50 seconds for a start. Kubernetes starts the container again after 300 seconds with no answer. Warren stops the pod after the time of `--start-timeout`.

Reserved names that the public documentation of the orchestrator describes for a terminal:

| Variable | Orchestrator | Warren |
|---|---|---|
| `OPEN_TERMINAL_API_KEY` | The orchestrator removes it from the variables of a terminal, with no error. | Status 422 |
| `OPEN_TERMINAL_ALLOWED_DOMAINS`, `OPEN_TERMINAL_PACKAGES`, `OPEN_TERMINAL_PIP_PACKAGES`, `OPEN_TERMINAL_NPM_PACKAGES` | The documentation lists them as usual variables of a terminal. | Status 422. They need root privilege or a download at each start (`policies.md`, section 8). |

- The page is `docs.openwebui.com/features/open-terminal/terminals/orchestration/environment-variables`, read on 2026-12-04.
- Warren refuses each reserved name with the status 422 and the text of section 5.6. It does not remove a variable with no message: the person must see that the variable has no effect.
- `OPEN_TERMINAL_LOG_DIR` is not a reserved name. The public settings page of Open Terminal gives it for the directory of the log files (`/features/open-terminal/advanced/configuration`, read on 2026-12-04).
- A template that sets it to a path with no write access breaks only the commands of its own sandboxes. A wrong setup script does the same.
- The list of the reserved names does not change with this work. A new name in the list refuses a file policy that is valid at this time (R1).
- The work records the fact about `OPEN_TERMINAL_LOG_DIR` in `open-terminal-api.md`, section 8.4.

Other rules:

- Warren ignores a field of `data` that it does not know, and does not keep it. A new version of Open WebUI can add a field.
- In a request, `idle_timeout_minutes` and `max_lifetime_minutes` are such fields. Warren ignores them in a make call and in a change call, with no error.
- The two names are not fields of `Data` (section 7.2). Thus a client that sends the value `0` does not turn a time limit off.
- In the orchestrator, an administrator sets the two values for one terminal in the interface of the orchestrator (section 1). In warren, they come only from `defaults` and `base` (section 4).
- The requests of the pod come from `defaults` and `base`. After the default limits of a policy apply, `Rules.Policy` makes each request for CPU, memory, or `ephemeral-storage` that is more than its limit equal to the limit.
- `Policy.Complete` does this only for a default request of warren. It keeps a request of the file, and `Policy.Validate` then refuses the policy. Thus the new function does it for each request.
- A user template has no user list. Open WebUI selects the users with its access grants.
- The storage type is the default of the scope (section 4, open item O10).
- The reserved names protect the variables that warren sets and the start of the server. They are not a protection against the person who makes the template (section 9).

## 7. Design

### 7.1 Storage

One ConfigMap for each user template, in the sandbox namespace.

| Property | Value |
|---|---|
| Name | `warren-template-<id>`. With the ID form of section 5.2, the name has 52 characters. Kubernetes permits this name (open item O2, fact (d)). |
| Labels | `app.kubernetes.io/managed-by=warren`, `warren.coderpunch.io/kind=template` |
| Data key `template.json` | The JSON object `{"version": 1, "data": {...}}`. `data` has the eight fields of section 6, after warren examined them. |
| Annotation `warren.coderpunch.io/deleting` | Only on a template in deletion. The value is the time of the delete call, in the form of RFC 3339. |

- The ID of a template is the part of the name after `warren-template-`. The JSON object has no ID.
- The store ignores a ConfigMap with the label whose name does not give an ID of the form of section 5.2. It writes one log record with the level warning for each such name, one time in each process. The record has the name of the ConfigMap and the label selector.
- A template is in deletion when the annotation is present, with each value. The 10-minute warning of section 7.7 needs the time. If the value is not a time, the store uses the time when this process saw the annotation first. `Store.Deleting` gives the time for each ID (section 7.2).
- A ConfigMap can have the ID of a file policy, after an error of an administrator. The file policy is in use (section 7.3). The store keeps the entry, and it counts for `maxTemplates`.
- The new method `Source.Conflicts() []string` gives the IDs that a file policy and a ConfigMap have.
- `cmd/warren/main.go` writes one log record with the level error for each such ID. It does this when the template cache becomes complete, and after each read of a changed policy file.
- The record has the ID. The make call refuses the ID of a file policy (section 5.2), thus the user template is usually older than the ID of the policy. If the user template is necessary, the record tells the administrator to change the ID of the policy and to keep the ConfigMap. If not, it tells the administrator to delete the ConfigMap. With a new ID, the sandboxes of the policy start with new, empty volumes.
- The reaper does not continue a delete for such an ID (section 7.7). Thus an annotation on that ConfigMap cannot delete the volumes of a file policy.
- The ConfigMap does not have the labels `template`, `scope`, and `owner` of a sandbox object (`policies.md`, section 12).
- `internal/template` has the constants for the name, the labels, and the annotation.

Why the sandbox namespace: warren already has wide permissions there, and a sandbox has no credential for the Kubernetes API.
In the namespace of warren, the same permission lets warren change its own policy file.

New permission of the service account in the sandbox namespace, only with the function on:

| Resource | Verbs |
|---|---|
| `configmaps` | `get`, `list`, `watch`, `create`, `update`, `delete` |

- `kube.MissingPermissions` gets the parameter `templates bool`. With the value `true`, it also examines the six verbs for `configmaps`.
- `kube.RequiredPermissions` of specification 02, section 4.1, gets the same parameter. The render cases of the chart compare the Role with its result.
- `cmd/warren/main.go` gives the value of the switch at the start (section 4.1). With the function on, warren stops at its start with a message that names each absent verb.
- With the function off, the list of the permissions is the list of this time.
- The check is at the start only. A change of the switch needs a new start (section 4.1), thus no check is necessary when warren reads the file again.
- The chart cannot read a policy file that it does not make (`existingPolicyConfigMap`). Thus the chart has the value `templates.rbac` for the rule in the Role. Specification 02, section 4.9, is the design of the chart part.
- If an administrator removes the permission while warren operates, the template cache keeps its last content. A write call gets the status 502. The next start of warren stops with the message.
- The permission applies to each ConfigMap of the sandbox namespace, and not only to the ConfigMaps of the user templates. Thus the documentation tells the administrator to put no other ConfigMap in that namespace.

A ConfigMap is not a place for secrets. The documentation gives the warning of `feature-parity.md`, section 11: each user of a terminal can read its variables.
`docs/templates.md` names each reader of the variables of a user template:

- Each user of a sandbox of the template, each model that uses it, and the setup script. They read all variables of the pod, also those of `defaults.env` and `base.env`.
- Each person with the Write permission on the connection, through the read calls (section 5.5). Open item O3 has the fact about other accounts.
- Each account of the cluster that can read the ConfigMaps or the pods of the sandbox namespace.

### 7.2 Package `internal/template`

The package imports `internal/policy`. It does not import `internal/kube`, and `internal/kube` does not import it. The manager, the proxy, and the API use interfaces.

```go
// Data has the fields of section 6, as the user set them. A nil pointer
// and a nil map mean null. It does not have the two output fields of
// section 5.5: the API adds them to a reply.
type Data struct {
	Name           string            `json:"name"`
	Scope          *string           `json:"scope"`
	Image          *string           `json:"image"`
	CPULimit       *string           `json:"cpu_limit"`
	MemoryLimit    *string           `json:"memory_limit"`
	Storage        *string           `json:"storage"`
	NetworkProfile *string           `json:"network_profile"`
	Env            map[string]string `json:"env"`
}

// Violation is the first rule of section 6 that the data violates.
type Violation struct {
	Field string // one of the eight field names. Refer to the rules below for "id" and for "".
	Text  string // "<field>: <text>", a text of section 5.6. For "id" and for "", only the text of section 5.6.
	Held  bool   // true for the name, for a scope that is not one of the four values, for "id", and for ""
}

// Entry is one user template in the template cache.
type Entry struct {
	ID      string
	Status  policy.Status // usable, blocked, held, or in deletion
	Data    Data          // the stored data. The zero value for a held template.
	Policy  policy.Policy // refer to section 7.3
	Version string        // the resource version of the ConfigMap
}
```

| Part | Function |
|---|---|
| `policy.TemplateRules` | The values of the key `templates` after the parser examined them, and the `defaults` of the file. `policy.Set` gets the method `TemplateRules()`. |
| `Rules` | The template rules of section 4. `NewRules(policy.TemplateRules)` makes the value. |
| `ParseData(body []byte) (Data, *Violation)` | Reads the `data` of a make call. It accepts a JSON string and a JSON number for `cpu_limit`, and it keeps the text of the number. It ignores an unknown field, and the two output fields of section 5.5. A wrong JSON type gives a violation of that field. The caller examines first that the body is a JSON object. For a body that is not a JSON object, `ParseData` and `MergeData` return a violation with no field, the text of the status 400 of section 5.6, and `Held` at `true`. |
| `MergeData(old Data, body []byte) (Data, *Violation)` | Reads the body of a change call. A field that is in the body replaces the value, also with the value `null`. A field that is not in the body keeps its value. |
| `Rules.Policy(id string, d Data) (policy.Policy, *Violation)` | Examines the data and makes the policy. This is the only place for the rules of section 6. |
| `Rules.Base(id string) policy.Policy` | The policy of `defaults` and `base` with no data of a user. It is the policy of a held template (section 7.3). It has the values of a field that is `null` (section 6): the CPU limit, the memory limit, and the storage size, not more than `limits`, and the network profile `defaultNetworkProfile`. Steps 7 and 8 of `Rules.Policy` apply to it, with no `Policy.Validate`. It has no name and no scope. Thus the policy of a held template also has no limit that is more than the values of the status call. |
| `Store` | A cache of the ConfigMaps with an informer, as the manager has for pods. The table below gives its methods. |

`Rules.Policy` always returns a complete policy. The steps:

1. Start with the values of `defaults`, then apply the values of `base`.
2. Set the ID, the name, and the scope of the data. Set `UserTemplate` to `true`.
3. Examine the fields in this sequence: `name`, `scope`, `image`, `cpu_limit`, `memory_limit`, `storage`, `network_profile`, `env`.
4. Apply a field that agrees with its rule of section 6.
5. Do not apply a field that violates its rule. It gets the value of a `null` field (section 6). If one variable of `env` violates a rule, apply no variable of the user.
6. Two fields are exceptions. A scope that is not in `scopes` stays in the policy: the names and the labels of the sandboxes depend on it. A network profile whose name is not in `networkProfiles` gives the network setting `egress: none` with no DNS and no destination (open item O7).
7. Apply the maximums of section 6 to the limits and the storage size.
8. Call `Policy.Complete`. Then make each request not more than its limit. `Policy.Complete` can add a default limit, for example for `ephemeral-storage`, and it does not lower a request of the file. Then call `Policy.Validate`. This work exports the function `complete` of `internal/policy` with that name.
9. Return the first violation in the sequence of step 3, or `nil`.

Two violations end the steps at step 3:

- The name violates its rule, or the scope is not one of the four values of section 6. The name comes first.
- `Rules.Policy` then returns the policy of `Rules.Base` and the violation of that field, with `Held` at `true`. It does not do steps 4 to 8.
- The store gives stored data with such a violation the status held (the table "The status of an entry"). A write call gets the status 422.
- A scope of the four values that is not in `scopes` is not such a violation. Step 6 applies to it.
- For each other input with an ID of section 5.2, the policy passes `Policy.Validate`, also when the data violates a rule.

Thus the idle time, the maximum lifetime, the reset schedule, the retention time, and the runtime class come only from `defaults` and `base`. They are valid for each template, also for a blocked template.

The ID must have the form of section 5.2. The handler and the store call `Rules.Policy` only with such an ID (sections 5.2 and 7.1). `Rules.Policy` does not examine that form:

- If the policy of step 8 does not pass `Policy.Validate`, `Rules.Policy` returns the policy of `Rules.Base` and a violation with the field `id`, the text of the ID of section 5.6, and `Held` at `true`.
- Only an ID that `Policy.Validate` refuses can cause this: an ID that is not a DNS label (`idPattern` in `internal/policy/policy.go`).
- An ID that is a DNS label, but that does not have the form of section 5.2, gets no such violation.

The caller uses the violation in two ways:

- A write call (sections 5.2 and 5.3) refuses the data with the status 422 and `Violation.Text`. It writes nothing.
- For stored data, the store sets the status `blocked` and puts `Violation.Text` into `Policy.Blocked`. The store writes one warning to the log when a template becomes blocked. The record has the ID and the field name.

`NewStore(StoreConfig, Rules)` makes the store with the template rules of the start. `StoreConfig` has the client, the sandbox namespace, the logger, and the clock.

Methods of `Store`:

| Method | Function |
|---|---|
| `Run(ctx)` | Starts the informer. It selects the ConfigMaps of the sandbox namespace with the label `warren.coderpunch.io/kind=template`. |
| `Synced() bool` | Reports whether the store has each object of the first complete list of the informer. The event handler of the store must have taken each object of that list. Before that time, `Lookup` can find no entry for a template that exists. |
| `Get(id) (Entry, bool)`, `List() []Entry` | Read the cache. `List` gives each entry, in each status, in the order of the IDs. |
| `Create(ctx, id, d Data) (Entry, error)` | Makes the ConfigMap. The error `ErrExists` means that Kubernetes has a ConfigMap with the name. |
| `Update(ctx, id, version string, d Data) (Entry, error)` | Writes new data with the resource version that the caller read. The error `ErrConflict` means that the object changed. The error `ErrNotFound` means that the cache or Kubernetes has no ConfigMap for the ID. |
| `MarkDeleting(ctx, id) error` | Writes the annotation of step 1 of section 5.4. For a template that has the annotation, it writes nothing and returns the error `ErrDeleting`. The handler then writes no record `template delete started` (section 7.7). For a conflict of the resource version, it reads the ConfigMap from the API server again, and tries one more time. The cache can have the old version for the time of one watch event. The ConfigMap of the second read can have the annotation: then the store writes nothing and returns `ErrDeleting`. For a different error of the write, Kubernetes can have the annotation. The store then reads the ConfigMap from the API server for a maximum of 5 seconds, also when the request ended. With the same UID and the annotation of this call, the write is a success. With the annotation of a different call, the store returns `ErrDeleting`. If not, it returns the error of the write. The error `ErrNotFound` means that the cache or Kubernetes has no ConfigMap for the ID. |
| `Deleting() map[string]time.Time` | The IDs of the templates in deletion. The value is the time of section 7.1 for the ID. |
| `Remove(ctx, id) error` | Deletes the ConfigMap, with the UID of the object in the cache. The status "not found" is a success. For a different UID, it returns `ErrConflict`. The reaper then writes a warning and tries again at the next run. |
| `SetRules(r Rules)` | Gives the store new template rules. The store makes each entry again. |

Rules for the store:

- `Get`, `List`, and `Deleting` read only the cache (R8). The second read of `MarkDeleting` after a conflict or a different error is a read from the API server, and not from the cache. It is a part of a write call, and not a read call (R8).
- The store keeps the result of `Rules.Policy` in the entry. It makes the result again when the informer gives a changed object, and when `SetRules` gets new rules. Thus a lookup for a request or for the reaper is a read of memory.
- `watchPolicies` in `cmd/warren/main.go` calls `Source.SetRules` after each read of a changed file, unless the switch is different (section 4.1). `Source.SetRules` calls `Store.SetRules` (section 7.3).
- This is how a template becomes blocked after an administrator made a limit smaller (R5).
- A read that follows a successful write in the same process must see the write, also before the event of the informer comes.
- A write uses the resource version of the object. Two warren processes can operate in a rollout.
- The store never writes data that violates the rules. The caller examines the data with `Rules.Policy` first.
- The caller is the API handler. It gets the rules for that check from `Templates.Rules()` (section 7.3).

The read after a write:

- The store does not write into the cache of the informer. The informer owns that cache, and a late event of an older version replaces a newer object there.
- The store has a second map, `own`, with the template ID as the key. An item has the last object that this process wrote for the ID, as the API server returned it.
- The item also has the list of the resource versions that this process wrote for the ID, and that the informer did not show.
- `Get`, `List`, and `Deleting` use the object of `own` for an ID that has an item. For each other ID, they use the object of the informer.
- The list is in the sequence of the writes. The informer shows a version of the list: the store removes that version and each version before it. An empty list removes the item.
- The informer shows a version that is not in the list: a different writer changed the object. The store removes the item, and the object of the informer applies.
- The informer shows the delete of the object: the store removes the item.
- The informer can show a write before the write call returns. Thus the store keeps the last 16 resource versions that the informer showed for each ID (`shown`). The store adds no item when the informer showed the version of the write, or a later version of the object with the same UID. Without this rule, an item stays with no end.
- The informer can also show the delete of the object before the write call returns. Thus the store keeps the UIDs of the last 1024 objects that the informer removed (`gone`). The store adds no item for an object with such a UID, unless the informer has that object at this time. The write call then returns the data that it wrote, also when a new object has the same name.
- An object that this process made can go away in a gap of the watch. Then the informer never shows the object and no delete. A write, a delete call, or `Remove` that gets the status "not found" removes the item of an object with the same UID that the informer does not have.
- A new list after a broken watch can give an object again with the same version. Only a new version changes the item.
- An object that loses the label `warren.coderpunch.io/kind=template` is removed from the cache, as for a delete.
- `Remove` adds no item. The entry goes away when the informer shows the delete. Until then, a make call with the ID gets the status 409.
- Thus an older event of an own write never puts old data back, and a write of a second warren process becomes visible.

Limit of this rule:

- The rule is for one process. In a rollout, a read can go to a different warren process before that process gets the event of the write.
- A read of a new template then gets the status 404 one time, and a read of a changed template gets the previous data. The time is the delay of one watch event.
- Open WebUI reads a template for each user request (`protocol.md`, section 4.6). Thus a request for a new template can fail one time in a rollout.
- The time of a rollout with two processes is short (specification 02, section 4.6). A read from the API server for each unknown ID is not a remedy: it violates R8.

The status of an entry:

| Condition of the ConfigMap | Status |
|---|---|
| It has the annotation `warren.coderpunch.io/deleting` | In deletion. This condition comes first. |
| The key `template.json` is absent, is not a JSON object, has a JSON error, or has a `version` that is not 1. Or its `data` is absent or is not a JSON object. | Held |
| A field has the wrong JSON type (`ParseData` returns a violation) | Held |
| The name violates its rule, or the scope is not one of the four values (`Rules.Policy` returns a violation with `Held` at `true`) | Held |
| `Rules.Policy` returns a different violation | Blocked |
| `Rules.Policy` returns no violation | Usable |

- A held template is "present, not usable". Warren writes one log record with the level error when a template becomes held, with the ID and the cause.
- A ConfigMap with a `version` that is not 1 can come from a different version of warren in a rollout or a rollback. Thus warren must not use it, and must not stop its sandboxes.
- A person who deletes a ConfigMap with `kubectl` removes the template. Warren then applies the rule of a removed policy: it stops the pods and keeps the volumes (`policies.md`, section 11.1).

### 7.3 One source of policies

Before this work, `policy.Store` was the source of policies for the API, the proxy, and the manager.
This work adds a type that puts the two sources together:

```go
// In internal/policy:

// Status is the state of a template ID in the source of policies.
type Status int

const (
	StatusAbsent   Status = iota // No file policy and no user template has the ID.
	StatusUsable                 // A sandbox can start.
	StatusBlocked                // The stored data violates the template rules.
	StatusHeld                   // The ConfigMap exists, and warren cannot read it.
	StatusDeleting               // A delete of the template is in progress.
	StatusUnknown                // The template cache is not complete.
)

// New fields of Policy:
//   UserTemplate bool   // true for the policy of a user template
//   Blocked      string // with StatusBlocked: the text of the violation

// In internal/template:

// Source gives the file policies and the user templates. It also holds
// the template rules of this time, with a lock.
type Source struct {
	File      *policy.Store
	Templates *Store // nil with the function off
}

func (s *Source) Lookup(id string) (policy.Policy, policy.Status)
func (s *Source) Get(id string) (policy.Policy, bool)
func (s *Source) List() []policy.Policy
func (s *Source) ChangedAt() time.Time
func (s *Source) Synced() bool
func (s *Source) Conflicts() []string // section 7.1

// The template rules, and the entries for the API.
func (s *Source) Rules() (Rules, bool) // false with the function off
func (s *Source) SetRules(r Rules)
func (s *Source) Entry(id string) (Entry, bool)
func (s *Source) Entries() []Entry
func (s *Source) Create(ctx context.Context, id string, d Data) (Entry, error)
func (s *Source) Update(ctx context.Context, id, version string, d Data) (Entry, error)
func (s *Source) MarkDeleting(ctx context.Context, id string) error
```

The template rules of this time:

- `Source` is the one holder of the template rules. `policy.Set.TemplateRules()` is not correct for a reader: warren keeps the old rules when the switch is different (section 4.1).
- `Rules` returns `false` before the first call of `SetRules`. `cmd/warren/main.go` calls `SetRules` at the start only with the function on. Thus `false` means that the function is off.
- `SetRules` keeps the new rules. Then it calls `Store.SetRules`, if `Templates` is not `nil`.
- `watchPolicies` calls `Source.SetRules` with `NewRules(set.TemplateRules())`, only with the function on and with the same value of the switch (section 4.1).
- `Entry`, `Entries`, `Create`, `Update`, and `MarkDeleting` call `Store.Get`, `Store.List`, `Store.Create`, `Store.Update`, and `Store.MarkDeleting`. With `Templates` at `nil`, the two read methods find no entry, and the three write methods return an error.
- In phase 1 of section 11, `Source` has only the field `File` and the methods `Rules` and `SetRules`. The status call needs no more.

The interface of the API handler:

```go
// In internal/api. *template.Source implements it.
type Templates interface {
	Rules() (template.Rules, bool)
	Entry(id string) (template.Entry, bool)
	Entries() []template.Entry
	Create(ctx context.Context, id string, d template.Data) (template.Entry, error)
	Update(ctx context.Context, id, version string, d template.Data) (template.Entry, error)
	MarkDeleting(ctx context.Context, id string) error
}
```

- `api.Handler` gets the field `Templates` with this interface. `cmd/warren/main.go` gives the source to the fields `Policies` and `Templates`.
- A `nil` field, and the result `false` of `Rules()`, mean that the function is off.
- The status call (section 5.1), the check of `maxTemplates` (section 5.2), and the check of each write call with `Rules.Policy` read the rules only through `Rules()`.
- The handler reads the rules one time for each call. It uses that value for the complete call.
- `Entries` gives each entry in each status. Thus its length is the count for `maxTemplates`, and `Entry` finds a held template and a template in deletion (section 5.2).
- The handler finds a file policy with `Policies.Lookup`: the status is usable, and `UserTemplate` is `false`.

- `Lookup` looks in the file policies first. A user template can never replace a file policy. A file policy is always usable.
- A ConfigMap with the ID of a file policy has no effect on `Lookup`, `Get`, and `List`. Section 7.1 gives the log record for it.
- Section 7.3.1 gives the rules for the pods and the volumes that have the label with that ID.
- With the function off, `Lookup` gives only `StatusUsable` and `StatusAbsent`. The behaviour is then the behaviour of this time (R1).
- `Synced` is `true` with the function off. With the function on, it is the value of `Store.Synced`.
- For an ID that is not a file policy, `Lookup` gives `StatusUnknown` while `Synced` is `false`.
- `Get` returns `true` for a usable policy and for a blocked template. It returns `false` for each other status.
- `List` gives the file policies, the usable templates, and the blocked templates. The test of the network plugin uses it (`internal/kube/canary.go`).
- `ChangedAt` returns the time of the file only. A write of a user template must not start the delete delay of the volumes again (`policies.md`, section 7.1).
- The interfaces `kube.Policies`, `proxy.Policies`, and `api.Policies` get the methods `Lookup` and `Synced`. `*policy.Store` gets the two methods also, for the tests. `cmd/warren/main.go` gives `template.Source` to the API and the proxy in each mode, and also to the manager in the Kubernetes mode. Development mode has no manager. In development mode the field `Templates` of the source is `nil`.

The policy that `Lookup` returns:

| Status | Policy |
|---|---|
| Usable | The complete policy. |
| Blocked | The policy of `Rules.Policy` (section 7.2). `Blocked` has the text of the violation. |
| Held | The policy of `Rules.Base`. It has no scope. Only its idle time and its maximum lifetime are in use. |
| In deletion, not known, absent | The zero value. |

For a usable template, the code of this time is correct: the template is a policy.
For the other states, the code needs a change. Each place that reads the policy of a request must use `Lookup`. Each place that reads the policy of an object that exists must use `podPolicy` or `volumePolicy` (section 7.3.1), and not `Lookup`. This table gives the results:

| Place | Usable | Blocked | Held | In deletion | Not known | Absent |
|---|---|---|---|---|---|---|
| `orphan`, with `orphanPod` and `orphanVolume` (pods, volumes, instance list, volume counts) | Compares the scope | Compares the scope | `false` | `false` | `false` | `true` |
| `Reap`, the pod of the template | The rules of this time | The rules of this time. The pod continues (R12). | The pod continues (R12). | Stop with the reason `template_deleted` (section 7.7) | No stop for this cause | Stop with the reason `no_policy` |
| `idleTimeout(pod)` | The policy | The policy | The policy of `Rules.Base` | Not applicable | The annotation of the pod, then the flag | The annotation of the pod, then the flag |
| `maxLifetime(pod)` of specification 04 | The policy | The policy | The policy of `Rules.Base` | Not applicable | `0` | `0` |
| `reconcileNetworkPolicies` | Follows the policy | Follows the policy. Refer to the rule below. | Keeps the recorded settings, with the node addresses of this run. Refer to the notes. | Stays as it is | Stays as it is | Stays as it is |
| `expired` (retention time of a volume) | The policy | The policy | `false` | `false`. Section 7.7 deletes the volume. | `false` | `false` |
| `reapVolumes`, the mark `unused-since` of a volume with no pod | Written | Written | Removed | Removed | Removed | Removed |
| The scheduled reset of specification 05 | The policy | The policy | Not examined | Not examined | Not examined | No reset. The reaper removes the mark. |
| `Manager.start`, and `Manager.startBy` for a blocked template (section 7.5) | Starts | `backend.ErrTemplateRules` | `backend.ErrNotReady` | An error, as for an ID with no policy | `backend.ErrNotReady` | An error, as at this time |
| `emptyVolume` (reset) | Makes the volume | Makes the volume | Makes no volume | Makes no volume | Makes no volume | Makes no volume |
| `proxy.resolveRoute`, HTTP | Route | Route | 503 with `Retry-After: 30` | 404 | 503 with `Retry-After: 5` | 404 |
| `proxy.resolveRoute`, WebSocket | Route | Route | Close code 1013 | Close code 4004 | Close code 1013 | Close code 4004 |
| Template list | In the list | In the list | Not in the list | Not in the list | The call gets 503 | Not applicable |
| Instance calls of the API | As at this time | As at this time. Start and restart get 409, also when a pod of the sandbox operates. | 503 with `Retry-After: 30` | 404 | 503 with `Retry-After: 5` | 404 |

Notes for the table:

- The status is the status of the object. For an object with a different source than the policy, section 7.3.1 gives the status.
- "Not known" does not occur in the reaper: `Run` waits for the template cache before the first run (section 7.6). The column is a second protection.
- A request for a blocked template gets a route. A sandbox that operates gives a lease, as at this time. Only a start is refused (section 7.5).
- A blocked template stays in the template list, and its read call gets the status 200. Open WebUI reads the template each 10 seconds for each open WebSocket (`protocol.md`, section 4.6). Thus the open terminals of a blocked template stay open.
- A held template has no scope, thus warren cannot find the sandbox of a request. Its read call gets the status 503. Open WebUI can then close the open terminals of the template (`protocol.md`, sections 4.2.1 and 4.6).
- The close code 1013 for "held" and "not known" lets the browser try again (`protocol.md`, section 4.2.3). The condition can end with no action of the user. The close code 4004 stops the browser client, and that is not correct for these two conditions.
- The text for the HTTP status 503 and the close code 1013 is the text of section 5.6. A close text has a maximum of 123 bytes.
- The proxy counts these replies in `warren_proxy_errors_total` with the kind `not_ready`.
- `maxLifetime(pod)` returns `0` for the states "not known" and "absent", as specification 04, section 3.3, says. It reads no annotation, and it does not use the flag.
- For these two states, the value has no effect: the same run stops the pod of an absent policy, and "not known" does not occur in the reaper.
- For a held template, `reconcileNetworkPolicies` makes the wanted policy from the recorded settings. They are in the annotation `warren.coderpunch.io/network` of the network policy of the pod.
- The new function `recordedNetwork(record string) (policy.Network, bool)` in `internal/kube/network.go` reads the annotation. It is the opposite of `networkRecord`.
- The wanted policy has the node addresses of this run. Then the function compares and writes the policy as for each other pod.
- Thus a held template adds no permission and removes none, `narrower` gives `false`, and no pod stops. The policy gets the address of a new node, as the policy of each other pod does.
- Without this rule, a pod of a held template in the `internet` mode can connect to a node that got its first sandbox after the template became held (R12 gives the pod no time limit).
- If the pod of a held template has no network policy, or warren cannot read the annotation, the function makes no policy and changes none. The policy of the namespace refuses all connections of a pod with no policy.
- For a template in deletion and for an absent policy, the network policy stays as it is: the same run stops the pod.
- `reapVolumes` removes the mark `unused-since` from a volume for which `expired` finds no policy: also from a volume whose policy has a different scope. No person can use the sandbox in that time, thus the time does not count. When the template is usable or blocked again, the reaper writes a new mark, and the retention time starts again. If the old mark stayed, the first run after the repair of a held template would delete its volumes with no delay: `ChangedAt` has the time of the file only.
- The scheduled reset applies to a blocked template (specification 05, section 4.5). The cause of the stop is the schedule, and not the blocked state, thus R12 stays true. Open item O16 applies.
- For a held template and for a template in deletion, the reaper applies no rule of the schedule. The mark of the volume stays.
- For an absent policy, the reaper removes the mark of the object, as for a file policy that is gone (specification 05, section 4.5, and its open item O12).
- The work of specification 07 adds two methods to `template.Source`: `RuntimeClasses() []string` and `Base() (policy.Policy, bool)` (specification 07, section 5.2.1). `Base` returns the policy of `Rules.Base("templates.base")` and `true` with the function on.

The network of a blocked template (open item O7):

- A blocked template whose network profile is in `networkProfiles` has the network setting of that profile. Its pods continue.
- A blocked template whose profile name is not in `networkProfiles` has the setting `egress: none` with no DNS (section 7.2, step 6). The profile that is gone permits nothing.
- `reconcileNetworkPolicies` then finds a removed permission and stops the pods with the reason `network_changed`. This is the rule of `policies.md`, section 11, for a file policy.
- If the profile before the removal permitted nothing, no permission is removed, and the pods continue.
- This is one exception to the rule "the pods of a blocked template continue". The cause of the stop is the network rule, and not the blocked state.

#### 7.3.1 The source of an object

A file policy and a user template can have the same ID. The owner decided on 2026-12-25 that a user template never gets an object of a file policy (open item O29).

Each pod, volume, Secret, and network policy has the label `warren.coderpunch.io/source` (`LabelSource`). The value is `file` or `template`. An object with no such label, or with a different value, is an object of a file policy. The function `templateMade` in `internal/kube/objects.go` has this rule.

The function `ownPolicy` in `internal/kube/source.go` gives the policy and the status of an object that exists. Each place that reads the policy of an object uses it, with `podPolicy` or `volumePolicy`:

| Object | The ID has a file policy | The ID has a user template, in each state | The ID has no policy |
|---|---|---|---|
| Pod or volume with the source `file` | The file policy | Absent | Absent |
| Volume with the source `template` | The file policy | The user template | Absent |
| Pod with the source `template` | Absent | The user template | Absent |

- Thus when a file policy goes away, its pods stop with the reason `no_policy`, their network policies stay as they are, and its volumes stay with no mark. This is the rule of `policies.md`, section 11.1. The state of the user template has no effect.
- A pod with the source `template` never gives a lease to a user of a file policy. The image, the variables, and the setup script of that pod are of the person who made the template. The reaper, a request, or a start operation stops the pod with the reason `no_policy`.

The source of a request:

- `scope.Ref` has the field `UserTemplate`. The proxy and the API set it from the policy that permitted the request. It is not a part of the sandbox name.
- If the ID has a policy with a different source at the time of the start, the start returns `backend.ErrNotReady`. The next request gets the rules of the new policy, for example its user list. `createObjects` examines this also at its second reads (section 7.5).
- For a request of a user template and a volume with the source `file`, a start and a restart return `backend.ErrStartFailed`, before they stop a pod or write an object. Reset and delete return an error, and change nothing. The API gives the status 502.
- A stop returns that error only for a pod with the source `file`. With no pod and no start, a stop is successful, as for each stopped sandbox.
- For a pod with the source `file` and no volume, a start returns `backend.ErrNotReady` until the reaper stopped the pod.
- `createObjects` reads the volume again from the API server after it made the pod of a user template (`volumeStaysWithTemplate`). In a rollout, a second process with a different policy file can take the volume, use it, and stop its pod after the first read. If the source is `file`, or the read fails, the start deletes its pod with the grace period 0, and removes the other objects that it made. After this read, the name of the pod prevents a pod of the file policy on the volume. If warren cannot delete the pod, or stops before this read, the next request finds the pod on a volume with the source `file`. It gets no lease, and it stops the pod with the reason `no_policy`.
- Warren writes one warning in 10 minutes for each sandbox name (`fileObjectWarnInterval`). It has the sandbox name and the ID, and it refers to `docs/templates.md`, section 8.5.

A file policy that uses a volume with the source `template`:

- `createObjects` calls `adoptVolume` as the last step before it makes the pod. The function changes the label to `file`, with a patch that has the UID and the resource version of the volume. If the patch fails, the start makes no pod.
- Thus the volume has the source `file` before a user of the file policy can write a file. A later delete of the user template does not delete the volume.
- A delete of the user template in a different process has the resource version in its delete request. One of the two requests gets a conflict, and then reads the volume again.
- A start of a user template that fails deletes its new volume in the same manner (`removeNewVolume`). Kubernetes can write a new volume some times. Thus the start tries again, for a maximum of 10 seconds. If the volume stays, warren writes a warning.
- A volume that no sandbox of the file policy used keeps the source `template`. If the file policy goes away, it is a volume of the user template again.
- If Kubernetes refuses the pod after the patch, the volume keeps the source `file`. It then has only the files of the user template, and the user template cannot use it. An administrator can correct the label (`docs/templates.md`, section 8.5). A patch back to `template` could be wrong: a different process can make a pod at the same time.
- A reset makes the new volume with the source of the old volume, and with the policy of that source.
- The cost is one read of the volume at each start of a file policy with a volume that exists, one read at each start of a user template with a volume, and one patch for each volume with the source `template`.

### 7.4 Limits and accounts

A management call has no user identity (`protocol.md`, section 4.6). Warren does not know which user made a template.

- Open WebUI decides who can make a template. Warren cannot limit the number of templates for one user. `maxTemplates` limits the total.
- The limit for the sandboxes of a user (`--max-sandboxes-per-user`) applies at each start, for each scope, as at this time.

Before this work, the limit for the volumes of a user (`--max-volumes-per-user`) counted only the scopes `chat` and `model` (`policies.md`, section 7.4). For a file policy, it still counts only these scopes.
The cause is that an administrator makes each policy, thus the other scopes give one volume for each user or policy.
With this work, one person can make many templates of the scope `user` or shared, and each one gives a volume. Thus the rule changes for user templates. Open item O11 applies.

- A volume of a user template counts for the limit of the user that started its sandbox first, in each scope.
- A volume of a file policy counts as at this time: only in the scopes `chat` and `model`.
- A start that needs a new volume for a user at the limit gets the status 429, as at this time (`backend.ErrVolumeLimit`).
- A person who manages the template is exempt, as at this time (`exempt` in `Manager.start`). The limit for all volumes has no exemption.
- In the code, the function `unbounded(kind)` gets a second parameter: the mark `UserTemplate` of the policy. `Manager.start` and `volumeCountLocked` use it.
- `volumeCountLocked` reads the policy of a volume with `volumePolicy` (section 7.3.1). A volume of a held template or of a template in deletion counts only for the total.
- The state of a sandbox has the mark `volumeCounts` for a start in progress whose new volume counts for the user. It replaced the field `volumeScope` for this count.

The limit for all volumes (`--max-volumes`) has the default 0, which means no limit.
With the function on and `--max-volumes` at 0, warren writes one warning at its start. The text tells the administrator to set the flag, or a ResourceQuota for the sandbox namespace.

### 7.5 A start that the template rules refuse

Add one error to `internal/backend/backend.go`:

```go
// ErrTemplateRules means that the template of the sandbox violates the
// template rules. A second attempt of the user does not help.
ErrTemplateRules = errors.New("the template violates the template rules")
```

The error of a refused start has the type `backend.RulesError`. It wraps `ErrTemplateRules`. Its field `Violation` has the text of `Policy.Blocked` (`<field>: <text>`). Its method `Field` gives the field name. The API uses `Violation` for the management text. The proxy and the API use `Field` for the audit detail.

In the manager:

- `Manager.start` calls `Lookup` in place of `Get`. For a blocked template it returns an error that wraps `ErrTemplateRules` and has the text of `Policy.Blocked`. It makes no state record and no object.
- `Manager.startBy` calls `Lookup` after its `Ready` check and before it examines the pod. `Manager.Start` and `Manager.Restart` call `startBy`.
- For a blocked template, `startBy` returns the error that wraps `ErrTemplateRules`, also when a pod of the sandbox operates. It stops no pod.
- Without this check, `startBy` returns `nil` for a pod that operates, and the start operation gets the status 200. For each other status, `startBy` does not change.
- Each refused start counts one time in `warren_sandbox_creates_total` with the result `rules`. The function that returns the error first adds the count: `startBy`, `Restart`, or `start`.
- `Manager.Restart` calls `Lookup` before it stops the pod. For a blocked template it returns the same error, and the pod continues. Without this check, a restart stops a pod that cannot start again.
- The stop, delete, and reset operations stay possible for a blocked template.
- The state of a sandbox gets the field `template`. `start` sets it to the template ID. Sections 5.3 and 7.7 use it to find a start in progress.

The result for each caller:

| Place | Result |
|---|---|
| `proxy.acquireFailed` (HTTP request to a sandbox) | The status 409 with the user text of section 5.6 |
| `ServeWS` in `internal/proxy/ws.go` (WebSocket) | Warren accepts the WebSocket, then closes it with the code 4003 and the same text |
| `api.instanceOperation`, start and restart | The status 409 with the management text of section 5.6. It names the field. |

- The proxy counts the refusal in `warren_proxy_errors_total` with the kind `rules`. The audit detail is `template rules: ` and the field name.
- The text for a user of the sandbox does not name the field. A user with only the Read permission cannot correct the template.
- The code 4003 stops the browser client (`protocol.md`, section 4.2.3). The proxy uses the same code for the status 409 at this time (`resolveRoute`).
- Without the new error, the start gets the status 502 or the close code 1011. The browser then tries again with no end, and the person never sees the cause.

The second read of the policy:

- Before this work, `start` read the policy one time, and `createObjects` then made the volume and the pod for a maximum of 30 seconds.
- `createObjects` calls `Lookup` again after it made the volume, and again after it made the pod.
- The start continues only when the status is `usable`, and the scope and the source of the policy are those of the request (section 7.3.1).
- If not, `createObjects` removes what this start made. It deletes the pod with its UID, and it calls `removeStartObjects` and `removeNewVolume`.
- The delete of the pod has the grace period 0, as the delete after the check of the user namespace has (`createObjects`, `isolation.md`, section 2.2). The pod is new, and no user has a connection to it.
- It then returns the error that `start` gives for the status (section 7.3). For a different scope, it returns the error of an ID with no policy. For a different source, it returns `backend.ErrNotReady`.
- A refusal of the second read for a blocked template counts in `warren_sandbox_creates_total` with the result `rules`. A refusal for each other cause (a held template, a template in deletion, no policy, or a different scope) counts with the result `error`. Warren then writes the warning "cannot start a sandbox", as for each other start that fails.
- Thus a delete call, a scope change, or a change of the rules in that time leaves no new object.
- A different warren process sees such a change when its template cache gets the event. The second read uses that cache.

### 7.6 The template cache and the readiness

The template cache is complete when `Store.Synced` returns `true`: the informer has its first complete list, and the store has an entry for each object of that list.
Before that time, each user template looks absent. Without a rule, the first run of the reaper stops their pods with `no_policy` at each start of warren.

- `cmd/warren/main.go` starts `Store.Run` before `Manager.Run`. It uses the context of the manager, because the cache must operate until the last request is complete.
- `Manager.Run` waits for `Policies.Synced` together with the pod cache and the volume cache (`cache.WaitForCacheSync`). The first `Reap` comes after that.
- Thus no reaper run, no volume delete, and no network policy change occurs before the template cache is complete (R11).
- `Manager.Synced` returns `true` only when the pod cache, the volume cache, and `Policies.Synced` are complete.
- The first case of `NotReadyReason` examines only the pod cache and the volume cache, with the text of this time.
- A new second case examines `Policies.Synced`. Its text is "the cache of the user templates is not ready".
- Thus `Acquire` returns `backend.ErrNotReady` in that time. A request gets the status 503 with `Retry-After`, and a WebSocket gets the close code 1013. These are the results of this time for a warren that is not ready.
- The address `/readyz` gives the status 503 with the text of `NotReadyReason`. Its handler `readyzHandler` in `cmd/warren/main.go` writes the one line of `Manager.Readiness` for this case (specification 07, section 5.2.6).
- `orphan` returns `false` for the status "not known". This is a second protection for a call path that does not examine `Synced`.

If the informer cannot get its first list, warren stays not ready, and the reaper does not run.
The pod cache and the volume cache give the same result at this time. The informer writes each failure to the log with the level error.
After the cache is complete, a broken watch keeps the last content. No template goes away from the cache because of a fault.

Readiness with more than one runtime class:

- Specification 07, section 5.2.6, is the one definition of "ready" and of the body of `/readyz`. Specification 02, section 4.6, refers to it.
- Condition 1 of that section includes the case of this section: the cache of the user templates is complete. It is a case of `NotReadyReason` that comes before the proof of a class.
- The body of `/readyz` for that case is the text of `NotReadyReason`, as for the other cases of condition 1. It is the row "Condition 1 is not true" of the table of that section.
- This document adds no second definition. With the function off, the case is always true (`Source.Synced`, section 7.3).
- The class of the user templates is the value of `runtimeClassName` after the merge of `defaults` and then `templates.base`. With the function on, it is a class in use, also when no user template exists (specification 07, section 5.2.1).
- Warren does one test of the network plugin for each runtime class in use (specification 07, section 5.2). Thus the class of the user templates has its own proof. A user template starts only when that class has the proof (specification 07, section 5.2.5).
- Open item O14 applies.

### 7.7 Delete of a template

The delete of section 5.4 must not wait in the reaper, and it must leave no volume. The functions `clear` and `remove` of this time wait for each sandbox, thus the delete does not use them.

New parts:

| Part | Function |
|---|---|
| `kube.Config.Templates` | A new interface with `Deleting() map[string]time.Time` and `Remove(ctx, id) error`. `template.Store` implements it. The value is `nil` with the function off. |
| `Manager.deleteTemplatePass(ctx, id) (pods, volumes, starts int)` | One pass of step 2. It returns the objects that stay. It never waits for the end of an object. |
| `Manager.DeleteTemplate(ctx, id) (pods, volumes, starts int, err error)` | For the API. It does passes until no object stays, or until the context ends. It returns the numbers of the last pass. |
| `Manager.TemplateObjects(id) (pods, volumes, starts int)` | The objects of a template (section 5.3). It changes nothing. |
| `Manager.ObjectsWithID(id) (pods, volumes, starts int)` | The same numbers with the objects of a file policy that has or had the ID. The make call uses it (section 5.2). |
| `api.Instances` | The interface gets `DeleteTemplate`, `TemplateObjects`, and `ObjectsWithID`. The test double `fakeInstances` gets them also. |

The three numbers:

- In this section, an object of the template has the template label with the ID and the source `template` (section 7.3.1). A pass never changes a different object with the ID.
- `pods` and `volumes` are the pods and the volumes of the template in the caches, also in deletion. `starts` is the number of the starts in progress for the template.
- The sum of the three numbers is the number of objects of sections 5.3 and 5.4. A check for "no object" compares the sum with 0.
- The audit record `template delete started` and the two warnings of sections 5.4 and 7.7 have `pods` and `volumes`.

One pass:

1. Find each pod of the template in the pod cache that has no deletion time. Stop it with the reason `template_deleted`.
2. Use the functions of specification 04, section 3.7.3, as a reaper run does: `beginStop` for each pod, one `awaitNotice`, then `sendDelete` for each pod. An open WebSocket gets the code 1012 with the text of that reason.
3. Find each volume of the template in the volume cache that has no deletion time. Send the delete request with the UID and the resource version of the volume in the cache. Kubernetes accepts a second delete request for a volume in deletion, because each volume has a finalizer. The resource version makes sure that only one request deletes the volume. For a conflict, read the volume from the API server, and try one more time. If the volume is gone, is in deletion, has a different UID, or is not a volume of the template now, do nothing.
4. Do not wait for the pod of a volume. Kubernetes removes a volume when no pod uses it.
5. Count each deleted volume in `warren_volume_deletes_total` with the reason `template_deleted`. Write the audit record of a deleted volume with that reason. Only a request that deleted the volume counts.
6. Return the three numbers: the pods and the volumes of the template in the caches, also in deletion, and the starts in progress for the template.

- A start is in progress when the state of a sandbox has the template ID and the mark `starting`, or the mark `creating` for less than `createStale`.
- A pass does not set the marks `resetting` and `volumeBusy`. These marks protect a sandbox that continues. A sandbox of a template in deletion does not continue.
- A reset or the reaper can work on the same volume. A status "not found" or a conflict is then not an error.
- A reset in progress makes no new volume: `emptyVolume` reads the policy with `volumePolicy`, and it makes no volume for a template in deletion (section 7.3).
- A delete request that Kubernetes refuses for a different cause gives a log record. The next pass tries again.

The API call:

- The handler calls `Templates.MarkDeleting` (section 7.3). Then it reads `TemplateObjects` and writes the audit record `template delete started` (section 5.7).
- It writes that record only when the entry was not in deletion before the call. A second delete call writes no such record.
- Then it calls `DeleteTemplate` with a context of 60 seconds.
- That context comes from the context of the request. When the client closes the connection, the passes stop before the 60 seconds. The handler then writes the warning of section 5.4 if objects stay. The reaper continues the delete.
- `DeleteTemplate` does one pass, then waits for an event of a pod or a volume (`waiter`), or for 1 second (`pollInterval`). It repeats until the sum of the pass is 0. After a pass in which the delete request of a pod failed, it always waits for 1 second: a failed request wakes the callers that wait.
- The reply has `"deleted": true` when the sum of the result is 0. If not, the handler writes the warning of section 5.4 with `pods` and `volumes`.
- When a file policy gets the ID, `DeleteTemplate` does no more pass. It returns the numbers of that time.
- It needs complete caches. If not, it returns `backend.ErrNotReady`, and the call gets the status 503.

The reaper:

- Add one case to the `switch` in `Reap`, before the case of `orphan`: the template of the pod is in deletion. The action is a stop with the reason `template_deleted`.
- With specification 04, that stop goes into the list of the stops of the run (section 3.7.4 of that specification). The reaper does not wait for each pod.
- After `reapVolumes`, `Reap` calls the new function `continueTemplateDeletes`. For each ID of `Templates.Deleting()` it sends the volume deletes of steps 3 to 5, and it counts the objects of step 6.
- `continueTemplateDeletes` does nothing for an ID whose status from `Lookup` is not "in deletion". An example is an ID that a file policy has. The hold time of such an ID starts again when its status is "in deletion" again. For an ID of a file policy, it writes one log record with the level error in each process. The record tells the administrator to delete the ConfigMap first (`docs/templates.md`, section 8.4). The case in `Reap` does not apply to a pod of such an ID: `podPolicy` gives the status `usable` or `absent`.
- Then it does step 3 of section 5.4 for an ID when all conditions of the next list are true.

Conditions for the delete of the ConfigMap:

1. The count of the objects is 0 in this run.
2. The hold time is at its end. The hold time is 2 minutes (`templateHold`). It starts when this process sees the ID in deletion for the first time, and it starts again at each run that counts an object.
3. A list from the API server finds no pod and no PersistentVolumeClaim of the template. The selector has the two labels. The function does this list only when conditions 1 and 2 are true. It does not use the cache for it.

- The manager keeps the hold times in memory, in a map with the template ID as the key. A new process starts each hold time again.
- After `Templates.Remove`, warren writes the audit record `template deleted` with the ID. Each process writes it one time for each ID: the cache can show the ConfigMap after the delete.
- If a pod or a volume with the ID stays, warren then writes one warning with the ID and the numbers. Such an object is of a file policy, or it has no source label. It does not hold the delete of the template.
- Why a hold time: a start makes its objects for a maximum of 30 seconds after it read the policy, and a reset makes its volume for a maximum of 30 seconds (`resetWait`). A second warren process learns of the annotation through its cache. The hold time is longer than these times.
- A new process continues the work: its template cache has the annotation. Thus a stop of warren in the middle loses no step.
- In a rollout, two processes do the passes. Each delete request has the UID of its object, and "not found" is a success.
- With the function off, `Config.Templates` is `nil`, and the reaper does none of this (section 4.1).

Results that stay possible:

- A pod with a volume on a node that does not answer holds the delete (`policies.md`, section 7.5). When a template is in deletion for more than 10 minutes, warren writes one warning with the ID and the number of pods and volumes. Each process writes it one time for each template.
- `continueTemplateDeletes` writes that warning. The start of the 10 minutes is the time of `Templates.Deleting()` for the ID (section 7.1). The numbers are `pods` and `volumes` of this run.
- The manager keeps the mark "warning written" in the map of the hold times.
- A warren process whose watch of the ConfigMaps is broken for more than the hold time can make a volume after step 3. That volume has no policy. Warren keeps it and counts it in the log record about volumes with no policy (`policies.md`, section 11.1).

## 8. Changes

| File | Change |
|---|---|
| `internal/template/` | The new package and its tests: `Data`, `Violation`, `Entry`, `Rules`, `ParseData`, `MergeData`, `Store` with the map of own writes, and `Source` with `Conflicts` (sections 7.1 to 7.3). `Source` holds the template rules: `Rules` and `SetRules`. It has the methods `Entry`, `Entries`, `Create`, `Update`, and `MarkDeleting` for the API (section 7.3). The fixed texts of section 5.6. |
| `internal/policy/decode.go` | The key `templates` with the rules of section 4. The key `base` uses the fields of `defaults` and refuses the keys of section 4. The checks of `base` and of the merge of `defaults` and `base`. The rules for the names of the profiles, for the patterns, for `lockedEnv`, and for `defaultNetworkProfile`. |
| `internal/policy/policy.go` | `TemplateRules` and `Set.TemplateRules()`. The type `Status`. The fields `UserTemplate` and `Blocked` of `Policy`. Export `complete` as `Policy.Complete`. Export `Spec.clone` and `Spec.overlay` as `Spec.Clone` and `Spec.Overlay`: `Rules.Policy` uses them for the sequence `defaults`, `base`, template. Export the list of the reserved names and the limits of `OPEN_TERMINAL_EXECUTE_TIMEOUT` as functions that return no text. `validateEnv` gets the maximum number of variables as a parameter: 128 for a policy with `UserTemplate`, and 64 for each other policy (section 6). `Store.Lookup` and `Store.Synced`. The package comment says that a policy is a file policy or a user template. |
| `internal/backend/backend.go` | The error `ErrTemplateRules` and the type `RulesError` (section 7.5). |
| `internal/api/api.go` | The three write calls with the tables of sections 5.2 to 5.4, and the constant `maxTemplateBody`. The status call (section 5.1). The reply for a user template from `Entry.Data`, with the two output fields (section 5.5). The interface `Policies` gets `Lookup` and `Synced`. The new interface `Templates` and the field `Templates` of `Handler` (section 7.3): `Rules`, `Entry`, `Entries`, `Create`, `Update`, and `MarkDeleting`. The interface `Instances` gets `DeleteTemplate`, `TemplateObjects`, and `ObjectsWithID`, with the results of section 7.7. The status 409 for `ErrTemplateRules`. The 503 replies of section 7.3. The field `Logger` of `Handler` and the audit records of section 5.7. The package comment does not say "Templates are read-only". |
| `internal/api/api_test.go` | The test double `fakeInstances` gets the three new methods. |
| `internal/server/server_test.go` | The test of the status 403 for `POST`, `PATCH`, and `DELETE` stays. It operates with the function off, and it uses a file policy. |
| `internal/kubetest/` | A new package for tests. It has the reactors of `strictVolumes` (`internal/kube/apiserver_test.go`) in a general form, for one resource name: a new resource version at each write, and the status 409 for an old version or a wrong UID. The tests of `internal/kube` and of `internal/template` use it. |
| `internal/proxy/proxy.go`, `ws.go` | `resolveRoute` uses `Lookup` (section 7.3). The status 409 and the close code 4003 for `ErrTemplateRules`, with the kind `rules` (section 7.5). |
| `internal/kube/manager.go` | The interface `Policies` gets `Lookup` and `Synced`. `Synced`, `NotReadyReason`, and `Run` (section 7.6). `orphan`, `orphanPod`, `orphanVolume`, and `emptyVolume` (section 7.3). `start`, `startBy`, `Restart`, the second read in `createObjects`, and the field `template` of the state (section 7.5). `unbounded` and `volumeCountLocked` (section 7.4). `Config.Templates`, `deleteTemplatePass`, `DeleteTemplate`, `TemplateObjects`, and `ObjectsWithID` (section 7.7). The field `userTemplate` of the state, and the steps for the source in the starts and in the operations (section 7.3.1). |
| `internal/kube/source.go` | New. The rules for the source of an object: `ownPolicy`, `podPolicy`, `volumePolicy`, `requestPolicy`, `adoptVolume`, `volumeStaysWithTemplate`, and the refusals (section 7.3.1). |
| `internal/kube/objects.go` | The label `LabelSource` with its two values, and `templateMade` (section 7.3.1). |
| `internal/scope/scope.go` | The field `UserTemplate` of `Ref` (section 7.3.1). |
| `internal/kube/reaper.go` | `idleTimeout` and `maxLifetime` of specification 04 use `podPolicy`, and `expired` uses `volumePolicy` (sections 7.3 and 7.3.1). The case for a template in deletion in `Reap`. The function `continueTemplateDeletes` with the hold time. The warning for a delete of more than 10 minutes (section 7.7). The rule of specification 05, section 4.4, for the policies with `UserTemplate`: `reapSchedules` writes one record for all user templates, with the key `templates.base`. |
| `internal/kube/network.go` | `MissingPermissions` and `RequiredPermissions` get the parameter `templates bool` (section 7.1). `reconcileNetworkPolicies` uses `podPolicy`, and the new function `recordedNetwork` for a held template (section 7.3). |
| `internal/metrics` | No new metric. New label values: the reason `template_deleted` in `warren_sandbox_reaps_total` and `warren_volume_deletes_total`, the kind `rules` in `warren_proxy_errors_total`, and the result `rules` in `warren_sandbox_creates_total`. |
| `cmd/warren/main.go` | Read the switch at the start. Make the store and the source. Give the source to the API, the proxy, and the manager. Start `Store.Run` before `Manager.Run`. Call `Source.SetRules` at the start with the function on. `watchPolicies` compares the switch and calls `Source.SetRules` (sections 4.1, 7.2, and 7.3). Give the source to the field `Templates` of `api.Handler`. The parameter of `MissingPermissions`. The warnings for `--max-volumes` and for the development mode. The warnings of specifications 04 and 07 for the policy of `Rules.Base` (section 4). The log record of `Source.Conflicts` (section 7.1). |
| `deploy/helm/warren` | The design is specification 02, section 4.9: the value `templates.rbac`, the rule for `configmaps` in the Role, the pod annotation `warren.coderpunch.io/user-templates`, the render case RT12, and one step of the check `chart`. The pull request of phase 2 of this work makes these changes. |
| `test/e2e/policies.yaml`, `test/e2e/values.yaml` (specification 01) | The policy file gets the key `templates` of section 10.2. The values file gets `templates.rbac: true`, because the policy file is in a ConfigMap that the chart does not make (specification 02, section 4.9). |
| `test/e2e/openwebui.py`, `test/e2e/run.sh` (specification 01) | Case E5 stays with no change: the change and the delete of a file policy get the status 403 with the function on also. Case E6 changes: the list `network_profiles` has `internet` and `none`, and not `custom` (section 5.1). Case E9 applies only to a configuration with the function off. Thus this work removes E9 from the program and from the sequence of that specification. The new cases E80 to E86 of section 10.2 replace it. Step 2 of `run.sh` also deletes the ConfigMaps with the label `warren.coderpunch.io/kind=template`. |
| `test/cluster/templates.py` | New. The cluster check `templates` (section 10.1). |
| `test/cluster/run.sh` | The name `templates` in the `case` list and in the default list, after `lifetime` of specification 04 (specification 02, section 7.3). The values of the check: `--set templates.rbac=true`. Step 1 for each check also deletes the ConfigMaps with the label `warren.coderpunch.io/kind=template` in the namespace `warren-sandboxes`. |
| `test/cluster/README.md` | Section 1: one row for `templates.py`. |
| `.github/workflows/e2e.yml` (specification 01) | The key `timeout-minutes`: the check `templates` and cases E80 to E86 add time to the run. Examine the value with the rule of specification 01, section 7. This work changed the value from 120 to 150 (specification 01, section 7). |
| `docs/`, `README.md`, `CONTRIBUTING.md` | Section 12. |

## 9. Trust boundary

This work moves a trust boundary (`CONTRIBUTING.md`, section 7). Before this work, only the administrator selected the scope, the image, the variables, the limits, and the network settings of a sandbox.
With this work, each person that Open WebUI permits selects them, inside the template rules. Such a person can also delete a user template with the files of all its users.
Request data of Open WebUI becomes the content of a Kubernetes object for the first time: the ConfigMap of section 7.1.

| Threat | Protection | What stays open |
|---|---|---|
| A user selects an image that gives more privileges, or that is hostile to the other users of the template. | `allowedImages`. The default permits no image. The security settings of the pod are fixed. | The administrator must trust each image that a pattern permits. A pattern with `*` permits each new tag of a repository. A `*` after the tag also agrees with `@sha256:` and a digest. Kubernetes then pulls the image of the digest. Thus a pattern with `*` after the repository name permits each image of the repository. To permit one image, write the pattern with no `*`, or with its digest (open item O27). A `*` also agrees with `/`: the pattern `registry.example/team*` permits `registry.example/team-b/x`. The registry host of each permitted image is always exact. The parser refuses a pattern whose first part is not a registry host (section 4, open items O22 and O26). |
| A user sets a variable that changes the programs that the server loads. | The reserved names of a file policy apply. | The list protects the variables that warren sets and the start of the server. It is not a protection against the person who makes the template: the setup script operates code of that person. |
| A user puts text into a variable or a name to change a log record, a pod specification, or an error text. | Limits for the length and the characters. The `$` escape of `buildPod`. Warren does not write values of variables to its log. The fixed texts of section 5.6. | None. |
| A user requests all resources of the cluster with many templates. | `limits` apply to each template, also to a field with no value (section 6). `maxTemplates`. The limit for the sandboxes of each user. The limit for the volumes of each user counts the volumes of user templates in each scope (section 7.4). | A ResourceQuota for the sandbox namespace is the limit for the total (`threat-model.md`, section 6). With `--max-volumes` at 0, warren has no limit for all volumes. |
| The person who makes or changes a template operates code in the sandbox of each user of that template, in each scope. The methods are the setup script, the variables, and the image. That person also sets the text that the model of each user reads (the variables for the system prompt and the server data). | None in warren. `allowedImages`, the network profiles, and the fixed security settings limit the result. | Each user of a user template trusts each person who has the Write permission, also when each user has a sandbox of their own. The documentation must say so. |
| A file policy goes away while a user template has its ID. The template then gets the sandboxes and the files of the policy, or its delete removes them. | The source label of each object (section 7.3.1). An object with no label is an object of a file policy. | A person who can change the labels in the sandbox namespace can give a volume to a user template. A file policy that gets the ID of a user template gets the volumes of that template. |
| A user selects a network profile with more access than the administrator wants. | A user can select only a name of `networkProfiles`. A profile replaces the network setting of `defaults` (section 4). | The administrator must put only profiles there that each user can have. |
| A person gets the Write permission to make templates. That person then opens the files and the system data of each instance on the connection, also of the file policies. | None in warren. Open WebUI sends the ID of the instance owner (`protocol.md`, section 6.1). | Give the Write permission only to persons who can see all sandboxes of the connection. For a separate group of template makers, use a second warren installation with its own connection. |
| A person with the Write permission reads the variables of each user template. | None. The read calls return the variables of the user (section 5.5). They do not return the variables of `defaults` and `base`. | A variable of a user template is not a place for a secret (section 7.1). |
| A person makes a user template and reads the variables of `defaults.env` and `base.env` in its sandbox, also the locked variables. | None. Each process of a sandbox can read the variables of its pod (`policies.md`, section 1). | A variable of `defaults` or of `base` is not a place for a secret. A person with the Write permission can also open each instance of the connection and read its variables there. Open item O19 applies. |
| A person gives a user template the name of a file policy, or a name with characters that look the same. The users then select the wrong terminal. | None in warren. The name is only in the replies of the management API. No label, annotation, or log record has it. | Open WebUI shows the names. Warren does not compare the name with other names, and it does not refuse the Unicode format characters. Open item O24 applies. |
| A person with the Write permission stops or deletes the sandboxes of other users. The methods are a change of the network profile and the delete of a template. Warren has no limit for the rate of the write calls. | Open WebUI decides who has the Write permission. A delete call from a person who is not the owner depends on the access rules of Open WebUI (open item O3). | Each person with the Write permission is trusted with all user templates of the connection. |
| A client with the connection key deletes all templates and their volumes. | The connection key is the protection, as for the delete of an instance. | Refer to `threat-model.md`, section 4.1. |
| A template with an image or a setup script that never becomes ready. Each attempt of a user holds one place of that user for a maximum of `--start-timeout`. | The reaper stops such a pod: after 2 minutes for a start error, or with the reason `not_ready`. The limit for the sandboxes of each user. The count and the wait of specification 07, section 5.3: each such stop before the first lease in this process is a start failure. After 2 start failures, each next start of the sandbox has a wait of 5 seconds to 5 minutes. | The count is for one sandbox. Warren has no count for each template. Thus each sandbox of a template that cannot start gets 2 attempts with no wait: for the scope `user`, each user; for the scope `chat` or `model`, each new chat ID or model ID; for the shared scope, all users together. The limits for the sandboxes of each user and for all sandboxes limit the pods. Each such attempt holds one place of that user. Open item O13 applies. |

Warren adds no new mechanism against the person who has the Write permission. Open item O12 applies.

Update `threat-model.md` with these rows:

- Section 1: the rows "User of Open WebUI" and "Manager of a connection in Open WebUI" get the effects of the Write permission.
- Section 3: the assumption about write access to the sandbox namespace also names the ConfigMaps of the user templates.
- Section 4.1: a stolen connection key also permits the make and the delete of user templates, with the volumes of their sandboxes.
- Section 4.2: the sentence "The administrator selects the image and the command" changes. A user selects the image of a user template inside `allowedImages`.
- Section 4.4: the rows about the limits for the sandboxes and the volumes of a user get the rule of section 7.4.
- Sections 4.1 to 4.4, and section 5: the rows of this table.
- Section 6: the checklist gets `--max-volumes`, the ResourceQuota, `allowedImages`, the permission for `configmaps`, and the rule for the Write permission.

## 10. Tests

| Test | Package | What it shows |
|---|---|---|
| A table for each field of section 6: a valid value, each limit, and each error | `internal/template` | R4, R5 |
| The image patterns: no pattern, an exact text, `*` at each position | `internal/template` | Section 4 |
| A fuzz test of `Rules.Policy`: no panic. Each policy that it returns with no violation, or with a violation that has `Held` at `false`, passes `Policy.Validate`. | `internal/template` | Hostile input |
| `Rules.Policy` with a wrong name, and with a scope that is not one of the four values: the violation has the field `name` or `scope`, and `Held` is `true`. The policy is the policy of `Rules.Base`. A wrong name and a wrong image together give the violation of the name. | `internal/template` | Section 7.2 |
| The pod of a user template has the fixed security settings and the values of `base` | `internal/kube` | R6 |
| Each row of the tables of sections 5.2 to 5.4 | `internal/api` | R2 |
| The status call gives a JSON number for `max_cpu` | `internal/api` | R3 |
| A read immediately after a write sees the new template | `internal/template` | Section 7.2 |
| Two stores write the same template: one gets a conflict. A make call for a name that Kubernetes has gets `ErrExists`. The simulated client of client-go gives no resource version and no conflict, thus the test uses the reactors of `internal/kubetest`. | `internal/template` | Section 7.2 |
| Two writes of one template, then the informer event of the first write: a read gives the data of the second write. An event with a version of a different writer removes the item of the own writes. | `internal/template` | Section 7.2 |
| With the function off, each test of this time passes. Only the test doubles change: they get the new methods of the interfaces. | All | R1 |
| Warren refuses a user template with the ID of a file policy. A file policy that gets the ID of a user template has priority. | `internal/api`, `cmd/warren` | R9 |
| After the administrator makes `limits.memory` smaller, the store gives the status `blocked` for a template above the limit. `Manager.start` returns `backend.ErrTemplateRules` and makes no object. | `internal/template`, `internal/kube` | R5, section 7.5 |
| The start and the restart of a blocked template get the status 409 with the management text. The restart does not stop the pod. The start operation gets the status 409 also when the pod operates, and the pod continues. | `internal/api`, `internal/kube` | Section 7.5 |
| A request for a blocked template with no pod gets the status 409. A WebSocket gets the close code 4003. The text does not name the field. | `internal/server` | Section 7.5 |
| The pod of a blocked template continues through 3 runs of the reaper, and a request to it gets a lease. It stops at the idle time or at the maximum lifetime of `base`. | `internal/kube` | R12 |
| A blocked template is in the template list, and its read call gets the status 200. A change call with valid data makes it usable. | `internal/api` | Sections 5.3 and 7.3 |
| A ConfigMap with `version: 2`, with a JSON error, with a wrong type, with a wrong name, or with a scope that is not one of the four values gives a held template. The log has one error record. | `internal/template` | Section 7.2 |
| The pod and the volume of a held template continue through 3 runs of the reaper. A start returns `backend.ErrNotReady`. | `internal/kube` | R12 |
| A held template in the `internet` mode, and a sandbox on a new node: after one run of `reconcileNetworkPolicies`, the network policy of the pod of the held template refuses the address of the new node. Its other rules and its annotation do not change, and the pod has the same UID. A pod of a held template with no network policy gets none. | `internal/kube` | Section 7.3, R12 |
| `maxLifetime(pod)` with specification 04: the policy for a usable template and for a blocked template, the policy of `Rules.Base` for a held template, and `0` for an absent policy. `idleTimeout(pod)` for an absent policy gives the annotation of the pod, then the flag. | `internal/kube` | Section 7.3 |
| A request for a held template gets the status 503, and a WebSocket gets the close code 1013. The read call gets the status 503. | `internal/server`, `internal/api` | Section 7.3 |
| A manager whose template cache is not complete: `Run` does no `Reap`, `Synced` is `false`, and `NotReadyReason` has the text of section 7.6. No pod stops and no volume gets a mark. | `internal/kube` | R11 |
| After the cache is complete, the first `Reap` keeps the pods of each user template. | `internal/kube` | R11 |
| Before the cache is complete: the template list, a read of an unknown ID, and each write call get the status 503. The read of a file policy gets the status 200. | `internal/api` | Section 5.5 |
| Before the cache is complete: a request for an ID that is not a file policy gets the status 503, and a WebSocket gets the close code 1013. | `internal/server` | Section 7.3 |
| `Source.Lookup` gives each status of section 7.3. A file policy has priority. With the function off, only `usable` and `absent` occur. `ChangedAt` gives the time of the file only. | `internal/template` | Section 7.3 |
| `Source.Rules` returns `false` before the first `SetRules`. After `SetRules`, it returns the new rules, and the store makes each entry again. With no store, `SetRules` gives no error, `Entries` is empty, and `Create` returns an error. | `internal/template` | Section 7.3 |
| The status call and a make call after `SetRules` with a smaller `limits.memory`: the two use the new rules. With a `nil` field `Templates`, the status call gives the reply of this time, and the make call gets the status 403. | `internal/api` | Section 7.3 |
| A profile name that the file does not have: the template is blocked, its policy has `egress: none`, and `reconcileNetworkPolicies` stops its pods with `network_changed`. A template with the profile `none` before the removal keeps its pods. | `internal/template`, `internal/kube` | Section 7.3, O7 |
| The switch changes at a read of the file, in the two directions: the log has the error record, the template rules stay, and the file policies of the new file apply. | `cmd/warren` | Section 4.1 |
| The development mode with `enabled: true`: one warning. The make call gets the status 403. A change call for an ID that is not a file policy gets the status 404. | `cmd/warren` | Section 4.1 |
| A start with the function off and a pod of a user template: the reaper stops the pod with `no_policy` and keeps the volume. | `internal/kube` | Section 4.1 |
| A `null` limit with a default above `limits`: the policy has the value of `limits`. A request of `defaults` above the limit becomes equal to the limit. | `internal/template` | Section 6, O9 |
| A property test: for each data and each valid rules value, no limit and no storage size of the policy of `Rules.Policy` is more than `limits`. | `internal/template` | R5 |
| A profile replaces `defaults.network`: the policy has no `allow` list and no `dns` value of `defaults`. A profile with no `egress` key gives `internet`. | `internal/template` | Section 4 |
| The parser refuses `base.image`, `base.network`, `base.resources.limits`, `base.storage.type`, a wrong profile name, and a `defaultNetworkProfile` that is not a name. It examines the key with `enabled: false` also. | `internal/policy` | Section 4, O10 |
| A user template of each scope: the storage type is the default of the scope. A `chat` template makes no volume. | `internal/template`, `internal/kube` | Section 4 |
| The volume limit of a user counts the volumes of user templates of the scopes `user` and shared. It does not count these scopes for a file policy. | `internal/kube` | Section 7.4, O11 |
| With the function on and `--max-volumes` at 0, the start writes the warning. | `cmd/warren` | Section 7.4 |
| The read of a user template gives only the variables of the user, `null` for a field with no value, and the name of the profile. No variable of `defaults` or `base` is in the reply. | `internal/api` | R13 |
| Each error reply of sections 5.2 to 5.4: the `detail` is a text of section 5.6. A request with a marker text in each field gives no reply and no log record with that text. | `internal/api`, `internal/template` | R14 |
| A write that Kubernetes refuses gets the status 502 with the fixed text. The text of Kubernetes is only in the log. | `internal/api` | R14 |
| `ParseData` accepts `cpu_limit` as a string and as a number. `MergeData` keeps a field that is not in the body and sets `null` for a field with the value `null`. | `internal/template` | Sections 5.3 and 6, O2 |
| A make call with an ID that is not a UUID in lower-case letters gets the status 422. A make call with the ID of a template in deletion gets the status 409. | `internal/api` | Section 5.2 |
| A change of the scope while a pod, a volume, an object in deletion, or a start in progress exists gets the status 409. Objects with the label of a previous scope count. | `internal/api`, `internal/kube` | Section 5.3 |
| `createObjects` reads the policy again: a template that goes into deletion, becomes blocked, or changes its scope during a start leaves no pod and no volume. | `internal/kube` | Section 7.5 |
| The delete of a template: its pods and volumes go away, also those with the label of a different scope. An open WebSocket gets the code 1012. The volume delete delay does not apply. | `internal/kube` | R10 |
| A delete with a pod that does not go away: the call returns after its time with `"deleted": false, "pending": true`. A reaper run does not wait. | `internal/api`, `internal/kube` | Sections 5.4 and 7.7 |
| The reaper deletes the ConfigMap only after the hold time, with a count of 0, and after a list from the API server with no object. An object that the cache does not have stops the delete of the ConfigMap. | `internal/kube` | Section 7.7 |
| A new manager completes a delete that stopped after step 1. Two managers do the passes at the same time with no error. | `internal/kube` | R10 |
| A second delete call for a template in deletion does step 2 again. A delete call after step 3 gets the status 404. | `internal/api` | Section 5.4 |
| A delete of a template with 2 pods, 1 volume, and 1 start in progress: `TemplateObjects` gives 2, 1, and 1. The record `template delete started` has `pods` 2 and `volumes` 1. A second delete call writes no such record. A call that ends with only a start in progress replies `"deleted": false`. | `internal/api`, `internal/kube` | Sections 5.7 and 7.7 |
| `Store.Deleting` gives the time of the annotation for each ID. For a value that is not a time, it gives the time when the store saw the annotation first. | `internal/template` | Section 7.1 |
| A template in deletion for more than 10 minutes, by the time of `Deleting`: `continueTemplateDeletes` writes one warning with the ID, `pods`, and `volumes`. The next run writes no second warning. | `internal/kube` | Section 7.7 |
| `MissingPermissions` with `templates` at `true` names each absent verb of `configmaps`. With `false`, the list is the list of this time. | `internal/kube` | Section 7.1 |
| The metric labels of section 8 have their new values after a refused start and after a delete of a template. | `internal/kube`, `internal/server` | Section 8 |
| The field table has these limit cases. Name: 128 bytes, 129 bytes, 100 characters with more than 128 bytes, and a space at the end. `cpu_limit`: `0.001`, `0.0004`, `0.0005`, `1e-3`, `01`, and the JSON number `0.5`. Size: `512`, `1e9`, and `1500m`. | `internal/template` | Section 6 |
| The limit cases of `env`: 64 and 65 variables, and 32 KiB and 32 KiB plus 1 byte. Also a value of 16 KiB, a value of 16 KiB plus 1 byte, and a value with a NUL character. | `internal/template` | Section 6 |
| A template with 64 variables, and 64 names in `defaults.env` and `base.env`: the policy has 128 variables and passes `Policy.Validate`. A file policy with 65 variables is not valid. | `internal/template`, `internal/policy` | Section 6 |
| The priority of the variables: the pod has the value of the template for a name of `defaults.env`. It has each variable of `defaults.env` and of `base.env` that the template does not set. | `internal/template`, `internal/kube` | Sections 4 and 6 |
| A name of `base.env`, a name of `lockedEnv`, and each name of `reservedEnv` in a make call and in a change call give the status 422. The `detail` has the name and no value. The test reads the map `reservedEnv`. | `internal/template`, `internal/api` | Sections 4 and 6 |
| A ConfigMap that a person made with `kubectl`, with a reserved name or a name of `base.env`: the template is blocked, a start returns `backend.ErrTemplateRules`, and no pod exists. | `internal/template`, `internal/kube` | R5 |
| A value with the text `$(OPEN_TERMINAL_API_KEY)` from a user template and from `base.env`: the pod has the text with `$$`. | `internal/kube` | Section 9 |
| A refused name of a variable with 60 KiB is in no reply, in no log record, and in no audit record. | `internal/api`, `internal/template` | R14 |
| A reserved name of 64 bytes is in the `detail`. A locked name of 65 bytes is not: the `detail` has the words `a variable`. The management text of a blocked start with a name of 64 bytes, and each other text of section 5.6, has a maximum of 256 bytes. | `internal/api`, `internal/template` | R14 |
| `POST`, `PATCH`, and `DELETE` of a template with the header `X-User-Id`, `X-Session-Id`, or a header that starts with `X-Terminal-` get the status 403 and write nothing. A path with an encoded character gets the status 404. | `internal/api` | Section 5 |
| The same three calls with no key, and with a wrong key, get the status 401 and write nothing. | `internal/server` | Section 5 |
| A make call and a change call with `idle_timeout_minutes: 0` and `max_lifetime_minutes: 0` get the status 200. The ConfigMap does not have the two fields. The reply has the values of `base`, and the policy has the two times of `base`. | `internal/api`, `internal/template` | Sections 5.5 and 6 |
| The list, the read of one template, and the success replies of the write calls have the two output fields for a user template. `cpu_limit` `0.50` comes back as the string `0.50`, and the pod has the CPU limit `500m`. | `internal/api`, `internal/kube` | Section 5.5 |
| The status call with the function on: each of the five fields has the value of section 5.1. An empty `allowedImages` gives the empty string. `network_profiles` does not have `custom`. With the function off, the reply is the reply of this time. | `internal/api` | R3 |
| An image with an empty `allowedImages`, and an image that agrees with no pattern, give the two texts of section 5.6. | `internal/template` | Section 5.6 |
| After the template cache is complete, the read calls and `Lookup` send no request to Kubernetes. The test uses a client that fails each request. | `internal/template`, `internal/api` | R8 |
| A make call with an ID that a pod or a volume has in its label gets the status 409 with the text of section 5.6. It makes no ConfigMap. After the objects are gone, the same call is successful. | `internal/api`, `internal/kube` | R16 |
| A ConfigMap with the ID of a file policy: `Lookup` gives the file policy, `Conflicts` has the ID, and the log has the error record. With the annotation `deleting` on it, `continueTemplateDeletes` deletes no pod and no volume. | `internal/template`, `internal/kube`, `cmd/warren` | Sections 7.1 and 7.7 |
| A file policy goes away, or gets a new ID, while a ConfigMap has its ID. The ConfigMap is usable, blocked, held, or in deletion. After many runs, also after the delete delay, the retention time, and the schedule of the template: the pod stopped with `no_policy`, its network policy got no permission, the volumes stay with no mark, and the delete of the template ended. A volume with no source label also stays. | `internal/kube` | Section 7.3.1 |
| Each request and each operation of a user template for the sandbox of a previous file policy gets its error. The pod and the volume do not change. The log has one warning in 10 minutes. | `internal/kube` | Section 7.3.1 |
| A file policy starts on a volume of a user template: the source is `file` before the pod exists, and a later delete of the template keeps the volume. A volume that the file policy did not use goes away. | `internal/kube` | Section 7.3.1 |
| The patch of the source gets a conflict, or fails. A delete request of the user template gets a conflict with that patch. The policy changes its source in the middle of a start or of a reset. | `internal/kube` | Section 7.3.1 |
| The volume cache is late, or a second process with a different policy file uses the volume in the middle of a start: the user template gets no lease on a volume with the source `file`. | `internal/kube` | Section 7.3.1 |
| A start of a user template fails while Kubernetes writes its new volume: the volume goes away. | `internal/kube` | Section 7.3.1 |
| The delete call of a template does not stop a pod with the source `file`. | `internal/kube` | Sections 7.3.1 and 7.7 |
| The make call counts the objects of a file policy with the ID. The change of the scope does not. The API and the proxy give the source of the policy to the backend. | `internal/api`, `internal/server` | Sections 5.2, 5.3, and 7.3.1 |
| A ConfigMap with the label and a name that gives no valid ID: the store ignores it and writes one log record. An annotation `deleting` with a value that is not a time puts the template in deletion. | `internal/template` | Section 7.1 |
| Each write call writes its audit record of section 5.7. No record has the name of the template, the text of the image, or a value of a variable. | `internal/api`, `internal/kube` | R15 |
| The parser refuses each of these profiles: the name `custom`, a profile `internet` with `egress: none`, and 33 profiles. It refuses each of these patterns: a `*` before the first `/`, no `/`, a character that an image reference cannot have, and a first part that is not a registry host (`registry/terminals/*`, `myorg/app:*`, `Localhost/x/*`). It accepts `localhost/x/*`, `registry:5000/x/*`, `docker.io/org/*`, and `registry.example.com/t/*`. The error text for a first part that is not a registry host names that part and the form `docker.io/<namespace>/<name>`. | `internal/policy` | Section 4, O22, O26 |
| The parser refuses each of these: a reserved name in `base.env`, 65 names in the merge of `defaults.env` and `base.env`, and a file with the key `templates` and no policy. It also refuses a file with `templates`, `egress: none` in `defaults.network`, and no `defaultNetworkProfile`. | `internal/policy` | Section 4, O17, O18 |
| A body of 256 KiB plus 1 byte gets the status 400. A body of 100 KiB whose variables have 32 KiB after the JSON escapes is successful. | `internal/api` | Section 5 |
| `warnShortLifetime` writes its record for `base` when `base.maxLifetime` is less than `base.idleTimeout`. The field `policy` of the record has the value `templates.base`. A change of a template writes no such record. | `cmd/warren` | Section 4 |
| The start command of a user template is `base.command`, then `defaults.command`, then the default command. | `internal/template` | Section 4 |
| With specification 05 and a schedule in `base`, the reset applies to a usable template and to a blocked template. It stops the pod, deletes the volume, and makes the empty volume with the storage size of the policy. The sandbox stays in the instance list. | `internal/kube` | Section 7.3, O16 |
| With specification 05: for a held template and for a template in deletion, the reaper applies no rule of the schedule, and it does not remove the mark. | `internal/kube` | Section 7.3 |
| With specification 05 and a schedule in `base`: 3 user templates give one warning `a schedule clears the files of sandboxes. If this is not correct, change the policy file.` after a start and after a change of the policy file. Its field `policy` is `templates.base`, and `sandboxes` is the sum for all user templates. | `internal/kube` | Specification 05, section 4.4 |
| Render case RT12 of specification 02 | `deploy/helm/warren` | Section 7.1 |
| The cluster check `templates` | `test/cluster`, section 10.1 | The function on a cluster |
| Cases E80 to E86 of the end-to-end test | `test/e2e`, section 10.2 | R2 and R10 with the real client |
| The constants `RESTART_TEXT`, `MAX_LIFETIME_TEXT`, and `TEMPLATE_DELETED_TEXT` of `test/e2e/openwebui.py` are the texts that warren sends: the restart text of `internal/proxy/ws.go`, and `causeText` for `max_lifetime` and `template_deleted`. The tests read the file `test/e2e/openwebui.py`. | `internal/proxy`, `internal/kube` | Section 10.2 |

The tests of the proxy in this table are in `internal/server`. They send each request through the complete handler, with the proxy of `internal/proxy`.

### 10.1 The cluster check `templates`

The program `test/cluster/templates.py` is a new check. The rules of specification 02, section 7.3, apply to it.

- `run.sh` does the check with the base values and `--set templates.rbac=true`. The policy file of the checks is in a ConfigMap that the chart does not make (specification 02, section 4.9).
- The file `policies.yaml` keeps its five policies. The check adds the key `templates` of the text below to the ConfigMap `warren-test-policies` with `kubectl patch`, as `isolation.py` does.
- Then the check starts warren again, because warren reads the switch only at its start (section 4.1).
- Each other check operates with the function off. Thus the template list of `lifecycle.py` keeps its five items, and these checks prove R1 on a cluster.
- `run.sh` makes the ConfigMap `warren-test-policies` again from `policies.yaml` before each check. Thus the next check has the function off.
- `run.sh` deletes the ConfigMaps of the user templates before each check (section 8). A template of a run that failed does not stay.
- The check uses the user `frank` and template IDs that it makes as UUIDs. No other check uses that user.
- The check calls warren from the host with the connection key, as `lifecycle.py` does. It uses the package `websockets`.

```yaml
templates:
  enabled: true
  maxTemplates: 3
  limits: {cpu: 1, memory: 1Gi, storage: 1Gi}
  allowedImages:
    - "ghcr.io/open-webui/open-terminal:0.18.1-openshift"
```

The image of `allowedImages` is the image with the tag `openshift` that `run.sh` puts into the node. The default command of warren is correct for it (`isolation.md`, section 2.1).

| Step | Action | Result |
|---|---|---|
| 1 | Add the key `templates` to the ConfigMap. Start warren again. Read the status call. | Warren is ready. The reply has `max_cpu` 1, `max_memory` `1Gi`, and `network_profiles` with `internet` and `none`. The template list has the five policies of `policies.yaml`. If not, the check stops. |
| 2 | Send the make call with a new UUID. The data has the name `check`, the scope `user`, `memory_limit` `512Mi`, the image of the text above, and the variables `OPEN_TERMINAL_SETUP_SCRIPT` and `OPEN_TERMINAL_START_DIR`. The script writes the file `setup-ran` into the home directory. The start directory is `/home/user/work`. | Status 200. The ConfigMap `warren-template-<id>` exists. The template list has 6 items. The read of the template has the two output fields. The log has the record `template created`. |
| 3 | Send the make call again with the same ID. Send it with the ID `Not-A-UUID`. Send it with a new UUID and `memory_limit` `2Gi`. Send it with a new UUID and the variable `OPEN_TERMINAL_API_KEY`. | The statuses are 409, 422, 422, and 422. The `detail` of the last two starts with `memory_limit: ` and `env: `. The template list has 6 items. |
| 4 | Send the make call of step 2 with a new UUID and the header `X-User-Id`. Send it with no key. | The statuses are 403 and 401. The template list has 6 items. |
| 5 | `frank` sends `GET /files/cwd` to the template. Then he lists the home directory. | Status 200. One pod has the label with the template ID. Its memory limit is `512Mi`. The file `setup-ran` exists. Record the working directory of the reply. |
| 6 | `frank` opens a terminal WebSocket. Start warren again with `kubectl rollout restart`. | The WebSocket gets the close code 1012. The pod of the template has the same UID after warren is ready (R11). |
| 7 | Send the change call with `memory_limit` `1Gi`. Send the change call with the scope `chat`. | The statuses are 200 and 409. The read of the template has `1Gi` and the scope `user`. The pod has the same UID. |
| 8 | Make `limits.memory` `512Mi` in the ConfigMap of the policy file. Wait until the start operation for `frank` gets the status 409, for a maximum of 200 seconds. In the wait, `frank` sends `GET /files/cwd` each 20 seconds. | Each request of `frank` gets the status 200. The template list has the template. The pod has the same UID (R12). |
| 9 | Send the stop operation for `frank`. Then `frank` sends `GET /files/cwd`. | The stop operation gets the status 200. The pod stops in a maximum of 120 seconds. The log has the audit record `sandbox deleted` of the template with the reason `api`, because the idle time also stops a pod. The request gets the status 409 with the user text of section 5.6. No pod starts in the next 10 seconds. |
| 10 | Send the change call with `memory_limit` `512Mi`. Then `frank` sends `GET /files/cwd`. | The statuses are 200 and 200. A new pod exists, and the file `setup-ran` exists. |
| 11 | `frank` opens a terminal WebSocket. Send the delete call. | The reply has the status 200 and `"deleted": true`. The WebSocket gets the close code 1012 and the text "The terminal stops: a person deleted it". |
| 12 | Wait for a maximum of 240 seconds. | No pod, no volume, and no ConfigMap has the ID. The metric `warren_volume_deletes_total{reason="template_deleted"}` has the value 1. The log of the warren pod of this time has the records `template changed`, `template delete started`, and `template deleted`. |
| 13 | Send the delete call again. Send the delete call for the policy `personal`. | The statuses are 404 and 403. The policy `personal` is in the template list. |
| 14 | Make a template with a second UUID. `frank` sends a request to it. Add a file policy with that UUID to the policy file, and send requests until the pod has the source `file`. `frank` writes a file. Remove the policy, and send requests until the status is 502. Delete the template, and wait until its ConfigMap goes away. Add the policy again. `frank` reads the file (section 7.3.1). | The pod of the template and the pod of the policy each stop with the reason `no_policy`. The volume has the source `template`, and then `file`. It has the same UID in the complete step, also after the delete of the template. The file is there at the end. |

- Step 5 gets the fact of open item O23 for the default image and the default command of warren. If the file `setup-ran` does not exist, the step prints `FAIL`.
- Step 12 waits for the hold time of 2 minutes and for one more run of the reaper (section 7.7).
- Step 8 changes the template rules with no new start of warren (section 4.1). Warren reads the file again in a maximum of 200 seconds, as in the other checks.
- The requests of step 8 keep the sandbox in use. The idle time of the base values is 90 seconds, and it must not stop the pod in the wait.
- Step 2 reads the record `template created` before step 6 starts a new warren pod. The log of the new pod does not have it.
- The check takes approximately 15 minutes. The longest waits are the two new starts of warren, step 8 (a maximum of 200 seconds), step 12 (a maximum of 240 seconds), and step 14 (three reads of the policy file and one hold time). This time is an estimate.

### 10.2 The end-to-end cases

The cases are cases of specification 01, and the rules of its section 5 apply.

- The account is `admin`. No test user has the Write permission on the connection (specification 01, section 4.2). Cases E80 to E86 use that account for each write call.
- The test program sends requests only to Open WebUI. Thus it can cause only the rows of sections 5.2 to 5.4 that the table below has.
- Open WebUI makes the ID and the JSON body of a call. The test program cannot cause the rows for a wrong body, a wrong ID, an ID that exists, the maximum number, and a refusal of Kubernetes. These rows have their tests in `internal/api` and in the cluster check.
- The file `test/e2e/policies.yaml` gets the key `templates` with `enabled: true`, `limits: {cpu: 1, memory: 1Gi, storage: 1Gi}`, and the sandbox image of the test in `allowedImages`.
- The cases come after E5 in row 8 of the sequence of specification 01, section 5.8, in the order of their numbers.

| Case | Action | Result |
|---|---|---|
| E80 | `admin` makes a terminal through Open WebUI: the name `e2e-user`, the scope `user`, the memory limit `512Mi`, and the image of `allowedImages`. | The log has `POST /api/v1/terminals/templates` with the status 200. The ConfigMap `warren-template-<id>` exists. The ID has the form of section 5.2. The terminal list of `admin` has the terminal. Open WebUI replies with a status from 200 to 299. Record that status. The source predicts 201 (`protocol.md`, section 4.6.1). Value of 2026-12-25: 201. |
| E81 | `admin` shares the terminal with `alice`, as in E4. `alice` sends `GET files/cwd` to it. | Status 200. One pod has the label with the template ID, and its memory limit is `512Mi`. The log has the context `user:<id of alice>`. |
| E82 | `admin` changes the memory limit to `1Gi`. Then `admin` restarts the instance of `alice`. | The log has the `PATCH` call with the status 200. The pod of `alice` has the same UID before the restart. The new pod has the memory limit `1Gi`. |
| E83 | `admin` changes the memory limit to `64Gi`. | The log has the `PATCH` call with the status 422. The terminal keeps `1Gi`. Record the status and the body that Open WebUI replies, and if the body has the `detail` text of warren. Value of 2026-12-25: 422 with "memory_limit: the value must be from 16Mi to 1Gi", the `detail` text of warren. |
| E84 | `admin` changes the scope to `chat` while the pod of `alice` exists. | If the call comes to warren, the log has it with the status 409, and the terminal keeps the scope `user`. If no call comes to warren, record that fact. Record the status and the body that Open WebUI replies. Value of 2026-12-25: the call comes to warren, and the reply is 409 with "The scope cannot change while the terminal has instances. Delete the instances first." |
| E85 | `admin` makes a second terminal with the image `e2e.invalid/not-permitted:1`. | If the call comes to warren, the log has the `POST` call with the status 422, and no second ConfigMap exists. Record the status and the body that Open WebUI replies. Value of 2026-12-25: the call comes to warren, and the reply is 422 with "image: the server does not permit this image". |
| E86 | `alice` opens a terminal WebSocket in the terminal of E80, as in E20. `admin` deletes the terminal. | The log has the `DELETE` call with the status 200. The client gets the close code 1012. The text that the client gets agrees with the answer to Q8 (specification 01, case E24). If the client of E24 got the text of warren, the text is "The terminal stops: a person deleted it" (specification 04, section 3.7.7). If not, the text is the text of E24: an empty text, or a text of Open WebUI. The source of Open WebUI 0.13.4 predicts no text at the client (specification 01, open item O16). Record the code and the text. Value of 2026-12-25: 1012 with an empty text. In 240 seconds, no pod, no volume, and no ConfigMap has the ID. The terminal lists of `admin` and of `alice` do not have the terminal. |

- A result with the word "Record" has the rule of specification 01, section 5.
- The test program applies the answer to Q8 with the function `q8_close` of `test/e2e/openwebui.py` (case E86).
- With the user template, `alice` has one more sandbox at one time. The value `limits.maxSandboxesPerUser` of `test/e2e/values.yaml` is 10, and it stays sufficient.
- Cases E80 to E86 take approximately 10 minutes. Case E86 waits a maximum of 120 seconds for the close of the WebSocket, and a maximum of 240 seconds for the delete. This time is an estimate.

## 11. Phases

| Phase | Content | Result |
|---|---|---|
| 1 | The key `templates`, the package `internal/template` with no store, and the status call. `Source` has only the field `File` and the methods `Rules` and `SetRules` (section 7.3). `api.Templates` has only `Rules`. | An administrator sees the limits in Open WebUI. No write is possible. |
| 2 | The store, the other parts of the source, and the read calls. The permission and the chart part (section 7.1). The states of section 7.3 in the manager, the reaper, the proxy, and the API. The refused start (section 7.5). The readiness (section 7.6). The volume count (section 7.4). | Warren shows and starts a template that a person made with `kubectl`. A start of warren stops no sandbox of a template. |
| 3 | The write calls and the delete (sections 5.2 to 5.4, and 7.7) | The complete function. |
| 4 | The cluster check, the end-to-end cases, and the documents. The read of the Open WebUI source code for the second and the third fact of open item O3. | The release. |

Each phase is one pull request, and each one keeps R1.
The work starts after `protocol.md` has the answers to Q1, Q2, and Q7 of specification 01 (`docs/specs/README.md`, section 1).
Phase 3 starts after `protocol.md`, section 4.6, has the facts of open item O2.
Each pull request changes the documents of section 12 that describe its part.

## 12. Documentation

- New document `docs/templates.md`: the template rules, the fields, and the states of a template (section 7.3).
- `docs/templates.md` also has the warnings of section 9. The first one is the warning about the Write permission.
- `docs/templates.md` also has these procedures: the switch needs a new start of warren (section 4.1), the cleanup after the function is off (section 4.1), and the repair of a held template.
- The repair of a held template has two methods: correct the key `template.json` with `kubectl edit`, or write the annotation `warren.coderpunch.io/deleting` with `kubectl annotate`. The reaper then does steps 2 and 3 of section 5.4 (section 7.7). With the text of sections 5.4 and 5.5, Open WebUI 0.13.4 cannot send the delete call for a held template. Thus the procedure gives the delete with `kubectl` (open item O25).
- `docs/templates.md` also has the procedure for the 409 reply of R16: an administrator deletes the pods and the volumes that have the label with the ID.
- `docs/templates.md` also has the procedures for a file policy and a user template with the same ID (one for a template that is necessary, and one for a template that is not), and the command that adds the source label to the volumes of a development version (section 7.3.1).
- `docs/templates.md` tells the administrator these rules: the times and the schedule of `defaults` and `base` (section 4, open item O15), and the readers of the variables (section 7.1).
- `docs/templates.md` has the list of the names that a user template cannot set, with the cause for each name (section 6). It names the variables that the public documentation recommends and that warren refuses.
- `docs/templates.md` has the facts about the setup script (section 6). The script operates at each start, before the sandbox is ready. A long script can cause a start that fails.
- `docs/templates.md` has the warning about the image patterns (section 9). It tells the administrator not to give a file policy an ID in the form of a UUID (section 7.1).
- The root `README.md`: the table of the documents gets a row for `docs/templates.md`.
- `CONTRIBUTING.md`, section 6, rule 4: the list of the objects that keep the state also has ConfigMaps and PersistentVolumeClaims.
- `protocol.md`, section 4.6: the facts of open item O2, with the source file and the line. The replies of the write calls of sections 5.2 to 5.4.
- `protocol.md`, section 4.6: the second and the third fact of open item O3, with the source file and the line. The work of this specification reads the source and records them in phase 4.
- `protocol.md`, section 9.5, paragraph "Change of decision 6": remove the sentence "The code does not have these calls at this time." Change the words "The replies of the code at this time" to "The replies with the function off". The table of the replies stays. Put a reference to `docs/templates.md` in place of the reference to this specification.
- `open-terminal-api.md`: the facts of open item O23 about `OPEN_TERMINAL_START_DIR` and `OPEN_TERMINAL_SETUP_SCRIPT`, with the source file and the line. Section 8.4: the variable `OPEN_TERMINAL_LOG_DIR` of the public settings page (section 6).
- `feature-parity.md`, sections 6, 7, 9, 10, and 13: some notes have the words "Not in the code at this time" for a part of this work. Remove those words from each such note. Write the sentence about a user template in the present tense.
- `feature-parity.md`, section 7: the sentence "A template is part of the warren configuration, thus Open WebUI cannot delete it" applies only to a file policy. Say so.
- `feature-parity.md`, section 9: the rows "Network profile" and "Environment variables as raw strings" get the rule for a user template (sections 5.1 and 5.5). The row about the user interface has the plan value "v1" and no mark.
- `feature-parity.md`, section 10: record the difference that an empty image list permits no image. Section 13: the row "Template API" does not say "templates are read-only". Record the delete reply of section 5.4.
- `feature-parity.md`, section 11: the row about the API key variable. The orchestrator removes the variable, and warren refuses a user template that has it, with the status 422 (section 6). The row about the template variables gets the rule of `defaults.env` and `base.env` (section 4).
- `policies.md`, section 1: there are two types of policies.
- `policies.md`, sections 3 and 4: the key `templates` at the top level of the file, and the reference to `docs/templates.md`. Section 4.1: the values of `defaults` also apply to each user template (section 4).
- `policies.md`, section 7.1: the list of the conditions for a volume delete gets the delete of a user template. The volume delete delay does not apply to it (section 5.4).
- `policies.md`, section 7.4: the volume limit of a user counts the volumes of user templates in each scope.
- `policies.md`, section 8: the reserved names also apply to a user template. The names of `base.env` and of `base.lockedEnv` are more names that a user template cannot set.
- `policies.md`, section 11: the switch `templates.enabled` applies only at a start. The other keys of `templates` apply at a read of the file. One row for a change of the template rules (sections 7.2 and 7.5).
- `policies.md`, section 11.1: the rule "the removal of a policy does not delete data" is the rule for a file policy. The delete of a user template deletes its volumes (R10).
- `policies.md`, section 12: the ConfigMap, its labels, its annotation, and the permission.
- `policies.md`, section 13: the new label values of the metrics (section 8), also the reason `template_deleted` in the lists of the reasons. The audit records of section 5.7.
- `policies.md`, section 14.2: a user template shows the name of its network profile. A file policy shows `internet`, `none`, or `custom` (section 5.1).
- `isolation.md`, section 7: the stop reason `template_deleted`. Section 9: the permission for `configmaps`, and the rule that the sandbox namespace has no other ConfigMap (section 7.1).
- `threat-model.md`: the list at the end of section 9 of this document.
- `test/cluster/README.md`: the row for the check `templates` (section 8).
- `docs/install.md` (specification 02): the value `templates.rbac`, and the new start of warren after a change of the switch.
- `docs/install.md`, the removal procedure: the ConfigMaps of the user templates stay in the sandbox namespace after `helm uninstall` (specification 02, section 4.3). The procedure gets the command that deletes them.
- `docs/install.md`, the part "Return to a previous version": a version of warren before this work refuses the policy key `templates`, and it does not read the ConfigMaps of the user templates. The administrator removes the key from the policy file before the rollback (specification 02, section 8.1).

## 13. Open items

| No. | Item |
|---|---|
| O1 | Decided on 2026-11-28: the delete of a user template stops its sandboxes and deletes their volumes (R10). The public documentation says the same for the orchestrator. For a file policy, warren keeps the opposite rule (`policies.md`, section 11.1), because a change of a file can be an error. |
| O2 | Facts to get from the Open WebUI source code. They are question Q7 of specification 01: a read of the source, and not a test case. (a) The JSON type of `cpu_limit` in the request: text or number. (b) If the `PATCH` body has all fields or only the changed fields. (c) The status values for which the user interface shows the `detail`. (d) The text form of the template ID. The work of specification 01 records the answers in `protocol.md`, section 4.6. Phase 3 does not start before that. The design accepts the two possible answers of (a) and of (b) (sections 5.3 and 6). For (c), an answer that omits a status of section 5 changes only the text that a person sees. For (d), an ID in a different form changes the rule of section 5.2 and the name of the ConfigMap. Answered on 2026-12-04 from the source code of Open WebUI 0.13.4 (`src/lib/components/chat/UserTerminalsModal.svelte:4`, `:80`, `:110-112`, `:206-239`, `src/lib/apis/terminal/index.ts:851-864`, `routers/templates.py:25-28`, `:82-106`, `utils/terminals.py:61-69`, `package.json:165`). See `protocol.md`, section 4.6.1. (a) The dialog sends a JSON string or `null`. The backend does not examine `data`, thus a different client can send a number. Section 6 keeps the two forms. (b) The dialog sends all eight fields, with `null` for an empty field. Section 5.3 gives the correct result. (c) The user interface shows `detail` for each status that is not from 200 to 299, when `detail` is a JSON string. Each text of section 5.6 is shown. (d) Open WebUI always sends a lower-case UUID in groups of 8, 4, 4, 4, and 12. The rule of section 5.2 and the name of the ConfigMap of section 7.1 stay. One more fact: a read reply must give `name`, `image`, `cpu_limit`, `memory_limit`, `storage`, and `network_profile` as JSON strings or `null` (section 6). Phase 3 can start. Open item O25 records a conflict that the facts show. Phase 3 is implemented with these answers (2026-12-05). |
| O3 | Three facts to get. The first fact comes from specification 01, questions Q1 and Q2 (its cases E3, E4, and E8): how Open WebUI gives access to a template that it did not make. The second fact: which template calls and instance calls Open WebUI permits to a person with the Write permission for a template of a different person (section 9). The third fact: which accounts get the variables of `data.env` from Open WebUI, in its terminal list and in its read of one terminal (section 7.1). No question of specification 01 gives the second and the third fact. They are a read of the Open WebUI source code, which is a permitted source (`CONTRIBUTING.md`, section 1): the code of the template calls, of the instance calls, and of the terminal list. `protocol.md`, section 4.6, gives the source files of these calls. The work of this specification does the read in phase 4 (section 11). It records the answers in `protocol.md`, section 4.6, with the source file and the line (section 12). The answers do not change the design. They change the warnings of `docs/templates.md`. Second and third fact answered on 2026-12-05 from the source code of Open WebUI 0.13.4 (`routers/templates.py:86-89`, `:97-118`, `:121-145`, `:169-176`, `:194-204`, `routers/terminals.py:282-290`, `utils/terminals.py:140-148`, `:164`, `:173-197`). See `protocol.md`, section 4.6. The second fact: Open WebUI keeps no owner of a template. Each template call and each instance call examines only the write access on the connection. Thus a person with the Write permission can read, change, delete, and share each template of the connection, and send each instance operation for each user (section 9). A person with only the Read permission can do none of these calls. The third fact: only an account with write access on the connection gets `data.env` from Open WebUI, in the read of one template and in the replies of the make call and of the change call. The terminal list has no `env`. `docs/templates.md`, section 1, has the warnings with these facts. The first fact has only the source prediction of `protocol.md`, sections 3.3 and 9.5. Cases E3, E4, and E8 of specification 01 give the answer at the first run of `e2e.yml`. |
| O4 | Decided on 2026-11-28: warren supports the four scopes for a user template. The default of `scopes` does not have `model`. An administrator adds it to permit it (section 4). |
| O5 | Decided on 2026-11-28: a template that does not agree with the rules of this time stays in the list and cannot start. The pods that operate continue (sections 7.2, 7.3, and 7.5). Open item O7 is about one exception. |
| O6 | Decided on 2026-11-28: a user template can set only an image that agrees with a pattern of `allowedImages`. An empty list permits no image (section 4). |
| O7 | Decided on 2026-12-04 (the recommended option): the pods of a template whose network profile name is no longer in `networkProfiles`. Option (a): the template gets the setting `egress: none`, and the network rule of `policies.md`, section 11, stops its pods with `network_changed`. Consequence: a removed profile stops open terminals, as a removed permission of a file policy does. Option (b): the pods keep their last network policy until they stop for a different cause. Consequence: a pod keeps network access that the administrator removed, for a maximum of its lifetime. Recommendation: option (a), because the removal of a profile is a removal of network permissions, and warren must not keep a permission that the file removed. The text of sections 7.2 and 7.3 uses option (a). |
| O8 | Decided on 2026-12-04 (the recommended option): a change of the switch `templates.enabled` in a file that warren reads again. This is the same decision as open item O9 of specification 02. Option (a): warren reads the switch only at its start, and a different value at a read gives an error record and no effect. Consequence: a change of the switch needs a new start of warren, which closes the open terminals one time. Option (b): warren always makes the store, and it examines the permission at each read. Consequence: no new start, but warren needs rules for a permission that is absent while it operates, and for sandboxes that lose their policy at a read. Recommendation: option (a), because the function and the permission change together, and an error in the file cannot stop the sandboxes of all user templates. The text of sections 4.1 and 7.1 uses option (a). |
| O9 | Decided on 2026-12-04 (the recommended option): a field with no value when the default of `defaults` is more than the maximum of `limits`. Option (a): warren lowers the value to the maximum. Consequence: a template with no value can get less than the default of a file policy, and the file needs no change. Option (b): the parser refuses a file whose defaults are more than `limits`. Consequence: an administrator who makes a limit smaller must change `defaults` in the same step, or warren keeps the old file. Recommendation: option (a), because the status call then always tells the truth, and a file that is valid at this time stays valid. The text of section 6 uses option (a). |
| O10 | Decided on 2026-12-04 (the recommended option): the storage type of a user template. Option (a): `base.storage.type` is permitted and applies to all scopes. Consequence: `persistent` gives a volume for each chat of each template, and `ephemeral` loses the files of the scope `user`. Option (b): the key is not permitted, and the storage type is the default of the scope. Consequence: a user template of the scope `chat` or `model` never keeps its files. Recommendation: option (b), because it is the rule of `defaults`, and each scope gets the type that it has in a file policy with no storage key. The text of sections 4 and 6 uses option (b). |
| O11 | Decided on 2026-12-04 (the recommended option): the volume limit of a user for user templates. Option (a): the volumes of user templates count for the limit of a user in each scope. Consequence: a user at the limit cannot start a new template of the scope `user` before an administrator deletes a volume. Option (b): the count stays as it is, and the document only gives a warning. Consequence: persons with the Write permission can make volumes until `--max-volumes` or the quota of the namespace stops them. Recommendation: option (a), because the reason for the exemption of this time does not apply to templates that a user makes. The text of section 7.4 uses option (a). |
| O12 | Decided on 2026-12-04 (the recommended option): a protection in warren against a person with the Write permission. Option (a): no new mechanism. The documents record the risks, and they recommend a second warren installation for a separate group of template makers. Consequence: each person with the Write permission is trusted with all terminals of the connection. Option (b): a limit for the rate of the write calls, and an allow list for the variables of a user template. Consequence: more keys in the template rules, and no protection against the access to files that the Write permission gives. Option (c): a second connection key that sees only the user templates. Consequence: file policies are safe from template makers, but an administrator must configure two connections in Open WebUI. Recommendation: option (a), because Open WebUI gives the access with the Write permission, and warren cannot remove it. The text of section 9 uses option (a). |
| O13 | Decided on 2026-12-04 (the recommended option): which events the count of start failures of specification 07, section 5.3, includes. Specification 07 owns the definition and the one count (`countStartFailureLocked`). This is the same decision as open item O13 of specification 07, and this document follows it. Option (a): only pods with the phase `Failed`. Consequence: a template whose server never becomes ready gets no wait, and the time limits of the reaper are the only protection. Option (b): also a create request that Kubernetes refuses, and each pod that warren stops with `failed`, `start_error`, or `not_ready` before its first lease. Consequence: such a template gets the wait, and a slow image with a cold node can get a wait that it does not need. A refused create request includes a ResourceQuota that is full. After 2 such refusals, the sandbox has the wait, for a maximum of 5 minutes. Option (c): as option (b), and a second count for each policy. Consequence: a template that cannot start gets one wait for all its users, but a fault of one sandbox can stop the starts of all users of the template. Option (d): as option (b), but a refusal whose message has the text `exceeded quota` does not count. Consequence: a full quota gives no wait, and warren then depends on a message text of Kubernetes. Recommendation: option (b), because it is the recommendation of specification 07, and a template that never becomes ready then gets the wait. The text of section 9 uses option (b). The code of specification 07 has the count and the wait for the file policies and for the user templates. |
| O14 | Decided on 2026-12-04 (the recommended option): when warren is ready with more than one runtime class. Specification 07, section 5.2.6, owns the definition. Open item O14 of specification 07 and open item O10 of specification 02 are the same decision. Option 1: ready when one class or more has the proof. Consequence: after a rollout, requests for user templates can get the status 503 or the code 1013 until the test of the class of the user templates ends. Option 2: ready only after each class had its first test. Consequence: no such time, but one class whose test is not possible delays each rollout. Recommendation: option 1, because a fault of one runtime must not stop the sandboxes of a different runtime. The text of section 7.6 uses option 1. The condition for the template cache applies with each option. |
| O15 | Decided on 2026-12-04 (the recommended option): how a user learns that a schedule of `defaults` or of `templates.base` clears the files of a user template. This is the same decision as open item O11 of specification 05, and this document follows it. Option (a): the documents only. `docs/templates.md` tells the administrator to give the schedule to the users, and the notice at the reset gives the cause. Consequence: no new field, and a user who gets no information learns of the schedule at the first reset. Option (b): the template `data` gets two output fields of warren, with the schedule and with the time zone. Consequence: a client can show the schedule, but no recorded fact shows that Open WebUI 0.13.4 shows such a field. Recommendation: option (a), because a field that no client shows gives no information to a user. The text of sections 4 and 5.5 uses option (a). |
| O16 | Decided on 2026-12-04 (the recommended option): the scheduled reset of specification 05 for a blocked user template. This is the same decision as open item O14 of specification 05, and this document follows it. Option (a): the schedule applies. Warren stops the pod, deletes the files, and makes the empty volume. Consequence: the use of that sandbox ends at the reset, until a person corrects the template. Option (b): warren does no scheduled reset for a blocked template. Consequence: a template that violates the rules keeps its files longer than a correct template. Recommendation: option (a), because the schedule comes from the administrator, and R12 stays true: the cause of the stop is the schedule. The text of section 7.3 uses option (a). |
| O17 | Decided on 2026-12-04 (the recommended option): if a file with the key `templates` and with no file policy is valid. Option (a): the key `policies` stays necessary, with a minimum of one policy. Consequence: an installation that wants only user templates keeps one file policy that it does not use. Option (b): with `enabled: true`, a file with no policy is valid. Consequence: `newSet` changes, and the rule of the file then depends on the switch. Recommendation: option (a), because the rule of the file stays one rule, and one file policy has no cost. The text of section 4 uses option (a). |
| O18 | Decided on 2026-12-04 (the recommended option): the network of a user template with no profile, when `defaults.network` has `egress: none`. Option (a): the default profile stays `internet`, and warren writes a warning at its start. Consequence: a user template gets more network access than the defaults of the file, and only a log record tells the administrator. Option (b): the parser refuses a file with the key `templates`, `egress: none` in `defaults.network`, and no `defaultNetworkProfile`. Consequence: an administrator with strict defaults must select the network of the user templates before warren accepts the file. Recommendation: option (b), because a user template must not get more network access than the defaults with no explicit key of the administrator. The text of section 4 uses option (b). |
| O19 | Decided on 2026-12-04 (the recommended option): if the variables of `defaults.env` are in the sandboxes of the user templates. Option (a): `defaults.env` applies to each user template, as each other value of `defaults` does. The documents say that such a variable is not a place for a secret. Consequence: a person who makes a template can read each variable of `defaults.env` in its sandbox. Option (b): only `base.env` applies to a user template. Consequence: a default for all sandboxes, for example a system prompt, needs a second copy in `base.env`. Recommendation: option (a), because `defaults` then has one rule, and a person with the Write permission can already open each instance of the connection. The text of sections 4 and 9 uses option (a). |
| O20 | Decided on 2026-12-04 (the recommended option): if a user template can replace a variable of `base.env`. Option (a): a user template can replace each variable of `base.env` whose name is not in `lockedEnv`. Consequence: an administrator who does not put a name into `lockedEnv` gives the control of that variable to the users. Option (b): each name of `base.env` is locked, and `lockedEnv` has more names that a user template cannot set. Consequence: a default that a user can replace must be in `defaults.env`, and not in `base.env`. Recommendation: option (b), because the safe result then needs no second list, and specification 07 uses `base` for settings that a user must not change. The text of sections 4 and 6 uses option (b). |
| O21 | Decided on 2026-12-04 (the recommended option): a limit for the size of the reply of the template list. Option (a): no new limit. The maximum is approximately `maxTemplates` times 200 KiB, which is approximately 20 MiB with the default of 100 templates. Consequence: Open WebUI can get a reply of that size, and the administrator makes `maxTemplates` smaller to limit it. Option (b): the list reply has no `env` for a user template. Consequence: a small reply, but no recorded fact shows if Open WebUI reads `env` from the list or from the read of one template. Option (c): a smaller limit for the variables of one template. Consequence: a small reply, and a long setup script or a long system prompt is not possible. Recommendation: option (a), because it removes no data that a client can need, and one key of the administrator limits the size. The text of section 5.5 uses option (a). The text of 2026-12-04 gave the size as `maxTemplates` times 33 KiB, which is 3.3 MiB. That size was not correct: the JSON escapes make the reply larger (open item O28). On 2026-12-08 the owner kept option (a) with the correct size (open item O28, option (a)). |
| O22 | Decided on 2026-12-04 (the recommended option): the positions of `*` in a pattern of `allowedImages`. Option (a): `*` is permitted at each position. Consequence: a pattern such as `ghcr.io*` or `*/open-terminal:*` also permits an image of a different registry. Option (b): a pattern must have a `/`, and no `*` comes before the first `/`. Consequence: the registry host of each permitted image is exact. An image reference with no `/` agrees with no pattern, and the user must write the reference with its registry. Recommendation: option (b), because the registry is a trust decision of the administrator, and a pattern must not make it larger by accident. The text of sections 4 and 9 uses option (b). The consequence of option (b) was not correct in each case: the first part of each permitted image is exact, but it was not always a registry host. On 2026-12-08 the owner decided open item O26, option (a): the first part must be a registry host. Thus the consequence of option (b) is now true. |
| O23 | Fact to get from the Open Terminal source code, which is a permitted source (`CONTRIBUTING.md`, section 1). Which component of Open Terminal 0.18.1 reads `OPEN_TERMINAL_START_DIR` and `OPEN_TERMINAL_SETUP_SCRIPT`, and with which time limit. The public documentation describes the current version, and not version 0.18.1. The second question: if the two variables have an effect with the start command of warren, which does not use the entry point of the image. The work records the answers in `open-terminal-api.md`, with the source file and the line. Step 5 of the cluster check `templates` proves the effect for the default image (section 10.1). If the variables have no effect, section 6 and `docs/templates.md` say so. Answered on 2026-12-04 from the source code of Open Terminal 0.18.1 (`env.py:232-243`, `cli.py:192-208`, `open_terminal/utils/setup.py:25-119`, `open_terminal/utils/fs.py:160-162`, `open_terminal/__main__.py:1-3`). See `open-terminal-api.md`, section 8.4.1. The command `run` of `cli.py` reads the two variables. It runs the script before the server listens, with no time limit. The two variables have an effect with the start command of warren, because the working directory of the pod is `/home/user`. The script does not get the variables with the prefix `OPEN_TERMINAL_`. A value of `OPEN_TERMINAL_START_DIR` outside the home directory has no effect. Step 5 of the cluster check `templates` still gives the proof for the default image. |
| O24 | Decided on 2026-12-04 (the recommended option): the rule for the name of a user template. Option (a): the rule of a file policy only (section 6). Consequence: a user template can have the name of a file policy, or a name with format characters that looks the same, and Open WebUI shows the two names. Option (b): warren also refuses the Unicode format characters (the class Cf, U+2028, and U+2029), and a name that a file policy has. Consequence: a name that Open WebUI accepts can get the status 422, and a later file policy with the same name makes a template blocked. Recommendation: option (a), because Open WebUI shows the names, and warren puts the name in no object name, label, annotation, or log record. The text of sections 6 and 9 uses option (a). |
| O25 | Decided on 2026-12-08 by the owner: option (a). Conflict found on 2026-12-04 in the source code of Open WebUI 0.13.4 (`utils/terminals.py:140-148`, `routers/templates.py:103-118`). Before each `PATCH` and `DELETE`, Open WebUI sends `GET api/v1/terminals/templates/{id}`. It sends the write call only after a success of that read. Section 5.5 gives the status 503 for the read of a held template, and the status 404 for a template in deletion. Thus through Open WebUI a person cannot delete a held template, and cannot send a second delete call for a template in deletion. Section 5.4 says that the delete call is possible for these two states. The reaper continues a delete that started, thus no delete is lost. Option (a): keep the design. Section 5.4 and `docs/templates.md` say that only a client that is not Open WebUI, or an administrator with `kubectl`, can delete a held template. Consequence: no change of the API. The repair procedure of a held template in `docs/templates.md` also gives the delete with `kubectl`. Option (b): the read of one template gives the status 200 for a held template, with the ID and empty data. Consequence: a person can delete it in Open WebUI. But Open WebUI uses the same read for each request of paths A, B, and C. Each such request then gets a later refusal, and the edit dialog shows empty fields. Recommendation: option (a), because a held template needs an administrator in each case, and the read calls must give the true state. The text of sections 5.4, 5.5, and 12 uses option (a). |
| O26 | Decided on 2026-12-08 by the owner: option (a). Found on 2026-12-05 during the implementation. The rule of open item O22, option (b), makes the first part of each pattern of `allowedImages` exact. It does not make that part a registry host. The container runtime reads a first part with no `.`, no `:`, and not `localhost` as a namespace on Docker Hub. Thus the pattern `registry/terminals/*`, for a registry with the name `registry` (for example a name of the cluster DNS), permits the images of the namespace `registry` on Docker Hub. The owner of that namespace can publish images there. Option (a): the parser also requires that the first part of each pattern has a `.` or a `:`, or is `localhost`. Consequence: the registry of each permitted image is the text that the administrator wrote. A Docker Hub image needs the full form `docker.io/<namespace>/<name>`, in the pattern and in the field `image` of the template, because warren adds no default registry. A file with a pattern such as `myorg/app:*` is not valid after the upgrade, thus the release notes must name the change. Option (b): no change of the parser. Sections 4 and 9 say that the first part of each permitted image is exact, and that a first part with no `.`, no `:`, and not `localhost` is a namespace on Docker Hub. Consequence: the protection depends on a warning that the administrator must read (`docs/templates.md`, section 3.5). Recommendation: option (a), because the aim of open item O22 is that a pattern does not make the trust in registries larger by accident, and option (a) costs only a longer reference. The text of sections 4, 9, and 10 uses option (a). The code has it: `validImagePattern` in `internal/policy/decode.go`. The repository has no release notes. `docs/templates.md`, section 3.5, gives the change as an upgrade item. The release notes of the first release with this change must also name it. |
| O27 | Decided on 2026-12-08 by the owner: option (a). Found on 2026-12-05 during the implementation. A `*` after the tag of a pattern also agrees with `@sha256:` and a digest. Kubernetes then pulls the image of the digest, and ignores the tag. Thus the pattern `registry.example/app:1.*` permits each image of the repository `registry.example/app`. Option (a): no change of the code. Section 9 says that a pattern with `*` after the repository name permits each image of the repository. To permit one image, the administrator writes the pattern with no `*`, or with its digest. Consequence: a tag pattern is a convenience, and not a limit. Option (b): option (a), and warren also refuses an image with `@` when the pattern that it agrees with has no `@`. Consequence: the pattern `app:1.*` then permits only tags, and a user cannot give a digest with a tag pattern. The protection is small: a person who can push a digest to the repository can also push the tag `1.x` with each content. Recommendation: option (a), because the trust unit is the repository and the persons who can push to it, and a tag gives no protection against them. The text of sections 4 and 9 uses option (a). The code has no change for this item. `docs/templates.md`, section 3.5, and `threat-model.md` have the sentence of option (a). |
| O28 | Decided on 2026-12-08 by the owner: option (a). Found on 2026-12-05 during the implementation. The size of the list reply in open item O21 is not correct. The limit of 32 KiB for the variables of a template counts the bytes before the JSON encoding (section 6, `variables` in `internal/template/rules.go`). The JSON encoding of a reply (`httpx.WriteJSON`) writes each control character except `\b`, `\t`, `\n`, `\f`, and `\r`, and also `<`, `>`, `&`, U+2028, and U+2029, as 6 bytes. A value can have each such character except NUL. Thus one template can have approximately 200 KiB in the list, and the list can have approximately 20 MiB with 100 templates, and not 3.3 MiB (the text of section 5.5 of 2026-12-04). A ConfigMap that a person writes with `kubectl`, with more than 32 KiB of variables, is a blocked template, and the list has its stored data. That case needs write access to the sandbox namespace. The owner approved open item O21, option (a), with a size that is 6 times too small. Option (a): keep option (a) of open item O21 with the correct size, and no new limit. Consequence: Open WebUI can get a list of approximately 20 MiB at each terminal list. The administrator makes `maxTemplates` smaller to limit it. Option (b): the limit of 32 KiB counts the size of the variables after the JSON encoding. Consequence: the list has a maximum of approximately 3.3 MiB again. A value with many `<`, `>`, or `&` characters gets the status 422 before it has 32 KiB. The text of section 5.6 for `env` must say that the size is after the JSON encoding. Option (c): option (b) of open item O21: the list reply has no `env` for a user template. Consequence: a small reply, but no recorded fact shows if Open WebUI reads `env` from the list or from the read of one template. Recommendation: option (a), because only persons with the Write permission can make such values, section 9 already trusts them with all user templates, and `maxTemplates` limits the total. The text of section 5.5 and of open item O21 uses option (a), with the correct size. The code has no change for this item. |
| O29 | Decided on 2026-12-25 by the owner: each pod and each volume has a record that tells whether a file policy or a user template made it, and a user template never gets an object of a file policy. Found after the implementation. Before this decision, warren found the owner of a pod and of a volume only with the label `warren.coderpunch.io/template`. If a file policy went away while the ConfigMap of a user template had its ID, the user template got all pods and volumes of the policy. With the ConfigMap in deletion, warren deleted them at once. Consequence: a user template cannot start a sandbox that has a volume of a previous file policy, and an administrator must correct that (`docs/templates.md`, section 8.5). An object with no label is an object of a file policy, thus the volumes that a development version made for a user template need the label from an administrator. Sections 5.2 to 5.4, 7.3.1, 7.5, and 7.7 have the design. |

## 14. Acceptance

1. With the function off, the behaviour and the permissions are those of this time.
2. With the function on, the account `admin` of Open WebUI makes a terminal, changes its memory limit, and deletes it. The user `alice` uses it. Cases E80 to E86 show this (section 10.2).
3. The fuzz test and the pod test of section 10 find no pod with a security setting different from `isolation.md`, section 2.
4. The tests of section 10 pass.
5. A new start of warren, and a rollout of the chart, stop no sandbox of a user template.
6. After an administrator makes a limit smaller, a template above the limit starts no new sandbox, and its pods continue. The reply to the refused start has the text of section 5.6.
7. No policy of a user template has a limit or a storage size that is more than the values of the status call.
8. After the delete of a template is complete, the sandbox namespace has no pod, no volume, and no ConfigMap of that template.
9. A read of a user template gives the data that the user set, and no variable of the administrator.
10. `protocol.md`, section 4.6, has the facts of open item O2 before the pull request of phase 3.
11. Each write call that changes a template has its audit record of section 5.7 in the log.
12. The cluster check `templates` passes on the cluster of `test/cluster` (section 10.1).
