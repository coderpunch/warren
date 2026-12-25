package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/coderpunch/warren/internal/policy"
	"github.com/coderpunch/warren/internal/template"
)

// Template IDs in the form of a UUID.
const (
	idUsable   = "0b0e2f4c-3a59-4c1e-9a3e-1c2d3e4f5a6b"
	idBlocked  = "1b0e2f4c-3a59-4c1e-9a3e-1c2d3e4f5a6b"
	idHeld     = "2b0e2f4c-3a59-4c1e-9a3e-1c2d3e4f5a6b"
	idDeleting = "3b0e2f4c-3a59-4c1e-9a3e-1c2d3e4f5a6b"
	idUnknown  = "4b0e2f4c-3a59-4c1e-9a3e-1c2d3e4f5a6b"
)

// readRules are template rules with variables and times in the defaults
// and in templates.base.
const readRules = `
defaults:
  env: {GREETING: hello}
  resources: {limits: {memory: 1Gi}}
templates:
  enabled: true
  limits: {cpu: 2, memory: 4Gi, storage: 10Gi}
  base:
    idleTimeout: 30m
    maxLifetime: 8h
    env: {TEAM: blue}
`

// storedTemplate is the ConfigMap of a user template with a content of the
// key template.json.
func storedTemplate(id, content string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      template.ObjectName(id),
			Namespace: "sandboxes",
			Labels:    map[string]string{template.LabelManagedBy: template.ManagedByValue, template.LabelKind: template.KindValue},
			UID:       types.UID("uid-" + id),
		},
		Data: map[string]string{template.DataKey: content},
	}
}

// templateSource is a source with the file policy "personal" and a
// template cache on the simulated cluster of client-go, with a usable, a
// blocked, a held, and a deleting template. The cache does not run: call
// the result run.
func templateSource(t *testing.T) (source *template.Source, client *fake.Clientset, run func()) {
	t.Helper()
	set, err := policy.Parse([]byte(readRules + "policies:\n  - {id: personal, name: Personal, scope: user}\n"))
	if err != nil {
		t.Fatal(err)
	}
	rules := template.NewRules(set.TemplateRules())
	deleting := storedTemplate(idDeleting, `{"version": 1, "data": {"name": "Gone"}}`)
	deleting.Annotations = map[string]string{template.AnnotationDeleting: "2026-01-01T00:00:00Z"}
	client = fake.NewSimpleClientset(
		storedTemplate(idUsable, `{"version": 1, "data": {"name": "Mine", "scope": "user", "image": null, "cpu_limit": "0.50",
			"memory_limit": null, "storage": "2Gi", "network_profile": "none", "env": {"MY_VAR": "x"}}}`),
		storedTemplate(idBlocked, `{"version": 1, "data": {"name": "Big", "scope": null, "memory_limit": "8Gi"}}`),
		storedTemplate(idHeld, `{"version": 2, "data": {"name": "Future"}}`),
		deleting,
	)
	store, err := template.NewStore(template.StoreConfig{Client: client, Namespace: "sandboxes", Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}, rules)
	if err != nil {
		t.Fatal(err)
	}
	source = &template.Source{File: policy.NewStore(set), Templates: store}
	source.SetRules(rules)
	run = func() {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		store.Run(ctx)
		deadline := time.Now().Add(5 * time.Second)
		for !source.Synced() {
			if time.Now().After(deadline) {
				t.Fatal("the template cache did not become complete")
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	return source, client, run
}

func sourceHandler(source *template.Source) *Handler {
	return &Handler{Policies: source, Templates: source, Instances: &fakeInstances{ready: true, status: "running"},
		DefaultImage: "registry.example/default:1", IdleTimeout: 10 * time.Minute, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

// rawItems decodes a template list with the raw fields of data.
func rawItems(t *testing.T, body []byte) map[string]map[string]json.RawMessage {
	t.Helper()
	var list []struct {
		ID   string                     `json:"id"`
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatalf("template list %s: %v", body, err)
	}
	out := map[string]map[string]json.RawMessage{}
	var ids []string
	for _, item := range list {
		out[item.ID] = item.Data
		ids = append(ids, item.ID)
	}
	if want := []string{idUsable, idBlocked, "personal"}; strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Errorf("the list has the IDs %v, want %v in the order of the IDs", ids, want)
	}
	return out
}

// The read calls of section 5.5. The list has the file policies, the
// usable templates, and the blocked templates. A user template shows the
// data that the user set, with the two output fields, and no variable and
// no limit of the defaults or of templates.base.
func TestReadUserTemplates(t *testing.T) {
	source, _, run := templateSource(t)
	run()
	h := sourceHandler(source)

	rec, _ := do(h, "GET", "/api/v1/terminals/templates", "")
	if rec.Code != 200 {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	items := rawItems(t, rec.Body.Bytes())
	want := map[string]string{
		"name": `"Mine"`, "scope": `"user"`, "image": "null", "cpu_limit": `"0.50"`, "memory_limit": "null",
		"storage": `"2Gi"`, "network_profile": `"none"`, "env": `{"MY_VAR":"x"}`,
		"idle_timeout_minutes": "30", "max_lifetime_minutes": "480",
	}
	usable := items[idUsable]
	for field, value := range want {
		if got := compact(usable[field]); got != value {
			t.Errorf("usable template: %s is %s, want %s", field, got, value)
		}
	}
	if len(usable) != len(want) {
		t.Errorf("usable template: fields %v, want %d fields", usable, len(want))
	}
	if blocked := items[idBlocked]; compact(blocked["memory_limit"]) != `"8Gi"` || compact(blocked["scope"]) != "null" || compact(blocked["env"]) != "null" {
		t.Errorf("blocked template: %v", blocked)
	}
	for _, id := range []string{idUsable, idBlocked} {
		raw, _ := json.Marshal(items[id])
		if strings.Contains(string(raw), "GREETING") || strings.Contains(string(raw), "TEAM") || strings.Contains(string(raw), "1Gi") {
			t.Errorf("%s has a variable or a limit of the defaults or of templates.base: %s", id, raw)
		}
	}
	if personal := items["personal"]; compact(personal["env"]) != "null" || compact(personal["memory_limit"]) != `"1Gi"` {
		t.Errorf("file policy: %v", personal)
	}

	// The read of one template (the table of section 5.5).
	for _, c := range []struct {
		id     string
		status int
		retry  string
		detail string
	}{
		{"personal", 200, "", ""},
		{idUsable, 200, "", ""},
		{idBlocked, 200, "", ""},
		{idHeld, 503, "30", template.TextHeld},
		{idDeleting, 404, "", template.TextNotFound},
		{idUnknown, 404, "", template.TextNotFound},
	} {
		rec, body := do(h, "GET", "/api/v1/terminals/templates/"+c.id, "")
		if rec.Code != c.status || rec.Header().Get("Retry-After") != c.retry || (c.detail != "" && body["detail"] != c.detail) {
			t.Errorf("read %s: %d, Retry-After %q, %s; want %d, %q, %q", c.id, rec.Code, rec.Header().Get("Retry-After"), rec.Body, c.status, c.retry, c.detail)
		}
	}
	rec, _ = do(h, "GET", "/api/v1/terminals/templates/"+idUsable, "")
	var one struct {
		ID   string                     `json:"id"`
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &one); err != nil || one.ID != idUsable || compact(one.Data["cpu_limit"]) != `"0.50"` || compact(one.Data["idle_timeout_minutes"]) != "30" {
		t.Errorf("read of the usable template: %s", rec.Body)
	}
}

// The instance calls for each status of section 7.3.
func TestInstanceCallsOfUserTemplates(t *testing.T) {
	source, _, run := templateSource(t)
	run()
	h := sourceHandler(source)
	for _, c := range []struct {
		id     string
		status int
		retry  string
	}{
		{idUsable, 200, ""},
		{idBlocked, 200, ""},
		{idHeld, 503, "30"},
		{idDeleting, 404, ""},
		{idUnknown, 404, ""},
	} {
		rec, _ := do(h, "GET", "/api/v1/terminals/templates/"+c.id+"/instances", "")
		if rec.Code != c.status || rec.Header().Get("Retry-After") != c.retry {
			t.Errorf("instances of %s: %d, Retry-After %q; want %d, %q", c.id, rec.Code, rec.Header().Get("Retry-After"), c.status, c.retry)
		}
	}
	inst := h.Instances.(*fakeInstances)
	rec, _ := do(h, "POST", "/api/v1/terminals/templates/"+idHeld+"/stop", `{"user_id": "alice"}`)
	if rec.Code != 503 || len(inst.calls) != 0 {
		t.Errorf("stop of a held template: %d, calls %v", rec.Code, inst.calls)
	}
}

// The change call and the delete call: a file policy is read-only. The
// conditions of the tables of sections 5.3 and 5.4 up to the state of the
// template apply. write_test.go has the other rows.
func TestWritesOfUserTemplates(t *testing.T) {
	source, _, run := templateSource(t)
	run()
	h := sourceHandler(source)
	for _, c := range []struct {
		method, id string
		status     int
		retry      string
	}{
		{"PATCH", "personal", 403, ""},
		{"DELETE", "personal", 403, ""},
		{"PATCH", idUnknown, 404, ""},
		{"DELETE", idUnknown, 404, ""},
		{"PATCH", idDeleting, 404, ""},
		{"PATCH", idHeld, 503, "30"},
		{"PATCH", idUsable, 200, ""},
		{"DELETE", idHeld, 200, ""},
	} {
		rec, _ := do(h, c.method, "/api/v1/terminals/templates/"+c.id, "{}")
		if rec.Code != c.status || rec.Header().Get("Retry-After") != c.retry {
			t.Errorf("%s %s: %d, Retry-After %q; want %d, %q", c.method, c.id, rec.Code, rec.Header().Get("Retry-After"), c.status, c.retry)
		}
	}
	// The pod cache or the volume cache is not complete.
	h.Instances.(*fakeInstances).ready = false
	if rec, _ := do(h, "PATCH", "/api/v1/terminals/templates/"+idUsable, "{}"); rec.Code != 503 || rec.Header().Get("Retry-After") != "5" {
		t.Errorf("PATCH with the pod cache not complete: %d", rec.Code)
	}
	if rec, _ := do(h, "PATCH", "/api/v1/terminals/templates/personal", "{}"); rec.Code != 403 {
		t.Errorf("PATCH of a file policy with the pod cache not complete: %d, want 403", rec.Code)
	}
}

// Before the template cache is complete: the template list, a read of an
// unknown ID, the instance calls, and each write call get the status 503.
// The read of a file policy gets the status 200.
func TestReadsBeforeTheCacheIsComplete(t *testing.T) {
	source, _, _ := templateSource(t)
	h := sourceHandler(source)
	for _, c := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/api/v1/terminals/templates", 503},
		{"GET", "/api/v1/terminals/templates/personal", 200},
		{"GET", "/api/v1/terminals/templates/" + idUsable, 503},
		{"GET", "/api/v1/terminals/templates/" + idUsable + "/instances", 503},
		{"POST", "/api/v1/terminals/templates/" + idUsable + "/start", 503},
		{"PATCH", "/api/v1/terminals/templates/" + idUsable, 503},
		{"DELETE", "/api/v1/terminals/templates/" + idUsable, 503},
		{"PATCH", "/api/v1/terminals/templates/personal", 403},
	} {
		rec, body := do(h, c.method, c.path, `{"user_id": "alice"}`)
		if rec.Code != c.status {
			t.Errorf("%s %s: %d %s, want %d", c.method, c.path, rec.Code, rec.Body, c.status)
		}
		if c.status == 503 && (rec.Header().Get("Retry-After") != "5" || body["detail"] != template.TextNotReady) {
			t.Errorf("%s %s: Retry-After %q, detail %v", c.method, c.path, rec.Header().Get("Retry-After"), body["detail"])
		}
	}
	if calls := h.Instances.(*fakeInstances).calls; len(calls) != 0 {
		t.Errorf("calls of the backend: %v", calls)
	}
}

// With the function off, the change call and the delete call get the
// status 403 for a file policy, and 404 for each other ID. The read calls
// show only the file policies. A wrong method gets the replies of the
// read-only templates: 404 for an unknown ID, and 405 with "Allow: GET" for
// a file policy and for the list. The calls write no log record (R1).
func TestWritesWithTheFunctionOff(t *testing.T) {
	set, err := policy.Parse([]byte("policies:\n  - {id: personal, name: Personal, scope: user}\n"))
	if err != nil {
		t.Fatal(err)
	}
	store := policy.NewStore(set)
	for name, templates := range map[string]Templates{
		"nil field":          nil,
		"source of no rules": &template.Source{File: store},
	} {
		logs := &bytes.Buffer{}
		h := &Handler{Policies: store, Templates: templates, Instances: &fakeInstances{ready: true}, Logger: slog.New(slog.NewTextHandler(logs, nil))}
		for _, c := range []struct {
			method, path string
			status       int
			allow        string
		}{
			{"PATCH", "/api/v1/terminals/templates/personal", 403, ""},
			{"DELETE", "/api/v1/terminals/templates/personal", 403, ""},
			{"PATCH", "/api/v1/terminals/templates/" + idUsable, 404, ""},
			{"DELETE", "/api/v1/terminals/templates/" + idUsable, 404, ""},
			{"POST", "/api/v1/terminals/templates", 403, ""},
			{"GET", "/api/v1/terminals/templates/" + idUsable, 404, ""},
			{"PUT", "/api/v1/terminals/templates/" + idUsable, 404, ""},
			{"PUT", "/api/v1/terminals/templates/personal", 405, "GET"},
			{"PUT", "/api/v1/terminals/templates", 405, "GET"},
		} {
			rec, body := do(h, c.method, c.path, "{}")
			if rec.Code != c.status || rec.Header().Get("Allow") != c.allow {
				t.Errorf("%s: %s %s: %d, Allow %q; want %d, %q", name, c.method, c.path, rec.Code, rec.Header().Get("Allow"), c.status, c.allow)
			}
			if c.status == 404 && body["detail"] != template.TextNotFound {
				t.Errorf("%s: %s %s: detail %v", name, c.method, c.path, body["detail"])
			}
		}
		if logs.Len() != 0 {
			t.Errorf("%s: log records with the function off:\n%s", name, logs)
		}
	}
}

// After the template cache is complete, the read calls send no request to
// Kubernetes (R8).
func TestReadCallsSendNoRequest(t *testing.T) {
	source, client, run := templateSource(t)
	run()
	var requests atomic.Int32
	client.PrependReactor("*", "*", func(k8stesting.Action) (bool, runtime.Object, error) {
		requests.Add(1)
		return true, nil, errors.New("no request is permitted")
	})
	h := sourceHandler(source)
	for _, path := range []string{"/api/v1/terminals/templates", "/api/v1/terminals/templates/" + idUsable, "/api/v1/terminals/templates/" + idHeld, "/api/v1/terminals/status"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	}
	if n := requests.Load(); n != 0 {
		t.Errorf("the read calls sent %d requests", n)
	}
}
