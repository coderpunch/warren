# Specification 03: variables for the CPU limit and the memory limit

Status: approved. The owner decided the names and the rule for the CPU count on 2026-11-28 (open item O1). The owner approved the design on 2026-12-04, with the recommended option of each open item of section 6.

## 1. Purpose

`feature-parity.md`, section 11, had this row with the plan value "v1" before the review:

> The orchestrator adds variables that give the CPU and memory limits to the processes in the instance.

The code does not do this. `buildPod` in `internal/kube/objects.go` sets only the key variable, `HOME`, `OPEN_TERMINAL_ISOLATED`, `OPEN_TERMINAL_MULTI_USER`, and the variables of the policy.

A process in a container cannot see its limits easily. The variables give the limits as text.

The purpose of this work is parity with the orchestrator of the public documentation. A sandbox pod of warren gets the same four variables.
The documentation says that the variables are there "so a system prompt or tool can read the container's resource budget".
That sentence describes the orchestrator. It is not a fact about warren or about Open Terminal 0.18.1.

In a warren sandbox, the reader of the variables is a command in the sandbox. An example is a command that a tool of a model starts.
The command reads the values from the environment of process 1 of the container. Section 3.4 gives the method and the facts.
Warren gives the values to no system prompt. This work adds no second path that gives the values to a model.
Open item O3 is the decision of the owner about this limit of the work.

## 2. Requirements

| No. | Requirement |
|---|---|
| R1 | Each sandbox pod that warren makes has two variables with its CPU limit and two variables with its memory limit. |
| R2 | The names are those of the public documentation of the orchestrator (section 3.1). |
| R3 | The values are the limits of the container, after the defaults of `policy.complete` apply. |
| R4 | A policy cannot set the four variables. |
| R5 | A change of the limits in the policy file applies to pods that start after the change, as for all resources (`policies.md`, section 11). A pod that operates keeps its four values. |
| R6 | A command in the sandbox can read the four values with the read command of section 3.4. The read command does not print the key of the pod. |
| R7 | `policies.md`, `feature-parity.md`, and `open-terminal-api.md` name the same reader as section 3.4. Each fact about Open Terminal has its source in `open-terminal-api.md`. |

## 3. Design

### 3.1 Names and values

Source: `docs.openwebui.com/features/open-terminal/terminals/orchestration/environment-variables`, section "Automatically Injected Resource Vars", read on 2026-11-28.

The documentation gives four names and these descriptions:

| Variable | Description in the documentation |
|---|---|
| `OPEN_TERMINAL_CPU_LIMIT` | CPU limit from the CPU field of the terminal |
| `OPEN_TERMINAL_CPU_COUNT` | CPU count that comes from the CPU field |
| `OPEN_TERMINAL_MEMORY_LIMIT` | Memory limit from the Memory field of the terminal |
| `OPEN_TERMINAL_MEMORY_BYTES` | Memory limit in bytes |

The documentation says that the orchestrator sets a variable only for a field that has a value.
A warren sandbox always has a CPU limit and a memory limit (`policies.md`, section 6). Thus warren always sets the four variables.

The documentation does not give the exact form of the values. The last read of the page was on 2026-12-04.
Warren uses these forms. The owner decided the form of the count (O1). The three other forms are option (a) of open item O6.

| Variable | Form | Example for a limit of `500m` and `2Gi` |
|---|---|---|
| `OPEN_TERMINAL_CPU_LIMIT` | A decimal number of processors, with a maximum of three decimal places | `0.5` |
| `OPEN_TERMINAL_CPU_COUNT` | A whole number: the CPU limit, rounded up. The minimum is 1. | `1` |
| `OPEN_TERMINAL_MEMORY_LIMIT` | A size in the text form of Kubernetes. The text can be different from the text of the policy file. | `2Gi` |
| `OPEN_TERMINAL_MEMORY_BYTES` | A whole number of bytes, with no unit | `2147483648` |

The owner decided on 2026-11-28 that the count rounds up, with a minimum of 1.
The count rounds up, because a program that starts one process for each processor must start a minimum of one.

`buildPod` makes the four texts from the two limit quantities of the policy. In this table, `cpu` and `memory` are these quantities, and they have the type `resource.Quantity`:

| Variable | Calculation |
|---|---|
| `OPEN_TERMINAL_CPU_LIMIT` | `policy.CPUText(cpu)`. The text below defines this function. |
| `OPEN_TERMINAL_CPU_COUNT` | `cpu.Value()`, as a decimal text. `Value` rounds up to a whole number. If the result is less than 1, the count is 1. |
| `OPEN_TERMINAL_MEMORY_LIMIT` | `memory.String()` |
| `OPEN_TERMINAL_MEMORY_BYTES` | `memory.Value()`, as a decimal text |

Do not use `MilliValue` for the count. `MilliValue` can overflow, and `Value` cannot overflow for a quantity of a policy.
The minimum CPU value of a policy is `1m`. Thus `Value` gives 1 or more for each valid policy. Keep the minimum of 1 in the code as a protection.
A memory limit of a policy is a whole number of bytes, and its maximum is `1Ei` (`validateResources`). Thus `memory.Value()` is exact.
Warren does not copy the text of the policy file or the text of a request into the four variables.

Move the CPU format code of `toTemplate` in `internal/api/api.go` to one exported function in `internal/policy/policy.go`:

```go
// CPUText gives a CPU quantity as a decimal number of processors, for
// example "0.5" for 500m.
func CPUText(q resource.Quantity) string
```

The function has the calculation of `toTemplate` with no change: `strconv.FormatFloat(float64(q.MilliValue())/1000, 'f', -1, 64)`. Move the comment about the division also.
`toTemplate` in `internal/api` and `buildPod` in `internal/kube` call the function. The two packages import `internal/policy` at this time. Thus no import cycle occurs.
The text has a precision of 0.001 processor. `MilliValue` rounds a smaller part up: `1.0001` gives `1.001`.

`MilliValue` overflows for a quantity of more than approximately 9.2e15 processors. The text is then wrong, for example `-1`.
A CPU value of a policy has no maximum at this time. Add the maximum `maxCPU` to `internal/policy/policy.go`. Its value is `1000000` processors.
In `validateResources`, a CPU request or a CPU limit that is more than `maxCPU` is an error.
Put this comparison in the first loop of the function, after the comparison with the minimum. Thus it comes before the comparison of a request with its limit.
The error text is `resources.<kind>.cpu is <value>, and the maximum is 1000000`. `<kind>` is `requests` or `limits`. `<value>` is the text of `String` for the value of the file.
Do not print `maxCPU` with `String`: the result is `1M`. Print it with `maxCPU.Value()`.
With this maximum, `CPUText` and the count are correct for each valid policy.

`Quantity.String` gives the text of Kubernetes for a quantity. This is the form of `OPEN_TERMINAL_MEMORY_LIMIT`:

- The text can have a binary unit (`512Mi`), a decimal unit (`2G`, which is 2000000000 bytes), or no unit (`2147483648`).
- The text can be different from the text of the policy file. `1.5Gi` in the file gives `1536Mi`. `1024Mi` in the file gives `1Gi`.
- A program that needs a number reads `OPEN_TERMINAL_MEMORY_BYTES`.

For a file policy, the template field `cpu_limit` has the text of `policy.CPUText`, and the field `memory_limit` has the text of `Quantity.String` (`toTemplate`).
Thus, for one quantity, a pod and the template of a file policy show the same text. A pod and a template can show different limits in two conditions:

- After a change of the limits in the policy file, a pod that operates keeps its values (R5). The template shows the new limits.
- For a template of a user, a read call gives the stored data (specification 06, section 5.5). A field can be `null`, or a different text for the same quantity, for example `0.50`. The pod has the limits of the policy that warren makes from the template.

### 3.2 Pod

In `buildPod`, add the four variables after the fixed variables of warren and before the variables of the policy.
Use the sequence of the tables in section 3.1.
Make the values from `pol.Resources.Limits` with the calculations of section 3.1. Set them as literal values.
The values have no `$` character, thus they need no escape.
`buildPod` operates only when warren makes a pod. Warren does not change a pod that operates.
Thus a pod from an earlier version of warren gets the four variables at its next start.

The position gives a fixed sequence for the tests. It has no function for a value of the policy.
`buildPod` changes each `$` of a policy value to `$$`. Thus `$(OPEN_TERMINAL_CPU_COUNT)` in a policy value stays as text (`policies.md`, section 8).
Do not change this escape. It keeps the key of the pod out of the values of a policy.
Thus a policy cannot copy a limit into the value of `OPEN_TERMINAL_INFO` or `OPEN_TERMINAL_SYSTEM_PROMPT` with a reference.

### 3.3 Reserved names

Add the four names to these two lists:

- `reservedEnv` in `internal/policy/policy.go`, with the cause "warren sets it from the limits of the policy".
- `reservedVariables` in `internal/kube/objects.go`, as the second protection.

With a name in `reservedVariables`, `buildPod` ignores a variable of the policy that has this name. The pod keeps the value of warren.

A policy file that sets one of the names is then not valid. The error text gives the name and the cause.
This is a change for a file that sets them at this time: `policy.Parse` accepts such a file before this work.
The result of such a file after an upgrade of warren is:

| Condition | Result |
|---|---|
| A new warren process starts with such a file. | The process does not start (`policies.md`, section 3). With the chart of specification 02, the old warren pod continues to serve, because the new pod does not become ready and `maxUnavailable` is 0. |
| A process that operates reads such a file. | It writes an error to its log and continues with the previous policies (`policies.md`, section 11). |

The new maximum of a CPU value (section 3.1) has the same result for a file with a CPU value of more than `1000000`.

Warren has no document with release notes. Write the notice in these two places:

- `policies.md`, section 8, after the table of the variables that a policy cannot set. Section 3.6 gives the text.
- The description of the pull request (`CONTRIBUTING.md`, section 10). Say that a policy file with one of the four names is not valid after the change. Say the same for a CPU value of more than `1000000`.

### 3.4 The readers of the variables

In this section, "process 1" is the first process of the sandbox container. Kubernetes starts it from the first item of the start command.
With the default command, process 1 is `tini`, and the server is its child process (`isolation.md`, section 2.1).

The design uses these facts:

| No. | Fact | Source |
|---|---|---|
| F1 | Kubernetes starts process 1 with all variables of the container. A sandbox pod has one container, and it does not share its process namespace. Thus process 1 has the four variables with each image and each start command. | `buildPod`, and the test `TestPodHasTheRestrictedSecuritySettings` in `internal/kube` |
| F2 | Inference: a process that has the user ID of the sandbox can read the file `/proc/1/environ`. All processes of a sandbox have one user ID. | `threat-model.md`, section 3, and `open-terminal-api.md`, section 8.5, item 11. The cluster check C2 of section 5.1 makes sure of it. |
| F3 | Not recorded: which child processes of the server get the variables that start with `OPEN_TERMINAL_` in their own environment. `policies.md`, section 8, says that the shells of the user do not get them. That sentence has no source. | Open item O4, section 3.5 |
| F4 | Not recorded: if Open Terminal 0.18.1 reads the four variables. `feature-parity.md`, section 11, says that no record shows it. The settings page of Open Terminal lists none of the four names (page `/features/open-terminal/advanced/configuration`, read on 2026-12-04). That page has no version. | Open item O5, section 3.5 |
| F5 | The public documentation of the current version says: the template of `OPEN_TERMINAL_SYSTEM_PROMPT` has the placeholders `os`, `kernel`, `arch`, `hostname`, `user`, `shell`, `python_version`, and `home`. No placeholder gives a limit. Open Terminal adds the text of `OPEN_TERMINAL_INFO` to the prompt. The page has no version. For Open Terminal 0.18.1, the record has only this: `GET /system` gives the prompt (`main.py:536-545`), and a value of `OPEN_TERMINAL_INFO` that is not empty adds the route `GET /info`, which a model gets as a tool (`open-terminal-api.md`, section 3.1). | `docs.openwebui.com/features/open-terminal/terminals/orchestration/system-prompts`, read on 2026-12-04. `open-terminal-api.md`, sections 3 and 3.1. Open item O5, section 3.5 |
| F6 | A value of a policy cannot refer to a different variable with `$(NAME)`. | Section 3.2 |

The readers are:

| Reader | Result |
|---|---|
| The server process | It has the four variables (F1). No record shows that it uses them (F4). Section 3.5 gets the record. |
| A command of `POST /execute`, which is the route of a tool of a model | It reads the four values from process 1 with the read command below (F1, F2). The read command does not depend on F3. |
| A shell of the user | The same as for a command of `POST /execute`. |
| A system prompt | It gets no value from warren. Warren writes no limit into a variable of a prompt, and a policy value cannot refer to the four variables (F6). No record shows that the server puts the four variables into the prompt (F4). An administrator can write the limits of a policy as text in the value of `OPEN_TERMINAL_INFO` of that policy. With Open Terminal 0.18.1, a model gets the text of `OPEN_TERMINAL_INFO` through the tool `/info` (F5). |

If F3 shows that a command gets the variables in its own environment, the command can also read them by name, for example `$OPEN_TERMINAL_MEMORY_BYTES`.
The read command is the method that the documents give, because it operates with each result of F3.

The read command is:

```bash
tr '\0' '\n' < /proc/1/environ | grep -E '^OPEN_TERMINAL_(CPU|MEMORY)_'
```

It prints four lines of the form `NAME=value`.
Do not tell a model to print the full file. The file also has the key of the pod.
The user of a sandbox can read the key of its pod at this time, and the key opens only that pod (`threat-model.md`, section 3).
Thus the read command moves no trust boundary. The four values are not secret: the template shows the same limits.

### 3.5 The facts that are not recorded

Get F3, F4, and the part of F5 for version 0.18.1 as a step of this work. `CONTRIBUTING.md`, section 1, permits the source code of Open Terminal as a source.
Read the source code at the commit of `open-terminal-api.md`, section 1. Do not copy code.
Record the three facts in a new section 8.6, "The limit variables and the environment of the child processes", of `open-terminal-api.md`. Give the file and the line for each fact, as the other sections do.
The record is for Open Terminal 0.18.1, which is the version of the default image of warren. A policy can select a different image (`policies.md`, section 4).
Warren makes no statement about the server of a different image.

| Fact | What to find in the source code | Text of the record |
|---|---|---|
| F3 | The code that makes the environment of a command of `POST /execute`, and the code that makes the environment of a shell of `/api/terminals`. Find the names that the code removes. | For each of the two process types: "gets the variables with the prefix `OPEN_TERMINAL_`", or "does not get them", or the list of the names that the code removes. |
| F4 | A search of the package `open_terminal` for the four names. A search for code that reads all variables with the prefix. | "The package does not contain these names", or the file, the line, and the function that uses them. |
| F5 | Read `main.py:536-558`. Find which variables and placeholders the code of `GET /system` uses. Find if that code adds the text of `OPEN_TERMINAL_INFO` to the prompt. | The variables and the placeholders, with the file and the line. Then "reads `OPEN_TERMINAL_SYSTEM_PROMPT`", or "does not read it". Then "adds the text of `OPEN_TERMINAL_INFO` to the prompt", or "does not add it". Record the page of F5 separately, with its address, the date of section 3.4, and the words "documentation of the current version". |

The cluster checks C3, C4, and C5 of section 5.1 make sure that the image of version 0.18.1 does what the record of F3 and F4 says. The record of F5 has no cluster check.
Add the result of each check to section 8.6. Use the label "Cluster check:", with the name of the script and the image tag.
Do not use the label "Test result:" for these results. Section 1 of that document defines that label for a test that did not start Open Terminal.
Add the new label to the list of labels in `open-terminal-api.md`, section 1, with this text: "Cluster check: a script of `test/cluster` gave this result with the named image."
The sentence before that list says "two labels". Change it to "three labels".
If the source code and a cluster check give different results, the result of the cluster check is the fact for the image. Record the two results.
The texts of `policies.md` and `feature-parity.md` use the three records (section 3.6).

The scripts keep the recorded result of F3 in two constants (section 5.1).
A different result with a later image fails the check. Then correct section 8.6 and the texts of section 3.6 in the same change.

The cluster check C2 makes sure of F2. The complete design of option (a) of open item O3 depends on F2.
If C2 fails with the image of version 0.18.1, do not merge the change.
Tell the owner: option (a) of open item O3 then gives no reader, and the owner must select option (b) or (c).

### 3.6 The text of the other documents

All documents name the reader of section 3.4. Use these texts.

`policies.md`, section 6, gets this sentence in the list item about a CPU value: "The maximum is `1000000`."

`policies.md`, section 8, gets this row in the table of the variables that a policy cannot set:

| Variable | Cause |
|---|---|
| `OPEN_TERMINAL_CPU_LIMIT`, `OPEN_TERMINAL_CPU_COUNT`, `OPEN_TERMINAL_MEMORY_LIMIT`, `OPEN_TERMINAL_MEMORY_BYTES` | Warren sets them from the limits of the policy (section 6). |

`policies.md`, section 8, gets this text after that table. It is the notice of section 3.3:

> A new version of warren can add a name to this table. A policy file that sets such a name is not valid for the new version. The new warren process then does not start (section 3). Remove such a name from the file before the upgrade.

`policies.md`, section 8, gets a new paragraph after the sentence about `OPEN_TERMINAL_EXECUTE_TIMEOUT`. It has these parts in this sequence:

1. "Warren sets four variables in each sandbox from the limits of the policy (section 6)."
2. The second table of section 3.1, with the variable, the form, and the example. Then the sentence "`OPEN_TERMINAL_MEMORY_LIMIT` has the text that Kubernetes gives for the size:", and the three list items of section 3.1 about that form.
3. "Open Terminal 0.18.1 does not use these variables (`open-terminal-api.md`, section 8.6). The first process of the sandbox has them. This command prints them in a sandbox:"
4. The read command of section 3.4.
5. "Do not print the full file. It also has the key of the sandbox."
6. "Warren gives the limits to no system prompt. To give them to a model, write them as text in the value of `OPEN_TERMINAL_INFO`. With Open Terminal 0.18.1, a model gets that text through the tool `/info` (`open-terminal-api.md`, section 3.1)."

If the record of F5 says that the code of `GET /system` adds the text of `OPEN_TERMINAL_INFO` to the prompt, add this sentence to part 6: "Open Terminal 0.18.1 also adds that text to its system prompt (`open-terminal-api.md`, section 8.6)."

The last sentence of `policies.md`, section 8, is "Open Terminal does not give the variables that start with `OPEN_TERMINAL_` to the shells of the user." Its text depends on F3:

| Result of F3 | Change of the sentence |
|---|---|
| A command and a shell do not get the variables. | Keep the sentence. Add the reference "(`open-terminal-api.md`, section 8.6)". |
| A command and a shell get the variables. | Remove the sentence. Add this sentence after part 5 of the new paragraph: "A command in the sandbox can also read them by name, for example `$OPEN_TERMINAL_MEMORY_BYTES`." |
| The two process types have different results, or the code removes only some names. | Replace the sentence with one sentence for each process type that gives the recorded result, with the same reference. |

Replace the complete note of the row in `feature-parity.md`, section 11, with this text:

> The documentation says that a system prompt or a tool can read them. In warren, a command in the sandbox reads them from the environment of the first process (`policies.md`, section 8). Open Terminal 0.18.1 does not use them (`open-terminal-api.md`, section 8.6). Warren gives them to no system prompt. Refer to `specs/03-limit-variables.md`.

If F4 shows that Open Terminal 0.18.1 uses the variables, the server process is also a reader.
Then replace the sentence "Open Terminal 0.18.1 does not use" in the two texts with a sentence that gives the recorded function.
Then also compare the form that the function reads with the forms of section 3.1.
If a form is different, do not merge the Go change. Tell the owner: the forms then need a new decision (open item O6).

## 4. Changes

| File | Change |
|---|---|
| `internal/kube/objects.go` | The four variables in `buildPod`, with the calculations of section 3.1 (section 3.2). The four names in `reservedVariables`. |
| `internal/policy/policy.go` | The four names in `reservedEnv`. The new exported function `CPUText`. The maximum `maxCPU` in `validateResources` (section 3.1). |
| `internal/api/api.go` | `toTemplate` calls `policy.CPUText`. The format code and its comment move to that function. |
| `internal/kube/volume_test.go` | `TestPolicySettingsAreInThePod` fails after the change of `buildPod`: it compares the complete sequence of the names. Change it as test T7 of section 5 says. `TestPolicyVariablesAreNotExpanded` gets the values of the tests T6 and T8. The new tests T1 to T3, T9, T10, and T12. |
| `internal/policy/policy_test.go` | The four cases of T4 and the limit case of T11 go into the table of the files that are not valid (`TestParseRejectsBadSettings`). That table examines only that `Parse` gives an error. A second test compares the error text, as `TestErrorsHaveLineNumbers` does for `HOME`. For each of the four names, the error has the name and `line 2`. For the request case of T11, the error has `resources.requests.cpu` and `the maximum is`. A valid file gets the CPU limit `1000000` (T11). A new table test of `CPUText` (T5). |
| `internal/api/template_test.go` | No change. `TestTemplateCPULimitIsAShortDecimalNumber` passes with no change after the move of the format code (T5). |
| `test/cluster/storage.py` | The checks C1 to C4 of section 5.1, and the constant `EXECUTE_GETS_PREFIX_VARIABLES`. The command of the check "policy variables are in the sandbox" loses the part `echo T=$OPEN_TERMINAL_EXECUTE_TIMEOUT`, because C3 examines that variable. |
| `test/cluster/lifecycle.py` | The check C5 of section 5.1, and the constant `SHELL_GETS_PREFIX_VARIABLES`. |
| `docs/open-terminal-api.md` | Section 1: the new label "Cluster check:" in the list of labels. A new section 8.6, "The limit variables and the environment of the child processes", with the facts F3, F4, and F5, their sources, and the results of the cluster checks (section 3.5). |
| `docs/policies.md`, section 6 | The sentence about the maximum of a CPU value (section 3.6). |
| `docs/policies.md`, section 8 | One row in the table of variables that a policy cannot set. The notice about an upgrade after that table. The new paragraph about the variables that warren sets. The change of the last sentence of the section. Section 3.6 gives each text. |
| `docs/feature-parity.md`, section 11 | The row has the names and the source at this time. Replace the complete note of the row with the text of section 3.6. |
| `docs/feature-parity.md`, section 11, the row about the system prompt variable | Put the result of F5 for `OPEN_TERMINAL_SYSTEM_PROMPT`, and a reference to `open-terminal-api.md`, section 8.6, in the place of the last three sentences of the note. They start with "That page describes the current version of Open Terminal". This is option (a) of open item O3 of `feature-parity.md`, section 19. The owner did not decide that item. If the owner selects a different option, do not make this change. |

## 5. Tests

| No. | Test | Package | What it shows |
|---|---|---|---|
| T1 | A pod of a policy with the limits `500m` and `512Mi` has the four names with the values `0.5`, `1`, `512Mi`, and `536870912`. | `internal/kube` | R1, R2, R3 |
| T2 | The count is `1` for `1m`, `1` for `100m`, `1` for `1`, `2` for `1500m`, `2` for `1.0001`, and `4` for `4`. | `internal/kube` | Section 3.1: the count |
| T3 | A pod of a policy with no limits has the values of the default limits: `2`, `2`, `2Gi`, and `2147483648`. | `internal/kube` | R3 |
| T4 | For each of the four names: a policy file that sets the name is not valid. A second test compares the error text: the error has the name and `line 2`, which is the line of the policy in the file of the test. | `internal/policy` | R4 |
| T5 | `policy.CPUText` gives `0.7` for `700m`, `1` for `1`, `2.5` for `2500m`, `0.001` for `1m`, `1.001` for `1.0001`, and `1000000` for `1000000`. The test `TestTemplateCPULimitIsAShortDecimalNumber` stays, and it passes with no change. It shows that the template has the text of this function. | `internal/policy`, `internal/api` | Section 3.1: one function for the CPU text |
| T6 | A policy value `$(OPEN_TERMINAL_MEMORY_BYTES)` is `$$(OPEN_TERMINAL_MEMORY_BYTES)` in the pod. | `internal/kube` | Section 3.2: a policy value cannot refer to the variables |
| T7 | In `TestPolicySettingsAreInThePod`, the names of the variables are in this sequence: `OPEN_TERMINAL_API_KEY`, `HOME`, `OPEN_TERMINAL_ISOLATED`, `OPEN_TERMINAL_MULTI_USER`, `OPEN_TERMINAL_CPU_LIMIT`, `OPEN_TERMINAL_CPU_COUNT`, `OPEN_TERMINAL_MEMORY_LIMIT`, `OPEN_TERMINAL_MEMORY_BYTES`, `ALPHA`, `OPEN_TERMINAL_EXECUTE_TIMEOUT`, `ZED`. The policy of that test has the limits `1500m` and `3Gi`. Thus the four values are `1.5`, `2`, `3Gi`, and `3221225472`. | `internal/kube` | Section 3.2: the sequence |
| T8 | In `TestPolicyVariablesAreNotExpanded`, the `Env` of the policy also sets the four names. The pod has each name one time, with the value from the limits. | `internal/kube` | Section 3.3: the second protection |
| T9 | The test changes the limits of a policy with `usePolicies`. The pod that operates keeps its four values. The pod of a second user starts after the change, and it has the values of the new limits. | `internal/kube` | R5 |
| T10 | A policy with the memory limit `1.5Gi` gives `1536Mi` and `1610612736`. A policy with the memory limit `2G` gives `2G` and `2000000000`. | `internal/kube` | Section 3.1: the form of the size |
| T11 | A policy file with the CPU limit `1000001` is not valid. A policy file with the CPU request `1000001` and no CPU limit gives an error that has the text `resources.requests.cpu` and `the maximum is`. Without this comparison, the request case passes before the change, because the request is more than the default limit. A policy file with the CPU limit `1000000` is valid. | `internal/policy` | Section 3.1: the CPU maximum |
| T12 | For each name of `reservedVariables`, `policy.Parse` refuses a policy file that sets the name. Each variable in the pod of a policy with no `env` has a name of `reservedVariables`. | `internal/kube` | Section 3.3: the two lists agree |
| T13 | The cluster checks C1 to C5 of section 5.1. | `test/cluster` | R1, R3, and R6 on a cluster. The facts F2, F3, and F4. |

For T12, the policy file of the test has no `env` in `defaults`.

### 5.1 Cluster checks

The cluster checks use the image of Open Terminal 0.18.1 (`test/cluster/run.sh`).
C1 to C4 use the sandbox of the policy `tuned`, in the part of `storage.py` that has the check "policy variables are in the sandbox".
That policy has the limits `0.5` and `512Mi`. C5 uses the sandbox of the policy `personal`, which has the default limits `2` and `2Gi`.
The work of specification 02 moves the policies of the checks to `test/cluster/policies.yaml` with no change of the text (specification 02, section 7.3). Do not change these limits.
The check "template shows image, limits, and storage" of `storage.py` expects `0.5` and `512Mi` for the template of `tuned`. C1 expects the same two texts in the pod.
Thus the two checks show that the pod and the template of a file policy have the same text.

| No. | Script | Command or data | Result that passes | What it shows |
|---|---|---|---|---|
| C1 | `storage.py` | The variable list of the container in the pod object of `tuned`. The script has this object in `tp`, after the check "policy resources are in the pod": `tp["spec"]["containers"][0]["env"]`. | The list has the four names with the literal values `0.5`, `1`, `512Mi`, and `536870912`. | R1 and R3 on a cluster |
| C2 | `storage.py` | The read command of section 3.4, through `POST /execute`. | The output has exactly these four lines, in any sequence: `OPEN_TERMINAL_CPU_LIMIT=0.5`, `OPEN_TERMINAL_CPU_COUNT=1`, `OPEN_TERMINAL_MEMORY_LIMIT=512Mi`, `OPEN_TERMINAL_MEMORY_BYTES=536870912`. | R6, F1, F2 |
| C3 | `storage.py` | Through `POST /execute`: `echo "C=[$OPEN_TERMINAL_CPU_LIMIT] N=[$OPEN_TERMINAL_CPU_COUNT] M=[$OPEN_TERMINAL_MEMORY_LIMIT] B=[$OPEN_TERMINAL_MEMORY_BYTES] T=[$OPEN_TERMINAL_EXECUTE_TIMEOUT]"` | If `EXECUTE_GETS_PREFIX_VARIABLES` is `True`: `C=[0.5] N=[1] M=[512Mi] B=[536870912] T=[120]`. If it is `False`: `C=[] N=[] M=[] B=[] T=[]`. Each other output fails. | F3 for the route of a tool |
| C4 | `storage.py` | Through `POST /execute`: `grep -rlE 'OPEN_TERMINAL_(CPU\|MEMORY)_' "$(/usr/local/bin/python3 -I -c 'import open_terminal, os; print(os.path.dirname(open_terminal.__file__))')"; echo "status=$?"` | The output is only the line `status=1`. No file of the server package has one of the four names. | F4 |
| C5 | `lifecycle.py` | In the function `ws`, the shell of the terminal WebSocket gets `echo "ws-$((40+2)) B=[$OPEN_TERMINAL_MEMORY_BYTES]"`. The text that the terminal shows for this input does not contain `ws-42 B=[`. The function waits for the text `ws-42 B=[` and the subsequent `]`. | If `SHELL_GETS_PREFIX_VARIABLES` is `True`: `ws-42 B=[2147483648]`. If it is `False`: `ws-42 B=[]`. The check "interactive terminal over WebSocket" stays. | F3 for a shell of the user |

In the table, `\|` is the character `|` of the command.

If the record of F4 says that the package has the names, C4 expects `status=0` and exactly the files of the record.

Each of the two constants is `True` or `False`. Its value is the recorded result of F3 for that process type (section 3.5).
C3 and C5 also print their output in a line that starts with `INFO`. Thus the first run with no record shows the result.
If the source code shows that the server removes only some names, C3 has a third result. Then give the script the expected text of the record in place of the constant.

## 6. Open items

| No. | Item |
|---|---|
| O1 | The owner decided on 2026-11-28: warren uses the four names of the public documentation (section 3.1). The CPU count rounds up, with a minimum of 1. The public documentation gives the four names. The review read the page on 2026-11-28. |
| O2 | A fact that the review could not get: the value forms of the orchestrator. The public documentation does not give them. The review read the page on 2026-11-28 and on 2026-12-04. Section 3.1 has the forms of warren. The form of the count is a decision of the owner (O1). The three other forms are the proposal of open item O6. After that decision, a later version of the documentation does not change a form. A change of a form needs a new decision of the owner. Open item O6 is the decision about the three forms that the owner did not decide. |
| O3 | Owner decision: is parity sufficient, or must warren also give the limits to a model? No record shows that a part of the server of Open Terminal 0.18.1 gives the four variables to a model (section 3.4). Option (a): parity only. The pod has the four variables, and the documents give the read command. Consequence: warren adds no function that the documentation does not have. A model gets the limits only when a prompt of the administrator has them as text, or tells the model to use the read command. The read command depends on the inference F2. If the cluster check C2 fails, option (a) gives no reader (section 3.5). Option (b): warren also sets variables with names that do not have the prefix `OPEN_TERMINAL_`. Consequence: a command reads them by name with each result of F3. But warren gets four more reserved names that the documentation does not have. A model still needs a prompt that names them. Option (c): warren also adds a line with the limits to the value of `OPEN_TERMINAL_INFO`. Consequence: a model gets the limits with no work of the administrator. With Open Terminal 0.18.1, it gets them through the tool `/info`, and in the system prompt only if the record of F5 shows that (section 3.5). But warren changes a variable that the policy owns, and each sandbox gets the route `/info` as a tool. Recommendation: option (a). Cause: the decision of 2026-11-28 is the four names of the public documentation. With option (a), warren changes no text that a model reads. The `$` escape and the trust model stay as they are. The text of sections 1, 2, 3.4, 3.6, and 5 uses option (a) until the owner decides. |
| O4 | A fact that the review could not get (F3): which child processes of Open Terminal 0.18.1 get the variables with the prefix `OPEN_TERMINAL_`. The sentence in `policies.md`, section 8, has no source, and the public documentation does not have the fact. Section 3.5 gives the method and the place of the record. The Go change and the read command do not depend on the result. The last sentence of `policies.md`, section 8, depends on it (section 3.6). |
| O5 | Two facts that the review could not get. F4: if Open Terminal 0.18.1 reads the four variables. `feature-parity.md`, section 11, says that no record shows it. The settings page of Open Terminal lists none of the four names (page `/features/open-terminal/advanced/configuration`, read on 2026-12-04). That page has no version. F5: which variables and placeholders the code of `GET /system` of Open Terminal 0.18.1 uses, and if it adds the text of `OPEN_TERMINAL_INFO` to the prompt. The record has only the two routes (`open-terminal-api.md`, section 3.1). The public page describes the current version. Section 3.5 gives the method and the place of the record for the two facts. The cluster check C4 makes sure of F4. Section 3.6 gives the rule for the texts for each result. |
| O6 | Owner decision: the forms of the three values that the decision of 2026-11-28 does not include. That decision gives the names and the rule for `OPEN_TERMINAL_CPU_COUNT`. The public documentation gives no form (O2). A program in a sandbox reads the values. Thus a later change of a form breaks such a program. Option (a): the forms of section 3.1. `OPEN_TERMINAL_CPU_LIMIT` is a decimal number of processors (`0.5`). `OPEN_TERMINAL_MEMORY_LIMIT` is the size text of Kubernetes (`512Mi`). `OPEN_TERMINAL_MEMORY_BYTES` is a whole number of bytes. Consequence: a person sees the same text in the sandbox and in the template of a file policy in Open WebUI. The user interface of Open WebUI accepts only a decimal number for the CPU limit (`protocol.md`, section 4.6). A program that needs a number with no unit reads the count or the bytes. Option (b): the quantity text of Kubernetes for the two limits (`500m` and `512Mi`). Consequence: the CPU text is the text of a Kubernetes manifest. But it is different from the text of the template, and a program must know the unit `m`. Recommendation: option (a). Cause: one limit has one text in each place that a person reads, and the two numbers with no unit serve a program. The text of sections 3.1, 3.6, and 5 uses option (a) until the owner decides. |

## 7. Acceptance

1. The tests of section 5 pass.
2. The note of the row in `feature-parity.md`, section 11, does not say that the code does not have the function.
3. The cluster checks C1 to C5 of section 5.1 pass with the image of Open Terminal 0.18.1. C2 shows that a command in the sandbox reads the four values (R6).
4. `open-terminal-api.md`, section 8.6, has the facts F3, F4, and F5 with their sources. It has the results of the cluster checks with the label "Cluster check:", and section 1 defines that label. The two constants of the scripts agree with section 8.6.
5. Section 3.4, the paragraph in `policies.md`, section 8, and the note in `feature-parity.md`, section 11, name the same reader (R7).
6. `policies.md` has the texts of section 3.6. Section 6 has the CPU maximum. Section 8 has the table row, the notice about an upgrade, and the new paragraph.
7. `go test -race ./...` passes. No test of the repository fails because of the change (the tests T5 and T7 of section 5).
8. The description of the pull request has the two statements of section 3.3 about a policy file that is not valid after the change.
