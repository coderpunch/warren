# The check kata: sandboxes in Kata microVMs (docs/specs/07-kata-microvm.md,
# section 6.2.5, rows C1, C2, C4 to C6, C9 to C12, and C14 to C16). The
# other rows are in isolation.py, storage.py, lifecycle.py, and
# templates.py. Start this script with run.sh, with RUNTIME_CLASS. The file
# README.md gives the procedure.
import decimal, hashlib, json, os, re, secrets, sys, time, urllib.parse
import common
from common import (IMG, P, RUNTIME_CLASS, SBX, check, execute, info, items, kube, kubectl, node_kernel,
                    restart_warren, seconds, wait)

if not RUNTIME_CLASS:
    print("FAIL the check kata needs RUNTIME_CLASS", flush=True)
    sys.exit(1)

HOME = "/home/user"
MIB = 1024 * 1024
# The policies of the check. They come before the marker of isolation.py.
# The idle time of kata-small is longer than each wait of row C5: the idle
# time of the base values would stop the pod in the wait for its eviction.
EXTRA = '''  - id: kata-small
    name: Kata sandbox with a small home directory
    scope: user
    idleTimeout: 1h
    storage: {type: ephemeral, size: 64Mi}
  - id: kata-memory
    name: Kata sandbox with a small memory limit
    scope: user
    resources:
      requests: {memory: 512Mi}
      limits: {memory: 512Mi}
    storage: {type: ephemeral}
'''
# The settings of the "restricted" Pod Security Standard, for the pods of C6.
RESTRICTED_POD = {"runAsNonRoot": True, "runAsUser": 1001, "runAsGroup": 1001, "seccompProfile": {"type": "RuntimeDefault"}}
RESTRICTED_CONTAINER = {"allowPrivilegeEscalation": False, "capabilities": {"drop": ["ALL"]}}
SUFFIX = {"Ki": 2**10, "Mi": 2**20, "Gi": 2**30, "Ti": 2**40, "Pi": 2**50, "Ei": 2**60,
          "n": decimal.Decimal("1e-9"), "u": decimal.Decimal("1e-6"), "m": decimal.Decimal("1e-3"), "": 1,
          "k": 10**3, "M": 10**6, "G": 10**9, "T": 10**12, "P": 10**15, "E": 10**18}


def quantity(text):
    """The value of a Kubernetes quantity, or None."""
    m = re.fullmatch(r"([0-9.]+(?:[eE][+-]?[0-9]+)?)(Ki|Mi|Gi|Ti|Pi|Ei|n|u|m|k|M|G|T|P|E)?", str(text or "").strip())
    if not m:
        return None
    try:
        return decimal.Decimal(m.group(1)) * SUFFIX[m.group(2) or ""]
    except decimal.InvalidOperation:
        return None


def mgmt(method, path, body=None, timeout=170):
    return common.call(method, "/api/v1/terminals/templates/" + path, body=body, timeout=timeout)


def instance(user):
    return {"user_id": user, "chat_id": None, "model_id": None}


def sandbox_pods(user=None, template=None):
    """The sandbox pods that are not in deletion. The test pods of the
    network test have no label app.kubernetes.io/managed-by."""
    out = []
    for x in items("pods", SBX, "-l", "app.kubernetes.io/managed-by=warren"):
        if "deletionTimestamp" in x["metadata"]:
            continue
        if user and x["metadata"]["annotations"].get(P + "context-id") != "user:" + user:
            continue
        if template and x["metadata"]["labels"].get(P + "template") != template:
            continue
        out.append(x)
    return out


def one_pod(user, template):
    p = sandbox_pods(user, template)
    return p[0] if len(p) == 1 else None


# ---------- setup: the two policies of the check ----------
common.delete_all("pods,pvc", SBX, "--wait=true", "--timeout=120s")
common.apply_policies(common.insert_policies(common.run_policy_file(), EXTRA))
check("setup: warren is ready with the policies of the check", restart_warren())

# ---------- C2, C9, C10, C14, C15: one sandbox of kata-memory ----------
A, MEM = "kata-a", "kata-memory"
s, out = execute("echo kata-ready", A, MEM)
check("setup: the sandbox of kata-a starts", s == 200 and "kata-ready" in out, (s, out))
pod = one_pod(A, MEM) or {"metadata": {}, "spec": {}}
node_name = pod["spec"].get("nodeName", "")

# C2: the kernel of the sandbox is not the kernel of its node.
s, guest = execute("uname -r", A, MEM)
host = node_kernel(node_name)
check("C2 the kernel of the sandbox is not the kernel of its node", s == 200 and guest.strip() != "" and host != "" and guest.strip() != host, (s, guest.strip()[:100], host))

# C9: no virtual machines in the guest (S5).
s, out = execute("ls /dev/kvm 2>&1; grep -c -w -E 'vmx|svm' /proc/cpuinfo", A, MEM)
lines = out.strip().splitlines()
check("C9 the guest has no /dev/kvm and no processor flag vmx or svm", s == 200 and "No such file" in out and bool(lines) and lines[-1].strip() == "0", (s, out[:200]))

# C10: the RuntimeClass object selects the nodes of the runtime and has an
# overhead. The pod has the same overhead (S6, S7).
r = kube("get", "runtimeclass", RUNTIME_CLASS, "-o", "json")
rc = json.loads(r.stdout) if r.returncode == 0 else {}
selector = (rc.get("scheduling") or {}).get("nodeSelector") or {}
r = kube("get", "node", node_name, "-o", "json")
node_labels = (json.loads(r.stdout)["metadata"].get("labels") or {}) if r.returncode == 0 else {}
check("C10 the RuntimeClass object has a node selector, and the node of the sandbox has its labels",
      bool(selector) and all(node_labels.get(k) == v for k, v in selector.items()), (selector, {k: node_labels.get(k) for k in selector}))
fixed = (rc.get("overhead") or {}).get("podFixed") or {}
pod_overhead = pod["spec"].get("overhead") or {}
check("C10 the RuntimeClass object has an overhead with cpu and memory, and the pod has the same overhead",
      all(quantity(fixed.get(k)) is not None and quantity(fixed.get(k)) == quantity(pod_overhead.get(k)) for k in ("cpu", "memory")), (fixed, pod_overhead))
info("C10 overhead.podFixed of the RuntimeClass object", json.dumps(fixed, sort_keys=True))

# C14: the port proxy.
content = "kata-proxy-" + secrets.token_hex(8)
s, out = execute(f"mkdir -p /tmp/www && echo {content} > /tmp/www/f.txt && "
                 "(nohup python3 -m http.server 8765 --directory /tmp/www >/dev/null 2>&1 &) ; sleep 2; echo started", A, MEM)
got = [0, b""]
def proxied():
    st, _, b = common.call("GET", "/proxy/8765/f.txt", user=A, template=MEM, timeout=30)
    got[:] = [st, b]
    return st == 200 and content.encode() in b
check("C14 the port proxy gives the file of a server in the sandbox", s == 200 and wait(proxied, 30, 3), (s, out[:100], got[0], got[1][:100]))

# C15: a file transfer of 64 MiB.
data = os.urandom(64 * MIB)
want = hashlib.sha256(data).hexdigest()
boundary = "kata-" + secrets.token_hex(12)
body = (f"--{boundary}\r\nContent-Disposition: form-data; name=\"file\"; filename=\"kata-c15.bin\"\r\n"
        "Content-Type: application/octet-stream\r\n\r\n").encode() + data + f"\r\n--{boundary}--\r\n".encode()
del data
s1, _, b1 = common.call("POST", "/files/upload?" + urllib.parse.urlencode({"directory": HOME}), user=A, template=MEM, timeout=300,
                        raw=body, headers={"Content-Type": "multipart/form-data; boundary=" + boundary})
del body
s2, _, b2 = common.call("GET", "/files/view?" + urllib.parse.urlencode({"path": HOME + "/kata-c15.bin"}), user=A, template=MEM, timeout=300)
check("C15 an upload of 64 MiB and its download have the same SHA-256 value", s1 == 200 and s2 == 200 and hashlib.sha256(b2).hexdigest() == want,
      (s1, b1[:100], s2, len(b2)))
del b2

# ---------- C16: the cold start of a second user ----------
B = "kata-b"
t0 = time.time()
s, _, b = common.call("POST", "/execute?wait=5", user=B, template=MEM, body={"command": "echo cold"}, timeout=70)
dt = time.time() - t0
pb = one_pod(B, MEM)
present = None
if pb:
    r = kube("-n", SBX, "get", "events", "--field-selector", "involvedObject.name=" + pb["metadata"]["name"], "-o", "json")
    events = json.loads(r.stdout).get("items", []) if r.returncode == 0 else []
    present = any(e.get("reason") == "Pulled" and "already present" in (e.get("message") or "") for e in events)
info("C16 the time of a cold start", f"{dt:.1f} s; the node had the image: {present}")
check("C16 the first request of a second user gets its reply in less than 50 seconds", s == 200 and dt < 50, (s, round(dt, 1)))

# ---------- C4: a persistent home directory through virtio-fs ----------
U = "kata-user"
s, out = execute(f"echo kata-data > {HOME}/kata.txt && stat -c 'group=%g' {HOME}/kata.txt", U, "personal")
check("C4 kata-user writes a file to the persistent home directory", s == 200 and "group=" in out, (s, out[:200]))
s, _, b = mgmt("POST", "personal/stop", instance(U))
check("C4 the sandbox of kata-user stops", s == 200 and wait(lambda: not one_pod(U, "personal") and not [x for x in items("pods") if (x["metadata"].get("annotations") or {}).get(P + "context-id") == "user:" + U], 120), (s, b[:200]))
s, out = execute(f"cat {HOME}/kata.txt; echo more >> {HOME}/kata.txt && echo changed; stat -c 'owner=%u:%g' {HOME}/kata.txt; id -G", U, "personal")
check("C4 after the start, the file has its content, and the change is successful", s == 200 and "kata-data" in out and "changed" in out, (s, out[:300]))
info("C4 the owner of the file and the groups of the sandbox", out.strip().replace("\n", "; ")[:200])
mgmt("DELETE", "personal/instance", instance(U))

# ---------- C11: the overhead in a ResourceQuota ----------
quota = {"apiVersion": "v1", "kind": "ResourceQuota", "metadata": {"name": "warren-check-quota", "namespace": SBX},
         "spec": {"hard": {"requests.memory": "1Ti"}}}
Q = "kata-q"




def memory_sum():
    """The memory requests and the memory overheads of the pods of the
    namespace that a ResourceQuota counts."""
    total = decimal.Decimal(0)
    for x in items("pods", SBX):
        if x["status"].get("phase") in ("Succeeded", "Failed") or "deletionTimestamp" in x["metadata"]:
            continue
        spec = x["spec"]
        req = lambda c: quantity(((c.get("resources") or {}).get("requests") or {}).get("memory")) or 0
        main = sum((req(c) for c in spec.get("containers") or []), decimal.Decimal(0))
        init = max([req(c) for c in spec.get("initContainers") or []] or [0])
        total += max(main, init) + (quantity((spec.get("overhead") or {}).get("memory")) or 0)
    return total


seen = [None, None]
def quota_ok():
    r = kube("-n", SBX, "get", "resourcequota", "warren-check-quota", "-o", "json")
    used = quantity(((json.loads(r.stdout).get("status") or {}).get("used") or {}).get("requests.memory")) if r.returncode == 0 else None
    seen[:] = [used, memory_sum()]
    return used is not None and used == seen[1]


# The quota must go away also after an error or an interrupt: with it,
# Kubernetes refuses each pod with no memory request in the namespace.
kubectl("apply", "-f", "-", stdin=json.dumps(quota))
try:
    s, out = execute("echo quota", Q, MEM)
    check("C11 the ResourceQuota counts the memory requests and the memory overheads of the pods", s == 200 and wait(quota_ok, 60, 3), (s, str(seen[0]), str(seen[1])))
finally:
    kubectl("-n", SBX, "delete", "resourcequota", "warren-check-quota", "--ignore-not-found", "--wait=true")

# ---------- C12: the memory limit ----------
M = "kata-m"
s, out = execute("echo memory", M, MEM)
before = (one_pod(M, MEM) or {"metadata": {}})["metadata"].get("uid")
execute("python3 -c \"b=bytearray(768*1024*1024)\nfor i in range(0,len(b),4096): b[i]=1\nprint('wrote')\" 2>&1; echo status=$?", M, MEM, tries=1)
t0 = time.time()
ok = [0, ""]
def echo_ok():
    st, o = execute("echo ok", M, MEM, tries=1, timeout=30)
    ok[:] = [st, o]
    return st == 200 and "ok" in o
c12 = wait(echo_ok, 60, 2)
after = (one_pod(M, MEM) or {"metadata": {}})["metadata"].get("uid")
info("C12 the memory limit", f"the reply came after {time.time() - t0:.1f} s; the pod is the same pod: {before is not None and before == after}")
check("C12 after a process wrote to 768 MiB of memory, the command echo ok gets the status 200 in 60 seconds or less", s == 200 and c12, (s, ok[0], ok[1][:100]))

# ---------- C6: annotations cannot change the microVM (S3) ----------
def c6_pod(name, annotations):
    return {"apiVersion": "v1", "kind": "Pod", "metadata": {"name": name, "namespace": SBX, "annotations": annotations},
            "spec": {"runtimeClassName": RUNTIME_CLASS, "automountServiceAccountToken": False, "securityContext": RESTRICTED_POD,
                     "containers": [{"name": "c", "image": IMG, "command": ["sleep", "100000"], "securityContext": RESTRICTED_CONTAINER,
                                     "resources": {"requests": {"cpu": "100m", "memory": "512Mi"}, "limits": {"cpu": "1", "memory": "512Mi"}}}]}}


C6 = {"warren-check-c6-plain": {},
      "warren-check-c6-memory": {"io.katacontainers.config.hypervisor.default_memory": "4096"},
      "warren-check-c6-seccomp": {"io.katacontainers.config.runtime.disable_guest_seccomp": "true"}}
kubectl("apply", "-f", "-", stdin=json.dumps({"apiVersion": "v1", "kind": "List", "items": [c6_pod(n, a) for n, a in C6.items()]}))
ready = {n: kube("-n", SBX, "wait", "--for=condition=Ready", "pod/" + n, f"--timeout={int(seconds(120))}s").returncode == 0 for n in C6}


def read(name, path):
    return kubectl("-n", SBX, "exec", name, "--", "cat", path) if ready[name] else ""


def mem_total(text):
    m = re.search(r"^MemTotal:\s+(\d+) kB", text, re.M)
    return int(m.group(1)) * 1024 if m else None


plain, memory = mem_total(read("warren-check-c6-plain", "/proc/meminfo")), mem_total(read("warren-check-c6-memory", "/proc/meminfo"))
status = read("warren-check-c6-seccomp", "/proc/self/status")
check("C6 the pod with no annotation starts", ready["warren-check-c6-plain"] and plain is not None, plain)
check("C6 the annotation default_memory does not change the memory of the microVM",
      not ready["warren-check-c6-memory"] or (plain is not None and memory is not None and abs(memory - plain) < 64 * MIB),
      (ready["warren-check-c6-memory"], plain, memory))
check("C6 the pod with the annotation disable_guest_seccomp starts and has a seccomp filter", ready["warren-check-c6-seccomp"] and re.search(r"^Seccomp:\s+2$", status, re.M) is not None,
      (ready["warren-check-c6-seccomp"], [l for l in status.splitlines() if l.startswith("Seccomp")]))
kubectl("-n", SBX, "delete", "pod", *C6, "--wait=false")

# ---------- C1: the class of the pods, and the network test of the class ----------
# The waits of C6 can be longer than the idle timeout of the base values.
# This request makes sure that one sandbox operates.
execute("echo c1", M, MEM)
pods = sandbox_pods()
check("C1 each sandbox pod has the runtime class of the run", bool(pods) and all(x["spec"].get("runtimeClassName") == RUNTIME_CLASS for x in pods),
      sorted({str(x["spec"].get("runtimeClassName")) for x in pods}))
proven = [r for r in common.records("the cluster applies network policies") if r.get("runtime_class") == RUNTIME_CLASS]
check("C1 the log has the record of the network test for the runtime class", bool(proven))

# ---------- C5: ephemeral storage with a small size (S2, O4) ----------
S, SMALL = "kata-s", "kata-small"
s, out = execute("echo small", S, SMALL)
small = (one_pod(S, SMALL) or {"metadata": {}})["metadata"]
first = small.get("uid")
check("C5 the sandbox of kata-small starts", s == 200 and first is not None, (s, out[:200]))
minutes = 30 * common.TIME_FACTOR
print(f"INFO wait {minutes:.0f} minutes for row C5, with one request each 30 seconds and no data", flush=True)
end = time.time() + minutes * 60
statuses = []
while time.time() < end:
    statuses.append(common.call("GET", "/files/cwd", user=S, template=SMALL, timeout=25)[0])
    time.sleep(30)
same = (one_pod(S, SMALL) or {"metadata": {}})["metadata"].get("uid")
check(f"C5 after {minutes:.0f} minutes with no data, the pod has the same UID", first is not None and same == first, (first, same, sorted(set(statuses))))
s, out = execute(f"dd if=/dev/zero of={HOME}/fill bs=1M count=128 2>&1; echo done", S, SMALL, tries=1)


evicted = []
def gone():
    for x in items("pods", SBX):
        if x["metadata"].get("uid") == first and x["status"].get("reason") == "Evicted":
            evicted.append(True)
        if x["metadata"].get("uid") == first and "deletionTimestamp" not in x["metadata"] and x["status"].get("phase") not in ("Failed", "Succeeded"):
            return False
    return True


t0 = time.time()
c5 = wait(gone, 300, 5)
info("C5 the time from the write of 128 MiB to the stop of the pod", f"{time.time() - t0:.0f} s" if c5 else "the pod did not stop")
check("C5 after a write of 128 MiB to the home directory of 64Mi, the pod is gone in 5 minutes or less", first is not None and c5, (s, out[-200:]))


def stops():
    """The reasons of the stops of this sandbox in the log of warren."""
    return [r.get("reason") for r in common.records("sandbox deleted") if r.get("sandbox") == small.get("name")]


# The program can miss the status Evicted: warren deletes a pod that failed.
# The audit record of that stop then gives the reason failed.
check("C5 the cause of the stop is the size limit: Kubernetes stopped the pod, and not warren", first is not None and c5 and (bool(evicted) or wait(lambda: "failed" in stops(), 60)), (bool(evicted), stops()))

common.finish()
