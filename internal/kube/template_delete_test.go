package kube

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"

	"github.com/coderpunch/warren/internal/metrics"
	"github.com/coderpunch/warren/internal/policy"
)

// fakeTemplates is the part of the template cache that the reaper uses
// (Config.Templates), as template.Store is.
type fakeTemplates struct {
	mu       sync.Mutex
	deleting map[string]time.Time
	removed  []string
	// late is true for a cache that shows a ConfigMap after its delete.
	late bool
}

func (f *fakeTemplates) Deleting() map[string]time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return maps.Clone(f.deleting)
}

func (f *fakeTemplates) Remove(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, id)
	if !f.late {
		delete(f.deleting, id)
	}
	return nil
}

func (f *fakeTemplates) mark(id string, at time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleting[id] = at
}

func (f *fakeTemplates) removals() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.removed...)
}

// logRecords returns the JSON log records with a message.
func logRecords(t *testing.T, logs *syncBuffer, msg string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		if line == "" {
			continue
		}
		var r map[string]any
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		if r["msg"] == msg {
			out = append(out, r)
		}
	}
	return out
}

// templateObject returns the metadata of an object of a template that a
// test makes directly.
func templateObject(name, template, scope string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Name: name, Namespace: testNamespace, Labels: map[string]string{
		LabelManagedBy: ManagedByValue, LabelTemplate: template, LabelSource: SourceTemplate, LabelScope: scope,
	}}
}

// makeTemplateVolume makes a volume of a template directly, and waits until
// the cache has it.
func (e *testEnv) makeTemplateVolume(name, template, scope string) {
	e.t.Helper()
	pvc := &corev1.PersistentVolumeClaim{ObjectMeta: templateObject(name, template, scope)}
	if _, err := e.client.CoreV1().PersistentVolumeClaims(testNamespace).Create(context.Background(), pvc, metav1.CreateOptions{}); err != nil {
		e.t.Fatal(err)
	}
	waitFor(e.t, "volume "+name+" in the cache", func() bool { return e.m.volume(name) != nil })
}

// makeTemplatePod makes a pod of a template directly, with a deletion time
// if deleting is true, and waits until the cache has it.
func (e *testEnv) makeTemplatePod(name, template, scope string, deleting bool) {
	e.t.Helper()
	pod := &corev1.Pod{ObjectMeta: templateObject(name, template, scope)}
	if deleting {
		// The end of the grace period is later than the test: the reaper
		// does not remove the pod.
		end := metav1.NewTime(e.clock.Now().Add(time.Hour))
		pod.DeletionTimestamp = &end
		pod.Finalizers = []string{"test.example/hold"}
	}
	if _, err := e.client.CoreV1().Pods(testNamespace).Create(context.Background(), pod, metav1.CreateOptions{}); err != nil {
		e.t.Fatal(err)
	}
	waitFor(e.t, "pod "+name+" in the cache", func() bool { return e.m.pod(name) != nil })
}

// templateLabelled returns the names of the objects with the template label
// of an ID.
func templateLabelled(id string, objects ...[]metav1.Object) []string {
	var out []string
	for _, list := range objects {
		for _, o := range list {
			if o.GetLabels()[LabelTemplate] == id {
				out = append(out, o.GetName())
			}
		}
	}
	return out
}

func (e *testEnv) templateObjectNames(id string) []string {
	var pods, volumes []metav1.Object
	for _, p := range e.pods() {
		pods = append(pods, p.DeepCopy())
	}
	for _, v := range e.volumes() {
		volumes = append(volumes, v.DeepCopy())
	}
	return templateLabelled(id, pods, volumes)
}

// TemplateObjects counts the pods and the volumes with the template label and
// the source of a user template, also in deletion and with the label of a different scope, and the starts
// in progress. A start whose pod did not come for createStale does not
// count (docs/specs/06-writable-templates.md, section 7.7). ObjectsWithID also
// counts the objects of a file policy. An object with no source label, or with
// a value that warren does not know, is an object of a file policy.
func TestTemplateObjects(t *testing.T) {
	e, _ := templateEnv(t, nil)
	e.makeTemplatePod("p1", "tpl-x", "user", false)
	e.makeTemplatePod("p2", "tpl-x", "chat", true)
	e.makeTemplatePod("p3", "tpl-other", "user", false)
	e.makeTemplateVolume("v1", "tpl-x", "shared")
	e.makeTemplateVolume("v2", "tpl-other", "user")
	e.m.mu.Lock()
	st := e.m.stateLocked("s1")
	st.template, st.userTemplate, st.starting = "tpl-x", true, true
	stale := e.m.stateLocked("s2")
	stale.template, stale.userTemplate, stale.creating, stale.createStart = "tpl-x", true, true, e.clock.Now().Add(-createStale)
	other := e.m.stateLocked("s3")
	other.template, other.userTemplate, other.starting = "tpl-other", true, true
	file := e.m.stateLocked("s4")
	file.template, file.starting = "tpl-x", true
	e.m.mu.Unlock()
	for name, source := range map[string]string{"f1": SourceFile, "f2": "", "f3": "Template"} {
		pvc := &corev1.PersistentVolumeClaim{ObjectMeta: templateObject(name, "tpl-x", "user")}
		pvc.Labels[LabelSource] = source
		if source == "" {
			delete(pvc.Labels, LabelSource)
		}
		if _, err := e.client.CoreV1().PersistentVolumeClaims(testNamespace).Create(context.Background(), pvc, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "volume "+name+" in the cache", func() bool { return e.m.volume(name) != nil })
	}
	if pods, volumes, starts := e.m.ObjectsWithID("tpl-x"); pods != 2 || volumes != 4 || starts != 2 {
		t.Errorf("ObjectsWithID = %d, %d, %d; want 2, 4, 2", pods, volumes, starts)
	}
	if pods, volumes, starts := e.m.TemplateObjects("tpl-x"); pods != 2 || volumes != 1 || starts != 1 {
		t.Errorf("TemplateObjects = %d, %d, %d; want 2, 1, 1", pods, volumes, starts)
	}
	if pods, volumes, starts := e.m.TemplateObjects(""); pods+volumes+starts != 0 {
		t.Errorf("TemplateObjects of the empty ID = %d, %d, %d", pods, volumes, starts)
	}
	e.m.mu.Lock()
	st.starting, other.starting, file.starting, stale.creating = false, false, false, false
	e.m.mu.Unlock()
}

// The delete of a template: its pods and its volumes go away, also those
// with the label of a different scope. An open lease gets the notice with
// the text of the reason template_deleted. The volume delete delay does not
// apply. The objects of a different template stay. The metrics and the
// audit records have the reason template_deleted (R10).
func TestDeleteTemplateRemovesItsObjects(t *testing.T) {
	m := metrics.New("test")
	logs := &syncBuffer{}
	e, tp := templateEnv(t, func(c *Config) {
		c.Metrics = m
		c.VolumeDeleteDelay = time.Hour
		c.Logger = slog.New(slog.NewJSONHandler(logs, nil))
	})
	tp.set("tpl-a", userTemplate(t, "{id: x, name: X, scope: user}"), policy.StatusUsable)
	alice, bob := templateRef("tpl-a", "alice"), templateRef("tpl-a", "bob")
	l := e.acquire(alice)
	defer l.Release()
	e.acquire(bob).Release()
	e.stop(bob)
	e.acquire(templateRef("kept-forever", "alice")).Release()
	// A volume of a previous scope of the template.
	e.makeTemplateVolume("wr-previous", "tpl-a", "chat")
	waitFor(t, "the volumes in the cache", func() bool { _, volumes, _ := e.m.TemplateObjects("tpl-a"); return volumes == 3 })

	tp.set("tpl-a", policy.Policy{}, policy.StatusDeleting)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pods, volumes, starts, err := e.m.DeleteTemplate(ctx, "tpl-a")
	if err != nil || pods+volumes+starts != 0 {
		t.Fatalf("DeleteTemplate = %d, %d, %d, %v", pods, volumes, starts, err)
	}
	if names := e.templateObjectNames("tpl-a"); len(names) != 0 {
		t.Errorf("objects of the template stay: %v", names)
	}
	if names := e.templateObjectNames("kept-forever"); len(names) != 2 {
		t.Errorf("objects of the file policy: %v, want a pod and a volume", names)
	}
	select {
	case <-l.Done():
	default:
		t.Error("the lease did not get the notice")
	}
	if got := l.Cause(); got != causeTemplate {
		t.Errorf("cause = %q, want %q", got, causeTemplate)
	}
	text := metricsText(m)
	for _, want := range []string{`warren_sandbox_reaps_total{reason="template_deleted"} 1`, `warren_volume_deletes_total{reason="template_deleted"} 3`} {
		if !strings.Contains(text, want) {
			t.Errorf("the metrics have no line %q", want)
		}
	}
	deleted := logRecords(t, logs, "volume deleted")
	if len(deleted) != 3 {
		t.Fatalf("records volume deleted: %v", deleted)
	}
	for _, r := range deleted {
		if r["reason"] != "template_deleted" || r["template"] != "tpl-a" || r["log"] != "audit" {
			t.Errorf("record = %v", r)
		}
	}
	if stops := withReason(logRecords(t, logs, "sandbox deleted"), "template_deleted"); len(stops) != 1 {
		t.Errorf("records sandbox deleted with the reason template_deleted: %v", stops)
	}
}

// withReason returns the records with a reason.
func withReason(records []map[string]any, reason string) []map[string]any {
	var out []map[string]any
	for _, r := range records {
		if r["reason"] == reason {
			out = append(out, r)
		}
	}
	return out
}

// A pod that does not go away: DeleteTemplate returns at the end of its
// context with the objects that stay. A run of the reaper does not wait for
// the pod (docs/specs/06-writable-templates.md, sections 5.4 and 7.7).
func TestDeleteTemplateWithAPodThatStays(t *testing.T) {
	ft := &fakeTemplates{deleting: map[string]time.Time{}}
	e, tp := templateEnv(t, func(c *Config) { c.Templates = ft })
	tp.set("tpl-e", userTemplate(t, "{id: x, name: X, scope: user, storage: {type: ephemeral}}"), policy.StatusUsable)
	req := templateRef("tpl-e", "alice")
	e.acquire(req).Release()
	release := e.holdPodDeletes(func(string) bool { return true })
	defer release()
	tp.set("tpl-e", policy.Policy{}, policy.StatusDeleting)
	ft.mark("tpl-e", e.clock.Now())

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	pods, volumes, starts, err := e.m.DeleteTemplate(ctx, "tpl-e")
	if err != nil || pods != 1 || volumes != 0 || starts != 0 {
		t.Errorf("DeleteTemplate = %d, %d, %d, %v; want 1, 0, 0", pods, volumes, starts, err)
	}
	if elapsed := time.Since(start); elapsed < 250*time.Millisecond {
		t.Errorf("DeleteTemplate returned after %v, before the end of its context", elapsed)
	}
	if p := e.m.pod(req.Ref.Name()); p == nil || p.DeletionTimestamp == nil {
		t.Fatalf("the pod is not in deletion: %+v", p)
	}
	start = time.Now()
	e.m.Reap(context.Background())
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("the run of the reaper took %v", elapsed)
	}
	if got := ft.removals(); len(got) != 0 {
		t.Errorf("the reaper deleted the ConfigMap with a pod in deletion: %v", got)
	}
}

// The reaper deletes the ConfigMap only after the hold time, with a count
// of 0, and after a list from the API server with no object. An object that
// the cache does not have stops the delete. A run that counts an object
// starts the hold time again (docs/specs/06-writable-templates.md, section
// 7.7).
func TestReaperDeletesTheConfigMapAfterTheHoldTime(t *testing.T) {
	logs := &syncBuffer{}
	ft := &fakeTemplates{deleting: map[string]time.Time{}}
	e, tp := templateEnv(t, func(c *Config) {
		c.Templates = ft
		c.Logger = slog.New(slog.NewJSONHandler(logs, nil))
	})
	ctx := context.Background()
	tp.set("tpl-d", policy.Policy{}, policy.StatusDeleting)
	ft.mark("tpl-d", e.clock.Now())
	// The list from the API server finds a volume that the cache does
	// not have.
	var hidden atomic.Bool
	hidden.Store(true)
	e.client.PrependReactor("list", "persistentvolumeclaims", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if !hidden.Load() || a.(k8stesting.ListAction).GetListRestrictions().Labels.String() != LabelSource+"="+SourceTemplate+","+LabelTemplate+"=tpl-d" {
			return false, nil, nil
		}
		return true, &corev1.PersistentVolumeClaimList{Items: []corev1.PersistentVolumeClaim{{ObjectMeta: templateObject("hidden", "tpl-d", "user")}}}, nil
	})
	e.m.Reap(ctx)
	e.clock.Advance(templateHold - time.Second)
	e.m.Reap(ctx)
	if got := ft.removals(); len(got) != 0 {
		t.Fatalf("delete before the end of the hold time: %v", got)
	}
	e.clock.Advance(2 * time.Second)
	e.m.Reap(ctx)
	if got := ft.removals(); len(got) != 0 {
		t.Fatalf("delete with an object that only the API server has: %v", got)
	}
	hidden.Store(false)
	e.m.Reap(ctx)
	if got := ft.removals(); len(got) != 1 || got[0] != "tpl-d" {
		t.Fatalf("removals = %v, want tpl-d", got)
	}
	if r := logRecords(t, logs, "template deleted"); len(r) != 1 || r[0]["template"] != "tpl-d" || r[0]["log"] != "audit" {
		t.Errorf("records template deleted: %v", r)
	}

	// A run that counts an object starts the hold time again.
	tp.set("tpl-p", policy.Policy{}, policy.StatusDeleting)
	ft.mark("tpl-p", e.clock.Now())
	e.makeTemplatePod("held-pod", "tpl-p", "user", true)
	e.m.Reap(ctx)
	e.clock.Advance(3 * time.Minute)
	e.m.Reap(ctx)
	if err := e.client.Tracker().Delete(podResource, testNamespace, "held-pod"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the pod goes away", func() bool { return e.m.pod("held-pod") == nil })
	e.clock.Advance(time.Minute)
	e.m.Reap(ctx)
	if got := ft.removals(); len(got) != 1 {
		t.Fatalf("delete one minute after the last object: %v", got)
	}
	e.clock.Advance(time.Minute + time.Second)
	e.m.Reap(ctx)
	if got := ft.removals(); len(got) != 2 || got[1] != "tpl-p" {
		t.Errorf("removals = %v, want tpl-p after the hold time", got)
	}
}

// A new manager completes a delete that stopped after step 1. Two managers
// do the passes at the same time with no error (R10).
func TestNewManagerCompletesATemplateDelete(t *testing.T) {
	logs := &syncBuffer{}
	ft := &fakeTemplates{deleting: map[string]time.Time{}}
	e, tp := templateEnv(t, func(c *Config) {
		c.Logger = slog.New(slog.NewJSONHandler(logs, nil))
		c.VolumeDeleteDelay = time.Hour
	})
	tp.set("tpl-n", userTemplate(t, "{id: x, name: X, scope: user}"), policy.StatusUsable)
	e.acquire(templateRef("tpl-n", "alice")).Release()
	e.acquire(templateRef("tpl-n", "bob")).Release()
	waitFor(t, "the volumes in the cache", func() bool { _, volumes, _ := e.m.TemplateObjects("tpl-n"); return volumes == 2 })

	// Step 1 of a process that stopped: the template is in deletion.
	tp.set("tpl-n", policy.Policy{}, policy.StatusDeleting)
	ft.mark("tpl-n", e.clock.Now())
	cfg := e.m.cfg
	cfg.Templates = ft
	second := e.newManager(cfg)
	ctx := context.Background()
	second.Reap(ctx)
	waitFor(t, "the end of the objects", func() bool {
		pods, volumes, starts := second.TemplateObjects("tpl-n")
		return pods+volumes+starts == 0
	})
	e.clock.Advance(templateHold + time.Second)
	second.Reap(ctx)
	if got := ft.removals(); len(got) != 1 || got[0] != "tpl-n" {
		t.Errorf("removals = %v, want tpl-n", got)
	}
	if stops := withReason(logRecords(t, logs, "sandbox deleted"), "template_deleted"); len(stops) != 2 {
		t.Errorf("records sandbox deleted: %v", stops)
	}

	// Two managers do the passes of one delete at the same time.
	tp.set("tpl-m", userTemplate(t, "{id: x, name: X, scope: user}"), policy.StatusUsable)
	for _, user := range []string{"alice", "bob", "carol"} {
		e.acquire(templateRef("tpl-m", user)).Release()
	}
	waitFor(t, "the volumes in the cache of the second manager", func() bool { _, volumes, _ := second.TemplateObjects("tpl-m"); return volumes == 3 })
	tp.set("tpl-m", policy.Policy{}, policy.StatusDeleting)
	var wg sync.WaitGroup
	results := make([][4]any, 2)
	for i, m := range []*Manager{e.m, second} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			p, v, s, err := m.DeleteTemplate(c, "tpl-m")
			results[i] = [4]any{p, v, s, err}
		}()
	}
	wg.Wait()
	for i, r := range results {
		if r != [4]any{0, 0, 0, nil} {
			t.Errorf("manager %d: DeleteTemplate = %v", i, r)
		}
	}
	if names := e.templateObjectNames("tpl-m"); len(names) != 0 {
		t.Errorf("objects stay: %v", names)
	}
	for _, msg := range []string{"cannot delete a sandbox", "cannot delete a volume of a user template in deletion. Warren tries again."} {
		if r := logRecords(t, logs, msg); len(r) != 0 {
			t.Errorf("records %q: %v", msg, r)
		}
	}
}

// A template in deletion for more than 10 minutes, by the time of
// Deleting: the reaper writes one warning with the ID and the numbers of
// pods and volumes. The next run writes no second warning.
func TestTemplateDeleteWarning(t *testing.T) {
	logs := &syncBuffer{}
	ft := &fakeTemplates{deleting: map[string]time.Time{}}
	e, tp := templateEnv(t, func(c *Config) {
		c.Templates = ft
		c.Logger = slog.New(slog.NewJSONHandler(logs, nil))
	})
	const warning = "a user template is in deletion for more than 10 minutes. Sandboxes or volumes of the template stay."
	tp.set("tpl-w", policy.Policy{}, policy.StatusDeleting)
	ft.mark("tpl-w", e.clock.Now().Add(-9*time.Minute))
	e.makeTemplatePod("stuck", "tpl-w", "user", true)
	ctx := context.Background()
	e.m.Reap(ctx)
	if r := logRecords(t, logs, warning); len(r) != 0 {
		t.Fatalf("warning after 9 minutes: %v", r)
	}
	e.clock.Advance(90 * time.Second)
	e.m.Reap(ctx)
	e.clock.Advance(time.Minute)
	e.m.Reap(ctx)
	r := logRecords(t, logs, warning)
	if len(r) != 1 || r[0]["template"] != "tpl-w" || r[0]["pods"] != float64(1) || r[0]["volumes"] != float64(0) || r[0]["level"] != "WARN" {
		t.Errorf("warnings: %v", r)
	}
}

// A ConfigMap in deletion with the ID of a file policy: the reaper deletes
// no pod, no volume, and no ConfigMap of the file policy. It writes one
// error record in each process (docs/specs/06-writable-templates.md,
// section 7.7).
func TestTemplateDeleteOfAFilePolicyID(t *testing.T) {
	logs := &syncBuffer{}
	ft := &fakeTemplates{deleting: map[string]time.Time{}}
	e, _ := templateEnv(t, func(c *Config) {
		c.Templates = ft
		c.Logger = slog.New(slog.NewJSONHandler(logs, nil))
	})
	req := templateRef("kept-forever", "alice")
	e.acquire(req).Release()
	ft.mark("kept-forever", e.clock.Now())
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		e.m.Reap(ctx)
		e.clock.Advance(templateHold)
	}
	if names := e.templateObjectNames("kept-forever"); len(names) != 2 {
		t.Errorf("objects of the file policy: %v, want a pod and a volume", names)
	}
	if got := ft.removals(); len(got) != 0 {
		t.Errorf("removals = %v", got)
	}
	if r := logRecords(t, logs, deleteConflictRecord); len(r) != 1 || r[0]["template"] != "kept-forever" || r[0]["level"] != "ERROR" {
		t.Errorf("records: %v", r)
	}
}

// With the function off, Config.Templates is nil, and the reaper continues
// no delete.
func TestNoTemplateDeletesWithTheFunctionOff(t *testing.T) {
	e := newTestEnv(t, nil)
	e.acquire(templateRef("kept-forever", "alice")).Release()
	e.m.Reap(context.Background())
	if names := e.templateObjectNames("kept-forever"); len(names) != 2 {
		t.Errorf("objects: %v", names)
	}
}

// Kubernetes accepts a second delete request for a volume in deletion: a
// volume has a finalizer. Two passes, one after the other, before the cache
// shows the deletion times: each volume counts one time in the metric, and
// has one audit record. A volume that changed after the read of the cache
// gets one more request with the new resource version, and counts one time
// (docs/specs/06-writable-templates.md, section 7.7).
func TestTemplateVolumeDeletesCountOneTime(t *testing.T) {
	m := metrics.New("test")
	logs := &syncBuffer{}
	e, tp := templateEnv(t, func(c *Config) {
		c.Metrics = m
		c.Logger = slog.New(slog.NewJSONHandler(logs, nil))
	})
	tp.set("tpl-v", policy.Policy{}, policy.StatusDeleting)
	pvcs := e.client.CoreV1().PersistentVolumeClaims(testNamespace)
	const count = 20
	for i := 0; i < count; i++ {
		pvc := &corev1.PersistentVolumeClaim{ObjectMeta: templateObject(fmt.Sprintf("tv-%d", i), "tpl-v", "user")}
		pvc.Finalizers = []string{"kubernetes.io/pvc-protection"}
		if _, err := pvcs.Create(context.Background(), pvc, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "the volumes in the cache", func() bool { _, volumes, _ := e.m.TemplateObjects("tpl-v"); return volumes == count })
	// A change after the read of the cache, as a mark of the reaper.
	changed, err := pvcs.Get(context.Background(), "tv-0", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	changed.Annotations = map[string]string{"example.test/mark": "yes"}
	if _, err := pvcs.Update(context.Background(), changed, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	e.m.deleteTemplateVolumes(ctx, "tpl-v")
	e.m.deleteTemplateVolumes(ctx, "tpl-v")
	for _, v := range e.volumes() {
		if v.DeletionTimestamp == nil {
			t.Errorf("the volume %s has no deletion time", v.Name)
		}
	}
	if r := withReason(logRecords(t, logs, "volume deleted"), "template_deleted"); len(r) != count {
		t.Errorf("%d records volume deleted, want %d", len(r), count)
	}
	if want := fmt.Sprintf(`warren_volume_deletes_total{reason="template_deleted"} %d`, count); !strings.Contains(metricsText(m), want) {
		t.Errorf("the metrics have no line %q", want)
	}
	if r := logRecords(t, logs, "cannot delete a volume of a user template in deletion. Warren tries again."); len(r) != 0 {
		t.Errorf("warnings: %v", r)
	}
}

// After a start of warren, a template is in deletion for more than 10
// minutes, and no object stays: the reaper writes no warning in the new
// hold time, and it deletes the ConfigMap after the hold time.
func TestTemplateDeleteWarningNeedsAnObject(t *testing.T) {
	logs := &syncBuffer{}
	ft := &fakeTemplates{deleting: map[string]time.Time{}}
	e, tp := templateEnv(t, func(c *Config) {
		c.Templates = ft
		c.Logger = slog.New(slog.NewJSONHandler(logs, nil))
	})
	tp.set("tpl-e", policy.Policy{}, policy.StatusDeleting)
	ft.mark("tpl-e", e.clock.Now().Add(-time.Hour))
	ctx := context.Background()
	e.m.Reap(ctx)
	e.clock.Advance(templateHold + time.Second)
	e.m.Reap(ctx)
	if got := ft.removals(); len(got) != 1 {
		t.Errorf("removals = %v, want tpl-e", got)
	}
	const warning = "a user template is in deletion for more than 10 minutes. Sandboxes or volumes of the template stay."
	if r := logRecords(t, logs, warning); len(r) != 0 {
		t.Errorf("warnings with no object: %v", r)
	}
}

// A file policy has the ID of a template in deletion for more than the
// hold time. The administrator then removes the file policy: the hold time
// starts at that run, and the ConfigMap stays until its end
// (docs/specs/06-writable-templates.md, section 7.7).
func TestTemplateHoldStartsAfterTheFilePolicy(t *testing.T) {
	ft := &fakeTemplates{deleting: map[string]time.Time{}}
	e, tp := templateEnv(t, func(c *Config) { c.Templates = ft })
	file := userTemplate(t, "{id: x, name: X, scope: user, storage: {type: ephemeral}}")
	file.UserTemplate = false
	tp.set("tpl-f", file, policy.StatusUsable)
	ft.mark("tpl-f", e.clock.Now())
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		e.m.Reap(ctx)
		e.clock.Advance(templateHold)
	}
	// The file policy goes away.
	tp.set("tpl-f", policy.Policy{}, policy.StatusDeleting)
	e.m.Reap(ctx)
	if got := ft.removals(); len(got) != 0 {
		t.Fatalf("delete in the first run after the change of the file: %v", got)
	}
	e.clock.Advance(templateHold)
	e.m.Reap(ctx)
	if got := ft.removals(); len(got) != 1 {
		t.Errorf("removals = %v, want tpl-f after the hold time", got)
	}
}

// The template cache shows the ConfigMap after its delete, for example with
// a broken watch. Each run calls Remove again, and Remove reports no error
// for a ConfigMap that is gone. The audit record "template deleted" comes
// one time.
func TestTemplateDeletedRecordOneTime(t *testing.T) {
	logs := &syncBuffer{}
	ft := &fakeTemplates{deleting: map[string]time.Time{}, late: true}
	e, tp := templateEnv(t, func(c *Config) {
		c.Templates = ft
		c.Logger = slog.New(slog.NewJSONHandler(logs, nil))
	})
	tp.set("tpl-r", policy.Policy{}, policy.StatusDeleting)
	ft.mark("tpl-r", e.clock.Now())
	ctx := context.Background()
	e.m.Reap(ctx)
	for i := 0; i < 3; i++ {
		e.clock.Advance(templateHold)
		e.m.Reap(ctx)
	}
	if got := ft.removals(); len(got) < 2 {
		t.Fatalf("removals = %v, want a call in each run after the hold time", got)
	}
	if r := logRecords(t, logs, "template deleted"); len(r) != 1 {
		t.Errorf("records template deleted: %v, want 1", r)
	}
}
