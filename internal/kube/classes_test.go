package kube

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"

	"github.com/coderpunch/warren/internal/backend"
	"github.com/coderpunch/warren/internal/policy"
	"github.com/coderpunch/warren/internal/scope"
	"github.com/coderpunch/warren/internal/template"
)

// The tests of the test of the network plugin for each runtime class
// (docs/specs/07-kata-microvm.md, sections 5.1, 5.2, and 6.1).

// threeClasses has two policies with a runtime class and one with none.
const threeClasses = `
policies:
  - {id: plain, name: Plain, scope: user}
  - {id: kata, name: Kata, scope: user, runtimeClassName: kata-sandbox}
  - {id: sandboxed, name: Sandboxed, scope: user, runtimeClassName: gvisor}
`

// classEnv is canaryEnv with a policy file, and with the clock of the test
// for the sequence of the tests.
func classEnv(t *testing.T, file string, dial func(int32) error) *testEnv {
	t.Helper()
	e, _ := canaryEnv(t, dial)
	e.m.canaryNow = e.clock.Now
	if file != "" {
		e.usePolicies(file)
	}
	// The records of the classes start again with the clock of the test.
	e.m.classMu.Lock()
	e.m.classes = map[string]*classState{}
	e.m.classMu.Unlock()
	return e
}

// canaryCreates records the test pods of the create requests.
func (e *testEnv) canaryCreates() func() []*corev1.Pod {
	var mu sync.Mutex
	var made []*corev1.Pod
	e.client.PrependReactor("create", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if pod := a.(k8stesting.CreateAction).GetObject().(*corev1.Pod); pod.Labels[LabelCanary] == "true" {
			mu.Lock()
			made = append(made, pod.DeepCopy())
			mu.Unlock()
		}
		return false, nil, nil
	})
	return func() []*corev1.Pod {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(made)
	}
}

func memoryRequest(pod *corev1.Pod) string {
	q := pod.Spec.Containers[0].Resources.Requests[corev1.ResourceMemory]
	return q.String()
}

// Policies with two classes and one policy with no class give three
// classes, with the class "no value" first. Warren does three tests, one
// after the other, and each test pod has its class.
func TestThreeClassesGiveThreeTests(t *testing.T) {
	e := classEnv(t, threeClasses, func(int32) error { return errTimeout })
	made := e.canaryCreates()
	want := []string{"", "gvisor", "kata-sandbox"}
	if got := e.m.classList(); !slices.Equal(got, want) {
		t.Fatalf("classList = %q, want %q", got, want)
	}
	for i := range want {
		if wait := e.m.enforcementStep(context.Background()); wait != 0 {
			t.Fatalf("step %d: wait %v, want a test", i+1, wait)
		}
	}
	if wait := e.m.enforcementStep(context.Background()); wait <= 0 || wait > e.m.cfg.ReapInterval {
		t.Errorf("wait after the three tests = %v, want a wait of a maximum of %v", wait, e.m.cfg.ReapInterval)
	}
	pods := made()
	if len(pods) != 3 {
		t.Fatalf("test pods = %d, want 3", len(pods))
	}
	for i, pod := range pods {
		if got := podClass(pod); got != want[i] {
			t.Errorf("test pod %d: class %q, want %q", i+1, got, want[i])
		}
		wantMemory := "512Mi"
		if want[i] == "" {
			wantMemory = "128Mi"
		}
		if got := memoryRequest(pod); got != wantMemory {
			t.Errorf("test pod of the class %q: memory request %s, want %s", want[i], got, wantMemory)
		}
		limit := pod.Spec.Containers[0].Resources.Limits[corev1.ResourceMemory]
		if limit.String() != "512Mi" {
			t.Errorf("test pod of the class %q: memory limit %s", want[i], limit.String())
		}
	}
	for _, class := range want {
		if !e.m.classProven(class) {
			t.Errorf("class %q has no proof after its test", class)
		}
	}
}

// A class that only a pod of the cache gives is in the list. A pod keeps
// its class when its policy gets a different class.
func TestClassOfAPodIsInTheList(t *testing.T) {
	e := newTestEnv(t, nil)
	e.usePolicies(oneClass)
	req := userRef("alice")
	pod := e.m.buildPod(req.Ref.Name(), req.Ref.Name()+"-00000000", req, e.policy(req))
	class := "old-class"
	pod.Spec.RuntimeClassName = &class
	if _, err := e.client.CoreV1().Pods(testNamespace).Create(context.Background(), pod, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "pod in the cache", func() bool { return e.m.pod(req.Ref.Name()) != nil })
	if got, want := e.m.classList(), []string{"", "old-class"}; !slices.Equal(got, want) {
		t.Errorf("classList = %q, want %q", got, want)
	}
}

// noClasses is a source of policies that gives no runtime class.
type noClasses struct{ Policies }

// With no class of a policy and no pod, the list has only the class "no
// value".
func TestClassListWithNoClass(t *testing.T) {
	e := newTestEnv(t, func(c *Config) { c.Policies = noClasses{c.Policies} })
	if got := e.m.classList(); !slices.Equal(got, []string{""}) {
		t.Errorf("classList = %q, want only the class \"no value\"", got)
	}
}

// baseFile has the user templates on, a class in defaults, a different class
// in each file policy, and the settings of the Kata nodes in templates.base.
const baseFile = `
defaults:
  runtimeClassName: kata-sandbox
templates:
  enabled: true
  scopes: [user]
  limits: {cpu: 2, memory: 4Gi, storage: 10Gi}
  allowedImages: ["registry.example/terminals/*"]
  networkProfiles:
    internet: {}
  base:
    imagePullSecrets: [kata-key]
    nodeSelector: {pool: kata}
    tolerations:
      - {key: kata, operator: Exists, effect: NoSchedule}
policies:
  - {id: plain, name: Plain, scope: user, runtimeClassName: runc}
  - {id: sandboxed, name: Sandboxed, scope: user, runtimeClassName: gvisor}
`

// sourceOf makes a template.Source with the user templates on and no
// template cache.
func sourceOf(t *testing.T, file string) *template.Source {
	t.Helper()
	set := parsePolicies(t, file)
	s := &template.Source{File: policy.NewStore(set)}
	s.SetRules(template.NewRules(set.TemplateRules()))
	return s
}

// The class of the user templates is in the list also with no user
// template. Its test pod gets the pull secrets, the node selector, and the
// tolerations of the base policy. The test pod of a class that only a pod
// has gets none of the three settings.
func TestClassOfTheUserTemplates(t *testing.T) {
	source := sourceOf(t, baseFile)
	e := newTestEnv(t, func(c *Config) { c.Policies = source })
	if got, want := e.m.classList(), []string{"gvisor", "kata-sandbox", "runc"}; !slices.Equal(got, want) {
		t.Errorf("classList = %q, want %q", got, want)
	}
	pod := e.m.buildCanary("warren-canary-00000000", "kata-sandbox")
	if got := pod.Spec.ImagePullSecrets; len(got) != 1 || got[0].Name != "kata-key" {
		t.Errorf("pull secrets = %v, want those of the base policy", got)
	}
	if pod.Spec.NodeSelector["pool"] != "kata" || len(pod.Spec.Tolerations) != 1 || pod.Spec.Tolerations[0].Key != "kata" {
		t.Errorf("node selector = %v, tolerations = %v, want those of the base policy", pod.Spec.NodeSelector, pod.Spec.Tolerations)
	}
	if podClass(pod) != "kata-sandbox" {
		t.Errorf("class of the test pod = %q", podClass(pod))
	}
	other := e.m.buildCanary("warren-canary-00000000", "pod-only")
	if len(other.Spec.ImagePullSecrets) != 0 || other.Spec.NodeSelector != nil || other.Spec.Tolerations != nil {
		t.Errorf("test pod of a class that only a pod has: %v, %v, %v, want none of the three settings",
			other.Spec.ImagePullSecrets, other.Spec.NodeSelector, other.Spec.Tolerations)
	}
}

// With the user templates on and no runtime class, the test pod gets the
// settings of a file policy, as before the runtime classes, also when the
// base policy has a smaller node selector (docs/specs/07-kata-microvm.md,
// sections 5.2.3 and 5.8).
func TestTestPodWithNoClassKeepsTheFilePolicy(t *testing.T) {
	const file = `
templates:
  enabled: true
  scopes: [user]
  limits: {cpu: 2, memory: 4Gi, storage: 10Gi}
  allowedImages: ["registry.example/terminals/*"]
  networkProfiles:
    internet: {}
policies:
  - {id: personal, name: Personal, scope: user, imagePullSecrets: [regkey], nodeSelector: {pool: sandboxes}}
`
	e := newTestEnv(t, func(c *Config) { c.Policies = sourceOf(t, file) })
	if got := e.m.classList(); !slices.Equal(got, []string{""}) {
		t.Fatalf("classList = %q, want only the class \"no value\"", got)
	}
	pod := e.m.buildCanary("warren-canary-00000000", "")
	if pod.Spec.NodeSelector["pool"] != "sandboxes" || len(pod.Spec.NodeSelector) != 1 {
		t.Errorf("node selector = %v, want that of the file policy", pod.Spec.NodeSelector)
	}
	if got := pod.Spec.ImagePullSecrets; len(got) != 1 || got[0].Name != "regkey" {
		t.Errorf("pull secrets = %v, want those of the file policy", got)
	}

	// The file policy has a different image, and the base policy has
	// settings. With no named class in the list, the test pod of the class
	// "no value" does not get the settings of the base policy: it gets none
	// of the three settings, as before the runtime classes (R6, open item
	// O24).
	const other = `
templates:
  enabled: true
  scopes: [user]
  limits: {cpu: 2, memory: 4Gi, storage: 10Gi}
  allowedImages: ["registry.example/terminals/*"]
  networkProfiles:
    internet: {}
  base:
    imagePullSecrets: [base-key]
    nodeSelector: {pool: base}
    tolerations:
      - {key: base, operator: Exists, effect: NoSchedule}
policies:
  - {id: personal, name: Personal, scope: user, image: "registry.example/terminals/other:1", nodeSelector: {pool: sandboxes}}
`
	e = newTestEnv(t, func(c *Config) { c.Policies = sourceOf(t, other) })
	if got := e.m.classList(); !slices.Equal(got, []string{""}) {
		t.Fatalf("classList = %q, want only the class \"no value\"", got)
	}
	pod = e.m.buildCanary("warren-canary-00000000", "")
	if len(pod.Spec.ImagePullSecrets) != 0 || pod.Spec.NodeSelector != nil || pod.Spec.Tolerations != nil {
		t.Errorf("test pod of the class \"no value\": %v, %v, %v, want none of the three settings",
			pod.Spec.ImagePullSecrets, pod.Spec.NodeSelector, pod.Spec.Tolerations)
	}
}

// noValueBaseFile has the user templates on, no class in defaults and in
// templates.base, the settings of the sandbox nodes in templates.base, and a
// named class in each file policy. The class "no value" is in the list only
// because of the base policy.
const noValueBaseFile = `
templates:
  enabled: true
  scopes: [user]
  limits: {cpu: 2, memory: 4Gi, storage: 10Gi}
  allowedImages: ["registry.example/terminals/*"]
  networkProfiles:
    internet: {}
  base:
    imagePullSecrets: [base-key]
    nodeSelector: {pool: sandboxes}
    tolerations:
      - {key: sandboxes, operator: Exists, effect: NoSchedule}
policies:
  - {id: sandboxed, name: Sandboxed, scope: user, runtimeClassName: kata-sandbox, nodeSelector: {pool: kata}}
`

// With a named class in the list, the base policy is a source of the
// settings of the test pod of the class "no value", with the rule of a
// named class (docs/specs/07-kata-microvm.md, section 5.2.3, open item
// O24).
func TestTestPodWithNoClassUsesTheBaseWithANamedClass(t *testing.T) {
	e := newTestEnv(t, func(c *Config) { c.Policies = sourceOf(t, noValueBaseFile) })
	if got, want := e.m.classList(), []string{"", "kata-sandbox"}; !slices.Equal(got, want) {
		t.Fatalf("classList = %q, want %q", got, want)
	}
	pod := e.m.buildCanary("warren-canary-00000000", "")
	if got := pod.Spec.ImagePullSecrets; len(got) != 1 || got[0].Name != "base-key" {
		t.Errorf("pull secrets = %v, want those of the base policy", got)
	}
	if pod.Spec.NodeSelector["pool"] != "sandboxes" || len(pod.Spec.NodeSelector) != 1 ||
		len(pod.Spec.Tolerations) != 1 || pod.Spec.Tolerations[0].Key != "sandboxes" {
		t.Errorf("node selector = %v, tolerations = %v, want those of the base policy", pod.Spec.NodeSelector, pod.Spec.Tolerations)
	}
	if podClass(pod) != "" {
		t.Errorf("class of the test pod = %q, want no class", podClass(pod))
	}
	if pod := e.m.buildCanary("warren-canary-00000000", "kata-sandbox"); pod.Spec.NodeSelector["pool"] != "kata" {
		t.Errorf("node selector of the class kata-sandbox = %v, want that of the file policy", pod.Spec.NodeSelector)
	}

	// A file policy of the class "no value" with the image of the test pod:
	// the base policy comes after it, and wins only with a node selector
	// that has fewer entries.
	cases := []struct {
		name, selector, want string
	}{
		{"larger file selector", "{pool: file, zone: a}", "base-key"},
		{"tie", "{pool: file}", "file-key"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			file := noValueBaseFile + "  - {id: zz-plain, name: Plain, scope: user, imagePullSecrets: [file-key], nodeSelector: " + c.selector + "}\n"
			e := newTestEnv(t, func(cfg *Config) { cfg.Policies = sourceOf(t, file) })
			pod := e.m.buildCanary("warren-canary-00000000", "")
			if got := pod.Spec.ImagePullSecrets; len(got) != 1 || got[0].Name != c.want {
				t.Errorf("pull secrets = %v, want %s", got, c.want)
			}
		})
	}

	// A named class that only a pod of the cache has is also a named class
	// of the list. The file policy has no class and a larger node selector.
	e = newTestEnv(t, func(c *Config) {
		c.Policies = sourceOf(t, strings.Replace(noValueBaseFile, "runtimeClassName: kata-sandbox, nodeSelector: {pool: kata}",
			"nodeSelector: {pool: kata, zone: a}", 1))
	})
	if pod := e.m.buildCanary("warren-canary-00000000", ""); pod.Spec.NodeSelector["pool"] != "kata" {
		t.Fatalf("with no named class: node selector = %v, want that of the file policy", pod.Spec.NodeSelector)
	}
	class := "kata-sandbox"
	old := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "wr-old", Namespace: testNamespace, Labels: map[string]string{LabelManagedBy: ManagedByValue}},
		Spec:       corev1.PodSpec{RuntimeClassName: &class},
	}
	if _, err := e.client.CoreV1().Pods(testNamespace).Create(context.Background(), old, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "pod in the cache", func() bool { return e.m.pod("wr-old") != nil })
	if got := e.m.classList(); !slices.Equal(got, []string{"", "kata-sandbox"}) {
		t.Fatalf("classList = %q", got)
	}
	if pod := e.m.buildCanary("warren-canary-00000000", ""); pod.Spec.NodeSelector["pool"] != "sandboxes" {
		t.Errorf("with the class of a pod: node selector = %v, want that of the base policy", pod.Spec.NodeSelector)
	}
}

// The test pod uses the settings of a policy of its own class. For a named
// class, the base policy comes after each file policy of the class: it wins
// only with a node selector that has fewer entries
// (docs/specs/07-kata-microvm.md, section 5.2.3).
func TestTestPodUsesAPolicyOfItsClass(t *testing.T) {
	cases := []struct {
		name, selector, want string
	}{
		// The base policy {pool: kata} has fewer entries.
		{"larger file selector", "{pool: file, zone: a}", "kata-key"},
		// The same number of entries: the file policy comes first.
		{"tie", "{pool: file}", "file-key"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			file := strings.Replace(baseFile, "  - {id: plain, name: Plain, scope: user, runtimeClassName: runc}",
				"  - {id: plain, name: Plain, scope: user, runtimeClassName: runc, nodeSelector: {pool: runc}}\n"+
					"  - {id: zz-kata, name: Kata, scope: user, imagePullSecrets: [file-key], nodeSelector: "+c.selector+"}", 1)
			e := newTestEnv(t, func(c *Config) { c.Policies = sourceOf(t, file) })
			pod := e.m.buildCanary("warren-canary-00000000", "kata-sandbox")
			if got := pod.Spec.ImagePullSecrets; len(got) != 1 || got[0].Name != c.want {
				t.Errorf("pull secrets = %v, want %s", got, c.want)
			}
			if pod := e.m.buildCanary("warren-canary-00000000", "runc"); pod.Spec.NodeSelector["pool"] != "runc" {
				t.Errorf("node selector of the class runc = %v", pod.Spec.NodeSelector)
			}
		})
	}
}

// The pod of a user template has the class of the base policy. Its start
// needs the proof of that class.
func TestUserTemplateNeedsTheProofOfTheBaseClass(t *testing.T) {
	e, tp, rules := rulesEnv(t)
	d := template.Data{Name: "Mine", Scope: textOf("user"), Image: textOf("registry.example/terminals/app:1")}
	p, v := rules.Policy(podTemplateID, d)
	if v != nil {
		t.Fatalf("violation %+v", v)
	}
	tp.set(podTemplateID, p, policy.StatusUsable)
	e.m.setClassResult("gvisor", enforcementUnknown)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	req := templateRef(podTemplateID, templateUserAlice)
	if _, err := e.m.Acquire(ctx, req); !errors.Is(err, backend.ErrNotReady) {
		t.Errorf("Acquire with no proof of the class of the base policy = %v, want ErrNotReady", err)
	}
	if e.m.pod(req.Ref.Name()) != nil {
		t.Error("warren made a pod of a class with no proof")
	}
	e.m.setClassResult("gvisor", enforcementProven)
	e.acquire(req).Release()
	if pod := e.podOfTemplate(podTemplateID); podClass(&pod) != "gvisor" {
		t.Errorf("class of the pod = %q, want the class of the base policy", podClass(&pod))
	}
}

// A class that goes out of the list loses its result. When it comes back,
// it has no proof.
func TestClassThatGoesOutOfTheList(t *testing.T) {
	e := newTestEnv(t, nil)
	if !e.m.classProven("gvisor") {
		t.Fatal("the class gvisor has no proof at the start")
	}
	e.usePolicies(oneClass)
	e.m.Reap(context.Background())
	if _, ok := e.m.classRecord("gvisor"); ok {
		t.Error("the record of a class that is not in the list stays")
	}
	e.m.cfg.Policies.(*policy.Store).Replace(testPolicies(t))
	e.m.Reap(context.Background())
	if r, ok := e.m.classRecord("gvisor"); !ok || r.result != enforcementUnknown || e.m.classProven("gvisor") {
		t.Errorf("record of the class that came back = %+v, %v, want no proof", r, ok)
	}
	if !e.m.classProven("") {
		t.Error("the class \"no value\" lost its proof")
	}
}

// A sandbox of a class with no proof does not start. A sandbox of a class
// with the proof starts.
func TestClassWithNoProofStartsNoSandbox(t *testing.T) {
	e := newTestEnv(t, nil)
	e.m.setClassResult("gvisor", enforcementAbsent)
	if !e.m.Ready() {
		t.Fatalf("not ready with one class that has the proof: %s", e.m.NotReadyReason())
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	req := templateRef("tuned", "alice")
	if _, err := e.m.Acquire(ctx, req); !errors.Is(err, backend.ErrNotReady) {
		t.Errorf("Acquire for the class with no proof = %v, want ErrNotReady", err)
	}
	if e.m.pod(req.Ref.Name()) != nil {
		t.Error("warren made a pod of the class with no proof")
	}
	e.acquire(userRef("alice")).Release()
}

// The test of one class fails: the cluster ignores the network policies for
// a pod of that class. A sandbox of that class does not start, and a sandbox
// of a different class whose test shows the proof starts.
func TestFailedTestOfOneClass(t *testing.T) {
	var ignores atomic.Bool
	e := classEnv(t, "", func(int32) error {
		if ignores.Load() {
			return nil
		}
		return errTimeout
	})
	ctx := context.Background()
	ignores.Store(true)
	e.m.examineEnforcement(ctx, "gvisor")
	ignores.Store(false)
	e.m.examineEnforcement(ctx, "")
	if got := e.m.enforcementOf("gvisor"); got != enforcementAbsent {
		t.Fatalf("result of the class gvisor = %d, want %d", got, enforcementAbsent)
	}
	if !e.m.classProven("") || !e.m.Ready() {
		t.Fatalf("the class \"no value\" has no proof: %s", e.m.NotReadyReason())
	}
	short, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req := templateRef("tuned", "alice")
	if _, err := e.m.Acquire(short, req); !errors.Is(err, backend.ErrNotReady) {
		t.Errorf("Acquire for the class whose test failed = %v, want ErrNotReady", err)
	}
	if e.m.pod(req.Ref.Name()) != nil {
		t.Error("warren made a pod of the class whose test failed")
	}
	e.acquire(userRef("alice")).Release()
}

// The result errNotEnforced takes the proof only from the class of its
// test. The test of each other class with the proof is due at once.
func TestNotEnforcedChangesOnlyItsClass(t *testing.T) {
	var ignores atomic.Bool
	e := classEnv(t, threeClasses, func(int32) error {
		if ignores.Load() {
			return nil
		}
		return errTimeout
	})
	ctx := context.Background()
	for range 3 {
		e.m.enforcementStep(ctx)
	}
	e.clock.Advance(time.Minute)
	ignores.Store(true)
	e.m.examineEnforcement(ctx, "kata-sandbox")
	now := e.clock.Now()
	if got := e.m.enforcementOf("kata-sandbox"); got != enforcementAbsent {
		t.Errorf("result of the class of the test = %d, want %d", got, enforcementAbsent)
	}
	for _, class := range []string{"", "gvisor"} {
		r, _ := e.m.classRecord(class)
		if r.result != enforcementProven {
			t.Errorf("class %q lost its proof after the test of a different class", class)
		}
		if !r.due.Equal(now) {
			t.Errorf("next test of the class %q = %v, want %v", class, r.due, now)
		}
	}
	if !e.m.Ready() || e.m.readyFor("kata-sandbox") || !e.m.readyFor("") {
		t.Errorf("ready = %v, ready for kata-sandbox = %v, ready for no value = %v", e.m.Ready(), e.m.readyFor("kata-sandbox"), e.m.readyFor(""))
	}
	// The next step tests the class "no value": it comes first in the list.
	made := e.canaryCreates()
	e.m.enforcementStep(ctx)
	if pods := made(); len(pods) != 1 || podClass(pods[0]) != "" {
		t.Errorf("next test pods = %d, want one of the class \"no value\"", len(pods))
	}
}

// The class of a test goes out of the list during the test, and the test
// then shows that the cluster does not apply network policies. The test of
// each other class with the proof is still due at once.
func TestNotEnforcedForAClassThatWentAway(t *testing.T) {
	var removed atomic.Bool
	var e *testEnv
	e = classEnv(t, oneClass+"  - {id: kata, name: Kata, scope: user, runtimeClassName: kata-sandbox}\n", func(int32) error {
		if !removed.Swap(true) {
			// The reaper removes the record of the class while the test
			// operates.
			e.usePolicies(oneClass)
			e.m.syncClasses(e.m.classList(), e.clock.Now())
		}
		return nil
	})
	ctx := context.Background()
	e.m.syncClasses(e.m.classList(), e.clock.Now())
	e.m.setClassResult("", enforcementProven)
	e.m.classMu.Lock()
	e.m.classes[""].due = e.clock.Now().Add(time.Hour)
	e.m.classMu.Unlock()
	e.m.examineEnforcement(ctx, "kata-sandbox")
	if !removed.Load() {
		t.Fatal("the test made no connection attempt")
	}
	if _, ok := e.m.classRecord("kata-sandbox"); ok {
		t.Error("the class that went out of the list has a record")
	}
	r, _ := e.m.classRecord("")
	if r.result != enforcementProven || !r.due.Equal(e.clock.Now()) {
		t.Errorf("class \"no value\": result %d, next test %v, want the proof and %v", r.result, r.due, e.clock.Now())
	}
}

// With the flag --skip-network-policy-test, warren makes no test pod, and
// each class has the proof.
func TestSkipFlagGivesEachClassTheProof(t *testing.T) {
	e := newTestEnv(t, func(c *Config) {
		c.Network.SkipEnforcementCheck = true
		c.Dial = func(context.Context, string) error { t.Error("warren did the test"); return nil }
	})
	e.m.setEnforcement(enforcementUnknown)
	if wait := e.m.enforcementStep(context.Background()); wait != e.m.cfg.ReapInterval {
		t.Errorf("wait = %v, want %v", wait, e.m.cfg.ReapInterval)
	}
	e.m.examineEnforcement(context.Background(), "gvisor")
	if n := len(e.canaries()); n != 0 {
		t.Errorf("test pods = %d, want 0", n)
	}
	for _, class := range []string{"", "gvisor", "a-class-that-is-not-in-use"} {
		if !e.m.classProven(class) {
			t.Errorf("class %q has no proof with the skip flag", class)
		}
	}
	if !e.m.Ready() {
		t.Errorf("not ready: %s", e.m.NotReadyReason())
	}
	e.acquire(templateRef("tuned", "alice")).Release()
}

// A changed policy file adds a class. Its sandboxes start only after its
// test. The test comes at the next step, and the wait of the loop before a
// step is a maximum of ReapInterval.
func TestNewClassOfAChangedPolicyFile(t *testing.T) {
	e := classEnv(t, oneClass, func(int32) error { return errTimeout })
	ctx := context.Background()
	if wait := e.m.enforcementStep(ctx); wait != 0 {
		t.Fatalf("first step: wait %v", wait)
	}
	if wait := e.m.enforcementStep(ctx); wait != e.m.cfg.ReapInterval || wait > 30*time.Second {
		t.Errorf("wait with no class due = %v, want %v", wait, e.m.cfg.ReapInterval)
	}
	e.usePolicies(oneClass + "  - {id: kata, name: Kata, scope: user, runtimeClassName: kata-sandbox}\n")
	short, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req := templateRef("kata", "alice")
	if _, err := e.m.Acquire(short, req); !errors.Is(err, backend.ErrNotReady) {
		t.Errorf("Acquire before the test of the new class = %v, want ErrNotReady", err)
	}
	made := e.canaryCreates()
	if wait := e.m.enforcementStep(ctx); wait != 0 {
		t.Fatalf("step after the change: wait %v, want the test of the new class", wait)
	}
	if pods := made(); len(pods) != 1 || podClass(pods[0]) != "kata-sandbox" {
		t.Fatalf("test pods after the change = %v", pods)
	}
	e.acquire(req).Release()
	if pod := e.podOfTemplate("kata"); podClass(&pod) != "kata-sandbox" {
		t.Errorf("class of the pod = %q", podClass(&pod))
	}
}

// The test pod of a class does not start 5 times in sequence: the retry
// waits are 1, 2, 4, 8, and 15 minutes. A test with a different result sets
// the wait to 1 minute again.
func TestRetryWaitAfterTestPodsThatDoNotStart(t *testing.T) {
	cases := map[string]func(*testEnv){
		"refused create request": func(e *testEnv) {
			e.client.PrependReactor("create", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
				if a.(k8stesting.CreateAction).GetObject().(*corev1.Pod).Labels[LabelCanary] == "true" {
					return true, nil, apierrors.NewForbidden(podsResource, "warren-canary", errors.New("exceeded quota"))
				}
				return false, nil, nil
			})
		},
		"pod that does not become ready": func(e *testEnv) {
			e.m.canaryWait = 30 * time.Millisecond
		},
		"pod with the phase Failed": func(e *testEnv) {
			e.client.PrependReactor("create", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
				if pod := a.(k8stesting.CreateAction).GetObject().(*corev1.Pod); pod.Labels[LabelCanary] == "true" {
					pod.Status.Phase = corev1.PodFailed
					pod.Status.Reason = "Evicted"
					pod.Status.Message = "The node was low on resource: ephemeral-storage."
				}
				return false, nil, nil
			})
		},
	}
	for name, fault := range cases {
		t.Run(name, func(t *testing.T) {
			e := newTestEnv(t, func(c *Config) {
				c.Dial = func(context.Context, string) error { return errTimeout }
			})
			e.m.canaryNow = e.clock.Now
			e.m.setEnforcement(enforcementUnknown)
			fault(e)
			ctx := context.Background()
			for i, want := range []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 15 * time.Minute, 15 * time.Minute} {
				e.m.examineEnforcement(ctx, "")
				r, _ := e.m.classRecord("")
				if got := r.due.Sub(e.clock.Now()); got != want || r.misses != i+1 {
					t.Errorf("test %d: retry wait %v, misses %d, want %v and %d", i+1, got, r.misses, want, i+1)
				}
				if r.result != enforcementUnknown || r.problem == "" {
					t.Errorf("test %d: result %d, problem %q", i+1, r.result, r.problem)
				}
			}
		})
	}
	// A create request that fails with no refusal of Kubernetes: the test
	// was only not possible, and the retry wait stays one minute.
	for name, cause := range map[string]error{
		"500":        apierrors.NewInternalError(errors.New("etcd timeout")),
		"429":        apierrors.NewTooManyRequests("the server is busy", 1),
		"connection": errors.New("dial tcp 192.0.2.1:443: connect: connection refused"),
	} {
		t.Run(name, func(t *testing.T) {
			e := newTestEnv(t, func(c *Config) {
				c.Dial = func(context.Context, string) error { return errTimeout }
			})
			e.m.canaryNow = e.clock.Now
			e.m.setEnforcement(enforcementUnknown)
			e.client.PrependReactor("create", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
				if a.(k8stesting.CreateAction).GetObject().(*corev1.Pod).Labels[LabelCanary] == "true" {
					return true, nil, cause
				}
				return false, nil, nil
			})
			for i := range 3 {
				e.m.examineEnforcement(context.Background(), "")
				r, _ := e.m.classRecord("")
				if got := r.due.Sub(e.clock.Now()); got != time.Minute || r.misses != 0 {
					t.Errorf("test %d: retry wait %v, misses %d, want 1m and 0", i+1, got, r.misses)
				}
				if !strings.HasPrefix(r.problem, "make the test pod: ") {
					t.Errorf("test %d: problem %q", i+1, r.problem)
				}
			}
		})
	}
	// A different result: warren cannot connect to the test pod.
	e, _ := canaryEnvWith(t, func() error { return errTimeout }, func(int32) error { return errTimeout })
	e.m.canaryNow = e.clock.Now
	e.m.syncClasses(e.m.classList(), e.clock.Now())
	e.m.classMu.Lock()
	e.m.classes[""].misses = 4
	e.m.classMu.Unlock()
	e.m.examineEnforcement(context.Background(), "")
	if r, _ := e.m.classRecord(""); r.misses != 0 || r.due.Sub(e.clock.Now()) != time.Minute {
		t.Errorf("after a test with a different result: misses %d, wait %v, want 0 and 1m", r.misses, r.due.Sub(e.clock.Now()))
	}
}

// Two classes, and the test pod of the first class cannot start: the second
// class has the proof after one test of the first class.
func TestSecondClassAfterOneTestOfAFailedClass(t *testing.T) {
	e := classEnv(t, oneClass+"  - {id: kata, name: Kata, scope: user, runtimeClassName: kata-sandbox}\n",
		func(int32) error { return errTimeout })
	e.client.PrependReactor("create", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if pod := a.(k8stesting.CreateAction).GetObject().(*corev1.Pod); pod.Labels[LabelCanary] == "true" && podClass(pod) == "" {
			return true, nil, errors.New("exceeded quota")
		}
		return false, nil, nil
	})
	ctx := context.Background()
	e.m.enforcementStep(ctx)
	if e.m.Ready() {
		t.Fatal("ready after the failed test of the first class")
	}
	e.m.enforcementStep(ctx)
	if !e.m.Ready() || !e.m.readyFor("kata-sandbox") || e.m.readyFor("") {
		t.Errorf("after one test of each class: ready %v, kata-sandbox %v, no value %v",
			e.m.Ready(), e.m.readyFor("kata-sandbox"), e.m.readyFor(""))
	}
	// The failed class waits for its retry, and no class is due.
	if wait := e.m.enforcementStep(ctx); wait != e.m.cfg.ReapInterval {
		t.Errorf("wait = %v, want %v", wait, e.m.cfg.ReapInterval)
	}
}

// The warning for a test that is not possible comes only for a new text, or
// one hour after the last record. A different name of the test pod is not a
// different text.
func TestWarningRuleOfTheTest(t *testing.T) {
	logs := &syncBuffer{}
	e := newTestEnv(t, func(c *Config) {
		c.Logger = slog.New(slog.NewJSONHandler(logs, nil))
		c.Dial = func(context.Context, string) error { return errTimeout }
	})
	e.m.canaryNow = e.clock.Now
	e.m.setEnforcement(enforcementUnknown)
	var text atomic.Value
	text.Store("exceeded quota")
	e.client.PrependReactor("create", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if pod := a.(k8stesting.CreateAction).GetObject().(*corev1.Pod); pod.Labels[LabelCanary] == "true" {
			return true, nil, fmt.Errorf("pods %q is forbidden: %s", pod.Name, text.Load())
		}
		return false, nil, nil
	})
	const msg = "warren cannot test if the cluster applies network policies"
	ctx := context.Background()
	count := func() int { return len(logRecords(t, logs, msg)) }
	for range 3 {
		e.m.examineEnforcement(ctx, "")
		e.clock.Advance(time.Minute)
	}
	if n := count(); n != 1 {
		t.Errorf("warnings after three tests with the same text = %d, want 1", n)
	}
	records := logRecords(t, logs, msg)
	if class, ok := records[0]["runtime_class"]; !ok || class != "" {
		t.Errorf("field runtime_class = %v, %v, want an empty value", class, ok)
	}
	text.Store("exceeded quota: requests.memory")
	e.m.examineEnforcement(ctx, "")
	if n := count(); n != 2 {
		t.Errorf("warnings after a different text = %d, want 2", n)
	}
	e.clock.Advance(30 * time.Minute)
	e.m.examineEnforcement(ctx, "")
	if n := count(); n != 2 {
		t.Errorf("warnings after the same text in 30 minutes = %d, want 2", n)
	}
	e.clock.Advance(30 * time.Minute)
	e.m.examineEnforcement(ctx, "")
	if n := count(); n != 3 {
		t.Errorf("warnings after the same text after one hour = %d, want 3", n)
	}
	// The problem text for the readiness report has the real text.
	if p := e.m.classProblem(""); !strings.Contains(p, canaryPrefix) || strings.Contains(p, "\n") {
		t.Errorf("problem = %q", p)
	}
}

// A problem text with a line feed has a space in its place.
func TestProblemTextHasNoLineFeed(t *testing.T) {
	e := newTestEnv(t, nil)
	e.m.setEnforcement(enforcementUnknown)
	e.client.PrependReactor("create", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if a.(k8stesting.CreateAction).GetObject().(*corev1.Pod).Labels[LabelCanary] == "true" {
			return true, nil, errors.New("first line\nsecond line")
		}
		return false, nil, nil
	})
	e.m.examineEnforcement(context.Background(), "gvisor")
	if p := e.m.classProblem("gvisor"); p != "make the test pod: first line second line" {
		t.Errorf("problem = %q", p)
	}
	reason := e.m.NotReadyReason()
	if !strings.Contains(reason, "make the test pod: first line second line (runtime class gvisor)") {
		t.Errorf("reason = %q", reason)
	}
}

// Each log record of the test has the field runtime_class.
func TestLogRecordsOfTheTestHaveTheClass(t *testing.T) {
	logs := &syncBuffer{}
	var ignores atomic.Bool
	e, _ := canaryEnv(t, func(int32) error {
		if ignores.Load() {
			return nil
		}
		return errTimeout
	})
	e.m.cfg.Logger = slog.New(slog.NewJSONHandler(logs, nil))
	ctx := context.Background()
	e.m.examineEnforcement(ctx, "gvisor")
	ignores.Store(true)
	e.m.examineEnforcement(ctx, "gvisor")
	for _, msg := range []string{"the cluster applies network policies"} {
		r := logRecords(t, logs, msg)
		if len(r) != 1 || r[0]["runtime_class"] != "gvisor" {
			t.Errorf("records %q = %v, want one with the class", msg, r)
		}
	}
	n := 0
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		if strings.Contains(line, "DOES NOT APPLY") {
			n++
			if !strings.Contains(line, `"runtime_class":"gvisor"`) {
				t.Errorf("record without the class: %s", line)
			}
		}
	}
	if n != 1 {
		t.Errorf("records of the result \"not applied\" = %d, want 1", n)
	}
}

// canaryProblem gives the text of a node that does not make the pod
// sandbox, with the node and the namespace. A pod with no such condition
// gets the text of this time. A pod that stopped gets its message, with a
// maximum of 256 bytes.
func TestCanaryProblemOfAPodWithNoPodSandbox(t *testing.T) {
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "warren-canary-00000000", Namespace: "sandboxes"},
		Spec:       corev1.PodSpec{NodeName: "node-a"},
		Status: corev1.PodStatus{Phase: corev1.PodPending, Conditions: []corev1.PodCondition{
			{Type: corev1.PodScheduled, Status: corev1.ConditionTrue},
			{Type: corev1.PodReadyToStartContainers, Status: corev1.ConditionFalse},
		}},
	}
	want := " The node node-a did not make the pod sandbox. Examine the handler of the runtime class on that node. " +
		"For the cause: kubectl -n sandboxes get events --field-selector reason=FailedCreatePodSandBox."
	if got := canaryProblem(pod); got != want {
		t.Errorf("canaryProblem = %q, want %q", got, want)
	}
	// No node: the condition does not apply.
	noNode := pod.DeepCopy()
	noNode.Spec.NodeName = ""
	if got := canaryProblem(noNode); got != "" {
		t.Errorf("canaryProblem with no node = %q, want an empty text", got)
	}
	// An older Kubernetes version does not set the condition.
	older := pod.DeepCopy()
	older.Status.Conditions = older.Status.Conditions[:1]
	if got := canaryProblem(older); got != "" {
		t.Errorf("canaryProblem with no condition = %q, want the text of this time", got)
	}
	// The two cases of this time come first.
	waiting := pod.DeepCopy()
	waiting.Status.ContainerStatuses = []corev1.ContainerStatus{{State: corev1.ContainerState{
		Waiting: &corev1.ContainerStateWaiting{Reason: "ErrImagePull", Message: "not found"},
	}}}
	if got := canaryProblem(waiting); got != " The state of its container is ErrImagePull: not found." {
		t.Errorf("canaryProblem of a waiting container = %q", got)
	}
	// A pod that stopped.
	stopped := pod.DeepCopy()
	stopped.Status.Conditions = nil
	stopped.Status.Phase = corev1.PodFailed
	stopped.Status.Message = strings.Repeat("é", 200)
	got := canaryProblem(stopped)
	message, ok := strings.CutPrefix(got, " The message of Kubernetes: ")
	if !ok || len(message) > 256 || !strings.HasPrefix(stopped.Status.Message, message) || len(message) < 254 {
		t.Errorf("canaryProblem of a pod that stopped = %q (%d bytes of the message)", got, len(message))
	}
	stopped.Status.Message = "Pod was rejected: no runtime handler"
	if got := canaryProblem(stopped); got != " The message of Kubernetes: Pod was rejected: no runtime handler" {
		t.Errorf("canaryProblem of a pod that stopped = %q", got)
	}
	// The kubelet destroys the pod sandbox of a pod that stopped, and sets
	// the condition to False. That is not the new case.
	evicted := pod.DeepCopy()
	evicted.Status.Phase = corev1.PodFailed
	evicted.Status.Message = "The node was low on resource: memory."
	if got := canaryProblem(evicted); got != " The message of Kubernetes: The node was low on resource: memory." {
		t.Errorf("canaryProblem of a pod that stopped with the condition False = %q", got)
	}
}

// The error text of a test pod that does not become ready names the class.
func TestNotReadyTextNamesTheClass(t *testing.T) {
	e := newTestEnv(t, nil)
	e.m.canaryWait = 30 * time.Millisecond
	err := e.m.checkEnforcement(context.Background(), "kata-sandbox")
	var started canaryStartError
	if !errors.As(err, &started) || !strings.Contains(err.Error(), "runtime class kata-sandbox") {
		t.Errorf("error = %v, want a text with the class", err)
	}
	err = e.m.checkEnforcement(context.Background(), "")
	if err == nil || !strings.HasPrefix(err.Error(), "the test pod did not become ready.") || strings.Contains(err.Error(), "runtime class") {
		t.Errorf("error of the class \"no value\" = %v, want the text of this time", err)
	}
}

// A policy file with no runtime class and no pod with a class: one class,
// one test, and the texts of this time.
func TestNoRuntimeClassGivesOneTest(t *testing.T) {
	e := classEnv(t, oneClass, func(int32) error { return errTimeout })
	if got := e.m.classList(); !slices.Equal(got, []string{""}) {
		t.Fatalf("classList = %q", got)
	}
	if got := e.m.NotReadyReason(); got != "the test of the network policies is not complete" {
		t.Errorf("reason before the test = %q", got)
	}
	made := e.canaryCreates()
	ctx := context.Background()
	e.m.enforcementStep(ctx)
	if wait := e.m.enforcementStep(ctx); wait != e.m.cfg.ReapInterval {
		t.Errorf("wait after the test = %v, want %v", wait, e.m.cfg.ReapInterval)
	}
	pods := made()
	if len(pods) != 1 || pods[0].Spec.RuntimeClassName != nil || memoryRequest(pods[0]) != "128Mi" {
		t.Fatalf("test pods = %v", pods)
	}
	if !e.m.Ready() {
		t.Errorf("not ready: %s", e.m.NotReadyReason())
	}
	if r, _ := e.m.classRecord(""); !r.due.Equal(e.clock.Now().Add(time.Hour)) {
		t.Errorf("next test = %v, want one hour later", r.due)
	}
	e.m.setEnforcement(enforcementAbsent)
	if got := e.m.NotReadyReason(); got != "the cluster does not apply network policies" {
		t.Errorf("reason = %q", got)
	}
}

// With two classes and no proof, NotReadyReason has one line for each
// class, with one line feed between them and none at the end.
func TestNotReadyReasonWithTwoClasses(t *testing.T) {
	e := newTestEnv(t, nil)
	e.m.setEnforcement(enforcementUnknown)
	e.m.setClassResult("gvisor", enforcementAbsent)
	want := "the test of the network policies is not complete\nthe cluster does not apply network policies (runtime class gvisor)"
	if got := e.m.NotReadyReason(); got != want {
		t.Errorf("reason = %q, want %q", got, want)
	}
	e.m.setClassResult("", enforcementProven)
	if got := e.m.NotReadyReason(); got != "" || !e.m.Ready() {
		t.Errorf("reason with one class with the proof = %q", got)
	}
}

// A policy gets a new class while its pod operates. A request gets a lease
// while the class of the pod has the proof. A new start needs the proof of
// the new class.
func TestPodKeepsItsClass(t *testing.T) {
	e := newTestEnv(t, nil)
	alice := userRef("alice")
	e.acquire(alice).Release()
	e.usePolicies(`
policies:
  - {id: personal, name: Personal, scope: user, storage: {type: ephemeral, size: 3Gi}, runtimeClassName: kata-sandbox}
`)
	e.m.Reap(context.Background())
	if e.m.classProven("kata-sandbox") {
		t.Fatal("the new class has the proof")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	l, err := e.m.Acquire(ctx, alice)
	if err != nil {
		t.Fatalf("Acquire for a pod of a class with the proof = %v", err)
	}
	l.Release()
	bob := userRef("bob")
	if _, err := e.m.Acquire(ctx, bob); !errors.Is(err, backend.ErrNotReady) {
		t.Errorf("Acquire for a new start with no proof of the new class = %v, want ErrNotReady", err)
	}
	e.m.setClassResult("kata-sandbox", enforcementProven)
	e.acquire(bob).Release()
	if pod := e.m.pod(bob.Ref.Name()); podClass(pod) != "kata-sandbox" {
		t.Errorf("class of the new pod = %q", podClass(pod))
	}
}

// Restart and the start operation with no proof for the class of the
// policy return ErrNotReady, and warren deletes no pod.
func TestRestartAndStartNeedTheProofOfTheClass(t *testing.T) {
	e := newTestEnv(t, nil)
	alice := userRef("alice")
	e.acquire(alice).Release()
	name := alice.Ref.Name()
	e.m.setClassResult("", enforcementUnknown)
	if !e.m.Ready() {
		t.Fatal("not ready with the proof of the class gvisor")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := e.m.Restart(ctx, alice); !errors.Is(err, backend.ErrNotReady) {
		t.Errorf("Restart = %v, want ErrNotReady", err)
	}
	e.setStatus(name, func(p *corev1.Pod) { p.Status.Phase = corev1.PodFailed })
	waitFor(t, "failed pod in the cache", func() bool { return podTerminal(e.m.pod(name)) })
	if err := e.m.Start(ctx, alice); !errors.Is(err, backend.ErrNotReady) {
		t.Errorf("Start = %v, want ErrNotReady", err)
	}
	if n := e.podDeletes(name); n != 0 {
		t.Errorf("delete requests = %d, want 0", n)
	}
	// The start operation of a template with no policy uses Ready. Warren is
	// ready here, thus it gives the error of this time.
	other := backend.Request{Ref: scope.Ref{TemplateID: "absent", Kind: scope.KindUser, Value: "alice"}, UserID: "alice"}
	if err := e.m.Start(ctx, other); err == nil || errors.Is(err, backend.ErrNotReady) {
		t.Errorf("Start of a template with no policy = %v, want the error of this time", err)
	}
}

// With only the class "no value" and no proof, a request for a template
// whose policy left the file gets ErrNotReady, as before the runtime
// classes (docs/specs/07-kata-microvm.md, sections 5.2.5 and 5.8). Restart
// and the start operation delete no pod.
func TestRemovedPolicyWithNoProof(t *testing.T) {
	e := newTestEnv(t, nil)
	e.usePolicies(oneClass + "  - {id: gone, name: Gone, scope: user}\n")
	alice := templateRef("gone", "alice")
	e.acquire(alice).Release()
	name := alice.Ref.Name()
	e.usePolicies(oneClass)
	e.m.setEnforcement(enforcementUnknown)
	if e.m.Ready() {
		t.Fatal("ready with no proof")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := e.m.Restart(ctx, alice); !errors.Is(err, backend.ErrNotReady) {
		t.Errorf("Restart = %v, want ErrNotReady", err)
	}
	if err := e.m.Start(ctx, alice); !errors.Is(err, backend.ErrNotReady) {
		t.Errorf("Start of a pod that operates = %v, want ErrNotReady", err)
	}
	e.setStatus(name, func(p *corev1.Pod) { p.Status.Phase = corev1.PodFailed })
	waitFor(t, "failed pod in the cache", func() bool { return podTerminal(e.m.pod(name)) })
	if err := e.m.Start(ctx, alice); !errors.Is(err, backend.ErrNotReady) {
		t.Errorf("Start of a failed pod = %v, want ErrNotReady", err)
	}
	if _, err := e.m.Acquire(ctx, alice); !errors.Is(err, backend.ErrNotReady) {
		t.Errorf("Acquire of a failed pod = %v, want ErrNotReady", err)
	}
	if n := e.podDeletes(name); n != 0 {
		t.Errorf("delete requests = %d, want 0", n)
	}
	bob := templateRef("gone", "bob")
	if _, err := e.m.Acquire(ctx, bob); !errors.Is(err, backend.ErrNotReady) {
		t.Errorf("Acquire with no pod = %v, want ErrNotReady", err)
	}
	if err := e.m.Start(ctx, bob); !errors.Is(err, backend.ErrNotReady) {
		t.Errorf("Start with no pod = %v, want ErrNotReady", err)
	}
	if e.m.pod(bob.Ref.Name()) != nil {
		t.Error("warren made a pod")
	}
	// With the proof, the errors of this time come back.
	e.m.setEnforcement(enforcementProven)
	if _, err := e.m.Acquire(ctx, bob); err == nil || errors.Is(err, backend.ErrNotReady) {
		t.Errorf("Acquire with the proof = %v, want the error of a template with no policy", err)
	}
}

// The reaper stops a pod of a previous version only when the class of that
// pod has the proof.
func TestPodsOfAPreviousVersionWithTwoClasses(t *testing.T) {
	e := newTestEnv(t, nil)
	plain := e.startPrevious(userRef("alice"), readyStatus)
	tuned := e.startPrevious(templateRef("tuned", "alice"), readyStatus)
	e.m.setClassResult("gvisor", enforcementUnknown)
	e.m.Reap(context.Background())
	if n := e.podDeletes(plain); n == 0 {
		t.Error("warren did not stop the pod of a previous version whose class has the proof")
	}
	if n := e.podDeletes(tuned); n != 0 {
		t.Errorf("warren stopped the pod of a previous version whose class has no proof: delete requests = %d", n)
	}
}

// Stop and Delete operate when no class has the proof.
func TestStopAndDeleteWithNoProof(t *testing.T) {
	e := newTestEnv(t, nil)
	alice := userRef("alice")
	e.acquire(alice).Release()
	bob := templateRef("kept", "bob")
	e.acquire(bob).Release()
	e.m.setEnforcement(enforcementUnknown)
	if e.m.Ready() {
		t.Fatal("ready with no proof")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := e.m.Stop(ctx, alice.Ref); err != nil {
		t.Errorf("Stop = %v", err)
	}
	if err := e.m.Delete(ctx, bob.Ref); err != nil {
		t.Errorf("Delete = %v", err)
	}
	if e.podDeletes(alice.Ref.Name()) == 0 || e.podDeletes(bob.Ref.Name()) == 0 {
		t.Error("warren did not stop the pods")
	}
}

// reportClasses writes one warning for each policy whose pods have a
// different class, one time for each value of policiesSince().
func TestReportClasses(t *testing.T) {
	logs := &syncBuffer{}
	e := newTestEnv(t, func(c *Config) { c.Logger = slog.New(slog.NewJSONHandler(logs, nil)) })
	ctx := context.Background()
	e.acquire(userRef("alice")).Release()
	e.acquire(userRef("bob")).Release()
	e.acquire(templateRef("tuned", "carol")).Release()
	const msg = "sandboxes operate with a different runtime class than their policy"
	e.m.Reap(ctx)
	if n := len(logRecords(t, logs, msg)); n != 0 {
		t.Fatalf("records with no change = %d", n)
	}
	file := `
policies:
  - {id: personal, name: Personal, scope: user, storage: {type: ephemeral, size: 3Gi}, runtimeClassName: kata-sandbox}
  - {id: tuned, name: Tuned, scope: user, storage: {type: ephemeral, size: 2Gi}}
`
	e.usePolicies(file)
	e.m.Reap(ctx)
	records := logRecords(t, logs, msg)
	if len(records) != 2 {
		t.Fatalf("records = %v, want 2", records)
	}
	want := []map[string]any{
		{"template": "personal", "pod_class": "", "policy_class": "kata-sandbox", "sandboxes": float64(2), "level": "WARN"},
		{"template": "tuned", "pod_class": "gvisor", "policy_class": "", "sandboxes": float64(1), "level": "WARN"},
	}
	for i, w := range want {
		for k, v := range w {
			if records[i][k] != v {
				t.Errorf("record %d: %s = %v, want %v", i, k, records[i][k], v)
			}
		}
	}
	e.m.Reap(ctx)
	if n := len(logRecords(t, logs, msg)); n != 2 {
		t.Errorf("records after a second run with the same policies = %d, want 2", n)
	}
	time.Sleep(2 * time.Millisecond)
	e.usePolicies(file)
	e.m.Reap(ctx)
	if n := len(logRecords(t, logs, msg)); n != 4 {
		t.Errorf("records after a change of the policies = %d, want 4", n)
	}
}

// The record of startError has the field runtime_class.
func TestStartErrorHasTheClass(t *testing.T) {
	logs := &syncBuffer{}
	e := newTestEnv(t, func(c *Config) { c.Logger = slog.New(slog.NewJSONHandler(logs, nil)) })
	req := templateRef("tuned", "alice")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	res := e.acquireAsync(ctx, e.m, req)
	name := req.Ref.Name()
	waitFor(t, "pod", func() bool { return e.m.pod(name) != nil })
	<-res
	e.setStatus(name, func(p *corev1.Pod) {
		p.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: containerName, State: corev1.ContainerState{
			Waiting: &corev1.ContainerStateWaiting{Reason: "RunContainerError", Message: "no such file"},
		}}}
	})
	waitFor(t, "status in the cache", func() bool { return len(e.m.pod(name).Status.ContainerStatuses) == 1 })
	e.m.Reap(context.Background())
	r := logRecords(t, logs, "the container of a sandbox cannot start. Examine the image, the command, and the user ID of the policy.")
	if len(r) != 1 || r[0]["runtime_class"] != "gvisor" {
		t.Errorf("records = %v, want one with the class gvisor", r)
	}
}
