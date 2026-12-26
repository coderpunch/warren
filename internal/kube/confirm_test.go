package kube

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	typedcorev1 "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"

	"github.com/coderpunch/warren/internal/backend"
	"github.com/coderpunch/warren/internal/kubetest"
	"github.com/coderpunch/warren/internal/policy"
)

// These tests are for the requests while the pod watch does not operate
// (docs/protocol.md, section 9.5, decision 8).

// outage controls the pod watch and the direct reads of one manager. The first
// manager of the environment has its own watch, which always operates.
//
// The simulated cluster of client-go gives a new watch only the events after
// its start. This type keeps the events: a new watch first gets the events
// that the previous one did not give, as from the API server of Kubernetes.
type outage struct {
	e *testEnv
	m *Manager
	// pods gives each change of a pod a higher resource version, as the API
	// server does.
	pods *kubetest.Strict

	mu     sync.Mutex
	events []watch.Event
	sent   int
	// behind is true while the instance of the API server that has the watch
	// is behind. It gives only the first limit events.
	behind bool
	limit  int
	// conn is the open watch. down is true while the API server refuses each
	// new watch. silent is true while the open watch gives nothing.
	conn         *watch.RaceFreeFakeWatcher
	down, silent bool
	// answer replaces the answer of the API server to a direct read, if it
	// returns an error. late, if not nil, runs after the API server read the
	// pod, and before its answer gets to warren. reads is the number of direct
	// reads.
	answer func(ctx context.Context) error
	late   func()
	reads  int
}

func newOutage(e *testEnv, cfg Config) *outage {
	e.t.Helper()
	o := &outage{e: e, pods: kubetest.NewStrict(e.client, podResource, kubetest.Options{Versions: &e.version, Now: e.clock.Now})}
	e.strictPodPatches()
	in, err := e.client.Tracker().Watch(podResource, testNamespace)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(in.Stop)
	go func() {
		for ev := range in.ResultChan() {
			o.mu.Lock()
			o.events = append(o.events, ev)
			o.sendLocked()
			o.mu.Unlock()
		}
	}()
	e.client.PrependWatchReactor("pods", func(k8stesting.Action) (bool, watch.Interface, error) {
		o.mu.Lock()
		defer o.mu.Unlock()
		if o.down {
			return true, nil, refused()
		}
		if o.conn != nil {
			// The manager ended the previous watch. The new watch gives the
			// events that the manager did not take.
			o.conn.Stop()
			for range o.conn.ResultChan() {
				o.sent--
			}
		}
		o.conn, o.silent = watch.NewRaceFreeFake(), false
		o.sendLocked()
		return true, o.conn, nil
	})
	cfg.ConfirmClient = readClient{cfg.Client, o}
	o.m = e.newManager(cfg)
	return o
}

func (o *outage) sendLocked() {
	if o.conn == nil || o.silent || o.conn.IsStopped() {
		return
	}
	for ; o.sent < len(o.events) && (!o.behind || o.sent < o.limit); o.sent++ {
		o.conn.Action(o.events[o.sent].Type, o.events[o.sent].Object)
	}
}

// endBehind ends the outage with an instance of the API server that is behind:
// it gives only the first n changes of the outage. The function waits until
// the pod of the cache has a state. The pod is nil if there is none.
func (o *outage) endBehind(n int, name string, state func(*corev1.Pod) bool) {
	o.e.t.Helper()
	o.mu.Lock()
	o.behind, o.limit = true, o.sent+n
	o.mu.Unlock()
	o.end()
	waitFor(o.e.t, "first changes after the outage", func() bool { return state(o.m.pod(name)) })
}

// give gives the next n changes to the open watch of an instance that is behind.
func (o *outage) give(n int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.limit += n
	o.sendLocked()
}

// catchUp gives all other changes to the open watch.
func (o *outage) catchUp() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.behind = false
	o.sendLocked()
}

// begin closes the pod watch of the manager and refuses each new one.
func (o *outage) begin() {
	o.e.t.Helper()
	o.mu.Lock()
	o.down = true
	o.conn.Stop()
	o.conn = nil
	o.mu.Unlock()
	waitFor(o.e.t, "end of the pod watch", func() bool { return !o.m.podWatch.fresh() })
}

// end permits the next pod watch, and waits until the cache is fresh. The
// informer waits up to some seconds before its next attempt.
func (o *outage) end() {
	o.e.t.Helper()
	o.mu.Lock()
	o.down = false
	o.mu.Unlock()
	for deadline := time.Now().Add(20 * time.Second); !o.m.podWatch.fresh(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			o.e.t.Fatal("timeout: fresh pod cache after the outage")
		}
	}
}

// answerWith sets the answer of the API server to the direct reads.
func (o *outage) answerWith(answer func(ctx context.Context) error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.answer = answer
}

func (o *outage) count() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.reads
}

func (o *outage) wantReads(want int, when string) {
	o.e.t.Helper()
	if got := o.count(); got != want {
		o.e.t.Errorf("%s: %d direct reads, want %d", when, got, want)
	}
}

// waitReads waits for the start of a read.
func (o *outage) waitReads(want int, when string) {
	o.e.t.Helper()
	waitFor(o.e.t, "direct read: "+when, func() bool { return o.count() >= want })
	o.wantReads(want, when)
}

// answerAt returns an answer that comes after the close of the channel, or at
// the end of the time limit of the read.
func answerAt(free <-chan struct{}) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		select {
		case <-free:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// readClient is the client for the direct reads of the manager of an outage.
type readClient struct {
	kubernetes.Interface
	o *outage
}

func (c readClient) CoreV1() typedcorev1.CoreV1Interface { return readCore{c.Interface.CoreV1(), c.o} }

type readCore struct {
	typedcorev1.CoreV1Interface
	o *outage
}

func (c readCore) Pods(namespace string) typedcorev1.PodInterface {
	return readPods{c.CoreV1Interface.Pods(namespace), c.o}
}

type readPods struct {
	typedcorev1.PodInterface
	o *outage
}

func (p readPods) Get(ctx context.Context, name string, opts metav1.GetOptions) (*corev1.Pod, error) {
	if opts.ResourceVersion != "" {
		p.o.e.t.Errorf("the API server can answer from its cache: resource version %q", opts.ResourceVersion)
	}
	p.o.mu.Lock()
	p.o.reads++
	answer, late := p.o.answer, p.o.late
	p.o.mu.Unlock()
	if answer != nil {
		if err := answer(ctx); err != nil {
			return nil, err
		}
	}
	pod, err := p.PodInterface.Get(ctx, name, opts)
	if late != nil {
		late()
	}
	return pod, err
}

// refused returns the error of an API server that does not operate.
func refused() error {
	return &url.Error{Op: "Get", URL: "https://api.test", Err: &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}}
}

func isRefused(context.Context) error { return refused() }

// at gives a pod the status "ready" with an address and a restart count.
func at(ip string, restarts int32) func(*corev1.Pod) {
	return func(pod *corev1.Pod) {
		readyStatus(pod)
		pod.Status.PodIP = ip
		pod.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: containerName, RestartCount: restarts}}
	}
}

// start starts a sandbox with a manager, and releases the lease. It returns
// the name of the sandbox. While the pod watch operates, the pod is then also
// in the cache of the manager of the outage.
func (o *outage) start(m *Manager, req backend.Request, ip string) string {
	o.e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res := o.e.acquireAsync(ctx, m, req)
	name := req.Ref.Name()
	waitFor(o.e.t, "pod "+name, func() bool { return o.e.m.pod(name) != nil })
	o.e.setStatus(name, at(ip, 0))
	r := <-res
	if r.err != nil {
		o.e.t.Fatalf("Acquire: %v", r.err)
	}
	r.lease.Release()
	o.mu.Lock()
	operates := o.conn != nil
	o.mu.Unlock()
	if operates {
		waitFor(o.e.t, "pod in the cache of the manager", func() bool {
			p := o.m.pod(name)
			return p != nil && p.Status.PodIP == ip
		})
	}
	return name
}

// remove removes a pod from the cluster, with no request of warren.
func (e *testEnv) remove(name string) {
	e.t.Helper()
	if err := e.client.Tracker().Delete(podResource, testNamespace, name); err != nil {
		e.t.Fatal(err)
	}
	waitFor(e.t, "end of the pod", func() bool { return e.m.pod(name) == nil })
}

// wantLease acquires a lease and examines its address. It releases the lease.
func (o *outage) wantLease(req backend.Request, ip, when string) {
	o.e.t.Helper()
	o.lease(req, ip, when).Release()
}

func (o *outage) lease(req backend.Request, ip, when string) backend.Lease {
	o.e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	l, err := o.m.Acquire(ctx, req)
	if err != nil {
		o.e.t.Fatalf("%s: Acquire: %v", when, err)
	}
	if got := l.Target().URL.Hostname(); got != ip {
		o.e.t.Errorf("%s: address %s, want %s", when, got, ip)
	}
	return l
}

// wantNoLease makes a request that must wait until its end, and that must
// delete nothing.
func (o *outage) wantNoLease(req backend.Request, when string) {
	o.e.t.Helper()
	name := req.Ref.Name()
	patches, deletes := o.e.stopPatches(name)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	l, err := o.m.Acquire(ctx, req)
	if err == nil {
		o.e.t.Errorf("%s: a lease on the address %s", when, l.Target().URL.Host)
		l.Release()
	} else if !errors.Is(err, backend.ErrNotReady) {
		o.e.t.Errorf("%s: error %v, want ErrNotReady", when, err)
	}
	if p, d := o.e.stopPatches(name); len(p) != len(patches) || len(d) != len(deletes) {
		o.e.t.Errorf("%s: warren stopped the pod", when)
	}
	// The next step of the test needs the result of the read.
	waitFor(o.e.t, "end of the read", func() bool {
		o.m.mu.Lock()
		defer o.m.mu.Unlock()
		st := o.m.sandboxes[name]
		return st == nil || st.read == nil || st.read.ended()
	})
}

// sandboxes is a server at one address. It is the sandbox of a different user
// from the time of steal: it accepts each key and records each request.
type sandboxes struct {
	port int
	mu   sync.Mutex
	got  []string
	bad  bool
}

func newSandboxes(t *testing.T) *sandboxes {
	s := &sandboxes{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.bad {
			s.got = append(s.got, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
		}
	}))
	t.Cleanup(srv.Close)
	s.port = srv.Listener.Addr().(*net.TCPAddr).Port
	return s
}

func (s *sandboxes) steal() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bad = true
}

func (s *sandboxes) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.got
}

// The pod of a user goes away while the pod watch does not operate, and its
// address goes to the sandbox of a different user. That sandbox must get no
// request of the first user, and no key.
func TestNoRequestToTheSandboxOfADifferentUser(t *testing.T) {
	const ip = "127.0.0.1"
	for _, tc := range []struct {
		name string
		// known is true when the manager examined the key of the pod before
		// the outage. It is false after a restart of warren.
		known bool
	}{{"after a request", true}, {"after a restart of warren", false}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, srv := newTestEnv(t, nil), newSandboxes(t)
			cfg := e.m.cfg
			cfg.Port, cfg.Verify = srv.port, verifyKey
			o := newOutage(e, cfg)
			alice, bob := userRef("alice"), userRef("bob")
			m := o.m
			if !tc.known {
				m = e.m
			}
			name := o.start(m, alice, ip)

			o.begin()
			srv.steal()
			e.remove(name)
			o.start(e.m, bob, ip)
			if o.m.pod(name) == nil {
				t.Fatal("the cache of the manager must have the old pod")
			}
			for range 3 {
				ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
				if l, err := o.m.Acquire(ctx, alice); err == nil {
					// Do what the proxy does with a lease.
					req, err := http.NewRequest(http.MethodGet, l.Target().URL.String()+"/files/read", nil)
					if err != nil {
						t.Fatal(err)
					}
					req.Header.Set("Authorization", "Bearer "+l.Target().APIKey)
					if resp, err := http.DefaultClient.Do(req); err == nil {
						_ = resp.Body.Close()
					}
					l.Release()
				}
				cancel()
				e.clock.Advance(confirmAge)
			}
			if got := srv.requests(); len(got) != 0 {
				t.Errorf("the sandbox of a different user got %d requests of the first user: %q", len(got), got)
			}
			if n := e.podDeletes(name); n != 0 {
				t.Errorf("warren sent %d delete requests in the outage", n)
			}
		})
	}
}

// The pod is still there: the request gets its lease after one read of the
// pod. The requests of the same second share that read.
func TestRequestsShareOneRead(t *testing.T) {
	e := newTestEnv(t, nil)
	o := newOutage(e, e.m.cfg)
	alice, bob := userRef("alice"), userRef("bob")
	o.start(o.m, alice, "10.0.0.1")
	o.start(o.m, bob, "10.0.0.2")
	o.wantReads(0, "with a fresh cache")

	o.begin()
	free := make(chan struct{})
	o.answerWith(func(context.Context) error { <-free; return nil })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var results []<-chan acquireResult
	for range 30 {
		results = append(results, e.acquireAsync(ctx, o.m, alice))
	}
	time.Sleep(20 * time.Millisecond)
	close(free)
	for _, res := range results {
		r := <-res
		if r.err != nil {
			t.Fatal(r.err)
		}
		if host := r.lease.Target().URL.Hostname(); host != "10.0.0.1" {
			t.Errorf("address = %s", host)
		}
		r.lease.Release()
	}
	for range 10 {
		o.wantLease(alice, "10.0.0.1", "the same second")
	}
	o.wantReads(1, "requests of one second")
	o.wantLease(bob, "10.0.0.2", "a different sandbox")
	o.wantReads(2, "a different sandbox")
	e.clock.Advance(confirmAge)
	o.wantLease(alice, "10.0.0.1", "one second later")
	o.wantReads(3, "one second later")
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.verified) != 2 {
		t.Errorf("key checks = %d, want 2", len(e.verified))
	}
}

// A new pod with the same name comes in the middle of a read. The read shows
// nothing about the new pod: a request for the new pod makes its own read, and
// the answers can come in each sequence.
func TestReadOfAPreviousPod(t *testing.T) {
	for _, first := range []string{"previous", "new"} {
		t.Run("first answer: "+first+" pod", func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			o := newOutage(e, e.m.cfg)
			alice := userRef("alice")
			name := o.start(o.m, alice, "10.0.0.1")
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			o.begin()
			read := func(uid types.UID, reads int) (chan struct{}, <-chan *corev1.Pod) {
				free, res := make(chan struct{}), make(chan *corev1.Pod, 1)
				o.answerWith(answerAt(free))
				go func() { res <- o.m.currentPod(ctx, name, uid) }()
				o.waitReads(reads, "read of the pod "+string(uid))
				return free, res
			}
			previous := o.m.pod(name)
			freePrevious, previousPod := read(previous.UID, 1)
			next := previous.DeepCopy()
			next.UID = "next"
			at("10.0.0.7", 0)(next)
			if err := o.pods.Store(next); err != nil {
				t.Fatal(err)
			}
			if err := o.m.informer.GetStore().Update(next); err != nil {
				t.Fatal(err)
			}
			if pod := o.m.currentPod(ctx, name, previous.UID); pod != nil {
				t.Errorf("the previous pod with the new pod in the cache = %s", pod.UID)
			}
			// The new pod gets a new address after the event.
			at("10.0.0.8", 0)(next)
			if err := o.pods.Store(next); err != nil {
				t.Fatal(err)
			}
			freeNext, nextPod := read("next", 2)
			wantNext := func() {
				t.Helper()
				close(freeNext)
				if pod := <-nextPod; pod == nil || pod.Status.PodIP != "10.0.0.8" {
					t.Errorf("the new pod = %v", pod)
				}
			}
			if first == "new" {
				wantNext()
			}
			close(freePrevious)
			if pod := <-previousPod; pod != nil {
				t.Errorf("the previous pod = %s", pod.UID)
			}
			if first == "previous" {
				wantNext()
			}
			if pod := o.m.currentPod(ctx, name, "next"); pod == nil || pod.Status.PodIP != "10.0.0.8" {
				t.Errorf("the new pod after the two answers = %v", pod)
			}
			o.wantReads(2, "after the two answers")
		})
	}
}

// With a fresh cache, warren sends no direct read. After an outage, the cache
// has the changes of the outage, and the direct reads stop.
func TestNoDirectReadWithAFreshCache(t *testing.T) {
	e := newTestEnv(t, nil)
	o := newOutage(e, e.m.cfg)
	alice := userRef("alice")
	name := o.start(o.m, alice, "10.0.0.1")
	use := func(ip, when string) {
		t.Helper()
		for range 20 {
			o.wantLease(alice, ip, when)
			e.clock.Advance(confirmAge)
		}
	}
	use("10.0.0.1", "before the outage")
	o.wantReads(0, "before the outage")

	o.begin()
	e.setStatus(name, at("10.0.0.7", 1))
	use("10.0.0.7", "in the outage")
	o.wantReads(20, "in the outage")

	o.end()
	waitFor(t, "new address in the cache", func() bool { return o.m.pod(name).Status.PodIP == "10.0.0.7" })
	use("10.0.0.7", "after the outage")
	o.wantReads(20, "after the outage")
}

// The API server does not answer: warren continues with the last known
// address, and it writes one warning. Only the first request waits.
func TestLastKnownAddressWithNoAnswer(t *testing.T) {
	const text = "Warren uses the last known address of a sandbox"
	for _, tc := range []struct {
		name   string
		answer func(ctx context.Context) error
		// cause is a part of the text of the error.
		cause string
	}{
		{"no connection", isRefused, "connection refused"},
		{"no answer in the time limit", answerAt(nil), "deadline exceeded"},
		{"status 429", func(context.Context) error { return apierrors.NewTooManyRequests("too busy", 0) }, "too busy"},
		{"status 500", func(context.Context) error { return apierrors.NewInternalError(errors.New("no leader")) }, "no leader"},
		{"status 503", func(context.Context) error { return apierrors.NewServiceUnavailable("it stops") }, "it stops"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			logs := &syncBuffer{}
			e := newTestEnv(t, nil)
			cfg := e.m.cfg
			cfg.Logger = slog.New(slog.NewTextHandler(logs, nil))
			o := newOutage(e, cfg)
			o.m.confirmLimit = 30 * time.Millisecond
			alice, bob := userRef("alice"), userRef("bob")
			name := o.start(o.m, alice, "10.0.0.1")
			o.start(o.m, bob, "10.0.0.2")
			o.begin()
			o.answerWith(tc.answer)
			o.wantLease(alice, "10.0.0.1", "first request")
			o.wantReads(1, "first request")

			// From here, a request that waits for a read has no end.
			free := make(chan struct{})
			o.answerWith(func(context.Context) error { <-free; return nil })
			for range 50 {
				o.wantLease(alice, "10.0.0.1", "in the same second")
			}
			o.wantReads(1, "in the same second")
			e.clock.Advance(confirmAge)
			for range 50 {
				o.wantLease(alice, "10.0.0.1", "one second later")
			}
			o.waitReads(2, "one second later")
			if out := logs.String(); strings.Count(out, text) != 1 || !strings.Contains(out, tc.cause) || !strings.Contains(out, "level=WARN") {
				t.Errorf("want one warning with the cause %q:\n%s", tc.cause, out)
			}

			// The API server answers again, and the pod is gone. The answer of
			// the read in the background ends the use of the old address, also
			// for a second outage.
			e.remove(name)
			close(free)
			waitFor(t, "end of the read", func() bool { return o.probe() == nil })
			o.wantNoLease(alice, "after the answer")
			o.wantReads(2, "after the answer")
			o.wantLease(bob, "10.0.0.2", "a different sandbox after the answer")
			o.wantReads(3, "a different sandbox after the answer")
			e.clock.Advance(confirmWarnInterval)
			o.answerWith(isRefused)
			o.wantNoLease(alice, "a second outage")
		})
	}
}

// bareManager makes a manager whose informers do not operate. The test writes
// the pods to the cache.
func bareManager(t *testing.T, confirm kubernetes.Interface) *Manager {
	t.Helper()
	m, err := New(Config{
		Client: fake.NewSimpleClientset(), ConfirmClient: confirm, Namespace: testNamespace, Image: "example.test/terminal:1",
		Policies: policy.NewStore(testPolicies(t)), Logger: slog.New(slog.DiscardHandler),
		Network: NetworkConfig{WarrenNamespace: "warren-system", WarrenPodLabels: map[string]string{"app": "warren"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// probe returns the read that looks whether the API server answers again.
func (o *outage) probe() *podRead {
	o.m.mu.Lock()
	defer o.m.mu.Unlock()
	return o.m.reads.probe
}

// The delays of an outage in which the API server accepts the connections and
// never answers, with the true times of the constants.
func TestDelayOfAnOutage(t *testing.T) {
	for _, tc := range []struct {
		name string
		// pause is the time between two requests.
		pause time.Duration
		// slow is the number of requests that wait, and reads is the number of
		// reads, in 5 minutes.
		slow, reads int
	}{
		// One read operates for 2 seconds, and the next one starts 1 second
		// later.
		{"10 requests each second", 100 * time.Millisecond, 1, 100},
		{"one request each 3 seconds", 3 * time.Second, 1, 100},
		// Warren remembers the outage for 5 seconds.
		{"one request each 10 seconds", 10 * time.Second, 25, 25},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				o := &outage{answer: answerAt(nil)}
				m := bareManager(t, readClient{fake.NewSimpleClientset(), o})
				pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: testNamespace, UID: "uid-1"}}
				at("10.0.0.1", 0)(pod)
				if err := m.informer.GetStore().Add(pod); err != nil {
					t.Fatal(err)
				}
				m.sandboxes["p"] = &state{verified: "uid-1"}
				slow := 0
				for start := time.Now(); time.Since(start) < 5*time.Minute; time.Sleep(tc.pause) {
					before := time.Now()
					if got := m.currentPod(t.Context(), "p", "uid-1"); got == nil || got.Status.PodIP != "10.0.0.1" {
						t.Fatalf("pod = %v, want the last known pod", got)
					}
					switch d := time.Since(before); d {
					case 0:
					case confirmLimit:
						slow++
					default:
						t.Errorf("a request waited %v", d)
					}
				}
				if reads := o.count(); slow != tc.slow || reads < tc.reads-1 || reads > tc.reads+1 {
					t.Errorf("%d requests waited, and warren sent %d reads, want %d and %d", slow, reads, tc.slow, tc.reads)
				}
			})
		})
	}
}

// An API server that refuses the read does answer: no lease, and one warning.
// The administrator must correct the permissions.
func TestNoLeaseWhileTheReadIsRefused(t *testing.T) {
	const text = "the Kubernetes API refuses to show the pod of a sandbox"
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"status 401", apierrors.NewUnauthorized("the token is not valid")},
		{"status 403", apierrors.NewForbidden(podResource.GroupResource(), "", errors.New("no permission"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			logs := &syncBuffer{}
			e := newTestEnv(t, nil)
			cfg := e.m.cfg
			cfg.Logger = slog.New(slog.NewTextHandler(logs, nil))
			o := newOutage(e, cfg)
			alice, bob := userRef("alice"), userRef("bob")
			o.start(o.m, alice, "10.0.0.1")
			o.start(o.m, bob, "10.0.0.2")
			o.begin()
			o.answerWith(func(context.Context) error { return tc.err })
			o.wantNoLease(alice, "first request")
			o.wantNoLease(alice, "second request")
			o.wantReads(1, "requests of one second")
			o.wantNoLease(bob, "a different sandbox")
			e.clock.Advance(confirmAge)
			o.wantNoLease(alice, "one second later")
			o.wantReads(3, "one second later")
			if n := strings.Count(logs.String(), text); n != 1 {
				t.Errorf("%d warnings, want 1:\n%s", n, logs.String())
			}
			if !strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), tc.err.Error()) {
				t.Errorf("no warning with the cause:\n%s", logs.String())
			}
			e.clock.Advance(confirmWarnInterval)
			o.wantNoLease(alice, "one minute later")
			if n := strings.Count(logs.String(), text); n != 2 {
				t.Errorf("%d warnings after one minute, want 2", n)
			}

			// The answer shows nothing about the pod. If the API server then
			// stops, the last known address is the address of the cache.
			e.clock.Advance(confirmAge)
			o.answerWith(isRefused)
			o.wantLease(alice, "10.0.0.1", "with no answer")
			e.clock.Advance(silentTime)
			o.answerWith(nil)
			o.wantLease(alice, "10.0.0.1", "after the correction")
		})
	}
}

// A connection that is lost gives no error. The watch then ends after its
// quiet time, and the cache gets the changes from the next watch.
func TestSilentWatchDoesNotKeepAnOldPod(t *testing.T) {
	e := newTestEnv(t, nil)
	e.prepare = func(m *Manager) { m.podWatch.quiet = 1200 * time.Millisecond }
	o := newOutage(e, e.m.cfg)
	alice := userRef("alice")
	name := o.start(o.m, alice, "10.0.0.1")
	o.mu.Lock()
	o.silent = true
	o.mu.Unlock()
	e.remove(name)
	waitFor(t, "end of the pod in the cache", func() bool { return o.m.pod(name) == nil })
	waitFor(t, "fresh pod cache", o.m.podWatch.fresh)
}

// The pod gets a new address in the outage, for example because its node
// started again. The API server shows it: the request goes to the new address
// after a key check, and warren does not stop the pod.
func TestNewAddressOfTheSamePod(t *testing.T) {
	e := newTestEnv(t, nil)
	o := newOutage(e, e.m.cfg)
	alice := userRef("alice")
	name := o.start(o.m, alice, "10.0.0.1")
	o.begin()
	e.setStatus(name, at("10.0.0.7", 1))
	o.wantLease(alice, "10.0.0.7", "new address")
	e.mu.Lock()
	var checks []string
	for _, target := range e.verified {
		checks = append(checks, target.URL.Hostname())
	}
	e.mu.Unlock()
	if got := strings.Join(checks, " "); got != "10.0.0.1 10.0.0.7" {
		t.Errorf("key checks at %q, want one at each address", got)
	}
	if patches, deletes := e.stopPatches(name); len(patches)+len(deletes) != 0 {
		t.Error("warren stopped the pod")
	}
	// The API server stops. The last known address is the address of its last
	// answer, and not the address of the cache.
	e.clock.Advance(confirmAge)
	o.answerWith(isRefused)
	if ip := o.m.pod(name).Status.PodIP; ip != "10.0.0.1" {
		t.Fatalf("address in the cache = %s", ip)
	}
	o.wantLease(alice, "10.0.0.7", "with no answer")
}

// The last answer of the API server is newer than the cache. If it showed
// that the pod cannot get a request, warren does not use the address of the
// cache after that.
func TestLastAnswerIsNewerThanTheCache(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(e *testEnv, name string)
	}{
		{"gone", (*testEnv).remove},
		{"not ready", func(e *testEnv, name string) {
			e.setStatus(name, func(pod *corev1.Pod) { pod.Status.Conditions[0].Status = corev1.ConditionFalse })
		}},
		{"no address", func(e *testEnv, name string) {
			e.setStatus(name, func(pod *corev1.Pod) { pod.Status.PodIP = "" })
		}},
		{"decided stop", func(e *testEnv, name string) { e.markPod(e.m, name, "api") }},
		{"in deletion", func(e *testEnv, name string) {
			now := metav1.Now()
			e.setStatus(name, func(pod *corev1.Pod) { pod.DeletionTimestamp = &now })
		}},
		{"a new pod with the same name", func(e *testEnv, name string) {
			e.setStatus(name, func(pod *corev1.Pod) { pod.UID = "uid-of-a-new-pod" })
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			o := newOutage(e, e.m.cfg)
			alice := userRef("alice")
			name := o.start(o.m, alice, "10.0.0.1")
			o.begin()
			tc.change(e, name)
			o.wantNoLease(alice, "with an answer")
			e.clock.Advance(confirmAge)
			o.answerWith(isRefused)
			o.wantNoLease(alice, "with no answer after it")
			o.wantReads(2, "with no answer after it")
		})
	}
}

// After an outage, the API server sends the missed changes in sequence, and its
// instance can be behind for some time. A change that is older than an answer
// of the API server must not bring back an old address. It must also give no
// notice to a lease with the new address.
func TestChangesThatAreOlderThanAnAnswer(t *testing.T) {
	newAddress := func(e *testEnv, name string) { e.setStatus(name, at("10.0.0.7", 0)) }
	for _, tc := range []struct {
		name string
		// last is the last change of the pod in the outage. address is the
		// address of the pod after it. It is empty for no pod.
		last    func(e *testEnv, name string)
		address string
		// given is the number of changes that the new watch gives. The pod had
		// one other change before the last one.
		given int
		// restart is true when warren did not examine the key on the pod
		// before the outage.
		restart bool
	}{
		{"new address, the watch gives one change", newAddress, "10.0.0.7", 1, false},
		{"new address, the watch gives nothing", newAddress, "10.0.0.7", 0, false},
		{"pod gone, the watch gives one change", (*testEnv).remove, "", 1, false},
		{"pod gone, the watch gives nothing", (*testEnv).remove, "", 0, false},
		{"pod gone after a restart of warren", (*testEnv).remove, "", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			o := newOutage(e, e.m.cfg)
			alice, m := userRef("alice"), o.m
			if tc.restart {
				m = e.m
			}
			name := o.start(m, alice, "10.0.0.1")
			o.begin()
			e.setStatus(name, func(pod *corev1.Pod) { pod.Status.Message = "a change" })
			tc.last(e, name)
			// want examines a request, and the lease from the outage.
			var open backend.Lease
			want := func(when string) {
				t.Helper()
				if tc.address != "" {
					o.wantLease(alice, tc.address, when)
				} else {
					o.wantNoLease(alice, when)
				}
				if open != nil && isDone(open) {
					t.Errorf("%s: the lease with the new address has the notice", when)
				}
			}
			if tc.address != "" {
				open = o.lease(alice, tc.address, "in the outage")
				defer open.Release()
			}
			want("in the outage")

			o.endBehind(tc.given, name, func(pod *corev1.Pod) bool {
				return pod != nil && pod.Status.PodIP == "10.0.0.1" && (pod.Status.Message != "") == (tc.given == 1)
			})
			e.clock.Advance(confirmAge)
			want("with a cache that is behind")
			e.clock.Advance(confirmAge)
			o.answerWith(isRefused)
			want("with a cache that is behind, and no answer")

			o.answerWith(nil)
			o.catchUp()
			waitFor(t, "last change in the cache", func() bool {
				pod := o.m.pod(name)
				return pod == nil && tc.address == "" || pod != nil && pod.Status.PodIP == tc.address
			})
			if tc.address != "" {
				reads := o.count()
				e.clock.Advance(confirmAge)
				want("with the last change")
				o.wantReads(reads, "with the last change")
			}
			e.mu.Lock()
			defer e.mu.Unlock()
			if len(e.verified) != 1 {
				t.Errorf("%d key checks, want only the check before the outage", len(e.verified))
			}
		})
	}
}

// The pod of a sandbox goes away in an outage, and a different warren process
// makes the next pods. Warren knows from the API server that its pod is gone.
// The instance of the API server that has the new watch is behind: the cache
// shows a next pod that is also gone. Warren must read this pod before it sends
// the key.
func TestNextPodInACacheThatIsBehind(t *testing.T) {
	for _, tc := range []struct {
		name string
		// late is true when the answer comes after the cache shows the end of
		// the first pod. third is true when the sandbox has a third pod.
		late, third bool
	}{
		{"the answer comes first", false, false},
		{"the end of the first pod comes first", true, false},
		{"the answer has a third pod", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			o := newOutage(e, e.m.cfg)
			// The read must not end before the next watch of the informer.
			o.m.confirmLimit = 30 * time.Second
			alice := userRef("alice")
			name := o.start(o.m, alice, "10.0.0.1")
			first := o.m.pod(name).UID
			o.begin()
			e.remove(name)
			o.start(e.m, alice, "10.0.0.2")
			e.remove(name)
			if tc.third {
				o.start(e.m, alice, "10.0.0.3")
			}
			keyChecks := func() int {
				e.mu.Lock()
				defer e.mu.Unlock()
				return len(e.verified)
			}
			checks := keyChecks()
			free, ended := make(chan struct{}), make(chan *corev1.Pod, 1)
			o.answerWith(answerAt(free))
			go func() { ended <- o.m.currentPod(context.Background(), name, first) }()
			o.waitReads(1, "in the outage")
			end := func() {
				t.Helper()
				close(free)
				if pod := <-ended; pod != nil {
					t.Errorf("state of a pod that is gone = %v", pod.Status)
				}
			}
			recorded := func() bool {
				o.m.mu.Lock()
				defer o.m.mu.Unlock()
				o.m.dropLocked(name)
				return o.m.sandboxes[name] != nil
			}
			if !tc.late {
				end()
			}
			o.endBehind(1, name, func(pod *corev1.Pod) bool { return pod == nil })
			if tc.late {
				waitFor(t, "end of the record", func() bool { return !recorded() })
				end()
			}
			// The start of the second pod, and its status.
			o.give(2)
			waitFor(t, "second pod in the cache", func() bool { pod := o.m.pod(name); return pod != nil && podReady(pod) })
			e.clock.Advance(confirmAge)
			o.wantNoLease(alice, "with a cache that is behind")
			o.wantReads(2, "with a cache that is behind")
			if n := keyChecks() - checks; n != 0 {
				t.Errorf("warren sent the key %d times", n)
			}
			o.catchUp()
			if tc.third {
				waitFor(t, "third pod in the cache", func() bool {
					pod := o.m.pod(name)
					return pod != nil && podReady(pod) && pod.Status.PodIP == "10.0.0.3"
				})
				o.wantLease(alice, "10.0.0.3", "with the third pod")
				o.wantReads(2, "with the third pod")
				return
			}
			// Warren removes its record some time after the end of the pod.
			waitFor(t, "end of the second pod in the cache", func() bool { return o.m.pod(name) == nil })
			if !recorded() {
				t.Error("warren forgot the answer")
			}
			e.clock.Advance(goneTime + time.Second)
			if recorded() {
				t.Error("the record of a sandbox with no pod stays")
			}
		})
	}
}

// The answer in an outage shows that the pod of a sandbox is gone. After the
// outage, warren makes the next pod. An answer with no pod has no resource
// version, thus warren reads the next pod one time. After that, the pod watch
// is sufficient.
func TestNextPodAfterAnOutage(t *testing.T) {
	e := newTestEnv(t, nil)
	o := newOutage(e, e.m.cfg)
	alice := userRef("alice")
	name := o.start(o.m, alice, "10.0.0.1")
	o.begin()
	e.remove(name)
	o.wantNoLease(alice, "in the outage")
	o.wantReads(1, "in the outage")
	o.end()
	waitFor(t, "end of the pod in the cache", func() bool { return o.m.pod(name) == nil })
	o.start(o.m, alice, "10.0.0.2")
	for range 3 {
		o.wantReads(2, "with the next pod")
		e.clock.Advance(confirmAge)
		o.wantLease(alice, "10.0.0.2", "with the next pod")
	}
}

// The newest state of a pod comes from the cache or from an answer.
func TestNewestStateOfAPod(t *testing.T) {
	for _, tc := range []struct {
		name string
		// cached is the pod of the cache. changed is true if an event came
		// after the start of the read. The read was for the pod a, and answer
		// is the pod of the answer.
		cached  *corev1.Pod
		changed bool
		answer  *corev1.Pod
		// want is the source of the newest state: "cache", "answer", or empty
		// for a pod that is gone. behind is true if the cache can be old.
		want   string
		behind bool
	}{
		{"newer answer", podVersion("a", "9"), false, podVersion("a", "10"), "answer", true},
		{"newer answer after an event", podVersion("a", "9"), true, podVersion("a", "10"), "answer", true},
		{"older answer after an event", podVersion("a", "11"), true, podVersion("a", "10"), "cache", false},
		{"same version", podVersion("a", "10"), true, podVersion("a", "10"), "cache", false},
		{"no pod in the answer", podVersion("a", "9"), false, nil, "", true},
		{"no pod in the answer, after an event", podVersion("a", "9"), true, nil, "", true},
		{"no pod in the answer, next pod in the cache", podVersion("b", "9"), true, nil, "cache", true},
		{"next pod in the answer", podVersion("a", "9"), false, podVersion("b", "10"), "", true},
		{"next pod in the two", podVersion("b", "9"), true, podVersion("b", "10"), "answer", true},
		{"next pod in the two, newer in the cache", podVersion("b", "11"), true, podVersion("b", "10"), "cache", false},
		{"cache shows a pod from before the answer", podVersion("b", "9"), true, podVersion("c", "10"), "", true},
		{"cache shows a pod from after the answer", podVersion("c", "11"), true, podVersion("b", "10"), "cache", false},
		// With no sequence of the versions, an event counts as newer.
		{"no version", podVersion("a", ""), false, podVersion("a", ""), "answer", false},
		{"no version, after an event", podVersion("a", ""), true, podVersion("a", ""), "cache", false},
		{"no version, different pods", podVersion("b", ""), true, podVersion("c", ""), "cache", true},
		{"a version that is not a number", podVersion("a", "9"), true, podVersion("a", "x10"), "cache", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := bareManager(t, fake.NewSimpleClientset())
			if err := m.informer.GetStore().Add(tc.cached); err != nil {
				t.Fatal(err)
			}
			a := &podRead{uid: "a", cached: tc.cached, pod: tc.answer}
			if tc.changed {
				a.cached = podVersion("a", "1")
			}
			m.mu.Lock()
			defer m.mu.Unlock()
			st := m.stateLocked("p")
			st.answer = a
			got := ""
			switch m.knownPodLocked("p", tc.cached.UID) {
			case tc.cached:
				got = "cache"
			case nil:
			case tc.answer:
				got = "answer"
			}
			if behind := st.cacheBehind(tc.cached); got != tc.want || behind != tc.behind {
				t.Errorf("newest state from %q, cache behind = %v, want %q and %v", got, behind, tc.want, tc.behind)
			}
			if pod := m.knownPodLocked("p", "d"); pod != nil {
				t.Errorf("state of a pod that the cache does not show = %v", pod)
			}
		})
	}
}

// podVersion returns a pod of the sandbox p with a resource version.
func podVersion(uid types.UID, version string) *corev1.Pod {
	return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: testNamespace, UID: uid, ResourceVersion: version}}
}

// Two reads of one sandbox can operate at the same time. The newer answer
// stays, in each sequence of the answers.
func TestNewerOfTwoAnswersStays(t *testing.T) {
	// answer is the answer of a read of the pod uid that started at a second.
	answer := func(uid types.UID, second int64, pod *corev1.Pod) *podRead {
		return &podRead{uid: uid, started: time.Unix(second, 0), stopped: time.Unix(10, 0), pod: pod}
	}
	for _, tc := range []struct {
		name         string
		older, newer *podRead
	}{
		{"two versions", answer("a", 1, podVersion("a", "9")), answer("a", 2, podVersion("a", "10"))},
		{"two versions, the older one from the last read", answer("a", 2, podVersion("a", "9")), answer("a", 1, podVersion("a", "10"))},
		{"no version", answer("a", 1, podVersion("a", "")), answer("a", 2, podVersion("a", ""))},
		{"the end of the pod", answer("a", 2, podVersion("a", "9")), answer("a", 1, nil)},
		{"the next pod", answer("a", 2, podVersion("a", "9")), answer("a", 1, podVersion("b", "10"))},
		{"no pod, and then the next pod", answer("a", 1, nil), answer("a", 2, podVersion("b", "9"))},
		{"the end of the next pod", answer("a", 1, podVersion("b", "9")), answer("a", 2, nil)},
		{"reads of two pods", answer("b", 2, podVersion("b", "9")), answer("a", 1, podVersion("c", "10"))},
	} {
		for _, answers := range [][]*podRead{{tc.older, tc.newer}, {tc.newer, tc.older}} {
			st := &state{}
			for _, r := range answers {
				st.keepAnswer(r)
			}
			if st.answer != tc.newer {
				t.Errorf("%s: the older answer stays, newer answer first = %v", tc.name, answers[0] == tc.newer)
			}
		}
	}
	// A read that starts after an answer is newer, also after a person restored
	// the database of the cluster: the resource versions go back then.
	st := &state{}
	st.keepAnswer(answer("a", 1, podVersion("a", "1000")))
	restored := answer("a", 10, podVersion("a", "9"))
	if st.keepAnswer(restored); st.answer != restored {
		t.Error("the answer from before the restore stays")
	}
}

// The pod of alice goes away, and the pod of bob gets its address. Warren reads
// the pod of bob, and then the API server does not answer. The last known
// address of alice is the address of bob now, thus the request of alice waits.
func TestLastKnownAddressThatADifferentSandboxGot(t *testing.T) {
	e := newTestEnv(t, nil)
	o := newOutage(e, e.m.cfg)
	alice, bob := userRef("alice"), userRef("bob")
	name := o.start(o.m, alice, "10.0.0.1")
	bobs := o.start(o.m, bob, "10.0.0.2")
	old := o.m.pod(name).UID
	o.begin()
	e.remove(name)
	e.setStatus(bobs, at("10.0.0.1", 1))
	o.wantLease(bob, "10.0.0.1", "with an answer")
	e.clock.Advance(confirmAge)
	o.answerWith(isRefused)
	o.wantNoLease(alice, "with no answer")
	o.wantLease(bob, "10.0.0.1", "with no answer")

	// The API server answers again: the pod of alice is a new one, and it has
	// its address from the pod of bob. The answer about bob is older.
	e.clock.Advance(silentTime)
	o.answerWith(nil)
	e.setStatus(bobs, at("10.0.0.3", 2))
	o.start(e.m, alice, "10.0.0.1")
	o.end()
	waitFor(t, "new pod in the cache", func() bool {
		pod := o.m.pod(name)
		return pod != nil && pod.UID != old && podReady(pod)
	})
	o.wantLease(alice, "10.0.0.1", "after the outage")
	o.wantLease(bob, "10.0.0.3", "after the outage")
	o.begin()
	o.answerWith(isRefused)
	o.wantLease(alice, "10.0.0.1", "in a second outage")
	o.wantLease(bob, "10.0.0.3", "in a second outage")
}

// Only a newer answer about a pod that has the address shows that the address
// moved.
func TestAddressMoved(t *testing.T) {
	now := metav1.Now()
	for _, tc := range []struct {
		name    string
		version string
		change  func(*corev1.Pod)
		want    bool
	}{
		{"newer answer", "9", func(*corev1.Pod) {}, true},
		{"newer answer, not ready", "9", func(pod *corev1.Pod) { pod.Status.Conditions = nil }, true},
		{"newer answer, second address", "9", func(pod *corev1.Pod) {
			pod.Status.PodIP, pod.Status.PodIPs = "fd00::1", []corev1.PodIP{{IP: "fd00::1"}, {IP: "10.0.0.1"}}
		}, true},
		{"newer answer with a different address", "9", at("10.0.0.2", 0), false},
		{"older answer", "7", func(*corev1.Pod) {}, false},
		{"no version", "", func(*corev1.Pod) {}, false},
		// Kubernetes gave the address to the new pod, and then it wrote the
		// status of the old pod again.
		{"pod in deletion", "9", func(pod *corev1.Pod) { pod.DeletionTimestamp = &now }, false},
		{"pod that stopped", "9", func(pod *corev1.Pod) { pod.Status.Phase = corev1.PodSucceeded }, false},
	} {
		pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "a", UID: "a", ResourceVersion: "8"}}
		at("10.0.0.1", 0)(pod)
		other := pod.DeepCopy()
		other.Name, other.UID, other.ResourceVersion = "b", "b", tc.version
		tc.change(other)
		m := &Manager{sandboxes: map[string]*state{
			"a": {answer: &podRead{uid: "a", pod: pod}}, "b": {answer: &podRead{uid: "b", pod: other}}, "c": {}, "d": {answer: &podRead{uid: "d"}},
		}}
		m.mu.Lock()
		if got := m.addressMovedLocked(pod); got != tc.want {
			t.Errorf("%s: the address moved = %v, want %v", tc.name, got, tc.want)
		}
		m.mu.Unlock()
	}
}

// Warren started again in the outage, or it did not use the pod before. It did
// not examine the key on the pod. With no confirmation, it must send no key
// to the address of the cache, and a wrong reply from there must not stop the
// pod of the user.
func TestNoKeyCheckWithNoConfirmation(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{{"refused key", errBadKey}, {"no connection", context.DeadlineExceeded}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			var mu sync.Mutex
			var sent []string
			cfg := e.m.cfg
			cfg.Verify = func(_ context.Context, target backend.Target) error {
				mu.Lock()
				defer mu.Unlock()
				sent = append(sent, target.URL.Hostname())
				if target.URL.Hostname() == "10.0.0.7" {
					return nil
				}
				return tc.err
			}
			o := newOutage(e, cfg)
			alice := userRef("alice")
			name := o.start(e.m, alice, "10.0.0.1")
			o.begin()
			o.answerWith(isRefused)
			e.setStatus(name, at("10.0.0.7", 1))
			// More than unreachableLimit.
			for range 8 {
				o.wantNoLease(alice, "with no answer")
				e.clock.Advance(10 * time.Second)
			}
			mu.Lock()
			if len(sent) != 0 {
				t.Errorf("warren sent the key to %q", sent)
			}
			mu.Unlock()
			o.answerWith(nil)
			o.wantLease(alice, "10.0.0.7", "with an answer")
		})
	}
}

// The pod gets a new address after the first look, while warren reads the key.
// The key must not go to the old address.
func TestPodChangesBeforeTheKeyCheck(t *testing.T) {
	e := newTestEnv(t, nil)
	alice := userRef("alice")
	name := alice.Ref.Name()
	o := newOutage(e, e.m.cfg)
	o.start(e.m, alice, "10.0.0.1")
	e.mu.Lock()
	e.verified = nil
	e.mu.Unlock()
	o.begin()
	var once sync.Once
	e.client.PrependReactor("get", "secrets", func(k8stesting.Action) (bool, runtime.Object, error) {
		once.Do(func() {
			e.clock.Advance(confirmAge)
			obj, err := e.client.Tracker().Get(podResource, testNamespace, name)
			if err != nil {
				t.Error(err)
				return
			}
			pod := obj.(*corev1.Pod).DeepCopy()
			at("10.0.0.7", 1)(pod)
			if err := o.pods.Store(pod); err != nil {
				t.Error(err)
			}
		})
		return false, nil, nil
	})
	o.wantLease(alice, "10.0.0.7", "after the change")
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, target := range e.verified {
		if ip := target.URL.Hostname(); ip != "10.0.0.7" {
			t.Errorf("warren sent the key to %s", ip)
		}
	}
}

// The pod goes away in the middle of the key check, and a different sandbox
// refuses the key. The check shows nothing about the pod of the user then.
func TestPodChangesInTheKeyCheck(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{{"refused key", errBadKey}, {"no connection", context.DeadlineExceeded}, {"accepted key", nil}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			alice := userRef("alice")
			name := alice.Ref.Name()
			cfg := e.m.cfg
			var o *outage
			checks := 0
			cfg.Verify = func(context.Context, backend.Target) error {
				if checks++; checks == 1 {
					// The check needs more time than an answer counts.
					e.clock.Advance(2 * confirmAge)
					e.setStatus(name, at("10.0.0.7", 1))
					return tc.err
				}
				o.m.mu.Lock()
				defer o.m.mu.Unlock()
				if bad := o.m.badKeys[name]; bad.count != 0 || o.m.sandboxes[name].unreachable != "" {
					t.Errorf("warren counted a problem of the pod: %+v", o.m.sandboxes[name])
				}
				return nil
			}
			o = newOutage(e, cfg)
			o.start(e.m, alice, "10.0.0.1")
			o.begin()
			// The first attempt gives nothing. The caller waits, and the next
			// attempt uses the new address.
			o.wantLease(alice, "10.0.0.7", "after the change")
			if patches, deletes := e.stopPatches(name); len(patches)+len(deletes) != 0 {
				t.Error("warren stopped the pod")
			}
			if checks != 2 {
				t.Errorf("key checks = %d, want 2", checks)
			}
		})
	}
}

// A lease from the time with no answer can have an old address. It gets the
// notice when warren sees the new state, from the watch or from an answer. A
// lease with an address of the pod stays.
func TestLeaseWithAnOldAddressGetsTheNotice(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(e *testEnv, name string)
		// answered is true when the state comes from an answer, before the
		// watch operates again.
		answered bool
	}{
		{"new address from the watch", func(e *testEnv, name string) { e.setStatus(name, at("10.0.0.7", 1)) }, false},
		{"new address from an answer", func(e *testEnv, name string) { e.setStatus(name, at("10.0.0.7", 1)) }, true},
		{"pod gone from an answer", (*testEnv).remove, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			o := newOutage(e, e.m.cfg)
			alice, bob := userRef("alice"), userRef("bob")
			name := o.start(o.m, alice, "10.0.0.1")
			o.start(o.m, bob, "10.0.0.2")
			o.begin()
			o.answerWith(isRefused)
			old := o.lease(alice, "10.0.0.1", "with no answer")
			defer old.Release()
			other := o.lease(bob, "10.0.0.2", "with no answer")
			defer other.Release()
			tc.change(e, name)
			if isDone(old) {
				t.Fatal("the lease has the notice before warren can know the change")
			}
			o.answerWith(nil)
			if tc.answered {
				e.clock.Advance(silentTime)
				ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
				defer cancel()
				if l, err := o.m.Acquire(ctx, alice); err == nil {
					if isDone(l) {
						t.Error("the lease with the new address has the notice")
					}
					l.Release()
				}
			} else {
				o.end()
			}
			waitDone(t, old, causeDefault)
			if isDone(other) {
				t.Error("the lease on the pod of a different user has the notice")
			}
		})
	}
}

// Two WebSockets start on the last known address, while the API server does not
// answer. Then the API server answers, and no new request comes. The pod watch
// does not operate, or the instance of the API server that has the new watch is
// behind. Warren reads the pods of these two WebSockets, and the one with an
// old address gets the notice.
//
// The status of a pod that stops, failed, or is not ready has the old address.
// A pod that stops or failed is never ready again, thus the first answer gives
// the notice. A pod that is not ready can come back, thus the reads continue.
func TestLeaseWithNoConfirmationGetsTheNotice(t *testing.T) {
	newAddress := func(e *testEnv, name string) { e.setStatus(name, at("10.0.0.7", 1)) }
	notReady := func(e *testEnv, name string) {
		e.setStatus(name, func(p *corev1.Pod) { p.Status.Conditions[0].Status = corev1.ConditionFalse })
	}
	for _, tc := range []struct {
		name   string
		change func(e *testEnv, name string)
		// then is a change after the first answer, or nil.
		then   func(e *testEnv, name string)
		behind bool
		cause  string
	}{
		{name: "new address", change: newAddress, cause: causeDefault},
		{name: "pod gone", change: (*testEnv).remove, cause: causeDefault},
		{name: "pod failed", change: func(e *testEnv, name string) {
			e.setStatus(name, func(p *corev1.Pod) { p.Status.Phase, p.Status.Conditions = corev1.PodFailed, nil })
		}, cause: causeDefault},
		{name: "pod in deletion", change: func(e *testEnv, name string) {
			e.setStatus(name, func(p *corev1.Pod) { p.DeletionTimestamp = &metav1.Time{Time: e.clock.Now()} })
		}, cause: causeDefault},
		{name: "pod that a different warren process stops", change: func(e *testEnv, name string) { e.markPod(e.m, name, "api") }, cause: causeAPI},
		{name: "pod not ready, then a new address", change: notReady, then: newAddress, cause: causeDefault},
		{name: "pod not ready, then gone", change: notReady, then: (*testEnv).remove, cause: causeDefault},
		{name: "new address, and the new watch is behind", change: newAddress, behind: true, cause: causeDefault},
		{name: "pod gone, and the new watch is behind", change: (*testEnv).remove, behind: true, cause: causeDefault},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			e.prepare = func(m *Manager) { m.podWatch.check = 5 * time.Millisecond }
			o := newOutage(e, e.m.cfg)
			alice, bob, carol := userRef("alice"), userRef("bob"), userRef("carol")
			name := o.start(o.m, alice, "10.0.0.1")
			o.start(o.m, bob, "10.0.0.2")
			o.start(o.m, carol, "10.0.0.3")
			o.begin()
			confirmed := o.lease(carol, "10.0.0.3", "with an answer")
			defer confirmed.Release()
			o.answerWith(isRefused)
			old := o.lease(alice, "10.0.0.1", "with no answer")
			defer old.Release()
			same := o.lease(bob, "10.0.0.2", "with no answer")
			defer same.Release()
			tc.change(e, name)
			if tc.behind {
				o.endBehind(0, name, func(pod *corev1.Pod) bool { return pod != nil })
				// A request that uses the cache confirms nothing.
				o.wantLease(alice, "10.0.0.1", "with a cache that is behind")
			}

			// Run starts the loop that reads the pods.
			ctx, cancel := context.WithCancel(context.Background())
			ended := make(chan struct{})
			go func() {
				defer close(ended)
				_ = o.m.Run(ctx)
			}()
			defer func() {
				cancel()
				<-ended
			}()
			o.e.clock.Advance(confirmAge)
			reads := o.count()
			waitFor(t, "reads with no answer", func() bool { return o.count() >= reads+3 })
			if isDone(old) {
				t.Fatal("the lease has the notice before warren can know the change")
			}
			// The first look of confirmLeases put a mark on each sandbox, because
			// the loss is long. Only a read after that time removes the mark.
			o.e.clock.Advance(confirmAge)
			o.answerWith(nil)
			if tc.then != nil {
				waitFor(t, "answer about a pod that is not ready", func() bool {
					o.m.mu.Lock()
					defer o.m.mu.Unlock()
					a := o.m.sandboxes[name].answer
					return a != nil && a.pod != nil && !podReady(a.pod)
				})
				if isDone(old) {
					t.Fatal("the lease has the notice, but its pod is only not ready")
				}
				tc.then(e, name)
			}
			waitDone(t, old, tc.cause)
			old.Release()
			o.wantEndOfReads()
			if isDone(same) || isDone(confirmed) {
				t.Errorf("notice = %v %v for a lease with the correct address, want none", isDone(same), isDone(confirmed))
			}
			o.m.mu.Lock()
			defer o.m.mu.Unlock()
			if a := o.m.sandboxes[bob.Ref.Name()].answer; a == nil || a.gone() {
				t.Error("warren did not read the pod of the second WebSocket")
			}
		})
	}
}

// wantEndOfReads waits until warren reads no pod.
func (o *outage) wantEndOfReads() {
	o.e.t.Helper()
	waitFor(o.e.t, "end of the reads", func() bool {
		reads := o.count()
		time.Sleep(50 * time.Millisecond)
		return o.count() == reads
	})
}

// The connection to the API server is lost with no sign. In that time, a
// WebSocket starts on the address of the cache, and that address is old. Then
// warren finds the loss. The pod watch does not operate, but the API server
// answers the reads. No new request comes. Warren reads the pod of each
// WebSocket, and the one with the old address gets the notice. This is also
// necessary when a new watch operates before the next look of confirmLeases: the
// instance of the API server that has the watch can be behind.
func TestLeaseFromBeforeALossGetsTheNotice(t *testing.T) {
	newAddress := func(e *testEnv, name string) { e.setStatus(name, at("10.0.0.7", 1)) }
	for _, tc := range []struct {
		name   string
		change func(e *testEnv, name string)
		// ended is true if the loss is at its end before the first look.
		ended bool
	}{
		{"new address", newAddress, false},
		{"pod gone", (*testEnv).remove, false},
		{"new address, and the loss is at its end", newAddress, true},
		{"pod gone, and the loss is at its end", (*testEnv).remove, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			e.prepare = func(m *Manager) { m.podWatch.check = 5 * time.Millisecond }
			o := newOutage(e, e.m.cfg)
			alice, bob := userRef("alice"), userRef("bob")
			name := o.start(o.m, alice, "10.0.0.1")
			o.start(o.m, bob, "10.0.0.2")
			o.mu.Lock()
			o.silent = true
			o.mu.Unlock()
			tc.change(e, name)
			old := o.lease(alice, "10.0.0.1", "with a watch that gives nothing")
			defer old.Release()
			same := o.lease(bob, "10.0.0.2", "with a watch that gives nothing")
			defer same.Release()
			if tc.ended {
				o.begin()
				time.Sleep(o.m.podWatch.check)
				o.endBehind(0, name, func(pod *corev1.Pod) bool { return pod != nil })
			}

			ctx, cancel := context.WithCancel(context.Background())
			ended := make(chan struct{})
			go func() {
				defer close(ended)
				o.m.confirmLeases(ctx)
			}()
			defer func() {
				cancel()
				<-ended
			}()
			if !tc.ended {
				o.wantReads(0, "before warren finds the loss")
				o.begin()
			}
			waitDone(t, old, causeDefault)
			old.Release()
			// Only a read after the time of the mark removes the mark.
			e.clock.Advance(confirmAge)
			o.wantEndOfReads()
			if isDone(same) {
				t.Error("the lease with the correct address has the notice")
			}
		})
	}
}

// Many WebSockets have no confirmation of their address, and the API server
// needs time for each answer. Warren reads some pods at the same time, thus one
// WebSocket with an old address does not wait for the reads of all others. One
// read with no answer does not stop the other reads. When no read of a group has
// an answer, warren sends no more reads until the next look.
func TestReadsOfManyLeases(t *testing.T) {
	const leases = 2*confirmGroup + 5
	for _, tc := range []struct {
		name string
		// answers reports whether the read with this number, from 1, gets an
		// answer. It comes after one second.
		answers        func(read int) bool
		reads, notices int
		duration       time.Duration
	}{
		{"an answer to each read", func(int) bool { return true }, leases, leases, 3 * time.Second},
		{"only the first read of each group has an answer", func(read int) bool { return read%confirmGroup == 1 }, leases, 3, 3 * confirmLimit},
		{"only the second read of each group has an answer", func(read int) bool { return read%confirmGroup == 2 }, leases, 3, 3 * confirmLimit},
		{"no answer", func(int) bool { return false }, confirmGroup, 0, confirmLimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client := fake.NewSimpleClientset()
				m := bareManager(t, client)
				o := &outage{e: &testEnv{t: t}, m: m}
				var reads atomic.Int32
				o.answer = func(ctx context.Context) error {
					if tc.answers(int(reads.Add(1))) {
						time.Sleep(time.Second)
						return nil
					}
					<-ctx.Done()
					return ctx.Err()
				}
				m.cfg.ConfirmClient = readClient{client, o}
				// The cluster does not have the pods, thus each answer gives a notice.
				var all []*lease
				m.mu.Lock()
				for i := range leases {
					pod := podVersion(types.UID(fmt.Sprint("uid-", i)), "9")
					pod.Name = fmt.Sprint("p-", i)
					if err := m.informer.GetStore().Add(pod); err != nil {
						t.Fatal(err)
					}
					l := &lease{m: m, name: pod.Name, uid: pod.UID, done: make(chan struct{}), notified: make(chan struct{})}
					st := m.stateLocked(pod.Name)
					st.leases, st.unconfirmed = map[*lease]struct{}{l: {}}, m.now()
					all = append(all, l)
				}
				m.mu.Unlock()
				start := time.Now()
				m.readLeasePods(context.Background(), false)
				if got := time.Since(start); got != tc.duration {
					t.Errorf("duration = %s, want %s", got, tc.duration)
				}
				notices := 0
				for _, l := range all {
					if isDone(l) {
						notices++
					}
				}
				if got := int(reads.Load()); got != tc.reads || notices != tc.notices {
					t.Errorf("%d reads and %d notices, want %d and %d", got, notices, tc.reads, tc.notices)
				}
			})
		})
	}
}

// The notice for a new address goes only to a lease with an address that the
// pod does not have. A pod can have one address of each family.
func TestNoticeOnlyForAnOldAddress(t *testing.T) {
	m := bareManager(t, fake.NewSimpleClientset())
	m.mu.Lock()
	defer m.mu.Unlock()
	add := func(uid types.UID, ip string) *lease {
		l := &lease{m: m, name: "p", uid: uid, done: make(chan struct{}), notified: make(chan struct{}),
			target: backend.Target{URL: &url.URL{Scheme: "http", Host: net.JoinHostPort(ip, "8000")}}}
		st := m.stateLocked("p")
		if st.leases == nil {
			st.leases = map[*lease]struct{}{}
		}
		st.leases[l] = struct{}{}
		return l
	}
	old, first, second, other := add("b", "10.0.0.1"), add("b", "10.0.0.7"), add("b", "fd00::7"), add("a", "10.0.0.1")
	show := func(pod *corev1.Pod) {
		t.Helper()
		if err := m.informer.GetStore().Add(pod); err != nil {
			t.Fatal(err)
		}
		m.announceLostLocked("p")
	}
	pod := podVersion("b", "9")
	show(pod)
	if isDone(old) {
		t.Error("a pod with no address gives the notice")
	}
	pod.Status.PodIP, pod.Status.PodIPs = "10.0.0.7", []corev1.PodIP{{IP: "10.0.0.7"}, {IP: "fd00::7"}}
	for range 2 {
		show(pod)
		if !isDone(old) || isDone(first) || isDone(second) || isDone(other) {
			t.Errorf("notice = %v %v %v %v, want only the first", isDone(old), isDone(first), isDone(second), isDone(other))
		}
	}
	// An answer shows that the sandbox has a different pod now.
	m.stateLocked("p").answer = &podRead{uid: "a", pod: podVersion("c", "10")}
	m.announceLostLocked("p")
	if !isDone(first) || !isDone(second) || isDone(other) {
		t.Errorf("notice = %v %v %v, want the two leases on the pod of the cache", isDone(first), isDone(second), isDone(other))
	}
}

// policiesWithHook calls a function at each look at the readiness.
type policiesWithHook struct {
	*policy.Store
	hook func()
}

func (p policiesWithHook) Synced() bool {
	p.hook()
	return p.Store.Synced()
}

// Warren gets a newer state of the pod between the look of a request and its
// lease, from the watch or from the read of a different request. The lease
// must not have the old address or a pod in deletion: it would miss the
// notice.
func TestNewStateBeforeTheLease(t *testing.T) {
	now := metav1.Now()
	inDeletion := func(pod *corev1.Pod) { pod.DeletionTimestamp = &now }
	for _, tc := range []struct {
		name     string
		operates bool
		change   func(*corev1.Pod)
		// address is the address of the lease, or empty for no lease.
		address string
	}{
		{"new address from the watch", true, at("10.0.0.7", 0), "10.0.0.7"},
		{"new address from an answer", false, at("10.0.0.7", 0), "10.0.0.7"},
		{"deletion from the watch", true, inDeletion, ""},
		{"deletion from an answer", false, inDeletion, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			alice := userRef("alice")
			name := alice.Ref.Name()
			cfg := e.m.cfg
			var mu sync.Mutex
			looks, change := 0, false
			var o *outage
			cfg.Policies = policiesWithHook{cfg.Policies.(*policy.Store), func() {
				mu.Lock()
				defer mu.Unlock()
				if looks++; !change || looks != 2 {
					return
				}
				// The second look is directly before the lease.
				before := o.m.pod(name)
				e.setStatus(name, tc.change)
				if tc.operates {
					waitFor(t, "change in the cache", func() bool { return o.m.pod(name) != before })
					return
				}
				e.clock.Advance(confirmAge)
				o.m.currentPod(context.Background(), name, before.UID)
			}}
			o = newOutage(e, cfg)
			o.start(o.m, alice, "10.0.0.1")
			if !tc.operates {
				o.begin()
			}
			mu.Lock()
			looks, change = 0, true
			mu.Unlock()
			if tc.address != "" {
				o.wantLease(alice, tc.address, "after the change")
			} else {
				o.wantNoLease(alice, "after the change")
			}
			mu.Lock()
			defer mu.Unlock()
			if looks < 2 {
				t.Errorf("looks = %d, the change did not occur", looks)
			}
		})
	}
}

// The requests share the read, but each one waits with its own context. The
// end of the first request must not end the read, and it does not show that
// the API server is silent.
func TestEndOfARequestInASharedRead(t *testing.T) {
	e := newTestEnv(t, nil)
	o := newOutage(e, e.m.cfg)
	alice := userRef("alice")
	name := o.start(o.m, alice, "10.0.0.1")
	o.begin()
	free := make(chan struct{})
	o.answerWith(answerAt(free))
	firstCtx, end := context.WithCancel(context.Background())
	first := e.acquireAsync(firstCtx, o.m, alice)
	o.waitReads(1, "first request")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	second := e.acquireAsync(ctx, o.m, alice)
	end()
	// The read did not end at this time.
	if r := <-first; !errors.Is(r.err, context.Canceled) {
		t.Errorf("first request: lease %v, error %v, want context.Canceled", r.lease, r.err)
	}
	close(free)
	r := <-second
	if r.err != nil {
		t.Fatalf("second request: %v", r.err)
	}
	r.lease.Release()
	o.wantReads(1, "two requests")

	// The only request ends. The next one must get the answer of the API
	// server, and not the last known address.
	e.remove(name)
	e.clock.Advance(confirmAge)
	free = make(chan struct{})
	o.answerWith(answerAt(free))
	aloneCtx, end := context.WithCancel(context.Background())
	alone := e.acquireAsync(aloneCtx, o.m, alice)
	o.waitReads(2, "a request alone")
	end()
	<-alone
	close(free)
	o.wantNoLease(alice, "after the end of the request")
}

// An event of the pod comes in the middle of a read. It can be newer than the
// answer of that read, or older. The newer state counts, also for the next
// request while the API server does not answer.
func TestEventInTheMiddleOfARead(t *testing.T) {
	for _, tc := range []struct {
		name string
		// late is true when the API server reads the pod before the change.
		late bool
		// address is the address of the pod in the cache after the event.
		address string
	}{
		{"the event is newer", true, "10.0.0.7"},
		{"the event is older", false, "10.0.0.1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			o := newOutage(e, e.m.cfg)
			// The read must not end before the next watch of the informer.
			o.m.confirmLimit = 30 * time.Second
			alice := userRef("alice")
			name := o.start(o.m, alice, "10.0.0.1")
			o.begin()
			free := make(chan struct{})
			if tc.late {
				o.late = func() { <-free }
			} else {
				o.answer = answerAt(free)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			res := e.acquireAsync(ctx, o.m, alice)
			o.waitReads(1, "first request")
			before := o.m.pod(name)
			e.setStatus(name, func(pod *corev1.Pod) { pod.Status.Message = "a change" })
			e.setStatus(name, at("10.0.0.7", 0))
			events := 1
			if tc.late {
				events = 2
			}
			o.endBehind(events, name, func(pod *corev1.Pod) bool { return pod != before && pod.Status.PodIP == tc.address })
			close(free)
			r := <-res
			if r.err != nil {
				t.Fatal(r.err)
			}
			defer r.lease.Release()
			if got := r.lease.Target().URL.Hostname(); got != "10.0.0.7" {
				t.Errorf("address = %s, want 10.0.0.7", got)
			}
			e.clock.Advance(confirmAge)
			o.answerWith(isRefused)
			o.wantLease(alice, "10.0.0.7", "with no answer")
			if isDone(r.lease) {
				t.Error("the lease with the new address has the notice")
			}
		})
	}
}

// A read that failed shows an outage only if no other read got an answer after
// its start.
func TestAnswerAfterTheStartOfAFailedRead(t *testing.T) {
	e := newTestEnv(t, nil)
	o := newOutage(e, e.m.cfg)
	alice, bob := userRef("alice"), userRef("bob")
	o.start(o.m, alice, "10.0.0.1")
	bobs := o.start(o.m, bob, "10.0.0.2")
	o.begin()
	free := make(chan struct{})
	o.answerWith(func(context.Context) error { <-free; return refused() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	slow := e.acquireAsync(ctx, o.m, alice)
	o.waitReads(1, "first sandbox")
	o.answerWith(nil)
	o.wantLease(bob, "10.0.0.2", "with an answer")
	close(free)
	if r := <-slow; r.err != nil {
		t.Errorf("request with no answer: %v", r.err)
	} else {
		r.lease.Release()
	}
	e.remove(bobs)
	e.clock.Advance(confirmAge)
	o.wantNoLease(bob, "the API server answers")
}

// The results of a read with the client of client-go. Only an answer of the
// API server itself shows that the API server operates.
func TestResultsOfARead(t *testing.T) {
	const status = `{"kind":"Status","apiVersion":"v1","status":"Failure","message":"m","reason":%q,"code":%d}`
	reply := func(code int, contentType, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", contentType)
			w.WriteHeader(code)
			_, _ = fmt.Fprint(w, body)
		}
	}
	api := func(code int, reason metav1.StatusReason) http.HandlerFunc {
		return reply(code, "application/json", fmt.Sprintf(status, reason, code))
	}
	pod := func(uid string) string {
		return `{"kind":"Pod","apiVersion":"v1","metadata":{"name":"p","namespace":"sandboxes","uid":"` + uid + `"}}`
	}
	page := func(code int) http.HandlerFunc { return reply(code, "text/html", "<html>proxy</html>") }
	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
		want    readResult
		found   bool
	}{
		{"pod", reply(200, "application/json", pod("uid-1")), readState, true},
		{"a new pod with the same name", reply(200, "application/json", pod("uid-2")), readState, false},
		{"status 404", api(404, metav1.StatusReasonNotFound), readState, false},
		{"status 401", api(401, metav1.StatusReasonUnauthorized), readRefused, false},
		{"status 403", api(403, metav1.StatusReasonForbidden), readRefused, false},
		{"status 429", api(429, metav1.StatusReasonTooManyRequests), readSilent, false},
		{"status 429 with a wait", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "30")
			api(429, metav1.StatusReasonTooManyRequests)(w, r)
		}, readSilent, false},
		{"status 500", api(500, metav1.StatusReasonInternalError), readSilent, false},
		{"status 503", api(503, metav1.StatusReasonServiceUnavailable), readSilent, false},
		{"status 504", api(504, metav1.StatusReasonTimeout), readSilent, false},
		{"page of a proxy with the status 200", page(200), readSilent, false},
		{"page of a proxy with the status 403", page(403), readSilent, false},
		{"page of a proxy with the status 404", page(404), readSilent, false},
		{"page of a proxy with the status 502", page(502), readSilent, false},
		{"half of an answer", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Length", strconv.Itoa(len(pod("uid-1"))))
			_, _ = fmt.Fprint(w, pod("uid-1")[:20])
		}, readSilent, false},
		{"no answer", func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }, readSilent, false},
		{"no server", nil, readSilent, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()
			if tc.handler == nil {
				srv.Close()
			}
			client, err := kubernetes.NewForConfig(&rest.Config{Host: srv.URL, QPS: -1})
			if err != nil {
				t.Fatal(err)
			}
			m := bareManager(t, client)
			// The limit is short for the cases with no answer only.
			m.confirmLimit = 5 * time.Second
			if strings.Contains(tc.name, "no answer") || strings.Contains(tc.name, "wait") {
				m.confirmLimit = 300 * time.Millisecond
			}
			// The end of the request does not change the result.
			ctx, end := context.WithCancel(context.Background())
			end()
			m.mu.Lock()
			st := m.stateLocked("p")
			r := m.readPodLocked(ctx, st, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p", UID: "uid-1"}})
			m.mu.Unlock()
			<-r.done
			if r.result != tc.want || r.gone() == tc.found {
				t.Errorf("result = %d with the end of the pod %v, want %d: %v", r.result, r.gone(), tc.want, r.err)
			}
			if silent := r.result == readSilent; silent != (r.err != nil) || silent == (m.reads.answers == 1) || silent == m.reads.silentAt.IsZero() {
				t.Errorf("error = %v, data of the reads = %+v", r.err, m.reads)
			}
			if (st.answer == r) != (tc.want == readState) {
				t.Errorf("the last answer = %+v", st.answer)
			}
		})
	}
}
