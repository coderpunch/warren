package kube

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation/field"
	k8stesting "k8s.io/client-go/testing"

	"github.com/coderpunch/warren/internal/backend"
	"github.com/coderpunch/warren/internal/metrics"
)

// noticePolicies has the policies of the tests of the notice before a stop.
const noticePolicies = `
policies:
  - {id: life, name: Life, scope: user, maxLifetime: 1h, idleTimeout: 0, storage: {type: ephemeral}}
  - {id: personal, name: Personal, scope: user, storage: {type: ephemeral}}
  - {id: quick, name: Quick, scope: user, idleTimeout: 2m, storage: {type: ephemeral}}
  - {id: kept, name: Kept, scope: user}
  - {id: steady, name: Steady, scope: user, idleTimeout: 0, storage: {type: ephemeral}, network: {egress: none}}
`

// waitDone waits until Done of a lease closes, and examines the text of
// the cause.
func waitDone(t *testing.T, l backend.Lease, want string) {
	t.Helper()
	select {
	case <-l.Done():
	case <-time.After(5 * time.Second):
		t.Fatalf("Done did not close; want the text %q", want)
	}
	if got := l.Cause(); got != want {
		t.Errorf("Cause = %q, want %q", got, want)
	}
}

func isDone(l backend.Lease) bool {
	select {
	case <-l.Done():
		return true
	default:
		return false
	}
}

// failPodDeletes makes each delete request for a pod fail while fail is
// true.
func (e *testEnv) failPodDeletes(fail *atomic.Bool) {
	e.client.PrependReactor("delete", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		if fail.Load() {
			return true, nil, apierrors.NewInternalError(errors.New("the delete request failed"))
		}
		return false, nil, nil
	})
}

// stopPatches returns the positions in the list of requests of the patches
// that write the stop reason to a pod, and of the delete requests for a pod.
func (e *testEnv) stopPatches(name string) (patches, deletes []int) {
	for i, a := range e.client.Actions() {
		switch {
		case a.Matches("patch", "pods") && a.(k8stesting.PatchAction).GetName() == name &&
			strings.Contains(string(a.(k8stesting.PatchAction).GetPatch()), AnnotationStopReason):
			patches = append(patches, i)
		case a.Matches("delete", "pods") && a.(k8stesting.DeleteAction).GetName() == name:
			deletes = append(deletes, i)
		}
	}
	return patches, deletes
}

// deleting returns the delete mark of a sandbox.
func (e *testEnv) deleting(name string) types.UID {
	e.m.mu.Lock()
	defer e.m.mu.Unlock()
	if st := e.m.sandboxes[name]; st != nil {
		return st.deleting
	}
	return ""
}

// markPod writes the annotation of the stop reason to a pod, as a different
// warren process does, and waits until the cache shows it.
func (e *testEnv) markPod(m *Manager, name, reason string) {
	e.t.Helper()
	patch := fmt.Sprintf(`{"metadata":{"annotations":{%q:%q}}}`, AnnotationStopReason, reason)
	if _, err := e.client.CoreV1().Pods(testNamespace).Patch(context.Background(), name, types.MergePatchType, []byte(patch), metav1.PatchOptions{}); err != nil {
		e.t.Fatal(err)
	}
	waitFor(e.t, "annotation in the cache", func() bool { p := m.pod(name); return p != nil && stopDecided(p) })
}

func metricsText(m *metrics.Metrics) string {
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	return rec.Body.String()
}

// A pod with an open lease goes away. Done closes before the delete
// request, and the delete request comes after Notified.
func TestNoticeComesBeforeTheDelete(t *testing.T) {
	e := newTestEnv(t, func(c *Config) { c.NoticeWait = 10 * time.Second })
	e.usePolicies(noticePolicies)
	req := templateRef("life", "alice")
	name := req.Ref.Name()
	l := e.acquire(req)
	defer l.Release()

	type seen struct {
		atDone, beforeNotified int
		cause                  string
	}
	got := make(chan seen, 1)
	go func() {
		<-l.Done()
		s := seen{atDone: e.podDeletes(name), cause: l.Cause()}
		time.Sleep(100 * time.Millisecond)
		s.beforeNotified = e.podDeletes(name)
		got <- s
		l.Notified()
	}()
	e.clock.Advance(61 * time.Minute)
	start := time.Now()
	e.m.Reap(context.Background())
	d := time.Since(start)
	s := <-got
	if s.atDone != 0 || s.beforeNotified != 0 {
		t.Errorf("delete requests at Done = %d, before Notified = %d; want 0 and 0", s.atDone, s.beforeNotified)
	}
	if s.cause != causeMaxLifetime {
		t.Errorf("Cause = %q, want %q", s.cause, causeMaxLifetime)
	}
	if n := e.podDeletes(name); n != 1 {
		t.Errorf("delete requests after the run = %d, want 1", n)
	}
	if d < 100*time.Millisecond || d > 5*time.Second {
		t.Errorf("the run took %v; want the time until Notified, not the wait limit", d)
	}
}

// A lease that does not call Notified: the delete request comes after
// Config.NoticeWait.
func TestNoticeWaitHasALimit(t *testing.T) {
	e := newTestEnv(t, func(c *Config) { c.NoticeWait = 300 * time.Millisecond })
	e.usePolicies(noticePolicies)
	req := templateRef("life", "alice")
	l := e.acquire(req)
	defer l.Release()
	e.clock.Advance(61 * time.Minute)
	start := time.Now()
	e.m.Reap(context.Background())
	if d := time.Since(start); d < 300*time.Millisecond || d > 3*time.Second {
		t.Errorf("the run took %v, want the wait limit of 300ms", d)
	}
	waitDone(t, l, causeMaxLifetime)
	if n := e.podDeletes(req.Ref.Name()); n != 1 {
		t.Errorf("delete requests = %d, want 1", n)
	}
}

// A lease that calls Release and not Notified: the wait ends at the
// release.
func TestReleaseEndsTheWaitForTheNotice(t *testing.T) {
	e := newTestEnv(t, func(c *Config) { c.NoticeWait = 10 * time.Second })
	e.usePolicies(noticePolicies)
	req := templateRef("personal", "alice")
	l := e.acquire(req)
	go func() {
		<-l.Done()
		time.Sleep(100 * time.Millisecond)
		l.Release()
	}()
	start := time.Now()
	if err := e.m.Stop(context.Background(), req.Ref); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d < 100*time.Millisecond || d > 5*time.Second {
		t.Errorf("the stop took %v, want the time until the release", d)
	}
}

// In the wait for the notice, a new Acquire gets no lease on the pod.
func TestNoLeaseInTheWaitForTheNotice(t *testing.T) {
	e := newTestEnv(t, func(c *Config) { c.NoticeWait = 10 * time.Second })
	e.usePolicies(noticePolicies)
	req := templateRef("personal", "alice")
	l := e.acquire(req)
	defer l.Release()
	result := make(chan error, 1)
	go func() {
		<-l.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		second, err := e.m.Acquire(ctx, req)
		if err == nil {
			second.Release()
		}
		result <- err
		l.Notified()
	}()
	if err := e.m.Stop(context.Background(), req.Ref); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, backend.ErrNotReady) {
		t.Errorf("Acquire in the wait = %v, want ErrNotReady", err)
	}
}

// Two stops of one pod at the same time: Done closes one time, and the
// process continues.
func TestTwoStopsOfOnePodAtTheSameTime(t *testing.T) {
	e := newTestEnv(t, func(c *Config) { c.NoticeWait = 200 * time.Millisecond })
	e.usePolicies(noticePolicies)
	req := templateRef("personal", "alice")
	name := req.Ref.Name()
	l := e.acquire(req)
	defer l.Release()
	pod := e.m.pod(name)
	var wg sync.WaitGroup
	for _, reason := range []string{"api", "max_lifetime", "api", "max_lifetime"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = e.m.deletePod(context.Background(), pod, reason, false)
		}()
	}
	wg.Wait()
	if !isDone(l) {
		t.Fatal("Done is open after the stop")
	}
	if c := l.Cause(); c != causeAPI && c != causeMaxLifetime {
		t.Errorf("Cause = %q", c)
	}
	waitFor(t, "stop of the pod", func() bool { return e.m.pod(name) == nil })
}

// A lease of a previous pod with the same name gets no notice for the new
// pod.
func TestLeaseOfAPreviousPodGetsNoNotice(t *testing.T) {
	e := newTestEnv(t, nil)
	e.usePolicies(noticePolicies)
	req := templateRef("personal", "alice")
	name := req.Ref.Name()
	l := e.acquire(req)
	defer l.Release()
	// The lease is on a previous pod, whose removal this process did not
	// see.
	e.m.mu.Lock()
	l.(*lease).uid = "uid-previous"
	e.m.mu.Unlock()
	if err := e.m.Stop(context.Background(), req.Ref); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "stop of the pod", func() bool { return e.m.pod(name) == nil })
	if isDone(l) {
		t.Errorf("Done of the lease of a previous pod closed, with the text %q", l.Cause())
	}
}

// A delete request that fails, then a second stop: the process continues.
// The pod has the annotation, Acquire gives no lease on it, and the next
// run of the reaper deletes it.
func TestFailedDeleteKeepsTheDecision(t *testing.T) {
	logs := &syncBuffer{}
	e := newTestEnv(t, func(c *Config) { c.Logger = slog.New(slog.NewTextHandler(logs, nil)) })
	e.usePolicies(noticePolicies)
	req := templateRef("personal", "alice")
	name := req.Ref.Name()
	l := e.acquire(req)
	defer l.Release()
	var fail atomic.Bool
	fail.Store(true)
	e.failPodDeletes(&fail)
	if err := e.m.Stop(context.Background(), req.Ref); err == nil {
		t.Fatal("Stop = nil, want the error of the delete request")
	}
	waitDone(t, l, causeAPI)
	waitFor(t, "annotation in the cache", func() bool { p := e.m.pod(name); return p != nil && stopDecided(p) })
	// A second stop with a different reason. The first reason stays.
	if err := e.m.deletePod(context.Background(), e.m.pod(name), "max_lifetime", false); err == nil {
		t.Fatal("second deletePod = nil, want the error of the delete request")
	}
	pod, err := e.client.CoreV1().Pods(testNamespace).Get(context.Background(), name, metav1.GetOptions{})
	if err != nil || pod.Annotations[AnnotationStopReason] != "api" {
		t.Fatalf("the pod has not the annotation with the reason api: %v, %v", pod, err)
	}
	if patches, _ := e.stopPatches(name); len(patches) != 1 {
		t.Errorf("annotation writes = %d, want 1", len(patches))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if second, err := e.m.Acquire(ctx, req); !errors.Is(err, backend.ErrNotReady) {
		if second != nil {
			second.Release()
		}
		t.Fatalf("Acquire on a pod with the annotation = %v, want ErrNotReady", err)
	}
	fail.Store(false)
	e.m.Reap(context.Background())
	waitFor(t, "stop by the reaper", func() bool { return e.m.pod(name) == nil })
	if !strings.Contains(logs.String(), `msg="sandbox deleted" log=audit sandbox=`+name+` reason=api`) {
		t.Errorf("no audit record with the reason of the annotation:\n%s", logs)
	}
}

// One run of the reaper with 20 pods whose leases do not call Notified:
// all Done channels close before the first delete request, and the run
// waits one time. The repair of a network policy comes before the wait.
func TestOneWaitForAllStopsOfAReaperRun(t *testing.T) {
	const wait = 500 * time.Millisecond
	e := newTestEnv(t, func(c *Config) { c.NoticeWait = wait })
	e.usePolicies(noticePolicies)
	var leases []backend.Lease
	for i := 0; i < 20; i++ {
		l := e.acquire(templateRef("life", fmt.Sprintf("user-%d", i)))
		defer l.Release()
		leases = append(leases, l)
	}
	steady := templateRef("steady", "zed")
	e.acquire(steady).Release()

	var mu sync.Mutex
	var firstDelete, update time.Time
	allClosed := false
	e.client.PrependReactor("delete", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		mu.Lock()
		defer mu.Unlock()
		if firstDelete.IsZero() {
			firstDelete = time.Now()
			allClosed = true
			for _, l := range leases {
				allClosed = allClosed && isDone(l)
			}
		}
		return false, nil, nil
	})
	e.client.PrependReactor("update", "networkpolicies", func(k8stesting.Action) (bool, runtime.Object, error) {
		mu.Lock()
		defer mu.Unlock()
		if update.IsZero() {
			update = time.Now()
		}
		return false, nil, nil
	})
	// The policy steady now permits DNS. Its network policy changes, and
	// its pod stays.
	e.usePolicies(strings.Replace(noticePolicies, "network: {egress: none}", "network: {egress: none, dns: true}", 1))
	e.clock.Advance(61 * time.Minute)
	start := time.Now()
	e.m.Reap(context.Background())
	d := time.Since(start)

	mu.Lock()
	defer mu.Unlock()
	if !allClosed {
		t.Error("a Done channel was open at the first delete request")
	}
	if d < wait || d > 3*wait {
		t.Errorf("the run took %v, want one wait of %v", d, wait)
	}
	if update.IsZero() || firstDelete.Sub(update) < wait*4/5 {
		t.Errorf("the repair of the network policy came at %v, the first delete request at %v; want the repair before the wait",
			update.Sub(start), firstDelete.Sub(start))
	}
	if len(e.pods()) != 1 {
		t.Errorf("pods after the run = %d, want 1", len(e.pods()))
	}
}

// Each reason has the text of the table. A reason that warren does not
// know, and the empty reason, get the default text.
func TestCauseTexts(t *testing.T) {
	want := map[string]string{
		"max_lifetime":     "The terminal restarts: maximum lifetime",
		"scheduled_reset":  "The terminal restarts: scheduled reset",
		"api":              "The terminal stops: a management operation",
		"api_restart":      "The terminal restarts: a management operation",
		"template_deleted": "The terminal stops: a person deleted it",
		"no_policy":        "The terminal stops: its configuration changed",
		"network_changed":  "The terminal stops: its configuration changed",
	}
	for _, reason := range []string{"volume_gone", "public_address", "failed", "start_error", "not_ready", "bad_key",
		"unreachable", "no_network_policy", "idle", "other", "", "made-up"} {
		want[reason] = "The terminal stops"
	}
	for reason, text := range want {
		if got := causeText(reason); got != text {
			t.Errorf("causeText(%q) = %q, want %q", reason, got, text)
		}
		if len(text) > 123 {
			t.Errorf("the text of %q has %d bytes", reason, len(text))
		}
	}
	for reason := range stopReasons {
		if knownReason(reason) != reason {
			t.Errorf("knownReason(%q) = %q", reason, knownReason(reason))
		}
	}
	if got := knownReason("made-up"); got != "other" {
		t.Errorf("knownReason of an unknown value = %q, want other", got)
	}
}

// A stop with each reason of the table closes Done of an open lease with
// the text of that reason.
func TestCauseOfAStopForEachReason(t *testing.T) {
	want := map[string]string{
		"max_lifetime":      causeMaxLifetime,
		"scheduled_reset":   causeScheduledReset,
		"api":               causeAPI,
		"api_restart":       causeAPIRestart,
		"template_deleted":  causeTemplate,
		"no_policy":         causeConfiguration,
		"network_changed":   causeConfiguration,
		"volume_gone":       causeDefault,
		"public_address":    causeDefault,
		"failed":            causeDefault,
		"start_error":       causeDefault,
		"not_ready":         causeDefault,
		"bad_key":           causeDefault,
		"unreachable":       causeDefault,
		"no_network_policy": causeDefault,
		"idle":              causeDefault,
		"other":             causeDefault,
	}
	e := newTestEnv(t, nil)
	e.usePolicies(noticePolicies)
	for reason, text := range want {
		req := templateRef("personal", "user-"+reason)
		name := req.Ref.Name()
		l := e.acquire(req)
		if err := e.m.deletePod(context.Background(), e.m.pod(name), reason, false); err != nil {
			t.Fatalf("%s: %v", reason, err)
		}
		waitDone(t, l, text)
		l.Release()
	}
}

// A pod that is not ready for too long and has an open lease: Done closes
// with the default text.
func TestNotReadyStopGivesTheDefaultText(t *testing.T) {
	e := newTestEnv(t, nil)
	e.usePolicies(noticePolicies)
	req := templateRef("personal", "alice")
	name := req.Ref.Name()
	l := e.acquire(req)
	defer l.Release()
	e.setStatus(name, func(p *corev1.Pod) {
		p.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionFalse,
			LastTransitionTime: metav1.NewTime(e.clock.Now())}}
	})
	waitFor(t, "pod not ready in the cache", func() bool { return !podReady(e.m.pod(name)) })
	e.clock.Advance(6 * time.Minute)
	e.m.Reap(context.Background())
	waitDone(t, l, causeDefault)
}

// The stop, delete, and reset operations close Done with the text of api.
// The restart operation closes it with the text of api_restart, and its
// audit record and its metric have that reason.
func TestManagementOperationsGiveTheNotice(t *testing.T) {
	ops := map[string]func(e *testEnv, req backend.Request) error{
		"stop":   func(e *testEnv, req backend.Request) error { return e.m.Stop(context.Background(), req.Ref) },
		"delete": func(e *testEnv, req backend.Request) error { return e.m.Delete(context.Background(), req.Ref) },
		"reset":  func(e *testEnv, req backend.Request) error { return e.m.Reset(context.Background(), req.Ref) },
	}
	for name, op := range ops {
		e := newTestEnv(t, nil)
		e.usePolicies(noticePolicies)
		req := templateRef("personal", "alice")
		l := e.acquire(req)
		if err := op(e, req); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		waitDone(t, l, causeAPI)
		l.Release()
	}

	logs := &syncBuffer{}
	m := metrics.New("test")
	e := newTestEnv(t, func(c *Config) {
		c.Logger = slog.New(slog.NewTextHandler(logs, nil))
		c.Metrics = m
	})
	e.usePolicies(noticePolicies)
	req := templateRef("personal", "alice")
	l := e.acquire(req)
	defer l.Release()
	if err := e.m.Restart(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	waitDone(t, l, causeAPIRestart)
	if !strings.Contains(logs.String(), `msg="sandbox deleted" log=audit sandbox=`+req.Ref.Name()+` reason=api_restart`) {
		t.Errorf("no audit record with the reason api_restart:\n%s", logs)
	}
	if want := `warren_sandbox_reaps_total{reason="api_restart"} 1`; !strings.Contains(metricsText(m), want) {
		t.Errorf("the metrics have not %q:\n%s", want, metricsText(m))
	}
}

// A removed policy and a removed network permission each close Done with
// their text.
func TestConfigurationChangesGiveTheNotice(t *testing.T) {
	e := newTestEnv(t, nil)
	e.usePolicies(noticePolicies)
	l := e.acquire(templateRef("personal", "alice"))
	defer l.Release()
	e.usePolicies(strings.Replace(noticePolicies, "  - {id: personal, name: Personal, scope: user, storage: {type: ephemeral}}\n", "", 1))
	e.m.Reap(context.Background())
	waitDone(t, l, causeConfiguration)

	e = newTestEnv(t, nil)
	e.usePolicies(noticePolicies)
	l = e.acquire(templateRef("quick", "alice"))
	defer l.Release()
	e.usePolicies(strings.Replace(noticePolicies, "idleTimeout: 2m, storage: {type: ephemeral}}",
		"idleTimeout: 2m, storage: {type: ephemeral}, network: {egress: none}}", 1))
	e.m.Reap(context.Background())
	waitDone(t, l, causeConfiguration)
}

// A pod whose volume is gone, and a pod with a public address: Done closes
// with the default text.
func TestVolumeGoneAndPublicAddressGiveTheDefaultText(t *testing.T) {
	e := newTestEnv(t, nil)
	e.usePolicies(noticePolicies)
	req := templateRef("kept", "alice")
	name := req.Ref.Name()
	l := e.acquire(req)
	defer l.Release()
	e.waitVolume(name)
	if err := e.client.CoreV1().PersistentVolumeClaims(testNamespace).Delete(context.Background(), name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "volume gone from the cache", func() bool { return e.m.volume(name) == nil })
	e.clock.Advance(time.Minute)
	e.m.Reap(context.Background())
	waitDone(t, l, causeDefault)

	req = templateRef("personal", "bob")
	name = req.Ref.Name()
	l = e.acquire(req)
	defer l.Release()
	e.setStatus(name, func(p *corev1.Pod) {
		p.Status.PodIPs = []corev1.PodIP{{IP: "127.0.0.1"}, {IP: "2a01:4f8::1234"}}
	})
	waitFor(t, "second address in the cache", func() bool { return len(e.m.pod(name).Status.PodIPs) == 2 })
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if second, err := e.m.Acquire(ctx, req); err == nil {
		second.Release()
		t.Fatal("Acquire on a pod with a public address gave a lease")
	}
	waitDone(t, l, causeDefault)
}

// Two managers on one simulated cluster. The second one stops the pod of a
// lease of the first one. The pod gets the annotation, Done of the lease
// closes with the text of the reason, and the first manager gives no new
// lease on the pod.
func TestNoticeForTheLeaseOfADifferentProcess(t *testing.T) {
	e := newTestEnv(t, nil)
	e.usePolicies(noticePolicies)
	req := templateRef("life", "alice")
	name := req.Ref.Name()
	l := e.acquire(req)
	defer l.Release()
	// The delete request fails, thus the pod stays with its annotation.
	var fail atomic.Bool
	fail.Store(true)
	e.failPodDeletes(&fail)

	second := e.newManager(e.m.cfg)
	e.clock.Advance(61 * time.Minute)
	start := time.Now()
	second.Reap(context.Background())
	if d := time.Since(start); d > time.Second {
		t.Errorf("the second manager waited %v for the lease of a different process", d)
	}
	waitDone(t, l, causeMaxLifetime)
	pod, err := e.client.CoreV1().Pods(testNamespace).Get(context.Background(), name, metav1.GetOptions{})
	if err != nil || pod.Annotations[AnnotationStopReason] != "max_lifetime" {
		t.Fatalf("annotation = %v, %v; want max_lifetime", pod.Annotations, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if other, err := e.m.Acquire(ctx, req); !errors.Is(err, backend.ErrNotReady) {
		if other != nil {
			other.Release()
		}
		t.Errorf("Acquire of the first manager = %v, want ErrNotReady", err)
	}
}

// A pod gets a deletion time with no annotation, from a different client.
// Done of its lease closes with the default text.
func TestDeletionTimeGivesTheNotice(t *testing.T) {
	e := newTestEnv(t, nil)
	e.usePolicies(noticePolicies)
	req := templateRef("personal", "alice")
	name := req.Ref.Name()
	l := e.acquire(req)
	defer l.Release()
	obj, err := e.client.Tracker().Get(podResource, testNamespace, name)
	if err != nil {
		t.Fatal(err)
	}
	pod := obj.(*corev1.Pod).DeepCopy()
	now := metav1.NewTime(e.clock.Now())
	pod.DeletionTimestamp = &now
	if err := e.client.Tracker().Update(podResource, pod, testNamespace); err != nil {
		t.Fatal(err)
	}
	waitDone(t, l, causeDefault)
}

// A pod fails, for example because its node has no memory. It is never ready
// again. Done of its lease closes before the next run of the reaper.
func TestFailedPodGivesTheNotice(t *testing.T) {
	e := newTestEnv(t, nil)
	e.usePolicies(noticePolicies)
	req := templateRef("personal", "alice")
	l := e.acquire(req)
	defer l.Release()
	e.setStatus(req.Ref.Name(), func(p *corev1.Pod) {
		p.Status.Phase, p.Status.Reason, p.Status.Conditions = corev1.PodFailed, "Evicted", nil
	})
	waitDone(t, l, causeDefault)
}

// A pod goes away with no event that shows a deletion time before, as after
// a delete with the grace period 0. Done of its lease closes with the
// default text.
func TestRemovalOfAPodGivesTheNotice(t *testing.T) {
	e := newTestEnv(t, nil)
	e.usePolicies(noticePolicies)
	req := templateRef("personal", "alice")
	name := req.Ref.Name()
	l := e.acquire(req)
	defer l.Release()
	if err := e.client.Tracker().Delete(podResource, testNamespace, name); err != nil {
		t.Fatal(err)
	}
	waitDone(t, l, causeDefault)
}

// The annotation comes in the key check of tryAcquire, after its first look
// at the pod. The last hold of m.mu sees the annotation and gives no lease.
func TestNoLeaseWhenTheAnnotationComesInTheKeyCheck(t *testing.T) {
	var e *testEnv
	req := templateRef("personal", "alice")
	name := req.Ref.Name()
	e = newTestEnv(t, func(c *Config) {
		c.Verify = func(context.Context, backend.Target) error {
			// A different warren process decides the stop now.
			patch := fmt.Sprintf(`{"metadata":{"annotations":{%q:"max_lifetime"}}}`, AnnotationStopReason)
			if _, err := e.client.CoreV1().Pods(testNamespace).Patch(context.Background(), name, types.MergePatchType,
				[]byte(patch), metav1.PatchOptions{}); err != nil {
				return err
			}
			for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
				if p := e.m.pod(name); p != nil && stopDecided(p) {
					break
				}
			}
			return nil
		}
	})
	e.usePolicies(noticePolicies)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	res := e.acquireAsync(ctx, e.m, req)
	waitFor(t, "pod "+name, func() bool { return e.m.pod(name) != nil })
	e.makeReady(name)
	r := <-res
	if r.err == nil {
		r.lease.Release()
		t.Fatal("Acquire gave a lease on a pod that got the annotation in the key check")
	}
	if !errors.Is(r.err, backend.ErrNotReady) {
		t.Errorf("Acquire = %v, want ErrNotReady", r.err)
	}
}

// reaperWindow starts a run of the reaper with two stops: the idle stop of
// the pod of the policy quick for the user bob, and the stop of a pod with
// an open lease. The
// run waits for the notice to that lease, until the test calls Notified. The
// function returns when the idle stop has the delete mark. It returns the
// request for the pod of quick, the open lease, and a channel that closes at
// the end of the run.
func (e *testEnv) reaperWindow() (backend.Request, backend.Lease, <-chan struct{}) {
	e.t.Helper()
	life := e.acquire(templateRef("life", "alice"))
	quick := templateRef("quick", "bob")
	e.acquire(quick).Release()
	e.clock.Advance(61 * time.Minute)
	run := make(chan struct{})
	go func() {
		defer close(run)
		e.m.Reap(context.Background())
	}()
	waitFor(e.t, "delete mark of the idle stop", func() bool { return e.deleting(quick.Ref.Name()) != "" })
	return quick, life, run
}

// A start operation in the idle stop of a reaper run waits until the pod is
// gone, and then starts a new pod. It sends no delete request.
func TestStartWaitsForAnIdleStopOfTheReaper(t *testing.T) {
	e := newTestEnv(t, func(c *Config) { c.NoticeWait = 10 * time.Second })
	e.usePolicies(noticePolicies)
	quick, life, run := e.reaperWindow()
	defer life.Release()
	name := quick.Ref.Name()
	old := e.m.pod(name).UID
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- e.m.Start(ctx, quick) }()
	select {
	case err := <-done:
		t.Fatalf("Start returned in the idle stop: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	life.Notified()
	<-run
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	waitFor(t, "new pod", func() bool { p := e.m.pod(name); return p != nil && p.UID != old })
	if n := e.podDeletes(name); n != 1 {
		t.Errorf("delete requests = %d, want only the delete of the reaper", n)
	}
}

// The delete request of an idle stop fails. A start operation that waited
// for that stop returns, and the pod operates.
func TestStartAfterAFailedIdleStop(t *testing.T) {
	e := newTestEnv(t, func(c *Config) { c.NoticeWait = 10 * time.Second })
	e.usePolicies(noticePolicies)
	var fail atomic.Bool
	fail.Store(true)
	e.failPodDeletes(&fail)
	quick, life, run := e.reaperWindow()
	defer life.Release()
	name := quick.Ref.Name()
	old := e.m.pod(name).UID
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- e.m.Start(ctx, quick) }()
	select {
	case err := <-done:
		t.Fatalf("Start returned in the idle stop: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	life.Notified()
	<-run
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if p := e.m.pod(name); p == nil || p.UID != old || stopDecided(p) {
		t.Errorf("pod after the start = %v, want the same pod with no annotation", p)
	}
}

// The delete request of an idle stop of the reaper fails. A stop operation
// and a restart operation that waited for that stop then stop the pod
// themselves. The restart starts a new pod.
func TestOperationsAfterAFailedIdleStop(t *testing.T) {
	ops := map[string]func(m *Manager, ctx context.Context, req backend.Request) error{
		"stop":    func(m *Manager, ctx context.Context, req backend.Request) error { return m.Stop(ctx, req.Ref) },
		"restart": func(m *Manager, ctx context.Context, req backend.Request) error { return m.Restart(ctx, req) },
	}
	for op, call := range ops {
		e := newTestEnv(t, func(c *Config) { c.NoticeWait = 10 * time.Second })
		e.usePolicies(noticePolicies)
		// Only the first delete request for the pod of quick fails: the
		// request of the reaper.
		name := templateRef("quick", "bob").Ref.Name()
		var failed atomic.Bool
		e.client.PrependReactor("delete", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
			if a.(k8stesting.DeleteAction).GetName() == name && failed.CompareAndSwap(false, true) {
				return true, nil, apierrors.NewInternalError(errors.New("the delete request failed"))
			}
			return false, nil, nil
		})
		quick, life, run := e.reaperWindow()
		old := e.m.pod(name).UID
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		done := make(chan error, 1)
		go func() { done <- call(e.m, ctx, quick) }()
		select {
		case err := <-done:
			t.Fatalf("%s returned in the idle stop: %v", op, err)
		case <-time.After(200 * time.Millisecond):
		}
		life.Notified()
		<-run
		if err := <-done; err != nil {
			t.Fatalf("%s: %v", op, err)
		}
		cancel()
		if n := e.podDeletes(name); n != 2 {
			t.Errorf("%s: delete requests = %d, want the failed request of the reaper and one more", op, n)
		}
		if op == "restart" {
			waitFor(t, "new pod", func() bool { p := e.m.pod(name); return p != nil && p.UID != old })
		} else {
			waitFor(t, "stop of the pod", func() bool { p := e.m.pod(name); return p == nil || p.UID != old })
		}
		life.Release()
	}
}

// A pod with the annotation and no deletion time: the reaper deletes it with
// the reason of the annotation. A value that warren does not know gives the
// reason other.
func TestReaperCompletesADecidedStop(t *testing.T) {
	logs := &syncBuffer{}
	m := metrics.New("test")
	e := newTestEnv(t, func(c *Config) {
		c.Logger = slog.New(slog.NewTextHandler(logs, nil))
		c.Metrics = m
	})
	e.usePolicies(noticePolicies)
	for value, reason := range map[string]string{"max_lifetime": "max_lifetime", "made-up value": "other"} {
		req := templateRef("personal", "user-"+reason)
		name := req.Ref.Name()
		e.acquire(req).Release()
		e.markPod(e.m, name, value)
		e.m.Reap(context.Background())
		waitFor(t, "stop by the reaper", func() bool { return e.m.pod(name) == nil })
		// The first reason stays: the reaper writes no annotation.
		if patches, _ := e.stopPatches(name); len(patches) != 1 {
			t.Errorf("%s: annotation writes = %d, want only the write of the test", value, len(patches))
		}
		if !strings.Contains(logs.String(), `msg="sandbox deleted" log=audit sandbox=`+name+` reason=`+reason+" ") {
			t.Errorf("%s: no audit record with the reason %s:\n%s", value, reason, logs)
		}
		if want := `warren_sandbox_reaps_total{reason="` + reason + `"} 1`; !strings.Contains(metricsText(m), want) {
			t.Errorf("%s: the metrics have not %q", value, want)
		}
	}
	if strings.Contains(logs.String(), "made-up") || strings.Contains(metricsText(m), "made-up") {
		t.Error("a value of the annotation that warren does not know is in the log or in the metrics")
	}
}

// The idle stop writes no annotation. Each other stop writes it before the
// delete request.
func TestOnlyADecidedStopWritesTheAnnotation(t *testing.T) {
	e := newTestEnv(t, nil)
	e.usePolicies(noticePolicies)
	idle := templateRef("quick", "alice")
	e.acquire(idle).Release()
	e.clock.Advance(3 * time.Minute)
	e.m.Reap(context.Background())
	waitFor(t, "idle stop", func() bool { return e.m.pod(idle.Ref.Name()) == nil })
	if patches, deletes := e.stopPatches(idle.Ref.Name()); len(patches) != 0 || len(deletes) != 1 {
		t.Errorf("idle stop: annotation writes = %d, delete requests = %d; want 0 and 1", len(patches), len(deletes))
	}

	for _, reason := range []string{"api", "max_lifetime", "no_policy"} {
		req := templateRef("personal", "user-"+reason)
		name := req.Ref.Name()
		e.acquire(req).Release()
		if err := e.m.deletePod(context.Background(), e.m.pod(name), reason, false); err != nil {
			t.Fatal(err)
		}
		patches, deletes := e.stopPatches(name)
		if len(patches) != 1 || len(deletes) != 1 || patches[0] > deletes[0] {
			t.Errorf("%s: annotation writes at %v, delete requests at %v; want one write before one delete", reason, patches, deletes)
		}
	}
}

// The write of the annotation fails with a server error. The log has one
// record, Done of the open lease closes, and the delete request follows.
func TestAnnotationWriteFailsWithAServerError(t *testing.T) {
	logs := &syncBuffer{}
	e := newTestEnv(t, func(c *Config) { c.Logger = slog.New(slog.NewTextHandler(logs, nil)) })
	e.usePolicies(noticePolicies)
	req := templateRef("personal", "alice")
	name := req.Ref.Name()
	l := e.acquire(req)
	defer l.Release()
	e.client.PrependReactor("patch", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if strings.Contains(string(a.(k8stesting.PatchAction).GetPatch()), AnnotationStopReason) {
			return true, nil, apierrors.NewInternalError(errors.New("the patch failed"))
		}
		return false, nil, nil
	})
	if err := e.m.Stop(context.Background(), req.Ref); err != nil {
		t.Fatal(err)
	}
	waitDone(t, l, causeAPI)
	if n := e.podDeletes(name); n != 1 {
		t.Errorf("delete requests = %d, want 1", n)
	}
	if n := strings.Count(logs.String(), "cannot write the stop reason to a sandbox"); n != 1 {
		t.Errorf("log records = %d, want 1:\n%s", n, logs)
	}
}

// The write of the annotation gets the status "not found", or the status
// 422 for a new pod with the same name. No delete request follows, and the
// stop gives no error. The delete mark is empty, the new pod has no
// annotation, and Acquire on the new pod gives a lease.
func TestAnnotationWriteForAPodThatIsGone(t *testing.T) {
	for _, newPodFirst := range []bool{false, true} {
		e := newTestEnv(t, nil)
		e.usePolicies(noticePolicies)
		req := templateRef("personal", "alice")
		name := req.Ref.Name()
		e.acquire(req).Release()
		old := e.m.pod(name)
		if err := e.client.CoreV1().Pods(testNamespace).Delete(context.Background(), name, metav1.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "pod gone from the cache", func() bool { return e.m.pod(name) == nil })
		var l backend.Lease
		if newPodFirst {
			// The patch for the old pod gets the status 422.
			l = e.acquire(req)
		}
		if err := e.m.deletePod(context.Background(), old, "api", false); err != nil {
			t.Errorf("new pod %v: deletePod = %v, want nil", newPodFirst, err)
		}
		if n := e.podDeletes(name); n != 1 {
			t.Errorf("new pod %v: delete requests = %d, want only the delete of the test", newPodFirst, n)
		}
		if d := e.deleting(name); d != "" {
			t.Errorf("new pod %v: delete mark = %q, want empty", newPodFirst, d)
		}
		if l == nil {
			l = e.acquire(req)
		}
		if p := e.m.pod(name); p == nil || p.UID == old.UID || stopDecided(p) {
			t.Errorf("new pod %v: the new pod has the annotation, or is the old pod: %v", newPodFirst, p)
		}
		if isDone(l) {
			t.Errorf("new pod %v: Done of the lease on the new pod closed", newPodFirst)
		}
		other, err := e.m.Acquire(context.Background(), req)
		if err != nil {
			t.Errorf("new pod %v: Acquire on the new pod = %v", newPodFirst, err)
		} else {
			other.Release()
		}
		l.Release()
	}
}

// The context ends in the wait for the notice. The delete request comes
// immediately, and it fails. The pod keeps the annotation, and the next run
// of the reaper deletes it.
func TestContextEndsInTheWaitForTheNotice(t *testing.T) {
	e := newTestEnv(t, func(c *Config) { c.NoticeWait = 10 * time.Second })
	e.usePolicies(noticePolicies)
	req := templateRef("personal", "alice")
	name := req.Ref.Name()
	l := e.acquire(req)
	defer l.Release()
	// The simulated API server does not examine the context of a request.
	var fail atomic.Bool
	fail.Store(true)
	e.failPodDeletes(&fail)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-l.Done()
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	if err := e.m.deletePod(ctx, e.m.pod(name), "api", false); err == nil {
		t.Error("deletePod = nil, want the error of the delete request")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("the stop took %v, want the end of the context", d)
	}
	if n := e.podDeletes(name); n != 1 {
		t.Errorf("delete requests = %d, want 1", n)
	}
	waitFor(t, "annotation in the cache", func() bool { p := e.m.pod(name); return p != nil && stopDecided(p) })
	fail.Store(false)
	e.m.Reap(context.Background())
	waitFor(t, "stop by the reaper", func() bool { return e.m.pod(name) == nil })
}

// A start operation for a pod that has the annotation waits until the pod
// is gone, and then starts a new pod. It sends no delete request. Before
// the deletion time, the other readers of the cache see a pod that
// operates.
func TestStartWaitsForADecidedStop(t *testing.T) {
	e := newTestEnv(t, nil)
	e.usePolicies(noticePolicies)
	req := templateRef("personal", "alice")
	name := req.Ref.Name()
	e.acquire(req).Release()
	old := e.m.pod(name).UID
	e.markPod(e.m, name, "max_lifetime")

	if s := e.m.InstanceStatus(req.Ref); s != StatusRunning {
		t.Errorf("status = %q, want running", s)
	}
	if list := e.m.Instances("personal"); len(list) != 1 || list[0].Status != StatusRunning {
		t.Errorf("instances = %+v, want one that is running", list)
	}
	e.m.mu.Lock()
	owner, total := e.m.countLocked(ownerDigest("alice"))
	e.m.mu.Unlock()
	if owner != 1 || total != 1 {
		t.Errorf("count = %d and %d, want 1 and 1", owner, total)
	}

	done := make(chan error, 1)
	go func() { done <- e.m.Start(context.Background(), req) }()
	select {
	case err := <-done:
		t.Fatalf("Start returned before the pod was gone: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	if n := e.podDeletes(name); n != 0 {
		t.Fatalf("the start operation sent %d delete requests", n)
	}
	// The process that decided the stop deletes the pod.
	if err := e.client.CoreV1().Pods(testNamespace).Delete(context.Background(), name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	waitFor(t, "new pod", func() bool { p := e.m.pod(name); return p != nil && p.UID != old })
	if n := e.podDeletes(name); n != 1 {
		t.Errorf("delete requests = %d, want only the delete of the test", n)
	}
}

// Cases E62 and E86 of the end-to-end test apply the answer to Q8 to the
// text of their reason. Thus the constants of the test program must be the
// texts that warren sends for these reasons.
func TestEndToEndCauseTexts(t *testing.T) {
	src, err := os.ReadFile("../../test/e2e/openwebui.py")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(src), "\n")
	for name, reason := range map[string]string{"MAX_LIFETIME_TEXT": "max_lifetime", "TEMPLATE_DELETED_TEXT": "template_deleted"} {
		line := name + " = " + strconv.Quote(causeText(reason))
		if !slices.Contains(lines, line) {
			t.Errorf("test/e2e/openwebui.py does not have the line %s", line)
		}
	}
}

// The reply of the stop operation is the status after Stop returned. The
// watch event of the delete comes some time after the reply of the API
// server, and Stop waits for it.
func TestStatusAfterAStop(t *testing.T) {
	e := newTestEnv(t, nil)
	req := templateRef("personal", "alice")
	for i := range 20 {
		e.acquire(req).Release()
		if err := e.m.Stop(context.Background(), req.Ref); err != nil {
			t.Fatal(err)
		}
		if got := e.m.InstanceStatus(req.Ref); got != StatusStopped {
			t.Fatalf("stop %d: status = %q, want %q", i+1, got, StatusStopped)
		}
		for _, item := range e.m.Instances("personal") {
			if item.Status != StatusStopped {
				t.Fatalf("stop %d: the list has the status %q", i+1, item.Status)
			}
		}
	}
}

// The watch shows no event for a delete request that the API server
// accepted. The stop is successful, and Stop returns after stopEventWait. It
// returns earlier when the client goes away.
func TestStopWithNoWatchEvent(t *testing.T) {
	e := newTestEnv(t, nil)
	req := templateRef("personal", "alice")
	e.acquire(req).Release()
	e.client.PrependReactor("delete", "pods", func(k8stesting.Action) (bool, runtime.Object, error) { return true, nil, nil })
	start := time.Now()
	if err := e.m.Stop(context.Background(), req.Ref); err != nil {
		t.Errorf("Stop = %v, want nil", err)
	}
	if d := time.Since(start); d < stopEventWait || d > stopEventWait+2*time.Second {
		t.Errorf("the stop took %v, want approximately %v", d, stopEventWait)
	}
	req = templateRef("personal", "bob")
	e.acquire(req).Release()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start = time.Now()
	if err := e.m.Stop(ctx, req.Ref); err != nil {
		t.Errorf("Stop whose client goes away = %v, want nil", err)
	}
	if d := time.Since(start); d >= stopEventWait {
		t.Errorf("the stop whose client goes away took %v", d)
	}
}

// refusePodPatches makes the simulated API server refuse each patch of a pod
// with an error, as an admission step does for a pod that violates a rule.
func (e *testEnv) refusePodPatches(err error) {
	e.client.PrependReactor("patch", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, err
	})
}

// An admission policy that a pod violates can refuse the write of the
// annotation with the status 422, or an API server can give a conflict. The
// pod with the same UID still exists, thus the stop continues with one
// delete request, and the log has one warning.
func TestAnnotationRefusedByAnAdmissionPolicy(t *testing.T) {
	for name, fault := range map[string]error{
		"422": apierrors.NewInvalid(corev1.SchemeGroupVersion.WithKind("Pod").GroupKind(), "x",
			field.ErrorList{field.Invalid(field.NewPath("spec"), "x", "a rule of the administrator")}),
		"409": apierrors.NewConflict(corev1.Resource("pods"), "x", errors.New("a rule of the administrator")),
	} {
		for _, stop := range []string{"operation", "failed", "no_policy"} {
			t.Run(name+"/"+stop, func(t *testing.T) {
				logs := &syncBuffer{}
				e := newTestEnv(t, func(c *Config) { c.Logger = slog.New(slog.NewTextHandler(logs, nil)) })
				req := userRef("alice")
				sandbox := req.Ref.Name()
				e.acquire(req).Release()
				e.refusePodPatches(fault)
				switch stop {
				case "operation":
					ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
					defer cancel()
					if err := e.m.Stop(ctx, req.Ref); err != nil {
						t.Errorf("Stop = %v, want nil", err)
					}
				case "failed":
					e.failPod(sandbox)
					e.m.Reap(context.Background())
				case "no_policy":
					e.usePolicies("policies:\n  - {id: other, name: Other, scope: user}\n")
					e.m.Reap(context.Background())
				}
				if patches, deletes := e.stopPatches(sandbox); len(patches) != 1 || len(deletes) != 1 {
					t.Errorf("annotation writes = %d, delete requests = %d; want 1 and 1", len(patches), len(deletes))
				}
				if n := strings.Count(logs.String(), "cannot write the stop reason to a sandbox"); n != 1 {
					t.Errorf("warnings = %d, want 1:\n%s", n, logs)
				}
				waitFor(t, "stop", func() bool { return e.m.pod(sandbox) == nil })
			})
		}
	}
}

// Kubernetes refuses the write of the annotation and the delete request of a
// pod quickly. A failed delete wakes the callers that wait, but the caller
// that failed waits for pollInterval before its next attempt.
func TestRefusedPodDeleteHasAPause(t *testing.T) {
	refuse := func(e *testEnv) {
		fault := apierrors.NewInternalError(errors.New("the webhook does not answer"))
		e.refusePodPatches(fault)
		e.client.PrependReactor("delete", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
			time.Sleep(5 * time.Millisecond)
			return true, nil, fault
		})
	}
	const wait = 2500 * time.Millisecond
	check := func(t *testing.T, e *testEnv, name string) {
		t.Helper()
		// One attempt at the start, and one each second.
		if n := e.podDeletes(name); n < 2 || n > 4 {
			t.Errorf("delete requests in %v = %d, want 2 to 4", wait, n)
		}
	}
	t.Run("delete of a template", func(t *testing.T) {
		t.Parallel()
		e := newTestEnv(t, nil)
		e.makeTemplatePod("wr-a", "tpl-a", "user", false)
		refuse(e)
		ctx, cancel := context.WithTimeout(context.Background(), wait)
		defer cancel()
		if pods, _, _, err := e.m.DeleteTemplate(ctx, "tpl-a"); pods != 1 || err != nil {
			t.Errorf("DeleteTemplate = %d pods, %v; want 1 and no error", pods, err)
		}
		check(t, e, "wr-a")
	})
	t.Run("request for a failed pod", func(t *testing.T) {
		t.Parallel()
		e := newTestEnv(t, nil)
		req := userRef("alice")
		e.acquire(req).Release()
		e.failPod(req.Ref.Name())
		refuse(e)
		ctx, cancel := context.WithTimeout(context.Background(), wait)
		defer cancel()
		if _, err := e.m.Acquire(ctx, req); !errors.Is(err, backend.ErrNotReady) {
			t.Errorf("Acquire = %v, want ErrNotReady", err)
		}
		check(t, e, req.Ref.Name())
	})
	t.Run("request for a pod that refuses its key", func(t *testing.T) {
		t.Parallel()
		e := newTestEnv(t, func(c *Config) {
			c.Verify = func(context.Context, backend.Target) error { return errBadKey }
		})
		req := userRef("alice")
		refuse(e)
		ctx, cancel := context.WithTimeout(context.Background(), wait)
		defer cancel()
		res := e.acquireAsync(ctx, e.m, req)
		waitFor(t, "pod", func() bool { return e.m.pod(req.Ref.Name()) != nil })
		e.makeReady(req.Ref.Name())
		// The pod counts one time. Thus the request gets no error about the
		// key, and it waits.
		if err := (<-res).err; !errors.Is(err, backend.ErrNotReady) {
			t.Errorf("Acquire = %v, want ErrNotReady", err)
		}
		check(t, e, req.Ref.Name())
	})
}
