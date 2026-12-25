package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/coderpunch/warren/internal/backend"
	"github.com/coderpunch/warren/internal/policy"
	"github.com/coderpunch/warren/internal/scope"
)

// This file has the rules for a file policy and a user template with the
// same ID (docs/specs/06-writable-templates.md, section 7.3). The label
// LabelSource of a pod and of a volume tells which of the two made it. A user
// template never gets an object of a file policy.

// ownPolicy returns the policy and the status that apply to an object with
// these labels. pol and status are the result of Policies.Lookup for the
// template ID of the object. pod is true for a pod, and false for a volume.
//
//   - An object of a file policy has only that file policy. If a user
//     template has the ID, in each status, the policy is absent.
//   - A volume of a user template is a volume of the file policy while a file
//     policy has the ID. A start of the file policy uses it (adoptVolume).
//   - A pod of a user template has only that user template. The image, the
//     variables, and the setup script are of the person who made the
//     template. The users of a file policy must not work in such a pod.
func ownPolicy(pol policy.Policy, status policy.Status, labels map[string]string, pod bool) (policy.Policy, policy.Status) {
	file := status == policy.StatusUsable && !pol.UserTemplate
	made := templateMade(labels)
	if (!made && !file) || (made && file && pod) {
		return policy.Policy{}, policy.StatusAbsent
	}
	return pol, status
}

// podPolicy returns the policy and the status that apply to a pod.
func (m *Manager) podPolicy(labels map[string]string) (policy.Policy, policy.Status) {
	pol, status := m.cfg.Policies.Lookup(labels[LabelTemplate])
	return ownPolicy(pol, status, labels, true)
}

// volumePolicy returns the policy and the status that apply to a volume.
func (m *Manager) volumePolicy(labels map[string]string) (policy.Policy, policy.Status) {
	pol, status := m.cfg.Policies.Lookup(labels[LabelTemplate])
	return ownPolicy(pol, status, labels, false)
}

// filePolicy reports whether a file policy has the ID.
func (m *Manager) filePolicy(id string) bool {
	pol, status := m.cfg.Policies.Lookup(id)
	return status == policy.StatusUsable && !pol.UserTemplate
}

// sourceChanged reports whether the policy of the ID changed between a file
// policy and a user template after the request got its permission.
func sourceChanged(ref scope.Ref, pol policy.Policy, status policy.Status) bool {
	switch status {
	case policy.StatusUsable, policy.StatusBlocked, policy.StatusHeld:
		return pol.UserTemplate != ref.UserTemplate
	}
	return false
}

// requestPolicy returns the policy for a start of a request, or the error of
// the start (refer to refusal). It returns backend.ErrNotReady when the
// source of the policy changed. The client then sends the request again, and
// the new request gets the rules of the new policy, for example its list of
// users.
func (m *Manager) requestPolicy(ref scope.Ref) (policy.Policy, error) {
	pol, status := m.cfg.Policies.Lookup(ref.TemplateID)
	if sourceChanged(ref, pol, status) {
		return policy.Policy{}, backend.ErrNotReady
	}
	return pol, refusal(ref.TemplateID, pol, status)
}

// errFileObject is the error of a stop, a reset, or a delete of a user
// template for a sandbox of a file policy.
var errFileObject = errors.New("the sandbox is of a file policy, and not of the user template")

// fileObjectWarnInterval is the minimum time between two log records about
// the refused requests of a user template for one sandbox name.
const fileObjectWarnInterval = 10 * time.Minute

// mustRefuse reports whether a request must not use an object with these
// labels: the request is of a user template, and the object is of a file
// policy.
func mustRefuse(ref scope.Ref, labels map[string]string) bool {
	return ref.UserTemplate && !templateMade(labels)
}

// refuseFileObject writes the log record of a request that mustRefuse finds,
// and returns err. It returns backend.ErrNotReady, with no record, when a
// file policy has the ID again.
func (m *Manager) refuseFileObject(ref scope.Ref, err error) error {
	if pol, status := m.cfg.Policies.Lookup(ref.TemplateID); sourceChanged(ref, pol, status) {
		return backend.ErrNotReady
	}
	name, now := ref.Name(), m.now()
	m.mu.Lock()
	last, found := m.fileObjects[name]
	write := !found || now.Sub(last) >= fileObjectWarnInterval
	if write {
		m.fileObjects[name] = now
	}
	m.mu.Unlock()
	if write {
		m.cfg.Logger.Warn("a user template has the ID of a previous file policy, and a sandbox of that policy has this name. "+
			"Warren refuses the request, and changes no object. Put the policy back into the file, make a new template, or delete the volume (docs/templates.md, section 8.5).",
			"sandbox", name, "template", ref.TemplateID)
	}
	return err
}

// onFileVolume reports whether the request is of a user template and the
// volume of the name is of a file policy and not in deletion.
func (m *Manager) onFileVolume(ref scope.Ref) bool {
	v := m.volume(ref.Name())
	return v != nil && v.DeletionTimestamp == nil && mustRefuse(ref, v.Labels)
}

// refuseFileVolume returns backend.ErrStartFailed when the volume of the name
// is of a file policy and the request is of a user template. The storage of
// the template has no effect: a sandbox of a user template and a volume of a
// file policy never have the same name. A volume in deletion does not
// count: an administrator can delete it to correct the condition.
func (m *Manager) refuseFileVolume(ref scope.Ref) error {
	if m.onFileVolume(ref) {
		return m.refuseFileObject(ref, backend.ErrStartFailed)
	}
	return nil
}

// volumeStaysWithTemplate reads the volume of a new pod of a user template from
// the API server. It returns backend.ErrStartFailed when the volume is of a
// file policy. A different warren process with a different policy file can
// take the volume after ensureVolume read it, use it, and stop its pod before
// this start makes a pod. The pod of this start has the name of the sandbox,
// thus no pod of a file policy can use the volume after this check while the
// pod exists.
func (m *Manager) volumeStaysWithTemplate(ctx context.Context, ref scope.Ref) error {
	cur, err := m.cfg.Client.CoreV1().PersistentVolumeClaims(m.cfg.Namespace).Get(ctx, ref.Name(), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		// The pod cannot start. The reaper stops it (volumeGone).
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the volume: %w", err)
	}
	if mustRefuse(ref, cur.Labels) {
		return m.refuseFileObject(ref, backend.ErrStartFailed)
	}
	return nil
}

// refuseFileSandbox returns errFileObject when the pod or the volume of the
// name is of a file policy and the request is of a user template.
func (m *Manager) refuseFileSandbox(ref scope.Ref) error {
	pod, volume := m.pod(ref.Name()), m.volume(ref.Name())
	if (pod != nil && mustRefuse(ref, pod.Labels)) || (volume != nil && mustRefuse(ref, volume.Labels)) {
		return m.refuseFileObject(ref, errFileObject)
	}
	return nil
}

// otherPod does the step of Acquire for a pod whose source is not the source
// of the request. The pod gives no lease. nil means that the caller must
// wait.
func (m *Manager) otherPod(ctx context.Context, pod *corev1.Pod, ref scope.Ref) error {
	if pol, status := m.cfg.Policies.Lookup(ref.TemplateID); sourceChanged(ref, pol, status) {
		return backend.ErrNotReady
	}
	if ref.UserTemplate {
		// The policy of the pod is gone. The next run of the reaper stops
		// the pod.
		return m.refuseFileVolume(ref)
	}
	if _, status := m.podPolicy(pod.Labels); status != policy.StatusAbsent || m.stopping(pod) {
		return nil
	}
	// A file policy got the ID of the template. The reaper also stops the
	// pod. The request does not wait for the reaper.
	if m.deletePod(ctx, pod, "no_policy", false) != nil {
		return errStopFailed
	}
	return nil
}

// adoptVolume makes sure that a volume that a file policy is about to use has
// the source SourceFile. From the start of the pod, the volume has files of
// the users of the file policy, and no user template must get or delete them.
// It reports false if the volume changed or is in deletion. The caller must
// then try again.
//
// readAgain reads the policy of the start again. The change of the label
// comes only when the file policy is still in use: warren does not change the
// label back.
func (m *Manager) adoptVolume(ctx context.Context, name string, req backend.Request, readAgain func() error) (bool, error) {
	pvcs := m.cfg.Client.CoreV1().PersistentVolumeClaims(m.cfg.Namespace)
	cur, err := pvcs.Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read the volume: %w", err)
	}
	if cur.DeletionTimestamp != nil {
		return false, nil
	}
	if !templateMade(cur.Labels) {
		return true, nil
	}
	if err := readAgain(); err != nil {
		return false, err
	}
	// The resource version makes the change conditional: a different process
	// can delete the volume for the user template at the same time. One of
	// the two requests then gets a conflict.
	patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{
		"uid":             cur.UID,
		"resourceVersion": cur.ResourceVersion,
		"labels":          map[string]string{LabelSource: SourceFile},
	}})
	patched, err := pvcs.Patch(ctx, name, types.MergePatchType, patch, metav1.PatchOptions{})
	if apierrors.IsNotFound(err) || apierrors.IsConflict(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("record the file policy on the volume: %w", err)
	}
	m.cfg.Logger.Info("a file policy uses the volume of a user template. The volume is now a volume of the file policy.",
		"log", "audit", "user", req.UserID, "template", req.Ref.TemplateID, "context", req.Ref.ContextID(), "sandbox", name)
	return patched.DeletionTimestamp == nil, nil
}
