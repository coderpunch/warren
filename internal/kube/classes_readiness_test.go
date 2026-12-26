package kube

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"k8s.io/client-go/kubernetes/fake"

	"github.com/coderpunch/warren/internal/metrics"
	"github.com/coderpunch/warren/internal/policy"
)

// The tests of the readiness with more than one runtime class and of the
// metric warren_network_test_proven (docs/specs/07-kata-microvm.md, section
// 5.2.6).

// With no class that has the proof, Readiness returns false and one line
// for each class of the list. With one class that has the proof, it
// returns true, the line "ok", and the line of each class with no proof,
// with its name.
func TestReadinessWithTwoClasses(t *testing.T) {
	e := newTestEnv(t, nil)
	if got := e.m.classList(); !slices.Equal(got, []string{"", "gvisor"}) {
		t.Fatalf("classList = %q", got)
	}
	e.m.setEnforcement(enforcementUnknown)
	ready, lines := e.m.Readiness()
	want := []string{"the test of the network policies is not complete", "the test of the network policies is not complete (runtime class gvisor)"}
	if ready || !slices.Equal(lines, want) {
		t.Errorf("Readiness = %v %q, want false %q", ready, lines, want)
	}
	if got := e.m.NotReadyReason(); got != strings.Join(want, "\n") {
		t.Errorf("NotReadyReason = %q", got)
	}
	if e.m.Ready() {
		t.Error("ready with no class that has the proof")
	}

	e.m.setClassResult("gvisor", enforcementProven)
	e.m.classMu.Lock()
	e.m.classes[""].problem = "make the test pod: quota exceeded"
	e.m.classMu.Unlock()
	ready, lines = e.m.Readiness()
	want = []string{"ok", "the test of the network policies is not complete: make the test pod: quota exceeded"}
	if !ready || !slices.Equal(lines, want) {
		t.Errorf("Readiness = %v %q, want true %q", ready, lines, want)
	}
	if got := e.m.NotReadyReason(); got != "" || !e.m.Ready() {
		t.Errorf("NotReadyReason with one class that has the proof = %q", got)
	}

	e.m.setClassResult("", enforcementAbsent)
	e.m.setClassResult("gvisor", enforcementUnknown)
	if _, lines = e.m.Readiness(); !slices.Equal(lines, []string{"the cluster does not apply network policies",
		"the test of the network policies is not complete (runtime class gvisor)"}) {
		t.Errorf("lines = %q", lines)
	}
}

// With only the class "no value", NotReadyReason returns the text of this
// time for each condition, and Readiness gives one line. A condition that
// comes before the proof of a class gives its text alone, also with two
// classes.
func TestReadinessWithOnlyTheClassNoValue(t *testing.T) {
	e := newTestEnv(t, nil)
	e.usePolicies(oneClass)
	e.m.setEnforcement(enforcementProven)
	if ready, lines := e.m.Readiness(); !ready || !slices.Equal(lines, []string{"ok"}) {
		t.Errorf("Readiness = %v %q, want true [ok]", ready, lines)
	}
	cases := []struct {
		prepare func()
		want    string
	}{
		{func() { e.m.setEnforcement(enforcementUnknown) }, "the test of the network policies is not complete"},
		{func() { e.m.setEnforcement(enforcementAbsent) }, "the cluster does not apply network policies"},
		{func() { e.m.otherPolicies.Store(-1) }, "warren did not examine the network policies of the sandbox namespace"},
		{func() { e.m.networkReady.Store(false) }, "the sandbox namespace has no network policy that refuses all connections"},
	}
	for _, c := range cases {
		c.prepare()
		ready, lines := e.m.Readiness()
		if ready || !slices.Equal(lines, []string{c.want}) || e.m.NotReadyReason() != c.want {
			t.Errorf("Readiness = %v %q, NotReadyReason = %q, want %q", ready, lines, e.m.NotReadyReason(), c.want)
		}
	}
	// The cause of the namespace policy is on the same line, with no line
	// feed.
	e.m.policyProblem.Store("forbidden:\nno permission")
	if _, lines := e.m.Readiness(); !slices.Equal(lines, []string{"the sandbox namespace has no network policy that refuses all connections: forbidden: no permission"}) {
		t.Errorf("lines = %q", lines)
	}
	// Two classes: a condition before the proof gives one line.
	e.usePolicies(threeClasses)
	if ready, lines := e.m.Readiness(); ready || len(lines) != 1 {
		t.Errorf("Readiness with three classes = %v %q, want one line", ready, lines)
	}
}

// With only the class "no value", a cache that is not complete gives the
// text of this time.
func TestReadinessWithACacheThatIsNotComplete(t *testing.T) {
	set, err := policy.Parse([]byte(oneClass))
	if err != nil {
		t.Fatal(err)
	}
	client := fake.NewSimpleClientset()
	m, err := New(Config{
		Client: client, ConfirmClient: client, Namespace: testNamespace, Image: "example.test/terminal:1",
		Policies: policy.NewStore(set), Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Network: NetworkConfig{WarrenNamespace: "warren-system", WarrenPodLabels: map[string]string{"app": "warren"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	const want = "the cache of the pods and the volumes is not ready"
	if ready, lines := m.Readiness(); ready || !slices.Equal(lines, []string{want}) || m.NotReadyReason() != want {
		t.Errorf("Readiness = %v %q, NotReadyReason = %q, want %q", ready, lines, m.NotReadyReason(), want)
	}
}

// With only the class "no value", a test whose test pod Kubernetes refused
// gives the text of this time, with the problem of the test.
func TestReadinessAfterARefusedTestPod(t *testing.T) {
	e := classEnv(t, oneClass, func(int32) error { return errTimeout })
	var on atomic.Bool
	on.Store(true)
	e.refuseCanary(&on, "exceeded quota")
	e.m.examineEnforcement(context.Background(), "")
	const want = "the test of the network policies is not complete: make the test pod: exceeded quota"
	if ready, lines := e.m.Readiness(); ready || !slices.Equal(lines, []string{want}) || e.m.NotReadyReason() != want {
		t.Errorf("Readiness = %v %q, NotReadyReason = %q, want %q", ready, lines, e.m.NotReadyReason(), want)
	}
}

// With the user templates on and a template cache that is not complete,
// Readiness returns false and the one line of
// docs/specs/06-writable-templates.md, section 7.6.
func TestReadinessWithATemplateCacheThatIsNotComplete(t *testing.T) {
	e, tp := templateEnv(t, nil)
	tp.synced.Store(false)
	ready, lines := e.m.Readiness()
	if ready || !slices.Equal(lines, []string{"the cache of the user templates is not ready"}) {
		t.Errorf("Readiness = %v %q", ready, lines)
	}
}

// The gauge warren_network_test_proven has the value 1 or 0 for each class
// of the list. It has no series for a class that went out of the list.
func TestNetworkTestProvenGauge(t *testing.T) {
	reg := metrics.New("1")
	e := newTestEnv(t, func(c *Config) { c.Metrics = reg })
	e.m.setClassResult("gvisor", enforcementAbsent)
	text := metricsText(reg)
	for _, want := range []string{`warren_network_test_proven{runtime_class=""} 1`, `warren_network_test_proven{runtime_class="gvisor"} 0`} {
		if !strings.Contains(text, want+"\n") {
			t.Errorf("the metrics have no line %q", want)
		}
	}
	e.usePolicies(oneClass)
	text = metricsText(reg)
	if strings.Contains(text, "gvisor") || !strings.Contains(text, `warren_network_test_proven{runtime_class=""} 1`+"\n") {
		t.Errorf("metrics after the class went out of the list:\n%s", text)
	}
	if n := strings.Count(text, "warren_network_test_proven{"); n != 1 {
		t.Errorf("series = %d, want 1 (E7 of section 5.8)", n)
	}
}
