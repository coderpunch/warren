# The check runtimeclass (docs/specs/07-kata-microvm.md, section 6.4). It
# operates only in the kind mode: it makes RuntimeClass objects, which are
# not in a namespace. It needs no Kata. Part 1 proves section 5.2.7: a class
# whose test pod cannot start. Part 2 proves section 5.3: a sandbox whose pod
# cannot start. The program also gives the fact of open item O18. Start
# this script with run.sh. The file README.md gives the procedure.
import asyncio, calendar, datetime, json, re, sys, threading, time
import websockets
import common
from common import ADMIN, CLUSTER, SBX, check, info, items, kube, kubectl, records, restart_warren

if CLUSTER:
    print("FAIL the check runtimeclass is only for the kind mode", flush=True)
    sys.exit(1)

ABSENT, NO_HANDLER, RUNC = "warren-check-absent", "warren-check-no-handler", "warren-check-runc"
CLASSES = (ABSENT, NO_HANDLER, RUNC)
POLICY_OF = {ABSENT: "no-class", NO_HANDLER: "no-handler", RUNC: "class-ok"}
WARNING = "warren cannot test if the cluster applies network policies"
START_FAILED = "The terminal cannot start. Tell an administrator."
API_START_FAILED = "The sandbox did not start. Examine the log of warren."
LABEL_CANARY = common.P + "canary"
EXTRA = "".join(f'''  - id: {POLICY_OF[c]}
    name: Runtime class {c}
    scope: user
    runtimeClassName: {c}
    storage: {{type: ephemeral}}
''' for c in CLASSES)
OBJECTS = [{"apiVersion": "node.k8s.io/v1", "kind": "RuntimeClass", "metadata": {"name": NO_HANDLER}, "handler": "warren-check-none"},
           {"apiVersion": "node.k8s.io/v1", "kind": "RuntimeClass", "metadata": {"name": RUNC}, "handler": "runc"}]


def loads(b):
    try:
        return json.loads(b)
    except ValueError:
        return None


def detail(b):
    j = loads(b)
    return j.get("detail") if isinstance(j, dict) else None


def metrics():
    """The values of warren_network_test_proven for each class."""
    s, _, b = common.call("GET", "/metrics", key="", base=ADMIN)
    out = {}
    for m in re.finditer(r'^warren_network_test_proven\{runtime_class="([^"]*)"\} (\S+)$', b.decode(errors="replace") if s == 200 else "", re.M):
        out[m.group(1)] = float(m.group(2))
    return out


def age(obj):
    return time.time() - calendar.timegm(time.strptime(obj["metadata"]["creationTimestamp"], "%Y-%m-%dT%H:%M:%SZ"))


# The test pods that the program saw: the names for each class, and the
# oldest age. The facts of the test pod of NO_HANDLER for the INFO line.
seen = {c: set() for c in CLASSES}
oldest = {c: 0.0 for c in CLASSES}
no_handler_facts = []


def look():
    """List the test pods one time (section 6.4: each 10 seconds)."""
    for x in items("pods", SBX, "-l", LABEL_CANARY + "=true"):
        c = x["spec"].get("runtimeClassName") or ""
        if c not in seen:
            continue
        seen[c].add(x["metadata"]["name"])
        oldest[c] = max(oldest[c], age(x))
        if c == NO_HANDLER:
            cond = [k.get("status") for k in x["status"].get("conditions") or [] if k.get("type") == "PodReadyToStartContainers"]
            r = kube("-n", SBX, "get", "events", "--field-selector", "involvedObject.name=" + x["metadata"]["name"], "-o", "json")
            reasons = sorted({e.get("reason", "") for e in (loads(r.stdout) or {}).get("items", [])}) if r.returncode == 0 else []
            no_handler_facts[:] = [x["status"].get("phase"), cond[0] if cond else "absent", reasons]


def observe(total, until=None):
    """List the test pods each 10 seconds for a maximum of total seconds,
    or until the function until is true."""
    end = time.time() + total
    while time.time() < end:
        look()
        if until and until():
            return True
        time.sleep(10)
    return until is None


async def ws_close(user, template):
    """Open a terminal WebSocket of a user, and return the close code and
    the close text."""
    hdr = {"X-User-Id": user, "X-Terminal-Template-Id": template, "X-Session-Id": "chat-1"}
    try:
        async with websockets.connect(common.ws_url(f"/api/terminals/warren-check?user_id={user}"), additional_headers=hdr, proxy=None, open_timeout=10) as c:
            await c.send(json.dumps({"type": "auth", "token": common.KEY, "chat_id": "chat-1"}))
            try:
                async for _ in c:
                    pass
            except websockets.ConnectionClosed:
                pass
            return c.close_code, c.close_reason
    except Exception as e:
        return None, str(e)[:200]


def websocket(user, template):
    try:
        return asyncio.run(asyncio.wait_for(ws_close(user, template), 80))
    except Exception as e:
        return None, str(e)[:200]


def readyz():
    s, _, b = common.call("GET", "/readyz", key="", base=ADMIN)
    return s, b.decode(errors="replace").splitlines()


# ---------- setup ----------
kubectl("apply", "-f", "-", stdin=json.dumps({"apiVersion": "v1", "kind": "List", "items": OBJECTS}))
original = common.run_policy_file()
common.delete_all("pods,pvc", SBX, "--wait=true", "--timeout=120s")
common.apply_policies(common.insert_policies(original, EXTRA))
check("setup: warren is ready with the three policies", restart_warren())

# ---------- part 1: a class whose test pod cannot start (section 5.2.7) ----------
print("INFO wait for the proof of the class warren-check-runc (part 1, up to 10 minutes)", flush=True)
proven = observe(common.seconds(600), lambda: metrics().get(RUNC) == 1)
m = metrics()
check("part 1: the class warren-check-runc gets the proof in 10 minutes", proven, m)
check("part 1: the metric has the value 1 for the class with no value and for warren-check-runc, and 0 for the two other classes",
      m.get("") == 1 and m.get(RUNC) == 1 and m.get(ABSENT) == 0 and m.get(NO_HANDLER) == 0, m)
s, lines = readyz()
check("part 1: /readyz has the status 200, the line ok, and one line for each class with no proof",
      s == 200 and bool(lines) and lines[0] == "ok" and len(lines) == 3 and all(any(f"(runtime class {c})" in l for l in lines[1:]) for c in (ABSENT, NO_HANDLER)), (s, lines))
absent_line = ([l for l in lines if f"(runtime class {ABSENT})" in l] or [""])[0]
info("part 1: the class warren-check-absent", f"Kubernetes refused the create request: {'make the test pod: ' in absent_line}; the line: {absent_line[:300]!r}")
s, out = common.execute("echo class-ok", "rc-ok", POLICY_OF[RUNC])
check("part 1: a request with the policy class-ok gets the status 200", s == 200 and "class-ok" in out, (s, out[:200]))
for c in (ABSENT, NO_HANDLER):
    s, h, b = common.call("GET", "/files/cwd", user="rc-" + POLICY_OF[c], template=POLICY_OF[c])
    check(f"part 1: a request with the policy {POLICY_OF[c]} gets the status 503 with Retry-After", s == 503 and "Retry-After" in h, (s, b[:200]))
    code, reason = websocket("rc-" + POLICY_OF[c], POLICY_OF[c])
    check(f"part 1: a WebSocket with the policy {POLICY_OF[c]} gets the close code 1013", code == 1013, (code, reason))
classes = [x["spec"].get("runtimeClassName") for x in items("pods", SBX, "-l", "app.kubernetes.io/managed-by=warren")]
check("part 1: no sandbox pod has the class warren-check-absent or warren-check-no-handler", not [c for c in classes if c in (ABSENT, NO_HANDLER)], classes)

print("INFO watch the test pods and the log for 15 more minutes (part 1)", flush=True)
observe(15 * 60)
warnings = records(WARNING)
for c in (ABSENT, NO_HANDLER):
    n = len([r for r in warnings if r.get("runtime_class") == c])
    check(f"part 1: 1 or 2 warnings for the class {c}", 1 <= n <= 2, n)
    check(f"part 1: 6 test pods or less for the class {c}, and no test pod older than 7 minutes", len(seen[c]) <= 6 and oldest[c] <= 7 * 60, (len(seen[c]), round(oldest[c])))
info("part 1: the class warren-check-no-handler",
     f"phase of the test pod: {no_handler_facts[0]}; PodReadyToStartContainers: {no_handler_facts[1]}; event reasons: {no_handler_facts[2]}" if no_handler_facts else "the program saw no test pod")

# ---------- part 2: a sandbox whose pod cannot start (section 5.3) ----------
USER, POLICY = "rc-new", POLICY_OF[RUNC]
check("part 2: the class warren-check-runc has the proof", metrics().get(RUNC) == 1, metrics())
kubectl("delete", "runtimeclass", RUNC, "--wait=true")


def sandbox_pods():
    """The pods of the sandbox of the user, also in deletion."""
    return [x for x in items("pods", SBX, "-l", common.P + "template=" + POLICY)
            if x["metadata"]["annotations"].get(common.P + "context-id") == "user:" + USER]


def failures():
    """The records "a sandbox did not start" of the policy class-ok."""
    return [r for r in records("a sandbox did not start") if r.get("template") == POLICY]


# The last records that the program read. Each read of the log takes time,
# and the three calls of the wait must start less than 5 seconds after the
# record with the count 2.
latest = []


def poll():
    latest[:] = failures()
    return any(r.get("count") == 2 for r in latest) or len(latest) >= len(statuses)


statuses = []
while not any(r.get("count") == 2 for r in latest) and len(statuses) < 3:
    s, _, b = common.call("GET", "/files/cwd", user=USER, template=POLICY)
    statuses.append(s)
    # Event B: wait for the times of section 5.3 (--start-timeout, 10
    # minutes with the base values: the default of the flag).
    common.wait(lambda: not sandbox_pods(), 25 * 60, 1)
    common.wait(poll, 10, 1)
rec = ([r for r in latest if r.get("count") == 2] or [{}])[0]

# The three calls of the wait, at the same time. The wait after the second
# failure is 5 seconds. TIME_FACTOR does not change it.
results = {}
sent_at = time.time()
calls = {
    "http": lambda: common.call("GET", "/files/cwd", user=USER, template=POLICY),
    "ws": lambda: websocket(USER, POLICY),
    "api": lambda: common.call("POST", f"/api/v1/terminals/templates/{POLICY}/start", body={"user_id": USER, "chat_id": None, "model_id": None}),
}
threads = [threading.Thread(target=lambda k=k, f=f: results.__setitem__(k, f())) for k, f in calls.items()]
for t in threads:
    t.start()
for t in threads:
    t.join()


def record_time(r):
    """The time of a log record in seconds, or None."""
    text = re.sub(r"(\.\d{6})\d+", r"\1", str(r.get("time", "")))
    try:
        return datetime.datetime.fromisoformat(text.replace("Z", "+00:00")).timestamp()
    except ValueError:
        return None


at = record_time(rec)
delay = sent_at - at if at is not None else None
check("part 2: each request before the wait fails, and the program sent 2 requests or less", bool(rec) and len(statuses) <= 2 and all(x != 200 for x in statuses), statuses)
s, _, b = results.get("http", (0, {}, b""))
check("part 2: the next request, less than 5 seconds after the record with the count 2, gets the status 502 with the text of the wait",
      s == 502 and detail(b) == START_FAILED and delay is not None and delay < 5, (s, b[:200], delay))
code, reason = results.get("ws", (None, ""))
check("part 2: a WebSocket in the wait gets the close code 1011 with the same text", code == 1011 and reason == START_FAILED, (code, reason))
s, _, b = results.get("api", (0, {}, b""))
check("part 2: the start operation of the management API in the wait gets the status 502 with its text", s == 502 and detail(b) == API_START_FAILED, (s, b[:200]))
mine = [r for r in failures() if r.get("sandbox") == rec.get("sandbox")]
check("part 2: the log has exactly 2 records a sandbox did not start, with the class warren-check-runc and the counts 1 and 2",
      len(mine) == 2 and all(r.get("runtime_class") == RUNC for r in mine) and sorted(r.get("count") for r in mine) == [1, 2],
      [(r.get("runtime_class"), r.get("count"), r.get("reason")) for r in mine])
check("part 2: warren makes no pod for the sandbox in the wait", not sandbox_pods(), [x["metadata"]["name"] for x in sandbox_pods()])

# ---------- end: remove the objects and the policies of the check ----------
kubectl("delete", "runtimeclass", NO_HANDLER, RUNC, "--ignore-not-found", "--wait=true")
common.patch_policies(original)
common.finish()
