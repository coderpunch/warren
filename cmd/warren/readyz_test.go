package main

import (
	"context"
	"crypto/sha256"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coderpunch/warren/internal/policy"
)

// readyz calls readyzHandler and returns the status, the body, and the
// content type.
func readyz(draining bool, readiness func() (bool, []string)) (int, string, string) {
	var d atomic.Bool
	d.Store(draining)
	rec := httptest.NewRecorder()
	readyzHandler(&d, readiness).ServeHTTP(rec, httptest.NewRequest("GET", "/readyz", nil))
	return rec.Code, rec.Body.String(), rec.Header().Get("Content-Type")
}

// fixed returns a readiness function with a fixed result.
func fixed(ready bool, lines ...string) func() (bool, []string) {
	return func() (bool, []string) { return ready, lines }
}

// readyzHandler gives the replies of docs/specs/07-kata-microvm.md, section
// 5.2.6. No class with the proof: the status 503 and one line for each
// class. One class with the proof and one without: the status 200, the line
// "ok", and the line of the second class with its name.
func TestReadyzWithTwoClasses(t *testing.T) {
	notComplete := "the test of the network policies is not complete"
	code, body, _ := readyz(false, fixed(false, notComplete, notComplete+" (runtime class kata-sandbox)"))
	if code != http.StatusServiceUnavailable || body != notComplete+"\n"+notComplete+" (runtime class kata-sandbox)\n" {
		t.Errorf("no class with the proof: %d %q", code, body)
	}
	code, body, _ = readyz(false, fixed(true, "ok", "the cluster does not apply network policies (runtime class kata-sandbox)"))
	if code != http.StatusOK || body != "ok\nthe cluster does not apply network policies (runtime class kata-sandbox)\n" {
		t.Errorf("one class with the proof: %d %q", code, body)
	}
}

// With only the class "no value", the replies are the replies of the
// handler before this work, byte for byte, also the content type. This
// includes the condition of the template cache
// (docs/specs/06-writable-templates.md, section 7.6).
func TestReadyzWithOnlyTheClassNoValue(t *testing.T) {
	cases := []struct {
		draining  bool
		readiness func() (bool, []string)
		code      int
		body      string
	}{
		{false, fixed(true, "ok"), 200, "ok\n"},
		{false, nil, 200, "ok\n"},
		{true, fixed(true, "ok"), 503, "warren stops\n"},
		{false, fixed(false, "the test of the network policies is not complete"), 503, "the test of the network policies is not complete\n"},
		{false, fixed(false, "the test of the network policies is not complete: make the test pod: forbidden"), 503,
			"the test of the network policies is not complete: make the test pod: forbidden\n"},
		{false, fixed(false, "the cluster does not apply network policies"), 503, "the cluster does not apply network policies\n"},
		{false, fixed(false, "the cache of the user templates is not ready"), 503, "the cache of the user templates is not ready\n"},
		{false, fixed(false, "the cache of the pods and the volumes is not ready"), 503, "the cache of the pods and the volumes is not ready\n"},
	}
	for _, c := range cases {
		code, body, contentType := readyz(c.draining, c.readiness)
		if code != c.code || body != c.body || contentType != "text/plain; charset=utf-8" {
			t.Errorf("%d %q %q, want %d %q", code, body, contentType, c.code, c.body)
		}
	}
}

// warnUserNamespaceClass writes one record for each policy with the two
// keys, with the policy ID in the field template.
func TestWarnUserNamespaceClass(t *testing.T) {
	set, err := policy.Parse([]byte(`
policies:
  - {id: a, name: A, scope: user, userNamespace: true, runtimeClassName: kata-sandbox}
  - {id: b, name: B, scope: user, userNamespace: true}
  - {id: c, name: C, scope: user, runtimeClassName: kata-sandbox}
`))
	if err != nil {
		t.Fatal(err)
	}
	var out syncBuffer
	warnUserNamespaceClass(slog.New(slog.NewJSONHandler(&out, nil)), set.List())
	list := records(t, strings.NewReader(out.String()), policy.ClassWarningText)
	if len(list) != 1 || list[0]["template"] != "a" || list[0]["level"] != "WARN" {
		t.Errorf("records = %v, want one warning for the policy a", list)
	}
}

// watchPolicies with a file in which two policies have the two keys: the
// log has two records with the text and the policy IDs. A second accepted
// read gives two more. A call of Get gives none. With the user templates
// on, the base policy gives one record with the ID templates.base
// (docs/specs/07-kata-microvm.md, section 5.4).
func TestWatchPoliciesWarnsUserNamespaceClass(t *testing.T) {
	old := reloadInterval
	reloadInterval = 10 * time.Millisecond
	defer func() { reloadInterval = old }()

	const first = "templates: {enabled: true}\npolicies:\n  - {id: a, name: A, scope: user}\n"
	path := filepath.Join(t.TempDir(), "policies.yaml")
	if err := os.WriteFile(path, []byte(first), 0o600); err != nil {
		t.Fatal(err)
	}
	store, source, enabled := startSource(t, first, false, slog.New(slog.DiscardHandler))
	if _, on := source.Rules(); !on {
		t.Fatal("the user templates are off")
	}
	out := &syncBuffer{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		watchPolicies(ctx, path, sha256.Sum256([]byte(first)), store, source, enabled, 30*time.Minute, 0, slog.New(slog.NewJSONHandler(out, nil)))
	}()
	write := func(content, id string) {
		t.Helper()
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, path); err != nil {
			t.Fatal(err)
		}
		waitFor := time.Now().Add(3 * time.Second)
		for time.Now().Before(waitFor) {
			if _, ok := store.Get(id); ok {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("timeout: the policy %s is not in the store", id)
	}
	const second = `templates: {enabled: true, base: {userNamespace: true, runtimeClassName: kata-sandbox}}
policies:
  - {id: a, name: A, scope: user}
  - {id: b, name: B, scope: user, userNamespace: true, runtimeClassName: kata-sandbox}
  - {id: c, name: C, scope: user, userNamespace: true, runtimeClassName: gvisor}
`
	write(second, "b")
	count := func() map[string]int {
		// The records of the read can come after the replace of the set.
		time.Sleep(50 * time.Millisecond)
		ids := map[string]int{}
		for _, r := range records(t, strings.NewReader(out.String()), policy.ClassWarningText) {
			ids[r["template"].(string)]++
		}
		return ids
	}
	if got := count(); len(got) != 3 || got["b"] != 1 || got["c"] != 1 || got["templates.base"] != 1 {
		t.Errorf("records after the first read = %v, want b, c, and templates.base", got)
	}
	// A call of Get writes no record.
	if _, ok := store.Get("b"); !ok {
		t.Fatal("no policy b")
	}
	write(second+"  - {id: d, name: D, scope: user}\n", "d")
	cancel()
	<-done
	if got := count(); got["b"] != 2 || got["c"] != 2 || got["templates.base"] != 2 || len(got) != 3 {
		t.Errorf("records after the second read = %v, want two more", got)
	}
}
