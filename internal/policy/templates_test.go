package policy

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/coderpunch/warren/internal/scope"
)

// onePolicy is the key "policies" with one policy. The key stays
// necessary with the key "templates" (docs/specs/06-writable-templates.md,
// open item O17).
const onePolicy = "policies:\n  - {id: a, name: A, scope: user}\n"

func parseTemplates(t *testing.T, file string) TemplateRules {
	t.Helper()
	set, err := Parse([]byte(file))
	if err != nil {
		t.Fatal(err)
	}
	return set.TemplateRules()
}

// A file with no key "templates" has the default rules of section 4.
func TestTemplateRulesDefaults(t *testing.T) {
	r := parseTemplates(t, "defaults: {idleTimeout: 10m}\n"+onePolicy)
	if r.Enabled || r.MaxTemplates != 100 || r.DefaultNetworkProfile != "internet" || r.AllowedImages != nil || r.LockedEnv != nil {
		t.Errorf("rules = %+v", r)
	}
	if !slices.Equal(r.Scopes, []scope.Kind{scope.KindUser, scope.KindChat, scope.KindShared}) {
		t.Errorf("scopes = %v", r.Scopes)
	}
	if r.Limits.CPU.String() != "2" || r.Limits.Memory.String() != "2Gi" || r.Limits.Storage.String() != "1Gi" {
		t.Errorf("limits = %s, %s, %s", r.Limits.CPU.String(), r.Limits.Memory.String(), r.Limits.Storage.String())
	}
	if got := strings.Join(r.ProfileNames(), ","); got != "internet,none" {
		t.Errorf("profiles = %s", got)
	}
	if r.NetworkProfiles["internet"].Profile() != "internet" || r.NetworkProfiles["none"].Profile() != "none" {
		t.Errorf("profiles = %+v", r.NetworkProfiles)
	}
	if r.Defaults.IdleTimeout == nil || *r.Defaults.IdleTimeout != 10*time.Minute {
		t.Errorf("the rules do not have the defaults of the file: %+v", r.Defaults)
	}
	// A set that does not come from a file has the default rules too.
	set, err := NewSet([]Policy{{ID: "a", Name: "A", Scope: scope.KindUser}})
	if err != nil {
		t.Fatal(err)
	}
	if r := set.TemplateRules(); r.Enabled || r.MaxTemplates != 100 || len(r.NetworkProfiles) != 2 {
		t.Errorf("NewSet: rules = %+v", r)
	}
}

const fullTemplates = `
defaults:
  idleTimeout: 1h
  env: {GREETING: hello}
templates:
  enabled: true
  maxTemplates: 200
  scopes: [user, chat, shared, model]
  limits:
    cpu: 0.5
    memory: 4Gi
    storage: 10Gi
  allowedImages:
    - "ghcr.io/open-webui/open-terminal:0.18.1-openshift"
    - "registry.example/terminals/*"
  networkProfiles:
    internet: {egress: internet}
    none: {egress: none}
    open: {}
    databases:
      egress: none
      dns: true
      allow:
        - namespace: databases
          podLabels: {app: postgres}
          ports: [5432]
  defaultNetworkProfile: databases
  base:
    runtimeClassName: gvisor
    idleTimeout: 30m
    maxLifetime: 8h
    storage: {size: 2Gi, retention: 30d}
    resources: {requests: {cpu: 100m}}
    env: {TEAM: blue}
    lockedEnv: [OPEN_TERMINAL_SETUP_SCRIPT]
    reset: {schedule: "0 4 * * 1"}
` + onePolicy

func TestTemplateRulesFromTheFile(t *testing.T) {
	r := parseTemplates(t, fullTemplates)
	if !r.Enabled || r.MaxTemplates != 200 || r.DefaultNetworkProfile != "databases" {
		t.Errorf("rules = %+v", r)
	}
	if !slices.Equal(r.Scopes, []scope.Kind{scope.KindUser, scope.KindChat, scope.KindShared, scope.KindModel}) {
		t.Errorf("scopes = %v", r.Scopes)
	}
	if r.Limits.CPU.String() != "500m" || r.Limits.Memory.String() != "4Gi" || r.Limits.Storage.String() != "10Gi" {
		t.Errorf("limits = %s, %s, %s", r.Limits.CPU.String(), r.Limits.Memory.String(), r.Limits.Storage.String())
	}
	if len(r.AllowedImages) != 2 || r.AllowedImages[1] != "registry.example/terminals/*" {
		t.Errorf("allowedImages = %v", r.AllowedImages)
	}
	// The names are in the order of the names.
	if got := strings.Join(r.ProfileNames(), ","); got != "databases,internet,none,open" {
		t.Errorf("profiles = %s", got)
	}
	// A profile with no egress key has "internet", as a policy has.
	if n := r.NetworkProfiles["open"]; n.Egress != EgressInternet || n.Profile() != "internet" {
		t.Errorf("open = %+v", n)
	}
	if n := r.NetworkProfiles["databases"]; n.Egress != EgressNone || !n.AllowsDNS() || len(n.Allow) != 1 || n.Profile() != "custom" {
		t.Errorf("databases = %+v", n)
	}
	b := r.Base
	if b.RuntimeClassName != "gvisor" || *b.IdleTimeout != 30*time.Minute || *b.MaxLifetime != 8*time.Hour ||
		b.Storage.Size.String() != "2Gi" || *b.Storage.Retention != 30*24*time.Hour || b.Env["TEAM"] != "blue" || b.Reset == nil {
		t.Errorf("base = %+v", b)
	}
	if b.Resources.Limits != nil || b.Resources.Requests.Cpu().String() != "100m" {
		t.Errorf("base resources = %+v", b.Resources)
	}
	if !slices.Equal(r.LockedEnv, []string{"OPEN_TERMINAL_SETUP_SCRIPT"}) {
		t.Errorf("lockedEnv = %v", r.LockedEnv)
	}
	if r.Defaults.Env["GREETING"] != "hello" {
		t.Errorf("defaults = %+v", r.Defaults)
	}
	// The key does not change the file policies.
	set, _ := Parse([]byte(fullTemplates))
	if p, _ := set.Get("a"); p.RuntimeClassName != "" || p.Env["TEAM"] != "" || p.UserTemplate {
		t.Errorf("policy a = %+v", p)
	}
}

// A caller can change the result of TemplateRules, and the set stays the
// same.
func TestTemplateRulesAreACopy(t *testing.T) {
	set, err := Parse([]byte(fullTemplates))
	if err != nil {
		t.Fatal(err)
	}
	r := set.TemplateRules()
	r.Scopes[0] = "x"
	r.AllowedImages[0] = "x"
	r.LockedEnv[0] = "x"
	r.Base.Env["TEAM"] = "x"
	r.Defaults.Env["GREETING"] = "x"
	r.NetworkProfiles["databases"].Allow[0].PodLabels["app"] = "x"
	r.NetworkProfiles["new"] = Network{}
	r.Limits.CPU.Add(resource.MustParse("1"))
	again := set.TemplateRules()
	if again.Scopes[0] != scope.KindUser || again.AllowedImages[0] == "x" || again.LockedEnv[0] == "x" ||
		again.Base.Env["TEAM"] != "blue" || again.Defaults.Env["GREETING"] != "hello" ||
		again.NetworkProfiles["databases"].Allow[0].PodLabels["app"] != "postgres" || len(again.NetworkProfiles) != 4 ||
		again.Limits.CPU.String() != "500m" {
		t.Errorf("a change of the copy changed the set: %+v", again)
	}
}

// The parser examines the key also when "enabled" is false, and an error
// in it makes the file not valid (section 4).
func TestTemplateRulesErrors(t *testing.T) {
	profiles := "  networkProfiles:\n"
	for i := 0; i < 33; i++ {
		profiles += fmt.Sprintf("    p%d: {}\n", i)
	}
	env := func(prefix string, n int) string {
		var items []string
		for i := 0; i < n; i++ {
			items = append(items, fmt.Sprintf("%s%d: v", prefix, i))
		}
		return "{" + strings.Join(items, ", ") + "}"
	}
	locked := "["
	for i := 0; i < 65; i++ {
		locked += fmt.Sprintf("L%d,", i)
	}
	locked += "]"
	cases := map[string]string{
		"base.image":                    "templates:\n  base: {image: x}\n",
		"base.network":                  "templates:\n  base: {network: {egress: none}}\n",
		"base.resources.limits":         "templates:\n  base: {resources: {limits: {cpu: 1}}}\n",
		"base.storage.type":             "templates:\n  base: {storage: {type: persistent}}\n",
		"unknown key in base":           "templates:\n  base: {privileged: true}\n",
		"unknown key":                   "templates:\n  maximum: 3\n",
		"wrong profile name":            "templates:\n  networkProfiles: {Internet: {}}\n",
		"long profile name":             "templates:\n  networkProfiles: {" + strings.Repeat("a", 64) + ": {}}\n",
		"profile name custom":           "templates:\n  networkProfiles: {custom: {}}\n",
		"internet with egress none":     "templates:\n  networkProfiles: {internet: {egress: none}}\n",
		"internet with no DNS":          "templates:\n  networkProfiles: {internet: {dns: false}}\n",
		"none with DNS":                 "templates:\n  networkProfiles: {none: {egress: none, dns: true}}\n",
		"none with a destination":       "templates:\n  networkProfiles: {none: {egress: none, allow: [{cidr: 10.0.0.0/8}]}}\n",
		"33 profiles":                   "templates:\n" + profiles,
		"empty profiles":                "templates:\n  networkProfiles: {}\n",
		"profile not a mapping":         "templates:\n  networkProfiles: {a: internet}\n",
		"bad profile":                   "templates:\n  networkProfiles: {a: {egress: all}}\n",
		"default profile not a name":    "templates:\n  defaultNetworkProfile: open\n",
		"default profile removed":       "templates:\n  networkProfiles: {none: {egress: none}}\n",
		"star before the first slash":   "templates:\n  allowedImages: [\"ghcr.io*/x\"]\n",
		"star in the registry":          "templates:\n  allowedImages: [\"*/open-terminal:*\"]\n",
		"pattern with no slash":         "templates:\n  allowedImages: [\"open-terminal:*\"]\n",
		"first part not a host":         "templates:\n  allowedImages: [\"registry/terminals/*\"]\n",
		"Docker Hub short form":         "templates:\n  allowedImages: [\"myorg/app:*\"]\n",
		"second pattern not a host":     "templates:\n  allowedImages: [\"registry.example/a/*\", \"library/python:*\"]\n",
		"pattern with a bad character":  "templates:\n  allowedImages: [\"registry.example/a b\"]\n",
		"pattern with a question mark":  "templates:\n  allowedImages: [\"registry.example/a?\"]\n",
		"long pattern":                  "templates:\n  allowedImages: [\"registry.example/" + strings.Repeat("a", 500) + "\"]\n",
		"empty pattern list":            "templates:\n  allowedImages: []\n",
		"wrong scope":                   "templates:\n  scopes: [team]\n",
		"scope two times":               "templates:\n  scopes: [user, user]\n",
		"maxTemplates 0":                "templates:\n  maxTemplates: 0\n",
		"maxTemplates text":             "templates:\n  maxTemplates: \"5\"\n",
		"enabled text":                  "templates:\n  enabled: \"true\"\n",
		"CPU above the maximum":         "templates:\n  limits: {cpu: 1000001}\n",
		"CPU below the minimum":         "templates:\n  limits: {cpu: 0.0001}\n",
		"memory below the minimum":      "templates:\n  limits: {memory: 1Mi}\n",
		"storage not whole bytes":       "templates:\n  limits: {storage: 1500m}\n",
		"storage above the maximum":     "templates:\n  limits: {storage: 2Ei}\n",
		"unknown limit":                 "templates:\n  limits: {gpu: 1}\n",
		"locked name not a name":        "templates:\n  base: {lockedEnv: [\"A-B\"]}\n",
		"65 locked names":               "templates:\n  base: {lockedEnv: " + locked + "}\n",
		"locked name two times":         "templates:\n  base: {lockedEnv: [A, A]}\n",
		"reserved name in base.env":     "templates:\n  base: {env: {OPEN_TERMINAL_API_KEY: x}}\n",
		"65 variables in base.env":      "templates:\n  base: {env: " + env("B", 65) + "}\n",
		"65 names in the merge":         "defaults: {env: " + env("D", 33) + "}\ntemplates:\n  base: {env: " + env("B", 32) + "}\n",
		"request above the limit":       "defaults: {resources: {limits: {cpu: 1}}}\ntemplates:\n  base: {resources: {requests: {cpu: 2}}}\n",
		"strict defaults and no choice": "defaults: {network: {egress: none}}\ntemplates: {enabled: true}\n",
		"strict defaults, key after":    "templates: {enabled: false}\ndefaults: {network: {egress: none}}\n",
	}
	for name, file := range cases {
		if _, err := Parse([]byte(file + onePolicy)); err == nil {
			t.Errorf("%s: no error", name)
		}
		// The parser examines the key with "enabled: false" also.
		if strings.HasPrefix(file, "templates:\n") {
			disabled := strings.Replace(file, "templates:\n", "templates:\n  enabled: false\n", 1)
			if _, err := Parse([]byte(disabled + onePolicy)); err == nil {
				t.Errorf("%s with enabled: false: no error", name)
			}
		}
	}
	// The key "policies" stays necessary (open item O17).
	for _, file := range []string{"templates: {enabled: true}\n", "templates: {enabled: true}\npolicies: []\n"} {
		if _, err := Parse([]byte(file)); err == nil {
			t.Errorf("%q: no error", file)
		}
	}
}

// A pattern whose first part is not a registry host gets an error text that
// names the host and the full form of a Docker Hub image
// (docs/specs/06-writable-templates.md, open item O26).
func TestImagePatternNeedsARegistryHost(t *testing.T) {
	for _, p := range []string{"registry/terminals/*", "myorg/app:*", "Localhost/x/*", "localhostx/x"} {
		err := validImagePattern(p)
		if err == nil {
			t.Errorf("%q: no error", p)
			continue
		}
		host, _, _ := strings.Cut(p, "/")
		for _, want := range []string{"registry host", "docker.io/<namespace>/<name>", strconv.Quote(host)} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%q: error %q does not contain %q", p, err, want)
			}
		}
	}
	_, err := Parse([]byte("templates:\n  allowedImages: [\"myorg/app:*\"]\n" + onePolicy))
	if err == nil || !strings.Contains(err.Error(), "line 2") || !strings.Contains(err.Error(), "docker.io/<namespace>/<name>") {
		t.Errorf("Parse = %v, want an error of line 2 with the full form", err)
	}
	for _, p := range []string{"localhost/x/*", "registry:5000/x/*", "docker.io/org/*", "registry.example.com/t/*", "a.b/c"} {
		if err := validImagePattern(p); err != nil {
			t.Errorf("%q: %v", p, err)
		}
	}
}

func TestTemplateRulesAccepted(t *testing.T) {
	cases := map[string]string{
		"empty key":          "templates: {}\n",
		"pattern with stars": "templates:\n  allowedImages: [\"registry.example/*\", \"registry.example:5000/a/*:1.*\", \"registry.example/x@sha256:*\"]\n",
		"exact pattern":      "templates:\n  allowedImages: [\"ghcr.io/open-webui/open-terminal:0.18.1-openshift\"]\n",
		"registry hosts": "templates:\n  allowedImages: [\"localhost/x/*\", \"registry:5000/x/*\", \"docker.io/org/*\", " +
			"\"registry.example.com/t/*\", \"localhost:5000/x:1\"]\n",
		"locked name only":     "templates:\n  base: {lockedEnv: [OPEN_TERMINAL_SETUP_SCRIPT]}\n",
		"reserved locked name": "templates:\n  base: {lockedEnv: [PATH]}\n",
		"64 names in merge":    "defaults: {env: {A: a, B: b}}\ntemplates:\n  base: {env: {A: x, C: c}}\n",
		"strict defaults with a choice": "defaults: {network: {egress: none}}\n" +
			"templates:\n  defaultNetworkProfile: none\n",
		"strict defaults with internet": "defaults: {network: {egress: none}}\n" +
			"templates:\n  defaultNetworkProfile: internet\n",
		"strict defaults, no key": "defaults: {network: {egress: none}}\n",
		"model scope":             "templates:\n  scopes: [model]\n",
		"maximum CPU":             "templates:\n  limits: {cpu: 1000000}\n",
		"times and reset in base": "templates:\n  base: {idleTimeout: 0, maxLifetime: 2h, reset: {schedule: none}}\n",
		"internet with DNS":       "templates:\n  networkProfiles: {internet: {dns: true}}\n",
		"none with no DNS":        "templates:\n  networkProfiles: {none: {egress: none, dns: false}}\n  defaultNetworkProfile: none\n",
		"storage size in base":    "templates:\n  base: {storage: {size: 5Gi}}\n",
	}
	for name, file := range cases {
		if _, err := Parse([]byte(file + onePolicy)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// An error of base, or of the merge of the defaults and base, has the
// line of the key base (section 4).
func TestTemplateBaseErrorsHaveTheLineOfTheKey(t *testing.T) {
	cases := map[string]string{
		"error of base":      "templates:\n  enabled: true\n  base:\n    idleTimeout: 1h\n    env: {PATH: /x}\n",
		"error of the merge": "defaults:\n  resources: {limits: {memory: 1Gi}}\ntemplates:\n  base:\n    resources: {requests: {memory: 2Gi}}\n",
		"limits in base":     "templates:\n  enabled: true\n  base:\n    resources:\n      limits: {cpu: 1}\n",
		"storage type":       "templates:\n  enabled: true\n  base:\n    storage:\n      type: ephemeral\n",
	}
	want := map[string]string{"error of base": "line 3:", "error of the merge": "line 4:", "limits in base": "line 3:", "storage type": "line 3:"}
	for name, file := range cases {
		_, err := Parse([]byte(file + onePolicy))
		if err == nil || !strings.HasPrefix(err.Error(), want[name]) {
			t.Errorf("%s: error = %v, want the prefix %q", name, err, want[name])
		}
	}
}

// The policy of a user template can have 64 variables of the template and
// 64 of the defaults and base. A file policy has a maximum of 64.
func TestUserTemplateVariables(t *testing.T) {
	env := func(n int) map[string]string {
		m := map[string]string{}
		for i := 0; i < n; i++ {
			m[fmt.Sprintf("V%d", i)] = "v"
		}
		return m
	}
	p := Policy{ID: "a", Name: "A", Scope: scope.KindUser, UserTemplate: true, Spec: Spec{Env: env(128)}}
	p.Complete()
	if err := p.Validate(); err != nil {
		t.Errorf("user template with 128 variables: %v", err)
	}
	p.Env = env(129)
	if err := p.Validate(); err == nil {
		t.Error("user template with 129 variables: no error")
	}
	p.UserTemplate = false
	p.Env = env(65)
	if err := p.Validate(); err == nil {
		t.Error("file policy with 65 variables: no error")
	}
	p.Env = env(64)
	if err := p.Validate(); err != nil {
		t.Errorf("file policy with 64 variables: %v", err)
	}
	var items []string
	for i := 0; i < 65; i++ {
		items = append(items, fmt.Sprintf("V%d: v", i))
	}
	if _, err := Parse([]byte("policies:\n  - {id: a, name: A, scope: user, env: {" + strings.Join(items, ", ") + "}}\n")); err == nil {
		t.Error("file with a policy of 65 variables: no error")
	}
}

// The exported rules of the variables agree with validateEnv.
func TestExportedVariableRules(t *testing.T) {
	names := ReservedEnvNames()
	if len(names) != len(reservedEnv) || !slices.IsSorted(names) {
		t.Errorf("ReservedEnvNames = %v", names)
	}
	for _, name := range names {
		if !ReservedEnv(name) || validateEnv(map[string]string{name: "1"}, MaxEnvVariables) == nil {
			t.Errorf("%s is not reserved", name)
		}
	}
	if ReservedEnv("OPEN_TERMINAL_SETUP_SCRIPT") || ReservedEnv("OPEN_TERMINAL_LOG_DIR") {
		t.Error("a name that a user template can set is reserved")
	}
	for value, want := range map[string]bool{"1": true, "300": true, "301": false, "0": false, "": false, "1s": false, "+1": false, "1000000": false} {
		if ValidExecuteTimeout(value) != want {
			t.Errorf("ValidExecuteTimeout(%q) = %v", value, !want)
		}
		if got := validateEnv(map[string]string{ExecuteTimeoutEnv: value}, MaxEnvVariables) == nil; got != want {
			t.Errorf("validateEnv with %s=%q: valid = %v", ExecuteTimeoutEnv, value, got)
		}
	}
	for name, want := range map[string]bool{"A": true, "_a1": true, "1A": false, "A-B": false, "": false, strings.Repeat("A", 128): true, strings.Repeat("A", 129): false} {
		if ValidEnvName(name) != want {
			t.Errorf("ValidEnvName(%q) = %v", name, !want)
		}
	}
	for image, want := range map[string]bool{"registry.example/a:1": true, "a": true, "a b": false, "-a": false, "registry.example/" + strings.Repeat("a", 495): true, "registry.example/" + strings.Repeat("a", 496): false} {
		if ValidImage(image) != want {
			t.Errorf("ValidImage(%q) = %v", image, !want)
		}
	}
}

// Complete, Clone, and Overlay are exported for internal/template. The
// sequence defaults, base, template gives the values of base over the
// values of the defaults.
func TestCloneOverlayComplete(t *testing.T) {
	defaults := Spec{Env: map[string]string{"A": "d", "B": "d"}, Resources: corev1.ResourceRequirements{
		Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1")}}}
	merged := defaults.Clone()
	merged.Overlay(Spec{Env: map[string]string{"B": "b"}, RuntimeClassName: "gvisor"})
	merged.Env["C"] = "c"
	if defaults.Env["B"] != "d" || len(defaults.Env) != 2 {
		t.Errorf("the overlay changed the defaults: %v", defaults.Env)
	}
	p := Policy{ID: "a", Name: "A", Scope: scope.KindChat, Spec: merged}
	p.Complete()
	if p.Env["A"] != "d" || p.Env["B"] != "b" || p.RuntimeClassName != "gvisor" || p.Storage.Type != StorageEphemeral ||
		p.Resources.Limits.Cpu().String() != "1" || p.Resources.Limits.Memory().String() != "2Gi" {
		t.Errorf("policy = %+v", p)
	}
}

// A file has only file policies: Lookup gives StatusUsable or StatusAbsent,
// and Synced is always true. The result is a copy.
func TestStoreLookup(t *testing.T) {
	set, err := Parse([]byte("policies:\n  - {id: a, name: A, scope: user, env: {X: y}}\n"))
	if err != nil {
		t.Fatal(err)
	}
	s := NewStore(set)
	p, status := s.Lookup("a")
	if status != StatusUsable || p.ID != "a" || p.UserTemplate {
		t.Errorf("Lookup(a) = %+v, %d", p, status)
	}
	p.Env["X"] = "changed"
	if again, _ := s.Lookup("a"); again.Env["X"] != "y" {
		t.Error("Lookup returns the policy of the set, not a copy")
	}
	if p, status := s.Lookup("b"); status != StatusAbsent || p.ID != "" {
		t.Errorf("Lookup(b) = %+v, %d, want the zero value and absent", p, status)
	}
	if !s.Synced() || !set.Synced() {
		t.Error("Synced is false for a file")
	}
}
