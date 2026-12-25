# Protocol: how Open WebUI calls a terminal server

Status: research record. This document contains no design decisions that are final.

## 1. Sources and rules

| Item | Value |
|---|---|
| Repository | `github.com/open-webui/open-webui` |
| Version | `v0.13.4` |
| Commit | `0666e59d26a4d056e0bacee41742486badd71cf8` (2026-11-17) |
| License | Open WebUI License (BSD-3-Clause text with a brand clause). It is not MIT. |

All file paths in this document are relative to the root of that repository.
A reference such as `routers/terminals.py:353` means line 353 of `backend/open_webui/routers/terminals.py`.
Paths that start with `src/` are frontend files.

The facts with the date 2026-12-04 come from the source package `open_webui-0.13.4.tar.gz` of PyPI, SHA-256 `158c2447abf7892aafea6a6a54680ddc3ebb666665c7e9708d2b5b16a844406f`.
The owner selected this source on 2026-12-04. The package has the backend and the browser source (`src/`).
A reference such as `CHANGELOG.md:8`, `Dockerfile:79`, `package.json:165`, or `pyproject.toml:11` is a file at the root of the package. `backend/start.sh` is the start script of the image.

Clean-room rules that apply to this document:

- This document records facts about a wire protocol. It contains no copied source code.
- No person read the `open-webui/terminals` repository for this document.
- Where Open WebUI calls a management API on an orchestrator, this document records only the client side of the call.

The end-to-end test (2026-12-05):

- `specs/01-end-to-end-test.md` describes a test that sends requests through a real Open WebUI 0.13.4 to warren. Its files are in `test/e2e/`, and the workflow `.github/workflows/e2e.yml` runs it. `test/e2e/README.md` gives the procedure.
- The first complete run was on 2026-12-25 (run 51797728508 of `e2e.yml`). Each case passed. A fact with the words "result of 2026-12-25" comes from that run. Each other fact comes from the source code or from the public documentation.
- The table `EXPECTED` of `test/e2e/openwebui.py` has the value of each result with the word "Record" (specification 01, section 5). A different value makes the test fail. One value is absent: the close code that a client gets when a sandbox starts too slowly (case E23).

## 2. Terms

| Term | Meaning |
|---|---|
| Terminal server | An HTTP server that has the Open Terminal API. |
| Connection | One entry in the list of terminal servers in Open WebUI. An administrator makes it. |
| Plain connection | A connection that points to one Open Terminal server. |
| Orchestrator connection | A connection with `server_type` set to `orchestrator`. |
| Template | A record that the orchestrator keeps. It gives the name, scope, image, and limits of a terminal. |
| Instance | One sandbox that an orchestrator starts for a template and a context. |
| Context | The user ID, chat ID, and model ID that select an instance. |
| Session token | The JWT that Open WebUI gives to a browser after sign-in. |
| Connection key | The static secret in the `key` field of a connection. |
| Caller | The user that Open WebUI authenticated for a request. |
| Instance owner | The user whose instance a request uses. Usually this is the caller. |
| Tether | A reverse connection from the device of a user to Open WebUI, with a `tether://` URL. Warren does not use it. |

## 3. Connection configuration

An administrator sets connections in the administrator settings or in the environment variable `TERMINAL_SERVER_CONNECTIONS` (a JSON list, `config.py:375`).
The function is active only when `ENABLE_TOOL_SERVERS` is true (`env.py:1186`).
`ENABLE_TOOL_SERVERS` is true only when the two variables `ENABLE_PLUGINS` and `ENABLE_TOOL_SERVERS` are true. The default of each variable is true.
Open WebUI reads the value at each start. It is not a stored setting (`env.py:1180-1186`).
Open WebUI has no license check on these code paths. An orchestrator connection needs no license key in Open WebUI.

Fields of one connection (`routers/configs.py:313-330`):

| Field | Default | Use |
|---|---|---|
| `id` | empty | The selector that the browser uses in the URL. |
| `name` | empty | The name that the user sees. |
| `enabled` | `true` | Open WebUI ignores a disabled connection. |
| `url` | none | Base URL of the terminal server. Open WebUI removes a final `/` (`utils/terminals.py:36-37`). |
| `path` | `/openapi.json` | Path of the OpenAPI document for tool discovery. |
| `key` | empty | Connection key. |
| `auth_type` | `bearer` | Refer to section 5. |
| `forward_cookies` | `false` | If true, Open WebUI sends the browser cookies to the terminal server. |
| `config` | none | Object with `access_grants`, `chat_uploads`, `working_directory_context`, `user_shell_tools` (`src/lib/components/AddTerminalServerModal.svelte:53-56`). |
| `server_type` | none | `orchestrator`, `terminal`, or empty. Only `orchestrator` changes the behaviour. |

The model permits more fields (`routers/configs.py:329`).

Fields that the code reads (2026-12-04, `utils/terminals.py:26`, `:32-48`, `:72-84`, `:187-196`, `:375-385`, `:400`, `routers/terminals.py:282-293`, `:358-363`, `utils/tools.py:143-190`):

- `id`: `get_connection` finds the connection with this value.
- `url`: Open WebUI removes a final `/`.
- `key`: path F needs it. Without a key, Open WebUI replies with the status 503 and the text "A Terminals server key is required".
- `enabled`: the default is true.
- `server_type`: refer to section 3.1.
- `config.access_grants`: refer to section 3.3.
- `config.chat_uploads`: the values `filesystem` and `default`. Each other value, and no value, means `default` (`utils/terminals.py:26`, `:375-385`). With `filesystem`, the browser writes a file of the chat input into the working directory of the terminal (section 10.8). With `default`, the file goes to Open WebUI.
- `name`: the terminal list shows it only for a plain connection (`routers/terminals.py:286`). For a template, the terminal list shows `data.name` of the template, or else the template ID. The name of the connection is only in the reply of `GET /api/v1/terminals/templates/connections`. There the default is the ID (`routers/templates.py:65`).
- `forward_cookies` and `headers`: each template entry is a copy of the connection object. Thus paths A and D also read these two keys for a template terminal (`routers/terminals.py:358`, `utils/tools.py:160-163`, `:183-186`).
- `auth_type`: Open WebUI sets it to `bearer` for each template entry (`utils/terminals.py:195`, `:382`). Path F always sends the key as a bearer value (`utils/terminals.py:52-55`). Thus `auth_type` has no effect on an orchestrator connection.

How Open WebUI reads the variable `TERMINAL_SERVER_CONNECTIONS` (2026-12-04, `config.py:373-377`, `:2984`, `:43-46`, `models/config.py:143-149`, `:249-275`, `main.py:387-391`):

- Open WebUI reads the JSON text one time, when it imports `config.py`. It does no check of the keys, and it keeps the list as it is. Thus `id`, `server_type`, and `config` come from the variable with no change.
- A text that is not valid JSON stops the import. Then Open WebUI does not start.
- At each start, Open WebUI writes the value into its database only when the database has no row for the setting `terminal_server.connections`. After that, the stored row applies. Thus the variable applies only to a new database.
- When `ENABLE_PERSISTENT_CONFIG` is false, Open WebUI always uses the value of the environment and writes no row. The default is true (`config.py:3433-3440`, `models/config.py:135-145`, `:260-264`).
- When `RESET_CONFIG_ON_START` is true, Open WebUI removes all stored settings at the start. The default is false (`env.py:358`, `main.py:387-388`).

Open WebUI keeps the path part of `url` in each URL that it calls, also for WebSockets (`utils/terminals.py:36-37`, `routers/terminals.py:339`, `:647-664`).
Open WebUI does not send `key` to the browser.
Correction of 2026-12-04: Open WebUI sends `url` to the browser in the terminal list, for each terminal of a connection that has no `owner_id` (`routers/terminals.py:283-286`).
A template entry is a copy of the connection (`utils/terminals.py:188-196`). Thus the browser of each user who sees a warren terminal gets the internal URL of warren.

Open WebUI adds the headers in `TERMINAL_PROXY_HEADERS` (a JSON object, `config.py:380`) to each proxied HTTP response (`routers/terminals.py:445`).

### 3.1 How Open WebUI finds the server type

The "verify" operation in the administrator settings is `POST /api/v1/configs/terminal_servers/verify`. Only an administrator can call it.
Its body is one connection object (`main.py:827`, `routers/configs.py:365-412`). The operation does these steps (2026-12-04):

1. If `ENABLE_TOOL_SERVERS` is false, it replies with the status 403. If `url` is empty, it replies with the status 400.
2. It sends `GET {url}/api/v1/terminals/templates`. If the status is less than 400, the reply is `{"status": true, "type": "orchestrator"}`. The test is `resp.ok` of aiohttp. Thus a status from 300 to 399 also gives the type `orchestrator`.
3. If not, it sends `GET {url}/api/config`. If the status is less than 400, the type is `terminal`.
4. If not, it replies with the status 400 and the text "Failed to connect to the terminal server".

It sends `Authorization: Bearer <key>` only when `auth_type` is `bearer` or `session` and the connection has a key (`routers/configs.py:382-384`).
The time limit is `aiohttp.ClientTimeout(total=AIOHTTP_CLIENT_TIMEOUT)` (section 4.3).
The operation stores nothing.
The administrator interface keeps the result in `server_type` when the person saves the connection (`AddTerminalServerModal.svelte:69`, `:101`).
The dialog calls the operation only when `server_type` has no value (`AddTerminalServerModal.svelte:52`, `:80`, `:98-101`).

How a connection gets its type (2026-12-04):

- Open WebUI decides the type only from the stored value of `server_type`. The functions `is_terminal_orchestrator`, `get_connection`, and `list_template_connections`, and the start-up cache of OpenAPI documents, compare it with `orchestrator` (`utils/terminals.py:32-33`, `:80`, `:162`, `utils/tether.py:603-605`, `utils/tools.py:1503`).
- No code finds the type while Open WebUI operates. Only the "verify" operation returns a type.
- Thus a connection from the variable must have `server_type` = `orchestrator`. Without it, the connection is a plain connection. Warren then gets the calls of path E, and Open WebUI shows no template.
- With the field in the variable, the save of the public documentation (below) is not necessary for version 0.13.4.

Thus one URL cannot be an orchestrator connection and a plain connection at the same time. The reply to the first request decides the type.

The public documentation tells the administrator to open the connection in "Settings > Integrations" and to save it one time.
The cause, in the words of the page: "so Open WebUI detects it as an orchestrator".
Source: `https://docs.openwebui.com/features/open-terminal/terminals/`, read on 2026-12-04.
The installation document of warren gives this step (`install.md`, section 4).

### 3.2 Effects of `server_type: orchestrator`

- A user cannot select the connection directly. Open WebUI replies with status 409 (`utils/terminals.py:335-336`).
- Open WebUI gets the template list from the orchestrator. Each template becomes one terminal in the user interface (`utils/terminals.py:151-198`).
- The terminal ID has the form `template:{connection_id}:{template_id}`. Open WebUI percent-encodes the template ID (`utils/terminals.py:102-103`).
- Open WebUI sets `auth_type` to `bearer` for each template terminal (`utils/terminals.py:195`, `:382`, `AddTerminalServerModal.svelte:98`). No other authentication mode is possible.
- Open WebUI does not put the connection in the start-up OpenAPI cache (`utils/tools.py:1503`).

### 3.3 Access to a connection and to a template

Facts of 2026-12-04 (`utils/terminals.py:87-99`, `utils/access_control/__init__.py:106-143`, `:146-174`, `config.py:2161-2167`):

- Read access (`has_connection_access`): an administrator has it when `BYPASS_ADMIN_ACCESS_CONTROL` is true. With an empty `config.access_grants`, only an administrator has it. Each other user needs a grant with `permission` = `read`.
- Write access (`has_connection_write_access`): an administrator has it when `BYPASS_ADMIN_ACCESS_CONTROL` is true, or when `config.access_grants` is empty. Each other user needs a grant with `permission` = `write`.
- A grant agrees with a user when its permission is the permission of the check, and one of these conditions is true: `principal_type` is `user`, and `principal_id` is `*` or the ID of the user. Or `principal_type` is `group`, and the user is a member of that group.
- `BYPASS_ADMIN_ACCESS_CONTROL` comes from the variable of that name, or else from `ENABLE_ADMIN_WORKSPACE_CONTENT_ACCESS`. The default is true. It is a value of the module, and not a stored setting.
- Result for the configuration of `specs/01-end-to-end-test.md`, section 4.2 (one read grant for `*`): each user has read access. An administrator has write access only because `BYPASS_ADMIN_ACCESS_CONTROL` is true.
- With the value false, an administrator has no write access on that connection. Then the administrator cannot share a terminal, list the instances, or send an instance operation.

Which terminals a user sees (`utils/terminals.py:151-198`, `models/access_grants.py:598-640`, `routers/terminals.py:273-294`):

- Open WebUI keeps no record of a template. For each request for the terminal list, it gets the template list from the orchestrator.
- A user with write access on the connection sees each template.
- A user with only read access sees a template only when an access grant gives `read` on that template to the user, to `*`, or to a group of the user. The grant has `resource_type` = `terminal` and `resource_id` = the selector.
- A user with no access on the connection sees no template of it.
- Each path that uses a template calls `get_connection` first. That function needs read or write access on the connection (`utils/terminals.py:72-84`).
- Paths A, B, and C also need a read grant on the template for a user with no write access (`find_terminal_connection` and `require_terminal_access`, `utils/terminals.py:339-364`, `utils/tools.py:1605-1615`). Without the grant, the status is 403 with the text "Terminal access denied" (`utils/terminals.py:362-366`).

What Open WebUI stores for a template (`routers/templates.py:86-89`, `:114-116`, `:121-128`, `:142-143`, `models/access_grants.py:23-31`):

- Only rows of access grants, with `resource_type` = `terminal` and `resource_id` = the selector.
- After a make call: one read grant for the person who made the template.
- After a share: the grants of the share. A share replaces all grants of the template.
- After a delete call that the orchestrator accepted: no row.
- For a template that the orchestrator made, for example a warren policy, Open WebUI stores nothing until a share.
- The grants stay in Open WebUI when the template goes away from the orchestrator. The selector is their key.

### 3.4 Other variables of Open WebUI

Names and defaults in version 0.13.4 (2026-12-04). A variable with a setting key is a stored setting. Its value in the environment applies only to a new database (section 3).

| Variable | Default | Setting key | Reference |
|---|---|---|---|
| `OPENAI_API_BASE_URLS`, `OPENAI_API_KEYS` | Lists with `;` between the items. Without them, `OPENAI_API_BASE_URL` and `OPENAI_API_KEY` apply. | `openai.api_base_urls`, `openai.api_keys` | `config.py:320-332`, `:2974-2979` |
| `ENABLE_OLLAMA_API` | true | `ollama.enable` | `config.py:224` |
| `ENABLE_OPENAI_API` | true | `openai.enable` | `config.py:304` |
| `DEFAULT_USER_ROLE` | `pending` | `ui.default_user_role` | `config.py:1752` |
| `ENABLE_TITLE_GENERATION`, `ENABLE_TAGS_GENERATION`, `ENABLE_FOLLOW_UP_GENERATION` | true | `task.title.enable`, `task.tags.enable`, `task.follow_up.enable` | `config.py:2400-2404`, `:3270`, `:3340-3342` |
| `OFFLINE_MODE` | false. The value true sets `HF_HUB_OFFLINE=1` and turns the version check off. | None | `env.py:1198-1203` |
| `BYPASS_MODEL_ACCESS_CONTROL` | false | None | `env.py:842` |
| `ENABLE_TOOL_SERVERS`, `ENABLE_PLUGINS` | true | None | `env.py:1180-1186` |
| `BYPASS_ADMIN_ACCESS_CONTROL` | true | None | `config.py:2161-2167` |
| `ENABLE_PERSISTENT_CONFIG` | true | None | `config.py:3433-3440` |
| `RESET_CONFIG_ON_START` | false | None | `env.py:358` |
| `ENABLE_PASSWORD_VALIDATION` | false | None | `env.py:824` |
| `AIOHTTP_CLIENT_TIMEOUT`, `AIOHTTP_CLIENT_TIMEOUT_TOOL_SERVER` | No limit. Refer to section 4.3. | None | `env.py:598-602`, `:693-701` |

## 4. Call paths

Open WebUI calls a terminal server on seven paths (A to G).
The browser never calls the terminal server directly. The browser base URL is always `{WEBUI_API_BASE_URL}/terminals/{selector}` (`src/lib/apis/terminal/index.ts:186-188`).

### 4.1 Path A: HTTP proxy for the browser

Route: `/api/v1/terminals/{server_id}/{path}` and `/api/v1/terminals/{server_id}/chats/{chat_id}/{path}` (`main.py:862`, `routers/terminals.py:300-302`).
Methods: GET, POST, PUT, PATCH, DELETE, HEAD, OPTIONS (`routers/terminals.py:297`).

The browser sends these headers to Open WebUI (`src/lib/apis/terminal/index.ts:245-255`):

| Header | Value |
|---|---|
| `Authorization` | `Bearer <session token>` |
| `X-Terminal-User-Id` | The owner of a different instance. Only a manager of the terminal can use it. |
| `X-Session-Id` | Chat ID |
| `X-Terminal-Model-Id` | Model ID, only for a template with model scope |

Open WebUI then does these steps:

1. It authenticates the caller (`routers/terminals.py:307`).
2. It makes a context from the three headers and the `chat_id` path parameter (`routers/terminals.py:314-318`).
3. It finds the connection and makes sure that the caller has access (`utils/terminals.py:269-385`).
4. For a saved chat, it makes sure that the caller can write to the chat (`utils/terminals.py:298-304`).
5. It decodes the path a maximum of 8 times. It rejects a path that stays encoded (`routers/terminals.py:135-142`).
6. It rejects a path that contains `\`, tab, carriage return, or line feed (`routers/terminals.py:146`).
7. It resolves `.` and `..` segments. It rejects a path that goes above the root (`routers/terminals.py:149-154`).
8. It rejects a path that starts with `api/v1/policies`, `api/v1/status`, or `api/v1/terminals` with status 403 (`routers/terminals.py:48`, `:344-348`).
9. It makes a new set of request headers (`routers/terminals.py:353-399`). It copies only `Content-Type` from the browser request. Exception: for a request of the browser view, it also copies six more headers of the browser, `origin` included (section 8.1, `routers/terminals.py:384-394`, `:176-182`). Thus warren gets an `Origin` header on these HTTP requests.
10. It sends the request with a total timeout of 300 seconds and a connect timeout of 10 seconds (`routers/terminals.py:419`).

Request properties:

- Open WebUI copies the query string of the browser without changes (`routers/terminals.py:350-351`).
- Open WebUI sends the request body as a stream (`routers/terminals.py:424-425`).
- Open WebUI sends cookies only when `forward_cookies` is true (`routers/terminals.py:358`).
- Open WebUI does not follow redirects (`routers/terminals.py:434`).

Response properties:

- Open WebUI removes `transfer-encoding`, `connection`, `content-encoding`, `content-length`, `server`, and `date` (`routers/terminals.py:50-52`).
- Open WebUI sends the response as a stream when the content type contains `application/octet-stream`, `image/`, `application/pdf`, or `text/event-stream` (`routers/terminals.py:47`, `:464`).
- Open WebUI reads all other responses into memory first (`routers/terminals.py:478`).
- When Open WebUI cannot connect, it replies with status 502 and a JSON object with an `error` field (`routers/terminals.py:510-517`).

### 4.2 Path B: WebSocket proxy for the browser

Open WebUI has these WebSocket routes below `/api/v1/terminals/{server_id}`:

| Route | Path on the terminal server | Reference |
|---|---|---|
| `/events` | `events` | `routers/terminals.py:590-592` |
| `/desktop/stream` | `desktop/stream` | `routers/terminals.py:595-597` |
| `/desktop/audio` | `desktop/audio` | `routers/terminals.py:600-602` |
| `/execute` | `execute` | `routers/terminals.py:605-607` |
| `/execute/{process_id}/status` | `execute/{process_id}/status` | `routers/terminals.py:610-614` |
| `/api/terminals/{session_id}` | `api/terminals/{session_id}` | `routers/terminals.py:617-619` |
| `/browser/view/{sid}/{token}/{kind}` | `browser/view/{sid}/{capability}/{kind}` | `routers/terminals.py:218-270` |

`kind` is `ws`, `stream`, or `vnc` (`routers/terminals.py:224`).
The first six routes use the sequence of section 4.2.1. The browser view route uses the sequence of section 4.2.2.

#### 4.2.1 The six routes with a first message

1. Open WebUI accepts the WebSocket (`routers/terminals.py:634`).
2. The browser sends one text message. The message is a JSON object with `type: "auth"`, `token`, and `chat_id` (`src/lib/apis/terminal/socket.ts:42-57`).
3. The object can also have `instance_user_id`, `model_id`, `resume`, `cursor`, `flow_control`, and `process_info`.
4. Open WebUI waits a maximum of 10 seconds for this message (`routers/terminals.py:534`).
5. Open WebUI verifies the token and finds the connection (`routers/terminals.py:558-587`).
6. Open WebUI opens a WebSocket to the terminal server. The URL has the scheme `ws` or `wss` and the query parameter `user_id` (`routers/terminals.py:647-666`).
7. For `execute/...` routes, Open WebUI also copies the query parameters `offset` and `tail` (`routers/terminals.py:652-655`).
8. The upgrade request has `X-User-Id`, `X-Session-Id`, and the template headers (`routers/terminals.py:656`). It has no `Authorization` header. Refer to "Headers of the upgrade request" below.
9. Open WebUI sends one text message to the terminal server. The message is the JSON object from the browser with a different `token` value (`routers/terminals.py:682-687`).
10. When `auth_type` is `bearer`, the `token` value is the connection key. For all other values of `auth_type`, it is an empty string.
11. Open WebUI then copies text and binary messages in the two directions (`routers/terminals.py:700-732`).
12. Each 10 seconds, Open WebUI makes sure that the caller continues to have access. If not, it closes the WebSocket (`routers/terminals.py:734-744`).

Important: on these six routes the credential of the caller does not go to the terminal server. This is true for all authentication modes.

Important: Open WebUI changes only the `token` field of the first message. All other fields, and all subsequent messages, come from the browser without a check.

Close codes that Open WebUI sends to the browser on these six routes:

| Code | Cause | Reference |
|---|---|---|
| 4001 | Bad or late first message, or bad token | `routers/terminals.py:537-547`, `:567` |
| 4003 | Access denied, the function is off, or the connection has no URL | `routers/terminals.py:561`, `:577`, `:643` |
| 4004 | Connection not found | `routers/terminals.py:584` |
| 1011 | Failure of the terminal server. Open WebUI also changes the codes 1005, 1006, and 1015 from the terminal server to 1011. | `routers/terminals.py:713`, `:729`, `:732`, `:744`, `:762-765` |
| 1013 | A tether connection is offline | `routers/terminals.py:582` |
| Each other code of the terminal server, 1012 included | Open WebUI sends the same code, with no text | `routers/terminals.py:718-729` |

When the handshake with the terminal server fails with status 401, 403, or 404, Open WebUI sends the close code 4001, 4003, or 4004. For each other failure of the handshake it sends 1011 (`routers/terminals.py:762-765`).

Codes of the terminal server (2026-12-04, `routers/terminals.py:718-729`):

- When the WebSocket to the terminal server ends, Open WebUI reads its close code. It closes the WebSocket of the browser with that code.
- It changes only the codes 1005, 1006, and 1015 to 1011. If no code is known, it uses 1011.
- It gives no text to the close. Thus the text of the terminal server does not go to the browser.
- Only the closes of Open WebUI itself have a text (`routers/terminals.py:537-584`, `:643`, `:713`, `:732`, `:744`). The texts are: for 4001, "Expected auth message", "Auth timeout or invalid payload", and "Invalid token". For 4003, "Tool servers are disabled", the text of the refusal, and "Terminal server URL not configured". For 1013, "Tether is offline. Reconnecting.". For 4004, "Terminal server not found". For 1011, "Terminal connection interrupted. Reconnecting." and "Terminal access check unavailable. Reconnecting.".
- The close after a failed handshake (`:762-765`) and the last close (`:777-780`) have no text.

Answer to question Q8 of `specs/01-end-to-end-test.md` from the source (2026-12-04): when warren closes with the code 1012 and a text, the client of Open WebUI gets the code 1012 with no text.
Not known: the text that Starlette 1.3.1 and uvicorn 0.54.0 send for a close with no reason. These libraries are not a permitted source. Thus case E24 measured the code and the text.
Result of 2026-12-25 (cases E24, E62, and E86): the client gets the code 1012 with an empty text.
The codes 4003 (E22) and 4004 (E26) of warren also go to the client with no change.
The result for the notice of `specs/04-maximum-lifetime.md` is its open item O10.
The owner decided it on 2026-12-08: the code 1012 and the text stay (option (a)).

Headers of the upgrade request (question Q4 of `specs/01-end-to-end-test.md`, the part of the source, 2026-12-04):

- The upgrade request has only `X-User-Id`, `X-Session-Id`, and the template headers of `terminal_headers()` (`routers/terminals.py:656`).
- The call `ws_connect` gives only the URL, the headers, and `ssl`. It gives no `origin` argument (`routers/terminals.py:674-678`).
- The client session has no default headers. For a URL that does not start with `tether://`, `get_terminal_client` makes `aiohttp.ClientSession(**kwargs)`. These routes give no arguments (`utils/tether.py:871-874`, `routers/terminals.py:670-672`).
- `terminal_headers()` gives `X-Terminal-Template-Id` and `X-User-Id` for a template terminal, and `X-Terminal-Chat-Id` and `X-Terminal-Model-Id` when the context has them. For a connection with no template, it gives `X-User-Id` only when an instance user is set, or else no header (`utils/terminals.py:253-266`).
- `terminal_headers()` never adds the custom `headers` of the connection. Thus no setting can add a header to these upgrade requests.
- Result: the source of Open WebUI sets no `Origin` header on these upgrade requests. The `Origin` header of the browser stops at Open WebUI.
- Not known: if aiohttp 3.14.5 (`pyproject.toml:27`) adds an `Origin` header itself when the call gives no `origin` argument. The library is not a permitted source. Result of 2026-12-25 (case E20): warren accepts the upgrade request, thus it has no `Origin` header.

#### 4.2.2 The browser view route

1. Open WebUI verifies the browser view token in the path (`routers/terminals.py:221`). Refer to section 8.1.
2. Open WebUI opens a WebSocket to the terminal server. The URL has no query parameter (`routers/terminals.py:235-236`).
3. The upgrade request has `X-User-Id`, `X-Session-Id`, and the template headers (`routers/terminals.py:237`).
4. The upgrade request also has the `Authorization` value and the cookies that the browser view token contains (`routers/terminals.py:238-246`).
5. Open WebUI sends no first message. It copies the messages of the browser in the two directions (`routers/terminals.py:186-206`).
6. The maximum message size is 16 MiB (`routers/terminals.py:253`).

The `Authorization` value is the value of the path A request that made the browser session (`routers/terminals.py:486-494`).
In `bearer` mode it is the connection key. In `session` mode it is the credential of the caller at that time.

Close codes on this route: 4001 for each failure before Open WebUI accepts the WebSocket, 4004 for a handshake status of 401, 403, or 404, and 1011 for all other failures (`routers/terminals.py:223-233`, `:261-270`).

Correction of 2026-12-04: the code of the terminal server also goes to the browser on this route (`routers/terminals.py:196-206`).

- When the WebSocket to the terminal server ends, `relay_to_browser` closes the browser WebSocket with the code of the terminal server. It changes only 1005, 1006, and 1015 to 1011. It gives no text.
- A later close with the code 1011 in the `finally` block is inside `suppress(Exception)` (`routers/terminals.py:264-270`).
- Answer to question Q8 for this route from the source: the code 1012 with no text, if the second close has no effect after the first close. That is a fact of Starlette, and not of the permitted sources. Result of 2026-12-25 (case E24): the code 1012 with an empty text.

Headers of the upgrade request (question Q4, the part of the source, 2026-12-04):

- The headers are `X-User-Id`, `X-Session-Id`, the template headers, and `Authorization` when the data of the browser view token has it (`routers/terminals.py:237-239`).
- The client session gets only `cookies` and `trust_env` (`routers/terminals.py:242-248`).
- The call `ws_connect` gives the URL, the headers, `ssl`, and `max_msg_size`. It gives no `origin` argument (`routers/terminals.py:249-254`).
- Result: the source of Open WebUI sets no `Origin` header on this upgrade request. Result of 2026-12-25 (case E25): warren accepts the upgrade request, thus aiohttp adds no `Origin` header.
- The HTTP requests of the browser view are different: they have the `Origin` header of the browser (section 4.1, step 9).

#### 4.2.3 Browser retry rules

Correction of 2026-12-04: the earlier first rule of this section was "All browser WebSockets stop after the close codes 4001, 4003, and 4004. They try again after 1011 and 1013." That rule is not correct for each type. The table gives the rule of each browser WebSocket type in version 0.13.4.
This is option (a) of open item O13 of `specs/01-end-to-end-test.md`. Each update of Open WebUI needs a new read of these files.

| Browser WebSocket | Codes after which it stops | Behaviour for each other code, 1012 included | Reference |
|---|---|---|---|
| Interactive terminal (`api/terminals/{session_id}`) | 1000, 4001, 4003, 4004 | It connects again. The delay starts at 1 second and doubles to a maximum of 10 seconds. Output from the server sets the delay to 1 second again. Before each new WebSocket, it sends the path A request `GET /api/terminals/{session_id}`. If that request fails, the terminal shows the error and does not try again. | `src/lib/components/chat/XTerminal.svelte:40`, `:109-114`, `:190`, `:202-224`, `:229-237`, `src/lib/apis/terminal/index.ts:217-243` |
| `events` | Each code from 4000 to 4999 | It connects again, also after 1000. The delay starts at 1 second and doubles to a maximum of 30 seconds. A message sets the delay to 1 second again. | `src/lib/apis/terminal/events.ts:13`, `:22`, `:29-35` |
| `execute` and `execute/{process_id}/status` | 1000, and each code from 4000 to 4999 | It connects again. The delay starts at 1 second and doubles to a maximum of 30 seconds. Exception: if the stream got no message, and the caller gave a function `onUnavailable`, and the code is not 4001 or 4003, the stream stops and calls that function. The stream never sets its mark "message received" back to false. | `src/lib/apis/terminal/socket.ts:72-107` |
| `execute`, the list of processes of the terminal dock | As the row above | Only this stream has the function `onUnavailable`. That function stops the stream and starts HTTP polling (path A) each 1000 ms. It does not open the WebSocket again. The stream `execute/{process_id}/status` has no such function. | `src/lib/components/chat/TerminalDock.svelte:66-74`, `:189-203` |
| `desktop/stream` | Each code from 4000 to 4999. The text is "Desktop access denied. Reopen this tab." | It connects again after 2000 ms. Each attempt first sends the path A request `GET /desktop`. If that request fails, it shows the error and does not try again. | `src/lib/components/chat/Tabs/Desktop.svelte:63-74`, `:126-143` |
| `desktop/audio` | Each code | It does not connect again. It shows the message "Desktop audio unavailable." | `src/lib/components/chat/Tabs/DesktopAudio.svelte:40-43`, `:86`, `:94` |
| Browser view, kind `stream` | Each code from 4000 to 4999 | It connects again after `min(1000 * 2^(n-1), 10000)` ms for attempt n. At the third close in a sequence, it stops with "Chrome connection failed.". A frame or a state message sets the count to 0. | `src/lib/components/chat/Tabs/ChromeBrowser.svelte:192-197`, `:229`, `:238`, `:252-274` |
| Browser view, kind `vnc` | Each code from 4000 to 4999 | It connects again after 2000 ms. At the third close, it stops with "Chrome display connection failed.". The RFB event `connect` sets the count to 0. | `src/lib/components/chat/Tabs/ChromeBrowser.svelte:64-96` |
| Browser view, kind `ws` | Not applicable | No file of `src/` opens this kind. Only `stream` and `vnc` (`Browser.svelte:422`, `ChromeBrowser.svelte:64`). The script `runtime.js` of Open Terminal opens it in the page of the sandbox browser, and gives the code and the text to that page. It has no retry of its own (`open-terminal-api.md`, section 7.2). | Open Terminal `open_terminal/browser/runtime.js:74-76`, `:114` |

Result for the code 1012 (2026-12-04):

- The interactive terminal, `events`, the `execute` streams after their first message, `desktop/stream`, and the browser view kinds `stream` and `vnc` connect again after the code 1012.
- `desktop/audio` does not connect again after the code 1012. It also does not connect again after 1011 or 1013.
- The browser view kinds `stream` and `vnc` try a maximum of two more times. If warren and the sandbox do not answer in that time, the browser view fails.
- The interactive terminal and `desktop/stream` stop when their first path A request after the close fails. For the interactive terminal, that request is about 1 second after the close.
- The `execute` list stream changes to HTTP polling if it closes before its first message.
- A reconnect after 1012 for a WebSocket of the kind `ws` depends on the web page in the sandbox, and not on Open WebUI.
- The Open WebUI backend connects again on path G (section 4.7).

### 4.3 Path C: tool calls from the Open WebUI backend

When a model uses the terminal tools, the Open WebUI backend calls the terminal server (`utils/tools.py:1588-1733`).

How Open WebUI gets the tool list:

- Template terminal: Open WebUI sends `GET {url}/openapi.json` each time it gets the tools of the terminal. The request has the connection key and the template headers (`utils/tools.py:1618-1621`).
- Plain connection: Open WebUI uses a cache that it fills at start-up (`utils/tools.py:1640-1641`). Refer to path E.

Calls for each chat turn:

| Call | Time limit | Result of a failure | Reference |
|---|---|---|---|
| `GET {url}/openapi.json` (template terminal) | `AIOHTTP_CLIENT_TIMEOUT_TOOL_SERVER_DATA`, default 10 seconds | The chat turn fails with status 503. | `utils/tools.py:1753-1757`, `env.py:655-659`, `utils/middleware.py:2794` |
| `GET {url}/files/cwd` | 5 seconds | Open WebUI ignores the failure. | `utils/tools.py:1430-1446` |
| `GET {url}/api/config`, then `GET {url}/system` | 3 seconds for the two calls | Open WebUI ignores the failure. | `utils/tools.py:1467-1489` |
| One request for each tool call | `AIOHTTP_CLIENT_TIMEOUT_TOOL_SERVER`. The default is no limit. | The tool call fails. | `utils/tools.py:2038-2044` |

Open WebUI sends `GET {url}/system` only when the `/api/config` response has `features.system` (`utils/tools.py:1477`).
The OpenAPI document gives the method and path of each tool call.
A tool call follows redirects only when `AIOHTTP_CLIENT_ALLOW_REDIRECTS` is true. The default is false (`env.py:627`, `utils/tools.py:2054`).

Headers (`utils/tools.py:1650-1668`): `Content-Type: application/json`, `X-User-Id`, `Authorization` (refer to section 5), `X-Session-Id` (chat ID), and the template headers.

The time limit of a tool call (question Q5 of `specs/01-end-to-end-test.md`, 2026-12-04):

- The default of `AIOHTTP_CLIENT_TIMEOUT_TOOL_SERVER` is the empty string. Then the value of `AIOHTTP_CLIENT_TIMEOUT` applies (`env.py:693-701`).
- The default of `AIOHTTP_CLIENT_TIMEOUT` is empty, and that gives `None`: no time limit (`env.py:598-602`).
- A value of `AIOHTTP_CLIENT_TIMEOUT` that is not an integer gives 300 seconds. A value of `AIOHTTP_CLIENT_TIMEOUT_TOOL_SERVER` that is not an integer gives the value of `AIOHTTP_CLIENT_TIMEOUT`.
- A tool call of a template terminal goes through `execute_tool_server` (`utils/tools.py:1700-1722`, in `get_terminal_tools`). That function uses `aiohttp.ClientTimeout(total=AIOHTTP_CLIENT_TIMEOUT_TOOL_SERVER)` (`utils/tools.py:2038-2044`).
- Thus a tool call has no time limit by default. That is more than the 50 seconds that warren holds a request while a sandbox starts. The public documentation gives the same default (`specs/01-end-to-end-test.md`, P14).

### 4.4 Path D: helper calls from the Open WebUI backend

Open WebUI also calls the terminal server for file upload, file read, skills, the working directory, and the state of the user terminal (`utils/terminals.py:415-482`).
Known paths: `GET /files/cwd`, `POST /files/cwd`, `/files/upload`, `/files/view`, `/files/read`, `/skills`, `/skills/read`, `/api/terminals/user/output`.

This path uses a different function to make the headers (`utils/terminals.py:388-412`, `utils/tools.py:143-199`). It sends:

- `Authorization`. Refer to section 5.
- The custom `headers` of the connection, if the connection has them. Refer to section 6.4.
- When `ENABLE_FORWARD_USER_INFO_HEADERS` is true: the user information headers. Refer to section 6.3.
- The template headers, `Accept: application/json`, `X-User-Id`, and `X-Session-Id`.

The time limit is `AIOHTTP_CLIENT_TIMEOUT_TERMINAL` (`env.py:662-665`).
If the variable is not set, the value of `AIOHTTP_CLIENT_TIMEOUT_TOOL_SERVER_DATA` applies. If the two variables are not set, the limit is 60 seconds.
Some calls have a shorter limit of 5 seconds: the state of the user terminal and the read of `AGENTS.md` (`utils/terminals.py:546`, `:640`).

The source comment says that a terminal request can make a container before the response comes (`env.py:661`).
On a timeout, the user sees a message. The message says that it is possible that the start of the terminal is not complete (`utils/terminals.py:477-481`).

### 4.5 Path E: calls with no user

For a plain connection, Open WebUI calls the terminal server at start-up and after a configuration change (`utils/tools.py:1493-1548`). These calls have no user and no identity header.

| Call | Credential | Reference |
|---|---|---|
| `GET {url}{path}` for the OpenAPI document | The connection key when `auth_type` is `bearer` or `session`. No header in the other modes. | `utils/tools.py:1510-1520` |
| `GET {url}/api/config`, then `GET {url}/system` | The connection key only when `auth_type` is `bearer`. No header in the other modes. | `utils/tools.py:1540-1543` |

### 4.6 Path F: management API of an orchestrator

Open WebUI calls these paths only on an orchestrator connection (`utils/terminals.py:46-69`, `routers/templates.py`).
Each call has `Authorization: Bearer <connection key>` and no user headers. The value of `auth_type` has no effect.
If the connection has no key, Open WebUI replies with status 503 and does not call the orchestrator (`utils/terminals.py:47-48`).

| Method and path | Request data | Response fields that Open WebUI reads | Reference |
|---|---|---|---|
| `GET api/v1/terminals/templates` | none | List of objects with `id` and `data` | `utils/terminals.py:168` |
| `GET api/v1/terminals/templates/{id}` | none | `id`, `data` | `utils/terminals.py:147`, `:341` |
| `POST api/v1/terminals/templates` | `id` (UUID), `data` | `id`. Open WebUI makes the selector from the `id` of the reply. A reply with no `id` causes a failure (`KeyError`) in Open WebUI. | `routers/templates.py:82-94` |
| `PATCH api/v1/terminals/templates/{id}` | The body of the client with no change. The dialog sends the eight `data` fields, with no `id` and no `data` wrapper (section 4.6.1). | No field | `routers/templates.py:103-106` |
| `DELETE api/v1/terminals/templates/{id}` | none. No body. | No field | `routers/templates.py:115` |
| `GET api/v1/terminals/templates/{id}/instance` | Query: `user_id` always. `chat_id` only for a saved chat ID. `model_id` only when the template scope is `model`. Open WebUI does not send a parameter that has no value. | `status` | `routers/templates.py:161-165`, `utils/terminals.py:207-223` |
| `GET api/v1/terminals/templates/{id}/instances` | none | List of objects with `id`, `context_id`, `status`. Each item must be an object, and each `id` must be unique in the list. | `routers/templates.py:176-190`, `UserTerminalsModal.svelte:671-684` |
| `POST api/v1/terminals/templates/{id}/restart` | Body: `user_id`, `chat_id`, `model_id` | No field | `routers/templates.py:194-209` |
| `POST api/v1/terminals/templates/{id}/stop` | Same body | No field | `routers/templates.py:212-214` |
| `POST api/v1/terminals/templates/{id}/start` | Same body | No field | `routers/templates.py:217-219` |
| `POST api/v1/terminals/templates/{id}/reset` | Same body | No field | `routers/templates.py:222-224` |
| `DELETE api/v1/terminals/templates/{id}/instance` | Same body | No field | `routers/templates.py:227-229` |
| `GET api/v1/terminals/status` | none | `allowed_images`, `max_cpu`, `max_memory`, `max_storage`, `network_profiles` | `routers/templates.py:74`, `src/lib/components/chat/UserTerminalsModal.svelte:105-112`, `:616` |

Response rules:

- Open WebUI reads the body of each successful response as JSON and sends it to the browser (`utils/terminals.py:67`). Thus each response must have a JSON body. A response with status 204 causes a failure.
- A status of 300 or more is an error. Open WebUI does not follow redirects (`utils/terminals.py:46-69`).
- For a status of 400 or more, Open WebUI replies to its client with the same status. For a status from 300 to 399, it replies with the status 502 (`utils/terminals.py:61-66`).
- The text of that reply is the `detail` field of the JSON body of the orchestrator. If the body is not JSON, or has no `detail`, the text is "Terminals request failed".
- If Open WebUI cannot connect, or the time limit ends, it replies with the status 503 and the text "Terminals is unavailable" (`utils/terminals.py:68-69`).
- Open WebUI has no handler of its own for this error. `main.py:562` is a handler for a different error. Thus the client gets the default form of FastAPI: `{"detail": <text>}`.
- The time limit is 180 seconds (`utils/terminals.py:51`).
- Not known: aiohttp 3.14.5 possibly refuses to read a JSON body whose `Content-Type` is not `application/json`. Then a success reply gives the status 503, and an error reply loses its `detail`. The library is not a permitted source. Warren sends `Content-Type: application/json` on each reply of the management API (`internal/httpx/httpx.go`). Result of 2026-12-25 (case E5 of `specs/01-end-to-end-test.md`, and cases E80 to E86 of `specs/06-writable-templates.md`, section 10.2): Open WebUI reads the success replies and the `detail` of the error replies.

Call frequency:

- Open WebUI sends `GET api/v1/terminals/templates/{id}` each time it finds a template terminal (`utils/terminals.py:341`). It does not keep the result.
- This occurs for each path A request, for each WebSocket that opens, and each 10 seconds for each open WebSocket.
- It also occurs before each tool call (`utils/tools.py:1703-1706`) and for each helper call.
- Open WebUI sends `GET api/v1/terminals/templates` for each request for the terminal list (`routers/terminals.py:279`).
- If the read of one template fails, the user request fails.
- If the template list fails, Open WebUI writes a warning and leaves out all templates of that connection. The terminal list has the status 200 (`utils/terminals.py:167-171`).
- Open WebUI also sends `GET api/v1/terminals/templates/{id}` before each template operation: change, delete, read of one template, read and write of the access grants, instance list, instance status, and each instance operation (`template_connection`, `utils/terminals.py:140-148`).
- The one exception is the delete that Open WebUI sends after a make call when it cannot keep the access grant of the new template. That delete has no read before it (`routers/templates.py:86-92`).
- For a write call, Open WebUI then uses the `id` of that reply in the path (`routers/templates.py:105-106`, `:113-115`, `:175-176`, `:195-199`). Thus the `id` of the reply must be the requested ID.
- `utils/terminals.py` calls `server_request` only at lines 147 (`template_connection`), 168 (template list), and 341 (`find_terminal_connection`). This confirms the call frequency above (2026-12-04).

Question Q6 of `specs/01-end-to-end-test.md` (2026-12-04):

- The only backend code that calls `GET api/v1/terminals/templates/{id}/instance` is the Open WebUI route `GET /api/v1/terminals/templates/{terminal_id}/instance` (`routers/templates.py:148-166`, `routers/terminals.py:45`, `main.py:862`). A search of `backend/open_webui` for `/instance` finds only `routers/templates.py:148`, `:163`, `:169`, `:176`, `:199`, and `:227`.
- Before a request of path A, B, or C, Open WebUI sends only `GET api/v1/terminals/templates/{id}` (`utils/terminals.py:341`). It sends no `/instance` call.
- The only browser file that calls the instance status route is `TerminalMenu.svelte` (`src/lib/components/chat/MessageInput/TerminalMenu.svelte:73-83`, `:244-245`, `:277`). It sends `chat_id` (saved chats only) and `model_id` in the query.
- The menu gives this function to `TerminalItemMenu` only for a terminal that the person manages and that Open WebUI can reach. "Manages" means that the connection is in the reply of `GET /api/v1/terminals/templates/connections`: write access.
- `TerminalItemMenu` calls the function each time the person opens the menu of the terminal (`src/lib/components/chat/MessageInput/TerminalItemMenu.svelte:18-38`).
- Thus the answer to Q6 from the source is no. Warren gets `GET api/v1/terminals/templates/{id}/instance` only when a client calls the Open WebUI route, for example when a manager opens the menu of a terminal.
- Result of 2026-12-25 (cases E10, E20, and E30): the log of warren has no such call in the time of a request of path A, B, or C.

Data rules that the client shows:

- `context_id` has the form `kind:value`. `kind` is `user`, `chat`, or `model` (`routers/templates.py:178-190`).
- The value `default` is the `context_id` of the shared instance of a template with no scope (`UserTerminalsModal.svelte:267-268`).
- The instance `status` value `running` means that the instance operates. The user interface shows all other values as "Stopped" (`UserTerminalsModal.svelte:684`).
- `allowed_images` is one string with commas between the items. The user interface ignores an item that contains `*` (`UserTerminalsModal.svelte:105-108`).
- `max_cpu` can be a JSON number or a string. The dialog uses `Number(max)` (2026-12-04). The user interface accepts a number for the CPU limit, for example `0.5` (`UserTerminalsModal.svelte:154`). The item after the next item gives the forms that it accepts.
- `max_memory` and `max_storage` must be strings: a number with an optional unit, for example `512Mi` or `2Gi` (`UserTerminalsModal.svelte:145-161`). The dialog calls `.trim()` on them. Another JSON type causes a `TypeError` in the dialog (2026-12-04).
- The size check of the dialog ignores the case of the letters, and it permits a space and a `b` after the unit. It gives `m` the value 10^6. The CPU check accepts each finite number of `Number(value)`, for example `.5` and `1e-1` (`UserTerminalsModal.svelte:145-161`). Thus the dialog accepts texts such as `2gi`, `2 Gi`, `2GB`, `512m`, and `.5`. Kubernetes reads `512m` as 0.512 bytes. Warren refuses these texts with the status 422 (`specs/06-writable-templates.md`, section 6).
- `network_profiles` is a list of strings (`UserTerminalsModal.svelte:616`).
- An instance operation body always has the three keys. A key with no value is null (`routers/templates.py:35-38`, `:196`).
- For a shared instance, `user_id` in an operation body is the ID of the manager that sends the operation (`routers/templates.py:196`).

Fields of template `data` that the Open WebUI user interface sends (`UserTerminalsModal.svelte:207-226`):

| Field | Meaning |
|---|---|
| `name` | The name that the user sees. Mandatory. A JSON string, with no white space at the ends (`name.trim()`). |
| `scope` | `user`, `chat`, `model`, or null. Null means one shared instance (`UserTerminalsModal.svelte:49-54`). Open WebUI rejects all other values with status 422 (`utils/terminals.py:210-212`). |
| `image` | Container image as a JSON string, or null. |
| `cpu_limit` | CPU limit as a JSON string, or null. Never a JSON number (section 4.6.1). |
| `memory_limit` | Memory limit as a JSON string, or null. |
| `storage` | Storage size as a JSON string, or null. |
| `network_profile` | Name of a network profile as a JSON string, or null. |
| `env` | Object of environment variables with string values, or null. The user interface gives special fields to `OPEN_TERMINAL_START_DIR` and `OPEN_TERMINAL_SETUP_SCRIPT` (`UserTerminalsModal.svelte:56-57`). |

#### 4.6.1 The template calls of the dialog (question Q7)

Answers to question Q7 of `specs/01-end-to-end-test.md` and to open item O2 of `specs/06-writable-templates.md`, from the source (2026-12-04).

The routes: the browser calls the template routes of Open WebUI below `/api/v1/terminals/templates`. The router of the templates has the prefix `/templates` in the router of the terminals, and that router has the prefix `/api/v1/terminals` (`routers/terminals.py:25`, `:45`, `main.py:862`). Section 10.4 lists the routes.

(a) The JSON type of `cpu_limit`:

- The CPU field of the dialog is a text input. It is bound to a string variable. `payload()` sends `cpu.trim() || null`. `memory_limit`, `storage`, `image`, and `network_profile` have the same form. `name` is `name.trim()`. `scope` is the scope or null. `env` is an object of strings or null (`UserTerminalsModal.svelte:80`, `:206-224`, `:547-554`).
- Thus the browser always sends `cpu_limit` as a JSON string, for example `"0.5"`, or null.
- The backend does not examine or change `data`. The make form has `data: dict`, and the change route takes `body: dict` and sends it to the orchestrator as it is (`routers/templates.py:28`, `:83`, `:103-106`).
- Thus a different client of Open WebUI can send each JSON type in `data`, for example a number for `cpu_limit`, or keys that are not known. The orchestrator must examine each field itself.
- The dialog copies `data.cpu_limit`, `data.memory_limit`, and `data.storage` of a template read reply into string variables with no change. Reactive statements then call `.trim()` on them. `payload()` also calls `.trim()` on the values of the image, the network profile, and the name (`UserTerminalsModal.svelte:110-112`, `:145-158`, `:191-198`, `:215-221`).
- Thus in a template read reply, `name`, `image`, `cpu_limit`, `memory_limit`, `storage`, and `network_profile` must be JSON strings or null. Another type, for example a JSON number, causes a `TypeError` in the edit dialog. The type `templateData` of `internal/api/api.go` already uses `*string`.

(b) The body of `PATCH`:

- The browser sends the full result of `payload()`: the eight `data` fields `name`, `scope`, `image`, `cpu_limit`, `memory_limit`, `storage`, `network_profile`, and `env`. A field that is empty in the dialog is null. The body has no `id` and no `data` wrapper (`UserTerminalsModal.svelte:206-232`).
- The backend sends this body to the orchestrator with no change (`routers/templates.py:103-106`).
- The body never has `idle_timeout_minutes` or `max_lifetime_minutes`: `payload()` makes only the eight keys.
- No call of Open WebUI sends a `PATCH` body with a `data` wrapper.

(c) The status values for which the user interface shows the `detail` text:

- The browser function `templatesApi` throws an error for each reply with a status that is not from 200 to 299. The text is `detail` when `detail` is a JSON string. Otherwise the text is "Terminal request failed". The function does not examine the status value (`src/lib/apis/terminal/index.ts:851-864`).
- Thus the user interface shows the `detail` text of the orchestrator for each error status, when `detail` is a JSON string. A `detail` that is an object or a list gives only "Terminal request failed".
- The backend gives that text to the browser as described in the response rules above (`utils/terminals.py:61-69`).
- Where the text appears (`UserTerminalsModal.svelte:164-174`, `:226-245`, `:247-259`, `:309-324`, `:338-352`, `:354-356`, `:394-396`, `TerminalMenu.svelte:104-111`): an error of a save (`POST`, `PATCH`), of the read of one template, or of a delete shows as a paragraph with `role=alert` at the top of the dialog. An error of an instance operation in the dialog shows as a message `<instance name>: <text>`. An error of a share shows as a message `Error: <text>`. An error of a lifecycle operation of the terminal menu shows as a message with the text.
- The browser shows no error text for the status call and for the instance status call. The dialog and `TerminalItemMenu` change such an error to null (`UserTerminalsModal.svelte:128-132`, `TerminalItemMenu.svelte:35-39`).

(d) The text form of the template ID:

- The browser makes the ID. The dialog imports `v4` from the npm package `uuid` (version range `^11.1.1`) and sends `id: uuidv4()` in the body of `POST /api/v1/terminals/templates` (`UserTerminalsModal.svelte:4`, `:235-239`, `package.json:165`).
- The backend declares `CreateForm.id` with the type `UUID` of pydantic 2.13.4. It accepts each UUID version, not only version 4. It sends `str(body.id)` to the orchestrator (`routers/templates.py:25-28`, `:82-84`, `pyproject.toml:11`).
- `str()` of a Python UUID always gives 36 characters: lower-case hexadecimal digits in groups of 8, 4, 4, 4, and 12, with hyphens (Python 3.13 standard library, `uuid.py:283-286`).
- Thus the `id` of each make call that Open WebUI sends to the orchestrator has this form, also when the client of Open WebUI is not the browser.
- Not known: which input forms pydantic 2.13.4 accepts (upper case, no hyphens, braces, `urn:`). The output form is the same for each accepted input.
- After the make call, Open WebUI makes the selector from the `id` of the reply. If the write of the access grant fails, Open WebUI sends `DELETE` for that ID to the orchestrator (`routers/templates.py:82-94`). Thus the success reply must have the `id` of the request.
- Open WebUI percent-encodes the template ID in the selector and in each path to the orchestrator (`quote` with `safe=""`). `split_template_id` refuses a selector that does not give the same text again (`utils/terminals.py:102-103`, `:114-126`, `routers/templates.py:41-42`). A UUID has no character that `quote` changes.

The replies of warren to the write calls, with `templates.enabled: true` (`specs/06-writable-templates.md`, sections 5.2 to 5.4 and 5.6):

- `POST`: the status 200 with the template and the `id` of the request. Open WebUI then gives the status 201 to its client.
- `PATCH`: the status 200 with the changed template.
- `DELETE`: the status 200 with `{"id": ..., "deleted": true}`. If pods or volumes of the template stay after 60 seconds, the body is `{"id": ..., "deleted": false, "pending": true}`. The status is 200 because Open WebUI removes the access grants only after a success, and the delete always continues.
- An error reply has a JSON string in `detail`. Thus the user interface shows the text of warren. The texts are fixed, and they contain no text of the request.

Other facts of the template calls (2026-12-04, `routers/templates.py:54-118`, `:148-229`):

- The status call: Open WebUI permits `GET /api/v1/terminals/templates/connections/{connection_id}/status` only with write access on the connection. Otherwise the reply is 403 "Creation is not allowed". Then it sends `GET api/v1/terminals/status`. Thus only a manager of the connection causes the status call.
- `GET /api/v1/terminals/templates/connections` returns the orchestrator connections on which the user has write access. It sends no call to the orchestrator.
- The instance status route needs only read access to the terminal (`find_terminal_connection`). It gives no instance user to that function. Thus it gives the instance of the caller. A manager gets the instance of a different user only through a saved chat of that user (`utils/terminals.py:298-303`).
- The instance operations and `DELETE .../instance` need write access on the connection (`template_connection(user, terminal_id, 'write')`). A user with no write access gets 403 "Terminal connection write access required" before each call to the orchestrator (`utils/terminals.py:140-145`).
- For a manager, Open WebUI first sends `GET api/v1/terminals/templates/{id}`. It then makes the body with `get_terminal_context`: `{user_id, chat_id, model_id}`. `user_id` is the value of the body, or the ID of the caller. `chat_id` is null unless it is a saved chat ID. `model_id` is null unless the scope is `model` (`utils/terminals.py:201-223`).
- For the scope `chat` with no saved chat ID, or the scope `model` with no `model_id`, Open WebUI replies with 409 after that `GET`, and sends no operation call. A scope that is not null, `user`, `chat`, or `model` gives 422.
- The manager dialog sends `instance.context` as the body of an operation, for example `{"user_id": "..."}` (`UserTerminalsModal.svelte:309-316`). The terminal menu sends `{chat_id, model_id}`, with no `user_id` (`TerminalItemMenu.svelte:68-87`). The reply of the orchestrator goes back with no change.
- The terminal menu shows Restart, Stop, and Start only for a terminal that the person manages (`TerminalMenu.svelte:60-83`, `:104-111`, `:275-284`, `TerminalItemMenu.svelte:32-33`, `:68-87`). It shows Restart and Stop when `status` is `running`, and Start for each other value.
- The instance list: Open WebUI reads the reply as a list and calls `row.get('context_id')` on each item. It always adds `context`: `{"<kind>_id": value}`, or `{}` when `context_id` has no value after `:`. It adds `label` only for the kinds `chat` (chat title), `user` (user name), and `model` (model name or value). It adds `user_name` only for the kind `chat` (owner name) (`routers/templates.py:169-191`).
- For `context_id` = `default` the context is `{}`. An operation from the dialog then has the ID of the manager as `user_id`.
- `DELETE` of a template sends `DELETE api/v1/terminals/templates/{id}` with no body. Only after a success does Open WebUI remove all access grants of the selector. Thus after a refusal of the orchestrator, the grants stay (`routers/templates.py:113-118`).
- The make call replies to the browser with the status 201, with the reply of the orchestrator and `terminal_id`. `PATCH` and `DELETE` give the JSON body of the orchestrator with no change (`routers/templates.py:77-94`, `:103-118`).

The template calls of a person for a template of a different person (2026-12-05, the second fact of open item O3 of `specs/06-writable-templates.md`):

- Open WebUI keeps no owner of a template. After a make call, it stores only one access grant `read` for the person who made the template (`routers/templates.py:86-89`).
- The read of one template, the change, the delete, the read and the write of the shares, the instance list, and each instance operation call `template_connection(user, terminal_id, 'write')` (`routers/templates.py:99`, `:105`, `:113`, `:123`, `:133`, `:175`, `:195`).
- `template_connection` examines only the write access on the connection (`has_connection_write_access`). It does not examine the person who made the template (`utils/terminals.py:140-148`).
- Thus a person with write access on the connection can read, change, and delete each template of the connection, and replace its shares. That person can also list the instances of each template and send each instance operation.
- An instance operation uses the `user_id` of the request body, or else the ID of the caller (`body.user_id or user.id`). Open WebUI does not examine that the caller is the owner of the instance (`routers/templates.py:196`).
- A person with write access sees each template of the connection in the terminal list (`utils/terminals.py:164`, `:173-183`).
- A person with only read access gets the status 403 "Terminal connection write access required" for each of these calls, before Open WebUI calls the orchestrator (`utils/terminals.py:143-145`). The instance status route is the exception: it needs only read access and a read grant on the template (section 4.6, "Other facts of the template calls").

The accounts that get the variables of `data.env` from Open WebUI (2026-12-05, the third fact of open item O3 of `specs/06-writable-templates.md`):

- The read of one template gives the reply of the orchestrator to the client with no change, with `data.env` (`routers/templates.py:97-100`). The replies of the make call and of the change call are also the replies of the orchestrator (`routers/templates.py:94`, `:106-108`). These routes need write access on the connection (`utils/terminals.py:140-145`).
- The terminal list gives each user only `id`, `url`, `name`, `template_id`, `scope`, and `config.chat_uploads` (`routers/terminals.py:282-290`). `list_template_connections` takes only `name` and `scope` from `data` (`utils/terminals.py:184-197`).
- The other backend readers of a template use only `data.name` and `data.scope` (section 4.6, open item O5 of `specs/04-maximum-lifetime.md`), and they give no template data to a client.
- Thus only an account with write access on the connection gets `data.env` from Open WebUI. A user with only read access and a share of the template gets no variable from Open WebUI.

Fields of template `data` that the documentation names, and that the dialog of Open WebUI does not send:

| Field | Meaning |
|---|---|
| `idle_timeout_minutes` | The idle time of the template, in minutes. The value 0 turns the idle stop off for that template. |
| `max_lifetime_minutes` | The maximum lifetime of the template, in minutes. The value 0 turns the maximum lifetime off for that template. |

The source is the public documentation: `docs.openwebui.com/features/open-terminal/terminals/orchestration/`, section "Idle Cleanup, Lifetime and Scheduled Resets", read on 2026-11-28 and on 2026-12-04.
The page `docs.openwebui.com/features/open-terminal/terminals/orchestration/creating-terminals` lists the fields of the dialog. The two fields are not in that list (read on 2026-12-04).
The documentation does not give the place of the fields in a reply.
The documentation names no field of the template data for the reset schedule (read on 2026-12-04). Warren gives no field for it ([policies.md](policies.md), section 4.3.8).

Warren gives the two fields in the `data` of each template of the two template read calls. This place is a decision of warren.

- Each field is a JSON integer, and it is never null. It shows the value in effect: the value of the policy after the `defaults` of the policy file apply, or else the value of the flag `--idle-timeout` or `--max-lifetime`. This is the value that the reaper uses.
- Warren rounds a time up to the next minute. The value 0 means that the function is off.
- The two fields are output only.

Open item O5 of `specs/04-maximum-lifetime.md`, from the source (2026-12-04):

- The backend reads only `id`, `data.name`, and `data.scope` of a template reply: in the list, in `find_terminal_connection`, in `get_terminal_context`, and in the automations (`utils/terminals.py:172`, `:187-194`, `:210-212`, `:342`, `:379`, `utils/automations.py:214`).
- The backend has no check that refuses a key of `data` that it does not know.
- The terminal list of the browser has fixed keys only (`routers/terminals.py:282-290`). It does not have the keys of `data`.
- `GET /api/v1/terminals/templates/{terminal_id}` gives the template of the orchestrator to the dialog with no change (`routers/templates.py:97-100`). The dialog reads only the eight fields of the table above (`UserTerminalsModal.svelte:191-202`).
- No other line of `src/` or of `backend/` has the names `idle_timeout` or `max_lifetime`.
- Thus Open WebUI 0.13.4 operates with the two fields. The user interface does not show them and does not send them back. The two fields are JSON integers, and that has no effect. Only the eight fields of the dialog must keep their JSON types (section 4.6.1, item (a)).
- Cases E2, E3, and E10 of the end-to-end test passed on 2026-12-25.

Open WebUI keeps the access grants for a template in its own database (`routers/templates.py:87-89`, `:131-145`). The orchestrator does not get them. Refer to section 3.3.
A user cannot call the management API through path A, because Open WebUI blocks the `api/v1/...` prefixes (section 4.1, step 8).

### 4.7 Path G: agent sessions from the Open WebUI backend

The Open WebUI backend starts coding agents on the terminal server and connects to them directly (`utils/agents/transport.py`). The browser has no route for this WebSocket.

- `GET {url}/agents` finds the installed agents. The query can have `provider` and `cwd` (`utils/agents/discovery.py:36-47`).
- `POST {url}/agents/{provider}/sessions` starts a session, and `DELETE {url}/agents/sessions/{id}` stops it (`utils/agents/transport.py:60`, `:184`). The time limit is 30 seconds (`utils/agents/transport.py:42`).
- A WebSocket to `{url}/agents/sessions/{id}/connect` carries the agent data (`utils/agents/transport.py:86-92`). The maximum message size is 20 MiB. The backend sends a heartbeat each 20 seconds.

The headers are the headers of path D (`utils/agents/transport.py:34-38`). On this path the WebSocket upgrade request has the `Authorization` header.
The first WebSocket message has `type: "auth"`, `cursor`, and `token`. The `token` value is the bearer value of the `Authorization` header (`utils/agents/transport.py:95-96`).
Thus in `session` mode, the credential of the caller goes to the terminal server on this WebSocket.

The facts below are from 2026-12-04. They are the Open WebUI part of open item O14 of `specs/01-end-to-end-test.md`. The Open Terminal part is in `open-terminal-api.md`, section 3.9.
The message forms come only from the two sources. The public specification of ACP version 1 was not read.

Headers of the upgrade request (question Q4, the part of the source):

- The call `ws_connect` gives `headers=self.headers`, `ssl`, `max_msg_size` of 20 MiB, and `heartbeat` of 20 seconds. It gives no `origin` argument (`utils/agents/transport.py:86-92`).
- `TerminalTransport.resolve` makes `self.headers` with `resolve_terminal_connection` (`utils/agents/transport.py:34-38`, `utils/terminals.py:388-412`). That function calls `build_tool_server_headers` (`utils/terminals.py:400-405`). Then it adds the template headers, `Accept`, `X-User-Id`, and `X-Session-Id` (`utils/terminals.py:406-410`).
- `build_tool_server_headers` copies each key of the custom `headers` of the connection, with each name, after the template variables (`utils/tools.py:186-189`). The connection model permits the key `headers` (`routers/configs.py:313-329`).
- Result: with no custom headers, the source of Open WebUI sets no `Origin` header on path G. If an administrator adds a key `Origin` to the custom headers, the upgrade request has that header, and warren refuses it. Result of 2026-12-25 (case E40, no custom headers): warren accepts the upgrade request, thus aiohttp adds no `Origin` header.

Discovery of the agents:

- For `GET /api/models?terminal_id=...&chat_id=...`, Open WebUI calls `GET {url}/files/cwd` (path D) only when the request has no `cwd` parameter (`main.py:874-942`, `utils/terminals.py:415-482`). The browser sends `cwd` only for a new chat in a folder with the same terminal (`src/lib/apis/index.ts:7-31`).
- Then it sends `GET {url}/agents`, with `cwd` when it has a value (`utils/agents/discovery.py:36-79`). The probes of all agents run at the same time in Open Terminal. Each probe has a limit of 20 seconds.
- It returns no agent when the request fails, or when `protocol_version` is not 1. A status that is not from 200 to 299 also gives no agent, with no log record. It keeps only the agents with `available` = true. It writes each other failure only at the debug level ("Agent discovery unavailable").
- Thus an absent agent model gives no error at `/api/models`. The model is only absent from the list.
- The model ID is `agent:`, the terminal ID percent-encoded with `quote(..., safe="")`, `:`, the provider, `:`, and the model ID of the agent. The name is `<provider>/<model>` (`utils/agents/session.py:11-16`, `utils/agents/discovery.py:55-56`).
- Example: for the template `agent` of the connection `warren` and the agent `e2e`, the ID is `agent:template%3Awarren%3Aagent:acp-e2e:e2e`, and the name is `acp-e2e/e2e`.
- Open WebUI uses its generic ACP runner for each provider whose name starts with `acp-` (`utils/agents/runner.py:37-39`).

The completion request for an agent model (`utils/agents/runner.py:42-46`, `:149`, `main.py:1112-1140`, `:1249-1265`, `:1296`, `:1828-1850`, `:1931`):

- It needs a saved chat ID. Otherwise the text is "Agent conversations require a saved chat".
- It must not have `assistant_message_id`. Otherwise the text is "Continue an agent conversation with a new message".
- `request_id` is the message ID. With no field `message_ids`, it is the form field `id`. With `message_ids`, it is the `message_id` of that entry, and Open WebUI removes `id`.
- An agent request must have exactly one entry in `message_ids`, with the `model_id` of the model. Otherwise the status is 400 with "Use one agent at a time in a conversation".
- A model ID that starts with `agent:` must give 4 parts with `split(':', 3)`. Otherwise the status is 400 with "Invalid agent model".
- Open WebUI then calls the discovery again with the form data as metadata: the form must have `terminal_id`, and `chat_id` for `X-Session-Id`. The provider is the third part. For an existing chat, `cwd` is None, thus Open WebUI calls `/files/cwd` first.
- If the result does not have the same model ID, the status is 400 with "Agent model is unavailable in the selected terminal".

Start and end of a session:

- Open WebUI sends `POST {url}/agents/{provider}/sessions` with the body `{request_id, cwd, model, resume: null, resume_at: null, fork: false, instructions, approval_mode}`. It sends the headers of path D, and `X-Session-Id` = the chat ID. The time limit is 30 seconds (`utils/agents/runner.py:148-161`, `utils/agents/transport.py:40-63`, `utils/terminals.py:388-411`).
- At the end, it sends `DELETE {url}/agents/sessions/{id}` (`utils/agents/transport.py:184`).

Frames of the WebSocket `/agents/sessions/{id}/connect` (`utils/agents/transport.py:86-118`, `:186-188`):

- First frame: `{"type": "auth", "token": <value of Authorization without "Bearer ">, "cursor": <cursor, 0 at the start>}`. Then Open WebUI sends again each input that has no acknowledgement.
- From Open WebUI: `{"type": "input", "sequence": n, "data": "<one JSON line>\n"}`, and `{"type": "ack", "sequence": <cursor>}` after each output.
- To Open WebUI: `{"type": "output", "sequence": n, "data": "<one line of stdout>"}`, `{"type": "ack", "sequence": n}`, and `{"type": "exit", "code": ..., "error": ...}`.
- Open WebUI 0.13.4 never sends `{"type": "eof"}`. No code calls `TerminalTransport.end_input`.
- After each close of this WebSocket, the loop raises `ConnectionError` and catches it. Open WebUI waits 1 second and connects again. It stops with "Agent environment disconnected" only after 60 seconds with no message (`utils/agents/transport.py:74`, `:100-104`, `:118-126`).
- Thus path G connects again after the code 1012, and after each other code, if warren answers again in approximately 60 seconds after the last message.

ACP messages in a session, from Open WebUI to the agent (`utils/agents/acp.py:10-30`, `:93-247`):

1. ID 1, `initialize`, with `{protocolVersion: 1, clientInfo: {name: "open_webui", version: "1"}, clientCapabilities: {fs: {...false}, terminal: false, elicitation: {form: {}}}}`. The result must have `protocolVersion` 1.
2. ID 2, `session/new`, with `{cwd, mcpServers: []}`. The result must have `sessionId`.
3. ID 3, `session/set_model` with `{sessionId, modelId}` when the result of `session/new` has `models`, or `session/set_config_option` when `configOptions` has a model entry. With neither, the turn fails with "Agent did not advertise model selection".
4. ID 4, `session/prompt`, with `{sessionId, prompt: [{type: "text", text: <prompt>}]}`. When the request has system messages, a text block with the instructions comes first. This request has no time limit.

- Each other request has a time limit of 60 seconds.
- Session updates count only while the prompt operates. A text part is the notification `session/update` with `{sessionId, update: {sessionUpdate: "agent_message_chunk", content: {type: "text", text: ...}}}`.
- The result of the prompt is `{stopReason: "end_turn"}`. The value `cancelled` is an error.
- A request of the agent other than `session/request_permission` and `elicitation/create` gets the error -32601.
- Open WebUI keeps the session ID only when the agent gives `loadSession` or `sessionCapabilities.resume`.
- The text of the chunks goes into the chat message (`utils/agents/output.py:67-81`, `:94-110`).

## 5. Authentication modes

`auth_type` controls the credential that Open WebUI sends (`routers/terminals.py:359-382`, `utils/tools.py:1654-1662`, `utils/tools.py:160-183`).

| Path | `bearer` | `session` | `system_oauth` | `none` |
|---|---|---|---|---|
| A, C, D: HTTP header | Connection key | Credential of the caller | OAuth access token of the caller | No header |
| B: first message on the six routes | Connection key | Empty token | Empty token | Empty token |
| B: browser view WebSocket, and browser view HTTP | The header value from the time of the browser session | Same rule | Same rule | No header |
| E: OpenAPI document | Connection key | Connection key | No header | No header |
| E: `/api/config` and `/system` | Connection key | No header | No header | No header |
| F: management API | Connection key | Not applicable | Not applicable | Not applicable |
| G: HTTP header and first WebSocket message | Connection key | Credential of the caller | OAuth access token of the caller | No header, empty token |

Notes:

- An orchestrator connection always uses `bearer` (section 3.2). Thus the last three columns do not apply to template terminals.
- With `session`, the credential is the value that the caller gave to Open WebUI (`routers/terminals.py:368`).
- The credential can be a session token, an automation token, a subagent token, or an API key that starts with `sk-` (`utils/auth.py:421`, `utils/automations.py:382`, `utils/subagents.py:83`).
- Open WebUI has no JWKS endpoint for these tokens. Refer to section 7.

## 6. Identity and context data

### 6.1 Headers that Open WebUI sends to the terminal server

| Header | Value | Paths | Reference |
|---|---|---|---|
| `X-User-Id` | Open WebUI user ID of the instance owner | A, B, C, D, G | `routers/terminals.py:353`, `:656`, `utils/tools.py:1652`, `utils/terminals.py:408` |
| `X-Session-Id` | Chat ID from the browser. On path B the value can be an empty string. | A, B, C, D, G | `routers/terminals.py:355-357`, `:656` |
| `X-Terminal-Template-Id` | Template ID | A, B, C, D, G (template terminals only) | `utils/terminals.py:259` |
| `X-Terminal-Chat-Id` | Chat ID, only for a saved chat | Same | `utils/terminals.py:262-263`, `:221` |
| `X-Terminal-Model-Id` | Model ID, only when the template scope is `model` | Same | `utils/terminals.py:264-265`, `:222` |
| `user_id` (query parameter) | User ID of the instance owner | B, the six routes | `routers/terminals.py:651` |

Rules for `X-User-Id`:

- Open WebUI makes the value from the authenticated caller. It never copies an identity header from the browser (`utils/terminals.py:253-254`).
- The instance owner can be a different person from the caller in three cases.
- Case 1: a manager of a template opens the instance of a different user (`utils/terminals.py:281-293`).
- Case 2: a manager of a template opens the chat of a different user (`utils/terminals.py:300-304`).
- Case 3: a chat has a shared agent session that a different user owns (`utils/terminals.py:311-324`).
- On a plain connection, only case 3 is possible. Cases 1 and 2 need a template terminal (`utils/terminals.py:106-111`).
- A user who is not a manager (2026-12-04): a different instance user in `X-Terminal-User-Id`, or in the field `instance_user_id` of the first WebSocket message, gives the status 403 with "Instance access denied" (`utils/terminals.py:280-293`). The check needs write access on the connection (`has_terminal_write_access`, `utils/terminals.py:106-111`). It sends no call to the orchestrator.
- On path B, Open WebUI then closes the WebSocket with the code 4003 and that text (`routers/terminals.py:574-577`, `:787-793`).
- Result of 2026-12-25 (cases E70 and E27 of `specs/01-end-to-end-test.md`): the status 403 and the close code 4003, each with that text. Warren gets no request.

Rules for the chat ID:

- A temporary chat has an ID that starts with `temporary:` or `local:`. A channel chat has an ID that starts with `channel:` (`utils/chat_id.py:3-15`).
- Open WebUI verifies chat access only for a saved chat ID (`utils/terminals.py:297-304`).
- `X-Session-Id` is the value that the browser sent. For an ID that is not a saved chat ID, Open WebUI does no check. The browser user selects the value.
- `X-Terminal-Chat-Id` contains only a saved chat ID that Open WebUI verified.
- For a subagent chat, `X-Terminal-Chat-Id` is the ID of the parent chat (`utils/terminals.py:305-308`). `X-Session-Id` continues to be the ID of the subagent chat.
- A template with chat scope does not work without a saved chat. Open WebUI replies with status 409 (`utils/terminals.py:201-216`).

Rules for the model ID:

- A plain connection never gets a model ID. Only a template terminal with model scope gets `X-Terminal-Model-Id`.
- For a usual model ID, Open WebUI makes sure that the caller has access to the model (`utils/terminals.py:235-250`).
- For a model ID that starts with `agent:`, Open WebUI examines only the structure of the ID (`utils/terminals.py:229-234`).
- Thus a user of a model-scope template can send many different `agent:` IDs. Each ID is a new instance key.

### 6.2 Data that Open WebUI does not send

- Open WebUI does not send the user name, the email address, the role, or the groups of the user on paths A, B, and C.
- Open WebUI v0.13.4 does not send `X-Workspace-Id` or `X-Workspace-Directory` on any path. Open Terminal reads these headers. Refer to `open-terminal-api.md`, section 5.

### 6.3 User information headers on paths D and G

When `ENABLE_FORWARD_USER_INFO_HEADERS` is true, paths D and G add user information (`utils/headers.py:56-87`, `env.py:999-1018`).
The header names in this section are the default names. Environment variables can change them.

- If `FORWARD_USER_INFO_HEADER_JWT_SECRET` is set, Open WebUI sends one header, `X-OpenWebUI-User-Jwt`.
- The value of that header is an HS256 JWT with the claims `sub`, `email`, `name`, `role`, `iss` (`open-webui`), `iat`, and `exp`. The default life is 300 seconds (`utils/headers.py:42-53`).
- If not, Open WebUI sends `X-OpenWebUI-User-Name`, `X-OpenWebUI-User-Id`, `X-OpenWebUI-User-Email`, and `X-OpenWebUI-User-Role`.
- Open WebUI also sends `X-OpenWebUI-Chat-Id` and `X-OpenWebUI-Message-Id` (`utils/tools.py:194-197`).

Paths A, B, and C do not use this function. Thus it cannot be the only proof of identity.

### 6.4 How to get the groups of a user

No header contains the groups by default. There are three sources:

| Source | Credential | Notes | Reference |
|---|---|---|---|
| `GET /api/v1/users/groups` | The credential of the user | Returns only direct groups by default. `include_inherited=true` returns all groups. Open WebUI uses all groups for its access checks. | `routers/users.py:183-187`, `:1230-1236` |
| `GET /api/v1/users/{user_id}/groups` | An administrator credential | Same parameter. | `routers/users.py:1144-1151` |
| A custom header in the `headers` field of the connection, with the text `{{USER_GROUPS}}` or `{{USER_GROUP_IDS}}` | None | Paths D and G only. | `utils/tools.py:186-189`, `utils/headers.py:26` |

`GET /api/v1/groups/` returns group records with a member count. It does not return member IDs (`routers/groups.py:46-61`, `models/groups.py:104-105`).

### 6.5 Browser data that goes to the terminal server without a check

A terminal server must not use these inputs as proof of identity.

| Input | Path | Reference |
|---|---|---|
| The full query string. A browser can add `user_id` to an HTTP request. | A | `routers/terminals.py:350-351` |
| All fields of the first WebSocket message, but not `token` | B | `routers/terminals.py:685-687` |
| All subsequent WebSocket messages | B | `routers/terminals.py:700-710` |
| `X-Session-Id` when the value is not a saved chat ID | A, B | Section 6.1 |
| A model ID that starts with `agent:` | A, B | Section 6.1 |
| The request path, after the checks of section 4.1 | A | `routers/terminals.py:125-158` |

## 7. Session token format

| Property | Value | Reference |
|---|---|---|
| Algorithm | HS256 only | `utils/auth.py:48`, `:241` |
| Secret | `WEBUI_SECRET_KEY` (the old name is `WEBUI_JWT_SECRET_KEY`) | `utils/auth.py:47`, `env.py:774-777` |
| Key distribution | Shared secret. No public key and no JWKS endpoint. | `utils/auth.py:225-245` |
| Default life | `JWT_EXPIRES_IN`, default `4w`. The value `-1` means no expiry. | `config.py:2591-2596` |
| Short session | 900 seconds maximum, with a refresh token | `routers/sessions.py:114-119` |

Claims of a session token:

| Claim | Meaning | Reference |
|---|---|---|
| `id` | Open WebUI user ID | `utils/auth.py:727-737` |
| `typ` | `session`. A token with no `typ` is also a session token. | `utils/auth.py:279` |
| `session_stamp` | A value that Open WebUI changes to revoke all tokens of an account | `utils/auth.py:277` |
| `jti` | Random token ID | `utils/auth.py:232-233` |
| `iat`, `exp` | Issue time and expiry time. `exp` can be absent. | `utils/auth.py:228-233` |
| `sid` | Session row ID (short sessions only) | `routers/sessions.py:117-118` |
| `auth_method`, `auth_time`, `mfa_verified` | Sign-in data | `utils/auth.py:727-735` |

Open WebUI signs seven token types with the same secret:

| `typ` | Use | Open WebUI accepts it as a user credential |
|---|---|---|
| `session` | Browser session | Yes |
| `automation` | Scheduled automation, life 1 hour by default | Yes (`utils/auth.py:280`) |
| `subagent` | Subagent run, life 1 hour | Yes (`utils/auth.py:280`) |
| `refresh` | Refresh token | No |
| `session_code` | Sign-in code, life 60 seconds | No |
| `browser_view` | Browser view link, no expiry | No |
| `agent_session` | Agent state | No |

A verifier must reject the last four types.
A verifier must accept `automation` and `subagent` tokens if automations and subagents must operate in `session` mode.

Checks that Open WebUI does and that a local verifier cannot do:

- `session_stamp` must agree with the account (`utils/auth.py:276-278`).
- The session row for `sid` must exist, must belong to the user, and must not be expired (`utils/auth.py:282-292`).
- The multi-factor rules of the server must agree with `mfa_verified` (`utils/auth.py:294-303`).
- Redis revocation of one token or of all tokens of a user (`utils/auth.py:306-328`).
- The user must exist and have the role `user` or `admin` (`utils/auth.py:588-590`).

Thus a local HS256 check accepts a revoked token until the token expires.

Open WebUI endpoints that can verify a credential:

| Endpoint | Credentials that it accepts | Notes | Reference |
|---|---|---|---|
| `GET /api/v1/auths/` | Session tokens only. It rejects API keys, automation tokens, and subagent tokens with status 403. | It does not reject a user with the role `pending`. The response contains the role. | `routers/auths.py:185-190`, `utils/auth.py:769-772` |
| `GET /api/v1/users/groups` | Session, automation, and subagent tokens, and API keys | It rejects a user that does not have the role `user` or `admin`. An administrator setting can block API keys on this path. | `routers/users.py:183-187`, `utils/auth.py:573`, `:540-545` |

## 8. Special behaviours of Open WebUI

A terminal server must know these behaviours, because they change the requests that it gets.

### 8.1 Browser view tokens

- When a response from a path that starts with `browser/sessions` contains `id` and `token`, Open WebUI replaces `token` with its own signed token (`routers/terminals.py:479-495`).
- The browser then uses `/browser/view/{sid}/{token}/...`. Open WebUI replaces its token with the token of the terminal server before it calls the terminal server (`routers/terminals.py:161-183`).
- Open WebUI keeps the `Authorization` value and the cookies of the request in its token, encrypted (`utils/browser.py:9-30`).
- The token of Open WebUI has no expiry. Open WebUI makes sure only that the user continues to exist (`utils/browser.py:32-39`).
- Thus in `session` mode the terminal server can get a credential that is expired or revoked.
- On these routes Open WebUI also copies `accept`, `origin`, `access-control-request-method`, `access-control-request-headers`, `last-event-id`, and `range` (`routers/terminals.py:384-394`).

### 8.2 File preview for template terminals

For a template terminal, `POST files/preview` does not go to the terminal server.
Open WebUI makes a read-only token. The browser then gets `files/serve/{path}` (`routers/terminals.py:167-173`, `:401-413`).

### 8.3 Port proxy

For a path that starts with `proxy/{port}/`:

- Open WebUI changes a `Location` header that points to `http://localhost:{port}` (`routers/terminals.py:447-461`).
- Result of 2026-12-25 (case E18): for the `Location` value `/x` of warren, the client gets `/api/v1/terminals/template:warren:personal/proxy/8765/x`.
- Open WebUI changes HTML responses. It changes root-relative links and adds a script (`routers/terminals.py:55-122`, `:496-497`).

## 9. Results for warren

These are conclusions from the facts above. They are inputs to the design. They are not final decisions.

### 9.1 Token verification

1. Open WebUI has no JWKS. The only possible local check is HS256 with `WEBUI_SECRET_KEY`.
2. A component that has `WEBUI_SECRET_KEY` can make a valid token for each Open WebUI user. This increases the damage if an attacker gets control of warren.
3. A credential of the caller gets to a terminal server only when `auth_type` is `session`.
4. In `session` mode, paths A, C, D, and G have the credential. The browser view WebSocket has a stored copy that can be old.
5. In `session` mode, the six first-message WebSockets of path B have no credential. The terminal server gets only `X-User-Id`, `X-Session-Id`, and `user_id`.
6. In `session` mode, path E has the connection key for the OpenAPI document and no credential for `/api/config` and `/system`.
7. In `session` mode the credential can be an API key (`sk-...`). A local check cannot verify an API key. Only a call to Open WebUI can.
8. In `session` mode the credential identifies the caller, and `X-User-Id` identifies the instance owner. They are different for a shared agent session.
9. An orchestrator connection always uses the connection key. Token verification is not possible on an orchestrator connection.

### 9.2 Scopes

1. An orchestrator connection gives the template ID, the user ID, the verified saved chat ID, and the model ID. All four warren scopes are possible: user, chat, model, and shared.
2. A plain connection gives a user ID that Open WebUI made, and an `X-Session-Id` that the browser selected. It gives no model ID.
3. On a plain connection, user scope is possible. Model scope is not possible.
4. On a plain connection, chat scope is possible only as a second key below the user ID. `X-Session-Id` alone must never select a sandbox.
5. With model scope, warren must limit the number of instance keys, because `agent:` model IDs have no check (section 6.1).

### 9.3 Header trust

1. Open WebUI sets `X-User-Id` and the `X-Terminal-*` headers on its server. A browser user cannot change them through Open WebUI.
2. Warren must take the identity only from these headers, or from a credential that it verified.
3. Warren must ignore the inputs of section 6.5 for identity. It must remove a `user_id` query parameter from HTTP requests.
4. Warren must remove `X-Workspace-Id` and `X-Workspace-Directory` unless it knows the sender. Open WebUI does not send them.
5. A client that can connect to warren directly, and that has the connection key, can set all identity headers.
6. Thus in `bearer` mode the security of the identity depends on the secrecy of the key and on the network path to warren.

### 9.4 Time limits and cold start

1. On an orchestrator connection, the two template read calls are in the path of each user request (section 4.6). Warren must answer them from memory, with no delay.
2. `GET /openapi.json` has a limit of 10 seconds, and a failure stops the chat turn. Warren must answer it without a sandbox start.
3. `GET /files/cwd`, `GET /api/config`, and `GET /system` have limits of 5 and 3 seconds. A late reply causes no error, but the model then has no working directory and no system prompt.
4. Helper calls have a limit of 60 seconds, and browser HTTP requests have a limit of 300 seconds. These calls can wait for a sandbox start.
5. `GET /api/config` and `GET /openapi.json` arrive with no user on a plain connection (path E). Warren must answer them without a sandbox.

### 9.5 Decisions

The owner of the project made these decisions on 2026-11-25. The rule for all decisions: warren implements only the current protocol, and no older or optional protocol.

| No. | Subject | Decision |
|---|---|---|
| 1 | Integration mode | Warren accepts only an orchestrator connection from Open WebUI 0.13.4 or later. It does not accept a plain connection. |
| 2 | Authentication of Open WebUI | The connection key, as section 5 shows for `bearer`. Each request and each WebSocket must have the key. |
| 3 | Identity of the user | The headers that Open WebUI sets on its server: `X-User-Id` and the `X-Terminal-*` headers (section 6.1). |
| 4 | Verification of a user token | Not in warren. The current protocol sends no user token on an orchestrator connection (section 9.1, item 9). |
| 5 | Groups | Warren has no group data. An administrator gives a template to users and groups with the access grants of Open WebUI. |
| 6 | Management API | Warren implements the template read calls, the status call, and the instance calls. Templates are read-only. An administrator defines them in the warren configuration. The owner changed this decision on 2026-11-28. Refer to the paragraph below the table. |
| 7 | Notice before a stop | Decision of 2026-11-29. Before each stop that warren decides, warren closes the open WebSockets of the pod with the code 1012 and a text that gives the cause. An HTTP request in progress gets the status 503 with the same text, if warren sent no part of the response. Refer to `isolation.md`, section 7.2. The result of the code 1012 in Open WebUI is open item O3 of `specs/04-maximum-lifetime.md`. Source fact of 2026-12-04: Open WebUI passes the code 1012 to its client with no text (section 4.2.1), and most browser WebSockets connect again after it (section 4.2.3). The conflict with this decision is open item O10 of `specs/04-maximum-lifetime.md`. The owner decided it on 2026-12-08: the code 1012 and the text stay (option (a)). |
| 8 | A request while warren gets no changes of the pods | Decision of 2026-12-25. While the pod watch does not operate, warren confirms the pod of a sandbox with the Kubernetes API before each request. If the Kubernetes API does not answer, warren continues with the last known address of the pod. Thus an outage of the Kubernetes API does not stop the terminals. A small risk stays: a different sandbox can have that address. `threat-model.md`, section 4.3, describes it. The owner did not accept the other option: warren refuses all requests in an outage. Refer to `isolation.md`, section 10. |

Answers to questions Q1 and Q2 of `specs/01-end-to-end-test.md`, for decision 5: the access grants of a template that the warren configuration defines.
Open WebUI keeps the access grants of a template in its own database (section 4.6), and Open WebUI did not make such a template.

Cases E3, E4, and E8 of `test/e2e/openwebui.py` examine these access grants. Result of 2026-12-25: each of the three cases passed.
Before a share, the terminal list of a user with only read access is empty. Open WebUI accepts each share, and sends one `GET` with the status 200 to warren for each share and no write call. After the shares, the list of the user has each terminal.
The answers below come from the source of Open WebUI 0.13.4 (2026-12-04, sections 3.3 and 10.4), and the results agree with them:

- Q1: before a share, a user with only read access on the connection sees no warren policy. A user with write access sees each policy (`utils/terminals.py:151-198`).
- Q2: an administrator with write access can share a warren policy with users and groups. For a share, Open WebUI sends only `GET api/v1/terminals/templates/{id}` to warren, and no write call (`routers/templates.py:131-145`). Thus the status 403 of `PATCH` has no effect on a share.
- A share for all users (`principal_id` = `*`) is not possible. Open WebUI refuses it with the status 400 and "Public terminal sharing is not allowed".
- A user with read access on the connection and a share of the terminal can use it on paths A, B, and C (section 3.3).
- E3 records the terminal list of `alice` before a share. E4 shares each terminal with `alice` and `bob`, and records the calls to warren for each share. E8 makes sure that, after the shares, the lists of `alice` and `bob` have each terminal of the policy file.
- If Open WebUI refuses a share of E4, or a list of E8 does not have each terminal, the stop condition of specification 01, section 3.2, rule 4, is true.
- The work of `specs/06-writable-templates.md` uses these answers (its open item O3).

Change of decision 6: on 2026-11-28 the owner decided that a user must be able to make a terminal in Open WebUI.
Warren also implements the `POST`, `PATCH`, and `DELETE` calls of section 4.6 for templates that a user makes. The policies of the warren configuration stay read-only.
[templates.md](templates.md) describes the user templates. The function is on only with `templates.enabled: true` (`policies.md`, section 4.4).
The replies with the function off are these (`internal/api/api.go`, `ServeHTTP`, `createTemplate`, `changeTemplate`, and `deleteTemplate`):

| Call | Reply of warren | Reply of Open WebUI to its client (source prediction of 2026-12-04, section 4.6) |
|---|---|---|
| `POST` | Status 403. Warren keeps no template. | Status 403 with `{"detail": <text of warren>}`. Open WebUI stores no access grant (`routers/templates.py:77-94`). |
| `PATCH` or `DELETE` for the ID of a policy | Status 403. | Open WebUI first sends `GET` of the template (status 200), then the `PATCH` or `DELETE` (status 403). The client gets the status 403 with the `detail` of warren. After a refused `DELETE`, the access grants stay (`routers/templates.py:103-118`). |
| `PATCH` or `DELETE` for an ID that warren does not have | Status 404, with the text "Template not found". | Open WebUI sends only `GET` of the template, and warren replies with the status 404. The client gets the status 404 with "Template not found". The `PATCH` or `DELETE` does not come to warren (`utils/terminals.py:140-148`). |

Open WebUI sends the ID of a new template in the `POST` call (section 4.6), and warren refuses that call.
Thus a subsequent `PATCH` or `DELETE` call for that ID gets the status 404, and not 403. Warren gets only the `GET` of the template for that ID.
Case E5 of `specs/01-end-to-end-test.md` examines `PATCH` and `DELETE` of a file policy. Result of 2026-12-25: the calls and the replies of the second row of the table. The configuration of the end-to-end test has the user templates on, thus case E9 for the replies with the function off is not in the test. Cases E83, E84, and E85 of `specs/06-writable-templates.md`, section 10.2, record the replies of Open WebUI to a refused `PATCH` and a refused `POST`. Result of 2026-12-25: the client gets the status 422 or 409 of warren with the `detail` of warren.

Because the identity is in headers, warren must have these protections:

1. Warren does not start without a connection key. The key must have a minimum of 32 characters.
2. Warren compares the key in constant time.
3. Warren can serve TLS 1.3, so that the key does not go through the cluster network as clear text.
4. A NetworkPolicy permits connections to warren only from Open WebUI. The Helm chart makes it (`install.md`, section 5.1).
5. Warren never sends the connection key to a sandbox. Each sandbox has its own random key.
6. Warren logs a warning at start-up. The warning says that warren trusts the identity headers of each client that has the key.

Note: the management API paths contain the word `terminals`. The paths are part of the wire protocol and are not a brand name.

## 10. Routes of Open WebUI that the end-to-end test uses

These are the routes that a client of Open WebUI calls. They are not routes of a terminal server. The facts are from 2026-12-04, for version 0.13.4.
They answer open item O1 of `specs/01-end-to-end-test.md`. The test program `test/e2e/openwebui.py` uses these names. A new version of Open WebUI can change them (open item O4 of that document).
The 0.13.4 source has no route `/api/v1/machines`, no field `machine_id`, and no variable `MACHINE_CONNECTIONS`. The terminal list is `GET /api/v1/terminals/`, and the request field is `terminal_id` (`main.py:862`, `utils/middleware.py:2446`). The newest entry of the change log is 0.13.4, of 2026-11-17 (`CHANGELOG.md:8`).

### 10.1 Accounts

| Route | Caller | Request body | Reply | Reference |
|---|---|---|---|---|
| `POST /api/v1/auths/signup` | Each person, while the public sign-up is on | `name`, `email`, `password`, and the optional `profile_image_url` | A session object: `token`, `token_type`, `id`, `name`, `role`, `email`, `profile_image_url`, `expires_at`, `permissions` | `main.py:833`, `routers/auths.py:849-902`, `models/auths.py:90-94`, `:105-107`, `:192-196`, `models/users.py:336-348` |
| `POST /api/v1/auths/signin` | Each person | `email`, `password` | The same session object. The status 400 for wrong credentials. | `routers/auths.py:660-787`, `models/auths.py:173-175` |
| `POST /api/v1/auths/add` | Administrator | `name`, `email`, `password`, `profile_image_url`, `role`. The default of `role` is `pending`. | When multi-factor authentication is off: a session token of the new user, and `id`, `email`, `name`, `role` | `routers/auths.py:1056-1126`, `models/auths.py:206-207` |

- The sign-up gives the role of the setting `ui.default_user_role`. If the number of users is then exactly 1, Open WebUI changes the role to `admin` and sets `ui.enable_signup` to false (`routers/auths.py:812-829`).
- A later public sign-up then gets the status 403 (`routers/auths.py:858-861`). The test does not need to turn the sign-up off.
- `DEFAULT_USER_ROLE` has no effect on `/auths/add`. The client must send `role` = `user`. The client can use the token of the reply, with no separate sign-in.
- An email must agree with the pattern `[^@]+@[^@]+\.[^@]+`, or end with `@localhost` (`utils/misc.py:987-991`).
- A password check applies only when `ENABLE_PASSWORD_VALIDATION` is true. The default is false. With bcrypt, Open WebUI refuses a password of more than 72 bytes (`utils/auth.py:184-195`, `env.py:824`).
- A user with a role that is not `user` or `admin` gets the status 401 on each route that uses `get_verified_user`. This includes each terminal route and each template route. The WebSocket handshake refuses the token of such a user (`utils/auth.py:570-591`, `:671-697`).
- The sign-in of a user with the role `pending` gives a session token, unless multi-factor authentication is on. Then the reply has `next_step` = `pending`.

### 10.2 Connection configuration

| Route | Caller | Request body | Reply | Reference |
|---|---|---|---|---|
| `POST /api/v1/configs/terminal_servers/verify` | Administrator | One connection object | Section 3.1 | `main.py:827`, `routers/configs.py:365-412` |
| `GET /api/v1/configs/terminal_servers` | Administrator | none | `{"TERMINAL_SERVER_CONNECTIONS": <stored list>}`, with the keys | `routers/configs.py:313-362` |
| `POST /api/v1/configs/terminal_servers` | Administrator | `{"TERMINAL_SERVER_CONNECTIONS": [...]}` | The new list. The call replaces the full stored list. Open WebUI stores each item without the keys `policy` and `lifecycle`. | `routers/configs.py:313-362` |

- To change the key of one connection, a client reads the list, changes `key`, and sends the full list back.
- Path F reads the connection from the stored settings at each call (`utils/terminals.py:78`). Thus the new key applies at the next call.

### 10.3 Terminal list

`GET /api/v1/terminals/` (verified user, `routers/terminals.py:273-292`, `utils/terminals.py:151-198`, `utils/tether.py:600-605`):

- For an orchestrator connection, Open WebUI sends `GET api/v1/terminals/templates` to the orchestrator for each request.
- It gives each template to a user with write access. It gives a user with only read access only the templates with a read grant (section 3.3).
- Each item has `id` = `template:{connection_id}:{quote(template_id)}`, `url`, `name` (`data.name` or the template ID), `template_id`, `scope`, and `config.chat_uploads`. It has no other key of `data`.

### 10.4 Templates and instances

The router of the templates has the prefix `/templates` in the router of the terminals. That router has the prefix `/api/v1/terminals` (`routers/terminals.py:25`, `:45`, `main.py:862`).
`{terminal_id}` is the selector `template:{connection_id}:{template_id}`. "Write" means write access on the connection (section 3.3). Section 4.6 gives the calls to the orchestrator.

| Route | Access | Call to the orchestrator | Reply to the client | Reference |
|---|---|---|---|---|
| `POST /api/v1/terminals/templates` with `{id: UUID, connection_id, data}` | Write. Otherwise 403 "Creation is not allowed". | `POST api/v1/terminals/templates` with `{id, data}` | Status 201: the reply of the orchestrator and `terminal_id`. Open WebUI stores a read grant for the caller. | `routers/templates.py:25-28`, `:77-94` |
| `GET /api/v1/terminals/templates/{terminal_id}` | Write | `GET` of the template | The reply of the orchestrator, with no change | `routers/templates.py:97-100` |
| `PATCH /api/v1/terminals/templates/{terminal_id}` | Write | `GET` of the template, then `PATCH` with the body of the client, with no change | The reply of the orchestrator | `routers/templates.py:103-106` |
| `DELETE /api/v1/terminals/templates/{terminal_id}` | Write | `GET` of the template, then `DELETE` | The reply of the orchestrator. After a success, Open WebUI removes all grants of the selector. | `routers/templates.py:111-118` |
| `GET /api/v1/terminals/templates/{terminal_id}/access` | Write | `GET` of the template | The read grants | `routers/templates.py:121-128` |
| `POST /api/v1/terminals/templates/{terminal_id}/access` with `{access_grants: [...]}` | Write | `GET` of the template. No write call. | `{"ok": true}` | `routers/templates.py:131-145` |
| `GET /api/v1/terminals/templates/connections` | Verified user | none | The orchestrator connections with write access for the caller | `routers/templates.py:54-66` |
| `GET /api/v1/terminals/templates/connections/{connection_id}/status` | Write. Otherwise 403 "Creation is not allowed". | `GET api/v1/terminals/status` | The reply of the orchestrator | `routers/templates.py:69-74` |
| `GET /api/v1/terminals/templates/{terminal_id}/instance?chat_id=...&model_id=...` | Read access to the terminal | `GET` of the template, then `GET .../instance` with the query of section 4.6 | The reply of the orchestrator. The instance of the caller. | `routers/templates.py:148-166` |
| `GET /api/v1/terminals/templates/{terminal_id}/instances` | Write | `GET` of the template, then `GET .../instances` | The rows of the orchestrator with `context`, and sometimes `label` and `user_name` (section 4.6.1) | `routers/templates.py:169-191` |
| `POST /api/v1/terminals/templates/{terminal_id}/restart`, `/stop`, `/start`, `/reset`, and `DELETE /api/v1/terminals/templates/{terminal_id}/instance`, with `{user_id, chat_id, model_id}` | Write. Otherwise 403 "Terminal connection write access required", with no call to the orchestrator. | `GET` of the template, then the operation | The reply of the orchestrator, with no change | `routers/templates.py:35-38`, `:194-229` |

Rules for a share (`routers/templates.py:131-145`, `models/access_grants.py:146-184`, `utils/access_control/__init__.py:230`, `:234-286`, `:289-305`):

- A share replaces the grant rows of the selector in the database of Open WebUI.
- Before the normalization, Open WebUI refuses with the status 400 and "Public terminal sharing is not allowed" each grant whose `principal_type` is not `user` or `group`, or whose `principal_id` is None, empty, or `*`.
- `normalize_access_grants` then removes, with no error, each grant whose permission is not `read` or `write`, or whose `principal_id` is not a string with text. It also removes duplicates.
- A grant with the permission `write` that stays gives the status 400 and "Template access grants must be read-only".
- For an administrator, `filter_allowed_access_grants` keeps each user grant and each group grant. A user who is not an administrator needs the permission `access_grants.allow_users` or `allow_groups`, else the status is 403.
- Thus a share of one terminal with one user is `{"principal_type": "user", "principal_id": "<user ID>", "permission": "read"}`.

### 10.5 Access grants of a model

`POST /api/v1/models/model/access/update` with the body `{id, name, access_grants}` (`routers/models.py:1193-1270`, `utils/models.py:602-658`, `utils/access_control/__init__.py:219-261`):

- For a model with no database row, a call of an administrator first makes a minimal row.
- A read grant for all users is `{"principal_type": "user", "principal_id": "*", "permission": "read"}`. An administrator can set it.
- `get_filtered_models` shows a model with a row to a user only when the user owns it or has a read grant. It shows a model with no row only to administrators.

### 10.6 Chats and completion requests

| Route | Request | Reply | Reference |
|---|---|---|---|
| `POST /api/v1/chats/new` | `{chat: {...}, folder_id?}` | The chat record, with an ID that the server makes (UUID) | `routers/chats.py:853-881`, `models/chats.py:330-333` |
| `GET /api/v1/chats/{id}` | none | The chat record. The status 401 when the caller has no access. | `routers/chats.py:1464-1490` |
| `POST /api/chat/completions`, also `/api/v1/chat/completions` | Refer to the list below | Refer to the list below | `main.py:1096-1101`, `:1244-1266`, `:1296-1298`, `:1829-1936`, `utils/middleware.py:2446-2453` |
| `GET /api/tasks/chat/{chat_id}` | none | `{"task_ids": [...]}` for a chat of the caller. An empty list means no active task. | `main.py:2194-2213` |
| `POST /api/tasks/chat/{chat_id}/stop` | none | Stops the tasks | `main.py:2234` |

The completion request:

- It reads `model`, `chat_id`, `id` or `message_ids` (the ID of the assistant message), `user_message`, `parent_id`, `session_id`, `assistant_message_id`, `stream`, `messages`, and `terminal_id`.
- The field for the terminal is `terminal_id`, and not `machine_id`.
- Only when `session_id` and `chat_id` both have a value does Open WebUI do the turn as a background task. It then replies with `{status, task_ids, chat_id}`. Otherwise it replies with the reply of the model.
- With `parent_id` = null and no `chat_id`, Open WebUI makes a new saved chat with a new UUID. It stores `terminal_id` in the chat (`main.py:1244`, `:1334-1335`, `:1413-1470`).
- For a saved chat, Open WebUI does not examine the value of `session_id`. The value only selects the background task. For a temporary chat ID, the value must be a registered session (`register_temporary_chat_session`, `main.py:1337-1347`, `:1700`, `:1734`, `:1829`).
- For an existing saved chat: if `assistant_message_id` is given, that message must exist and belong to the caller, else the status is 403. Without it, Open WebUI adds a new turn from `user_message` and `message_ids`. A next message with `parent_id` and no `assistant_message_id` waits while a reply is in progress (`main.py:1548-1590`).
- Thus a client sends `id` (a new ID for the assistant message) and `user_message` for a new turn, and not `assistant_message_id`.
- An agent model has more rules (section 4.7).

The result of a tool call in the chat record (`utils/middleware.py:3347-3356`, `:3051-3056`): the `output` list of the assistant message has an item with `type` = `function_call_output`, `call_id`, and `output` = a list of parts, for example `{"type": "input_text", "text": "..."}`.
The path in the chat record is `chat.history.messages[<assistant message ID>].output`.

### 10.7 Refusals before a call to the orchestrator

| Condition | Reply | Reference |
|---|---|---|
| A different `X-Terminal-User-Id` from a user who is not a manager | 403 "Instance access denied". No call to the orchestrator. | `utils/terminals.py:280-293` |
| A template with the scope `chat` and no saved chat | 409 "This terminal requires a saved chat" | `utils/terminals.py:199-218` |
| A request with the scope `model` for a model that the user cannot use | 403 "Model access denied" | `utils/terminals.py:239-250` |
| A user with read access on the connection and no read grant on the terminal | 403 "Terminal access denied" | `utils/terminals.py:362-366` |

### 10.8 A file of a chat

When the selected terminal has `config.chat_uploads` = `filesystem`, the browser itself writes the file into the terminal through path A (`src/lib/components/chat/MessageInput.svelte:1066-1104`, `src/lib/apis/terminal/index.ts:179-205`, `:245-255`, `:295-316`, `:547-605`):

- The base URL is `/api/v1/terminals/{encodeURIComponent(selector)}`. The headers are `Authorization: Bearer <session token>`, `X-Session-Id` = the chat ID, and `X-Terminal-Model-Id` for the scope `model`.
- It sends `GET files/cwd` only when the open terminal panel does not already give the current directory (`MessageInput.svelte:1096-1101`).
- It sends `GET files/list?directory=...`, then `POST files/upload?directory=...` as multipart data with the field `file`. If the name exists, the name gets the suffix ` (n)` (`uploadNewFileToTerminal`, `index.ts:576-605`).
- The backend function `upload_files_to_terminal` (path D) is not used for a file of the chat input. It is used for generated images, for built-in tools, and for agent runs (`utils/terminals.py:569-599`, `utils/middleware.py:1535`, `:1647`, `tools/builtin.py:406`, `:499`, `:599`, `utils/agents/runner.py:99`).

### 10.9 Models of a terminal and agent sessions

`GET /api/models?terminal_id=...&chat_id=...` gives the models, with the agent models of the terminal (`main.py:874-942`). Section 4.7 gives the discovery, the ID of an agent model, and the rules of the completion request for an agent model.

### 10.10 Health

- `GET /health` has no dependency and needs no authentication. It returns `{"status": true}` (`main.py:3124-3126`).
- `GET /ready` returns the status 503 until the start is complete and the database answers (`main.py:3129-3167`).
- The image sets `PORT=8080` and exposes port 8080. `backend/start.sh` starts uvicorn on `${PORT:-8080}` (`Dockerfile:79`, `:215`, `:217`, `backend/start.sh:31`, `:108`).
