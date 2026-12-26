package kube

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

// These tests use the true times of the constants. The clock of a synctest
// bubble continues when each goroutine of the bubble waits, thus the tests
// need no time.

var expired = &metav1.Status{Status: metav1.StatusFailure, Code: http.StatusGone, Reason: metav1.StatusReasonExpired}

// wantFresh examines the state of the pod cache.
func wantFresh(t *testing.T, p *podWatch, want bool, when string) {
	t.Helper()
	synctest.Wait()
	if got := p.fresh(); got != want {
		t.Errorf("%s: fresh = %v, want %v", when, got, want)
	}
}

// The cache is fresh from podWatchSettle after the start of a watch to the
// end of that watch, for each type of end.
func TestPodWatchKnowsTheEndOfAWatch(t *testing.T) {
	for _, tc := range []struct {
		name string
		// end ends the watch. in is the watch of the API server, and w is the
		// watch that the informer has.
		end func(in *watch.FakeWatcher, w watch.Interface)
	}{
		{"the API server closes it", func(in *watch.FakeWatcher, _ watch.Interface) { in.Stop() }},
		{"the informer stops it", func(_ *watch.FakeWatcher, w watch.Interface) {
			w.Stop()
			w.Stop()
		}},
		{"an error event", func(in *watch.FakeWatcher, _ watch.Interface) { go in.Error(expired) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := newPodWatch()
				wantFresh(t, p, false, "before the first watch")
				in := watch.NewFake()
				w := p.track(in, false)
				wantFresh(t, p, false, "at the start")
				time.Sleep(podWatchSettle - time.Nanosecond)
				wantFresh(t, p, false, "before the end of the settle time")
				time.Sleep(time.Nanosecond)
				wantFresh(t, p, true, "after the settle time")

				tc.end(in, w)
				// No reader took the event at this time.
				wantFresh(t, p, false, "after the end")
				if ev, ok := <-w.ResultChan(); ok && ev.Type != watch.Error {
					t.Errorf("event after the end: %v", ev)
				}

				// A new watch starts while the previous one ends.
				in2 := watch.NewFake()
				w2 := p.track(in2, false)
				w.Stop()
				time.Sleep(podWatchSettle)
				wantFresh(t, p, true, "the new watch")
				w2.Stop()
			})
		})
	}
}

// The end of an old watch comes after the start of the new one. The new watch
// stays the watch that operates.
func TestPodWatchLateEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPodWatch()
		old := p.track(watch.NewFake(), false).(*trackedWatch)
		time.Sleep(podWatchSettle)
		next := p.track(watch.NewFake(), false)
		wantFresh(t, p, false, "at the start of the new watch")
		time.Sleep(podWatchSettle)
		old.Stop()
		wantFresh(t, p, true, "after the end of the old watch")
		next.Stop()
		wantFresh(t, p, false, "after the end of the new watch")
	})
}

// A loss is long after podWatchCheck. The normal end of a watch gives only a short
// loss, because the next watch starts immediately. A new watch that does not
// operate for podWatchSettle does not end the loss. The start of a long loss stays
// after its end, until the next long loss: no look is necessary during the loss.
// The time before the first fresh watch is no loss, also when the first list is
// slow.
func TestPodWatchLongLoss(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPodWatch()
		want := func(want time.Time, when string) {
			t.Helper()
			synctest.Wait()
			if got, long := p.longLoss(); !got.Equal(want) || long == want.IsZero() {
				t.Errorf("%s: long loss = %v %v, want %v", when, got, long, want)
			}
		}
		var none time.Time
		time.Sleep(time.Minute)
		want(none, "before the first watch")
		w := p.track(watch.NewFake(), false)
		want(none, "at the start of the first watch")
		w.Stop()
		time.Sleep(time.Minute)
		want(none, "after a first watch that was not fresh")
		w = p.track(watch.NewFake(), false)
		for range 3 {
			time.Sleep(5 * podWatchCheck)
			want(none, "with a fresh cache")
			w.Stop()
			want(none, "at the end of a watch")
			w = p.track(watch.NewFake(), false)
			time.Sleep(podWatchSettle - time.Nanosecond)
			want(none, "before the next watch is fresh")
		}

		// A loss that continues.
		time.Sleep(time.Minute)
		w.Stop()
		synctest.Wait()
		first := time.Now()
		time.Sleep(podWatchCheck - time.Nanosecond)
		want(none, "before podWatchCheck")
		time.Sleep(time.Nanosecond)
		want(first, "after podWatchCheck")
		w = p.track(watch.NewFake(), false)
		time.Sleep(podWatchSettle - time.Nanosecond)
		w.Stop()
		want(first, "after a watch that was not fresh")
		w = p.track(watch.NewFake(), false)
		time.Sleep(time.Minute)
		want(first, "with a fresh cache after the loss")

		// A loss that is at its end before the next look.
		loss := func(d time.Duration) time.Time {
			w.Stop()
			synctest.Wait()
			start := time.Now()
			time.Sleep(d - podWatchSettle)
			w = p.track(watch.NewFake(), false)
			time.Sleep(time.Minute)
			return start
		}
		loss(podWatchCheck - time.Nanosecond)
		want(first, "after a short loss")
		second := loss(podWatchCheck)
		want(second, "after a long loss")
		loss(podWatchSettle)
		want(second, "after the normal end of a watch")
		w.Stop()
	})
}

// A connection that is lost gives no error and no event. Warren ends its watch
// after podWatchQuiet. A bookmark starts that time again.
func TestPodWatchEndsASilentWatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPodWatch()
		in := watch.NewFake()
		w := p.track(in, false)
		for range 10 {
			time.Sleep(time.Minute)
			go in.Action(watch.Bookmark, &corev1.Pod{})
			if ev := <-w.ResultChan(); ev.Type != watch.Bookmark {
				t.Fatalf("event = %v, want a bookmark", ev)
			}
			wantFresh(t, p, true, "with a bookmark each minute")
		}
		silent := time.Now()
		if ev, ok := <-w.ResultChan(); ok {
			t.Fatalf("event = %v, want the end of the watch", ev)
		}
		if d := time.Since(silent); d != podWatchQuiet {
			t.Errorf("the silent watch ended after %v, want %v", d, podWatchQuiet)
		}
		wantFresh(t, p, false, "after the end of the silent watch")
		if !in.IsStopped() {
			t.Error("the watch of the API server did not stop")
		}
	})
}

// blockedWatch is a watch whose Stop waits, as on a connection that is lost.
type blockedWatch struct {
	watch.Interface
	free chan struct{}
}

func (w blockedWatch) Stop() { <-w.free }

// The stop of a watch on a lost connection can wait. The informer must get the
// end of the watch before that.
func TestPodWatchStopDoesNotWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPodWatch()
		free := make(chan struct{})
		w := p.track(blockedWatch{watch.NewFake(), free}, false)
		time.Sleep(podWatchSettle)
		start := time.Now()
		w.Stop()
		if _, ok := <-w.ResultChan(); ok || time.Since(start) != 0 {
			t.Errorf("open = %v after %v, want the end immediately", ok, time.Since(start))
		}
		wantFresh(t, p, false, "after the stop")
		close(free)
	})
}

// A watch that sends the list of the pods first is fresh only after the end of
// that list.
func TestPodWatchWithTheFirstList(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPodWatch()
		in := watch.NewFake()
		w := p.track(in, true)
		give := func(typ watch.EventType, pod *corev1.Pod) {
			t.Helper()
			go in.Action(typ, pod)
			if ev := <-w.ResultChan(); ev.Type != typ || ev.Object != pod {
				t.Fatalf("event = %v, want %s", ev, typ)
			}
			time.Sleep(podWatchSettle)
		}
		give(watch.Added, &corev1.Pod{})
		give(watch.Bookmark, &corev1.Pod{})
		wantFresh(t, p, false, "in the first list")
		give(watch.Bookmark, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{metav1.InitialEventsAnnotationKey: "true"}}})
		wantFresh(t, p, true, "after the first list")
		w.Stop()
	})
}

// The client of the informers changes only the watch of the pods: the options
// and the events stay the same, and an error of the start stays an error.
func TestPodWatchClient(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		below := fake.NewSimpleClientset()
		p := newPodWatch()
		client := podWatchClient{below, p}
		opts := metav1.ListOptions{LabelSelector: managedSelector, ResourceVersion: "7", AllowWatchBookmarks: true}
		w, err := client.CoreV1().Pods("ns").Watch(t.Context(), opts)
		if err != nil {
			t.Fatal(err)
		}
		defer w.Stop()
		time.Sleep(podWatchSettle)
		wantFresh(t, p, true, "with a watch")
		if a := below.Actions()[0].(k8stesting.WatchActionImpl); a.GetNamespace() != "ns" || a.ListOptions.LabelSelector != opts.LabelSelector ||
			a.ListOptions.ResourceVersion != opts.ResourceVersion || !a.ListOptions.AllowWatchBookmarks {
			t.Errorf("request of the watch = %+v", a)
		}
		for _, name := range []string{"a", "b", "c"} {
			pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns"}}
			if _, err := below.CoreV1().Pods("ns").Create(t.Context(), pod, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
		}
		for _, name := range []string{"a", "b", "c"} {
			if ev := <-w.ResultChan(); ev.Type != watch.Added || ev.Object.(*corev1.Pod).Name != name {
				t.Errorf("event = %v, want the pod %s", ev, name)
			}
		}

		// The watch of a different object does not count.
		pvcs, err := client.CoreV1().PersistentVolumeClaims("ns").Watch(t.Context(), metav1.ListOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := pvcs.(*trackedWatch); ok {
			t.Error("the watch of the volumes goes through podWatch")
		}
		pvcs.Stop()

		refuse := errors.New("no route to host")
		below.PrependWatchReactor("pods", func(k8stesting.Action) (bool, watch.Interface, error) { return true, nil, refuse })
		w.Stop()
		if _, err := client.CoreV1().Pods("ns").Watch(t.Context(), opts); !errors.Is(err, refuse) {
			t.Errorf("error = %v, want %v", err, refuse)
		}
		wantFresh(t, p, false, "after an error of the start")
	})
}

// Warren writes one warning for a watch that does not operate for a longer
// time, and one record when it operates again. The normal end of a watch gives
// no record.
func TestPodWatchReport(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		logs := &syncBuffer{}
		m := &Manager{cfg: Config{Logger: slog.New(slog.NewTextHandler(logs, nil))}, podWatch: newPodWatch()}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go m.reportPodWatch(ctx)
		want := func(broken, again int, when string) {
			t.Helper()
			synctest.Wait()
			out := logs.String()
			if b, a := strings.Count(out, "the pod watch does not operate"), strings.Count(out, "the pod watch operates again"); b != broken || a != again {
				t.Errorf("%s: %d warnings and %d records of the end, want %d and %d:\n%s", when, b, a, broken, again, out)
			}
		}
		start := func() *watch.FakeWatcher {
			in := watch.NewFake()
			m.podWatch.track(in, false)
			return in
		}
		in := start()
		// Each minute is less than podWatchQuiet.
		for range 5 {
			time.Sleep(time.Minute)
			in.Stop()
			time.Sleep(3 * time.Second)
			in = start()
		}
		want(0, 0, "normal ends of the watch")

		in.Stop()
		time.Sleep(podWatchWarn - time.Second)
		want(0, 0, "less than podWatchWarn")
		// A watch that does not become fresh changes nothing.
		start().Stop()
		time.Sleep(podWatchCheck + time.Second)
		want(1, 0, "after podWatchWarn")
		time.Sleep(time.Hour)
		want(1, 0, "after one hour")
		in = start()
		time.Sleep(podWatchSettle + podWatchCheck)
		want(1, 1, "with a new watch")
		if out := logs.String(); !strings.Contains(out, `duration=1h1m`) {
			t.Errorf("the record does not have the duration of the outage:\n%s", out)
		}
		in.Stop()
		time.Sleep(podWatchWarn + podWatchCheck)
		want(2, 1, "a second outage")
	})
}

// Run writes the records about the pod watch.
func TestRunReportsThePodWatch(t *testing.T) {
	logs := &syncBuffer{}
	e := newTestEnv(t, func(c *Config) { c.Logger = slog.New(slog.NewTextHandler(logs, nil)) })
	e.m.podWatch.warn, e.m.podWatch.check = 20*time.Millisecond, 5*time.Millisecond
	e.run()
	time.Sleep(50 * time.Millisecond)
	if out := logs.String(); strings.Contains(out, "the pod watch does not operate") {
		t.Errorf("a warning while the watch operates:\n%s", out)
	}
	e.m.podWatch.mu.Lock()
	cur := e.m.podWatch.cur
	e.m.podWatch.mu.Unlock()
	e.m.podWatch.end(cur)
	waitFor(t, "warning", func() bool { return strings.Contains(logs.String(), "the pod watch does not operate") })
	e.m.podWatch.begin(cur)
	waitFor(t, "end of the problem", func() bool { return strings.Contains(logs.String(), "the pod watch operates again") })
}

// noWatchList is a client that cannot send the list of the pods in a watch.
type noWatchList struct{ kubernetes.Interface }

func (noWatchList) IsWatchListSemanticsUnSupported() bool { return true }

func TestPodWatchClientForwardsTheListSupport(t *testing.T) {
	below := fake.NewSimpleClientset()
	if !(podWatchClient{noWatchList{below}, nil}).IsWatchListSemanticsUnSupported() {
		t.Error("the answer of the client is lost")
	}
	if (podWatchClient{struct{ kubernetes.Interface }{below}, nil}).IsWatchListSemanticsUnSupported() {
		t.Error("a client with no answer supports the list, as in client-go")
	}
}
