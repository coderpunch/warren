package template

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coderpunch/warren/internal/policy"
)

// Source gives the file policies and the user templates. It also holds the
// template rules of this time, with a lock.
//
// Source is the one holder of the template rules in use. The rules of
// policy.Set are not always in use: warren keeps its rules when the switch
// "enabled" of a new file is different (docs/specs/06-writable-templates.md,
// section 4.1).
//
// A file policy always has priority: a user template can never replace it.
// Set the fields before the first call of a method.
type Source struct {
	File *policy.Store
	// Templates is the template cache. It is nil with the function off.
	Templates *Store

	mu    sync.RWMutex
	rules *Rules
}

// errOff means that the user templates are off.
var errOff = errors.New("template: the user templates are off")

// Rules returns the template rules of this time. It returns false before
// the first call of SetRules. Warren calls SetRules only with the function
// on, thus false means that the function is off.
func (s *Source) Rules() (Rules, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.rules == nil {
		return Rules{}, false
	}
	return *s.rules, true
}

// SetRules keeps new template rules. Then it gives them to the template
// cache, which makes each entry again.
func (s *Source) SetRules(r Rules) {
	// The lock stays until the store has the rules: with two calls at the
	// same time, the source and the store keep the same rules. The store
	// never calls the source, thus the sequence of the locks is fixed.
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rules = &r
	if s.Templates != nil {
		s.Templates.SetRules(r)
	}
}

// Lookup returns the policy of a template ID and its status
// (docs/specs/06-writable-templates.md, section 7.3). It looks in the file
// policies first. A file policy is always usable.
//
// The policy is the complete policy for a usable template, the policy of
// Rules.Policy with the field Blocked for a blocked template, and the
// policy of Rules.Base for a held template. For each other status it is
// the zero value. With the function off, the status is StatusUsable or
// StatusAbsent. While the template cache is not complete, the status of an
// ID that is not a file policy is StatusUnknown.
func (s *Source) Lookup(id string) (policy.Policy, policy.Status) {
	if p, ok := s.File.Get(id); ok {
		return p, policy.StatusUsable
	}
	if s.Templates == nil {
		return policy.Policy{}, policy.StatusAbsent
	}
	if !s.Templates.Synced() {
		return policy.Policy{}, policy.StatusUnknown
	}
	e, ok := s.Templates.Get(id)
	if !ok {
		return policy.Policy{}, policy.StatusAbsent
	}
	switch e.Status {
	case policy.StatusUsable, policy.StatusBlocked, policy.StatusHeld:
		return e.Policy, e.Status
	}
	return policy.Policy{}, e.Status
}

// Get returns the policy of a template ID. It returns true for a file
// policy, a usable template, and a blocked template.
func (s *Source) Get(id string) (policy.Policy, bool) {
	p, status := s.Lookup(id)
	if status == policy.StatusUsable || status == policy.StatusBlocked {
		return p, true
	}
	return policy.Policy{}, false
}

// List returns the file policies, the usable templates, and the blocked
// templates, in the order of the IDs. A ConfigMap with the ID of a file
// policy has no effect on the list.
func (s *Source) List() []policy.Policy {
	out := s.File.List()
	if s.Templates == nil || !s.Templates.Synced() {
		return out
	}
	file := make(map[string]bool, len(out))
	for _, p := range out {
		file[p.ID] = true
	}
	for _, e := range s.Templates.List() {
		if !file[e.ID] && (e.Status == policy.StatusUsable || e.Status == policy.StatusBlocked) {
			out = append(out, e.Policy)
		}
	}
	slices.SortFunc(out, func(a, b policy.Policy) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// BaseID is the ID of the base policy (Base) in the order of the policies
// and in a log record.
const BaseID = "templates.base"

// Base returns the base policy: the policy of the defaults and of
// templates.base, with no data of a user (Rules.Base), with the ID BaseID.
// It returns false with the function off. Each user template has the
// runtime class, the pull secrets, the node selector, and the tolerations
// of the base policy (docs/specs/07-kata-microvm.md, section 5.2.1).
func (s *Source) Base() (policy.Policy, bool) {
	rules, ok := s.Rules()
	if !ok {
		return policy.Policy{}, false
	}
	return rules.Base(BaseID), true
}

// RuntimeClasses returns the runtime classes of the file policies and,
// with the function on, the class of the base policy, sorted, with no
// duplicates. A user template has the class of the base policy, thus it
// adds no class. The class of the base policy is in the result also when
// no user template exists (docs/specs/07-kata-microvm.md, section 5.2.1).
func (s *Source) RuntimeClasses() []string {
	out := s.File.RuntimeClasses()
	if base, ok := s.Base(); ok && !slices.Contains(out, base.RuntimeClassName) {
		out = append(out, base.RuntimeClassName)
		slices.Sort(out)
	}
	return out
}

// ChangedAt returns the time of the last change of the policy file. A write
// of a user template does not change it: it must not start the delete
// delay of the volumes again (docs/policies.md, section 7.1).
func (s *Source) ChangedAt() time.Time { return s.File.ChangedAt() }

// Synced reports whether the template cache is complete. It is true with
// the function off.
func (s *Source) Synced() bool { return s.Templates == nil || s.Templates.Synced() }

// Conflicts returns the IDs that a file policy and a ConfigMap of a user
// template have, sorted. The file policy is in use.
func (s *Source) Conflicts() []string {
	if s.Templates == nil {
		return nil
	}
	var out []string
	for _, e := range s.Templates.List() {
		if _, ok := s.File.Get(e.ID); ok {
			out = append(out, e.ID)
		}
	}
	return out
}

// Entry returns the entry of a user template, in each status. It finds no
// entry with the function off.
func (s *Source) Entry(id string) (Entry, bool) {
	if s.Templates == nil {
		return Entry{}, false
	}
	return s.Templates.Get(id)
}

// Entries returns each entry, in each status, in the order of the IDs.
// Thus its length is the count for maxTemplates.
func (s *Source) Entries() []Entry {
	if s.Templates == nil {
		return nil
	}
	return s.Templates.List()
}

// Create makes a user template (Store.Create).
func (s *Source) Create(ctx context.Context, id string, d Data) (Entry, error) {
	if s.Templates == nil {
		return Entry{}, errOff
	}
	return s.Templates.Create(ctx, id, d)
}

// Update writes new data of a user template (Store.Update).
func (s *Source) Update(ctx context.Context, id, version string, d Data) (Entry, error) {
	if s.Templates == nil {
		return Entry{}, errOff
	}
	return s.Templates.Update(ctx, id, version, d)
}

// MarkDeleting puts a user template in deletion (Store.MarkDeleting).
// ErrDeleting means that the template was in deletion before the call.
func (s *Source) MarkDeleting(ctx context.Context, id string) error {
	if s.Templates == nil {
		return errOff
	}
	return s.Templates.MarkDeleting(ctx, id)
}
