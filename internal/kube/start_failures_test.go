package kube

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation/field"
	k8stesting "k8s.io/client-go/testing"

	"github.com/coderpunch/warren/internal/backend"
	"github.com/coderpunch/warren/internal/metrics"
)

// The tests of the count of start failures (docs/specs/07-kata-microvm.md,
// sections 5.3 and 6.1).

// startFailedText is the message of the record of startFailed.
const startFailedText = "a sandbox did not start"

// failureEnv is newTestEnv with a log in JSON form.
func failureEnv(t *testing.T) (*testEnv, *syncBuffer) {
	t.Helper()
	logs := &syncBuffer{}
	e := newTestEnv(t, func(c *Config) { c.Logger = slog.New(slog.NewJSONHandler(logs, nil)) })
	return e, logs
}

// failureCount returns the count of start failures of a sandbox.
func (e *testEnv) failureCount(name string) int {
	e.m.mu.Lock()
	defer e.m.mu.Unlock()
	return e.m.startFailures[name].count
}

// startNoLease starts the pod of a sandbox with the start operation. The
// pod gives no lease.
func (e *testEnv) startNoLease(req backend.Request) string {
	e.t.Helper()
	name := req.Ref.Name()
	if err := e.m.Start(context.Background(), req); err != nil {
		e.t.Fatalf("Start: %v", err)
	}
	waitFor(e.t, "pod "+name, func() bool { return e.m.pod(name) != nil })
	return name
}

// failPod gives a pod the phase Failed on a node, with the reason and the
// message of Kubernetes.
func (e *testEnv) failPod(name string) {
	e.t.Helper()
	e.setStatus(name, func(p *corev1.Pod) {
		p.Spec.NodeName = "node-a"
		p.Status.Phase = corev1.PodFailed
		p.Status.Reason = "Evicted"
		p.Status.Message = "The node was low on resource: ephemeral-storage."
	})
	waitFor(e.t, "failed phase in the cache", func() bool { p := e.m.pod(name); return p != nil && podTerminal(p) })
}

// A pod with the phase Failed and no lease is one start failure, for each of
// the three callers that delete such a pod. The record has the reason and
// the message of Kubernetes.
func TestFailedPodIsAStartFailure(t *testing.T) {
	callers := map[string]func(e *testEnv, req backend.Request){
		"tryAcquire": func(e *testEnv, req backend.Request) {
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			_, _ = e.m.Acquire(ctx, req)
		},
		"Reap": func(e *testEnv, _ backend.Request) { e.m.Reap(context.Background()) },
		"startBy": func(e *testEnv, req backend.Request) {
			if err := e.m.Start(context.Background(), req); err != nil {
				e.t.Errorf("Start: %v", err)
			}
		},
	}
	for caller, call := range callers {
		t.Run(caller, func(t *testing.T) {
			e, logs := failureEnv(t)
			req := templateRef("tuned", "alice")
			name := e.startNoLease(req)
			e.failPod(name)
			if p := e.m.pod(name); p.Spec.NodeName != "node-a" {
				t.Fatalf("node of the pod = %q", p.Spec.NodeName)
			}
			call(e, req)
			waitFor(t, "record", func() bool { return len(logRecords(t, logs, startFailedText)) > 0 })
			time.Sleep(20 * time.Millisecond)
			list := logRecords(t, logs, startFailedText)
			if len(list) != 1 {
				t.Fatalf("records = %v, want 1", list)
			}
			r := list[0]
			want := map[string]any{
				"level": "WARN", "sandbox": name, "template": "tuned", "runtime_class": "gvisor", "node": "node-a",
				"reason": "failed", "count": 1.0, "pod_reason": "Evicted", "pod_message": "The node was low on resource: ephemeral-storage.",
			}
			for k, v := range want {
				if r[k] != v {
					t.Errorf("field %s = %v, want %v", k, r[k], v)
				}
			}
			if _, ok := r["conditions"]; ok {
				t.Errorf("the record of the reason failed has conditions: %v", r)
			}
			if n := e.failureCount(name); n != 1 {
				t.Errorf("count = %d, want 1", n)
			}
		})
	}
}

// Two callers delete one failed pod at the same time: one record, and the
// count gets 1 more. A later stop of the pod that is gone does not count.
func TestTwoCallersDeleteOneFailedPod(t *testing.T) {
	e, logs := failureEnv(t)
	req := userRef("alice")
	name := e.startNoLease(req)
	e.failPod(name)
	pod := e.m.pod(name)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = e.m.deletePod(context.Background(), pod, "failed", false)
		}()
	}
	wg.Wait()
	waitFor(t, "delete of the pod", func() bool { return e.m.pod(name) == nil })
	_ = e.m.deletePod(context.Background(), pod, "failed", false)
	if list := logRecords(t, logs, startFailedText); len(list) != 1 {
		t.Errorf("records = %v, want 1", list)
	}
	if n := e.failureCount(name); n != 1 {
		t.Errorf("count = %d, want 1", n)
	}
}

// Each pod counts one time (docs/specs/07-kata-microvm.md, section 5.3,
// item 4), also in the two cases that TestTwoCallersDeleteOneFailedPod does
// not show.
func TestEachPodCountsOneTime(t *testing.T) {
	// A second stop after a failed delete request does not count again: the
	// state of the sandbox has the UID of the pod in the field failed. The
	// annotation of the stop reason also fails one time. Thus only the
	// field failed keeps the second stop from the count.
	t.Run("second stop after a failed delete", func(t *testing.T) {
		e, logs := failureEnv(t)
		name := e.startNoLease(userRef("alice"))
		e.failPod(name)
		pod := e.m.pod(name)
		var patches, deletes atomic.Int32
		e.client.PrependReactor("patch", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
			if patches.Add(1) == 1 {
				return true, nil, apierrors.NewInternalError(errors.New("the server is not available"))
			}
			return false, nil, nil
		})
		e.client.PrependReactor("delete", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
			if deletes.Add(1) == 1 {
				return true, nil, apierrors.NewInternalError(errors.New("the server is not available"))
			}
			return false, nil, nil
		})
		if err := e.m.deletePod(context.Background(), pod, "failed", false); err == nil {
			t.Fatal("the first stop gave no error of the delete request")
		}
		if cur := e.m.pod(name); cur == nil || stopDecided(cur) {
			t.Fatalf("pod in the cache after the first stop = %v, want the pod with no stop reason", cur)
		}
		if err := e.m.deletePod(context.Background(), pod, "failed", false); err != nil {
			t.Fatalf("second stop: %v", err)
		}
		if n := deletes.Load(); n != 2 {
			t.Errorf("delete requests = %d, want 2", n)
		}
		waitFor(t, "delete of the pod", func() bool { return e.m.pod(name) == nil })
		if list := logRecords(t, logs, startFailedText); len(list) != 1 {
			t.Errorf("records = %v, want 1", list)
		}
		if n := e.failureCount(name); n != 1 {
			t.Errorf("count = %d, want 1", n)
		}
	})

	// A previous warren process decided the stop of a failed pod and wrote
	// the annotation of the stop reason. The stop of this process does not
	// count. The pod of the caller is older and has no annotation: the
	// annotation in the cache is sufficient.
	t.Run("stop that a previous process decided", func(t *testing.T) {
		e, logs := failureEnv(t)
		name := e.startNoLease(userRef("alice"))
		e.failPod(name)
		pod := e.m.pod(name)
		pods := e.client.CoreV1().Pods(testNamespace)
		cur, err := pods.Get(context.Background(), name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if cur.Annotations == nil {
			cur.Annotations = map[string]string{}
		}
		cur.Annotations[AnnotationStopReason] = "failed"
		if _, err := pods.Update(context.Background(), cur, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "stop reason in the cache", func() bool { p := e.m.pod(name); return p != nil && stopDecided(p) })
		if stopDecided(pod) {
			t.Fatal("the pod of the caller has the stop reason")
		}
		if err := e.m.deletePod(context.Background(), pod, "failed", false); err != nil {
			t.Fatalf("stop: %v", err)
		}
		waitFor(t, "delete of the pod", func() bool { return e.m.pod(name) == nil })
		if list := logRecords(t, logs, startFailedText); len(list) != 0 {
			t.Errorf("records = %v, want none", list)
		}
		if n := e.failureCount(name); n != 0 {
			t.Errorf("count = %d, want 0", n)
		}
	})
}

// A pod that the reaper stops with the reason start_error or not_ready, and
// that gave no lease, is a start failure. The record of not_ready has the
// conditions that are not true and the reasons of the containers that wait.
func TestStartErrorAndNotReadyAreStartFailures(t *testing.T) {
	t.Run("start_error", func(t *testing.T) {
		e, logs := failureEnv(t)
		name := e.startNoLease(userRef("alice"))
		e.setStatus(name, func(p *corev1.Pod) {
			p.Status.Phase = corev1.PodRunning
			p.Status.ContainerStatuses = []corev1.ContainerStatus{{
				Name:  containerName,
				State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff", Message: "back-off"}},
			}}
		})
		waitFor(t, "status in the cache", func() bool { return len(e.m.pod(name).Status.ContainerStatuses) == 1 })
		e.m.Reap(context.Background())
		e.clock.Advance(startErrorAfter + time.Second)
		e.m.Reap(context.Background())
		waitFor(t, "delete of the pod", func() bool { return e.m.pod(name) == nil })
		list := logRecords(t, logs, startFailedText)
		if len(list) != 1 || list[0]["reason"] != "start_error" || list[0]["count"] != 1.0 {
			t.Fatalf("records = %v", list)
		}
		// The record of startError gives the cause.
		if causes := logRecords(t, logs, "the container of a sandbox cannot start. Examine the image, the command, and the user ID of the policy."); len(causes) != 1 {
			t.Errorf("records of startError = %v", causes)
		}
	})
	t.Run("not_ready", func(t *testing.T) {
		e, logs := failureEnv(t)
		name := e.startNoLease(userRef("alice"))
		e.setStatus(name, func(p *corev1.Pod) {
			p.Spec.NodeName = "node-b"
			p.Status.Phase = corev1.PodPending
			p.Status.Conditions = []corev1.PodCondition{
				{Type: corev1.PodScheduled, Status: corev1.ConditionTrue},
				{Type: corev1.PodReadyToStartContainers, Status: corev1.ConditionFalse, Reason: "", Message: ""},
				{Type: corev1.PodReady, Status: corev1.ConditionFalse, Reason: "ContainersNotReady", Message: "containers with unready status: [terminal]"},
			}
			p.Status.ContainerStatuses = []corev1.ContainerStatus{{
				Name:  containerName,
				State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}},
			}}
		})
		waitFor(t, "status in the cache", func() bool { return len(e.m.pod(name).Status.Conditions) == 3 })
		e.clock.Advance(e.m.cfg.StartTimeout + time.Second)
		e.m.Reap(context.Background())
		waitFor(t, "delete of the pod", func() bool { return e.m.pod(name) == nil })
		list := logRecords(t, logs, startFailedText)
		if len(list) != 1 {
			t.Fatalf("records = %v", list)
		}
		r := list[0]
		if r["reason"] != "not_ready" || r["node"] != "node-b" || r["runtime_class"] != "" || r["count"] != 1.0 {
			t.Errorf("record = %v", r)
		}
		conditions, _ := r["conditions"].([]any)
		if len(conditions) != 2 || conditions[0] != "PodReadyToStartContainers=: " ||
			conditions[1] != "Ready=ContainersNotReady: containers with unready status: [terminal]" {
			t.Errorf("conditions = %v", r["conditions"])
		}
		if waiting, _ := r["waiting"].([]any); len(waiting) != 1 || waiting[0] != "ContainerCreating" {
			t.Errorf("waiting = %v", r["waiting"])
		}
		if _, ok := r["pod_reason"]; ok {
			t.Errorf("the record of not_ready has pod_reason: %v", r)
		}
	})
}

// refuseCreates makes the simulated API server refuse each create request
// of a sandbox pod with err. It returns the function that counts the create
// requests of sandbox pods.
func (e *testEnv) refuseCreates(err error) func() int {
	var mu sync.Mutex
	n := 0
	e.client.PrependReactor("create", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		pod := a.(k8stesting.CreateAction).GetObject().(*corev1.Pod)
		if pod.Labels[LabelManagedBy] != ManagedByValue {
			return false, nil, nil
		}
		mu.Lock()
		n++
		mu.Unlock()
		return true, nil, err
	})
	return func() int {
		mu.Lock()
		defer mu.Unlock()
		return n
	}
}

var podsResource = schema.GroupResource{Resource: "pods"}

// Kubernetes refuses the create request with the status 403 or 422: the
// count gets 1 more, and the record has the reason refused, the class of
// the policy, no node, and the message of the API. The status 409 or 500
// does not count.
func TestRefusedCreateIsAStartFailure(t *testing.T) {
	cases := map[string]struct {
		err   error
		count bool
	}{
		"403": {apierrors.NewForbidden(podsResource, "x", errors.New("runtimeclass.node.k8s.io \"kata\" not found")), true},
		"422": {apierrors.NewInvalid(schema.GroupKind{Kind: "Pod"}, "x", field.ErrorList{field.Invalid(field.NewPath("spec"), "", "bad")}), true},
		"409": {apierrors.NewConflict(podsResource, "x", errors.New("conflict")), false},
		"500": {apierrors.NewInternalError(errors.New("etcd")), false},
	}
	for status, c := range cases {
		t.Run(status, func(t *testing.T) {
			e, logs := failureEnv(t)
			e.refuseCreates(c.err)
			req := templateRef("tuned", "alice")
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_, err := e.m.Acquire(ctx, req)
			if err == nil || errors.Is(err, backend.ErrStartFailed) || errors.Is(err, backend.ErrNotReady) {
				t.Fatalf("Acquire = %v, want the error of this time", err)
			}
			list := logRecords(t, logs, startFailedText)
			if !c.count {
				if len(list) != 0 || e.failureCount(req.Ref.Name()) != 0 {
					t.Errorf("records = %v, want none", list)
				}
				return
			}
			if len(list) != 1 {
				t.Fatalf("records = %v, want 1", list)
			}
			r := list[0]
			if r["reason"] != "refused" || r["runtime_class"] != "gvisor" || r["node"] != "" || r["template"] != "tuned" ||
				r["count"] != 1.0 || r["error"] != c.err.Error() {
				t.Errorf("record = %v", r)
			}
			if e.failureCount(req.Ref.Name()) != 1 {
				t.Error("the count did not get 1 more")
			}
			if len(e.secrets()) != 0 {
				t.Error("the Secret of the refused start stays")
			}
		})
	}
}

// A refusal with the status 403 and the text of a full quota is event A.
// After 2 such refusals, the next request gets ErrStartFailed, and warren
// sends no create request.
func TestFullQuotaGivesTheWait(t *testing.T) {
	e, _ := failureEnv(t)
	creates := e.refuseCreates(apierrors.NewForbidden(podsResource, "x",
		errors.New("exceeded quota: sandboxes, requested: requests.memory=1Gi, used: requests.memory=8Gi, limited: requests.memory=8Gi")))
	req := userRef("alice")
	for i := range 2 {
		if _, err := e.m.Acquire(context.Background(), req); err == nil || errors.Is(err, backend.ErrStartFailed) {
			t.Fatalf("request %d: %v", i+1, err)
		}
	}
	if _, err := e.m.Acquire(context.Background(), req); !errors.Is(err, backend.ErrStartFailed) {
		t.Errorf("third request = %v, want ErrStartFailed", err)
	}
	if n := creates(); n != 2 {
		t.Errorf("create requests = %d, want 2", n)
	}
}

// A request waits in Acquire, and two pods of its sandbox fail in sequence
// with the phase Failed: the request gets ErrStartFailed, and warren makes
// no third pod.
func TestRequestThatWaitsWhileTwoPodsFail(t *testing.T) {
	e, _ := failureEnv(t)
	req := userRef("alice")
	name := req.Ref.Name()
	stop := make(chan struct{})
	defer close(stop)
	// A kubelet that gives each new pod the phase Failed.
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
			}
			if p := e.m.pod(name); p != nil && !podTerminal(p) && p.DeletionTimestamp == nil {
				pods := e.client.CoreV1().Pods(testNamespace)
				if live, err := pods.Get(context.Background(), name, metav1.GetOptions{}); err == nil {
					live.Status.Phase = corev1.PodFailed
					_, _ = pods.UpdateStatus(context.Background(), live, metav1.UpdateOptions{})
				}
			}
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := e.m.Acquire(ctx, req); !errors.Is(err, backend.ErrStartFailed) {
		t.Fatalf("Acquire = %v, want ErrStartFailed", err)
	}
	if n := e.creates(); n != 2 {
		t.Errorf("pods made = %d, want 2", n)
	}
	if n := e.failureCount(name); n != 2 {
		t.Errorf("count = %d, want 2", n)
	}
}

// Two start failures in sequence: a request in the wait gets
// ErrStartFailed, and warren makes no pod. The wait is 5 seconds after 2
// failures. After the wait, the next request makes a pod.
func TestWaitAfterTwoStartFailures(t *testing.T) {
	e, _ := failureEnv(t)
	req := userRef("alice")
	name := req.Ref.Name()
	e.m.startFailed(name, "personal", "", "", "failed")
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	_, _ = e.m.Acquire(ctx, req)
	cancel()
	if e.creates() != 1 {
		t.Fatalf("a count of 1 gave a wait: pods made = %d", e.creates())
	}
	e.failPod(name)
	e.m.Reap(context.Background())
	waitFor(t, "delete of the failed pod", func() bool { return e.m.pod(name) == nil })
	if n := e.failureCount(name); n != 2 {
		t.Fatalf("count = %d, want 2", n)
	}
	before := e.creates()
	if _, err := e.m.Acquire(context.Background(), req); !errors.Is(err, backend.ErrStartFailed) {
		t.Errorf("request in the wait = %v, want ErrStartFailed", err)
	}
	e.clock.Advance(4 * time.Second)
	if _, err := e.m.Acquire(context.Background(), req); !errors.Is(err, backend.ErrStartFailed) {
		t.Errorf("request after 4 seconds = %v, want ErrStartFailed", err)
	}
	if e.creates() != before {
		t.Errorf("warren made a pod in the wait")
	}
	e.clock.Advance(time.Second)
	ctx, cancel = context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := e.m.Acquire(ctx, req); errors.Is(err, backend.ErrStartFailed) {
		t.Errorf("request after the wait = %v", err)
	}
	if e.creates() != before+1 {
		t.Errorf("pods made after the wait = %d, want 1", e.creates()-before)
	}
}

// backoff gives the waits of this time for a sandbox that refuses its key:
// no wait for a count of less than 2, 5 seconds for 2, 2 times longer for
// each more failure, and a maximum of 5 minutes. The count of start
// failures uses the same function.
func TestBackoff(t *testing.T) {
	for count, want := range map[int]time.Duration{
		0: 0, 1: 0, 2: 5 * time.Second, 3: 10 * time.Second, 4: 20 * time.Second, 5: 40 * time.Second,
		6: 80 * time.Second, 7: 160 * time.Second, 8: 5 * time.Minute, 9: 5 * time.Minute, 100: 5 * time.Minute,
	} {
		if got := backoff(count); got != want {
			t.Errorf("backoff(%d) = %v, want %v", count, got, want)
		}
	}
}

// The start operation of the management API in the wait returns
// ErrStartFailed, and warren makes no pod. The restart operation also
// obeys the wait.
func TestStartOperationInTheWait(t *testing.T) {
	e, _ := failureEnv(t)
	req := userRef("alice")
	name := req.Ref.Name()
	e.m.startFailed(name, "personal", "", "", "failed")
	e.m.startFailed(name, "personal", "", "", "failed")
	if err := e.m.Start(context.Background(), req); !errors.Is(err, backend.ErrStartFailed) {
		t.Errorf("Start = %v, want ErrStartFailed", err)
	}
	if err := e.m.Restart(context.Background(), req); !errors.Is(err, backend.ErrStartFailed) {
		t.Errorf("Restart = %v, want ErrStartFailed", err)
	}
	if n := e.creates(); n != 0 {
		t.Errorf("pods made = %d, want 0", n)
	}
}

// A restart operation in the wait, for a sandbox with a pod: Restart
// examines the wait before it stops the pod. It returns ErrStartFailed, the
// reply of startBy, and the pod continues. Warren makes no new pod. After
// the wait, the restart stops the pod and starts a new one
// (docs/specs/07-kata-microvm.md, section 5.3, item 10, and open item O23).
func TestRestartInTheWaitKeepsThePod(t *testing.T) {
	e, logs := failureEnv(t)
	req := userRef("alice")
	name := req.Ref.Name()
	e.acquire(req).Release()
	uid := e.m.pod(name).UID
	// The lease removed the count. Two start failures after it give the
	// wait.
	e.m.startFailed(name, "personal", "", "", "failed")
	e.m.startFailed(name, "personal", "", "", "failed")
	before := e.creates()
	if err := e.m.Restart(context.Background(), req); !errors.Is(err, backend.ErrStartFailed) {
		t.Fatalf("Restart = %v, want ErrStartFailed", err)
	}
	if n := e.podDeletes(name); n != 0 {
		t.Errorf("delete requests for the pod = %d, want 0", n)
	}
	if p := e.m.pod(name); p == nil || p.UID != uid || p.DeletionTimestamp != nil || stopDecided(p) {
		t.Errorf("pod after the restart in the wait = %+v, want the same pod with no stop", p)
	}
	if n := e.creates() - before; n != 0 {
		t.Errorf("pods made in the wait = %d, want 0", n)
	}
	if strings.Contains(logs.String(), `"reason":"api_restart"`) {
		t.Errorf("a record with the reason api_restart in the wait:\n%s", logs)
	}

	// The count 2 gives a wait of 5 seconds.
	e.clock.Advance(backoff(2))
	if err := e.m.Restart(context.Background(), req); err != nil {
		t.Fatalf("Restart after the wait = %v", err)
	}
	if n := e.podDeletes(name); n != 1 {
		t.Errorf("delete requests for the pod after the wait = %d, want 1", n)
	}
	waitFor(t, "new pod after the restart", func() bool { p := e.m.pod(name); return p != nil && p.UID != uid })
}

// After a pod that gave a lease, a failed pod does not add to the count. A
// lease removes the record of the sandbox.
func TestLeaseEndsTheCount(t *testing.T) {
	e, logs := failureEnv(t)
	req := userRef("alice")
	name := req.Ref.Name()
	e.m.startFailed(name, "personal", "", "", "refused")
	e.acquire(req).Release()
	if n := e.failureCount(name); n != 0 {
		t.Errorf("count after a lease = %d, want 0", n)
	}
	e.failPod(name)
	e.m.Reap(context.Background())
	waitFor(t, "delete of the failed pod", func() bool { return e.m.pod(name) == nil })
	if n := e.failureCount(name); n != 0 {
		t.Errorf("count after the failure of a pod that gave a lease = %d, want 0", n)
	}
	if list := logRecords(t, logs, startFailedText); len(list) != 1 {
		t.Errorf("records = %v, want only the first one", list)
	}
}

// Reap removes a record whose last failure is more than one hour old.
func TestReapRemovesOldStartFailures(t *testing.T) {
	e, _ := failureEnv(t)
	e.m.startFailed("old", "personal", "", "", "failed")
	e.clock.Advance(30 * time.Minute)
	e.m.startFailed("new", "personal", "", "", "failed")
	e.clock.Advance(31 * time.Minute)
	e.m.Reap(context.Background())
	if e.failureCount("old") != 0 || e.failureCount("new") != 1 {
		t.Errorf("counts = %d and %d, want 0 and 1", e.failureCount("old"), e.failureCount("new"))
	}
}

// warnNoSandbox: one record for a pod that has a node and no pod sandbox
// for more than one minute. The record has the message and the five
// fields. A second call for the same pod gives no record.
func TestWarnNoSandbox(t *testing.T) {
	e, logs := failureEnv(t)
	now := e.clock.Now()
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "sandbox-a", UID: "uid-a", Labels: map[string]string{LabelTemplate: "tuned"}},
		Spec:       corev1.PodSpec{NodeName: "node-c", RuntimeClassName: new("kata-sandbox")},
		Status: corev1.PodStatus{Conditions: []corev1.PodCondition{{
			Type: corev1.PodReadyToStartContainers, Status: corev1.ConditionFalse, LastTransitionTime: metav1.NewTime(now),
		}}},
	}
	const text = "the node of a sandbox does not make the pod sandbox"
	e.m.warnNoSandbox(pod, now.Add(time.Minute))
	if list := logRecords(t, logs, text); len(list) != 0 {
		t.Fatalf("records after one minute = %v, want none", list)
	}
	e.m.warnNoSandbox(pod, now.Add(61*time.Second))
	e.m.warnNoSandbox(pod, now.Add(2*time.Minute))
	list := logRecords(t, logs, text)
	if len(list) != 1 {
		t.Fatalf("records = %v, want 1", list)
	}
	want := map[string]any{
		"level": "WARN", "sandbox": "sandbox-a", "template": "tuned", "runtime_class": "kata-sandbox", "node": "node-c",
		"command": "kubectl -n " + testNamespace + " get events --field-selector reason=FailedCreatePodSandBox",
	}
	for k, v := range want {
		if list[0][k] != v {
			t.Errorf("field %s = %v, want %v", k, list[0][k], v)
		}
	}
	// A pod with no node, and a pod with no such condition, give no record.
	other := pod.DeepCopy()
	other.UID, other.Spec.NodeName = "uid-b", ""
	e.m.warnNoSandbox(other, now.Add(2*time.Minute))
	other.Spec.NodeName, other.Status.Conditions = "node-c", nil
	e.m.warnNoSandbox(other, now.Add(2*time.Minute))
	if list := logRecords(t, logs, text); len(list) != 1 {
		t.Errorf("records = %d, want 1", len(list))
	}
	if strings.Contains(logs.String(), "uid-b") {
		t.Error("the log has a record for the second pod")
	}
	// A pod that stopped, and a pod that a warren process decided to stop,
	// give no record: the kubelet destroys the pod sandbox of a pod that
	// stopped.
	failed := pod.DeepCopy()
	failed.UID, failed.Status.Phase = "uid-c", corev1.PodFailed
	e.m.warnNoSandbox(failed, now.Add(2*time.Minute))
	decided := pod.DeepCopy()
	decided.UID, decided.Annotations = "uid-d", map[string]string{AnnotationStopReason: "idle"}
	e.m.warnNoSandbox(decided, now.Add(2*time.Minute))
	if list := logRecords(t, logs, text); len(list) != 1 {
		t.Errorf("records with a pod that stopped = %d, want 1", len(list))
	}
}

// holdHandler holds the second record "cannot start a sandbox" until
// release closes, as a slow log sink does.
type holdHandler struct {
	slog.Handler
	n       *atomic.Int32
	held    chan struct{}
	release chan struct{}
}

func (h holdHandler) Handle(ctx context.Context, r slog.Record) error {
	if r.Message == "cannot start a sandbox" && h.n.Add(1) == 2 {
		close(h.held)
		<-h.release
	}
	return h.Handler.Handle(ctx, r)
}

func (h holdHandler) WithAttrs(a []slog.Attr) slog.Handler {
	return holdHandler{h.Handler.WithAttrs(a), h.n, h.held, h.release}
}

// The count of event A changes in the same hold of the mutex that ends the
// start. A caller that comes while the log record of the second refusal is
// not written gets the wait, and warren sends no third create request with
// no wait (docs/specs/07-kata-microvm.md, section 5.3, the limit of R3).
func TestEventACountBeforeTheLogRecord(t *testing.T) {
	h := holdHandler{Handler: slog.NewJSONHandler(&syncBuffer{}, nil), n: &atomic.Int32{},
		held: make(chan struct{}), release: make(chan struct{})}
	e := newTestEnv(t, func(c *Config) { c.Logger = slog.New(h) })
	creates := e.refuseCreates(apierrors.NewForbidden(podsResource, "x", errors.New("exceeded quota")))
	req := templateRef("tuned", "alice")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := e.m.Acquire(ctx, req); err == nil {
		t.Fatal("first Acquire gave a lease")
	}
	second := make(chan error, 1)
	go func() {
		_, err := e.m.Acquire(ctx, req)
		second <- err
	}()
	<-h.held
	_, err := e.m.Acquire(ctx, req)
	close(h.release)
	<-second
	if !errors.Is(err, backend.ErrStartFailed) {
		t.Errorf("third Acquire = %v, want ErrStartFailed", err)
	}
	if n := creates(); n != 2 {
		t.Errorf("create requests with no wait = %d, want 2", n)
	}
	if n := e.failureCount(req.Ref.Name()); n != 2 {
		t.Errorf("count = %d, want 2", n)
	}
}

// start itself obeys the wait: a caller that read the count before the end
// of a start, and calls start after it, makes no pod.
func TestStartObeysTheWait(t *testing.T) {
	e := newTestEnv(t, nil)
	creates := e.refuseCreates(apierrors.NewForbidden(podsResource, "x", errors.New("exceeded quota")))
	req := templateRef("tuned", "alice")
	name := req.Ref.Name()
	e.m.mu.Lock()
	e.m.startFailures[name] = startFailure{count: maxBadKeys, last: e.clock.Now()}
	e.m.mu.Unlock()
	if err := e.m.start(context.Background(), req, false); !errors.Is(err, backend.ErrStartFailed) {
		t.Errorf("start in the wait = %v, want ErrStartFailed", err)
	}
	if n := creates(); n != 0 {
		t.Errorf("create requests in the wait = %d, want 0", n)
	}
	e.m.mu.Lock()
	_, kept := e.m.sandboxes[name]
	e.m.mu.Unlock()
	if kept {
		t.Error("start in the wait left a state record")
	}
}

// A restart operation does not stop a sandbox that cannot start again
// (docs/specs/07-kata-microvm.md, section 5.3, item 10). A network policy
// of a different owner, the limit of all sandboxes, and the limit of all
// volumes refuse the start. Restart examines them before it stops the pod.
func TestRestartKeepsThePodWhenNoStartIsPossible(t *testing.T) {
	alice, bob := userRef("alice"), userRef("bob")
	name := alice.Ref.Name()
	for _, c := range []struct {
		name    string
		prepare func(*testEnv)
		want    error  // nil: refer to text
		text    string // a part of the text of the error
		metric  string
	}{
		{name: "foreign policy", text: "network policies that warren did not make", prepare: func(e *testEnv) {
			foreign := &networkingv1.NetworkPolicy{
				ObjectMeta: metav1.ObjectMeta{Name: "platform", Namespace: testNamespace},
				Spec:       networkingv1.NetworkPolicySpec{Ingress: []networkingv1.NetworkPolicyIngressRule{{}}},
			}
			if _, err := e.client.NetworkingV1().NetworkPolicies(testNamespace).Create(context.Background(), foreign, metav1.CreateOptions{}); err != nil {
				e.t.Fatal(err)
			}
			e.m.Reap(context.Background())
			if n := e.m.otherPolicies.Load(); n != 1 {
				e.t.Fatalf("policies of a different owner = %d, want 1", n)
			}
		}},
		{name: "sandbox limit", want: backend.ErrCapacity, metric: "limit", prepare: func(e *testEnv) {
			e.acquire(bob).Release()
			e.m.cfg.MaxTotal = 1
		}},
		{name: "volume limit", want: backend.ErrCapacity, metric: "volume_limit", prepare: func(e *testEnv) {
			// The new policy file keeps the files of alice on a volume.
			e.acquire(templateRef("kept", "bob")).Release()
			e.m.cfg.MaxVolumes = 1
			e.usePolicies("policies:\n  - {id: personal, name: Personal, scope: user}\n  - {id: kept, name: Kept, scope: user}\n")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newTestEnv(t, func(cfg *Config) { cfg.Metrics = metrics.New("") })
			e.acquire(alice).Release()
			uid := e.m.pod(name).UID
			c.prepare(e)
			err := e.m.Restart(context.Background(), alice)
			if err == nil || (c.want != nil && !errors.Is(err, c.want)) || !strings.Contains(err.Error(), c.text) {
				t.Errorf("Restart = %v, want %v %s", err, c.want, c.text)
			}
			if n := e.podDeletes(name); n != 0 {
				t.Errorf("delete requests for the pod = %d, want 0", n)
			}
			if p := e.m.pod(name); p == nil || p.UID != uid || p.DeletionTimestamp != nil || stopDecided(p) {
				t.Errorf("pod after the restart = %+v, want the same pod with no stop", p)
			}
			if line := `warren_sandbox_creates_total{result="` + c.metric + `"} 1`; c.metric != "" && !strings.Contains(metricsText(e.m.cfg.Metrics), line) {
				t.Errorf("the metrics do not have the line %s", line)
			}
		})
	}
	// The place of the sandbox itself is free after its stop.
	e := newTestEnv(t, func(cfg *Config) { cfg.MaxTotal = 1 })
	e.acquire(alice).Release()
	uid := e.m.pod(name).UID
	if err := e.m.Restart(context.Background(), alice); err != nil {
		t.Fatalf("Restart at the limit = %v", err)
	}
	waitFor(t, "new pod after the restart", func() bool { p := e.m.pod(name); return p != nil && p.UID != uid })
}

// Kubernetes can make the pod and still give an error for the create
// request, for example when the time for the reply ends. The start must then
// continue: a pod with no Secret cannot start, and all requests wait for it.
// If Kubernetes did not make the pod, the start leaves no object.
func TestPodCreateWithALostReply(t *testing.T) {
	for _, stored := range []bool{true, false} {
		t.Run(fmt.Sprintf("stored=%t", stored), func(t *testing.T) {
			e := newTestEnv(t, nil)
			req := templateRef("kept", "alice")
			name := req.Ref.Name()
			e.client.PrependReactor("create", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
				if stored {
					pod := a.(k8stesting.CreateAction).GetObject().(*corev1.Pod).DeepCopy()
					pod.UID = "pod-1"
					pod.CreationTimestamp = metav1.NewTime(e.clock.Now())
					if err := e.client.Tracker().Create(podResource, pod, testNamespace); err != nil {
						t.Error(err)
					}
				}
				return true, nil, apierrors.NewTimeoutError("request did not complete", 1)
			})
			err := e.m.Start(context.Background(), req)
			if !stored {
				if err == nil {
					t.Error("no error for a start with no pod")
				}
				if s, p, v := len(e.secrets()), len(e.networkPolicies()), len(e.volumes()); s != 0 || p != 1 || v != 0 {
					t.Errorf("Secrets = %d, network policies = %d, volumes = %d, want 0, the policy of the namespace, and 0", s, p, v)
				}
				return
			}
			if err != nil {
				t.Fatalf("Start: %v", err)
			}
			waitFor(t, "pod in the cache", func() bool { return e.m.pod(name) != nil })
			secrets := e.secrets()
			if len(secrets) != 1 || len(secrets[0].OwnerReferences) != 1 || secrets[0].OwnerReferences[0].UID != "pod-1" {
				t.Fatalf("Secrets = %+v, want one Secret with the pod as its owner", secrets)
			}
			if np := e.policyOf(req); len(np.OwnerReferences) != 1 || np.OwnerReferences[0].UID != "pod-1" {
				t.Errorf("owners of the network policy = %v, want the pod", np.OwnerReferences)
			}
			e.acquire(req).Release()
		})
	}
}
