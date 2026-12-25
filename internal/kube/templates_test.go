package kube

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"

	"github.com/coderpunch/warren/internal/backend"
	"github.com/coderpunch/warren/internal/metrics"
	"github.com/coderpunch/warren/internal/policy"
	"github.com/coderpunch/warren/internal/scope"
)

// templatePolicies is a source of policies with user templates for the
// tests, as template.Source is (docs/specs/06-writable-templates.md, section
// 7.3). The file policies come first. The package kube does not import the
// package template, thus the tests give each status directly.
type templatePolicies struct {
	file   *policy.Store
	synced atomic.Bool

	mu        sync.Mutex
	templates map[string]templateEntry
}

type templateEntry struct {
	pol    policy.Policy
	status policy.Status
}

func newTemplatePolicies(file *policy.Store) *templatePolicies {
	p := &templatePolicies{file: file, templates: map[string]templateEntry{}}
	p.synced.Store(true)
	return p
}

// set gives a template ID a policy and a status. StatusAbsent removes the
// template.
func (p *templatePolicies) set(id string, pol policy.Policy, status policy.Status) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if status == policy.StatusAbsent {
		delete(p.templates, id)
		return
	}
	pol.ID = id
	p.templates[id] = templateEntry{pol, status}
}

func (p *templatePolicies) Lookup(id string) (policy.Policy, policy.Status) {
	if pol, ok := p.file.Get(id); ok {
		return pol, policy.StatusUsable
	}
	if !p.synced.Load() {
		return policy.Policy{}, policy.StatusUnknown
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := p.templates[id]
	switch {
	case !ok:
		return policy.Policy{}, policy.StatusAbsent
	case e.status == policy.StatusUsable, e.status == policy.StatusBlocked, e.status == policy.StatusHeld:
		return e.pol, e.status
	}
	return policy.Policy{}, e.status
}

func (p *templatePolicies) Get(id string) (policy.Policy, bool) {
	pol, status := p.Lookup(id)
	if status == policy.StatusUsable || status == policy.StatusBlocked {
		return pol, true
	}
	return policy.Policy{}, false
}

func (p *templatePolicies) List() []policy.Policy {
	out := p.file.List()
	if !p.synced.Load() {
		return out
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, e := range p.templates {
		if e.status == policy.StatusUsable || e.status == policy.StatusBlocked {
			out = append(out, e.pol)
		}
	}
	return out
}

// RuntimeClasses returns the classes of the file policies and of the user
// templates. template.Source gives the class of the base policy, which is
// the class of each user template.
func (p *templatePolicies) RuntimeClasses() []string {
	out := p.file.RuntimeClasses()
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, e := range p.templates {
		if !slices.Contains(out, e.pol.RuntimeClassName) {
			out = append(out, e.pol.RuntimeClassName)
		}
	}
	slices.Sort(out)
	return out
}

func (p *templatePolicies) Synced() bool         { return p.synced.Load() }
func (p *templatePolicies) ChangedAt() time.Time { return p.file.ChangedAt() }

// templateEnv makes a test environment whose source of policies has the
// file policies of the tests and user templates.
func templateEnv(t *testing.T, mod func(*Config)) (*testEnv, *templatePolicies) {
	t.Helper()
	var tp *templatePolicies
	e := newTestEnv(t, func(c *Config) {
		tp = newTemplatePolicies(c.Policies.(*policy.Store))
		c.Policies = tp
		if mod != nil {
			mod(c)
		}
	})
	return e, tp
}

// userTemplate returns the policy of a user template from one entry of a
// policy file.
func userTemplate(t *testing.T, entry string) policy.Policy {
	t.Helper()
	p := parsePolicies(t, "policies:\n  - "+entry+"\n").List()[0]
	p.UserTemplate = true
	return p
}

// blockedText is the violation of the blocked templates of the tests.
const blockedText = "memory_limit: the value must be from 16Mi to 1Gi"

// blocked returns the policy of a template whose stored data violates the
// template rules.
func blocked(p policy.Policy) policy.Policy {
	p.Blocked = blockedText
	return p
}

// heldPolicy returns the policy of a held template, as Rules.Base gives it:
// it has no scope, and only its times are in use.
func heldPolicy(t *testing.T, times string) policy.Policy {
	t.Helper()
	p := userTemplate(t, "{id: held, name: Held, scope: user, storage: {type: ephemeral}"+times+"}")
	p.Scope = ""
	p.Name = ""
	return p
}

// sharedRef returns a request for the shared sandbox of a template.
func sharedRef(id, user string) backend.Request {
	return backend.Request{Ref: scope.Ref{TemplateID: id, Kind: scope.KindShared, UserTemplate: userTemplateID(id)}, UserID: user}
}

// The start of a blocked template returns an error that wraps
// ErrTemplateRules, with the text of the violation. It makes no state record
// and no object. Each refused start counts one time with the result
// "rules" (docs/specs/06-writable-templates.md, section 7.5).
func TestBlockedTemplateStartsNoSandbox(t *testing.T) {
	m := metrics.New("test")
	e, tp := templateEnv(t, func(c *Config) { c.Metrics = m })
	tp.set("tpl-eph", blocked(userTemplate(t, "{id: x, name: X, scope: user, storage: {type: ephemeral}}")), policy.StatusBlocked)
	tp.set("tpl-vol", blocked(userTemplate(t, "{id: x, name: X, scope: user}")), policy.StatusBlocked)
	ctx := context.Background()
	for _, id := range []string{"tpl-eph", "tpl-vol"} {
		req := templateRef(id, "alice")
		_, err := e.m.Acquire(ctx, req)
		var rules *backend.RulesError
		if !errors.Is(err, backend.ErrTemplateRules) || !errors.As(err, &rules) || rules.Violation != blockedText {
			t.Errorf("%s: Acquire = %v, want the error of the template rules with the violation", id, err)
		}
		if err := e.m.Start(ctx, req); !errors.Is(err, backend.ErrTemplateRules) {
			t.Errorf("%s: Start = %v, want ErrTemplateRules", id, err)
		}
		e.m.mu.Lock()
		_, recorded := e.m.sandboxes[req.Ref.Name()]
		e.m.mu.Unlock()
		if recorded {
			t.Errorf("%s: the refused start left a state record", id)
		}
	}
	if len(e.pods()) != 0 || len(e.secrets()) != 0 || len(e.volumes()) != 0 || len(e.networkPolicies()) != 1 {
		t.Errorf("objects after the refused starts: %d pods, %d Secrets, %d volumes, %d network policies",
			len(e.pods()), len(e.secrets()), len(e.volumes()), len(e.networkPolicies()))
	}
	if want := `warren_sandbox_creates_total{result="rules"} 4`; !strings.Contains(metricsText(m), want) {
		t.Errorf("the metrics have no line %q:\n%s", want, metricsText(m))
	}
}

// The pod of a blocked template continues through 3 runs of the reaper,
// and a request to it gets a lease. The start operation and the restart get
// the error of the template rules also when the pod operates, and the pod
// continues. The pod stops at the idle time or at the maximum lifetime of
// the policy (docs/specs/06-writable-templates.md, R12 and section 7.5).
func TestBlockedTemplateKeepsItsPod(t *testing.T) {
	m := metrics.New("test")
	e, tp := templateEnv(t, func(c *Config) { c.Metrics = m })
	idle := userTemplate(t, "{id: x, name: X, scope: user, idleTimeout: 50m, storage: {type: ephemeral}}")
	life := userTemplate(t, "{id: x, name: X, scope: user, idleTimeout: 0, maxLifetime: 90m, storage: {type: ephemeral}}")
	tp.set("tpl-idle", idle, policy.StatusUsable)
	tp.set("tpl-life", life, policy.StatusUsable)
	idleReq, lifeReq := templateRef("tpl-idle", "alice"), templateRef("tpl-life", "alice")
	e.acquire(idleReq).Release()
	e.acquire(lifeReq).Release()
	idleUID, lifeUID := e.m.pod(idleReq.Ref.Name()).UID, e.m.pod(lifeReq.Ref.Name()).UID
	tp.set("tpl-idle", blocked(idle), policy.StatusBlocked)
	tp.set("tpl-life", blocked(life), policy.StatusBlocked)

	ctx := context.Background()
	if err := e.m.Start(ctx, idleReq); !errors.Is(err, backend.ErrTemplateRules) {
		t.Errorf("Start with a pod that operates = %v, want ErrTemplateRules", err)
	}
	if err := e.m.Restart(ctx, idleReq); !errors.Is(err, backend.ErrTemplateRules) {
		t.Errorf("Restart = %v, want ErrTemplateRules", err)
	}
	for i := range 3 {
		e.clock.Advance(15 * time.Minute)
		e.m.Reap(ctx)
		l, err := e.m.Acquire(ctx, idleReq)
		if err != nil {
			t.Fatalf("run %d: request to the pod of a blocked template: %v", i, err)
		}
		l.Release()
	}
	if p := e.m.pod(idleReq.Ref.Name()); p == nil || p.UID != idleUID || stopDecided(p) || e.podDeletes(idleReq.Ref.Name()) != 0 {
		t.Fatal("the pod of the blocked template did not continue")
	}
	if p := e.m.pod(lifeReq.Ref.Name()); p == nil || p.UID != lifeUID {
		t.Fatal("the pod of the second blocked template did not continue")
	}
	// The time limits of the policy apply.
	e.clock.Advance(51 * time.Minute)
	e.m.Reap(ctx)
	waitFor(t, "stops at the idle time and at the maximum lifetime", func() bool {
		return e.m.pod(idleReq.Ref.Name()) == nil && e.m.pod(lifeReq.Ref.Name()) == nil
	})
	text := metricsText(m)
	for _, want := range []string{
		`warren_sandbox_creates_total{result="rules"} 2`,
		`warren_sandbox_reaps_total{reason="idle"} 1`,
		`warren_sandbox_reaps_total{reason="max_lifetime"} 1`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the metrics have no line %q:\n%s", want, text)
		}
	}
}

// The pod and the volume of a held template continue through 3 runs of the
// reaper, also after the retention time of the policy before. A start
// returns ErrNotReady (docs/specs/06-writable-templates.md, R12).
func TestHeldTemplateKeepsItsPodAndVolume(t *testing.T) {
	e, tp := templateEnv(t, nil)
	tp.set("tpl-vol", userTemplate(t, "{id: x, name: X, scope: user, idleTimeout: 0, storage: {retention: 1h}}"), policy.StatusUsable)
	alice, bob := templateRef("tpl-vol", "alice"), templateRef("tpl-vol", "bob")
	e.acquire(alice).Release()
	stopped := e.stoppedVolume(bob)
	podUID := e.m.pod(alice.Ref.Name()).UID
	tp.set("tpl-vol", heldPolicy(t, ", idleTimeout: 0"), policy.StatusHeld)

	ctx := context.Background()
	for range 3 {
		e.m.Reap(ctx)
		e.clock.Advance(2 * time.Hour)
	}
	e.m.Reap(ctx)
	if p := e.m.pod(alice.Ref.Name()); p == nil || p.UID != podUID || e.podDeletes(alice.Ref.Name()) != 0 {
		t.Error("the pod of the held template did not continue")
	}
	if e.volumeDeletes(alice.Ref.Name()) != 0 || e.volumeDeletes(stopped) != 0 || len(e.volumes()) != 2 {
		t.Errorf("volumes = %d, delete requests %d and %d; want 2 volumes and no delete request",
			len(e.volumes()), e.volumeDeletes(alice.Ref.Name()), e.volumeDeletes(stopped))
	}
	if _, err := e.m.Acquire(ctx, templateRef("tpl-vol", "carol")); !errors.Is(err, backend.ErrNotReady) {
		t.Errorf("Acquire for a held template = %v, want ErrNotReady", err)
	}
	if err := e.m.Start(ctx, bob); !errors.Is(err, backend.ErrNotReady) {
		t.Errorf("Start for a held template = %v, want ErrNotReady", err)
	}
	if e.m.pod(bob.Ref.Name()) != nil || e.m.pod(templateRef("tpl-vol", "carol").Ref.Name()) != nil {
		t.Error("a held template started a pod")
	}
}

// A held template in the internet mode, and a sandbox on a new node: after
// one run, the network policy of the pod of the held template refuses the
// address of the new node. Its other rules and its annotation do not change,
// and the pod continues. A pod of a held template with no network policy, or
// with a record that warren cannot read, gets no change
// (docs/specs/06-writable-templates.md, section 7.3).
func TestHeldTemplateNetworkPolicy(t *testing.T) {
	e, tp := templateEnv(t, nil)
	tp.set("tpl-net", userTemplate(t, "{id: x, name: X, scope: user, idleTimeout: 0, storage: {type: ephemeral}}"), policy.StatusUsable)
	alice, bob, carol := templateRef("tpl-net", "alice"), templateRef("tpl-net", "bob"), templateRef("tpl-net", "carol")
	e.startOnNode(alice, publicNodeA)
	e.startOnNode(bob, publicNodeA)
	e.startOnNode(carol, publicNodeA)
	e.completeRun(alice, bob, carol)
	if !e.refusesNode(alice, publicNodeA) || e.refusesNode(alice, publicNodeB) {
		t.Fatal("the test is wrong: the policy does not have the address of node A only")
	}
	before := e.policyOf(alice)
	uid := e.m.pod(alice.Ref.Name()).UID
	tp.set("tpl-net", heldPolicy(t, ", idleTimeout: 0"), policy.StatusHeld)
	// The pod of bob has no network policy, and the record of carol cannot
	// be read.
	ctx := context.Background()
	bobPolicy := e.policyOf(bob).Name
	if err := e.client.NetworkingV1().NetworkPolicies(testNamespace).Delete(ctx, bobPolicy, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	carolPolicy := e.policyOf(carol)
	carolPolicy.Annotations[AnnotationNetwork] = "{"
	if _, err := e.client.NetworkingV1().NetworkPolicies(testNamespace).Update(ctx, &carolPolicy, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	carolBefore := e.policyOf(carol)

	e.startOnNode(userRef("dan"), publicNodeB)
	e.m.Reap(ctx)
	after := e.policyOf(alice)
	if !e.refusesNode(alice, publicNodeB) || !e.refusesNode(alice, publicNodeA) {
		t.Error("the policy of the held template does not refuse the addresses of the two nodes")
	}
	if after.Annotations[AnnotationNetwork] != before.Annotations[AnnotationNetwork] {
		t.Errorf("record = %s, want %s", after.Annotations[AnnotationNetwork], before.Annotations[AnnotationNetwork])
	}
	if len(after.Spec.Egress) != len(before.Spec.Egress) || !equalJSON(t, after.Spec.Ingress, before.Spec.Ingress) ||
		!equalJSON(t, after.Spec.Egress[0], before.Spec.Egress[0]) {
		t.Errorf("rules changed: before %+v, after %+v", before.Spec, after.Spec)
	}
	if p := e.m.pod(alice.Ref.Name()); p == nil || p.UID != uid || stopDecided(p) {
		t.Error("the pod of the held template stopped")
	}
	if _, ok := e.networkPolicies()[bobPolicy]; ok {
		t.Error("warren made a network policy for the pod of a held template")
	}
	if got := e.policyOf(carol); got.ResourceVersion != carolBefore.ResourceVersion {
		t.Error("warren changed a network policy whose record it cannot read")
	}
}

// equalJSON compares two values in their JSON form.
func equalJSON(t *testing.T, a, b any) bool {
	t.Helper()
	text := func(v any) string {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	return text(a) == text(b)
}

// recordedNetwork reads each record that networkRecord writes, and refuses
// a record that is not JSON.
func TestRecordedNetwork(t *testing.T) {
	yes, no := true, false
	for _, n := range []policy.Network{
		{Egress: policy.EgressInternet},
		{Egress: policy.EgressInternet, DNS: &no},
		{Egress: policy.EgressNone},
		{Egress: policy.EgressNone, DNS: &yes, Allow: []policy.Destination{
			{CIDR: "10.30.1.0/24", Ports: []int32{5432}},
			{Namespace: "databases", PodLabels: map[string]string{"app": "postgres"}},
		}},
	} {
		record := networkRecord(n)
		got, ok := recordedNetwork(record)
		if !ok || networkRecord(got) != record || narrower(record, got) {
			t.Errorf("record %s: read %+v, %v", record, got, ok)
		}
	}
	if _, ok := recordedNetwork("{"); ok {
		t.Error("a record that is not JSON was read")
	}
}

// The idle time and the maximum lifetime for each status of section 7.3 of
// the specification.
func TestTemplateTimes(t *testing.T) {
	e, tp := templateEnv(t, nil)
	times := userTemplate(t, "{id: x, name: X, scope: user, idleTimeout: 7m, maxLifetime: 3h}")
	tp.set("usable", times, policy.StatusUsable)
	tp.set("blocked", blocked(times), policy.StatusBlocked)
	tp.set("held", heldPolicy(t, ", idleTimeout: 9m, maxLifetime: 5h"), policy.StatusHeld)
	tp.set("deleting", times, policy.StatusDeleting)
	pod := func(id, annotation string) *corev1.Pod {
		p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{LabelTemplate: id, LabelSource: SourceTemplate}, Annotations: map[string]string{}}}
		if annotation != "" {
			p.Annotations[AnnotationIdleTimeout] = annotation
		}
		return p
	}
	cases := []struct {
		id, annotation string
		unknown        bool
		idle, life     time.Duration
	}{
		{"usable", "11m", false, 7 * time.Minute, 3 * time.Hour},
		{"blocked", "11m", false, 7 * time.Minute, 3 * time.Hour},
		{"held", "11m", false, 9 * time.Minute, 5 * time.Hour},
		{"deleting", "11m", false, 11 * time.Minute, 0},
		{"absent", "11m", false, 11 * time.Minute, 0},
		{"absent", "", false, 30 * time.Minute, 0},
		{"usable", "11m", true, 11 * time.Minute, 0},
		{"usable", "", true, 30 * time.Minute, 0},
	}
	for _, c := range cases {
		tp.synced.Store(!c.unknown)
		p := pod(c.id, c.annotation)
		if got := e.m.idleTimeout(p); got != c.idle {
			t.Errorf("%s (not known %v, annotation %q): idle time = %s, want %s", c.id, c.unknown, c.annotation, got, c.idle)
		}
		if got := e.m.maxLifetime(p); got != c.life {
			t.Errorf("%s (not known %v): maximum lifetime = %s, want %s", c.id, c.unknown, got, c.life)
		}
	}
}

// A manager whose template cache is not complete: Run does no run of the
// reaper, Synced is false, and NotReadyReason has the text of section 7.6.
// No pod stops and no volume gets a mark. After the cache is complete, the
// first run keeps the pods of each user template
// (docs/specs/06-writable-templates.md, R11).
func TestRunWaitsForTheTemplateCache(t *testing.T) {
	e, tp := templateEnv(t, func(c *Config) {
		c.ReapInterval = 10 * time.Millisecond
		c.Dial = func(context.Context, string) error { return errTimeout }
	})
	tp.set("tpl-eph", userTemplate(t, "{id: x, name: X, scope: user, idleTimeout: 0, storage: {type: ephemeral}}"), policy.StatusUsable)
	tp.set("tpl-vol", userTemplate(t, "{id: x, name: X, scope: user, idleTimeout: 0}"), policy.StatusUsable)
	alice, bob := templateRef("tpl-eph", "alice"), templateRef("tpl-vol", "bob")
	e.acquire(alice).Release()
	stopped := e.stoppedVolume(bob)
	uid := e.m.pod(alice.Ref.Name()).UID

	tp.synced.Store(false)
	if e.m.Synced() || e.m.Ready() {
		t.Error("the manager is synced or ready before the template cache is complete")
	}
	if got, want := e.m.NotReadyReason(), "the cache of the user templates is not ready"; got != want {
		t.Errorf("NotReadyReason = %q, want %q", got, want)
	}
	if e.m.orphanPod(e.m.pod(alice.Ref.Name()).Labels) {
		t.Error("a pod of a template that the cache does not know is an orphan")
	}
	before := e.reaps()
	e.run()
	time.Sleep(200 * time.Millisecond)
	if n := e.reaps(); n != before {
		t.Errorf("runs of the reaper before the template cache is complete = %d, want 0", n-before)
	}
	if _, err := e.m.Acquire(context.Background(), alice); !errors.Is(err, backend.ErrNotReady) {
		t.Errorf("Acquire = %v, want ErrNotReady", err)
	}
	if v := e.storedVolume(stopped); v == nil || v.Annotations[AnnotationUnusedSince] != "" {
		t.Error("the volume got a mark before the template cache is complete")
	}

	tp.synced.Store(true)
	waitFor(t, "first run of the reaper", func() bool { return e.reaps() > before })
	if p := e.m.pod(alice.Ref.Name()); p == nil || p.UID != uid || stopDecided(p) || e.podDeletes(alice.Ref.Name()) != 0 {
		t.Error("the first run stopped the pod of a user template")
	}
	if e.storedVolume(stopped) == nil {
		t.Error("the first run deleted the volume of a user template")
	}
}

// A profile name that the file does not have: the policy of the blocked
// template has the setting egress none with no DNS, and the reaper stops the
// pods with the reason network_changed. A template with the profile "none"
// before the removal keeps its pods (docs/specs/06-writable-templates.md,
// open item O7).
func TestRemovedProfileStopsThePods(t *testing.T) {
	m := metrics.New("test")
	e, tp := templateEnv(t, func(c *Config) { c.Metrics = m })
	open := userTemplate(t, "{id: x, name: X, scope: user, idleTimeout: 0, storage: {type: ephemeral}}")
	closed := userTemplate(t, "{id: x, name: X, scope: user, idleTimeout: 0, storage: {type: ephemeral}, network: {egress: none}}")
	tp.set("tpl-open", open, policy.StatusUsable)
	tp.set("tpl-closed", closed, policy.StatusUsable)
	alice, bob := templateRef("tpl-open", "alice"), templateRef("tpl-closed", "bob")
	e.acquire(alice).Release()
	e.acquire(bob).Release()
	e.completeRun(alice, bob)
	bobUID := e.m.pod(bob.Ref.Name()).UID

	// Rules.Policy gives a profile that is gone the setting egress none with
	// no DNS.
	gone := func(p policy.Policy) policy.Policy {
		p = blocked(p)
		no := false
		p.Network = policy.Network{Egress: policy.EgressNone, DNS: &no}
		return p
	}
	tp.set("tpl-open", gone(open), policy.StatusBlocked)
	tp.set("tpl-closed", gone(closed), policy.StatusBlocked)
	e.m.Reap(context.Background())
	waitFor(t, "stop of the pod with the removed permission", func() bool { return e.m.pod(alice.Ref.Name()) == nil })
	if p := e.m.pod(bob.Ref.Name()); p == nil || p.UID != bobUID || stopDecided(p) {
		t.Error("the pod of the template with the profile none stopped")
	}
	if want := `warren_sandbox_reaps_total{reason="network_changed"} 1`; !strings.Contains(metricsText(m), want) {
		t.Errorf("the metrics have no line %q:\n%s", want, metricsText(m))
	}
}

// With the function off, a user template has no policy: the reaper stops
// its pod with the reason no_policy and keeps its volume
// (docs/specs/06-writable-templates.md, section 4.1).
func TestTemplatePodWithTheFunctionOff(t *testing.T) {
	m := metrics.New("test")
	e, tp := templateEnv(t, func(c *Config) { c.Metrics = m })
	tp.set("tpl-vol", userTemplate(t, "{id: x, name: X, scope: user, storage: {retention: 1h}}"), policy.StatusUsable)
	req := templateRef("tpl-vol", "alice")
	e.acquire(req).Release()
	tp.set("tpl-vol", policy.Policy{}, policy.StatusAbsent)
	e.m.Reap(context.Background())
	waitFor(t, "stop of the pod", func() bool { return e.m.pod(req.Ref.Name()) == nil })
	e.clock.Advance(3 * time.Hour)
	e.m.Reap(context.Background())
	e.m.Reap(context.Background())
	if e.storedVolume(req.Ref.Name()) == nil || e.volumeDeletes(req.Ref.Name()) != 0 {
		t.Error("the volume of the user template did not stay")
	}
	if want := `warren_sandbox_reaps_total{reason="no_policy"} 1`; !strings.Contains(metricsText(m), want) {
		t.Errorf("the metrics have no line %q:\n%s", want, metricsText(m))
	}
}

// The reaper stops the pod of a template in deletion with the reason
// template_deleted, and not with no_policy
// (docs/specs/06-writable-templates.md, sections 7.3 and 7.7).
func TestReaperStopsThePodOfATemplateInDeletion(t *testing.T) {
	m := metrics.New("test")
	e, tp := templateEnv(t, func(c *Config) { c.Metrics = m })
	tp.set("tpl-eph", userTemplate(t, "{id: x, name: X, scope: user, storage: {type: ephemeral}}"), policy.StatusUsable)
	req := templateRef("tpl-eph", "alice")
	l := e.acquire(req)
	defer l.Release()
	tp.set("tpl-eph", policy.Policy{}, policy.StatusDeleting)
	e.m.Reap(context.Background())
	waitFor(t, "stop of the pod", func() bool { return e.m.pod(req.Ref.Name()) == nil })
	select {
	case <-l.Done():
	default:
		t.Error("the lease did not get the notice")
	}
	if got := l.Cause(); got != causeTemplate {
		t.Errorf("cause = %q, want %q", got, causeTemplate)
	}
	text := metricsText(m)
	if want := `warren_sandbox_reaps_total{reason="template_deleted"} 1`; !strings.Contains(text, want) {
		t.Errorf("the metrics have no line %q:\n%s", want, text)
	}
	if strings.Contains(text, `reason="no_policy"`) {
		t.Error("the stop counts also with the reason no_policy")
	}
}

// The volume limit of a user counts the volumes of user templates of the
// scopes user and shared. It does not count these scopes for a file policy.
// A volume of a held template counts only for the total
// (docs/specs/06-writable-templates.md, section 7.4).
func TestVolumeLimitCountsUserTemplates(t *testing.T) {
	e, tp := templateEnv(t, func(c *Config) { c.MaxVolumesPerUser = 2 })
	user := userTemplate(t, "{id: x, name: X, scope: user}")
	tp.set("tpl-a", user, policy.StatusUsable)
	tp.set("tpl-b", user, policy.StatusUsable)
	tp.set("tpl-s", userTemplate(t, "{id: x, name: X, scope: shared}"), policy.StatusUsable)
	ctx := context.Background()
	e.acquire(templateRef("tpl-a", "alice")).Release()
	e.acquire(sharedRef("tpl-s", "alice")).Release()
	e.waitVolume(sharedRef("tpl-s", "alice").Ref.Name())
	e.stop(templateRef("tpl-a", "alice"))
	e.stop(sharedRef("tpl-s", "alice"))

	if _, err := e.m.Acquire(ctx, templateRef("tpl-b", "alice")); !errors.Is(err, backend.ErrVolumeLimit) {
		t.Fatalf("third volume of a user template: %v, want ErrVolumeLimit", err)
	}
	// The volumes of file policies of the user scope do not count.
	e.acquire(templateRef("kept", "alice")).Release()
	e.acquire(templateRef("kept-forever", "alice")).Release()
	// The limit is for each user.
	e.acquire(templateRef("tpl-b", "bob")).Release()
	// A volume of a held template counts only for the total.
	tp.set("tpl-a", heldPolicy(t, ""), policy.StatusHeld)
	e.acquire(templateRef("tpl-b", "alice")).Release()
}

// A start of a user template in progress counts for the volume limit of the
// user before the cache shows its volume, in each scope.
func TestVolumeLimitCountsTemplateStartsInProgress(t *testing.T) {
	e, tp := templateEnv(t, func(c *Config) { c.MaxVolumesPerUser = 1 })
	tp.set("tpl-a", userTemplate(t, "{id: x, name: X, scope: user}"), policy.StatusUsable)
	e.m.mu.Lock()
	st := e.m.stateLocked(templateRef("tpl-a", "other").Ref.Name())
	st.volumePending, st.volumeCounts, st.owner = true, true, ownerDigest("alice")
	e.m.mu.Unlock()
	if _, err := e.m.Acquire(context.Background(), templateRef("tpl-a", "alice")); !errors.Is(err, backend.ErrVolumeLimit) {
		t.Errorf("start with a start in progress: %v, want ErrVolumeLimit", err)
	}
	e.m.mu.Lock()
	st.volumePending = false
	e.m.mu.Unlock()
}

// createObjects reads the policy again after it made the volume, and after
// it made the pod. A template that goes into deletion, becomes blocked, or
// changes its scope during a start leaves no pod, no Secret, no network
// policy, and no volume (docs/specs/06-writable-templates.md, section 7.5).
func TestStartReadsThePolicyAgain(t *testing.T) {
	user := userTemplate(t, "{id: x, name: X, scope: user}")
	chat := userTemplate(t, "{id: x, name: X, scope: chat}")
	changes := []struct {
		name   string
		apply  func(*templatePolicies)
		rules  bool
		status policy.Status
	}{
		{"deletion", func(tp *templatePolicies) { tp.set("tpl", policy.Policy{}, policy.StatusDeleting) }, false, policy.StatusDeleting},
		{"blocked", func(tp *templatePolicies) { tp.set("tpl", blocked(user), policy.StatusBlocked) }, true, policy.StatusBlocked},
		{"scope", func(tp *templatePolicies) { tp.set("tpl", chat, policy.StatusUsable) }, false, policy.StatusUsable},
	}
	for _, change := range changes {
		for _, after := range []string{"persistentvolumeclaims", "pods"} {
			t.Run(change.name+" after the create request of "+after, func(t *testing.T) {
				m := metrics.New("test")
				e, tp := templateEnv(t, func(c *Config) { c.Metrics = m })
				tp.set("tpl", user, policy.StatusUsable)
				var once sync.Once
				e.client.PrependReactor("create", after, func(k8stesting.Action) (bool, runtime.Object, error) {
					once.Do(func() { change.apply(tp) })
					return false, nil, nil
				})
				err := e.m.Start(context.Background(), templateRef("tpl", "alice"))
				if err == nil || errors.Is(err, backend.ErrTemplateRules) != change.rules {
					t.Errorf("Start = %v, want an error (template rules: %v)", err, change.rules)
				}
				if _, status := tp.Lookup("tpl"); status != change.status {
					t.Fatalf("the test is wrong: status %d", status)
				}
				name := templateRef("tpl", "alice").Ref.Name()
				waitFor(t, "removal of the objects", func() bool {
					return len(e.pods()) == 0 && len(e.secrets()) == 0 && e.storedVolume(name) == nil && len(e.networkPolicies()) == 1
				})
				if change.rules {
					if want := `warren_sandbox_creates_total{result="rules"} 1`; !strings.Contains(metricsText(m), want) {
						t.Errorf("the metrics have no line %q:\n%s", want, metricsText(m))
					}
				}
			})
		}
	}
}

// The scheduled reset applies to a usable template and to a blocked
// template: it stops the pod, deletes the volume, and makes the empty volume
// with the storage size of the policy. The sandbox stays in the instance
// list. For a held template and for a template in deletion, the reaper
// applies no rule of the schedule, and the mark stays
// (docs/specs/06-writable-templates.md, section 7.3, and open item O16).
func TestScheduleForTheStatesOfATemplate(t *testing.T) {
	hourly := userTemplate(t, `{id: x, name: X, scope: user, storage: {size: 2Gi, retention: 240h}, reset: {schedule: "30 * * * *"}}`)
	for _, c := range []struct {
		name   string
		pol    policy.Policy
		status policy.Status
		reset  bool
	}{
		{"usable", hourly, policy.StatusUsable, true},
		{"blocked", blocked(hourly), policy.StatusBlocked, true},
		{"held", policy.Policy{}, policy.StatusHeld, false},
		{"in deletion", policy.Policy{}, policy.StatusDeleting, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			var tp *templatePolicies
			e, _ := scheduleEnv(t, func(cfg *Config) {
				tp = newTemplatePolicies(cfg.Policies.(*policy.Store))
				cfg.Policies = tp
			})
			tp.set("tpl", hourly, policy.StatusUsable)
			req := templateRef("tpl", "alice")
			name := req.Ref.Name()
			e.setClock(0, 29, 50)
			e.acquire(req).Release()
			uid := e.volumeUID(name)
			mark := e.volumeMark(name)
			if c.status == policy.StatusHeld {
				c.pol = heldPolicy(t, "")
			}
			tp.set("tpl", c.pol, c.status)
			e.setClock(0, 30, 10)
			e.reapAndSettle(e.m)
			if !c.reset {
				// The reaper stops the pod of a template in deletion with
				// its own reason. The volume and its mark stay.
				if e.volumeUID(name) != uid || e.volumeMark(name) != mark || mark == "" {
					t.Errorf("volume %q (was %q), mark %q (was %q): want no reset and the same mark", e.volumeUID(name), uid, e.volumeMark(name), mark)
				}
				if c.status == policy.StatusHeld && e.m.pod(name) == nil {
					t.Error("the pod of the held template stopped")
				}
				return
			}
			waitFor(t, "end of the pod", func() bool { return e.m.pod(name) == nil })
			v := e.storedVolume(name)
			if v == nil || v.UID == uid {
				t.Fatalf("volume after the time of the schedule = %v, want a new volume", v)
			}
			if size := v.Spec.Resources.Requests[corev1.ResourceStorage]; size.String() != "2Gi" {
				t.Errorf("size of the new volume = %s, want 2Gi", size.String())
			}
			if list := e.m.Instances("tpl"); len(list) != 1 || list[0].ID != name {
				t.Errorf("instances = %+v, want the sandbox", list)
			}
		})
	}
}

// With a schedule in templates.base, the user templates get one record of
// the schedule together, with the key templates.base and the sum of their
// sandboxes, after a start and after a change of the policy file
// (docs/specs/05-scheduled-reset.md, section 4.4).
func TestScheduleOneRecordForTheUserTemplates(t *testing.T) {
	var tp *templatePolicies
	e, logs := scheduleEnv(t, func(cfg *Config) {
		tp = newTemplatePolicies(cfg.Policies.(*policy.Store))
		cfg.Policies = tp
	})
	hourly := userTemplate(t, `{id: x, name: X, scope: user, reset: {schedule: "30 * * * *"}}`)
	for _, id := range []string{"tpl-1", "tpl-2", "tpl-3"} {
		tp.set(id, hourly, policy.StatusUsable)
		e.stoppedVolume(templateRef(id, "alice"))
	}
	e.stoppedVolume(templateRef("tpl-2", "bob"))
	const text = "a schedule clears the files of sandboxes. If this is not correct, change the policy file."
	count := func() (base, each int) {
		for line := range strings.SplitSeq(logs.String(), "\n") {
			if !strings.Contains(line, text) {
				continue
			}
			switch {
			case strings.Contains(line, "policy=templates.base") && strings.Contains(line, "sandboxes=4"):
				base++
			case strings.Contains(line, "policy=tpl-"):
				each++
			}
		}
		return base, each
	}
	e.reapAndSettle(e.m)
	if base, each := count(); base != 1 || each != 0 {
		t.Errorf("records = %d for templates.base and %d for each template, want 1 and 0:\n%s", base, each, logs.String())
	}
	e.reapAndSettle(e.m)
	if base, _ := count(); base != 1 {
		t.Errorf("records after a second run = %d, want 1", base)
	}
	e.clock.Advance(time.Second)
	tp.file.Replace(parsePolicies(t, schedulePolicies))
	e.reapAndSettle(e.m)
	if base, each := count(); base != 2 || each != 0 {
		t.Errorf("records after a change of the policy file = %d and %d, want 2 and 0", base, each)
	}
}
