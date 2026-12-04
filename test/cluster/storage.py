# Storage and policy checks for a warren deployment on the kind cluster of setup.sh.
# Start this script with run.sh. The file README.md gives the procedure.
import calendar, json, subprocess, sys, time, urllib.request, urllib.error

NODE = subprocess.run(["docker", "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", "warren-dev-control-plane"], capture_output=True, text=True).stdout.strip()
W = f"http://{NODE}:30080"
ADMIN = f"http://{NODE}:30090"
KEY = "connection-key-0123456789abcdef0123456789"
P = "warren.coderpunch.io/"
# The recorded result of open-terminal-api.md, section 8.6: a command of
# POST /execute does not get the limit variables and the other variables
# that start with OPEN_TERMINAL_, except OPEN_TERMINAL_BROWSER_NO_SANDBOX.
EXECUTE_GETS_PREFIX_VARIABLES = False
fails = []
opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))

def check(name, cond, extra=""):
    print(("PASS " if cond else "FAIL ") + name + (" " + str(extra)[:300] if (not cond or extra) else ""), flush=True)
    if not cond: fails.append(name)
    return cond

def call(method, path, user="alice", body=None, template="personal", chat=None, timeout=70, key=KEY, base=W):
    h = {}
    if key: h["Authorization"] = "Bearer " + key
    if user:
        h["X-User-Id"] = user; h["X-Terminal-Template-Id"] = template; h["X-Session-Id"] = chat or "chat-1"
        if chat: h["X-Terminal-Chat-Id"] = chat
    if body is not None: h["Content-Type"] = "application/json"; body = json.dumps(body).encode()
    req = urllib.request.Request(base + path, data=body, method=method, headers=h)
    try:
        r = opener.open(req, timeout=timeout)
        return r.status, dict(r.headers), r.read()
    except urllib.error.HTTPError as e:
        return e.code, dict(e.headers), e.read()

def kubectl(*args):
    return subprocess.run(["docker", "exec", "warren-dev-control-plane", "kubectl", *args], capture_output=True, text=True).stdout

def items(kind):
    return json.loads(kubectl("-n", "warren-sandboxes", "get", kind, "-o", "json"))["items"]

def pods(): return [x for x in items("pods") if "deletionTimestamp" not in x["metadata"]]
def pvcs(): return items("pvc")
def ctx(x): return x["metadata"]["annotations"].get(P + "context-id")
def find(objs, context, template=None):
    return [x for x in objs if ctx(x) == context and (template is None or x["metadata"]["labels"][P + "template"] == template)]

def run(cmd, user="alice", **kw):
    for _ in range(3):
        s, _, b = call("POST", "/execute?wait=25", user=user, body={"command": cmd}, **kw)
        if s != 503: break
        time.sleep(2)
    if s != 200: return s, b.decode()
    return s, "".join(o["data"] for o in json.loads(b).get("output", []))

def mgmt(method, path, body=None, timeout=170):
    return call(method, "/api/v1/terminals/templates/" + path, user=None, body=body, timeout=timeout)

def wait(what, cond, seconds=60):
    end = time.time() + seconds
    while time.time() < end:
        if cond(): return True
        time.sleep(1)
    return False

# ---- templates show the policy settings ----
s, _, b = mgmt("GET", "tuned")
d = json.loads(b)["data"]
check("template shows image, limits, and storage", s == 200 and d["cpu_limit"] == "0.5" and d["memory_limit"] == "512Mi" and d["storage"] == "200Mi" and "open-terminal" in d["image"] and d["env"] is None, d)

# ---- a persistent sandbox: files survive a stop ----
check("clean start: no pods, no volumes", len(pods()) == 0 and len(pvcs()) == 0, (len(pods()), len(pvcs())))
t0 = time.time()
s, out = run("echo kept-data > /home/user/kept.txt; echo temp > /tmp/temp.txt; id -u; id -G; pwd; df -h /home/user | tail -1")
check("first command in a sandbox with a volume", s == 200, out)
print(f"INFO cold start with a new volume: {time.time()-t0:.1f} s; {out!r}", flush=True)
v = find(pvcs(), "user:alice", "personal")
check("one volume for alice", len(v) == 1 and v[0]["status"]["phase"] == "Bound" and v[0]["spec"]["resources"]["requests"]["storage"] == "1Gi", [x["metadata"]["name"] for x in pvcs()])
pod = find(pods(), "user:alice", "personal")[0]
check("the volume has the name of the sandbox and no owner", v[0]["metadata"]["name"] == pod["metadata"]["name"] and "ownerReferences" not in v[0]["metadata"])
vol_uid = v[0]["metadata"]["uid"]
home = [x for x in pod["spec"]["volumes"] if x["name"] == "home"][0]
check("the pod mounts the volume as home", home.get("persistentVolumeClaim", {}).get("claimName") == pod["metadata"]["name"], home)
lim = pod["spec"]["containers"][0]["resources"]
check("default resource limits are in the pod", lim["limits"]["memory"] == "2Gi" and lim["limits"]["cpu"] == "2" and lim["requests"]["cpu"] == "100m", lim)

s, _, b = mgmt("POST", "personal/stop", {"user_id": "alice", "chat_id": None, "model_id": None})
check("stop operation", s == 200, b)
check("the pod stops", wait("stop", lambda: not find(pods(), "user:alice", "personal") and not [x for x in items("pods") if ctx(x) == "user:alice"]))
check("the volume stays after the stop", [x["metadata"]["uid"] for x in find(pvcs(), "user:alice", "personal")] == [vol_uid])
s, _, b = mgmt("GET", "personal/instances")
inst = {i["context_id"]: i["status"] for i in json.loads(b)}
check("a stopped sandbox with a volume is in the instance list", inst.get("user:alice") == "stopped", inst)

t0 = time.time()
s, out = run("cat /home/user/kept.txt; ls /tmp/temp.txt 2>&1")
check("after a new start, the home directory has the file", s == 200 and "kept-data" in out, out)
check("the temporary directory is new", "No such file" in out, out)
print(f"INFO start with an existing volume: {time.time()-t0:.1f} s", flush=True)
check("same volume after the start", [x["metadata"]["uid"] for x in find(pvcs(), "user:alice", "personal")] == [vol_uid])

# ---- isolation: bob has a different volume ----
s, out = run("cat /home/user/kept.txt 2>&1; echo bob-data > /home/user/bob.txt; ls /home/user", user="bob")
check("bob has a different volume", s == 200 and "kept-data" not in out and "bob.txt" in out, out)
check("two volumes", len(pvcs()) == 2, len(pvcs()))

# ---- restart keeps the files ----
s, _, b = mgmt("POST", "personal/restart", {"user_id": "alice", "chat_id": None, "model_id": None})
check("restart reports running", s == 200 and json.loads(b).get("status") == "running", b)
s, out = run("cat /home/user/kept.txt")
check("restart keeps the files", "kept-data" in out, out)

# ---- reset deletes the files and gives the volume back ----
s, _, b = mgmt("POST", "personal/reset", {"user_id": "alice", "chat_id": None, "model_id": None})
check("reset operation", s == 200 and json.loads(b).get("status") == "stopped", b)
nv = find(pvcs(), "user:alice", "personal")
check("reset removed the pod and replaced the volume with an empty volume", not [x for x in items("pods") if ctx(x) == "user:alice" and x["metadata"]["labels"][P + "template"] == "personal"] and len(nv) == 1 and nv[0]["metadata"]["uid"] != vol_uid, [x["metadata"]["name"] for x in pvcs()])
check("the new volume stays on the account of alice", nv and nv[0]["metadata"]["annotations"].get(P + "created-by") == "alice", nv and nv[0]["metadata"]["annotations"])
s, _, b = mgmt("GET", "personal/instances")
inst = {i["context_id"]: i["status"] for i in json.loads(b)}
check("after a reset, the instance stays in the list as stopped", inst.get("user:alice") == "stopped", inst)
s, out = run("ls -A /home/user/kept.txt 2>&1; echo after-reset")
check("after a reset, the home directory is empty", s == 200 and "No such file" in out and "after-reset" in out, out)
nv2 = find(pvcs(), "user:alice", "personal")
check("the next start uses the empty volume of the reset", len(nv2) == 1 and nv and nv2[0]["metadata"]["uid"] == nv[0]["metadata"]["uid"] and nv2[0]["status"]["phase"] == "Bound")
s, out = run("cat /home/user/bob.txt", user="bob")
check("the reset of alice did not change the volume of bob", "bob-data" in out, out)

# ---- "delete instance" removes the files (Open WebUI: "The instance and its files are deleted") ----
s, out = run("echo carol-data > /home/user/c.txt; stat -c '%u:%g %a' /home/user", user="carol")
check("carol has a sandbox with a volume", s == 200 and len(find(pvcs(), "user:carol", "personal")) == 1, out)
s, _, b = mgmt("DELETE", "personal/instance", {"user_id": "carol", "chat_id": None, "model_id": None})
check("delete instance", s == 200 and json.loads(b).get("status") == "stopped", b)
check("delete removed the pod and the volume", not [x for x in items("pods") if ctx(x) == "user:carol"] and not find(pvcs(), "user:carol", "personal"))
s, _, b = mgmt("GET", "personal/instances")
check("a deleted instance is not in the list", "user:carol" not in [i["context_id"] for i in json.loads(b)], b)
s, out = run("ls /home/user/c.txt 2>&1", user="carol")
check("after a delete, the next start has an empty home", s == 200 and "No such file" in out, out)

# ---- a volume that a person deletes under a running sandbox ----
cname = find(pvcs(), "user:carol", "personal")[0]["metadata"]["name"]
cuid = find(pvcs(), "user:carol", "personal")[0]["metadata"]["uid"]
kubectl("-n", "warren-sandboxes", "delete", "pvc", cname, "--wait=false")
check("warren stops the pod whose volume is in deletion", wait("volume_gone", lambda: not [x for x in items("pods") if ctx(x) == "user:carol"], 90))
s, out = run("echo carol-again", user="carol")
nc = find(pvcs(), "user:carol", "personal")
check("the next start makes a new volume", s == 200 and "carol-again" in out and len(nc) == 1 and nc[0]["metadata"]["uid"] != cuid and "deletionTimestamp" not in nc[0]["metadata"], out)
mgmt("DELETE", "personal/instance", {"user_id": "carol", "chat_id": None, "model_id": None})

# ---- ephemeral chat sandbox ----
s, out = run("echo chat-data > /home/user/c.txt; stat -c 'own=%u:%g mode=%a' /home/user", template="by-chat", chat="chat-1")
check("chat sandbox starts", s == 200, out)
check("Kubernetes gives the home directory to the group of the sandbox (fsGroup)", "own=0:1001" in out and "mode=2777" in out, out)
cp = find(pods(), "chat:chat-1", "by-chat")[0]
h = [x for x in cp["spec"]["volumes"] if x["name"] == "home"][0]
check("chat sandbox has an emptyDir home with a size limit and no volume", h.get("emptyDir", {}).get("sizeLimit") == "1Gi" and not find(pvcs(), "chat:chat-1"), h)
check("ephemeral storage limit includes the home directory", cp["spec"]["containers"][0]["resources"]["limits"]["ephemeral-storage"] == "3Gi", cp["spec"]["containers"][0]["resources"])
mgmt("POST", "by-chat/stop", {"user_id": "alice", "chat_id": "chat-1", "model_id": None})
wait("stop", lambda: not [x for x in items("pods") if ctx(x) == "chat:chat-1"])
s, out = run("ls /home/user/c.txt 2>&1", template="by-chat", chat="chat-1")
check("an ephemeral home is empty after a stop", s == 200 and "No such file" in out, out)
mgmt("POST", "by-chat/stop", {"user_id": "alice", "chat_id": "chat-1", "model_id": None})

# ---- policy with env, resources, and a user list ----
s, out = run("echo G=$GREETING; echo L=$LITERAL; echo S=$SHARED_SETTING", template="tuned")
check("policy variables are in the sandbox", s == 200 and "G=hello from the policy" in out and "S=from-defaults" in out, out)
check("a variable with $(...) stays as text and has no key", "L=$(OPEN_TERMINAL_API_KEY) $HOME" in out, out)
tp = find(pods(), "user:alice", "tuned")[0]
r = tp["spec"]["containers"][0]["resources"]
check("policy resources are in the pod", r["limits"]["cpu"] == "500m" and r["limits"]["memory"] == "512Mi" and r["requests"]["memory"] == "128Mi" and r["limits"]["ephemeral-storage"] == "700Mi", r)
check("idle time of the policy is on the pod", tp["metadata"]["annotations"].get(P + "idle-timeout") == "45s", tp["metadata"]["annotations"])

# ---- limit variables (specification 03, section 5.1) ----
limits = {"OPEN_TERMINAL_CPU_LIMIT": "0.5", "OPEN_TERMINAL_CPU_COUNT": "1", "OPEN_TERMINAL_MEMORY_LIMIT": "512Mi", "OPEN_TERMINAL_MEMORY_BYTES": "536870912"}
env = {e["name"]: e for e in tp["spec"]["containers"][0]["env"]}
check("C1 limit variables are in the pod", all(n in env and env[n].get("value") == v and "valueFrom" not in env[n] for n, v in limits.items()), [env.get(n) for n in limits])
s, out = run("tr '\\0' '\\n' < /proc/1/environ | grep -E '^OPEN_TERMINAL_(CPU|MEMORY)_'", template="tuned")
lines = [l.strip() for l in out.replace("\r", "").splitlines() if l.strip()]
check("C2 a command reads the limit variables of the first process", s == 200 and sorted(lines) == sorted(f"{n}={v}" for n, v in limits.items()), out)
s, out = run('echo "C=[$OPEN_TERMINAL_CPU_LIMIT] N=[$OPEN_TERMINAL_CPU_COUNT] M=[$OPEN_TERMINAL_MEMORY_LIMIT] B=[$OPEN_TERMINAL_MEMORY_BYTES] T=[$OPEN_TERMINAL_EXECUTE_TIMEOUT]"', template="tuned")
print(f"INFO variables of a command of POST /execute: {out.strip()!r}", flush=True)
want = "C=[0.5] N=[1] M=[512Mi] B=[536870912] T=[120]" if EXECUTE_GETS_PREFIX_VARIABLES else "C=[] N=[] M=[] B=[] T=[]"
check("C3 a command gets the recorded variables", s == 200 and out.strip() == want, out)
s, out = run('grep -rlE \'OPEN_TERMINAL_(CPU|MEMORY)_\' "$(/usr/local/bin/python3 -I -c \'import open_terminal, os; print(os.path.dirname(open_terminal.__file__))\')"; echo "status=$?"', template="tuned")
check("C4 the server package does not contain the limit variables", s == 200 and out.strip() == "status=1", out)
s, _, b = call("GET", "/files/cwd", user="bob", template="tuned")
check("a user that is not in the list gets 403", s == 403 and b"detail" in b, (s, b))
s, _, b = call("GET", "/openapi.json", user="bob", template="tuned")
check("a user that is not in the list gets no tool list", s == 403, s)
check("no sandbox for the user that is not in the list", not find(pods(), "user:bob", "tuned"))
s, _, b = mgmt("POST", "tuned/start", {"user_id": "bob", "chat_id": None, "model_id": None})
check("a manager cannot start the sandbox for that user", s == 403, (s, b))

# ---- volume limit for chats (2 for each user) ----
for c in ("k1", "k2"):
    s, out = run("echo x", template="chat-kept", chat=c)
    check(f"chat volume {c}", s == 200, out)
    mgmt("POST", "chat-kept/stop", {"user_id": "alice", "chat_id": c, "model_id": None})
s, _, b = call("POST", "/execute?wait=5", body={"command": "echo x"}, template="chat-kept", chat="k3")
check("third chat volume is refused with 429", s == 429 and b"saved files" in b, (s, b))
check("no volume for the refused chat", not find(pvcs(), "chat:k3"))
s, out = run("echo still-ok", user="alice")
check("the personal sandbox is not blocked by the chat volumes", s == 200 and "still-ok" in out, out)
s, _, b = mgmt("POST", "chat-kept/reset", {"user_id": "manager", "chat_id": "k1", "model_id": None})
check("a reset keeps the chat instance and its place in the limit", s == 200 and len(find(pvcs(), "chat:k1")) == 1, b)
s, _, b = call("POST", "/execute?wait=5", body={"command": "echo x"}, template="chat-kept", chat="k3")
check("after a reset, a new chat volume is still refused", s == 429, (s, b))
s, _, b = mgmt("DELETE", "chat-kept/instance", {"user_id": "manager", "chat_id": "k1", "model_id": None})
check("a delete gives a chat volume back", s == 200 and not find(pvcs(), "chat:k1"), b)
s, _, b = mgmt("GET", "chat-kept/instances")
check("stopped chat sandboxes with a volume are in the instance list", sorted(i["context_id"] for i in json.loads(b)) == ["chat:k2"] and json.loads(b)[0]["status"] == "stopped", b)
s, out = run("echo x", template="chat-kept", chat="k3")
check("after the delete, a new chat volume is possible", s == 200, out)
for c in ("k2", "k3"):
    mgmt("DELETE", "chat-kept/instance", {"user_id": "manager", "chat_id": c, "model_id": None})

# ---- metrics ----
s, _, b = call("GET", "/metrics", user=None, key=None, base=ADMIN)
text = b.decode()
check("volume metrics", "warren_volumes " in text and 'warren_volume_deletes_total{reason="api"}' in text, [l for l in text.splitlines() if l.startswith("warren_vol")])

# ---- idle time of the policy (45 s) and retention (2 m) ----
print("INFO wait for the idle time of the tuned policy (45 s)", flush=True)
run("echo touch", template="tuned"); run("echo touch")
check("the tuned sandbox stops after its own idle time", wait("idle", lambda: not find(pods(), "user:alice", "tuned"), 120))
check("a sandbox with the idle time of warren (90 s) still operates", len(find(pods(), "user:alice", "personal")) == 1)
print("INFO wait for the idle stop of all sandboxes and for the unused mark", flush=True)
check("all sandboxes stop", wait("idle", lambda: len(pods()) == 0, 240))
check("volumes get the unused mark", wait("mark", lambda: all(P + "unused-since" in x["metadata"]["annotations"] for x in find(pvcs(), None) or pvcs()) and len(pvcs()) >= 2, 90), [x["metadata"]["annotations"] for x in pvcs()])
marks = {ctx(x): x["metadata"]["annotations"].get(P + "unused-since") for x in pvcs()}
# bob comes back: his volume loses the mark and survives.
s, out = run("cat /home/user/bob.txt", user="bob")
check("bob comes back before the retention time", "bob-data" in out, out)
bv = find(pvcs(), "user:bob", "personal")
check("a start removes the unused mark", len(bv) == 1 and P + "unused-since" not in bv[0]["metadata"]["annotations"], bv and bv[0]["metadata"]["annotations"])
# a restart of warren must not reset the retention clock of alice.
kubectl("-n", "warren-system", "rollout", "restart", "deploy/warren")
kubectl("-n", "warren-system", "rollout", "status", "deploy/warren", "--timeout=90s")
av = find(pvcs(), "user:alice", "personal")
check("the mark survives a restart of warren", len(av) == 1 and av[0]["metadata"]["annotations"].get(P + "unused-since") == marks.get("user:alice"), (av and av[0]["metadata"]["annotations"], marks))
print("INFO wait for the retention time (2 m)", flush=True)
check("the unused volume of alice is deleted after the retention time", wait("retention", lambda: not find(pvcs(), "user:alice", "personal"), 240))
check("the volume of bob stays while his sandbox operates or was used", len(find(pvcs(), "user:bob", "personal")) == 1)
pvs = json.loads(kubectl("get", "pv", "-o", "json"))["items"]
check("the cluster removed the storage of deleted volumes", len([x for x in pvs if x["status"]["phase"] == "Bound"]) == len(pvcs()), [(x["metadata"]["name"], x["status"]["phase"]) for x in pvs])
log = kubectl("-n", "warren-system", "logs", "deploy/warren")
check("audit record for the deleted volume", '"msg":"volume deleted"' in log and '"reason":"retention"' in log, log[-300:])

# ---- policy change with no restart ----
warren_pod = kubectl("-n", "warren-system", "get", "pods", "-l", "app.kubernetes.io/name=warren", "-o", "jsonpath={.items[*].metadata.name}")
s, out = run("echo team-data > /home/user/t.txt", template="team")
check("shared sandbox with a volume", s == 200 and len(find(pvcs(), "default", "team")) == 1, out)
cm = json.loads(kubectl("-n", "warren-system", "get", "cm", "warren-test-policies", "-o", "json"))
text = cm["data"]["policies.yaml"]
new = text.replace('users: ["alice"]', 'users: ["alice", "bob"]')
a = new.index("  - id: team"); b2 = new.index("  - id: chat-kept")
new = new[:a] + new[b2:]
assert new != text and "id: team" not in new
patch = json.dumps({"data": {"policies.yaml": new}})
subprocess.run(["docker", "exec", "warren-dev-control-plane", "kubectl", "-n", "warren-system", "patch", "cm", "warren-test-policies", "--type=merge", "-p", patch], capture_output=True)
print("INFO wait until Kubernetes and warren read the new policy file (up to 3 minutes)", flush=True)
def bob_ok():
    s, _, _ = call("GET", "/openapi.json", user="bob", template="tuned", timeout=10)
    return s == 200
check("the new user list is in use with no restart", wait("reload", bob_ok, 200))
check("warren did not start again", warren_pod != "" and kubectl("-n", "warren-system", "get", "pods", "-l", "app.kubernetes.io/name=warren", "-o", "jsonpath={.items[*].metadata.name}") == warren_pod, warren_pod)
s, _, b = mgmt("GET", "team")
check("the removed policy is not a template", s == 404, s)
s, _, b = call("GET", "/files/cwd", template="team")
check("a request for the removed policy gets 404", s == 404, (s, b))
check("warren stops the pod of the removed policy", wait("no_policy", lambda: not [x for x in items("pods") if ctx(x) == "default"], 90))
check("warren keeps the volume of the removed policy", len(find(pvcs(), "default", "team")) == 1)
kubectl("-n", "warren-sandboxes", "delete", "pvc", find(pvcs(), "default", "team")[0]["metadata"]["name"])

# ---- scheduled reset (specification 05, section 6.3) ----
# The policy "scheduled" has one date and time as its schedule: a schedule
# has a maximum of one time in each hour. The user dave and the policy
# "scheduled" are only for this part.
SCHEDULED = "scheduled"
DAVE = {"user_id": "dave", "chat_id": None, "model_id": None}

def utc(text):
    """The seconds of a UTC time in RFC 3339 form with Z, or None."""
    try:
        return calendar.timegm(time.strptime(text, "%Y-%m-%dT%H:%M:%SZ"))
    except (TypeError, ValueError):
        return None

def dave_volumes():
    return [x for x in find(pvcs(), "user:dave", SCHEDULED) if "deletionTimestamp" not in x["metadata"]]

def mark(volume):
    """The schedule text and the time of the mark of a volume."""
    text, _, at = volume["metadata"]["annotations"].get(P + "reset-schedule", "").rpartition("|")
    return text, utc(at)

def records(log, msg):
    """The JSON log records with the message msg."""
    found = []
    for line in log.splitlines():
        try:
            r = json.loads(line)
        except ValueError:
            continue
        if isinstance(r, dict) and r.get("msg") == msg:
            found.append(r)
    return found

def scheduled_reset():
    # Step 1: the time of the schedule is 8 minutes after now.
    t = int(time.time()) + 8 * 60
    T = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(t))
    cm = json.loads(kubectl("-n", "warren-system", "get", "cm", "warren-test-policies", "-o", "json"))
    text = cm["data"]["policies.yaml"].rstrip("\n") + "\n" + (
        f"  - id: {SCHEDULED}\n"
        "    name: Sandbox with a scheduled reset\n"
        "    scope: user\n"
        "    idleTimeout: 10m\n"
        "    storage: {size: 100Mi}\n"
        f'    reset: {{schedule: "{T}"}}\n')
    patch = json.dumps({"data": {"policies.yaml": text}})
    subprocess.run(["docker", "exec", "warren-dev-control-plane", "kubectl", "-n", "warren-system", "patch", "cm", "warren-test-policies", "--type=merge", "-p", patch], capture_output=True)
    print(f"INFO the time of the schedule is {T}. Wait until warren reads the new policy file (up to 200 s)", flush=True)
    if not check("S1 the policy with a schedule is a template", wait("reload", lambda: mgmt("GET", SCHEDULED)[0] == 200, 200)):
        return

    # Step 2: dave writes a file. The volume gets its mark at its creation.
    s, out = run("echo old-data > /home/user/old.txt", user="dave", template=SCHEDULED)
    v = dave_volumes()
    if not check("S2 dave writes a file to a volume", s == 200 and len(v) == 1, (s, out, [x["metadata"]["name"] for x in v])):
        return
    name, old_uid = v[0]["metadata"]["name"], v[0]["metadata"]["uid"]

    # Step 3: the mark has the schedule text and a time before the schedule.
    old_mark = v[0]["metadata"]["annotations"].get(P + "reset-schedule")
    text, at = mark(v[0])
    check("S3 the volume has the mark of the schedule", text == T and at is not None, old_mark)
    if not check("S3 the mark is before the time of the schedule", at is not None and at < t, "the mark came after the time of the schedule"):
        return

    # Step 4: a new warren process finds the mark of the previous process.
    kubectl("-n", "warren-system", "rollout", "restart", "deploy/warren")
    out = kubectl("-n", "warren-system", "rollout", "status", "deploy/warren", "--timeout=90s")
    check("S4 the rollout is complete", "successfully rolled out" in out, out)
    v = dave_volumes()
    check("S4 the mark stays after a restart of warren", len(v) == 1 and v[0]["metadata"]["uid"] == old_uid and v[0]["metadata"]["annotations"].get(P + "reset-schedule") == old_mark, v and v[0]["metadata"]["annotations"])

    # Step 5: the pod of dave operates at the time of the schedule.
    if not check("S5 the preparation ended before the time of the schedule minus 30 seconds", time.time() < t - 30, "the preparation took too much time"):
        return
    time.sleep(max(0, t - 30 - time.time()))
    s, out = run("echo before-reset", user="dave", template=SCHEDULED)
    check("S5 the sandbox of dave operates before the reset", s == 200 and "before-reset" in out and len(find(pods(), "user:dave", SCHEDULED)) == 1, (s, out))

    # Step 6: the volume is new.
    print("INFO wait for the scheduled reset (up to 180 s after the time of the schedule)", flush=True)
    new = lambda: [x for x in dave_volumes() if x["metadata"]["uid"] != old_uid]
    if not check("S6 the scheduled reset replaces the volume", wait("reset", lambda: len(new()) == 1, max(1, t + 180 - time.time())), [(x["metadata"]["uid"], x["metadata"].get("deletionTimestamp")) for x in find(pvcs(), "user:dave", SCHEDULED)]):
        return
    nv = new()[0]
    new_uid = nv["metadata"]["uid"]

    # Step 7: the sandbox stays in the instance list as a stopped instance.
    check("S7 the scheduled reset stopped the pod of dave", not [x for x in items("pods") if ctx(x) == "user:dave"])
    s, _, b = mgmt("GET", SCHEDULED + "/instances")
    inst = {i["context_id"]: i["status"] for i in json.loads(b)} if s == 200 else {}
    check("S7 the instance stays in the list as stopped", inst.get("user:dave") == "stopped", (s, b))
    check("S7 the new volume stays on the account of dave", nv["metadata"]["annotations"].get(P + "created-by") == "dave", nv["metadata"]["annotations"])
    log = kubectl("-n", "warren-system", "logs", "deploy/warren")
    deleted = [r for r in records(log, "volume deleted") if r.get("sandbox") == name and r.get("reason") == "scheduled_reset"]
    check("S7 audit record of the deleted volume with the time of the schedule", len(deleted) == 1 and deleted[0].get("schedule_time") == T, deleted)
    stopped = [r for r in records(log, "sandbox deleted") if r.get("sandbox") == name and r.get("reason") == "scheduled_reset"]
    check("S7 audit record of the stopped pod", len(stopped) >= 1, log[-300:])

    # Step 8: the home directory is empty.
    s, out = run("ls -A /home/user; echo new-data > /home/user/new.txt", user="dave", template=SCHEDULED)
    check("S8 after the scheduled reset, the old file is absent", s == 200 and "old.txt" not in out, (s, out))

    # Step 9: one time of the schedule gives one reset.
    print("INFO wait 70 s: no second reset", flush=True)
    time.sleep(70)
    s, out = run("cat /home/user/new.txt", user="dave", template=SCHEDULED)
    v = dave_volumes()
    at = mark(v[0])[1] if len(v) == 1 else None
    check("S9 the volume of the reset stays, with a mark after the time of the schedule", len(v) == 1 and v[0]["metadata"]["uid"] == new_uid and at is not None and at > t, v and v[0]["metadata"]["annotations"])
    check("S9 a file after the reset stays", s == 200 and "new-data" in out, (s, out))

scheduled_reset()
# Step 10.
s, _, b = mgmt("DELETE", SCHEDULED + "/instance", DAVE)
check("S10 delete the instance of dave", s == 200, (s, b))

print("FAILED:", fails if fails else "none")
sys.exit(1 if fails else 0)
