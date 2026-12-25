# The constants and the functions of the cluster check programs
# (docs/specs/07-kata-microvm.md, section 6.2.1). run.sh gives the
# variables of the run. Do not start this file as a check: run.sh also uses
# it as a helper (refer to the end of the file).
#
# Two modes:
# - kind: the kind cluster of setup.sh. kubectl runs in the node container,
#   and the programs connect to the node ports of nodeport.yaml.
# - cluster: a cluster that exists. kubectl runs on the computer of the
#   operator with --context, and the programs connect through a port forward
#   on the loopback address (rule M7).
#
# This file has no value of a cluster. A value of a cluster comes only from
# the variables of run.sh.
import atexit, hashlib, ipaddress, json, os, re, shlex, socket, subprocess, sys, time, urllib.error, urllib.parse, urllib.request

HERE = os.path.dirname(os.path.abspath(__file__))
P = "warren.coderpunch.io/"
# The label of the namespaces of a run in the cluster mode (rule M3).
RUN_LABEL = P + "check-run"
IMG = "ghcr.io/open-webui/open-terminal:0.18.1-openshift"
KIND_NODE = "warren-dev-control-plane"
# The two "public" addresses of the kind mode, on the node, with the port of
# the pod onnode of isolation.py (specification 02, section 7.3).
KIND_PUBLIC_OK = ("203.0.113.10", 18080)
KIND_PUBLIC_BLOCKED = ("203.0.113.20", 18080)
# The key of key.yaml. Only the kind mode uses it, and only when run.sh
# gives no key.
KIND_KEY = "connection-key-0123456789abcdef0123456789"
# The marker of isolation.py: the checks put their policies before it.
MARKER = "  - id: tuned\n"


def _env(name, default=""):
    return os.environ.get(name, "") or default


def parse_address(text):
    """The host and the port of "192.0.2.10:443" or "[2001:db8::10]:443"."""
    if text.startswith("["):
        host, sep, port = text[1:].partition("]:")
        if not sep:
            raise ValueError(f"{text!r} is not [address]:port")
        if ipaddress.ip_address(host).version != 6:
            raise ValueError(f"{text!r}: an address in square brackets must be IPv6")
    else:
        host, sep, port = text.rpartition(":")
        if not sep or ipaddress.ip_address(host).version != 4:
            raise ValueError(f"{text!r} is not address:port. An IPv6 address is in square brackets")
    if not port.isdigit() or not 0 < int(port) < 65536:
        raise ValueError(f"{text!r} has no valid TCP port")
    return host, int(port)


def family(address):
    """IPv6 or IPv4: the address family of an address."""
    return "IPv6" if ":" in address else "IPv4"


def by_family(addresses):
    """The addresses in groups by address family, IPv4 first."""
    out = {}
    for a in addresses:
        out.setdefault(family(a), []).append(a)
    return dict(sorted(out.items()))


MODE = _env("CHECK_MODE", "kind")
if MODE not in ("kind", "cluster"):
    sys.exit(f"CHECK_MODE must be kind or cluster, not {MODE!r}")
CLUSTER = MODE == "cluster"
KUBECTL = shlex.split(_env("KUBECTL", f"docker exec -i {KIND_NODE} kubectl"))
SYS = _env("WARREN_NAMESPACE", "warren-system")
SBX = _env("SANDBOX_NAMESPACE", "warren-sandboxes")
TGT = _env("TARGET_NAMESPACE", "wtarget")
POLICY_FILE = _env("POLICY_FILE", os.path.join(HERE, "policies.yaml"))
RUNTIME_CLASS = _env("RUNTIME_CLASS")
KEY = _env("WARREN_KEY", "" if CLUSTER else KIND_KEY)
try:
    TIME_FACTOR = float(_env("TIME_FACTOR", "1"))
except ValueError:
    sys.exit("TIME_FACTOR must be a number")
if not TIME_FACTOR > 0:
    sys.exit("TIME_FACTOR must be more than 0")

# The helper of run.sh (the end of this file) needs no address of warren,
# and it reports a wrong input itself.
_helper = __name__ == "__main__"


def _public(name):
    """The public address of a variable, or None. Only the cluster mode
    reads the variables."""
    if not _env(name):
        return None
    try:
        return parse_address(_env(name))
    except ValueError as e:
        if _helper:
            return None
        sys.exit(f"{name}: {e}")


if CLUSTER:
    PUBLIC_OK, PUBLIC_BLOCKED = _public("PUBLIC_OK_ADDRESS"), _public("PUBLIC_BLOCKED_ADDRESS")
else:
    PUBLIC_OK, PUBLIC_BLOCKED = KIND_PUBLIC_OK, KIND_PUBLIC_BLOCKED


def _kind_url(port):
    """The address of the kind node with a node port. Only for a program
    that run.sh did not start: run.sh gives WARREN_URL and WARREN_ADMIN_URL."""
    node = subprocess.run(["docker", "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", KIND_NODE],
                          capture_output=True, text=True, stdin=subprocess.DEVNULL).stdout.strip()
    return f"http://{node}:{port}"


W =_env("WARREN_URL") or ("" if CLUSTER or _helper else _kind_url(30080))
ADMIN = _env("WARREN_ADMIN_URL") or ("" if CLUSTER or _helper else _kind_url(30090))
if CLUSTER and not _helper and not (W and ADMIN and KEY):
    sys.exit("the cluster mode needs WARREN_URL, WARREN_ADMIN_URL, and WARREN_KEY. Start the checks with run.sh.")

fails = []
opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))


def seconds(n):
    """A wait time of n seconds, multiplied by TIME_FACTOR."""
    return n * TIME_FACTOR


# ---------- output lines ----------
def check(name, cond, extra=""):
    print(("PASS " if cond else "FAIL ") + name + (" " + str(extra)[:300] if (not cond or extra) else ""), flush=True)
    if not cond:
        fails.append(name)
    return cond


def skip(name, cause):
    """The program did not do the check. A SKIP line is not a proof."""
    print(f"SKIP {name}: {cause}", flush=True)


def info(name, fact):
    """A recorded fact. It is not a failure."""
    print(f"INFO {name}: {fact}", flush=True)


def finish():
    print("FAILED:", fails if fails else "none", flush=True)
    sys.exit(1 if fails else 0)


def wait(cond, seconds=60, step=2):
    """Call cond until it is true. The time is multiplied by TIME_FACTOR."""
    end = time.time() + seconds * TIME_FACTOR
    while time.time() < end:
        if cond():
            return True
        time.sleep(step)
    return False


# ---------- kubectl ----------
def kube(*args, stdin=None):
    """One kubectl command. The result is the CompletedProcess."""
    return subprocess.run(KUBECTL + list(args), capture_output=True, text=True, input=stdin,
                          stdin=None if stdin is not None else subprocess.DEVNULL)


def kubectl(*args, stdin=None):
    """One kubectl command. The result is the output, and the error output
    when the command fails."""
    r = kube(*args, stdin=stdin)
    return r.stdout + (r.stderr if r.returncode else "")


def items(kind, ns=SBX, *args):
    return json.loads(kubectl("-n", ns, "get", kind, *args, "-o", "json"))["items"]


def guard(ns):
    """Rule M5: in the cluster mode, stop if the namespace does not have
    the label of the run."""
    if not CLUSTER:
        return
    r = kube("get", "namespace", ns, "-o", "json")
    try:
        labels = json.loads(r.stdout)["metadata"].get("labels") or {}
    except (ValueError, KeyError):
        labels = {}
    if not labels.get(RUN_LABEL):
        print(f"FAIL the namespace {ns} does not have the label {RUN_LABEL}. The program deletes nothing in it.", flush=True)
        sys.exit(1)


def delete_all(kinds, ns=SBX, *args):
    """kubectl delete <kinds> --all in one namespace of the run (rule M5)."""
    guard(ns)
    return kubectl("-n", ns, "delete", kinds, "--all", *args)


def policies_text():
    """The policy file in the ConfigMap warren-test-policies."""
    return json.loads(kubectl("-n", SYS, "get", "cm", "warren-test-policies", "-o", "json"))["data"]["policies.yaml"]


def patch_policies(text):
    return kubectl("-n", SYS, "patch", "cm", "warren-test-policies", "--type=merge", "-p", json.dumps({"data": {"policies.yaml": text}}))


def apply_policies(text):
    cm = {"apiVersion": "v1", "kind": "ConfigMap", "metadata": {"name": "warren-test-policies", "namespace": SYS}, "data": {"policies.yaml": text}}
    return kubectl("apply", "-f", "-", stdin=json.dumps(cm))


def run_policy_file():
    """The policy file of the run (POLICY_FILE)."""
    with open(POLICY_FILE) as f:
        return f.read()


def insert_policies(text, extra):
    """Put the policies of extra before the marker of isolation.py."""
    assert text.count(MARKER) == 1, text[:400]
    return text.replace(MARKER, extra + MARKER)


def warren_pods():
    """The warren pods that are not in deletion, the newest last."""
    p = [x for x in items("pods", SYS, "-l", "app.kubernetes.io/name=warren,app.kubernetes.io/instance=warren") if "deletionTimestamp" not in x["metadata"]]
    p.sort(key=lambda x: x["metadata"]["creationTimestamp"])
    return p


def warren_pod():
    """The name of the newest warren pod that is not in deletion."""
    p = warren_pods()
    return p[-1]["metadata"]["name"] if p else ""


def read_log(target):
    """The log of a warren pod. A failure of kubectl is an error, not an
    empty log: with an empty log, a check that permits no record passes."""
    for attempt in range(3):
        if attempt:
            time.sleep(2)
        r = kube("-n", SYS, "logs", target)
        if r.returncode == 0:
            return r.stdout
    raise RuntimeError(f"kubectl logs {target}: {r.stderr.strip()[:200]}")


def log():
    """The log of warren."""
    return read_log("deploy/warren")


def records(msg=None):
    """The JSON records of the log of the newest warren pod."""
    out = []
    for line in read_log(warren_pod()).splitlines():
        try:
            r = json.loads(line)
        except ValueError:
            continue
        if isinstance(r, dict) and (msg is None or r.get("msg") == msg):
            out.append(r)
    return out


# ---------- the port forward of the cluster mode (rule M7) ----------
_forward = None


def _port(url):
    return urllib.parse.urlsplit(url).port


def _listens(port):
    try:
        with socket.create_connection(("127.0.0.1", port), timeout=1):
            return True
    except OSError:
        return False


def stop_forward():
    global _forward
    if _forward is not None and _forward.poll() is None:
        _forward.terminate()
        try:
            _forward.wait(10)
        except subprocess.TimeoutExpired:
            _forward.kill()
    _forward = None


atexit.register(stop_forward)


def start_forward():
    """Start kubectl port-forward to the newest warren pod, with the two
    local ports of WARREN_URL and WARREN_ADMIN_URL. Only in the cluster mode."""
    global _forward
    if not CLUSTER:
        return True
    stop_forward()
    pod = warren_pod()
    if not pod:
        return False
    ports = [_port(W), _port(ADMIN)]
    _forward = subprocess.Popen(KUBECTL + ["-n", SYS, "port-forward", "--address", "127.0.0.1", "pod/" + pod, f"{ports[0]}:8080", f"{ports[1]}:9090"],
                                stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    end = time.time() + 30
    while time.time() < end and _forward.poll() is None:
        if all(_listens(p) for p in ports):
            return True
        time.sleep(0.5)
    return False


def ensure_forward():
    """A port forward ends when its pod stops. Start a new one when the
    command ended."""
    if CLUSTER and (_forward is None or _forward.poll() is not None):
        start_forward()


def ws_url(path):
    """The WebSocket address of a path on the port for Open WebUI."""
    ensure_forward()
    return re.sub(r"^http", "ws", W) + path


# ---------- warren ----------
def call(method, path, user=None, body=None, template=None, chat=None, session=None, timeout=70, key=None, base=None, headers=None, raw=None):
    """One HTTP request to warren. The result is the status, the headers,
    and the body. The status is 0 when no reply came. key=None gives the key
    of the run; key="" gives no key."""
    ensure_forward()
    h = dict(headers or {})
    key = KEY if key is None else key
    if key:
        h["Authorization"] = "Bearer " + key
    if user:
        h["X-User-Id"] = user
        h["X-Terminal-Template-Id"] = template or ""
        h["X-Session-Id"] = session or chat or "chat-1"
        if chat:
            h["X-Terminal-Chat-Id"] = chat
    data = raw
    if body is not None:
        h["Content-Type"] = "application/json"
        data = json.dumps(body).encode()
    req = urllib.request.Request((base or W) + path, data=data, method=method, headers=h)
    try:
        r = opener.open(req, timeout=timeout)
        return r.status, dict(r.headers), r.read()
    except urllib.error.HTTPError as e:
        return e.code, dict(e.headers), e.read()
    except Exception as e:
        return 0, {}, str(e).encode()


def execute(cmd, user, template, chat=None, tries=4, timeout=70):
    """Run one command with POST /execute. Try again after 503. The result is
    the status and the output of the command, or the start of the body."""
    for _ in range(tries):
        s, _, b = call("POST", "/execute?wait=28", user=user, template=template, chat=chat, body={"command": cmd}, timeout=timeout)
        if s not in (503, 0):
            break
        time.sleep(3)
    if s != 200:
        return s, b.decode(errors="replace")[:300]
    try:
        return s, "".join(o.get("data", "") for o in json.loads(b).get("output", []))
    except (ValueError, AttributeError):
        return 0, b.decode(errors="replace")[:300]


# A command for a sandbox. It prints "digests:" and the SHA-256 digest of
# each value of the environment of the sandbox, and of each part of such a
# value with 16 characters or more. The key of the run does not go into the
# sandbox (rule M6): key_in_digests compares the digests. A value that is
# not UTF-8 gets the digest of its bytes, and does not stop the command.
ENV_DIGESTS = ("python3 -c \"import os,re,hashlib;print('digests:',*sorted({hashlib.sha256(t.encode(errors='surrogateescape')).hexdigest() "
               "for v in os.environ.values() for t in [v]+re.findall('[0-9A-Za-z_-]{16,}',v)}))\"")


def key_in_digests(text):
    """None when the text has no result line of ENV_DIGESTS. Else True when
    the environment of the sandbox has the key of the run. Only a full result
    line counts: the text of an error (for example a traceback that shows the
    command) is not a result."""
    m = re.search(r"^digests:((?: [0-9a-f]{64})+)\s*$", text, re.M)
    if not m:
        return None
    return hashlib.sha256(KEY.encode()).hexdigest() in m.group(1).split()


def node_kernel(name):
    """status.nodeInfo.kernelVersion of a Node, or an empty text."""
    r = kube("get", "node", name, "-o", "json")
    try:
        return json.loads(r.stdout)["status"]["nodeInfo"]["kernelVersion"]
    except (ValueError, KeyError, TypeError):
        return ""


def rollout_restart():
    return kubectl("-n", SYS, "rollout", "restart", "deploy/warren")


def warren_ready(n=240):
    """Wait for the rollout of warren. In the cluster mode, start a new port
    forward to the new pod."""
    ok = kube("-n", SYS, "rollout", "status", "deploy/warren", f"--timeout={int(seconds(n))}s").returncode == 0
    if ok and CLUSTER:
        ok = start_forward()
    return ok


def restart_warren():
    """Start warren again and wait for the rollout. The programs call it in
    place of their kubectl rollout commands."""
    rollout_restart()
    ok = warren_ready()
    time.sleep(5)
    return ok


# ---------- the helper of run.sh ----------
DNS_LABEL = re.compile(r"^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$")


def _items_list(text):
    return [x.strip() for x in text.split(",") if x.strip()]


def _networks(text):
    return [ipaddress.ip_network(x, strict=False) for x in _items_list(text)]


def _cidr(host):
    return f"{host}/{128 if family(host) == 'IPv6' else 32}"


def _helper_inputs():
    """Examine the variables of run.sh. Print each problem."""
    problems = []
    for name in ("RUNTIME_CLASS", "STORAGE_CLASS"):
        v = _env(name)
        if v and (len(v) > 253 or not DNS_LABEL.match(v)):
            problems.append(f"{name} is not the name of a Kubernetes object")
    for v in _items_list(_env("ACCEPTED_NETWORK_POLICIES")):
        if len(v) > 253 or not DNS_LABEL.match(v):
            problems.append("ACCEPTED_NETWORK_POLICIES has a name that is not the name of a Kubernetes object")
    try:
        blocked = _networks(_env("EGRESS_BLOCKED_CIDRS"))
    except ValueError as e:
        problems.append(f"EGRESS_BLOCKED_CIDRS: {e}")
        blocked = []
    if CLUSTER:
        if not _env("WARREN_IMAGE"):
            problems.append("the cluster mode needs WARREN_IMAGE: an image that the nodes can pull with no pull secret")
        else:
            try:
                _image(_env("WARREN_IMAGE"))
            except ValueError as e:
                problems.append(f"WARREN_IMAGE: {e}")
        for name in ("PUBLIC_OK_ADDRESS", "PUBLIC_BLOCKED_ADDRESS"):
            if _env(name):
                try:
                    parse_address(_env(name))
                except ValueError as e:
                    problems.append(f"{name}: {e}")
        if PUBLIC_OK and any(ipaddress.ip_address(PUBLIC_OK[0]) in n for n in blocked):
            problems.append("the address of PUBLIC_OK_ADDRESS is in a network of EGRESS_BLOCKED_CIDRS")
    for p in problems:
        print(p)
    return 1 if problems else 0


def _image(ref):
    """The values image.repository, image.tag, and image.digest of an image
    reference."""
    if any(c.isspace() for c in ref):
        raise ValueError("the reference has a space")
    rest, _, digest = ref.partition("@")
    if digest and not re.fullmatch(r"sha256:[0-9a-f]{64}", digest):
        raise ValueError("the digest must be sha256: and 64 hexadecimal characters")
    repo, tag = rest, ""
    last = rest.rsplit("/", 1)[-1]
    if ":" in last:
        repo, tag = rest.rsplit(":", 1)
    if not repo or (not tag and not digest):
        raise ValueError("give a tag or a digest, for example registry.example/warren:1.0")
    return {"repository": repo, "tag": "" if digest else tag, "digest": digest}


def _helper_values(check, dst):
    """Write the values of the run that are lists or the image, as JSON."""
    blocked = [str(n) for n in _networks(_env("EGRESS_BLOCKED_CIDRS"))]
    if check == "isolation":
        # Rule of section 6.2.1: the address of PUBLIC_BLOCKED for the check
        # isolation. In the kind mode, the constant of specification 02.
        if PUBLIC_BLOCKED:
            blocked.append(_cidr(PUBLIC_BLOCKED[0]))
    values = {}
    network = {}
    if blocked:
        network["egressBlockedCIDRs"] = blocked
    accepted = _items_list(_env("ACCEPTED_NETWORK_POLICIES"))
    if accepted:
        network["acceptedNetworkPolicies"] = accepted
    if network:
        values["network"] = network
    if CLUSTER:
        values["image"] = _image(_env("WARREN_IMAGE"))
    with open(dst, "w") as f:
        json.dump(values, f)
    return 0


def _helper_policy_file(src, dst):
    """Write the policy file of the run: policies.yaml with new lines after
    the line "defaults:" (section 6.2.1)."""
    with open(src) as f:
        lines = f.read().splitlines(keepends=True)
    if lines.count("defaults:\n") != 1:
        print(f"{src} must have exactly one line \"defaults:\"")
        return 1
    at = lines.index("defaults:\n")
    keys = set()
    for line in lines[at + 1:]:
        if line.strip() and not line.startswith(" "):
            break
        m = re.match(r"^  ([A-Za-z]+):", line)
        if m:
            keys.add(m.group(1))
    new = []
    if RUNTIME_CLASS:
        new.append(f"  runtimeClassName: {RUNTIME_CLASS}\n")
        # The policy rule of section 5.5: the memory request is the memory
        # limit (2Gi, the default limit). The policy tuned has its own request.
        new.append("  resources: {requests: {memory: 2Gi}}\n")
    if _env("STORAGE_CLASS"):
        new.append(f"  storage: {{storageClassName: {_env('STORAGE_CLASS')}}}\n")
    clash = sorted(keys & {re.match(r"^  ([A-Za-z]+):", n).group(1) for n in new})
    if clash:
        print(f"defaults in {src} already has the keys {clash}")
        return 1
    with open(dst, "w") as f:
        f.write("".join(lines[:at + 1] + new + lines[at + 1:]))
    return 0


def _helper_ports():
    """Two free local TCP ports."""
    socks = [socket.socket() for _ in range(2)]
    for s in socks:
        s.bind(("127.0.0.1", 0))
    print(" ".join(str(s.getsockname()[1]) for s in socks))
    for s in socks:
        s.close()
    return 0


def _helper_storage_class():
    """Rule M11: the storage class of the run has the reclaim policy Delete."""
    classes = json.loads(kubectl("get", "storageclass", "-o", "json") or "{}").get("items") or []
    name = _env("STORAGE_CLASS")
    if name:
        found = [c for c in classes if c["metadata"]["name"] == name]
    else:
        found = [c for c in classes if (c["metadata"].get("annotations") or {}).get("storageclass.kubernetes.io/is-default-class") == "true"]
    if len(found) != 1:
        print(f"no single storage class for the run: {name or 'the cluster has no default class'}. Set STORAGE_CLASS.")
        return 1
    policy = found[0].get("reclaimPolicy", "Delete")
    if policy != "Delete":
        print(f"the storage class {found[0]['metadata']['name']} has the reclaim policy {policy}, not Delete")
        return 1
    return 0


def _helper_volumes(ns):
    """Rule M13: the PersistentVolumes whose claim was in the namespace.
    The exit code is 0 when there is none, 1 when some remain, and 2 when
    kubectl cannot list them. A list that is not possible is not a proof."""
    r = kube("get", "pv", "-o", "json")
    try:
        if r.returncode != 0:
            raise ValueError(r.stderr.strip())
        pvs = json.loads(r.stdout or "{}").get("items") or []
    except (ValueError, AttributeError) as e:
        print("cannot list the PersistentVolumes: " + ADDRESS.sub("<address>", str(e))[:200])
        return 2
    left = [x["metadata"]["name"] for x in pvs if (x["spec"].get("claimRef") or {}).get("namespace") == ns]
    if left:
        print(" ".join(left))
        return 1
    return 0


ADDRESS = re.compile(r"\b(?:\d{1,3}\.){3}\d{1,3}(?:/\d+)?\b|\[?\b(?:[0-9A-Fa-f]{0,4}:){2,7}[0-9A-Fa-f]{0,4}\b\]?(?:/\d+)?")
ROWS = ["C%d" % n for n in range(1, 19)] + ["I%d" % n for n in range(1, 7)]


def _run_line(out):
    """The values of the first line of an .out file: RUN time=... mode=...
    id=... commit=... runtime_class=... (run.sh writes it)."""
    words = out[0].split() if out else []
    return dict(w.split("=", 1) for w in words[1:] if "=" in w) if words[:1] == ["RUN"] else {}


def _helper_record(*names):
    """Print the form of the record of section 6.3, with the results of the
    .out files of the checks. The text has no address: the helper replaces
    each address with <address>. Give the result to the person who makes
    the record. The person adds the facts of the cluster and the results of
    the inspections. The helper does not use a file that is not a result of
    the cluster mode with a runtime class, or that has a different commit or
    runtime class than the newest file."""
    names = names or ("isolation", "storage", "lifecycle", "kata", "templates")
    lines, runs, refused = {}, {}, {}
    for name in names:
        try:
            with open(os.path.join(HERE, name + ".out")) as f:
                lines[name] = f.read().splitlines()
        except OSError:
            lines[name] = None
            continue
        run = _run_line(lines[name])
        if run.get("mode") != "cluster":
            refused[name] = "not used: the file is not a result of the cluster mode"
        elif run.get("runtime_class", "-") == "-":
            refused[name] = "not used: the run had no runtime class"
        else:
            runs[name] = run
    newest = max(runs.values(), key=lambda r: r.get("time", ""), default={})
    for name, run in list(runs.items()):
        for key in ("commit", "runtime_class"):
            if run.get(key) != newest.get(key):
                refused[name] = f"not used: the {key.replace('_', ' ')} is different from the newest file"
                runs.pop(name, None)
    for name in refused:
        lines[name] = None
    commit = newest.get("commit", "-")
    clean = lambda line: ADDRESS.sub("<address>", line.rstrip())[:300]
    print("# Record of the cluster checks with Kata\n")
    print(f"- Date: {time.strftime('%Y-%m-%d', time.gmtime())}")
    print(f"- Commit of warren: {commit if commit != '-' else '(not known)'}")
    for item in ("Kata release of the nodes", "Hypervisor", "Name of the runtime class", "Kubernetes version",
                 "Network plugin", "Storage system", "overhead.podFixed", "overhead_memory", "overhead_vcpus"):
        print(f"- {item}: (fill in)")
    print("\n## Checks\n")
    print("| Check | PASS | FAIL | SKIP |\n|---|---|---|---|")
    for name in names:
        out = lines[name]
        if out is None:
            print(f"| {name} | ({refused.get(name, 'no file')}) | | |")
        elif not any(l.startswith("FAILED: ") for l in out):
            # Each check program prints this line at its end.
            print(f"| {name} | (not complete: the program stopped before its end) | | |")
        else:
            print(f"| {name} | {sum(l.startswith('PASS ') for l in out)} | {sum(l.startswith('FAIL ') for l in out)} | {sum(l.startswith('SKIP ') for l in out)} |")
    ids = {name: run.get("id") for name, run in runs.items()}
    if len(set(ids.values())) > 1:
        print("\nThe files are from different runs: " + ", ".join(f"{name} {i}" for name, i in ids.items()))
    print("\n## SKIP lines\n")
    for name, out in lines.items():
        for line in out or []:
            if line.startswith("SKIP "):
                print(f"- {name}: {clean(line)}")
    print("\n## INFO facts\n")
    for name, out in lines.items():
        for line in out or []:
            if line.startswith("INFO ") and ": " in line:
                print(f"- {name}: {clean(line)}")
    print("\n## Rows C1 to C18 and inspections I1 to I6\n")
    print("| Row | Result |\n|---|---|")
    for row in ROWS:
        print(f"| {row} | (fill in) |")
    return 0


def _helper_guard(ns):
    """Rule M5 for run.sh: exit with 1 when the namespace does not have the
    label of the run. Only the cluster mode examines it."""
    guard(ns)
    return 0


if __name__ == "__main__":
    cmd, args = (sys.argv[1], sys.argv[2:]) if len(sys.argv) > 1 else ("", [])
    helpers = {"inputs": _helper_inputs, "values": _helper_values, "policy-file": _helper_policy_file,
               "ports": _helper_ports, "storage-class": _helper_storage_class, "volumes": _helper_volumes,
               "record": _helper_record, "guard": _helper_guard}
    if cmd not in helpers:
        sys.exit("use: common.py " + "|".join(helpers) + " [arguments]")
    sys.exit(helpers[cmd](*args))
