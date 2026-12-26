package kube

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	k8stesting "k8s.io/client-go/testing"

	"github.com/coderpunch/warren/internal/backend"
	"github.com/coderpunch/warren/internal/policy"
)

// watchGap controls the pod watch of one manager.
type watchGap struct {
	e        *testEnv
	m        *Manager
	dropping atomic.Bool
	expired  chan struct{}
}

// newWatchGap makes a manager whose pod watch can lose events. The other
// manager of the environment has its own watch, which loses no event.
func newWatchGap(e *testEnv, cfg Config) *watchGap {
	e.t.Helper()
	g := &watchGap{e: e, expired: make(chan struct{})}
	done := make(chan struct{})
	e.t.Cleanup(func() { close(done) })
	e.client.PrependWatchReactor("pods", func(a k8stesting.Action) (bool, watch.Interface, error) {
		in, err := e.client.Tracker().Watch(podResource, a.GetNamespace())
		if err != nil {
			return true, nil, err
		}
		out := watch.NewRaceFreeFake()
		go func() {
			defer in.Stop()
			for {
				select {
				case ev := <-in.ResultChan():
					if !g.dropping.Load() {
						out.Action(ev.Type, ev.Object)
					}
				case <-g.expired:
					g.dropping.Store(false)
					out.Error(&metav1.Status{Status: metav1.StatusFailure, Code: http.StatusGone, Reason: metav1.StatusReasonExpired})
					return
				case <-done:
					return
				}
			}
		}()
		return true, out, nil
	})
	g.m = e.newManager(cfg)
	return g
}

// begin starts a gap: the manager gets no more pod events.
func (g *watchGap) begin() { g.dropping.Store(true) }

// end ends the watch with the status 410. The manager then makes a new list
// of the pods and a new watch.
func (g *watchGap) end() {
	g.e.t.Helper()
	watches := func() (n int) {
		for _, a := range g.e.client.Actions() {
			if a.Matches("watch", "pods") {
				n++
			}
		}
		return n
	}
	before := watches()
	g.expired <- struct{}{}
	waitFor(g.e.t, "new watch of the pods", func() bool { return watches() > before })
}

// A pod can be made and deleted in a gap of the pod watch. No event comes for
// it. Its sandbox must then not hold a place in the limits, and the retention
// time must apply to its volume. While the pod exists, the place stays, also
// when the cache does not have the pod.
func TestPodThatWarrenNeverSaw(t *testing.T) {
	e := newTestEnv(t, nil)
	cfg := e.m.cfg
	cfg.MaxPerUser = 1
	g := newWatchGap(e, cfg)
	first, second := chatKeptRef("alice", "c1"), chatRef("alice", "c2")
	name := first.Ref.Name()
	try := func(req backend.Request) error {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		_, err := g.m.Acquire(ctx, req)
		return err
	}

	g.begin()
	if err := try(first); !errors.Is(err, backend.ErrNotReady) {
		t.Fatalf("request for the first chat: %v, want ErrNotReady", err)
	}
	waitFor(t, "pod of the first chat", func() bool { return len(e.pods()) == 1 })
	waitFor(t, "volume in the cache", func() bool { return g.m.volume(name) != nil })
	e.clock.Advance(createStale + time.Second)
	g.m.Reap(context.Background())
	if err := try(second); !errors.Is(err, backend.ErrLimit) {
		t.Fatalf("second chat while the pod of the first chat exists: %v, want ErrLimit", err)
	}

	if err := e.client.CoreV1().Pods(testNamespace).Delete(context.Background(), name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	g.end()
	g.m.Reap(context.Background())
	if err := try(second); errors.Is(err, backend.ErrLimit) {
		t.Errorf("second chat after the end of the pod of the first chat: %v", err)
	}
	// The next run marks the volume, and the retention time is 48 hours.
	g.m.Reap(context.Background())
	waitFor(t, "current volume in the cache", func() bool {
		v, stored := g.m.volume(name), e.storedVolume(name)
		return v != nil && stored != nil && v.ResourceVersion == stored.ResourceVersion
	})
	e.clock.Advance(49 * time.Hour)
	g.m.Reap(context.Background())
	if v := e.storedVolume(name); v != nil {
		t.Errorf("the volume of the first chat stays after its retention time: %v", v.Annotations)
	}
}

// After a gap in the pod watch, one event can replace a pod with a new pod
// of the same name. The leases on the old pod must get the notice, and the
// records of the old pod must go away.
func TestReplacedPodGivesTheNotice(t *testing.T) {
	e := newTestEnv(t, nil)
	g := newWatchGap(e, e.m.cfg)
	req := userRef("alice")
	name := req.Ref.Name()
	res := e.acquireAsync(context.Background(), g.m, req)
	waitFor(t, "pod in the cache", func() bool { return e.m.pod(name) != nil })
	e.makeReady(name)
	r := <-res
	if r.err != nil {
		t.Fatal(r.err)
	}
	defer r.lease.Release()
	old := g.m.pod(name).UID

	g.begin()
	pods := e.client.CoreV1().Pods(testNamespace)
	if err := pods.Delete(context.Background(), name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	pod := e.m.buildPod(name, name+"-00000000", req, e.policy(req))
	if _, err := pods.Create(context.Background(), pod, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if isDone(r.lease) {
		t.Fatal("the lease got the notice before the new list")
	}
	g.end()
	waitFor(t, "new pod in the cache", func() bool { p := g.m.pod(name); return p != nil && p.UID != old })
	waitDone(t, r.lease, causeDefault)
	g.m.mu.Lock()
	defer g.m.mu.Unlock()
	if st := g.m.sandboxes[name]; st == nil || st.keyUID == old || st.verified == old || st.deleting == old {
		t.Errorf("state = %+v, want no record of the old pod", st)
	}
}

// While the cache still shows a pod that is gone in the API server, an
// operation that must stop the pod waits for the cache. It must not send the
// same request again and again with no pause.
func TestStopOfAGonePodHasAPause(t *testing.T) {
	const wait = 2500 * time.Millisecond
	request, ofTemplate := chatKeptRef("alice", "c1"), templateRef("tpl-gap", "alice")
	for _, tc := range []struct {
		name    string
		request backend.Request
		prepare func(e *testEnv)
		operate func(ctx context.Context, m *Manager)
	}{
		{"stop", request, nil, func(ctx context.Context, m *Manager) { _ = m.Stop(ctx, request.Ref) }},
		{"restart", request, nil, func(ctx context.Context, m *Manager) { _ = m.Restart(ctx, request) }},
		{"reset", request, nil, func(ctx context.Context, m *Manager) { _ = m.Reset(ctx, request.Ref) }},
		{"request for a failed pod", request, func(e *testEnv) { e.failPod(request.Ref.Name()) },
			func(ctx context.Context, m *Manager) { _, _ = m.Acquire(ctx, request) }},
		{"delete of a template", ofTemplate, nil, func(ctx context.Context, m *Manager) { _, _, _, _ = m.DeleteTemplate(ctx, "tpl-gap") }},
		// The pod has the annotation, thus the delete request gets the status
		// "not found".
		{"delete of a template with a decided stop", ofTemplate, func(e *testEnv) { e.markPod(e.m, ofTemplate.Ref.Name(), "template_deleted") },
			func(ctx context.Context, m *Manager) { _, _, _, _ = m.DeleteTemplate(ctx, "tpl-gap") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, tp := templateEnv(t, nil)
			tp.set("tpl-gap", userTemplate(t, "{id: x, name: X, scope: user}"), policy.StatusUsable)
			g := newWatchGap(e, e.m.cfg)
			name := tc.request.Ref.Name()
			e.acquire(tc.request).Release()
			if tc.prepare != nil {
				tc.prepare(e)
			}
			waitFor(t, "current pod in the cache", func() bool {
				p, want := g.m.pod(name), e.m.pod(name)
				return p != nil && p.ResourceVersion == want.ResourceVersion && p.Status.Phase == want.Status.Phase && stopDecided(p) == stopDecided(want)
			})
			g.begin()
			if err := e.client.CoreV1().Pods(testNamespace).Delete(context.Background(), name, metav1.DeleteOptions{}); err != nil {
				t.Fatal(err)
			}
			patches, deletes := e.stopPatches(name)
			before := len(patches) + len(deletes)
			for _, verb := range []string{"patch", "delete"} {
				e.client.PrependReactor(verb, "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
					time.Sleep(5 * time.Millisecond)
					return false, nil, nil
				})
			}
			ctx, cancel := context.WithTimeout(context.Background(), wait)
			defer cancel()
			tc.operate(ctx, g.m)
			if ctx.Err() == nil {
				t.Error("the operation ended while the cache showed the pod")
			}
			patches, deletes = e.stopPatches(name)
			if n := len(patches) + len(deletes) - before; n < 1 || n > 4 {
				t.Errorf("requests for the pod in %v = %d, want 1 to 4", wait, n)
			}
			// The cache gets the end of the pod. The sandbox can start again.
			g.end()
			waitFor(t, "end of the pod in the cache", func() bool { return g.m.pod(name) == nil })
			waitFor(t, "no delete mark", func() bool {
				g.m.mu.Lock()
				defer g.m.mu.Unlock()
				st := g.m.sandboxes[name]
				return st == nil || st.deleting == ""
			})
		})
	}
}

// In a rollout, two warren processes operate. The pod watch of this process does
// not operate, and the other process starts a sandbox. The reaper of this process
// does not know the pod. The Secret and the network policy of the pod must stay:
// without them, the sandbox does not operate. The reaper deletes those of a start
// that made no pod.
func TestReaperWithAnOldPodCache(t *testing.T) {
	ctx := context.Background()
	e := newTestEnv(t, nil)
	g := newWatchGap(e, e.m.cfg)
	g.begin()
	req := userRef("alice")
	name := req.Ref.Name()
	e.acquire(req).Release()
	if g.m.pod(name) != nil {
		t.Fatal("this process knows the pod")
	}
	used, unused := podSecretName(e.m.pod(name)), name+"-unused"
	secret, err := e.client.CoreV1().Secrets(testNamespace).Get(ctx, used, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	np, err := e.client.NetworkingV1().NetworkPolicies(testNamespace).Get(ctx, used, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	secret.Name, np.Name = unused, unused
	secret.UID, np.UID = "unused-secret", "unused-policy"
	if _, err := e.client.CoreV1().Secrets(testNamespace).Create(ctx, secret, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.client.NetworkingV1().NetworkPolicies(testNamespace).Create(ctx, np, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	want := func(when string, names ...string) {
		t.Helper()
		var secrets, policies []string
		for _, s := range e.secrets() {
			secrets = append(secrets, s.Name)
		}
		for name := range e.networkPolicies() {
			if name != defaultDenyName {
				policies = append(policies, name)
			}
		}
		slices.Sort(names)
		slices.Sort(secrets)
		slices.Sort(policies)
		if !slices.Equal(secrets, names) || !slices.Equal(policies, names) {
			t.Errorf("%s: Secrets %v and network policies %v, want %v", when, secrets, policies, names)
		}
	}
	var silent atomic.Bool
	e.client.PrependReactor("get", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		return silent.Load(), nil, apierrors.NewServiceUnavailable("no answer")
	})
	e.clock.Advance(orphanAge + time.Minute)
	silent.Store(true)
	g.m.Reap(ctx)
	want("the API server does not answer", used, unused)
	silent.Store(false)
	g.m.Reap(ctx)
	want("the API server answers", used)
}

// A person can copy a network policy or a Secret of warren with no sandbox label.
// No pod uses such an object, and the reaper deletes it. If not, the copy of a
// network policy can permit connections with no sign: warren shows only the
// policies that do not have its label. The client of Kubernetes refuses a request
// with no name, and that error is no answer about a pod. The simulated client
// does not do this.
func TestReaperWithAnObjectOfNoSandbox(t *testing.T) {
	ctx := context.Background()
	e := newTestEnv(t, nil)
	e.client.PrependReactor("get", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		return a.(k8stesting.GetAction).GetName() == "", nil, errors.New("resource name may not be empty")
	})
	req := userRef("alice")
	e.acquire(req).Release()
	used := podSecretName(e.m.pod(req.Ref.Name()))
	deny, ok := e.networkPolicies()[defaultDenyName]
	if !ok {
		t.Fatal("the sandbox namespace has no policy")
	}
	deny.Name, deny.UID, deny.Spec.Ingress = "copy", "copy-policy", []networkingv1.NetworkPolicyIngressRule{{}}
	if _, err := e.client.NetworkingV1().NetworkPolicies(testNamespace).Create(ctx, &deny, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "copy", Namespace: testNamespace, UID: "copy-secret", Labels: deny.Labels}}
	if _, err := e.client.CoreV1().Secrets(testNamespace).Create(ctx, secret, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(orphanAge + time.Minute)
	e.m.Reap(ctx)
	policies := slices.Sorted(maps.Keys(e.networkPolicies()))
	if want := slices.Sorted(slices.Values([]string{defaultDenyName, used})); !slices.Equal(policies, want) {
		t.Errorf("network policies = %v, want %v", policies, want)
	}
	if secrets := e.secrets(); len(secrets) != 1 || secrets[0].Name != used {
		t.Errorf("%d Secrets, want only the Secret of the sandbox", len(secrets))
	}
}
