# Check of the user templates for a warren deployment on the kind cluster of
# setup.sh (specification 06, section 10.1). Start this script with run.sh.
# run.sh installs warren with --set templates.rbac=true. The file README.md
# gives the procedure.
import asyncio, json, subprocess, sys, time, uuid, urllib.parse, urllib.request, urllib.error
import websockets

NODE = subprocess.run(["docker", "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", "warren-dev-control-plane"], capture_output=True, text=True).stdout.strip()
W = f"http://{NODE}:30080"
ADMIN = f"http://{NODE}:30090"
KEY = "connection-key-0123456789abcdef0123456789"
P = "warren.coderpunch.io/"
SYS, SBX = "warren-system", "warren-sandboxes"
USER = "frank"
IMAGE = "ghcr.io/open-webui/open-terminal:0.18.1-openshift"
HOME = "/home/user"
START_DIR = HOME + "/work"
MARK = HOME + "/setup-ran"
DELETED_TEXT = "The terminal stops: a person deleted it"
BLOCKED_TEXT = "This terminal cannot start. Its settings do not agree with the rules of the server."
fails = []
opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))

def check(name, cond, extra=""):
    print(("PASS " if cond else "FAIL ") + name + (" " + str(extra)[:300] if (not cond or extra) else ""), flush=True)
    if not cond: fails.append(name)
    return cond

def rules(memory):
    """The key templates of section 10.1, with the memory limit of the step."""
    return ("templates:\n"
            "  enabled: true\n"
            "  maxTemplates: 3\n"
            f"  limits: {{cpu: 1, memory: {memory}, storage: 1Gi}}\n"
            "  allowedImages:\n"
            f"    - \"{IMAGE}\"\n")

def call(method, path, user=USER, body=None, template=None, timeout=70, key=KEY, base=W, headers=None):
    h = dict(headers or {})
    if key: h["Authorization"] = "Bearer " + key
    if user:
        h["X-User-Id"] = user; h["X-Terminal-Template-Id"] = template or TID; h["X-Session-Id"] = "chat-1"
    if body is not None: h["Content-Type"] = "application/json"; body = json.dumps(body).encode()
    req = urllib.request.Request(base + path, data=body, method=method, headers=h)
    try:
        r = opener.open(req, timeout=timeout)
        return r.status, r.read()
    except urllib.error.HTTPError as e:
        return e.code, e.read()
    except Exception as e:
        return 0, str(e).encode()

def mgmt(method, path="", body=None, timeout=170, **kw):
    """A call of the management API, as Open WebUI sends it: no user headers."""
    return call(method, "/api/v1/terminals/templates" + path, user=None, body=body, timeout=timeout, **kw)

def loads(b):
    try: return json.loads(b)
    except ValueError: return None

def detail(b):
    j = loads(b)
    return j.get("detail") if isinstance(j, dict) else None

def kube(*args, stdin=None):
    return subprocess.run(["docker", "exec", "-i", "warren-dev-control-plane", "kubectl", *args], capture_output=True, text=True, input=stdin)

def kubectl(*args):
    return kube(*args).stdout

def items(kind, ns=SBX, *args):
    return json.loads(kubectl("-n", ns, "get", kind, *args, "-o", "json"))["items"]

def objects(kind, tid):
    """The pods or volumes with the template label of tid, also in deletion."""
    return items(kind, SBX, "-l", P + "template=" + tid)

def pods(tid):
    return [x for x in objects("pods", tid) if "deletionTimestamp" not in x["metadata"]]

def configmap_exists(tid):
    r = kube("-n", SBX, "get", "configmap", "warren-template-" + tid, "--ignore-not-found", "-o", "name")
    return r.returncode == 0 and r.stdout.strip() != ""

def configmap_absent(tid):
    r = kube("-n", SBX, "get", "configmap", "warren-template-" + tid, "--ignore-not-found", "-o", "name")
    return r.returncode == 0 and r.stdout.strip() == ""

def wait(cond, seconds, step=2):
    end = time.time() + seconds
    while time.time() < end:
        if cond(): return True
        time.sleep(step)
    return False

def templates():
    s, b = mgmt("GET")
    j = loads(b) if s == 200 else None
    return [t.get("id") for t in j] if isinstance(j, list) else []

def warren_pod():
    """The name of the newest warren pod that is not in deletion."""
    p = [x for x in items("pods", SYS, "-l", "app.kubernetes.io/name=warren") if "deletionTimestamp" not in x["metadata"]]
    p.sort(key=lambda x: x["metadata"]["creationTimestamp"])
    return p[-1]["metadata"]["name"] if p else ""

def warren_ready(seconds=240):
    return kube("-n", SYS, "rollout", "status", "deploy/warren", f"--timeout={seconds}s").returncode == 0

def restart_warren():
    kubectl("-n", SYS, "rollout", "restart", "deploy/warren")
    ok = warren_ready()
    time.sleep(5)
    return ok

def records(msg=None):
    """The JSON records of the log of the newest warren pod."""
    out = []
    for line in kubectl("-n", SYS, "logs", warren_pod()).splitlines():
        try: r = json.loads(line)
        except ValueError: continue
        if isinstance(r, dict) and (msg is None or r.get("msg") == msg): out.append(r)
    return out

def audit(msg, tid):
    return [r for r in records(msg) if r.get("log") == "audit" and r.get("template") == tid]

def run(path, seconds=90):
    """One request of frank to the sandbox of the template. Try again after 503 until the time ends."""
    end = time.time() + seconds
    while True:
        s, b = call("GET", path, timeout=max(5, end - time.time()))
        if s not in (503, 0) or time.time() >= end: return s, b
        time.sleep(3)

def home_names():
    s, b = run("/files/list?" + urllib.parse.urlencode({"directory": HOME}))
    entries = (loads(b) or {}).get("entries") if s == 200 else None
    return s, sorted(str(e.get("name") if isinstance(e, dict) else e) for e in entries or [])

def instance_body():
    return {"user_id": USER, "chat_id": None, "model_id": None}

def headers():
    return {"X-User-Id": USER, "X-Terminal-Template-Id": TID, "X-Session-Id": "chat-1"}

async def open_terminal():
    """A terminal session of frank and its WebSocket, as lifetime.py opens it."""
    s, b = await asyncio.to_thread(call, "POST", "/api/terminals")
    sid = (loads(b) or {}).get("id") if 200 <= s < 300 else None
    if sid is None: return None, (s, b[:200])
    try:
        c = await asyncio.wait_for(websockets.connect(f"ws://{NODE}:30080/api/terminals/{sid}?user_id={USER}", additional_headers=headers(), proxy=None), 10)
        await c.send(json.dumps({"type": "auth", "token": KEY, "chat_id": "chat-1"}))
    except Exception as e:
        return None, str(e)
    try:
        # A close in this time is a failure of the open.
        await asyncio.wait_for(c.recv(), 2)
    except Exception: pass
    if c.close_code is not None: return None, (c.close_code, c.close_reason)
    return c, sid

async def until_close(c, seconds):
    """Read all messages until the close. Return the close code and the text."""
    async def read():
        try:
            async for _ in c: pass
        except Exception: pass
    try:
        await asyncio.wait_for(read(), max(1, seconds))
    except asyncio.TimeoutError:
        try: await c.close()
        except Exception: pass
        return None, None
    return c.close_code, c.close_reason

# The ID of the template of the check. The steps make other IDs as needed.
TID = str(uuid.uuid4())
DATA = {"name": "check", "scope": "user", "image": IMAGE, "cpu_limit": None, "memory_limit": "512Mi", "storage": None,
        "network_profile": None, "env": {"OPEN_TERMINAL_SETUP_SCRIPT": f"echo ran > {MARK}", "OPEN_TERMINAL_START_DIR": START_DIR}}

# ---- step 1: the key templates and a new start of warren ----
cm = json.loads(kubectl("-n", SYS, "get", "cm", "warren-test-policies", "-o", "json"))
text = cm["data"]["policies.yaml"]
assert "\ntemplates:" not in text and not text.startswith("templates:"), text[:400]
text = text if text.endswith("\n") else text + "\n"
kubectl("-n", SYS, "patch", "cm", "warren-test-policies", "--type=merge", "-p", json.dumps({"data": {"policies.yaml": text + rules("1Gi")}}))
check("step 1: warren is ready after a new start", restart_warren())
s, b = call("GET", "/api/v1/terminals/status", user=None)
st = loads(b) if s == 200 else None
st = st if isinstance(st, dict) else {}
cpu = st.get("max_cpu")
check("step 1: the status call has max_cpu 1 as a JSON number", isinstance(cpu, (int, float)) and not isinstance(cpu, bool) and cpu == 1, (s, b[:300]))
check("step 1: the status call has max_memory 1Gi", st.get("max_memory") == "1Gi", st)
check("step 1: the status call has the network profiles internet and none", st.get("network_profiles") == ["internet", "none"], st)
policies = templates()
check("step 1: the template list has the five policies", len(policies) == 5, policies)
if len(policies) != 5:
    print("FAILED:", fails); sys.exit(1)

# ---- step 2: the make call ----
s, b = mgmt("POST", body={"id": TID, "data": DATA})
j = loads(b) if s == 200 else None
check("step 2: the make call gets the status 200 with the ID of the request", isinstance(j, dict) and j.get("id") == TID, (s, b[:300]))
check("step 2: the ConfigMap warren-template-<id> exists", configmap_exists(TID))
check("step 2: the template list has 6 items", len(templates()) == 6, templates())
s, b = mgmt("GET", "/" + TID)
d = (loads(b) or {}).get("data") if s == 200 else None
d = d if isinstance(d, dict) else {}
check("step 2: the read of the template has the two output fields",
      all(isinstance(d.get(k), int) and not isinstance(d.get(k), bool) for k in ("idle_timeout_minutes", "max_lifetime_minutes")), (s, b[:300]))
check("step 2: the read gives the data of the request", d.get("name") == "check" and d.get("memory_limit") == "512Mi" and d.get("cpu_limit") is None and d.get("env") == DATA["env"], d)
created = wait(lambda: audit("template created", TID), 20)
check("step 2: the log has the audit record template created", created)

# ---- step 3: make calls that warren refuses ----
s1, _ = mgmt("POST", body={"id": TID, "data": DATA})
s2, _ = mgmt("POST", body={"id": "Not-A-UUID", "data": DATA})
s3, b3 = mgmt("POST", body={"id": str(uuid.uuid4()), "data": dict(DATA, memory_limit="2Gi")})
s4, b4 = mgmt("POST", body={"id": str(uuid.uuid4()), "data": dict(DATA, env={"OPEN_TERMINAL_API_KEY": "x"})})
check("step 3: the statuses are 409, 422, 422, and 422", [s1, s2, s3, s4] == [409, 422, 422, 422], [s1, s2, s3, s4])
check("step 3: the detail of the memory limit starts with memory_limit: ", str(detail(b3)).startswith("memory_limit: "), b3[:300])
check("step 3: the detail of the variable starts with env: ", str(detail(b4)).startswith("env: "), b4[:300])
check("step 3: the template list has 6 items", len(templates()) == 6, templates())

# ---- step 4: an identity header, and no key ----
s1, _ = mgmt("POST", body={"id": str(uuid.uuid4()), "data": DATA}, headers={"X-User-Id": USER})
s2, _ = mgmt("POST", body={"id": str(uuid.uuid4()), "data": DATA}, key=None)
check("step 4: the statuses are 403 and 401", [s1, s2] == [403, 401], [s1, s2])
check("step 4: the template list has 6 items", len(templates()) == 6, templates())

# ---- step 5: frank uses the template ----
s, b = run("/files/cwd")
check("step 5: GET /files/cwd of frank gets the status 200", s == 200, (s, b[:300]))
print(f"INFO step 5: the working directory of the reply: {b[:200]!r}", flush=True)
p = pods(TID)
check("step 5: one pod has the label with the template ID", len(p) == 1, len(p))
if len(p) != 1:
    print("FAILED:", fails); sys.exit(1)
UID = p[0]["metadata"]["uid"]
limits = p[0]["spec"]["containers"][0]["resources"]["limits"]
check("step 5: the memory limit of the pod is 512Mi", limits.get("memory") == "512Mi", limits)
s, names = home_names()
check("step 5: the setup script wrote the file setup-ran into the home directory (open item O23)", s == 200 and "setup-ran" in names, (s, names))

# ---- step 6: a new start of warren keeps the sandbox ----
async def step6():
    c, info = await open_terminal()
    if not check("step 6: frank opens a terminal WebSocket", c is not None, info): return
    await asyncio.to_thread(kubectl, "-n", SYS, "rollout", "restart", "deploy/warren")
    code, reason = await until_close(c, 120)
    check("step 6: the WebSocket gets the close code 1012", code == 1012, (code, reason))
asyncio.run(step6())
check("step 6: warren is ready after the rollout", warren_ready())
time.sleep(5)
p = pods(TID)
check("step 6: the pod of the template has the same UID (R11)", [x["metadata"]["uid"] for x in p] == [UID], [x["metadata"]["uid"] for x in p])

# ---- step 7: change calls ----
s1, b1 = mgmt("PATCH", "/" + TID, body={"memory_limit": "1Gi"})
s2, b2 = mgmt("PATCH", "/" + TID, body={"scope": "chat"})
check("step 7: the statuses are 200 and 409", [s1, s2] == [200, 409], [(s1, b1[:200]), (s2, b2[:200])])
s, b = mgmt("GET", "/" + TID)
d = (loads(b) or {}).get("data") if s == 200 else {}
check("step 7: the read of the template has 1Gi and the scope user", isinstance(d, dict) and d.get("memory_limit") == "1Gi" and d.get("scope") == "user", (s, b[:300]))
check("step 7: the pod has the same UID", [x["metadata"]["uid"] for x in pods(TID)] == [UID])

# ---- step 8: a smaller limit in the policy file blocks the template ----
cm = json.loads(kubectl("-n", SYS, "get", "cm", "warren-test-policies", "-o", "json"))
text = cm["data"]["policies.yaml"]
assert text.count(rules("1Gi")) == 1, text[-400:]
kubectl("-n", SYS, "patch", "cm", "warren-test-policies", "--type=merge", "-p", json.dumps({"data": {"policies.yaml": text.replace(rules("1Gi"), rules("512Mi"))}}))
print("INFO step 8: wait until Kubernetes and warren read the new policy file (up to 200 s)", flush=True)
uses, start, blocked = [], 0, False
end, next_use = time.time() + 200, 0.0
while time.time() < end:
    if time.time() >= next_use:
        s, _ = call("GET", "/files/cwd")
        uses.append(s)
        next_use = time.time() + 20
    start, b = mgmt("POST", f"/{TID}/start", body=instance_body())
    if start == 409:
        blocked = True
        print(f"INFO step 8: the start operation got 409: {b[:300]!r}", flush=True)
        break
    time.sleep(5)
check("step 8: the start operation for frank gets the status 409 in 200 s", blocked, start)
check("step 8: each request of frank in the wait gets the status 200 (R12)", uses and all(s == 200 for s in uses), uses)
check("step 8: the template list has the template", TID in templates(), templates())
check("step 8: the pod has the same UID (R12)", [x["metadata"]["uid"] for x in pods(TID)] == [UID])

# ---- step 9: a blocked template starts no pod ----
s, b = mgmt("POST", f"/{TID}/stop", body=instance_body())
check("step 9: the stop operation gets the status 200", s == 200, (s, b[:200]))
check("step 9: the pod stops", wait(lambda: not objects("pods", TID), 120))
s, b = call("GET", "/files/cwd")
check("step 9: the request of frank gets the status 409 with the user text", s == 409 and detail(b) == BLOCKED_TEXT, (s, b[:300]))
time.sleep(10)
check("step 9: no pod starts", not pods(TID), len(pods(TID)))

# ---- step 10: a change that agrees with the rules ----
s1, b1 = mgmt("PATCH", "/" + TID, body={"memory_limit": "512Mi"})
s2, b2 = run("/files/cwd")
check("step 10: the statuses are 200 and 200", [s1, s2] == [200, 200], [(s1, b1[:200]), (s2, b2[:200])])
p = pods(TID)
check("step 10: a new pod exists", len(p) == 1 and p[0]["metadata"]["uid"] != UID, [x["metadata"]["uid"] for x in p])
s, names = home_names()
check("step 10: the file setup-ran exists", s == 200 and "setup-ran" in names, (s, names))

# ---- step 11: the delete call ----
async def step11():
    c, info = await open_terminal()
    if not check("step 11: frank opens a terminal WebSocket", c is not None, info): return
    delete = asyncio.ensure_future(asyncio.to_thread(mgmt, "DELETE", "/" + TID))
    code, reason = await until_close(c, 90)
    s, b = await delete
    j = loads(b) if s == 200 else None
    check("step 11: the delete call gets the status 200 and deleted: true", isinstance(j, dict) and j.get("deleted") is True, (s, b[:300]))
    check("step 11: the WebSocket gets the close code 1012 with the text of template_deleted", code == 1012 and reason == DELETED_TEXT, (code, reason))
asyncio.run(step11())

# ---- step 12: the reaper deletes the ConfigMap ----
print("INFO step 12: wait for the hold time and one more run of the reaper (up to 240 s)", flush=True)
gone = wait(lambda: not objects("pods", TID) and not objects("pvc", TID) and configmap_absent(TID), 240, 5)
check("step 12: no pod, no volume, and no ConfigMap has the ID", gone, (len(objects("pods", TID)), len(objects("pvc", TID)), configmap_exists(TID)))
s, b = call("GET", "/metrics", user=None, key=None, base=ADMIN)
metric = 'warren_volume_deletes_total{reason="template_deleted"} 1'
check("step 12: the metric of the volume deletes with the reason template_deleted is 1", s == 200 and metric in b.decode().splitlines(),
      [l for l in b.decode().splitlines() if l.startswith("warren_volume_deletes_total")])
for msg in ("template changed", "template delete started", "template deleted"):
    check(f"step 12: the log has the audit record {msg}", audit(msg, TID))

# ---- step 13: the delete of a deleted template and of a file policy ----
s1, _ = mgmt("DELETE", "/" + TID)
s2, _ = mgmt("DELETE", "/personal")
check("step 13: the statuses are 404 and 403", [s1, s2] == [404, 403], [s1, s2])
check("step 13: the policy personal is in the template list", "personal" in templates(), templates())

print("FAILED:", fails if fails else "none")
sys.exit(1 if fails else 0)
