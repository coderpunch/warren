# Specification 05: scheduled reset

Status: approved. The owner decided open items O1, O2, O3, O4, and O7 on 2026-11-28. The owner approved the design on 2026-12-04, with the recommended option of each open item of section 7. The work is implemented. The parts for specification 06, the rules and the tests for the user templates (sections 3, 4.4, and 4.5), are implemented with the work of specification 06. The time of this work is in the key `timeout-minutes` of `e2e.yml` of specification 01. The check `storage` with the scheduled reset passed in the run of that workflow on 2026-12-25.

## 1. Purpose

`feature-parity.md`, section 7, had this row with the plan value "Later" before the decisions of 2026-11-28:

> Scheduled reset. The orchestrator clears the files at a set time, each week, each month, or on a cron schedule. An administrator sets it in the orchestrator interface.

The public documentation gives these facts (`docs.openwebui.com/features/open-terminal/terminals/orchestration/`, section "Idle Cleanup, Lifetime and Scheduled Resets", read on 2026-11-28):

- A reset schedule clears the files of a terminal and refreshes its instances, also the instances that are in use.
- The schedule is a date and time for one reset, `@weekly`, `@monthly`, or a cron expression with five fields. A time zone is optional.
- An administrator sets the schedule in the template editor of the administrator interface of the orchestrator.

At this time, warren deletes the files of a sandbox in two conditions only. A client sends the reset or the delete operation. Or no sandbox used the volume for the retention time of its policy (`policies.md`, section 7.1).
Warren has no function that deletes files at a set time.
This work lets an administrator give a schedule to a policy. At each time of the schedule, warren clears the files of all sandboxes of that policy.

## 2. Requirements

| No. | Requirement |
|---|---|
| R1 | A policy can have a schedule: one date and time, each week, each month, or a cron expression, with a time zone. |
| R2 | At a time of the schedule, warren stops each sandbox of the policy and deletes its files. Open requests and open WebSockets do not prevent this. |
| R3 | A sandbox that has a volume, and whose policy has persistent storage, stays in the instance list as a stopped instance. It has a new, empty volume. The next request of a user starts it again with an empty home directory. Each other sandbox keeps no volume. It is not in the instance list after the reset (`policies.md`, section 10). The exception is a sandbox with a pod that continues (section 4.3.2, step 6). |
| R4 | One time of the schedule causes a maximum of one reset of a sandbox. Warren does not reset a volume or a pod for a time of the schedule that is before its creation. A reset deletes all files that the sandbox has at the time of the reset. A reset can be late (R6, R8). It then deletes also the files that a user wrote after the time of the schedule. |
| R5 | When an administrator adds or changes a schedule, no file goes away before the first time of the new schedule that comes after the change. A policy that comes back into the file adds a schedule (section 4.5). |
| R6 | If warren does not operate at a time of the schedule, it does the reset after its start. |
| R7 | The state is in Kubernetes objects. A restart of warren loses no mark and no reset that is due. At a stop with a signal, warren completes each reset that deleted a volume (section 4.3.5). A process can stop with no warning between the delete of a volume and the new volume. The result is then that of a delete (`policies.md`, section 10). Open item O5 applies. |
| R8 | The delete delay of `--volume-delete-delay` applies. Warren does no scheduled reset for that time after its start and after a change of the policy file. |
| R9 | Warren never does a scheduled reset for a volume or a pod that has no policy. The same applies when its policy has a different scope (`policies.md`, section 11.1). |

## 3. Configuration

```yaml
policies:
  - id: classroom
    name: Classroom sandbox
    scope: user
    reset:
      schedule: "0 4 * * 1"
      timeZone: Europe/Berlin
```

| Key | Necessary | Default | Function |
|---|---|---|---|
| `reset.schedule` | Yes, if `reset` is there | | `@weekly`, `@monthly`, a cron expression with 5 fields, one date and time, or `none`. Section 3.1 gives the exact forms. |
| `reset.timeZone` | No | `UTC` | A name of the IANA time zone database, for example `Europe/Berlin`. Section 3.1 gives the rules. |

The key `reset` is also possible in `defaults`. A policy that sets `reset` replaces the two values of `defaults`. The two keys do not merge.
A policy can turn off the schedule of `defaults` with `reset: {schedule: "none"}`. The value `none` is also permitted in `defaults`. It has no effect there.
The key `reset` with no key `schedule` is an error. An unknown key in `reset` is an error. Each error gives the line number (`policies.md`, section 3).

Templates of users (specification 06):

- The key `reset` is also a key of `templates.base` (specification 06, section 4). The values of `defaults` apply first, then the values of `base`.
- That schedule applies to each template of a user. A user cannot set a schedule, and cannot turn it off.
- A write of a user template is not a change of the policy file. It does not start the delete delay (specification 06, section 7.3).
- Open items O11 and O14 apply.

### 3.1 Schedule values

| Value | Meaning |
|---|---|
| `@weekly` | Sunday at 00:00. The same as `0 0 * * 0`. |
| `@monthly` | Day 1 of the month at 00:00. The same as `0 0 1 * *`. |
| Cron expression | Five fields: minute, hour, day of the month, month, day of the week. |
| One date and time | One reset at that time, for example `2027-01-04T04:00`. The rules below give the exact forms. |
| `none` | No schedule. The time zone has no effect. |

The documentation does not give the day and the time of `@weekly` and `@monthly`. Warren uses the usual meaning of these words in cron.

Rules for all values:

- The value must be a YAML string (`policies.md`, section 3). The decoder reads it with the function `text` of `internal/policy/decode.go`. It does not examine the quotation marks.
- Put each value in quotation marks. Without them, the YAML library refuses `@weekly` and `@monthly`: the character `@` cannot start a plain value.
- Without them, YAML reads a date and time with seconds and with `Z` or an offset as a time value. The function `text` refuses that value, and its message tells the administrator to add the quotation marks.
- A cron expression and the value `none` are valid with quotation marks and with none. The chart of specification 02 writes a cron expression with none (specification 02, section 4.4).

Rules for one date and time:

- The value has the form `YYYY-MM-DDThh:mm` or the form `YYYY-MM-DDThh:mm:ss`. After it comes nothing, `Z`, or an offset of the form `+hh:mm` or `-hh:mm`. The offset has the hours 00 to 23 and the minutes 00 to 59. The letters `T` and `Z` are upper-case letters.
- Each other form is an error. Examples are a date with no time, a space in place of `T`, and a fraction of a second. More examples are the hour 24, and the offsets `+01` and `+0100`.
- `time.Parse` accepts a fraction of a second that its layout does not have. Thus `Parse` examines the length and the characters of the value before it calls `time.Parse`.
- A value with no offset is a local time in the time zone of `reset.timeZone`. A value with an offset or with `Z` is an exact time, and `reset.timeZone` has no effect.
- A time that is in the past when warren reads it the first time causes no reset. The mark of section 4.2 gives this result: its time is after that time.

Rules for a cron expression:

- A field is `*`, a number, a list with `,`, a range with `-`, or a step with `/`. Names of months and days are not permitted. The only permitted words that start with `@` are `@weekly` and `@monthly`.
- The numbers of a field must be in its range: minute 0 to 59, hour 0 to 23, day of the month 1 to 31, month 1 to 12.
- The day of the week is a number from 0 to 7. The numbers 0 and 7 are Sunday.
- The minute field must be one number. Thus a schedule has a maximum of one time in each hour.
- A day field is open only when its text is `*`. Each other form is a restricted field, also `*/2` and `1-31`.
- If the two day fields are restricted, a day agrees when one of the two fields agrees. If one day field is open, the other day field decides.
- Some cron programs read `*/2` as an open field. Warren does not.
- An expression that has no time in the calendar is an error, for example day 30 of month 2.
- The check for that error uses no clock. An expression has no time when three conditions are true together. The day of the week is open. The day of the month is restricted. No listed month has a listed day. For this check, month 2 has 29 days.

Time zone rules:

- An unknown name is an error. An absent key gives `UTC`.
- The name `Local` and an empty name are errors. `time.LoadLocation` accepts them, and the result of `Local` depends on the environment of the process.
- The binary contains a copy of the time zone database (the package `time/tzdata`). Go uses the copy only when it finds no database on the system (`go doc time.LoadLocation`).
- Thus an image with no database gives no error for a correct name. When the image has a database, the rules of a zone come from the image.
- The rules below apply to each local time: the two words, a cron expression, and one date and time with no offset.
- A local time that does not exist on a day, because the clocks go forward, moves later by the size of the change. For example, 02:30 becomes 03:30 when the clocks go from 02:00 to 03:00. Open item O9 applies.
- A local time that occurs two times on a day, because the clocks go back, is one time of the schedule: the first one.

## 4. Design

### 4.1 Package `internal/schedule`

A new package with no dependency outside the standard library. Rule 5 of `CONTRIBUTING.md`, section 6, applies: the project adds no cron library.

```go
// Parse reads a schedule value and a time zone name. It reads no clock.
func Parse(value, zone string) (*Schedule, error)

// None reports whether the schedule is the value "none". Such a schedule
// has no time.
func (s *Schedule) None() bool

// Prev returns the last time of the schedule that is not after t. It
// returns the zero time if the schedule has no such time.
func (s *Schedule) Prev(t time.Time) time.Time

// Next returns the first time of the schedule that is after t. It returns
// the zero time if the schedule has no such time.
func (s *Schedule) Next(t time.Time) time.Time

// String returns the canonical text of the schedule. The annotation of
// section 4.2 has this text.
func (s *Schedule) String() string
```

`Prev` looks back a maximum of 9 years, and `Next` looks forward a maximum of 9 years.
A cron expression that `Parse` accepts has a time in each period of 9 years. The longest interval is 8 years: from 29 February 2096 to 29 February 2104.
`Parse` does not call `Prev`. Its check is the calendar check of section 3.1. Thus the result of `Parse` does not depend on the date.
For one date and time, `Prev` returns that time if it is not after `t`. If it is after `t`, `Prev` returns the zero time, and no object is due.
For one date and time, `Next` returns that time if it is after `t`. If not, it returns the zero time.
Only the log record of section 4.4 uses `Next`. No rule of section 4.2 uses it. Open item O6 applies.

The value `none`:

- `Parse("none", zone)` returns a schedule that is not nil. `None` returns `true` for it. `Prev` and `Next` return the zero time.
- `Parse` examines the name of the time zone also for `none`.
- `Spec.Reset` is nil when the policy sets no key `reset`. `overlay` copies each `Reset` value that is not nil, also a `none` schedule.
- Thus `none` in a policy replaces the schedule of `defaults`, and a policy with no key `reset` gets the schedule of `defaults`.
- In this document, "the policy has no schedule" means: `Spec.Reset` of the complete policy is nil, or its `None` returns `true`.

The text of `String`:

| Form | Text | Example |
|---|---|---|
| `@weekly`, `@monthly`, and a cron expression | The five fields in the normal form, one space, and the name of the time zone | `0 4 * * 1-5` in `Europe/Berlin` gives `0 4 * * 1,2,3,4,5 Europe/Berlin` |
| One date and time | The time in UTC, in RFC 3339 form with seconds and `Z`. No name of a time zone. | `2027-01-04T04:00` in `Europe/Berlin` gives `2027-01-04T03:00:00Z` |
| `none` | `none`. No annotation has this text. | |

- The normal form of a field: the text `*` stays `*`. Each other field is the list of its numbers in increasing sequence, with `,` between them. It has no range and no step.
- The day of the week 7 becomes 0. The two words become their fields: `@weekly` gives `0 0 * * 0`.
- The name of the time zone is the text of `reset.timeZone`. For an absent key, it is `UTC`.
- The text never has the character `|`.
- Thus two values with the same meaning give the same text. A change from `@weekly` to `0 0 * * 0` writes no new mark.
- The form of the text must not change in a subsequent version of warren. A different text writes each mark again (rule 2 of section 4.2). Warren then does not do a reset that it missed.

Local times near a change of the clocks:

- `time.Date` does not guarantee its result for a local time that does not exist, or that occurs two times (`go doc time.Date`). Thus the package examines that result.
- For a local time `W`, the package calculates two candidates. Each candidate reads `W` with one offset: the offset of the zone 24 hours before `W`, and the offset 24 hours after `W`.
- A candidate is correct when its local date and time in the zone are equal to `W`.
- With one or two correct candidates, the time is the earlier correct candidate.
- With no correct candidate, `W` is in a gap. The time is then the candidate with the offset from before the change. This is the rule of section 3.1.

### 4.2 The mark of a volume or a pod

A scheduled reset must not use the age of the files only: that breaks R5.
Thus each object that a schedule can reset gets a mark. The mark records from which time the schedule applies to the object.
In this document, "the mark" is always this annotation. The value `resetting` is not a mark. It is a field in the memory of one process.

Annotation: `warren.coderpunch.io/reset-schedule`. Value: the text of `Schedule.String`, the character `|`, and a time in UTC in RFC 3339 form (the constant `timeFormat`).
An example is `0 4 * * 1 Europe/Berlin|2027-01-04T03:00:10Z`.

| Object | Mark |
|---|---|
| A volume (PersistentVolumeClaim) | Yes. This includes a volume of a policy that has ephemeral storage at this time (`policies.md`, section 10). |
| A pod that has its home directory in the pod. The function `usesVolume` returns `false` for it. | Yes |
| A pod that has its home directory on a volume | No. The volume has the mark. |

The object decides, and not the storage type of the policy at this time. A change of the storage type applies only to new pods (`policies.md`, section 11). Open item O8 applies.

Warren writes the mark when it makes an object of a policy that has a schedule:

- `buildVolume` adds the annotation with the schedule text of the policy and the time of `m.now()`. Thus a volume of a start, of `replaceVolume`, and of `emptyVolume` has its mark from its creation.
- `buildPod` adds the annotation in the same way for a pod that has its home directory in the pod.
- For a policy with no schedule, the two functions add no annotation.

Rules. The reaper applies them at each run, to each volume and to each pod that has its home directory in the pod. An orphan is an exception (section 4.5).

1. The policy has no schedule: remove the mark, if the object has one.
2. The object has no correct mark for the schedule of the policy. Write the mark with the time `now`. Do nothing more for the object in this run.
3. The object has a correct mark with the time `M`. Calculate `D = Prev(now)`. The object is due when `D` is after `M`.

The time `now` of these rules:

- `now` is the value of `m.now()` that `reapSchedules` reads for the object, after it reads the policy of the object.
- `now` is not the time that `Reap` reads at its start. `reapSchedules` is the last part of a run. The API calls of the run, and the notice wait of specification 04, come before it.
- A start can make an object in that interval. The mark of that object is after the start time of the run. A mark with the start time of the run can be before the creation of an object.
- A change of the policy file can come in that interval. A mark with the start time of the run can be before that change. That breaks R5.

The sequence of `reapSchedules` gives that value:

1. Read the volumes and the pods from the cache.
2. For each value of the label `template` of these objects, read the policy one time with `m.cfg.Policies.Get`.
3. After that read, call `m.now()` one time. The result is `now` for each object of that policy in this run. Calculate `Prev(now)` one time.
4. Apply the rules to each object of that policy.

A mark is not correct in each of these conditions:

- The object has no mark.
- The mark has no valid form: it has no character `|`, or its time is not in RFC 3339 form.
- The schedule text of the mark is different from the text of `Schedule.String` of the policy.
- The time of the mark is in the future. A clock that was wrong can give such a time.

The time of a mark is in the future only when it is more than 1 minute after `now` (the constant `markClockSkew`). Two warren processes can have clocks that are not equal.
A mark with a time in that minute is correct. Its object is not due: `D` is not after `M`.

Warren never uses a mark that is not correct as a time. An object with such a mark is not due. This is the rule of `reapVolumes` for the annotation `unused-since`.

An object that warren makes while its policy has a schedule has the time of its creation as `M`. For each other object, rule 2 gives `M`. That time is after the read of the object from the cache. Thus `M` is never before the creation of the object.
A volume that warren makes a short time before a time of the schedule has `M` before `D`. Thus warren resets it for that time (R2).
After a reset, the old object is gone. The new volume, or the next pod, gets its mark at its creation, with a time after `D`. Thus one time of the schedule gives one reset (R4).
After a change of the schedule, rule 2 writes a new mark. Thus R5 is true.
After a time with no warren process, `D` is after `M` for each object that missed a reset. Thus R6 is true.

The patch of rule 1 and of rule 2:

- The patch has the resource version of the object in the cache, as `markVolume` does. A conflict is not an error. The next run applies the rule again.
- When `reapVolumes` changed the mark `unused-since` of the volume in the same run, the patch has the resource version after that change. The cache can have the old version. Without this rule, the mark of an orphan stays one run longer (section 4.5).
- A conflict is usual when `persistActivity` changed the object in the same run. The cache can then have the old version. The mark comes one run later.
- A late mark is safe: an object with no correct mark is never due.
- `reapSchedules` calculates `Prev(now)` one time for each policy in a run, and not for each object (step 3 of the sequence).
- `resetDue` of section 4.3.2 uses the same limit of 1 minute for the time of a mark. Its `now` is the value of `m.now()` at its call.

Two warren processes can operate at the same time, for example in a rollout (specification 02, section 4.6):

- With the same policy file, the two processes write the same schedule text, and the difference of the two times is small. One of two patches gets a conflict.
- The time of a mark comes from the clock of the process that writes it. A difference between two clocks moves the limit of R4 by that difference.
- Each process reads the policy file itself. Kubernetes changes the mounted file of each pod at a different time (`policies.md`, section 11). A process that cannot read a new file keeps its previous policies.
- Thus the two processes can have different schedule texts for some time. Rule 2 then makes each process replace the mark of the other process at each run.
- In that period, an object is usually not due, and warren does no reset for a time of the schedule in that period. Each object gets two writes in each interval of the reaper.
- This agrees with R5: a change of the schedule is complete when each warren process has the new file. The first reset comes at the first time of the schedule after the last write of the mark.
- The period is usually one to two minutes. It has no limit when a rollout does not complete.
- Open item O13 applies.

### 4.3 What a reset does

For a volume that is due, warren does the steps of the reset operation of the management API (`clear` with `keep` = `true`). The conditions of section 4.3.2 apply in addition.

- It stops each pod of the sandbox that uses the volume. Step 6 of section 4.3.2 gives the rule for a pod that has its home directory in the pod.
- It deletes the volume, and makes a new, empty volume with the settings of the policy.
- The sandbox stays in the instance list as a stopped instance, and it stays on the account of the same user (`policies.md`, section 10).
- Warren does not start the sandbox again. The next request of a user does that.

A sandbox that has its home directory in the pod usually has no volume. The due object is its pod. Warren stops that pod with `deletePod`.
The files go away with the pod, and the sandbox is not in the instance list (R3).

A volume of a policy that has ephemeral storage at this time is due as each other volume (section 4.2).
Its reset deletes the volume. It makes no new volume: `emptyVolume` makes a volume only for a policy with persistent storage.
A pod of that sandbox usually has its home directory in the pod. The reset stops that pod only when the pod is due with its own mark (section 4.3.2, step 6).
A sandbox with no pod that continues is then not in the instance list. That is the result of the reset operation for it (`policies.md`, section 10). Open item O8 applies.

If warren cannot make the new volume, the result is that of the delete operation, as `policies.md`, section 10, describes. Warren writes an error to its log (section 4.3.4).

The retention time must continue to count for a sandbox that no person uses. The new volume has no annotation `unused-since`. Without a rule, its retention time starts again at each reset.
Thus, when the sandbox had no pod at the time of the reset, the new volume gets the `unused-since` value of the old volume. The owner decided this rule (open item O7).
`emptyVolume` gets a parameter for this value. The reset operation of the management API does not use it.
"No pod at the time of the reset" means: step 6 of section 4.3.2 found no pod that uses the volume. `remove` returns this fact in its result `hadPod`.
The value comes from the volume of the read of step 7. That volume is the result `old` of `remove`.
`clear` gives the `unused-since` value of `old` to `emptyVolume` only when `hadPod` is `false`. If `old` has no such annotation, the new volume has none.

An installation with a schedule and no retention time keeps one empty volume for each sandbox that a user started one time. The documentation must say this. It must recommend a retention time together with a schedule.

Each time of the schedule also resets a volume that no pod used after the last reset. The mark of that volume is before that time (rule 3), and warren keeps no record that a volume is empty.

- For such a volume, one time of the schedule gives one delete request, one create request, and two audit records.
- This work has no end when the policy has no retention time.
- With the volume binding mode `WaitForFirstConsumer`, such a volume has no storage (`policies.md`, section 7.2). The work is then only in the API server.
- The documentation must give this work. Open item O10 applies.

#### 4.3.1 The queue

The reaper does not do the reset in its own run. One reset waits for the end of a pod and for the removal of a volume (section 4.3.4). The reaper must not wait for that time.

The function `reapSchedules` applies the rules of section 4.2 to each object. An object that rule 3 finds due goes into the queue.
The conditions of this table prevent that. The object is then not due in this run:

| Condition | Cause |
|---|---|
| The object has a deletion time. | The object goes away. `reapVolumes` and `Reap` also do not examine such an object. |
| A pod of the sandbox has a deletion time. | The volume cannot go away before that pod. A pod on a node that does not answer can stay in deletion with no limit (`policies.md`, section 7.5). |
| The sandbox has a start, a reset, or a volume change in progress. | These are the conditions of `reapVolumes`: `starting`, `creating`, `resetting`, and `volumeBusy`. |
| The delete delay applies. | Section 4.4. |
| The name of the sandbox is in the set of the queue. | A sandbox is in the queue one time only. |
| The failure record of the sandbox gives a wait time that is not complete. | Section 4.3.4. |
| Warren stops. | Section 4.3.5. |

```go
// resetItem is one entry of the queue of scheduled resets.
type resetItem struct {
	name   string    // the sandbox name. It is the key of the queue.
	volume bool      // true: the due object is the volume. false: it is the pod.
	uid    types.UID // the UID of the due object
	mark   string    // the value of its annotation reset-schedule
	since  time.Time // the value of policiesSince() in the reaper run
	// template is the label template of the object, for the warning and
	// the error of section 4.3.4. The object can be gone at that time.
	template string
}
```

- The Manager has a list of entries in the sequence of their arrival (`resetQueue []resetItem`) and a set of sandbox names (`resetQueued map[string]bool`). `m.mu` protects the two.
- A name is in the set from the moment the reaper adds the entry until a worker ends the entry, with each result.
- The reaper adds an entry in a hold of `m.mu` and continues. It never waits for a worker. The list has no maximum size: it has a maximum of one entry for each sandbox.
- If a volume of the sandbox is due, the entry is for the volume. The reset of a volume stops each pod that uses the volume, and each due pod of the sandbox. The entry is for a pod only when no volume of the sandbox is due.
- In one run, the reaper adds the sandboxes that have a pod before the sandboxes that have no pod. Thus the reset of files in use does not wait for the resets of volumes with no use.
- A policy with ephemeral storage can have a volume from the time before a change of its storage type (`policies.md`, section 10). The rules of section 4.2 apply to that volume. Its reset makes no new volume.
- `Run` starts 4 workers (the constant `resetWorkers`) after the cache is ready. A worker takes the first entry of the list. Thus a maximum of 4 resets operate at the same time. The workers end with the context of `Run`.
- A worker that takes an entry makes the context of its reset (section 4.3.4). It puts the cancel function of that context into `resetActive`, with the sandbox name as the key.
- At the end of the entry, the worker removes the name from `resetActive` and from the set, and calls `wakeLocked`. It does the three in one hold of `m.mu`.
- `Run` starts the workers with the function `startResetWorkers(ctx)`. The test helper `newManager` calls the same function, because it does not call `Run`.
- The reaper wakes the workers through a channel that has room for one signal (`resetWake chan struct{}`), as the channel `kick` has. It sends with no wait: a full channel is not an error.
- One signal wakes one worker: the 4 workers read the same channel. A worker that finds no entry waits for the next signal.
- A worker that takes an entry while the list has more entries sends the signal again before it starts the reset. Thus N entries wake a maximum of 4 workers.
- A worker that ends an entry looks at the list again before it waits for a signal.
- The queue is in the memory of one process. It is not state. After a restart, the marks give the same entries again (R7).

#### 4.3.2 The examination by the worker

Time goes by between the reaper run and the worker. In that time, a client can send the reset or the delete operation. A second warren process can do the same reset. An administrator can change the policy file.
Thus an entry is not a decision. The worker examines the sandbox again, and each delete request has a condition.

```go
// errNotDue means that a scheduled reset must not continue. No file went away.
var errNotDue = errors.New("the sandbox is not due for a scheduled reset")

// resetDue applies the conditions C1 to C7 to the object of an entry, with
// the policies of this time. With ok, d is the time D of the schedule.
func (m *Manager) resetDue(item resetItem, obj metav1.Object, now time.Time) (d time.Time, ok bool)
```

`resetDue` returns `ok` only when all conditions of this table are true:

| No. | Condition | Requirement that it keeps |
|---|---|---|
| C1 | Warren does not stop (section 4.3.5). | R7 |
| C2 | `policiesSince()` is equal to `since` of the entry, and the delete delay is not active. | R5, R8: a change of the file starts the delete delay again. |
| C3 | The object has the UID of the entry, and it has no deletion time. | R4: a different object can have the name. |
| C4 | The annotation `reset-schedule` of the object is equal to `mark` of the entry. | R5 |
| C5 | The policy of the label `template` is in the file, and its scope is equal to the label `scope`. This is the function `orphan`. | R9 |
| C6 | The policy has a schedule, and the text of `Schedule.String` is equal to the schedule text of the mark. | Rules 1 and 2 of section 4.2 |
| C7 | `Prev(now)` is after the time `M` of the mark. | Rule 3 of section 4.2 |

`resetDue` reads the mark with the function that the reaper uses for rule 2. A mark that is not correct gives `ok` = `false`.

`clear` and `remove` get the entry in a new parameter:

```go
// clearOptions has the differences between the callers of clear.
type clearOptions struct {
	keep   bool       // make a new, empty volume
	reason string     // "api" or "scheduled_reset". Section 4.7 gives its use.
	item   *resetItem // the entry of a scheduled reset. It is nil for the management API.
}

func (m *Manager) clear(ctx context.Context, ref scope.Ref, opt clearOptions) error
func (m *Manager) remove(ctx context.Context, name string, opt clearOptions) (old *corev1.PersistentVolumeClaim, hadPod bool, deadline time.Time, err error)
func (m *Manager) emptyVolume(ctx context.Context, ref scope.Ref, old *corev1.PersistentVolumeClaim, reason string, deadline time.Time, unusedSince string) error
```

`Delete` gives `clearOptions{reason: "api"}`. `Reset` gives `clearOptions{keep: true, reason: "api"}`. With no entry, the two functions do what they do at this time, with these differences:

- While a scheduled reset of the sandbox holds `resetting`, `clear` with no entry waits for the end of that reset, as `startBy` waits after `errWait`. It then continues. The name of the sandbox in `resetActive` shows a scheduled reset.
- A scheduled reset can hold `resetting` for a maximum of 70 seconds (section 4.3.4). Without the wait, the delete operation of a person gets an error in that time, and the scheduled reset then makes a new volume.
- A different reset of the management API that is in progress still gives an error, as at this time.
- The delete request of the management API has the UID only. After an error of that request, `remove` reads the volume again, as in step 8: if the request deleted the volume, the operation continues. The reads have a maximum of 10 seconds.

- `hadPod` is `true` when the pod loop of step 6 found a pod for which `usesVolume` returns `true`. `reapVolumes` uses the same rule for a volume in use.
- `unusedSince` is the text of the annotation `unused-since` for the new volume. With an empty text, the new volume has no such annotation.
- `emptyVolume` adds that annotation to the object of `buildVolume` before the create request.
- For the management API, `clear` gives an empty text, the zero time as the deadline, and the reason `reset` (sections 4.3.4 and 4.7).

The worker calls the function `scheduledReset(ctx, item)`. For an entry of a volume, the function does these steps:

| Step | Place | Action |
|---|---|---|
| 1 | `scheduledReset` | Read the volume from the cache. If it is absent, the result is `errNotDue`. |
| 2 | `scheduledReset` | Make the `scope.Ref` of the sandbox. `TemplateID` is the label `template`. `Kind` and `Value` come from `scope.ParseContextID` with the annotation `context-id`. The entry fails (section 4.3.4) in each of these conditions: `ParseContextID` gives an error, `Ref.Name()` is not the name of the volume, or `Ref.Kind` is not the label `scope`. |
| 3 | `scheduledReset` | Call `clear` with `clearOptions{keep: true, reason: "scheduled_reset", item: &item}`. |
| 4 | `clear`, in the hold of `m.mu` that sets `resetting` | Return `errNotDue` if `starting`, `creating`, `resetting`, or `volumeBusy` is set. For `creating`, use the condition of `remove` with `createStale`. |
| 5 | `remove`, before the first stop of a pod | Read the volume from the API server with `Get`. Return `errNotDue` if the volume is absent, if warren did not make it, or if `resetDue` is false. Return `errNotDue` if a pod of the sandbox has a deletion time. |
| 6 | `remove`, the loop for the pods | Stop each pod of the sandbox for which `usesVolume` returns `true`, with the reason `scheduled_reset`. This includes a pod that started after the reaper run. Stop a pod that has its home directory in the pod only when `resetDue` is true for that pod with its own mark. If not, the pod continues, and `remove` does not wait for its end. `deletePod` gives the notice of specification 04, section 3.7. |
| 7 | `remove`, the read before the delete request of the volume | Call `resetDue` again for the volume of this read. Return `errNotDue` if it is false. A volume that is in deletion at this read is not the work of this reset (C3). |
| 8 | `remove`, the delete request of the volume | The request has the UID and the resource version of the read of step 7. On a conflict, do step 7 again. If the volume is absent, return `errNotDue`. After a successful request, write the record and the metric of section 4.7 with the time `D` of step 7. On a different error, read the volume again: the API server can delete the volume and still give an error. If the volume is absent, in deletion, or has a different UID, the request deleted it, and the reset continues as after a successful request. If not, the entry fails. A read that gives an error tells nothing: `remove` reads again each second until the end of `Config.ResetVolumeWait`. If no read is successful in that time, the entry fails. |
| 9 | `remove` and `emptyVolume` | Wait for the removal of the old volume. Make the new volume. No examination comes after step 8: the reset must then complete (section 4.3.4). |

A pod that has its home directory in the pod, in step 6:

- Such a pod can be there together with a volume after a change of the storage type to ephemeral (section 4.2). It does not use the volume, and it has its own mark.
- For the `resetDue` call, `remove` makes an entry for the pod: `volume` is `false`, `uid` and `mark` come from the pod, and `since` comes from the entry of the volume.
- A pod that is not due does not prevent the removal of the volume. The loop of step 6 ends as it ends with no pod.
- The same rule applies to the stop of a pod in the wait after the delete request of the volume (step 9).
- Thus warren does not delete the files of a pod for a time of the schedule that is before the creation of that pod (R4).
- While the reset of the volume is in progress, a request for that pod waits, as for each reset: the field `resetting` gives no lease.
- For the management API, the loop does what it does at this time: it stops each pod of the sandbox.

For an entry of a pod, `scheduledReset` does these steps:

| Step | Action |
|---|---|
| 1 | Read the pod from the cache. If `resetDue` is false for it, the result is `errNotDue`. |
| 2 | Call `deletePod` with the reason `scheduled_reset` and `idleOnly` = `false`. The delete request of `deletePod` has the UID of the pod. |

- The function does not wait for the end of that pod, and it does not set `resetting`. The next pod of the sandbox starts with an empty home directory.
- The Secret and the network policy of the pod go away as after each stop of a pod.

The field `resetting` is in the memory of one process. It is not an annotation. It prevents a start and a lease only in that process.
A rollout gives a second warren process (specification 02, section 4.6). Against that process, the protection is the read of step 5 and the conditions of steps 7 and 8.
A scheduled reset makes a new volume only for a volume that its own request deleted.

One sequence stays possible with two processes. Between step 5 and step 6, the second process completes a reset, and a user starts a new pod. Step 6 can then stop that pod.
Step 7 then finds a different UID. Thus the new volume and its files stay.

#### 4.3.3 Results of the examination

| Event between the reaper run and the worker | Condition that is false | Result |
|---|---|---|
| A client sent the reset or the delete operation. The volume is new or absent. | C3, or the read of step 5 | The new volume stays. |
| A second warren process did the reset. | C3 | The new volume stays. One time of the schedule gives one reset (R4). |
| A previous entry of the same sandbox is complete, and the reaper added the sandbox again from an old list. | C3 | Nothing. |
| An administrator changed or removed the schedule. | C2, and C4 or C6 | No reset. Rule 1 or rule 2 applies in the next run (R5). |
| The policy file changed in a different way. | C2 | No reset in the delete delay (R8). After the delay, the reaper adds the sandbox again if it is due. |
| An administrator removed the policy or changed its scope. | C2, C5 | The volume stays (R9). The next run removes its mark (section 4.5). |
| `reapVolumes` deleted the volume because of its retention time. | C3: the deletion time | Warren makes no new volume. |

#### 4.3.4 Time limits and failures

Facts of this time:

- The grace period of a sandbox pod is 10 seconds (`buildPod`). `deletePod` waits a maximum of 2 seconds for the notice (specification 04, section 3.7.3).
- `remove` waits for the end of the pods and for the removal of the volume until its context ends. The context of `Run` has no end.
- A pod with a volume can stay in deletion with no limit (`policies.md`, section 7.5). Without a limit, 4 such sandboxes hold the 4 workers, and no other scheduled reset operates.

Thus each scheduled reset has two time limits. They are new fields of `kube.Config`. `kube.New` sets the defaults, as it sets `ReapInterval`. They have no flag.

| Field | Default | Start | At the limit |
|---|---|---|---|
| `Config.ResetPodWait` | 30 seconds | The worker takes the entry. | `remove` returns before the delete request of the volume. No file goes away. The entry fails. |
| `Config.ResetVolumeWait` | 40 seconds | The delete request of the volume (step 8). | The entry fails. The result is that of a delete (`policies.md`, section 10). |

- The worker calls `scheduledReset` with a context that ends after `Config.ResetPodWait`. `remove` already returns at the end of its context before the delete request of the volume.
- For an entry, `remove` makes one new context at step 8: `context.WithTimeout(context.WithoutCancel(ctx), Config.ResetVolumeWait)`. This replaces the rule for the management API, which continues for `resetWait` after the client goes away.
- After the delete request, one failed read of the volume, or one failed stop of a pod, does not end the reset: `remove` tries again each second until the end of that context. For the reset operation of the management API, it tries again for `resetWait` from the first error in sequence. A pass with no error ends the sequence.
- `remove` waits for the removal of the old volume with that context. It returns the deadline of that context. For the management API, the deadline is the zero time.
- `emptyVolume` gets the deadline as a parameter. With a deadline, it uses `context.WithDeadline` in place of its own time of `resetWait`. With the zero time, it does what it does at this time.
- Thus one reset holds a worker for a maximum of 70 seconds.
- The two limits use timers of the operating system, as `resetWait` does. The unit tests set the two fields to a few milliseconds.
- `clear` sets the field `resetting` to `false` at each return, as at this time.

`clear` returns an error that wraps `errAfterDelete` when a failure comes after the delete request of the volume. `errAfterDelete` is a new error value in `internal/kube`.

Each entry ends with one of these results:

| Result | Condition | Record | What follows |
|---|---|---|---|
| `done` | The reset is complete. | The audit records of section 4.7. | The failure record of the sandbox goes away. |
| `dropped` | The error is `errNotDue`. Or `Drain` ended the context before the delete request of the volume (section 4.3.5). | One debug record with the sandbox name. | Nothing. The next reaper run applies the rules again. |
| `failed`, no file deleted | `Config.ResetPodWait` came to its end. Or Kubernetes gave an error for the stop of a pod, for the read of the volume, or for the delete request, and the volume stays (step 8). Or step 2 found an error. | One warning: `a scheduled reset did not complete. No file was deleted. Warren tries again.` The fields are `sandbox`, `template`, `error`, `failures`, and `wait`. | The failure record of the sandbox gets one more failure. The mark stays, thus the sandbox stays due. |
| `failed`, files deleted | The error wraps `errAfterDelete`: Kubernetes did not remove the old volume or did not make the new volume before the limit. | One error: `a scheduled reset deleted the files, but warren cannot make the empty volume. The sandbox is not in the instance list.` The fields are `sandbox`, `template`, and `error`. | No second try is possible. No object has the record of the sandbox. |

The failure record:

- The Manager keeps a failure record for each sandbox name: the number of failures in sequence, and the time of the last failure (`resetFailures map[string]resetFailure`). `m.mu` protects it.
- The wait time is 1 minute after the first failure. Each subsequent failure doubles it. The maximum is 30 minutes. The method `resetFailure.backoff` returns the wait time, as `badKey.backoff` does.
- The reaper does not put a sandbox into the queue before the time of its last failure plus the wait time. It uses the simulated clock.
- The reaper removes a failure record 1 hour after its last failure. This is the rule of `badKeys` in `Reap`.
- The record is in memory only. After a restart, warren tries each due sandbox again immediately. The mark in Kubernetes is the state.

The metric `warren_scheduled_resets_due` shows the sandboxes that are due and that warren did not reset (section 4.7). A value that stays above 0 shows a problem.

#### 4.3.5 Stop of warren

At this time, `run` in `cmd/warren/main.go` does not wait for the Manager. The context of `Run` ends when `run` returns, and the process then stops.
A reset first deletes the old volume and then makes the new one. Without a wait, a stop between the two steps gives the result of a delete for a maximum of 4 sandboxes.

```go
// Drain stops the scheduled resets and the test of the network plugin for
// the stop of warren. From its call, the reaper starts no run and a worker
// takes no entry. Drain ends each reset that did not send the delete request
// of its volume. It also ends the test in progress, which then deletes its
// pod and its network policy, and no more test starts. Drain returns nil
// when no worker has an entry and the test ended. It returns the error of
// ctx when ctx ends first.
func (m *Manager) Drain(ctx context.Context) error
```

- `Drain` sets the field `draining` of the Manager in a hold of `m.mu`. Condition C1 reads that field.
- `Reap` reads that field also, and it then does nothing (specification 02, section 4.6). `reapSchedules` reads it for a run that started before the call of `Drain`.
- `Drain` cancels the context of each `scheduledReset` call: it calls each function of `resetActive` in the same hold of `m.mu` (section 4.3.1).
- A reset before step 8 then returns with no delete request. Its result is `dropped`, and its mark stays in Kubernetes.
- `Drain` then waits until `resetActive` is empty. It waits with the function `waiter`, and a worker calls `wakeLocked` at the end of each entry.
- `Drain` also ends the context of the tests of the network plugin, and waits for their end. A test in progress then deletes its pod and its network policy (`isolation.md`, section 4.2). Without this, the process stops before the test sends these delete requests.
- A worker reads `draining` in the hold of `m.mu` in which it takes an entry. With `draining`, it takes no entry.
- A reset after step 8 continues to its end. Its context does not depend on the context of the worker. It ends a maximum of 40 seconds after step 8 (`Config.ResetVolumeWait`).
- `run` calls `Drain` in a new goroutine immediately after the stop signal. The context of the call ends after 45 seconds (the constant `resetDrainWait` in `cmd/warren/main.go`).
- The shutdown delay and the close of the servers operate in that same time, as at this time. `run` waits for the return of `Drain` before it returns.
- If `Drain` returns an error, `run` writes the warning `some scheduled resets did not complete in time`.
- The 45 seconds are the 40 seconds of `Config.ResetVolumeWait` and 5 seconds for the records. Thus the wait is sufficient for each reset that deleted a volume.
- Specification 02, section 4.6, includes these 45 seconds in the grace period of the warren pod (60 seconds).
- In development mode there is no Manager, and `run` does not call `Drain`.

A process can stop with no warning: a kill signal, a second stop signal, the end of the grace period, or a failure of the node.
If that occurs between step 8 and the new volume, the result is that of a delete (`policies.md`, section 10). Warren has no second record to repair this.

- The sandbox is not in the instance list. The next request of a user starts it again with an empty home directory.
- Warren loses the record of the stopped instance, the account in `created-by`, and the `unused-since` value. The files were to go away.
- This applies to a maximum of 4 sandboxes, because warren has 4 workers.

Open item O5 applies to this section.

### 4.4 The delete delay

`reapVolumes` deletes no volume for the time of `--volume-delete-delay` after the start of warren and after a change of the policy file.
After a start, the delay counts from the time at which the caches are complete: the first run of the reaper comes at that time, and it writes the log records.
The scheduled reset uses the same rule and the same function `policiesSince`.
In that time, the reaper puts no sandbox into the queue. A worker drops an entry of a run from before the change (condition C2 of section 4.3.2).

The delay gives protection in these conditions:

- Warren starts, and sandboxes missed a reset (R6).
- A policy goes away and comes back before the next run of the reaper. Its objects then keep their marks (section 4.5).
- The file changes, the schedule text of a policy stays the same, and sandboxes of that policy are due.

The delay gives no protection against a wrong new schedule.
After a new or changed schedule text, rule 2 writes new marks. No object is then due before the first time of the new schedule.
The number of due sandboxes in the delay is 0, unless that first time comes in the delay. The second record then gives the number.
The protection in that condition is R5 and the first record of this table. That record gives the next time of each schedule.

| Record | Level | When the reaper writes it | Fields |
|---|---|---|---|
| `a schedule clears the files of sandboxes. If this is not correct, change the policy file.` | Warning | In the first run after each start of warren and after each change of the policy file. One record for each policy that has a schedule. The user templates get one record together. | `policy`, `schedule`, `next`, `sandboxes` |
| `sandboxes are due for a scheduled reset. Warren resets them after the delay. If this is not correct, change the policy file in that time.` | Warning | In each run in the delay, for each policy that has due sandboxes. The number of due sandboxes must be different from the number of its last record. | `policy`, `sandboxes`, `schedule_time`, `delay_end` |

The policies of the two records:

- `reapSchedules` gets the policies with the method `List`, through the type assertion that `canary.go` uses: `m.cfg.Policies.(interface{ List() []policy.Policy })`.
- The interface `kube.Policies` has only the method `Get` at this time. `*policy.Store` has the method `List`.
- If the value has no such method, `reapSchedules` uses the policies of the labels `template` of the objects.
- With `List`, a policy that has a schedule and no sandbox gets the first record also. Its field `sandboxes` is 0.
- The user templates of specification 06 get one record together. They are the policies whose field `UserTemplate` is `true` (specification 06, section 7.3).
- That field comes from the work of specification 06, which comes after this work. Thus the work of specification 06 adds this rule and its test (specification 06, sections 8 and 10).
- The field `policy` of that record has the value `templates.base`, and `sandboxes` is the sum of their objects. An ID of a policy cannot have the character `.`.
- All user templates have one schedule (section 3). Thus `schedule` and `next` of that record are correct for each of them.
- The same applies to the second record. Its number in `dueReported` has the key `templates.base`.
- Without this rule, an installation with hundreds of user templates gets hundreds of records at each start.

Rules for the first record:

- `schedule` is the text of `Schedule.String`.
- `next` is `Next(now)` in RFC 3339 form, in the time zone of the schedule. If `Next` returns the zero time, the value is `none`.
- `sandboxes` is the number of volumes and pods of the policy to which the rules of section 4.2 apply. An orphan does not count (section 4.5).
- The Manager keeps the `policiesSince` value of its last record (`schedulesReported`). This is the rule of `reportVolumes`.
- Open item O6 applies to this record and to the function `Next`.

Rules for the second record:

- `sandboxes` is the number of objects of the policy that rule 3 finds due. An object with no correct mark does not count.
- `schedule_time` is the time `D`. `delay_end` is the end time of the delay. The two values have the RFC 3339 form.
- The Manager keeps the number of the last record for each policy (`dueReported map[string]int`). A new `policiesSince` value removes these numbers.
- Thus a time of the schedule that comes in the delay gives a new record: the number changes.
- A policy with the number 0 gets no record.
- With the value 0 for `--volume-delete-delay`, there is no delay, and warren does not write this record.

An administrator who sees a wrong time or a wrong number can correct the file before a file goes away.

### 4.5 Orphans

An orphan is a volume or a pod whose policy is not in the file. An object whose label `scope` is different from the scope of its policy is also an orphan. The function `orphan` gives this result. With specification 06, an object of a file policy is also an orphan when only a user template has its ID, and a pod of a user template is an orphan when a file policy has its ID (specification 06, section 7.3.1).

- The reaper never puts an orphan into the queue, and condition C5 refuses an entry for an orphan (R9).
- The reaper removes the mark of an orphan, with the patch of rule 1.
- Thus a policy that comes back into the file adds a schedule. Rule 2 writes a new mark, and no file goes away before the first time of the schedule after the return (R5).
- This agrees with the rule of `policies.md`, section 11.1: the removal of a policy never deletes data, and its sandboxes find their volumes again.
- Warren does not do the resets that were due while the policy was not in the file. R6 is for a time with no warren process. It is not for a time with no policy.
- Open item O12 applies.

Templates of users (specification 06, section 7.3):

- A usable template and a blocked template have a policy. The rules of section 4.2 apply, and warren resets their sandboxes at each time of the schedule.
- The schedule comes only from `defaults` and `templates.base`. It is valid also for a blocked template (specification 06, section 7.2). The policy of a blocked template has a valid storage size, thus `emptyVolume` makes the new volume.
- A blocked template cannot start a sandbox (specification 06, section 7.5). After the reset, its sandbox stays in the instance list with an empty volume. It can start again after a person corrects the template.
- An object of a held template or of a template in deletion is not an orphan. The reaper applies no rule of section 4.2 to it, and it does not remove its mark.
- Specification 06 has the tests for these rules, because its code comes after this work.
- Open item O14 applies.

### 4.6 What a user sees

The effects are those of `04-maximum-lifetime.md`, section 3.4, and the files of the home directory are gone also for a policy with persistent storage.
The open connections get the notice of `04-maximum-lifetime.md`, section 3.7, with the text for a scheduled reset. Thus specification 04 comes before this work.
A reset can be late (R6, R8). It then deletes also the files that a user wrote after the time of the schedule.

The name of the policy in Open WebUI must tell the users about the schedule. The template data has no field for it (`protocol.md`, section 4.6).
The public documentation names no field of the template data for the reset schedule. It names `idle_timeout_minutes` and `max_lifetime_minutes` only (the page of section 1, read on 2026-12-04).

A user gives the name of a user template (specification 06). Thus that name cannot tell the users about a schedule of `defaults` or of `templates.base`.
The administrator must tell the users about that schedule in a different way. The new section "Scheduled reset" of `policies.md` says this (section 5 of this document). Specification 06 writes the same in its document of the user templates.
A user learns of a reset when it occurs: the notice has the text `The terminal restarts: scheduled reset`.
Open item O11 applies.

### 4.7 Records

| Record | Content |
|---|---|
| Log record `sandbox deleted` (audit) | The reason `scheduled_reset` |
| Log record `volume deleted` (audit) | The reason `scheduled_reset`, and the field `schedule_time` with the time `D` of the schedule in RFC 3339 form |
| Log record `volume created` (audit) | The reason `scheduled_reset` |
| `warren_sandbox_reaps_total{reason="scheduled_reset"}` | Pods that a schedule stopped |
| `warren_volume_deletes_total{reason="scheduled_reset"}` | Volumes that a schedule deleted |
| The two warnings of section 4.4 | The next time of each schedule, and the due sandboxes in the delete delay |
| The warning and the error of section 4.3.4 | A scheduled reset that failed |
| `warren_scheduled_resets_total{result}` | A new counter. Entries of the queue that a worker ended. The result is `done`, `dropped`, or `failed` (section 4.3.4). |
| `warren_scheduled_resets_due` | A new gauge. The sandboxes that rule 3 found due in the last reaper run. It includes the sandboxes that are not due in this run (section 4.3.1), in the queue, and in progress. |

At this time, `remove` writes the reason `api` for the pod and for the volume, and `emptyVolume` writes the reason `reset`. `clear` writes no record.
A scheduled reset has one reason value for all its records and metrics: `scheduled_reset`. The notice of specification 04, section 3.7.7, has the same value.
The field `reason` of `clearOptions` gives the value (section 4.3.2):

| Caller | `reason` of `clearOptions` | `sandbox deleted` and `warren_sandbox_reaps_total` | `volume deleted` and `warren_volume_deletes_total` | `volume created` |
|---|---|---|---|---|
| The delete operation of the management API | `api` | `api` | `api` | No record |
| The reset operation of the management API | `api` | `api` | `api` | `reset` |
| A scheduled reset | `scheduled_reset` | `scheduled_reset` | `scheduled_reset` | `scheduled_reset` |

- `remove` gives the value to `deletePod`, to `Metrics.VolumeDelete`, and to the record `volume deleted`.
- For an entry, `remove` adds the field `schedule_time` to the record `volume deleted`. Its value is the time `D` that `resetDue` returned at step 7.
- `emptyVolume` gets the reason of its record as a parameter. `clear` gives `reset` for the management API and `scheduled_reset` for an entry.
- For the management API, no record and no metric changes.

Records of two warren processes:

- The record `volume deleted` and its counter are single for one reset. The delete request of step 8 has the resource version, thus a second request gets a conflict.
- The record `sandbox deleted` and its counter can be double. Kubernetes accepts a second delete request for a pod in deletion. Two processes can each send a request before their caches show the deletion time.
- This is the same for each reason of the reaper at this time. The two records have the same sandbox name. A person who reads them must count them as one stop.

The package `internal/metrics` gets the method `ScheduledReset(result string)` and the method `SetScheduledResetsDue(count func() int)`. The second method is as `SetVolumeCount`.
`reapSchedules` writes the number of due sandboxes at the end of each run, into the field `resetsDue atomic.Int64` of the Manager. The gauge reads that field.

## 5. Changes

| File | Change |
|---|---|
| `internal/schedule/` | The new package and its tests. The functions `Parse`, `None`, `Prev`, `Next`, and `String` (section 4.1). The test files import `time/tzdata`. |
| `internal/policy/policy.go` | `Spec.Reset *schedule.Schedule`. Copy it in `clone` and `overlay`. `overlay` copies a value that is not nil, also a `none` schedule (section 4.1). |
| `internal/policy/decode.go` | The key `reset` with `schedule` and `timeZone`, in a policy and in `defaults`. The function `text` reads the two values. An absent `timeZone` gives `UTC`. An error of `schedule.Parse` gets the line number. |
| `internal/policy/policy_test.go`, `internal/policy/lines_test.go` | The tests of section 6.4. |
| `internal/kube/objects.go` | The constant `AnnotationResetSchedule`. `buildVolume` and `buildPod` write the mark at the creation of an object (section 4.2). |
| `internal/kube/reaper.go` | The function `reapSchedules`, which `Reap` calls after `reapVolumes`. It writes and removes the marks, also the marks of orphans (sections 4.2 and 4.5). It adds the entries of the queue, first the sandboxes that have a pod (section 4.3.1). It writes the two records of section 4.4, and counts the due sandboxes. `Reap` removes the old failure records (section 4.3.4). |
| `internal/kube/reaper.go` | `reapSchedules` reads `m.now()` after it reads each policy, and does not use the time of `Reap` (section 4.2). The constant `markClockSkew` (1 minute). It gets the policies of the records with the method `List` (section 4.4). The work of specification 06 adds the one record for all user templates. |
| `internal/kube/manager.go` | The type `resetItem`, the queue, its set, and the 4 workers (section 4.3.1). The function `startResetWorkers`, which `Run` calls. The functions `scheduledReset` and `resetDue`, and the error value `errNotDue` (section 4.3.2). |
| `internal/kube/manager.go` | The type `clearOptions` as the parameter of `clear` and `remove`, with the steps 4 to 8 of section 4.3.2. `remove` returns `hadPod` and the deadline. It writes the reason of `clearOptions` and the field `schedule_time` (section 4.7). `emptyVolume` gets the reason, the deadline, and the `unused-since` value. |
| `internal/kube/manager.go` | For an entry, the pod loops of `remove` get the rule of section 4.3.2, step 6. A pod that has its home directory in the pod stops only when it is due. `clear` gives the `unused-since` value to `emptyVolume` only when `hadPod` is `false` (section 4.3). |
| `internal/kube/manager.go` | The fields `Config.ResetPodWait` and `Config.ResetVolumeWait`, the error value `errAfterDelete`, and the failure records (section 4.3.4). The function `Drain` (section 4.3.5). |
| `internal/kube/manager.go` | The new fields of `Manager`: `resetQueue`, `resetQueued`, `resetWake`, `resetFailures`, `schedulesReported`, `dueReported`, and `draining`. The comment of `Config.VolumeDeleteDelay` also names the scheduled reset. |
| `internal/kube/manager.go` | Two more new fields of `Manager`. `resetsDue atomic.Int64` is the number for the gauge (section 4.7). `resetActive map[string]context.CancelFunc` has the resets in progress, and `m.mu` protects it. `Drain` calls each function and waits until the map is empty (section 4.3.5). |
| `internal/kube/manager_test.go` | The helper `newManager` calls `startResetWorkers` (section 4.3.1). The tests of section 6.2 are in a new file `internal/kube/schedule_test.go`. |
| `cmd/warren/main.go` | `run` calls `Drain` after the stop signal, and waits for it before it returns (section 4.3.5). The constant `resetDrainWait`. |
| `cmd/warren/main.go` | The import `_ "time/tzdata"` (section 3.1). The help text of the flag `--volume-delete-delay` becomes: `after a start of warren and after a change of the policy file, delete no volume and do no scheduled reset for this time`. |
| `internal/metrics/metrics.go` | The counter `warren_scheduled_resets_total{result}` and the gauge `warren_scheduled_resets_due` (section 4.7). The two metrics of this time get the new value `scheduled_reset` of their `reason` label and need no change. |
| `deploy/helm/warren` (specification 02) | No new value. The grace period of the warren pod includes the wait of section 4.3.5 (specification 02, section 4.6). |
| `test/cluster/storage.py` | The part of section 6.3, after the last check of this time. The file `test/cluster/policies.yaml` does not change: the part adds its policy to the ConfigMap `warren-test-policies`. |
| `test/cluster/run.sh` | No change. The part is in the check `storage`, which is in the `case` list and in the default list (section 6.3). |
| `test/cluster/README.md` | Section 1: the row of `storage.py` also names the scheduled reset. The time of the storage check increases by approximately 10 minutes. |
| `.github/workflows/e2e.yml` (specification 01) | The key `timeout-minutes`: the run takes approximately 10 minutes more. Examine the value with the rule of specification 01, section 7. |
| `docs/install.md` (specification 02) | The part "Return to a previous version": a version of warren before this work refuses the policy key `reset`. The administrator removes the key from the policy file before the rollback (specification 02, section 8.1). |
| `docs/policies.md`, a new section "Scheduled reset" | The key, the values, and the advice about quotation marks (sections 3 and 3.1). The annotation of section 4.2. The two warnings of section 4.4. The limits and the results of section 4.3.4. |
| `docs/policies.md`, the same new section | A reset can be late, and it then deletes also newer files (R4). The work for volumes with no use, and the recommendation of a retention time (section 4.3). The result with two warren processes (section 4.2). The administrator must tell the users about a schedule (section 4.6). |
| `docs/policies.md`, sections 4 and 4.1 | Section 4: the key `reset`. Section 4.1: `reset` does not merge. The value of the policy replaces the two values of `defaults`, and `none` turns the schedule off. |
| `docs/policies.md`, section 7.1 | The list "Warren deletes a volume in these conditions only" gets a fifth condition: a scheduled reset. The sentence about the delete delay also names the scheduled reset (R8). |
| `docs/policies.md`, section 10 | The sentence about a stop of the warren process also names the scheduled reset. Add the wait at a stop with a signal (section 4.3.5). A scheduled reset has the result of the reset operation. It also keeps the `unused-since` value of a sandbox with no pod (section 4.3). |
| `docs/policies.md`, section 11 | A new row for a change of the key `reset`: the result of R5. The row "Storage type from persistent to ephemeral": a scheduled reset also deletes the volume, and it makes no new volume (section 4.3). A pod that has its home directory in the pod stops only when the pod is due (section 4.3.2, step 6). |
| `docs/policies.md`, section 11.1 | Warren removes the mark of a volume that has no policy. A policy that comes back gets no reset before the next time of its schedule (section 4.5). |
| `docs/policies.md`, section 12 | The annotation `warren.coderpunch.io/reset-schedule` on volumes and on pods. |
| `docs/policies.md`, section 13 | The reason `scheduled_reset` of the two metrics of this time, and the two new metrics. The record `volume created` and its reasons `reset`, `unbound`, and `scheduled_reset`. The field `schedule_time` of the record `volume deleted`. |
| `docs/feature-parity.md`, section 7 | The row has the plan value "v1" and the differences. Remove the words "Not in the code at this time" from the note of the row. The other sentences of the note stay. The note already has this sentence: "Each sandbox with persistent storage keeps an empty volume and stays in the instance list." |
| `docs/feature-parity.md`, section 7 | Record the fact of section 4.6 with its source: the public documentation names no field of the template data for the reset schedule (read on 2026-12-04). |
| `docs/threat-model.md`, section 4.4 | A new row. Threat: each time of a schedule gives one delete request and one create request for each volume of the policy. This includes a volume with no use. Protection: a maximum of one time in each hour, 4 workers, and the volume limits. What stays open: with no retention time, this work has no end. Set a retention time (section 4.3). |
| `docs/threat-model.md`, section 4.5 | A new row. Threat: a wrong schedule deletes the files of users, also files in use. Protection: no file goes away before the first time of the new schedule (R5), and no file goes away in the delete delay (R8). A warning gives the next time of each schedule and the number of its sandboxes (section 4.4). What stays open: warren asks for no confirmation. The first time of a new schedule can come in the delay or immediately after it. The second warning of section 4.4 then gives the number of due sandboxes. |

The service account of warren needs no new permission. It can already change pods and volumes with `patch`.

## 6. Tests

### 6.1 Package `internal/schedule`

| Test | What it shows |
|---|---|
| A table of expressions and times with the expected result of `Prev` | The fields, the lists, the ranges, and the steps |
| `@weekly` and `@monthly` give the times of section 3.1 | The two words |
| One date and time, with an offset and with a time zone: `Prev` before and after that time | The form for one reset |
| The last day of a month, 29 February, and a change of the year | The calendar |
| The two days of a year on which the clocks change, in `Europe/Berlin` and `America/New_York`. The year is in the past, because the rules of a later year can change. | The time zone rules |
| Day of the month and day of the week together | The cron rule |
| Each error of section 3.1 gives a clear message | The checks |
| A fuzz test: `Parse` does not panic, and `Prev(t)` is never after `t` | Hostile input in the policy file |
| A table of expressions and times with the expected result of `Next`. One date and time in the past gives the zero time. | The function `Next` |
| For each row of the two tables, `Next(t)` is the zero time or is after `t`, and `Prev(Next(t))` is equal to `Next(t)`. | `Next` and `Prev` agree |
| `0 4 */2 * 1` gives each odd day of the month and each Monday. `0 4 * * 1` gives only each Monday. `0 4 */2 * *` gives only each odd day. | The rule for the two day fields with a step |
| `0 0 29 2 *` and `0 0 31 1,4 *` are valid. `0 0 30 2 *` and `0 0 31 4,6 *` are errors. `Prev` finds 29 February 2096 from 1 January 2104. | The calendar check with no clock, and the limit of 9 years |
| `@weekly` in `America/Havana` gives 01:00 on 2025-03-09. `30 2 * * 0` in `Europe/Berlin` gives 03:30 on 2025-03-30. One date and time in that gap gives the same time. | A local time that does not exist |
| `30 2 * * 0` in `Europe/Berlin` on 2025-10-26 gives one time, with the offset `+02:00`. `30 1 * * 0` in `America/New_York` on 2025-11-02 gives one time, with the offset `-04:00`. | A local time that occurs two times |
| The names `Local` and an empty name are errors. The name `UTC` is valid. | The time zone names |
| Each permitted form of one date and time parses. A date with no time, a fraction of a second, a space, the hour 24, `+01`, and `+0100` are errors. | The exact forms of one date and time |
| `String` gives the texts of the table of section 4.1. `@weekly`, `0 0 * * 0`, and `0 0 * * 7` give one text. `0 4 * * 1-5` and `0 4 * * 1,2,3,4,5` give one text. | The canonical text |
| For `none`, `None` returns `true`, and `Prev` and `Next` return the zero time. | The value `none` |

### 6.2 Package `internal/kube`

The tests use the simulated clock, with two exceptions.
The two limits of section 4.3.4 use timers of the operating system, and the tests set them to a few milliseconds. Thus no test waits for the 30 seconds of `resetWait`.
`Store.Replace` reads the clock of the computer. A test that changes the policies first moves the simulated clock to the present time. The tests of the delete delay do this at this time.
A test with two managers uses one simulated Kubernetes client for the two.
The helper `newManager` starts the workers (section 4.3.1). A test calls `Reap`, and then waits for the result of the workers.
The simulated API server examines the resource version of a volume (`strictVolumes`). A test waits with `waitVolumeVersion` between two `Reap` calls that change one volume.

| Test | What it shows |
|---|---|
| A volume with no mark gets a mark and stays. | Rule 2 |
| A volume and a pod that warren makes for a policy with a schedule have the mark in the create request. For a policy with no `reset` key, no object has the annotation. | Section 4.2, acceptance item 2 |
| Warren makes a volume 10 seconds before a time of the schedule, and resets it at that time. | Section 4.2: the mark at the creation |
| A mark with no `\|`, a mark with a time that is not valid, and a mark from 2 minutes in the future. In each case the volume stays and gets a new mark. | Rule 2: a mark that is not correct |
| A mark with a time 30 seconds after the present time: the volume keeps the mark, and it is not due. | Section 4.2: the clocks of two processes |
| A start makes a volume while a reaper run is in progress, with a creation mark after the start time of the run. The run does not change the mark. A time of the schedule between the two times gives no reset of that volume. The test uses a `Config.Now` function that moves the simulated clock and makes the volume after the first call of the run. | R4, section 4.2: the time `now` |
| The policy store gets a new schedule text while a reaper run is in progress. A time of the schedule is between the start of the run and the change. The new mark has a time after the change, and the next run finds no object due. | R5, section 4.2: the time `now` |
| A policy with no schedule, and a policy with `none` over a schedule of `defaults`: the reaper removes the mark of each volume and each pod. No reset occurs. | Rule 1 |
| Two managers write the mark of one volume in the same run: one patch gets a conflict, and the log has no error. | Section 4.2: the patch |
| Two managers have different schedule texts: each run replaces the mark of the other manager, and no reset occurs. With the same text again, the volume keeps one mark. | Section 4.2: two processes |
| After the next time of the schedule, the pod goes away. The sandbox has a new, empty volume with a different UID and a new mark. The instance list shows the sandbox as stopped. | R2, R3 |
| The new volume stays until the next time of the schedule. | R4 |
| A sandbox with no pod: the new volume has the `unused-since` value of the old volume. With a retention time of 10 days and a schedule for each week, warren deletes the volume after 10 days. | Section 4.3 |
| A sandbox with a pod that uses the volume: `remove` returns `hadPod` = `true`, and the new volume has no annotation `unused-since`. | Section 4.3: the result `hadPod` |
| Kubernetes refuses the new volume: the sandbox is not in the instance list, and the log has an error. | Section 4.3 |
| A schedule that an administrator adds does not delete a volume that is 1 year old before the first time of the schedule. | R5 |
| A change of the schedule text writes a new mark. | R5 |
| A new manager finds a mark from before a time of the schedule, and does the reset after the delete delay. | R6, R7, R8 |
| In the delete delay, no volume goes away, and the log record has the number. | R8 |
| A pod with an open lease goes away. `Done` of the lease closes before the delete request, and `Cause` gives the text `The terminal restarts: scheduled reset`. | R2, section 4.6 |
| A pod of a policy with ephemeral storage goes away, and its Secret and its network policy go away. The sandbox is not in the instance list. | The ephemeral case, R3 |
| A policy changes from ephemeral to persistent storage. A pod from before the change has a mark, and warren stops it at the next time of the schedule. | Section 4.2: the object decides |
| A policy changes from persistent to ephemeral storage. At the next time of the schedule, the due pods of the sandbox stop and the old volume goes away. Warren makes no new volume. | Section 4.3 |
| Storage changes from persistent to ephemeral. A pod that starts after a time of the schedule continues when warren resets the old volume late. The old volume goes away, and the sandbox stays in the instance list with its pod. | R4, section 4.3.2, step 6 |
| A volume of a policy that is not in the file stays. The reaper removes its mark. | R9, section 4.5 |
| A volume whose label `scope` is different from the scope of its policy stays. The reaper removes its mark. | R9, section 4.5 |
| A policy goes away from the file, a time of the schedule passes, and the policy comes back. The volume gets a new mark, and warren does not reset it before the next time of the schedule. | R5, section 4.5 |
| A volume with an annotation `context-id` that `ParseContextID` refuses, and a volume whose name is not `Ref.Name()`. Each entry fails with one warning, and the volume stays. | Section 4.3.2, step 2 |
| A volume that no pod used after a reset gets a new UID at the next time of the schedule. | Section 4.3: volumes with no use |
| One run finds due sandboxes with a pod and with no pod: the entries of the sandboxes with a pod are first in the queue. | Section 4.3.1: the sequence |
| Warren does not reset a sandbox with a start in progress in this run. It resets the sandbox in a subsequent run. | Section 4.3 |
| 20 due sandboxes whose pods do not end before the test releases them: exactly 4 resets are in progress at the same time. After the release, all 20 complete. For this test, `Config.ResetPodWait` is 1 minute. | The queue: one signal wakes the 4 workers |
| 1000 due sandboxes and workers that do not continue: `Reap` returns, and the queue has each sandbox one time. | Section 4.3.1: the reaper never waits |
| The reset operation of the management API replaces the volume between the reaper run and the worker. The new volume stays, the result is `dropped`, and the log has no record with the reason `scheduled_reset`. | Section 4.3.2, C3 |
| An entry with the UID of a volume that a completed reset removed: the worker changes nothing. | Section 4.3.3 |
| Two managers find one sandbox due. The result is one reset. A file that the user writes to the new volume stays after the second manager ends its entry. | Section 4.3.2, R4 |
| The annotation `unused-since` of the volume changes between step 7 and step 8: the delete request gets a conflict, and the second request deletes the volume. | Section 4.3.2, step 8 |
| The annotation `reset-schedule` of the volume changes between step 5 and step 7: the volume stays. | Section 4.3.2, C4 |
| The delete request of the volume gives an error, and the API server deleted the volume: the log has the audit record, the new volume is there, and the result is `done`. The delete request gives an error, and the volume stays: the result is `failed` with no file deleted. One failed read of the volume after the error does not change the two results. | Section 4.3.2, step 8 |
| The delete operation of the management API during a scheduled reset waits for the end of that reset. It then deletes the sandbox, and the sandbox is not in the instance list. | Section 4.3.2: the exception for `clear` |
| An administrator removes the schedule while 20 sandboxes are in the queue: no more reset starts, and the marks go away in the next run. | R5, C2 |
| An administrator changes the schedule while sandboxes are in the queue: no more reset starts, and each volume gets a new mark. | R5, C2 |
| A different change of the policy file while sandboxes are in the queue: no more reset starts. After the delete delay, the reaper adds the sandboxes again, and warren resets them. | R8, C2 |
| An administrator removes the policy while its sandbox is in the queue: the volume stays, and warren makes no empty volume. | R9, C5 |
| `reapVolumes` deletes a volume because of its retention time in the run that finds it due: the worker makes no new volume. | Section 4.3.3 |
| A sandbox whose pod has a deletion time is not in the queue. After the pod is gone, a subsequent run resets the sandbox. | Section 4.3.1 |
| 4 sandboxes whose pods do not end after the delete request, and a fifth sandbox: warren resets the fifth. Each of the 4 entries fails at `Config.ResetPodWait` with one warning, and its volume stays. `resetting` is not set afterwards. | Section 4.3.4 |
| After 1 failure, the reaper adds the sandbox again after 1 minute and not before. After 2 failures, the wait is 2 minutes. After a completed reset, the failure record is gone. | Section 4.3.4, the failure record |
| Kubernetes does not remove the old volume in `Config.ResetVolumeWait`. The entry fails with one error, and the worker takes the next entry. After the removal, the sandbox is not in the instance list. | Section 4.3.4 |
| The counter `warren_scheduled_resets_total` increases for `done`, `dropped`, and `failed`. The gauge `warren_scheduled_resets_due` shows the due sandboxes, and 0 after their reset. | Section 4.7 |
| After a scheduled reset, the three audit records have the reason `scheduled_reset`, and the record `volume deleted` has the field `schedule_time`. The two counters of this time increase with that reason. | Section 4.7: the reason |
| After the reset operation of the management API, the records have the reasons `api` and `reset`, as at this time. | Section 4.7: no change for the management API |
| `Drain` while a reset waits for the end of a pod: the reset ends with no delete request. The volume keeps its mark, `resetActive` is empty, and `Drain` returns nil. | R7, section 4.3.5 |
| `Drain` after the delete request of a volume: `Drain` returns after the new volume exists. | R7, section 4.3.5 |
| After `Drain`, a reaper run adds no entry, and a worker takes no entry that is in the queue. | Section 4.3.5 |
| A manager stops with no `Drain` after the delete request. A new manager finds no volume: the sandbox is not in the instance list, and the next start makes a new volume. | R7: the result of `policies.md`, section 10 |
| After a start and after a change of the policy file, the log has one warning for each policy with a schedule. It has the next time and the number of sandboxes. A second run writes no second warning. | Section 4.4, the first record |
| A policy with a schedule and no sandbox gets the first record with `sandboxes` = 0. A `Policies` value with no method `List` gives a record only for a policy that has an object. | Section 4.4: the policies of the records |
| A time of the schedule comes in the delete delay: the log gets a warning with the new number of due sandboxes. A run with the same number writes no record. A policy with no due sandbox gets no record. | Section 4.4, the second record |
| An administrator adds a schedule, with no time of the schedule in the delay. In the delete delay, the number of due sandboxes is 0. The log has only the first record. | Section 4.4 |

### 6.3 Cluster check

Add one part to `test/cluster/storage.py`, after the last check of this time. The part uses the user `dave` and a policy of its own.
This is the rule of specification 02, section 7.3, for a check that needs one more policy.

- The part is in the check `storage`. That name is in the `case` list and in the default list of `run.sh`. Thus `run.sh` gets no new entry and no new program.
- The workflow `e2e.yml` of specification 01 runs `run.sh` with no argument. Thus the part runs each night and before each release.
- The last check of this time writes the ConfigMap `warren-test-policies` with no policy `team`. The part adds its policy to that text.

Facts that give the sequence and the times:

- The policy file of the checks is a ConfigMap. Kubernetes can take one to two minutes to change the mounted file, and warren reads the file each 30 seconds (`policies.md`, section 11). The script permits 200 seconds for a change.
- A volume that warren makes after it has the schedule gets its mark at its creation (section 4.2). Only a time of the schedule after the mark gives a reset (rule 3). Thus the time of the schedule must be some minutes after the change.
- A schedule has a maximum of one time in each hour. Thus the check uses the form of one date and time. A time that the check missed then gives a failure, and not a wait of one hour.
- The delete delay of the checks is 45 seconds. It starts again at each change of the file and at each start of warren (R8).
- `run.sh` deletes all pods and volumes before each check. Thus no mark of a previous check exists.
- The file `test/cluster/policies.yaml` keeps its five policies (specification 02, section 7.3). The part adds its policy only to the ConfigMap `warren-test-policies`, with `kubectl patch`.

| Step | Action | Expected result | Maximum wait |
|---|---|---|---|
| 1 | Calculate `T`: the present time plus 8 minutes, in UTC, with seconds and with `Z`. Add the policy `scheduled` to the ConfigMap: the scope `user`, `idleTimeout: 10m`, `storage: {size: 100Mi}` with no retention, and `reset: {schedule: "<T>"}`. | The template `scheduled` gives the status 200. | 200 seconds |
| 2 | `dave` writes the file `old.txt` to the home directory. Record the UID of the volume. | The command gives the status 200. `dave` has one volume. | 70 seconds |
| 3 | Read the annotation `reset-schedule` of the volume. | The annotation is there. Its text before the character `\|` is `T` with no zone name, and its time is before `T`. If its time is not before `T`, the check fails with the text `the mark came after the time of the schedule`. | None |
| 4 | Start warren again with `kubectl rollout restart`. Wait for `kubectl rollout status`. | The rollout is complete. The annotation has the same value. | 90 seconds |
| 5 | Wait until `T` minus 30 seconds. Then `dave` runs a command. | The step started before `T` minus 30 seconds. If not, the check fails with the text `the preparation took too much time`. The command gives the status 200, and the pod of `dave` operates. | 70 seconds for the command |
| 6 | Wait until the volume of `dave` has a different UID and no deletion time. | The volume is new. | Until `T` plus 180 seconds |
| 7 | Read the objects, the instance list of `scheduled`, and the log of warren. | `dave` has no pod. The instance list shows `user:dave` with the status `stopped`. The new volume has the annotation `created-by` with the value `dave`. The log has a record `volume deleted` with the reason `scheduled_reset` and the field `schedule_time` with the time `T`. It has a record `sandbox deleted` with the reason `scheduled_reset`. | None |
| 8 | `dave` runs `ls` and writes the file `new.txt`. | The command gives the status 200. The file `old.txt` is absent. | 70 seconds |
| 9 | Wait 70 seconds. Then `dave` reads `new.txt`. | The volume has the UID of step 6. Its annotation `reset-schedule` has a time after `T`. The file `new.txt` is there. | None |
| 10 | Send the delete operation for the instance of `dave`. | The status is 200. | 170 seconds |

- The maximum waits of steps 1 to 4 are 360 seconds, and step 5 needs 30 seconds. The 8 minutes of step 1 give 90 seconds more for a slow computer.
- The idle time of 10 minutes keeps the pod of step 5 until the reset. Thus step 7 shows the stop of a pod that operates (R2).
- The 180 seconds of step 6 are the delete delay after step 4, two reaper runs, and the limits of section 4.3.4.
- Step 4 shows R6 and R7 on a cluster: a new warren process finds the mark of the previous process and does the reset.
- Step 7 shows the decision of O1: the volume is new, and the sandbox stays in the instance list. An empty home directory is not sufficient: a delete because of a retention time gives it also.
- Step 9 shows that one time of the schedule gives one reset (R4). A file that the user writes after the reset stays.
- The part adds approximately 10 minutes to the storage check.

### 6.4 Package `internal/policy`

Rule 3 of `CONTRIBUTING.md`, section 6, applies: a change to the policies must have unit tests.

| Test | What it shows |
|---|---|
| `reset` in `defaults` applies to a policy that has no key `reset`. | Section 3: `defaults` |
| A policy with `reset` replaces the two values of `defaults`. It does not get the time zone of `defaults`. | Section 3: no merge |
| A policy with `reset: {schedule: "none"}` has no schedule, with a schedule in `defaults`. | Section 4.1: the value `none` |
| `reset` with no `schedule`, an unknown key in `reset`, an unknown time zone, and the time zone `Local` are errors. Each error has the line number. | Section 3 |
| A date and time with seconds and `Z` and with no quotation marks is an error. The message tells the administrator to add the quotation marks. | Section 3.1: rules for all values |
| A cron expression with no quotation marks is valid. | Section 3.1, and the chart of specification 02 |
| After `clone` and after `overlay`, the copy has the schedule text of the source. | `clone` and `overlay` |
| A policy file with no key `reset` gives policies whose `Spec.Reset` is nil. | Acceptance item 2 |

## 7. Open items

| No. | Item |
|---|---|
| O1 | The owner decided on 2026-11-28: a scheduled reset is the reset operation. Each sandbox keeps an empty volume and stays in the instance list (section 4.3). A sandbox that has no volume gets the result that the reset operation gives it: it keeps no volume (`policies.md`, section 10, and R3). |
| O2 | The owner decided on 2026-11-28: warren refuses a schedule that has more than one time in each hour (section 3.1). |
| O3 | The review got the answer on 2026-11-28: the public documentation gives the forms `@weekly`, `@monthly`, a cron expression, and one date and time. It does not give the day and the time of the two words. Section 3.1 uses their usual meaning in cron. The owner decided that warren accepts these four forms, with an optional time zone (sections 3 and 3.1). |
| O4 | The owner decided on 2026-11-28: warren does a reset that it missed, also when the reset is many days late (R6). There is no maximum delay. |
| O5 | Not decided: a scheduled reset that is in progress when warren stops. This is the same decision as open item O8 of specification 02. Option 1: at the stop signal, the workers take no new entry, and warren waits a maximum of 45 seconds for each reset that deleted a volume. Consequence: a stop of warren can take 25 seconds more, and the grace period of the warren pod is 60 seconds (specification 02, section 4.6). Option 2: no wait. R7 then says that a reset in progress at a stop has the result of a delete (`policies.md`, section 10). Consequence: a rollout at a time of the schedule can remove a maximum of 4 sandboxes from the instance list. Option 3: the two together. Consequence: the loss is possible only when the process stops with no warning, and R7 says so. Recommendation: option 3, because a usual stop then keeps the instance record and the account of each user, and the requirement text is true. The text of R7 and of sections 4.3.5, 5, and 6.2 uses option 3 until the owner decides. |
| O6 | Not decided: a notice before the first reset of a new schedule. Option (a): no notice. The protection against a wrong schedule is R5 and R8 only. Consequence: no more code, but an administrator can find a wrong schedule only after files are gone. Option (b): the function `Next`, and one warning for each policy with a schedule at each start of warren and after each change of the policy file. The warning gives the next time and the number of sandboxes. Consequence: a wrong schedule shows in the log before a file goes away. The log has one more warning for each such policy at each start. Recommendation: option (b), because it is the safer result for the files of users. The text of sections 4.1, 4.4, 4.7, 5, and 6 uses option (b) until the owner decides. |
| O7 | The owner decided on 2026-11-28 the rule of section 4.3. When the sandbox had no pod at the time of the reset, the new volume gets the `unused-since` value of the old volume. |
| O8 | Not decided: which objects have the mark after a change of the storage type of a policy. Option (a): the object decides. Each volume has the mark, and each pod that has its home directory in the pod has the mark. Consequence: a schedule also stops a pod from before a change to persistent storage. It also deletes a volume from before a change to ephemeral storage. That sandbox goes out of the instance list when it has no pod that continues. A pod of that sandbox stops only when it is due with its own mark (section 4.3.2, step 6). The row of `policies.md`, section 11, changes. Option (b): the storage type of the policy at this time decides. Consequence: a pod from before a change to persistent storage keeps its files through each time of the schedule until it stops. R2 is not true for that pod. A volume from before a change to ephemeral storage stays until its retention time. Recommendation: option (a), because R2 is then true for each sandbox of the policy, and `reapVolumes` already uses `usesVolume` in this way. The text of R3 and of sections 4.2, 4.3, 5, and 6.2 uses option (a) until the owner decides. |
| O9 | Not decided: a local time of a schedule that does not exist on a day, because the clocks go forward. Option (a): the time moves later by the size of the change. Consequence: each week and each month has its reset. On that day, the reset comes one hour later on the clock. Option (b): that day has no time of the schedule. Consequence: `@weekly` loses one reset in each year in a time zone that changes the clocks at 00:00 on a Sunday. Examples are `America/Havana`, `America/Santiago`, and `Asia/Beirut`. The files then stay for 14 days, and no record tells the administrator. One date and time in a gap must then be an error of `Parse`. Recommendation: option (a), because the schedule then loses no reset, and one rule applies to each form. The text of sections 3.1, 4.1, and 6.1 uses option (a) until the owner decides. |
| O10 | Not decided: a volume that no pod used after the last reset. Option (a): warren resets it again at each time of the schedule, as each other volume. Consequence: one delete request, one create request, and two audit records for each such volume at each time. This has no end when the policy has no retention time. Warren needs no record that a volume is empty. Option (b): warren does not reset such a volume. `emptyVolume` writes an annotation on the new volume, and a start removes it. For a due volume that has it, the reaper writes only a new mark. Consequence: no work for volumes with no use. Warren gets one more annotation, and one more patch at the first start after each reset. A wrong annotation keeps files through a time of the schedule. Recommendation: option (a), because one rule applies to each volume, and no record can keep files that the schedule must delete. The text of sections 4.3, 5, and 6.2 uses option (a) until the owner decides. |
| O11 | Decided on 2026-12-04 (the recommended option), with open item O15 of specification 06: how a user learns that a schedule of `defaults` or of `templates.base` clears the files of a user template (specification 06). Open item O15 of specification 06 is the same decision, and that document follows this one. The user gives the name of that template, thus the name cannot tell it. Option (a): the documents only. The administrator tells the users, and the notice at the reset gives the cause. Consequence: no new field. A user who gets no information learns of the schedule at the first reset. Option (b): the template `data` gets two fields of warren, with the schedule and with the time zone. Consequence: a client can show the schedule. The public documentation names no such field, and `protocol.md`, section 4.6, records no field that Open WebUI 0.13.4 shows for it. Recommendation: option (a), because a field that no client shows gives no information to a user, and the documentation gives no name for it. The text of sections 3, 4.6, and 5 uses option (a). |
| O12 | Not decided: a policy with a schedule that goes away from the file and comes back. Option (a): the marks stay on the objects, and the old marks apply again. Consequence: after the delete delay, warren resets each sandbox that missed a time of the schedule while the policy was absent. An administrator who puts a policy back can lose all its files after that delay. Option (b): the reaper removes the mark of an object that has no policy. Consequence: a policy that comes back is a new schedule (R5). Warren does not do the resets that were due while the policy was absent. Recommendation: option (b), because it is the safer result for the files of users, and it agrees with the rule of `policies.md`, section 11.1. The text of R5 and of sections 4.3.3, 4.4, 4.5, 5, and 6.2 uses option (b) until the owner decides. |
| O13 | Not decided: two warren processes that have different schedule texts for one policy, for example in a rollout. Option (a): no new rule. Each process replaces the mark of the other process (rule 2), and no reset occurs in that period. Consequence: warren does not do a time of the schedule that is in that period. The period is usually one to two minutes. It has no limit when a rollout does not complete. Option (b): a process does not replace a mark that is less than 5 minutes old. Consequence: the newer text is in use in a usual rollout, and warren loses no time of the new schedule. Warren gets a new time value. When a rollout does not complete, the marks change each 5 minutes. Recommendation: option (a), because no file goes away while the processes do not agree, and R5 stays true. The text of section 4.2 uses option (a) until the owner decides. |
| O14 | Decided on 2026-12-04 (the recommended option), with open item O16 of specification 06: the scheduled reset for a blocked user template (specification 06, section 7.3). Open item O16 of specification 06 is the same decision, and that document follows this one. Such a template cannot start a sandbox. Option (a): the schedule applies. Warren stops the pod, deletes the files, and makes the empty volume. Consequence: the schedule of the administrator applies to each template. The use of that sandbox ends at the reset, until a person corrects the template. Requirement R12 of specification 06 stays true: the cause of the stop is the schedule, and not the state of the template. Option (b): warren does no scheduled reset for a blocked template. Consequence: the pod and the files stay through each time of the schedule. After the correction of the template, the old mark makes the sandbox due immediately, with no delete delay. Recommendation: option (a), because the schedule comes from the administrator, and a template that violates the rules must not keep files longer than a correct template. The table of specification 06, section 7.3, has the same result. The text of section 4.5 uses option (a). |

The status of this document records the approval of 2026-12-04: the work uses the recommended option of each open item of this table. Rows O11 and O14 have the form "Decided on 2026-12-04", because open items O15 and O16 of specification 06 are the same decisions. The other rows keep their text of 2026-12-04.

## 8. Acceptance

1. The tests of section 6 pass.
2. A policy file with no `reset` key gives the same behaviour as before, and warren writes no new annotation.
3. The cluster check of section 6.3 passes. Its step 4 starts warren again between the mark and the time of the schedule. Thus the check shows that the mark of a previous warren process gives the reset.
4. No scheduled reset holds a worker for more than 70 seconds (section 4.3.4).
5. A stop of warren with a signal ends in the grace period of specification 02, section 4.6. Each reset that deleted a volume is then complete.
