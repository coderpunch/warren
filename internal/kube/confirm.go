package kube

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const (
	// confirmLimit is the maximum time of one read of a pod.
	confirmLimit = 2 * time.Second
	// confirmAge is the time for which the answer of a read counts, from the
	// start of that read. It is also the minimum time between two reads while
	// the API server does not answer.
	confirmAge = time.Second
	// silentTime is the time for which warren remembers that the API server
	// did not answer. Without a new answer, no request waits for a read in that
	// time.
	silentTime = 5 * time.Second
	// goneTime is the time for which warren remembers an answer that a pod is
	// gone, also while the cache shows no pod of the sandbox. Each watch ends
	// after a maximum of 10 minutes.
	goneTime = 10 * time.Minute
	// confirmWarnInterval is the minimum time between two log records about
	// the same problem with the reads.
	confirmWarnInterval = time.Minute
	// confirmGroup is the maximum number of pods that confirmLeases reads at
	// the same time.
	confirmGroup = 20
)

// errPodChanged means that no request can use a pod now, or that the pod has
// a different address. It shows nothing about the connection to the pod.
var errPodChanged = errors.New("the pod of the sandbox changed, or the Kubernetes API does not confirm it")

// podRead is one read of a pod from the API server. The requests to one
// sandbox share it.
type podRead struct {
	uid types.UID
	// started and stopped are the times of the start and of the end.
	started, stopped time.Time
	// cached is the pod of the cache at the start of the read, and answers is
	// podReads.answers at that time.
	cached  *corev1.Pod
	answers int

	// done closes at the end of the read. The result is complete then.
	done   chan struct{}
	result readResult
	// pod is the pod of the answer, also with a different UID, or nil. err is
	// the error of a read with no answer.
	pod *corev1.Pod
	err error
}

// readResult is the result of a podRead.
type readResult int

const (
	// readSilent: the API server did not answer.
	readSilent readResult = iota
	// readState: the answer shows the state of the pod, or that it is gone.
	readState
	// readRefused: the API server answered, but it did not show the pod.
	readRefused
)

func (r *podRead) ended() bool {
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}

// gone reports whether the answer shows that the pod with the UID of the read
// is gone. That UID never comes back.
func (r *podRead) gone() bool { return r.pod == nil || r.pod.UID != r.uid }

// podReads has the data of the reads that is the same for all sandboxes. The
// caller must hold Manager.mu.
type podReads struct {
	// answers is the number of reads with an answer.
	answers int
	// silentAt is the time of the last read with no answer, and silentErr is
	// its error. silentAnswers is the number of answers at its start: with a
	// newer answer, the API server is not silent.
	silentAt      time.Time
	silentAnswers int
	silentErr     error
	// probe is the read that looks whether the API server answers again, or
	// nil. No request waits for it in silentTime. After that time, a request to
	// the same sandbox shares it.
	probe *podRead
	// silentWarned and refusedWarned are the times of the last log records.
	silentWarned, refusedWarned time.Time
}

// currentPod returns the newest state that warren can get of a pod, or nil if
// no request can use the pod now. The caller then waits, as for a pod that is
// not ready.
//
// A fresh pod cache has that state, and the function sends no request. If the
// cache is not fresh, or if it is older than an answer of the API server, the
// pod can be gone. The sandbox of a different user can then have its address,
// and it would get the request and the key. Thus warren reads the pod from the
// API server. If the API server does not answer, warren continues with the last
// state that it knows (docs/protocol.md, section 9.5, decision 8).
func (m *Manager) currentPod(ctx context.Context, name string, uid types.UID) *corev1.Pod {
	fresh := m.podWatch.fresh()
	m.mu.Lock()
	cached := m.pod(name)
	if cached == nil || cached.UID != uid {
		// The pod is gone. The caller has an older look at the cache.
		m.mu.Unlock()
		return nil
	}
	st := m.stateLocked(name)
	if fresh && !st.cacheBehind(cached) {
		defer m.mu.Unlock()
		return usablePod(m.knownPodLocked(name, uid), uid)
	}
	now, cause := m.now(), m.reads.silentErr
	r := st.read
	switch {
	case r != nil && r.uid == uid && r.ended() && r.result != readSilent && now.Sub(r.started) < confirmAge:
		// A different request got this answer a short time ago.
	case m.reads.silentAnswers == m.reads.answers && now.Sub(m.reads.silentAt) < silentTime:
		// The API server did not answer a short time ago. One read at a time
		// looks whether it answers again.
		if m.reads.probe == nil && now.Sub(m.reads.silentAt) >= confirmAge {
			m.reads.probe = m.readPodLocked(ctx, st, cached)
		}
		r = nil
	case r == nil || r.uid != uid || r.ended():
		r = m.readPodLocked(ctx, st, cached)
	}
	m.mu.Unlock()
	if r != nil {
		select {
		case <-r.done:
		case <-ctx.Done():
			return nil
		}
		switch r.result {
		case readState:
			// An event in the middle of the read can be newer than the answer.
			m.mu.Lock()
			defer m.mu.Unlock()
			return usablePod(m.knownPodLocked(name, uid), uid)
		case readRefused:
			return nil
		}
		cause = r.err
	}
	return m.lastKnownPod(name, uid, cause)
}

// samePod reports whether a request can use the pod now, and the pod has the
// same address.
func (m *Manager) samePod(ctx context.Context, pod *corev1.Pod) bool {
	cur := m.currentPod(ctx, pod.Name, pod.UID)
	return cur != nil && cur.Status.PodIP == pod.Status.PodIP
}

// usablePod returns the pod if it has this UID and a request can use it. If
// not, it returns nil.
func usablePod(pod *corev1.Pod, uid types.UID) *corev1.Pod {
	if pod == nil || pod.UID != uid || !podReady(pod) || stopDecided(pod) {
		return nil
	}
	return pod
}

// readPodLocked starts a read of a pod of the cache. The read has its own time
// limit: the end of one request must not end the read of the other requests,
// and it shows nothing about the API server. The caller must hold m.mu.
func (m *Manager) readPodLocked(ctx context.Context, st *state, cached *corev1.Pod) *podRead {
	name := cached.Name
	r := &podRead{uid: cached.UID, started: m.now(), cached: cached, answers: m.reads.answers, done: make(chan struct{})}
	st.read = r
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), m.confirmLimit)
		defer cancel()
		// With no resource version, the answer is the newest state. With the
		// version 0, the API server can answer from its own cache.
		pod, err := m.cfg.ConfirmClient.CoreV1().Pods(m.cfg.Namespace).Get(ctx, name, metav1.GetOptions{})
		m.podReadEnded(name, r, pod, err)
	}()
	return r
}

// podReadEnded records the result of a read.
func (m *Manager) podReadEnded(name string, r *podRead, pod *corev1.Pod, err error) {
	m.mu.Lock()
	now := m.now()
	r.stopped = now
	switch {
	case err == nil:
		r.result, r.pod = readState, pod
	case !apiAnswer(err):
		r.err = err
		m.reads.silentAt, m.reads.silentAnswers, m.reads.silentErr = now, r.answers, err
	case apierrors.IsNotFound(err):
		r.result = readState
	default:
		r.result = readRefused
	}
	if r.result != readSilent {
		m.reads.answers++
	}
	if m.reads.probe == r {
		m.reads.probe = nil
	}
	if r.result == readState {
		// An event in the middle of the read can have removed the state.
		m.stateLocked(name).keepAnswer(r)
		m.announceLostLocked(name)
		m.dropLocked(name)
	}
	warn := r.result == readRefused && now.Sub(m.reads.refusedWarned) >= confirmWarnInterval
	if warn {
		m.reads.refusedWarned = now
	}
	close(r.done)
	m.mu.Unlock()
	if warn {
		m.cfg.Logger.Warn("the Kubernetes API refuses to show the pod of a sandbox. While the pod watch does not operate, "+
			"the requests to the sandboxes must wait. Examine the Role and the service account of warren.", "sandbox", name, "error", err.Error())
	}
}

// apiAnswer reports whether the error of a request is an answer of the API
// server about the object. The status 429 and the errors of the server are no
// such answer. A page of a proxy between warren and the API server is none
// too, also with the status 403 or 404.
func apiAnswer(err error) bool {
	var status apierrors.APIStatus
	if !errors.As(err, &status) || apierrors.IsUnexpectedServerError(err) {
		return false
	}
	code := status.Status().Code
	return code >= http.StatusBadRequest && code < http.StatusInternalServerError && code != http.StatusTooManyRequests
}

// olderPod reports whether a is an older state than b. Each change of a pod
// gives it a higher resource version. The function returns false if a version
// is not a number.
func olderPod(a, b *corev1.Pod) bool {
	versionA, errA := strconv.ParseUint(a.ResourceVersion, 10, 64)
	versionB, errB := strconv.ParseUint(b.ResourceVersion, 10, 64)
	return errA == nil && errB == nil && versionA < versionB
}

// olderThan reports whether an answer is older than the answer a about the same
// sandbox, which came before. That is possible only for two reads at the same
// time.
func (r *podRead) olderThan(a *podRead) bool {
	switch {
	case !r.started.Before(a.stopped):
		// The resource versions do not count here. They go back when a person
		// restores the database of the cluster.
		return false
	case r.uid == a.uid && r.gone() != a.gone():
		return a.gone()
	case r.pod != nil && a.pod != nil && olderPod(r.pod, a.pod):
		return true
	case r.pod != nil && a.pod != nil && olderPod(a.pod, r.pod):
		return false
	}
	return r.started.Before(a.started)
}

// keepAnswer records an answer, if warren has no newer answer about the
// sandbox. The caller must hold m.mu.
//
// Only an answer that shows a ready pod confirms its address. The status of a
// different pod can have an address that the pod lost.
func (st *state) keepAnswer(r *podRead) {
	if r.started.After(st.unconfirmed) && usablePod(r.pod, r.uid) != nil {
		st.unconfirmed = time.Time{}
	}
	if st.answer == nil || !r.olderThan(st.answer) {
		st.answer = r
	}
}

// cacheBehind reports whether the pod of the cache can be older than the last
// answer of the API server. After an outage, the API server sends the missed
// changes in sequence, thus the first ones are older than the answer. The
// instance that sends them can also be behind the instance that gave the
// answer. The new watch does not show that.
//
// An answer that shows no pod has no resource version. If the cache then shows
// a different pod of the sandbox, warren does not know if that pod came before
// or after the answer. Warren must read that pod one time. The caller must hold
// m.mu.
func (st *state) cacheBehind(cached *corev1.Pod) bool {
	a := st.answer
	switch {
	case a == nil:
		return false
	case a.pod == nil:
		return true
	case a.pod.UID == cached.UID:
		return olderPod(cached, a.pod)
	}
	return !olderPod(a.pod, cached)
}

// knownPodLocked returns the newest state that warren knows of the pod with
// this UID: the pod of the cache, or the pod of the last answer of the API
// server. It returns nil if the pod is gone. A sandbox has one pod at a time,
// thus a pod is also gone when a newer answer shows a different pod. An event
// after the start of the read counts as newer than the answer, if its resource
// version does not show that it is older. The caller must hold m.mu.
func (m *Manager) knownPodLocked(name string, uid types.UID) *corev1.Pod {
	cached := m.pod(name)
	if cached == nil || cached.UID != uid {
		return nil
	}
	st := m.sandboxes[name]
	if st == nil || st.answer == nil {
		return cached
	}
	switch a := st.answer; {
	case a.gone() && a.uid == uid:
		return nil
	case a.pod == nil || a.cached != cached && !olderPod(cached, a.pod):
		return cached
	case a.pod.UID != uid:
		return nil
	default:
		return a.pod
	}
}

// lastKnownPod returns the last state that warren knows of a pod, for the time
// in which the API server does not answer. cause is the error of the last
// read.
//
// It returns nil if warren did not examine the key on the pod before. The key
// check would send the key to an address that nothing confirms, and a wrong
// reply would delete the pod of the user. It also returns nil if warren knows
// that a different sandbox got the address.
func (m *Manager) lastKnownPod(name string, uid types.UID, cause error) *corev1.Pod {
	m.mu.Lock()
	st, pod := m.stateLocked(name), usablePod(m.knownPodLocked(name, uid), uid)
	if pod == nil || !st.keyOperates(pod) || m.addressMovedLocked(pod) {
		m.mu.Unlock()
		return nil
	}
	now := m.now()
	st.unconfirmed = now
	warn := now.Sub(m.reads.silentWarned) >= confirmWarnInterval
	if warn {
		m.reads.silentWarned = now
	}
	m.mu.Unlock()
	if warn {
		m.cfg.Logger.Warn("the Kubernetes API does not answer, and the pod watch does not operate. Warren uses the last known address of a sandbox. "+
			"A different sandbox can have that address. Examine the Kubernetes API.", "sandbox", name, "error", cause.Error())
	}
	return pod
}

// addressMovedLocked reports whether a different sandbox has the address of
// this pod in an answer that is newer than the state of this pod. The pod does
// not have the address then. The status of a pod that stops keeps its address
// while a new pod gets it, thus such a pod does not count. The caller must hold
// m.mu.
func (m *Manager) addressMovedLocked(pod *corev1.Pod) bool {
	for _, st := range m.sandboxes {
		if st.answer == nil || st.answer.pod == nil {
			continue
		}
		if p := st.answer.pod; olderPod(pod, p) && p.DeletionTimestamp == nil && !podTerminal(p) &&
			slices.Contains(podAddresses(p), pod.Status.PodIP) {
			return true
		}
	}
	return false
}

// confirmLeases looks each podWatchCheck for the leases on an address with no
// confirmation, and it reads their pods. It ends with the context.
//
// Two types of leases have no confirmation:
//
//   - A lease on the last known address (refer to lastKnownPod).
//   - A lease from before a long loss of the pod watch. Warren finds a loss late
//     if the connection gives no error, and the cache was old before that.
func (m *Manager) confirmLeases(ctx context.Context) {
	ticker := time.NewTicker(m.podWatch.check)
	defer ticker.Stop()
	// marked is the last loss after which the leases got the mark.
	var marked time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		lost, long := m.podWatch.longLoss()
		mark := long && !lost.Equal(marked)
		if mark {
			marked = lost
		}
		m.readLeasePods(ctx, mark)
	}
}

// readLeasePods reads the pod of each sandbox that has a lease on an address with
// no confirmation, one time. This continues at each look, until an answer
// confirms the address or gives the notice to the lease. A WebSocket on that
// lease can stay open for hours. The next request to the sandbox would read the
// pod, but it does not always come. A fresh cache does not replace the read: the
// new watch can be behind. With mark, each lease of this time needs a new
// confirmation.
func (m *Manager) readLeasePods(ctx context.Context, mark bool) {
	var pods []*corev1.Pod
	m.mu.Lock()
	for name, st := range m.sandboxes {
		if len(st.leases) == 0 {
			continue
		}
		if mark && st.unconfirmed.IsZero() {
			st.unconfirmed = m.now()
		}
		if pod := m.pod(name); pod != nil && !st.unconfirmed.IsZero() {
			pods = append(pods, pod)
		}
	}
	m.mu.Unlock()
	// The reads of a group are at the same time. If not, a lease with an old
	// address waits for the reads of all others.
	for group := range slices.Chunk(pods, confirmGroup) {
		var reads []*podRead
		m.mu.Lock()
		for _, pod := range group {
			reads = append(reads, m.readPodLocked(ctx, m.stateLocked(pod.Name), pod))
		}
		m.mu.Unlock()
		// An answer gives the notice to the leases: refer to podReadEnded. If no
		// read of a group has one, the next group would have none too.
		answer := false
		for _, r := range reads {
			<-r.done
			answer = answer || r.result == readState
		}
		if !answer {
			return
		}
	}
}

// announceLostLocked gives the notice to the leases on the pod of the cache that
// lost their pod. The pod is gone, or it stops, or it failed, or it does not have
// the address of the lease. A lease can have an old address, because the pod
// watch and the API server did not operate at its start. A WebSocket on that
// lease would continue with no end, and a different sandbox can have the old
// address. The status of a pod that stops or failed keeps its old address, thus
// the address alone does not show the loss.
//
// The newest state of the pod counts, and not the last event. That event can be
// older than the last answer of the API server, and a lease with the correct
// address would get the notice. The caller must hold m.mu.
func (m *Manager) announceLostLocked(name string) {
	cached, st := m.pod(name), m.sandboxes[name]
	if cached == nil || st == nil {
		return
	}
	reason, ends := "", true
	pod := m.knownPodLocked(name, cached.UID)
	if pod != nil {
		reason = pod.Annotations[AnnotationStopReason]
		ends = pod.DeletionTimestamp != nil || stopDecided(pod) || podTerminal(pod)
	}
	for l := range st.leases {
		if l.uid == cached.UID && (ends || pod.Status.PodIP != "" && !slices.Contains(podAddresses(pod), l.target.URL.Hostname())) {
			l.announceLocked(reason)
		}
	}
}
