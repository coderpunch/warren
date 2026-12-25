package kube

import (
	"context"
	"errors"
	"net/http"
	"slices"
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
	// did not answer. No request waits for a read in that time.
	silentTime = 5 * time.Second
	// confirmWarnInterval is the minimum time between two log records about
	// the same problem with the reads.
	confirmWarnInterval = time.Minute
)

// errPodChanged means that no request can use a pod now, or that the pod has
// a different address. It shows nothing about the connection to the pod.
var errPodChanged = errors.New("the pod of the sandbox changed, or the Kubernetes API does not confirm it")

// podRead is one read of a pod from the API server. The requests to one
// sandbox share it.
type podRead struct {
	uid     types.UID
	started time.Time
	// answers is podReads.answers at the start of the read.
	answers int

	// done closes at the end of the read. The result is complete then.
	done   chan struct{}
	result readResult
	// pod is the pod of the answer. It is nil if the pod with this UID is
	// gone. err is the error of a read with no answer.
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
	// nil. No request waits for it.
	probe *podRead
	// silentWarned and refusedWarned are the times of the last log records.
	silentWarned, refusedWarned time.Time
}

// currentPod returns the newest state that warren can get of a pod, or nil if
// no request can use the pod now. The caller then waits, as for a pod that is
// not ready.
//
// A fresh pod cache has that state, and the function sends no request. With a
// cache that is not fresh, the pod can be gone, and the sandbox of a different
// user can have its address. That sandbox would get the request and the key.
// Thus warren reads the pod from the API server. If the API server does not
// answer, warren continues with the last state that it knows (docs/protocol.md,
// section 9.5, decision 8).
func (m *Manager) currentPod(ctx context.Context, name string, uid types.UID) *corev1.Pod {
	if m.podWatch.fresh() {
		return usablePod(m.pod(name), uid)
	}
	m.mu.Lock()
	st := m.stateLocked(name)
	now, cause := m.now(), m.reads.silentErr
	r := st.read
	switch {
	case r != nil && r.uid == uid && r.ended() && r.result != readSilent && now.Sub(r.started) < confirmAge:
		// A different request got this answer a short time ago.
	case m.reads.silentAnswers == m.reads.answers && now.Sub(m.reads.silentAt) < silentTime:
		// The API server did not answer a short time ago. One read at a time
		// looks whether it answers again.
		if m.reads.probe == nil && now.Sub(m.reads.silentAt) >= confirmAge {
			m.reads.probe = m.readPodLocked(ctx, st, name, uid)
		}
		r = nil
	case r == nil || r.uid != uid || r.ended():
		r = m.readPodLocked(ctx, st, name, uid)
	}
	m.mu.Unlock()
	if r != nil {
		select {
		case <-r.done:
		case <-ctx.Done():
			return nil
		}
		if r.result != readSilent {
			return usablePod(r.pod, uid)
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

// readPodLocked starts a read of a pod. The read has its own time limit: the
// end of one request must not end the read of the other requests, and it
// shows nothing about the API server. The caller must hold m.mu.
func (m *Manager) readPodLocked(ctx context.Context, st *state, name string, uid types.UID) *podRead {
	r := &podRead{uid: uid, started: m.now(), answers: m.reads.answers, done: make(chan struct{})}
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
	switch {
	case err == nil:
		r.result = readState
		if pod.UID == r.uid {
			r.pod = pod
		}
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
	// An event of the pod after the start of the read can be newer than the
	// answer. It removed the read from the state (refer to podChanged).
	if st := m.sandboxes[name]; st != nil && st.read == r && r.result == readState {
		st.answer = r
		if r.pod == nil {
			m.announceLocked(name, r.uid, "")
		} else {
			m.announceMovedLocked(r.pod)
		}
	}
	warn := r.result == readRefused && now.Sub(m.reads.refusedWarned) >= confirmWarnInterval
	if warn {
		m.reads.refusedWarned = now
	}
	close(r.done)
	m.mu.Unlock()
	if warn {
		m.cfg.Logger.Warn("the Kubernetes API refuses to show the pod of a sandbox, and the pod watch does not operate. "+
			"The requests to the sandboxes must wait. Examine the Role and the service account of warren.", "sandbox", name, "error", err.Error())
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

// knownPodLocked returns the last state that warren knows of the pod with this
// UID: the answer of the last read, or the pod of the cache. An answer is newer
// than the cache, because each event of the pod removes the answer. The caller
// must hold m.mu.
func (m *Manager) knownPodLocked(name string, uid types.UID) *corev1.Pod {
	if st := m.sandboxes[name]; st != nil && st.answer != nil && st.answer.uid == uid {
		return st.answer.pod
	}
	return m.pod(name)
}

// lastKnownPod returns the last state that warren knows of a pod, for the time
// in which the API server does not answer. cause is the error of the last
// read.
//
// It returns nil if warren did not examine the key on the pod before. The key
// check would send the key to an address that nothing confirms, and a wrong
// reply would delete the pod of the user.
func (m *Manager) lastKnownPod(name string, uid types.UID, cause error) *corev1.Pod {
	m.mu.Lock()
	pod := usablePod(m.knownPodLocked(name, uid), uid)
	if pod == nil || !m.stateLocked(name).keyOperates(pod) {
		m.mu.Unlock()
		return nil
	}
	now := m.now()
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

// announceMovedLocked gives the notice to each lease on the pod whose address
// is not an address of the pod. A lease can have an old address, because the
// pod watch and the API server did not operate at its start. A WebSocket on
// that lease would continue with no end, and a different sandbox can have the
// old address. The caller must hold m.mu.
func (m *Manager) announceMovedLocked(pod *corev1.Pod) {
	st := m.sandboxes[pod.Name]
	if st == nil || pod.Status.PodIP == "" {
		return
	}
	for l := range st.leases {
		if l.uid == pod.UID && !slices.Contains(podAddresses(pod), l.target.URL.Hostname()) {
			l.announceLocked("")
		}
	}
}
