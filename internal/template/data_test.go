package template

import (
	"strings"
	"testing"
)

func value(s *string) string {
	if s == nil {
		return "<null>"
	}
	return *s
}

// ParseData accepts cpu_limit as a string and as a number, and keeps the
// text of the number. It ignores an unknown field and the two output
// fields.
func TestParseData(t *testing.T) {
	d, v := ParseData([]byte(`{"name":"T","scope":"user","image":null,"cpu_limit":"0.50","memory_limit":"512Mi","storage":null,
		"network_profile":"none","env":{"A":"1","B":""},"idle_timeout_minutes":0,"max_lifetime_minutes":0,"new_field":[1]}`))
	if v != nil {
		t.Fatal(v)
	}
	if d.Name != "T" || value(d.Scope) != "user" || d.Image != nil || value(d.CPULimit) != "0.50" || value(d.MemoryLimit) != "512Mi" ||
		d.Storage != nil || value(d.NetworkProfile) != "none" || len(d.Env) != 2 || d.Env["A"] != "1" {
		t.Errorf("data = %+v", d)
	}
	for body, want := range map[string]string{
		`{"name":"T","cpu_limit":0.5}`:    "0.5",
		`{"name":"T","cpu_limit":1e-3}`:   "1e-3",
		`{"name":"T","cpu_limit":2}`:      "2",
		`{"name":"T","cpu_limit":0.500}`:  "0.500",
		`{"name":"T","cpu_limit":"2"}`:    "2",
		`{"name":"T","cpu_limit":null}`:   "<null>",
		`{"name":"T","cpu_limit":-1}`:     "-1",
		`{"name":"T"}`:                    "<null>",
		`{"name":"T","cpu_limit":0.0005}`: "0.0005",
	} {
		d, v := ParseData([]byte(body))
		if v != nil || value(d.CPULimit) != want {
			t.Errorf("%s: cpu_limit = %s, %+v, want %s", body, value(d.CPULimit), v, want)
		}
	}
	// A JSON number of cpu_limit is a policy with the correct limit.
	d, _ = ParseData([]byte(`{"name":"T","scope":"user","cpu_limit":0.5}`))
	if p := policyOf(t, rulesOf(t, testRules), d); p.Resources.Limits.Cpu().String() != "500m" {
		t.Errorf("cpu = %s", p.Resources.Limits.Cpu().String())
	}
	// No field: the shared scope, and an empty name.
	d, v = ParseData([]byte(`{}`))
	if v != nil || d.Name != "" || d.Scope != nil || d.Env != nil {
		t.Errorf("empty object: %+v, %+v", d, v)
	}
}

// A value with the wrong JSON type is a violation of that field. The first
// field in the sequence of Rules.Policy comes first.
func TestParseDataWrongTypes(t *testing.T) {
	cases := map[string]string{
		`{"name":1}`:                            "name",
		`{"name":["a"]}`:                        "name",
		`{"name":true}`:                         "name",
		`{"scope":1}`:                           "scope",
		`{"scope":{}}`:                          "scope",
		`{"image":false}`:                       "image",
		`{"cpu_limit":true}`:                    "cpu_limit",
		`{"cpu_limit":[1]}`:                     "cpu_limit",
		`{"memory_limit":512}`:                  "memory_limit",
		`{"storage":1}`:                         "storage",
		`{"network_profile":1}`:                 "network_profile",
		`{"env":"A=1"}`:                         "env",
		`{"env":["A"]}`:                         "env",
		`{"env":{"A":1}}`:                       "env",
		`{"env":{"A":null}}`:                    "env",
		`{"env":{"A":{"b":"c"}}}`:               "env",
		`{"env":1,"name":1}`:                    "name",
		`{"storage":1,"image":1,"cpu_limit":1}`: "image",
	}
	for body, field := range cases {
		_, v := ParseData([]byte(body))
		if v == nil || v.Field != field || v.Text != field+": "+textWrongType || v.Held {
			t.Errorf("%s: violation %+v, want %s", body, v, field)
		}
	}
	for _, body := range []string{``, `null`, `[]`, `"x"`, `1`, `{"name":"a"} {}`, `{"name":`} {
		if _, v := ParseData([]byte(body)); v == nil || v.Field != "" || v.Text != TextBody || !v.Held {
			t.Errorf("%q: violation %+v", body, v)
		}
	}
}

// MergeData keeps a field that is not in the body, and sets null for a
// field with the value null.
func TestMergeData(t *testing.T) {
	old := Data{Name: "Old", Scope: text("user"), Image: text("registry.example/terminals/a:1"), CPULimit: text("1"),
		MemoryLimit: text("1Gi"), Storage: text("2Gi"), NetworkProfile: text("none"), Env: map[string]string{"A": "1"}}
	d, v := MergeData(old, []byte(`{"memory_limit":"2Gi","image":null}`))
	if v != nil {
		t.Fatal(v)
	}
	if d.Name != "Old" || value(d.Scope) != "user" || d.Image != nil || value(d.CPULimit) != "1" || value(d.MemoryLimit) != "2Gi" ||
		value(d.Storage) != "2Gi" || value(d.NetworkProfile) != "none" || d.Env["A"] != "1" {
		t.Errorf("merge = %+v", d)
	}
	// The body of Open WebUI 0.13.4 has all eight fields, with null for an
	// empty field.
	d, v = MergeData(old, []byte(`{"name":"New","scope":null,"image":null,"cpu_limit":null,"memory_limit":null,"storage":null,"network_profile":null,"env":null}`))
	if v != nil || d.Name != "New" || d.Scope != nil || d.Image != nil || d.CPULimit != nil || d.MemoryLimit != nil ||
		d.Storage != nil || d.NetworkProfile != nil || d.Env != nil {
		t.Errorf("merge of all fields = %+v, %+v", d, v)
	}
	// The env field replaces all variables.
	d, _ = MergeData(old, []byte(`{"env":{"B":"2"}}`))
	if len(d.Env) != 1 || d.Env["B"] != "2" {
		t.Errorf("env = %v", d.Env)
	}
	// A name with the value null is empty, which is a violation of the
	// name in Rules.Policy.
	d, _ = MergeData(old, []byte(`{"name":null}`))
	if _, v := rulesOf(t, testRules).Policy(testID, d); d.Name != "" || v == nil || v.Field != "name" {
		t.Errorf("name null: %+v, %+v", d, v)
	}
	// The result shares no data with old.
	d, _ = MergeData(old, []byte(`{}`))
	d.Env["A"] = "changed"
	*d.Scope = "chat"
	if old.Env["A"] != "1" || *old.Scope != "user" {
		t.Errorf("the merge changed the old data: %+v", old)
	}
	if _, v := MergeData(old, []byte(`{"env":{"A":2}}`)); v == nil || v.Field != "env" {
		t.Errorf("wrong type: %+v", v)
	}
	if _, v := MergeData(old, []byte(`[]`)); v == nil || v.Text != TextBody {
		t.Errorf("not an object: %+v", v)
	}
}

// After a read of JSON, a variable with JSON escapes has its size in bytes
// of UTF-8.
func TestVariableSizeAfterTheJSONEscapes(t *testing.T) {
	// "é" is 6 bytes of JSON and 2 bytes of UTF-8.
	body := `{"name":"T","scope":"user","env":{"A":"` + strings.Repeat(`é`, 8000) + `"}}`
	d, v := ParseData([]byte(body))
	if v != nil || len(d.Env["A"]) != 16000 {
		t.Fatalf("variable: %d bytes, %+v", len(d.Env["A"]), v)
	}
	if _, v := rulesOf(t, testRules).Policy(testID, d); v != nil {
		t.Errorf("violation %+v", v)
	}
}
