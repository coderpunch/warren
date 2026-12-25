package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/coderpunch/warren/internal/backend"
	"github.com/coderpunch/warren/internal/kubetest"
	"github.com/coderpunch/warren/internal/policy"
	"github.com/coderpunch/warren/internal/template"
)

// More template IDs in the form of a UUID.
const (
	idNew  = "5b0e2f4c-3a59-4c1e-9a3e-1c2d3e4f5a6b"
	idFile = "6b0e2f4c-3a59-4c1e-9a3e-1c2d3e4f5a6b"
)

// lockedName64 and lockedName65 are locked names of 64 and of 65 bytes.
var (
	lockedName64 = "LOCKED_" + strings.Repeat("A", 57)
	lockedName65 = "LOCKED_" + strings.Repeat("A", 58)
)

// writeRules are the template rules of the tests of the write calls. The
// file policy idFile has an ID in the form of a UUID.
func writeRules(maxTemplates string) string {
	return `
defaults:
  env: {GREETING: hello}
templates:
  enabled: true
  maxTemplates: ` + maxTemplates + `
  limits: {cpu: 2, memory: 4Gi, storage: 10Gi}
  allowedImages: ["registry.example/terminals/*"]
  base:
    idleTimeout: 30m
    maxLifetime: 8h
    env: {TEAM: blue}
    lockedEnv: [` + lockedName64 + `, ` + lockedName65 + `]
policies:
  - {id: personal, name: Personal, scope: user}
  - {id: ` + idFile + `, name: File, scope: user}
`
}

// syncBuffer is a buffer for the log records that many goroutines can
// write.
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

// writeEnv is a handler with a template cache on the simulated cluster of
// client-go, with the rules of the API server for the ConfigMaps
// (kubetest.Strict). The cache has a usable, a blocked, a held, and a
// deleting template.
type writeEnv struct {
	t      *testing.T
	client *fake.Clientset
	server *kubetest.Strict
	source *template.Source
	inst   *fakeInstances
	logs   *syncBuffer
	h      *Handler
	run    func()
}

var configMapResource = schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}

// newWriteEnv makes the environment. With run, the template cache is
// complete when the function returns.
func newWriteEnv(t *testing.T, maxTemplates string, run bool) *writeEnv {
	t.Helper()
	set, err := policy.Parse([]byte(writeRules(maxTemplates)))
	if err != nil {
		t.Fatal(err)
	}
	rules := template.NewRules(set.TemplateRules())
	deleting := storedTemplate(idDeleting, `{"version": 1, "data": {"name": "Gone"}}`)
	deleting.Annotations = map[string]string{template.AnnotationDeleting: "2026-01-01T00:00:00Z"}
	objects := []runtime.Object{
		storedTemplate(idUsable, `{"version": 1, "data": {"name": "Mine", "scope": "user", "image": null, "cpu_limit": "0.50",
			"memory_limit": null, "storage": "2Gi", "network_profile": "none", "env": {"MY_VAR": "x"}}}`),
		storedTemplate(idBlocked, `{"version": 1, "data": {"name": "Big", "scope": null, "memory_limit": "8Gi"}}`),
		storedTemplate(idHeld, `{"version": 2, "data": {"name": "Future"}}`),
		deleting,
	}
	for _, obj := range objects {
		obj.(*corev1.ConfigMap).ResourceVersion = "1"
	}
	e := &writeEnv{t: t, client: fake.NewSimpleClientset(objects...), logs: &syncBuffer{}}
	// The versions of the API server come after the versions of the
	// objects of the start.
	versions := new(atomic.Int64)
	versions.Store(100)
	e.server = kubetest.NewStrict(e.client, configMapResource, kubetest.Options{Versions: versions})
	logger := slog.New(slog.NewJSONHandler(e.logs, nil))
	store, err := template.NewStore(template.StoreConfig{Client: e.client, Namespace: "sandboxes", Logger: logger}, rules)
	if err != nil {
		t.Fatal(err)
	}
	e.source = &template.Source{File: policy.NewStore(set), Templates: store}
	e.source.SetRules(rules)
	e.inst = &fakeInstances{ready: true, status: "running", objects: map[string][3]int{}, remains: map[string][3]int{}}
	e.h = &Handler{Policies: e.source, Templates: e.source, Instances: e.inst, DefaultImage: "registry.example/default:1",
		IdleTimeout: 10 * time.Minute, Logger: logger}
	e.run = func() {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		store.Run(ctx)
		e.eventually("the template cache is complete", e.source.Synced)
	}
	if run {
		e.run()
	}
	return e
}

func (e *writeEnv) eventually(what string, cond func() bool) {
	e.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			e.t.Fatalf("timeout: %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// call sends a request to the handler.
func (e *writeEnv) call(method, path, body string) (*httptest.ResponseRecorder, map[string]any) {
	return do(e.h, method, path, body)
}

// stored returns the ConfigMap of an ID on the simulated API server, or nil.
func (e *writeEnv) stored(id string) *corev1.ConfigMap {
	obj := e.server.Stored("sandboxes", template.ObjectName(id))
	if obj == nil {
		return nil
	}
	return obj.(*corev1.ConfigMap)
}

// records returns the log records with a message.
func (e *writeEnv) records(msg string) []map[string]any {
	e.t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(e.logs.String()), "\n") {
		if line == "" {
			continue
		}
		var r map[string]any
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			e.t.Fatalf("log line %q: %v", line, err)
		}
		if r["msg"] == msg {
			out = append(out, r)
		}
	}
	return out
}

// writes returns the number of create, update, and delete requests for
// ConfigMaps.
func (e *writeEnv) writes() int {
	n := 0
	for _, a := range e.client.Actions() {
		if a.GetResource().Resource == "configmaps" && (a.GetVerb() == "create" || a.GetVerb() == "update" || a.GetVerb() == "delete" || a.GetVerb() == "patch") {
			n++
		}
	}
	return n
}

// conflictOnce makes the next update of a ConfigMap get the status 409, as
// after a write of a different writer.
func (e *writeEnv) conflictOnce() {
	var done atomic.Bool
	e.client.PrependReactor("update", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		if done.Swap(true) {
			return false, nil, nil
		}
		return true, nil, apierrors.NewConflict(configMapResource.GroupResource(), "x", errors.New("the object has been modified"))
	})
}

// makeBody is the body of a make call.
func makeBody(id, data string) string { return `{"id": "` + id + `", "data": ` + data + `}` }

// validData is valid data of a new template.
const validData = `{"name": "New", "scope": "user", "image": "registry.example/terminals/a:1", "cpu_limit": "0.50",
	"memory_limit": "512Mi", "storage": null, "network_profile": "none", "env": {"MY_VAR": "x"}}`

// expect examines the status, the header Retry-After, and the detail of a
// reply.
func expect(t *testing.T, name string, rec *httptest.ResponseRecorder, out map[string]any, status int, retry, detail string) {
	t.Helper()
	if rec.Code != status || rec.Header().Get("Retry-After") != retry || (detail != "" && out["detail"] != detail) {
		t.Errorf("%s: %d, Retry-After %q, %s; want %d, %q, %q", name, rec.Code, rec.Header().Get("Retry-After"), rec.Body, status, retry, detail)
	}
}

// Each row of the table of the make call (docs/specs/06-writable-templates.md,
// section 5.2) up to the write.
func TestCreateTemplateRefusals(t *testing.T) {
	big := makeBody(idNew, `{"name": "x", "env": {"A": "`+strings.Repeat("a", maxTemplateBody)+`"}}`)
	for _, c := range []struct {
		name    string
		body    string
		objects [3]int
		status  int
		detail  string
		field   string
	}{
		{"body is not JSON", `id=x`, [3]int{}, 400, template.TextBody, ""},
		{"body is a list", `[]`, [3]int{}, 400, template.TextBody, ""},
		{"body is null", `null`, [3]int{}, 400, template.TextBody, ""},
		{"no data", `{"id": "` + idNew + `"}`, [3]int{}, 400, template.TextBody, ""},
		{"data is a list", makeBody(idNew, `[]`), [3]int{}, 400, template.TextBody, ""},
		{"data is null", makeBody(idNew, `null`), [3]int{}, 400, template.TextBody, ""},
		{"data is a string", makeBody(idNew, `"x"`), [3]int{}, 400, template.TextBody, ""},
		{"body is too large", big, [3]int{}, 400, template.TextBody, ""},
		{"text after the object", makeBody(idNew, validData) + ` x`, [3]int{}, 400, template.TextBody, ""},
		{"ID with capital letters", makeBody(strings.ToUpper(idNew), validData), [3]int{}, 422, template.TextID, "id"},
		{"ID is not a UUID", makeBody("Not-A-UUID", validData), [3]int{}, 422, template.TextID, "id"},
		{"ID is a number", `{"id": 5, "data": {"name": "x"}}`, [3]int{}, 422, template.TextID, "id"},
		{"no ID", `{"data": {"name": "x"}}`, [3]int{}, 422, template.TextID, "id"},
		{"ID of a file policy", makeBody(idFile, validData), [3]int{}, 409, template.TextExists, ""},
		{"ID of a usable template", makeBody(idUsable, validData), [3]int{}, 409, template.TextExists, ""},
		{"ID of a held template", makeBody(idHeld, validData), [3]int{}, 409, template.TextExists, ""},
		{"ID of a template in deletion", makeBody(idDeleting, validData), [3]int{}, 409, template.TextExists, ""},
		{"a pod has the ID", makeBody(idNew, validData), [3]int{1, 0, 0}, 409, template.TextObjects, ""},
		{"a volume has the ID", makeBody(idNew, validData), [3]int{0, 1, 0}, 409, template.TextObjects, ""},
		{"a start is in progress", makeBody(idNew, validData), [3]int{0, 0, 1}, 409, template.TextObjects, ""},
		{"value above the limit", makeBody(idNew, `{"name": "x", "memory_limit": "8Gi"}`), [3]int{}, 422,
			"memory_limit: the value must be from 16Mi to 4Gi", "memory_limit"},
		{"wrong type", makeBody(idNew, `{"name": "x", "storage": 5}`), [3]int{}, 422, "storage: the value has the wrong type", "storage"},
		{"name with a space at the end", makeBody(idNew, `{"name": "x "}`), [3]int{}, 422, "", "name"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newWriteEnv(t, "10", true)
			e.inst.objects[idNew] = c.objects
			before := e.writes()
			rec, out := e.call("POST", templatesPath, c.body)
			expect(t, c.name, rec, out, c.status, "", c.detail)
			if e.writes() != before || e.stored(idNew) != nil {
				t.Errorf("the refused call wrote a ConfigMap")
			}
			records := e.records("template write refused")
			if len(records) != 1 {
				t.Fatalf("records template write refused: %v", records)
			}
			r := records[0]
			if r["operation"] != "create" || r["status"] != float64(c.status) || r["log"] != "audit" {
				t.Errorf("record = %v", r)
			}
			if field, _ := r["field"].(string); field != c.field {
				t.Errorf("field of the record = %q, want %q", field, c.field)
			}
			// The template ID is in the record only in the form of a UUID.
			if id, ok := r["template"].(string); ok && !template.ValidID(id) {
				t.Errorf("the record has the ID %q", id)
			}
		})
	}
}

// The make call before the caches are complete, and the maximum number of
// templates. A held template and a template in deletion count.
func TestCreateTemplateCachesAndMaximum(t *testing.T) {
	e := newWriteEnv(t, "4", false)
	rec, out := e.call("POST", templatesPath, makeBody(idNew, validData))
	expect(t, "template cache not complete", rec, out, 503, "5", template.TextNotReady)
	e.run()
	rec, out = e.call("POST", templatesPath, makeBody(idNew, validData))
	expect(t, "maximum", rec, out, 429, "", template.TextMaximum)

	e = newWriteEnv(t, "10", true)
	e.inst.ready = false
	rec, out = e.call("POST", templatesPath, makeBody(idNew, validData))
	expect(t, "pod cache not complete", rec, out, 503, "5", template.TextNotReady)
	if e.stored(idNew) != nil {
		t.Error("the refused call made a ConfigMap")
	}
}

// A make call that Kubernetes refuses. A ConfigMap with the name gives the
// status 409. A different cause gives the status 502 with a fixed text,
// and the text of Kubernetes is only in the log (R14).
func TestCreateTemplateThatKubernetesRefuses(t *testing.T) {
	e := newWriteEnv(t, "10", true)
	e.client.PrependReactor("create", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewAlreadyExists(configMapResource.GroupResource(), template.ObjectName(idNew))
	})
	rec, out := e.call("POST", templatesPath, makeBody(idNew, validData))
	expect(t, "name exists", rec, out, 409, "", template.TextExists)

	e = newWriteEnv(t, "10", true)
	const kubeText = "admission webhook KUBE-TEXT denied the request"
	e.client.PrependReactor("create", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(configMapResource.GroupResource(), template.ObjectName(idNew), errors.New(kubeText+strings.Repeat("x", 400)))
	})
	rec, out = e.call("POST", templatesPath, makeBody(idNew, validData))
	expect(t, "other cause", rec, out, 502, "", template.TextWrite)
	if strings.Contains(rec.Body.String(), "KUBE-TEXT") {
		t.Errorf("the reply has the text of Kubernetes: %s", rec.Body)
	}
	failures := e.records("warren cannot write a user template")
	if len(failures) != 1 || !strings.Contains(failures[0]["error"].(string), "KUBE-TEXT") || len(failures[0]["error"].(string)) > maxErrorText {
		t.Errorf("records of the failure: %v", failures)
	}
	if r := e.records("template write refused"); len(r) != 1 || r[0]["status"] != float64(502) {
		t.Errorf("records template write refused: %v", r)
	}
}

// A successful make call: the reply has the ID of the request and the
// stored data with the two output fields. The ConfigMap has the eight
// fields and not the output fields. A read immediately after the call sees
// the template. The audit record has the fields of section 5.7.
func TestCreateTemplate(t *testing.T) {
	e := newWriteEnv(t, "10", true)
	body := makeBody(idNew, `{"name": "New", "scope": "user", "image": "registry.example/terminals/a:1", "cpu_limit": 0.50,
		"memory_limit": "512Mi", "network_profile": "none", "env": {"MY_VAR": "x", "A_VAR": "y"},
		"idle_timeout_minutes": 0, "max_lifetime_minutes": 0, "unknown": true}`)
	rec, _ := e.call("POST", templatesPath, body)
	if rec.Code != 200 {
		t.Fatalf("make call: %d %s", rec.Code, rec.Body)
	}
	var item struct {
		ID   string                     `json:"id"`
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &item); err != nil || item.ID != idNew {
		t.Fatalf("reply %s: %v", rec.Body, err)
	}
	want := map[string]string{
		"name": `"New"`, "scope": `"user"`, "image": `"registry.example/terminals/a:1"`, "cpu_limit": `"0.50"`,
		"memory_limit": `"512Mi"`, "storage": "null", "network_profile": `"none"`, "env": `{"A_VAR":"y","MY_VAR":"x"}`,
		"idle_timeout_minutes": "30", "max_lifetime_minutes": "480",
	}
	for field, value := range want {
		if got := compact(item.Data[field]); got != value {
			t.Errorf("reply: %s is %s, want %s", field, got, value)
		}
	}
	if len(item.Data) != len(want) {
		t.Errorf("reply has the fields %v", item.Data)
	}
	cm := e.stored(idNew)
	if cm == nil {
		t.Fatal("no ConfigMap")
	}
	if cm.Labels[template.LabelKind] != template.KindValue || cm.Labels[template.LabelManagedBy] != template.ManagedByValue {
		t.Errorf("labels = %v", cm.Labels)
	}
	content := cm.Data[template.DataKey]
	for _, absent := range []string{"idle_timeout_minutes", "max_lifetime_minutes", "unknown"} {
		if strings.Contains(content, absent) {
			t.Errorf("the ConfigMap has the field %s: %s", absent, content)
		}
	}
	if !strings.Contains(content, `"cpu_limit":"0.50"`) {
		t.Errorf("the ConfigMap does not keep the text of the number: %s", content)
	}
	// The read after the write, with no event of the informer.
	rec, _ = e.call("GET", templatesPath+"/"+idNew, "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"cpu_limit":"0.50"`) {
		t.Errorf("read after the write: %d %s", rec.Code, rec.Body)
	}
	entry, _ := e.source.Entry(idNew)
	if p := entry.Policy; p.IdleTimeout == nil || *p.IdleTimeout != 30*time.Minute || p.MaxLifetime == nil || *p.MaxLifetime != 8*time.Hour {
		t.Errorf("the policy does not have the times of templates.base: %+v", p)
	}
	records := e.records("template created")
	if len(records) != 1 {
		t.Fatalf("records template created: %v", records)
	}
	r := records[0]
	if r["log"] != "audit" || r["template"] != idNew || r["scope"] != "user" || r["image"] != true || r["network_profile"] != "none" ||
		compactAny(r["variables"]) != `["A_VAR","MY_VAR"]` {
		t.Errorf("record = %v", r)
	}
	if len(e.records("template write refused")) != 0 {
		t.Error("a successful call wrote the record of a refusal")
	}
	// The template counts for the list.
	rec, _ = e.call("GET", templatesPath, "")
	if !strings.Contains(rec.Body.String(), idNew) {
		t.Errorf("the list does not have the new template: %s", rec.Body)
	}
}

// compactAny writes a value as compact JSON.
func compactAny(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

// A make call with the ID of objects of a previous template gets the
// status 409, and makes no ConfigMap. After the objects are gone, the same
// call is successful (R16).
func TestCreateTemplateAfterTheObjectsAreGone(t *testing.T) {
	e := newWriteEnv(t, "10", true)
	e.inst.objects[idNew] = [3]int{1, 1, 0}
	rec, out := e.call("POST", templatesPath, makeBody(idNew, validData))
	expect(t, "objects", rec, out, 409, "", template.TextObjects)
	if e.stored(idNew) != nil {
		t.Fatal("the refused call made a ConfigMap")
	}
	delete(e.inst.objects, idNew)
	if rec, _ := e.call("POST", templatesPath, makeBody(idNew, validData)); rec.Code != 200 || e.stored(idNew) == nil {
		t.Errorf("make call after the objects are gone: %d %s", rec.Code, rec.Body)
	}
}

// The objects of a file policy that has or had the ID: the make call counts
// them, and the change of the scope does not (section 7.3).
func TestObjectsOfAFilePolicyWithTheID(t *testing.T) {
	e := newWriteEnv(t, "10", true)
	e.inst.fileObjects = map[string][3]int{idNew: {0, 1, 0}, idUsable: {1, 1, 0}}
	rec, out := e.call("POST", templatesPath, makeBody(idNew, validData))
	expect(t, "make", rec, out, 409, "", template.TextObjects)
	if e.stored(idNew) != nil {
		t.Error("the refused call made a ConfigMap")
	}
	if rec, _ := e.call("PATCH", templatesPath+"/"+idUsable, `{"scope": "chat"}`); rec.Code != 200 {
		t.Errorf("change of the scope: %d %s", rec.Code, rec.Body)
	}
}

// The management API gives the source of the policy to the backend.
func TestOperationsHaveTheSource(t *testing.T) {
	e := newWriteEnv(t, "10", true)
	for i, c := range []struct {
		id   string
		want bool
	}{{idUsable, true}, {idFile, false}, {"personal", false}} {
		if rec, _ := e.call("POST", templatesPath+"/"+c.id+"/reset", `{"user_id": "alice"}`); rec.Code != 200 {
			t.Fatalf("%s: reset = %d %s", c.id, rec.Code, rec.Body)
		}
		if got := e.inst.requests[i].Ref; got.TemplateID != c.id || got.UserTemplate != c.want {
			t.Errorf("%s: ref %+v, want UserTemplate %v", c.id, got, c.want)
		}
	}
}

// Each row of the table of the change call (section 5.3).
func TestChangeTemplateRefusals(t *testing.T) {
	big := `{"env": {"A": "` + strings.Repeat("a", maxTemplateBody) + `"}}`
	for _, c := range []struct {
		name    string
		id      string
		body    string
		objects [3]int
		status  int
		retry   string
		detail  string
		field   string
	}{
		{"file policy", "personal", `{}`, [3]int{}, 403, "", textReadOnly, ""},
		{"file policy with a UUID", idFile, `{}`, [3]int{}, 403, "", textReadOnly, ""},
		{"no template", idNew, `{}`, [3]int{}, 404, "", template.TextNotFound, ""},
		{"not a template ID", "Not-A-UUID", `{}`, [3]int{}, 404, "", template.TextNotFound, ""},
		{"template in deletion", idDeleting, `{}`, [3]int{}, 404, "", template.TextNotFound, ""},
		{"held template", idHeld, `{}`, [3]int{}, 503, "30", template.TextHeld, ""},
		{"body is not JSON", idUsable, `x`, [3]int{}, 400, "", template.TextBody, ""},
		{"body is a list", idUsable, `[]`, [3]int{}, 400, "", template.TextBody, ""},
		{"body is null", idUsable, `null`, [3]int{}, 400, "", template.TextBody, ""},
		{"body is too large", idUsable, big, [3]int{}, 400, "", template.TextBody, ""},
		{"value above the limit", idUsable, `{"cpu_limit": "3"}`, [3]int{}, 422, "", "cpu_limit: the value must be from 0.001 to 2", "cpu_limit"},
		{"scope with no correct value", idUsable, `{"scope": "everyone"}`, [3]int{}, 422, "", "", "scope"},
		{"name null", idUsable, `{"name": null}`, [3]int{}, 422, "", "", "name"},
		{"scope change with a pod", idUsable, `{"scope": "chat"}`, [3]int{1, 0, 0}, 409, "", template.TextScopeChange, ""},
		{"scope change with a volume", idUsable, `{"scope": null}`, [3]int{0, 1, 0}, 409, "", template.TextScopeChange, ""},
		{"scope change with a start", idUsable, `{"scope": "chat"}`, [3]int{0, 0, 1}, 409, "", template.TextScopeChange, ""},
		{"blocked template, scope change with a pod", idBlocked, `{"scope": "user", "memory_limit": null}`, [3]int{1, 0, 0}, 409, "", template.TextScopeChange, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newWriteEnv(t, "10", true)
			e.inst.objects[c.id] = c.objects
			before := e.writes()
			rec, out := e.call("PATCH", templatesPath+"/"+c.id, c.body)
			expect(t, c.name, rec, out, c.status, c.retry, c.detail)
			if e.writes() != before {
				t.Errorf("the refused call wrote a ConfigMap")
			}
			records := e.records("template write refused")
			if len(records) != 1 || records[0]["operation"] != "change" || records[0]["status"] != float64(c.status) {
				t.Fatalf("records template write refused: %v", records)
			}
			if field, _ := records[0]["field"].(string); field != c.field {
				t.Errorf("field of the record = %q, want %q", field, c.field)
			}
		})
	}
}

// A change call before the caches are complete gets the status 503. A
// change call that Kubernetes refuses: a conflict of the resource version
// gets the status 409, a different cause gets the status 502 with a fixed
// text.
func TestChangeTemplateCachesAndKubernetes(t *testing.T) {
	e := newWriteEnv(t, "10", false)
	rec, out := e.call("PATCH", templatesPath+"/"+idUsable, `{}`)
	expect(t, "template cache not complete", rec, out, 503, "5", template.TextNotReady)
	e.run()
	e.inst.ready = false
	rec, out = e.call("PATCH", templatesPath+"/"+idUsable, `{}`)
	expect(t, "pod cache not complete", rec, out, 503, "5", template.TextNotReady)
	e.inst.ready = true

	// A different writer changed the ConfigMap after the read of the cache.
	e.conflictOnce()
	rec, out = e.call("PATCH", templatesPath+"/"+idUsable, `{"memory_limit": "1Gi"}`)
	expect(t, "conflict", rec, out, 409, "", template.TextConflict)

	e = newWriteEnv(t, "10", true)
	e.client.PrependReactor("update", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(configMapResource.GroupResource(), "x", errors.New("KUBE-TEXT"))
	})
	rec, out = e.call("PATCH", templatesPath+"/"+idUsable, `{"memory_limit": "1Gi"}`)
	expect(t, "other cause", rec, out, 502, "", template.TextWrite)
	if strings.Contains(rec.Body.String(), "KUBE-TEXT") {
		t.Errorf("the reply has the text of Kubernetes: %s", rec.Body)
	}
}

// A successful change call. A field of the body replaces the value, also
// with null. A field that is not in the body keeps its value. The body of
// Open WebUI 0.13.4 has the eight fields, with null for an empty field. A
// scope change with no object is successful. The audit record has the
// fields that changed.
func TestChangeTemplate(t *testing.T) {
	e := newWriteEnv(t, "10", true)
	rec, _ := e.call("PATCH", templatesPath+"/"+idUsable, `{"memory_limit": "1Gi", "idle_timeout_minutes": 0, "max_lifetime_minutes": 0}`)
	if rec.Code != 200 {
		t.Fatalf("change call: %d %s", rec.Code, rec.Body)
	}
	var item struct {
		ID   string                     `json:"id"`
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &item); err != nil || item.ID != idUsable {
		t.Fatalf("reply %s: %v", rec.Body, err)
	}
	want := map[string]string{
		"name": `"Mine"`, "scope": `"user"`, "image": "null", "cpu_limit": `"0.50"`, "memory_limit": `"1Gi"`,
		"storage": `"2Gi"`, "network_profile": `"none"`, "env": `{"MY_VAR":"x"}`,
		"idle_timeout_minutes": "30", "max_lifetime_minutes": "480",
	}
	for field, value := range want {
		if got := compact(item.Data[field]); got != value {
			t.Errorf("reply: %s is %s, want %s", field, got, value)
		}
	}
	if content := e.stored(idUsable).Data[template.DataKey]; strings.Contains(content, "idle_timeout_minutes") || !strings.Contains(content, `"memory_limit":"1Gi"`) {
		t.Errorf("ConfigMap: %s", content)
	}
	records := e.records("template changed")
	if len(records) != 1 || records[0]["template"] != idUsable || compactAny(records[0]["changed"]) != `["memory_limit"]` ||
		compactAny(records[0]["variables"]) != `["MY_VAR"]` || records[0]["image"] != false || records[0]["log"] != "audit" {
		t.Errorf("records template changed: %v", records)
	}

	// The body of Open WebUI: all fields, null for an empty field, and no
	// objects: the scope can change.
	rec, _ = e.call("PATCH", templatesPath+"/"+idUsable, `{"name": "Mine 2", "scope": "chat", "image": null, "cpu_limit": null,
		"memory_limit": null, "storage": null, "network_profile": null, "env": null}`)
	if rec.Code != 200 {
		t.Fatalf("change call with all fields: %d %s", rec.Code, rec.Body)
	}
	entry, _ := e.source.Entry(idUsable)
	d := entry.Data
	if d.Name != "Mine 2" || d.Scope == nil || *d.Scope != "chat" || d.CPULimit != nil || d.MemoryLimit != nil || d.Storage != nil ||
		d.NetworkProfile != nil || d.Env != nil || entry.Status != policy.StatusUsable {
		t.Errorf("entry after the change: %+v", entry)
	}
	records = e.records("template changed")
	if len(records) != 2 || compactAny(records[1]["changed"]) != `["name","scope","cpu_limit","memory_limit","storage","network_profile","env"]` ||
		compactAny(records[1]["variables"]) != `[]` || records[1]["network_profile"] != "" || records[1]["scope"] != "chat" {
		t.Errorf("second record: %v", records)
	}
	// A body with no field keeps all values.
	if rec, _ := e.call("PATCH", templatesPath+"/"+idUsable, `{}`); rec.Code != 200 {
		t.Errorf("empty change: %d", rec.Code)
	}
	if r := e.records("template changed"); len(r) != 3 || compactAny(r[2]["changed"]) != `[]` {
		t.Errorf("record of an empty change: %v", r)
	}
}

// A change call with valid data makes a blocked template usable. The
// blocked template is in the list, and its read gets the status 200.
func TestChangeMakesABlockedTemplateUsable(t *testing.T) {
	e := newWriteEnv(t, "10", true)
	if rec, _ := e.call("GET", templatesPath+"/"+idBlocked, ""); rec.Code != 200 {
		t.Errorf("read of the blocked template: %d", rec.Code)
	}
	if rec, _ := e.call("GET", templatesPath, ""); !strings.Contains(rec.Body.String(), idBlocked) {
		t.Errorf("the list does not have the blocked template: %s", rec.Body)
	}
	if rec, _ := e.call("PATCH", templatesPath+"/"+idBlocked, `{"memory_limit": "2Gi"}`); rec.Code != 200 {
		t.Fatalf("change of the blocked template: %d %s", rec.Code, rec.Body)
	}
	if entry, _ := e.source.Entry(idBlocked); entry.Status != policy.StatusUsable || entry.Policy.Blocked != "" {
		t.Errorf("entry after the change: status %v, blocked %q", entry.Status, entry.Policy.Blocked)
	}
}

// Each row of the table of the delete call (section 5.4).
func TestDeleteTemplate(t *testing.T) {
	e := newWriteEnv(t, "10", false)
	rec, out := e.call("DELETE", templatesPath+"/"+idUsable, "")
	expect(t, "template cache not complete", rec, out, 503, "5", template.TextNotReady)
	e.run()
	e.inst.ready = false
	rec, out = e.call("DELETE", templatesPath+"/"+idUsable, "")
	expect(t, "pod cache not complete", rec, out, 503, "5", template.TextNotReady)
	e.inst.ready = true
	for _, id := range []string{"personal", idFile} {
		rec, out = e.call("DELETE", templatesPath+"/"+id, "")
		expect(t, "file policy "+id, rec, out, 403, "", textReadOnly)
	}
	rec, out = e.call("DELETE", templatesPath+"/"+idNew, "")
	expect(t, "no template", rec, out, 404, "", template.TextNotFound)
	if len(e.inst.calls) != 0 || e.stored(idUsable).Annotations[template.AnnotationDeleting] != "" {
		t.Fatalf("a refused call changed something: calls %v", e.inst.calls)
	}

	// Step 2 is complete.
	e.inst.objects[idUsable] = [3]int{2, 1, 1}
	rec, _ = e.call("DELETE", templatesPath+"/"+idUsable, "")
	if rec.Code != 200 || compact(rec.Body.Bytes()) != `{"deleted":true,"id":"`+idUsable+`"}` {
		t.Errorf("delete: %d %s", rec.Code, rec.Body)
	}
	if e.stored(idUsable).Annotations[template.AnnotationDeleting] == "" {
		t.Error("the ConfigMap has no annotation")
	}
	if len(e.inst.calls) != 1 || e.inst.calls[0] != "delete-template" || e.inst.requests[0].Ref.TemplateID != idUsable || !e.inst.deadline {
		t.Errorf("calls %v, requests %+v, deadline %v", e.inst.calls, e.inst.requests, e.inst.deadline)
	}
	started := e.records("template delete started")
	if len(started) != 1 || started[0]["template"] != idUsable || started[0]["pods"] != float64(2) || started[0]["volumes"] != float64(1) || started[0]["log"] != "audit" {
		t.Errorf("records template delete started: %v", started)
	}
	// The template is in deletion: it is not in the list, and a read gets
	// the status 404.
	if rec, _ := e.call("GET", templatesPath+"/"+idUsable, ""); rec.Code != 404 {
		t.Errorf("read of the template in deletion: %d", rec.Code)
	}
	// A second delete call does step 2 again and writes no second record.
	// It ends with a start in progress.
	e.inst.remains[idUsable] = [3]int{0, 0, 1}
	rec, _ = e.call("DELETE", templatesPath+"/"+idUsable, "")
	if rec.Code != 200 || compact(rec.Body.Bytes()) != `{"deleted":false,"id":"`+idUsable+`","pending":true}` {
		t.Errorf("second delete: %d %s", rec.Code, rec.Body)
	}
	if len(e.inst.calls) != 2 || len(e.records("template delete started")) != 1 {
		t.Errorf("second delete: calls %v, records %v", e.inst.calls, e.records("template delete started"))
	}
	if w := e.records("the delete of a user template is not complete. The reaper continues it."); len(w) != 1 ||
		w[0]["template"] != idUsable || w[0]["pods"] != float64(0) || w[0]["volumes"] != float64(0) {
		t.Errorf("warning: %v", w)
	}
	// After step 3, a delete call gets the status 404.
	if err := e.client.CoreV1().ConfigMaps("sandboxes").Delete(context.Background(), template.ObjectName(idUsable), metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	e.eventually("the cache sees the delete", func() bool { _, ok := e.source.Entry(idUsable); return !ok })
	rec, out = e.call("DELETE", templatesPath+"/"+idUsable, "")
	expect(t, "after step 3", rec, out, 404, "", template.TextNotFound)

	// The delete call is possible for a held template and for a blocked
	// template.
	for _, id := range []string{idHeld, idBlocked} {
		if rec, _ := e.call("DELETE", templatesPath+"/"+id, ""); rec.Code != 200 {
			t.Errorf("delete of %s: %d %s", id, rec.Code, rec.Body)
		}
	}
	// The data about the sandboxes is not complete in DeleteTemplate.
	e.inst.deleteErr = backend.ErrNotReady
	rec, out = e.call("DELETE", templatesPath+"/"+idDeleting, "")
	expect(t, "not ready", rec, out, 503, "5", template.TextNotReady)
	refused := e.records("template write refused")
	for _, r := range refused {
		if r["operation"] != "delete" {
			t.Errorf("record of a refusal: %v", r)
		}
	}
	if len(refused) != 7 {
		t.Errorf("%d records of a refusal, want 7: %v", len(refused), refused)
	}
}

// A delete call that Kubernetes refuses at step 1 gets the status 502 with
// a fixed text. A conflict of the resource version gets one more attempt.
func TestDeleteTemplateThatKubernetesRefuses(t *testing.T) {
	e := newWriteEnv(t, "10", true)
	e.client.PrependReactor("update", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(configMapResource.GroupResource(), "x", errors.New("KUBE-TEXT"))
	})
	rec, out := e.call("DELETE", templatesPath+"/"+idUsable, "")
	expect(t, "refused", rec, out, 502, "", template.TextWrite)
	if strings.Contains(rec.Body.String(), "KUBE-TEXT") || len(e.inst.calls) != 0 || len(e.records("template delete started")) != 0 {
		t.Errorf("reply %s, calls %v", rec.Body, e.inst.calls)
	}

	e = newWriteEnv(t, "10", true)
	// A different writer changed the ConfigMap after the read of the cache.
	e.conflictOnce()
	if rec, _ := e.call("DELETE", templatesPath+"/"+idUsable, ""); rec.Code != 200 || e.stored(idUsable).Annotations[template.AnnotationDeleting] == "" {
		t.Errorf("delete after a conflict: %d %s", rec.Code, rec.Body)
	}
}

// Kubernetes stores the annotation of a delete call, but the reply is an
// error. The delete starts, thus the reply must not tell the person that
// nothing changed, and the log must have the audit record.
func TestDeleteTemplateAfterALostReply(t *testing.T) {
	e := newWriteEnv(t, "10", true)
	e.client.PrependReactor("update", "configmaps", func(action k8stesting.Action) (bool, runtime.Object, error) {
		cm := action.(k8stesting.UpdateAction).GetObject().(*corev1.ConfigMap).DeepCopy()
		if err := e.server.Store(cm); err != nil {
			t.Error(err)
		}
		return true, nil, apierrors.NewTimeoutError("the reply is lost", 1)
	})
	rec, out := e.call("DELETE", templatesPath+"/"+idUsable, "")
	if rec.Code != 200 || out["deleted"] != true {
		t.Errorf("delete: %d %s, want 200", rec.Code, rec.Body)
	}
	if n := len(e.records("template delete started")); n != 1 {
		t.Errorf("%d records template delete started, want 1", n)
	}
}

// Two delete calls for the same template at the same time: the two read
// the cache before the annotation, and only the call that writes the
// annotation writes the record "template delete started"
// (docs/specs/06-writable-templates.md, section 7.7).
func TestDeleteCallsAtTheSameTime(t *testing.T) {
	e := newWriteEnv(t, "10", true)
	// The other call writes the annotation just before the write of this
	// call. This call gets a conflict, and it reads the annotation.
	var done atomic.Bool
	e.client.PrependReactor("update", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		if done.Swap(true) {
			return false, nil, nil
		}
		cm := e.stored(idUsable)
		cm.Annotations = map[string]string{template.AnnotationDeleting: "2026-01-01T00:00:00Z"}
		if err := e.server.Store(cm); err != nil {
			t.Error(err)
		}
		return false, nil, nil
	})
	rec, _ := e.call("DELETE", templatesPath+"/"+idUsable, "")
	if rec.Code != 200 || len(e.inst.calls) != 1 {
		t.Errorf("delete: %d %s, calls %v", rec.Code, rec.Body, e.inst.calls)
	}
	if r := e.records("template delete started"); len(r) != 0 {
		t.Errorf("records template delete started: %v, want none", r)
	}
	if r := e.records("template write refused"); len(r) != 0 {
		t.Errorf("records template write refused: %v", r)
	}
}

// The write calls with an identity header get the status 403 and write
// nothing. A path with an encoded character gets the status 404.
func TestWriteCallsWithAnIdentityHeader(t *testing.T) {
	e := newWriteEnv(t, "10", true)
	calls := []struct{ method, path, body string }{
		{"POST", templatesPath, makeBody(idNew, validData)},
		{"PATCH", templatesPath + "/" + idUsable, `{"memory_limit": "1Gi"}`},
		{"DELETE", templatesPath + "/" + idUsable, ""},
	}
	for _, header := range []string{"X-User-Id", "X-Session-Id", "X-Terminal-Template-Id", "X-Terminal-Anything"} {
		for _, c := range calls {
			req := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
			req.Header.Set(header, "alice")
			rec := httptest.NewRecorder()
			e.h.ServeHTTP(rec, req)
			if rec.Code != 403 {
				t.Errorf("%s %s with %s: %d, want 403", c.method, c.path, header, rec.Code)
			}
		}
	}
	for _, c := range calls {
		path := strings.Replace(c.path, "templates", "templat%65s", 1)
		if c.method != "POST" {
			path = templatesPath + "/" + strings.Replace(idUsable, "0b", "%30b", 1)
		}
		if rec, _ := e.call(c.method, path, c.body); rec.Code != 404 {
			t.Errorf("%s %s: %d, want 404", c.method, path, rec.Code)
		}
	}
	if n := e.writes(); n != 0 || len(e.inst.calls) != 0 {
		t.Errorf("the refused calls wrote %d times, calls %v", n, e.inst.calls)
	}
	for _, msg := range []string{"template write refused", "template created", "template changed", "template delete started"} {
		if r := e.records(msg); len(r) != 0 {
			t.Errorf("the refused calls wrote a record: %v", r)
		}
	}
}

// A text of the request is in no reply and in no log record (R14, R15).
// The test sends a marker text in each field of a refused call, and in the
// name, the image, and a value of a successful call.
func TestWriteCallsShowNoTextOfTheRequest(t *testing.T) {
	const marker = "MARKERTEXT"
	longName := "N" + strings.Repeat("A", 60<<10) + marker
	refused := []string{
		`{"name": "` + marker + `\u0007"}`,
		`{"name": "x", "scope": "` + marker + `"}`,
		`{"name": "x", "image": "other.example/` + marker + `:1"}`,
		`{"name": "x", "image": "other.example/` + strings.ToLower(marker) + `:1"}`,
		`{"name": "x", "cpu_limit": "` + marker + `"}`,
		`{"name": "x", "memory_limit": "` + marker + `"}`,
		`{"name": "x", "storage": "` + marker + `"}`,
		`{"name": "x", "network_profile": "` + marker + `"}`,
		`{"name": "x", "env": {"` + marker + `-NAME": "v"}}`,
		`{"name": "x", "env": {"` + longName + `": "v"}}`,
		`{"name": "x", "env": {"GOOD": "` + marker + `\u0000"}}`,
		`{"name": "x", "env": {"TEAM": "` + marker + `"}}`,
		`{"name": "x", "env": {"OPEN_TERMINAL_EXECUTE_TIMEOUT": "` + marker + `"}}`,
	}
	e := newWriteEnv(t, "10", true)
	for _, data := range refused {
		for _, c := range []struct{ method, path, body string }{
			{"POST", templatesPath, makeBody(idNew, data)},
			{"PATCH", templatesPath + "/" + idUsable, data},
		} {
			rec, out := e.call(c.method, c.path, c.body)
			if rec.Code != 422 {
				t.Errorf("%s %.80s: %d, want 422", c.method, data, rec.Code)
			}
			if detail, _ := out["detail"].(string); len(detail) > 256 || strings.Contains(strings.ToUpper(rec.Body.String()), marker) {
				t.Errorf("%s %.80s: the reply has the text of the request: %s", c.method, data, rec.Body)
			}
		}
	}
	// A successful call.
	accepted := `{"name": "` + marker + `", "image": "registry.example/terminals/` + strings.ToLower(marker) + `:1", "env": {"GOOD": "` + marker + `"}}`
	if rec, _ := e.call("POST", templatesPath, makeBody(idNew, accepted)); rec.Code != 200 {
		t.Fatalf("make call: %d %s", rec.Code, rec.Body)
	}
	if rec, _ := e.call("PATCH", templatesPath+"/"+idNew, `{"name": "`+marker+`2", "env": {"GOOD": "`+marker+`3"}}`); rec.Code != 200 {
		t.Fatalf("change call: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(strings.ToUpper(e.logs.String()), marker) {
		t.Errorf("the log has the text of the request:\n%s", e.logs)
	}
	if len(e.records("template created")) != 1 || len(e.records("template changed")) != 1 || len(e.records("template write refused")) != 2*len(refused) {
		t.Errorf("records: %s", e.logs)
	}
}

// A name of templates.base.env, a name of lockedEnv, and each reserved name
// in a make call and in a change call give the status 422. The detail has
// the name and no value. A locked name of 64 bytes is in the detail, and a
// locked name of 65 bytes is not.
func TestRefusedVariableNamesInWriteCalls(t *testing.T) {
	const value = "VALUE-OF-THE-VARIABLE"
	e := newWriteEnv(t, "10", true)
	names := append([]string{"TEAM", lockedName64}, policy.ReservedEnvNames()...)
	if len(names) < 3 {
		t.Fatal("the test is wrong: no reserved names")
	}
	for _, name := range append(names, lockedName65) {
		data := `{"name": "x", "env": {"` + name + `": "` + value + `"}}`
		for _, c := range []struct{ method, path, body string }{
			{"POST", templatesPath, makeBody(idNew, data)},
			{"PATCH", templatesPath + "/" + idUsable, data},
		} {
			rec, out := e.call(c.method, c.path, c.body)
			detail, _ := out["detail"].(string)
			if rec.Code != 422 || !strings.HasPrefix(detail, "env: ") || strings.Contains(detail, value) || len(detail) > 256 {
				t.Errorf("%s with %s: %d %q", c.method, name, rec.Code, detail)
			}
			if name == lockedName65 {
				if strings.Contains(detail, name) || !strings.Contains(detail, "a variable") {
					t.Errorf("%s: the detail for a name of 65 bytes is %q", c.method, detail)
				}
			} else if !strings.Contains(detail, "the variable "+name+".") {
				t.Errorf("%s: the detail %q does not have the name %s", c.method, detail, name)
			}
		}
	}
	if strings.Contains(e.logs.String(), value) || strings.Contains(e.logs.String(), lockedName64) {
		t.Errorf("the log has the name or the value of a refused variable:\n%s", e.logs)
	}
}

// A body of 256 KiB plus 1 byte gets the status 400. A body of 100 KiB
// whose variables have 32 KiB after the JSON escapes is successful.
func TestTemplateBodySizes(t *testing.T) {
	e := newWriteEnv(t, "10", true)
	value := strings.Repeat(`\u00e9`, 8191) + "a" // 16383 bytes of UTF-8 after the JSON escapes
	data := `{"name": "x", "env": {"A": "` + value + `", "B": "` + value + `"}}`
	body := makeBody(idNew, data)
	if len(body) < 90<<10 || len(body) > 110<<10 {
		t.Fatalf("the test is wrong: the body has %d bytes", len(body))
	}
	if rec, _ := e.call("POST", templatesPath, body); rec.Code != 200 {
		t.Errorf("body of %d bytes with 32 KiB of variables: %d %s", len(body), rec.Code, rec.Body)
	}
	padding := maxTemplateBody + 1 - len(`{"name": "x", "p": ""}`)
	exact := `{"name": "x", "p": "` + strings.Repeat("p", padding) + `"}`
	if len(exact) != maxTemplateBody+1 {
		t.Fatalf("the test is wrong: %d bytes", len(exact))
	}
	rec, out := e.call("PATCH", templatesPath+"/"+idUsable, exact)
	expect(t, "256 KiB plus 1 byte", rec, out, 400, "", template.TextBody)
	if rec, _ := e.call("PATCH", templatesPath+"/"+idUsable, exact[:len(exact)-3]+`"}`); rec.Code != 200 {
		t.Errorf("body of 256 KiB: %d %s", rec.Code, rec.Body)
	}
}

// The make call with the user templates off gets the status 403, and a
// handler with no data about the sandboxes cannot write.
func TestWriteCallsWithNoSandboxData(t *testing.T) {
	e := newWriteEnv(t, "10", true)
	e.h.Instances = nil
	for _, c := range []struct{ method, path, body string }{
		{"POST", templatesPath, makeBody(idNew, validData)},
		{"PATCH", templatesPath + "/" + idUsable, `{}`},
		{"DELETE", templatesPath + "/" + idUsable, ""},
	} {
		if rec, _ := e.call(c.method, c.path, c.body); rec.Code != http.StatusNotImplemented {
			t.Errorf("%s %s: %d, want 501", c.method, c.path, rec.Code)
		}
	}
	if e.writes() != 0 {
		t.Error("a call wrote a ConfigMap")
	}
}

// The wrong methods get the status 405 with the methods of the path.
func TestTemplateMethods(t *testing.T) {
	e := newWriteEnv(t, "10", true)
	for path, allow := range map[string]string{templatesPath: "GET, POST", templatesPath + "/" + idUsable: "GET, PATCH, DELETE"} {
		rec, _ := e.call("PUT", path, "{}")
		if rec.Code != 405 || rec.Header().Get("Allow") != allow {
			t.Errorf("PUT %s: %d, Allow %q", path, rec.Code, rec.Header().Get("Allow"))
		}
	}
}
