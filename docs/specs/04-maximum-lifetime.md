# Specification 04: maximum lifetime of a sandbox pod, and notice before a stop

Status: approved. The owner decided on 2026-11-29 to give a notice before each stop (open item O1). The owner approved the design on 2026-12-04, with the recommended option of each open item of section 6. Open item O10 was found later. The owner decided it on 2026-12-08, with option (a). The work is implemented. The parts in the files of specification 01 are also implemented: case E62 and the policy `short-life` in `test/e2e`, and the time of this work in the key `timeout-minutes` of `e2e.yml`. The first complete run of the end-to-end test was on 2026-12-25. Case E62 passed (specification 01, section 5).

## 1. Purpose

`feature-parity.md`, section 7, had this row with the plan value "Later" before the decisions of 2026-11-28:

> Maximum lifetime, for the orchestrator and for each template. The orchestrator stops the instance, also during use.

The public documentation says the same (`docs.openwebui.com/features/open-terminal/terminals/orchestration/`, section "Idle Cleanup, Lifetime and Scheduled Resets", read on 2026-11-28):

- The orchestrator has the setting `TERMINALS_MAX_LIFETIME_MINUTES`. The default is 0, which turns the function off.
- The time counts from the start of the instance. The stop comes also during use.
- A terminal can have its own value, `max_lifetime_minutes`, which replaces the value of the server. The value 0 turns the function off for that terminal.
- A terminal can also have its own idle time, `idle_timeout_minutes`, with the same rules.
- The stop keeps the files.
- The documentation describes no notice to the user before the stop.

The last read of the page was on 2026-12-04. The page had the same facts.
At this time, no fact document of `docs/` has these three names. The work records them in `feature-parity.md`, section 7, with the address of the page (section 4).

Warren stops a sandbox only when it is idle. A sandbox with an open terminal can operate with no end.
A maximum lifetime gives each pod an end. The next pod starts with the current image, the current policy, and a clean container file system.

This specification has a second subject: the notice before a stop.
At this time, warren deletes a pod and tells its open connections nothing. A WebSocket then closes as after a failure (section 3.7).
The owner decided on 2026-11-29 that warren gives a notice to the open connections before each stop that it decides (R7).
Thus the notice also changes the stop, restart, delete, and reset operations, the stop for a removed policy, and each other stop of section 3.7.7.

## 2. Requirements

| No. | Requirement |
|---|---|
| R1 | An administrator can set a maximum lifetime for all policies and for one policy. |
| R2 | When a pod is older than the maximum lifetime, warren stops it. Open requests and open WebSockets do not prevent the stop. |
| R3 | The volume of the sandbox stays. The next request starts a new pod. |
| R4 | The age of a pod does not depend on a restart of warren. |
| R5 | A change of the value in the policy file applies immediately, also to the pods that operate. This is the rule of the idle time (`policies.md`, section 11). |
| R6 | The default is "no maximum lifetime". An installation that does not set the value gets no stop because of the age of a pod. |
| R7 | Before each stop that warren decides, warren closes the open WebSockets of the pod. The close code and the text give the cause. An HTTP request in progress gets the status 503 with the same text, if warren sent no part of the response. This applies to each such stop, not only to the maximum lifetime. Section 3.7.5 gives the limit for a connection of a different warren process. |

## 3. Design

### 3.1 Configuration

| Place | Name | Default | Notes |
|---|---|---|---|
| Flag | `--max-lifetime` | `0` | For a policy that sets no value. `0` means no maximum lifetime. |
| Variable | `WARREN_MAX_LIFETIME` | | The same as the flag. |
| Policy key | `maxLifetime` | The flag | A time, as `idleTimeout`. `0` means no maximum lifetime for this policy. |
| `defaults` of the policy file | `maxLifetime` | | A policy uses it when it sets no value. |

Rules for the policy key and for `defaults.maxLifetime`:

- The form is the form of all times in the file (`policies.md`, section 4): a number with the unit `s`, `m`, `h`, or `d`.
- The minimum is `1m`. A smaller value that is not `0` is an error.
- A negative value is an error.
- `Spec.validate` in `internal/policy/policy.go` examines the value, next to `idleTimeout`. `decodeFile` calls that function for `defaults` and for each policy. Thus an error has the line of the policy, or the line of `defaults`.
- The minimum is the new constant `MinMaxLifetime` = `time.Minute`, as `MinRetention`.

Rules for the flag and for the variable:

- The form is the time form of Go, as for `--idle-timeout`. The units are `s`, `m`, and `h`. The unit `d` is not valid (`time.ParseDuration`).
- The same minimum applies. `parseFlags` refuses a negative value, and a value that is more than `0` and less than `1m`. Warren then does not start.
- The chart value `limits.maxLifetime` sets the variable (specification 02, section 4.2). It has the form of the flag.

The cause of the minimum is the time between two runs of the reaper, which is 30 seconds. A smaller value has no exact effect.
The minimum does not make sure that a pod has the time to start. Section 3.2 applies.

If the maximum lifetime of a policy is less than its idle time, the idle time never applies. Warren then writes a warning to its log. This is not an error.

Rules for the warning:

- The comparison uses the two values in effect. A value in effect is the value of the policy after the `defaults` apply. If the policy then has no value, it is the value of the flag.
- Warren writes the warning only when the two values are more than `0`. The value `0` turns one of the two functions off. A comparison with it shows nothing.
- Warren writes one record for each such policy. The record has the fields `policy`, `maxLifetime`, and `idleTimeout`.
- The text is `the maximum lifetime of a policy is less than its idle time. The idle time never applies.`
- Warren writes the records at its start. It writes them again after each change of the policy file that it accepts.
- The package `internal/policy` has no logger, and it does not have the values of the flags. Thus the place is `cmd/warren/main.go`.
- Add the function `warnShortLifetime(logger, policies, idleTimeout, maxLifetime)`. The third and the fourth parameter are the values of the two flags.
- `run` calls it after the first `policy.Parse`. `watchPolicies` calls it after `store.Replace`, and gets the two flag values as new parameters.
- The function gets a list of policies. Thus the work of specification 06 can call it for the policy of `templates.base`.

### 3.2 Age of a pod

The age is the time since `metadata.creationTimestamp` of the pod. Kubernetes keeps this time, thus R4 is true with no new annotation.

A restart of the container in the pod does not change the age.
A restart operation, an idle stop, and each other stop make a new pod. The age then starts again.

The age includes the time before the pod is ready. In that time, Kubernetes selects a node, pulls the image, and starts the container.
Thus the time of use is shorter than the value. The public documentation has the same start point (section 1).
A sandbox cannot change `metadata.creationTimestamp`. Thus a sandbox cannot make its pod younger.

### 3.3 Stop

Add one case to the `switch` in `Reap` (`internal/kube/reaper.go`), after the case `not_ready` and before the case `idle`:

- Condition: the maximum lifetime of the pod is more than `0`, and the age is more than the maximum lifetime.
- Action: a stop with the reason `max_lifetime` and `idleOnly` = `false`. The stop gives the notice of section 3.7 first. Section 3.7.4 gives the functions that the reaper calls.
- `sendDelete` counts the stop in the metric `warren_sandbox_reaps_total{reason="max_lifetime"}`. The audit record `sandbox deleted` has the same reason.

The condition does not examine if the pod is ready. Open item O6 applies.

- A pod that is not ready and is older than the value also stops with the reason `max_lifetime`.
- For such a pod, the reaper writes one warning before the stop. The record has the fields `sandbox` and `template`.
- The text is `warren stopped a sandbox at its maximum lifetime before the sandbox was ready. The maximum lifetime of the policy is too short.`
- The value must be more than the time that a pod needs to start. Warren does not examine this at the read of the file, because it does not know that time.
- With a smaller value, each pod stops before its first use, and the next request starts a new pod. The warning tells the administrator the cause.
- The cases `start_error` and `not_ready` come first in the `switch`. They keep their reasons for a pod that they stop.

Add the function `maxLifetime(pod)`. It reads the value from the policy of this time, as `idleTimeout(pod)` does. If the policy sets no value, the function returns `Config.MaxLifetime`.
If the policy is not in the file at the call, the function returns `0`. A change of the file can come between the case `no_policy` and this call.
The next run then stops the pod with the reason `no_policy`. Thus the function needs no annotation on the pod.

A user template that violates the template rules is a different condition (specification 06, sections 7.2 and 7.3). The owner decided on 2026-11-28 that its pods continue.

- The policy source returns a policy for such a template, with a mark that refuses each new start. The pod is not an orphan, and the case `no_policy` does not apply.
- The maximum lifetime of that policy comes only from the flag, from `defaults`, and from `templates.base`. A user cannot set these values, thus they are always valid.
- `maxLifetime(pod)` uses that policy with no special rule. The pod continues, and warren stops it at its maximum lifetime with the reason `max_lifetime`.
- With specification 06, the function reads the policy with `Lookup`. For a held user template, it uses the policy of `Rules.Base`: `defaults` and `templates.base` (specification 06, section 7.3).
- The next request for the sandbox gets the refusal of specification 06: the status 409, or the close code 4003 for a WebSocket. The browser client does not connect again after the code 4003 (`protocol.md`, section 4.2.3).

The stop can be a maximum of 32 seconds late. The time between two runs of the reaper is 30 seconds, and the notice adds a maximum of 2 seconds (section 3.7.4).

### 3.4 What a user sees

Two terms of this section and of section 3.7:

- The client is the peer of warren on a connection. It is always the Open WebUI backend (`protocol.md`, section 4).
- The browser client is the program of Open WebUI in the browser of the user. It gets the close code that the Open WebUI backend sends to it.

The tests of warren show what the client gets. What the browser client gets is a fact of Open WebUI. Open item O3 applies.

At a stop with the reason `max_lifetime`, these are the results for the connections:

- An open WebSocket closes with the code 1012 and the text "The terminal restarts: maximum lifetime" (section 3.7).
- The agent WebSocket of path G gets the same code and text. The Open WebUI backend uses that WebSocket itself (`protocol.md`, section 4.7), and no recorded fact gives a retry rule for it.
- An HTTP request can be in progress on the old pod. If warren sent no part of the response, the request gets the status 503 with the same text.
- That reply has the header `Retry-After` with the value `5`. Section 3.7.8 gives the details.
- If warren sent a part of the response, the response stops.
- No recorded fact says that Open WebUI sends a request again after the status 503 (`protocol.md`, sections 4.1, 4.3, and 4.4). Thus a tool call in progress fails with the text.

These are the results for the sandbox:

- Kubernetes sends the TERM signal to the main process of the container. After the grace period of 10 seconds (`buildPod`), it stops all processes that remain.
- A process that the user started possibly gets no signal that it can handle.
- A shell session, an agent session, and a process of the old pod do not continue.
- Files in the home directory stay, if the policy has persistent storage.
- The user loses the files in `/tmp`, and the files of a policy with ephemeral storage.

These are the results after the notice, for the browser client:

- `protocol.md`, section 4.2.3, names the codes after which the browser client stops. The code 1012 is not one of them. It names only 1011 and 1013 as codes after which the browser client tries again.
- Inference: the browser client connects again after the code 1012. Open item O3 must show this. On 2026-12-04 the source gave the answer for each type of browser WebSocket, with exceptions (open items O3 and O10, `protocol.md`, section 4.2.3). The owner decided on 2026-12-08 to keep the code 1012 with these exceptions (open item O10, option (a)).
- Each new connection calls `Acquire` before warren connects to the sandbox. Thus the new connection starts a new pod.
- A WebSocket that needs no state of the old pod operates on the new pod. An example is the `events` route.
- A WebSocket of a terminal session (`api/terminals/{session_id}`) does not operate on the new pod. The session was in the memory of the old pod.
- Open Terminal refuses a session that it does not know with the status 403 (`open-terminal-api.md`, section 4.3). Warren changes that status to the close code 4004 (`dialSandbox`).
- The interactive terminal of the browser stops after the code 4004 (`protocol.md`, section 4.2.3). The user opens a new terminal session.
- The same applies to the route `execute/{process_id}/status`: the process was in the old pod.
- Thus each open terminal session causes one start of a new pod. If no person uses that pod, it stops at its idle time.

`policies.md`, section 7.3, must give this warning: with ephemeral storage, the maximum lifetime deletes the files of the user during use.

The result of the next connection or request depends on the reason of the stop (section 3.7.7):

| Reason of the stop | Result of the next connection or request |
|---|---|
| `max_lifetime`, `scheduled_reset`, `api`, `api_restart`, `network_changed`, `volume_gone`, `idle`, `failed`, `start_error`, `not_ready`, `bad_key`, `unreachable`, `no_network_policy` | A new pod starts. After a delete operation or a reset, the new pod has an empty home directory. |
| `no_policy`, when the policy is not in the file. `template_deleted`. | No pod starts. The status is 404, or the close code is 4004. The browser client stops. |
| `no_policy`, when the policy has a different scope | A new pod of the new scope starts. It has a different sandbox name, and it does not use the volume of the previous scope (`policies.md`, section 11). |
| Each reason, for a user template that violates the template rules (section 3.3) | No pod starts. The status is 409, or the close code is 4003. The browser client stops. |
| `public_address` | A new pod starts. Warren stops it again before its first use (`tryAcquire`). The status is 502, or the close code is 1011. This repeats at each attempt until the administrator corrects the blocked networks. |
| Each reason, while warren is not ready | No pod starts. The status is 503, or the close code is 1013. The browser client tries again. |

A stop operation does not prevent the next start: the next request of a user starts the sandbox again (`policies.md`, section 10).
Thus a stop operation on a sandbox with an open connection has a short effect only. The browser client connects again, and a new pod starts.
The code of this time has the same result with the code 1011. Open item O7 applies.

### 3.5 Interaction with other functions

| Function | Interaction |
|---|---|
| Idle time | Independent. The condition that is true first stops the pod. |
| Scheduled reset (specification 05) | Independent. A reset deletes files. The maximum lifetime keeps the volume. |
| Instance list | The sandbox shows as stopped until the next request, if it has a volume. |
| Limits for sandboxes | A stopped pod does not count. |
| A pod of the test of the network plugin | It does not have the label `managed-by` of a sandbox. The reaper does not see it. |
| A user template that violates the template rules (specification 06) | The pod continues until its maximum lifetime (section 3.3). After the stop, a new connection gets the close code 4003, and no new pod starts. |
| Two warren processes in a rollout (specification 02, section 4.6) | Each process gives the notice to its own connections (section 3.7.5). |
| Warren is not ready (`isolation.md`, section 4) | The reaper operates, and the maximum lifetime applies, as the idle time does. An open terminal of an old pod closes with the notice. The sandbox starts again only when warren is ready (section 3.4). Open item O8 applies. |

### 3.6 Management API

The documentation names the template fields `idle_timeout_minutes` and `max_lifetime_minutes` (section 1).
The terminal dialog of Open WebUI does not have them. The documentation lists the fields of the dialog on a second page, and the two fields are not in that list.
The page is `docs.openwebui.com/features/open-terminal/terminals/orchestration/creating-terminals`, read on 2026-12-04.
Warren gives the two values in the `data` of each template, with the names of the documentation. The documentation does not give the place of the fields in a reply. The place in `data` is a decision of warren.

Rules for the two values:

- Each field shows the value in effect for the template. This is the value that the reaper uses.
- The value in effect is `idleTimeout` or `maxLifetime` of the policy, after the `defaults` of the file apply. If the policy then has no value, it is the value of the flag: `--idle-timeout` or `--max-lifetime`.
- The type is a JSON integer. The field is always in the `data`, and it is never null.
- The unit is one minute. Warren rounds a time up to the next minute.
- The value 0 means that the function is off for the template. The documentation gives the same meaning to the value 0.
- For a user template (specification 06), the rule is the same. The policy of such a template gets the two times from `defaults` and from `templates.base`, and then from the flags. A user cannot set them.
- The two fields are output only. A write call of specification 06 ignores them, and returns no error for them. The dialog of Open WebUI cannot set them.
- The two fields are not a part of the stored data of a user template. Warren calculates them from the policy at each read call, and for the reply of a write call.
- Thus a client that sends the value `0` in a write call does not turn the idle time or the maximum lifetime off.

`api.Handler` does not have the values of the two flags at this time (`internal/api/api.go`). The default of `--idle-timeout` is 30 minutes. Without the flag value, a policy with no key shows 0, which means "off", while the reaper stops its pods after 30 minutes.
Thus `api.Handler` gets the fields `IdleTimeout` and `MaxLifetime`, as it has `DefaultImage`. `cmd/warren/main.go` sets them from the two flags, at the place where it makes the handler.

Open WebUI sends the JSON body of a template read call to the browser (`protocol.md`, section 4.6). No recorded fact says that Open WebUI accepts a field in `data` that it does not know.
The template read calls are in the path of each user request. Thus a wrong assumption stops all terminals. Open item O5 applies.
A client of the management API can read the two values.

### 3.7 Notice to open connections

At this time, the manager deletes a pod, and the proxy sees only that the connection to the sandbox stops.
The client then gets the close code that the sandbox sends when it stops (`internal/proxy/ws.go`, `sandboxCloseCode`).
If the connection stops with no close message, the client gets the code 1011, which is the code for a failure.
No fact document records the code that Open Terminal sends when it gets the TERM signal.
A stop that warren decides is not a failure. The client must get the cause.

Design: the lease tells the proxy about the stop. The proxy tells the manager when its client has the notice.
The decision is also a record on the pod. A second warren process reads that record (section 3.7.5).

The code and the text are information for the user. They are not proof that warren decided a stop.

- The source of Open WebUI 0.13.4 gives the code 1012 to the browser client, with no text (`protocol.md`, sections 4.2.1 and 4.2.2). Case E24 of specification 01 measures the text. Thus a person in Open WebUI does not see the cause. The text stays in the log of warren, and it gets to a client that is not Open WebUI. The owner decided on 2026-12-08 to keep the code 1012 and the text (open item O10, option (a)).
- Warren passes a close code and a text of a sandbox to the client, as at this time. Thus a sandbox can also send the code 1012 with each text.
- Open Terminal sends the code 1012 on the routes `desktop/stream` and `desktop/audio` when the desktop closes (`open-terminal-api.md`, section 4.3).
- The proof for an administrator is the log of warren. The audit text of a relay starts with `sandbox stopped: ` for a notice (section 3.7.1). It starts with `closed by sandbox` for a close message of the sandbox.
- A test of the notice examines the code together with the text of section 3.7.7. The code alone is not sufficient.

#### 3.7.1 The lease

```go
// Lease, in internal/backend:

// Done returns a channel that closes when the sandbox stops or gets a new
// address, or when the backend decides to stop it. The holder of the
// lease must then end its use of the address.
Done() <-chan struct{}

// Cause returns a short text for the client. It is valid after Done closes.
Cause() string

// Notified tells the backend that the holder gave the notice to its
// client. The holder calls it one time, after Done closes.
Notified()
```

The comment of `Lease` says at this time: "While a lease is open, the backend must not stop the sandbox". Change it. A lease prevents only the idle stop. Before each other stop, the backend closes `Done`.

Rules for the holder of a lease:

- A WebSocket relay waits for `Done` together with its two connections (`session.finish`). On `Done`, it sends the code 1012 and the text of `Cause` to the client.
- The relay calls `Notified` immediately after that write returns, with a success or with a failure. Then it sends the code 1001 to the sandbox. It then waits for the close replies, as it does at the stop of warren.
- After a failed write to the sandbox, the relay continues to read the client and discards its input, until the reply to the close message or the end of the close wait. If not, the client can lose the last output and the close code.
- Thus the sandbox has no effect on the time of `Notified`. A sandbox that does not answer the close message cannot delay a stop.
- When the sandbox side of a relay stops first, the relay examines `Done` before it selects the code for the client. If `Done` is closed, the client gets the code 1012 and the text of `Cause`.
- If `Done` is open at that time and the sandbox gave no close code, the relay waits a maximum of 1 second for `Done`. This is the condition that gives the code 1011 at this time. A real failure of a sandbox thus gets to the client a maximum of 1 second later.
- If `Done` closes in that wait, the client gets the code 1012 and the text of `Cause`.
- This wait and the wait of `finish` after a failed write use one timer of 1 second. The two waits together are not longer than that.
- These are two conditions: `Done` is closed when the sandbox side stops, or `Done` closes in the wait of 1 second. In these two conditions the relay does the steps of the `Done` condition.
- It calls `Notified` immediately after the write of the code 1012 returns, with a success or with a failure.
- Without that call, the stop waits for `Release`, which comes only after the close wait of the relay.
- In each condition in which the relay sends the code 1012 with the text of `Cause`, `finish` returns the audit text `sandbox stopped: ` and the text of `Cause`.
- Warren already sends the code 1012 to each client when warren stops (`session.finish`). Section 3.4 gives the rule of the browser client for this code.
- A WebSocket handler has its lease before the relay starts. In that time it connects to the sandbox (`dialSandbox`) and sends the first message. The handshake has a limit of 15 seconds, and the sandbox controls its time.
- Thus `ServeWS` acts on `Done` from the time at which it has the lease. The context of `dialSandbox` ends on `Done`.
- If `dialSandbox` or the write of the first message fails, the handler examines `Done` before it selects the code. With no HTTP status from the sandbox, it uses the wait of 1 second of the relay.
- If `dialSandbox` fails because the client went away, there is no wait for `Done`. If `Done` is open, the audit text is `client went away`, and no kind of `warren_proxy_errors_total` counts it.
- If `Done` is closed, `refuse` sends the code 1012 and the text of `Cause`. The audit text is `sandbox stopped: ` and the text of `Cause`.
- The handler then counts the kind `stopped` in `warren_proxy_errors_total`, and not the kind `upstream`. This applies to a failure of `dialSandbox` and to a failure of the write of the first message.
- The handler calls `Notified` immediately after the write of that close message. It does not wait for the reply of the client first.
- A status 401, 403, or 404 of the sandbox in the handshake keeps its close code (4001 or 4004) while `Done` is open.
- An HTTP request cancels its request to the sandbox on `Done`. It then calls `Notified`, and it gives the reply of section 3.7.8.
- `Release` also counts as `Notified`. A holder that ends has no client to tell.
- The text of `Cause` has no data of a user and no name of a Kubernetes object.
- The development backend (`backend.Static`) returns a channel that never closes. Its `Cause` returns an empty text, and its `Notified` does nothing.

#### 3.7.2 Records of the manager

- The state of a sandbox (`state` in `internal/kube/manager.go`) has a count of leases at this time. Change the count to a set of the open leases. The number of leases is the size of the set.
- Each lease of the manager gets five fields. They are the UID of its pod, the channel of `Done`, the text of `Cause`, and a mark `announced`. The fifth field is a channel that `Notified` closes.
- `tryAcquire` puts the lease into the set in the hold of `m.mu` in which it examines the delete mark. The UID is the UID of the pod that `tryAcquire` examined. `Release` takes the lease out of the set.
- Add the function `announceLocked(name, uid, reason)`. The caller holds `m.mu`. The function looks at each lease of the sandbox that has this UID and no mark `announced`.
- For each such lease, it sets the text of `Cause` and the mark, and then it closes the channel of `Done`. It returns these leases.
- Thus `Done` of one lease closes one time only, also when two callers stop the same pod at the same time. A second close of a channel stops the process.
- A lease of a previous pod with the same name has a different UID. It gets no notice for the new pod.
- `Cause` reads its text in a hold of `m.mu`. `Notified` and `Release` close the second channel one time only (`sync.Once`).

#### 3.7.3 Sequence of a stop

Divide `deletePod` into three functions. `deletePod` keeps its parameters. It calls the three functions for one pod.

| Step | Function | Action |
|---|---|---|
| 1 | `beginStop(ctx, pod, reason, idleOnly)` | Take `m.mu`. If the delete mark `st.deleting` has the UID of the pod, do nothing more. With `idleOnly`, do nothing more if the sandbox has a lease. Set the delete mark. Call `announceLocked`. Release `m.mu`. |
| 2 | `beginStop` | If the reason is not `idle`, write the annotation `warren.coderpunch.io/stop-reason` to the pod (section 3.7.5). The function returns a record of the stop: the pod, the reason, and the leases of step 1. |
| 3 | `awaitNotice(ctx, stops)` | Wait until each lease of step 1 is notified or released. The maximum time is `Config.NoticeWait`. Do not hold `m.mu`. |
| 4 | `sendDelete(ctx, stop)` | Send the delete request with the UID of the pod, as `deletePod` does at this time. Write the metric and the audit record. |

- From step 1, `tryAcquire` gives no new lease on the pod. It examines the delete mark in the same hold of `m.mu` in which it adds a lease. Thus no lease can miss the notice.
- `Config.NoticeWait` is a new field of `kube.Config`. The default is 2 seconds, and `kube.New` sets it, as it sets `ReapInterval`. It has no flag.
- The wait of step 3 uses a timer of the operating system. It does not use the simulated clock (`Config.Now`). The unit tests set `Config.NoticeWait` to a few milliseconds.
- With no lease in step 1, step 3 does not wait.
- A relay whose client does not read can hold the close message for 3 seconds (`closeWait`). The wait ends after `Config.NoticeWait`, and the stop continues. A relay that is slow must not keep a pod that warren decided to stop.
- If the context ends in step 3, step 4 follows immediately. Its delete request then fails, and section 3.7.6 applies.

#### 3.7.4 Stops of one reaper run

The reaper has one goroutine. It must not wait for each pod: N pods with slow clients then hold all work of the reaper for 2N seconds.

- `Reap` keeps a list of the stops of the run. Each stop in the loop of `Reap` calls `beginStop` in place of `deletePod`, and adds the result to the list.
- `reconcileNetworkPolicies` gets the list as a parameter. It does the same for its `network_changed` stops.
- After `reconcileNetworkPolicies`, `Reap` calls `awaitNotice` one time for the complete list. Then it calls `sendDelete` for each stop of the list. Then `reapVolumes` runs.
- Thus the notice adds a maximum of `Config.NoticeWait` to one run, for each number of pods. All `Done` channels of the run close before the wait starts.
- The repair of the network policies comes before the wait. It is not later than at this time.
- The time between two runs stays 30 seconds. The ticker of `Run` does not start again after a run.
- The log record about the pods of a previous version counts the `no_network_policy` stops whose delete request was successful.
- A stop in the path of a request uses `deletePod` for one pod. These are the stops in `tryAcquire` and in `startBy`, and the stop, restart, delete, and reset operations. Only that request waits, for a maximum of `Config.NoticeWait`.
- The reset workers of specification 05 use `deletePod` in the same way. Each worker waits only for its own pod.

#### 3.7.5 Two warren processes

The leases are in the memory of one process (`docs/specs/README.md`, section 2). In a rollout, two warren processes operate for a short time (specification 02, section 4.6).
The new process runs its reaper from its start. It can decide a stop of a pod while the old process has the WebSockets of that pod.
Thus the decision to stop a pod is also a record in Kubernetes, and each process gives the notice to its own leases. Open item O4 applies.

- The annotation `warren.coderpunch.io/stop-reason` on a pod means: warren decided to stop this pod. The value is the reason. The constant is `AnnotationStopReason` in `internal/kube/objects.go`.
- The patch of step 2 has `metadata.uid` of the pod that warren examined. Thus it cannot mark a new pod with the same name.
- If the pod in the cache already has the annotation, step 2 writes nothing. The first reason stays.
- The Role needs no new permission. The verb `patch` on `pods` is in the list (`policies.md`, section 12).
- `podChanged` gets a new rule. The rule applies when an event shows a pod with this annotation, a pod with a deletion time, a pod that failed, or the removal of a pod. The handler then calls `announceLocked` for the UID of that pod, with the reason of the annotation.
- Thus a process gives the notice also for a stop that a different process decided. It gives the notice also for a stop that warren did not decide, for example a delete by a person or by Kubernetes.
- After a gap in the pod watch, one update event can replace a pod with a new pod of the same name. The UID then changes, and no delete event comes. The handler does for the old pod what it does for the removal of a pod.
- A pod can get a new address with the same UID, for example when its node starts again. The leases with the old address then get the notice. While the pod watch does not operate, warren reads the pod before each request (`isolation.md`, section 10). A read that shows that the pod is gone, stops, failed, or has a new address also gives the notice. Two types of leases get this read also when no new request comes: a lease that started with no reply of the Kubernetes API, and a lease from the time before a long loss of the pod watch.
- `tryAcquire` gives no lease on a pod that has the annotation. The caller waits, as it does for a pod in deletion. The rule is in the first `switch` of `tryAcquire` and in its last hold of `m.mu`.
- `startBy` handles a pod that has the annotation as it handles a pod in deletion. It does not return at its first test. It calls `waitGone` for the UID of the pod, and then it starts the sandbox.
- `startBy` does not call `deletePod` for such a pod. The process that decided the stop sends the delete request. After a delete request that failed, the next run of the reaper sends it (section 3.7.6).
- Thus a start operation of the management API does not report a success for a pod that warren decided to stop.
- The other readers of the pod cache do not change: `podStatus`, `Instances`, and `countLocked` see the pod as a pod that operates until it has a deletion time.
- Add one case at the start of the `switch` in `Reap`: a pod that has the annotation and no deletion time. The action is a stop with the reason of the annotation.
- Thus the next run, or a different process, completes a stop that did not get its delete request. A decision is not lost when warren stops between step 2 and step 4.
- A different process can send the delete request while the first process waits in step 3. This is not an error. Each process closed `Done` of its leases before that time.
- The idle stop writes no annotation. In the process that decides it, the pod has no lease. A lease of a different process gets the notice from the deletion time, with the default text.
- A process can read a reason that it does not know, for example in a rollout to a different version. It then uses the default text of section 3.7.7. The reaper uses the reason `other` in the metric and in the audit record.
- A sandbox cannot write the annotation. Its pod has no credential for Kubernetes (`isolation.md`, section 2).

Limit of the notice for a lease of a different process:

- The process that decides a stop waits only for its own leases. With no lease of its own, it sends the delete request immediately after the annotation.
- The holder process gives the notice when its pod cache shows the annotation or the deletion time. This is usually before Kubernetes stops the container.
- If the sandbox closes a connection with a close code before that time, the client gets the code of the sandbox.
- If the connection to the sandbox breaks before that time, the relay waits 1 second for the pod cache (section 3.7.1). After that second, the client gets the code 1011.
- In the process that decides a stop, there is no such limit. `Done` closes before the delete request.

#### 3.7.6 Failures

- A notice is final. After `Done` closes, the holder ends its use of the sandbox, also if the delete request fails afterwards.
- If the delete request fails, `sendDelete` removes the delete mark and returns the error, as `deletePod` does at this time. A status "not found" is a success.
- The annotation stays on the pod after a delete request that failed. No request gets a lease on that pod, and a start operation waits for it. The next run of the reaper sends the delete request again (section 3.7.5).
- A request that waits for such a pod gets the result of a pod in deletion. That is the status 503 with a `Retry-After` header, or the close code 1013, at the time limit of the start.
- If the write of the annotation fails, warren writes a log record, and the stop continues with step 3. The notice to the leases of this process does not depend on the annotation.
- Kubernetes refuses the write of the annotation for a pod with a different UID. The status is 409 or 422. An admission policy that a pod violates can also refuse the write with the status 422. Thus after one of these statuses, `beginStop` reads the pod from the API server.
- The pod is gone when the status of the write or of the read is "not found", or when the pod has a different UID. The stop ends with no error, and `beginStop` removes the delete mark. If the pod cache still shows the pod, the mark stays until the event that removes the pod from the cache, as after a successful delete request. The same applies to a status "not found" of the delete request. Thus a caller that waits for the cache does not send the same request again with no pause.
- If the pod has the same UID, or if the read fails, the write of the annotation failed: warren writes the log record, and the stop continues with step 3. The delete request has the UID of the pod.
- For a pod that is gone, `beginStop` returns no record of a stop. Thus no wait and no delete request follow, as for a status "not found" of the delete request.
- If the write of the annotation and the delete request fail, the pod has no mark and no annotation. A client can then connect again to the same pod. The next decision gives a new notice to the new leases.
- A delete request that failed wakes the callers that wait for the sandbox. The caller that sent it, for example a request for a pod with the phase `Failed`, waits for 1 second (`pollInterval`) before its next attempt.

#### 3.7.7 Reasons and texts

`beginStop` gives the notice for each reason. No reason is exempt.
A pod that is not ready can have a lease from the time before. The same applies to a pod that warren cannot connect to, and to a pod that refuses its key.
An idle pod has no lease in the process that decides the stop. Thus `announceLocked` finds nothing for it.

| Reason | Text for the client |
|---|---|
| `max_lifetime` | The terminal restarts: maximum lifetime |
| `scheduled_reset` (specification 05) | The terminal restarts: scheduled reset |
| `api` | The terminal stops: a management operation |
| `api_restart` | The terminal restarts: a management operation |
| `template_deleted` (specification 06) | The terminal stops: a person deleted it |
| `no_policy`, `network_changed` | The terminal stops: its configuration changed |
| Each other reason: `volume_gone`, `public_address`, `failed`, `start_error`, `not_ready`, `bad_key`, `unreachable`, `no_network_policy`, `idle`, `other`. Also a pod with no annotation, and a pod with a new address (section 3.7.5). | The terminal stops |

- The reason `api` is the reason of the stop, delete, and reset operations of the management API.
- The restart operation gets the new reason `api_restart`: `Restart` gives that reason to `deletePod`. At this time it gives the reason `api`, and the text of `api` is not correct for a restart.
- Thus the metric `warren_sandbox_reaps_total` and the audit record have the value `api_restart` for a restart operation.
- No text names the person who sent an operation. A management call has no identity of a user (`protocol.md`, section 4.6), and the sender is not always an administrator.
- The texts with the word "restarts" give the usual result. Section 3.4 gives the result when the policy cannot start a sandbox at that time.
- The texts are constants in `internal/kube`. The function `causeText(reason)` returns the text of the row. It returns the last text for each reason that has no row of its own.
- The last row is the default text. Thus no reason is without a text.
- Each text has a maximum of 123 bytes. That is the limit of a close message (`closeConn`).

#### 3.7.8 HTTP requests

- `serveRoute` gives the request to the sandbox a context of its own. The context comes from `context.WithCancelCause`.
- After `Acquire`, a goroutine of `serveRoute` waits for `Done` of the lease, and for the end of the request.
- On `Done`, the goroutine cancels the context with the cause `errSandboxStopped`. Then it calls `Notified`. `errSandboxStopped` is a new error value in `internal/proxy`.
- The reverse proxy gives a cancelled request to `errorHandler`. At this time, that function sees each cancelled request as a client that went away, and it writes the status 499.
- Thus `errorHandler` examines `context.Cause` of the request first. If the cause is `errSandboxStopped`, it writes the reply of this section. The test for a client that went away comes after that.
- The reply has the status 503, and the header `Retry-After` with the value `5`. That is the value for a sandbox that is not ready (`acquireFailed`). The value is the same for each reason.
- The body has the text of `Cause`, in the form of each error reply of warren (`httpx.Error`).
- The field `detail` of the log record `access` is `sandbox stopped: ` and the text of `Cause`.
- The metric `warren_proxy_errors_total` gets the new kind `stopped` for this reply.
- If warren sent a part of the response, the cancel stops the copy of the response. The reverse proxy then ends the connection to the client (`http.ErrAbortHandler`), as for each failure in a response.
- The sandbox possibly did a part of the request before the cancel. Warren cannot know this.
- The next request gets the result of the table in section 3.4.
- `serveOpenAPI` also has a lease while it reads the document of the sandbox. The read has a limit of 2 seconds, and it stops on `Done`. `Release` counts as `Notified`.
- If that read stops, the reply is the complete tool list, as at this time.
- Warren reads a maximum of 4 documents at the same time. A request that must wait for its turn has no lease in that time.

## 4. Changes

| File | Change |
|---|---|
| `internal/policy/policy.go` | `Spec.MaxLifetime *time.Duration`. Copy it in `clone` and `overlay`. Examine it in `Spec.validate`, next to `idleTimeout`. A negative value is an error. A value that is not `0` and is less than the new constant `MinMaxLifetime` is an error (section 3.1). |
| `internal/policy/decode.go` | The key `maxLifetime` in `specFields`. |
| `cmd/warren/main.go` | The flag, the variable, and the field of `kube.Config`. `parseFlags` refuses a negative value, and a value that is more than `0` and less than `1m` (section 3.1). The function `warnShortLifetime`, and its calls in `run` and in `watchPolicies`, which gets the two flag values as parameters (section 3.1). Set the fields `IdleTimeout` and `MaxLifetime` of `api.Handler` from the two flags (section 3.6). |
| `cmd/warren/main_test.go` | The tests of the flag, of the variable, and of the warning. The call of `watchPolicies` gets the two new parameters. |
| `internal/kube/manager.go` | `Config.MaxLifetime`, and `Config.NoticeWait` with its default in `New`. The set of leases in `state`, and the new fields of `lease` with `Done`, `Cause`, and `Notified` (section 3.7.2). `announceLocked`, `beginStop`, `awaitNotice`, `sendDelete`, and `causeText`. `deletePod` calls them (section 3.7.3). The new rules of `tryAcquire`, `startBy`, and `podChanged` (section 3.7.5). `dropLocked` uses the size of the set. `Restart` gives the reason `api_restart` to `deletePod` (section 3.7.7). |
| `internal/kube/objects.go` | The constant `AnnotationStopReason` (section 3.7.5). |
| `internal/backend/backend.go` | `Done`, `Cause`, and `Notified` in `Lease`. The new comment of `Lease`. The three functions of the lease of `Static` (section 3.7.1). |
| `internal/backend/backend_test.go` | New. The test of the lease of `Static` (section 5). |
| `internal/proxy/ws.go` | The relay acts on `Done` and calls `Notified`. `finish` examines `Done` when the sandbox side stops first. `ServeWS` acts on `Done` from the time at which it has the lease. It counts the kind `stopped` when `refuse` sends the code 1012 (section 3.7.1). |
| `internal/proxy/proxy.go` | `serveRoute` cancels the request to the sandbox on `Done`, with the cause `errSandboxStopped`. `errorHandler` examines that cause first, and writes the status 503 (section 3.7.8). |
| `internal/proxy/openapi.go` | The read of the document of a sandbox stops on `Done` (section 3.7.8). |
| `internal/metrics/metrics.go` | No new metric. New label values: the reasons `max_lifetime`, `api_restart`, and `other` in `warren_sandbox_reaps_total`, and the kind `stopped` in `warren_proxy_errors_total`. |
| `internal/api/api.go` | The fields `IdleTimeout` and `MaxLifetime` of `Handler`. The fields `idle_timeout_minutes` and `max_lifetime_minutes` in the template data (section 3.6). |
| `internal/kube/reaper.go` | The function `maxLifetime` and the new case, with the warning for a pod that is not ready (section 3.3). The list of stops, with `awaitNotice` and `sendDelete` after `reconcileNetworkPolicies` (section 3.7.4). The case for a pod with the annotation (section 3.7.5). The count of leases comes from the set. |
| `internal/kube/network.go` | `reconcileNetworkPolicies` gets the list of stops, and uses `beginStop` for `network_changed` (section 3.7.4). |
| `internal/kube/manager_test.go` | The test environment sets `Config.NoticeWait` to a few milliseconds. The test of the metric sets `Config.Metrics` to the result of `metrics.New()`, and reads the output of its `Handler`. |
| `internal/kube/apiserver_test.go` | The simulated API server gets a reactor for the patch of a pod. It refuses a patch whose `metadata.uid` is not the UID of the pod, with the status 422. |
| `internal/server/server_test.go` | The test lease `mapLease` gets `Done`, `Cause`, and `Notified`. The test backend gets a function that closes `Done` with a text. |
| `internal/api/api_test.go`, `template_test.go` | The tests of the two fields of the template data (section 5). |
| `internal/policy/policy_test.go` | The tests of the key `maxLifetime` (section 5). |
| `deploy/helm/warren` (specification 02, sections 4.2 and 7.2) | The value `limits.maxLifetime` in `values.yaml` and in `values.schema.json`, with the default `null`. The variable `WARREN_MAX_LIFETIME` in the template of the Deployment. One more input in case RT6 of the chart tests: `limits.maxLifetime: 0`. |
| `test/cluster/lifetime.py` | New. The cluster check `lifetime` (section 5.1). |
| `test/cluster/run.sh` | The name `lifetime` in the `case` list and in the default list, after `lifecycle` (specification 02, section 7.3). The check needs no more values. |
| `test/cluster/README.md` | Section 1: one row for `lifetime.py`. Section 2: `lifetime.py` also needs the package `websockets`. |
| `test/e2e/policies.yaml`, `test/e2e/openwebui.py` (specification 01) | The policy `short-life` and case E62 of specification 01, sections 4.5 and 5.7. The row for E62 in the table `EXPECTED`. |
| `.github/workflows/e2e.yml` (specification 01) | The key `timeout-minutes`: the check `lifetime` and case E62 add time to the run. Examine the value with the rule of specification 01, section 7. |
| `docs/install.md` (specification 02) | The value `limits.maxLifetime`. The part "Return to a previous version": a version of warren before this work refuses the policy key `maxLifetime`. The administrator removes the key from the policy file before the rollback (specification 02, section 8.1). |
| `docs/policies.md` | Section 4: the key, its form, its minimum, and the warning of section 3.1. Also the rule of sections 3.2 and 3.3: the age includes the time before the pod is ready, the value must be more than the time that a pod needs to start, and the text of the warning of section 3.3. Section 7.3: the warning of section 3.4 for ephemeral storage. Section 10: the notice for the stop, restart, delete, and reset operations, and the result of the next connection (section 3.4). Section 11: the first sentence, because a change of `maxLifetime` can close an open terminal. One new row for the maximum lifetime. The rows for a removed network permission and for a removed policy get two changes. The stop comes a maximum of 2 seconds later because of the notice. An open connection gets the notice. Section 12: the annotation `warren.coderpunch.io/stop-reason`. Section 13: the reasons `max_lifetime`, `api_restart`, and `other`, and the kind `stopped` of `warren_proxy_errors_total`. |
| `docs/isolation.md` | Section 7: the row of `no_policy` says that an open connection gets the notice and does not prevent the stop. A new paragraph on the notice: the code 1012, the texts of section 3.7.7, the status 503 of section 3.7.8, and the annotation. It says that the code and the text are not proof (section 3.7). Section 4: the sentence "A terminal that is open stays open" gets the exception of the stops that warren decides (section 3.5, open item O8). |
| `docs/protocol.md`, section 4.6 | The fields `idle_timeout_minutes` and `max_lifetime_minutes` of the template data, with the address of the page of the documentation. The answer to open item O5. |
| `docs/protocol.md`, sections 4.2 and 9.5 | Section 4.2: the work of specification 01 records the answer to open item O3 there (its question Q8 and its open item O13). This work adds no fact. Section 9.5: one row for the decision of 2026-11-29, the notice with the code 1012 before each stop that warren decides. |
| `docs/feature-parity.md`, section 7 | The row for the maximum lifetime: the plan value stays "v1". Remove the words "Not in the code at this time" from its note. Record the names `TERMINALS_MAX_LIFETIME_MINUTES`, `max_lifetime_minutes`, and `idle_timeout_minutes`. Record the default 0 and the meaning of the value 0. Give the address of the page and the date of the read (section 1). Say that warren gives the two fields in the template data. The row "Idle timeout for each template" gets the name `idle_timeout_minutes`. |
| `docs/threat-model.md` | Section 4.4: a new row. Threat: a user keeps a sandbox with no end, with an open connection. Protection: the maximum lifetime, which is off by default. Section 4.5: with ephemeral storage, the maximum lifetime deletes the files of the user during use. |

## 5. Tests

The column "Package" gives the package of each test.

- The tests of `internal/kube` use the helpers of that package: `newTestEnv` and the simulated clock. The tests of the age and of the idle time move that clock.
- The wait for the notice uses real time (section 3.7.3). The tests set `Config.NoticeWait` to a few milliseconds, and they measure the sequence of the events, not the time.
- The package `internal/proxy` has no test file. The tests of the relay and of the HTTP reply are in `internal/server` (`server_test.go`). They use `mapBackend`, `mapLease`, and the fake terminal server of that file, with real time.
- The simulated API server does not examine `metadata.uid` in the patch of a pod. The new reactor of `apiserver_test.go` adds that rule (section 4).
- The simulated API server does not examine the context of a request. For a context that ended, the test makes the delete request fail with a reactor.
- A test of `internal/server` cannot use the helpers of `internal/kube`. Thus no unit test joins the manager and the proxy.
- A test of `internal/kube` shows that a stop closes `Done` with the text of its reason. A test of `internal/server` shows that the text of `Done` gets to the client. The cluster check of section 5.1 joins the two parts.

| Test | Package | What it shows |
|---|---|---|
| A pod that is older than the value goes away with the reason `max_lifetime`. Its volume stays. | `internal/kube` | R2, R3 |
| A pod that is younger than the value stays. | `internal/kube` | R2 |
| A pod that is not ready and is older than the value goes away with the reason `max_lifetime`. The log has the warning of section 3.3. The stop of a ready pod gives no warning. | `internal/kube` | Section 3.3, open item O6 |
| With the value `0` in the flag and no key in the policy, an old pod stays. | `internal/kube` | R6 |
| With `Config.MaxLifetime` = `1h` and no key in the policy, a pod that is 2 hours old goes away. | `internal/kube` | R1 |
| The policy value `0` turns the function off when the flag has a value. | `internal/kube` | R1 |
| A value in `defaults` applies to a policy with no key. The key of a policy replaces the value of `defaults`. | `internal/policy` | R1 |
| `maxLifetime(pod)` returns `0` for a pod whose policy is not in the file. | `internal/kube` | Section 3.3 |
| A new manager with a new start time stops an old pod at its first run. | `internal/kube` | R4 |
| A change of the policy from no value to `1h` stops a pod that is 2 hours old at the next run. | `internal/kube` | R5 |
| The metric `warren_sandbox_reaps_total{reason="max_lifetime"}` increases. The test sets `Config.Metrics` and reads the output of the metrics handler. | `internal/kube` | Section 3.3 |
| A pod with an open lease goes away. `Done` of the lease closes before the delete request. The delete request comes after `Notified`. | `internal/kube` | R2, R7, section 3.7.3 |
| A lease that does not call `Notified`: the delete request comes after `Config.NoticeWait`. | `internal/kube` | Section 3.7.3 |
| A lease that calls `Release` and not `Notified`: the wait ends at the release. | `internal/kube` | Section 3.7.1 |
| In the wait for the notice, a new `Acquire` gets no lease on the pod. | `internal/kube` | Section 3.7.3 |
| Two calls of `deletePod` for one pod at the same time: `Done` closes one time, and the process continues. | `internal/kube` | Section 3.7.2 |
| A lease of a previous pod with the same name: `Done` stays open when the new pod stops. | `internal/kube` | Section 3.7.2 |
| A delete request that fails, then a second `deletePod`: the process continues. The pod has the annotation, `Acquire` gives no lease on it, and the next run of the reaper deletes it. | `internal/kube` | Section 3.7.6 |
| One run of the reaper with 20 pods whose leases do not call `Notified`: all `Done` channels close before the first delete request. The run takes one `Config.NoticeWait`, not 20. The repair of a network policy in that run comes before the wait. | `internal/kube` | Section 3.7.4 |
| For each reason of section 3.7.7, `Cause` returns the text of the table. A pod that is not ready for too long and has an open lease: `Done` closes with the default text. | `internal/kube` | R7, section 3.7.7 |
| The stop, delete, and reset operations each close `Done` of an open lease with the text of `api`. The restart operation closes it with the text of `api_restart`, and its audit record and its metric have that reason. | `internal/kube` | R7, section 3.7.7 |
| A removed policy and a removed network permission each close `Done` of an open lease with their text. | `internal/kube` | R7, section 3.7.7 |
| A pod whose volume is gone, and a pod with a public address: `Done` of an open lease closes with the default text. | `internal/kube` | R7, section 3.7.7 |
| Two managers on one simulated cluster. The first has a lease. The second stops the pod with `max_lifetime`. The pod gets the annotation, and `Done` of the lease closes with the text of `max_lifetime`. The first manager gives no new lease on the pod. | `internal/kube` | Section 3.7.5 |
| A pod gets a deletion time with no annotation, from a different client. `Done` of its lease closes with the default text. | `internal/kube` | Section 3.7.5 |
| A pod with the annotation and no deletion time: the reaper deletes it with the reason of the annotation. A value that warren does not know gives the reason `other`. | `internal/kube` | Section 3.7.5 |
| The idle stop writes no annotation. Each other stop writes it before the delete request. | `internal/kube` | Section 3.7.5 |
| The write of the annotation fails with a server error. The log has one record, `Done` of the open lease closes, and the delete request follows. | `internal/kube` | Section 3.7.6 |
| The write of the annotation gets the status "not found", and in a second test the status 422 for a new pod with the same name. No delete request follows, and `deletePod` returns no error. The delete mark is empty after the call, the new pod has no annotation, and `Acquire` on the new pod gives a lease. | `internal/kube` | Sections 3.7.5, 3.7.6 |
| The API server does not have the pod, and the pod cache still shows it. A stop, restart, reset, or template delete operation and a request for a failed pod send a maximum of 4 requests for the pod in 2.5 seconds. After the end of the pod in the cache, the delete mark is empty. | `internal/kube` | Section 3.7.6 |
| The write of the annotation gets the status 422 or 409, and the pod has the same UID. The log has one warning, and one delete request follows, for a stop operation and for the stops of the reaper. | `internal/kube` | Section 3.7.6 |
| The context ends in the wait for the notice. The delete request comes immediately, before the end of `Config.NoticeWait`, and it fails. The pod keeps the annotation, and the next run of the reaper deletes it. | `internal/kube` | Sections 3.7.3, 3.7.6 |
| A start operation for a pod that has the annotation waits until the pod is gone, and then starts a new pod. It sends no delete request. `podStatus`, `Instances`, and `countLocked` see the pod as a pod that operates before its deletion time. | `internal/kube` | Section 3.7.5 |
| With specification 06: a limit of the template rules becomes smaller. The pod of a user template that now violates the rules stays for 3 runs of the reaper. It stops at its maximum lifetime with the reason `max_lifetime`. | `internal/kube`, in the work of specification 06 | Section 3.3 |
| The lease of `backend.Static`: `Done` does not close, `Cause` returns an empty text, and `Notified` does nothing. | `internal/backend` | Section 3.7.1 |
| A WebSocket relay: on `Done`, the client gets the code 1012 and the text of the cause, and the sandbox gets the code 1001. The audit text starts with `sandbox stopped: `. | `internal/server` | R7 |
| A relay whose sandbox does not answer the close message: `Notified` comes immediately after the write to the client, before the close wait. | `internal/server` | Section 3.7.1 |
| A relay whose client does not read: `Notified` comes only after the write to the client returns. | `internal/server` | Section 3.7.1 |
| The sandbox side of a relay stops first while `Done` is closed: the client gets the code 1012 and the text. `Notified` comes immediately after the write, and the audit text starts with `sandbox stopped: `. | `internal/server` | Section 3.7.1 |
| The connection to the sandbox breaks, and `Done` closes 200 milliseconds later: the client gets the code 1012 and the text. `Notified` comes immediately after the write, and the audit text starts with `sandbox stopped: `. With no `Done`, the client gets the code 1011 after 1 second. | `internal/server` | Section 3.7.1 |
| A sandbox closes a WebSocket with the code 1012 and a text of its own, and `Done` is open. The client gets that code and that text. The audit text starts with `closed by sandbox`. | `internal/server` | Section 3.7 |
| The fake terminal server does not complete the handshake, and `Done` closes: the client gets the code 1012 and the text. `Notified` comes before the handshake limit. The metric `warren_proxy_errors_total` has the kind `stopped`, and not the kind `upstream`. | `internal/server` | Section 3.7.1 |
| The handshake fails with the status 403 while `Done` is open: the client gets the code 4004, as at this time. | `internal/server` | Section 3.7.1 |
| An HTTP request with no response data gets the status 503, the text, and the header `Retry-After: 5` on `Done`. It calls `Notified`. The record `access` has the detail `sandbox stopped: ` with the text, and the metric has the kind `stopped`. | `internal/server` | R7, section 3.7.8 |
| An HTTP request whose client goes away while `Done` is open gets the status 499 in the log, as at this time. | `internal/server` | Section 3.7.8 |
| An HTTP response is in progress on `Done`: the response stops, and the client gets no second status. | `internal/server` | Section 3.7.8 |
| `GET /openapi.json`, and `Done` closes in the read of the document of the sandbox: the reply is the complete tool list. If the sandbox does not answer, the lease ends immediately, and not at the limit of the read. | `internal/server` | Section 3.7.8 |
| `max_lifetime_minutes` is 90 for `maxLifetime: 90m`, and 2 for `90s`. With no key, it is 0 for the flag value 0, and 480 for `--max-lifetime=8h`. It is 0 for `maxLifetime: 0` with the flag value `8h`. A value in `defaults` applies to a policy with no key. | `internal/api` | Section 3.6 |
| `idle_timeout_minutes` is 30 for a policy with no `idleTimeout` and the default of the flag. It is 0 for `idleTimeout: 0`, and 1 for `idleTimeout: 45s`. | `internal/api` | Section 3.6 |
| The two fields are JSON integers, and they are in the `data` of each template of the list call and of the read call. | `internal/api` | Section 3.6 |
| `maxLifetime: 30s` and `maxLifetime: -1h` are errors that give the line of the policy. `defaults.maxLifetime: 30s` is an error that gives the line of `defaults`. `maxLifetime: 7d` and `maxLifetime: 0` are valid. | `internal/policy` | Section 3.1 |
| `--max-lifetime=30s` and `--max-lifetime=-1h` are errors. `--max-lifetime=7d` is an error of the time form. `WARREN_MAX_LIFETIME=2h` sets the value, and the flag replaces the variable. | `cmd/warren` | Section 3.1 |
| A policy with `maxLifetime: 10m` and `idleTimeout: 30m` is valid, and the log has one warning with the policy ID. | `cmd/warren` | Section 3.1 |
| A policy with only `maxLifetime: 10m`, and the default of `--idle-timeout`: the log has one warning. A policy with only `idleTimeout: 2h`, and `--max-lifetime=1h`: the log has one warning. | `cmd/warren` | Section 3.1 |
| No warning: the default configuration, a policy with `maxLifetime: 0`, a policy with `idleTimeout: 0`, and a policy with `maxLifetime: 1h` and `idleTimeout: 30m`. | `cmd/warren` | Section 3.1 |
| After a change of the policy file, `watchPolicies` writes the warnings of the new file. | `cmd/warren` | Section 3.1 |
| The cluster check `lifetime` | `test/cluster`, section 5.1 | R2, R3, R7 on a cluster |
| Case E62 of the end-to-end test | `test/e2e`, section 5.2 | R7 with a real Open WebUI |

### 5.1 The cluster check `lifetime`

The program `test/cluster/lifetime.py` is a new check. The rules of specification 02, section 7.3, apply to it.

- `run.sh` does the check after `lifecycle`, with the base values and no more values. The flag `--max-lifetime` has no value in the base values. Thus no pod of a different check stops because of its age.
- The file `policies.yaml` keeps its five policies. The check adds the policy `short-life` to the ConfigMap `warren-test-policies` with `kubectl patch`, as `isolation.py` does.
- The policy has the scope `user` and the key `maxLifetime: 2m`. It has persistent storage, which is the default of that scope.
- The check uses the user `erin`. No other check uses that user or that policy ID.
- The check calls warren from the host and uses the package `websockets`, as `lifecycle.py` does.
- `run.sh` puts the images into the node before the checks. Thus a pod starts in much less than 2 minutes.

| Step | Action | Result | Maximum wait |
|---|---|---|---|
| 1 | Add the policy `short-life` to the ConfigMap. Read the template list until it has that ID. | The template list has `short-life`. | 200 seconds |
| 2 | `erin` writes a file in the home directory with one command. Record the UID and the creation time of the pod. | Status 200. One pod of `erin` exists. | 70 seconds |
| 3 | `erin` makes a terminal session and opens its WebSocket. The check sends no more request to the sandbox. | The WebSocket is open. | 10 seconds |
| 4 | Wait for the close of the WebSocket. | The close code is 1012. The text is "The terminal restarts: maximum lifetime". The close comes 120 to 160 seconds after the creation time of the pod. | 170 seconds after the creation time |
| 5 | Open a new WebSocket for the terminal session of step 3. | The close code is 4004. A pod of `erin` with a different UID exists. | 70 seconds |
| 6 | `erin` reads the file of step 2. | Status 200. The file has the content of step 2. | 70 seconds |
| 7 | Read the metrics on the admin port, and the log of warren. | The metric `warren_sandbox_reaps_total{reason="max_lifetime"}` has the value 1. The log has one record `sandbox deleted` with the reason `max_lifetime`, and no warning of section 3.3. | None |

- Step 4: the stop can be a maximum of 32 seconds late (section 3.3). The check examines the code together with the text (section 3.7).
- Step 5 shows the sequence of section 3.4 for a terminal session. If the new pod needs more than 50 seconds, the first attempt gets the code 1013. The check then tries one more time.
- The new pod of step 5 is younger than 2 minutes at the end of the check. `run.sh` deletes all pods and all volumes before the next check.

### 5.2 The end-to-end test

Case E62 of specification 01 is the test of the notice with a real Open WebUI (its sections 4.5 and 5.7).
The work of this specification adds the policy `short-life` to `test/e2e/policies.yaml`, and the case to `test/e2e/openwebui.py`.

- The test program of specification 01 is the client of Open WebUI. Thus E62 shows the code and the text that the Open WebUI backend sends to its client.
- The pass condition: that code is 1012, and that text is the text of `max_lifetime`. A request after the close starts a new pod, and the file of the user has the same content.
- E62 does not show what the browser client does: specification 01 has no browser program. Open item O3, part 2, applies.
- Case E26 of specification 01 opens a new WebSocket for a terminal session of a pod that is gone. It shows the code 4004 of section 3.4.
- Cases E2, E3, and E10 give the answer to open item O5.
- The end-to-end test does not run for each pull request (specification 01). Start the workflow `e2e.yml` by hand for the commit of this work.

## 6. Open items

| No. | Item |
|---|---|
| O1 | The owner decided on 2026-11-29: warren gives a notice to the open connections before each stop that it decides (R7, section 3.7). The open WebSockets close with the code 1012 and a text that gives the cause. The lease gives the signal with `Done` and `Cause` (section 3.7.1). This replaces the decision of 2026-11-28 for a stop with no notice, which was for a first version. The owner gave the rule that a specification describes the permanent design. |
| O2 | The owner decided on 2026-11-28: warren writes a warning when the maximum lifetime of a policy is less than its idle time (section 3.1). The owner also decided that the template data gives the fields `idle_timeout_minutes` and `max_lifetime_minutes` (section 3.6). |
| O3 | Fact to get: the result of the code 1012 and its text in Open WebUI. The fact has two parts. Part 1: the Open WebUI backend passes the code 1012 and the text of warren to its client. Cases E24 and E62 of specification 01 measure part 1 (its question Q8). They do this for the routes with a first message and for the browser view route. `protocol.md`, section 4.2.2, records the code 1011 for "all other failures" on the browser view route. Thus the result for that route is not known. Part 2: the browser client connects again after the code 1012. The answer is necessary for each type of browser WebSocket. `protocol.md`, section 4.2.3, has no rule for the code 1012: section 3.4 gives only an inference. Open item O9 gives the method for part 2. The work of specification 01 records the two answers in `protocol.md`, sections 4.2.1 to 4.2.3. If a code is not 1012, if a text is absent, or if the browser client does not connect again, tell the owner. The notice then needs a new decision. One possible answer is the code 1013 with the same text: a recorded fact says that the browser client tries again after that code. Part 2 answered on 2026-12-04 from the source code of Open WebUI 0.13.4 (`src/lib/components/chat/XTerminal.svelte:202-237`, `src/lib/apis/terminal/events.ts:22-35`, `src/lib/apis/terminal/socket.ts:72-107`, `src/lib/components/chat/TerminalDock.svelte:66-74`, `src/lib/components/chat/Tabs/Desktop.svelte:63-74`, `DesktopAudio.svelte:94`, `ChromeBrowser.svelte:64-96`, `:252-274`). The interactive terminal, `events`, the `execute` streams, `desktop/stream`, and the browser view kinds `stream` and `vnc` connect again after 1012, with the limits of `protocol.md`, section 4.2.3. `desktop/audio` does not connect again. The kind `ws` of the browser view depends on the page in the sandbox. See `protocol.md`, section 4.2.3. Part 1 has a source prediction (`routers/terminals.py:196-206`, `:718-729`): the code 1012 goes to the client, and the text does not. This is true for the routes with a first message and for the browser view route. See `protocol.md`, sections 4.2.1 and 4.2.2. Cases E24 and E62 measure part 1. The text is absent, and `desktop/audio` does not connect again. Thus the owner had to decide: open item O10. The owner decided on 2026-12-08: option (a), the code 1012 and the text stay. |
| O4 | Not decided: the notice when two warren processes operate in a rollout (section 3.7.5). This is the question of specification 02, open item O7. Option (a): only the process that decides a stop gives the notice. Consequence: no annotation and no new rule for the pod events. In each rollout, a client can then get the code 1011 for a stop that warren decided. These parts then go away: section 3.7.5, step 2 of section 3.7.3, the annotation rules of section 3.7.6, the wait for the pod cache in section 3.7.1, their tests, their rows in section 4, and acceptance item 4. Option (b): each process closes `Done` of its leases when its pod cache shows the deletion time of the pod. Consequence: no write more, but the client of a different process gets only the default text. Option (c): the process that decides writes the reason in an annotation on the pod before the delete request. Consequence: one more write for each stop that is not an idle stop. The text is correct in each process, and the decision is a record in Kubernetes that a restart of warren does not lose. A limit stays. The process that decides does not wait for the leases of a different process. If the sandbox closes or breaks a connection before the pod cache of the holder shows the stop, that client gets the code of the sandbox or the code 1011 (section 3.7.5). Recommendation: options (b) and (c) together. The cause: the decision of 2026-11-29 is a notice before every stop, and a rollout is a usual operation. The text of section 3.7 uses options (b) and (c) until the owner decides. |
| O5 | Fact to get from the end-to-end test: Open WebUI and its user interface operate when the `data` of a template has the two fields of section 3.6, which they do not know. The cases of specification 01 that read the terminal list and send a user request show this (E2, E3, E10). Record the result in `protocol.md`, section 4.6. If Open WebUI refuses such a field, warren does not send the two fields, and section 3.6 needs a new decision. Answered on 2026-12-04 from the source code of Open WebUI 0.13.4 (`utils/terminals.py:172`, `:187-194`, `:210-212`, `:342`, `:379`, `utils/automations.py:214`, `routers/templates.py:97-100`, `routers/terminals.py:282-290`, `src/lib/components/chat/UserTerminalsModal.svelte:191-202`). The backend reads only `id`, `data.name`, and `data.scope`, and it refuses no key that it does not know. The user interface does not show the two fields and does not send them back. See `protocol.md`, section 4.6. Thus Open WebUI operates with the two fields, and section 3.6 needs no new decision. Cases E2, E3, and E10 give the proof at run time. |
| O6 | Not decided: the maximum lifetime and a pod that is not ready. The age counts from the creation of the pod. Thus a value that is less than the start time of a pod stops each pod before its first use, and the sandbox never operates. Option (a): the age counts from the creation of the pod, and the stop applies also to a pod that is not ready. Warren writes a warning when it stops such a pod. Consequence: this is the rule of the public documentation. A sandbox cannot change its age, and warren needs no new record. A value that is too short gives a sandbox that does not operate, and the log shows the cause. Option (b): the stop applies only to a ready pod. Consequence: a pod that starts keeps the reasons `start_error` and `not_ready`. But a pod that becomes ready after the time stops at the next run, thus the sandbox still does not operate. A sandbox that makes its pod not ready gets more time, a maximum of the start timeout. Option (c): the age counts from the first time at which the pod was ready. Warren writes that time in an annotation on the pod. Consequence: the user gets the complete time, and a short value does no damage. Each start needs one more write, and the rule is different from the documentation. Option (d): warren refuses a maximum lifetime that is less than `--start-timeout`. Consequence: each pod that becomes ready gets time for use. But the default of the start timeout is 10 minutes. Each smaller maximum lifetime, also the 2 minutes of the tests, then needs a smaller start timeout. Recommendation: option (a). The cause: a hostile sandbox has no effect on the time of its stop. The state is only the creation time that Kubernetes keeps, and the rule agrees with the documentation. The text of sections 3.1, 3.2, and 3.3 uses option (a) until the owner decides. |
| O7 | Not decided: the notice for a stop after which the sandbox must stay stopped. The decision of 2026-11-29 is the code 1012 before each stop. After that code, the browser client connects again, and the new connection starts a new pod (section 3.4). Thus a stop operation on a sandbox with an open terminal has a short effect only. A pod with a public address starts again at each attempt. The code of this time has the same result with the code 1011. Option (a): the code 1012 for each reason, as decided. Consequence: one rule, and each user gets the cause. A stop operation does not keep a sandbox with an open terminal stopped. Option (b): the reasons `api` and `public_address` get a close code after which the browser client stops, for example 4004. Consequence: the sandbox stays stopped until the user opens the terminal again. The decision of 2026-11-29 then changes for these reasons, and a reset operation also closes the terminal of the user with no new attempt. Recommendation: option (a). The cause: it is the decision of the owner, and it is the behaviour of this time. A stop operation of warren never prevented the next start (`policies.md`, section 10). The text of sections 3.4 and 3.7.7 uses option (a) until the owner decides. |
| O8 | Not decided: the maximum lifetime while warren is not ready (`isolation.md`, section 4). In that condition, no sandbox can start. Option (a): the maximum lifetime applies always, as the idle time does. Consequence: one rule with no exception. An open terminal of an old pod closes with the notice, and the sandbox starts again only when warren is ready. `isolation.md`, section 4, gets this exception to the sentence "A terminal that is open stays open". Option (b): the reaper does not use the case `max_lifetime` while warren is not ready. Consequence: an open terminal stays open in that time. A pod can then be older than its maximum lifetime, and all such pods stop at the first run after warren is ready. Recommendation: option (a). The cause: warren is not ready when it has no proof that the cluster applies network policies. A pod must not get more time in that condition. Specification 07 also uses the maximum lifetime as the time limit for the pods of a previous runtime class. The text of sections 3.3 and 3.5 uses option (a) until the owner decides. |
| O9 | Not decided: the method that gives part 2 of open item O3. This is open item O13 of specification 01. Option (a): cases E24 and E62 of specification 01 measure part 1. A read of the browser files of Open WebUI 0.13.4 gives part 2. The work records the rule for each type of browser WebSocket in `protocol.md`, section 4.2.3. Consequence: the test needs no browser program. Each update of Open WebUI needs a new read of the files. Option (b): the end-to-end test gets a browser program for one case. Consequence: the real browser client shows part 2 in each run. The scope of specification 01 changes, and each run needs a browser program and more time. Option (c): a person does the check with a browser one time for each new version of Open WebUI. Consequence: no new program, but the result depends on a person, and no run repeats it. Recommendation: option (a). The cause: each run gives the same result with no person, and `protocol.md` already has rules of the browser client from the source. The text of sections 3.4 and 5.2 and of open item O3 uses option (a) until the owner decides. |
| O10 | Decided on 2026-12-08 by the owner: option (a). Conflict found on 2026-12-04 in the source code of Open WebUI 0.13.4. Open item O3 tells the owner about it. (1) The text: Open WebUI passes the code 1012 to its client with no text (`routers/terminals.py:196-206`, `:718-729`). Thus the texts of section 3.7.7 do not get to the browser client, and the browser shows no cause. The text stays in the log of warren. (2) `desktop/audio`: the browser client does not connect again after any close code, 1012 included (`src/lib/components/chat/Tabs/DesktopAudio.svelte:94`). (3) Limits of the other types: the browser view kinds `stream` and `vnc` try a maximum of two more times. The interactive terminal and `desktop/stream` stop when their first path A request after the close fails. The `execute` list stream changes to HTTP polling if it closes before its first message (`protocol.md`, section 4.2.3). (4) For a terminal session after a stop, the browser first sends `GET /api/terminals/{session_id}` through path A. A new pod does not know the session, and that request fails. Thus the interactive terminal stops before it opens a WebSocket, and not with the code 4004 of section 3.4. The result for the user is the same: the user opens a new terminal session. Option (a): keep the code 1012 and the text. Consequence: no change of warren. The text is information in the log, and for a client that is not Open WebUI. The browser client connects again for most types, but a person sees no cause, and the desktop audio stops. Option (b): the code 1013 with the same text. Consequence: in 0.13.4 no browser rule makes a difference between 1012 and 1013 (`protocol.md`, section 4.2.3). Thus the change gives no new result in the browser, and the text is also absent. Option (c): option (a), and warren gives the cause in a different place that Open WebUI shows. Consequence: more design work. No recorded fact shows such a place for a WebSocket. Recommendation: option (a), because in 0.13.4 no close code gives a text to the browser client, and the code 1012 gives a new attempt for most types. The text of section 3.7 uses option (a). The code has no change for this item. Open item O16 of specification 01 follows this decision. |

## 7. Acceptance

1. The tests of section 5 pass. This includes the cluster check `lifetime`, and case E62 in one run of the workflow `e2e.yml` for the commit of this work.
2. An installation with no new configuration gets no stop because of the age of a pod.
3. Each stop that a warren process decides closes the open WebSockets of that process with the code 1012 and the text of the reason. This applies to each reason of section 3.7.7, and to a WebSocket that has its lease and no relay. No such stop gives the code 1011 to a client of that process.
4. A WebSocket of a different warren process also gets the code 1012 and the text, with the limit of section 3.7.5.
5. One run of the reaper waits a maximum of 2 seconds for the notice, for each number of pods that it stops.
6. The template data shows the idle time and the maximum lifetime in effect, also for a policy that sets no value.
7. An HTTP request in progress with no response data gets the status 503, the text of the reason, and the header `Retry-After` (section 3.7.8).
8. In items 3, 4, and 7, the client is the Open WebUI backend (section 3.4). The result for the browser client is open item O3.
9. The documents of section 4 have the changes of that section. `feature-parity.md` has the names of the documentation with their source.
