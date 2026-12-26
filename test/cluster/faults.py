# Checks of warren while something around it is wrong. Only for the kind mode:
# the program changes the Role of warren, and it stops the packets from warren
# to the API server on the node. Start this script with run.sh. The file
# README.md gives the procedure.
#
# Part 1: a network policy of a different owner permits warren to connect to
# the test pod (docs/isolation.md, sections 3.6 and 4).
# Part 2: the watch of the pods is broken, and the address of a removed
# sandbox goes to a different pod (docs/isolation.md, section 10, and
# docs/threat-model.md, section 4.3).
# Part 3: the API server does not answer (the same sections).
import base64, contextlib, json, re, subprocess, sys, time
import websockets
from websockets.sync.client import connect
import common
from common import CLUSTER, KIND_NODE, P, SBX, check, info, items, kubectl, records, wait

if CLUSTER:
    print("FAIL the check faults is only for the kind mode", flush=True)
    sys.exit(1)

ALLOW = "warren-check-allow"
OUTSIDE = "warren-check-outside"
TABLE = "warren_check"
TEXT = "private text of alice"
WARNING = "warren cannot test if the cluster applies network policies"
# The open connections of the terminals.
connections = contextlib.ExitStack()
# This program answers each HTTP request with the status 200, and it prints
# the request.
RECORDER = r"""
import http.server, json
class H(http.server.BaseHTTPRequestHandler):
    def do(self):
        body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
        print("REQUEST", json.dumps([self.command, self.path, self.headers.get("Authorization") or "", body.decode(errors="replace")]), flush=True)
        reply = b'{"cwd": "/recorder"}'
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(reply)))
        self.end_headers()
        self.wfile.write(reply)
    do_GET = do_POST = do_HEAD = do
    def log_message(self, *args): pass
http.server.ThreadingHTTPServer(("0.0.0.0", 8000), H).serve_forever()
"""


def node(*args):
    """One command in the node container."""
    return subprocess.run(["docker", "exec", KIND_NODE, *args], capture_output=True, text=True, stdin=subprocess.DEVNULL)


def call(user="alice", method="GET", path="/files/cwd", body=None, timeout=70):
    """One request of a user with the policy personal: the status and the body."""
    s, _, b = common.call(method, path, user=user, template="personal", body=body, timeout=timeout)
    return s, b.decode(errors="replace")


class Terminal:
    """A terminal of alice with an open WebSocket. With no session, it makes one."""

    def __init__(self, session=None):
        self.count = 1000
        session = session or json.loads(call(method="POST", path="/api/terminals")[1])["id"]
        self.ws = connections.enter_context(connect(
            common.ws_url(f"/api/terminals/{session}?user_id=alice"), proxy=None,
            additional_headers={"X-User-Id": "alice", "X-Terminal-Template-Id": "personal", "X-Session-Id": "chat-1"}))
        self.ws.send(json.dumps({"type": "auth", "token": common.KEY, "chat_id": "chat-1"}))

    def state(self):
        """Do one command in the shell. The result is "operates", or the
        cause. The terminal also shows the input, but only the output has the
        sum."""
        self.count += 1
        got, end = b"", time.time() + 10
        try:
            self.ws.send(f'echo "sum=$(({self.count}+1))="\n'.encode())
            while f"sum={self.count + 1}=".encode() not in got:
                m = self.ws.recv(timeout=max(0.1, end - time.time()))
                got += m if isinstance(m, bytes) else m.encode()
        except (TimeoutError, websockets.ConnectionClosed) as e:
            return f"{type(e).__name__} {e}"
        return "operates"


def sandbox(user="alice"):
    """The pod of the sandbox of a user that is not in deletion, or None. The
    base values stop a sandbox after 90 seconds with no request."""
    p = [x for x in items("pods") if x["metadata"].get("annotations", {}).get(P + "context-id") == "user:" + user and "deletionTimestamp" not in x["metadata"]]
    return p[0] if p else None


def uid(pod):
    return pod["metadata"]["uid"] if pod else None


def readyz(pod):
    """The status and the body of /readyz of one warren pod, also of a pod that is not ready."""
    r = node("curl", "-sS", "-m", "5", "-w", "\n%{http_code}", f"http://{pod['status'].get('podIP')}:9090/readyz")
    body, _, status = r.stdout.rpartition("\n")
    return status, body.strip()


def policy(selector):
    """Make or change the network policy of a different owner. It permits each source."""
    kubectl("apply", "-f", "-", stdin=json.dumps({
        "apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicy", "metadata": {"name": ALLOW, "namespace": SBX},
        "spec": {"podSelector": selector, "policyTypes": ["Ingress"], "ingress": [{}]}}))


def firewall(verdict):
    """A firewall rule on the node for the packets of the warren pod to the
    API server. The rule has a table of its own: Calico puts its rules before
    each other rule of a table that it uses, and they accept the packets of a
    pod."""
    address = common.warren_pods()[-1]["status"]["podIP"]
    r = node("nft", f"add table inet {TABLE}; add chain inet {TABLE} input {{ type filter hook input priority -10; }}; "
             f"add rule inet {TABLE} input {'ip6' if ':' in address else 'ip'} saddr {address} tcp dport 6443 counter {verdict}")
    if r.returncode != 0:
        print("FAIL the node does not accept the firewall rule:", r.stderr.strip()[:200], flush=True)
        sys.exit(1)


def firewall_off():
    node("nft", "delete", "table", "inet", TABLE)


def packets():
    """The number of packets that the firewall rule took."""
    m = re.search(r"counter packets (\d+)", node("nft", "list", "table", "inet", TABLE).stdout)
    return int(m.group(1)) if m else 0


def measure(n):
    """One request of alice each second for n seconds: each result that is not the status 200, the number of requests, and the longest time."""
    bad, count, longest, end = [], 0, 0.0, time.time() + n
    while time.time() < end:
        start = time.time()
        s, b = call(timeout=30)
        took = time.time() - start
        count, longest = count + 1, max(longest, took)
        if s != 200:
            bad.append((s, b[:80]))
        time.sleep(max(0, 1 - took))
    return bad, count, round(longest, 2)


# ---------- part 1: a network policy of a different owner ----------
s, b = call(method="POST", path="/files/write", body={"path": "/home/user/kept.txt", "content": "kept"})
check("setup: alice has a sandbox with a file", s == 200, (s, b[:200]))
alice = sandbox()
old = {x["metadata"]["name"] for x in common.warren_pods()}
try:
    policy({})
    common.rollout_restart()
    page, used = ("", ""), []

    def named():
        global page
        used.append(call()[0])
        new = [x for x in common.warren_pods() if x["metadata"]["name"] not in old and x["status"].get("podIP")]
        page = readyz(new[-1]) if new else page
        return ALLOW in page[1]

    wait(named, 150, 5)
    check("part 1: a new process of warren is not ready, and its readiness page gives the name of the policy", page[0] == "503" and ALLOW in page[1], page)
    check("part 1: the page says that the test has no result, and not that the cluster applies no network policies",
          page[1].startswith("the test of the network policies is not complete: "), page)
    log = records(WARNING)
    check("part 1: the log of the new process gives the name of the policy", bool(log) and ALLOW in log[-1].get("error", ""), log[-1:])
    check("part 1: the process with an earlier result continues, and alice uses her sandbox", set(used) == {200} and uid(sandbox()) == uid(alice), used)
    s, b = call(user="bob")
    check("part 1: no new sandbox starts while the configuration does not accept the policy", s not in (0, 200) and sandbox("bob") is None, (s, b[:200]))
    policy({"matchExpressions": [{"key": P + "canary", "operator": "DoesNotExist"}]})
    check("part 1: with the exception for the test pod, the new process becomes ready", common.warren_ready(200), page)
finally:
    kubectl("-n", SBX, "delete", "networkpolicy", ALLOW, "--ignore-not-found")
time.sleep(5)
s, b = call()
check("part 1: after the change of the process, alice has the same sandbox", s == 200 and uid(sandbox()) == uid(alice), (s, b[:200]))
check("part 1: without the policy, a new sandbox starts", wait(lambda: call(user="bob")[0] == 200, 90, 5))

# ---------- part 2: the watch of the pods is broken ----------
wait(lambda: call()[0] == 200, 90)
alice = sandbox()
address = alice["status"]["podIP"]
secret = [e for e in alice["spec"]["containers"][0]["env"] if e["name"] == "OPEN_TERMINAL_API_KEY"][0]["valueFrom"]["secretKeyRef"]["name"]
key = base64.b64decode(json.loads(kubectl("-n", SBX, "get", "secret", secret, "-o", "json"))["data"]["api-key"]).decode()
original = json.loads(kubectl("-n", SBX, "get", "role", "warren", "-o", "json"))
rules = original["rules"]
broken = [dict(r, verbs=[v for v in r["verbs"] if v not in ("list", "watch")]) if r["resources"] == ["pods"] else r for r in rules]


def role(value):
    """Give the Role of warren these rules, with the name of Helm. After a
    change with a different name, Kubernetes refuses the next "helm upgrade"
    that changes the rules."""
    metadata = {k: original["metadata"][k] for k in ("name", "namespace", "labels", "annotations")}
    kubectl("apply", "--server-side", "--force-conflicts", "--field-manager=helm", "-f", "-", stdin=json.dumps({
        "apiVersion": original["apiVersion"], "kind": "Role", "metadata": metadata, "rules": value}))


def instance():
    """The status of the sandbox of alice as warren knows it."""
    s, _, b = common.call("GET", "/api/v1/terminals/templates/personal/instance?user_id=alice")
    return json.loads(b).get("status") if s == 200 else s


def requests():
    """The HTTP requests that the recording pod got. The start of a WebSocket is such a request."""
    return [json.loads(l[8:]) for l in kubectl("-n", OUTSIDE, "logs", "recorder").splitlines() if l.startswith("REQUEST ")]


kubectl("create", "namespace", OUTSIDE)
terminal = Terminal()
check("part 2: alice has a terminal", terminal.state() == "operates")
try:
    # Without the two verbs, warren cannot open the watch again. The reset
    # ends the open watch: Kubernetes examines the Role only at its start. The
    # node sends the reset as the answer to a packet, and the reaper of warren
    # sends one each 30 seconds or more often.
    role(broken)
    time.sleep(2)
    firewall("reject with tcp reset")
    check("part 2: the connection of warren to the API server gets a reset", wait(lambda: packets() > 0, 60, 1), packets())
    firewall_off()
    # After 10 seconds, warren reads the pod of each open terminal.
    time.sleep(25)
    replies = [call() for _ in range(3)]
    check("part 2: the watch is broken, and alice uses her sandbox that operates", all(s == 200 and "/home/user" in b for s, b in replies), replies)
    state = terminal.state()
    check("part 2: the watch is broken, and the terminal of alice operates", state == "operates", state)
    kubectl("-n", SBX, "delete", "pod", alice["metadata"]["name"], "--grace-period=1", "--wait=true")
    kubectl("apply", "-f", "-", stdin=json.dumps({
        "apiVersion": "v1", "kind": "Pod",
        "metadata": {"name": "recorder", "namespace": OUTSIDE, "annotations": {"cni.projectcalico.org/ipAddrs": json.dumps([address])}},
        "spec": {"terminationGracePeriodSeconds": 1, "containers": [{
            "name": "recorder", "image": common.IMG, "imagePullPolicy": "IfNotPresent",
            "command": ["/usr/local/bin/python3", "-I", "-u", "-c", RECORDER],
            "readinessProbe": {"tcpSocket": {"port": 8000}, "periodSeconds": 1}}]}}))
    kubectl("-n", OUTSIDE, "wait", "--for=condition=Ready", "pod/recorder", "--timeout=90s")
    got = kubectl("-n", OUTSIDE, "get", "pod", "recorder", "-o", "jsonpath={.status.podIP} {.status.conditions[?(@.type=='Ready')].status}")
    check("part 2: a different pod has the address of the removed sandbox", got == address + " True", (got, address))
    check("part 2: warren did not see the delete of the sandbox", instance() == "running", instance())
    replies = [call(timeout=15), call(method="POST", path="/files/write", body={"path": "/home/user/x.txt", "content": TEXT}, timeout=15)]
    check("part 2: alice gets no reply of the different pod", not any("recorder" in b for _, b in replies), replies)
    # Warren accepts the WebSocket, and then waits for the sandbox.
    late = Terminal("warren-check")
    time.sleep(5)
    late.ws.close()
    got = requests()
    check("part 2: the different pod gets no request, no key, and no text of alice", not got,
          f"{len(got)} requests, {len([r for r in got if key in r[2]])} with the key, {len([r for r in got if TEXT in r[3]])} with the text")
finally:
    firewall_off()
    role(rules)
    kubectl("delete", "namespace", OUTSIDE, "--wait=true")
start = time.time()
check("part 2: after the repair of the Role, alice gets a new sandbox", wait(lambda: call()[0] == 200, 180) and uid(sandbox()) not in (None, uid(alice)))
info("part 2: seconds from the repair to the new sandbox", round(time.time() - start))
s, b = call(path="/files/read?path=/home/user/kept.txt")
check("part 2: the new sandbox has the file of alice", s == 200 and "kept" in b, (s, b[:200]))

# ---------- part 3: the API server does not answer ----------
wait(lambda: call()[0] == 200, 90)
alice = sandbox()
terminals = [Terminal()]
for name, n, verdict in (("refuses the connections of warren", 40, "reject with tcp reset"), ("does not answer", 80, "drop")):
    firewall(verdict)
    try:
        terminals.append(Terminal())
        bad, count, longest = measure(n)
        lost, states = packets(), [t.state() for t in terminals]
    finally:
        firewall_off()
    check(f"part 3: the API server {name}: the node takes the packets of warren", lost > 0, lost)
    check(f"part 3: the API server {name} for {n} seconds, and alice uses her sandbox", count > n / 3 and not bad, bad[:5])
    check(f"part 3: the API server {name}, and no request of alice takes 5 seconds", longest < 5, (count, longest))
    check(f"part 3: the API server {name}, and each terminal of alice operates, also a new one", set(states) == {"operates"}, states)
    # The reflector of warren opens its watches again, and warren reads the
    # pod of each terminal.
    time.sleep(25)
check("part 3: after that, alice has the same sandbox", call()[0] == 200 and uid(sandbox()) == uid(alice))
states = [t.state() for t in terminals]
check("part 3: after that, each terminal of alice operates", set(states) == {"operates"}, states)
connections.close()
common.finish()
