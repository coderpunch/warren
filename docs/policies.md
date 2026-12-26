# Policies and storage

This document describes the policy file of warren and the storage of a sandbox.

## 1. What a policy is

A policy is a named set of sandbox settings.
There are two types of policies:

- A file policy. An administrator writes the file policies in one YAML file. Warren shows each file policy to Open WebUI as one read-only template.
- A user template. A person makes it in Open WebUI with the management API, inside the template rules of the policy file. Warren keeps it in a ConfigMap. The function is off by default. Refer to section 4.4 and to [templates.md](templates.md).

Open WebUI sends the ID of the policy in the header `X-Terminal-Template-Id`.
This document describes the file policies. Where a rule is different for a user template, the text says so.

Give the file to warren with the flag `--policy-file`.
On Kubernetes, put the file in a ConfigMap and mount the ConfigMap in the warren pod.

A policy is not a place for secrets.
Each person who can read the ConfigMap can read the file.
Each process in a sandbox can read the environment variables of the sandbox.

## 2. Example

```yaml
defaults:
  resources:
    limits: {cpu: 1, memory: 1Gi}
  env:
    TZ: "Europe/Berlin"

policies:
  - id: personal
    name: Personal sandbox
    scope: user
    storage:
      size: 5Gi
      retention: 90d

  - id: by-chat
    name: One sandbox for each chat
    scope: chat
    idleTimeout: 10m

  - id: data-team
    name: Data team sandbox
    scope: user
    users: ["8f14e45f-ceea-467f-a0e6-1f3a4b5c6d7e"]
    image: registry.example/data-terminal:1.4
    runtimeClassName: gvisor
    resources:
      requests: {cpu: 500m, memory: 1Gi}
      limits: {cpu: 4, memory: 8Gi}
    storage:
      size: 50Gi
      storageClassName: fast
    env:
      OPEN_TERMINAL_EXECUTE_TIMEOUT: "120"
```

## 3. Rules for the file

Warren reads the file with strict rules:

- The file has one YAML document.
- An unknown key is an error.
- A key that occurs two times is an error.
- Anchors, aliases, and merge keys are not permitted.
- A text value must be a YAML string. Put a value such as `007`, `true`, or `null` in quotation marks.
- An error in a key or in a policy gives the line number.

If the file is not valid, warren does not start.

The file has three keys at the top level: `defaults` (section 4.1), `policies` (the list of the file policies), and `templates` (section 4.4). Only `policies` is necessary.

## 4. Keys of a policy

| Key | Necessary | Default | Function |
|---|---|---|---|
| `id` | Yes | | The template ID. It is a DNS label: lower-case letters, digits, and `-`, with a maximum of 63 characters. |
| `name` | Yes | | The name that the user sees. |
| `scope` | Yes | | `user`, `chat`, `model`, or `shared`. Refer to section 5. |
| `users` | No | All users | A list of user IDs of Open WebUI. Refer to section 9. |
| `image` | No | The flag `--sandbox-image` | The container image of the sandbox. |
| `imagePullPolicy` | No | The default of Kubernetes | `Always`, `IfNotPresent`, or `Never`. |
| `imagePullSecrets` | No | None | Names of Secrets in the sandbox namespace. |
| `runtimeClassName` | No | None | The name of a RuntimeClass, for example for gVisor or Kata Containers. Warren tests the network plugin for each class in use, and starts a sandbox only when its class has the proof. A value in `defaults` also applies to the user templates, unless `templates.base` has a different value. With `userNamespace: true`, warren writes a warning: the result of the two keys together is not defined for a runtime that uses virtual machines. Refer to [isolation.md](isolation.md), sections 2.2, 2.3, and 4. |
| `resources` | No | Refer to section 6 | Requests and limits for `cpu`, `memory`, and `ephemeral-storage`. |
| `storage` | No | Refer to section 7 | The home directory of the sandbox. |
| `env` | No | None | Environment variables. Refer to section 8. |
| `idleTimeout` | No | The flag `--idle-timeout` | Warren stops a sandbox after this time with no use. The time of the start does not count: for a sandbox with no use, the idle time starts when its pod is ready. `0` means never. |
| `maxLifetime` | No | The flag `--max-lifetime` | Warren stops the pod of a sandbox at this age, also during use. `0` means no maximum lifetime. Refer to section 4.2. |
| `reset` | No | None | A schedule. At each time of the schedule, warren deletes the files of all sandboxes of the policy. Refer to section 4.3. |
| `nodeSelector` | No | None | Node labels that the pod of the sandbox requires. |
| `tolerations` | No | None | A list of tolerations with the keys `key`, `operator`, `value`, `effect`, and `tolerationSeconds`. |
| `network` | No | Refer to section 14 | The connections that the sandbox can open. |
| `command` | No | Refer to section 15 | The start command of the sandbox, for an image with a different layout. |
| `runAsUser` | No | `1001` | The user ID of the processes in the sandbox. Refer to section 15. |
| `userNamespace` | No | `false` | `true` gives the sandbox its own user namespace. Refer to section 15. |

A time is a number with a unit: `s`, `m`, `h`, or `d`. Examples are `30m`, `12h`, and `90d`. The value `0` needs no unit.
The unit `d` is one day of 24 hours. Do not use the unit `d` together with a different unit. Write `36h`, not `1d12h`.

### 4.1 Defaults

The optional key `defaults` at the top of the file can have each key of the table, but not `id`, `name`, `scope`, `users`, and `storage.type`.
A policy uses a value of `defaults` when it does not set that value.

- `env` and the resources merge by name. A policy adds to the variables of `defaults` or replaces them.
- `nodeSelector`, `tolerations`, `imagePullSecrets`, and `command` do not merge. The value of the policy replaces the value of `defaults`.
- `network`: refer to section 14.3.
- `reset` does not merge. A policy that sets `reset` replaces the two values of `defaults`: it does not get the time zone of `defaults`. A policy turns the schedule of `defaults` off with `reset: {schedule: "none"}`. The value `none` is also permitted in `defaults`. It has no effect there.

The values of `defaults` also apply to each user template. The values of `templates.base` then apply, and then the fields of the user template ([templates.md](templates.md), section 3.2). A network profile of a user template replaces `defaults.network`.

### 4.2 Maximum lifetime

The key `maxLifetime` gives each pod of the policy an end. Warren stops the pod when it is older than this time, also during use.
Open requests and open WebSockets do not prevent the stop. Before the stop, warren gives a notice to the open connections ([isolation.md](isolation.md), section 7.2).
The volume stays. The next request starts a new pod with the current image, the current policy, and a clean container file system.

Rules for the value:

- The value is a time in the form of this section. The minimum is `1m`. A negative value, or a value that is not `0` and is less than `1m`, is an error. The error has the line of the policy, or the line of `defaults`.
- `0` means no maximum lifetime for the policy, also when the flag has a value.
- A policy with no value uses the value of `defaults`. With no value there, it uses the flag `--max-lifetime` (variable `WARREN_MAX_LIFETIME`).
- The flag has the time form of Go, as `--idle-timeout`: the units are `s`, `m`, and `h`. The unit `d` is not valid. The same minimum applies. With a negative value, or a value that is more than `0` and less than `1m`, warren does not start.
- The default of the flag is `0`. An installation that does not set a value gets no stop because of the age of a pod.

The age of a pod is the time since the creation of the pod (`metadata.creationTimestamp`). Kubernetes keeps this time.

- A restart of warren does not change the age. A restart of the container in the pod does not change the age.
- A restart operation, an idle stop, and each other stop make a new pod. The age then starts again.
- A sandbox cannot change the creation time. Thus a sandbox cannot make its pod younger.
- The reaper of warren runs each 30 seconds, and the notice adds a maximum of 2 seconds. Thus the stop can be a maximum of 32 seconds late.

The age includes the time before the pod is ready. In that time, Kubernetes selects a node, pulls the image, and starts the container. Thus the time of use is shorter than the value.
The value must be more than the time that a pod needs to start. Warren does not examine this when it reads the file, because it does not know that time.
With a smaller value, each pod stops before its first use, and the next request starts a new pod.
When warren stops a pod that is not ready at its maximum lifetime, it writes this warning with the fields `sandbox` and `template`:

```text
warren stopped a sandbox at its maximum lifetime before the sandbox was ready. The maximum lifetime of the policy is too short.
```

The reasons `start_error` and `not_ready` come first. A pod that stops for one of these reasons keeps that reason.

If the maximum lifetime of a policy is less than its idle time, the idle time never applies. This is not an error. Warren writes one warning for each such policy, with the fields `policy`, `maxLifetime`, and `idleTimeout`:

```text
the maximum lifetime of a policy is less than its idle time. The idle time never applies.
```

- The comparison uses the values in effect: the value of the policy after `defaults` apply, or else the value of the flag.
- Warren writes the warning only when the two values are more than `0`.
- Warren writes the warnings at its start, and again after each change of the policy file that it accepts.

The template data of the management API shows the two values in effect, in minutes ([protocol.md](protocol.md), section 4.6).

### 4.3 Scheduled reset

```yaml
policies:
  - id: classroom
    name: Classroom sandbox (the files are deleted each Monday at 04:00)
    scope: user
    storage: {size: 5Gi, retention: 30d}
    reset:
      schedule: "0 4 * * 1"
      timeZone: Europe/Berlin
```

The key `reset` gives a policy a schedule. At each time of the schedule, warren stops each sandbox of the policy and deletes its files. Open requests and open WebSockets do not prevent this.

| Key | Necessary | Default | Function |
|---|---|---|---|
| `reset.schedule` | Yes, if `reset` is there | | `@weekly`, `@monthly`, a cron expression with 5 fields, one date and time, or `none`. |
| `reset.timeZone` | No | `UTC` | A name of the IANA time zone database, for example `Europe/Berlin`. |

The key `reset` with no key `schedule` is an error. An unknown key in `reset` is an error.
The key `reset` is also possible in `defaults`. Refer to section 4.1.

#### 4.3.1 Values of the schedule

| Value | Meaning |
|---|---|
| `@weekly` | Sunday at 00:00. The same as `0 0 * * 0`. |
| `@monthly` | Day 1 of the month at 00:00. The same as `0 0 1 * *`. |
| Cron expression | Five fields: minute, hour, day of the month, month, day of the week. |
| One date and time | One reset at that time, for example `"2027-01-04T04:00"`. |
| `none` | No schedule. The time zone has no effect. |

Put each value in quotation marks:

- Without quotation marks, YAML refuses `@weekly` and `@monthly`. The character `@` cannot start a value with no quotation marks.
- Without quotation marks, YAML reads a date and time with seconds and with `Z` or an offset as a time value. Warren refuses that value, and its message tells you to add the quotation marks.
- A cron expression and the value `none` are valid with quotation marks and without them.

Rules for a cron expression:

- A field is `*`, a number, a list with `,`, a range with `-`, or a step with `/`. Names of months and days are not permitted.
- The numbers of a field must be in its range: minute 0 to 59, hour 0 to 23, day of the month 1 to 31, month 1 to 12, day of the week 0 to 7. The numbers 0 and 7 are Sunday.
- The minute field must be one number. Thus a schedule has a maximum of one time in each hour.
- A day field is open only when its text is `*`. Each other form is a restricted field, also `*/2` and `1-31`. Some cron programs read `*/2` as an open field. Warren does not.
- If the two day fields are restricted, a day agrees when one of the two fields agrees. If one day field is open, the other day field decides. Thus `0 4 */2 * 1` gives each odd day of the month and each Monday.
- An expression that has no time in the calendar is an error, for example `0 0 30 2 *`.

Rules for one date and time:

- The value has the form `YYYY-MM-DDThh:mm` or the form `YYYY-MM-DDThh:mm:ss`. After it comes nothing, `Z`, or an offset of the form `+hh:mm` or `-hh:mm`. The offset has the hours 00 to 23 and the minutes 00 to 59. The letters `T` and `Z` are upper-case letters.
- Each other form is an error. Examples are a date with no time, a space in place of `T`, a fraction of a second, the hour 24, and the offsets `+01` and `+0100`.
- A value with no offset is a local time in the time zone of `reset.timeZone`. A value with an offset or with `Z` is an exact time, and `reset.timeZone` has no effect.
- A time that is in the past when warren reads the policy the first time causes no reset.

Rules for the time zone:

- An unknown name is an error. The name `Local` and an empty name are errors.
- Warren contains a copy of the time zone database. It uses the copy only when its image has no database. When the image has a database, the rules of a zone come from the image.
- A local time that does not exist on a day, because the clocks go forward, moves later by the size of the change. For example, 02:30 becomes 03:30 when the clocks go from 02:00 to 03:00.
- A local time that occurs two times on a day, because the clocks go back, is one time of the schedule: the first one.

#### 4.3.2 What a reset does

A scheduled reset does the steps of the reset operation (section 10):

- A sandbox with a volume: warren stops each pod of the sandbox, deletes the volume, and makes a new, empty volume with the settings of the policy. The sandbox stays in the instance list as a stopped instance, on the account of the same user. Warren does not start the sandbox again. The next request of a user starts it with an empty home directory.
- A sandbox that has its home directory in the pod (section 7.3): warren stops the pod. The files go away with the pod, and the sandbox is not in the instance list.
- A volume of a policy whose storage type changed from persistent to ephemeral: warren deletes the volume, and makes no new volume (section 11).
- The open connections get the notice of [isolation.md](isolation.md), section 7.2, with the text "The terminal restarts: scheduled reset".
- When the sandbox had no pod at the time of the reset, the new volume gets the `unused-since` value of the old volume. Thus the retention time continues to count for a sandbox that no person uses.

If warren cannot make the new volume, the result is that of the delete operation (section 10). Warren writes an error to its log.

#### 4.3.3 When the schedule applies to a sandbox

Warren writes the time from which the schedule applies to an object in the annotation `warren.coderpunch.io/reset-schedule` (the mark).
Each volume has the mark, and each pod that has its home directory in the pod. A pod that uses a volume has no mark: the volume has it.
The value is the text of the schedule, the character `|`, and a time in UTC. An example is `0 4 * * 1 Europe/Berlin|2027-01-04T03:00:10Z`.

- Warren writes the mark when it makes the object. The reaper writes the mark on an object that has none, for example an object from the time before the schedule. The reaper runs each 30 seconds.
- An object is due when a time of the schedule is after the time of its mark. Thus warren never resets an object for a time of the schedule that is before its creation, and one time of the schedule causes a maximum of one reset.
- When you add or change a schedule, the reaper writes new marks. No file goes away before the first time of the new schedule that comes after the change.
- The text of the schedule has a normal form. Two values with the same meaning give the same text, for example `@weekly` and `0 0 * * 0`. A change between them is not a change of the schedule.
- Do not change the mark. A mark that has no valid form, the text of a different schedule, or a time more than 1 minute in the future is not correct. An object with no correct mark is not due. The reaper replaces such a mark with a mark of the present time.
- When the policy has no schedule, or when you set `none`, the reaper removes the marks of its objects.

A reset can be late. It then deletes also the files that a user wrote after the time of the schedule. A reset is late in these conditions:

- No warren process operated at the time of the schedule. Warren does the reset after its start, also when the reset is many days late.
- The delete delay applied (section 4.3.4).
- A pod of the sandbox stays in deletion (section 7.5). Warren resets the sandbox after the pod is gone.
- A reset failed (section 4.3.5).

#### 4.3.4 The delete delay and the warnings

After its start, and after each change of the policy file, warren does no scheduled reset for the time of the flag `--volume-delete-delay` (default 10 minutes). The same delay applies to the delete of volumes (section 7.1).
In the first run of the reaper after each start and after each change of the policy file, warren writes this warning for each policy that has a schedule:

```text
a schedule clears the files of sandboxes. If this is not correct, change the policy file.
```

The fields are `policy`, `schedule` (the text of the schedule), `next` (the next time of the schedule, or `none`), and `sandboxes` (the number of volumes and pods of the policy).

In the delay, warren writes this warning for each policy that has due sandboxes, when their number changes:

```text
sandboxes are due for a scheduled reset. Warren resets them after the delay. If this is not correct, change the policy file in that time.
```

The fields are `policy`, `sandboxes` (the number of due objects), `schedule_time` (the time of the schedule), and `delay_end` (the end of the delay).

With the value `0` for `--volume-delete-delay`, there is no delay, and warren does not write the second warning.

Read the two warnings after each change of a schedule. If a time or a number is not correct, correct the file before the end of the delay.
The delay gives no protection against a wrong new schedule. The first time of a new schedule can come in the delay or immediately after it. The first warning gives that time. Warren asks for no confirmation.

#### 4.3.5 Limits and failures

- A maximum of 4 scheduled resets operate at the same time. Warren resets first the sandboxes that have a pod.
- Each reset has two time limits. The stop of the pods must end in 30 seconds. Kubernetes must remove the old volume and make the new volume in 40 seconds after the delete request.

| Result | Condition | Log record |
|---|---|---|
| The reset is complete. | | The audit records of section 13 with the reason `scheduled_reset`. |
| The reset did not start. | A client, a second warren process, or a change of the policy file changed the sandbox first. | A debug record. The next run of the reaper examines the sandbox again. |
| The reset failed, and no file went away. | The pods did not stop in 30 seconds. Or Kubernetes gave an error for the stop of a pod, for the read of the volume, or for the delete request of the volume, and the volume stays. Or the annotation `warren.coderpunch.io/context-id` of the volume does not agree with its name and its labels. | The warning `a scheduled reset did not complete. No file was deleted. Warren tries again.` with the fields `sandbox`, `template`, `error`, `failures`, and `wait`. |
| The reset failed after the delete request of the volume. | Kubernetes did not remove the old volume or did not make the new volume in 40 seconds. | The error `a scheduled reset deleted the files, but warren cannot make the empty volume. The sandbox is not in the instance list.` with the fields `sandbox`, `template`, and `error`. |

- Kubernetes can delete the volume and still give an error for the delete request, for example when the time for the reply ends. Warren then reads the volume again. If the volume is gone or in deletion, the reset continues and makes the new volume.
- After a failure with no deleted file, the mark stays, and warren tries again after 1 minute. Each subsequent failure doubles the wait, to a maximum of 30 minutes. Warren keeps the failures in memory only. After a restart, warren tries again after the delete delay.
- After a failure with deleted files, the result is that of the delete operation (section 10). No second try is possible.
- The metric `warren_scheduled_resets_due` gives the sandboxes that are due and that warren did not reset (section 13). A value that stays above 0 shows a problem.
- At a stop signal, warren starts no new scheduled reset. It stops each reset that did not send the delete request of its volume: that reset occurs after the next start. It waits a maximum of 45 seconds for each reset that deleted a volume. The grace period of the pod of the chart includes this wait ([install.md](install.md), section 5.6).
- If the process stops with no warning between the delete of a volume and the new volume, the result is that of the delete operation (section 10). This applies to a maximum of 4 sandboxes.

#### 4.3.6 Volumes with no use

Each time of the schedule resets each volume of the policy, also a volume that no pod used after the last reset. Warren keeps no record that a volume is empty.

- For each such volume, one time of the schedule gives one delete request, one create request, and two audit records.
- With the volume binding mode `WaitForFirstConsumer`, such a volume has no storage (section 7.2). The work is then only in the Kubernetes API server.
- With no retention time, this work has no end. Warren then keeps one empty volume for each sandbox that a user started one time.

Set a retention time (section 7) together with a schedule.

#### 4.3.7 Two warren processes

In a rollout, two warren processes operate for a short time. Kubernetes changes the mounted policy file of each pod at a different time (section 11).

- When the two processes have different texts for one schedule, each process replaces the mark of the other process at each run. Thus no object is due, and warren does no reset for a time of the schedule in that period. The period is usually one to two minutes. It has no limit when a rollout does not complete.
- The audit record `sandbox deleted` of one scheduled reset can occur two times, once from each process. Count the two records as one stop. The record `volume deleted` occurs one time.

#### 4.3.8 What the users see

Open WebUI does not show the schedule: the template data has no field for it ([protocol.md](protocol.md), section 4.6).
Thus the name of the policy must tell the users about the schedule, as in the example of this section. Tell the users about a schedule of `defaults` in the name of each policy that uses it.
A user who has an open terminal at the time of the reset gets the notice with the text "The terminal restarts: scheduled reset".

### 4.4 Template rules

The optional key `templates` at the top of the file has the rules for user templates. A user template is a template that Open WebUI makes with the management API. [templates.md](templates.md) gives the keys, their rules, the warnings, and the procedures. The design is in [specs/06-writable-templates.md](specs/06-writable-templates.md).

- The key `policies` stays necessary, with a minimum of one policy.
- Warren examines the key `templates` also when `enabled` is `false`. An error in the key makes the file not valid.
- The first part of each pattern of `templates.allowedImages` must be a registry host: a name with a `.` or a `:`, or the name `localhost`. A Docker Hub image needs the full form `docker.io/<namespace>/<name>`. A file with a pattern such as `myorg/app:*` is not valid ([templates.md](templates.md), section 3.5).
- `templates.enabled` applies only at the start of warren (section 11).
- With `templates.enabled: true`, the status call of the management API gives the limits of the key to Open WebUI: `limits`, `allowedImages`, and the names of `networkProfiles`.
- With `templates.enabled: true`, the management API has three write calls: `POST` makes a user template, `PATCH` changes it, and `DELETE` deletes it ([specs/06-writable-templates.md](specs/06-writable-templates.md), sections 5.2 to 5.4). With `templates.enabled: false`, the make call gets the status 403.
- A change call or a delete call for the ID of a file policy always gets the status 403. A file policy stays read-only.
- The body of a write call must be 256 KiB or less. A larger body gets the status 400.
- The delete of a user template has three steps. Warren writes the annotation `warren.coderpunch.io/deleting` to the ConfigMap. Warren then stops each pod and deletes each volume of the user template, in each scope. These objects have the label `warren.coderpunch.io/template` with the ID and the label `warren.coderpunch.io/source=template`. An object of a file policy with the ID stays. Last, the reaper deletes the ConfigMap, 2 minutes after the last pod and the last volume went away.
- The delete call waits a maximum of 60 seconds for the pods and the volumes. If some stay, the reply is the status 200 with `"deleted": false` and `"pending": true`, and the reaper continues the delete at each run. A delete that is not complete after 10 minutes gives a warning in the log.
- A user template in deletion is not in the template list, and it starts no sandbox. It keeps its ID until the reaper deletes the ConfigMap.
- If `defaults.network` has `egress: none`, a file with the key `templates` must set `templates.defaultNetworkProfile`.
- A user template whose stored data violates the template rules of this time is blocked. It cannot start a sandbox: a request gets the status 409, and a WebSocket gets the close code 4003. Its pods continue until a time limit stops them.
- A user template whose ConfigMap warren cannot read is held. A request for it gets the status 503, and a WebSocket gets the close code 1013. Its pods and its volumes stay.
- Warren is not ready until it read the ConfigMaps of the user templates. In that time, it stops no pod and deletes no volume.

## 5. Scopes

| Scope | One sandbox for each | Default storage |
|---|---|---|
| `user` | User | Persistent |
| `chat` | Saved chat | Ephemeral |
| `model` | Model ID | Ephemeral |
| `shared` | Policy | Persistent |

All users of a `shared` policy use one sandbox and can read all its files.
All users who can send a model ID use the sandbox of that model.

Do not change the scope of a policy that has sandboxes.
The name of a sandbox includes its scope. After a change, no request gets to the old pods and volumes.
Warren stops the old pods and keeps the old volumes. Refer to section 11.

## 6. Resources

```yaml
resources:
  requests: {cpu: 100m, memory: 256Mi, ephemeral-storage: 100Mi}
  limits: {cpu: 2, memory: 2Gi, ephemeral-storage: 2Gi}
```

The values in this example are the defaults of warren.
A sandbox always has a limit for each of the three resources. A sandbox with no limit could use all memory or all disk space of its node.

- A CPU value is a number of processors, for example `500m`, `0.5`, or `2`. The maximum is `1000000`.
- A size is a whole number of bytes with a unit, for example `512Mi` or `2Gi`. The minimum for memory is `16Mi`. The maximum for each size is `1Ei`.
- The text of a CPU value or a size has a maximum of 64 bytes. A CPU value can have an exponent, for example `5e-1`. The exponent must be from -99 to 99. A size must have no exponent.
- A request must not be more than its limit. If a policy sets a limit that is less than the default request, warren uses the limit as the request.
- The limit for `ephemeral-storage` is for the temporary directory, the changes to the container file system, and the logs.

If a sandbox uses more memory than its limit, Kubernetes stops the process.
If a sandbox uses more ephemeral storage than its limit, Kubernetes stops the pod. Warren then starts a new pod at the next request.

A policy with a Kata class sets `resources.requests.memory` to the value of `resources.limits.memory`. The memory of each microVM is a file in `/dev/shm` of its node, and the scheduler does not know this limit. Warren cannot enforce this rule, because it does not know which class is a Kata class ([isolation.md](isolation.md), section 2.3.5).

After 2 start failures of a sandbox, the next start of that sandbox has a wait of 5 seconds to 5 minutes ([isolation.md](isolation.md), section 7.3). A start failure includes each refusal of an admission step: a RuntimeClass that does not exist, the Pod Security Standard, a LimitRange, and a ResourceQuota that is full. After 2 such refusals, a sandbox has the wait also when the cause is a full quota.

## 7. Storage

```yaml
storage:
  type: persistent
  size: 5Gi
  storageClassName: fast
  retention: 90d
```

| Key | Default | Function |
|---|---|---|
| `type` | Refer to section 5 | `persistent` or `ephemeral`. |
| `size` | `1Gi` | The size of the home directory. The minimum is `1Mi`. |
| `storageClassName` | The default class of the cluster | The StorageClass of the volume. |
| `retention` | `0` | The time that warren keeps a volume that no sandbox uses. `0` means that warren keeps the volume. The minimum is `1m`. |

The home directory of a sandbox is `/home/user`.

### 7.1 Persistent storage

Warren makes one PersistentVolumeClaim for each sandbox.
The volume has the name of the sandbox. Warren never gives it to a different sandbox.
The volume stays when the pod stops. The next pod of the sandbox uses it again.

A policy with the scope `chat` or `model` and persistent storage must set `retention`.
A user can make a new chat at each time, and Open WebUI does not examine each model ID. Without an end, the number of volumes increases with no limit.

Warren deletes a volume in these conditions only:

- A person deletes the instance in Open WebUI, or a client sends the reset operation. Refer to section 10.
- No sandbox used the volume for the retention time of its policy.
- A start made the volume, and the same start did not make the pod. That volume is empty. In a rollout, a second warren process can make a pod that uses the volume at the same time. The volume then stays.
- The volume never got storage, and its storage class or size is different from the policy. That volume is empty. Warren deletes it at the next start, and makes a new volume with the settings of the policy.
- A time of the reset schedule of the policy comes. Refer to section 4.3.
- A person deletes a user template. Warren deletes the volumes of the template in each scope. Refer to section 4.4.

The retention time starts when warren finds that the volume has no pod. Warren writes that time to the annotation `warren.coderpunch.io/unused-since` of the volume. A start of the sandbox removes the annotation.

The time in which no person can use the sandboxes of a policy does not count. This is the time in which the policy is not in the file or has a different scope, or in which warren cannot read a user template. In that time, warren removes the annotation. When the policy comes back, the retention time starts again. Thus the return of a policy deletes no volume before a full retention time.

Warren uses the retention time of the policy file at that moment.
If you make the retention time shorter, the new time applies immediately to the volumes that are already not in use.
After its start, and after each change of the policy file, warren deletes no volume and does no scheduled reset for the time of the flag `--volume-delete-delay` (default 10 minutes). This delay does not apply to the delete of a user template, because a person asked for that delete. In that time, a log record gives the number of volumes that are past their retention time. If the number is not correct, change the file back. After a start, the delay counts from the first run of the reaper, which comes when the caches of warren are complete. Section 4.3.4 gives the log records of the scheduled reset.

### 7.2 Requirements for the StorageClass

- The class must make volumes on demand.
- The class must apply the `fsGroup` of a pod. The sandbox operates as a user that is not root, and it writes to the volume as a member of the group 1001.
- The class must enforce the size of a volume. If it does not, one sandbox can fill the storage of all sandboxes.
- The reclaim policy must be `Delete`. With `Retain`, the files stay after warren deletes a volume.
- Use the volume binding mode `WaitForFirstConsumer`. With `Immediate`, a volume can be in a zone where the pod cannot operate.

The default class of a kind cluster (`local-path`) does not enforce the size. Use it only for tests.

A volume has the access mode `ReadWriteOnce`. Warren does not change the size of a volume that exists. A new size in the policy applies to new volumes.

### 7.3 Ephemeral storage

The home directory is in the pod. Kubernetes deletes it when the pod stops, also after the idle time.
The size of the home directory adds to the `ephemeral-storage` limit of the pod.
If the sandbox writes more than the size, Kubernetes stops the pod and deletes the files.

Warning: with ephemeral storage, the maximum lifetime (section 4.2) deletes the files of the user during use. Each stop deletes the home directory, also a stop of a sandbox with an open terminal.

### 7.4 Limits for volumes

| Flag | Default | Function |
|---|---|---|
| `--max-volumes-per-user` | 20 | The maximum number of volumes of the scopes `chat` and `model`, and of the user templates in each scope, that the starts of one user can make. `0` means no limit. |
| `--max-volumes` | 0 | The maximum number of all volumes. `0` means no limit. |

When a user is at the limit, a start that needs a new volume gets status 429.
A sandbox that has its volume can start. A sandbox of a policy of the file with the scope `user` or `shared` does not count for the limit of the user.

A volume of a user template counts for the limit of the user that started its sandbox first, in each scope. One person can make many user templates of the scope `user` or `shared`, and each one gives a volume. A volume of a user template that warren cannot read, or that is in deletion, counts only for `--max-volumes`.
With user templates on and `--max-volumes` at 0, warren writes a warning at its start.
To give a volume back, delete the instance in Open WebUI, or set a retention time.

Set `--max-volumes`, or a ResourceQuota for the sandbox namespace, to limit the total storage.

### 7.5 A pod on a node that does not answer

If a pod with a volume stays in deletion, warren does not remove it. The node can still write to the volume, and a second pod on the same volume could break the files.
The sandbox is not available in that time. Warren writes a log record with the name of the node.
The sandbox becomes available in one of these conditions:

- The node operates again.
- An administrator deletes the Node object.
- An administrator sets the taint `node.kubernetes.io/out-of-service` on the node.

## 8. Environment variables

```yaml
env:
  TZ: "Europe/Berlin"
  EDITOR: "nano"
```

Each value must be a YAML string.
A sandbox gets the value as the file has it. Kubernetes does not replace `$(NAME)` in a value.

A policy cannot set these variables:

| Variable | Cause |
|---|---|
| `OPEN_TERMINAL_API_KEY`, `OPEN_TERMINAL_API_KEY_FILE` | Warren makes a new key for each pod. |
| `OPEN_TERMINAL_ISOLATED`, `OPEN_TERMINAL_MULTI_USER`, `OPEN_TERMINAL_USER_PREFIX` | Warren sets the isolation mode. One sandbox for each scope key gives the isolation. |
| `OPEN_TERMINAL_PACKAGES`, `OPEN_TERMINAL_PIP_PACKAGES`, `OPEN_TERMINAL_NPM_PACKAGES`, `OPEN_TERMINAL_ALLOWED_DOMAINS` | They need root privilege or a network download at each start. Put packages into the image. |
| `OPEN_TERMINAL_UVICORN_TIMEOUT_KEEP_ALIVE` | It has no effect: warren uses a new connection for each request. |
| `HOME`, `XDG_CONFIG_HOME`, `XDG_STATE_HOME`, `XDG_CACHE_HOME`, `XDG_DATA_HOME` | Warren mounts the home directory at a fixed path. |
| `PATH`, `LD_PRELOAD`, `LD_LIBRARY_PATH`, `LD_AUDIT`, `PYTHONPATH`, `PYTHONHOME`, `PYTHONSTARTUP`, `PYTHONUSERBASE`, `BASH_ENV`, `ENV` | They select the programs and libraries that the server loads. Change the image. |
| `OPEN_TERMINAL_CPU_LIMIT`, `OPEN_TERMINAL_CPU_COUNT`, `OPEN_TERMINAL_MEMORY_LIMIT`, `OPEN_TERMINAL_MEMORY_BYTES` | Warren sets them from the limits of the policy (section 6). |

A user template cannot set these names either. A make call or a change call with such a name gets the status 422. A user template also cannot set the names of `templates.base.env` and of `templates.base.lockedEnv` ([templates.md](templates.md), section 5.1).

A new version of warren can add a name to this table. A policy file that sets such a name is not valid for the new version. The new warren process then does not start (section 3). Remove such a name from the file before the upgrade.

`OPEN_TERMINAL_EXECUTE_TIMEOUT` must be a number of seconds from 1 to 300. Open WebUI stops a request after 300 seconds.

Warren sets four variables in each sandbox from the limits of the policy (section 6).

| Variable | Form | Example for a limit of `500m` and `2Gi` |
|---|---|---|
| `OPEN_TERMINAL_CPU_LIMIT` | A decimal number of processors, with a maximum of three decimal places | `0.5` |
| `OPEN_TERMINAL_CPU_COUNT` | A whole number: the CPU limit, rounded up. The minimum is 1. | `1` |
| `OPEN_TERMINAL_MEMORY_LIMIT` | A size in the text form of Kubernetes. The text can be different from the text of the policy file. | `2Gi` |
| `OPEN_TERMINAL_MEMORY_BYTES` | A whole number of bytes, with no unit | `2147483648` |

`OPEN_TERMINAL_MEMORY_LIMIT` has the text that Kubernetes gives for the size:

- The text can have a binary unit (`512Mi`), a decimal unit (`2G`, which is 2000000000 bytes), or no unit (`2147483648`).
- The text can be different from the text of the policy file. `1.5Gi` in the file gives `1536Mi`. `1024Mi` in the file gives `1Gi`.
- A program that needs a number reads `OPEN_TERMINAL_MEMORY_BYTES`.

Open Terminal 0.18.1 does not use these variables (`open-terminal-api.md`, section 8.6). The first process of the sandbox has them. This command prints them in a sandbox:

```bash
tr '\0' '\n' < /proc/1/environ | grep -E '^OPEN_TERMINAL_(CPU|MEMORY)_'
```

Do not print the full file. It also has the key of the sandbox.

Warren gives the limits to no system prompt. To give them to a model, write them as text in the value of `OPEN_TERMINAL_INFO`. With Open Terminal 0.18.1, a model gets that text through the tool `/info` (`open-terminal-api.md`, section 3.1). Open Terminal 0.18.1 also adds that text to its system prompt when `OPEN_TERMINAL_SYSTEM_PROMPT` has no value (`open-terminal-api.md`, section 8.6).

Open Terminal 0.18.1 does not give the variables that start with `OPEN_TERMINAL_` to a command of `POST /execute`, except `OPEN_TERMINAL_BROWSER_NO_SANDBOX` (`open-terminal-api.md`, section 8.6). Open Terminal 0.18.1 does not give the variables that start with `OPEN_TERMINAL_` to a shell of the user, except `OPEN_TERMINAL_BROWSER_NO_SANDBOX` (`open-terminal-api.md`, section 8.6).

## 9. User lists

```yaml
users: ["8f14e45f-ceea-467f-a0e6-1f3a4b5c6d7e", "0cc175b9-c0f1-46a8-b1e2-4a8d9e3f7b21"]
```

Open WebUI selects the users and groups of a terminal with its access grants. That is the primary control.
Open WebUI did not make the template of a file policy, and it keeps the access grants in its own database.
Cases E3, E4, and E8 of the end-to-end test examine the access grants of a file policy for users. They passed on 2026-12-25 with Open WebUI 0.13.4 (`protocol.md`, section 9.5).
The key `users` is a second control in warren. It is the list of the users who can have a sandbox of the policy.

- A value is the ID of a user in Open WebUI, not the name or the e-mail address.
- Warren compares the ID with the header `X-User-Id`, which Open WebUI sets on its server (`protocol.md`, section 6.1). Warren refuses a different user with status 403 before it starts a sandbox.
- For the scopes `model` and `shared`, all users of the list share one sandbox.
- Open WebUI shows the terminal to each user that has an access grant. A user who is not in the list sees the terminal and gets an error.
- A person who manages the connection in Open WebUI can open the sandbox of a user of the list. Open WebUI then sends the ID of that user.
- Warren has no data about groups. Use the access grants of Open WebUI for groups.

When you remove a user from the list, warren refuses the next request of that user. The volume stays.
A terminal that the user has open continues to operate, and the pod does not become idle. Send the stop operation for the instance to close the terminal. Refer to section 10.
When the pod has no open connection, it stops after its idle time.
Delete the instance in Open WebUI to delete the files.

## 10. Instance operations

A person who manages a terminal in Open WebUI can see its instances and send operations.

| Operation | Pod | Volume |
|---|---|---|
| Stop | Deleted | Kept |
| Restart | Deleted, then started again | Kept |
| Start | Started | Kept |
| Delete | Deleted | Deleted |
| Reset | Deleted | Deleted. Warren then makes a new, empty volume. |

After a delete or a reset, the next request of a user starts the sandbox again with an empty home directory.
The two operations do not start the sandbox.

- After a reset, the sandbox stays in the instance list as a stopped instance. Its empty volume counts for the limits. Warren has no database, thus the volume is the record of an instance that has no pod.
- The retention time of the policy applies to the empty volume, as to each volume that no sandbox uses (section 7.1). When warren deletes the volume, the sandbox is not in the instance list.
- After a delete, the sandbox is not in the instance list, and its volume does not count for the limits.
- A sandbox that has no volume is not in the instance list after a stop, a reset, or a delete. A sandbox with ephemeral storage usually has no volume.
- If the storage type of a policy changed from persistent to ephemeral, a sandbox can have a volume from the time before the change (section 11). That sandbox stays in the instance list as a stopped instance until a reset or a delete removes the volume. A reset makes no new volume for it.
- A scheduled reset (section 4.3) has the result of the reset operation. When the sandbox had no pod at the time of the reset, the new volume also keeps the `unused-since` value of the old volume. Thus the retention time continues to count.
- A reset and a scheduled reset first delete the old volume, then make the new volume. If the warren process stops between the two steps, the result is that of a delete: the sandbox is not in the instance list. Warren has no second record to repair this.
- At a stop signal, warren waits a maximum of 45 seconds for each scheduled reset that deleted a volume (section 4.3.5). Thus for a scheduled reset, this result occurs only when the process stops with no warning.
- The result is also that of a delete, and the operation gets an error, in three conditions. Kubernetes refuses the new volume for 30 seconds. Or the client goes away, and Kubernetes does not remove the old volume in 30 seconds. Or the Kubernetes API gives only errors for 30 seconds while warren waits for the removal of the old volume.
- Kubernetes can delete the volume and still give an error for the delete request, for example when the time for the reply ends. Warren then reads the volume again. If a read fails, warren tries again each second, for a maximum of 10 seconds. If the volume is gone or in deletion, a delete or a reset operation continues. If all reads fail, the operation gets an error, and the volume can be gone.

Open WebUI 0.13.4 has no control for the reset operation. A client of the management API can send it.

The instance list shows a sandbox that has a volume and no pod as stopped.
A sandbox stays on the account of the user that started it first, also when a different person starts it again.
If a manager starts a new sandbox of the scope `chat`, `model`, or `shared`, the sandbox is on the account of no user. It does not count for the limits of a user.
A start or restart operation waits while warren deletes the volume of the sandbox.
A stop operation waits while a start of the sandbox is in progress. It then stops the pod of that start.
A start or restart operation needs the proof of the runtime class of the policy ([isolation.md](isolation.md), section 4.3). Without it, the operation gets the status 503, and warren deletes no pod. A restart thus does not stop a sandbox whose runtime class has no proof.
A start or restart operation in the wait after 2 start failures gets the status 502 with the text `The sandbox did not start. Examine the log of warren.` Warren then makes no pod. A restart operation examines the wait before it stops the pod: in the wait, warren stops no pod ([isolation.md](isolation.md), section 7.3). For the same reason, a restart operation examines the network policies of a different owner ([isolation.md](isolation.md), section 3.6) and the limits `--max-sandboxes` and `--max-volumes` before it stops the pod. If one of them refuses the start, the pod continues. The status is 502 for a network policy and 503 for a limit. A restart thus does not stop a sandbox that cannot start again.
A delete or reset operation waits while a scheduled reset of the sandbox is in progress, a maximum of 70 seconds (section 4.3.5). It then operates on the new volume of that reset.

The stop, restart, delete, and reset operations give a notice to the open connections of the sandbox before warren deletes the pod ([isolation.md](isolation.md), section 7.2).

- An open WebSocket closes with the code 1012. The text is "The terminal stops: a management operation". For the restart operation, the text is "The terminal restarts: a management operation".
- An HTTP request in progress gets the status 503 with the same text, if warren sent no part of the response.
- The restart operation has the reason `api_restart` in the metrics and in the audit record. The other three operations have the reason `api`.

A stop operation does not prevent the next start. The next request of a user starts the sandbox again.
The browser client of Open WebUI possibly connects again after the code 1012, and the new connection starts a new pod. Thus a stop operation on a sandbox with an open terminal has a short effect only.
After a delete or a reset, the new pod has an empty home directory.
A WebSocket of a terminal session does not operate on the new pod, because the session was in the memory of the old pod. It closes with the code 4004, and the user opens a new terminal session.

## 11. Changes of the policy file

Warren reads the file again each 30 seconds. A restart is not necessary. Open terminals stay open, but a change of `maxLifetime`, of the network permissions, or of the policy list can stop a sandbox with an open terminal (table below).
Kubernetes can take one to two minutes to change the file of a mounted ConfigMap.
If the new file is not valid, warren writes an error to its log and continues with the previous policies.

| Change | Result |
|---|---|
| Image, resources, storage, environment, runtime class, node selector, tolerations, command, user ID, user namespace | Applies to pods that start after the change. A pod that operates keeps its settings. Send a restart operation to apply the change. A pod that operates keeps its runtime class, and continues while that class has the proof. A new class has no proof at first: a new pod of the policy starts after the first test of that class. After each change, warren writes a warning for each policy whose pods operate with a different class ([isolation.md](isolation.md), section 2.3.4). |
| Network: a new permission. This is a new item of `allow`, `egress` from `none` to `internet`, or `dns` from `false` to `true`. | Applies a maximum of 30 seconds after warren reads the file, also to the pods that operate. |
| Network: a removed permission. This is `egress` from `internet` to `none`, `dns` from `true` to `false`, or an item of `allow` that you remove or change. | Warren stops the sandboxes of the policy. An open connection gets the notice ([isolation.md](isolation.md), section 7.2), and the stop comes a maximum of 2 seconds later because of the notice. The next request starts them again with the new settings. A network plugin can let an open connection continue after a change, thus only a stop closes it. Warren compares complete items of `allow`. Thus each change of `ports`, `cidr`, `namespace`, or `podLabels` of an item stops the sandboxes, also a change that makes the item wider. To add a port or a network with no stop, add a second item. Refer to [isolation.md](isolation.md), section 7.1. |
| Idle time | Applies immediately, also to the pods that operate. |
| Maximum lifetime | Applies immediately, also to the pods that operate. At the next run of the reaper, warren stops each pod that is older than the new value, also a pod with an open terminal. The open connections get the notice ([isolation.md](isolation.md), section 7.2). |
| Retention time | Applies immediately, also to the volumes that exist. Refer to section 7.1. |
| User list | Applies to the next request. A terminal that is open stays open. Refer to section 9. |
| Storage type from persistent to ephemeral | New pods do not use the volume. The volume stays until its retention time, until a person deletes the instance, or until a scheduled reset (section 4.3). A scheduled reset deletes the volume and makes no new volume. A pod that has its home directory in the pod stops at a scheduled reset only when the time of the schedule is after the mark of that pod, thus after its creation (section 4.3.3). |
| Reset schedule (`reset`) | Applies at the next run of the reaper, also to the sandboxes that exist. No file goes away before the first time of the new schedule that comes after the change. Refer to section 4.3.3. |
| You remove a policy | Each chat that uses the terminal gets an error. Warren stops the pods of the policy a maximum of 32 seconds after it reads the file, also a pod with an open terminal. The 2 more seconds are for the notice. An open connection gets the notice ([isolation.md](isolation.md), section 7.2). Warren keeps the volumes. |
| The scope of a policy changes | Warren does the same as for a removed policy, for the pods and volumes of the previous scope. The retention time of the policy does not apply to the volumes of the previous scope. |
| The ID of a policy changes | Warren does the same as for a removed policy and a new policy. The volumes keep the old ID, and the sandboxes start with new, empty volumes. |
| You remove a policy, or change its ID, and a user template has the ID | The same as for each removed policy. The user template never gets the pods and the volumes of the policy ([templates.md](templates.md), section 8.5). |
| A new policy has the ID of a user template | The policy is in use, and not the user template. Warren stops the pods of the user template with the reason `no_policy`. Its volumes are volumes of the policy. Refer to [templates.md](templates.md), section 8.4. |
| `templates.enabled` | No effect until the next start of warren. Warren keeps the template rules that it had before, and writes an error to its log: "templates.enabled changed in the policy file. Start warren again to apply the change." The policies and the defaults of the new file apply to the policies of the file. |
| Other keys of `templates` (the template rules) | Apply at the read of the file, if `templates.enabled` did not change. A user template that violates the new rules becomes blocked: it starts no sandbox, and its pods continue. If its network profile is gone, or permits less, warren stops its pods with the reason `network_changed` ([templates.md](templates.md), sections 3.4 and 6). |

### 11.1 Volumes of a removed policy

Rule: the removal of a policy from the file never deletes data. Only an explicit cleanup operation deletes the volumes of that policy.
This rule applies to a file policy. The delete of a user template deletes its volumes (section 4.4).

Warren keeps the volumes that have no policy, and writes their number to its log after each change of the file.
The retention time does not apply to these volumes. Open WebUI does not show them, because the template does not exist.
If you put the policy back, its sandboxes find their volumes again. The retention time then starts again (section 7.1).

Warren removes the mark of the scheduled reset (section 4.3.3) from a volume and a pod that have no policy. The same applies when the scope of the policy is different from the scope of the object.
Thus a policy that comes back into the file adds its schedule again as a new schedule. Warren does not reset its volumes before the first time of the schedule after the return. It does not do the resets that were due while the policy was not in the file.

The cleanup operation is a command of the administrator. It deletes all volumes of one policy:

```bash
kubectl -n <sandbox namespace> delete pvc -l 'warren.coderpunch.io/template=<policy id>,warren.coderpunch.io/source!=template'
```

The label `source` keeps the volumes of a user template with the same ID. The command also deletes a volume with no such label: a version of warren before this label made it.

To see the volumes first, use `get` in place of `delete` in the command.
Warren stops the pods of a removed policy, thus no pod uses these volumes.

## 12. Kubernetes objects

Warren makes these objects in the sandbox namespace. Each object has the label `app.kubernetes.io/managed-by=warren`.

| Object | Name | Life |
|---|---|---|
| Pod | `wr-` and 40 hexadecimal characters | From the first request to the stop. |
| Secret | The pod name, `-`, and 8 hexadecimal characters | The same as its pod. It has the API key of that pod. |
| PersistentVolumeClaim | The pod name | Refer to section 7.1. |

The labels `warren.coderpunch.io/template`, `/scope`, and `/owner` give the policy, the scope, and a digest of the user ID.
The label `warren.coderpunch.io/source` tells what made the object: `file` for a policy of the file, and `template` for a user template. The network policy of a pod also has it. An object with no such label, or with a different value, is an object of a file policy. Warren changes the value one time only: from `template` to `file`, when a policy of the file starts a sandbox on a volume of a user template ([templates.md](templates.md), section 8.4). That change gives an audit record (section 13).
The annotations `warren.coderpunch.io/context-id` and `/created-by` give the context and the user that started the sandbox first.
The annotation `warren.coderpunch.io/stop-reason` on a pod means that warren decided to stop the pod. The value is the reason of the stop. Warren writes it before the delete request, for each stop that is not an idle stop ([isolation.md](isolation.md), section 7.2). A different warren process reads it and gives the notice to its own connections. Warren gives no new connection to a pod with this annotation.
The annotation `warren.coderpunch.io/reset-schedule` on a volume, and on a pod that has its home directory in the pod, is the mark of the scheduled reset (section 4.3.3). Warren writes it only for a policy that has a schedule.

The service account of warren needs these permissions in the sandbox namespace.
The Helm chart makes the Role and the RoleBinding with these permissions ([install.md](install.md), section 9.2):

| Resource | Verbs |
|---|---|
| `pods` | `get`, `list`, `watch`, `create`, `delete`, `patch` |
| `secrets` | `get`, `list`, `create`, `delete`, `patch` |
| `persistentvolumeclaims` | `get`, `list`, `watch`, `create`, `delete`, `patch` |
| `networkpolicies` (`networking.k8s.io`) | `get`, `list`, `create`, `update`, `patch`, `delete` |

With `templates.enabled: true` at the start of warren, warren keeps each user template in one ConfigMap in the sandbox namespace ([templates.md](templates.md), section 9):

| Object | Name | Life |
|---|---|---|
| ConfigMap | `warren-template-` and the template ID | From the make call to the end of the delete of the template. |

The ConfigMap has the labels `app.kubernetes.io/managed-by=warren` and `warren.coderpunch.io/kind=template`, and not the labels `template`, `scope`, and `owner` of a sandbox object. The key `template.json` has the data of the template. The annotation `warren.coderpunch.io/deleting` marks a template in deletion. Its value is the time of the delete call.
With `templates.enabled: true`, the service account also needs this permission. The Helm chart adds it to the Role when the value `templates.rbac` is true. With `templates.rbac: null` (the default), the chart adds it when the chart makes the policy ConfigMap and the value `policies` has `templates.enabled: true` ([install.md](install.md), section 5.3):

| Resource | Verbs |
|---|---|
| `configmaps` | `get`, `list`, `watch`, `create`, `update`, `delete` |

At its start, warren asks Kubernetes for each of these permissions. If one is absent, warren stops with a message that names it. Warren asks for the permission for `configmaps` only with `templates.enabled: true`.
The network policies and the test pod of warren are in [isolation.md](isolation.md), section 9.

## 13. Metrics and audit records

| Metric | Meaning |
|---|---|
| `warren_volumes` | The number of volumes at this time. |
| `warren_volume_deletes_total{reason}` | Volumes that warren deleted. The reason is `api`, `retention`, `start_failed`, `unbound`, `scheduled_reset`, or `template_deleted`. `scheduled_reset` is the scheduled reset (section 4.3). `template_deleted` is the delete of a user template (section 4.4). |
| `warren_sandbox_creates_total{result="volume_limit"}` | Starts that warren refused because of a volume limit. |
| `warren_sandbox_creates_total{result="rules"}` | Starts that warren refused because a user template violates the template rules (section 4.4). |
| `warren_build_info{version}` | The version of the build of warren. The value is always 1. |
| `warren_sandbox_reaps_total{reason}` | Pods that warren stopped. The reasons are `idle`, `failed`, `not_ready`, `max_lifetime`, `scheduled_reset`, `api`, `api_restart`, `bad_key`, `stuck`, `volume_gone`, `no_policy`, `other`, and the reasons of [isolation.md](isolation.md), section 7. `max_lifetime` is the maximum lifetime (section 4.2). `scheduled_reset` is the scheduled reset (section 4.3). `api_restart` is the restart operation (section 10). `template_deleted` is the stop of a pod of a user template in deletion. `other` is the stop of a pod whose annotation `warren.coderpunch.io/stop-reason` has a reason that warren does not know, for example from a different version of warren. |
| `warren_scheduled_resets_total{result}` | Scheduled resets that ended. The result is `done`, `dropped` (the reset did not start), or `failed`. Refer to section 4.3.5. |
| `warren_scheduled_resets_due` | The sandboxes that the last run of the reaper found due for a scheduled reset. This includes the sandboxes that wait for the delete delay, for a pod in deletion, or for a worker, and the resets in progress. |
| `warren_proxy_errors_total{kind}` | Requests that warren could not send to a sandbox. The kinds are `limit`, `not_ready`, `rules`, `backend`, `upstream`, and `stopped`. `stopped` is a request or a WebSocket that got the notice of a stop ([isolation.md](isolation.md), section 7.2). A client that goes away while its sandbox starts, or while warren connects to the sandbox, is not in the count. Its audit record has the detail `client went away`. `rules` is a start that the template rules refused (section 4.4). `not_ready` also counts a request for a user template that warren cannot read, a request before warren read the user templates, and a request for a runtime class with no proof. `backend` also counts a request in the wait after start failures ([isolation.md](isolation.md), section 7.3). |
| `warren_network_test_proven{runtime_class}` | The result of the test of the network plugin for each runtime class in use: 1 for a class with the proof, and 0 for a class with no proof. The label is empty for a pod with no runtime class. Use this metric for an alert: `/readyz` has the status 200 when one class has the proof ([isolation.md](isolation.md), section 4.4). |
| `warren_network_test_last_result_timestamp_seconds{runtime_class}` | The time of the last test of the network plugin that had a result, for each runtime class in use (Unix time). A class with no such test since the start of warren has no series. Use this metric for a second alert: a time that is older than 2 hours shows that the tests of the class have no result ([isolation.md](isolation.md), section 4.4). |

Warren writes an audit record (`"log":"audit"`) when it makes a volume and when it deletes a volume. The record has the sandbox name, the policy, and the context.
The record of a new volume also has the user and the size. The record of a deleted volume also has the reason.

- The record `volume created` has the field `reason` when warren makes the volume in place of a deleted volume. The reason is `reset` (the reset operation), `unbound` (section 7.1), or `scheduled_reset`. The record of the first volume of a sandbox has no reason.
- The record `volume deleted` of a scheduled reset also has the field `schedule_time`: the time of the schedule in RFC 3339 form.
- The record `sandbox deleted` of a pod that a scheduled reset stopped has the reason `scheduled_reset`.
- The records `sandbox deleted` and `volume deleted` of the delete of a user template have the reason `template_deleted`.
- The record `a file policy uses the volume of a user template. The volume is now a volume of the file policy.` has the sandbox name, the policy, the context, and the user (section 12).

Warren also writes these audit records for the user templates (section 4.4). A call of the management API has no user identity, thus these records are the only record in warren of a write call.

| Message | When | Fields |
|---|---|---|
| `template created` | A make call is successful. | `template` (the ID), `scope`, `image` (`true` if the template sets an image), `network_profile`, and `variables` (the names of the variables, in the order of the names). |
| `template changed` | A change call is successful. | The fields of `template created`, and `changed`: the names of the fields that have a new value. |
| `template delete started` | A delete call writes the annotation `warren.coderpunch.io/deleting`. | `template`, and the numbers of `pods` and `volumes` of the template at that time. |
| `template deleted` | The reaper deletes the ConfigMap of the template. | `template`. |
| `template write refused` | With the function on, a write call gets a status of 400 or more. | `template` (only if the ID has the form of a UUID), `operation` (`create`, `change`, or `delete`), `status`, and `field` (for the status 422 of a field). |

- The record `template write refused` has the level warning. The other four records have the level info.
- With the user templates off (section 4.4), warren writes no record of this table. The write calls then get the replies of read-only templates.

No record has the name of a template, the text of its image, or the value of a variable. A user selects these texts.

## 14. Network

```yaml
network:
  egress: none
  dns: true
  allow:
    - cidr: 203.0.113.0/24
      ports: [443]
    - namespace: databases
      podLabels: {app: postgres}
      ports: [5432]
```

| Key | Default | Function |
|---|---|---|
| `egress` | `internet` | `internet` permits public addresses. `none` permits no connection. |
| `dns` | `true` for `internet`, `false` for `none` | Permits name lookups with the DNS service of the cluster. |
| `allow` | None | More destinations. Refer to section 14.1. |

No policy can permit a connection to a sandbox. Only warren can connect to a sandbox.
The `internet` mode does not permit private networks and the addresses of the cluster. Refer to [isolation.md](isolation.md), section 3.3.

### 14.1 Destinations

An item of `allow` has one of two forms:

| Form | Keys | Use |
|---|---|---|
| Network | `cidr` | A destination that is not in the cluster, for example a database server in a private network. |
| Pods | `namespace` and `podLabels` | Pods of the cluster. |

The optional key `ports` limits an item to these TCP and UDP ports. Without it, the item permits all ports. A maximum of 16 ports is possible.
For pods of the cluster, give the port of the pod, not the port of the service.

- A `cidr` is a network with a prefix length, for example `10.20.0.0/16` or `2001:db8::/32`. Warren refuses the network of all addresses.
- `podLabels` is necessary with `namespace`. A list with no labels would select all pods of the namespace.
- A file can have a maximum of 32 items in one `allow` list.

An item of `allow` can permit a private address. Use it with care: a sandbox runs code that you do not control.

### 14.2 What the modes mean

- `egress: internet`: a user or a model can get data from the internet and send data to the internet. All connections come from the addresses of your cluster.
- `egress: none`: the sandbox can open no connection. Package installation and downloads do not operate.
- `egress: none` with `dns: true`: the sandbox can ask the DNS service only. Data can go out in DNS questions.

Open WebUI shows the network settings of a file policy as `internet`, `none`, or `custom`. `none` means no connection and no DNS.
A user template shows the name of its network profile ([templates.md](templates.md), section 3.4). The name rules of the profiles keep the words `internet`, `none`, and `custom` exact.

### 14.3 The network settings of the defaults

- A policy that sets `egress` replaces all network settings of `defaults`. It gets no `dns` value and no `allow` list from them.
- A policy that sets only `dns` or `allow` keeps the `egress` mode of `defaults`.

Thus `egress: none` in a policy always means none. And if `defaults` has `egress: none`, a policy that adds one destination does not get internet access.

## 15. Command, user ID, and user namespace

```yaml
image: registry.example/terminal-alpine:1
command: ["/sbin/tini", "--", "/usr/local/bin/python3", "-I", "-u", "-m", "open_terminal"]
runAsUser: 1000
userNamespace: true
```

| Key | Function |
|---|---|
| `command` | The start command. The first item must be an absolute path. Warren adds the arguments `run --host 0.0.0.0 --port 8000`. The program gets each item as the file has it: Kubernetes does not replace `$(NAME)` in an item. |
| `runAsUser` | The user ID of the processes. It must not be 0. The group ID is always 1001. |
| `userNamespace` | `true` gives the pod its own range of user IDs on the node. The cluster must support user namespaces. With `true`, use a `runAsUser` value from 1 to 65535. Refer to [isolation.md](isolation.md), section 2.2. |

Refer to [isolation.md](isolation.md), section 2, for the default command and for the security settings that a policy cannot change.

Do not change `runAsUser` for a policy that has volumes. The files of a volume keep the user ID of the sandbox that made them, and a different user ID cannot change them.
To change the user ID, delete the instances first.

If a container cannot start with the image and the command of its policy, warren writes the message of Kubernetes to its log.
After 2 minutes, warren stops the pod.
