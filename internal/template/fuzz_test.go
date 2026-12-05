package template

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
)

// fuzzRules are rule values for the fuzz test and for the property test.
var fuzzRules = []string{
	testRules,
	"templates: {}\n",
	"defaults:\n  resources:\n    requests: {cpu: 3, memory: 6Gi, ephemeral-storage: 3Gi}\n    limits: {cpu: 4, memory: 8Gi, ephemeral-storage: 4Gi}\n  storage: {size: 50Gi}\n" +
		"templates:\n  scopes: [user, chat, model, shared]\n  limits: {cpu: 0.001, memory: 16Mi, storage: 1Mi}\n  allowedImages: [\"registry.example/*\"]\n",
	"defaults: {network: {egress: none}, env: {A: a}}\n" +
		"templates:\n  limits: {cpu: 1000000, memory: 1Ei, storage: 1Ei}\n  defaultNetworkProfile: none\n  base: {env: {B: b}, lockedEnv: [C], resources: {requests: {memory: 1Gi}}}\n",
}

// fuzzRulesValues makes the rules once for each test.
func fuzzRulesValues(t testing.TB) []Rules {
	out := make([]Rules, len(fuzzRules))
	for i, file := range fuzzRules {
		out[i] = rulesOf(t, file)
	}
	return out
}

// checkPolicy examines the result of Rules.Policy: each policy with no
// violation, or with a violation that has Held at false, passes
// policy.Validate. No limit and no storage size is more than the maximums.
func checkPolicy(t *testing.T, r Rules, d Data) {
	t.Helper()
	p, v := r.Policy(testID, d)
	if v == nil || !v.Held {
		if err := p.Validate(); err != nil {
			t.Fatalf("data %+v, violation %+v: the policy is not valid: %v", d, v, err)
		}
	}
	if v != nil && (v.Field == "" || !strings.HasPrefix(v.Text, v.Field+": ") || len(v.Text) > 256) {
		t.Fatalf("data %+v: violation %+v", d, v)
	}
	l := r.Limits()
	if p.Resources.Limits.Cpu().Cmp(l.CPU) > 0 || p.Resources.Limits.Memory().Cmp(l.Memory) > 0 || p.Storage.Size.Cmp(l.Storage) > 0 {
		t.Fatalf("data %+v: limits %v and storage %s, more than the maximums %+v", d, p.Resources.Limits, p.Storage.Size.String(), l)
	}
	for name, request := range p.Resources.Requests {
		if limit, ok := p.Resources.Limits[name]; ok && request.Cmp(limit) > 0 {
			t.Fatalf("data %+v: the request for %s is more than the limit", d, name)
		}
	}
	if !p.UserTemplate {
		t.Fatalf("data %+v: UserTemplate is false", d)
	}
}

// Hostile data: no panic, and each policy agrees with the rules.
func FuzzRulesPolicy(f *testing.F) {
	for _, body := range []string{
		`{"name":"T","scope":"user","cpu_limit":"0.5","memory_limit":"512Mi","storage":"1Gi","network_profile":"none","env":{"A":"1"}}`,
		`{"name":"T","scope":null,"image":"registry.example/terminals/x:1","cpu_limit":0.5}`,
		`{"name":"T","scope":"model","memory_limit":"9Ei","storage":"1e9","env":{"PATH":"/x","TEAM":"x"}}`,
		`{"name":" ","scope":"team"}`,
		`{"name":"T","cpu_limit":"99999999999999999999999999","memory_limit":"0.5","storage":"-1Gi"}`,
		`{"name":"T","env":{"OPEN_TERMINAL_EXECUTE_TIMEOUT":"301","A":"\u0000"}}`,
		`{"name":"T","network_profile":"gone","image":"*"}`,
		`[]`,
	} {
		f.Add([]byte(body))
	}
	var rules []Rules
	f.Fuzz(func(t *testing.T, body []byte) {
		if rules == nil {
			rules = fuzzRulesValues(t)
		}
		d, v := ParseData(body)
		if v != nil {
			return
		}
		for _, r := range rules {
			checkPolicy(t, r, d)
		}
	})
}

// A property test: for each data and each valid rules value, no limit and
// no storage size of the policy is more than the maximums, and the policy
// passes policy.Validate. The data comes from values at the limits.
func TestPolicyNeverExceedsTheLimits(t *testing.T) {
	rules := fuzzRulesValues(t)
	scopes := []*string{nil, text("user"), text("chat"), text("model"), text("shared")}
	cpus := []*string{nil, text("0.001"), text("0.5"), text("1"), text("2"), text("4"), text("1000000"), text("1000001"), text("0"), text("x")}
	sizes := []*string{nil, text("1"), text("1Mi"), text("16Mi"), text("1Gi"), text("4Gi"), text("1Ei"), text("2Ei"), text("9Ei"), text("1500m")}
	profiles := []*string{nil, text("internet"), text("none"), text("databases"), text("gone")}
	images := []*string{nil, text("registry.example/terminals/x"), text("registry.example/x"), text("x")}
	envs := []map[string]string{nil, {"A": "1"}, {"PATH": "x"}, {"B": "x"}, {"OPEN_TERMINAL_EXECUTE_TIMEOUT": "10"}}
	pick := func(rnd *rand.Rand, list []*string) *string { return list[rnd.Intn(len(list))] }
	rnd := rand.New(rand.NewSource(1))
	for i := 0; i < 5000; i++ {
		d := Data{
			Name:           fmt.Sprintf("T%d", i),
			Scope:          pick(rnd, scopes),
			Image:          pick(rnd, images),
			CPULimit:       pick(rnd, cpus),
			MemoryLimit:    pick(rnd, sizes),
			Storage:        pick(rnd, sizes),
			NetworkProfile: pick(rnd, profiles),
			Env:            envs[rnd.Intn(len(envs))],
		}
		for _, r := range rules {
			checkPolicy(t, r, d)
		}
	}
	// The ephemeral storage request of the defaults is also not more than
	// its limit.
	p := policyOf(t, rules[2], valid())
	if p.Resources.Requests.StorageEphemeral().Cmp(p.Resources.Limits[corev1.ResourceEphemeralStorage]) > 0 {
		t.Errorf("requests = %v, limits = %v", p.Resources.Requests, p.Resources.Limits)
	}
}
