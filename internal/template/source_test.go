package template

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coderpunch/warren/internal/policy"
	"github.com/coderpunch/warren/internal/scope"
)

// Source.Rules returns false before the first SetRules. After SetRules, it
// returns the new rules.
func TestSourceRules(t *testing.T) {
	set, err := policy.Parse([]byte("policies:\n  - {id: a, name: A, scope: user}\n"))
	if err != nil {
		t.Fatal(err)
	}
	s := &Source{File: policy.NewStore(set)}
	if _, on := s.Rules(); on {
		t.Error("Rules gave true before SetRules")
	}
	s.SetRules(rulesOf(t, "templates: {enabled: true, limits: {memory: 4Gi}}\n"))
	r, on := s.Rules()
	if l := r.Limits(); !on || l.Memory.String() != "4Gi" {
		t.Errorf("Rules = %v, %v", l, on)
	}
	s.SetRules(rulesOf(t, "templates: {enabled: true, limits: {memory: 1Gi}}\n"))
	r, _ = s.Rules()
	if l := r.Limits(); l.Memory.String() != "1Gi" {
		t.Errorf("Rules gave the memory limit %s, want the new value 1Gi", l.Memory.String())
	}
}

// Run with -race: readers and a writer of the rules at the same time.
func TestSourceRulesAtTheSameTime(t *testing.T) {
	s := &Source{}
	r := rulesOf(t, testRules)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			s.SetRules(r)
		}()
		go func() {
			defer wg.Done()
			if r, on := s.Rules(); on {
				l := r.Limits()
				_ = l.Memory.String()
				_, _ = r.Policy(testID, valid())
			}
		}()
	}
	wg.Wait()
}

// conflictID is the ID of a file policy and of a ConfigMap. A file policy
// ID can have the form of a UUID.
const conflictID = "5b0e2f4c-3a59-4c1e-9a3e-1c2d3e4f5a6b"

// sourceEnv is a source with the file policies "a" and conflictID, and a
// store with a usable, a blocked, a held, and a deleting template, and a
// ConfigMap with the ID conflictID.
func sourceEnv(t *testing.T) (*Source, *storeEnv) {
	t.Helper()
	set, err := policy.Parse([]byte("policies:\n  - {id: a, name: A, scope: user}\n  - {id: " + conflictID + ", name: File, scope: chat}\n"))
	if err != nil {
		t.Fatal(err)
	}
	blocked := valid()
	blocked.MemoryLimit = text("8Gi")
	deleting := configMap(idDeleting, content(t, valid()))
	deleting.Annotations = map[string]string{AnnotationDeleting: "2026-01-01T00:00:00Z"}
	e := newStoreEnv(t, rulesOf(t, testRules),
		configMap(testID, content(t, valid())),
		configMap(idBlocked, content(t, blocked)),
		configMap(idHeld, `{"version": 2}`),
		deleting,
		configMap(conflictID, content(t, valid())))
	return &Source{File: policy.NewStore(set), Templates: e.store}, e
}

// Source.Lookup gives each status of section 7.3. A file policy has
// priority. Before the template cache is complete, the status of an ID that
// is not a file policy is "not known".
func TestSourceLookup(t *testing.T) {
	s, e := sourceEnv(t)
	if s.Synced() {
		t.Error("Synced is true before the cache is complete")
	}
	if p, status := s.Lookup("a"); status != policy.StatusUsable || p.ID != "a" {
		t.Errorf("file policy before the cache is complete: %v, %d", p.ID, status)
	}
	if _, status := s.Lookup(testID); status != policy.StatusUnknown {
		t.Errorf("user template before the cache is complete: status %d, want not known", status)
	}
	if _, ok := s.Get(testID); ok {
		t.Error("Get gives true for an ID that is not known")
	}
	e.run(e.store)
	if !s.Synced() {
		t.Error("Synced is false after the cache is complete")
	}

	cases := []struct {
		id     string
		status policy.Status
		get    bool
	}{
		{"a", policy.StatusUsable, true},
		{testID, policy.StatusUsable, true},
		{idBlocked, policy.StatusBlocked, true},
		{idHeld, policy.StatusHeld, false},
		{idDeleting, policy.StatusDeleting, false},
		{idOther, policy.StatusAbsent, false},
		{conflictID, policy.StatusUsable, true},
	}
	for _, c := range cases {
		p, status := s.Lookup(c.id)
		if status != c.status {
			t.Errorf("%s: status %d, want %d", c.id, status, c.status)
		}
		if _, ok := s.Get(c.id); ok != c.get {
			t.Errorf("%s: Get gives %v, want %v", c.id, ok, c.get)
		}
		switch c.status {
		case policy.StatusDeleting, policy.StatusAbsent:
			if p.ID != "" {
				t.Errorf("%s: the policy is not the zero value: %+v", c.id, p)
			}
		default:
			if p.ID != c.id {
				t.Errorf("%s: the policy has the ID %q", c.id, p.ID)
			}
		}
	}
	if p, _ := s.Lookup(conflictID); p.UserTemplate || p.Name != "File" {
		t.Errorf("the ID of a file policy and a ConfigMap gives %+v, want the file policy", p)
	}
	if p, _ := s.Lookup(idBlocked); !strings.HasPrefix(p.Blocked, "memory_limit: ") {
		t.Errorf("blocked template: Blocked %q", p.Blocked)
	}
	if p, _ := s.Lookup(idHeld); p.Scope != "" || p.IdleTimeout == nil || *p.IdleTimeout != 30*time.Minute {
		t.Errorf("held template: %+v, want the policy of Rules.Base", p)
	}

	var ids []string
	for _, p := range s.List() {
		ids = append(ids, p.ID)
	}
	want := []string{testID, idBlocked, conflictID, "a"}
	if !slices.Equal(ids, want) {
		t.Errorf("List gives %v, want %v", ids, want)
	}
	if got := s.Conflicts(); !slices.Equal(got, []string{conflictID}) {
		t.Errorf("Conflicts = %v, want [%s]", got, conflictID)
	}
	if n := len(s.Entries()); n != 5 {
		t.Errorf("Entries has %d entries, want 5: each status counts", n)
	}
	if entry, ok := s.Entry(idHeld); !ok || entry.Status != policy.StatusHeld {
		t.Errorf("Entry of a held template = %+v, %v", entry, ok)
	}

	// ChangedAt gives the time of the file only.
	if !s.ChangedAt().IsZero() {
		t.Errorf("ChangedAt = %v before a change of the file", s.ChangedAt())
	}
	if _, err := s.Create(context.Background(), idOther, valid()); err != nil {
		t.Fatal(err)
	}
	if !s.ChangedAt().IsZero() {
		t.Error("a write of a user template changed ChangedAt")
	}
	set, _ := policy.Parse([]byte("policies:\n  - {id: b, name: B, scope: user}\n"))
	s.File.Replace(set)
	if s.ChangedAt().IsZero() || !s.ChangedAt().Equal(s.File.ChangedAt()) {
		t.Error("ChangedAt is not the time of the file")
	}
}

// With the function off, only the statuses usable and absent occur. The
// read methods find no entry, and the write methods return an error.
// SetRules gives no error.
func TestSourceFunctionOff(t *testing.T) {
	set, err := policy.Parse([]byte("policies:\n  - {id: a, name: A, scope: user}\n"))
	if err != nil {
		t.Fatal(err)
	}
	s := &Source{File: policy.NewStore(set)}
	if !s.Synced() {
		t.Error("Synced is false with the function off")
	}
	if _, status := s.Lookup("a"); status != policy.StatusUsable {
		t.Errorf("file policy: status %d", status)
	}
	if _, status := s.Lookup(testID); status != policy.StatusAbsent {
		t.Errorf("other ID: status %d, want absent", status)
	}
	s.SetRules(rulesOf(t, testRules))
	if len(s.Entries()) != 0 || len(s.Conflicts()) != 0 || len(s.List()) != 1 {
		t.Error("the source with no store has entries")
	}
	if _, ok := s.Entry(testID); ok {
		t.Error("Entry found an entry with no store")
	}
	ctx := context.Background()
	if _, err := s.Create(ctx, testID, valid()); err == nil {
		t.Error("Create gave no error with no store")
	}
	if _, err := s.Update(ctx, testID, "1", valid()); err == nil {
		t.Error("Update gave no error with no store")
	}
	if err := s.MarkDeleting(ctx, testID); err == nil {
		t.Error("MarkDeleting gave no error with no store")
	}
}

// Source.SetRules gives the new rules to the store, which makes each entry
// again.
func TestSourceSetRulesRebuildsTheStore(t *testing.T) {
	s, e := sourceEnv(t)
	s.SetRules(rulesOf(t, testRules))
	e.run(e.store)
	if _, status := s.Lookup(testID); status != policy.StatusUsable {
		t.Fatalf("status %d, want usable", status)
	}
	s.SetRules(rulesOf(t, "templates: {enabled: true, scopes: [chat]}\n"))
	if p, status := s.Lookup(testID); status != policy.StatusBlocked || !strings.HasPrefix(p.Blocked, "scope: ") {
		t.Errorf("after the new rules: status %d, Blocked %q, want blocked by the scope", status, p.Blocked)
	}
	if r, _ := s.Rules(); !slices.Equal(r.Scopes(), []scope.Kind{scope.KindChat}) {
		t.Errorf("Rules gives the scopes %v", r.Scopes())
	}
}

// classFile has a class in defaults and a different class in each file
// policy (docs/specs/07-kata-microvm.md, section 5.2.1).
const classFile = `
defaults:
  runtimeClassName: kata-sandbox
templates:
  enabled: true
%s
policies:
  - {id: a, name: A, scope: user, runtimeClassName: runc}
  - {id: b, name: B, scope: user, runtimeClassName: gvisor}
`

// sourceWith makes a source of a policy file. With on, the user templates
// are on.
func sourceWith(t *testing.T, file string, on bool) *Source {
	t.Helper()
	set, err := policy.Parse([]byte(file))
	if err != nil {
		t.Fatal(err)
	}
	s := &Source{File: policy.NewStore(set)}
	if on {
		s.SetRules(NewRules(set.TemplateRules()))
	}
	return s
}

// With the function on, RuntimeClasses has the class of the base policy,
// also with no user template: the class of defaults, or the class of
// templates.base.
func TestSourceRuntimeClassesWithTheFunctionOn(t *testing.T) {
	s := sourceWith(t, strings.Replace(classFile, "%s\n", "", 1), true)
	if got, want := s.RuntimeClasses(), []string{"gvisor", "kata-sandbox", "runc"}; !slices.Equal(got, want) {
		t.Errorf("RuntimeClasses = %q, want %q", got, want)
	}
	base, ok := s.Base()
	if !ok || base.ID != BaseID || base.RuntimeClassName != "kata-sandbox" {
		t.Errorf("Base = %q, %q, %v", base.ID, base.RuntimeClassName, ok)
	}
	s = sourceWith(t, strings.Replace(classFile, "%s", "  base: {runtimeClassName: kata-other}", 1), true)
	if got, want := s.RuntimeClasses(), []string{"gvisor", "kata-other", "runc"}; !slices.Equal(got, want) {
		t.Errorf("RuntimeClasses with a class in templates.base = %q, want %q", got, want)
	}
}

// With the function off, RuntimeClasses has only the classes of the file
// policies, and Base returns false.
func TestSourceRuntimeClassesWithTheFunctionOff(t *testing.T) {
	s := sourceWith(t, strings.Replace(classFile, "%s\n", "", 1), false)
	if got, want := s.RuntimeClasses(), []string{"gvisor", "runc"}; !slices.Equal(got, want) {
		t.Errorf("RuntimeClasses = %q, want %q", got, want)
	}
	if _, ok := s.Base(); ok {
		t.Error("Base gave true with the function off")
	}
}
