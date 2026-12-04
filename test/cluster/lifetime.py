# Check of the maximum lifetime for a warren deployment on the kind cluster of
# setup.sh (specification 04, section 5.1). Start this script with run.sh.
# The file README.md gives the procedure.
import asyncio, calendar, json, subprocess, sys, time, urllib.request, urllib.error
import websockets

NODE = subprocess.run(["docker", "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", "warren-dev-control-plane"], capture_output=True, text=True).stdout.strip()
W = f"http://{NODE}:30080"
ADMIN = f"http://{NODE}:30090"
KEY = "connection-key-0123456789abcdef0123456789"
P = "warren.coderpunch.io/"
USER, TEMPLATE = "erin", "short-life"
CAUSE = "The terminal restarts: maximum lifetime"
SHORT_WARNING = "warren stopped a sandbox at its maximum lifetime before the sandbox was ready"
CONTENT = "lifetime-data-42"
fails = []
opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))

def check(name, cond, extra=""):
    print(("PASS " if cond else "FAIL ") + name + (" " + str(extra)[:300] if (not cond or extra) else ""), flush=True)
    if not cond: fails.append(name)

def call(method, path, user=USER, body=None, template=TEMPLATE, timeout=70, key=KEY, base=W):
    h = {}
    if key: h["Authorization"] = "Bearer " + key
    if user:
        h["X-User-Id"] = user; h["X-Terminal-Template-Id"] = template; h["X-Session-Id"] = "chat-1"
    if body is not None: h["Content-Type"] = "application/json"; body = json.dumps(body).encode()
    req = urllib.request.Request(base + path, data=body, method=method, headers=h)
    try:
        r = opener.open(req, timeout=timeout)
        return r.status, r.read()
    except urllib.error.HTTPError as e:
        return e.code, e.read()
    except Exception as e:
        return 0, str(e).encode()

def kubectl(*args):
    return subprocess.run(["docker", "exec", "warren-dev-control-plane", "kubectl", *args], capture_output=True, text=True).stdout

def pods():
    """The pods of erin that have no deletion time."""
    items = json.loads(kubectl("-n", "warren-sandboxes", "get", "pods", "-o", "json"))["items"]
    return [x for x in items if x["metadata"]["annotations"].get(P + "context-id") == "user:" + USER and "deletionTimestamp" not in x["metadata"]]

def created(pod):
    return calendar.timegm(time.strptime(pod["metadata"]["creationTimestamp"], "%Y-%m-%dT%H:%M:%SZ"))

def run(cmd, seconds=70):
    """Run one command in the sandbox of erin. Try again after 503 until the time ends."""
    end = time.time() + seconds
    while True:
        s, b = call("POST", "/execute?wait=20", body={"command": cmd}, timeout=max(5, end - time.time()))
        if s == 200: return s, "".join(o["data"] for o in json.loads(b).get("output", []))
        if s not in (503, 0) or time.time() >= end: return s, b.decode()[:300]
        time.sleep(3)

def wait(cond, seconds, step=2):
    end = time.time() + seconds
    while time.time() < end:
        if cond(): return True
        time.sleep(step)
    return False

def templates():
    s, b = call("GET", "/api/v1/terminals/templates", user=None)
    return [t.get("id") for t in json.loads(b)] if s == 200 else []

def headers():
    return {"X-User-Id": USER, "X-Terminal-Template-Id": TEMPLATE, "X-Session-Id": "chat-1"}

async def connect(sid):
    c = await websockets.connect(f"ws://{NODE}:30080/api/terminals/{sid}?user_id={USER}", additional_headers=headers(), proxy=None)
    await c.send(json.dumps({"type": "auth", "token": KEY, "chat_id": "chat-1"}))
    return c

async def until_close(c, seconds):
    """Read all messages until the close, thus the keepalive continues.
    Return the close code and the text, and the time of the close."""
    async def read():
        try:
            async for _ in c: pass
        except Exception: pass
    try:
        await asyncio.wait_for(read(), max(1, seconds))
    except asyncio.TimeoutError:
        try: await c.close()
        except Exception: pass
        return None, None, time.time()
    return c.close_code, c.close_reason, time.time()

# ---- step 1: the policy short-life ----
cm = json.loads(kubectl("-n", "warren-system", "get", "cm", "warren-test-policies", "-o", "json"))
text = cm["data"]["policies.yaml"]
marker = "  - id: tuned\n"
assert text.count(marker) == 1 and "id: " + TEMPLATE not in text, text[:400]
extra = f"  - id: {TEMPLATE}\n    name: Short lifetime\n    scope: user\n    maxLifetime: 2m\n"
kubectl("-n", "warren-system", "patch", "cm", "warren-test-policies", "--type=merge", "-p", json.dumps({"data": {"policies.yaml": text.replace(marker, extra + marker)}}))
print("INFO wait until Kubernetes and warren read the new policy file (up to 200 s)", flush=True)
check("step 1: the template list has short-life", wait(lambda: TEMPLATE in templates(), 200, 5), templates())

# ---- step 2: erin writes a file ----
s, out = run(f"echo {CONTENT} > /home/user/lifetime.txt && echo written")
check("step 2: erin writes a file in the home directory", s == 200 and "written" in out, (s, out))
p = pods()
check("step 2: one pod of erin exists", len(p) == 1, len(p))
if len(p) != 1:
    print("FAILED:", fails); sys.exit(1)
uid, born = p[0]["metadata"]["uid"], created(p[0])
print(f"INFO pod {p[0]['metadata']['name']} uid {uid} created {p[0]['metadata']['creationTimestamp']}", flush=True)

async def lifetime():
    # ---- step 3: a terminal session and its WebSocket ----
    s, b = call("POST", "/api/terminals")
    sid = json.loads(b).get("id") if 200 <= s < 300 else None
    check("step 3: erin makes a terminal session", sid is not None, (s, b[:200]))
    if sid is None: return
    try:
        c = await asyncio.wait_for(connect(sid), 10)
    except Exception as e:
        check("step 3: the WebSocket is open", False, e); return
    try:
        # A close in this time is a failure of step 3.
        await asyncio.wait_for(c.recv(), 2)
    except asyncio.TimeoutError: pass
    except Exception: pass
    check("step 3: the WebSocket is open", c.close_code is None, (c.close_code, c.close_reason))
    if c.close_code is not None: return

    # ---- step 4: the close at the maximum lifetime ----
    print("INFO wait for the maximum lifetime (about 2.5 minutes)", flush=True)
    code, reason, at = await until_close(c, born + 170 - time.time())
    age = at - born
    print(f"INFO close {code} {reason!r} {age:.0f} s after the creation of the pod", flush=True)
    check("step 4: the close code is 1012 with the text of max_lifetime", code == 1012 and reason == CAUSE, (code, reason))
    check("step 4: the close comes 120 to 160 seconds after the creation of the pod", 120 <= age <= 160, round(age))

    # ---- step 5: the terminal session was in the old pod ----
    # If the new pod needs more than 50 seconds, the first attempt gets
    # the code 1013. Then the check tries one more time.
    code = None
    for _ in range(2):
        try:
            c = await asyncio.wait_for(connect(sid), 10)
            code, reason, _ = await until_close(c, 65)
        except Exception as e:
            code, reason = None, str(e)
        if code != 1013: break
    check("step 5: the session of the old pod gets the close code 4004", code == 4004, (code, reason))
    p = pods()
    check("step 5: a pod of erin with a different UID exists", len(p) == 1 and p[0]["metadata"]["uid"] != uid, [x["metadata"]["uid"] for x in p])
asyncio.run(lifetime())

# ---- step 6: the file stays ----
s, out = run("cat /home/user/lifetime.txt")
check("step 6: erin reads the file of step 2", s == 200 and CONTENT in out, (s, out))

# ---- step 7: metric and log ----
s, b = call("GET", "/metrics", user=None, key=None, base=ADMIN)
metric = 'warren_sandbox_reaps_total{reason="max_lifetime"} 1'
check("step 7: the metric of the max_lifetime stops is 1", s == 200 and metric in b.decode().splitlines(), [l for l in b.decode().splitlines() if l.startswith("warren_sandbox_reaps_total")])
records = []
for line in kubectl("-n", "warren-system", "logs", "deploy/warren").splitlines():
    try: record = json.loads(line)
    except ValueError: continue
    if isinstance(record, dict): records.append(record)
deleted = [r for r in records if r.get("msg") == "sandbox deleted" and r.get("reason") == "max_lifetime"]
check("step 7: the log has one record sandbox deleted with the reason max_lifetime", len(deleted) == 1 and deleted[0].get("context") == "user:" + USER, deleted)
check("step 7: the log has no warning for a pod that was not ready", not [r for r in records if str(r.get("msg", "")).startswith(SHORT_WARNING)])

print("FAILED:", fails if fails else "none")
sys.exit(1 if fails else 0)
