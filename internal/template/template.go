// Package template has the user templates: templates that Open WebUI makes
// with the management API (docs/specs/06-writable-templates.md).
//
// The template rules of the policy file (the key "templates") say what a
// user template can have. Rules examines the data of a user template and
// makes its policy. Store keeps the user templates in ConfigMaps of the
// sandbox namespace, and has a copy of them in memory. Source gives the file
// policies, the user templates, and the template rules of this time.
//
// Data from Open WebUI is hostile. No text of the data goes into a text
// of this package: each text of a violation is a constant, or a constant
// with a value of the template rules or the name of a variable that has the
// correct form.
package template

import "github.com/coderpunch/warren/internal/policy"

// Data has the fields of a user template, as the user set them. A nil
// pointer and a nil map mean null. It does not have the two output fields
// idle_timeout_minutes and max_lifetime_minutes: the API adds them to a
// reply.
type Data struct {
	Name           string            `json:"name"`
	Scope          *string           `json:"scope"`
	Image          *string           `json:"image"`
	CPULimit       *string           `json:"cpu_limit"`
	MemoryLimit    *string           `json:"memory_limit"`
	Storage        *string           `json:"storage"`
	NetworkProfile *string           `json:"network_profile"`
	Env            map[string]string `json:"env"`
}

// The names of the eight fields, in the sequence in which Rules.Policy
// examines them.
const (
	FieldName           = "name"
	FieldScope          = "scope"
	FieldImage          = "image"
	FieldCPULimit       = "cpu_limit"
	FieldMemoryLimit    = "memory_limit"
	FieldStorage        = "storage"
	FieldNetworkProfile = "network_profile"
	FieldEnv            = "env"
)

// Violation is the first rule that the data violates.
type Violation struct {
	// Field is one of the eight field names, "id" for an ID that
	// policy.Validate refuses, or "" for a body that is not a JSON object.
	Field string
	// Text is "<field>: <text>", with a text of section 5.6 of the
	// specification. For "id" and for "", Text is only the text of
	// section 5.6.
	Text string
	// Held is true for the name, for a scope that is not one of the four
	// values, for "id", and for "". A ConfigMap with such data gives a
	// held template.
	Held bool
}

// Entry is one user template in the template cache.
type Entry struct {
	ID string
	// Status is usable, blocked, held, or in deletion.
	Status policy.Status
	// Data is the stored data. It is the zero value for a held template.
	Data Data
	// Policy is the policy of Rules.Policy, or of Rules.Base for a held
	// template.
	Policy policy.Policy
	// Version is the resource version of the ConfigMap.
	Version string
}

// clone returns a copy of d that shares no pointer and no map with d.
func (d Data) clone() Data {
	text := func(s *string) *string {
		if s == nil {
			return nil
		}
		v := *s
		return &v
	}
	out := Data{
		Name:           d.Name,
		Scope:          text(d.Scope),
		Image:          text(d.Image),
		CPULimit:       text(d.CPULimit),
		MemoryLimit:    text(d.MemoryLimit),
		Storage:        text(d.Storage),
		NetworkProfile: text(d.NetworkProfile),
	}
	if d.Env != nil {
		out.Env = make(map[string]string, len(d.Env))
		for k, v := range d.Env {
			out.Env[k] = v
		}
	}
	return out
}
