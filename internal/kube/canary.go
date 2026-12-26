package kube

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/coderpunch/warren/internal/policy"
)

// A network policy is only a request to the network plugin of the cluster.
// Some plugins ignore it, and Kubernetes gives no error. All sandboxes could
// then connect to all addresses. Warren thus makes a test with one small pod
// (the "canary") in the sandbox namespace:
//
//  1. The pod has a network policy as a sandbox has it. Warren must get a
//     connection to the pod. This shows that the pod labels and the
//     namespace in the configuration of warren are correct. If they are
//     not, no request could get to a sandbox.
//  2. Warren deletes that policy. Only the policy of the namespace applies
//     to the pod now, and it must refuse the connection: three times, one
//     after the other. If the connection is still successful after some
//     time, the cluster does not apply network policies, and warren starts
//     no sandbox. This result needs the policy of the namespace. If that
//     policy is absent or changes during the step, the test has no result.
//     A policy of a different owner can permit the connection on a correct
//     cluster. The test then also has no result: refer to permit.go.
//  3. Warren makes the policy again, and it must get a connection again. A
//     connection can fail for a different cause: the pod is gone, or warren
//     has a fault of its own. Without this step, such a failure would look
//     like a cluster that applies network policies.
//
// A connection is successful only when the HTTP server of the test pod
// answers. Refer to dialCanary.
//
// A different runtime connects a pod to the network in a different way.
// Thus warren does the test one time for each runtime class in use, and it
// keeps one result for each class (docs/specs/07-kata-microvm.md, section
// 5.2). The empty value is the class "no value": a pod with no runtime
// class.

const (
	// LabelCanary is on the test pod. The pod does not have the label of
	// the sandboxes, thus the cache and the reaper ignore it.
	LabelCanary = prefix + "/canary"

	// Results of the test.
	enforcementUnknown int32 = iota
	enforcementProven
	enforcementAbsent

	// canaryPrefix starts the name of the test pod and of its policy.
	canaryPrefix = "warren-canary-"

	canaryStartTimeout = 4 * time.Minute
	// canaryMaxTime is more than the time of one test. Warren does not
	// remove the pod or the policy of a test that is younger: a test of a
	// second warren process can be in progress, for example in a rollout.
	canaryMaxTime = canaryStartTimeout + 3*time.Minute
	// canaryAttempts and canaryPause give a network plugin some time to
	// apply the policy of the namespace to a new pod.
	canaryAttempts = 6
	canaryPause    = 4 * time.Second
	// canaryRefusals is the number of connection attempts, one after the
	// other, that must fail without the policy of the test pod. One attempt
	// can fail for a cause that goes away, also on a cluster that ignores
	// network policies: a lost packet, a busy node, a fault of warren.
	canaryRefusals = 3
	// canarySlow is the time after which warren writes a warning: a
	// connection was still possible that long after the delete of the policy.
	canarySlow = 3 * time.Second
	// maxRetryFactor gives the maximum retry wait after tests in sequence
	// whose test pod did not start: maxRetryFactor times CanaryRetry, thus
	// 15 minutes with the default.
	maxRetryFactor = 15
	// warnAgain is the time after which warren writes the warning for a test
	// that is not possible again, also with the same problem text.
	warnAgain = time.Hour
	// canaryMemory is the memory limit of the test pod. The test pod of a
	// named class also has it as its memory request
	// (docs/specs/07-kata-microvm.md, section 5.5).
	canaryMemory = "512Mi"
)

// classState is the record of the test of one runtime class. Manager.classMu
// protects it.
type classState struct {
	// result is enforcementUnknown, enforcementProven, or enforcementAbsent.
	result int32
	// problem is the cause for which the last test had no result, with no
	// line feed. It is empty after a test with a result. The readiness
	// report uses it.
	problem string
	// resultAt is the time of the last test with a result. It is zero before
	// the first such test. A metric uses it.
	resultAt time.Time
	// due is the time of the next test.
	due time.Time
	// misses is the number of tests in sequence in which the test pod did
	// not start.
	misses int
	// logged is the last problem text that warren wrote to its log for this
	// class, with the name of the test pod replaced, and loggedAt is the
	// time of that record.
	logged   string
	loggedAt time.Time
}

// canaryStartError marks a test in which the test pod did not start:
// Kubernetes refused the create request, the pod did not become ready in
// canaryStartTimeout, or the pod stopped before it was ready. After such
// tests in sequence, the retry wait becomes longer.
type canaryStartError struct{ error }

func (e canaryStartError) Unwrap() error { return e.error }

// canaryName matches the name of a test pod. The name has a random part.
var canaryName = regexp.MustCompile(canaryPrefix + "[0-9a-f]{8}")

// podClass returns the runtime class of a pod, or the empty value for a
// pod with no runtime class.
func podClass(pod *corev1.Pod) string {
	if pod.Spec.RuntimeClassName == nil {
		return ""
	}
	return *pod.Spec.RuntimeClassName
}

// classList returns the runtime classes in use: the classes of the
// policies, of the user templates, and of the pods of warren in the cache.
// The class "no value" comes first, and then the names in sorted order. With
// no class of a policy and no pod, the list has only the class "no value".
func (m *Manager) classList() []string {
	var out []string
	add := func(class string) {
		// The API server accepts only a valid name. This check is a
		// second protection: the name goes into the log and into the
		// readiness report.
		if class != "" && len(validation.IsDNS1123Subdomain(class)) > 0 {
			return
		}
		if !slices.Contains(out, class) {
			out = append(out, class)
		}
	}
	if p, ok := m.cfg.Policies.(interface{ RuntimeClasses() []string }); ok {
		for _, class := range p.RuntimeClasses() {
			add(class)
		}
	}
	for _, obj := range m.informer.GetStore().List() {
		if pod, ok := obj.(*corev1.Pod); ok && pod.Labels[LabelManagedBy] == ManagedByValue {
			add(podClass(pod))
		}
	}
	if len(out) == 0 {
		return []string{""}
	}
	// The empty value sorts first.
	slices.Sort(out)
	return out
}

// namedClassInUse reports whether the list of the classes has a class with
// a name. The class "no value" sorts first, thus a named class is the last
// item when the list has one.
func (m *Manager) namedClassInUse() bool {
	list := m.classList()
	return list[len(list)-1] != ""
}

// syncClasses makes the records of the classes agree with the list: a new
// class gets a record whose test is due at the time now, and the record of
// a class that is not in the list goes away. A class that comes back thus
// has no proof.
func (m *Manager) syncClasses(list []string, now time.Time) {
	m.classMu.Lock()
	defer m.classMu.Unlock()
	for class := range m.classes {
		if !slices.Contains(list, class) {
			delete(m.classes, class)
		}
	}
	for _, class := range list {
		if m.classes[class] == nil {
			m.classes[class] = &classState{result: enforcementUnknown, due: now}
		}
	}
}

// classProven reports whether the test of a class showed that the cluster
// applies network policies. With the flag --skip-network-policy-test, each
// class has the proof.
func (m *Manager) classProven(class string) bool {
	if m.cfg.Network.SkipEnforcementCheck {
		return true
	}
	m.classMu.Lock()
	defer m.classMu.Unlock()
	st := m.classes[class]
	return st != nil && st.result == enforcementProven
}

// classReport reports whether a class has the proof, and returns the line of
// the class in the readiness report (docs/specs/07-kata-microvm.md, section
// 5.2.6). For a class with the proof, the line is empty unless the last test
// had no result: the class keeps its proof, but a new start of warren has
// none. With the flag --skip-network-policy-test, the line is always empty.
func (m *Manager) classReport(class string) (proven bool, line string) {
	if m.cfg.Network.SkipEnforcementCheck {
		return true, ""
	}
	m.classMu.Lock()
	var result int32
	var problem string
	if st := m.classes[class]; st != nil {
		result, problem = st.result, st.problem
	}
	m.classMu.Unlock()
	switch result {
	case enforcementProven:
		if problem == "" {
			return true, ""
		}
		line = "the last test of the network policies had no result: " + problem
	case enforcementAbsent:
		line = "the cluster does not apply network policies"
		if problem != "" {
			line += ". The last test had no result: " + problem
		}
	default:
		line = "the test of the network policies is not complete"
		if problem != "" {
			line += ": " + problem
		}
	}
	if class != "" {
		line += " (runtime class " + class + ")"
	}
	return result == enforcementProven, line
}

// retryWait returns the time before the next test of a class with no
// proof. After tests in sequence whose test pod did not start, the wait
// becomes 2 times longer with each test, to a maximum of maxRetryFactor
// times CanaryRetry: 1, 2, 4, 8, and then 15 minutes with the default.
func (m *Manager) retryWait(misses int) time.Duration {
	wait := m.cfg.CanaryRetry
	for i := 1; i < misses && wait < maxRetryFactor*m.cfg.CanaryRetry; i++ {
		wait *= 2
	}
	return min(wait, maxRetryFactor*m.cfg.CanaryRetry)
}

// enforcementStep does the test of the class whose test is due, and returns
// zero. If no class is due, it returns the time until the next test, with a
// maximum of ReapInterval. In one process, the tests of two classes do not
// operate at the same time: a test pod must not be the cause of a failure
// of a different test, for example through a ResourceQuota.
func (m *Manager) enforcementStep(ctx context.Context) time.Duration {
	if m.cfg.Network.SkipEnforcementCheck {
		return m.cfg.ReapInterval
	}
	list := m.classList()
	now := m.canaryNow()
	m.syncClasses(list, now)
	class, wait := m.dueClass(list, now)
	if wait > 0 {
		return wait
	}
	m.examineEnforcement(ctx, class)
	return 0
}

// dueClass selects the class with the oldest time of its next test that is
// not after now. For two equal times, the order of the list applies. If no
// class is due, it returns the time until the next test, with a maximum of
// ReapInterval.
func (m *Manager) dueClass(list []string, now time.Time) (string, time.Duration) {
	m.classMu.Lock()
	defer m.classMu.Unlock()
	best, found := "", false
	wait := m.cfg.ReapInterval
	for _, class := range list {
		st := m.classes[class]
		if st == nil {
			continue
		}
		if st.due.After(now) {
			wait = min(wait, st.due.Sub(now))
			continue
		}
		if !found || st.due.Before(m.classes[best].due) {
			best, found = class, true
		}
	}
	if found {
		return best, 0
	}
	return "", wait
}

// clipText returns a text with a maximum of maxErrorText bytes, cut at the
// start of a character.
func clipText(text string) string {
	if len(text) <= maxErrorText {
		return text
	}
	cut := maxErrorText
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
}

// errNotEnforced means that the cluster does not apply network policies.
var errNotEnforced = errors.New("the cluster does not apply network policies")

// dialCanary makes one connection attempt to the test pod. It opens a new TCP
// connection and sends one HTTP request. The attempt is successful only when
// the HTTP server of the test pod answers: that server sends the status 200.
//
// An open TCP connection is not sufficient. A proxy on the pod of warren, for
// example the sidecar of a service mesh, can accept a connection that does
// not get to the test pod. Such a proxy then closes the connection, or it
// sends an answer of its own with a different status.
//
// The client of the key check has the properties that the test needs: a time
// limit of 3 seconds, a new connection for each request, and no proxy from
// the environment variables.
func dialCanary(ctx context.Context, address string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, "http://"+address+"/", nil)
	if err != nil {
		return err
	}
	resp, err := verifyClient.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the answer has the status %d, and the test pod sends the status %d", resp.StatusCode, http.StatusOK)
	}
	return nil
}

// buildCanary makes the test pod of a runtime class. It has the security
// settings of a sandbox, and it listens on the port of a sandbox. The test
// pod of a named class has that class.
func (m *Manager) buildCanary(name, class string) *corev1.Pod {
	no, yes := false, true
	grace, deadline := int64(1), int64(900)
	user, group := int64(defaultUser), int64(volumeGroup)
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: m.cfg.Namespace,
			// The network policy of the test selects the pod with the start
			// label, as the policy of a sandbox does.
			Labels: map[string]string{LabelCanary: "true", LabelStart: name},
		},
		Spec: corev1.PodSpec{
			RestartPolicy:                 corev1.RestartPolicyNever,
			TerminationGracePeriodSeconds: &grace,
			// Kubernetes stops the pod after this time if warren does not
			// delete it.
			ActiveDeadlineSeconds:        &deadline,
			AutomountServiceAccountToken: &no,
			EnableServiceLinks:           &no,
			SecurityContext: &corev1.PodSecurityContext{
				RunAsNonRoot:   &yes,
				RunAsUser:      &user,
				RunAsGroup:     &group,
				SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
			},
			Volumes: []corev1.Volume{
				{Name: homeVolume, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
				{Name: tmpVolume, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
			},
			Containers: []corev1.Container{{
				Name:  containerName,
				Image: m.cfg.Image,
				// The test needs only a program that listens on the port
				// of a sandbox. Python is at this path in all images of Open
				// Terminal, thus the test does not depend on the start
				// command of a policy.
				Command:    []string{"/usr/local/bin/python3", "-I", "-m", "http.server", strconv.Itoa(terminalPort)},
				WorkingDir: "/tmp",
				SecurityContext: &corev1.SecurityContext{
					AllowPrivilegeEscalation: &no,
					Privileged:               &no,
					ReadOnlyRootFilesystem:   &yes,
					Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
				},
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceCPU: resource.MustParse("50m"), corev1.ResourceMemory: resource.MustParse("128Mi"),
						corev1.ResourceEphemeralStorage: resource.MustParse("16Mi"),
					},
					Limits: corev1.ResourceList{
						corev1.ResourceCPU: resource.MustParse("500m"), corev1.ResourceMemory: resource.MustParse(canaryMemory),
						corev1.ResourceEphemeralStorage: resource.MustParse("128Mi"),
					},
				},
				VolumeMounts: []corev1.VolumeMount{
					{Name: homeVolume, MountPath: homePath},
					{Name: tmpVolume, MountPath: "/tmp"},
				},
				// The kubelet connects from the node. The policy of the
				// namespace does not refuse that connection. Thus "ready"
				// shows that the server listens.
				ReadinessProbe: &corev1.Probe{
					ProbeHandler:  corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromInt32(terminalPort)}},
					PeriodSeconds: 1, TimeoutSeconds: 2, FailureThreshold: 3,
				},
			}},
		},
	}
	if class != "" {
		pod.Spec.RuntimeClassName = &class
		// The memory request of a microVM is its memory limit
		// (docs/specs/07-kata-microvm.md, section 5.5).
		pod.Spec.Containers[0].Resources.Requests[corev1.ResourceMemory] = resource.MustParse(canaryMemory)
	}
	// The test pod must get the image as a sandbox gets it, on a node on
	// which a sandbox can operate: a private registry needs the pull secrets
	// of the policy, and the nodes of the sandboxes can have a taint. Use
	// the settings of one policy of the class that has the image of the test
	// pod: the policy with the smallest node selector, and of two such
	// policies the first one in the order of the IDs. The test pod must not
	// go to the nodes of one special policy when a different policy can use
	// all nodes. The base policy of the user templates is also a policy
	// for this rule. It comes after each policy of List
	// (docs/specs/07-kata-microvm.md, section 5.2.3): it wins only with a
	// node selector that has fewer entries. For the class "no value", the
	// base policy is a policy for this rule only when the list of the
	// classes also has a named class (open item O24). With no named class,
	// the test pod keeps the settings of the time before the runtime
	// classes (R6).
	usable := func(pol *policy.Policy) bool {
		return pol.RuntimeClassName == class && (pol.Image == "" || pol.Image == m.cfg.Image)
	}
	var list []policy.Policy
	if all, ok := m.cfg.Policies.(interface{ List() []policy.Policy }); ok {
		list = all.List()
	}
	var source *policy.Policy
	for i := range list {
		pol := &list[i]
		if !usable(pol) {
			continue
		}
		if source == nil || len(pol.NodeSelector) < len(source.NodeSelector) {
			source = pol
		}
	}
	if class != "" || m.namedClassInUse() {
		if base, ok := m.cfg.Policies.(interface{ Base() (policy.Policy, bool) }); ok {
			// The strict comparison keeps a policy of List on a tie.
			if pol, on := base.Base(); on && usable(&pol) && (source == nil || len(pol.NodeSelector) < len(source.NodeSelector)) {
				source = &pol
			}
		}
	}
	if source != nil {
		for _, s := range source.ImagePullSecrets {
			pod.Spec.ImagePullSecrets = append(pod.Spec.ImagePullSecrets, corev1.LocalObjectReference{Name: s})
		}
		pod.Spec.NodeSelector = source.NodeSelector
		pod.Spec.Tolerations = source.Tolerations
	}
	return pod
}

// canaryProblem returns the cause for which the test pod is not ready, as
// Kubernetes reports it, or an empty text. For a pod that stopped, the text
// also has the message of Kubernetes.
func canaryProblem(pod *corev1.Pod) string {
	if pod == nil {
		return ""
	}
	return podProblem(pod) + stopMessage(pod)
}

// podProblem returns the first cause for which a pod is not ready, or an
// empty text.
func podProblem(pod *corev1.Pod) string {
	for _, c := range pod.Status.ContainerStatuses {
		if w := c.State.Waiting; w != nil && w.Reason != "" && w.Reason != "ContainerCreating" && w.Reason != "PodInitializing" {
			return fmt.Sprintf(" The state of its container is %s: %s.", w.Reason, w.Message)
		}
	}
	for _, c := range pod.Status.Conditions {
		if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse {
			return fmt.Sprintf(" Kubernetes finds no node for it (%s): %s.", c.Reason, c.Message)
		}
	}
	// The kubelet sets this condition to False while the pod has no pod
	// sandbox. A node that does not have the handler of the runtime class
	// cannot make it. An older Kubernetes version does not set the
	// condition. The kubelet also destroys the pod sandbox of a pod that
	// stopped: that is not this cause.
	if pod.Spec.NodeName != "" && !podTerminal(pod) {
		for _, c := range pod.Status.Conditions {
			if c.Type == corev1.PodReadyToStartContainers && c.Status == corev1.ConditionFalse {
				return fmt.Sprintf(" The node %s did not make the pod sandbox. Examine the handler of the runtime class on that node. For the cause: %s.",
					pod.Spec.NodeName, sandboxCommand(pod.Namespace))
			}
		}
	}
	return ""
}

// sandboxCommand returns the command that shows why a node did not make
// the pod sandbox of a pod in a namespace. Warren does not read the events
// of Kubernetes.
func sandboxCommand(namespace string) string {
	return "kubectl -n " + namespace + " get events --field-selector reason=FailedCreatePodSandBox"
}

// stopMessage returns the message of Kubernetes for a pod that stopped,
// with a maximum of maxErrorText bytes, or an empty text.
func stopMessage(pod *corev1.Pod) string {
	if !podTerminal(pod) || pod.Status.Message == "" {
		return ""
	}
	return " The message of Kubernetes: " + clipText(pod.Status.Message)
}

// errUnreachable means that warren cannot connect to a pod whose network
// policy permits warren.
var errUnreachable = errors.New("warren cannot connect to a pod that its network policy permits")

// namespacePolicy reads the policy of the namespace for the test. It returns
// an error if the policy is absent, or if it is not the policy that warren
// makes.
func (m *Manager) namespacePolicy(ctx context.Context) (*networkingv1.NetworkPolicy, error) {
	cur, err := m.cfg.Client.NetworkingV1().NetworkPolicies(m.cfg.Namespace).Get(ctx, defaultDenyName, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("read the network policy %s in the middle of the test: %w", defaultDenyName, err)
	}
	if !apiequality.Semantic.DeepEqual(cur.Spec, m.buildDefaultDeny().Spec) {
		return nil, fmt.Errorf("the network policy %s is not the policy that warren makes: a person or a different program changed it", defaultDenyName)
	}
	return cur, nil
}

// checkEnforcement does the test of a runtime class one time. It returns
// nil if the cluster lets warren connect to a sandbox of the class and
// refuses a connection with no permission. It returns errUnreachable or
// errNotEnforced if one of the two steps gives the wrong result, and a
// different error if the test was not possible or had no result. The error
// of a test pod that did not start is a canaryStartError. The error of a test
// in which a network policy possibly permitted warren is a
// maybePermittedError.
func (m *Manager) checkEnforcement(ctx context.Context, class string) error {
	pods := m.cfg.Client.CoreV1().Pods(m.cfg.Namespace)
	policies := m.cfg.Client.NetworkingV1().NetworkPolicies(m.cfg.Namespace)
	zero := int64(0)
	now := metav1.DeleteOptions{GracePeriodSeconds: &zero}
	// Remove the test pods of previous runs. A pod that is younger than the
	// time of one test can be the pod of a second warren process.
	if old, err := pods.List(ctx, metav1.ListOptions{LabelSelector: LabelCanary + "=true"}); err == nil {
		for i := range old.Items {
			// A list of the simulated cluster of the tests ignores the
			// selector, thus examine the label again.
			p := &old.Items[i]
			if !podTerminal(p) && m.now().Sub(p.CreationTimestamp.Time) < canaryMaxTime {
				continue
			}
			if p.Labels[LabelCanary] == "true" && p.Labels[LabelManagedBy] == "" {
				_ = pods.Delete(ctx, p.Name, now)
				_ = policies.Delete(ctx, p.Name, metav1.DeleteOptions{})
			}
		}
	}

	suffix := make([]byte, 4)
	if _, err := rand.Read(suffix); err != nil {
		return err
	}
	name := canaryPrefix + hex.EncodeToString(suffix)
	cleanup := func(delete func(c context.Context)) {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		delete(c)
	}

	// The policy of the test pod is the policy of a sandbox that can open no
	// connection: the same code makes it.
	var closed policy.Policy
	closed.Network.Egress = policy.EgressNone
	makePolicy := func() (*networkingv1.NetworkPolicy, error) {
		return policies.Create(ctx, m.buildNetworkPolicy(name, map[string]string{LabelSandbox: name}, closed, nil), metav1.CreateOptions{})
	}
	madePolicy, err := makePolicy()
	if err != nil {
		return fmt.Errorf("make the network policy of the test pod: %w", err)
	}
	removePolicy := func(c context.Context) error {
		err := policies.Delete(c, name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &madePolicy.UID}})
		if apierrors.IsNotFound(err) {
			return nil
		}
		return err
	}
	defer cleanup(func(c context.Context) { _ = removePolicy(c) })

	made, err := pods.Create(ctx, m.buildCanary(name, class), metav1.CreateOptions{})
	if err != nil {
		err = fmt.Errorf("make the test pod: %w", err)
		if apierrors.IsForbidden(err) || apierrors.IsInvalid(err) {
			// Kubernetes refused the test pod, with the rule of event A of
			// docs/specs/07-kata-microvm.md, section 5.3: the test pod did
			// not start (section 5.2.4). A connection error, a time limit,
			// or a status such as 429 or 500 is not a refusal. That test
			// was only not possible, and the retry wait stays short.
			return canaryStartError{err}
		}
		return err
	}
	defer cleanup(func(c context.Context) {
		_ = pods.Delete(c, name, metav1.DeleteOptions{GracePeriodSeconds: &zero, Preconditions: &metav1.Preconditions{UID: &made.UID}})
	})

	// Wait until the server of the test pod listens. The text of a test pod
	// that does not become ready names its class.
	notReady, ofClass := "the test pod did not become ready.", ""
	if class != "" {
		notReady = "the test pod of the runtime class " + class + " did not become ready."
		ofClass = " and the runtime class " + class
	}
	waitCtx, cancel := context.WithTimeout(ctx, m.canaryWait)
	defer cancel()
	var address string
	var last *corev1.Pod
	for address == "" {
		pod, err := pods.Get(waitCtx, name, metav1.GetOptions{})
		if err != nil {
			if waitCtx.Err() != nil && ctx.Err() == nil {
				// The time limit ended during the request.
				return canaryStartError{errors.New(notReady + canaryProblem(last))}
			}
			return fmt.Errorf("read the test pod: %w", err)
		}
		last = pod
		switch {
		case podTerminal(pod):
			return canaryStartError{fmt.Errorf("the test pod stopped (%s).%s", pod.Status.Reason, canaryProblem(pod))}
		case podReady(pod):
			address = net.JoinHostPort(pod.Status.PodIP, strconv.Itoa(m.cfg.Port))
		default:
			select {
			case <-waitCtx.Done():
				return canaryStartError{errors.New(notReady + canaryProblem(last) +
					" Examine the image of the sandboxes (--sandbox-image): the test pod uses it with the program /usr/local/bin/python3, " +
					"and with the imagePullSecrets, the node selector, and the tolerations of the policy with the smallest node selector that has this image" + ofClass)}
			case <-time.After(m.cfg.CanaryPoll):
			}
		}
	}
	pause := func() error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(m.cfg.CanaryPause):
			return nil
		}
	}

	// present makes sure that the test pod operates with the same address,
	// and returns the pod. The pod can go away in the middle of the test: a
	// second warren process, an eviction, or the time limit of the pod can
	// remove it. The result of a connection then shows nothing about the
	// network plugin, and a different pod can have the address.
	present := func() (*corev1.Pod, error) {
		pod, err := pods.Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("read the test pod in the middle of the test: %w", err)
		}
		if pod.UID != made.UID || pod.DeletionTimestamp != nil || pod.Status.Phase != corev1.PodRunning ||
			net.JoinHostPort(pod.Status.PodIP, strconv.Itoa(m.cfg.Port)) != address {
			return nil, errors.New("the test pod stopped in the middle of the test")
		}
		return pod, nil
	}

	// Step 1: the policy of the test pod permits warren. A network plugin
	// can need some seconds to apply the policy to a new pod.
	for attempt := 1; ; attempt++ {
		err := m.cfg.Dial(ctx, address)
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if attempt >= canaryAttempts {
			// The failure is a fault of the configuration only if the pod
			// operates.
			if _, err := present(); err != nil {
				return err
			}
			return fmt.Errorf("%w: %v", errUnreachable, err)
		}
		if err := pause(); err != nil {
			return err
		}
	}

	// Step 2: with no policy of its own, the test pod must refuse warren.
	// Only the policy of the namespace refuses that connection. Without it,
	// no policy selects the test pod, and each cluster permits the
	// connection. A policy of a different owner can also permit it.
	deny, err := m.namespacePolicy(ctx)
	if err != nil {
		return err
	}
	permits := m.searchPermits(ctx, address, last, madePolicy.UID)
	if err := removePolicy(ctx); err != nil {
		return fmt.Errorf("delete the network policy of the test pod: %w", err)
	}
	start := m.now()
	// lastSuccess is the time of the last connection that the cluster
	// permitted after the delete of the policy.
	lastSuccess := start
	var refused error
	// One refused connection is not the proof. On a cluster that ignores
	// network policies, one attempt can fail and the next one can be
	// successful again. A successful attempt thus starts the count again,
	// and a successful attempt after canaryAttempts attempts is the result
	// "not applied". The loop ends after a maximum of
	// canaryAttempts+canaryRefusals-1 attempts.
	for attempt, refusals := 1, 0; refusals < canaryRefusals; attempt++ {
		err := m.cfg.Dial(ctx, address)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			refused = err
			refusals++
		} else {
			refusals = 0
			lastSuccess = m.now()
			if attempt >= canaryAttempts {
				// The connections must be connections to the test pod.
				pod, err := present()
				if err != nil {
					return err
				}
				// The policy of the namespace must be the same object, with
				// no change, from before the delete until this time. If it
				// is not, a person or the reaper deleted or changed it during
				// the step, and the connections show nothing about the
				// network plugin.
				cur, err := m.namespacePolicy(ctx)
				if err != nil {
					return err
				}
				if cur.UID != deny.UID || cur.ResourceVersion != deny.ResourceVersion {
					return fmt.Errorf("the network policy %s changed in the middle of the test", defaultDenyName)
				}
				// No other policy must permit warren.
				return permits.result(ctx, pod)
			}
		}
		if refusals < canaryRefusals {
			if err := pause(); err != nil {
				return err
			}
		}
	}
	// A connection to a pod that is gone fails on each cluster. The error is
	// the proof only if the test pod operates at this time.
	if _, err := present(); err != nil {
		return err
	}

	// Step 3: with its policy again, the test pod must accept warren again.
	// If it does not, the failure of step 2 had a different cause (for
	// example, warren cannot open a connection at all), and the test has no
	// result.
	again, err := makePolicy()
	if err != nil {
		return fmt.Errorf("make the network policy of the test pod again: %w", err)
	}
	// removePolicy now deletes the new policy.
	madePolicy = again
	for attempt := 1; ; attempt++ {
		err := m.cfg.Dial(ctx, address)
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if attempt >= canaryAttempts {
			return fmt.Errorf("the connection to the test pod failed without its network policy (%v), and it also failed with the policy again (%v). "+
				"The cause is thus not the network policy: examine if the test pod went away during the test", refused, err)
		}
		if err := pause(); err != nil {
			return err
		}
	}
	// The first attempt of step 2 comes immediately after the delete, and it
	// is usually successful: a network plugin needs some time. Only a
	// connection after a pause shows a slow plugin.
	if late := lastSuccess.Sub(start); late >= canarySlow {
		m.cfg.Logger.Warn("the network plugin of the cluster needed some seconds to apply a change of the network policies. "+
			"If it is also slow for a new pod, a sandbox has no network isolation in its first seconds. Examine the configuration of the network plugin.",
			"seconds", int(late.Seconds()), "runtime_class", class)
	}
	permits.keepPolicies()
	return nil
}

// examineEnforcement does the test of a runtime class and records the
// result (docs/specs/07-kata-microvm.md, sections 5.2.2 and 5.2.4).
func (m *Manager) examineEnforcement(ctx context.Context, class string) {
	if m.cfg.Network.SkipEnforcementCheck {
		return
	}
	// The record of the test. If the class goes out of the list during the
	// test, the record goes away, and the result is for no class.
	m.classMu.Lock()
	rec := m.classes[class]
	if rec == nil {
		rec = &classState{result: enforcementUnknown}
		m.classes[class] = rec
	}
	m.classMu.Unlock()

	err := m.checkEnforcement(ctx, class)
	if err != nil && ctx.Err() != nil {
		// The test stopped with warren. It shows nothing.
		return
	}
	end := m.canaryNow()
	var started canaryStartError
	notStarted := errors.As(err, &started)
	var permitted maybePermittedError
	maybePermitted := errors.As(err, &permitted)
	text := ""
	if err != nil {
		text = strings.ReplaceAll(err.Error(), "\n", " ")
	}

	m.classMu.Lock()
	wasProven, hadProblem := rec.result == enforcementProven, rec.problem != ""
	warn := true
	switch {
	case err == nil:
		rec.result, rec.problem, rec.resultAt = enforcementProven, "", end
	case errors.Is(err, errNotEnforced):
		rec.result, rec.problem, rec.resultAt = enforcementAbsent, "", end
		// That test used the data path of one runtime. Each other class
		// keeps its proof until its own test ends, and that test is due
		// now. A class with no proof keeps its time: two classes with no
		// proof would else do their tests one after the other with no
		// pause. This applies also when the class of the test went out of
		// the list during the test: the result still shows a network
		// plugin that does not apply the policies.
		for other, st := range m.classes {
			if other != class && st.result == enforcementProven {
				st.due = end
			}
		}
	default:
		// errUnreachable, or a test that was not possible or had no result.
		// The result of a previous test stays. With no previous test, warren
		// starts no sandbox of the class.
		rec.problem = text
		if !errors.Is(err, errUnreachable) {
			// The warning comes only for a new text, or after warnAgain.
			// The name of the test pod has a random part.
			logged := canaryName.ReplaceAllString(text, "warren-canary")
			warn = logged != rec.logged || end.Sub(rec.loggedAt) >= warnAgain
			if warn {
				rec.logged, rec.loggedAt = logged, end
			}
		}
	}
	if notStarted {
		rec.misses++
	} else {
		rec.misses = 0
	}
	switch {
	case rec.result != enforcementProven:
		rec.due = end.Add(m.retryWait(rec.misses))
	case maybePermitted:
		// A connection with no policy of the test pod was successful. The
		// network plugin possibly stopped, thus do not wait for one hour.
		rec.due = end.Add(min(m.cfg.CanaryInterval, maxRetryFactor*m.cfg.CanaryRetry))
	default:
		rec.due = end.Add(m.cfg.CanaryInterval)
	}
	m.classMu.Unlock()

	switch {
	case err == nil:
		// The record also ends a time in which the tests had no result.
		if !wasProven || hadProblem {
			m.cfg.Logger.Info("the cluster applies network policies", "log", "audit", "runtime_class", class)
		}
	case errors.Is(err, errUnreachable):
		m.cfg.Logger.Error("warren cannot connect to a test pod whose network policy permits warren. No request could get to a sandbox. "+
			"Examine the configuration: the namespace and the pod labels of warren (--warren-namespace, --warren-pod-labels) must be those of the warren pods, "+
			"and the pod of warren must not use the network of its node.",
			"namespace", m.cfg.Network.WarrenNamespace, "labels", m.cfg.Network.WarrenPodLabels, "error", err.Error(), "runtime_class", class)
	case errors.Is(err, errNotEnforced):
		m.cfg.Logger.Error("THE CLUSTER DOES NOT APPLY NETWORK POLICIES. A pod with no permission could connect to a pod in the sandbox namespace. "+
			"Warren starts no sandbox. Warren cannot see some other causes: a policy that is not a NetworkPolicy object of the API group networking.k8s.io in the sandbox namespace "+
			"(for example a cluster-wide policy of the network plugin), a pod of warren that uses the network of the node of the test pod, "+
			"and a network plugin that applies a change only after more than 20 seconds. Examine these causes first. "+
			"Then install a network plugin that applies NetworkPolicy objects, or turn that function on.", "log", "audit", "runtime_class", class)
	case warn:
		level := slog.LevelWarn
		if permitted.refusedBefore {
			// The network plugin possibly stopped. The sandboxes then have no
			// isolation, and the class keeps its proof. If warren accepts the
			// policies, new sandboxes of the class also start.
			level = slog.LevelError
		}
		m.cfg.Logger.Log(ctx, level, "warren cannot test if the cluster applies network policies", "error", err.Error(), "runtime_class", class)
	}
}
