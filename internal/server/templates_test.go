package server_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/gorilla/websocket"

	"github.com/coderpunch/warren/internal/auth"
	"github.com/coderpunch/warren/internal/backend"
	"github.com/coderpunch/warren/internal/metrics"
	"github.com/coderpunch/warren/internal/policy"
	"github.com/coderpunch/warren/internal/proxy"
	"github.com/coderpunch/warren/internal/scope"
	"github.com/coderpunch/warren/internal/server"
	"github.com/coderpunch/warren/internal/template"
)

// templatePolicies is a source of policies with user templates, as
// template.Source is (docs/specs/06-writable-templates.md, section 7.3).
// The file policies come first.
type templatePolicies struct {
	file   *policy.Set
	synced atomic.Bool

	mu       sync.Mutex
	statuses map[string]policy.Status
	policies map[string]policy.Policy
}

func (p *templatePolicies) set(id string, pol policy.Policy, status policy.Status) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.policies[id], p.statuses[id] = pol, status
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
	status, ok := p.statuses[id]
	switch {
	case !ok:
		return policy.Policy{}, policy.StatusAbsent
	case status == policy.StatusUsable, status == policy.StatusBlocked, status == policy.StatusHeld:
		return p.policies[id], status
	}
	return policy.Policy{}, status
}

func (p *templatePolicies) Get(id string) (policy.Policy, bool) {
	pol, status := p.Lookup(id)
	return pol, status == policy.StatusUsable || status == policy.StatusBlocked
}

func (p *templatePolicies) Synced() bool { return p.synced.Load() }

// Template IDs of the tests of the user templates.
const (
	tplBlocked  = "tpl-blocked"
	tplHeld     = "tpl-held"
	tplDeleting = "tpl-deleting"
)

// blockedViolation is the text of the violation of the blocked template.
const blockedViolation = "memory_limit: the value must be from 16Mi to 1Gi"

// templateEnv is an environment whose proxy has a blocked, a held, and a
// deleting user template of the user scope. The backend refuses the start
// of the blocked template for alice, and has a sandbox of it for bob.
func templateEnv(t *testing.T) (*env, *templatePolicies, *metrics.Metrics) {
	t.Helper()
	set, err := policy.NewSet([]policy.Policy{{ID: "personal", Name: "Personal", Scope: scope.KindUser}})
	if err != nil {
		t.Fatal(err)
	}
	tp := &templatePolicies{file: set, statuses: map[string]policy.Status{}, policies: map[string]policy.Policy{}}
	tp.synced.Store(true)
	tp.set(tplBlocked, policy.Policy{ID: tplBlocked, Name: "Big", Scope: scope.KindUser, UserTemplate: true, Blocked: blockedViolation}, policy.StatusBlocked)
	tp.set(tplHeld, policy.Policy{ID: tplHeld, UserTemplate: true}, policy.StatusHeld)
	tp.set(tplDeleting, policy.Policy{}, policy.StatusDeleting)
	m := metrics.New("test")
	e := newEnvWith(t, func(o *proxy.Options) {
		o.Policies = tp
		o.Metrics = m
	})
	ref := func(user string) string {
		return scope.Ref{TemplateID: tplBlocked, Kind: scope.KindUser, Value: user}.Name()
	}
	e.resolver.mu.Lock()
	e.resolver.errors = map[string]error{ref("alice"): &backend.RulesError{Violation: blockedViolation}}
	e.resolver.targets[ref("bob")] = e.bob.target()
	e.resolver.mu.Unlock()
	return e, tp, m
}

// templateRequest sends a request of a user to a template.
func templateRequest(e *env, path, user, id string) *http.Response {
	return e.request("GET", path, user, func(r *http.Request) { r.Header.Set("X-Terminal-Template-Id", id) })
}

// templateSocket opens an authenticated WebSocket of a user to a template,
// and returns the close code and text.
func templateSocket(t *testing.T, e *env, user, id string) (int, string) {
	t.Helper()
	conn, _, err := e.dial("/events", user, http.Header{"X-Terminal-Template-Id": {id}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"auth","token":"`+connectionKey+`"}`)); err != nil {
		t.Fatal(err)
	}
	return closeOf(t, conn)
}

// detailOf returns the field detail of an error reply.
func detailOf(t *testing.T, text string) string {
	t.Helper()
	var out struct {
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("reply %q: %v", text, err)
	}
	return out.Detail
}

// A request for a blocked template with no pod gets the status 409, and a
// WebSocket gets the close code 4003. The text does not name the field. The
// audit detail has the field, and the refusal counts with the kind "rules"
// (docs/specs/06-writable-templates.md, section 7.5). A sandbox of a blocked
// template that operates gives a lease.
func TestBlockedTemplateThroughTheProxy(t *testing.T) {
	e, _, m := templateEnv(t)
	resp := templateRequest(e, "/files/cwd", "alice", tplBlocked)
	text := body(t, resp)
	if resp.StatusCode != http.StatusConflict || detailOf(t, text) != template.TextBlocked {
		t.Errorf("request = %d %s, want 409 with the user text", resp.StatusCode, text)
	}
	if strings.Contains(text, "memory_limit") {
		t.Errorf("the user text names the field: %s", text)
	}
	e.waitLog("audit detail", `"detail":"template rules: memory_limit"`)

	code, closeText := templateSocket(t, e, "alice", tplBlocked)
	if code != 4003 || closeText != template.TextBlocked {
		t.Errorf("WebSocket close = %d %q, want 4003 %q", code, closeText, template.TextBlocked)
	}
	if want := `warren_proxy_errors_total{kind="rules"} 2`; !strings.Contains(metricsOf(m), want) {
		t.Errorf("the metrics have no line %q", want)
	}

	if resp := templateRequest(e, "/files/cwd", "bob", tplBlocked); resp.StatusCode != http.StatusOK {
		t.Errorf("request to the sandbox of a blocked template = %d, want 200", resp.StatusCode)
	}
}

// The proxy gives the source of the policy to the backend
// (docs/specs/06-writable-templates.md, section 7.3).
func TestProxyGivesTheSource(t *testing.T) {
	e, _, _ := templateEnv(t)
	templateRequest(e, "/files/cwd", "bob", tplBlocked)
	templateRequest(e, "/files/cwd", "alice", "personal")
	e.resolver.mu.Lock()
	defer e.resolver.mu.Unlock()
	got := map[string]bool{}
	for _, req := range e.resolver.calls {
		got[req.Ref.TemplateID] = req.Ref.UserTemplate
	}
	if len(got) != 2 || !got[tplBlocked] || got["personal"] {
		t.Errorf("UserTemplate of the requests = %v", got)
	}
}

// The states of section 7.3 of the specification in the proxy: a held
// template and a template cache that is not complete give the status 503
// and the close code 1013, with the texts of section 5.6. A template in
// deletion is not found. A file policy answers also before the template
// cache is complete.
func TestTemplateStatesThroughTheProxy(t *testing.T) {
	e, tp, m := templateEnv(t)
	cases := []struct {
		name, id      string
		unknown       bool
		status        int
		retry, detail string
		code          int
	}{
		{"held", tplHeld, false, 503, "30", template.TextHeld, websocket.CloseTryAgainLater},
		{"in deletion", tplDeleting, false, 404, "", template.TextNotFound, 4004},
		{"not known", tplBlocked, true, 503, "5", template.TextNotReady, websocket.CloseTryAgainLater},
		{"not known, other ID", "tpl-new", true, 503, "5", template.TextNotReady, websocket.CloseTryAgainLater},
	}
	for _, c := range cases {
		tp.synced.Store(!c.unknown)
		resp := templateRequest(e, "/files/cwd", "bob", c.id)
		text := body(t, resp)
		if resp.StatusCode != c.status || resp.Header.Get("Retry-After") != c.retry || detailOf(t, text) != c.detail {
			t.Errorf("%s: request = %d, Retry-After %q, %s; want %d, %q, %q", c.name, resp.StatusCode,
				resp.Header.Get("Retry-After"), text, c.status, c.retry, c.detail)
		}
		if code, closeText := templateSocket(t, e, "bob", c.id); code != c.code || closeText != c.detail {
			t.Errorf("%s: WebSocket close = %d %q, want %d %q", c.name, code, closeText, c.code, c.detail)
		}
	}
	// Two requests and two WebSockets for each of the three cases with the
	// status 503.
	if want := `warren_proxy_errors_total{kind="not_ready"} 6`; !strings.Contains(metricsOf(m), want) {
		t.Errorf("the metrics have no line %q:\n%s", want, metricsOf(m))
	}
	// Before the template cache is complete, a file policy answers.
	tp.synced.Store(false)
	if resp := e.request("GET", "/files/cwd", "alice", nil); resp.StatusCode != http.StatusOK {
		t.Errorf("request for a file policy before the template cache is complete = %d, want 200", resp.StatusCode)
	}
}

// The three write calls of the management API with no key, and with a wrong
// key, get the status 401. The request does not get to the API handler, thus
// warren writes nothing (docs/specs/06-writable-templates.md, section 5).
func TestTemplateWritesWithoutKeyAreRefused(t *testing.T) {
	keys, err := auth.NewKeys([]string{connectionKey})
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	apiHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
	})
	logs := &syncBuffer{}
	srv := httptest.NewServer(&server.Server{
		Keys:   keys,
		API:    apiHandler,
		Proxy:  proxy.New(proxy.Options{Keys: keys, Logger: slog.New(slog.NewJSONHandler(io.Discard, nil))}),
		Logger: slog.New(slog.NewJSONHandler(logs, nil)),
	})
	t.Cleanup(srv.Close)
	const id = "0b1c2d3e-4f50-4617-8899-aabbccddeeff"
	body := `{"id":"` + id + `","data":{"name":"New","scope":"user"}}`
	writeCalls := []struct{ method, path string }{
		{"POST", "/api/v1/terminals/templates"},
		{"PATCH", "/api/v1/terminals/templates/" + id},
		{"DELETE", "/api/v1/terminals/templates/" + id},
	}
	for name, header := range map[string]string{
		"no key":    "",
		"wrong key": "Bearer " + strings.Repeat("x", 40),
	} {
		for _, c := range writeCalls {
			req, err := http.NewRequest(c.method, srv.URL+c.path, strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			if header != "" {
				req.Header.Set("Authorization", header)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusUnauthorized {
				t.Errorf("%s: %s %s: status = %d, want 401", name, c.method, c.path, resp.StatusCode)
			}
		}
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("the API handler got %d requests that had no key", n)
	}
	if strings.Contains(logs.String(), `"template created"`) || strings.Contains(logs.String(), `"template delete started"`) {
		t.Errorf("the log has a write record: %s", logs.String())
	}
}
