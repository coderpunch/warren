package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/coderpunch/warren/internal/api"
	"github.com/coderpunch/warren/internal/policy"
	"github.com/coderpunch/warren/internal/template"
)

// memoryOf returns the maximum memory of the template rules of a source,
// or "off".
func memoryOf(s *template.Source) string {
	r, on := s.Rules()
	if !on {
		return "off"
	}
	l := r.Limits()
	return l.Memory.String()
}

// startSource parses a policy file and makes the source as run does.
func startSource(t *testing.T, file string, devMode bool, logger *slog.Logger) (*policy.Store, *template.Source, bool) {
	t.Helper()
	set, err := policy.Parse([]byte(file))
	if err != nil {
		t.Fatal(err)
	}
	store := policy.NewStore(set)
	source, enabled := newTemplateSource(set, store, devMode, logger)
	return store, source, enabled
}

// The switch templates.enabled applies only at the start. A new read of
// the file with a different switch writes the error record. The template
// rules stay, and the file policies of the new file apply. With the same
// switch, the new template rules apply
// (docs/specs/06-writable-templates.md, section 4.1).
func TestTemplateSwitchAtANewRead(t *testing.T) {
	old := reloadInterval
	reloadInterval = 10 * time.Millisecond
	defer func() { reloadInterval = old }()

	cases := []struct {
		name               string
		first, second      string
		wantError          bool
		startMem, afterMem string
	}{
		{"on, then off", "templates: {enabled: true, limits: {memory: 4Gi}}\n", "templates: {enabled: false, limits: {memory: 1Gi}}\n", true, "4Gi", "4Gi"},
		{"off, then on", "templates: {enabled: false, limits: {memory: 4Gi}}\n", "templates: {enabled: true, limits: {memory: 1Gi}}\n", true, "off", "off"},
		{"no key, then on", "", "templates: {enabled: true}\n", true, "off", "off"},
		{"on, then on", "templates: {enabled: true, limits: {memory: 4Gi}}\n", "templates: {enabled: true, limits: {memory: 1Gi}}\n", false, "4Gi", "1Gi"},
		{"off, then off", "templates: {limits: {memory: 4Gi}}\n", "", false, "off", "off"},
	}
	for _, c := range cases {
		path := filepath.Join(t.TempDir(), "policies.yaml")
		first := c.first + "policies:\n  - {id: a, name: A, scope: user}\n"
		second := c.second + "policies:\n  - {id: a, name: A, scope: user}\n  - {id: b, name: B, scope: user}\n"
		if err := os.WriteFile(path, []byte(first), 0o600); err != nil {
			t.Fatal(err)
		}
		out := &syncBuffer{}
		logger := slog.New(slog.NewJSONHandler(out, nil))
		store, source, enabled := startSource(t, first, false, logger)
		if got := memoryOf(source); got != c.startMem {
			t.Errorf("%s: rules at the start = %s, want %s", c.name, got, c.startMem)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			watchPolicies(ctx, path, sha256.Sum256([]byte(first)), store, source, enabled, 30*time.Minute, 0, logger)
		}()
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, []byte(second), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, path); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if _, ok := store.Get("b"); ok {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		// Some more reads of the file with no change write no record.
		time.Sleep(10 * reloadInterval)
		cancel()
		<-done
		if _, ok := store.Get("b"); !ok {
			t.Errorf("%s: the file policies of the new file do not apply", c.name)
		}
		if got := memoryOf(source); got != c.afterMem {
			t.Errorf("%s: rules after the read = %s, want %s", c.name, got, c.afterMem)
		}
		list := records(t, strings.NewReader(out.String()), templatesChanged)
		if c.wantError && (len(list) != 1 || list[0]["level"] != "ERROR") {
			t.Errorf("%s: records %v, want one error record", c.name, list)
		}
		if !c.wantError && len(list) != 0 {
			t.Errorf("%s: records %v, want none", c.name, list)
		}
	}
}

// In development mode the function is off. A file with "enabled: true"
// gives one warning at the start, and a new read of the same file gives no
// error record and no rules.
func TestTemplatesInDevelopmentMode(t *testing.T) {
	var out bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&out, nil))
	file := "templates: {enabled: true}\npolicies:\n  - {id: a, name: A, scope: user}\n"
	_, source, enabled := startSource(t, file, true, logger)
	if _, on := source.Rules(); on || !enabled {
		t.Errorf("development mode: rules on = %v, enabled = %v", on, enabled)
	}
	const warning = "templates.enabled is true in the policy file. User templates are not available in development mode."
	if list := records(t, bytes.NewReader(out.Bytes()), warning); len(list) != 1 || list[0]["level"] != "WARN" {
		t.Errorf("records %v, want one warning", list)
	}
	// The handler of run in development mode has no sandbox data. The
	// make call gets the status 403, and a change call for an ID that is
	// not a file policy gets the status 404.
	h := &api.Handler{Policies: source, Templates: source, Logger: slog.New(slog.DiscardHandler)}
	for _, c := range []struct {
		method, path, body string
		status             int
	}{
		{"POST", "/api/v1/terminals/templates", `{"id": "` + conflictID + `", "data": {"name": "x"}}`, 403},
		{"PATCH", "/api/v1/terminals/templates/" + conflictID, `{}`, 404},
		{"DELETE", "/api/v1/terminals/templates/" + conflictID, ``, 404},
		{"PATCH", "/api/v1/terminals/templates/a", `{}`, 403},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(c.method, c.path, strings.NewReader(c.body)))
		if rec.Code != c.status {
			t.Errorf("development mode: %s %s: %d, want %d", c.method, c.path, rec.Code, c.status)
		}
	}
	set, err := policy.Parse([]byte(file))
	if err != nil {
		t.Fatal(err)
	}
	out.Reset()
	applyTemplateRules(set, source, enabled, logger)
	if _, on := source.Rules(); on || out.Len() != 0 {
		t.Errorf("a new read in development mode: rules on = %v, log %s", on, out.String())
	}
	// With the switch off, no warning.
	out.Reset()
	startSource(t, "policies:\n  - {id: a, name: A, scope: user}\n", true, logger)
	if out.Len() != 0 {
		t.Errorf("development mode with the switch off: log %s", out.String())
	}
}

// warnShortLifetime writes its record also for templates.base, with the
// function on. The field "policy" has the value "templates.base". A make
// call and a change call of a template write no such record.
func TestShortLifetimeWarningForTemplateBase(t *testing.T) {
	const file = "templates: {enabled: ENABLED, base: {maxLifetime: 10m, idleTimeout: 30m}}\npolicies:\n  - {id: a, name: A, scope: user}\n"
	for enabled, want := range map[string]int{"true": 1, "false": 0} {
		var out bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&out, nil))
		set, err := policy.Parse([]byte(strings.Replace(file, "ENABLED", enabled, 1)))
		if err != nil {
			t.Fatal(err)
		}
		_, source, _ := startSource(t, strings.Replace(file, "ENABLED", enabled, 1), false, slog.New(slog.DiscardHandler))
		warnShortLifetime(logger, withTemplateBase(set.List(), source), 30*time.Minute, 0)
		list := records(t, bytes.NewReader(out.Bytes()), shortLifetimeText)
		if len(list) != want || (want == 1 && (list[0]["policy"] != "templates.base" || list[0]["maxLifetime"] != "10m0s")) {
			t.Errorf("enabled %s: records %v, want %d for templates.base", enabled, list, want)
		}
	}

	// A make call and a change call, with a logger for all records.
	var out syncBuffer
	logger := slog.New(slog.NewJSONHandler(&out, nil))
	_, source, _ := startSource(t, strings.Replace(file, "ENABLED", "true", 1), false, logger)
	rules, _ := source.Rules()
	store, err := template.NewStore(template.StoreConfig{Client: fake.NewSimpleClientset(), Namespace: "sandboxes", Logger: logger}, rules)
	if err != nil {
		t.Fatal(err)
	}
	source.Templates = store
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store.Run(ctx)
	for deadline := time.Now().Add(5 * time.Second); !store.Synced(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timeout: the template cache is not complete")
		}
	}
	h := &api.Handler{Policies: source, Templates: source, Instances: noObjects{}, Logger: logger}
	for _, c := range []struct{ method, path, body string }{
		{"POST", "/api/v1/terminals/templates", `{"id": "` + conflictID + `", "data": {"name": "x", "scope": "user"}}`},
		{"PATCH", "/api/v1/terminals/templates/" + conflictID, `{"name": "y"}`},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(c.method, c.path, strings.NewReader(c.body)))
		if rec.Code != 200 {
			t.Fatalf("%s %s: %d %s", c.method, c.path, rec.Code, rec.Body)
		}
	}
	if list := records(t, strings.NewReader(out.String()), shortLifetimeText); len(list) != 0 {
		t.Errorf("records after a change of a template: %v, want none", list)
	}
	if list := records(t, strings.NewReader(out.String()), "template changed"); len(list) != 1 {
		t.Errorf("records template changed: %v, want 1", list)
	}
}

// noObjects is the sandbox data of a cluster with no object. The make call
// and the change call use only Synced, TemplateObjects, and ObjectsWithID. A call of a
// different method fails the test with a panic.
type noObjects struct{ instances }

// instances is api.Instances with a name that does not hide its method
// Instances.
type instances = api.Instances

func (noObjects) Synced() bool                           { return true }
func (noObjects) TemplateObjects(string) (int, int, int) { return 0, 0, 0 }
func (noObjects) ObjectsWithID(string) (int, int, int)   { return 0, 0, 0 }

// conflictID is a template ID that a file policy can also have.
const conflictID = "0b0e2f4c-3a59-4c1e-9a3e-1c2d3e4f5a6b"

// A ConfigMap with the ID of a file policy: Lookup gives the file policy,
// and the log has one error record with the ID when the template cache
// becomes complete, and after each new read of the policy file
// (docs/specs/06-writable-templates.md, section 7.1).
func TestConflictRecords(t *testing.T) {
	old := reloadInterval
	reloadInterval = 10 * time.Millisecond
	defer func() { reloadInterval = old }()

	first := "templates: {enabled: true}\npolicies:\n  - {id: " + conflictID + ", name: File, scope: user}\n"
	path := filepath.Join(t.TempDir(), "policies.yaml")
	if err := os.WriteFile(path, []byte(first), 0o600); err != nil {
		t.Fatal(err)
	}
	out := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(out, nil))
	files, source, enabled := startSource(t, first, false, logger)
	rules, _ := source.Rules()
	client := fake.NewSimpleClientset(&corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      template.ObjectName(conflictID),
			Namespace: "sandboxes",
			Labels:    map[string]string{template.LabelManagedBy: template.ManagedByValue, template.LabelKind: template.KindValue},
		},
		Data: map[string]string{template.DataKey: `{"version": 1, "data": {"name": "User", "scope": "user"}}`},
	})
	store, err := template.NewStore(template.StoreConfig{Client: client, Namespace: "sandboxes", Logger: logger}, rules)
	if err != nil {
		t.Fatal(err)
	}
	source.Templates = store
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store.Run(ctx)
	reportConflicts(ctx, source, logger)
	const msg = conflictRecord
	list := records(t, strings.NewReader(out.String()), msg)
	if len(list) != 1 || list[0]["level"] != "ERROR" || list[0]["template"] != conflictID {
		t.Fatalf("records after the cache is complete: %v, want one error record with the ID", list)
	}
	if p, status := source.Lookup(conflictID); status != policy.StatusUsable || p.UserTemplate || p.Name != "File" {
		t.Errorf("Lookup gives %+v, %d, want the file policy", p, status)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		watchPolicies(ctx, path, sha256.Sum256([]byte(first)), files, source, enabled, 30*time.Minute, 0, logger)
	}()
	second := first + "  - {id: b, name: B, scope: user}\n"
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(second), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for len(records(t, strings.NewReader(out.String()), msg)) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if n := len(records(t, strings.NewReader(out.String()), msg)); n != 2 {
		t.Errorf("%d records after a new read of the file, want 2", n)
	}
}

// With the user templates on and --max-volumes at 0, the start writes the
// warning. With a limit, or with the function off, it writes none
// (docs/specs/06-writable-templates.md, section 7.4).
func TestWarnMaxVolumes(t *testing.T) {
	cases := []struct {
		templates  bool
		maxVolumes int
		want       int
	}{
		{true, 0, 1},
		{true, 50, 0},
		{false, 0, 0},
	}
	for _, c := range cases {
		var out bytes.Buffer
		warnMaxVolumes(slog.New(slog.NewJSONHandler(&out, nil)), c.templates, c.maxVolumes)
		if n := strings.Count(out.String(), "Set --max-volumes"); n != c.want {
			t.Errorf("templates %v, --max-volumes %d: warnings = %d, want %d", c.templates, c.maxVolumes, n, c.want)
		}
		if c.want == 1 && !strings.Contains(out.String(), `"level":"WARN"`) {
			t.Errorf("the record does not have the level warning: %s", out.String())
		}
	}
}
