package kube

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/coderpunch/warren/internal/policy"
	"github.com/coderpunch/warren/internal/schedule"
)

const (
	// persistInterval is the minimum time between two writes of the
	// activity annotation of one pod.
	persistInterval = time.Minute
	// orphanAge is the minimum age of a Secret with no pod before the
	// reaper deletes it. A start request makes the Secret before the pod.
	orphanAge = 2 * time.Minute
)

// activity returns the time of the last use of a pod.
func (m *Manager) activity(pod *corev1.Pod, st *state) time.Time {
	// A time from before the pod is the activity of a previous pod.
	if st != nil && st.lastActivity.After(pod.CreationTimestamp.Time) {
		return st.lastActivity
	}
	last := pod.CreationTimestamp.Time
	if t, err := time.Parse(timeFormat, pod.Annotations[AnnotationActivity]); err == nil && t.After(last) {
		last = t
	} else if t := readySince(pod); t.After(last) {
		// The pod has no recorded use. No request could use it before it was
		// ready, thus the time of the start does not count. This is not for a
		// pod with a recorded use: a container that starts again is not a use.
		last = t
	}
	// Warren has no lease data from before its start. Do not stop a
	// sandbox immediately after a restart of warren.
	if m.started.After(last) {
		last = m.started
	}
	return last
}

// readySince returns the time from which a pod is ready, or the zero time if
// it is not ready.
func readySince(pod *corev1.Pod) time.Time {
	for _, c := range pod.Status.Conditions {
		if c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue {
			return c.LastTransitionTime.Time
		}
	}
	return time.Time{}
}

// notReadySince returns the time from which a pod is not ready.
func notReadySince(pod *corev1.Pod) time.Time {
	for _, c := range pod.Status.Conditions {
		if c.Type == corev1.PodReady && c.Status != corev1.ConditionTrue && !c.LastTransitionTime.IsZero() {
			return c.LastTransitionTime.Time
		}
	}
	return pod.CreationTimestamp.Time
}

// idleTimeout returns the idle time for a pod. It comes from the policy of
// this time, thus a change of the policy file applies to the pods that
// exist. For a held template, the policy has the times of the template
// rules (docs/specs/06-writable-templates.md, section 7.3). If the template
// has no policy, the idle time comes from the annotation that the pod got
// at its start.
func (m *Manager) idleTimeout(pod *corev1.Pod) time.Duration {
	if pol, ok := m.lifetimePolicy(pod); ok {
		if pol.IdleTimeout != nil {
			return *pol.IdleTimeout
		}
		return m.cfg.IdleTimeout
	}
	if v, ok := pod.Annotations[AnnotationIdleTimeout]; ok {
		if d, err := time.ParseDuration(v); err == nil && d >= 0 {
			return d
		}
	}
	return m.cfg.IdleTimeout
}

// maxLifetime returns the maximum lifetime for a pod. It comes from the
// policy of this time, as the idle time does. If the template has no policy,
// it returns 0: the next run stops the pod with the reason no_policy.
func (m *Manager) maxLifetime(pod *corev1.Pod) time.Duration {
	pol, ok := m.lifetimePolicy(pod)
	if !ok {
		return 0
	}
	if pol.MaxLifetime != nil {
		return *pol.MaxLifetime
	}
	return m.cfg.MaxLifetime
}

// lifetimePolicy returns the policy that gives the idle time and the
// maximum lifetime of a pod: the policy of a usable template, of a blocked
// template, or of a held template. The pods of a blocked template and of a
// held template continue until a time limit stops them
// (docs/specs/06-writable-templates.md, R12).
func (m *Manager) lifetimePolicy(pod *corev1.Pod) (policy.Policy, bool) {
	pol, status := m.podPolicy(pod.Labels)
	switch status {
	case policy.StatusUsable, policy.StatusBlocked, policy.StatusHeld:
		return pol, true
	}
	return policy.Policy{}, false
}

// volumeGoneAfter is the minimum age of a pod before the reaper deletes it
// because its volume is absent. The cache of the volumes can be later than
// the cache of the pods.
const volumeGoneAfter = 30 * time.Second

// lostVolume reports whether the volume of a pod is in deletion or absent.
// Such a pod cannot keep its files, or it cannot start.
func (m *Manager) lostVolume(pod *corev1.Pod, now time.Time) bool {
	if !usesVolume(pod) {
		return false
	}
	v := m.volume(pod.Name)
	if v != nil {
		return v.DeletionTimestamp != nil
	}
	if now.Sub(pod.CreationTimestamp.Time) <= volumeGoneAfter {
		return false
	}
	// The cache does not show the volume. Ask the API server before the
	// delete of a pod: the watch of the volumes can be broken.
	_, err := m.cfg.Client.CoreV1().PersistentVolumeClaims(m.cfg.Namespace).Get(context.Background(), pod.Name, metav1.GetOptions{})
	return apierrors.IsNotFound(err)
}

// Reap does one run of the reaper. It deletes sandboxes that are idle,
// failed, not ready for too long, or older than their maximum lifetime. It
// writes the activity time to the pods, it deletes Secrets that have no pod,
// and it deletes volumes that no sandbox used for the retention time of
// their policy. It adds the sandboxes that are due for a scheduled reset to
// the queue of the workers.
//
// The run gives the notice of all its stops first, and then waits one time
// for all of them. Thus the notice adds a maximum of Config.NoticeWait to one
// run, for each number of pods.
//
// After the call of Drain, Reap does nothing. A process that stops does not
// read the policy file, and in a rollout it does not know the leases of the
// new process. It could stop a sandbox that the new process serves. The new
// process has its own reaper.
func (m *Manager) Reap(ctx context.Context) {
	m.mu.Lock()
	draining := m.draining
	m.mu.Unlock()
	if draining {
		return
	}
	now := m.now()
	// A person or a different program can delete or change the policy that
	// refuses all connections in the sandbox namespace.
	if err := m.ensureDefaultDeny(ctx); err != nil {
		text := "warren cannot examine the network policy of the sandbox namespace"
		if !m.networkReady.Load() {
			text = "the sandbox namespace has no network policy that refuses all connections, and warren cannot make it. No sandbox can start."
		}
		m.cfg.Logger.Error(text, "error", err.Error())
	}
	// live has the names of the Secrets that a pod uses. The network policy
	// of a pod has the same name.
	live := map[string]bool{}
	var pods []*corev1.Pod
	// The records of the runtime classes follow the classes in use. A
	// class that goes out of the list loses its result.
	m.syncClasses(m.classList(), m.canaryNow())
	// A pod of a previous version of warren has no network policy of its
	// own. The policy of the namespace refuses its connections only when
	// that policy exists and the cluster applies network policies to a pod
	// of the runtime class of that pod. Without the two conditions, this
	// process starts no sandbox of the class, and such a pod can operate for
	// a process of the previous version, for example in a rollout that does
	// not complete. The reaper then does not stop the pod because of its
	// version. The other rules apply to the pod: possibly no process of the
	// previous version operates.
	namespaceReady := m.networkReady.Load()
	previous := 0
	// stops has the stops of this run. The delete requests come after the
	// wait for the notice.
	var stops []*podStop
	stop := func(pod *corev1.Pod, reason string, idleOnly bool) {
		if s := m.beginStop(ctx, pod, reason, idleOnly); s != nil {
			stops = append(stops, s)
		}
	}
	defer func() {
		if previous > 0 {
			m.cfg.Logger.Warn("warren stopped sandboxes that a previous version of warren started. They had no network policy and not the security settings of this version. "+
				"Their volumes stay. Files that were not on a volume are lost.", "sandboxes", previous)
		}
	}()
	for _, obj := range m.informer.GetStore().List() {
		pod := obj.(*corev1.Pod)
		if pod.Labels[LabelManagedBy] != ManagedByValue {
			// The cache has only the pods of warren. This check is a second
			// protection: the reaper runs at the same time as the test of
			// the network plugin, and it must not stop the test pod.
			continue
		}
		pods = append(pods, pod)
		live[podSecretName(pod)] = true
		if pod.DeletionTimestamp != nil {
			m.forceDelete(ctx, pod, now)
			continue
		}
		if pod.Labels[LabelStart] == "" && namespaceReady && m.classProven(podClass(pod)) {
			// A previous version of warren made this pod. It has no network
			// policy of its own, thus the policy of the namespace refuses
			// all its connections, also the connections from warren.
			stop(pod, "no_network_policy", false)
			continue
		}

		m.mu.Lock()
		st := m.sandboxes[pod.Name]
		leases := 0
		if st != nil {
			leases = len(st.leases)
			if leases > 0 {
				// An open request or WebSocket is activity.
				st.lastActivity = now
			}
		}
		last := m.activity(pod, st)
		var persist bool
		if st != nil && last.Sub(st.persisted) >= persistInterval {
			st.persisted = last
			persist = true
		}
		m.mu.Unlock()

		m.warnUnschedulable(pod, now)
		m.warnNoSandbox(pod, now)
		startError := m.startError(pod, now)
		lifetime := m.maxLifetime(pod)
		pol, status := m.podPolicy(pod.Labels)
		switch {
		case stopDecided(pod):
			// A warren process decided to stop the pod, and the pod has no
			// deletion time. The delete request failed, or the process
			// stopped before it. Complete the stop.
			stop(pod, knownReason(pod.Annotations[AnnotationStopReason]), false)
		case podTerminal(pod):
			stop(pod, "failed", false)
		case m.lostVolume(pod, now):
			// A different process or a person deleted the volume. All that
			// the user writes now is lost. Stop the pod, thus the next
			// start makes a new volume.
			stop(pod, "volume_gone", false)
		case status == policy.StatusDeleting:
			// A delete of the user template is in progress
			// (docs/specs/06-writable-templates.md, section 7.7). One
			// delete gives one reason: the case of orphan does not
			// apply.
			stop(pod, "template_deleted", false)
		case orphan(pol, status, pod.Labels):
			// The policy of the pod is not in the file, or it has a
			// different scope. This is also the case for a pod whose ID
			// went from a file policy to a user template, or the opposite
			// (refer to ownPolicy). No new request can get to the pod. An open
			// terminal would keep the pod and its network connections, thus
			// warren does not wait for the end of the connections: the
			// removal of a policy must stop its sandboxes.
			stop(pod, "no_policy", false)
		case startError:
			stop(pod, "start_error", false)
		case !podReady(pod) && now.Sub(notReadySince(pod)) > m.cfg.StartTimeout:
			stop(pod, "not_ready", false)
		case lifetime > 0 && now.Sub(pod.CreationTimestamp.Time) > lifetime:
			// The age counts from the creation of the pod, which a sandbox
			// cannot change. Open connections do not prevent the stop.
			s := m.beginStop(ctx, pod, "max_lifetime", false)
			if s == nil {
				// A different stop of the pod is in progress, or the pod
				// is gone.
				break
			}
			// The warning comes before the delete request.
			if !podReady(pod) {
				m.cfg.Logger.Warn("warren stopped a sandbox at its maximum lifetime before the sandbox was ready. The maximum lifetime of the policy is too short.",
					"sandbox", pod.Name, "template", pod.Labels[LabelTemplate])
			}
			stops = append(stops, s)
		case podReady(pod) && leases == 0 && m.idleTimeout(pod) > 0 && now.Sub(last) > m.idleTimeout(pod):
			// beginStop looks at the leases again, together with its mark.
			stop(pod, "idle", true)
		case persist:
			m.persistActivity(ctx, pod, last)
		}
	}
	m.reportClasses(m.policiesSince())
	m.deleteOrphanSecrets(ctx, live, now)
	// The repair of the network policies comes before the wait for the
	// notice. It is not later than without a notice.
	m.reconcileNetworkPolicies(ctx, pods, live, &stops)
	// All Done channels of the run closed before this wait.
	m.awaitNotice(ctx, stops)
	for _, s := range stops {
		if m.sendDelete(ctx, s) == nil && s.reason == "no_network_policy" {
			previous++
		}
	}
	changed := m.reapVolumes(ctx, now)
	// The volume delete delay does not apply to the delete of a user
	// template (docs/specs/06-writable-templates.md, section 5.4).
	m.continueTemplateDeletes(ctx, now)
	// The scheduled resets come last. The function reads the clock again.
	m.reapSchedules(ctx, changed)
	m.endLostStarts(ctx, now)

	// Remove the records that have nothing behind them.
	m.mu.Lock()
	for name := range m.sandboxes {
		m.dropLocked(name)
	}
	for name, bad := range m.badKeys {
		if now.Sub(bad.last) > time.Hour {
			delete(m.badKeys, name)
		}
	}
	for name, failure := range m.startFailures {
		if now.Sub(failure.last) > time.Hour {
			delete(m.startFailures, name)
		}
	}
	for name, last := range m.fileObjects {
		if now.Sub(last) >= fileObjectWarnInterval {
			delete(m.fileObjects, name)
		}
	}
	for name, failure := range m.resetFailures {
		if now.Sub(failure.last) > time.Hour {
			delete(m.resetFailures, name)
		}
	}
	m.mu.Unlock()
}

// endLostStarts removes the mark "creating" of the starts whose pod went away
// before the cache showed it: the pod was made and deleted in a gap of the pod
// watch. No event comes for such a pod. The mark would hold a place in the
// limits, and the retention time and the scheduled reset would skip the
// volume. The API server must confirm that there is no pod, because the cache
// can be late.
func (m *Manager) endLostStarts(ctx context.Context, now time.Time) {
	lost := map[string]time.Time{}
	m.mu.Lock()
	for name, st := range m.sandboxes {
		if st.creating && !st.starting && now.Sub(st.createStart) >= createStale && m.pod(name) == nil {
			lost[name] = st.createStart
		}
	}
	m.mu.Unlock()
	for name, at := range lost {
		if _, err := m.cfg.Client.CoreV1().Pods(m.cfg.Namespace).Get(ctx, name, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			continue
		}
		m.mu.Lock()
		// A new start of the sandbox has a new time.
		if st := m.sandboxes[name]; st != nil && !st.starting && st.createStart.Equal(at) {
			st.creating = false
			st.coldStart = false
		}
		m.mu.Unlock()
	}
}

// stuckMargin is the time after the end of the grace period at which warren
// removes a pod whose node does not confirm the deletion.
const stuckMargin = 2 * time.Minute

// forceDelete removes a pod that stays in deletion. The deletion time of a
// pod is the time at which its grace period ends.
//
// The removal does not wait for the node. It is safe only for a pod that has
// no data outside the pod. A pod with a volume can continue to operate on a
// node that does not answer. If warren removed it, the next pod would use
// the same volume at the same time, and the files could break. Warren thus
// keeps such a pod, and the sandbox is not available until Kubernetes
// removes the pod.
func (m *Manager) forceDelete(ctx context.Context, pod *corev1.Pod, now time.Time) {
	if now.Sub(pod.DeletionTimestamp.Time) <= stuckMargin {
		return
	}
	if usesVolume(pod) && pod.Spec.NodeName != "" {
		m.mu.Lock()
		st := m.stateLocked(pod.Name)
		logged := st.stuck == pod.UID
		st.stuck = pod.UID
		m.mu.Unlock()
		if !logged {
			m.cfg.Logger.Warn("a sandbox with a volume stays in deletion. Warren does not remove it, because its node can still write to the volume. "+
				"Examine the node.", "sandbox", pod.Name, "node", pod.Spec.NodeName)
		}
		return
	}
	zero := int64(0)
	err := m.cfg.Client.CoreV1().Pods(m.cfg.Namespace).Delete(ctx, pod.Name, metav1.DeleteOptions{
		GracePeriodSeconds: &zero,
		Preconditions:      &metav1.Preconditions{UID: &pod.UID},
	})
	if err != nil && !apierrors.IsNotFound(err) {
		m.cfg.Logger.Warn("cannot remove a sandbox that stays in deletion", "sandbox", pod.Name, "error", err.Error())
		return
	}
	m.cfg.Metrics.Reap("stuck")
	m.cfg.Logger.Info("sandbox removed", "log", "audit", "sandbox", pod.Name, "reason", "stuck")
}

func (m *Manager) persistActivity(ctx context.Context, pod *corev1.Pod, last time.Time) {
	patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{
		"annotations": map[string]string{AnnotationActivity: last.UTC().Format(timeFormat)},
	}})
	_, err := m.cfg.Client.CoreV1().Pods(m.cfg.Namespace).Patch(ctx, pod.Name, types.MergePatchType, patch, metav1.PatchOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		m.cfg.Logger.Debug("cannot write the activity time", "sandbox", pod.Name, "error", err.Error())
	}
}

// deleteOrphanSecrets deletes the Secrets of warren that have no pod. Such
// a Secret stays when warren stops in the middle of a start request.
func (m *Manager) deleteOrphanSecrets(ctx context.Context, live map[string]bool, now time.Time) {
	secrets := m.cfg.Client.CoreV1().Secrets(m.cfg.Namespace)
	list, err := secrets.List(ctx, metav1.ListOptions{LabelSelector: managedSelector})
	if err != nil {
		m.cfg.Logger.Debug("cannot list Secrets", "error", err.Error())
		return
	}
	for i := range list.Items {
		s := &list.Items[i]
		if live[s.Name] || now.Sub(s.CreationTimestamp.Time) < orphanAge {
			continue
		}
		// A start request makes the Secret before the pod.
		m.mu.Lock()
		st := m.sandboxes[s.Labels[LabelSandbox]]
		starting := st != nil && (st.starting || st.creating)
		m.mu.Unlock()
		if starting || m.podUses(ctx, s.Labels[LabelSandbox], s.Name) {
			continue
		}
		if err := secrets.Delete(ctx, s.Name, metav1.DeleteOptions{
			Preconditions: &metav1.Preconditions{UID: &s.UID},
		}); err == nil {
			m.cfg.Logger.Info("deleted a Secret that had no sandbox", "secret", s.Name)
		}
	}
}

// podUses reports whether the pod of a sandbox uses the Secret and the network
// policy with this name. The question goes to the API server, because the pod
// cache can be old: in a rollout, the other warren process can start the pod
// while the pod watch of this process does not operate. Without the Secret, the
// next warren process has no key of the pod, and it stops the sandbox. Without
// the network policy, no request gets to the sandbox. If the API server does not
// answer, the function returns true.
//
// An object with no sandbox label has no pod, for example a copy that a person
// made. The client refuses a request with no name.
func (m *Manager) podUses(ctx context.Context, sandbox, name string) bool {
	if sandbox == "" {
		return false
	}
	pod, err := m.cfg.Client.CoreV1().Pods(m.cfg.Namespace).Get(ctx, sandbox, metav1.GetOptions{})
	if err != nil {
		return !apierrors.IsNotFound(err)
	}
	return podSecretName(pod) == name
}

// unschedulableAfter is the time after which warren writes a log record for
// a pod that has no node.
const unschedulableAfter = time.Minute

// warnUnschedulable writes one log record for a pod for which Kubernetes
// finds no node. The usual causes are a volume that cannot bind, a volume on
// a node that the policy does not permit, and no free resources. Without
// the record, an administrator sees only sandboxes that are not ready.
func (m *Manager) warnUnschedulable(pod *corev1.Pod, now time.Time) {
	if pod.Spec.NodeName != "" {
		return
	}
	for _, c := range pod.Status.Conditions {
		if c.Type != corev1.PodScheduled || c.Status != corev1.ConditionFalse || c.Reason != corev1.PodReasonUnschedulable ||
			now.Sub(c.LastTransitionTime.Time) < unschedulableAfter {
			continue
		}
		m.mu.Lock()
		st := m.stateLocked(pod.Name)
		logged := st.unschedulable == pod.UID
		st.unschedulable = pod.UID
		m.mu.Unlock()
		if !logged {
			m.cfg.Logger.Warn("Kubernetes finds no node for a sandbox", "sandbox", pod.Name,
				"template", pod.Labels[LabelTemplate], "message", c.Message)
		}
	}
}

// noSandboxAfter is the time after which warren writes a log record for a
// pod whose node does not make the pod sandbox.
const noSandboxAfter = time.Minute

// warnNoSandbox writes one log record for a pod whose node does not make
// the pod sandbox: the pod has a node, and its condition
// PodReadyToStartContainers has the status False for more than
// noSandboxAfter (docs/specs/07-kata-microvm.md, section 5.3). A usual
// cause is a node that does not have the handler of the runtime class.
// Warren does not read the events of Kubernetes: the record gives the
// command that shows them. An older Kubernetes version does not set the
// condition. The pod stops with the reason not_ready after the time of
// --start-timeout, as without the record.
func (m *Manager) warnNoSandbox(pod *corev1.Pod, now time.Time) {
	// The kubelet destroys the pod sandbox of a pod that stopped. A pod that
	// a warren process decided to stop can also be such a pod. Neither is
	// a node that does not make the pod sandbox.
	if pod.Spec.NodeName == "" || podTerminal(pod) || stopDecided(pod) {
		return
	}
	for _, c := range pod.Status.Conditions {
		if c.Type != corev1.PodReadyToStartContainers || c.Status != corev1.ConditionFalse ||
			now.Sub(c.LastTransitionTime.Time) <= noSandboxAfter {
			continue
		}
		m.mu.Lock()
		st := m.stateLocked(pod.Name)
		logged := st.noSandbox == pod.UID
		st.noSandbox = pod.UID
		m.mu.Unlock()
		if !logged {
			m.cfg.Logger.Warn("the node of a sandbox does not make the pod sandbox", "sandbox", pod.Name,
				"template", pod.Labels[LabelTemplate], "runtime_class", podClass(pod), "node", pod.Spec.NodeName,
				"command", sandboxCommand(m.cfg.Namespace))
		}
		return
	}
}

// startErrorAfter is the time after which warren stops a pod whose container
// cannot start. It counts from the time at which warren saw a cause that
// stops the pod first, until the pod is ready again.
const startErrorAfter = 2 * time.Minute

// waitingErrors are the causes for which a container does not start, and
// which do not go away. The usual cause is an image that does not agree with
// the start command or the user ID of the policy. The second value tells if
// warren stops the pod early: an image that Kubernetes cannot pull at this
// time can come later.
var waitingErrors = map[string]bool{
	"CreateContainerConfigError": true, "CreateContainerError": true, "RunContainerError": true,
	"CrashLoopBackOff": true, "InvalidImageName": true, "ErrImageNeverPull": true,
	"ErrImagePull": false, "ImagePullBackOff": false,
}

// startError writes one log record for each cause for which the container of
// a pod cannot start. Without the record, an administrator sees only a
// sandbox that is not ready. It reports true when warren must stop the pod.
func (m *Manager) startError(pod *corev1.Pod, now time.Time) bool {
	for _, c := range pod.Status.ContainerStatuses {
		w := c.State.Waiting
		if c.Name != containerName || w == nil {
			continue
		}
		stop, known := waitingErrors[w.Reason]
		if !known {
			continue
		}
		m.mu.Lock()
		st := m.stateLocked(pod.Name)
		if st.waiting != pod.UID {
			st.waiting, st.waitingReasons, st.waitingSince = pod.UID, nil, time.Time{}
		}
		logged := slices.Contains(st.waitingReasons, w.Reason)
		if !logged {
			st.waitingReasons = append(st.waitingReasons, w.Reason)
		}
		// An image that Kubernetes cannot pull is not a container that
		// cannot start: the time starts at the first cause that stops the
		// pod. A later image error does not start the time again. If it
		// did, a pod with the two causes in turn would stay with no end.
		if stop && st.waitingSince.IsZero() {
			st.waitingSince = now
		}
		since := st.waitingSince
		m.mu.Unlock()
		if !logged {
			m.cfg.Logger.Warn("the container of a sandbox cannot start. Examine the image, the command, and the user ID of the policy.",
				"sandbox", pod.Name, "template", pod.Labels[LabelTemplate], "reason", w.Reason, "message", w.Message,
				"runtime_class", podClass(pod))
		}
		// The time counts from the first sight of a cause that stops the
		// pod, not from the start of the pod. A sandbox that operated, and
		// whose container then stops again and again, gets the same time as a
		// new sandbox: Kubernetes starts the container again with the same
		// home directory.
		return stop && now.Sub(since) > startErrorAfter
	}
	if podReady(pod) {
		// The container operates. A later error is a new condition.
		m.mu.Lock()
		if st := m.sandboxes[pod.Name]; st != nil && st.waiting == pod.UID {
			st.waiting = ""
		}
		m.mu.Unlock()
	}
	return false
}

// reapVolumes marks the volumes that no sandbox uses, and deletes a volume
// when its mark is older than the retention time of its policy.
//
// The mark is the annotation "unused-since". The reaper sets it when a
// volume has no pod, and a start removes it before it makes the pod. Thus
// the time of a volume counts from the stop of its sandbox, and it survives
// a restart of warren.
//
// A volume with no usable or blocked policy of its scope has no mark. No
// person can use the sandbox at that time, thus the time does not count. When
// the policy comes back, the retention time starts again. If the mark stayed,
// warren would delete the files of the users immediately after the return.
//
// The result has the volumes whose mark this run changed, by their names, as
// the API server returned them. The cache can have the previous version.
func (m *Manager) reapVolumes(ctx context.Context, now time.Time) map[string]*corev1.PersistentVolumeClaim {
	changed := map[string]*corev1.PersistentVolumeClaim{}
	write := func(pvc *corev1.PersistentVolumeClaim, value string) {
		if v := m.markVolume(ctx, pvc, value); v != nil {
			changed[pvc.Name] = v
		}
	}
	pvcs := m.cfg.Client.CoreV1().PersistentVolumeClaims(m.cfg.Namespace)
	// For some time after its start and after a change of the policies,
	// warren deletes no volume. A policy file with a retention time that is
	// too short would delete many volumes at the first run. The log record
	// tells the administrator the number.
	since := m.policiesSince()
	hold := m.deleteDelay(since, now)
	m.reportVolumes(now, since, hold)
	for _, obj := range m.volumes.GetStore().List() {
		pvc := obj.(*corev1.PersistentVolumeClaim)
		if pvc.DeletionTimestamp != nil {
			continue
		}
		name := pvc.Name
		mark, marked := pvc.Annotations[AnnotationUnusedSince]

		// Do not change a volume while a start or a reset uses it, and let
		// no start begin while this function works on the volume.
		m.mu.Lock()
		st := m.sandboxes[name]
		// After a change of the storage type to ephemeral, the pod of the
		// sandbox does not use the volume.
		pod := m.pod(name)
		inUse := pod != nil && usesVolume(pod)
		busy := inUse || (st != nil && (st.starting || st.creating || st.resetting || st.volumeBusy))
		if !busy {
			m.stateLocked(name).volumeBusy = true
		}
		m.mu.Unlock()
		if busy {
			if marked && inUse {
				// A pod uses the volume, thus the mark is wrong.
				write(pvc, "")
			}
			continue
		}

		_, found := m.retentionPolicy(pvc)
		unused, err := time.Parse(timeFormat, mark)
		switch {
		case !found:
			if marked {
				write(pvc, "")
			}
		case !marked || err != nil || unused.After(now):
			write(pvc, now.UTC().Format(timeFormat))
		default:
			// Use the policy of this time.
			if hold || !m.expired(pvc, unused, now) {
				break
			}
			// The policies changed after the start of this run. The delete
			// delay starts again, and the next run writes the log record.
			if !m.policiesSince().Equal(since) {
				break
			}
			// Delete only the volume that this function examined, in the
			// state that it examined. A start of a different warren process
			// removes the mark, and that changes the resource version.
			err := pvcs.Delete(ctx, name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{
				UID: &pvc.UID, ResourceVersion: &pvc.ResourceVersion,
			}})
			switch {
			case err == nil:
				m.cfg.Metrics.VolumeDelete("retention")
				m.cfg.Logger.Info("volume deleted", "log", "audit", "sandbox", name, "reason", "retention",
					"template", pvc.Labels[LabelTemplate], "context", pvc.Annotations[AnnotationContext],
					"unused_since", mark)
			case !apierrors.IsNotFound(err) && !apierrors.IsConflict(err):
				m.cfg.Logger.Warn("cannot delete a volume", "sandbox", name, "error", err.Error())
			}
		}

		m.mu.Lock()
		if st := m.sandboxes[name]; st != nil {
			st.volumeBusy = false
			m.dropLocked(name)
		}
		m.wakeLocked()
		m.mu.Unlock()
	}
	return changed
}

// retentionPolicy returns the policy whose retention time applies to a
// volume. It returns false for a volume that has no policy: the policy is not
// in the file, or it has a different scope. Warren keeps such a volume: the
// retention time of a policy is not for the volumes of its previous scope. It
// also returns false for a volume of a held template, or of a template in
// deletion (docs/specs/06-writable-templates.md, section 7.3).
func (m *Manager) retentionPolicy(pvc *corev1.PersistentVolumeClaim) (policy.Policy, bool) {
	pol, status := m.volumePolicy(pvc.Labels)
	if (status != policy.StatusUsable && status != policy.StatusBlocked) || string(pol.Scope) != pvc.Labels[LabelScope] {
		return policy.Policy{}, false
	}
	return pol, true
}

// expired reports whether a volume with no pod is older than the retention
// time of its policy. A volume with no such policy is never expired: refer to
// retentionPolicy.
func (m *Manager) expired(pvc *corev1.PersistentVolumeClaim, since, now time.Time) bool {
	pol, found := m.retentionPolicy(pvc)
	return found && pol.Storage.Retention != nil && *pol.Storage.Retention > 0 && now.Sub(since) > *pol.Storage.Retention
}

// volumeInUse reports whether a pod uses the volume of a sandbox.
func (m *Manager) volumeInUse(name string) bool {
	pod := m.pod(name)
	return pod != nil && usesVolume(pod)
}

// reportVolumes writes one log record after the start of warren and after
// each change of the policies: the number of volumes that are past their
// retention time, and the number of volumes that have no policy.
func (m *Manager) reportVolumes(now, since time.Time, hold bool) {
	m.mu.Lock()
	done := m.volumesReported.Equal(since)
	m.volumesReported = since
	m.mu.Unlock()
	if done {
		return
	}
	expired, orphans := 0, 0
	for _, obj := range m.volumes.GetStore().List() {
		pvc := obj.(*corev1.PersistentVolumeClaim)
		if m.orphanVolume(pvc.Labels) {
			orphans++
		}
		if since, err := time.Parse(timeFormat, pvc.Annotations[AnnotationUnusedSince]); err == nil && !m.volumeInUse(pvc.Name) && m.expired(pvc, since, now) {
			expired++
		}
	}
	if expired > 0 {
		text := "volumes are past the retention time of their policy. Warren deletes them now."
		if hold {
			text = "volumes are past the retention time of their policy. Warren deletes them after the delay. " +
				"If this is not correct, change the policy file in that time."
		}
		m.cfg.Logger.Warn(text, "volumes", expired, "delay", m.cfg.VolumeDeleteDelay.String())
	}
	if orphans > 0 {
		m.cfg.Logger.Warn("volumes have no policy: their policy is not in the file, or it has a different scope. "+
			"Warren keeps them. Delete them with kubectl if they are not necessary.", "volumes", orphans)
	}
}

// reportClasses writes warnings after the start of warren and after each
// change of the policies: one record for each pair of a policy ID and a
// runtime class of its pods, when that class is not the class of the
// policy. A pod keeps its class when its policy gets a different class
// (docs/specs/07-kata-microvm.md, section 5.1). The count has the pods of
// the cache that are not in deletion and whose policy is in the source.
func (m *Manager) reportClasses(since time.Time) {
	m.mu.Lock()
	done := m.classesReported.Equal(since)
	m.classesReported = since
	m.mu.Unlock()
	if done {
		return
	}
	type pair struct{ template, class string }
	counts := map[pair]int{}
	policyClass := map[string]string{}
	for _, obj := range m.informer.GetStore().List() {
		pod := obj.(*corev1.Pod)
		if pod.Labels[LabelManagedBy] != ManagedByValue || pod.DeletionTimestamp != nil {
			continue
		}
		id := pod.Labels[LabelTemplate]
		pol, status := m.podPolicy(pod.Labels)
		if status != policy.StatusUsable && status != policy.StatusBlocked && status != policy.StatusHeld {
			continue
		}
		class := podClass(pod)
		if class == pol.RuntimeClassName || (class != "" && len(validation.IsDNS1123Subdomain(class)) > 0) {
			continue
		}
		policyClass[id] = pol.RuntimeClassName
		counts[pair{id, class}]++
	}
	pairs := slices.SortedFunc(maps.Keys(counts), func(a, b pair) int {
		return cmp.Or(strings.Compare(a.template, b.template), strings.Compare(a.class, b.class))
	})
	for _, p := range pairs {
		m.cfg.Logger.Warn("sandboxes operate with a different runtime class than their policy",
			"template", p.template, "pod_class", p.class, "policy_class", policyClass[p.template], "sandboxes", counts[p])
	}
}

// markVolume sets or removes the "unused-since" annotation of a volume. An
// empty value removes it. It returns the new version of the volume, or nil if
// the volume did not change.
func (m *Manager) markVolume(ctx context.Context, pvc *corev1.PersistentVolumeClaim, value string) *corev1.PersistentVolumeClaim {
	var v any
	if value != "" {
		v = value
	}
	// The resource version makes the change conditional: it fails if the
	// volume changed after the cache read it.
	patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{
		"resourceVersion": pvc.ResourceVersion,
		"annotations":     map[string]any{AnnotationUnusedSince: v},
	}})
	patched, err := m.cfg.Client.CoreV1().PersistentVolumeClaims(m.cfg.Namespace).Patch(ctx, pvc.Name, types.MergePatchType, patch, metav1.PatchOptions{})
	if err != nil {
		if !apierrors.IsNotFound(err) && !apierrors.IsConflict(err) {
			m.cfg.Logger.Debug("cannot write the mark of a volume", "sandbox", pvc.Name, "error", err.Error())
		}
		return nil
	}
	return patched
}

// scheduleObject is an object to which a schedule applies: a volume, or a
// pod that has its home directory in the pod.
type scheduleObject struct {
	metav1.Object
	volume bool
}

// reapSchedules applies the rules of the scheduled reset to each volume and
// to each pod that has its home directory in the pod
// (docs/specs/05-scheduled-reset.md, section 4.2). It writes and removes
// the marks, and it adds the due sandboxes to the queue of the workers. It
// never waits for a worker. It also writes the log records about the
// schedules, and the number of due sandboxes for the metrics.
//
// changed has the volumes that reapVolumes changed in this run. The cache can
// have their previous version, and each write to that version gets a conflict.
func (m *Manager) reapSchedules(ctx context.Context, changed map[string]*corev1.PersistentVolumeClaim) {
	// Read the policy time first. If the policies change after this read,
	// the workers drop the entries of this run (condition C2).
	since := m.policiesSince()
	groups := map[string][]scheduleObject{}
	for _, obj := range m.volumes.GetStore().List() {
		pvc := obj.(*corev1.PersistentVolumeClaim)
		// A volume in deletion goes away. reapVolumes also does not
		// examine it.
		if pvc.DeletionTimestamp == nil {
			if v := changed[pvc.Name]; v != nil && v.UID == pvc.UID {
				pvc = v
			}
			groups[pvc.Labels[LabelTemplate]] = append(groups[pvc.Labels[LabelTemplate]], scheduleObject{pvc, true})
		}
	}
	for _, obj := range m.informer.GetStore().List() {
		pod := obj.(*corev1.Pod)
		// The volume has the mark of a pod that uses a volume.
		if pod.Labels[LabelManagedBy] == ManagedByValue && pod.DeletionTimestamp == nil && !usesVolume(pod) {
			groups[pod.Labels[LabelTemplate]] = append(groups[pod.Labels[LabelTemplate]], scheduleObject{pod, false})
		}
	}
	ids := map[string]bool{}
	for id := range groups {
		ids[id] = true
	}
	// The first log record is also for a policy that has no object.
	if list, ok := m.cfg.Policies.(interface{ List() []policy.Policy }); ok {
		for _, p := range list.List() {
			ids[p.ID] = true
		}
	}
	m.mu.Lock()
	report := !m.schedulesReported.Equal(since)
	if report {
		m.schedulesReported = since
		clear(m.dueReported)
	}
	m.mu.Unlock()

	type candidate struct {
		item   resetItem
		now    time.Time
		hasPod bool
	}
	var candidates []candidate
	due := map[string]bool{}
	// The user templates get one record together, with the key
	// templateBaseID (docs/specs/05-scheduled-reset.md, section 4.4). All
	// user templates have the schedule of the template rules.
	var base struct {
		found            bool
		sched            *schedule.Schedule
		now, d           time.Time
		objects, dueObjs int
	}
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		pol, status := m.cfg.Policies.Lookup(id)
		// An object of the other source has no policy, and rule 1 applies
		// to it: refer to ownPolicy. It does not count. This comes before the
		// switch, which is for the objects of the user template only.
		var group []scheduleObject
		for _, o := range groups[id] {
			if _, own := ownPolicy(pol, status, o.GetLabels(), !o.volume); own != policy.StatusAbsent {
				group = append(group, o)
			} else if _, marked := o.GetAnnotations()[AnnotationResetSchedule]; marked {
				m.writeMark(ctx, o, "")
			}
		}
		switch status {
		case policy.StatusHeld, policy.StatusDeleting, policy.StatusUnknown:
			// No rule of the schedule applies, and the marks stay
			// (docs/specs/06-writable-templates.md, section 7.3).
			continue
		}
		// The schedule applies also to a blocked template (open item O16
		// of that specification).
		found := status == policy.StatusUsable || status == policy.StatusBlocked
		// Read the clock after the policy. A start can make an object, and
		// the policy file can change, after the start of the run. A mark
		// with the time of the start of the run could then be before the
		// creation of the object, or before the change of the schedule.
		now := m.now()
		sched := pol.Reset
		d := sched.Prev(now)
		hold := m.deleteDelay(since, now)
		objects, dueObjects := 0, 0
		for _, o := range group {
			mark, marked := o.GetAnnotations()[AnnotationResetSchedule]
			if !found || string(pol.Scope) != o.GetLabels()[LabelScope] || sched.None() {
				// Rule 1, and the rule for an object with no policy: a
				// policy that comes back into the file adds a schedule.
				if marked {
					m.writeMark(ctx, o, "")
				}
				continue
			}
			objects++
			at, correct := markTime(mark, sched, now)
			if !correct {
				// Rule 2. An object with no correct mark is never due.
				m.writeMark(ctx, o, scheduleMark(sched, now))
				continue
			}
			// Rule 3.
			if !d.After(at) {
				continue
			}
			dueObjects++
			name := o.GetName()
			due[name] = true
			pod := m.pod(name)
			// The volume cannot go away before a pod in deletion. Such a pod
			// can stay with no limit.
			if hold || (pod != nil && pod.DeletionTimestamp != nil) {
				continue
			}
			candidates = append(candidates, candidate{
				item: resetItem{name: name, volume: o.volume, uid: o.GetUID(), mark: mark, since: since,
					template: id},
				now:    now,
				hasPod: pod != nil,
			})
		}
		if sched.None() {
			continue
		}
		if pol.UserTemplate {
			base.found, base.sched, base.now, base.d = true, sched, now, d
			base.objects += objects
			base.dueObjs += dueObjects
			continue
		}
		m.reportSchedule(id, sched, now, d, since, report, hold, objects, dueObjects)
	}
	if base.found {
		m.reportSchedule(templateBaseID, base.sched, base.now, base.d, since, report, m.deleteDelay(since, base.now), base.objects, base.dueObjs)
	}
	m.resetsDue.Store(int64(len(due)))

	// One entry for each sandbox: the volume if it is due, else the pod. The
	// reset of a volume also stops the due pods of the sandbox.
	byName := map[string]candidate{}
	for _, c := range candidates {
		if prev, ok := byName[c.item.name]; !ok || (c.item.volume && !prev.item.volume) {
			byName[c.item.name] = c
		}
	}
	ordered := slices.SortedFunc(maps.Values(byName), func(a, b candidate) int {
		// The resets of files in use do not wait for the resets of volumes
		// with no use.
		if a.hasPod != b.hasPod {
			if a.hasPod {
				return -1
			}
			return 1
		}
		return strings.Compare(a.item.name, b.item.name)
	})
	m.mu.Lock()
	defer m.mu.Unlock()
	added := false
	for _, c := range ordered {
		name := c.item.name
		st := m.sandboxes[name]
		busy := st != nil && (st.starting || st.creating || st.resetting || st.volumeBusy)
		failure, failed := m.resetFailures[name]
		if m.draining || busy || m.resetQueued[name] || (failed && c.now.Sub(failure.last) < failure.backoff()) {
			continue
		}
		m.resetQueue = append(m.resetQueue, c.item)
		m.resetQueued[name] = true
		added = true
	}
	if added {
		m.signalResetLocked()
	}
}

// templateBaseID is the key of the records about the schedules for all user
// templates together (docs/specs/05-scheduled-reset.md, section 4.4). The ID
// of a file policy cannot have the character ".".
const templateBaseID = "templates.base"

// reportSchedule writes the log records about the schedule of one policy, or
// of all user templates with the key templateBaseID. With report, it writes
// the record of the schedule. With hold, it writes the record of the due
// sandboxes when their number changed.
func (m *Manager) reportSchedule(id string, sched *schedule.Schedule, now, d, since time.Time, report, hold bool, objects, dueObjects int) {
	if report {
		next := "none"
		if t := sched.Next(now); !t.IsZero() {
			next = t.Format(timeFormat)
		}
		m.cfg.Logger.Warn("a schedule clears the files of sandboxes. If this is not correct, change the policy file.",
			"policy", id, "schedule", sched.String(), "next", next, "sandboxes", objects)
	}
	if hold && dueObjects > 0 {
		m.mu.Lock()
		changed := m.dueReported[id] != dueObjects
		m.dueReported[id] = dueObjects
		m.mu.Unlock()
		if changed {
			m.cfg.Logger.Warn("sandboxes are due for a scheduled reset. Warren resets them after the delay. "+
				"If this is not correct, change the policy file in that time.",
				"policy", id, "sandboxes", dueObjects, "schedule_time", d.UTC().Format(timeFormat),
				"delay_end", since.Add(m.cfg.VolumeDeleteDelay).UTC().Format(timeFormat))
		}
	}
}

// writeMark sets or removes the mark of the scheduled reset of a volume or
// of a pod. An empty value removes it. The patch has the resource version of
// the cache. A conflict is not an error: the next run applies the rule
// again, and an object with no correct mark is never due.
func (m *Manager) writeMark(ctx context.Context, o scheduleObject, value string) {
	var v any
	if value != "" {
		v = value
	}
	meta := map[string]any{
		"resourceVersion": o.GetResourceVersion(),
		"annotations":     map[string]any{AnnotationResetSchedule: v},
	}
	var err error
	if o.volume {
		patch, _ := json.Marshal(map[string]any{"metadata": meta})
		_, err = m.cfg.Client.CoreV1().PersistentVolumeClaims(m.cfg.Namespace).Patch(ctx, o.GetName(), types.MergePatchType, patch, metav1.PatchOptions{})
	} else {
		// The UID makes sure that warren marks only the pod that it
		// examined.
		meta["uid"] = o.GetUID()
		patch, _ := json.Marshal(map[string]any{"metadata": meta})
		_, err = m.cfg.Client.CoreV1().Pods(m.cfg.Namespace).Patch(ctx, o.GetName(), types.MergePatchType, patch, metav1.PatchOptions{})
	}
	if err != nil && !apierrors.IsNotFound(err) && !apierrors.IsConflict(err) && !apierrors.IsInvalid(err) {
		m.cfg.Logger.Debug("cannot write the mark of the scheduled reset", "sandbox", o.GetName(), "error", err.Error())
	}
}

const (
	// templateHold is the minimum time from the last object of a user
	// template in deletion to the delete of its ConfigMap. A start makes
	// its objects for a maximum of 30 seconds after it read the policy, and
	// a reset makes its volume for a maximum of resetWait. A second warren
	// process learns of the delete through its cache. The hold time is
	// longer than these times.
	templateHold = 2 * time.Minute
	// templateWarnAfter is the time of a delete after which warren writes
	// a warning about the objects that stay.
	templateWarnAfter = 10 * time.Minute
)

// deleteRecord is the record of one user template in deletion in this
// process.
type deleteRecord struct {
	// since is the start of the hold time: the first run in which this
	// process saw the template in deletion, or the last run that counted
	// an object of the template. It is zero while the ID is not in
	// deletion for the source of policies, for example while a file
	// policy has the ID.
	since time.Time
	// warned is true after the warning about a delete of more than
	// templateWarnAfter.
	warned bool
	// conflict is true after the log record about a file policy with the
	// ID.
	conflict bool
	// removed is true after this process deleted the ConfigMap. The
	// template cache can show the ConfigMap after the delete.
	removed bool
}

// continueTemplateDeletes continues the delete of each user template in
// deletion (docs/specs/06-writable-templates.md, section 7.7). The pods of
// such a template stop in the same run: refer to the case in Reap. This
// function sends the delete requests of the volumes, and counts the objects
// that stay. When no object stays after the hold time, and a list from the
// API server finds no pod and no volume, it deletes the ConfigMap. Thus a
// stop of warren in the middle of a delete loses no step.
func (m *Manager) continueTemplateDeletes(ctx context.Context, now time.Time) {
	if m.cfg.Templates == nil {
		return
	}
	deleting := m.cfg.Templates.Deleting()
	m.mu.Lock()
	for id := range m.holds {
		if _, ok := deleting[id]; !ok {
			delete(m.holds, id)
		}
	}
	m.mu.Unlock()
	for _, id := range slices.Sorted(maps.Keys(deleting)) {
		m.continueTemplateDelete(ctx, id, deleting[id], now)
	}
}

// deleteConflictRecord is the text of the record about a user template in
// deletion with the ID of a file policy.
const deleteConflictRecord = "a user template in deletion has the ID of a policy of the file. Warren deletes nothing. " +
	"First delete the ConfigMap of the user template. Then delete the volumes that only the user template used, if they are not necessary (docs/templates.md, section 8.4)."

// continueTemplateDelete continues the delete of one user template. since
// is the time of the delete call.
func (m *Manager) continueTemplateDelete(ctx context.Context, id string, since, now time.Time) {
	pol, status := m.cfg.Policies.Lookup(id)
	m.mu.Lock()
	rec := m.holds[id]
	if rec == nil {
		rec = &deleteRecord{}
		m.holds[id] = rec
	}
	if status != policy.StatusDeleting {
		// The hold time starts when this process sees the ID in deletion.
		// A start of a file policy with the ID can be in progress in a
		// different process when the file policy goes away.
		rec.since = time.Time{}
	} else if rec.since.IsZero() {
		rec.since = now
	}
	m.mu.Unlock()
	if status != policy.StatusDeleting {
		// A file policy has priority. An annotation on a ConfigMap with
		// the ID of a file policy must not delete the volumes of that
		// policy.
		if status == policy.StatusUsable && !pol.UserTemplate {
			m.mu.Lock()
			first := !rec.conflict
			rec.conflict = true
			m.mu.Unlock()
			if first {
				m.cfg.Logger.Error(deleteConflictRecord, "template", id)
			}
		}
		return
	}
	m.deleteTemplateVolumes(ctx, id)
	pods, volumes, starts := m.TemplateObjects(id)
	m.mu.Lock()
	if pods+volumes+starts > 0 {
		rec.since = now
	}
	due := pods+volumes+starts == 0 && now.Sub(rec.since) >= templateHold
	// The warning is about a pod or a volume that holds the delete.
	warn := !rec.warned && pods+volumes > 0 && now.Sub(since) > templateWarnAfter
	removed := rec.removed
	m.mu.Unlock()
	// The caches can be late. The list from the API server is the last
	// condition.
	if due && m.templateObjectsGone(ctx, id) {
		if err := m.cfg.Templates.Remove(ctx, id); err != nil {
			m.cfg.Logger.Warn("cannot delete the ConfigMap of a user template in deletion. Warren tries again.", "template", id, "error", errorText(err))
		} else {
			// Remove gives no error for a ConfigMap that is gone. The
			// template cache can show the ConfigMap after the delete:
			// the record is for the first delete in this process.
			if !removed {
				m.mu.Lock()
				rec.removed = true
				m.mu.Unlock()
				m.cfg.Logger.Info("template deleted", "log", "audit", "template", id)
				if pods, volumes, _ := m.ObjectsWithID(id); pods+volumes > 0 {
					// The person who deleted the template can think that all
					// files with the ID are gone.
					m.cfg.Logger.Warn("sandboxes or volumes with the ID of a deleted user template stay. They are not of that template: a file policy had the ID, or they have no source label. "+
						"Delete them with kubectl if they are not necessary (docs/templates.md, section 8.3).",
						"template", id, "pods", pods, "volumes", volumes)
				}
			}
			return
		}
	}
	if warn {
		m.mu.Lock()
		rec.warned = true
		m.mu.Unlock()
		// A pod with a volume on a node that does not answer can hold the
		// delete with no time limit. The warning of forceDelete names the
		// node.
		m.cfg.Logger.Warn("a user template is in deletion for more than 10 minutes. Sandboxes or volumes of the template stay.",
			"template", id, "pods", pods, "volumes", volumes)
	}
}

// templateObjectsGone reports whether a list from the API server finds no
// pod and no volume of the user template with the ID. An object of a file
// policy with the ID does not hold the delete. It does not use the caches.
func (m *Manager) templateObjectsGone(ctx context.Context, id string) bool {
	opts := metav1.ListOptions{LabelSelector: LabelTemplate + "=" + id + "," + LabelSource + "=" + SourceTemplate}
	pods, err := m.cfg.Client.CoreV1().Pods(m.cfg.Namespace).List(ctx, opts)
	if err != nil {
		m.cfg.Logger.Warn("cannot list the pods of a user template in deletion", "template", id, "error", errorText(err))
		return false
	}
	pvcs, err := m.cfg.Client.CoreV1().PersistentVolumeClaims(m.cfg.Namespace).List(ctx, opts)
	if err != nil {
		m.cfg.Logger.Warn("cannot list the volumes of a user template in deletion", "template", id, "error", errorText(err))
		return false
	}
	return len(pods.Items) == 0 && len(pvcs.Items) == 0
}
