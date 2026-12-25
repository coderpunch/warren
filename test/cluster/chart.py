# Checks of the Helm chart on the kind cluster of setup.sh: the value
# policies, the network policy of warren, "helm upgrade", and "helm uninstall".
# Start this script with run.sh. It installs warren with values.yaml and
# values-chart.yaml, and it sets KUBECONFIG for Helm. The file README.md gives
# the procedure. After this check, the cluster has no release of warren.
import asyncio, json, os, shutil, subprocess, sys, tempfile, threading, time, urllib.request, urllib.error
import websockets

HERE = os.path.dirname(os.path.abspath(__file__))
CHART = os.path.join(HERE, "..", "..", "deploy", "helm", "warren")
NODE = subprocess.run(["docker", "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", "warren-dev-control-plane"], capture_output=True, text=True).stdout.strip()
W = f"http://{NODE}:30080"
KEY = "connection-key-0123456789abcdef0123456789"
P = "warren.coderpunch.io/"
IMG = "ghcr.io/open-webui/open-terminal:0.18.1-openshift"
SYS, SBX = "warren-system", "warren-sandboxes"
fails = []
opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))

def check(name, cond, extra=""):
    print(("PASS " if cond else "FAIL ") + name + (" " + str(extra)[:300] if (not cond or extra) else ""), flush=True)
    if not cond: fails.append(name)

def sh(*args, stdin=None):
    return subprocess.run(list(args), capture_output=True, text=True, input=stdin)

def kube(*args, stdin=""):
    return sh("docker", "exec", "-i", "warren-dev-control-plane", "kubectl", *args, stdin=stdin)

def kubectl(*args, stdin=""):
    r = kube(*args, stdin=stdin)
    return r.stdout + (r.stderr if r.returncode else "")

def absent(*args):
    """True when kubectl finds none of the objects. A kubectl error is not "absent"."""
    r = kube("get", *args, "--ignore-not-found", "-o", "name")
    return r.returncode == 0 and r.stdout.strip() == ""

def helm(*args):
    r = sh("helm", *args)
    return r.returncode, (r.stdout + r.stderr).strip()

def items(kind, ns=SBX, *args):
    return json.loads(kubectl("-n", ns, "get", kind, *args, "-o", "json"))["items"]

def wait(cond, seconds=60, step=2):
    end = time.time() + seconds
    while time.time() < end:
        if cond(): return True
        time.sleep(step)
    return False

def call(method, path, user="alice", body=None, template="personal", timeout=70):
    h = {"Authorization": "Bearer " + KEY}
    if user:
        h["X-User-Id"] = user; h["X-Terminal-Template-Id"] = template; h["X-Session-Id"] = "chat-1"
    if body is not None: h["Content-Type"] = "application/json"; body = json.dumps(body).encode()
    req = urllib.request.Request(W + path, data=body, method=method, headers=h)
    try:
        r = opener.open(req, timeout=timeout)
        return r.status, r.read()
    except urllib.error.HTTPError as e:
        return e.code, e.read()
    except Exception as e:
        return 0, str(e).encode()

def templates():
    s, b = call("GET", "/api/v1/terminals/templates", user=None)
    return [t["id"] for t in json.loads(b)] if s == 200 else []

def warren_pods():
    """The names of the warren pods that are not in deletion."""
    return sorted(p["metadata"]["name"] for p in items("pods", SYS, "-l", "app.kubernetes.io/name=warren") if "deletionTimestamp" not in p["metadata"])

def warren_ready(seconds=240):
    return kube("-n", SYS, "rollout", "status", "deploy/warren", f"--timeout={seconds}s").returncode == 0

def sandbox_pod():
    for x in items("pods"):
        if x["metadata"].get("annotations", {}).get(P + "context-id") == "user:alice" and x["metadata"].get("labels", {}).get(P + "template") == "personal" and "deletionTimestamp" not in x["metadata"]:
            return x
    return None

def alice_volume():
    return [x for x in items("pvc") if x["metadata"].get("annotations", {}).get(P + "context-id") == "user:alice"]

# One HTTP request from a test pod. The result is the status, "timeout", or
# "refused", and the lines of the reply that start with warren_build_info.
HTTP = """import sys, urllib.request, urllib.error
req = urllib.request.Request(sys.argv[1])
if len(sys.argv) > 2: req.add_header("Authorization", "Bearer " + sys.argv[2])
body = ""
try:
    r = urllib.request.build_opener(urllib.request.ProxyHandler({})).open(req, timeout=3); print("RESULT", r.status); body = r.read().decode()
except urllib.error.HTTPError as e: print("RESULT", e.code)
except Exception as e:
    t = str(e); print("RESULT", "timeout" if "timed out" in t else "refused" if "refused" in t or "reset" in t else "error " + t[:80])
for l in body.splitlines():
    if l.startswith("warren_build_info"): print(l)"""
def http_from(ns, pod, url, key=None):
    out = kubectl("-n", ns, "exec", pod, "--", "python3", "-c", HTTP, url, *([key] if key else []))
    lines = out.strip().splitlines()
    result = [l.split("RESULT", 1)[1].strip() for l in lines if l.startswith("RESULT")]
    return (result[0] if result else "no-result " + out[:120]), [l for l in lines if l.startswith("warren_build_info")]
NOCONN = ("timeout", "refused")

# ---------- WebSocket terminals in a thread of their own ----------
# The terminals stay open while the program waits for Helm and Kubernetes.
# A reader task takes each message, thus the keepalive of the connection
# continues, and it records the close code at the end.
LOOP = asyncio.new_event_loop()
threading.Thread(target=LOOP.run_forever, daemon=True).start()
def aw(coro, timeout=60):
    return asyncio.run_coroutine_threadsafe(coro, LOOP).result(timeout)

class Term:
    def __init__(self, conn):
        self.conn, self.buf, self.code, self.done, self.task = conn, b"", None, threading.Event(), None
    async def read(self):
        try:
            async for m in self.conn:
                self.buf += m if isinstance(m, bytes) else m.encode()
        except Exception:
            pass
        self.code = self.conn.close_code
        self.done.set()

def term_open():
    """A new terminal of alice, as lifecycle.py opens it."""
    s, b = call("POST", "/api/terminals")
    if not 200 <= s < 300: return None, (s, b[:200])
    sid = json.loads(b)["id"]
    async def connect():
        hdr = {"X-User-Id": "alice", "X-Terminal-Template-Id": "personal", "X-Session-Id": "chat-1"}
        c = await websockets.connect(f"ws://{NODE}:30080/api/terminals/{sid}?user_id=alice", additional_headers=hdr, proxy=None)
        await c.send(json.dumps({"type": "auth", "token": KEY, "chat_id": "chat-1"}))
        t = Term(c)
        t.task = LOOP.create_task(t.read())
        return t
    try:
        return aw(connect()), sid
    except Exception as e:
        return None, str(e)

def term_run(t, cmd, want, seconds=20):
    """Send a command. True when the output has the text want."""
    if t is None: return False
    start = len(t.buf)
    try:
        aw(t.conn.send(cmd.encode() + b"\n"))
    except Exception:
        return False
    return wait(lambda: want in t.buf[start:], seconds, 0.5)

def helm_upgrade(*args):
    return helm("upgrade", "warren", CHART, "--namespace", SYS, "-f", os.path.join(HERE, "values.yaml"), "-f", os.path.join(HERE, "values-chart.yaml"), *args)

# ---------- the values of the steps 4 to 6 ----------
# Helm uses the default of the chart for each value that a command does not
# give. Thus each upgrade gives all values of the steps before it.
tmp = tempfile.mkdtemp()
def values_file(name, text):
    path = os.path.join(tmp, name)
    with open(path, "w") as f: f.write(text)
    return path
chart_values = open(os.path.join(HERE, "values-chart.yaml")).read()
assert "  policies:\n    - id: personal\n" in chart_values and chart_values.splitlines()[-1].startswith("      "), "values-chart.yaml must end with the list policies.policies"
STEP4 = values_file("step4.yaml", chart_values + "    - id: added\n      name: Added sandbox\n      scope: user\n      storage: {type: ephemeral}\n")
STEP5 = values_file("step5.yaml", json.dumps({"podAnnotations": {"check.warren.test/rollout": "1"}}))
STEP6 = values_file("step6.yaml", json.dumps({
    "networkPolicy": {"enabled": True},
    "openWebUI": {"namespaceSelector": {"matchLabels": {"kubernetes.io/metadata.name": "wclient"}}, "podSelector": {"matchLabels": {"app": "client"}}},
    "metrics": {"allowFrom": [{"namespaceSelector": {"matchLabels": {"kubernetes.io/metadata.name": "wclient"}}, "podSelector": {"matchLabels": {"app": "scraper"}}}]}}))
# Step 8a: the switch of the user templates. Helm merges the map policies of
# this file into the map of STEP4. The command of step 8a does not give STEP6.
STEP8A = values_file("step8a.yaml", json.dumps({"policies": {"templates": {"enabled": True}}}))

# ---------- step 1: warren and the test pods ----------
check("step 1: warren is ready", warren_ready() and len(warren_pods()) == 1, warren_pods())
def test_pod(ns, name, app):
    return {"apiVersion": "v1", "kind": "Pod", "metadata": {"name": name, "namespace": ns, "labels": {"app": app}},
            "spec": {"terminationGracePeriodSeconds": 1, "containers": [{"name": "c", "image": IMG, "command": ["sleep", "100000"]}]}}
PODS = [("wclient", "client"), ("wclient", "scraper"), ("wclient", "other"), ("wother", "client")]
objs = [{"apiVersion": "v1", "kind": "Namespace", "metadata": {"name": "wclient"}},
        {"apiVersion": "v1", "kind": "Namespace", "metadata": {"name": "wother"}}]
objs += [test_pod(ns, name, name if ns == "wclient" else "client") for ns, name in PODS]
kubectl("apply", "-f", "-", stdin=json.dumps({"apiVersion": "v1", "kind": "List", "items": objs}))
running = lambda: all(any(p["metadata"]["name"] == name and p["status"].get("phase") == "Running" for p in items("pods", ns)) for ns, name in PODS)
check("step 1: the four test pods operate", wait(running, 120))

# ---------- step 2: control, with no network policy ----------
WARREN_SVC = json.loads(kubectl("-n", SYS, "get", "svc", "warren", "-o", "json"))["spec"]["clusterIP"]
def warren_ip():
    return [p for p in items("pods", SYS, "-l", "app.kubernetes.io/name=warren") if "deletionTimestamp" not in p["metadata"]][0]["status"]["podIP"]
WARREN_IP = warren_ip()
VERSION = sh("docker", "run", "--rm", "warren:dev", "--version").stdout.strip()
check("step 2: the image warren:dev prints its version", VERSION != "", VERSION)
BUILD_INFO = 'warren_build_info{version="%s"} 1' % VERSION
check("step 2: no network policy of warren", absent("-n", SYS, "networkpolicy", "warren"))
for ns, pod in PODS:
    r, _ = http_from(ns, pod, f"http://{WARREN_SVC}:8080/api/v1/terminals/templates", KEY)
    check(f"step 2: {ns}/{pod} gets the template list from the Service warren", r == "200", r)
    r, lines = http_from(ns, pod, f"http://{WARREN_IP}:9090/metrics")
    check(f"step 2: {ns}/{pod} gets the metrics with the version of the build", r == "200" and BUILD_INFO in lines, (r, lines))
def listen_versions():
    versions = []
    for line in kubectl("-n", SYS, "logs", "deploy/warren").splitlines():
        try: record = json.loads(line)
        except ValueError: continue
        if isinstance(record, dict) and record.get("msg") == "listen": versions.append(record.get("version"))
    return versions
check("step 2: the log record listen has the version of the build", listen_versions() and set(listen_versions()) == {VERSION}, listen_versions())

# ---------- step 3: a sandbox of alice and an open terminal ----------
for _ in range(4):
    s, b = call("POST", "/execute?wait=28", body={"command": "echo ready"})
    if s not in (503, 0): break
    time.sleep(3)
check("step 3: alice has a sandbox", s == 200, (s, b[:200]))
t1, info = term_open()
check("step 3: the terminal is open", t1 is not None, info)
check("step 3: alice writes a file in the terminal", term_run(t1, "echo chart-data > /home/user/chart.txt; echo written-$((1+1))", b"written-2"), t1 and t1.buf[-160:])
pod = sandbox_pod()
UID = pod["metadata"]["uid"] if pod else None
check("step 3: the sandbox pod of alice exists", UID is not None)
check("step 3: a volume of alice exists", len(alice_volume()) == 1, [x["metadata"]["name"] for x in items("pvc")])

# ---------- step 4: upgrade with a second policy ----------
before = warren_pods()
code, out = helm_upgrade("-f", STEP4)
check("step 4: helm upgrade with the policy added", code == 0, out)
print("INFO wait until Kubernetes and warren read the new policy file (up to 4 minutes)", flush=True)
check("step 4: the template list has the policy added", wait(lambda: "added" in templates(), 240, 5), templates())
check("step 4: the terminal of step 3 stays open: a command gets its output", term_run(t1, "echo still-$((3+4))", b"still-7"), t1 and t1.buf[-160:])
check("step 4: the name of the warren pod does not change", warren_pods() == before, (before, warren_pods()))

# ---------- step 5: upgrade that changes the pod template ----------
before = warren_pods()
code, out = helm_upgrade("-f", STEP4, "-f", STEP5, "--wait", "--timeout", "5m")
check("step 5: helm upgrade --wait with a new pod annotation", code == 0, out)
check("step 5: the rollout completes", warren_ready())
after = warren_pods()
check("step 5: a new warren pod replaces the old pod", len(after) == 1 and not set(after) & set(before), (before, after))
check("step 5: the WebSocket of step 3 gets the close code 1012", t1 is not None and t1.done.wait(90) and t1.code == 1012, t1 and t1.code)
t2, info = term_open()
check("step 5: a new terminal opens", t2 is not None, info)
check("step 5: the file of step 3 exists", term_run(t2, "cat /home/user/chart.txt", b"chart-data"), t2 and t2.buf[-160:])
pod = sandbox_pod()
check("step 5: the sandbox pod of alice has the UID of step 3: the rollout stopped no sandbox", pod is not None and pod["metadata"]["uid"] == UID, pod and pod["metadata"]["uid"])

# ---------- step 6: upgrade with the network policy of warren ----------
before = warren_pods()
code, out = helm_upgrade("-f", STEP4, "-f", STEP5, "-f", STEP6)
check("step 6: helm upgrade with networkPolicy.enabled", code == 0, out)
time.sleep(10)
check("step 6: the name of the warren pod does not change", warren_pods() == before, (before, warren_pods()))
check("step 6: the NetworkPolicy warren exists", not absent("-n", SYS, "networkpolicy", "warren"))

# ---------- step 7: connections with the network policy ----------
# A network plugin can apply a policy with a delay. Thus the program tries
# for a maximum of 60 seconds.
WARREN_IP = warren_ip()
expect = {("wclient", "client"): ("200", NOCONN), ("wclient", "scraper"): (NOCONN, "200"),
          ("wclient", "other"): (NOCONN, NOCONN), ("wother", "client"): (NOCONN, None)}
def matches(result, want):
    return want is None or (result in want if isinstance(want, tuple) else result == want)
end = time.time() + 60
while True:
    seen = {}
    for (ns, pod), (want8080, want9090) in expect.items():
        r8080, _ = http_from(ns, pod, f"http://{WARREN_SVC}:8080/api/v1/terminals/templates", KEY)
        r9090 = http_from(ns, pod, f"http://{WARREN_IP}:9090/metrics")[0] if want9090 is not None else None
        seen[(ns, pod)] = (r8080, r9090)
    if all(matches(seen[k][0], w[0]) and matches(seen[k][1], w[1]) for k, w in expect.items()) or time.time() > end: break
    time.sleep(2)
r = seen[("wclient", "client")]
check("step 7: client in wclient: port 8080 gets 200, port 9090 gets no connection", r[0] == "200" and r[1] in NOCONN, r)
r = seen[("wclient", "scraper")]
check("step 7: scraper in wclient: port 9090 gets 200, port 8080 gets no connection", r[1] == "200" and r[0] in NOCONN, r)
r = seen[("wclient", "other")]
check("step 7: other in wclient: no connection to the two ports", r[0] in NOCONN and r[1] in NOCONN, r)
r = seen[("wother", "client")]
check("step 7: client in wother: no connection to port 8080", r[0] in NOCONN, r)

# ---------- step 8: the probes of the kubelet pass with the policy ----------
print("INFO wait 60 seconds for the probes of the kubelet", flush=True)
time.sleep(60)
wp = [p for p in items("pods", SYS, "-l", "app.kubernetes.io/name=warren") if "deletionTimestamp" not in p["metadata"]]
ready = len(wp) == 1 and any(c["type"] == "Ready" and c["status"] == "True" for c in wp[0]["status"].get("conditions", []))
restarts = [c["restartCount"] for c in wp[0]["status"].get("containerStatuses", [])] if wp else None
check("step 8: the warren pod is ready, and its restart count is 0", ready and restarts == [0] and [p["metadata"]["name"] for p in wp] == before, (restarts, [p["metadata"]["name"] for p in wp]))

# ---------- step 8a: the switch of the user templates ----------
# Specification 02, section 4.9, and specification 06, section 4.1: warren
# reads the switch templates.enabled only at its start. The chart gives the
# Role the permission for the ConfigMaps, and the pod annotation makes a new
# warren pod.
# The command does not give STEP6: the network policy of step 6 refuses the
# connections from the host, and this step connects from the host.
before = warren_pods()
code, out = helm_upgrade("-f", STEP4, "-f", STEP5, "-f", STEP8A, "--wait", "--timeout", "5m")
check("step 8a: helm upgrade --wait with policies.templates.enabled: true", code == 0, out)
check("step 8a: the rollout completes", warren_ready())
after = warren_pods()
check("step 8a: a new warren pod replaces the old pod", len(after) == 1 and not set(after) & set(before), (before, after))
dep = json.loads(kubectl("-n", SYS, "get", "deploy", "warren", "-o", "json"))
annotation = (dep["spec"]["template"]["metadata"].get("annotations") or {}).get(P + "user-templates")
check("step 8a: the pod annotation warren.coderpunch.io/user-templates is true", annotation == "true", annotation)
rules = json.loads(kubectl("-n", SBX, "get", "role", "warren", "-o", "json")).get("rules", [])
verbs = sorted(v for r in rules if r.get("resources") == ["configmaps"] and r.get("apiGroups") == [""] for v in r.get("verbs", []))
check("step 8a: the Role warren has the permission for the ConfigMaps", verbs == sorted(["get", "list", "watch", "create", "update", "delete"]), rules)
check("step 8a: the NetworkPolicy warren is gone", wait(lambda: absent("-n", SYS, "networkpolicy", "warren"), 60))
# With the function on, the status call has the limits of the template rules
# (specification 06, section 5.1). max_cpu is a JSON number.
# The program tries for a maximum of 60 seconds: a network plugin can remove
# a policy with a delay, and the old warren pod can get requests for a short
# time after the rollout. The old pod has the function off.
s, b = 0, b""
def function_on():
    global s, b
    s, b = call("GET", "/api/v1/terminals/status", user=None, timeout=5)
    try: st = json.loads(b) if s == 200 else {}
    except ValueError: st = {}
    cpu = st.get("max_cpu")
    return isinstance(cpu, (int, float)) and not isinstance(cpu, bool) and st.get("network_profiles") == ["internet", "none"]
on = wait(function_on, 60, 1)
check("step 8a: the function is on: the status call has the limits of the template rules", on, (s, b[:300]))
check("step 8a: the template list has the policies personal and added", wait(lambda: {"personal", "added"} <= set(templates()), 60, 3), templates())
check("step 8a: the WebSocket of step 5 gets the close code 1012", t2 is not None and t2.done.wait(90) and t2.code == 1012, t2 and t2.code)
# A new terminal keeps the sandbox in use until step 9: the idle time of
# values.yaml is 90 seconds.
t3, info = term_open()
check("step 8a: a new terminal opens, and the file of step 3 exists", term_run(t3, "cat /home/user/chart.txt", b"chart-data"), info if t3 is None else t3.buf[-160:])
pod = sandbox_pod()
check("step 8a: the sandbox pod of alice has the UID of step 3: the rollout stopped no sandbox", pod is not None and pod["metadata"]["uid"] == UID, pod and pod["metadata"]["uid"])
check("step 8a: no warren pod restarted", all(c["restartCount"] == 0 for p in items("pods", SYS, "-l", "app.kubernetes.io/name=warren") if "deletionTimestamp" not in p["metadata"] for c in p["status"].get("containerStatuses", [])))

# ---------- step 9: removal of the release ----------
code, out = helm("uninstall", "warren", "--namespace", SYS)
check("step 9: helm uninstall", code == 0, out)
r = kube("get", "namespace", SBX, "-o", "json")
check("step 9: the namespace warren-sandboxes exists", r.returncode == 0)
SBX_UID = json.loads(r.stdout)["metadata"]["uid"] if r.returncode == 0 else None
check("step 9: the volume of alice exists", len(alice_volume()) == 1)
check("step 9: the Role warren in the sandbox namespace is gone", wait(lambda: absent("-n", SBX, "role", "warren"), 60))
pod = sandbox_pod()
check("step 9: the sandbox pod of alice exists and has the UID of step 3: the removal stops no sandbox", pod is not None and pod["metadata"]["uid"] == UID, pod and pod["metadata"]["uid"])

# ---------- step 10: a new installation with the same release name ----------
code, out = helm_upgrade("--install")
check("step 10: helm upgrade --install with the same release name", code == 0, out)
# The namespace of step 9, with its UID, has the ownership data of the new
# release. A namespace that Kubernetes made again has a different UID.
r = kube("get", "namespace", SBX, "-o", "json")
meta = json.loads(r.stdout)["metadata"] if r.returncode == 0 else {}
owner = (meta.get("annotations") or {}).get("meta.helm.sh/release-name")
check("step 10: Helm takes the kept namespace back", SBX_UID is not None and meta.get("uid") == SBX_UID and owner == "warren", (SBX_UID, meta.get("uid"), owner))
check("step 10: warren becomes ready", warren_ready())
check("step 10: the volume of alice exists", len(alice_volume()) == 1)

# ---------- step 11: removal and the command that stops the sandboxes ----------
code, out = helm("uninstall", "warren", "--namespace", SYS)
check("step 11: helm uninstall", code == 0, out)
kubectl("-n", SBX, "delete", "pod", "-l", "app.kubernetes.io/managed-by=warren", "--timeout=120s")
check("step 11: no sandbox pod stays", wait(lambda: absent("-n", SBX, "pod", "-l", "app.kubernetes.io/managed-by=warren"), 60))
check("step 11: the volume of alice exists", len(alice_volume()) == 1)

# ---------- step 12: Helm refuses a different release name ----------
code, out = helm("install", "warren2", CHART, "--namespace", SYS, "-f", os.path.join(HERE, "values.yaml"), "-f", os.path.join(HERE, "values-chart.yaml"))
check("step 12: helm install warren2 fails, because the kept namespace has a different owner", code != 0, out)
helm("uninstall", "warren2", "--namespace", SYS, "--ignore-not-found")
check("step 12: the Deployment warren2 does not exist", absent("-n", SYS, "deployment", "warren2"))

# ---------- step 13: remove the test namespaces ----------
kubectl("delete", "namespace", "wclient", "wother", "--timeout=180s")
check("step 13: the namespaces wclient and wother are gone", wait(lambda: absent("namespace", "wclient", "wother"), 60))

shutil.rmtree(tmp, ignore_errors=True)
print("FAILED:", fails if fails else "none")
sys.exit(1 if fails else 0)
