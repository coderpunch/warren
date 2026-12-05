package template

import (
	"bytes"
	"encoding/json"
)

// ParseData reads the data of a make call, or the data of a ConfigMap. body
// must be a JSON object; the caller examines that first. For a body that is
// not a JSON object, ParseData returns a violation with no field, the text
// TextBody, and Held at true.
//
// cpu_limit can be a JSON string or a JSON number, and ParseData keeps the
// text of the number. It ignores an unknown field, also the two output
// fields idle_timeout_minutes and max_lifetime_minutes: a client that sends
// 0 for them does not turn a time limit off. A wrong JSON type gives a
// violation of that field. ParseData does not examine the values: that is
// the work of Rules.Policy.
func ParseData(body []byte) (Data, *Violation) {
	var d Data
	if v := apply(&d, body); v != nil {
		return Data{}, v
	}
	return d, nil
}

// MergeData reads the body of a change call. A field that is in the body
// replaces the value of old, also with the value null. A field that is not
// in the body keeps its value. The result shares no data with old.
func MergeData(old Data, body []byte) (Data, *Violation) {
	d := old.clone()
	if v := apply(&d, body); v != nil {
		return Data{}, v
	}
	return d, nil
}

// apply puts each known field of a JSON object into d. It examines the
// fields in the sequence of Rules.Policy, thus the first wrong type is the
// same for each body.
func apply(d *Data, body []byte) *Violation {
	var fields map[string]json.RawMessage
	if kind(body) != '{' || json.Unmarshal(body, &fields) != nil || fields == nil {
		return &Violation{Text: TextBody, Held: true}
	}
	if raw, ok := fields[FieldName]; ok {
		// null gives an empty name, which violates the rule of the name.
		var s *string
		if v := readText(raw, FieldName, &s); v != nil {
			return v
		}
		d.Name = ""
		if s != nil {
			d.Name = *s
		}
	}
	for _, f := range []struct {
		name string
		dst  **string
	}{
		{FieldScope, &d.Scope},
		{FieldImage, &d.Image},
	} {
		if raw, ok := fields[f.name]; ok {
			if v := readText(raw, f.name, f.dst); v != nil {
				return v
			}
		}
	}
	if raw, ok := fields[FieldCPULimit]; ok {
		if v := readNumber(raw, FieldCPULimit, &d.CPULimit); v != nil {
			return v
		}
	}
	for _, f := range []struct {
		name string
		dst  **string
	}{
		{FieldMemoryLimit, &d.MemoryLimit},
		{FieldStorage, &d.Storage},
		{FieldNetworkProfile, &d.NetworkProfile},
	} {
		if raw, ok := fields[f.name]; ok {
			if v := readText(raw, f.name, f.dst); v != nil {
				return v
			}
		}
	}
	if raw, ok := fields[FieldEnv]; ok {
		env, v := variables(raw)
		if v != nil {
			return v
		}
		d.Env = env
	}
	return nil
}

// kind returns the first character of a JSON value: '"' for a string, 'n'
// for null, '{' for an object, and so on.
func kind(raw []byte) byte {
	raw = bytes.TrimLeft(raw, " \t\r\n")
	if len(raw) == 0 {
		return 0
	}
	return raw[0]
}

// readText reads a JSON string or null.
func readText(raw json.RawMessage, field string, dst **string) *Violation {
	switch kind(raw) {
	case 'n':
		*dst = nil
		return nil
	case '"':
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return violation(field, textWrongType)
		}
		*dst = &s
		return nil
	}
	return violation(field, textWrongType)
}

// readNumber reads a JSON string, a JSON number, or null. It keeps the text of
// a number, and does not change it to a floating-point value.
func readNumber(raw json.RawMessage, field string, dst **string) *Violation {
	switch k := kind(raw); {
	case k == '-' || (k >= '0' && k <= '9'):
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var n json.Number
		if dec.Decode(&n) != nil {
			return violation(field, textWrongType)
		}
		s := n.String()
		*dst = &s
		return nil
	}
	return readText(raw, field, dst)
}

// variables reads a JSON object with string values, or null.
func variables(raw json.RawMessage) (map[string]string, *Violation) {
	switch kind(raw) {
	case 'n':
		return nil, nil
	case '{':
	default:
		return nil, violation(FieldEnv, textWrongType)
	}
	var items map[string]json.RawMessage
	if json.Unmarshal(raw, &items) != nil {
		return nil, violation(FieldEnv, textWrongType)
	}
	env := make(map[string]string, len(items))
	for name, value := range items {
		if kind(value) != '"' {
			return nil, violation(FieldEnv, textWrongType)
		}
		var s string
		if json.Unmarshal(value, &s) != nil {
			return nil, violation(FieldEnv, textWrongType)
		}
		env[name] = s
	}
	return env, nil
}
