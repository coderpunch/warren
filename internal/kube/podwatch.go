package kube

import (
	"context"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes"
	typedcorev1 "k8s.io/client-go/kubernetes/typed/core/v1"
)

const (
	// podWatchSettle is the time from the start of a watch until warren
	// trusts the pod cache. The API server sends the events that the previous
	// watch did not get immediately after the start.
	podWatchSettle = 2 * time.Second
	// podWatchQuiet is the maximum time in which a watch can give nothing. The
	// API server sends a bookmark each minute while objects of the cluster
	// change. A longer silence can show a connection that is lost and that
	// gives no error. Warren then ends the watch, and the informer starts a
	// new one from the same version. On a cluster with no change, this costs
	// one new watch each 75 seconds.
	podWatchQuiet = 75 * time.Second
	// podWatchWarn is the time with no fresh watch after which warren writes a
	// warning. Each watch ends after 5 to 10 minutes, and that normal end must
	// give no record. podWatchCheck is the time between two looks.
	podWatchWarn  = time.Minute
	podWatchCheck = 10 * time.Second
)

// podWatch knows whether the pod cache shows each change of a pod: the cache
// is then "fresh". It sees each watch of the pod informer. The cache is fresh
// while a watch operates and podWatchSettle passed since its start.
//
// The times are times of the operating system, and not of Config.Now: they
// are times of a connection.
type podWatch struct {
	// These are the constants podWatchSettle, podWatchQuiet, podWatchWarn, and
	// podWatchCheck. Tests change them.
	settle, quiet, warn, check time.Duration

	mu sync.Mutex
	// cur is the watch that operates, or nil. opened is the time of its start.
	cur    *trackedWatch
	opened time.Time
	// lost is the end of the last watch that was fresh. Before the first one,
	// it is the time of newPodWatch, and operated is false.
	lost     time.Time
	operated bool
	// long is the start of the last long loss that warren knows. It is zero
	// before the first one: refer to longLoss.
	long time.Time
}

func newPodWatch() *podWatch {
	return &podWatch{settle: podWatchSettle, quiet: podWatchQuiet, warn: podWatchWarn, check: podWatchCheck, lost: time.Now()}
}

// fresh reports whether the pod cache shows each change of a pod.
func (p *podWatch) fresh() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.freshLocked()
}

// freshLocked is fresh. The caller must hold p.mu.
func (p *podWatch) freshLocked() bool {
	return p.cur != nil && time.Since(p.opened) >= p.settle
}

// lostSince returns the time since which the cache is not fresh. It returns
// false for a fresh cache.
func (p *podWatch) lostSince() (time.Time, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lost, !p.freshLocked()
}

// longLoss returns the start of the last long loss: the cache was not fresh for
// podWatchCheck or more. It returns false if there was none. The loss continues,
// or it is at its end: a loss can start and end between two looks.
//
// A short loss does not count. Each watch has a normal end after 5 to 10 minutes,
// and the next watch then gives the missed changes immediately. The time before
// the first fresh watch does not count: no lease is that old.
func (p *podWatch) longLoss() (time.Time, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.freshLocked() {
		p.keepLongLocked(time.Now())
	}
	return p.long, !p.long.IsZero()
}

// keepLongLocked records the loss that continues if it is long at the time now.
// The caller must hold p.mu.
func (p *podWatch) keepLongLocked(now time.Time) {
	if p.operated && now.Sub(p.lost) >= p.check {
		p.long = p.lost
	}
}

// begin records the start of a watch.
func (p *podWatch) begin(w *trackedWatch) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	if p.freshLocked() {
		p.lost, p.operated = now, true
	} else {
		// The loss continues for podWatchSettle or more.
		p.keepLongLocked(now.Add(p.settle))
	}
	p.cur, p.opened = w, now
}

// end records the end of a watch. A new watch can operate already.
func (p *podWatch) end(w *trackedWatch) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cur != w {
		return
	}
	if p.freshLocked() {
		p.lost, p.operated = time.Now(), true
	}
	p.cur = nil
}

// track returns a watch that gives the events of in, and that tells p its
// start and its end. With initial, the watch sends all pods first, and a
// bookmark shows the end of that list.
func (p *podWatch) track(in watch.Interface, initial bool) watch.Interface {
	w := &trackedWatch{p: p, in: in, out: make(chan watch.Event), done: make(chan struct{})}
	if !initial {
		p.begin(w)
	}
	go w.run(initial)
	return w
}

// trackedWatch is one watch of the pod informer.
type trackedWatch struct {
	p    *podWatch
	in   watch.Interface
	out  chan watch.Event
	done chan struct{}
	once sync.Once
}

func (w *trackedWatch) ResultChan() <-chan watch.Event { return w.out }

// Stop does not wait for the end of the watch: refer to run.
func (w *trackedWatch) Stop() { w.once.Do(func() { close(w.done) }) }

// run gives each event of the watch to the informer, in the same sequence. An
// end of the watch loses no event: the next watch starts from the last
// version that the informer got.
func (w *trackedWatch) run(initial bool) {
	// The stop of a watch can wait for a connection that is lost. Thus it is
	// the last step, after the informer and p know the end.
	defer w.in.Stop()
	defer close(w.out)
	defer w.p.end(w)
	quiet := time.NewTimer(w.p.quiet)
	defer quiet.Stop()
	for {
		select {
		case ev, ok := <-w.in.ResultChan():
			if !ok {
				return
			}
			quiet.Reset(w.p.quiet)
			if ev.Type == watch.Error {
				// The informer ends the watch after this event, for example
				// because the API server does not have its version.
				w.p.end(w)
			}
			select {
			case w.out <- ev:
			case <-w.done:
				return
			}
			if initial && ev.Type == watch.Bookmark {
				if o, ok := ev.Object.(metav1.Object); ok && o.GetAnnotations()[metav1.InitialEventsAnnotationKey] == "true" {
					initial = false
					w.p.begin(w)
				}
			}
		case <-quiet.C:
			return
		case <-w.done:
			return
		}
	}
}

// podWatchClient is a client of the Kubernetes API whose pod watches go
// through a podWatch. The informers use it, thus their namespace, their
// labels, and their handlers stay the same.
type podWatchClient struct {
	kubernetes.Interface
	p *podWatch
}

func (c podWatchClient) CoreV1() typedcorev1.CoreV1Interface {
	return podWatchCore{c.Interface.CoreV1(), c.p}
}

// IsWatchListSemanticsUnSupported gives the answer of the client below.
// client-go examines it from its version 0.35. A simulated client does not
// send the bookmark at the end of the first list, and without this answer the
// informer would wait for it with no end.
func (c podWatchClient) IsWatchListSemanticsUnSupported() bool {
	below, ok := c.Interface.(interface{ IsWatchListSemanticsUnSupported() bool })
	return ok && below.IsWatchListSemanticsUnSupported()
}

type podWatchCore struct {
	typedcorev1.CoreV1Interface
	p *podWatch
}

func (c podWatchCore) Pods(namespace string) typedcorev1.PodInterface {
	return podWatchPods{c.CoreV1Interface.Pods(namespace), c.p}
}

type podWatchPods struct {
	typedcorev1.PodInterface
	p *podWatch
}

// Watch starts a watch. No error does not show that the watch operates:
// client-go gives an empty watch, and no error, for a connection that closed.
// That watch ends immediately.
func (c podWatchPods) Watch(ctx context.Context, opts metav1.ListOptions) (watch.Interface, error) {
	in, err := c.PodInterface.Watch(ctx, opts)
	if err != nil {
		return nil, err
	}
	return c.p.track(in, opts.SendInitialEvents != nil && *opts.SendInitialEvents), nil
}

// reportPodWatch writes one log record when the pod cache is not fresh for
// podWatchWarn, and one record when it is fresh again. client-go writes no
// record at its usual level while the API server refuses the connection.
func (m *Manager) reportPodWatch(ctx context.Context) {
	ticker := time.NewTicker(m.podWatch.check)
	defer ticker.Stop()
	// reported is the time of the loss in the last warning. It is zero after
	// the watch operates again.
	var reported time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		lost, broken := m.podWatch.lostSince()
		switch {
		case !broken && !reported.IsZero():
			m.cfg.Logger.Info("the pod watch operates again. Warren uses its pod cache again.",
				"duration", time.Since(reported).Round(time.Second).String())
			reported = time.Time{}
		case broken && reported.IsZero() && time.Since(lost) >= m.podWatch.warn:
			reported = lost
			m.cfg.Logger.Warn("the pod watch does not operate. Warren reads the pod of a sandbox from the Kubernetes API before each request. "+
				"Examine the Kubernetes API and the connection to it.", "duration", time.Since(lost).Round(time.Second).String())
		}
	}
}
