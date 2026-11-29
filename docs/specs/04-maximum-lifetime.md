# Specification 04: maximum lifetime of a sandbox pod

Status: proposal. The owner of the project must approve it.

## 1. Purpose

`feature-parity.md`, section 7, had this row with the plan value "Later" before the decisions of 2026-11-28:

> Maximum lifetime, for the orchestrator and for each template. The orchestrator stops the instance, also during use.

The public documentation says the same (`docs.openwebui.com/features/open-terminal/terminals/orchestration/`, section "Idle Cleanup, Lifetime and Scheduled Resets", read on 2026-11-28):

- The orchestrator has the setting `TERMINALS_MAX_LIFETIME_MINUTES`. The default is 0, which turns the function off.
- A terminal can have its own value, `max_lifetime_minutes`, which replaces the value of the server. The value 0 turns the function off for that terminal.
- The stop keeps the files.
- The documentation describes no notice to the user before the stop.

Warren stops a sandbox only when it is idle. A sandbox with an open terminal can operate with no end.
A maximum lifetime gives each pod an end. The next pod starts with the current image, the current policy, and a clean container file system.

## 2. Requirements

| No. | Requirement |
|---|---|
| R1 | An administrator can set a maximum lifetime for all policies and for one policy. |
| R2 | When a pod is older than the maximum lifetime, warren stops it. Open requests and open WebSockets do not prevent the stop. |
| R3 | The volume of the sandbox stays. The next request starts a new pod. |
| R4 | The age of a pod does not depend on a restart of warren. |
| R5 | A change of the value in the policy file applies immediately, also to the pods that operate. This is the rule of the idle time (`policies.md`, section 11). |
| R6 | The default is "no maximum lifetime". An installation that does not set the value gets no stop because of the age of a pod. |
| R7 | Before warren stops a pod on purpose, it closes the open WebSockets of that pod with a close code and a text that give the cause. This applies to each stop that warren decides, not only to the maximum lifetime. |

## 3. Design

### 3.1 Configuration

| Place | Name | Default | Notes |
|---|---|---|---|
| Flag | `--max-lifetime` | `0` | For a policy that sets no value. `0` means no maximum lifetime. |
| Variable | `WARREN_MAX_LIFETIME` | | The same as the flag. |
| Policy key | `maxLifetime` | The flag | A time, as `idleTimeout`. `0` means no maximum lifetime for this policy. |
| `defaults` of the policy file | `maxLifetime` | | A policy uses it when it sets no value. |

If the maximum lifetime of a policy is less than its idle time, the idle time never applies. Warren then writes one warning to its log when it reads the policy file. This is not an error.

Rules for the value:

- The form is the form of all times in the file (`policies.md`, section 4): a number with the unit `s`, `m`, `h`, or `d`.
- The minimum is `1m`. A smaller value that is not `0` is an error. The reaper runs each 30 seconds, and a pod must have time to start.
- A negative value is an error.

### 3.2 Age of a pod

The age is the time since `metadata.creationTimestamp` of the pod. Kubernetes keeps this time, thus R4 is true with no new annotation.

A restart of the container in the pod does not change the age.
A restart operation, an idle stop, and each other stop make a new pod. The age then starts again.

### 3.3 Stop

Add one case to the `switch` in `Reap` (`internal/kube/reaper.go`), after the case `not_ready` and before the case `idle`:

- Condition: the maximum lifetime of the pod is more than `0`, and the age is more than the maximum lifetime.
- Action: `deletePod` with the reason `max_lifetime` and `idleOnly` = `false`. `deletePod` gives the notice of section 3.7 first.

Add the function `maxLifetime(pod)`. It reads the value from the policy of this time, as `idleTimeout(pod)` does.
If the policy is not in the file, the case `no_policy` stops the pod first. Thus the function needs no annotation on the pod.

The stop can be a maximum of 30 seconds late. That is the time between two runs of the reaper.

### 3.4 What a user sees

- An open WebSocket closes with the code 1012 and a text, for example "The terminal restarts: maximum lifetime" (section 3.7). The client connects again, and the new connection starts a new pod.
- A process in the sandbox gets the signal of Kubernetes. The grace period of the pod is 10 seconds (`buildPod`).
- A shell session and a process of the old pod do not continue. Files in the home directory stay, if the policy has persistent storage. Files in `/tmp` and files of a policy with ephemeral storage are lost.
- An HTTP request that is in progress on the old pod gets the status 503 with the same text and a `Retry-After` header, if warren sent no part of the response. If warren sent a part, the response stops.

The documentation must give this warning: with ephemeral storage, the maximum lifetime deletes the files of the user during use.

### 3.5 Interaction with other functions

| Function | Interaction |
|---|---|
| Idle time | Independent. The condition that is true first stops the pod. |
| Scheduled reset (specification 05) | Independent. A reset deletes files. The maximum lifetime keeps the volume. |
| Instance list | The sandbox shows as stopped until the next request, if it has a volume. |
| Limits for sandboxes | A stopped pod does not count. |
| A pod of the test of the network plugin | It does not have the label `managed-by` of a sandbox. The reaper does not see it. |

### 3.6 Management API

The documentation names the template fields `idle_timeout_minutes` and `max_lifetime_minutes`. The terminal dialog of Open WebUI does not have them: the documentation lists the fields of the dialog on the page `creating-terminals`.
Warren gives the two values in the `data` of each template, with the names of the documentation. The unit is one minute: warren rounds a time up to the next minute. The value 0 means that the function is off.
Open WebUI ignores a field that it does not read. A client of the management API can read the two values.
A template of a user gets the two values from the key `templates.base` (specification 06). The dialog of Open WebUI cannot set them.

### 3.7 Notice to open connections

At this time, the manager deletes a pod, and the proxy sees only that the connection to the sandbox stops. The client then gets the code 1011, which is the code for a failure (`internal/proxy/ws.go`, `sandboxCloseCode`).
A stop that warren decides is not a failure. The client must be able to see the difference and the cause.

Design: the lease tells the proxy.

```go
// Lease, in internal/backend:

// Done returns a channel that closes when the backend decides to stop the
// sandbox. The holder of the lease must then end its use of the sandbox.
Done() <-chan struct{}

// Cause returns a short text for the client, after Done closes.
Cause() string
```

- The manager keeps the open leases of each sandbox. `deletePod` closes their `Done` channels before it sends the delete request to Kubernetes.
- This applies to each reason for which warren stops a pod that can have a lease: `max_lifetime`, `scheduled_reset` (specification 05), `no_policy`, `network_changed`, `api` (the stop, restart, delete, and reset operations), `volume_gone`, and `public_address`. An idle pod has no lease.
- A WebSocket relay waits for `Done` together with its two connections (`session.finish`). On `Done`, it sends the code 1012 and the text of `Cause` to the client, and the code 1001 to the sandbox. It then waits for the close replies, as it does at the stop of warren.
- Warren already sends the code 1012 to each client when warren stops (`session.finish`). The client of Open WebUI connects again after each code that is not in its stop lists (`protocol.md`, section 4.2.3). The code 1012 is not in these lists.
- An HTTP request cancels its request to the sandbox on `Done` and gives the reply of section 3.4.
- `deletePod` waits a maximum of 2 seconds for the relays to send the close message. It then deletes the pod. A relay that is slow must not keep a pod that warren decided to stop.
- The text of `Cause` has no data of a user and no name of a Kubernetes object.
- The development backend (`backend.Static`) returns a channel that never closes.

| Reason | Text for the client |
|---|---|
| `max_lifetime` | The terminal restarts: maximum lifetime |
| `scheduled_reset` | The terminal restarts: scheduled reset |
| `api` | The terminal stops: an administrator stopped it |
| `no_policy`, `network_changed` | The terminal stops: its configuration changed |
| `volume_gone`, `public_address` | The terminal stops |

## 4. Changes

| File | Change |
|---|---|
| `internal/policy/policy.go` | `Spec.MaxLifetime *time.Duration`. Copy it in `clone` and `overlay`. Examine it in `Validate`. |
| `internal/policy/decode.go` | The key `maxLifetime` in `specFields`. |
| `cmd/warren/main.go` | The flag, the variable, and the field of `kube.Config`. Include it in the check for negative values. |
| `internal/kube/manager.go` | `Config.MaxLifetime`. The open leases of each sandbox, and the notice in `deletePod` (section 3.7). |
| `internal/backend/backend.go` | `Done` and `Cause` in `Lease`. |
| `internal/proxy/ws.go`, `proxy.go` | The relay and the HTTP request act on `Done`. |
| `internal/api/api.go` | The fields `idle_timeout_minutes` and `max_lifetime_minutes` in the template data (section 3.6). |
| `internal/kube/reaper.go` | The function `maxLifetime` and the new case. |
| `deploy/helm/warren` (specification 02) | The value `limits.maxLifetime`. |
| `docs/policies.md` | Section 4: the key. Section 11: one row in the table of changes. Section 13: the reason `max_lifetime`. |
| `docs/feature-parity.md`, section 7 | The row has the plan value "v1". Remove the words "Not in the code at this time" from the note of the row. |

## 5. Tests

All unit tests use the simulated clock of the package `internal/kube`.

| Test | What it shows |
|---|---|
| A pod that is older than the value goes away with the reason `max_lifetime`. Its volume stays. | R2, R3 |
| A pod with an open lease goes away. `Done` of the lease closes before the delete request. | R2, R7 |
| A WebSocket relay: on `Done`, the client gets the code 1012 and the text of the cause, and the sandbox gets the code 1001. | R7 |
| A relay whose client does not read: the pod goes away after 2 seconds. | R7 |
| An HTTP request with no response data gets the status 503 and the text on `Done`. | R7 |
| The stop operation of the management API, a removed policy, and a removed network permission each close the WebSocket with the code 1012 and their text. | R7 |
| The template data has `max_lifetime_minutes` 90 for `maxLifetime: 90m`, 2 for `90s`, and 0 for no value. | Section 3.6 |
| A pod that is younger than the value stays. | R2 |
| With the value `0` in the flag and no key in the policy, an old pod stays. | R6 |
| The policy value `0` turns the function off when the flag has a value. | R1 |
| A new manager with a new start time stops an old pod at its first run. | R4 |
| A change of the policy from no value to `1h` stops a pod that is 2 hours old at the next run. | R5 |
| `maxLifetime: 30s` and `maxLifetime: -1h` are errors that give the line. | Section 3.1 |
| A policy with `maxLifetime: 10m` and `idleTimeout: 30m` is valid, and the log has one warning. | Section 3.1 |
| The metric `warren_sandbox_reaps_total{reason="max_lifetime"}` increases. | Section 3.3 |
| Cluster check: a policy with `maxLifetime: 2m`. A terminal WebSocket closes after 2 to 3 minutes with the code 1012. A new request starts a new pod with the file of the first pod. | R2, R3, R7 on a cluster |
| End-to-end test (specification 01): the same policy through Open WebUI. Record the code that the client gets, and make sure that the client connects again. | R7 with the real client |

## 6. Open items

| No. | Item |
|---|---|
| O1 | Decided on 2026-11-29: warren gives a notice to the open connections before each stop that it decides (R7, section 3.7). This replaces the decision of 2026-11-28 for a stop with no notice, which was for a first version. The owner gave the rule that a specification describes the permanent design. |
| O3 | Fact to get from the end-to-end test: Open WebUI passes the code 1012 and its text to the browser, and the browser client connects again. |
| O2 | Decided on 2026-11-28: warren writes a warning when the maximum lifetime of a policy is less than its idle time (section 3.1). |

## 7. Acceptance

1. The tests of section 5 pass.
2. An installation with no new configuration gets no stop because of the age of a pod.
3. Each stop that warren decides closes the open WebSockets with the code 1012 and a text. No such stop gives the code 1011 to a client.
