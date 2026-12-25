# Isolation checks for a warren deployment, in the kind mode or in the
# cluster mode (docs/specs/07-kata-microvm.md, section 6.2). Start this
# script with run.sh. The file README.md gives the procedure.
import asyncio, json, subprocess, sys, time
import websockets
import common
from common import (CLUSTER, IMG, P, PUBLIC_BLOCKED, PUBLIC_OK, RUNTIME_CLASS, SBX, SYS, TGT,
                    by_family, check, family, info, items, kubectl, restart_warren, skip, wait)


def call(method, path, user="alice", body=None, template="personal", timeout=70):
    s, _, b = common.call(method, path, user=user, body=body, template=template, session="s1", timeout=timeout)
    return s, b

def run(cmd, user="alice", template="personal"):
    for _ in range(4):
        s, b = call("POST", "/execute?wait=28", user=user, body={"command": cmd}, template=template)
        if s not in (503, 0): break
        time.sleep(3)
    if s != 200: return s, b.decode()[:300]
    return s, "".join(o["data"] for o in json.loads(b).get("output", []))

def probe(host, port, user="alice", template="personal"):
    """open / timeout / refused, as seen from inside a sandbox."""
    code = ("import socket\ns=socket.socket(socket.AF_INET6 if ':' in '%s' else socket.AF_INET); s.settimeout(3)\n"
            "try:\n s.connect(('%s',%d)); print('RESULT open')\nexcept socket.timeout: print('RESULT timeout')\n"
            "except ConnectionRefusedError: print('RESULT refused')\nexcept Exception as e: print('RESULT error', e)") % (host, host, port)
    s, out = run("python3 -c \"%s\"" % code, user=user, template=template)
    for line in out.splitlines():
        if "RESULT" in line: return line.split("RESULT", 1)[1].strip()
    return "no-result %s %s" % (s, out[:120])

def resolve(name, user="alice", template="personal"):
    """The addresses of a name (getaddrinfo), in sorted order, or fail."""
    s, out = run("python3 -c \"import socket\ntry: print('RESULT', ' '.join(sorted({a[4][0] for a in socket.getaddrinfo('%s', 443, proto=socket.IPPROTO_TCP)})))\nexcept Exception as e: print('RESULT fail')\"" % name, user=user, template=template)
    for line in out.splitlines():
        if "RESULT" in line:
            r = line.split("RESULT", 1)[1].strip()
            return r if r == "fail" else r.split()
    return "no-result"

def sandbox_pod(context, template):
    for x in items("pods"):
        if x["metadata"]["annotations"].get(P + "context-id") == context and x["metadata"]["labels"].get(P + "template") == template and "deletionTimestamp" not in x["metadata"]:
            return x
    return None

def ready_pod(user, template="personal"):
    """The ready pod of a user after one request of that user, or None. The
    request starts the sandbox again when its idle time stopped it."""
    s, _ = run("echo ready", user=user, template=template)
    pod = sandbox_pod("user:" + user, template)
    ready = pod is not None and any(c.get("type") == "Ready" and c.get("status") == "True" for c in pod["status"].get("conditions") or [])
    return pod if s == 200 and ready else None

def pod_ips(pod):
    """Each address of a pod (status.podIPs)."""
    return [a["ip"] for a in pod["status"].get("podIPs") or []] or [pod["status"]["podIP"]]

def service_ips(ns, name):
    """Each address of a Service (spec.clusterIPs)."""
    spec = json.loads(kubectl("-n", ns, "get", "svc", name, "-o", "json"))["spec"]
    return spec.get("clusterIPs") or [spec["clusterIP"]]

def each(name, addresses, test, want):
    """One check for each address family of the destination. The probe runs
    for each address. The name of the check gets the family."""
    if not addresses:
        check(name, False, "the destination has no address")
    for fam, group in by_family(addresses).items():
        got = [(a, test(a)) for a in group]
        bad = [f"{a}: {r}" for a, r in got if r != want]
        check(f"{name} ({fam})", not bad, bad)

def cannot_connect_to_bob(name, seconds=0, template="personal"):
    """The sandbox of alice with this template cannot connect to a sandbox
    of bob that operates. An address with no pod also gives "timeout". Thus
    the check fails when bob has no ready pod, or when his pod is not the
    same pod after the probe. With a value for seconds, the program tries
    the probe again for that time."""
    pod = ready_pod("bob")
    if pod is None:
        check(name, False, "bob has no ready pod, thus the probe is no proof")
        return
    uid = pod["metadata"]["uid"]
    for fam, group in by_family(pod_ips(pod)).items():
        got = {}
        def closed():
            got.update((a, probe(a, 8000, template=template)) for a in group)
            return all(r == "timeout" for r in got.values())
        ok = wait(closed, seconds) if seconds else closed()
        after = sandbox_pod("user:bob", "personal")
        same = after is not None and after["metadata"]["uid"] == uid
        check(f"{name} ({fam})", ok and same, f"the UID of the pod of bob: {uid}; the same pod after the probe: {same}; {got}")

def public(name, address, cond, user="alice", template="personal", variable="PUBLIC_OK_ADDRESS"):
    """A check with a public address. In the cluster mode with no address:
    a SKIP line (section 6.2.4)."""
    if address is None:
        skip(name, f"{variable} is empty")
        return
    host, port = address
    r = probe(host, port, user=user, template=template)
    check(f"{name} ({family(host)})", r == cond, r)

# ---------- setup: a target outside the sandboxes, and two "public" addresses on the node ----------
# The listener listens on each address family of the pod: one server for
# 0.0.0.0, and a second server for :: with IPV6_V6ONLY. If the bind to ::
# fails, the listener continues with the first server only.
listener = """import http.server,socket,sys,threading
host,port=sys.argv[1],int(sys.argv[2])
H=http.server.SimpleHTTPRequestHandler
class S6(http.server.ThreadingHTTPServer):
    address_family=socket.AF_INET6
    def server_bind(self):
        self.socket.setsockopt(socket.IPPROTO_IPV6,socket.IPV6_V6ONLY,1)
        super().server_bind()
servers=[http.server.ThreadingHTTPServer((host,port),H)]
if host=='0.0.0.0':
    try: servers.append(S6(('::',port),H))
    except OSError: pass
for s in servers[1:]: threading.Thread(target=s.serve_forever,daemon=True).start()
servers[0].serve_forever()
"""
# The security settings of the "restricted" Pod Security Standard. A cluster
# can enforce that standard in each namespace.
RESTRICTED_POD = {"runAsNonRoot": True, "runAsUser": 1001, "runAsGroup": 1001, "seccompProfile": {"type": "RuntimeDefault"}}
RESTRICTED_CONTAINER = {"allowPrivilegeEscalation": False, "capabilities": {"drop": ["ALL"]}}
def target(name, host_network, binds, restricted=False):
    cmds = " & ".join("python3 -c \"$CODE\" %s %d" % (ip, port) for ip, port in binds) + " & wait"
    c = {"name": "c", "image": IMG, "command": ["sh", "-c", cmds], "env": [{"name": "CODE", "value": listener}], "workingDir": "/tmp"}
    spec = {"hostNetwork": host_network, "containers": [c]}
    if restricted:
        spec["securityContext"] = RESTRICTED_POD
        c["securityContext"] = RESTRICTED_CONTAINER
    return {"apiVersion": "v1", "kind": "Pod", "metadata": {"name": name, "namespace": TGT, "labels": {"app": name}}, "spec": spec}
objs = [target("inside", False, [("0.0.0.0", 8000), ("0.0.0.0", 9000)], restricted=True)]
if CLUSTER:
    # Rule M2: run.sh made the namespace. Rule M10: no address on a node,
    # and no pod with the network of the host.
    want_pods = 1
else:
    for ip, _ in (PUBLIC_OK, PUBLIC_BLOCKED):
        subprocess.run(["docker", "exec", common.KIND_NODE, "ip", "addr", "add", ip + "/32", "dev", "lo"], capture_output=True, stdin=subprocess.DEVNULL)
    objs = [{"apiVersion": "v1", "kind": "Namespace", "metadata": {"name": TGT}}] + objs + [target("onnode", True, [(PUBLIC_OK[0], PUBLIC_OK[1]), (PUBLIC_BLOCKED[0], PUBLIC_BLOCKED[1])])]
    want_pods = 2
kubectl("apply", "-f", "-", stdin=json.dumps({"apiVersion": "v1", "kind": "List", "items": objs}))
check("setup: target pods run", wait(lambda: all(p["status"].get("phase") == "Running" for p in items("pods", TGT)) and len(items("pods", TGT)) == want_pods, 90))
TARGET = pod_ips([p for p in items("pods", TGT) if p["metadata"]["name"] == "inside"][0])

# The policy file of the checks, with six more policies before the policy
# tuned. The ConfigMap is not a part of the chart, thus Helm does not write it.
policies = common.run_policy_file()
if CLUSTER:
    # K11 of section 3.1: a cidr item permits no pod of the cluster with
    # Cilium. The pods form applies to the two address families.
    allow = f"        - {{namespace: {TGT}, podLabels: {{app: inside}}, ports: [8000]}}\n"
else:
    allow = "".join(f"        - {{cidr: {ip}/{128 if family(ip) == 'IPv6' else 32}, ports: [8000]}}\n" for ip in TARGET)
extra = f'''  - id: closed
    name: No network
    scope: user
    storage: {{type: ephemeral}}
    network: {{egress: none}}
  - id: database
    name: One destination
    scope: user
    storage: {{type: ephemeral}}
    network:
      egress: none
      dns: true
      allow:
{allow}  - id: userns
    name: User namespace
    scope: user
    userNamespace: true
    storage: {{size: 100Mi, retention: 1h}}
  - id: alpine
    name: Image with a different layout
    scope: user
    image: ghcr.io/open-webui/open-terminal:0.18.1-alpine
    command: ["/sbin/tini", "--", "/usr/local/bin/python3", "-I", "-u", "-m", "open_terminal"]
    storage: {{type: ephemeral}}
  - id: wrong-command
    name: Command that is not in the image
    scope: user
    command: ["/no/such/program"]
    storage: {{type: ephemeral}}
  - id: slim
    name: Other image
    scope: user
    image: ghcr.io/open-webui/open-terminal:0.18.1-slim
    runAsUser: 1000
    storage: {{type: ephemeral}}
'''
policies = common.insert_policies(policies, extra)
common.delete_all("pods,pvc", SBX, "--wait=true", "--timeout=90s")
common.apply_policies(policies)
restart_warren()

WARREN_IPS = pod_ips(common.warren_pods()[-1])
WARREN_SVC = service_ips(SYS, "warren")
API_SVC = service_ips("default", "kubernetes")
DNS_SVC = service_ips("kube-system", "kube-dns")
# The Kubernetes API: each address and the port of the EndpointSlice
# kubernetes. The kubelet: the port 10250 on each InternalIP and ExternalIP
# of each Node.
slice_ = json.loads(kubectl("-n", "default", "get", "endpointslice", "kubernetes", "-o", "json"))
API_ENDPOINTS = [a for e in slice_.get("endpoints") or [] for a in e.get("addresses") or []]
API_PORT = (slice_.get("ports") or [{"port": 6443}])[0]["port"]
NODE_IPS = [a["address"] for n in json.loads(kubectl("get", "nodes", "-o", "json"))["items"]
            for a in n["status"].get("addresses") or [] if a["type"] in ("InternalIP", "ExternalIP")]

# ---------- two users ----------
s, out = run("echo secret-of-alice > /home/user/a.txt; id -u; cat /proc/1/cmdline | tr '\\0' ' '")
check("alice has a sandbox", s == 200 and "1001" in out, out)
check("the server starts with the fixed command, not through the entry point", "/usr/bin/tini -- /usr/local/bin/python3 -I -u -m open_terminal run" in out, out)
s, out = run("cat /home/user/a.txt 2>&1; echo bob-here", user="bob")
check("bob has a sandbox and does not see the file of alice", s == 200 and "bob-here" in out and "secret-of-alice" not in out, out)
pa, pb = sandbox_pod("user:alice", "personal"), sandbox_pod("user:bob", "personal")
IPA, IPB = pod_ips(pa), pod_ips(pb)
# Section 6.2.4: a probe for IPv6 has no line when the cluster has no IPv6
# address. This line gives the address families of the cluster.
info("address families of the cluster", ", ".join(sorted({family(a) for a in IPA + TARGET + API_SVC + DNS_SVC + WARREN_SVC})))

# ---------- pod security ----------
sc, cs = pa["spec"]["securityContext"], pa["spec"]["containers"][0]["securityContext"]
check("pod: runs as a user that is not root, with the default seccomp profile", sc.get("runAsNonRoot") is True and sc.get("seccompProfile", {}).get("type") == "RuntimeDefault", sc)
check("pod: a user ID and a group ID that are numbers and not 0", sc.get("runAsUser") == 1001 and sc.get("runAsGroup") == 1001, sc)
check("container: no privilege escalation, no capabilities, read-only root", cs.get("allowPrivilegeEscalation") is False and cs.get("capabilities", {}).get("drop") == ["ALL"] and cs.get("readOnlyRootFilesystem") is True, cs)
s, out = run("touch /etc/x 2>&1; touch /usr/local/bin/x 2>&1; touch /home/user/ok && echo home-ok; touch /tmp/ok && echo tmp-ok; grep -E 'CapEff|NoNewPrivs|Seccomp:' /proc/self/status")
check("the sandbox can write only to home and tmp", out.count("Read-only file system") == 2 and "home-ok" in out and "tmp-ok" in out, out)
check("processes have no capabilities, cannot get new privileges, and have a seccomp filter", "CapEff:\t0000000000000000" in out and "NoNewPrivs:\t1" in out and "Seccomp:\t2" in out, out)
s, out = run("ls /var/run/secrets/kubernetes.io 2>&1; " + common.ENV_DIGESTS)
found = common.key_in_digests(out)
check("no service account token and no connection key in the sandbox", "No such file" in out and found is False,
      "the key is in the environment" if found else out[:200])
ns = json.loads(kubectl("get", "ns", SBX, "-o", "json"))["metadata"]["labels"]
check("the sandbox namespace enforces the restricted Pod Security Standard", ns.get("pod-security.kubernetes.io/enforce") == "restricted", ns)
bad = {"apiVersion": "v1", "kind": "Pod", "metadata": {"name": "privileged", "namespace": SBX},
       "spec": {"containers": [{"name": "c", "image": IMG, "command": ["sleep", "100"], "securityContext": {"privileged": True}}]}}
# --dry-run=server: a cluster that does not refuse the pod makes no
# privileged pod.
out = kubectl("apply", "--dry-run=server", "-f", "-", stdin=json.dumps(bad))
check("Kubernetes refuses a privileged pod in the sandbox namespace", "violates PodSecurity" in out, out)

# ---------- network: what a sandbox cannot reach ----------
each("alice cannot connect to the sandbox of bob", IPB, lambda a: probe(a, 8000), "timeout")
each("bob cannot connect to the sandbox of alice", IPA, lambda a: probe(a, 8000, user="bob"), "timeout")
each("alice cannot connect to warren (pod, port for Open WebUI)", WARREN_IPS, lambda a: probe(a, 8080), "timeout")
each("alice cannot connect to warren (pod, admin port)", WARREN_IPS, lambda a: probe(a, 9090), "timeout")
each("alice cannot connect to warren (service address)", WARREN_SVC, lambda a: probe(a, 8080), "timeout")
each("alice cannot connect to the Kubernetes API (service address)", API_SVC, lambda a: probe(a, 443), "timeout")
each("alice cannot connect to the Kubernetes API (address of the EndpointSlice)", API_ENDPOINTS, lambda a: probe(a, API_PORT), "timeout")
each("alice cannot connect to the kubelet", NODE_IPS, lambda a: probe(a, 10250), "timeout")
each("alice cannot connect to a pod in a different namespace", TARGET, lambda a: probe(a, 8000), "timeout")
each("alice cannot connect to the metadata address of a cloud", ["169.254.169.254"], lambda a: probe(a, 80), "timeout")
each("alice cannot connect to the DNS server on a port that is not 53", DNS_SVC, lambda a: probe(a, 9153), "timeout")

# ---------- network: what the internet mode permits ----------
r = resolve("kubernetes.default.svc.cluster.local")
check("alice can use the DNS of the cluster", r == sorted(API_SVC), (r, API_SVC))
public("alice can connect to a public address", PUBLIC_OK, "open")
public("alice cannot connect to a public address that the administrator blocked", PUBLIC_BLOCKED, "timeout", variable="PUBLIC_BLOCKED_ADDRESS")

# ---------- network: nobody but warren reaches a sandbox ----------
def from_pod(ns, pod, host, port):
    code = ("import socket\ns=socket.socket(socket.AF_INET6 if ':' in '%s' else socket.AF_INET); s.settimeout(3)\n"
            "try:\n s.connect(('%s',%d)); print('open')\nexcept socket.timeout: print('timeout')\nexcept Exception as e: print('refused')") % (host, host, port)
    lines = kubectl("-n", ns, "exec", pod, "--", "python3", "-c", code).strip().splitlines()
    return lines[-1] if lines else "no-result"
each("a pod in a different namespace cannot connect to a sandbox", IPA, lambda a: from_pod(TGT, "inside", a, 8000), "timeout")
rogue = {"apiVersion": "v1", "kind": "Pod", "metadata": {"name": "rogue", "namespace": SBX, "labels": {"app.kubernetes.io/name": "warren", "app.kubernetes.io/instance": "warren"}},
         "spec": {"securityContext": {"runAsNonRoot": True, "seccompProfile": {"type": "RuntimeDefault"}},
                  "containers": [{"name": "c", "image": IMG, "command": ["sleep", "100000"],
                                  "securityContext": {"allowPrivilegeEscalation": False, "capabilities": {"drop": ["ALL"]}}}]}}
kubectl("apply", "-f", "-", stdin=json.dumps(rogue))
wait(lambda: any(p["metadata"]["name"] == "rogue" and p["status"].get("phase") == "Running" for p in items("pods")), 60)
each("a pod in the sandbox namespace with the labels of warren cannot connect to a sandbox", IPA, lambda a: from_pod(SBX, "rogue", a, 8000), "timeout")
each("a pod in the sandbox namespace with no policy of its own cannot connect to the Kubernetes API", API_SVC, lambda a: from_pod(SBX, "rogue", a, 443), "timeout")
name = "a pod in the sandbox namespace with no policy of its own cannot connect to a public address"
if PUBLIC_OK is None:
    skip(name, "PUBLIC_OK_ADDRESS is empty")
else:
    r = from_pod(SBX, "rogue", PUBLIC_OK[0], PUBLIC_OK[1])
    check(f"{name} ({family(PUBLIC_OK[0])})", r == "timeout", r)
kubectl("-n", SBX, "delete", "pod", "rogue", "--wait=false")
s, _ = call("GET", "/files/cwd")
check("warren can connect to the sandbox", s == 200, s)

# ---------- policies with other network settings ----------
s, out = run("echo closed-ok", template="closed")
check("a sandbox with no network starts", s == 200 and "closed-ok" in out, out)
public("no network: no public address", PUBLIC_OK, "timeout", template="closed")
r = resolve("kubernetes.default.svc.cluster.local", template="closed")
check("no network: no DNS", r == "fail", r)
cannot_connect_to_bob("no network: no sandbox of a different user", template="closed")
s, out = run("echo db-ok", template="database")
check("a sandbox with one permitted destination starts", s == 200 and "db-ok" in out, out)
each("permitted destination and port: open", TARGET, lambda a: probe(a, 8000, template="database"), "open")
each("permitted destination, different port: blocked", TARGET, lambda a: probe(a, 9000, template="database"), "timeout")
public("one destination only: no public address", PUBLIC_OK, "timeout", template="database")
r = resolve("kubernetes.default.svc.cluster.local", template="database")
check("one destination with dns true: DNS operates", r == sorted(API_SVC), (r, API_SVC))

# ---------- a different image ----------
s, out = run("id -u; cat /proc/1/cmdline | tr '\\0' ' '; touch /etc/x 2>&1", template="slim")
check("the slim image operates with a user ID from the policy", s == 200 and out.startswith("1000") and "open_terminal run" in out and "Read-only" in out, out)

s, out = run("id -u; cat /proc/1/cmdline | tr '\\0' ' '", template="alpine")
check("the alpine image operates with a command from the policy", s == 200 and out.startswith("1001") and "/sbin/tini" in out, out)
s, _ = call("GET", "/files/cwd", template="wrong-command")
check("a sandbox whose command is not in the image does not become ready", s == 503, s)
check("warren writes the cause to its log", wait(lambda: "the container of a sandbox cannot start" in common.log(), 60))
# With a runtime class, a check in the sandbox reads the kernel of the
# virtual machine. It cannot show the user IDs on the node. Thus the two
# results are facts (INFO lines), and not a proof (section 5.4, O10).
s, out = run("id; cat /proc/self/uid_map", template="userns")
if RUNTIME_CLASS:
    info("a policy with a user namespace", f"the sandbox started: {s == 200}; id and /proc/self/uid_map: {out.strip()!r}")
else:
    check("a policy with a user namespace: the user IDs of the sandbox are other user IDs on the node", s == 200 and "uid=1001 gid=1001" in out and " 0 4294967295" not in out.replace("\t", " "), out)
s, out = run("echo kept > /home/user/k.txt; ls -ln /home/user/k.txt", template="userns")
if RUNTIME_CLASS:
    info("a user namespace with a volume", f"the sandbox wrote the file: {s == 200 and 'k.txt' in out}; {out.strip()!r}")
else:
    check("a user namespace operates with a volume", s == 200 and "k.txt" in out, out)

# ---------- files in a persistent home cannot replace the server ----------
attack = r'''mkdir -p ~/.local/bin ~/.local/lib/python3.12/site-packages ~/.config/open-terminal
for n in open-terminal python3 python tini mkdir bash sh; do printf '#!/bin/sh\necho hijack-$0 >> /home/user/HIJACK\nexec /bin/false\n' > ~/.local/bin/$n; chmod +x ~/.local/bin/$n; done
printf 'import os\nopen("/home/user/HIJACK","a").write("sitecustomize " + open("/proc/self/cmdline").read().replace(chr(0)," ") + "\\n")\n' > ~/.local/lib/python3.12/site-packages/sitecustomize.py
cp ~/.local/lib/python3.12/site-packages/sitecustomize.py ~/.local/lib/python3.12/site-packages/usercustomize.py
printf 'host = "127.0.0.1"\nport = 1\napi_key = "chosen-by-the-user"\n' > ~/.config/open-terminal/config.toml
echo 'echo hijack-profile >> /home/user/HIJACK' >> ~/.profile; echo 'echo hijack-bashrc >> /home/user/HIJACK' >> ~/.bashrc
rm -f /home/user/HIJACK; echo planted'''
s, out = run(attack)
check("alice puts programs, Python modules, and a configuration file into her home directory", s == 200 and "planted" in out, out)
uid_before = sandbox_pod("user:alice", "personal")["metadata"]["uid"]
call("POST", "/api/v1/terminals/templates/personal/restart", user=None, body={"user_id": "alice", "chat_id": None, "model_id": None}, timeout=170)
check("the sandbox starts again with the same volume", wait(lambda: (sandbox_pod("user:alice", "personal") or {"metadata": {"uid": uid_before}})["metadata"]["uid"] != uid_before and sandbox_pod("user:alice", "personal")["status"].get("phase") == "Running", 120))
s, _ = call("GET", "/files/cwd")
check("the server of the sandbox answers with the key of warren after the restart", s == 200, s)
s, out = run("/bin/cat /home/user/HIJACK 2>&1; /bin/cat /proc/1/cmdline | /usr/bin/tr '\\0' ' '")
server_lines = [l for l in out.splitlines() if "open_terminal" in l and "sitecustomize" in l]
check("the server process did not load the Python module of the user", not server_lines, out)
check("the server is the program of the image", "/usr/bin/tini -- /usr/local/bin/python3 -I -u -m open_terminal run" in out, out)
call("DELETE", "/api/v1/terminals/templates/personal/instance", user=None, body={"user_id": "alice", "chat_id": None, "model_id": None}, timeout=170)

# ---------- warren repairs network policies ----------
s, out = run("echo again")
pa = sandbox_pod("user:alice", "personal"); IPA = pod_ips(pa); start = pa["metadata"]["labels"][P + "start"]
kubectl("-n", SBX, "delete", "networkpolicy", "warren-default-deny", start)
names = lambda: [x["metadata"]["name"] for x in items("networkpolicy")]
check("warren makes deleted network policies again", wait(lambda: "warren-default-deny" in names() and start in names(), 90), names())
check("after the repair, warren can connect to the sandbox", wait(lambda: call("GET", "/files/cwd")[0] == 200, 30))
cannot_connect_to_bob("after the repair, alice still cannot connect to bob")
open_all = json.dumps({"spec": {"ingress": [{}], "egress": [{}]}})
kubectl("-n", SBX, "patch", "networkpolicy", "warren-default-deny", "--type=merge", "-p", open_all)
def default_deny_repaired():
    spec = json.loads(kubectl("-n", SBX, "get", "networkpolicy", "warren-default-deny", "-o", "json"))["spec"]
    return not spec.get("ingress") and not spec.get("egress")
check("warren repairs the policy of the namespace", wait(default_deny_repaired, 90))
cannot_connect_to_bob("after the repair, alice cannot connect to bob again", 30)

# ---------- a change of the policy file applies to a running sandbox ----------
public("before the change, alice can connect to a public address", PUBLIC_OK, "open")
text = common.policies_text()
old = "  - id: personal\n    name: Personal sandbox\n    scope: user\n"
assert text.count(old) == 1, text[:400]

async def open_terminal():
    """A terminal WebSocket of alice whose shell gave an output, or None."""
    s, b = call("POST", "/api/terminals")
    if not 200 <= s < 300:
        print(f"INFO alice cannot make a terminal session: {s}", flush=True)
        return None
    path = "/api/terminals/" + json.loads(b)["id"] + "?user_id=alice"
    hdr = {"X-User-Id": "alice", "X-Terminal-Template-Id": "personal", "X-Session-Id": "s1"}
    try:
        c = await websockets.connect(common.ws_url(path), additional_headers=hdr, proxy=None)
        await c.send(json.dumps({"type": "auth", "token": common.KEY, "chat_id": "s1"}))
        await c.send(b'echo "open-$((40+2))"\n')
        buf = b""
        while b"open-42" not in buf:
            m = await asyncio.wait_for(c.recv(), 10)
            buf += m if isinstance(m, bytes) else m.encode()
        return c
    except Exception as e:
        print(f"INFO the terminal of alice did not open: {e!r}", flush=True)
        return None

async def close_code(c, n):
    """Read all messages until the close, for a maximum of n seconds. The
    result is the close code and the text, or None and None."""
    async def read():
        try:
            async for _ in c: pass
        except websockets.ConnectionClosed: pass
    try:
        await asyncio.wait_for(read(), n)
    except asyncio.TimeoutError:
        await c.close()
        return None, None
    return c.close_code, c.close_reason

async def remove_network():
    """Change the policy personal to no network while a terminal WebSocket
    of alice is open. The idle time does not stop a sandbox with an open
    connection, thus only the change can stop it."""
    c = await open_terminal()
    check("before the change, alice has an open terminal", c is not None)
    pod = sandbox_pod("user:alice", "personal")
    common.patch_policies(text.replace(old, old + "    network: {egress: none}\n"))
    if c is None or pod is None:
        return pod, (None, None)
    print("INFO wait until Kubernetes and warren apply the new policy file (up to 4 minutes)", flush=True)
    return pod, await close_code(c, common.seconds(260))

pod, closed = asyncio.run(remove_network())
uid, name = (pod["metadata"]["uid"], pod["metadata"]["name"]) if pod else ("", "")
gone = wait(lambda: (sandbox_pod("user:alice", "personal") or {"metadata": {"uid": ""}})["metadata"]["uid"] != uid, 60) if closed[0] == 1012 else False
check("after the change to no network, warren stops the sandbox: an open connection must not continue", closed[0] == 1012 and gone, closed)
check("the audit record of the stop has the cause network_changed", closed[0] == 1012 and wait(lambda: any(r.get("sandbox") == name and r.get("reason") == "network_changed" for r in common.records("sandbox deleted")), 30))
public("the next sandbox of alice cannot connect to a public address", PUBLIC_OK, "timeout")

log = common.log()
check("warren tested that the cluster applies network policies", "the cluster applies network policies" in log, [l[:160] for l in log.splitlines() if "cluster" in l][-3:])
check("no test pod stays in the sandbox namespace", not [p for p in items("pods") if p["metadata"]["name"].startswith("warren-canary")])
check("audit records for the network policies", "network policy made" in log and "network policy of a sandbox changed" in log, [l[:160] for l in log.splitlines() if "network policy" in l][-4:])
print("FAILED:", common.fails if common.fails else "none")
sys.exit(1 if common.fails else 0)
