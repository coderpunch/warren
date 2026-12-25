package kube

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/coderpunch/warren/internal/metrics"
)

// lifetimePolicies has policies with a maximum lifetime. The idle time is
// 0, thus only the age of a pod can stop it.
const lifetimePolicies = `
policies:
  - {id: short-life, name: Short life, scope: user, maxLifetime: 1h, idleTimeout: 0}
  - {id: no-key, name: No key, scope: user, idleTimeout: 0, storage: {type: ephemeral}}
  - {id: off, name: Off, scope: user, maxLifetime: 0, idleTimeout: 0, storage: {type: ephemeral}}
  - {id: one-minute, name: One minute, scope: user, maxLifetime: 1m, idleTimeout: 0, storage: {type: ephemeral}}
`

// lifetimeWarning is the text of the warning for a pod that was not ready.
const lifetimeWarning = "warren stopped a sandbox at its maximum lifetime before the sandbox was ready. The maximum lifetime of the policy is too short."

// A pod that is older than its maximum lifetime goes away, also with an
// open lease. Its volume stays. A younger pod stays.
func TestMaxLifetimeStopsAnOldPod(t *testing.T) {
	logs := &syncBuffer{}
	e := newTestEnv(t, func(c *Config) { c.Logger = slog.New(slog.NewTextHandler(logs, nil)) })
	e.usePolicies(lifetimePolicies)
	req := templateRef("short-life", "alice")
	name := req.Ref.Name()
	lease := e.acquire(req)
	defer lease.Release()
	e.waitVolume(name)

	e.clock.Advance(59 * time.Minute)
	e.m.Reap(context.Background())
	if e.m.pod(name) == nil || len(e.pods()) != 1 {
		t.Fatal("the reaper stopped a pod that is younger than its maximum lifetime")
	}
	e.clock.Advance(2 * time.Minute)
	e.m.Reap(context.Background())
	waitFor(t, "stop at the maximum lifetime", func() bool { return len(e.pods()) == 0 })
	if e.volumeFromAPI(name) == nil {
		t.Error("the stop at the maximum lifetime deleted the volume")
	}
	out := logs.String()
	if !strings.Contains(out, `msg="sandbox deleted" log=audit sandbox=`+name+` reason=max_lifetime`) {
		t.Errorf("no audit record with the reason max_lifetime:\n%s", out)
	}
	if strings.Contains(out, lifetimeWarning) {
		t.Errorf("the stop of a ready pod gave the warning for a pod that was not ready:\n%s", out)
	}
}

// A pod that is not ready and is older than its maximum lifetime also
// stops with the reason max_lifetime. The log has a warning.
func TestMaxLifetimeStopsAPodThatIsNotReady(t *testing.T) {
	logs := &syncBuffer{}
	e := newTestEnv(t, func(c *Config) { c.Logger = slog.New(slog.NewTextHandler(logs, nil)) })
	e.usePolicies(lifetimePolicies)
	req := templateRef("one-minute", "alice")
	name := req.Ref.Name()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	_, _ = e.m.Acquire(ctx, req)
	cancel()
	waitFor(t, "pod", func() bool { return e.m.pod(name) != nil })

	// The start timeout of the tests is 5 minutes.
	e.clock.Advance(2 * time.Minute)
	// A different stop of the pod is in progress: the run does not stop the
	// pod, and it gives no warning.
	uid := e.m.pod(name).UID
	e.m.mu.Lock()
	e.m.stateLocked(name).deleting = uid
	e.m.mu.Unlock()
	e.m.Reap(context.Background())
	if strings.Contains(logs.String(), lifetimeWarning) || e.podDeletes(name) != 0 {
		t.Fatalf("a run with no stop of its own gave the warning, or a delete request:\n%s", logs)
	}
	e.m.mu.Lock()
	e.m.stateLocked(name).deleting = ""
	e.m.mu.Unlock()
	e.m.Reap(context.Background())
	waitFor(t, "stop of the pod that is not ready", func() bool { return len(e.pods()) == 0 })
	out := logs.String()
	if !strings.Contains(out, `reason=max_lifetime`) {
		t.Errorf("no audit record with the reason max_lifetime:\n%s", out)
	}
	if n := strings.Count(out, lifetimeWarning); n != 1 {
		t.Errorf("warnings = %d, want 1:\n%s", n, out)
	}
	if !strings.Contains(out, "sandbox="+name+" template=one-minute") {
		t.Errorf("the warning has not the sandbox and the template:\n%s", out)
	}
}

// With the flag value 0 and no key in the policy, an old pod stays. The
// policy value 0 turns the function off when the flag has a value.
func TestMaxLifetimeOff(t *testing.T) {
	e := newTestEnv(t, nil)
	e.usePolicies(lifetimePolicies)
	noKey := templateRef("no-key", "alice")
	e.acquire(noKey).Release()
	e.clock.Advance(1000 * time.Hour)
	e.m.Reap(context.Background())
	if len(e.pods()) != 1 {
		t.Fatal("the reaper stopped a pod with no maximum lifetime")
	}

	e = newTestEnv(t, func(c *Config) { c.MaxLifetime = time.Hour })
	e.usePolicies(lifetimePolicies)
	off := templateRef("off", "alice")
	e.acquire(off).Release()
	e.clock.Advance(1000 * time.Hour)
	e.m.Reap(context.Background())
	if len(e.pods()) != 1 {
		t.Fatal("the reaper stopped a pod whose policy has the maximum lifetime 0")
	}
}

// With Config.MaxLifetime and no key in the policy, the value of the flag
// applies.
func TestMaxLifetimeOfTheFlag(t *testing.T) {
	e := newTestEnv(t, func(c *Config) { c.MaxLifetime = time.Hour })
	e.usePolicies(lifetimePolicies)
	req := templateRef("no-key", "alice")
	lease := e.acquire(req)
	defer lease.Release()
	e.clock.Advance(2 * time.Hour)
	e.m.Reap(context.Background())
	waitFor(t, "stop at the maximum lifetime of the flag", func() bool { return len(e.pods()) == 0 })
}

// maxLifetime returns 0 for a pod whose policy is not in the file.
func TestMaxLifetimeWithNoPolicy(t *testing.T) {
	e := newTestEnv(t, func(c *Config) { c.MaxLifetime = time.Hour })
	e.usePolicies(lifetimePolicies)
	pod := &corev1.Pod{}
	pod.Labels = map[string]string{LabelTemplate: "short-life"}
	if got := e.m.maxLifetime(pod); got != time.Hour {
		t.Errorf("maxLifetime with the policy = %s, want 1h", got)
	}
	pod.Labels[LabelTemplate] = "no-key"
	if got := e.m.maxLifetime(pod); got != time.Hour {
		t.Errorf("maxLifetime with no key = %s, want the flag value 1h", got)
	}
	pod.Labels[LabelTemplate] = "removed"
	if got := e.m.maxLifetime(pod); got != 0 {
		t.Errorf("maxLifetime with no policy = %s, want 0", got)
	}
}

// The age comes from the creation time of the pod. A new manager with a
// new start time stops an old pod at its first run.
func TestMaxLifetimeAfterARestartOfWarren(t *testing.T) {
	e := newTestEnv(t, nil)
	e.usePolicies(lifetimePolicies)
	req := templateRef("short-life", "alice")
	e.acquire(req).Release()

	e.clock.Advance(2 * time.Hour)
	second := e.newManager(e.m.cfg)
	second.Reap(context.Background())
	waitFor(t, "stop by the new manager", func() bool { return len(e.pods()) == 0 })
}

// A change of the policy file applies to the pods that operate.
func TestMaxLifetimeComesFromTheCurrentPolicy(t *testing.T) {
	e := newTestEnv(t, nil)
	e.usePolicies(lifetimePolicies)
	req := templateRef("no-key", "alice")
	e.acquire(req).Release()
	e.clock.Advance(2 * time.Hour)
	e.m.Reap(context.Background())
	if len(e.pods()) != 1 {
		t.Fatal("the reaper stopped a pod with no maximum lifetime")
	}
	e.usePolicies("policies:\n  - {id: no-key, name: Now with a maximum lifetime, scope: user, idleTimeout: 0, maxLifetime: 1h, storage: {type: ephemeral}}\n")
	e.m.Reap(context.Background())
	waitFor(t, "stop with the new policy", func() bool { return len(e.pods()) == 0 })
}

// The stop counts in warren_sandbox_reaps_total with the reason
// max_lifetime.
func TestMaxLifetimeMetric(t *testing.T) {
	m := metrics.New("test")
	e := newTestEnv(t, func(c *Config) { c.Metrics = m })
	e.usePolicies(lifetimePolicies)
	e.acquire(templateRef("one-minute", "alice")).Release()
	e.clock.Advance(2 * time.Minute)
	e.m.Reap(context.Background())
	waitFor(t, "stop at the maximum lifetime", func() bool { return len(e.pods()) == 0 })

	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if want := `warren_sandbox_reaps_total{reason="max_lifetime"} 1`; !strings.Contains(rec.Body.String(), want) {
		t.Errorf("the metrics have not %q:\n%s", want, rec.Body.String())
	}
}
