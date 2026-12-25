package template

import (
	"regexp"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/coderpunch/warren/internal/policy"
	"github.com/coderpunch/warren/internal/scope"
)

// Rules are the template rules of section 4 of the specification. The
// zero value is not usable: use NewRules. A Rules value does not change,
// thus many callers can use it at the same time.
type Rules struct {
	rules policy.TemplateRules
	// start is the merge of the defaults and of templates.base: the start
	// of each policy.
	start policy.Spec
	// locked has the names of base.env and of base.lockedEnv.
	locked map[string]bool
	// The values of a field that is null, after the maximums of the
	// limits.
	cpu, memory, storage resource.Quantity
	// Texts of the field errors that have a value of the rules.
	scopeText, cpuText, memoryText, storageText string
}

// Minimum values of a user template (section 6). They are the minimums of
// a policy (docs/policies.md, section 6).
var (
	minCPU     = resource.MustParse("1m")
	minMemory  = resource.MustParse("16Mi")
	minStorage = resource.MustParse("1Mi")
)

// The texts of the minimum values.
const (
	minCPUText     = "0.001"
	minMemoryText  = "16Mi"
	minStorageText = "1Mi"
)

const (
	// maxEnvBytes is the maximum size of all names and values of the
	// variables of a user template.
	maxEnvBytes = 32 << 10
	// maxNameBytes is the maximum size of the name of a user template.
	maxNameBytes = 128
)

// NewRules makes the rules from the values of the policy file.
func NewRules(tr policy.TemplateRules) Rules {
	r := Rules{rules: tr.Clone(), locked: map[string]bool{}}
	r.start = r.rules.Defaults.Clone()
	r.start.Overlay(r.rules.Base)
	for name := range r.rules.Base.Env {
		r.locked[name] = true
	}
	for _, name := range r.rules.LockedEnv {
		r.locked[name] = true
	}
	// The values of a null field: the value of the defaults and the base,
	// or the default of a policy, and not more than the maximum
	// (docs/specs/06-writable-templates.md, open item O9).
	p := policy.Policy{Spec: r.start.Clone()}
	p.Complete()
	r.cpu = lower(p.Resources.Limits[corev1.ResourceCPU], r.rules.Limits.CPU)
	r.memory = lower(p.Resources.Limits[corev1.ResourceMemory], r.rules.Limits.Memory)
	r.storage = lower(*p.Storage.Size, r.rules.Limits.Storage)

	names := make([]string, len(r.rules.Scopes))
	for i, k := range r.rules.Scopes {
		names[i] = string(k)
	}
	r.scopeText = textScopes + strings.Join(names, ", ")
	limits := r.Limits()
	r.cpuText = rangeText(minCPUText, policy.CPUText(limits.CPU))
	r.memoryText = rangeText(minMemoryText, limits.Memory.String())
	r.storageText = rangeText(minStorageText, limits.Storage.String())
	return r
}

// lower returns the smaller of two quantities, as a copy.
func lower(a, b resource.Quantity) resource.Quantity {
	if a.Cmp(b) > 0 {
		return b.DeepCopy()
	}
	return a.DeepCopy()
}

// MaxTemplates returns the maximum number of user templates.
func (r Rules) MaxTemplates() int { return r.rules.MaxTemplates }

// Scopes returns the scopes that a user template can have.
func (r Rules) Scopes() []scope.Kind { return slices.Clone(r.rules.Scopes) }

// AllowedImages returns the patterns of the images that a user template can
// set.
func (r Rules) AllowedImages() []string { return slices.Clone(r.rules.AllowedImages) }

// Limits returns the maximum of the CPU limit, of the memory limit, and of
// the storage size. The result is a copy.
func (r Rules) Limits() policy.TemplateLimits {
	l := r.rules.Limits
	return policy.TemplateLimits{CPU: l.CPU.DeepCopy(), Memory: l.Memory.DeepCopy(), Storage: l.Storage.DeepCopy()}
}

// ProfileNames returns the names of the network profiles, sorted.
func (r Rules) ProfileNames() []string { return r.rules.ProfileNames() }

// Base returns the policy of the defaults and of templates.base, with no
// data of a user. It has no name and no scope. It is the policy of a held
// template: only its idle time and its maximum lifetime are in use. It has
// the values of a template with null fields, thus no limit is more than the
// maximum.
func (r Rules) Base(id string) policy.Policy {
	p := policy.Policy{ID: id, UserTemplate: true, Spec: r.start.Clone()}
	r.nullValues(&p)
	r.finish(&p)
	return p
}

// nullValues gives a policy the values of the fields that are null, with
// no scope.
func (r Rules) nullValues(p *policy.Policy) {
	if p.Resources.Limits == nil {
		p.Resources.Limits = corev1.ResourceList{}
	}
	p.Resources.Limits[corev1.ResourceCPU] = r.cpu.DeepCopy()
	p.Resources.Limits[corev1.ResourceMemory] = r.memory.DeepCopy()
	size := r.storage.DeepCopy()
	p.Storage.Size = &size
	p.Network = cloneNetwork(r.rules.NetworkProfiles[r.rules.DefaultNetworkProfile])
}

// finish completes a policy, and makes each request not more than its
// limit. policy.Complete does this only for a default request of warren.
func (r Rules) finish(p *policy.Policy) {
	p.Complete()
	for name, request := range p.Resources.Requests {
		if limit, ok := p.Resources.Limits[name]; ok && request.Cmp(limit) > 0 {
			p.Resources.Requests[name] = limit.DeepCopy()
		}
	}
}

// cloneNetwork returns a copy that shares no data with n.
func cloneNetwork(n policy.Network) policy.Network {
	return policy.Spec{Network: n}.Clone().Network
}

// Policy examines the data and makes the policy of a user template. This is
// the only place for the rules of section 6 of the specification.
//
// Policy always returns a complete policy, and the first violation in the
// sequence of the fields, or nil. A field that violates its rule gets the
// value of a null field, with two exceptions: a scope of the four values
// that the rules do not permit stays in the policy, and a network profile
// that the rules do not have gives no network access (open item O7).
//
// A name that violates its rule, and a scope that is not one of the four
// values, give the policy of Base and a violation with Held at true.
//
// For each other input, the policy passes policy.Validate, also when the
// data violates a rule. id must be a template ID in the form of a UUID: for
// an ID that policy.Validate refuses, Policy returns the policy of Base and
// a violation of the field "id" with Held at true.
func (r Rules) Policy(id string, d Data) (policy.Policy, *Violation) {
	if !validName(d.Name) {
		v := violation(FieldName, textName)
		v.Held = true
		return r.Base(id), v
	}
	kind, ok := scopeOf(d.Scope)
	if !ok {
		v := violation(FieldScope, r.scopeText)
		v.Held = true
		return r.Base(id), v
	}
	p := policy.Policy{ID: id, Name: d.Name, Scope: kind, UserTemplate: true, Spec: r.start.Clone()}
	r.nullValues(&p)
	var first *Violation
	note := func(v *Violation) {
		if first == nil {
			first = v
		}
	}

	if !slices.Contains(r.rules.Scopes, kind) {
		note(violation(FieldScope, r.scopeText))
	}
	if d.Image != nil {
		if v := r.image(*d.Image); v != nil {
			note(v)
		} else {
			p.Image = *d.Image
		}
	}
	if d.CPULimit != nil {
		if q, v := cpu(*d.CPULimit, r.rules.Limits.CPU, r.cpuText); v != nil {
			note(v)
		} else {
			p.Resources.Limits[corev1.ResourceCPU] = q
		}
	}
	if d.MemoryLimit != nil {
		if q, v := size(FieldMemoryLimit, *d.MemoryLimit, minMemory, r.rules.Limits.Memory, r.memoryText); v != nil {
			note(v)
		} else {
			p.Resources.Limits[corev1.ResourceMemory] = q
		}
	}
	if d.Storage != nil {
		if q, v := size(FieldStorage, *d.Storage, minStorage, r.rules.Limits.Storage, r.storageText); v != nil {
			note(v)
		} else {
			p.Storage.Size = &q
		}
	}
	if d.NetworkProfile != nil {
		// A profile replaces the network setting of the defaults: the
		// template gets no DNS value and no destination of the defaults.
		if n, ok := r.rules.NetworkProfiles[*d.NetworkProfile]; ok {
			p.Network = cloneNetwork(n)
		} else {
			// The profile that is gone permits nothing.
			note(violation(FieldNetworkProfile, textProfile))
			p.Network = policy.Network{Egress: policy.EgressNone}
		}
	}
	if v := r.variables(d.Env); v != nil {
		note(v)
	} else {
		for name, value := range d.Env {
			if p.Env == nil {
				p.Env = map[string]string{}
			}
			p.Env[name] = value
		}
	}
	r.finish(&p)
	if p.Validate() != nil {
		return r.Base(id), &Violation{Field: "id", Text: TextID, Held: true}
	}
	return p, first
}

// validName reports whether a name agrees with the rule of the name of a
// file policy (policy.Validate).
func validName(name string) bool {
	if name == "" || len(name) > maxNameBytes || name != strings.TrimSpace(name) {
		return false
	}
	for _, c := range name {
		if c < 0x20 || c == 0x7f {
			return false
		}
	}
	return true
}

// scopeOf gives the scope of the data. null is the shared scope. The text
// "shared" is not one of the four values: Open WebUI sends null for it.
func scopeOf(s *string) (scope.Kind, bool) {
	if s == nil {
		return scope.KindShared, true
	}
	switch k := scope.Kind(*s); k {
	case scope.KindUser, scope.KindChat, scope.KindModel:
		return k, true
	}
	return "", false
}

// image examines an image. Warren compares the patterns and the image as
// texts. It adds no default registry and no default tag.
func (r Rules) image(image string) *Violation {
	if len(r.rules.AllowedImages) == 0 {
		return violation(FieldImage, textNoImage)
	}
	if !policy.ValidImage(image) {
		return violation(FieldImage, textImage)
	}
	for _, pattern := range r.rules.AllowedImages {
		if match(pattern, image) {
			return nil
		}
	}
	return violation(FieldImage, textImage)
}

// match reports whether a text agrees with a pattern. "*" agrees with each
// sequence of characters, also "/" and ":". No other character is special.
func match(pattern, s string) bool {
	// The usual method with one point to go back to: after a "*", a
	// character that does not agree moves the start of the "*" by one.
	p, i := 0, 0
	star, from := -1, 0
	for i < len(s) {
		switch {
		case p < len(pattern) && pattern[p] == '*':
			star, from = p, i
			p++
		case p < len(pattern) && pattern[p] == s[i]:
			p++
			i++
		case star >= 0:
			from++
			p, i = star+1, from
		default:
			return false
		}
	}
	for p < len(pattern) && pattern[p] == '*' {
		p++
	}
	return p == len(pattern)
}

// cpuForm is the form of a CPU value: the form of a plain number of the
// policy file, with a maximum of three digits after the ".". The minimum
// CPU quantity of Kubernetes is 1m.
var cpuForm = regexp.MustCompile(`^(0|[1-9][0-9]*)(\.[0-9]{1,3})?$`)

// cpu examines a CPU limit.
func cpu(text string, maximum resource.Quantity, limitText string) (resource.Quantity, *Violation) {
	if !cpuForm.MatchString(text) {
		return resource.Quantity{}, violation(FieldCPULimit, textNumberForm)
	}
	q, err := policy.ParseQuantity(text)
	if err != nil {
		return resource.Quantity{}, violation(FieldCPULimit, textNumberForm)
	}
	if q.Cmp(minCPU) < 0 || q.Cmp(maximum) > 0 {
		return resource.Quantity{}, violation(FieldCPULimit, limitText)
	}
	return q, nil
}

// size examines a memory limit or a storage size. A size is a whole number
// of bytes with a maximum of 64 characters, and not in the exponent form. A size with no unit is a number
// of bytes.
func size(field, text string, minimum, maximum resource.Quantity, limitText string) (resource.Quantity, *Violation) {
	if text == "" || text[0] < '0' || text[0] > '9' {
		return resource.Quantity{}, violation(field, textNumberForm)
	}
	q, err := policy.ParseQuantity(text)
	if err != nil || q.Format == resource.DecimalExponent {
		return resource.Quantity{}, violation(field, textNumberForm)
	}
	// The maximum is not more than 1Ei. Value overflows above 8Ei, thus
	// this comparison comes before the test of whole bytes.
	if q.Cmp(maximum) > 0 {
		return resource.Quantity{}, violation(field, limitText)
	}
	// Value rounds up to a whole number. A size such as 1500m is a mistake
	// for 1500M or 1500Mi.
	if q.Cmp(*resource.NewQuantity(q.Value(), q.Format)) != 0 {
		return resource.Quantity{}, violation(field, textNumberForm)
	}
	if q.Cmp(minimum) < 0 {
		return resource.Quantity{}, violation(field, limitText)
	}
	return q, nil
}

// variables examines the variables of a user template. The limits of 64
// variables and 32 KiB are for the variables of the template, before the
// merge with the defaults and the base. It examines the names in sorted
// order, thus the first violation is the same at each time.
func (r Rules) variables(env map[string]string) *Violation {
	total := 0
	for name, value := range env {
		total += len(name) + len(value)
	}
	if len(env) > policy.MaxEnvVariables || total > maxEnvBytes {
		return violation(FieldEnv, textEnvMaximum)
	}
	names := make([]string, 0, len(env))
	for name := range env {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		value := env[name]
		switch {
		case !policy.ValidEnvName(name):
			return violation(FieldEnv, textEnvName)
		case policy.ReservedEnv(name):
			return violation(FieldEnv, reservedText(name))
		case r.locked[name]:
			// The value has no effect on this rule: the value of the
			// base is also an error.
			return violation(FieldEnv, lockedText(name))
		case len(value) > policy.MaxEnvValue || strings.ContainsRune(value, 0):
			return violation(FieldEnv, valueText(name))
		case name == policy.ExecuteTimeoutEnv && !policy.ValidExecuteTimeout(value):
			return violation(FieldEnv, textExecTimeout)
		}
	}
	return nil
}
