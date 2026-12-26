# Specification 01: end-to-end test with Open WebUI

Status: approved. The owner decided open item O9 on 2026-11-28. The owner approved the design on 2026-12-04, with the recommended option of each open item of section 9. Open items O15 and O16 were found later. The owner decided them on 2026-12-08, with option (a) of each item. The work is implemented: the files of section 6, the workflow `e2e.yml` of section 7, and the documents of section 8. The first complete run of the end-to-end test was on 2026-12-25 (run 51797728508 of `e2e.yml`). Each case passed. The results with the word "Record" have the values of that run (section 5). Section 10 gives the status of the acceptance.

## 1. Purpose

The tests of warren use a simulated Open WebUI. The cluster checks in `test/cluster/` call warren directly.
No test shows that a real Open WebUI can use warren.

This work adds a test that sends each request through a real Open WebUI. Section 4.1 gives the version. At this time it is 0.13.4.
This work also gives answers to the questions of section 3. The documents of this time do not answer them for that version.

## 2. Scope

In scope:

- A test environment with Open WebUI, warren, and a simulated model server on the kind cluster of `test/cluster/`.
- A test program. It sends its HTTP requests and its WebSockets only to the public routes of Open WebUI.
- The exceptions are in section 5: the read of the metrics of warren, and the commands of E7 and E61.
- The test program reads and changes the state of the cluster with `kubectl` (section 5).
- A record of each new fact in `protocol.md`.

Not in scope:

- A test of the browser user interface with a browser program (open item O13).
- A test with a real model, or with a real agent program (open item O11).
- A second version of Open WebUI. The test uses one version (section 4.1). At this time it is 0.13.4 (`protocol.md`, section 9.5, decision 1).
- A change of an authentication rule or a header rule of warren (section 3.2).

## 3. Questions that this work must answer

A test case gives the answer to Q1 to Q4, to Q6, and to Q8.
The public documentation and the source code of Open WebUI give the answer to Q5. A read of the source code of Open WebUI gives the answer to Q7.

| No. | Question | Why it is important | Answer from |
|---|---|---|---|
| Q1 | Open WebUI makes the ID of a template and keeps the access grants of a template in its database (`protocol.md`, section 4.6). A warren policy has no record in that database. Which users see such a terminal: all users, only an administrator, or no user? | If only an administrator sees it, the read-only design of warren does not work for users. | E3 and E8. Source prediction of 2026-12-04 (`utils/terminals.py:151-198`): before a share, only a user with the Write permission sees it. See `protocol.md`, sections 3.3 and 9.5. Only the test answers Q1. Answered on 2026-12-25 by E3 and E8: the prediction is correct. |
| Q2 | Can an administrator give access grants to such a terminal, when the `PATCH` call to warren gets the status 403? | Access grants are the primary method to give a policy to users and groups (`feature-parity.md`, section 12). | E4 and E8. Source prediction of 2026-12-04 (`routers/templates.py:131-145`): yes. A share sends only a read call to warren. See `protocol.md`, section 9.5. Only the test answers Q2. Answered on 2026-12-25 by E4 and E8: the prediction is correct. |
| Q3 | What does Open WebUI show when the `POST`, `PATCH`, or `DELETE` call for a template gets the status 403? | The person must see the text of warren, and not a general failure. | E5 gives the status and the body that the Open WebUI backend replies for `PATCH` and `DELETE`. Q7, item (c), gives the text that the user interface shows. Source prediction of 2026-12-04 (`utils/terminals.py:61-69`, `routers/templates.py:77-118`): the status of warren, and the body `{"detail": <text of warren>}`. A `PATCH` or `DELETE` for an ID that warren does not know comes to warren only as a `GET` with the status 404. See `protocol.md`, sections 4.6 and 9.5. E5 gives the real values for `PATCH` and `DELETE`. Since the work of specification 06, no case sends a make call that gets the status 403 (case E9, section 5.1). Thus for `POST` the answer is the source prediction. Cases E83 and E85 of specification 06 record the reply of Open WebUI for a status 422 of warren. The same source lines give each status of 400 or more to the client. E5 confirmed the prediction for `PATCH` and `DELETE` on 2026-12-25. |
| Q4 | Does a WebSocket upgrade request of Open WebUI have an `Origin` header? The question applies to each route type of path B and to the path G route. Path B has the six routes with a first message, and the browser view route. | Warren refuses an upgrade request that has an `Origin` header (`internal/proxy/ws.go`, `upgrader`). | E20 (the six routes), E25 (the browser view route), E40 (path G). Also the source lines of section 3.2, rule 3. Answered in part on 2026-12-04 from the source code of Open WebUI 0.13.4 (`routers/terminals.py:237-254`, `:656`, `:670-678`, `utils/terminals.py:253-266`, `utils/agents/transport.py:86-92`, `utils/tools.py:186-189`). The source sets no `Origin` header on the six routes and on the browser view route. On path G, only a custom header of the connection can add one. See `protocol.md`, sections 4.2.1, 4.2.2, and 4.7. Not answered: if aiohttp 3.14.5 adds the header itself. E20, E25, and E40 give that part. Answered on 2026-12-25 by E20, E25, and E40: warren accepted the upgrade requests, thus they have no `Origin` header. |
| Q5 | What is the default of `AIOHTTP_CLIENT_TIMEOUT_TOOL_SERVER` in version 0.13.4? | Warren holds a tool call for a maximum of 50 seconds while a sandbox starts (`internal/proxy/proxy.go`, `startTimeout`). | The public documentation gives the default of the current version: no limit (P14). The source line of version 0.13.4 must confirm it (`env.py`, open item O1, fact 3). Rule 10 of section 3.2 applies. A test case cannot show a default. E31 shows only that a tool call waits for one start of a sandbox. Answered on 2026-12-04 from the source code of Open WebUI 0.13.4 (`env.py:598-602`, `:693-701`, `utils/tools.py:1700-1722`, `:2038-2044`): no limit by default, as P14 says. See `protocol.md`, section 4.3. The default is more than 50 seconds. Thus rule 10 needs no decision of the owner. |
| Q6 | Does the Open WebUI backend send `GET api/v1/terminals/templates/{id}/instance` to warren before a request of path A, B, or C? The question is for a call that no client of Open WebUI asked for. | `protocol.md`, section 4.6, records no such call. A call in the path of each request must get an answer with no delay (`protocol.md`, section 9.4, item 1). | The log of warren in the time of E10 (path A), E20 (path B), and E30 (path C). E54 shows the reply of the route. The source read of open item O1 gives the calls of the browser. Answered on 2026-12-04 from the source code of Open WebUI 0.13.4 (`routers/templates.py:148-166`, `utils/terminals.py:147`, `:168`, `:341`, `src/lib/components/chat/MessageInput/TerminalMenu.svelte:73-83`, `:244-245`, `:277`, `TerminalItemMenu.svelte:18-38`): no. The browser calls the route only when a manager opens the menu of a terminal. See `protocol.md`, section 4.6. E10, E20, and E30 confirm it at run time. They confirmed it on 2026-12-25. |
| Q7 | Four facts about the template calls of `protocol.md`, section 4.6. (a) The JSON type of `cpu_limit` in the request: text or number. (b) If the `PATCH` body has all `data` fields or only the changed fields. (c) The status values for which the user interface shows the `detail` text of the orchestrator. (d) The text form of the template ID that Open WebUI makes: the case of the letters, and the hyphens. | Specification 06 needs these facts (its open item O2). The test cannot show them: the test program makes its own request bodies and has no browser. | A read of the source code of Open WebUI 0.13.4 (`routers/templates.py`, `UserTerminalsModal.svelte`). `CONTRIBUTING.md`, section 1, permits this source. Answered on 2026-12-04 from the source code of Open WebUI 0.13.4 (`UserTerminalsModal.svelte:4`, `:80`, `:206-239`, `src/lib/apis/terminal/index.ts:851-864`, `routers/templates.py:25-28`, `:82-106`, `utils/terminals.py:61-69`, `package.json:165`). (a) A JSON string, or null. (b) All eight fields, with null for an empty field. (c) Each status that is not from 200 to 299, when `detail` is a JSON string. (d) Lower-case hexadecimal digits in groups of 8, 4, 4, 4, and 12, with hyphens. See `protocol.md`, section 4.6.1. |
| Q8 | Which close code and which text does the Open WebUI backend send to its client, when warren closes a WebSocket with the code 1012 and a text? | Specification 04 uses the code 1012 and a text as the notice before a stop (its section 3.7 and its open item O3). `protocol.md`, section 4.2.1, records a change only for the codes 1005, 1006, and 1015. | E24, for two routes with a first message and for the browser view route. The warren of this time already sends this close code when it stops. Answered in part on 2026-12-04 from the source code of Open WebUI 0.13.4 (`routers/terminals.py:196-206`, `:718-729`): the code 1012 goes to the client, and the text of warren does not. See `protocol.md`, sections 4.2.1 and 4.2.2. Rule 11 applies: open item O16. Not answered: the text that Starlette sends for a close with no text. E24 measures it. Answered on 2026-12-25 by E24: the code 1012 with an empty text. |

Q6 has no part for the texts of the user interface. `protocol.md`, section 4.6, already has that fact: the user interface shows each `status` value that is not `running` as "Stopped".
The route `GET api/v1/terminals/status` gives the limits (E6). It is not the route of Q6.

### 3.1 Facts of the public documentation

The public documentation gives a part of the answers. The pages are below `docs.openwebui.com`. The first read was on 2026-11-28, and the last read was on 2026-12-04.

| No. | Fact | Page |
|---|---|---|
| P1 | A new terminal is private until a person shares it. An administrator can also make it public. A share is for use only. | `/features/open-terminal/terminals/orchestration/creating-terminals` |
| P2 | A user with the Read permission on the connection sees and uses only the terminals that a person shared with that user. | Same page |
| P3 | A user with the Write permission makes and manages terminals, and sees each terminal on the server. | Same page |
| P4 | A person with the Write permission can open the system data and the files of each instance that operates on the connection. | Same page |
| P5 | Open WebUI lists a terminal of an orchestrator connection for a user only after a share, or when the user has the Write permission. | `/features/open-terminal/setup/connecting` |
| P6 | The example of the connection variable has `id`, `server_type` = `orchestrator`, and `config.access_grants` with one Read grant for all users (`principal_id` = `*`). | `/features/open-terminal/terminals/` |
| P7 | For a connection that comes from the variable, the page tells the administrator to open the connection and to save it one time. Open WebUI then finds that it is an orchestrator. | Same page |
| P8 | `config.chat_uploads` decides where a file of the chat input goes. Without the key, the file goes to Open WebUI. With `filesystem`, Open WebUI writes the file into the working directory of the terminal. | `/reference/env-configuration` |
| P9 | A model that comes from a connection and has no saved entry is only for administrators. The default of `BYPASS_MODEL_ACCESS_CONTROL` is false. | `/features/workspace/models`, `/reference/env-configuration` |
| P10 | The defaults of `ENABLE_TITLE_GENERATION`, `ENABLE_TAGS_GENERATION`, and `ENABLE_FOLLOW_UP_GENERATION` are true. The default of `DEFAULT_USER_ROLE` is `pending`. | `/reference/env-configuration` |
| P11 | The backend does a tool call only for a completion request that has a chat ID, the ID of an assistant message, and `stream` = true. The result goes into the chat record, and the HTTP body is empty. The request must have the ID of the terminal. | `/reference/server-side-tool-calling` |
| P12 | The tool `run_command` returns before the command ends, unless the call has a `wait` value. | `/features/open-terminal/setup/connecting` |
| P13 | The first account of a new installation gets the role of the administrator. That sign-up turns the public sign-up off. A pending account gets a refusal for each API request and for the WebSocket handshake. | `/features/authentication-access/rbac/roles` |
| P14 | The default of `AIOHTTP_CLIENT_TIMEOUT_TOOL_SERVER` is the value of `AIOHTTP_CLIENT_TIMEOUT`. The default of `AIOHTTP_CLIENT_TIMEOUT` is no limit. | `/reference/env-configuration` |
| P15 | The page calls three names of `protocol.md` the older names of new names. They are `TERMINAL_SERVER_CONNECTIONS` (new: `MACHINE_CONNECTIONS`), `AIOHTTP_CLIENT_TIMEOUT_TERMINAL` (new: `AIOHTTP_CLIENT_TIMEOUT_MACHINE`), and `TERMINAL_PROXY_HEADERS` (new: `MACHINE_PROXY_HEADERS`). The page gives no version for the change. | Same page |
| P16 | The API examples use the route `GET /api/v1/machines/` for the terminal list, and the request field `machine_id` for the terminal of a chat turn. | `/reference/server-side-tool-calling` |
| P17 | Open WebUI reads a variable with the mark "ConfigVar" from the environment only at the first start with a new database. After that, the stored value applies. The connection variable, `OPENAI_API_BASE_URLS`, and `ENABLE_OLLAMA_API` have this mark. The default of `ENABLE_OLLAMA_API` is true. | `/reference/env-configuration` |
| P18 | The registry `ghcr.io/open-webui/open-webui` has four image tags for each version: `vX.Y.Z`, `vX.Y.Z-slim`, `vX.Y.Z-cuda`, and `vX.Y.Z-ollama`. The slim image has approximately 197 MB, and the standard image has 1.62 GB. The slim image downloads no model. | `/getting-started/quick-start` |
| P19 | With the default embedding engine, the standard image connects to Hugging Face at each start. `OFFLINE_MODE` = true stops this connection and the version check. | `/reference/env-configuration` |
| P20 | The image tag `agents` of Open Terminal has the agent programs Codex and Claude Code. A person must sign in to an agent program before it operates. An agent is in the model list only after it reports its models. An agent conversation needs a saved chat. | `/features/open-terminal/agents` |
| P21 | The variable `OPEN_TERMINAL_ACP_AGENTS` of Open Terminal registers one more agent. Its value is a JSON object with an ID, a name, and a command. The command must start an agent that uses ACP version 1 on standard input and output. The models of such an agent have the form `acp-{id}/{model}`. | Same page |
| P22 | The terminal menu of a user has the operations Restart, Stop, and Start for each terminal. The instance list of a manager shows each instance as running or stopped. | `/features/open-terminal/terminals/orchestration/creating-terminals` |
| P23 | The Open WebUI container listens on port 8080, unless the variable `PORT` has a different value. The route `GET /health` needs no authentication. It replies with the status 200 when the web server answers. | `/getting-started/quick-start`, `/reference/monitoring` |

Source check of 2026-12-04 for version 0.13.4 (open item O1). The facts and the lines are in `protocol.md`.

| No. | Result for 0.13.4 | `protocol.md` |
|---|---|---|
| P1 | Partly false. A share is for use only (read grants). A share for all users is not possible: Open WebUI refuses `principal_id` = `*` with the status 400. | Section 10.4 |
| P2, P3, P5 | True. | Section 3.3 |
| P6 | The source reads each field of the example from the variable with no change. | Section 3 |
| P7 | Not necessary when the variable has `server_type`. Open WebUI decides the type only from the stored field. | Section 3.1 |
| P8 | True. With `filesystem`, the browser writes the file through path A. | Sections 3 and 10.8 |
| P9 | True. | Section 10.5 |
| P10 | True. | Section 3.4 |
| P11 | The field of the terminal is `terminal_id`. The background task needs `session_id` and `chat_id`. For a new turn, the request has `id` and `user_message`, and not `assistant_message_id`. | Section 10.6 |
| P13 | True for the three statements. | Section 10.1 |
| P14 | True. | Section 4.3 |
| P15, P16 | The names are not in 0.13.4. | Section 10 |
| P17 | True for the connection variable and the model variables. | Sections 3 and 3.4 |
| P21 | `acp-{id}/{model}` is the name of the model. The model ID is `agent:<terminal ID>:acp-{id}:{model}`. | Section 4.7 |
| P22 | True only for a user with the Write permission. The menu of a user with only the Read permission has no Restart, Stop, or Start. | Section 4.6.1 |
| P23 | True. `GET /ready` is a stricter alternative. | Section 10.10 |

P2 and P5 show that a user with only the Read permission does not see a warren policy until an administrator shares it.
The documentation does not say if a person can share a terminal that Open WebUI did not make. Test cases E3, E4, and E8 must show this first.

These pages describe the current version of Open WebUI, and not version 0.13.4. The test and the source read of open item O1 must confirm each fact for 0.13.4.
The documentation uses the word "machine" for a terminal, and the names `MACHINE_CONNECTIONS` and `AIOHTTP_CLIENT_TIMEOUT_MACHINE`. `protocol.md` has the names `TERMINAL_SERVER_CONNECTIONS` and `AIOHTTP_CLIENT_TIMEOUT_TERMINAL` for version 0.13.4.
The documentation calls the names of `protocol.md` the older names (P15). Thus the configuration of section 4.2 uses names that the documentation also has.
The documentation also has new names for a route and for a request field that the test program uses (P16). Refer to open item O4.

### 3.2 Rules for the answers

1. Record each answer in `protocol.md` with the source file and the line, or with the test case that shows it.
2. Record the answers to Q7 in `protocol.md`, section 4.6. Do this before the work of specification 06 starts.
3. For Q4, also record the source lines that make the upgrade request of each route type (`protocol.md`, sections 4.2.1, 4.2.2, and 4.7). A test that passes shows the headers of one configuration only.
4. Q1 and Q2 have a stop condition. It is true when one of these three results occurs:
   - Result 1: Open WebUI does not accept a share of E4.
   - Result 2: after the shares of E4, the terminal list of `alice` or of `bob` in E8 does not have each terminal of section 4.5.
   - Result 3: Open WebUI refuses the request of `alice` in E10 because of her access, and warren gets no request.
5. Each of the three results has the same meaning: a user with only the Read permission on the connection cannot get a policy of warren. The answer to Q1 is a record of the lists of E3 and E8. That answer does not change the stop condition.
6. This work changes no authentication rule and no header rule of warren. An example is the `Origin` rule of Q4.
7. If a rule of warren refuses a correct request of Open WebUI, do not change the rule. Record the fact in `protocol.md`. Stop the work. Tell the owner. Such a change moves a trust boundary (`CONTRIBUTING.md`, section 7).
8. If the stop condition of rule 4 is true, do these steps:
   - Record the results of E3, E4, E8, and E10 in `protocol.md`.
   - Stop the test program after the case that shows the result. Each subsequent case prints `FAIL` with that cause.
   - Tell the owner.
   - Do not give the Write permission on the connection to a test user. With that permission a person can open the files of each instance (P4).
9. With a true stop condition, acceptance items 1 and 2 of section 10 are not met. A user then gets a terminal only through the templates of specification 06. The work of specification 06 can start, because `protocol.md` then has the answers to Q1, Q2, and Q7. Open item O10 applies.
10. For Q5, record the default of the documentation (P14) and the source line of version 0.13.4. If the default of version 0.13.4 is less than 50 seconds, tell the owner. The value `startTimeout` of warren then needs a decision.
11. For Q8, record the code and the text of each WebSocket of E24 in `protocol.md`, section 4.2. If a code is not 1012, or a text is absent, tell the owner. The notice of specification 04 then needs a decision (its open item O3).

## 4. Test environment

### 4.1 Parts

| Part | Source | Notes |
|---|---|---|
| Cluster | `test/cluster/setup.sh` | The kind cluster `warren-dev` with Calico. No change. |
| Warren | A build from the repository | The script installs it with the chart of specification 02 (`deploy/helm/warren`) and the file `test/e2e/values.yaml`. The release has the name `warren` in the namespace `warren-system`. Refer to section 4.6. |
| Open WebUI | The image `ghcr.io/open-webui/open-webui:v0.13.4-slim`, with its digest (P18) | One pod in the namespace `openwebui`, with the label `app: open-webui`. The database is a file in an `emptyDir` volume. The container listens on port 8080 (P23). The Service `open-webui` of the type `NodePort` lets the test program connect. Refer to "The address of Open WebUI" below. |
| Model server | `test/e2e/model.py`, in the image `docker.io/library/python:3.13-alpine`, with its digest | One pod in the namespace `openwebui`, with the label `app: e2e-model`. A small HTTP server with the OpenAI chat completion API. Refer to section 4.3. |

The test has one method to install warren: the chart. Thus this work needs the chart and the image build of specification 02. Refer to open item O5.

The Open WebUI image:

- The test uses the slim image. The test has no local model, and `config.chat_uploads` is `filesystem`. Thus the test needs no function that only the standard image has (P18).
- The node pulls the Open WebUI image and the Python image from their registries. The script does not load them.
- The database is new at each start of the pod. Thus Open WebUI reads each variable of section 4.2 from the environment (P17).

The address of Open WebUI:

- The Service `open-webui` has the port 8080 and the node port 30300 (section 6).
- The base URL of Open WebUI for the test is `http://<address of the node>:30300`.
- The test program gets the address of the node with `docker inspect`, as `test/cluster/lifecycle.py` does.
- The test does not use the node ports 30080 and 30090. They belong to the Service `warren-test` of the cluster checks (specification 02, section 7.3).

The version of Open WebUI:

- The test uses one version of Open WebUI: the version of this image.
- That version is the minimum version that the documents of warren give (`protocol.md`, section 9.5, decision 1, and `feature-parity.md`, section 17).
- When a person approves an update of the image, the minimum version in the documents moves with it (section 6).
- The cause is the rule of `protocol.md`, section 9.5: warren implements only the current protocol.
- Open item O12 applies.

### 4.2 Configuration of Open WebUI

One method makes the connection: the variable `TERMINAL_SERVER_CONNECTIONS` (`protocol.md`, section 3). The account `admin` does not make it.
The variable has one connection with these fields:

| Field | Value | Cause |
|---|---|---|
| `id` | `warren` | The default is empty (`protocol.md`, section 3). The terminal ID of E2 has this text. |
| `name` | `Warren` | The name that the user sees. |
| `enabled` | `true` | |
| `url` | `http://warren.warren-system.svc:8080` | The Service of the release `warren`. |
| `key` | The connection key of the run (section 4.7) | |
| `auth_type` | `bearer` | |
| `server_type` | `orchestrator` | The "verify" operation only reports the type. The administrator interface stores it (`protocol.md`, section 3.1), and the test has no browser. The public example sets the field (P6). Version 0.13.4 reads the field from the variable with no change, and decides the type only from the stored field (open item O1, fact 1, `protocol.md`, section 3.1). The save of P7 is not necessary. |
| `config.access_grants` | One grant: `principal_type` = `user`, `principal_id` = `*`, `permission` = `read` | Each user gets the Read permission on the connection (P2, P6). No account gets the Write permission (P4). |
| `config.chat_uploads` | `filesystem` | Case E32 needs it (P8). |

The value of the variable has the connection key. Thus it comes from a Secret (section 4.7).
The test changes the connection only in case E61. It uses the configuration routes of the administrator for that (open item O1).
A change of the variable has no effect after the first start (P17). A new start of the pod deletes the database, with the accounts and the shares.

Other variables of the Open WebUI pod:

| Variable | Value | Cause |
|---|---|---|
| `ENABLE_TOOL_SERVERS` | `true` | `protocol.md`, section 3. `ENABLE_PLUGINS` must also stay true, which is its default. |
| `OPENAI_API_BASE_URLS` | `http://model.openwebui.svc:8080/v1` | The model server. |
| `OPENAI_API_KEYS` | `e2e` | The model server ignores the key. |
| `ENABLE_OLLAMA_API` | `false` | The test has no second source of models. |
| `DEFAULT_USER_ROLE` | `user` | The default is `pending` (P10). A pending account cannot use a terminal. |
| `ENABLE_TITLE_GENERATION`, `ENABLE_TAGS_GENERATION`, `ENABLE_FOLLOW_UP_GENERATION` | `false` | These tasks send requests to the model that are not a part of a case (P10). |
| `OFFLINE_MODE` | `true` | Open WebUI then does no version check and no model download (P19). The run needs no service outside the cluster after the image pull. |

Do not set `BYPASS_MODEL_ACCESS_CONTROL`. Case E14 needs the model access check of Open WebUI.
Do not set a variable whose name starts with `AIOHTTP_CLIENT_TIMEOUT`. Case E31 uses the defaults of Open WebUI (Q5).
The names of these variables come from the page `/reference/env-configuration` (read on 2026-12-04). Refer to open item O2.
The source of version 0.13.4 confirms each name and each default (`protocol.md`, section 3.4).
Do not set `BYPASS_ADMIN_ACCESS_CONTROL` to false. With the connection of this section, `admin` then has no Write permission, and cannot share or manage terminals (`protocol.md`, section 3.3).

Access to the model: a model from a connection is only for administrators (P9). Before case E14, `admin` makes the model `e2e` public with the model route of open item O1. The model `e2e-private` stays private.

The NetworkPolicy of the chart permits connections to port 8080 of warren only from the Open WebUI pod (section 4.6). Case E7 shows it.

### 4.3 Model server

The model server makes the tool path (path C) deterministic.

- It listens on port 8080. It has the routes `GET /v1/models` and `POST /v1/chat/completions`.
- It has two models with the names `e2e` and `e2e-private`. The two models have the same behaviour.
- The content of a message is a text, or a list of parts. For a list, the model server joins the text parts.
- Rule 1: the last message of a request is a user message, and its text is a JSON object with the key `tool`. The model server replies with one tool call. The tool name is the value of `tool`. The arguments are the value of `arguments`.
- If the `tools` list of the request does not have that name, the model server replies with the text `e2e-no-such-tool`.
- Rule 2: the last message is a user message, and its text is not such an object. The model server replies with the text `e2e-plain`. Thus a task request, or a message that has the path of a file, causes no failure.
- Rule 3: the last message is a tool result. The model server replies with the text of the result.
- It supports the stream form and the plain form of the reply.
- It writes each request to its log as one JSON line, with the model, the messages, and the `tools` list. The test reads the log to see the tool list and the system prompt that Open WebUI sent.

### 4.4 Users

The test makes three accounts with the public sign-up and administrator routes of Open WebUI:

| Account | Role | Use |
|---|---|---|
| `admin` | Administrator | The first account. Shares the terminals, makes the model `e2e` public, and sends the instance operations. Opens the instance of `alice` as a manager (E70). |
| `alice` | User | Uses the terminals. Her user ID is in the `users` list of the policy `tuned`. |
| `bob` | User | Shows the separation from `alice`. |

- The test makes `admin` first, with the public sign-up route. The first account gets the role of the administrator, and that sign-up turns the public sign-up off (P13).
- `admin` makes `alice` and `bob` with the role `user`, with the administrator route. The test does not turn the public sign-up on.
- The default role of the administrator route is `pending`. Thus the request must have `role` = `user`. `DEFAULT_USER_ROLE` has no effect on that route (`protocol.md`, section 10.1).
- The source of version 0.13.4 confirms the two facts of P13 (open item O1, fact 2).
- Each email has a dot in its domain, and each password has a maximum of 72 bytes (`protocol.md`, section 10.1).
- The ID of an account is a value that Open WebUI makes at the sign-up. It is not the name of the account. The test reads each ID from the reply of Open WebUI.
- Only `admin` manages terminals. `alice` and `bob` have only the Read permission on the connection.

`protocol.md`, section 10, has the routes that the test uses (2026-12-04).

### 4.5 Policies

The test has its own policy file, `test/e2e/policies.yaml`. It does not use the policy file of the cluster checks, which has short times and a literal user ID.

| Policy | Scope | Other keys | Cases |
|---|---|---|---|
| `personal` | `user` | None | Most cases |
| `by-chat` | `chat` | None | E12 |
| `team` | `shared` | None | E13 |
| `by-model` | `model` | None | E14 |
| `tuned` | `user` | `users`: one item, the Open WebUI user ID of `alice` | E19, E15, E22 |
| `short-idle` | `user` | `idleTimeout: 45s` | E60 only |
| `spare` | `user` | None | E5 only |
| `agent` | `user` | `env`: the variable `OPEN_TERMINAL_ACP_AGENTS` with the value of section 5.5 | E40 only |

- In the file of the repository, the `users` list of `tuned` has the text `E2E_ALICE_ID`. The script puts the real ID in its place (section 4.7).
- No policy has a `retention` key. Thus warren deletes no volume because of a time (`policies.md`, section 7).
- The policies `personal`, `tuned`, `short-idle`, `spare`, `agent`, and `team` have persistent storage, which is the default of their scopes (`policies.md`, section 5).
- The policy `agent` is a part of option (a) of open item O11.
- The file `test/cluster/policies.yaml` of specification 02 is only for the cluster checks. This test does not read it and does not change it.
- The work of specification 04 adds the policy `short-life` to this file for case E62 (section 5.7). It has the scope `user` and the key `maxLifetime: 2m`.
- The work of specification 06 adds the key `templates` to this file (specification 06, section 10.2). It has `enabled: true`, `limits: {cpu: 1, memory: 1Gi, storage: 1Gi}`, and the sandbox image of the test in `allowedImages`. Cases E6 and E80 to E86 need it. Warren reads `templates.enabled` only at its start (specification 06, section 4.1).
- Only `short-idle` has an idle time that is shorter than the run. No other case uses that policy.
- No other case uses `spare`. Thus the calls of E5 cannot change a terminal that a different case needs.
- A specification that adds a case with a new policy adds that policy to this file.

### 4.6 Configuration of warren

The file `test/e2e/values.yaml` has these values of the chart (specification 02, section 4.2). All other values have the default of the chart.

| Value | Content | Cause |
|---|---|---|
| `image.repository`, `image.tag` | `warren`, `dev` | The image that the script builds and loads into the node. |
| `existingPolicyConfigMap` | `warren-e2e-policies` | The policy file of section 4.5. |
| `connectionKey.existingSecret.name` | `warren-key` | The connection key of the run. |
| `openWebUI.namespaceSelector` | `matchLabels`: `kubernetes.io/metadata.name: openwebui` | The NetworkPolicy of specification 02, section 4.7. Kubernetes sets this label on each namespace. |
| `openWebUI.podSelector` | `matchLabels`: `app: open-webui` | The model server is in the same namespace. It must not connect to warren (E7). |
| `limits.idleTimeout` | `2h` | Longer than the full run. Only the policy `short-idle` stops a sandbox because of the idle time. |
| `limits.maxSandboxesPerUser` | `10` | `alice` has a maximum of 7 sandboxes at one time, 8 with the policy `short-life`, and one more with the user template of cases E80 to E86 (specification 06, section 10.2). The default of the binary is 5. |
| `templates.rbac` | `true` | The policy file of section 4.5 turns the user templates on. The chart cannot read the ConfigMap `warren-e2e-policies`, thus this value gives the permission for `configmaps` (specification 02, section 4.9). |

`networkPolicy.enabled` stays `true`, which is the default of the chart.

### 4.7 Sequence of the installation

The script `test/e2e/run.sh` does these steps. It uses `kubectl` and `helm` as `test/cluster/run.sh` does.
Each `kubectl` command runs in the node container. Helm runs on the host.
The script writes a kubeconfig file for Helm with the method of specification 02, section 7.3.

1. It builds the image `warren:dev`. It loads that image and the Open Terminal images into the node, as `test/cluster/run.sh` does. It pulls the Open Terminal image with its tag and its digest, and gives it the tag that the default of `--sandbox-image` uses. If the tag moves, the test still uses the code of the recorded version.
2. It removes the state of an earlier run. It removes the release `warren`, all pods, all PersistentVolumeClaims, and the ConfigMaps with the label `warren.coderpunch.io/kind=template` of the namespace `warren-sandboxes`, and the namespace `openwebui`. It waits until they are gone. `helm uninstall` does not delete the ConfigMaps of the user templates (specification 02, section 4.3). It also removes the Service `warren-test` and the ConfigMap `warren-test-policies` of the cluster checks (`test/cluster/run.sh`). The Service `warren-test` publishes the ports of each release `warren` on node ports, thus it is a path to warren that does not come from Open WebUI.
3. It makes the namespace `warren-system` if it is absent. It makes a new connection key with `openssl rand -hex 32`. It writes the Secret `warren-key` (key `key`) in that namespace with `kubectl apply`.
4. It makes the namespace `openwebui`. It makes the Secret `e2e-connections` there, with the value of `TERMINAL_SERVER_CONNECTIONS` (section 4.2).
5. It makes the ConfigMap `e2e-model` in the namespace `openwebui` from the file `test/e2e/model.py`.
6. It applies `test/e2e/manifests.yaml`. It waits until the Open WebUI pod and the model server pod are ready.
7. It runs `openwebui.py accounts`. This command makes the three accounts and prints their user IDs.
8. It puts the ID of `alice` in the place of `E2E_ALICE_ID` in a copy of `policies.yaml`. It writes the ConfigMap `warren-e2e-policies` (key `policies.yaml`) in the namespace `warren-system` from the copy, with `kubectl apply`.
9. It installs the release `warren` with the chart and `test/e2e/values.yaml`. It waits until warren is ready.
10. It runs `openwebui.py cases`. It writes the output to the file `test/e2e/e2e.out`.
11. It ends with the status 0 only when the output has no `FAIL` line and the test program ends with the status 0.

Notes:

- On a new cluster, step 2 removes nothing. Step 3 makes the namespace `warren-system`: `test/cluster/setup.sh` does not make it.
- Step 2 does not remove the Secret `warren-key` and the ConfigMap `warren-e2e-policies`. They stay from an earlier run.
- The workflow `e2e.yml` runs the cluster checks first (section 7). They apply `key.yaml`, which makes the Secret `warren-key` with the fixed key of the cluster checks (specification 02, section 7.3).
- Thus steps 3 and 8 use `kubectl apply`, and not `kubectl create`. An object of an earlier run, or of the cluster checks, gets the new content.
- To write an object with `kubectl apply`, the script makes the manifest with `kubectl create --dry-run=client -o yaml`. It gives the output to `kubectl apply -f -`.
- Step 9 comes after step 3. Thus the new warren pod reads the key of step 3, which is also the key in the Secret `e2e-connections`.
- Step 9 comes after step 7. Thus warren reads the real ID of `alice` at its start, and the test does not wait for a reload of the policy file.
- Open WebUI can start before warren. It does not call an orchestrator connection at its start (`protocol.md`, section 3.2).
- The repository has no fixed connection key for this test. The keys of the run are in the two Secrets and in the environment of the test program. Case E61 makes the second key of the run.
- Exception: case E7 gives the key to one command in the model server pod. That pod is not Open WebUI and not warren (`CONTRIBUTING.md`, section 7). The case shows that the NetworkPolicy stops a pod that has the key.
- The cluster and the keys do not stay after a run of the workflow: the runner goes away.

## 5. Test cases

Each case prints one line that starts with `PASS` or `FAIL`, as the cluster checks do.
"The log" is the audit log of warren (`"log":"audit"`).

Terms for all cases:

- "The client" is the test program. It is in the place of the browser, and it is the client of Open WebUI.
- "The Open WebUI backend" is the server of Open WebUI. It is the only client of warren.
- A close code that a case gets is the code that the Open WebUI backend sends to the client.
- The test cannot show what the browser client does after a close code. `protocol.md`, section 4.2.3, has those rules from the source code (open item O13).

Rules for all cases:

- The test program sends its HTTP requests and its WebSockets only to Open WebUI. The base URL is in section 4.1.
- It reads the state of the cluster with `kubectl`, as the cluster checks do. Each `kubectl` command runs in the node container.
- The exceptions to the first rule are these. Cases E7 and E61 each send one request from a pod with `kubectl exec`. The test reads the metrics of warren with the command of the metrics rule below.
- The test program does not follow a redirect.
- The test reads the log with `kubectl logs` from the warren pod. It reads the log of the model server in the same way.
- Case E24 starts warren again, and the log of the old pod goes away. Before that, the test saves the log to the file `test/e2e/warren-before-restart.log`. A case after E24 reads only records of its own time.
- The test counts pods with `kubectl get pods` in the namespace `warren-sandboxes`.
- A pod count of a case is the number of pods that have the template and the context of the case, and no deletion time. The test finds them by the labels and the annotations of warren, as `test/cluster/storage.py` does.
- A sandbox keeps the name of its pod and of its volume for one context (`policies.md`, section 12). Thus "a new pod" and "a new volume" mean an object with a different UID.
- "No pod starts" means: 10 seconds after the reply, no such pod exists.
- The metrics rule: the test reads the metrics of warren with the command `kubectl get --raw /api/v1/namespaces/warren-system/pods/<name of the warren pod>:9090/proxy/metrics`.
- The API server of the cluster sends that request to port 9090 of the warren pod. The command needs no listener, no local port, and no background process.
- The kind cluster has one node. Thus the API server is on the node of the warren pod, and its connection comes from that node.
- The NetworkPolicy of warren does not stop a connection from the node of the warren pod (specification 02, section 4.7). The probes of the kubelet use the same path.
- The test does not use `kubectl port-forward`. That command listens in the node container, and the test program on the host cannot connect to it.
- The test program sets the `Origin` header on each WebSocket that it opens. The value is the base URL of Open WebUI that the test uses. A browser always sends this header.
- A record in the log for a request that warren refused before it found the sandbox has no `user` field. The test finds that record by its path and its time.
- To stop a sandbox as a preparation for a case, `admin` sends the stop operation for the instance through Open WebUI. This is the operation of E51. The test then waits until the pod is gone.
- A case prints `SKIP` only for a condition that its row names. A `SKIP` line gives the cause.
- The program does the cases in the sequence of section 5.8. A case that cannot start because an earlier case failed prints `FAIL` with that cause.
- The number of a case is a name. It does not give the sequence.

Rule for a result that has the word "Record":

1. Such a result is a fact that the documents do not give for version 0.13.4. Where the documents predict a value, the row gives it.
2. The first complete run gives the real value. Write it into `protocol.md`.
3. Then write the value into the row of this document, and into the table `EXPECTED` at the top of `openwebui.py`.
4. Do steps 2 and 3 before `e2e.yml` goes to the default branch.
5. From that time, the case prints `FAIL` when the value is different. Thus a nightly run finds a change of Open WebUI.
6. Before step 3, a value that is different from the prediction is a new fact, and not a failure. The stop condition of section 3.2 is the only exception.

The first complete run was on 2026-12-25. The rows below give its values with the words "Value of 2026-12-25". One value is different from the prediction: the `Location` value of E18.
The close code of E23 has no value, because only a slow start gives it. The program prints that code and does not compare it. Do steps 2 and 3 for it after the first run with a slow start.

### 5.1 Connection and templates (path F)

| Case | Steps | Expected result |
|---|---|---|
| E1 | `admin` calls the "verify" operation for the connection. | Open WebUI reports the type `orchestrator`. The log has `GET /api/v1/terminals/templates` with the status 200. The connection has its type from the variable (section 4.2), and not from this call. |
| E2 | `admin` gets the terminal list. | The list has one terminal for each policy of section 4.5. Each ID has the form `template:warren:{template_id}`. |
| E3 | `alice` gets the terminal list before E4. She has the Read permission on the connection, and no person shared a terminal with her. | Status 200. Record the list. Answers Q1 for the state before a share. The documentation predicts a list with no terminal (P5). Value of 2026-12-25: an empty list. |
| E4 | `admin` shares each terminal with `alice` and with `bob`. The share is the use-only access grant of one terminal (P1), with the route of open item O1. Each grant is `{"principal_type": "user", "principal_id": "<user ID>", "permission": "read"}` (`protocol.md`, section 10.4). `admin` does not change the connection. | Open WebUI accepts each share with a status from 200 to 299. Record if a call for the share comes to warren (the log), and its status. The source predicts one call for each share: `GET /api/v1/terminals/templates/{id}` with the status 200, and no write call (`protocol.md`, section 10.4). Answers Q2. The cases below need this access. A refusal is result 1 of the stop condition (section 3.2). Value of 2026-12-25: one `GET` with the status 200 for each share, and no write call. |
| E5 | `admin` sends the change call and the delete call for the terminal `spare` through Open WebUI. | If a call comes to warren, the log has it with the status 403. The source predicts for each call: `GET /api/v1/terminals/templates/spare` with the status 200, then the `PATCH` or the `DELETE` with the status 403. Open WebUI then replies with the status 403 and `{"detail": <text of warren>}` (`protocol.md`, section 9.5). After the two calls, the terminal list of `admin` has `spare`. Record the status and the body that Open WebUI replies, and if the body has the `detail` text of warren. If no call comes to warren, record that fact. Answers Q3 for `PATCH` and `DELETE`. Value of 2026-12-25: the calls and the replies are as predicted, and the body has the `detail` text of warren. |
| E6 | `admin` gets the limits of the server. | The reply has `network_profiles` with `internet` and `none`, and not `custom`. The policy file of the test has the key `templates` (specification 06, section 5.1). |
| E7 | The test runs a command in the pod of the model server with `kubectl exec`. The command sends `GET /api/v1/terminals/templates` to the `url` of the connection, with the correct connection key and a limit of 5 seconds. | The command gets no connection in 5 seconds. The log has no record for the request. Thus a pod that is not Open WebUI cannot use the key. E1 shows that the Open WebUI pod can connect. |
| E8 | `alice` gets the terminal list after E4. Then `bob` gets it. | Each list has each terminal of section 4.5. Answers Q1 for the state after a share, and Q2. If a list does not have them, this is result 2 of the stop condition. Rule 8 of section 3.2 applies, and the program stops after this case. |
| E9 | `admin` sends the make call for a new terminal through Open WebUI. Then `admin` sends the change call for the ID of that terminal. | The case is for a configuration in which templates are read-only (refer to the text below this table). If the make call comes to warren, the log has `POST /api/v1/terminals/templates` with the status 403. The terminal list of `admin` has no new terminal. For the change call, the source predicts that only `GET /api/v1/terminals/templates/{id}` comes to warren, with the status 404: warren does not know the ID (`internal/api/api.go`, `serveTemplate`). The `PATCH` does not come to warren (`protocol.md`, section 4.6). The source predicts 403 with the `detail` of warren for the make call, and 404 with "Template not found" for the change call. Record the status and the body that Open WebUI replies. In such a configuration, the case answers Q3 for `POST`. |

Case E5 is permanent: `PATCH` and `DELETE` for a file policy get the status 403 in each configuration of warren.
Case E9 applies only to a configuration in which templates are read-only. Since the work of specification 06, the configuration of this test is not such a configuration. Thus E9 is not in the test program and not in the sequence of section 5.8.

Two subsequent specifications change the cases of this section:

- After the work of specification 04, the `data` of each template has the two fields of that specification, section 3.6. Cases E2, E3, and E10 then show if Open WebUI operates with these fields (specification 04, open item O5). That work records the result in `protocol.md`, section 4.6.
- The work of specification 06 puts the function for user templates on in this test (specification 06, sections 8 and 10.2). Case E6 expects `internet` and `none`, and not `custom`. That work removed case E9, and it added cases E80 to E86 after E5 in step 8 of section 5.8. Specification 06, section 10.2, has the rows of these cases.

### 5.2 HTTP proxy (path A)

| Case | Steps | Expected result |
|---|---|---|
| E10 | `alice` sends `GET files/cwd` to the terminal `personal`. | Status 200. The log has the user ID of `alice`, the template `personal`, and the context `user:<id of alice>`. One pod exists. Record if the log has `GET /api/v1/terminals/templates/personal/instance` in the time of this case. Answers Q6 for path A. A refusal of Open WebUI because of the access of `alice` is result 3 of the stop condition (section 3.2). Value of 2026-12-25: the log does not have the call. |
| E11 | `alice` writes a file. `bob` reads the same path in the same terminal. | `bob` gets a "not found" reply. Two pods exist. |
| E12 | `alice` uses the terminal `by-chat` with a saved chat, then with a temporary chat. | The saved chat gets the status 200. The temporary chat gets the status 409 from Open WebUI. |
| E13 | `alice` and `bob` use the terminal `team`. | The two users see the same file. One pod exists, with the context `default`. |
| E14 | `alice` sends `GET files/cwd` to the terminal `by-model` with the model ID `e2e`. Then she sends it with the model ID `e2e-private`. | First request: status 200. The log has the context `model:e2e`, and one pod exists for it. Second request: Open WebUI refuses it, because `alice` has no access to that model (`protocol.md`, section 6.1). Record the status. The source predicts 403 with "Model access denied" (`protocol.md`, section 10.7). The log has no record with the context `model:e2e-private`, and no pod starts. Value of 2026-12-25: 403 with "Model access denied". |
| E15 | `bob` sends `GET files/cwd` to the terminal `tuned`, after E19. | Status 403 with the text of warren: "The policy of this terminal does not permit this user". The log has a record with that text in `detail`. No pod starts for `bob`. |
| E16 | `alice` reads the file of E11 in the terminal `personal` with a path A request. The query of the request has `user_id=<id of bob>`. | Status 200. The content is the content that `alice` wrote in E11. The log has the user ID of `alice` and the context `user:<id of alice>`. The pod of `bob` has the same UID as before, and no new pod exists. Thus the parameter does not select the user. |
| E17 | `alice` uploads a file of 64 MiB to the terminal `personal` and downloads it. The test sends and reads the file with a limited speed: each of the two transfers takes a minimum of 10 seconds. The test reads the metric `process_resident_memory_bytes` of warren before the upload, each second in each transfer, and directly after each transfer. | The SHA-256 value of the download is the value of the upload. The test has 3 values of the metric or more from the time of each transfer, and the value directly after each transfer. The maximum value of the metric is less than the first value plus 32 MiB. Thus warren does not keep the file in memory. |
| E18 | `alice` writes the HTTP server of the text below this table into the sandbox of `personal` and starts it. She gets the pages `/a`, `/b`, and `/c` through `proxy/{port}/`. | `/a`: status 200, and the reply has no `Set-Cookie` header. `/b`: status 302, and the `Location` value is `http://e2e.invalid/y`, with no change. `/c`: status 302, and the `Location` value does not have the address of the pod. Warren sends the path `/x` for it. Record the value that the client gets. Value of 2026-12-25: `/api/v1/terminals/template:warren:personal/proxy/8765/x`. |
| E19 | `alice` sends `GET files/cwd` to the terminal `tuned`. | Status 200. One pod of `tuned` exists, and the log has the context `user:<id of alice>`. Thus the `users` list has the real ID of `alice`, and E15 and E22 show the effect of the list. |
| E70 | `admin` sends `GET files/cwd` to the terminal `personal` with the header `X-Terminal-User-Id`. The value is the ID of `alice`. Then `bob` sends the same request with the same header. | Request of `admin`: status 200. The log has the user ID of `alice` and the context `user:<id of alice>`. The pod of `alice` has the same UID as before, and no pod exists for `admin`. Request of `bob`: no record of this request in the log has the user ID of `alice`. Record the status that `bob` gets, and if a request comes to warren. The source predicts 403 with "Instance access denied", and no request to warren (`protocol.md`, section 6.1). Value of 2026-12-25: 403 with "Instance access denied", and no request comes to warren. |

Notes for these cases:

- E16 shows that the identity comes only from the header that the Open WebUI backend sets. It cannot show that warren removes the parameter: Open Terminal does not read it (`open-terminal-api.md`, section 5.1). The tests in `internal/server/server_test.go` show the removal (`internal/proxy/paths.go`, `filterQuery`).
- The HTTP server of E18 uses only the standard library of Python. It listens on port 8765. `alice` writes it with a path A request and starts it with a command.
- Page `/a` sends the status 200 and a `Set-Cookie` header.
- Page `/b` sends the status 302 and `Location: http://e2e.invalid/y`. This is a redirect to a different host.
- Page `/c` sends the status 302. Its `Location` value has the scheme `http`, the address of the pod, the port 8000 of Open Terminal, and the path `/x`. The server reads the address of its pod from the operating system.
- For `/b`, warren passes the value with no change. This is the rule of the port proxy for a redirect that does not point to the sandbox (`internal/proxy/response.go`, `safeLocation`). Open WebUI changes only a `Location` value that points to `http://localhost:{port}` (`protocol.md`, section 8.3).
- For `/c`, warren puts a path in the place of the address of the sandbox (`safeLocation`). The address of a sandbox must not go to a client.
- E70 is the only case in which `X-User-Id` is not the ID of the caller (`protocol.md`, section 6.1, case 1). `admin` is a manager of the terminal. `bob` is not a manager, thus Open WebUI must not send the ID of `alice` for him.

### 5.3 WebSockets (path B)

| Case | Steps | Expected result |
|---|---|---|
| E20 | `alice` makes a terminal session in `personal` and opens its WebSocket. She sends the first message with her session token. She types a command. | The output of the command comes back. The log has the record `websocket open` for the route. Thus warren accepted the upgrade request of Open WebUI, although the test program sent an `Origin` header to Open WebUI. Answers Q4 for the six routes with a first message. Record if the log has `GET /api/v1/terminals/templates/personal/instance` in the time of this case. Answers Q6 for path B. Value of 2026-12-25: the log does not have the call. |
| E21 | `alice` opens the `events` WebSocket of `personal`. She sends the first message and the `subscribe` message `{"type":"subscribe","path":"/home/user"}` (open item O7). She waits for `{"type":"fs:ready"}`. Then she changes a file directly in `/home/user` with a path A request. | The message `{"type":"fs:change"}` comes. It has no file name (`open-terminal-api.md`, section 3.12). |
| E22 | `bob` opens the `events` WebSocket of the terminal `tuned` and sends the first message. | The WebSocket closes. Record the close code: warren sends 4003. Open WebUI also uses 4003 for its own refusal. Thus the proof is the log: it has a WebSocket record with "The policy of this terminal does not permit this user" in `detail`. No pod starts for `bob`. Value of 2026-12-25: 4003. |
| E23 | `admin` stops the instance of `alice` in `personal`. `alice` opens the `events` WebSocket, and sends the first message and the `subscribe` message. The test sends no HTTP request to the terminal until a pod is ready. Then `alice` changes a file. | A pod starts because of the WebSocket alone. The file change message comes on the first WebSocket in 90 seconds. If the start takes more than 50 seconds (`wsStartTimeout`), a different result is correct: the first WebSocket closes, and a second WebSocket gets the message. Record the close code: warren sends 1013. No value at this time: the run of 2026-12-25 had no slow start. |
| E24 | Step 1: `alice` has three open WebSockets in `personal`. They are a terminal session as in E20, the `events` WebSocket as in E21, and the relay WebSocket of E25, step 4. In the shell she sets the variable `E2E_MARK` to `e2e-24`. Step 2: the test saves the log of the warren pod (section 5). Step 3: the test runs `kubectl rollout restart` for the Deployment of the release `warren`. It then runs `kubectl rollout status` with a limit of 240 seconds. Step 4: after the close of the terminal WebSocket, `alice` opens a new WebSocket for the same terminal session in a maximum of 60 seconds. She runs `echo $E2E_MARK`. | Each WebSocket closes in a maximum of 30 seconds after the command `kubectl rollout status` ends. The command can end before the close: the old pod waits 5 seconds after the stop signal (specification 02, section 4.6), and a pod that stops does not count for the rollout. Warren sends the code 1012 and the text "The server restarts" (`internal/proxy/ws.go`, `session.finish`). Record the code and the text that the client gets for each of the three WebSockets. The documents predicted 1012 with that text. The source of Open WebUI 0.13.4 predicts 1012 with no text (`protocol.md`, section 4.2.1). Open item O16, option (a), decided on 2026-12-08: the case records the text, and does not compare it with the text of warren. Value of 2026-12-25: 1012 with an empty text for each of the three. Answers Q8. Step 4: the new WebSocket opens, and the output has `e2e-24`. Thus the shell session continues. The pod of the sandbox has the same UID as before the restart. The warren pod has a new name. |
| E25 | Step 1: `alice` sends `POST browser/sessions` to `personal`. Step 2: the test decodes the payload of the `token` in the reply, with no signature check. Step 3: `alice` opens the view WebSocket of the kind `ws` with that token. Step 4, the relay: the test starts a WebSocket echo server in the sandbox. Its first message on the view WebSocket names this server as the remote target: `{"url":"ws://127.0.0.1:<port>/"}`. It reads and ignores the first message of the server, `{"type":"open",...}`. Then it sends one message (open item O8, `open-terminal-api.md`, section 7.2). | The token is a JWT with `typ` = `browser_view`. Thus it is the token of Open WebUI (`protocol.md`, sections 7 and 8.1). The log has the record `websocket open` with the path `/browser/view/{sid}/REDACTED/ws`. Thus warren accepted the upgrade request. Answers Q4 for the browser view route. Step 4: the message comes back. Step 4 prints `SKIP` in the condition that the text below this table gives. |
| E26 | `alice` makes a terminal session in `personal`, as in E20. `admin` stops the instance. `alice` opens the WebSocket of that session and sends the first message. | The WebSocket closes with the code 4004. Record the code that the client gets. The log has a WebSocket record whose `detail` starts with `dial sandbox:`. If the start takes more than 50 seconds, the first attempt gets 1013 and the second attempt gets 4004. Value of 2026-12-25: 4004. |
| E27 | `alice` opens the `events` WebSocket of `personal`. Her first message has the field `instance_user_id` with the ID of `bob`. | No WebSocket record of this case in the log has the user ID of `bob`. The pod of `bob` has the same UID as before. Record the result: Open WebUI closes the WebSocket with the code 4003 and warren gets no request, or the log has `websocket open` with the user ID of `alice`. The source predicts the first result, with the text "Instance access denied" (`protocol.md`, section 6.1). Value of 2026-12-25: the first result, with the predicted text. |

Notes for these cases:

- E24 uses a rollout, as `test/cluster/lifecycle.py` does. The new warren pod becomes ready first. Then the old pod gets the stop signal, waits 5 seconds, and closes its WebSockets (specification 02, section 4.6).
- E24 without the relay WebSocket: if step 4 of E25 printed `SKIP`, E24 has only the two other WebSockets. The answer to Q8 for the browser view route then comes from the source lines of `protocol.md`, section 4.2.2.
- E24 gives the fact that specification 04 needs for its notice: the code and the text at the Open WebUI backend. Rule 11 of section 3.2 applies.
- E27: the field `instance_user_id` names the owner of a different instance (`protocol.md`, section 4.2.1). Only a manager of a template can open the instance of a different user (`protocol.md`, section 6.1, case 1). `alice` is not a manager.
- E23 uses the `events` route, because that route needs no state in the pod. A terminal session is in the memory of one pod.
- E26 shows the result for a route that needs such state. The new pod does not know the session, and Open Terminal replies with the status 403 (`open-terminal-api.md`, section 4.3). Warren changes that status to the close code 4004 (`internal/proxy/ws.go`, `dialSandbox`). The browser client does not try again after 4004 (`protocol.md`, section 4.2.3).
- E25 uses the kind `ws`. The kinds `stream` and `vnc` need Chrome mode, and only the full images have it (`open-terminal-api.md`, section 8.1). The test uses the `openshift` image.
- E25, step 4: open item O8 has the answer since 2026-12-04. A client names the target in its first message, and Open WebUI copies that message with no change. Thus the condition below is false, and step 4 does not print `SKIP`. The earlier text follows.
- No document records how a client names the remote target of the relay. Open WebUI opens this WebSocket with no query parameter (`protocol.md`, section 4.2.2). The answer to open item O8 can show that a client of Open WebUI cannot name a target in the sandbox. Step 4 then prints `SKIP` with that cause. The results of steps 1 to 3 stay mandatory.
- The echo server of E25 uses only the standard library of Python. The test writes it into the sandbox with a path A request.
- If warren refuses an upgrade request because of an `Origin` header, the log has the status 403 and a `detail` that starts with `upgrade:`. Then the answer to Q4 is "yes" for that route, and rule 7 of section 3.2 applies.

### 5.4 Tool calls and helper calls (paths C and D)

| Case | Steps | Expected result |
|---|---|---|
| E30 | `alice` does a chat turn in a saved chat, with the terminal `personal` and the model `e2e`. The user message is the JSON object of the text below this table. | The chat record has a tool result with the text `e2e-42`. In the log of the model server, the request has the tool `run_command` and the working directory of the sandbox (`protocol.md`, section 9.4, item 3). Record if the log has `GET /api/v1/terminals/templates/personal/instance` in the time of this case. Answers Q6 for path C. Value of 2026-12-25: the log does not have the call. |
| E31 | `admin` stops the instance of `alice` in `personal`. Then the same as E30. | The chat turn does not fail, and the chat record has `e2e-42`. The tool list in the log of the model server is the same list as in E30. Thus a tool call waits for the start of a sandbox, with the default time limits of Open WebUI (section 4.2). This case does not give the default of Q5. |
| E32 | `alice` adds a file to a saved chat that uses the terminal `personal`. The user message is a plain text. Open WebUI 0.13.4 does this upload in the browser, through path A (`protocol.md`, section 10.8). Thus the test program does the requests of the browser: `GET files/list?directory=<working directory>`, then `POST files/upload?directory=<working directory>` with the field `file`, with `X-Session-Id` = the chat ID. | The log has `POST /files/upload` with the status 200 and the user ID of `alice` (path D). `alice` reads the file from the working directory of the sandbox with a path A request, and the content is the same. This case needs `config.chat_uploads` = `filesystem` (section 4.2). |

The chat sequence comes from the public documentation (P11). The names of the routes and the fields for version 0.13.4 come from the source read of open item O1 (`protocol.md`, section 10.6):

- Step 1: `POST /api/v1/chats/new`. The ID comes from the reply.
- Step 2: `POST /api/chat/completions` with `stream` = true, `chat_id`, `id` (a new ID of the assistant message), `user_message`, `model`, `terminal_id`, and `session_id` (a text of the test program). Without `session_id`, Open WebUI does not do the turn as a background task.
- Step 3: `GET /api/tasks/chat/{chat_id}` until `task_ids` is empty.
- Step 4: `GET /api/v1/chats/{id}`. The result is the item with `type` = `function_call_output` in `chat.history.messages[<assistant message ID>].output`.

1. `alice` makes a saved chat.
2. She sends the completion request with `stream` = true, the chat ID, the ID of the assistant message, the model, and the ID of the terminal.
3. She waits until the chat has no active task.
4. She reads the result from the chat record. The HTTP body of step 2 does not have it.

The user message of E30 and E31 is this object: `{"tool": "run_command", "arguments": {"command": "echo e2e-$((40+2))", "wait": 10}}`.
The `wait` value is necessary. Without it, the tool returns before the command ends, and the result has no output (P12, `open-terminal-api.md`, section 3.2).
The text `e2e-42` is not in the message. Thus it shows that the command ran in the sandbox.

### 5.5 Agent sessions (path G)

| Case | Steps | Expected result |
|---|---|---|
| E40 | Step 1: `alice` writes the file `agent.py` to `/home/user/e2e_agent.py` in the terminal `agent`, with a path A request. Then `admin` stops that instance. Step 2: `alice` gets the models of the terminal `agent` through Open WebUI. Step 3: `alice` makes a saved chat. She does a chat turn in it with the terminal `agent` and the model of the agent `e2e`. The user message is a plain text. | Step 2: the list has the model of the agent `e2e`. The log has `GET /agents` with the status 200. Step 3: the log has `POST /agents/{provider}/sessions` with the status 200. The log has the record `websocket open` for the route `/agents/sessions/{id}/connect`. Thus warren accepted the upgrade request of the Open WebUI backend. Answers Q4 for path G. The chat record has the text `e2e-agent-ok`. Each of these records has the user ID of `alice` and the template `agent`. |

The test has a simulated agent: the program `test/e2e/agent.py` (section 6). It is in the place of a real agent program. This is option (a) of open item O11.

The policy `agent` gives this variable to its sandbox (P21):

```yaml
env:
  OPEN_TERMINAL_ACP_AGENTS: '{"e2e":{"name":"E2E agent","command":"python3 /home/user/e2e_agent.py"}}'
```

Notes for this case:

- The home directory of a sandbox is `/home/user` (`policies.md`, section 7). The sandbox image has Python (`open-terminal-api.md`, section 8.1).
- Open Terminal 0.18.1 reads the agent file only when it starts the agent process, and not at its own start (`open-terminal-api.md`, section 3.9). The stop of step 1 stays: a new pod has an empty cache of `GET /agents`, thus a probe from before the file existed cannot leave an entry with `available` = false.
- The stop of step 1 makes sure that the file exists when Open Terminal starts. The policy has persistent storage, thus the file stays. The request of step 2 starts the pod again.
- The simulated agent uses only the standard library of Python. It uses ACP version 1 on standard input and output.
- It reports one model with the name `e2e`. It answers each prompt with the text `e2e-agent-ok`. It asks for no tool and no permission.
- The messages that the simulated agent must answer come from open item O14 (`open-terminal-api.md`, section 3.9, and `protocol.md`, section 4.7). It answers `initialize` with `protocolVersion` 1. It answers `session/new` with `sessionId` and `models` `{availableModels: [{modelId: "e2e", name: "e2e"}], currentModelId: "e2e"}`. It answers `session/set_model` with `{}`. It answers `session/prompt` with one notification `agent_message_chunk` with the text `e2e-agent-ok`, and then the result `{stopReason: "end_turn"}`. It gives no `loadSession`. Each line of its standard output is JSON.
- The routes of steps 2 and 3, and the ID of the agent model, come from open item O1 (`protocol.md`, sections 4.7 and 10.9).
- Step 2 is `GET /api/models?terminal_id=...&chat_id=...` with no `cwd` parameter. The source predicts that the log has `GET /files/cwd`, then `GET /agents` with a `cwd` query.
- Step 3: the model ID is `agent:template%3Awarren%3Aagent:acp-e2e:e2e`. The request has `id` = the ID of the message, and no `assistant_message_id`. This is different from the sequence of E30. The source predicts `POST /agents/acp-e2e/sessions`, and later `DELETE /agents/sessions/{id}`.
- An agent conversation needs a saved chat (P20).
- The case has no `SKIP` result.

### 5.6 Instance operations (path F)

| Case | Steps | Expected result |
|---|---|---|
| E50 | `alice` and `bob` each send `GET files/cwd` to the terminal `personal`. Immediately after that, `admin` gets the instance list of `personal`. | The list has the instances of `alice` and `bob` with the `context_id` values `user:<id>`. Each of the two has the `status` value `running`. Thus Open WebUI passes the values of warren with no change. |
| E51 | `alice` writes a file in `personal`. `admin` stops the instance of `alice`. `alice` then reads the file. | After the stop, the pod of `alice` is gone, and her volume has the same UID. The read starts a new pod, and the file has the same content. |
| E52 | `admin` restarts the instance of `alice`. | A new pod operates. The status in the reply is `running`. |
| E53 | `admin` deletes the instance of `alice`. `alice` then sends `GET files/cwd`, and she lists the home directory. | Before the request of `alice`: the pod and the volume of `alice` are gone. After the request: a new pod and a new volume exist, and the home directory is empty. |
| E54 | Step 1: `admin` sends `GET files/cwd` to `personal`, and gets the status of the own instance with the instance status route. `admin` gets the instance list. Step 2: `admin` stops the instance of `bob`, and gets the instance list. Step 3: `admin` sends the start operation for the instance of `bob`. Open item O15, option (a). | Step 1: the reply of the status route has the `status` value `running`. The log has `GET /api/v1/terminals/templates/personal/instance` with the status 200. The list has the instance of `alice` with `running`. Step 2: the list has the instance of `bob` with `stopped`. Step 3: the status in the reply is `running`, and one pod of `bob` exists. |
| E55 | `bob` sends `GET files/cwd` to `personal`. Step 1: `alice` sends the stop operation for her instance in `personal`, with the route of the terminal menu of a user (P22). Step 2: `alice` sends the stop operation for the instance of `bob`. The request data has the user ID of `bob`. | The source predicts the status 403 with "Terminal connection write access required" for steps 1 and 2, and no call to warren (`protocol.md`, section 4.6.1). In 0.13.4, P22 applies only to a manager. Step 1: record the status of the reply, and if the pod of `alice` stops. Step 2: the pod and the volume of `bob` have the same UID as before the call. Record the status of the reply, and if a call comes to warren. Value of 2026-12-25: the predicted reply for the two steps. The pod of `alice` does not stop, and no call comes to warren. |

Notes for these cases:

- E54, steps 1 and 2: the instance status route gives the instance of the caller (`protocol.md`, section 4.6.1). Thus the case reads the status of the instances of `alice` and `bob` from the instance list (open item O15, option (a), decided on 2026-12-08).
- E54 shows the instance status route and the start operation (`protocol.md`, section 4.6). Warren has the values `running`, `starting`, and `stopped` (`internal/kube/manager.go`, `podStatus`). The start operation waits until the sandbox is ready (`internal/api/api.go`, `instanceOperation`).
- E55 shows what a user who is not a manager can do with an instance operation. `threat-model.md`, section 1, gives these operations only to a manager.
- If step 1 of E55 stops the pod of `alice`, a user can stop the own instance. Then correct the row of the manager in `threat-model.md`, section 1 (section 8).
- Step 2 of E55 is mandatory in each result: a user who is not a manager must not stop the instance of a different user.

### 5.7 Lifecycle

| Case | Steps | Expected result |
|---|---|---|
| E60 | `alice` writes a file in the terminal `short-idle`. The test sends no request to that terminal and waits until its pod is gone, for a maximum of 150 seconds. Then `alice` reads the file. | The pod stops: the idle time of the policy is 45 seconds, and warren looks for idle pods each 30 seconds. The read starts a new pod, and the file has the same content. |
| E61 | Step 1: the test writes two lines into the key `key` of the Secret `warren-key`: the old key and a new key. It waits for the record `connection keys replaced` with `keys` = 2 in the log of warren, for a maximum of 200 seconds. Step 2: `admin` writes the new key into the connection with the configuration routes of open item O1. The program reads the list, changes `key`, and sends the full list back (`protocol.md`, section 10.2). Step 3: the test writes only the new key into the Secret. It waits for the record with `keys` = 1, for a maximum of 200 seconds. Step 4: the test runs a command in the Open WebUI pod with `kubectl exec`. The command sends `GET /api/v1/terminals/templates` to the `url` of the connection with the old key. After each of the steps 1, 2, and 3, `alice` sends `GET files/cwd` to `personal`. | Each request of `alice` gets the status 200. Thus the change of the key causes no failed request. Step 4: the command gets the status 401, and the log has that request with the status 401. Thus warren refuses the old key. The warren pod has the same UID and the same restart count as before step 1. |
| E62 | `alice` makes a terminal session in the terminal `short-life` and opens its WebSocket, as in E20. She writes a file. The test sends no more request to that terminal. It waits for the close of the WebSocket, for a maximum of 240 seconds. Then `alice` reads the file. | The client gets the close code 1012. The text that the client gets agrees with the answer to Q8 (E24). Warren sends the text of the reason `max_lifetime` (specification 04, section 3.7.7). If the client of E24 got the text of warren, the client gets the text of `max_lifetime`. If not, the client gets the text of E24: an empty text, or a text of Open WebUI. The source of Open WebUI 0.13.4 predicts no text at the client (open item O16, option (a), decided on 2026-12-08). Record the code and the text. The read starts a new pod, and the file has the same content. Value of 2026-12-25: 1012 with an empty text. |

Notes for these cases:

- E61 uses the procedure with two keys. The key file has one key on each line (`internal/auth/auth.go`, `Keys`). Warren reads the file again each 30 seconds (`cmd/warren/main.go`, `watchKeys`). Kubernetes can take more than one minute to change the file of a mounted Secret.
- E61, step 4: the Open WebUI pod can connect to warren, and its image has Python. The command uses only the standard library.
- E62 is the case for the notice before a stop (specification 04, requirement R7). Warren has the maximum lifetime and the notice since the work of specification 04. Case E62 and the policy `short-life` are in `test/e2e`.
- E62 shows the notice at the Open WebUI backend. It does not show that the browser client connects again (open item O13).

### 5.8 Sequence of the cases

The program does the cases in this sequence. The sequence gives each case the state that it needs.

| Step | Cases | Notes |
|---|---|---|
| 1 | E1, E2, E3, E4, E8, E7, E6 | E3 comes before the share of E4. E8 comes after it. Before step 2, `admin` makes the model `e2e` public (section 4.2). |
| 2 | E10, E11, E12, E13, E14, E19, E15, E16, E70, E17, E18 | E19 comes before E15. E16 and E70 come after E11, because they need the pods of `alice` and `bob`. |
| 3 | E20, E21, E22, E27, E23, E26, E25, E24 | E24 comes last in this step, because it starts warren again. The program waits until warren is ready before step 4. |
| 4 | E30, E31, E32 | |
| 5 | E40 | |
| 6 | E50, E54, E51, E52, E55, E53 | E54 stops and starts the instance of `bob`. E55 can stop the instance of `alice`. E53 deletes the files of `alice` in `personal`. No subsequent case needs them. |
| 7 | E60, E62 | |
| 8 | E5, E80, E81, E82, E83, E84, E85, E86 | These calls can change records of Open WebUI. Thus they come after the cases that use the terminals. Cases E80 to E86 are in specification 06, section 10.2. |
| 9 | E61 | The last case, because it changes the connection key. |

Each case leaves the accounts, the shares, and the policy file as they are.
With the values of sections 4.5 and 4.6, no sandbox and no volume goes away because of a time. The only exceptions are the pods of E60 and E62.
A specification that adds a case to this test adds the case to this table.

## 6. Files

| File | Content |
|---|---|
| `test/e2e/README.md` | How to do the test, as `test/cluster/README.md` |
| `test/e2e/manifests.yaml` | The objects of the namespace `openwebui`: the Deployment and the `NodePort` Service of Open WebUI, and the Deployment and the Service `model` of the model server. The Open WebUI pod has the variables of section 4.2. It gets `TERMINAL_SERVER_CONNECTIONS` from the Secret `e2e-connections`. The Open WebUI container listens on port 8080. Its readiness probe is `GET /health` on that port (P23). The Service `open-webui` has the type `NodePort`, the port 8080, and the node port 30300 (section 4.1). The model server pod mounts the ConfigMap `e2e-model` and starts `model.py` with the Python image of section 4.1. Its readiness probe is `GET /v1/models` on port 8080. The Service `model` has the port 8080. Each of the two images has a tag and a digest. |
| `test/e2e/values.yaml` | The chart values of section 4.6 |
| `test/e2e/policies.yaml` | The policy file of section 4.5, with the text `E2E_ALICE_ID` in the `users` list of `tuned` |
| `test/e2e/model.py` | The model server of section 4.3. It uses only the standard library of Python. |
| `test/e2e/openwebui.py` | The test program. It has the commands `accounts` and `cases` (section 4.7). It uses the package `websockets`, as `lifecycle.py` does. It sets the `Origin` header on each WebSocket (section 5). The table `EXPECTED` at its top has the fixed values of the results with the word "Record" (section 5). |
| `test/e2e/agent.py` | The simulated agent of section 5.5. It uses only the standard library of Python. |
| `test/e2e/requirements.txt` | One line: `websockets==<version>`, with the `--hash` values of that version. The version must have the argument `proxy` of the function `connect`, which `lifecycle.py` uses. |
| `test/e2e/run.sh` | The steps of section 4.7 |
| `.github/workflows/e2e.yml` | Refer to section 7 |
| `renovate.json` | A manager for the images of `test/e2e/manifests.yaml`, and a rule for the Open WebUI image. Refer to the text below this table. |

Pin the Open WebUI image with its digest. Renovate must propose a new version, and a person must approve it: a new version can change the protocol.
The file `renovate.json` of this time does not do this. No manager reads a file in `test/e2e/`. Its first rule merges each digest update, patch update, and pin update after `ci.yml` passes, and `ci.yml` does not run this test.
Make these two changes to `renovate.json`:

1. Add the manager `kubernetes` with the file pattern `/^test/e2e/manifests\.yaml$/`. Renovate then finds the images of that file, with the tag and the digest.
2. Add a package rule for `ghcr.io/open-webui/open-webui` with `automerge: false`, as the rule for Open Terminal has. The rule applies to all update types. Put it after the rule that merges patch, minor, and pin updates.

After the change, make sure that the dependency list of Renovate has the Open WebUI image, the Python image, and the package `websockets`.
The Python image and the package follow the general rules of `renovate.json`. Renovate finds `requirements.txt` with its manager `pip_requirements`.

The rule has a note for the pull request (`prBodyNotes`). The note tells the person to do these steps before the merge:

1. Start the workflow `e2e.yml` by hand for the branch of the update. Merge only after a green run.
2. Read the changes of the new Open WebUI version in the files that `protocol.md` cites. These include the browser files of `protocol.md`, section 4.2.3.
3. Update `protocol.md`: the facts, the version of its section 1, and the minimum version of its section 9.5, decision 1.
4. Update the minimum version of `feature-parity.md`, section 17. The new version of the image is then the minimum version (section 4.1).
5. If the new version has new names for the routes of `protocol.md`, section 10, change the test program in the same pull request (open item O4).

## 7. Continuous integration

The owner decided on 2026-11-28: the end-to-end test runs each night and on a manual start. It does not run for each pull request. A release needs a green run for the same commit.

- The workflow `e2e.yml` has three triggers: `schedule` (one time each night), `workflow_dispatch` (a manual start for a branch or a tag), and `workflow_call`. It does not run for each pull request: the test takes too long.
- The workflow has no inputs. Each run does all cluster checks and all cases of section 5.
- It installs Python with the package of `test/e2e/requirements.txt`: `pip install --require-hashes -r test/e2e/requirements.txt`. `lifecycle.py` uses the same package.
- It installs one exact version of Helm. The variable `HELM_VERSION` at the top of the workflow file gives the version (specification 02, section 7.1).
- It makes the kind cluster on the runner with `test/cluster/setup.sh`.
- It runs `test/cluster/run.sh` with no argument. Thus it runs each check of the default list of that script. A specification that adds a cluster check adds its name to that list. Exception: a check that needs a function that the kind cluster of the workflow does not have. The check `kata` of specification 07 needs Kata, thus it is not in that list (07, section 6.2.1).
- It then runs `test/e2e/run.sh`. This step also runs when a cluster check failed. Thus one run gives the results of the two scripts.
- The job has the key `timeout-minutes: 200`. Without the key, a wait with no end holds a hosted runner for 6 hours (`docs.github.com`, "Actions limits").
- The checks and the cases of this specification and of specification 02 take approximately one hour (specification 02, section 6.2). With the times of specifications 04, 05, and 06, a run takes approximately 105 minutes.
- The check `runtimeclass` of specification 07 adds approximately 25 minutes, and a maximum of 50 minutes (specification 07, section 6.4). Thus a run takes approximately 130 minutes, and a maximum of 155 minutes.
- The check `faults` adds approximately 10 minutes (specification 07, section 6.5). Thus a run takes approximately 140 minutes, and a maximum of 165 minutes.
- The work of specification 06 changed the value from 120 to 150. The work of specification 07 changed it from 150 to 200. The comment of the key in `e2e.yml` gives the time of each specification.
- A specification that adds a cluster check or a case gives the time that it adds. If the run then takes more than the limit permits, that work also changes `timeout-minutes`. Specification 05, section 6.3, specification 06, sections 10.1 and 10.2, and specification 07, sections 6.4 and 6.5, give such times.
- A run is green only when the two scripts end with the status 0. A `SKIP` line that section 5 permits does not make a run fail.
- It keeps these files as an artifact: the `.out` files of the two scripts, `test/e2e/warren-before-restart.log`, and the last logs of warren, of Open WebUI, and of the model server.
- The workflow has only the permission `contents: read`. It uses no secret of the repository.
- Each action has a full commit ID, as in `ci.yml`. The checkout step has `persist-credentials: false`, as in `ci.yml`.

Release gate (owner decision of 2026-11-28: a release needs a green run for the same commit):

- The release workflow of specification 02 calls this workflow with `uses: ./.github/workflows/e2e.yml`. GitHub then uses the workflow file and the code of the same commit as the caller: the commit of the tag.
- The jobs of `release.yml` that publish have `needs` on that call. If the run fails, the release publishes nothing.
- Thus each release has its own green run for the commit of the tag. No person must start a run before the tag, and the release workflow needs no permission to read other runs.
- The job in `release.yml` that calls this workflow gives it only `contents: read`.
- The release workflow calls `ci.yml` in the same way. Specification 02 gives that change of `ci.yml`.
- If a run fails because of the runner or the network, a maintainer starts the failed jobs of the release run again. If a case fails, correct the code and make a new tag.
- The mechanism is open item O6. This text uses its option 1.

Facts about the triggers (`docs.github.com`, "Events that trigger workflows" and "Reuse workflows"):

- A scheduled run uses the last commit of the default branch. The workflow file must be on the default branch.
- GitHub can delay or drop a scheduled run. In a public repository, GitHub turns a schedule off after 60 days with no activity in the repository.
- Thus a night with no run is not a green run. The nightly run and the manual start find a failure early. They are not the release gate.

## 8. Documentation

- `protocol.md`: the answers to Q1 to Q8, and section 10 with the routes that the test uses. The answer to Q5 goes in section 4.3, with P14 and the source line. The answers to Q6 and Q7 go in section 4.6. The answer to Q8 goes in section 4.2.
- `protocol.md`, section 4.2.3: the browser rules for the close code 1012, for each type of browser WebSocket, with the source lines (open item O13).
- `protocol.md`, section 6.1: the results of E70 and E27 for a user who is not a manager.
- `protocol.md`, section 3: the values of `config.chat_uploads` and their effect, the Read and Write rule of `config.access_grants`, and the variables of section 4.2 of this document. Give the source line of version 0.13.4 for each.
- `protocol.md`, section 3.1: say that the "verify" operation does not store `server_type`, and how a connection from the variable gets its type.
- `protocol.md`, sections 4.2.1, 4.2.2, and 4.7: the source lines that make each upgrade request, and the statement that the request has no `Origin` header (Q4).
- `protocol.md`, section 9.5, paragraph "Change of decision 6": the table of the replies of warren is correct, and it stays. Add the status and the body that Open WebUI replies to its client for each call (E5 for `PATCH` and `DELETE`, and the source prediction of Q3 for `POST`).
- `protocol.md`, section 9.5, "Note for decision 5": put the answers to Q1 and Q2, with the cases E3, E4, and E8, in the place of the note. The note says that no test proves the access grants. Do this also when the stop condition of section 3.2 is true.
- `feature-parity.md`, section 12: two rows say that no test proves the method for a file policy. The rows start with "A user can share one terminal" and "Selection of a policy by user or group". Put the results of E3, E4, and E8 in the place of those two statements.
- `policies.md`, section 9: the sentence "That is the primary control" has no proof for a file policy at this time. Add the results of E3, E4, and E8 to it, with a reference to `protocol.md`, section 9.5.
- `open-terminal-api.md`, section 3.12: the form of the `subscribe` message (open item O7). Section 7.2: how a client names the remote target of the `ws` relay (open item O8).
- `open-terminal-api.md`, section 3.9: the facts of the agents page (P20, P21), and the facts of open item O14.
- `threat-model.md`, sections 1 and 4.1: say that a person with the Write permission on the connection can open the files of each instance of the connection. Give P4 and `protocol.md`, section 6.1, case 1, as the sources. The text of this time gives such a person only the instance operations.
- `threat-model.md`, section 1, row of the manager: if E55 shows that a user can stop the own instance, say so.
- `threat-model.md`, section 4.1: the text "Warren removes or corrects redirects" is not exact for the port proxy. Say that warren passes a redirect of the port proxy to a different host with no change. Say that warren puts a path in the place of the address of a sandbox (E18).
- `README.md`: remove "the end-to-end test with Open WebUI" from the list of work that is not complete.
- `feature-parity.md`, section 17: say that the end-to-end test proves the minimum version. Say that this is the version of the image in `test/e2e/manifests.yaml`. At this time it is 0.13.4.
- `feature-parity.md`, section 17: say that the documentation calls the setting names of `protocol.md` the older names (P15).
- `test/cluster/README.md`: the sentence "The CI of this repository does not run them" is not correct after this work. Say that `e2e.yml` runs the checks each night, and refer to `test/e2e/README.md` for the test with Open WebUI.
- `test/cluster/README.md`, section 2: give `test/e2e/requirements.txt` as the source of the package `websockets`.
- `CONTRIBUTING.md`, section 5: add two sentences. The workflow `e2e.yml` runs the cluster checks and the end-to-end test each night and before a release. A pull request does not run them.

## 9. Open items

| No. | Item |
|---|---|
| O1 | Routes of Open WebUI that are not in `protocol.md`. `protocol.md` gives the source lines of the functions, and not the routes that a client of Open WebUI calls. Read each route from the source code of Open WebUI 0.13.4. Record facts only. The route groups, with the cases that use them, are these. (1) The sign-up and the sign-in of the first account, and the administrator route that makes an account with a role (section 4.4). (2) The "verify" operation, and the read and the write of the connection configuration (E1, E61). (3) The terminal list (E2, E3, E8). (4) The access grants of one terminal (E4). (5) The make, change, and delete calls for a terminal, and the limits (E5, E6, E9). (6) The access grants of a model (section 4.2). (7) The saved chat, the completion request, the state of the tasks, and the chat record (E12, E30, E31, E40). (8) The file of a chat (E32). (9) The instance list, the instance status, and the instance operations, for a manager and from the terminal menu of a user (E50 to E55). (10) The models of a terminal, and the start of an agent session (E40). For the chat, the public page of P11 gives the sequence, and the source gives the names for 0.13.4. Also get these facts for version 0.13.4. Fact 1: Open WebUI reads `id`, `server_type`, and `config` of a connection from the variable (`config.py:375`). If fact 1 is false for `id`, `server_type`, or `config`, the command `openwebui.py accounts` does one more step after it makes `admin`. It reads the connection configuration and writes it again with all fields of section 4.2, with the routes of group (2). The key comes from the environment of the test program. This is the save of P7. Record the fact in `protocol.md`, section 3.1. Section 4.2 and case E1 then say that the variable and this one save make the connection. Fact 2: the two statements of P13 about the first account. Fact 3: the default of `AIOHTTP_CLIENT_TIMEOUT_TOOL_SERVER` (Q5, `env.py`). Fact 4: the browser files that call the instance status route, and when they call it (Q6). Fact 5: the browser rules for the close code 1012 (open item O13). Fact 6: version 0.13.4 has the route `GET /health` on port 8080 with no authentication (P23). If it does not, the readiness probe of Open WebUI in section 6 is a TCP probe on port 8080. Answered on 2026-12-04 from the source code of Open WebUI 0.13.4. The file and the lines of each route are in `protocol.md`, section 10. Groups (1) to (9) are in sections 10.1 to 10.8, and group (10) is in sections 4.7 and 10.9. Fact 1 is true (`config.py:373-377`, `models/config.py:249-275`, `utils/terminals.py:32-33`). The extra save is not necessary. See `protocol.md`, section 3.1. Fact 2 is true (`routers/auths.py:812-829`, `:858-861`). See `protocol.md`, section 10.1. Fact 3: no limit (`env.py:598-602`, `:693-701`). See `protocol.md`, section 4.3. Fact 4: only `TerminalMenu.svelte`, when a manager opens the menu of a terminal (`TerminalMenu.svelte:73-83`, `:277`, `TerminalItemMenu.svelte:18-38`). See `protocol.md`, section 4.6. Fact 5: see `protocol.md`, section 4.2.3. Fact 6 is true (`main.py:3124-3126`, `Dockerfile:79`, `:215`, `:217`). See `protocol.md`, section 10.10. Results for this document: the administrator route needs `role` = `user` (section 4.4). E4, E5, E9, E14, E27, E32, E40, E55, and E70 have the predictions of the source. E54 has a conflict (open item O15). |
| O2 | Fact to confirm from the source code of Open WebUI 0.13.4: the names of the variables of section 4.2. The public documentation gives each name for the current version. For the model server, they are `OPENAI_API_BASE_URLS`, `OPENAI_API_KEYS`, and `ENABLE_OLLAMA_API` (P17). Answered on 2026-12-04 from the source code of Open WebUI 0.13.4 (`config.py:224`, `:304`, `:320-332`, `:1752`, `:2400-2404`, `env.py:842`, `:1180-1186`, `:1198-1203`). Each name exists, with the default of the documentation. See `protocol.md`, section 3.4. |
| O3 | The public documentation answered this item on 2026-12-04. The Open Terminal image with the tag `agents` has agent programs (P20). These programs need a sign-in and a model service, and the image is a full image (`open-terminal-api.md`, section 8.1). Thus the test does not use that image. Open item O11 gives the decision for case E40. |
| O4 | The public documentation has new names for settings, for a route, and for a request field (P15, P16). It calls the setting names of `protocol.md` the older names, thus section 4.2 needs no change. Fact to get from the source code of Open WebUI: the first version that has the route `/api/v1/machines/` and the field `machine_id`. Also find out if that version changes a call to a terminal server. An update of the image to that version changes `protocol.md`, section 10, and the test program (section 6). Answered in part on 2026-12-04 from the source code of Open WebUI 0.13.4 (`CHANGELOG.md:8`, `main.py:862`, `utils/middleware.py:2446`). Version 0.13.4 has none of the new names: the route is `/api/v1/terminals/`, and the field is `terminal_id`. See `protocol.md`, section 10. Not answered: the first version with the new names, and its changes. The change log of this source ends at 0.13.4. |
| O5 | Owner decision: how the test installs warren, and thus the sequence of specifications 01 and 02. This is the same decision as open item O1 of `docs/specs/README.md`, section 5, and open item O4 of specification 02. The owner rule of 2026-11-29 permits no configuration for a short time, thus the test has one method. Option (a): the test installs warren with the chart of specification 02 and `test/e2e/values.yaml`. Consequence: this work comes after the chart and the image build of 02, and the release workflow of 02 comes after this work. Option (b): the test has its own permanent manifests of warren in `test/e2e/`. Consequence: the sequence of the numbers stays, but the test does not prove the chart and its NetworkPolicy, and the repository has two definitions of the installation. Recommendation: option (a). Cause: the test then proves the objects that an administrator installs, with the Role and the NetworkPolicy. The text of sections 4.1, 4.6, 4.7, and 6 uses option (a) until the owner decides. |
| O6 | Owner decision: how the release workflow gets the green run for the same commit. This is the same decision as open item O5 of specification 02. Option 1: `release.yml` calls `e2e.yml` through `workflow_call` for the commit of the tag. Consequence: each release waits for the full run, which is approximately one hour, and it needs no person and no other permission. Option 2: `release.yml` asks the GitHub API for a green run of `e2e.yml` with the same commit. Consequence: a release is fast when such a run exists, but the workflow needs the permission `actions: read`. With no such run, a person must start `e2e.yml` and then the release again. Recommendation: option 1. Cause: a release then cannot publish without a run for the commit of the tag. The result does not depend on a search for an earlier run. The text of section 7 uses option 1 until the owner decides. |
| O7 | Fact to get from the source code of Open Terminal (`open_terminal/utils/events.py:142-161`): the form of the `subscribe` message of the `events` WebSocket. Cases E21 and E23 need it. Record it in `open-terminal-api.md`, section 3.12. Answered on 2026-12-04 from the source code of Open Terminal 0.18.1 (`open_terminal/utils/events.py:15-27`, `:50-72`, `:93-168`, `main.py:724-744`). See `open-terminal-api.md`, section 3.12. The message is `{"type":"subscribe","path":"<directory>"}`. The server sends `{"type":"fs:ready"}`, and then `{"type":"fs:change"}` with no file name. Outside a Git repository, the watch has no subdirectories. E21 has these facts. |
| O8 | Fact to get from the source code of Open Terminal (`open_terminal/browser/router.py:408-488`): how a client names the remote target of the `ws` relay of the browser view. Step 4 of case E25 needs it. Record it in `open-terminal-api.md`, section 7.2. Answered on 2026-12-04 from the source code of Open Terminal 0.18.1 (`open_terminal/browser/router.py:408-488`, `open_terminal/browser/rewrite.py:30-48`) and of Open WebUI 0.13.4 (`routers/terminals.py:186-194`, `:233-258`). The client sends `{"url": "ws://..."}` as its first message. The server replies with `{"type": "open", ...}`, and then relays. Open WebUI copies the first message with no change. See `open-terminal-api.md`, section 7.2. Thus a client of Open WebUI can name a target in the sandbox, and step 4 of E25 does not print `SKIP`. |
| O9 | The owner decided on 2026-11-28: the end-to-end test runs each night and on a manual start, and not for each pull request. A release needs a green run for the same commit (section 7). Open item O6 is only the mechanism of the release gate. |
| O10 | Owner decision: what the work does when the stop condition of section 3.2, rule 4, is true. The condition means that a user with only the Read permission on the connection cannot get a policy of warren, also after a share. Option (a): the test program stops after the case that shows the condition. The work records the result and tells the owner. No test user gets the Write permission. Consequence: the questions Q3, Q4, Q6, and Q8 get no answer from the test. Acceptance items 1 and 2 are not met until the owner decides how users get the policies. The work of specification 06 can start. Option (b): the test continues, and `alice` and `bob` get the Write permission on the connection. Consequence: all cases run. But a person with the Write permission can open the files of each instance (P4). Thus the test passes with a configuration that gives each user the files of all users. E11 and E70 then do not show a separation that an administrator can use. Recommendation: option (a). Cause: a green run then always means that users with only the Read permission are separate from each other. The text of section 3.2 uses option (a) until the owner decides. |
| O11 | Owner decision: the test of path G (agent sessions). The only published image with agent programs needs a sign-in and a real model (open item O3). Option (a): the test has a simulated agent, `test/e2e/agent.py`. The policy `agent` registers it with the variable `OPEN_TERMINAL_ACP_AGENTS` (P21). Consequence: path G has a case in each run, with no real model. The work needs the facts of open item O14 first, one more policy, and one more file. Option (b): the test has no case for path G, and section 2 says so. The answer to Q4 for path G then comes only from the source lines (section 3.2, rule 3). Consequence: no more work. But a nightly run does not find a change of Open WebUI on path G. Path G then has only the tests with a simulated Open WebUI. Recommendation: option (a). Cause: the permanent test then sends a request on each of the seven paths, and no case has `SKIP` as its permanent result. Option (a) is possible only if fact (a) of open item O14 is true. The text of sections 4.5, 5.5, and 6 uses option (a) until the owner decides. |
| O12 | Owner decision: the Open WebUI version that the test proves after an update of the image. The documents give 0.13.4 as the minimum version. Option (a): the test has two images, the fixed minimum 0.13.4 and the newest version that Renovate proposes. Each image has its own job and its own artifact. Consequence: each run proves the minimum version and the newest version. But the test program must have the routes of the two versions (open item O4), and warren must implement an older protocol also. Option (b): the test has one image that moves. The minimum version in `protocol.md`, section 9.5, and in `feature-parity.md`, section 17, moves with it. Consequence: the documents always give a version that the test proves. But a new release of warren then has no proof for an older Open WebUI, and an administrator updates Open WebUI first. Recommendation: option (b). Cause: the owner rule of 2026-11-25 says that warren implements only the current protocol, and no older protocol (`protocol.md`, section 9.5). The text of sections 1, 2, 4.1, 6, and 8 uses option (b) until the owner decides. |
| O13 | Owner decision: how open item O3 of specification 04 gets its answer. That item has two parts. Part 1: the Open WebUI backend passes the code 1012 and its text to its client. Part 2: the browser client connects again after that code. This test has no browser (section 2). Option (a): cases E24 and E62 measure part 1 (Q8). Part 2 comes from a read of the browser files of version 0.13.4 (`src/lib/apis/terminal/socket.ts`, `XTerminal.svelte`). The work records the rule for each type of browser WebSocket in `protocol.md`, section 4.2.3. Consequence: the test needs no new program. Part 2 is a fact of the source, and each update of Open WebUI needs a new read (section 6). Option (b): the test gets a browser program for one case that shows part 2. Consequence: the real client proves part 2 in each run. But section 2 changes, and each run needs a browser program, its image, and more time. Option (c): a person does the check with a browser one time for each new version of Open WebUI, and records the result. Consequence: no new program. But the result depends on a person, and no run repeats it. Recommendation: option (a). Cause: each run gives the same result with no person, and `protocol.md` already has browser rules from the source. The text of sections 2, 3, 5, 5.3, and 5.7 uses option (a) until the owner decides. The read of option (a) was done on 2026-12-04: `protocol.md`, section 4.2.3. |
| O14 | Facts to get for case E40. Open Terminal starts the agent process, and Open WebUI handles its protocol messages (page of P20). Thus read `open_terminal/agents/` of Open Terminal 0.18.1 and `utils/agents/` of Open WebUI 0.13.4. The public specification of ACP version 1 gives the form of each message. (a) Open Terminal 0.18.1 reads the variable `OPEN_TERMINAL_ACP_AGENTS` (P21). (b) The messages that the agent gets when Open WebUI asks for the agents, and the messages in a session. Also the replies that Open Terminal and Open WebUI need. (c) The provider name of the agent with the ID `e2e` in the route `/agents/{provider}/sessions`, and the ID of its model in Open WebUI. Record the facts in `open-terminal-api.md`, section 3.9, and in `protocol.md`, section 4.7. If (a) is false, tell the owner: option (a) of open item O11 is then not possible. Answered on 2026-12-04 from the source code of Open Terminal 0.18.1 (`open_terminal/agents/sessions.py:45`, `:63-237`, `open_terminal/agents/acp.py:4-121`, `open_terminal/agents/discovery.py:16-112`, `open_terminal/agents/router.py:50-202`) and of Open WebUI 0.13.4 (`utils/agents/acp.py:10-30`, `:93-247`, `utils/agents/transport.py:34-126`, `utils/agents/runner.py:37-46`, `:148-161`, `utils/agents/session.py:11-16`). (a) True. Thus option (a) of open item O11 is possible. (b) See `open-terminal-api.md`, section 3.9, and `protocol.md`, section 4.7. (c) The provider is `acp-e2e`. The model ID is `agent:template%3Awarren%3Aagent:acp-e2e:e2e`, and its name is `acp-e2e/e2e`. The public specification of ACP version 1 was not read. The message forms come from the two sources. |
| O15 | Decided on 2026-12-08 by the owner: option (a). Conflict found on 2026-12-04 in the source code of Open WebUI 0.13.4 (`routers/templates.py:148-166`, `utils/terminals.py:298-303`). Steps 1 and 2 of E54 ask `admin` for the status of the instance of `alice` and of `bob` with the instance status route. That route gives no instance user to `find_terminal_connection`. Thus it gives the instance of the caller: `admin` gets the status of the own instance of `admin`, and not of `alice` or `bob`. Option (a): steps 1 and 2 read the status of the instances of `alice` and of `bob` from the instance list. `admin` also sends `GET files/cwd` to `personal`, and reads the status of the own instance with the status route. Consequence: the case uses only the calls of a manager, as the user interface does (`protocol.md`, section 4.6). Option (b): `alice` and `bob` read the status of their own instances with the status route. That route needs only the Read permission and a share. Consequence: the case shows the route for the owner of each instance, but the user interface of 0.13.4 never calls the route for a user with only the Read permission. Recommendation: option (a), because the case then shows the calls that the user interface makes. The text of E54 and the test program use option (a). |
| O16 | Decided on 2026-12-08 by the owner: option (a). Conflict found on 2026-12-04 in the source code of Open WebUI 0.13.4 (`routers/terminals.py:196-206`, `:718-729`). Open WebUI passes the code 1012 of warren to its client, but with no text. Thus the prediction of E24 (1012 with "The server restarts") and the pass condition of E62 (1012 with the text of `max_lifetime`) are not correct for the text. Rule 11 of section 3.2 applies: tell the owner. The decision about the notice is open item O10 of `specs/04-maximum-lifetime.md`. Option (a): E24 and E62 expect the code 1012 with an empty text at the client of Open WebUI. The text stays in the log of warren. Consequence: the test agrees with the source, and a person in Open WebUI does not see the cause. Option (b): E24 and E62 keep the text in their pass condition until the decision of open item O10 of specification 04. Consequence: E24 and E62 fail with Open WebUI 0.13.4 until that decision. Recommendation: option (a), because the test must show the behaviour of the real client, and the text is only information for the user (`specs/04-maximum-lifetime.md`, section 3.7). E24 must first measure the library part of Q8. The text of E24 and E62 and the test program use option (a): E24 expects the code 1012 and records the text that the client gets. E62 expects the code 1012, and it applies the answer to Q8 to the text of the reason `max_lifetime`: it expects the text of warren only if the client of E24 got the text of warren. If not, it expects the text that E24 measured. Open item O10 of specification 04 has the same decision: the code 1012 and the text of warren stay. |

## 10. Acceptance

1. `test/e2e/run.sh` ends with no `FAIL` line on a new kind cluster.
2. `protocol.md` has an answer to each question of section 3 (Q1 to Q8).
3. The nightly workflow is green for three nights. This is possible only after `e2e.yml` is on the default branch.
4. Each case fails when the function that it examines is off. Show this for E11 and E15 with a temporary change of warren. For E11, `resolveRoute` uses one fixed user ID for each request. For E15, the check `pol.Allows` in `resolveRoute` is off (`internal/proxy/proxy.go`).
5. Show the same for E19, E7, and E18 with a temporary change of the configuration. With a wrong ID in the `users` list of `tuned`, E19 fails. With `networkPolicy.enabled` = `false`, E7 fails. With `--allow-set-cookie=true` in the value `extraArgs`, the result of E18 for the page `/a` fails.
6. No case passes because of a change of an authentication rule or a header rule of warren (section 3.2, rules 6 and 7).
7. A manual start of `e2e.yml` for a branch that is not the default branch gives a green run. The Renovate procedure of section 6 needs this.
8. Each result of section 5 that has the word "Record" has a fixed value in this document and in the table `EXPECTED` of the program.
9. No case of the sequence has `SKIP` as its only possible result. Only step 4 of E25 can print `SKIP`. The answer to open item O8 of 2026-12-04 shows that its condition is false. Thus no case prints `SKIP`.
10. Case E62 is not a part of this acceptance. It is a part of the acceptance of specification 04.

Status of the acceptance on 2026-12-25:

- Item 1: the output of the test program in run 51797728508 of `e2e.yml` has no `FAIL` line. The script `run.sh` of that commit counted the last line `FAILED: none` as a failure. A later commit corrected the count.
- Items 3, 4, 5, and 7 need more runs.
- Item 8: each result has a fixed value, with the exception of the close code of E23 (section 5).
- Item 2: `protocol.md` has the answers to Q5 and Q7 from the source code of Open WebUI 0.13.4. For Q1 to Q4, Q6, and Q8, it has the results of the run of 2026-12-25. The answer to Q3 for `POST` stays the source prediction: since the work of specification 06, no case sends a make call that gets the status 403 (section 3, Q3).
- Item 6: this work changed no authentication rule and no header rule of warren.
- Item 9: in `openwebui.py`, the value `CLIENT_NAMES_RELAY_TARGET` is true. Thus step 4 of E25 does not print `SKIP`.
