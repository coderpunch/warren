package api

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/coderpunch/warren/internal/policy"
	"github.com/coderpunch/warren/internal/template"
)

// rulesSource is a source of template rules from a policy file.
func rulesSource(t *testing.T, file string) *template.Source {
	t.Helper()
	set, err := policy.Parse([]byte(file + "policies:\n  - {id: personal, name: Personal, scope: user}\n"))
	if err != nil {
		t.Fatal(err)
	}
	s := &template.Source{File: policy.NewStore(set)}
	s.SetRules(template.NewRules(set.TemplateRules()))
	return s
}

// statusOf returns the raw fields of the reply of the status call.
func statusOf(t *testing.T, h *Handler) map[string]json.RawMessage {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/terminals/status", nil))
	var out map[string]json.RawMessage
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		t.Fatalf("status call: %d %s", rec.Code, rec.Body)
	}
	return out
}

// compact removes the white space of a JSON value.
func compact(raw json.RawMessage) string {
	var b bytes.Buffer
	if err := json.Compact(&b, raw); err != nil {
		return string(raw)
	}
	return b.String()
}

// With the function on, the status call gives the limits of the template
// rules (docs/specs/06-writable-templates.md, section 5.1). max_cpu is a
// JSON number.
func TestStatusWithTemplateRules(t *testing.T) {
	h := newHandler(t, &fakeInstances{ready: true})
	h.Templates = rulesSource(t, `
templates:
  enabled: true
  limits: {cpu: 0.5, memory: 4Gi, storage: 10Gi}
  allowedImages: ["ghcr.io/open-webui/open-terminal:0.18.1-openshift", "registry.example/terminals/*"]
  networkProfiles:
    internet: {}
    none: {egress: none}
    databases: {egress: none, allow: [{cidr: 10.0.0.0/8}]}
`)
	out := statusOf(t, h)
	want := map[string]string{
		"allowed_images":   `"ghcr.io/open-webui/open-terminal:0.18.1-openshift,registry.example/terminals/*"`,
		"max_cpu":          `0.5`,
		"max_memory":       `"4Gi"`,
		"max_storage":      `"10Gi"`,
		"network_profiles": `["databases","internet","none"]`,
	}
	if len(out) != len(want) {
		t.Errorf("fields = %v", out)
	}
	for key, w := range want {
		if got := compact(out[key]); got != w {
			t.Errorf("%s = %s, want %s", key, got, w)
		}
	}

	// The defaults of the key: an empty list of patterns gives the empty
	// string, and the list of the profiles does not have "custom".
	h.Templates = rulesSource(t, "templates: {enabled: true}\n")
	out = statusOf(t, h)
	want = map[string]string{
		"allowed_images":   `""`,
		"max_cpu":          `2`,
		"max_memory":       `"2Gi"`,
		"max_storage":      `"1Gi"`,
		"network_profiles": `["internet","none"]`,
	}
	for key, w := range want {
		if got := compact(out[key]); got != w {
			t.Errorf("defaults: %s = %s, want %s", key, got, w)
		}
	}
}

// With the function off, the reply is the reply of the code before the user
// templates: with a nil field Templates, and with a source that has no
// rules.
func TestStatusWithTheFunctionOff(t *testing.T) {
	const before = `{"allowed_images":"","max_cpu":null,"max_memory":null,"max_storage":null,"network_profiles":["internet","none","custom"]}`
	h := newHandler(t, &fakeInstances{ready: true})
	set, _ := policy.Parse([]byte("policies:\n  - {id: personal, name: Personal, scope: user}\n"))
	for name, templates := range map[string]Templates{
		"nil field":        nil,
		"source, no rules": &template.Source{File: policy.NewStore(set)},
	} {
		h.Templates = templates
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/terminals/status", nil))
		if got := compact(rec.Body.Bytes()); rec.Code != 200 || got != before {
			t.Errorf("%s: %d %s, want %s", name, rec.Code, got, before)
		}
	}
}

// The status call and the make call use the rules of this time: after
// SetRules with a smaller limits.memory, the reply has the new value, and a
// make call above it gets the status 422. With a nil field Templates, the
// make call gets the status 403.
func TestStatusAfterNewRules(t *testing.T) {
	h := newHandler(t, &fakeInstances{ready: true})
	source := rulesSource(t, "templates: {enabled: true, limits: {memory: 4Gi}}\n")
	h.Templates = source
	if got := compact(statusOf(t, h)["max_memory"]); got != `"4Gi"` {
		t.Errorf("max_memory = %s", got)
	}
	smaller, _ := rulesSource(t, "templates: {enabled: true, limits: {memory: 1Gi}}\n").Rules()
	source.SetRules(smaller)
	if got := compact(statusOf(t, h)["max_memory"]); got != `"1Gi"` {
		t.Errorf("max_memory after SetRules = %s, want \"1Gi\"", got)
	}
	const call = `{"id":"0b0e2f4c-3a59-4c1e-9a3e-1c2d3e4f5a6b","data":{"name":"x","memory_limit":"2Gi"}}`
	rec, out := do(h, "POST", "/api/v1/terminals/templates", call)
	if want := "memory_limit: the value must be from 16Mi to 1Gi"; rec.Code != 422 || out["detail"] != want {
		t.Errorf("make call after SetRules: %d %s, want 422 %q", rec.Code, rec.Body, want)
	}
	h.Templates = nil
	if rec, _ := do(h, "POST", "/api/v1/terminals/templates", call); rec.Code != 403 {
		t.Errorf("make call with a nil field Templates: status %d, want 403", rec.Code)
	}
}
