package template

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/coderpunch/warren/internal/policy"
	"github.com/coderpunch/warren/internal/scope"
)

// testID has the form of a template ID that Open WebUI sends.
const testID = "0b0e2f4c-3a59-4c1e-9a3e-1c2d3e4f5a6b"

// rulesOf parses a policy file with the key "templates" and one file
// policy, and makes the rules.
func rulesOf(t testing.TB, file string) Rules {
	t.Helper()
	set, err := policy.Parse([]byte(file + "policies:\n  - {id: a, name: A, scope: user}\n"))
	if err != nil {
		t.Fatal(err)
	}
	return NewRules(set.TemplateRules())
}

const testRules = `
defaults:
  env: {GREETING: hello, OPEN_TERMINAL_EXECUTE_TIMEOUT: "60"}
templates:
  enabled: true
  scopes: [user, chat, shared]
  limits: {cpu: 2, memory: 4Gi, storage: 10Gi}
  allowedImages:
    - "ghcr.io/open-webui/open-terminal:0.18.1-openshift"
    - "registry.example/terminals/*"
  networkProfiles:
    internet: {}
    none: {egress: none}
    databases:
      egress: none
      dns: true
      allow: [{namespace: databases, podLabels: {app: postgres}, ports: [5432]}]
  base:
    idleTimeout: 30m
    maxLifetime: 8h
    env: {TEAM: blue}
    lockedEnv: [OPEN_TERMINAL_SETUP_SCRIPT_LOCKED]
`

func text(s string) *string { return &s }

// valid is data that agrees with testRules.
func valid() Data {
	return Data{Name: "My terminal", Scope: text("user")}
}

func policyOf(t *testing.T, r Rules, d Data) policy.Policy {
	t.Helper()
	p, v := r.Policy(testID, d)
	if v != nil {
		t.Fatalf("data %+v: violation %+v", d, v)
	}
	return p
}

// A table for each field of section 6: a valid value, each limit, and each
// error. A field that violates its rule gives its violation, and the
// policy has the value of a null field.
func TestFieldRules(t *testing.T) {
	r := rulesOf(t, testRules)
	name100 := strings.Repeat("é", 65) // 65 characters, 130 bytes
	cases := []struct {
		name  string
		data  func(*Data)
		field string // "" for no violation
		text  string
	}{
		{"name of 128 bytes", func(d *Data) { d.Name = strings.Repeat("n", 128) }, "", ""},
		{"name of 129 bytes", func(d *Data) { d.Name = strings.Repeat("n", 129) }, "name", textName},
		{"name of 65 characters and 130 bytes", func(d *Data) { d.Name = name100 }, "name", textName},
		{"name with a space at the end", func(d *Data) { d.Name = "My terminal " }, "name", textName},
		{"name with a space at the start", func(d *Data) { d.Name = " My terminal" }, "name", textName},
		{"name with a line break", func(d *Data) { d.Name = "My\nterminal" }, "name", textName},
		{"name with DEL", func(d *Data) { d.Name = "My\x7fterminal" }, "name", textName},
		{"empty name", func(d *Data) { d.Name = "" }, "name", textName},
		{"name with Unicode", func(d *Data) { d.Name = "Terminal für Daten ✓" }, "", ""},

		{"scope chat", func(d *Data) { d.Scope = text("chat") }, "", ""},
		{"shared scope", func(d *Data) { d.Scope = nil }, "", ""},
		{"scope model, not permitted", func(d *Data) { d.Scope = text("model") }, "scope", "the server permits these scopes: user, chat, shared"},
		{"scope text shared", func(d *Data) { d.Scope = text("shared") }, "scope", "the server permits these scopes: user, chat, shared"},
		{"scope team", func(d *Data) { d.Scope = text("team") }, "scope", "the server permits these scopes: user, chat, shared"},

		{"exact image", func(d *Data) { d.Image = text("ghcr.io/open-webui/open-terminal:0.18.1-openshift") }, "", ""},
		{"image of a pattern", func(d *Data) { d.Image = text("registry.example/terminals/python:3") }, "", ""},
		{"image of no pattern", func(d *Data) { d.Image = text("registry.example/other:1") }, "image", textImage},
		{"image with a different tag", func(d *Data) { d.Image = text("ghcr.io/open-webui/open-terminal:latest") }, "image", textImage},
		{"image with no registry", func(d *Data) { d.Image = text("open-terminal:0.18.1-openshift") }, "image", textImage},
		{"not an image reference", func(d *Data) { d.Image = text("registry.example/terminals/a b") }, "image", textImage},
		{"empty image", func(d *Data) { d.Image = text("") }, "image", textImage},
		{"long image", func(d *Data) { d.Image = text("registry.example/terminals/" + strings.Repeat("a", 500)) }, "image", textImage},

		{"cpu 0.001", func(d *Data) { d.CPULimit = text("0.001") }, "", ""},
		{"cpu 2", func(d *Data) { d.CPULimit = text("2") }, "", ""},
		{"cpu 2.000", func(d *Data) { d.CPULimit = text("2.000") }, "", ""},
		{"cpu 0.5", func(d *Data) { d.CPULimit = text("0.5") }, "", ""},
		{"cpu 2.001", func(d *Data) { d.CPULimit = text("2.001") }, "cpu_limit", "the value must be from 0.001 to 2"},
		{"cpu 0", func(d *Data) { d.CPULimit = text("0") }, "cpu_limit", "the value must be from 0.001 to 2"},
		{"cpu 0.0004", func(d *Data) { d.CPULimit = text("0.0004") }, "cpu_limit", textNumberForm},
		{"cpu 0.0005", func(d *Data) { d.CPULimit = text("0.0005") }, "cpu_limit", textNumberForm},
		{"cpu 1e-3", func(d *Data) { d.CPULimit = text("1e-3") }, "cpu_limit", textNumberForm},
		{"cpu 01", func(d *Data) { d.CPULimit = text("01") }, "cpu_limit", textNumberForm},
		{"cpu 500m", func(d *Data) { d.CPULimit = text("500m") }, "cpu_limit", textNumberForm},
		{"cpu -1", func(d *Data) { d.CPULimit = text("-1") }, "cpu_limit", textNumberForm},
		{"cpu 1.", func(d *Data) { d.CPULimit = text("1.") }, "cpu_limit", textNumberForm},
		{"cpu .5", func(d *Data) { d.CPULimit = text(".5") }, "cpu_limit", textNumberForm},
		{"cpu empty", func(d *Data) { d.CPULimit = text("") }, "cpu_limit", textNumberForm},

		{"memory 16Mi", func(d *Data) { d.MemoryLimit = text("16Mi") }, "", ""},
		{"memory 4Gi", func(d *Data) { d.MemoryLimit = text("4Gi") }, "", ""},
		{"memory 1.5Gi", func(d *Data) { d.MemoryLimit = text("1.5Gi") }, "", ""},
		{"memory 4097Mi", func(d *Data) { d.MemoryLimit = text("4097Mi") }, "memory_limit", "the value must be from 16Mi to 4Gi"},
		{"memory 15Mi", func(d *Data) { d.MemoryLimit = text("15Mi") }, "memory_limit", "the value must be from 16Mi to 4Gi"},
		{"memory 512", func(d *Data) { d.MemoryLimit = text("512") }, "memory_limit", "the value must be from 16Mi to 4Gi"},
		{"memory 1e9", func(d *Data) { d.MemoryLimit = text("1e9") }, "memory_limit", textNumberForm},
		{"memory 1500m", func(d *Data) { d.MemoryLimit = text("1500m") }, "memory_limit", textNumberForm},
		{"memory 2Ei", func(d *Data) { d.MemoryLimit = text("2Ei") }, "memory_limit", "the value must be from 16Mi to 4Gi"},
		{"memory 9Ei", func(d *Data) { d.MemoryLimit = text("9Ei") }, "memory_limit", "the value must be from 16Mi to 4Gi"},
		{"memory +1Gi", func(d *Data) { d.MemoryLimit = text("+1Gi") }, "memory_limit", textNumberForm},
		{"memory 1 Gi", func(d *Data) { d.MemoryLimit = text("1 Gi") }, "memory_limit", textNumberForm},
		{"memory 1GB", func(d *Data) { d.MemoryLimit = text("1GB") }, "memory_limit", textNumberForm},

		{"storage 1Mi", func(d *Data) { d.Storage = text("1Mi") }, "", ""},
		{"storage 10Gi", func(d *Data) { d.Storage = text("10Gi") }, "", ""},
		{"storage 11Gi", func(d *Data) { d.Storage = text("11Gi") }, "storage", "the value must be from 1Mi to 10Gi"},
		{"storage 512", func(d *Data) { d.Storage = text("512") }, "storage", "the value must be from 1Mi to 10Gi"},
		{"storage 1e9", func(d *Data) { d.Storage = text("1e9") }, "storage", textNumberForm},
		{"storage 1500m", func(d *Data) { d.Storage = text("1500m") }, "storage", textNumberForm},

		{"profile internet", func(d *Data) { d.NetworkProfile = text("internet") }, "", ""},
		{"profile databases", func(d *Data) { d.NetworkProfile = text("databases") }, "", ""},
		{"profile custom", func(d *Data) { d.NetworkProfile = text("custom") }, "network_profile", textProfile},
		{"profile that is gone", func(d *Data) { d.NetworkProfile = text("gone") }, "network_profile", textProfile},

		{"variables", func(d *Data) { d.Env = map[string]string{"A": "1", "OPEN_TERMINAL_SETUP_SCRIPT": "echo hi"} }, "", ""},
		{"empty variables", func(d *Data) { d.Env = map[string]string{} }, "", ""},
		{"wrong name", func(d *Data) { d.Env = map[string]string{"A-B": "1"} }, "env", textEnvName},
		{"name with a digit first", func(d *Data) { d.Env = map[string]string{"1A": "1"} }, "env", textEnvName},
		{"reserved name", func(d *Data) { d.Env = map[string]string{"PATH": "/x"} }, "env", "a terminal cannot set the variable PATH. The server reserves it."},
		{"name of base.env", func(d *Data) { d.Env = map[string]string{"TEAM": "blue"} }, "env", "a terminal cannot set the variable TEAM. An administrator set it."},
		{"locked name", func(d *Data) { d.Env = map[string]string{"OPEN_TERMINAL_SETUP_SCRIPT_LOCKED": "x"} }, "env", "a terminal cannot set the variable OPEN_TERMINAL_SETUP_SCRIPT_LOCKED. An administrator set it."},
		{"name of defaults.env", func(d *Data) { d.Env = map[string]string{"GREETING": "hi"} }, "", ""},
		{"execute timeout 300", func(d *Data) { d.Env = map[string]string{"OPEN_TERMINAL_EXECUTE_TIMEOUT": "300"} }, "", ""},
		{"execute timeout 301", func(d *Data) { d.Env = map[string]string{"OPEN_TERMINAL_EXECUTE_TIMEOUT": "301"} }, "env", textExecTimeout},
		{"execute timeout 0", func(d *Data) { d.Env = map[string]string{"OPEN_TERMINAL_EXECUTE_TIMEOUT": "0"} }, "env", textExecTimeout},
		{"value with NUL", func(d *Data) { d.Env = map[string]string{"A": "a\x00b"} }, "env", "the value of the variable A is not correct. The maximum is 16 KiB."},
	}
	for _, c := range cases {
		d := valid()
		c.data(&d)
		p, v := r.Policy(testID, d)
		switch {
		case c.field == "" && v != nil:
			t.Errorf("%s: violation %+v", c.name, v)
		case c.field != "" && v == nil:
			t.Errorf("%s: no violation", c.name)
		case c.field != "" && (v.Field != c.field || v.Text != c.field+": "+c.text):
			t.Errorf("%s: violation %+v, want %s: %s", c.name, v, c.field, c.text)
		}
		// The policy of a held violation is the policy of Base, which has
		// no name and no scope.
		if err := p.Validate(); err != nil && (v == nil || !v.Held) {
			t.Errorf("%s: the policy is not valid: %v", c.name, err)
		}
	}
}

// A field that violates its rule gets the value of a null field. A scope
// that the rules do not permit stays, and a profile that is gone gives no
// network access (open item O7).
func TestViolatedFieldsGetTheNullValue(t *testing.T) {
	r := rulesOf(t, testRules)
	null := policyOf(t, r, valid())
	d := valid()
	d.Scope = text("model")
	d.Image = text("registry.example/other:1")
	d.CPULimit = text("3")
	d.MemoryLimit = text("8Gi")
	d.Storage = text("20Gi")
	d.Env = map[string]string{"A": "1", "PATH": "/x"}
	p, v := r.Policy(testID, d)
	if v == nil || v.Field != "scope" || v.Held {
		t.Fatalf("violation = %+v, want the scope first", v)
	}
	if p.Scope != scope.KindModel {
		t.Errorf("scope = %s, want model: the names of the sandboxes depend on it", p.Scope)
	}
	if p.Image != null.Image || p.Resources.Limits.Cpu().Cmp(*null.Resources.Limits.Cpu()) != 0 ||
		p.Resources.Limits.Memory().Cmp(*null.Resources.Limits.Memory()) != 0 || p.Storage.Size.Cmp(*null.Storage.Size) != 0 {
		t.Errorf("policy = %+v, want the values of null fields", p)
	}
	// If one variable violates a rule, no variable of the user applies.
	if _, ok := p.Env["A"]; ok {
		t.Errorf("env = %v, want no variable of the user", p.Env)
	}
	if p.Env["GREETING"] != "hello" || p.Env["TEAM"] != "blue" {
		t.Errorf("env = %v, want the variables of the defaults and base", p.Env)
	}

	d = valid()
	d.NetworkProfile = text("gone")
	p, v = r.Policy(testID, d)
	if v == nil || v.Field != "network_profile" || p.Network.Egress != policy.EgressNone || p.Network.AllowsDNS() || len(p.Network.Allow) != 0 {
		t.Errorf("profile that is gone: violation %+v, network %+v, want egress none with no DNS", v, p.Network)
	}
	if err := p.Validate(); err != nil {
		t.Error(err)
	}
}

// A wrong name, and a scope that is not one of the four values, give a
// violation with Held at true and the policy of Rules.Base. The name comes
// first.
func TestHeldViolations(t *testing.T) {
	r := rulesOf(t, testRules)
	base := r.Base(testID)
	for name, d := range map[string]Data{
		"wrong name":            {Name: " x", Scope: text("user")},
		"wrong name and image":  {Name: "", Scope: text("user"), Image: text("registry.example/other:1")},
		"wrong name and scope":  {Name: "x\x01", Scope: text("team")},
		"scope team":            {Name: "x", Scope: text("team")},
		"scope text shared":     {Name: "x", Scope: text("shared")},
		"scope with upper case": {Name: "x", Scope: text("User")},
	} {
		p, v := r.Policy(testID, d)
		want := "scope"
		if strings.HasPrefix(name, "wrong name") {
			want = "name"
		}
		if v == nil || !v.Held || v.Field != want {
			t.Errorf("%s: violation %+v, want %s with Held", name, v, want)
			continue
		}
		if p.Scope != "" || p.Name != "" || p.ID != testID || !p.UserTemplate ||
			p.Resources.Limits.Memory().Cmp(*base.Resources.Limits.Memory()) != 0 || *p.IdleTimeout != *base.IdleTimeout {
			t.Errorf("%s: policy = %+v, want the policy of Base", name, p)
		}
	}
	// Each other violation has Held at false.
	d := valid()
	d.Image = text("registry.example/other:1")
	if _, v := r.Policy(testID, d); v == nil || v.Held {
		t.Errorf("image: violation %+v, want Held at false", v)
	}
}

// The policy of Rules.Base has the values of the defaults and of base, and
// no limit above the maximum. It has no name and no scope.
func TestBase(t *testing.T) {
	r := rulesOf(t, "defaults:\n  idleTimeout: 1h\n  maxLifetime: 4h\n  resources: {limits: {memory: 8Gi}}\n  runtimeClassName: runc\n"+
		"templates:\n  limits: {memory: 1Gi}\n  base: {idleTimeout: 10m, runtimeClassName: gvisor}\n")
	p := r.Base("templates.base")
	if p.ID != "templates.base" || p.Name != "" || p.Scope != "" || !p.UserTemplate {
		t.Errorf("Base = %+v", p)
	}
	if *p.IdleTimeout != 10*time.Minute || *p.MaxLifetime != 4*time.Hour || p.RuntimeClassName != "gvisor" {
		t.Errorf("Base times and class = %v, %v, %s", *p.IdleTimeout, *p.MaxLifetime, p.RuntimeClassName)
	}
	if p.Resources.Limits.Memory().String() != "1Gi" {
		t.Errorf("Base memory = %s, want the maximum 1Gi", p.Resources.Limits.Memory().String())
	}
}

// The image patterns: no pattern, an exact text, and "*" at each position.
func TestImagePatterns(t *testing.T) {
	none := rulesOf(t, "templates: {enabled: true}\n")
	d := valid()
	d.Image = text("ghcr.io/open-webui/open-terminal:0.18.1-openshift")
	if _, v := none.Policy(testID, d); v == nil || v.Text != "image: "+textNoImage {
		t.Errorf("no pattern: violation %+v", v)
	}
	if p := policyOf(t, none, valid()); p.Image != "" {
		t.Errorf("no pattern and a null image: image = %q, want the default", p.Image)
	}
	cases := []struct {
		pattern, image string
		want           bool
	}{
		{"registry.example/a:1", "registry.example/a:1", true},
		{"registry.example/a:1", "registry.example/a:12", false},
		{"registry.example/a:1", "registry.example/a", false},
		{"registry.example/a:*", "registry.example/a:1", true},
		{"registry.example/a:*", "registry.example/a:", true},
		{"registry.example/a:*", "registry.example/a", false},
		{"registry.example/*", "registry.example/team/sub/x:1", true},
		{"registry.example/*:1", "registry.example/team/x:1", true},
		{"registry.example/*:1", "registry.example/team/x:2", false},
		{"registry.example/*/x:*", "registry.example/a/b/x:1", true},
		{"registry.example/*/x:*", "registry.example/a/y:1", false},
		{"registry.example/team*", "registry.example/team-b/x", true},
		{"registry.example/*a*b*", "registry.example/xaxbx", true},
		{"registry.example/*a*b*", "registry.example/xbxax", false},
		{"registry.example/a*", "registry.example2/a", false},
		{"registry.example/a@sha256:*", "registry.example/a@sha256:0123", true},
		{"registry.example/a.b", "registry.example/aXb", false},
	}
	for _, c := range cases {
		if got := match(c.pattern, c.image); got != c.want {
			t.Errorf("match(%q, %q) = %v", c.pattern, c.image, got)
		}
		r := rulesOf(t, fmt.Sprintf("templates:\n  allowedImages: [%q]\n", c.pattern))
		d := valid()
		d.Image = text(c.image)
		p, v := r.Policy(testID, d)
		if c.want && (v != nil || p.Image != c.image) {
			t.Errorf("pattern %q, image %q: violation %+v, image %q", c.pattern, c.image, v, p.Image)
		}
		if !c.want && (v == nil || v.Text != "image: "+textImage) {
			t.Errorf("pattern %q, image %q: violation %+v", c.pattern, c.image, v)
		}
	}
}

// A null limit with a default above the maximum gets the maximum. A request
// of the defaults above the limit becomes equal to the limit (open item
// O9).
func TestNullLimitsAndRequests(t *testing.T) {
	r := rulesOf(t, "defaults:\n  resources:\n    requests: {cpu: 1500m, memory: 3Gi}\n    limits: {cpu: 4, memory: 8Gi}\n  storage: {size: 20Gi}\n"+
		"templates:\n  limits: {cpu: 1, memory: 1Gi, storage: 5Gi}\n")
	p := policyOf(t, r, valid())
	if p.Resources.Limits.Cpu().String() != "1" || p.Resources.Limits.Memory().String() != "1Gi" || p.Storage.Size.String() != "5Gi" {
		t.Errorf("limits = %s, %s, %s", p.Resources.Limits.Cpu().String(), p.Resources.Limits.Memory().String(), p.Storage.Size.String())
	}
	if p.Resources.Requests.Cpu().String() != "1" || p.Resources.Requests.Memory().String() != "1Gi" {
		t.Errorf("requests = %s, %s", p.Resources.Requests.Cpu().String(), p.Resources.Requests.Memory().String())
	}
	// A smaller limit of the template also lowers the request.
	d := valid()
	d.CPULimit, d.MemoryLimit = text("0.25"), text("512Mi")
	p = policyOf(t, r, d)
	if p.Resources.Requests.Cpu().String() != "250m" || p.Resources.Requests.Memory().String() != "512Mi" {
		t.Errorf("requests = %s, %s", p.Resources.Requests.Cpu().String(), p.Resources.Requests.Memory().String())
	}
	// The defaults of a policy apply when the file sets no value.
	p = policyOf(t, rulesOf(t, "templates: {limits: {cpu: 8, memory: 8Gi, storage: 8Gi}}\n"), valid())
	if p.Resources.Limits.Cpu().String() != "2" || p.Resources.Limits.Memory().String() != "2Gi" || p.Storage.Size.String() != "1Gi" {
		t.Errorf("default limits = %s, %s, %s", p.Resources.Limits.Cpu().String(), p.Resources.Limits.Memory().String(), p.Storage.Size.String())
	}
	// The storage size of base comes before the size of the defaults.
	p = policyOf(t, rulesOf(t, "defaults: {storage: {size: 3Gi}}\ntemplates: {limits: {storage: 5Gi}, base: {storage: {size: 2Gi}}}\n"), valid())
	if p.Storage.Size.String() != "2Gi" {
		t.Errorf("storage = %s, want the size of base", p.Storage.Size.String())
	}
}

// A profile replaces the network setting of the defaults: the policy has
// no allow list and no DNS value of the defaults. A profile with no egress
// key gives internet.
func TestProfileReplacesTheDefaults(t *testing.T) {
	r := rulesOf(t, "defaults:\n  network: {egress: none, dns: true, allow: [{cidr: 10.0.0.0/8}]}\n"+
		"templates:\n  networkProfiles: {open: {}, none: {egress: none}}\n  defaultNetworkProfile: open\n")
	for name, profile := range map[string]*string{"null": nil, "open": text("open")} {
		d := valid()
		d.NetworkProfile = profile
		p := policyOf(t, r, d)
		if p.Network.Egress != policy.EgressInternet || p.Network.DNS != nil || len(p.Network.Allow) != 0 || p.Network.Profile() != "internet" {
			t.Errorf("%s: network = %+v", name, p.Network)
		}
	}
	d := valid()
	d.NetworkProfile = text("none")
	if p := policyOf(t, r, d); p.Network.Profile() != "none" || len(p.Network.Allow) != 0 {
		t.Errorf("none: network = %+v", p.Network)
	}
}

// The storage type of a user template is the default of its scope. A chat
// template makes no volume.
func TestStorageTypeOfEachScope(t *testing.T) {
	r := rulesOf(t, "templates:\n  scopes: [user, chat, model, shared]\n  base: {storage: {retention: 30d}}\n")
	for s, want := range map[string]policy.StorageType{"user": policy.StoragePersistent, "chat": policy.StorageEphemeral, "model": policy.StorageEphemeral, "": policy.StoragePersistent} {
		d := valid()
		d.Scope = text(s)
		if s == "" {
			d.Scope = nil
		}
		if p := policyOf(t, r, d); p.Storage.Type != want {
			t.Errorf("scope %q: storage type = %s, want %s", s, p.Storage.Type, want)
		}
	}
}

// The start command is base.command, then defaults.command, then the
// default command of warren.
func TestStartCommand(t *testing.T) {
	for file, want := range map[string]string{
		"templates: {base: {command: [/bin/base]}}\ndefaults: {command: [/bin/defaults]}\n": "/bin/base",
		"templates: {}\ndefaults: {command: [/bin/defaults]}\n":                             "/bin/defaults",
		"templates: {}\n": "",
	} {
		p := policyOf(t, rulesOf(t, file), valid())
		if strings.Join(p.Command, " ") != want {
			t.Errorf("%q: command = %v, want %q", file, p.Command, want)
		}
	}
}

// The priority of the variables: the policy has the value of the template
// for a name of defaults.env. It has each variable of defaults.env and of
// base.env that the template does not set.
func TestVariablePriority(t *testing.T) {
	r := rulesOf(t, testRules)
	d := valid()
	d.Env = map[string]string{"GREETING": "hi", "MINE": "1"}
	p := policyOf(t, r, d)
	want := map[string]string{"GREETING": "hi", "MINE": "1", "TEAM": "blue", "OPEN_TERMINAL_EXECUTE_TIMEOUT": "60"}
	if len(p.Env) != len(want) {
		t.Errorf("env = %v, want %v", p.Env, want)
	}
	for k, v := range want {
		if p.Env[k] != v {
			t.Errorf("env[%s] = %q, want %q", k, p.Env[k], v)
		}
	}
}

// The limits of 64 variables and 32 KiB are for the variables of the
// template. With 64 names in the defaults and base, the policy has 128
// variables, and it passes policy.Validate.
func TestVariableLimits(t *testing.T) {
	vars := func(prefix string, n int) map[string]string {
		m := map[string]string{}
		for i := 0; i < n; i++ {
			m[fmt.Sprintf("%s%02d", prefix, i)] = "v"
		}
		return m
	}
	yamlMap := func(m map[string]string) string {
		var items []string
		for k, v := range m {
			items = append(items, k+": "+v)
		}
		slices.Sort(items)
		return "{" + strings.Join(items, ", ") + "}"
	}
	r := rulesOf(t, "defaults: {env: "+yamlMap(vars("D", 32))+"}\ntemplates: {base: {env: "+yamlMap(vars("B", 32))+"}}\n")
	check := func(name string, env map[string]string, wantOK bool) {
		t.Helper()
		d := valid()
		d.Env = env
		p, v := r.Policy(testID, d)
		if wantOK && v != nil {
			t.Errorf("%s: violation %+v", name, v)
		}
		if !wantOK && (v == nil || v.Text != "env: "+textEnvMaximum && !strings.HasPrefix(v.Text, "env: the value of")) {
			t.Errorf("%s: violation %+v", name, v)
		}
		if err := p.Validate(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if wantOK && name == "64 variables" && len(p.Env) != 128 {
			t.Errorf("%s: the policy has %d variables, want 128", name, len(p.Env))
		}
	}
	check("64 variables", vars("T", 64), true)
	check("65 variables", vars("T", 65), false)
	// The names and the values together: 32 KiB, and 32 KiB and 1 byte.
	big := func(total int) map[string]string {
		// Two variables: "A" and "B" with values of 16 KiB or less.
		first := policy.MaxEnvValue
		return map[string]string{"A": strings.Repeat("a", first-1), "B": strings.Repeat("b", total-first-1)}
	}
	check("32 KiB", big(32<<10), true)
	check("32 KiB and 1 byte", big(32<<10+1), false)
	check("value of 16 KiB", map[string]string{"A": strings.Repeat("a", 16<<10)}, true)
	check("value of 16 KiB and 1 byte", map[string]string{"A": strings.Repeat("a", 16<<10+1)}, false)
	d := valid()
	d.Env = map[string]string{"A": strings.Repeat("a", 16<<10+1)}
	if _, v := r.Policy(testID, d); v == nil || v.Text != "env: the value of the variable A is not correct. The maximum is 16 KiB." {
		t.Errorf("value of 16 KiB and 1 byte: violation %+v", v)
	}
}

// Each reserved name, a name of base.env, and a name of lockedEnv give a
// violation with the name and with no value. A name of more than 64 bytes
// is not in the text.
func TestRefusedVariableNames(t *testing.T) {
	r := rulesOf(t, "templates:\n  base:\n    env: {TEAM: blue}\n    lockedEnv: [LOCKED, "+strings.Repeat("L", 65)+"]\n")
	const marker = "MARKER-VALUE-1234"
	for _, name := range policy.ReservedEnvNames() {
		d := valid()
		d.Env = map[string]string{name: marker}
		_, v := r.Policy(testID, d)
		if v == nil || v.Text != "env: a terminal cannot set the variable "+name+". The server reserves it." {
			t.Errorf("%s: violation %+v", name, v)
		}
	}
	for name, want := range map[string]string{
		"TEAM":                  "env: a terminal cannot set the variable TEAM. An administrator set it.",
		"LOCKED":                "env: a terminal cannot set the variable LOCKED. An administrator set it.",
		strings.Repeat("L", 65): "env: a terminal cannot set a variable. An administrator set it.",
	} {
		// The same value as in base.env is also an error.
		for _, value := range []string{marker, "blue"} {
			d := valid()
			d.Env = map[string]string{name: value}
			if _, v := r.Policy(testID, d); v == nil || v.Text != want {
				t.Errorf("%s=%s: violation %+v, want %q", name, value, v, want)
			}
		}
	}
	// A reserved name of 64 bytes is in the text.
	long := strings.Repeat("R", 64)
	if got := reservedText(long); got != "a terminal cannot set the variable "+long+". The server reserves it." {
		t.Errorf("reservedText = %q", got)
	}
	// A refused name of 60 KiB is in no text.
	huge := strings.Repeat("N", 60<<10)
	d := valid()
	d.Env = map[string]string{huge: "x"}
	if _, v := r.Policy(testID, d); v == nil || strings.Contains(v.Text, "NNNN") {
		t.Errorf("name of 60 KiB: violation %+v", v)
	}
	d.Env = map[string]string{"A": strings.Repeat("N", 16<<10+1)}
	if _, v := r.Policy(testID, d); v == nil || strings.Contains(v.Text, "NNNN") {
		t.Errorf("value of more than 16 KiB: violation %+v", v)
	}
}

// Each text of section 5.6 has a maximum of 256 bytes, also the management
// text of a blocked start with a name of 64 bytes.
func TestTextLengths(t *testing.T) {
	name := strings.Repeat("N", 64)
	texts := []string{TextNotReady, TextBody, TextID, TextNotFound, TextHeld, TextExists, TextObjects, TextMaximum,
		TextScopeChange, TextConflict, TextWrite, TextBlocked, textWrongType, textName, textNoImage, textImage,
		textNumberForm, textProfile, textEnvMaximum, textEnvName, textExecTimeout}
	for _, field := range []string{FieldName, FieldScope, FieldImage, FieldCPULimit, FieldMemoryLimit, FieldStorage, FieldNetworkProfile, FieldEnv} {
		for _, text := range []string{reservedText(name), lockedText(name), valueText(name), textName, rangeText("16Mi", "1023Ei")} {
			texts = append(texts, BlockedText(field+": "+text))
		}
	}
	// The longest scope list.
	r := rulesOf(t, "templates: {scopes: [user, chat, model, shared]}\n")
	texts = append(texts, BlockedText("scope: "+r.scopeText))
	for _, text := range texts {
		if len(text) > 256 {
			t.Errorf("%d bytes: %q", len(text), text)
		}
	}
}

// A marker text in each field of the data is in no text of a violation.
func TestNoValueOfTheRequestInATextOfAViolation(t *testing.T) {
	r := rulesOf(t, testRules)
	const m = "MARKER"
	for _, d := range []Data{
		{Name: m + " ", Scope: text("user")},
		{Name: "x", Scope: text(m)},
		{Name: "x", Scope: text("user"), Image: text("registry.example/" + m)},
		{Name: "x", Scope: text("user"), CPULimit: text(m)},
		{Name: "x", Scope: text("user"), MemoryLimit: text(m)},
		{Name: "x", Scope: text("user"), Storage: text(m)},
		{Name: "x", Scope: text("user"), NetworkProfile: text(m)},
		{Name: "x", Scope: text("user"), Env: map[string]string{"A": m + "\x00"}},
		{Name: "x", Scope: text("user"), Env: map[string]string{m + "-": "x"}},
	} {
		_, v := r.Policy(testID, d)
		if v == nil || strings.Contains(v.Text, m) {
			t.Errorf("data %+v: violation %+v", d, v)
		}
	}
}

// The two times come only from the defaults and base.
func TestTimesComeFromBase(t *testing.T) {
	r := rulesOf(t, testRules)
	d, v := ParseData([]byte(`{"name":"x","scope":"user","idle_timeout_minutes":0,"max_lifetime_minutes":0}`))
	if v != nil {
		t.Fatal(v)
	}
	p := policyOf(t, r, d)
	if p.IdleTimeout == nil || *p.IdleTimeout != 30*time.Minute || p.MaxLifetime == nil || *p.MaxLifetime != 8*time.Hour {
		t.Errorf("times = %v, %v, want the times of base", p.IdleTimeout, p.MaxLifetime)
	}
}

// The status call reads the limits, the patterns, and the profile names.
// The results are copies.
func TestRulesForTheStatusCall(t *testing.T) {
	r := rulesOf(t, testRules)
	l := r.Limits()
	if l.CPU.String() != "2" || l.Memory.String() != "4Gi" || l.Storage.String() != "10Gi" {
		t.Errorf("limits = %+v", l)
	}
	l.CPU.Add(resource.MustParse("1"))
	if again := r.Limits(); again.CPU.String() != "2" {
		t.Error("a change of the result changed the rules")
	}
	images := r.AllowedImages()
	images[0] = "x"
	if r.AllowedImages()[0] == "x" || len(images) != 2 {
		t.Errorf("allowedImages = %v", r.AllowedImages())
	}
	if got := strings.Join(r.ProfileNames(), ","); got != "databases,internet,none" {
		t.Errorf("profiles = %s", got)
	}
	if r.MaxTemplates() != 100 || len(r.Scopes()) != 3 {
		t.Errorf("maxTemplates = %d, scopes = %v", r.MaxTemplates(), r.Scopes())
	}
}

// The rules keep their own copy of the values of the file.
func TestNewRulesCopiesTheValues(t *testing.T) {
	set, err := policy.Parse([]byte(testRules + "policies:\n  - {id: a, name: A, scope: user}\n"))
	if err != nil {
		t.Fatal(err)
	}
	tr := set.TemplateRules()
	r := NewRules(tr)
	tr.Base.Env["TEAM"] = "red"
	tr.Limits.Memory = resource.MustParse("64Gi")
	tr.NetworkProfiles["databases"] = policy.Network{Egress: policy.EgressInternet}
	d := valid()
	d.NetworkProfile = text("databases")
	p := policyOf(t, r, d)
	if l := r.Limits(); p.Env["TEAM"] != "blue" || p.Network.Egress != policy.EgressNone || l.Memory.String() != "4Gi" {
		t.Errorf("a change of the values changed the rules: %+v", p)
	}
	// Policies do not share data with the rules.
	p.Env["TEAM"] = "green"
	p.Resources.Limits[corev1.ResourceCPU] = resource.MustParse("100")
	if q := policyOf(t, r, valid()); q.Env["TEAM"] != "blue" || q.Resources.Limits.Cpu().String() != "2" {
		t.Errorf("a change of a policy changed the rules: %+v", q)
	}
}
