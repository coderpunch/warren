package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"

	"github.com/coderpunch/warren/internal/api"
	"github.com/coderpunch/warren/internal/auth"
	"github.com/coderpunch/warren/internal/kube"
	"github.com/coderpunch/warren/internal/metrics"
	"github.com/coderpunch/warren/internal/policy"
	"github.com/coderpunch/warren/internal/server"
	"github.com/coderpunch/warren/internal/template"
)

var base = []string{"--api-key-file", "k", "--policy-file", "p", "--sandbox-namespace", "sandboxes"}

func TestParseFlags(t *testing.T) {
	c, err := parseFlags(base)
	if err != nil {
		t.Fatal(err)
	}
	if c.listen != ":8080" || c.adminListen != ":9090" || c.allowSetCookie || c.logLevel != "info" ||
		c.idleTimeout != 30*time.Minute || c.maxPerUser != 5 || c.sandboxImage != defaultImage ||
		c.maxVolumes != 20 || c.maxVolumesTotal != 0 || c.volumeDelay != 10*time.Minute {
		t.Errorf("defaults = %+v", c)
	}
	// Development mode needs no namespace.
	if _, err := parseFlags([]string{"--api-key-file", "k", "--policy-file", "p", "--dev-upstream-url", "http://x"}); err != nil {
		t.Errorf("development mode: %v", err)
	}
}

func TestParseFlagsRejectsBadCommandLines(t *testing.T) {
	cases := map[string][]string{
		"no key file":                 {"--policy-file", "p", "--sandbox-namespace", "s"},
		"no policy file":              {"--api-key-file", "k", "--sandbox-namespace", "s"},
		"no namespace":                {"--api-key-file", "k", "--policy-file", "p"},
		"negative limit":              append(append([]string{}, base...), "--max-sandboxes-per-user", "-1"),
		"negative time":               append(append([]string{}, base...), "--idle-timeout", "-1s"),
		"negative volume limit":       append(append([]string{}, base...), "--max-volumes-per-user", "-1"),
		"negative total volume limit": append(append([]string{}, base...), "--max-volumes", "-1"),
		"negative delete delay":       append(append([]string{}, base...), "--volume-delete-delay", "-1m"),
		// The flag package stops at "false" and ignores the TLS flags.
		"positional argument": append(append([]string{}, base...), "--allow-set-cookie", "false", "--tls-cert-file", "c", "--tls-key-file", "k"),
		"certificate only":    append(append([]string{}, base...), "--tls-cert-file", "c"),
		"unknown flag":        append(append([]string{}, base...), "--no-such-flag"),
	}
	for name, args := range cases {
		if _, err := parseFlags(args); err == nil {
			t.Errorf("%s: parseFlags gave no error", name)
		}
	}
	c, err := parseFlags(append(append([]string{}, base...), "--allow-set-cookie=false"))
	if err != nil || c.allowSetCookie {
		t.Errorf("--allow-set-cookie=false: %+v, %v", c, err)
	}
}

// The flag --version needs no other flag. The output is the version and
// one line feed, with no other text.
func TestVersionFlag(t *testing.T) {
	if _, err := parseFlags([]string{"--version"}); !errors.Is(err, errVersion) {
		t.Errorf("parseFlags(--version) error = %v, want errVersion", err)
	}
	old := version
	version = "1.2.3"
	defer func() { version = old }()
	var out bytes.Buffer
	printVersion(&out)
	if got := out.String(); got != "1.2.3\n" {
		t.Errorf("printVersion wrote %q, want %q", got, "1.2.3\n")
	}
}

func TestEnvironment(t *testing.T) {
	// An empty variable must not replace a default. An empty listen
	// address means port 80.
	t.Setenv("WARREN_LISTEN", "")
	t.Setenv("WARREN_LOG_LEVEL", "")
	c, err := parseFlags(base)
	if err != nil || c.listen != ":8080" || c.logLevel != "info" {
		t.Errorf("empty variables: %+v, %v", c, err)
	}
	t.Setenv("WARREN_LISTEN", ":7000")
	if c, _ := parseFlags(base); c.listen != ":7000" {
		t.Errorf("WARREN_LISTEN: listen = %q", c.listen)
	}
	for value, want := range map[string]bool{"true": true, "TRUE": true, "1": true, "false": false, "0": false} {
		t.Setenv("WARREN_ALLOW_SET_COOKIE", value)
		c, err := parseFlags(base)
		if err != nil || c.allowSetCookie != want {
			t.Errorf("WARREN_ALLOW_SET_COOKIE=%s: %v, %v", value, c.allowSetCookie, err)
		}
	}
	t.Setenv("WARREN_ALLOW_SET_COOKIE", "")
	t.Setenv("WARREN_IDLE_TIMEOUT", "45m")
	t.Setenv("WARREN_MAX_SANDBOXES_PER_USER", "2")
	t.Setenv("WARREN_MAX_VOLUMES_PER_USER", "7")
	t.Setenv("WARREN_MAX_VOLUMES", "300")
	if c, err := parseFlags(base); err != nil || c.idleTimeout != 45*time.Minute || c.maxPerUser != 2 ||
		c.maxVolumes != 7 || c.maxVolumesTotal != 300 {
		t.Errorf("limits from the environment: %+v, %v", c, err)
	}
	t.Setenv("WARREN_IDLE_TIMEOUT", "soon")
	if _, err := parseFlags(base); err == nil {
		t.Error("a bad duration gave no error")
	}
	t.Setenv("WARREN_IDLE_TIMEOUT", "")
	t.Setenv("WARREN_ALLOW_SET_COOKIE", "yes please")
	if _, err := parseFlags(base); err == nil || !strings.Contains(err.Error(), "WARREN_ALLOW_SET_COOKIE") {
		t.Errorf("bad boolean: error = %v", err)
	}
}

func TestWatchPoliciesReplacesTheSet(t *testing.T) {
	old := reloadInterval
	reloadInterval = 10 * time.Millisecond
	defer func() { reloadInterval = old }()

	path := filepath.Join(t.TempDir(), "policies.yaml")
	write := func(content string) {
		t.Helper()
		// Kubernetes replaces the file of a ConfigMap with a rename.
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, path); err != nil {
			t.Fatal(err)
		}
	}
	first := "policies:\n  - {id: a, name: A, scope: user}\n"
	write(first)
	set, err := policy.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	store := policy.NewStore(set)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go watchPolicies(ctx, path, sha256.Sum256([]byte(first)), store, &template.Source{File: store}, false, 30*time.Minute, 0, slog.New(slog.NewTextHandler(io.Discard, nil)))

	has := func(id string) bool { _, ok := store.Get(id); return ok }
	eventually := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("timeout: %s", what)
	}
	write("policies:\n  - {id: a, name: A, scope: user, users: [alice]}\n  - {id: b, name: B, scope: chat}\n")
	eventually("the new policy", func() bool { return has("b") })
	if p, _ := store.Get("a"); p.Allows("bob") {
		t.Error("the user list of the new file is not in use")
	}
	// A file that is not valid must not replace or remove the policies.
	write("policies:\n  - {id: c, name: C, scope: user, privileged: true}\n")
	time.Sleep(100 * time.Millisecond)
	if !has("a") || !has("b") || has("c") {
		t.Error("a file that is not valid changed the policies")
	}
	// A corrected file comes into use.
	write("policies:\n  - {id: c, name: C, scope: user}\n")
	eventually("the corrected file", func() bool { return has("c") && !has("a") })
}

// The key file changes after warren loaded the keys and before watchKeys
// starts. The new key comes into use, and the removed key goes away.
func TestWatchKeysFindsAChangeBeforeItsStart(t *testing.T) {
	old := reloadInterval
	reloadInterval = 10 * time.Millisecond
	defer func() { reloadInterval = old }()

	keyA, keyB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	path := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(path, []byte(keyA+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	keys, err := auth.LoadKeyFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(keyB+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		watchKeys(ctx, path, keys, slog.New(slog.NewTextHandler(io.Discard, nil)))
	}()
	deadline := time.Now().Add(time.Second)
	for !keys.Match(keyB) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if !keys.Match(keyB) || keys.Match(keyA) {
		t.Errorf("new key accepted = %v, removed key accepted = %v, want true and false", keys.Match(keyB), keys.Match(keyA))
	}
}

// The host name of a pod with hostNetwork is the name of its node, and
// Kubernetes cuts a host name to 63 characters. The pod name from the
// downward API comes first, thus the checks of the warren pod find the pod.
func TestPodName(t *testing.T) {
	node := func() (string, error) { return "node-1", nil }
	for _, c := range []struct {
		config config
		want   string
	}{
		{config{podName: "warren-6f7d8c9b5-x2x4z"}, "warren-6f7d8c9b5-x2x4z"},
		{config{}, "node-1"},
		// The host name of a warren outside the cluster is not a pod name.
		{config{kubeconfig: "k"}, ""},
		{config{podName: "warren-0", kubeconfig: "k"}, "warren-0"},
	} {
		if got, err := networkConfig(c.config, node); err != nil || got.WarrenPodName != c.want {
			t.Errorf("pod name %q, kubeconfig %q: %q, %v, want %q", c.config.podName, c.config.kubeconfig, got.WarrenPodName, err, c.want)
		}
	}
	t.Setenv("WARREN_POD_NAME", "warren-6f7d8c9b5-x2x4z")
	if c, err := parseFlags(base); err != nil || c.podName != "warren-6f7d8c9b5-x2x4z" {
		t.Errorf("WARREN_POD_NAME: pod name = %q, %v", c.podName, err)
	}
	t.Setenv("WARREN_POD_NAME", "")
	if c, err := parseFlags(append(append([]string{}, base...), "--pod-name", "warren-0")); err != nil || c.podName != "warren-0" {
		t.Errorf("--pod-name: pod name = %q, %v", c.podName, err)
	}
}

// The reads that confirm a pod must not wait for a limit of the request rate:
// each one has a time limit of 2 seconds. With the limit of the other client,
// 400 requests need 6 seconds.
func TestConfirmClientHasNoRateLimit(t *testing.T) {
	const reads = 400
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"kind":"Pod","apiVersion":"v1","metadata":{"name":"p","uid":"u"}}`)
	}))
	defer srv.Close()
	restConfig := &rest.Config{Host: srv.URL, UserAgent: "warren-test"}
	client, confirm, err := kubeClients(restConfig)
	if err != nil {
		t.Fatal(err)
	}
	if client == confirm || restConfig.QPS != 0 {
		t.Errorf("the clients are the same (%v), or the configuration changed: %+v", client == confirm, restConfig.QPS)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	errs := make(chan error, reads)
	for range reads {
		go func() {
			_, err := confirm.CoreV1().Pods("sandboxes").Get(ctx, "p", metav1.GetOptions{})
			errs <- err
		}()
	}
	failed := 0
	for range reads {
		if err := <-errs; err != nil {
			failed++
			t.Logf("read: %v", err)
		}
	}
	if failed > 0 {
		t.Errorf("%d of %d reads failed", failed, reads)
	}
}

// testBackend makes the Kubernetes backend with these flags, for an API server
// at this address.
func testBackend(t *testing.T, server string, args ...string) (*kube.Manager, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "kubeconfig")
	kubeconfig := "apiVersion: v1\nkind: Config\ncurrent-context: c\n" +
		"clusters: [{name: c, cluster: {server: \"" + server + "\"}}]\n" +
		"contexts: [{name: c, context: {cluster: c}}]\n"
	if err := os.WriteFile(path, []byte(kubeconfig), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := parseFlags(slices.Concat(base, []string{"--kubeconfig", path}, args))
	if err != nil {
		t.Fatal(err)
	}
	set, err := policy.Parse([]byte("policies:\n  - {id: a, name: A, scope: user}\n"))
	if err != nil {
		t.Fatal(err)
	}
	return kubeBackend(c, &template.Source{File: policy.NewStore(set)}, slog.New(slog.DiscardHandler), metrics.New("test"))
}

// The backend gets all its clients: kube.New returns an error if one is absent.
// The start of warren does not need an answer of the Kubernetes API here.
func TestKubeBackendHasAllClients(t *testing.T) {
	srv := httptest.NewServer(nil)
	srv.Close()
	if m, err := testBackend(t, srv.URL, "--warren-namespace", "warren-system"); err != nil || m == nil {
		t.Errorf("kubeBackend: %v", err)
	}
}

// Warren examines its own pod at its start: the pod with the name and the
// namespace of the flags. This pod does not have the label of the flag
// --warren-pod-labels, and warren refuses to start.
func TestKubeBackendExaminesItsPod(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/namespaces/warren-system/pods/warren-0" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"kind":"Pod","apiVersion":"v1","metadata":{"name":"warren-0","namespace":"warren-system"}}`)
	}))
	defer srv.Close()
	_, err := testBackend(t, srv.URL, "--warren-namespace", "warren-system", "--pod-name", "warren-0", "--warren-pod-labels", "app=x")
	if want := "the pod of warren does not have the label app=x"; err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("error = %v, want %q", err, want)
	}
}

// The flag --max-lifetime has the time form of Go and a minimum of 1m. The
// flag replaces the variable.
func TestMaxLifetimeFlag(t *testing.T) {
	c, err := parseFlags(base)
	if err != nil || c.maxLifetime != 0 {
		t.Errorf("default: maxLifetime = %s, %v, want 0", c.maxLifetime, err)
	}
	for _, value := range []string{"30s", "-1h", "59s", "7d"} {
		if _, err := parseFlags(append(append([]string{}, base...), "--max-lifetime="+value)); err == nil {
			t.Errorf("--max-lifetime=%s: parseFlags gave no error", value)
		}
	}
	for value, want := range map[string]time.Duration{"0": 0, "1m": time.Minute, "8h": 8 * time.Hour} {
		c, err := parseFlags(append(append([]string{}, base...), "--max-lifetime="+value))
		if err != nil || c.maxLifetime != want {
			t.Errorf("--max-lifetime=%s: maxLifetime = %s, %v, want %s", value, c.maxLifetime, err, want)
		}
	}
	t.Setenv("WARREN_MAX_LIFETIME", "2h")
	if c, err := parseFlags(base); err != nil || c.maxLifetime != 2*time.Hour {
		t.Errorf("WARREN_MAX_LIFETIME=2h: maxLifetime = %s, %v", c.maxLifetime, err)
	}
	if c, err := parseFlags(append(append([]string{}, base...), "--max-lifetime=3h")); err != nil || c.maxLifetime != 3*time.Hour {
		t.Errorf("WARREN_MAX_LIFETIME=2h and --max-lifetime=3h: maxLifetime = %s, %v, want 3h", c.maxLifetime, err)
	}
	for _, value := range []string{"30s", "-1h", "7d"} {
		t.Setenv("WARREN_MAX_LIFETIME", value)
		if _, err := parseFlags(base); err == nil {
			t.Errorf("WARREN_MAX_LIFETIME=%s: parseFlags gave no error", value)
		}
	}
}

// shortLifetimeRecords returns the warnings of warnShortLifetime for a
// policy file and the two flag values.
func shortLifetimeRecords(t *testing.T, file string, idleTimeout, maxLifetime time.Duration) []map[string]any {
	t.Helper()
	set, err := policy.Parse([]byte(file))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	warnShortLifetime(slog.New(slog.NewJSONHandler(&out, nil)), set.List(), idleTimeout, maxLifetime)
	return records(t, &out, shortLifetimeText)
}

const shortLifetimeText = "the maximum lifetime of a policy is less than its idle time. The idle time never applies."

// records returns the JSON log records with the message msg.
func records(t *testing.T, r io.Reader, msg string) []map[string]any {
	t.Helper()
	var list []map[string]any
	dec := json.NewDecoder(r)
	for dec.More() {
		var rec map[string]any
		if err := dec.Decode(&rec); err != nil {
			t.Fatal(err)
		}
		if rec["msg"] == msg {
			list = append(list, rec)
		}
	}
	return list
}

func TestShortLifetimeWarning(t *testing.T) {
	const idle = 30 * time.Minute
	list := shortLifetimeRecords(t, "policies:\n  - {id: a, name: A, scope: user, maxLifetime: 10m, idleTimeout: 30m}\n  - {id: b, name: B, scope: user}\n", idle, 0)
	if len(list) != 1 || list[0]["policy"] != "a" || list[0]["maxLifetime"] != "10m0s" || list[0]["idleTimeout"] != "30m0s" || list[0]["level"] != "WARN" {
		t.Errorf("maxLifetime 10m, idleTimeout 30m: records %v, want one warning for the policy a", list)
	}
	// A value in effect can come from a flag.
	if list := shortLifetimeRecords(t, "policies:\n  - {id: a, name: A, scope: user, maxLifetime: 10m}\n", idle, 0); len(list) != 1 || list[0]["policy"] != "a" {
		t.Errorf("maxLifetime 10m and the default idle time: records %v, want one warning", list)
	}
	if list := shortLifetimeRecords(t, "policies:\n  - {id: a, name: A, scope: user, idleTimeout: 2h}\n", idle, time.Hour); len(list) != 1 || list[0]["policy"] != "a" {
		t.Errorf("idleTimeout 2h and --max-lifetime=1h: records %v, want one warning", list)
	}
	// A value in the defaults applies.
	if list := shortLifetimeRecords(t, "defaults: {maxLifetime: 10m}\npolicies:\n  - {id: a, name: A, scope: user}\n", idle, 0); len(list) != 1 {
		t.Errorf("defaults.maxLifetime 10m: records %v, want one warning", list)
	}
	for name, c := range map[string]struct {
		file        string
		maxLifetime time.Duration
	}{
		"default configuration": {"policies:\n  - {id: a, name: A, scope: user}\n", 0},
		"maxLifetime 0":         {"policies:\n  - {id: a, name: A, scope: user, maxLifetime: 0}\n", time.Minute},
		"idleTimeout 0":         {"policies:\n  - {id: a, name: A, scope: user, idleTimeout: 0, maxLifetime: 10m}\n", 0},
		"longer maxLifetime":    {"policies:\n  - {id: a, name: A, scope: user, maxLifetime: 1h, idleTimeout: 30m}\n", 0},
		"same times":            {"policies:\n  - {id: a, name: A, scope: user, maxLifetime: 30m}\n", 0},
	} {
		if list := shortLifetimeRecords(t, c.file, idle, c.maxLifetime); len(list) != 0 {
			t.Errorf("%s: records %v, want no warning", name, list)
		}
	}
}

// After a change of the policy file, watchPolicies writes the warnings of
// the new file.
func TestWatchPoliciesWarnsShortLifetime(t *testing.T) {
	old := reloadInterval
	reloadInterval = 10 * time.Millisecond
	defer func() { reloadInterval = old }()

	path := filepath.Join(t.TempDir(), "policies.yaml")
	first := "policies:\n  - {id: a, name: A, scope: user}\n"
	if err := os.WriteFile(path, []byte(first), 0o600); err != nil {
		t.Fatal(err)
	}
	set, err := policy.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	store := policy.NewStore(set)
	out := &syncBuffer{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		watchPolicies(ctx, path, sha256.Sum256([]byte(first)), store, &template.Source{File: store}, false, 30*time.Minute, time.Hour, slog.New(slog.NewJSONHandler(out, nil)))
	}()
	second := "policies:\n  - {id: a, name: A, scope: user}\n  - {id: b, name: B, scope: user, maxLifetime: 10m}\n"
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(second), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := store.Get("b"); ok {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	list := records(t, strings.NewReader(out.String()), shortLifetimeText)
	if len(list) != 1 || list[0]["policy"] != "b" {
		t.Errorf("records %v, want one warning for the policy b", list)
	}
}

// syncBuffer is a buffer that two goroutines can use.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// fakeDrainer records the context of the Drain call. It returns the error
// of the context at its end, or nil at once.
type fakeDrainer struct {
	wait     bool
	deadline time.Time
	calls    int
}

func (f *fakeDrainer) Drain(ctx context.Context) error {
	f.calls++
	f.deadline, _ = ctx.Deadline()
	if !f.wait {
		return nil
	}
	<-ctx.Done()
	return ctx.Err()
}

// drainResets calls Drain with a context that ends after the wait. The
// channel closes after the return of Drain. A Drain that does not end in
// that time gives a warning.
func TestDrainResets(t *testing.T) {
	const text = "some scheduled resets did not complete in time"
	for _, wait := range []bool{false, true} {
		var out syncBuffer
		d := &fakeDrainer{wait: wait}
		start := time.Now()
		select {
		case <-drainResets(d, 50*time.Millisecond, slog.New(slog.NewJSONHandler(&out, nil))):
		case <-time.After(10 * time.Second):
			t.Fatal("the channel did not close")
		}
		if d.calls != 1 {
			t.Errorf("Drain calls = %d, want 1", d.calls)
		}
		if d.deadline.Before(start.Add(50*time.Millisecond)) || d.deadline.After(time.Now().Add(50*time.Millisecond)) {
			t.Errorf("deadline of the context = %s after the call, want 50ms", d.deadline.Sub(start))
		}
		list := records(t, strings.NewReader(out.String()), text)
		if wait && (len(list) != 1 || list[0]["level"] != "WARN") {
			t.Errorf("Drain with an error: records %v, want one warning", list)
		}
		if !wait && len(list) != 0 {
			t.Errorf("Drain with no error: records %v, want no warning", list)
		}
	}
	if resetDrainWait != 45*time.Second {
		t.Errorf("resetDrainWait = %s, want 45s", resetDrainWait)
	}
}

// Requests that warren cuts at its stop: each request has its audit record
// when stopRequests returns. The process then ends.
func TestStopRequestsWaitsForTheAuditRecords(t *testing.T) {
	const requests = 20
	key := strings.Repeat("a", 64)
	keys, err := auth.NewKeys([]string{key})
	if err != nil {
		t.Fatal(err)
	}
	out := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(out, nil))
	started := make(chan struct{}, requests)
	handler := &server.Server{Keys: keys, Logger: logger, API: http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-r.Context().Done()
		// A handler needs some time after the end of its connection.
		time.Sleep(100 * time.Millisecond)
	})}
	srv := httptest.NewServer(handler)
	defer srv.Close()
	var clients sync.WaitGroup
	defer clients.Wait()
	for range requests {
		clients.Go(func() {
			req, _ := http.NewRequest(http.MethodGet, srv.URL+api.Prefix+"templates", nil)
			req.Header.Set("Authorization", "Bearer "+key)
			if resp, err := http.DefaultClient.Do(req); err == nil {
				_ = resp.Body.Close()
			}
		})
	}
	for range requests {
		<-started
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	stopRequests(ctx, srv.Config, handler, logger)
	if n := len(records(t, strings.NewReader(out.String()), "access")); n != requests {
		t.Errorf("audit records after the stop = %d, want %d", n, requests)
	}
}

// The help text of --volume-delete-delay names the scheduled reset.
func TestVolumeDeleteDelayHelp(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w
	_, err = parseFlags([]string{"-h"})
	os.Stderr = old
	_ = w.Close()
	out, _ := io.ReadAll(r)
	_ = r.Close()
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("parseFlags(-h) error = %v, want flag.ErrHelp", err)
	}
	const want = "after a start of warren and after a change of the policy file, delete no volume and do no scheduled reset for this time"
	if !strings.Contains(string(out), "-volume-delete-delay duration\n    \t"+want+" (default ") {
		t.Errorf("help text:\n%s\nwant the text %q for --volume-delete-delay", out, want)
	}
}
