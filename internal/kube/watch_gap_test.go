package kube

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	k8stesting "k8s.io/client-go/testing"

	"github.com/coderpunch/warren/internal/backend"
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
