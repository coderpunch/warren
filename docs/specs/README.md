# Implementation specifications

Status: proposal. The owner of the project must approve each specification before the work starts.

Date: 2026-12-04. The first version had the date 2026-11-28. The owner made decisions on 2026-11-28 and on 2026-11-29.

These documents describe the work that closes the gaps between warren and the enterprise orchestrator of Open WebUI.
The gaps come from a review of the code against [feature-parity.md](../feature-parity.md).

## 1. The specifications

| No. | Document | Subject | Size | Depends on |
|---|---|---|---|---|
| 01 | [01-end-to-end-test.md](01-end-to-end-test.md) | A test of warren with a real Open WebUI | Medium | 02, part A: the test installs warren with the chart. Open item O1 of section 5 applies. |
| 02 | [02-helm-chart-and-image.md](02-helm-chart-and-image.md) | The Helm chart and the release of the container image | Medium | Part A: none. Part B: 01, because the release workflow needs the workflow `e2e.yml`. |
| 03 | [03-limit-variables.md](03-limit-variables.md) | Variables that give the CPU limit and the memory limit to a sandbox | Small | None |
| 04 | [04-maximum-lifetime.md](04-maximum-lifetime.md) | A maximum lifetime for a sandbox pod, and a notice to open connections before each stop that warren decides | Medium | 02, part A: the chart gets one value, and the layout of the cluster checks (02, section 7.3). 01: the test program and the workflow `e2e.yml`, to which this work adds case E62, and two facts from that test (04, open items O3 and O5). |
| 05 | [05-scheduled-reset.md](05-scheduled-reset.md) | A schedule that clears the files of the sandboxes of a policy | Medium | 04: the notice before a stop. 02, part A: the grace period of the warren pod, and the layout of the cluster checks (02, section 7.3). 01: the workflow `e2e.yml`, which runs the cluster checks. |
| 06 | [06-writable-templates.md](06-writable-templates.md) | User templates: templates that a user makes and changes in Open WebUI | Large | 01: the answers to Q1, Q2, and Q7, and the test program, to which this work adds cases E80 to E86. 02, part A: the Role and a pod annotation of the chart, and the layout of the cluster checks (02, section 7.3). 04: the notice before a stop, and the key `maxLifetime`. 05: the key `reset`. |
| 07 | [07-kata-microvm.md](07-kata-microvm.md) | Sandboxes in Kata microVMs | Medium. It needs a runtime for sandboxes on the cluster, and a cluster with Kata for its check. | 02: the image for two processor types, the readiness probe of the chart, the layout of the cluster checks (02, section 7.3), and the installation document. 01: the workflow `e2e.yml`, which runs the check `runtimeclass`. 04: the function that stops a pod, the key `maxLifetime`, and the check `lifetime`. 06: the key `templates.base`, the type `template.Source` with `Rules.Base`, and the check `templates`. |

Specification 02 has two parts (02, section 12). Part A is the chart, the version of the binary, the tests of the chart, and the documents. Part B is the release workflow.

The sequence of the work is this:

1. Specification 02, part A.
2. Specification 01.
3. Specification 02, part B.
4. Specifications 03, 04, 05, 06, and 07, in the sequence of the numbers.

The numbers of the files do not change.
The text of each specification agrees with this sequence. Each specification can use the results of the work that comes before it.
The column "Depends on" names the results that a specification uses.
The owner did not decide the place of specification 01 in this sequence. Open item O1 of section 5 applies.

The start rule is this:

- A specification can start when the results that its row in the column "Depends on" names are complete.
- Specification 03 and part A of specification 02 have no condition. They can start at any time.
- When two specifications can start, the sequence gives the priority.
- A row names a result, and not always a full specification. For example, from specification 01, the first phases of specification 06 need only the answers in `protocol.md`. Its end-to-end cases need the test program of specification 01.
- For a part of specification 02, the content of the part is in 02, section 12.

The owner did not decide if the sequence is mandatory. Open item O2 of section 5 applies.

The owner decided on 2026-11-28 that a user must be able to make a template in Open WebUI. Open WebUI calls such a template a terminal.
The specifications call it a user template (06, section 2). Thus specification 06 is planned work, and not an option.
Specification 01 gives three answers that the design of specification 06 needs: the answers to its questions Q1, Q2, and Q7.
Test cases give the answers to Q1 and Q2. A read of the source code of Open WebUI gives the answer to Q7.
The work of specification 01 records the answers in `protocol.md`. Do not start 06 before `protocol.md` has them.

Specifications 06 and 07 each use a part of the other one.
06 uses two definitions of 07: the readiness with more than one runtime class (07, section 5.2.6), and the count of start failures (07, section 5.3).
07 uses the key `templates.base`, the type `template.Source`, and the check `templates` of 06.
06 came first. The work of 07 made these two parts complete for the file policies and for the user templates. Warren does one test of the network plugin for each runtime class in use, and it counts the start failures of each sandbox.

## 2. Gaps that have no specification

| Gap | Cause |
|---|---|
| More than one active replica | The state of the leases is in the memory of one process. This needs a design of its own. |
| Administrator web interface | The management API, the metrics, and `kubectl` give the same data. |
| Docker backend, operator backend, one Service for each instance | The plan value in `feature-parity.md` is "Won't do". |
| Egress control by domain name | Standard NetworkPolicy has no domain rules. |
| Package installation at the start of a sandbox | It needs root privilege. It conflicts with the restricted Pod Security Standard. |
| A setting of the administrator for more labels on the sandbox objects | Warren has no such setting. The plan value is not decided: `feature-parity.md`, section 19, open item O1. |
| A warren process that is not a pod of the cluster | The flag `--kubeconfig` is in the code. Only the tests of `cmd/warren` use it, and no other document supports this mode. The plan value is not decided: `feature-parity.md`, section 19, open item O2. |

## 3. Rules for all specifications

1. The clean-room rule of [CONTRIBUTING.md](../../CONTRIBUTING.md), section 1, applies. Use only the sources that it permits.
2. When the work uses a new fact from a permitted source, record the fact in `protocol.md`, `open-terminal-api.md`, or `feature-parity.md`. Give the source.
3. Keep the trust model of `CONTRIBUTING.md`, section 7. Specification 06 moves a trust boundary. It says so.
4. Do not add a database. The state is in Kubernetes objects.
5. Add a test for each change in behaviour.
6. Each specification has a list of open items. An open item needs a decision of the owner, or a fact that the review could not get.
7. A specification describes the permanent design. It does not describe a configuration that is only for a first test or for a short time. The owner gave this rule on 2026-11-29.

## 4. Sources, and facts that the review could not get

The specifications use these sources:

| Source | Use |
|---|---|
| The records in `docs/` | `protocol.md` has facts from the source code of Open WebUI 0.13.4. `open-terminal-api.md` has facts from the source code of Open Terminal 0.18.1. |
| The public documentation at `docs.openwebui.com` | The review read it on 2026-11-28 (`feature-parity.md`, section 1). The last read was on 2026-12-04. Specifications 01, 02, 03, 04, 05, and 06 use facts from it. Each one gives the page and the date of the read. |
| Public documents of Kubernetes, of Helm, of Sigstore, of Kata Containers, and of GitHub | A specification that uses such a fact gives the address. Specification 02 and specification 07, section 3, have most of them. |
| The public infrastructure repository of the owner, and statements of the owner | Specification 07, section 3.1. |

The public documentation describes the current version of Open WebUI and of the orchestrator. It does not describe version 0.13.4 of Open WebUI (01, section 3.1).

The review did not read the source code of Open WebUI and the source code of Open Terminal again.
No person read the repository `open-webui/terminals` (rule 1 of section 3).
Thus some facts are not known. Each specification marks such a fact as an open item. This table lists them:

| The fact comes from | Open items |
|---|---|
| The source code of Open WebUI 0.13.4 | 01: the questions Q5 and Q7, and the open items O1, O2, O4, and O14. 04: part 2 of O3, with the method of 04, open item O9, and of 01, open item O13. 06: O2, which is Q7 of 01, and the second and the third fact of O3. |
| The source code and the published images of Open Terminal | 01: O7, O8, and O14. 03: O4 and O5. 06: O23. `feature-parity.md`, section 19: O3. |
| The end-to-end test of specification 01 | 01: the questions Q1 to Q4, Q6, and Q8. 04: part 1 of O3, and O5. 06: the first fact of O3. |
| A check on a cluster that has Kata | 07: O4, O5, and O8. |
| The check `runtimeclass` on the kind cluster | 07: O18. |
| No permitted source has the fact | 03: O2, the value forms of the orchestrator. |

The work that gets such a fact records it with its source (rule 2 of section 3).

## 5. Open items

This table has only the open items of this index. Each specification has its own table. `feature-parity.md`, section 19, has the open items of the parity record.

| No. | Item |
|---|---|
| O1 | Not decided: the sequence of specifications 01 and 02. This is the same decision as open item O5 of specification 01 and open item O4 of specification 02. Option (a): the end-to-end test installs warren with the chart of specification 02 and a values file in `test/e2e`. Consequence: part A of 02 comes before 01, and part B of 02 comes after 01. All tests then use the installation method of an administrator. Option (b): specification 01 comes first, and it has permanent manifests of its own for warren. Consequence: the sequence is the sequence of the numbers. The end-to-end test then does not test the chart, and the repository has two definitions of the installation. Recommendation: option (a), because each release then tests the objects that an administrator installs, with the Role and the NetworkPolicy of the chart. The text of section 1 uses option (a) until the owner decides. |
| O2 | Not decided: the function of the sequence of section 1. Option (a): the column "Depends on" is the rule. A specification can start when the results that its row names are complete, and the sequence gives only the priority. Consequence: specification 03 can start at once. It does not wait for specification 01, which needs facts from the source code of Open WebUI and three green nightly runs (01, section 10). Option (b): the sequence is mandatory. A specification starts only after the work before it in the sequence is complete. Consequence: only one work item is open at a time. Specification 03 then waits for work that it does not use. Recommendation: option (a), because the column has the true dependencies, and a wait with no cause gives no protection. The text of section 1 uses option (a) until the owner decides. |
