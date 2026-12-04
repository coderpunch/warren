package api

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/coderpunch/warren/internal/policy"
)

// Run with -race. Requests at the same time read the storage size of one
// policy. 8Gi is a size for which the parser keeps no text.
func TestTemplateRequestsAtTheSameTime(t *testing.T) {
	set, err := policy.Parse([]byte("policies:\n  - {id: a, name: A, scope: user, storage: {size: 8Gi}}\n"))
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{Policies: policy.NewStore(set), DefaultImage: "registry.example/default:1"}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/terminals/templates/a", nil))
			if rec.Code != 200 {
				t.Errorf("status = %d", rec.Code)
			}
		}()
	}
	close(start)
	wg.Wait()
}

// Open WebUI shows the CPU limit as the text that warren sends.
func TestTemplateCPULimitIsAShortDecimalNumber(t *testing.T) {
	for cpu, want := range map[string]string{
		"700m": "0.7", "0.3": "0.3", "600m": "0.6", "1100m": "1.1", "500m": "0.5", "2": "2", "1m": "0.001", "1500m": "1.5",
	} {
		set, err := policy.Parse([]byte("policies:\n  - {id: a, name: A, scope: user, resources: {limits: {cpu: " + cpu + "}}}\n"))
		if err != nil {
			t.Fatal(err)
		}
		h := &Handler{Policies: set}
		_, out := do(h, "GET", base+"a", "")
		data, _ := out["data"].(map[string]any)
		if data["cpu_limit"] != want {
			t.Errorf("cpu %s: cpu_limit = %v, want %s", cpu, data["cpu_limit"], want)
		}
	}
}

// minutesOf returns the two time fields of the data of one template. The
// numbers are json.Number, thus a test can see that they are integers.
func minutesOf(t *testing.T, h *Handler, id string) (idle, life json.Number) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/terminals/templates/"+id, nil))
	var out struct {
		Data map[string]any `json:"data"`
	}
	dec := json.NewDecoder(bytes.NewReader(rec.Body.Bytes()))
	dec.UseNumber()
	if rec.Code != 200 || dec.Decode(&out) != nil {
		t.Fatalf("%s: status %d, body %s", id, rec.Code, rec.Body)
	}
	idle, _ = out.Data["idle_timeout_minutes"].(json.Number)
	life, _ = out.Data["max_lifetime_minutes"].(json.Number)
	return idle, life
}

// The template data shows the idle time and the maximum lifetime in
// effect, in whole minutes rounded up. A policy that sets no value has the
// value of the flag.
func TestTemplateTimes(t *testing.T) {
	set, err := policy.Parse([]byte(`
policies:
  - {id: life-90m, name: A, scope: user, maxLifetime: 90m}
  - {id: life-90s, name: B, scope: user, maxLifetime: 90s}
  - {id: no-key, name: C, scope: user}
  - {id: life-0, name: D, scope: user, maxLifetime: 0}
  - {id: idle-0, name: E, scope: user, idleTimeout: 0}
  - {id: idle-45s, name: F, scope: user, idleTimeout: 45s}
`))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		id                     string
		idleFlag, lifeFlag     time.Duration
		wantIdle, wantLifetime string
	}{
		{"life-90m", 30 * time.Minute, 0, "30", "90"},
		{"life-90s", 30 * time.Minute, 0, "30", "2"},
		{"no-key", 30 * time.Minute, 0, "30", "0"},
		{"no-key", 30 * time.Minute, 8 * time.Hour, "30", "480"},
		{"life-0", 30 * time.Minute, 8 * time.Hour, "30", "0"},
		{"idle-0", 30 * time.Minute, 0, "0", "0"},
		{"idle-45s", 30 * time.Minute, 0, "1", "0"},
		{"no-key", 0, 0, "0", "0"},
	}
	for _, c := range cases {
		h := &Handler{Policies: set, IdleTimeout: c.idleFlag, MaxLifetime: c.lifeFlag}
		idle, life := minutesOf(t, h, c.id)
		if idle.String() != c.wantIdle || life.String() != c.wantLifetime {
			t.Errorf("%s with the flags %s and %s: idle_timeout_minutes = %q, max_lifetime_minutes = %q, want %s and %s",
				c.id, c.idleFlag, c.lifeFlag, idle, life, c.wantIdle, c.wantLifetime)
		}
	}

	// A value in the defaults applies to a policy with no key.
	set, err = policy.Parse([]byte("defaults: {maxLifetime: 2h, idleTimeout: 10m}\npolicies:\n  - {id: a, name: A, scope: user}\n"))
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{Policies: set, IdleTimeout: 30 * time.Minute, MaxLifetime: 8 * time.Hour}
	if idle, life := minutesOf(t, h, "a"); idle.String() != "10" || life.String() != "120" {
		t.Errorf("defaults: idle_timeout_minutes = %q, max_lifetime_minutes = %q, want 10 and 120", idle, life)
	}
}

// The two fields are JSON integers in the data of each template of the
// list call and of the read call. They are never null.
func TestTemplateTimesAreIntegers(t *testing.T) {
	inst := &fakeInstances{ready: true}
	h := newHandler(t, inst)
	h.IdleTimeout = 30 * time.Minute
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/terminals/templates", nil))
	var list []struct {
		ID   string                     `json:"id"`
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list) == 0 {
		t.Fatalf("list: %v, %s", err, rec.Body)
	}
	// A JSON integer has only digits: no sign, no fraction, and no
	// exponent. null and a text are not integers.
	integer := regexp.MustCompile(`^[0-9]+$`).Match
	for _, item := range list {
		for _, key := range []string{"idle_timeout_minutes", "max_lifetime_minutes"} {
			if !integer(item.Data[key]) {
				t.Errorf("list: %s: %s = %s, want a JSON integer", item.ID, key, item.Data[key])
			}
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/terminals/templates/"+item.ID, nil))
		var one struct {
			Data map[string]json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &one); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"idle_timeout_minutes", "max_lifetime_minutes"} {
			if !integer(one.Data[key]) {
				t.Errorf("read: %s: %s = %s, want a JSON integer", item.ID, key, one.Data[key])
			}
		}
		if string(one.Data["idle_timeout_minutes"]) != "30" {
			t.Errorf("read: %s: idle_timeout_minutes = %s, want 30", item.ID, one.Data["idle_timeout_minutes"])
		}
	}
}
