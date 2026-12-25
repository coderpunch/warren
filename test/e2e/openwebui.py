# The test program of the end-to-end test (specification 01, section 5).
# Start it with run.sh. The file README.md gives the procedure.
# Use: openwebui.py accounts   make the three accounts and print their IDs
#      openwebui.py cases      do the cases in the sequence of section 5.8
#
# The program is the client of Open WebUI. It sends its HTTP requests and its
# WebSockets only to the public routes of Open WebUI. The exceptions are the
# metrics of warren and the commands of E7 and E61 (section 5). It reads the
# state of the cluster with kubectl in the node container.
#
# Environment: E2E_PASSWORD (the password of the three accounts) and E2E_KEY
# (the connection key of the run). run.sh sets them.
#
# Each case prints one line that starts with PASS or FAIL. A RECORD line
# gives the value of a result with the word "Record" (section 5). An INFO
# line gives more data. A SKIP line is only for a condition that the row of
# the case names.
import asyncio
import base64
import hashlib
import json
import os
import re
import secrets
import subprocess
import sys
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid

import websockets

# Fixed values of the results with the word "Record" (section 5, "Rule for
# a result that has the word Record"). They are the values of the first
# complete run (2026-12-25, Open WebUI 0.13.4). A different value is a FAIL.
# None means that no run gave the value yet: the program then prints the
# value in a RECORD line and does not compare it. Write the value of the
# first run that gives it here, in specification 01, and in protocol.md.
EXPECTED = {
    "E3 terminal list of alice before a share": [],
    "E4 calls to warren for a share": "one GET with the status 200 for each share, and no write call",
    "E5 reply of Open WebUI to PATCH": [403, "Templates are read-only. An administrator defines them in the warren configuration."],
    "E5 reply of Open WebUI to DELETE": [403, "Templates are read-only. An administrator defines them in the warren configuration."],
    "E5 calls to warren": ["GET 200", "PATCH 403", "GET 200", "DELETE 403"],
    "E5 body has the detail text of warren": [True, True],
    "E10 instance call in the time of the case (Q6, path A)": False,
    "E14 reply for the model e2e-private": [403, "Model access denied"],
    "E18 Location of /c at the client": "/api/v1/terminals/template:warren:personal/proxy/8765/x",
    "E20 instance call in the time of the case (Q6, path B)": False,
    "E22 close code": 4003,
    # Only a slow start gives this value (the row of E23). The first complete
    # run had no slow start.
    "E23 close code of the first WebSocket": None,
    "E24 close of the terminal WebSocket": [1012, ""],
    "E24 close of the events WebSocket": [1012, ""],
    "E24 close of the relay WebSocket": [1012, ""],
    "E26 close code": 4004,
    "E27 result": "Open WebUI closes with 4003 and the text Instance access denied, and warren gets no request",
    "E30 instance call in the time of the case (Q6, path C)": False,
    "E55 step 1 reply": [403, "Terminal connection write access required"],
    "E55 step 1 pod of alice stops": False,
    "E55 step 2 reply": [403, "Terminal connection write access required"],
    "E55 step 2 call to warren": False,
    "E62 close at the client": [1012, ""],
    "E70 reply for bob": [403, "Instance access denied"],
    "E70 request of bob comes to warren": False,
    "E80 reply of Open WebUI to POST": 201,
    "E83 reply of Open WebUI to PATCH": [422, "memory_limit: the value must be from 16Mi to 1Gi"],
    "E83 body has the detail text of warren": True,
    "E84 PATCH comes to warren": True,
    "E84 reply of Open WebUI to PATCH": [409, "The scope cannot change while the terminal has instances. Delete the instances first."],
    "E85 POST comes to warren": True,
    "E85 reply of Open WebUI to POST": [422, "image: the server does not permit this image"],
    "E86 close at the client": [1012, ""],
}

# The predictions of the documents for the values above (section 5 and
# protocol.md). A RECORD line shows them. They are not a pass condition.
PREDICTED = {
    "E3 terminal list of alice before a share": [],
    "E4 calls to warren for a share": "one GET with the status 200 for each share, and no write call",
    "E5 reply of Open WebUI to PATCH": [403, "Templates are read-only. An administrator defines them in the warren configuration."],
    "E5 reply of Open WebUI to DELETE": [403, "Templates are read-only. An administrator defines them in the warren configuration."],
    "E5 calls to warren": ["GET 200", "PATCH 403", "GET 200", "DELETE 403"],
    "E5 body has the detail text of warren": [True, True],
    "E10 instance call in the time of the case (Q6, path A)": False,
    "E14 reply for the model e2e-private": [403, "Model access denied"],
    "E18 Location of /c at the client": "/x",
    "E20 instance call in the time of the case (Q6, path B)": False,
    "E22 close code": 4003,
    "E23 close code of the first WebSocket": 1013,
    "E24 close of the terminal WebSocket": [1012, ""],
    "E24 close of the events WebSocket": [1012, ""],
    "E24 close of the relay WebSocket": [1012, ""],
    "E26 close code": 4004,
    "E27 result": "Open WebUI closes with 4003 and the text Instance access denied, and warren gets no request",
    "E30 instance call in the time of the case (Q6, path C)": False,
    "E55 step 1 reply": [403, "Terminal connection write access required"],
    "E55 step 1 pod of alice stops": False,
    "E55 step 2 reply": [403, "Terminal connection write access required"],
    "E55 step 2 call to warren": False,
    "E62 close at the client": [1012, ""],
    "E70 reply for bob": [403, "Instance access denied"],
    "E70 request of bob comes to warren": False,
    "E80 reply of Open WebUI to POST": 201,
    "E83 reply of Open WebUI to PATCH": [422, "memory_limit: the value must be from 16Mi to 1Gi"],
    "E83 body has the detail text of warren": True,
    "E84 PATCH comes to warren": True,
    "E84 reply of Open WebUI to PATCH": [409, "The scope cannot change while the terminal has instances. Delete the instances first."],
    "E85 POST comes to warren": True,
    "E85 reply of Open WebUI to POST": [422, "image: the server does not permit this image"],
    "E86 close at the client": [1012, ""],
}

# Open item O8 (open-terminal-api.md, section 7.2): a client of Open WebUI
# names the remote target of the relay in its first message. Thus step 4 of
# E25 does not print SKIP. False would give the SKIP of the row of E25.
CLIENT_NAMES_RELAY_TARGET = True

HERE = os.path.dirname(os.path.abspath(__file__))
NODE_NAME = "warren-dev-control-plane"
SYSTEM = "warren-system"
SANDBOXES = "warren-sandboxes"
OPENWEBUI = "openwebui"
CONNECTION = "warren"
WARREN_URL = "http://warren.warren-system.svc:8080"
P = "warren.coderpunch.io/"
PASSWORD = os.environ.get("E2E_PASSWORD", "")
KEY = os.environ.get("E2E_KEY", "")
USERS = ["admin", "alice", "bob"]
EMAIL = {u: u + "@e2e.example" for u in USERS}
POLICY_TEXT = "The policy of this terminal does not permit this user"
READ_ONLY_TEXT = "Templates are read-only. An administrator defines them in the warren configuration."
# The sandbox image of the test. It is the pattern of templates.allowedImages
# in policies.yaml (specification 06, section 10.2).
TERMINAL_IMAGE = "ghcr.io/open-webui/open-terminal:0.18.1-openshift"
# The text form of a template ID that Open WebUI sends (specification 06,
# section 5.2).
UUID_FORM = r"[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}"
# The detail of warren for a memory limit above templates.limits.memory of
# policies.yaml (specification 06, section 5.6).
MEMORY_TEXT = "memory_limit: the value must be from 16Mi to 1Gi"
# The close texts of warren (internal/proxy/ws.go and the texts for the
# reason of a stop in internal/kube/manager.go). E24 gives the answer to Q8
# with the restart text. E62 and E86 apply that answer to the text of their
# reason (function q8_close).
RESTART_TEXT = "The server restarts"
MAX_LIFETIME_TEXT = "The terminal restarts: maximum lifetime"
TEMPLATE_DELETED_TEXT = "The terminal stops: a person deleted it"
# A temporary chat ID for the terminal sessions and the events WebSockets.
# Open WebUI does no chat check for it (protocol.md, section 6.1).
CHAT_WS = "local:e2e-websockets"
HOME = "/home/user"
MIB = 1024 * 1024


def node_address():
    # The address of the node, as test/cluster/run.sh gets it.
    try:
        r = subprocess.run(["docker", "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", NODE_NAME],
                           capture_output=True, text=True)
    except OSError:
        return ""
    return r.stdout.strip()


NODE = node_address()
BASE = f"http://{NODE}:30300"
WS_BASE = f"ws://{NODE}:30300"


def policy_ids():
    with open(os.path.join(HERE, "policies.yaml")) as f:
        return re.findall(r"^\s*- id:\s*(\S+)\s*$", f.read(), re.M)


POLICIES = policy_ids()
TOK, ID, STATE = {}, {}, {}
STOP = {"cause": None}


def short(v, n=300):
    s = v if isinstance(v, str) else json.dumps(v, default=str)
    return s if len(s) <= n else s[:n] + "..."


# ---- HTTP ----

class NoRedirect(urllib.request.HTTPRedirectHandler):
    # The test program does not follow a redirect (section 5).
    def redirect_request(self, *args, **kwargs):
        return None


opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect())


class Reply:
    def __init__(self, status, headers, body):
        self.status, self.headers, self.body = status, headers, body

    def json(self):
        try:
            return json.loads(self.body)
        except ValueError:
            return None

    def detail(self):
        j = self.json()
        return j.get("detail") if isinstance(j, dict) else None

    def __repr__(self):
        return f"{self.status} {short(self.body.decode('utf-8', 'replace'), 200)}"


def http(method, path, user=None, body=None, raw=None, headers=None, timeout=310):
    h = dict(headers or {})
    if user:
        h["Authorization"] = "Bearer " + TOK[user]
    data = raw
    if body is not None:
        data = json.dumps(body).encode()
        h["Content-Type"] = "application/json"
    req = urllib.request.Request(BASE + path, data=data, method=method, headers=h)
    try:
        with opener.open(req, timeout=timeout) as r:
            return Reply(r.status, r.headers, r.read())
    except urllib.error.HTTPError as e:
        return Reply(e.code, e.headers, e.read())


def sel(template):
    return f"template:{CONNECTION}:{template}"


def q(text):
    return urllib.parse.quote(text, safe="")


def ctx(user):
    return "user:" + ID[user]


def term(user, template, method, path, body=None, raw=None, chat=None, model=None, instance=None, headers=None, timeout=310):
    """A path A request of the browser (protocol.md, section 4.1)."""
    h = dict(headers or {})
    if chat:
        h["X-Session-Id"] = chat
    if model:
        h["X-Terminal-Model-Id"] = model
    if instance:
        h["X-Terminal-User-Id"] = instance
    return http(method, f"/api/v1/terminals/{q(sel(template))}/{path}", user, body=body, raw=raw, headers=h, timeout=timeout)


def write_file(user, template, path, content, **kw):
    return term(user, template, "POST", "files/write", body={"path": path, "content": content}, **kw)


def read_file(user, template, path, **kw):
    return term(user, template, "GET", "files/view?" + urllib.parse.urlencode({"path": path}), **kw)


def templates(path, user="admin", method="GET", body=None, timeout=310):
    return http(method, "/api/v1/terminals/templates" + path, user, body=body, timeout=timeout)


def operation(action, template, owner, user="admin", body=None):
    """An instance operation of a manager (protocol.md, section 10.4)."""
    if body is None:
        body = {"user_id": ID[owner], "chat_id": None, "model_id": None}
    if action == "delete":
        return templates(f"/{q(sel(template))}/instance", user, "DELETE", body, timeout=200)
    return templates(f"/{q(sel(template))}/{action}", user, "POST", body, timeout=200)


def terminal_list(user):
    r = http("GET", "/api/v1/terminals/", user)
    items = r.json()
    if isinstance(items, dict):
        items = items.get("items") or items.get("data") or []
    ids = sorted(x.get("id") for x in items or [] if isinstance(x, dict))
    return r, ids


def multipart(field, filename, data):
    boundary = "e2e-" + secrets.token_hex(12)
    head = (f"--{boundary}\r\nContent-Disposition: form-data; name=\"{field}\"; filename=\"{filename}\"\r\n"
            "Content-Type: application/octet-stream\r\n\r\n").encode()
    return head + data + f"\r\n--{boundary}--\r\n".encode(), "multipart/form-data; boundary=" + boundary


# ---- chats (protocol.md, section 10.6) ----

def chat_new(user, title):
    r = http("POST", "/api/v1/chats/new", user, body={"chat": {"title": title, "models": [], "messages": [],
                                                                "history": {"messages": {}, "currentId": None}}})
    j = r.json() or {}
    if r.status != 200 or not j.get("id"):
        raise RuntimeError(f"cannot make a chat: {r}")
    return j["id"]


def chat_turn(user, chat_id, model, text, terminal):
    """Steps 2 to 4 of the chat sequence. Returns (reply of step 2, assistant message)."""
    user_message_id, assistant_id = str(uuid.uuid4()), str(uuid.uuid4())
    body = {
        "model": model, "stream": True, "chat_id": chat_id, "id": assistant_id,
        "session_id": "e2e-session-" + secrets.token_hex(4), "terminal_id": terminal,
        "user_message": {"id": user_message_id, "parentId": None, "childrenIds": [], "role": "user",
                         "content": text, "models": [model], "timestamp": int(time.time())},
        "messages": [{"role": "user", "content": text}],
    }
    r = http("POST", "/api/chat/completions", user, body=body)
    end = time.time() + 300
    while time.time() < end:
        t = http("GET", f"/api/tasks/chat/{chat_id}", user)
        if t.status == 200 and not (t.json() or {}).get("task_ids"):
            break
        time.sleep(2)
    c = http("GET", f"/api/v1/chats/{chat_id}", user)
    messages = (((c.json() or {}).get("chat") or {}).get("history") or {}).get("messages") or {}
    return r, messages.get(assistant_id) or {}


def tool_results(message):
    out = []
    for item in message.get("output") or []:
        if isinstance(item, dict) and item.get("type") == "function_call_output":
            parts = item.get("output")
            if isinstance(parts, list):
                out.append("".join(p.get("text", "") for p in parts if isinstance(p, dict)))
            else:
                out.append(str(parts))
    return out


# ---- kubectl ----

def kubectl(*args, input=None, timeout=300):
    return subprocess.run(["docker", "exec", "-i", NODE_NAME, "kubectl", *args], input=input,
                          capture_output=True, text=True, timeout=timeout)


def items(namespace, kind, *args):
    r = kubectl("-n", namespace, "get", kind, *args, "-o", "json")
    if r.returncode != 0:
        raise RuntimeError(f"kubectl get {kind}: {r.stderr.strip()}")
    return json.loads(r.stdout)["items"]


def deleting(obj):
    return "deletionTimestamp" in obj["metadata"]


def ready(pod):
    return any(c.get("type") == "Ready" and c.get("status") == "True" for c in (pod.get("status") or {}).get("conditions") or [])


def sandboxes(template=None, context=None, kind="pods"):
    """The pods (or volumes) of a template and a context, with no deletion time (section 5)."""
    out = []
    for x in items(SANDBOXES, kind):
        md = x["metadata"]
        if deleting(x):
            continue
        if template and (md.get("labels") or {}).get(P + "template") != template:
            continue
        if context and (md.get("annotations") or {}).get(P + "context-id") != context:
            continue
        out.append(x)
    return out


def uids(objs):
    return sorted(o["metadata"]["uid"] for o in objs)


def wait(cond, seconds, step=1.0):
    end = time.time() + seconds
    while True:
        if cond():
            return True
        if time.time() >= end:
            return False
        time.sleep(step)


def no_pod_starts(template, context):
    # "No pod starts": 10 seconds after the reply, no such pod exists.
    time.sleep(10)
    return sandboxes(template, context) == []


def pod_gone(template, user, seconds=120):
    return wait(lambda: sandboxes(template, ctx(user)) == [], seconds)


def stop_instance(template, owner):
    """The preparation of section 5: admin stops the instance, then the pod goes away."""
    r = operation("stop", template, owner)
    if r.status != 200:
        raise RuntimeError(f"stop of the instance of {owner} in {template}: {r}")
    if not pod_gone(template, owner):
        raise RuntimeError(f"the pod of {owner} in {template} did not go away")


def warren_pod():
    pods = [p for p in items(SYSTEM, "pods", "-l", "app.kubernetes.io/name=warren") if not deleting(p)]
    pods = [p for p in pods if ready(p)] or pods
    pods.sort(key=lambda p: p["metadata"]["creationTimestamp"])
    if not pods:
        raise RuntimeError("no warren pod")
    return pods[-1]


def pod_of(namespace, label):
    pods = [p for p in items(namespace, "pods", "-l", label) if not deleting(p) and ready(p)]
    if not pods:
        raise RuntimeError(f"no ready pod with {label} in {namespace}")
    return pods[0]


def log_lines(namespace, pod, previous=False):
    # A failure of kubectl is an error, not an empty log: an empty list would
    # let a check that expects no record pass with nothing to compare.
    args = ["-n", namespace, "logs", pod] + (["--previous"] if previous else [])
    r = kubectl(*args)
    if r.returncode != 0:
        raise RuntimeError(f"kubectl logs {pod}{' --previous' if previous else ''}: {r.stderr.strip()}")
    return r.stdout.splitlines()


def restarts(pod):
    return sum(c.get("restartCount", 0) for c in (pod.get("status") or {}).get("containerStatuses") or [])


class LogMark:
    """The records of the log of one pod that come after this mark."""

    def __init__(self, namespace="", label=""):
        self.namespace, self.label = namespace or SYSTEM, label
        p = self.find()
        self.pod, self.restarts = p["metadata"]["name"], restarts(p)
        self.count = len(log_lines(self.namespace, self.pod))

    def find(self):
        if self.label:
            return pod_of(self.namespace, self.label)
        return warren_pod()

    def records(self):
        time.sleep(1)
        p = self.find()
        pod = p["metadata"]["name"]
        lines = log_lines(self.namespace, pod)
        if pod == self.pod:
            n = restarts(p) - self.restarts
            if n == 1:
                # A container of the pod started again after the mark. The
                # records after the mark are in the log of the previous
                # container and in the whole log of the new container.
                lines = log_lines(self.namespace, pod, previous=True)[self.count:] + lines
            elif n > 1:
                raise RuntimeError(f"the pod {pod} started its containers again {n} times after the mark: records are lost")
            else:
                lines = lines[self.count:]
        out = []
        for line in lines:
            try:
                rec = json.loads(line)
            except ValueError:
                continue
            if isinstance(rec, dict):
                out.append(rec)
        return out


def mark():
    return LogMark()


def model_mark():
    return LogMark(OPENWEBUI, "app=e2e-model")


def audit(m):
    return [r for r in m.records() if r.get("log") == "audit"]


def access(recs, method=None, path=None, prefix=None, status=None, user=None, ws=None):
    out = []
    for r in recs:
        if r.get("msg") != "access":
            continue
        if method and r.get("method") != method:
            continue
        if path and r.get("path") != path:
            continue
        if prefix and not str(r.get("path", "")).startswith(prefix):
            continue
        if status is not None and r.get("status") != status:
            continue
        if user and r.get("user") != user:
            continue
        if ws is not None and bool(r.get("websocket")) != ws:
            continue
        out.append(r)
    return out


def ws_open_records(recs, prefix):
    return [r for r in recs if r.get("msg") == "websocket open" and str(r.get("path", "")).startswith(prefix)]


def origin_refusals(recs):
    """Records of an upgrade request that warren refused, for example because of an Origin header (section 5.3)."""
    return [r for r in recs if r.get("msg") == "access" and r.get("status") == 403 and str(r.get("detail", "")).startswith("upgrade:")]


def instance_calls(recs, template):
    return access(recs, "GET", f"/api/v1/terminals/templates/{template}/instance")


def metric(name):
    pod = warren_pod()["metadata"]["name"]
    r = kubectl("get", "--raw", f"/api/v1/namespaces/{SYSTEM}/pods/{pod}:9090/proxy/metrics", timeout=30)
    for line in r.stdout.splitlines():
        if line.startswith(name + " "):
            return float(line.split()[1])
    return None


# ---- WebSockets ----

class Conn:
    """A WebSocket to Open WebUI. A task reads the messages into a queue."""
    CLOSED = object()

    def __init__(self, ws):
        self.ws, self.queue, self.closed = ws, asyncio.Queue(), None
        self.task = asyncio.ensure_future(self.read())

    async def read(self):
        try:
            async for m in self.ws:
                await self.queue.put(m)
        except websockets.ConnectionClosed:
            pass
        finally:
            self.closed = (self.ws.close_code, self.ws.close_reason, time.time())
            await self.queue.put(Conn.CLOSED)

    async def send(self, message):
        await self.ws.send(message)

    async def get(self, pred=lambda m: True, timeout=10.0):
        end = time.monotonic() + timeout
        while True:
            left = end - time.monotonic()
            if left <= 0:
                return None
            try:
                m = await asyncio.wait_for(self.queue.get(), left)
            except (asyncio.TimeoutError, TimeoutError):
                return None
            if m is Conn.CLOSED:
                self.queue.put_nowait(Conn.CLOSED)
                return None
            if pred(m):
                return m

    async def json_message(self, kind, timeout=15.0):
        def pred(m):
            try:
                return isinstance(m, str) and json.loads(m).get("type") == kind
            except (ValueError, AttributeError):
                return False
        m = await self.get(pred, timeout)
        return json.loads(m) if m is not None else None

    async def output(self, pattern, timeout=20.0):
        buf = bytearray()

        def pred(m):
            buf.extend(m if isinstance(m, bytes) else m.encode())
            return re.search(pattern, bytes(buf)) is not None
        found = await self.get(pred, timeout)
        return found is not None, bytes(buf)

    async def wait_closed(self, timeout):
        try:
            await asyncio.wait_for(asyncio.shield(self.task), timeout)
        except (asyncio.TimeoutError, TimeoutError):
            pass
        return self.closed

    async def close(self):
        try:
            await self.ws.close()
        except Exception:
            pass
        await self.wait_closed(5)


async def ws_connect(path):
    # A browser always sends an Origin header. The value is the base URL of
    # Open WebUI (section 5).
    ws = await websockets.connect(WS_BASE + path, origin=BASE, proxy=None, ping_interval=None,
                                  max_size=None, open_timeout=30, close_timeout=5)
    return Conn(ws)


async def ws_first(user, template, route, chat=CHAT_WS, extra=None):
    """A WebSocket of the six routes with a first message (protocol.md, section 4.2.1)."""
    c = await ws_connect(f"/api/v1/terminals/{q(sel(template))}/{route}")
    first = {"type": "auth", "token": TOK[user], "chat_id": chat}
    first.update(extra or {})
    await c.send(json.dumps(first))
    return c


async def subscribe(c, path=HOME):
    await c.send(json.dumps({"type": "subscribe", "path": path}))


def new_session(user, template="personal", chat=CHAT_WS):
    r = term(user, template, "POST", "api/terminals", chat=chat)
    j = r.json() or {}
    if r.status != 200 or not j.get("id"):
        raise RuntimeError(f"cannot make a terminal session: {r}")
    return j["id"]


LOOP = asyncio.new_event_loop()


def arun(coro):
    return LOOP.run_until_complete(coro)


# ---- cases ----

class Blocked(Exception):
    """A case cannot start because an earlier case failed."""


class Case:
    def __init__(self, name):
        self.name, self.fails = name, []

    def check(self, cond, what, extra=None):
        if not cond:
            self.fails.append(what + ("" if extra is None else ": " + short(extra)))
        return bool(cond)

    def info(self, text):
        print(f"INFO {self.name} {text}", flush=True)

    def record(self, key, value):
        value = json.loads(json.dumps(value, default=str))
        print(f"RECORD {key} = {json.dumps(value)} (prediction: {json.dumps(PREDICTED.get(key))})", flush=True)
        expected = EXPECTED.get(key)
        if expected is not None and value != expected:
            self.fails.append(f"{key}: {json.dumps(value)}, expected {json.dumps(expected)}")
        return value

    def skip(self, part, cause):
        print(f"SKIP {self.name} {part}: {cause}", flush=True)


def need(key):
    if key not in STATE:
        raise Blocked(f"case {key.split()[0]} did not give its result")
    return STATE[key]


def stop_test(cause):
    """Rule 8 of section 3.2: stop the test program after this case."""
    STOP["cause"] = cause
    print(f"INFO stop condition of section 3.2: {cause}", flush=True)


# 5.1 Connection and templates (path F)

def e1(c):
    m = mark()
    r = http("GET", "/api/v1/configs/terminal_servers", "admin")
    conns = (r.json() or {}).get("TERMINAL_SERVER_CONNECTIONS") or []
    conn = next((x for x in conns if x.get("id") == CONNECTION), None)
    if not c.check(r.status == 200 and conn is not None, "the connection warren is in the configuration", r):
        return
    c.check(conn.get("server_type") == "orchestrator", "the connection has its type from the variable", conn.get("server_type"))
    v = http("POST", "/api/v1/configs/terminal_servers/verify", "admin", body=conn)
    c.check(v.status == 200 and (v.json() or {}).get("type") == "orchestrator", "verify reports the type orchestrator", v)
    recs = audit(m)
    c.check(access(recs, "GET", "/api/v1/terminals/templates", status=200), "the log has GET /api/v1/terminals/templates with 200")


def e2(c):
    r, ids = terminal_list("admin")
    want = sorted(sel(p) for p in POLICIES)
    c.check(r.status == 200, "status 200", r)
    c.check(set(want) <= set(ids), "one terminal for each policy", {"missing": sorted(set(want) - set(ids))})
    ours = [i for i in ids if i.startswith(f"template:{CONNECTION}:")]
    c.check(all(re.fullmatch(rf"template:{CONNECTION}:[a-z0-9-]+", i) for i in ours), "each ID has the form template:warren:{template_id}", ours)


def e3(c):
    r, ids = terminal_list("alice")
    c.check(r.status == 200, "status 200", r)
    c.record("E3 terminal list of alice before a share", ids)


def e4(c):
    m = mark()
    refused = []
    for p in POLICIES:
        grants = [{"principal_type": "user", "principal_id": ID[u], "permission": "read"} for u in ("alice", "bob")]
        r = templates(f"/{q(sel(p))}/access", body={"access_grants": grants}, method="POST")
        if not 200 <= r.status < 300:
            refused.append([p, r.status, r.detail()])
    recs = audit(m)
    gets = {p: len(access(recs, "GET", f"/api/v1/terminals/templates/{p}", status=200)) for p in POLICIES}
    writes = [f"{x.get('method')} {x.get('path')} {x.get('status')}" for x in access(recs, prefix="/api/v1/terminals/templates")
              if x.get("method") != "GET"]
    if all(n == 1 for n in gets.values()) and not writes:
        calls = "one GET with the status 200 for each share, and no write call"
    else:
        calls = {"GET 200 for each template": gets, "write calls": writes}
    c.record("E4 calls to warren for a share", calls)
    if not c.check(not refused, "Open WebUI accepts each share", refused):
        stop_test(f"result 1: Open WebUI did not accept a share of E4: {short(refused)}")
    else:
        STATE["E4 shares"] = True


def e8(c):
    need("E4 shares")
    want = {sel(p) for p in POLICIES}
    missing = {}
    for u in ("alice", "bob"):
        r, ids = terminal_list(u)
        c.check(r.status == 200, f"status 200 for {u}", r)
        if want - set(ids):
            missing[u] = sorted(want - set(ids))
    if not c.check(not missing, "each list has each terminal", missing):
        stop_test(f"result 2: after the shares of E4, a terminal list does not have each terminal: {short(missing)}")


def e7(c):
    model = pod_of(OPENWEBUI, "app=e2e-model")
    address = model["status"]["podIP"]
    m = mark()
    code = ("import sys, urllib.request, urllib.error\n"
            "key = sys.stdin.read().strip()\n"
            f"req = urllib.request.Request('{WARREN_URL}/api/v1/terminals/templates', headers={{'Authorization': 'Bearer ' + key}})\n"
            "try:\n"
            "    r = urllib.request.urlopen(req, timeout=5)\n"
            "    print('status', r.status)\n"
            "except urllib.error.HTTPError as e:\n"
            "    print('status', e.code)\n"
            "except Exception as e:\n"
            "    print('no connection', type(e).__name__, e)\n")
    r = kubectl("-n", OPENWEBUI, "exec", "-i", model["metadata"]["name"], "--", "python3", "-I", "-c", code, input=KEY + "\n", timeout=60)
    out = (r.stdout + r.stderr).strip()
    c.info(f"command output: {short(out)}")
    c.check(out.startswith("no connection"), "the command gets no connection in 5 seconds", out)
    recs = [x for x in audit(m) if str(x.get("remote", "")).rsplit(":", 1)[0] == address]
    c.check(not recs, "the log has no record for the request", recs)


def e6(c):
    # The user templates are on (specification 06, section 5.1): the list
    # has the names of templates.networkProfiles, and never custom.
    r = templates(f"/connections/{CONNECTION}/status")
    profiles = (r.json() or {}).get("network_profiles") or []
    c.check(r.status == 200, "status 200", r)
    c.check({"internet", "none"} <= set(profiles) and "custom" not in profiles, "network_profiles has internet and none, and not custom", profiles)


def model_public():
    """Section 4.2: admin makes the model e2e public before step 2."""
    r = http("POST", "/api/v1/models/model/access/update", "admin",
             body={"id": "e2e", "name": "e2e", "access_grants": [{"principal_type": "user", "principal_id": "*", "permission": "read"}]})
    if r.status != 200:
        print(f"FAIL setup: admin cannot make the model e2e public: {r}", flush=True)
    else:
        print("INFO setup: the model e2e is public", flush=True)


# 5.2 HTTP proxy (path A)

def e10(c):
    m = mark()
    r = term("alice", "personal", "GET", "files/cwd")
    recs = audit(m)
    if r.status == 403 and r.detail() == "Terminal access denied" and not access(recs, path="/files/cwd"):
        c.check(False, "Open WebUI refuses the request of alice because of her access", r)
        stop_test("result 3: Open WebUI refused the request of alice in E10 because of her access, and warren got no request")
        return
    c.check(r.status == 200, "status 200", r)
    hit = access(recs, "GET", "/files/cwd", user=ID["alice"])
    c.check(any(x.get("template") == "personal" and x.get("context") == ctx("alice") for x in hit),
            "the log has alice, the template personal, and her context", hit)
    c.check(len(sandboxes("personal", ctx("alice"))) == 1, "one pod exists")
    c.record("E10 instance call in the time of the case (Q6, path A)", bool(instance_calls(recs, "personal")))


def e11(c):
    w = write_file("alice", "personal", f"{HOME}/e2e-11.txt", "e2e-11-alice\n")
    c.check(w.status == 200, "alice writes a file", w)
    r = read_file("bob", "personal", f"{HOME}/e2e-11.txt")
    c.check(r.status == 404 or b"not found" in r.body.lower(), "bob gets a not found reply", r)
    c.check(len(sandboxes("personal")) == 2, "two pods exist", len(sandboxes("personal")))
    STATE["E11 file"] = True


def e12(c):
    chat = chat_new("alice", "e2e-12")
    r = term("alice", "by-chat", "GET", "files/cwd", chat=chat)
    c.check(r.status == 200, "the saved chat gets 200", r)
    m = mark()
    t = term("alice", "by-chat", "GET", "files/cwd", chat="local:e2e-12")
    # Warren also replies 409 for a context that is not complete, but with a
    # different text. The text of Open WebUI and no request at warren show
    # that the 409 comes from Open WebUI (protocol.md, section 10.7).
    c.check(t.status == 409 and t.detail() == "This terminal requires a saved chat",
            "the temporary chat gets 409 with the text of Open WebUI", t)
    c.check(not access(audit(m), path="/files/cwd"), "warren gets no request for the temporary chat")


def e13(c):
    w = write_file("alice", "team", f"{HOME}/e2e-13.txt", "e2e-13-shared\n")
    c.check(w.status == 200, "alice writes a file", w)
    r = read_file("bob", "team", f"{HOME}/e2e-13.txt")
    c.check(r.status == 200 and r.body == b"e2e-13-shared\n", "bob sees the same file", r)
    pods = sandboxes("team")
    c.check(len(pods) == 1 and pods[0]["metadata"]["annotations"].get(P + "context-id") == "default",
            "one pod exists, with the context default", [x["metadata"]["annotations"].get(P + "context-id") for x in pods])


def e14(c):
    m = mark()
    r = term("alice", "by-model", "GET", "files/cwd", model="e2e")
    c.check(r.status == 200, "the model e2e gets 200", r)
    recs = audit(m)
    c.check(any(x.get("context") == "model:e2e" for x in access(recs, "GET", "/files/cwd")), "the log has the context model:e2e")
    c.check(len(sandboxes("by-model", "model:e2e")) == 1, "one pod exists for model:e2e")
    m = mark()
    r = term("alice", "by-model", "GET", "files/cwd", model="e2e-private")
    c.record("E14 reply for the model e2e-private", [r.status, r.detail()])
    c.check(r.status != 200, "Open WebUI refuses the model e2e-private", r)
    recs = audit(m)
    c.check(not [x for x in recs if x.get("context") == "model:e2e-private"], "the log has no record with the context model:e2e-private")
    c.check(no_pod_starts("by-model", "model:e2e-private"), "no pod starts for model:e2e-private")


def e19(c):
    m = mark()
    r = term("alice", "tuned", "GET", "files/cwd")
    c.check(r.status == 200, "status 200", r)
    c.check(len(sandboxes("tuned", ctx("alice"))) == 1, "one pod of tuned exists")
    c.check(any(x.get("context") == ctx("alice") for x in access(audit(m), "GET", "/files/cwd", user=ID["alice"])),
            "the log has the context of alice")
    STATE["E19 tuned"] = True


def e15(c):
    need("E19 tuned")
    m = mark()
    r = term("bob", "tuned", "GET", "files/cwd")
    c.check(r.status == 403 and POLICY_TEXT.encode() in r.body, "status 403 with the text of warren", r)
    c.check(any(POLICY_TEXT in str(x.get("detail", "")) for x in access(audit(m))), "the log has the text in detail")
    c.check(no_pod_starts("tuned", ctx("bob")), "no pod starts for bob")


def e16(c):
    need("E11 file")
    bob_before = uids(sandboxes("personal", ctx("bob")))
    m = mark()
    r = term("alice", "personal", "GET", "files/view?" + urllib.parse.urlencode({"path": f"{HOME}/e2e-11.txt", "user_id": ID["bob"]}))
    c.check(r.status == 200 and r.body == b"e2e-11-alice\n", "the content is the content of alice", r)
    hit = access(audit(m), "GET", "/files/view")
    c.check(hit and all(x.get("user") == ID["alice"] and x.get("context") == ctx("alice") for x in hit),
            "the log has alice and her context", hit)
    c.check(len(bob_before) == 1 and uids(sandboxes("personal", ctx("bob"))) == bob_before, "the pod of bob has the same UID")


def e70(c):
    alice_before = uids(sandboxes("personal", ctx("alice")))
    m = mark()
    r = term("admin", "personal", "GET", "files/cwd", instance=ID["alice"])
    c.check(r.status == 200, "the request of admin gets 200", r)
    hit = access(audit(m), "GET", "/files/cwd")
    c.check(hit and all(x.get("user") == ID["alice"] and x.get("context") == ctx("alice") for x in hit),
            "the log has alice and her context", hit)
    c.check(len(alice_before) == 1 and uids(sandboxes("personal", ctx("alice"))) == alice_before, "the pod of alice has the same UID")
    c.check(sandboxes("personal", ctx("admin")) == [], "no pod exists for admin")
    m = mark()
    r = term("bob", "personal", "GET", "files/cwd", instance=ID["alice"])
    recs = audit(m)
    c.check(not [x for x in recs if x.get("user") == ID["alice"]], "no record of the request of bob has the ID of alice")
    c.record("E70 reply for bob", [r.status, r.detail()])
    c.record("E70 request of bob comes to warren", bool(access(recs, path="/files/cwd")))


# The minimum time of each transfer of E17. At full speed a transfer needs
# less than 1 second, and no read of the metric comes in that time.
TRANSFER_SECONDS = 10


def pause_until(start, part, parts):
    """Wait until the part of the time of a transfer is over."""
    time.sleep(max(0, start + TRANSFER_SECONDS * part / parts - time.time()))


def e17(c):
    data = os.urandom(64 * MIB)
    digest = hashlib.sha256(data).hexdigest()
    body, ctype = multipart("file", "e2e-17.bin", data)
    del data
    first = metric("process_resident_memory_bytes")
    if not c.check(first is not None, "the metric process_resident_memory_bytes exists"):
        return

    def read():
        try:
            return metric("process_resident_memory_bytes")
        except Exception:
            return None

    def measure(name, transfer):
        """Do one transfer. Read the metric each second in its time, and one
        time directly after it. The result is all values."""
        values, done = [], threading.Event()

        def sample():
            while not done.wait(1):
                values.append(read())
        t = threading.Thread(target=sample, daemon=True)
        t.start()
        try:
            transfer()
        finally:
            done.set()
        # Warren gives memory back only some time after its use. Thus this
        # read also finds a file that warren kept until now.
        last = next((v for v in (read() for _ in range(3)) if v is not None), None)
        t.join(5)
        during = [v for v in values if v is not None]
        c.check(len(during) >= 3, f"3 reads of the metric or more in the time of the {name}", len(during))
        c.check(last is not None, f"a read of the metric directly after the {name}")
        return during + ([] if last is None else [last])

    def upload():
        def parts():
            start, count = time.time(), (len(body) + MIB - 1) // MIB
            for i in range(count):
                yield body[i * MIB:(i + 1) * MIB]
                pause_until(start, i + 1, count)
        r = term("alice", "personal", "POST", "files/upload?" + urllib.parse.urlencode({"directory": HOME}),
                 raw=parts(), headers={"Content-Type": ctype, "Content-Length": str(len(body))})
        c.check(r.status == 200, "the upload gets 200", r)

    h = hashlib.sha256()

    def download():
        req = urllib.request.Request(f"{BASE}/api/v1/terminals/{q(sel('personal'))}/files/view?" +
                                     urllib.parse.urlencode({"path": f"{HOME}/e2e-17.bin"}),
                                     headers={"Authorization": "Bearer " + TOK["alice"]})
        with opener.open(req, timeout=310) as resp:
            start, size = time.time(), 0
            while True:
                chunk = resp.read(MIB)
                if not chunk:
                    break
                h.update(chunk)
                size += len(chunk)
                pause_until(start, size, 64 * MIB)

    samples = measure("upload", upload) + measure("download", download)
    c.check(h.hexdigest() == digest, "the SHA-256 value of the download is the value of the upload")
    peak = max(samples + [first])
    c.info(f"resident memory: first {first / MIB:.1f} MiB, maximum {peak / MIB:.1f} MiB, {len(samples)} samples")
    c.check(peak < first + 32 * MIB, "the maximum is less than the first value plus 32 MiB", [first, peak])


HTTP_SERVER = r'''# The HTTP server of case E18. It uses only the standard library.
import http.server, socket

class Handler(http.server.BaseHTTPRequestHandler):
    def reply(self, status, headers):
        body = b"e2e-18\n"
        self.send_response(status)
        for k, v in headers:
            self.send_header(k, v)
        self.send_header("Content-Type", "text/plain")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        if self.path == "/a":
            self.reply(200, [("Set-Cookie", "e2e=1; Path=/")])
        elif self.path == "/b":
            self.reply(302, [("Location", "http://e2e.invalid/y")])
        elif self.path == "/c":
            address = socket.gethostbyname(socket.gethostname())
            self.reply(302, [("Location", "http://%s:8000/x" % address)])
        else:
            self.reply(404, [])

    def log_message(self, *args):
        pass

http.server.ThreadingHTTPServer(("0.0.0.0", 8765), Handler).serve_forever()
'''


def port_listens(user, template, port):
    r = term(user, template, "GET", "ports")
    return r.status == 200 and any(p.get("port") == port for p in (r.json() or {}).get("ports") or [])


def start_server(c, name, source, port):
    w = write_file("alice", "personal", f"{HOME}/{name}", source)
    c.check(w.status == 200, f"alice writes {name}", w)
    # A command with no wait value continues after the reply. The server is
    # a child process of Open Terminal, thus GET /ports shows its port.
    s = term("alice", "personal", "POST", "execute", body={"command": f"python3 {HOME}/{name}"})
    c.check(s.status == 200, f"alice starts {name}", s)
    return c.check(wait(lambda: port_listens("alice", "personal", port), 30, 2), f"port {port} listens")


def e18(c):
    if not start_server(c, "e2e_http.py", HTTP_SERVER, 8765):
        return
    pods = sandboxes("personal", ctx("alice"))
    address = pods[0]["status"].get("podIP", "") if pods else ""
    a = term("alice", "personal", "GET", "proxy/8765/a")
    c.check(a.status == 200 and not a.headers.get_all("Set-Cookie"), "/a: status 200 and no Set-Cookie", [a.status, a.headers.get_all("Set-Cookie")])
    b = term("alice", "personal", "GET", "proxy/8765/b")
    c.check(b.status == 302 and b.headers.get("Location") == "http://e2e.invalid/y", "/b: 302 with the same Location", [b.status, b.headers.get("Location")])
    d = term("alice", "personal", "GET", "proxy/8765/c")
    location = d.headers.get("Location") or ""
    c.check(d.status == 302 and address and address not in location, "/c: 302 without the address of the pod", [d.status, location])
    c.record("E18 Location of /c at the client", location)


# 5.3 WebSockets (path B)

async def e20_async(c):
    m = mark()
    sid = new_session("alice")
    ws = await ws_first("alice", "personal", f"api/terminals/{sid}")
    # The terminal shows the input with "$((10+10))", thus only the output
    # has "e2e-20 ok".
    await ws.send(b'echo "e2e-$((10+10)) ok"\n')
    found, buf = await ws.output(rb"e2e-20 ok")
    c.check(found, "the output of the command comes back", buf[-200:])
    await ws.close()
    recs = audit(m)
    opened = ws_open_records(recs, f"/api/terminals/{sid}")
    c.check(any(x.get("user") == ID["alice"] for x in opened), "the log has websocket open for the route", opened)
    c.check(not origin_refusals(recs), "warren refused no upgrade request (if it did, rule 7 of section 3.2 applies)", origin_refusals(recs))
    c.record("E20 instance call in the time of the case (Q6, path B)", bool(instance_calls(recs, "personal")))


async def e21_async(c):
    ws = await ws_first("alice", "personal", "events")
    await subscribe(ws)
    r = await ws.json_message("fs:ready")
    if not c.check(r is not None, "fs:ready comes", ws.closed):
        await ws.close()
        return
    w = write_file("alice", "personal", f"{HOME}/e2e-21.txt", "e2e-21\n")
    c.check(w.status == 200, "alice changes a file", w)
    change = await ws.json_message("fs:change", 20)
    c.check(change == {"type": "fs:change"}, "fs:change comes, with no file name", change)
    await ws.close()


async def e22_async(c):
    m = mark()
    ws = await ws_first("bob", "tuned", "events")
    closed = await ws.wait_closed(30)
    if c.check(closed is not None, "the WebSocket closes"):
        c.record("E22 close code", closed[0])
    else:
        await ws.close()
    recs = access(audit(m), path="/events", ws=True)
    c.check(any(POLICY_TEXT in str(x.get("detail", "")) for x in recs), "the log has a WebSocket record with the text in detail", recs)
    c.check(no_pod_starts("tuned", ctx("bob")), "no pod starts for bob")


async def e27_async(c):
    bob_before = uids(sandboxes("personal", ctx("bob")))
    m = mark()
    ws = await ws_first("alice", "personal", "events", extra={"instance_user_id": ID["bob"]})
    closed = await ws.wait_closed(10)
    result = None
    if closed is None:
        await subscribe(ws)
        await ws.json_message("fs:ready", 10)
        await ws.close()
    recs = audit(m)
    c.check(not [x for x in recs if x.get("user") == ID["bob"] and (x.get("websocket") or x.get("msg") == "websocket open")],
            "no WebSocket record of this case has the ID of bob")
    c.check(len(bob_before) == 1 and uids(sandboxes("personal", ctx("bob"))) == bob_before, "the pod of bob has the same UID")
    opened = ws_open_records(recs, "/events")
    if closed is not None and not opened and not access(recs, path="/events"):
        result = f"Open WebUI closes with {closed[0]} and the text {closed[1]}, and warren gets no request"
    elif any(x.get("user") == ID["alice"] for x in opened):
        result = "the log has websocket open with the user ID of alice"
    else:
        result = {"close": closed and list(closed[:2]), "websocket open": opened}
    c.record("E27 result", result)


async def e23_async(c):
    stop_instance("personal", "alice")
    m = mark()
    t0 = time.time()
    ws = await ws_first("alice", "personal", "events")
    await subscribe(ws)
    # The test sends no HTTP request to the terminal until a pod is ready.
    up = await asyncio.to_thread(wait, lambda: any(ready(p) for p in sandboxes("personal", ctx("alice"))), 120, 2)
    started = time.time() - t0
    c.info(f"the pod was ready after {started:.0f} s")
    c.check(up, "a pod starts because of the WebSocket alone")
    if ws.closed is None:
        await ws.json_message("fs:ready", max(1, 90 - (time.time() - t0)))
    if ws.closed is None:
        write_file("alice", "personal", f"{HOME}/e2e-23.txt", "e2e-23\n")
        change = await ws.json_message("fs:change", max(1, 90 - (time.time() - t0)))
        if change is not None:
            c.check(change == {"type": "fs:change"}, "the file change message comes on the first WebSocket", change)
            await ws.close()
            return
    closed = await ws.wait_closed(5)
    # The limit of warren (wsStartTimeout) starts at its own upgrade and also
    # contains the work after the pod is ready. Thus the clock of the client
    # does not decide the slow start. The record of warren decides it: the
    # WebSocket record of /events with the detail "sandbox not ready".
    slow = [x for x in access(audit(m), path="/events", ws=True) if x.get("detail") == "sandbox not ready"]
    if not c.check(closed is not None and slow, "the change comes in 90 s, or the start took more than the limit of warren and the WebSocket closed",
                   {"close": closed, "start": round(started)}):
        await ws.close()
        return
    c.info(f"slow start: the first WebSocket closed {closed[2] - t0:.0f} s after its start")
    c.record("E23 close code of the first WebSocket", closed[0])
    ws2 = await ws_first("alice", "personal", "events")
    await subscribe(ws2)
    c.check(await ws2.json_message("fs:ready") is not None, "fs:ready on the second WebSocket")
    write_file("alice", "personal", f"{HOME}/e2e-23.txt", "e2e-23 second\n")
    change = await ws2.json_message("fs:change", 20)
    c.check(change == {"type": "fs:change"}, "the second WebSocket gets the message", change)
    await ws2.close()


async def e26_async(c):
    sid = new_session("alice")
    stop_instance("personal", "alice")
    m = mark()
    t0 = time.time()
    ws = await ws_first("alice", "personal", f"api/terminals/{sid}")
    closed = await ws.wait_closed(120)
    c.check(closed is not None, "the WebSocket closes")
    if closed is None:
        await ws.close()
        return
    code = closed[0]
    # The limit of warren (wsStartTimeout) starts at its own upgrade, thus the
    # clock of the client does not decide the slow start. The result decides it.
    slow = any(x.get("detail") == "sandbox not ready" for x in access(audit(m), ws=True, prefix="/api/terminals/"))
    if code == 1013 or slow:
        c.info(f"the first attempt got {code} after {closed[2] - t0:.0f} s (start limit of warren); a second attempt follows")
        ws = await ws_first("alice", "personal", f"api/terminals/{sid}")
        closed = await ws.wait_closed(120)
        code = closed[0] if closed else None
    c.record("E26 close code", code)
    recs = access(audit(m), ws=True, prefix="/api/terminals/")
    c.check(any(str(x.get("detail", "")).startswith("dial sandbox:") for x in recs), "the log has a WebSocket record with dial sandbox:", recs)


ECHO_SERVER = r'''# The WebSocket echo server of case E25. It uses only the standard library.
import base64, hashlib, socket, struct, threading

GUID = b"258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

def read_exact(conn, buf, n):
    while len(buf) < n:
        chunk = conn.recv(65536)
        if not chunk:
            raise EOFError
        buf += chunk
    return buf[:n], buf[n:]

def frame(opcode, payload):
    head = bytes([0x80 | opcode])
    n = len(payload)
    if n < 126:
        head += bytes([n])
    elif n < 65536:
        head += bytes([126]) + struct.pack("!H", n)
    else:
        head += bytes([127]) + struct.pack("!Q", n)
    return head + payload

def serve(conn):
    try:
        buf = b""
        while b"\r\n\r\n" not in buf:
            chunk = conn.recv(65536)
            if not chunk:
                return
            buf += chunk
        head, buf = buf.split(b"\r\n\r\n", 1)
        key = b""
        for line in head.split(b"\r\n")[1:]:
            name, _, value = line.partition(b":")
            if name.strip().lower() == b"sec-websocket-key":
                key = value.strip()
        accept = base64.b64encode(hashlib.sha1(key + GUID).digest())
        conn.sendall(b"HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"
                     b"Sec-WebSocket-Accept: " + accept + b"\r\n\r\n")
        while True:
            h, buf = read_exact(conn, buf, 2)
            opcode, n = h[0] & 0x0F, h[1] & 0x7F
            if n == 126:
                x, buf = read_exact(conn, buf, 2)
                n = struct.unpack("!H", x)[0]
            elif n == 127:
                x, buf = read_exact(conn, buf, 8)
                n = struct.unpack("!Q", x)[0]
            mask = b""
            if h[1] & 0x80:
                mask, buf = read_exact(conn, buf, 4)
            payload, buf = read_exact(conn, buf, n)
            if mask:
                payload = bytes(b ^ mask[i % 4] for i, b in enumerate(payload))
            if opcode == 8:
                conn.sendall(frame(8, payload[:2]))
                return
            if opcode == 9:
                conn.sendall(frame(10, payload))
            elif opcode in (1, 2):
                conn.sendall(frame(opcode, payload))
    except (EOFError, OSError):
        pass
    finally:
        conn.close()

server = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
server.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
server.bind(("127.0.0.1", 8766))
server.listen(16)
while True:
    conn, _ = server.accept()
    threading.Thread(target=serve, args=(conn,), daemon=True).start()
'''


def jwt_payload(token):
    part = token.split(".")[1]
    return json.loads(base64.urlsafe_b64decode(part + "=" * (-len(part) % 4)))


async def e25_async(c):
    r = term("alice", "personal", "POST", "browser/sessions", body={})
    j = r.json() or {}
    if not c.check(r.status == 200 and j.get("id") and j.get("token"), "step 1: browser/sessions gives an ID and a token", r):
        return
    try:
        typ = jwt_payload(j["token"]).get("typ")
    except Exception as e:
        typ = f"not a JWT: {type(e).__name__}"
    c.check(typ == "browser_view", "step 2: the token is a JWT with typ browser_view", typ)
    relay = CLIENT_NAMES_RELAY_TARGET and start_server(c, "e2e_echo.py", ECHO_SERVER, 8766)
    m = mark()
    ws = await ws_connect(f"/api/v1/terminals/{q(sel('personal'))}/browser/view/{j['id']}/{j['token']}/ws")
    recs = audit(m)
    path = f"/browser/view/{j['id']}/REDACTED/ws"
    c.check(any(x.get("path") == path for x in ws_open_records(recs, "/browser/view/")), "step 3: the log has websocket open with the path " + path,
            ws_open_records(recs, "/browser/view/"))
    c.check(not origin_refusals(recs), "warren refused no upgrade request (if it did, rule 7 of section 3.2 applies)", origin_refusals(recs))
    if not CLIENT_NAMES_RELAY_TARGET:
        c.skip("step 4", "a client of Open WebUI cannot name a target in the sandbox (open item O8)")
        await ws.close()
        return
    if not relay:
        await ws.close()
        return
    await ws.send(json.dumps({"url": "ws://127.0.0.1:8766/"}))
    opened = await ws.json_message("open", 15)
    c.check(opened is not None, "step 4: the first message of the server is {\"type\":\"open\"}", ws.closed)
    await ws.send("e2e-25-echo")
    echo = await ws.get(lambda m: m == "e2e-25-echo", 15)
    if c.check(echo is not None, "step 4: the message comes back", ws.closed):
        STATE["E25 relay"] = ws
    else:
        await ws.close()


async def e24_async(c):
    relay = STATE.get("E25 relay")
    if relay is None:
        c.info("no relay WebSocket of E25: E24 has only two WebSockets")
    sid = new_session("alice")
    term_ws = await ws_first("alice", "personal", f"api/terminals/{sid}")
    await term_ws.send(b'export E2E_MARK=e2e-$((20+4)); echo "set-$((1+1))"\n')
    found, buf = await term_ws.output(rb"set-2")
    c.check(found, "step 1: the shell sets E2E_MARK", buf[-200:])
    events = await ws_first("alice", "personal", "events")
    await subscribe(events)
    c.check(await events.json_message("fs:ready") is not None, "step 1: the events WebSocket is ready")
    conns = {"terminal": term_ws, "events": events}
    if relay is not None:
        conns["relay"] = relay
    sandbox_before = uids(sandboxes("personal", ctx("alice")))
    old = warren_pod()["metadata"]["name"]
    # Step 2: save the log of the warren pod (section 5).
    with open(os.path.join(HERE, "warren-before-restart.log"), "w") as f:
        f.write(kubectl("-n", SYSTEM, "logs", old).stdout)
    # Step 3.
    await asyncio.to_thread(kubectl, "-n", SYSTEM, "rollout", "restart", "deploy/warren")
    status = await asyncio.to_thread(kubectl, "-n", SYSTEM, "rollout", "status", "deploy/warren", "--timeout=240s", timeout=270)
    t_end = time.time()
    c.check(status.returncode == 0, "kubectl rollout status ends", status.stderr.strip())
    for name, conn in conns.items():
        closed = await conn.wait_closed(max(0.5, t_end + 30 - time.time()))
        if closed is None:
            # A late close is a FAIL, but its code and text are still the
            # answer to Q8 for this route. Wait 60 seconds more for them.
            closed = await conn.wait_closed(max(0.5, t_end + 90 - time.time()))
        if closed is not None:
            c.record(f"E24 close of the {name} WebSocket", list(closed[:2]))
        c.check(closed is not None and closed[2] - t_end <= 30, f"the {name} WebSocket closes in 30 s",
                closed and {"code": closed[0], "text": closed[1], "seconds after rollout status": round(closed[2] - t_end)})
    STATE["E24 terminal close"] = term_ws.closed and list(term_ws.closed[:2])
    # Step 4: a new WebSocket for the same terminal session.
    out = b""
    if term_ws.closed is not None:
        ok = False
        while not ok and time.time() < term_ws.closed[2] + 60:
            ws = await ws_first("alice", "personal", f"api/terminals/{sid}")
            await ws.send(b'echo "M=[$E2E_MARK]"\n')
            ok, out = await ws.output(rb"M=\[e2e-24\]", 15)
            await ws.close()
            if not ok:
                await asyncio.sleep(2)
        c.check(ok, "step 4: the new WebSocket opens, and the output has e2e-24", out[-200:])
    c.check(uids(sandboxes("personal", ctx("alice"))) == sandbox_before, "the pod of the sandbox has the same UID")
    c.check(warren_pod()["metadata"]["name"] != old, "the warren pod has a new name")
    for conn in conns.values():
        await conn.close()


def warren_ready():
    r = kubectl("-n", SYSTEM, "rollout", "status", "deploy/warren", "--timeout=240s", timeout=270)
    if r.returncode != 0:
        print(f"FAIL setup: warren is not ready after E24: {r.stderr.strip()}", flush=True)
    time.sleep(5)


# 5.4 Tool calls and helper calls (paths C and D)

TOOL_MESSAGE = json.dumps({"tool": "run_command", "arguments": {"command": "echo e2e-$((40+2))", "wait": 10}})


def tool_names(req):
    names = set()
    for t in req.get("tools") or []:
        fn = t.get("function") if isinstance(t, dict) and isinstance(t.get("function"), dict) else t
        if isinstance(fn, dict) and fn.get("name"):
            names.add(fn["name"])
    return names


def tool_turn(c, title):
    chat = chat_new("alice", title)
    mm = model_mark()
    r, msg = chat_turn("alice", chat, "e2e", TOOL_MESSAGE, sel("personal"))
    c.check(r.status == 200, "the completion request gets 200", r)
    results = tool_results(msg)
    c.check(any("e2e-42" in x for x in results), "the chat record has a tool result with e2e-42", {"output": results, "error": msg.get("error")})
    reqs = [x for x in mm.records() if "model" in x and "messages" in x]
    with_tool = [x for x in reqs if "run_command" in tool_names(x)]
    c.check(with_tool, "the model server got the tool run_command", [sorted(tool_names(x)) for x in reqs])
    return with_tool


def e30(c):
    m = mark()
    with_tool = tool_turn(c, "e2e-30")
    if with_tool:
        req = with_tool[0]
        desc = next((t["function"].get("description") or "" for t in req.get("tools") or []
                     if isinstance(t, dict) and isinstance(t.get("function"), dict) and t["function"].get("name") == "run_command"), "")
        system = " ".join(str(x.get("content")) for x in req.get("messages") or [] if isinstance(x, dict) and x.get("role") == "system")
        c.check(HOME in desc or HOME in system, "the request has the working directory of the sandbox", short(desc[-200:]))
        STATE["E30 tools"] = sorted(tool_names(req))
    c.record("E30 instance call in the time of the case (Q6, path C)", bool(instance_calls(audit(m), "personal")))


def e31(c):
    tools = need("E30 tools")
    stop_instance("personal", "alice")
    with_tool = tool_turn(c, "e2e-31")
    if with_tool:
        c.check(sorted(tool_names(with_tool[0])) == tools, "the tool list is the same list as in E30", sorted(tool_names(with_tool[0])))


def e32(c):
    chat = chat_new("alice", "e2e-32")
    r = term("alice", "personal", "GET", "files/cwd", chat=chat)
    cwd = (r.json() or {}).get("cwd") or HOME
    c.check(r.status == 200, "files/cwd", r)
    m = mark()
    listing = term("alice", "personal", "GET", "files/list?" + urllib.parse.urlencode({"directory": cwd}), chat=chat)
    c.check(listing.status == 200, "files/list", listing)
    content = ("e2e-32 " + secrets.token_hex(8) + "\n").encode()
    body, ctype = multipart("file", "e2e-32.txt", content)
    up = term("alice", "personal", "POST", "files/upload?" + urllib.parse.urlencode({"directory": cwd}), raw=body,
              chat=chat, headers={"Content-Type": ctype})
    c.check(up.status == 200, "the upload gets 200", up)
    c.check(access(audit(m), "POST", "/files/upload", status=200, user=ID["alice"]), "the log has POST /files/upload with 200 and alice")
    back = read_file("alice", "personal", cwd.rstrip("/") + "/e2e-32.txt")
    c.check(back.status == 200 and back.body == content, "alice reads the same content from the working directory", back)
    r, msg = chat_turn("alice", chat, "e2e", "e2e-32: a plain text with a file", sel("personal"))
    c.check(r.status == 200 and "e2e-plain" in json.dumps(msg), "the chat turn with a plain text ends", {"reply": repr(r), "error": msg.get("error")})


# 5.5 Agent sessions (path G)

def e40(c):
    with open(os.path.join(HERE, "agent.py")) as f:
        source = f.read()
    w = write_file("alice", "agent", f"{HOME}/e2e_agent.py", source)
    if not c.check(w.status == 200, "step 1: alice writes the agent", w):
        return
    stop_instance("agent", "alice")
    chat = chat_new("alice", "e2e-40")
    model_id = f"agent:{q(sel('agent'))}:acp-e2e:e2e"
    m = mark()
    ids = []
    # The first request starts the pod again. Open WebUI shows no agent
    # model when the discovery fails (protocol.md, section 4.7).
    for _ in range(4):
        r = http("GET", "/api/models?" + urllib.parse.urlencode({"terminal_id": sel("agent"), "chat_id": chat}), "alice")
        ids = [x.get("id") for x in (r.json() or {}).get("data") or [] if isinstance(x, dict)]
        if model_id in ids:
            break
        time.sleep(10)
    c.check(model_id in ids, "step 2: the list has the model of the agent e2e", [i for i in ids if str(i).startswith("agent:")])
    recs = audit(m)
    agents = access(recs, "GET", "/agents", status=200)
    c.check(agents and all(x.get("user") == ID["alice"] and x.get("template") == "agent" for x in agents),
            "step 2: the log has GET /agents with 200, with alice and the template agent", agents)
    m = mark()
    r, msg = chat_turn("alice", chat, model_id, "e2e-40: hello agent", sel("agent"))
    c.check(r.status == 200, "step 3: the completion request gets 200", r)
    c.check("e2e-agent-ok" in json.dumps(msg), "step 3: the chat record has e2e-agent-ok", {"content": msg.get("content"), "error": msg.get("error")})
    recs = audit(m)
    start = access(recs, "POST", "/agents/acp-e2e/sessions", status=200)
    c.check(start and all(x.get("user") == ID["alice"] and x.get("template") == "agent" for x in start),
            "step 3: the log has POST /agents/acp-e2e/sessions with 200, with alice and the template agent", start)
    opened = [x for x in ws_open_records(recs, "/agents/sessions/") if str(x.get("path", "")).endswith("/connect")]
    c.check(opened and all(x.get("user") == ID["alice"] and x.get("template") == "agent" for x in opened),
            "step 3: the log has websocket open for /agents/sessions/{id}/connect, with alice and the template agent", opened)
    c.check(not origin_refusals(recs), "warren refused no upgrade request (if it did, rule 7 of section 3.2 applies)", origin_refusals(recs))
    c.info(f"DELETE /agents/sessions in the log: {bool(access(recs, 'DELETE', prefix='/agents/sessions/'))}")


# 5.6 Instance operations (path F)

def instance_list(template="personal"):
    r = templates(f"/{q(sel(template))}/instances")
    rows = r.json() if isinstance(r.json(), list) else []
    return r, {x.get("context_id"): x.get("status") for x in rows if isinstance(x, dict)}


def e50(c):
    for u in ("alice", "bob"):
        r = term(u, "personal", "GET", "files/cwd")
        c.check(r.status == 200, f"files/cwd of {u}", r)
    r, rows = instance_list()
    c.check(r.status == 200, "status 200", r)
    c.check(rows.get(ctx("alice")) == "running" and rows.get(ctx("bob")) == "running", "alice and bob are running", rows)


def e54(c):
    # Open item O15, option (a): the status of alice and bob comes from the
    # instance list. admin reads the status of the own instance with the
    # status route.
    r = term("admin", "personal", "GET", "files/cwd")
    c.check(r.status == 200, "step 1: files/cwd of admin", r)
    m = mark()
    s = templates(f"/{q(sel('personal'))}/instance")
    c.check(s.status == 200 and (s.json() or {}).get("status") == "running", "step 1: the status of the instance of admin is running", s)
    c.check(access(audit(m), "GET", "/api/v1/terminals/templates/personal/instance", status=200), "step 1: the log has the instance call with 200")
    _, rows = instance_list()
    c.check(rows.get(ctx("alice")) == "running", "step 1: the list has alice with running", rows)
    stop_instance("personal", "bob")
    _, rows = instance_list()
    c.check(rows.get(ctx("bob")) == "stopped", "step 2: the list has bob with stopped", rows)
    s = operation("start", "personal", "bob")
    c.check(s.status == 200 and (s.json() or {}).get("status") == "running", "step 3: the start replies running", s)
    c.check(len(sandboxes("personal", ctx("bob"))) == 1, "step 3: one pod of bob exists")


def e51(c):
    w = write_file("alice", "personal", f"{HOME}/e2e-51.txt", "e2e-51\n")
    c.check(w.status == 200, "alice writes a file", w)
    pod_before = uids(sandboxes("personal", ctx("alice")))
    vol_before = uids(sandboxes("personal", ctx("alice"), "pvc"))
    stop_instance("personal", "alice")
    c.check(uids(sandboxes("personal", ctx("alice"), "pvc")) == vol_before and len(vol_before) == 1, "the volume has the same UID")
    r = read_file("alice", "personal", f"{HOME}/e2e-51.txt")
    c.check(r.status == 200 and r.body == b"e2e-51\n", "the file has the same content", r)
    after = uids(sandboxes("personal", ctx("alice")))
    c.check(len(after) == 1 and after != pod_before, "the read starts a new pod", [pod_before, after])


def e52(c):
    before = uids(sandboxes("personal", ctx("alice")))
    r = operation("restart", "personal", "alice")
    c.check(r.status == 200 and (r.json() or {}).get("status") == "running", "the reply has the status running", r)
    after = sandboxes("personal", ctx("alice"))
    c.check(len(after) == 1 and uids(after) != before and ready(after[0]), "a new pod operates", [before, uids(after)])


def e55(c):
    r = term("bob", "personal", "GET", "files/cwd")
    c.check(r.status == 200, "files/cwd of bob", r)
    alice_before = uids(sandboxes("personal", ctx("alice")))
    m = mark()
    s1 = templates(f"/{q(sel('personal'))}/stop", "alice", "POST", {"chat_id": None, "model_id": None})
    c.record("E55 step 1 reply", [s1.status, s1.detail()])
    time.sleep(10)
    c.record("E55 step 1 pod of alice stops", uids(sandboxes("personal", ctx("alice"))) != alice_before)
    bob_pod = uids(sandboxes("personal", ctx("bob")))
    bob_vol = uids(sandboxes("personal", ctx("bob"), "pvc"))
    m = mark()
    s2 = templates(f"/{q(sel('personal'))}/stop", "alice", "POST", {"user_id": ID["bob"], "chat_id": None, "model_id": None})
    time.sleep(10)
    c.check(len(bob_pod) == 1 and uids(sandboxes("personal", ctx("bob"))) == bob_pod, "step 2: the pod of bob has the same UID")
    c.check(len(bob_vol) == 1 and uids(sandboxes("personal", ctx("bob"), "pvc")) == bob_vol, "step 2: the volume of bob has the same UID")
    c.record("E55 step 2 reply", [s2.status, s2.detail()])
    c.record("E55 step 2 call to warren", bool(access(audit(m), "POST", "/api/v1/terminals/templates/personal/stop")))


def e53(c):
    pod_before = uids(sandboxes("personal", ctx("alice")))
    vol_before = uids(sandboxes("personal", ctx("alice"), "pvc"))
    r = operation("delete", "personal", "alice")
    c.check(r.status == 200, "the delete operation gets 200", r)
    gone = wait(lambda: not sandboxes("personal", ctx("alice")) and not sandboxes("personal", ctx("alice"), "pvc"), 120)
    c.check(gone, "the pod and the volume of alice are gone")
    r = term("alice", "personal", "GET", "files/cwd")
    c.check(r.status == 200, "files/cwd of alice", r)
    pods, vols = sandboxes("personal", ctx("alice")), sandboxes("personal", ctx("alice"), "pvc")
    c.check(len(pods) == 1 and uids(pods) != pod_before, "a new pod exists", [pod_before, uids(pods)])
    c.check(len(vols) == 1 and uids(vols) != vol_before, "a new volume exists", [vol_before, uids(vols)])
    ls = term("alice", "personal", "GET", "files/list?" + urllib.parse.urlencode({"directory": HOME}))
    entries = (ls.json() or {}).get("entries") or []
    names = sorted(str(e.get("name") if isinstance(e, dict) else e) for e in entries)
    c.check(ls.status == 200 and not names, "the home directory is empty", names)


# 5.7 Lifecycle

def e60(c):
    w = write_file("alice", "short-idle", f"{HOME}/e2e-60.txt", "e2e-60\n")
    c.check(w.status == 200, "alice writes a file", w)
    before = uids(sandboxes("short-idle", ctx("alice")))
    t0 = time.time()
    if not c.check(pod_gone("short-idle", "alice", 150), "the pod stops in 150 s"):
        return
    c.info(f"the pod stopped after {time.time() - t0:.0f} s")
    r = read_file("alice", "short-idle", f"{HOME}/e2e-60.txt")
    c.check(r.status == 200 and r.body == b"e2e-60\n", "the file has the same content", r)
    after = uids(sandboxes("short-idle", ctx("alice")))
    c.check(len(after) == 1 and after != before, "the read starts a new pod")


def q8_close(q8, text):
    """Return the close [code, text] that the client gets when warren closes
    with the code of q8 and the text `text`, by the answer to Q8 (E24).

    If the client got the restart text of warren in E24, Open WebUI passes
    the text of warren, and the client gets `text`. Otherwise Open WebUI does
    not pass the text of warren: the client gets the same text as in E24
    (an empty text, or a text of Open WebUI)."""
    code, got = q8[0], q8[1]
    return [code, text if got == RESTART_TEXT else got]


async def e62_async(c):
    sid = new_session("alice", "short-life")
    ws = await ws_first("alice", "short-life", f"api/terminals/{sid}")
    w = write_file("alice", "short-life", f"{HOME}/e2e-62.txt", "e2e-62\n")
    c.check(w.status == 200, "alice writes a file", w)
    before = uids(sandboxes("short-life", ctx("alice")))
    closed = await ws.wait_closed(240)
    if not c.check(closed is not None, "the WebSocket closes in 240 s"):
        await ws.close()
        return
    value = c.record("E62 close at the client", list(closed[:2]))
    c.check(value[0] == 1012, "the close code is 1012", value)
    q8 = STATE.get("E24 terminal close") or EXPECTED.get("E24 close of the terminal WebSocket")
    # With no answer to Q8 the case cannot do this comparison: that is a
    # FAIL (an earlier case failed), not a pass with nothing to compare.
    if c.check(q8 is not None, "an answer to Q8 from E24 exists (close of the terminal WebSocket)"):
        expected = q8_close(q8, MAX_LIFETIME_TEXT)
        c.check(value[1] == expected[1], "the text agrees with the answer to Q8 (E24) for the reason max_lifetime",
                [value, q8, expected])
    r = read_file("alice", "short-life", f"{HOME}/e2e-62.txt")
    c.check(r.status == 200 and r.body == b"e2e-62\n", "the file has the same content", r)
    after = uids(sandboxes("short-life", ctx("alice")))
    c.check(len(after) == 1 and after != before, "the read starts a new pod")


# 5.1, step 8 of the sequence

def e5(c):
    m = mark()
    data = {"name": "Spare sandbox", "scope": "user", "image": None, "cpu_limit": None, "memory_limit": None,
            "storage": None, "network_profile": None, "env": None}
    p = templates(f"/{q(sel('spare'))}", method="PATCH", body=data)
    d = templates(f"/{q(sel('spare'))}", method="DELETE")
    c.record("E5 reply of Open WebUI to PATCH", [p.status, p.detail()])
    c.record("E5 reply of Open WebUI to DELETE", [d.status, d.detail()])
    calls = [f"{x.get('method')} {x.get('status')}" for x in access(audit(m), prefix="/api/v1/terminals/templates/spare")]
    c.record("E5 calls to warren", calls)
    for verb in ("PATCH", "DELETE"):
        hit = [x for x in calls if x.startswith(verb + " ")]
        c.check(all(x == verb + " 403" for x in hit), f"a {verb} that comes to warren has the status 403", hit)
    c.record("E5 body has the detail text of warren", [p.detail() == READ_ONLY_TEXT, d.detail() == READ_ONLY_TEXT])
    _, ids = terminal_list("admin")
    c.check(sel("spare") in ids, "the terminal list of admin has spare")


# Specification 06, section 10.2: user templates through Open WebUI. The
# cases come after E5 in step 8 of the sequence.

def template_data(**changes):
    """The eight fields that the dialog of Open WebUI sends (protocol.md, section 4.6.1)."""
    data = {"name": "e2e-user", "scope": "user", "image": TERMINAL_IMAGE, "cpu_limit": None, "memory_limit": "512Mi",
            "storage": None, "network_profile": None, "env": None}
    data.update(changes)
    return data


def template_objects(tid, kind):
    """The pods or volumes with the template label of tid, also in deletion."""
    return items(SANDBOXES, kind, "-l", P + "template=" + tid)


def template_configmaps():
    return [x["metadata"]["name"] for x in items(SANDBOXES, "configmaps", "-l", P + "kind=template")]


def memory_limit(pod):
    return ((pod["spec"]["containers"][0].get("resources") or {}).get("limits") or {}).get("memory")


def template_read(tid):
    r = templates(f"/{q(sel(tid))}")
    data = (r.json() or {}).get("data") if r.status == 200 else None
    return r, data if isinstance(data, dict) else {}


def e80(c):
    tid = str(uuid.uuid4())
    m = mark()
    r = templates("", method="POST", body={"id": tid, "connection_id": CONNECTION, "data": template_data()})
    c.check(200 <= r.status < 300, "Open WebUI accepts the make call", r)
    # protocol.md, section 4.6.1 predicts the status 201 from the source.
    c.record("E80 reply of Open WebUI to POST", r.status)
    reply = (r.json() or {}).get("id")
    c.check(isinstance(reply, str) and re.fullmatch(UUID_FORM, reply) is not None and reply == tid, "the ID has the form of a UUID in lower-case letters", reply)
    recs = audit(m)
    c.check(access(recs, "POST", "/api/v1/terminals/templates", status=200), "the log has POST /api/v1/terminals/templates with the status 200",
            access(recs, "POST", "/api/v1/terminals/templates"))
    c.check(f"warren-template-{tid}" in template_configmaps(), "the ConfigMap warren-template-<id> exists", template_configmaps())
    _, ids = terminal_list("admin")
    if c.check(sel(tid) in ids, "the terminal list of admin has the terminal", ids):
        STATE["E80 template"] = tid


def e81(c):
    tid = need("E80 template")
    grants = [{"principal_type": "user", "principal_id": ID["alice"], "permission": "read"}]
    s = templates(f"/{q(sel(tid))}/access", body={"access_grants": grants}, method="POST")
    c.check(200 <= s.status < 300, "Open WebUI accepts the share", s)
    m = mark()
    r = term("alice", tid, "GET", "files/cwd")
    c.check(r.status == 200, "files/cwd of alice gets the status 200", r)
    pods = sandboxes(tid)
    c.check(len(pods) == 1, "one pod has the label with the template ID", uids(pods))
    c.check(pods and memory_limit(pods[0]) == "512Mi", "the memory limit of the pod is 512Mi", pods and memory_limit(pods[0]))
    recs = [x for x in access(audit(m), path="/files/cwd") if x.get("template") == tid]
    c.check(any(x.get("context") == ctx("alice") for x in recs), "the log has the context user:<id of alice>", recs)


def e82(c):
    tid = need("E80 template")
    before = uids(sandboxes(tid, ctx("alice")))
    m = mark()
    p = templates(f"/{q(sel(tid))}", method="PATCH", body=template_data(memory_limit="1Gi"))
    c.check(p.status == 200, "Open WebUI accepts the change call", p)
    c.check(access(audit(m), "PATCH", f"/api/v1/terminals/templates/{tid}", status=200), "the log has the PATCH call with the status 200")
    c.check(len(before) == 1 and uids(sandboxes(tid, ctx("alice"))) == before, "the pod of alice has the same UID before the restart", before)
    r = operation("restart", tid, "alice")
    c.check(r.status == 200, "the restart operation gets 200", r)
    after = sandboxes(tid, ctx("alice"))
    c.check(len(after) == 1 and uids(after) != before, "a new pod operates", [before, uids(after)])
    c.check(after and memory_limit(after[0]) == "1Gi", "the new pod has the memory limit 1Gi", after and memory_limit(after[0]))


def e83(c):
    tid = need("E80 template")
    m = mark()
    p = templates(f"/{q(sel(tid))}", method="PATCH", body=template_data(memory_limit="64Gi"))
    c.check(access(audit(m), "PATCH", f"/api/v1/terminals/templates/{tid}", status=422), "the log has the PATCH call with the status 422")
    _, data = template_read(tid)
    c.check(data.get("memory_limit") == "1Gi", "the terminal keeps 1Gi", data.get("memory_limit"))
    c.record("E83 reply of Open WebUI to PATCH", [p.status, p.detail()])
    c.record("E83 body has the detail text of warren", p.detail() == MEMORY_TEXT)


def e84(c):
    tid = need("E80 template")
    c.check(sandboxes(tid, ctx("alice")), "the pod of alice exists")
    m = mark()
    p = templates(f"/{q(sel(tid))}", method="PATCH", body=template_data(memory_limit="1Gi", scope="chat"))
    calls = access(audit(m), "PATCH", f"/api/v1/terminals/templates/{tid}")
    came = c.record("E84 PATCH comes to warren", bool(calls))
    c.record("E84 reply of Open WebUI to PATCH", [p.status, p.detail()])
    if came:
        c.check(all(x.get("status") == 409 for x in calls), "the log has the PATCH call with the status 409", calls)
        _, data = template_read(tid)
        c.check(data.get("scope") == "user", "the terminal keeps the scope user", data.get("scope"))


def e85(c):
    need("E80 template")
    before = template_configmaps()
    m = mark()
    r = templates("", method="POST", body={"id": str(uuid.uuid4()), "connection_id": CONNECTION,
                                          "data": template_data(name="e2e-refused", image="e2e.invalid/not-permitted:1")})
    calls = access(audit(m), "POST", "/api/v1/terminals/templates")
    came = c.record("E85 POST comes to warren", bool(calls))
    c.record("E85 reply of Open WebUI to POST", [r.status, r.detail()])
    if came:
        c.check(all(x.get("status") == 422 for x in calls), "the log has the POST call with the status 422", calls)
        c.check(template_configmaps() == before and len(before) == 1, "no second ConfigMap exists", template_configmaps())


async def e86_async(c):
    tid = need("E80 template")
    sid = new_session("alice", tid)
    ws = await ws_first("alice", tid, f"api/terminals/{sid}")
    await ws.send(b'echo "e2e-$((80+6)) ok"\n')
    found, buf = await ws.output(rb"e2e-86 ok")
    c.check(found, "the terminal of alice operates", buf[-200:])
    m = mark()
    delete = asyncio.ensure_future(asyncio.to_thread(templates, f"/{q(sel(tid))}", "admin", "DELETE"))
    closed = await ws.wait_closed(120)
    d = await delete
    c.check(d.status == 200, "Open WebUI accepts the delete call", d)
    c.check(access(audit(m), "DELETE", f"/api/v1/terminals/templates/{tid}", status=200), "the log has the DELETE call with the status 200")
    if c.check(closed is not None, "the WebSocket closes"):
        value = c.record("E86 close at the client", list(closed[:2]))
        c.check(value[0] == 1012, "the close code is 1012", value)
        q8 = STATE.get("E24 terminal close") or EXPECTED.get("E24 close of the terminal WebSocket")
        # With no answer to Q8 the case cannot compare the text: that is a
        # FAIL (an earlier case failed), as in E62.
        if c.check(q8 is not None, "an answer to Q8 from E24 exists (close of the terminal WebSocket)"):
            expected = q8_close(q8, TEMPLATE_DELETED_TEXT)
            c.check(value[1] == expected[1], "the text agrees with the answer to Q8 (E24) for the reason template_deleted",
                    [value, q8, expected])
    else:
        await ws.close()

    def gone():
        return not template_objects(tid, "pods") and not template_objects(tid, "pvc") and f"warren-template-{tid}" not in template_configmaps()
    c.check(await asyncio.to_thread(wait, gone, 240, 5), "in 240 s, no pod, no volume, and no ConfigMap has the ID")
    for u in ("admin", "alice"):
        _, ids = terminal_list(u)
        c.check(sel(tid) not in ids, f"the terminal list of {u} does not have the terminal", ids)


# 5.7, step 9 of the sequence

def write_key_secret(keys):
    text = "".join(k + "\n" for k in keys)
    obj = {"apiVersion": "v1", "kind": "Secret", "metadata": {"name": "warren-key", "namespace": SYSTEM},
           "type": "Opaque", "data": {"key": base64.b64encode(text.encode()).decode()}}
    r = kubectl("apply", "-f", "-", input=json.dumps(obj))
    if r.returncode != 0:
        raise RuntimeError(f"kubectl apply of the Secret warren-key: {r.stderr.strip()}")


def wait_keys(m, count):
    def found():
        return any(x.get("msg") == "connection keys replaced" and x.get("keys") == count for x in m.records())
    return wait(found, 200, 5)


def e61(c):
    if not c.check(len(KEY) >= 32, "the environment has the connection key of the run"):
        return
    new_key = secrets.token_hex(32)
    pod = warren_pod()
    uid, restarts = pod["metadata"]["uid"], [s.get("restartCount") for s in pod["status"].get("containerStatuses") or []]
    # Step 1: the old key and the new key.
    m = mark()
    write_key_secret([KEY, new_key])
    c.check(wait_keys(m, 2), "step 1: the log has connection keys replaced with keys = 2")
    r = term("alice", "personal", "GET", "files/cwd")
    c.check(r.status == 200, "step 1: the request of alice gets 200", r)
    # Step 2: the new key in the connection (protocol.md, section 10.2).
    g = http("GET", "/api/v1/configs/terminal_servers", "admin")
    conns = (g.json() or {}).get("TERMINAL_SERVER_CONNECTIONS") or []
    for conn in conns:
        if conn.get("id") == CONNECTION:
            conn["key"] = new_key
    s = http("POST", "/api/v1/configs/terminal_servers", "admin", body={"TERMINAL_SERVER_CONNECTIONS": conns})
    c.check(g.status == 200 and s.status == 200, "step 2: admin writes the new key into the connection", s)
    r = term("alice", "personal", "GET", "files/cwd")
    c.check(r.status == 200, "step 2: the request of alice gets 200", r)
    # Step 3: only the new key.
    m = mark()
    write_key_secret([new_key])
    c.check(wait_keys(m, 1), "step 3: the log has connection keys replaced with keys = 1")
    r = term("alice", "personal", "GET", "files/cwd")
    c.check(r.status == 200, "step 3: the request of alice gets 200", r)
    # Step 4: the old key from the Open WebUI pod.
    owui = pod_of(OPENWEBUI, "app=open-webui")
    address = owui["status"]["podIP"]
    m = mark()
    code = ("import sys, urllib.request, urllib.error\n"
            "key = sys.stdin.read().strip()\n"
            f"req = urllib.request.Request('{WARREN_URL}/api/v1/terminals/templates', headers={{'Authorization': 'Bearer ' + key}})\n"
            "try:\n"
            "    print('status', urllib.request.urlopen(req, timeout=10).status)\n"
            "except urllib.error.HTTPError as e:\n"
            "    print('status', e.code)\n"
            "except Exception as e:\n"
            "    print('no connection', type(e).__name__, e)\n")
    x = kubectl("-n", OPENWEBUI, "exec", "-i", owui["metadata"]["name"], "--", "python3", "-I", "-c", code, input=KEY + "\n", timeout=60)
    out = (x.stdout + x.stderr).strip()
    c.check(out == "status 401", "step 4: the command gets the status 401", out)
    recs = [y for y in access(audit(m), "GET", "/api/v1/terminals/templates", status=401) if str(y.get("remote", "")).rsplit(":", 1)[0] == address]
    c.check(recs, "step 4: the log has the request with the status 401")
    pod = warren_pod()
    c.check(pod["metadata"]["uid"] == uid and [s.get("restartCount") for s in pod["status"].get("containerStatuses") or []] == restarts,
            "the warren pod has the same UID and the same restart count")


def via_loop(fn):
    return lambda c: arun(fn(c))


# The sequence of section 5.8. A setup item is not a case: it prints a line
# only when it fails.
SEQUENCE = [
    ("E1", e1), ("E2", e2), ("E3", e3), ("E4", e4), ("E8", e8), ("E7", e7), ("E6", e6), ("setup", model_public),
    ("E10", e10), ("E11", e11), ("E12", e12), ("E13", e13), ("E14", e14), ("E19", e19), ("E15", e15),
    ("E16", e16), ("E70", e70), ("E17", e17), ("E18", e18),
    ("E20", via_loop(e20_async)), ("E21", via_loop(e21_async)), ("E22", via_loop(e22_async)),
    ("E27", via_loop(e27_async)), ("E23", via_loop(e23_async)), ("E26", via_loop(e26_async)),
    ("E25", via_loop(e25_async)), ("E24", via_loop(e24_async)), ("setup", warren_ready),
    ("E30", e30), ("E31", e31), ("E32", e32),
    ("E40", e40),
    ("E50", e50), ("E54", e54), ("E51", e51), ("E52", e52), ("E55", e55), ("E53", e53),
    ("E60", e60), ("E62", via_loop(e62_async)),
    ("E5", e5), ("E80", e80), ("E81", e81), ("E82", e82), ("E83", e83), ("E84", e84), ("E85", e85),
    ("E86", via_loop(e86_async)),
    ("E61", e61),
]


def sign_in():
    for u in USERS:
        r = http("POST", "/api/v1/auths/signin", body={"email": EMAIL[u], "password": PASSWORD})
        j = r.json() or {}
        if r.status != 200 or not j.get("token"):
            raise RuntimeError(f"sign-in of {u}: {r}")
        TOK[u], ID[u] = j["token"], j["id"]


def cmd_cases():
    try:
        sign_in()
    except Exception as e:
        cause = f"the accounts do not operate: {e}"
        for name, _ in SEQUENCE:
            if name != "setup":
                print(f"FAIL {name}: {cause}", flush=True)
        return 1
    print(f"INFO base URL {BASE}; policies {POLICIES}", flush=True)
    failed = []
    for name, fn in SEQUENCE:
        if STOP["cause"]:
            if name != "setup":
                print(f"FAIL {name}: not done because of the stop condition: {STOP['cause']}", flush=True)
                failed.append(name)
            continue
        if name == "setup":
            fn()
            continue
        c = Case(name)
        t0 = time.time()
        try:
            fn(c)
        except Blocked as e:
            c.fails.append(f"cannot start: {e}")
        except Exception as e:
            c.fails.append(f"error: {type(e).__name__}: {short(str(e))}")
        took = f"({time.time() - t0:.0f} s)"
        if c.fails:
            failed.append(name)
            print(f"FAIL {name} {took}: " + "; ".join(c.fails), flush=True)
        else:
            print(f"PASS {name} {took}", flush=True)
    print("FAILED:", failed if failed else "none", flush=True)
    return 1 if failed else 0


def cmd_accounts():
    """Section 4.4: admin with the public sign-up, then alice and bob with the administrator route."""
    if not 8 <= len(PASSWORD.encode()) <= 72:
        print("E2E_PASSWORD must have 8 to 72 bytes")
        return 1
    r = http("POST", "/api/v1/auths/signup", body={"name": "admin", "email": EMAIL["admin"], "password": PASSWORD})
    j = r.json() or {}
    if r.status != 200:
        print(f"the sign-up of admin failed: {r}")
        return 1
    if j.get("role") != "admin":
        # A reply with the status 200 has the token of the account. Do not print it.
        print(f"the sign-up of admin did not give the role admin: status {r.status}, role {j.get('role')!r}")
        return 1
    TOK["admin"], ID["admin"] = j["token"], j["id"]
    print(f"ACCOUNT admin {j['id']}")
    for u in ("alice", "bob"):
        r = http("POST", "/api/v1/auths/add", "admin", body={"name": u, "email": EMAIL[u], "password": PASSWORD, "role": "user"})
        j = r.json() or {}
        if r.status != 200:
            print(f"admin cannot make the account {u}: {r}")
            return 1
        if not j.get("id") or j.get("role") != "user":
            # A reply with the status 200 has the token of the account. Do not print it.
            print(f"admin cannot make the account {u}: status {r.status}, id {bool(j.get('id'))}, role {j.get('role')!r}")
            return 1
        print(f"ACCOUNT {u} {j['id']}")
    return 0


def main():
    if len(sys.argv) != 2 or sys.argv[1] not in ("accounts", "cases"):
        print("use: openwebui.py accounts | openwebui.py cases")
        return 2
    if not NODE:
        print(f"FAIL setup: no address for the node {NODE_NAME}")
        return 1
    if not PASSWORD:
        print("FAIL setup: E2E_PASSWORD is not set")
        return 1
    return cmd_accounts() if sys.argv[1] == "accounts" else cmd_cases()


if __name__ == "__main__":
    sys.exit(main())
