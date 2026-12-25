package template

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	typedcorev1 "k8s.io/client-go/kubernetes/typed/core/v1"
	k8stesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/cache"

	"github.com/coderpunch/warren/internal/kubetest"
	"github.com/coderpunch/warren/internal/policy"
)

const testNamespace = "sandboxes"

var configMapResource = corev1.SchemeGroupVersion.WithResource("configmaps")

// More template IDs in the form of a UUID.
const (
	idBlocked  = "1b0e2f4c-3a59-4c1e-9a3e-1c2d3e4f5a6b"
	idHeld     = "2b0e2f4c-3a59-4c1e-9a3e-1c2d3e4f5a6b"
	idDeleting = "3b0e2f4c-3a59-4c1e-9a3e-1c2d3e4f5a6b"
	idOther    = "4b0e2f4c-3a59-4c1e-9a3e-1c2d3e4f5a6b"
)

// marker is a text of a user. It must never be in a log record.
const marker = "MARKER-7f3a"

// syncBuffer is a log output that many goroutines can write.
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

// records returns the log records with a message that starts with a text.
func (b *syncBuffer) records(t *testing.T, prefix string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(b.String(), "\n") {
		if line == "" {
			continue
		}
		var r map[string]any
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("log record %q: %v", line, err)
		}
		if msg, _ := r["msg"].(string); strings.HasPrefix(msg, prefix) {
			out = append(out, r)
		}
	}
	return out
}

// testClock is a simulated clock.
type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// storeEnv is a store on the simulated cluster of client-go, with the rules
// of the API server for the ConfigMaps (kubetest.Strict).
type storeEnv struct {
	t      *testing.T
	client *fake.Clientset
	server *kubetest.Strict
	store  *Store
	logs   *syncBuffer
	clock  *testClock
	uid    atomic.Int64
}

func newStoreEnv(t *testing.T, r Rules, objects ...runtime.Object) *storeEnv {
	t.Helper()
	e := &storeEnv{t: t, logs: &syncBuffer{}, clock: &testClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}}
	e.client = fake.NewSimpleClientset(objects...)
	// The API server gives each new object a UID.
	e.client.PrependReactor("create", "configmaps", func(action k8stesting.Action) (bool, runtime.Object, error) {
		cm := action.(k8stesting.CreateAction).GetObject().(*corev1.ConfigMap)
		cm.UID = types.UID(fmt.Sprintf("uid-%d", e.uid.Add(1)))
		return false, nil, nil
	})
	e.server = kubetest.NewStrict(e.client, configMapResource, kubetest.Options{Now: e.clock.Now})
	e.store = e.newStore(r)
	return e
}

// newStore makes a second store on the same simulated cluster.
func (e *storeEnv) newStore(r Rules) *Store {
	e.t.Helper()
	s, err := NewStore(StoreConfig{
		Client:    e.client,
		Namespace: testNamespace,
		Logger:    slog.New(slog.NewJSONHandler(e.logs, nil)),
		Now:       e.clock.Now,
	}, r)
	if err != nil {
		e.t.Fatal(err)
	}
	return s
}

// run starts a store and waits until its cache is complete.
func (e *storeEnv) run(s *Store) {
	e.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	e.t.Cleanup(cancel)
	s.Run(ctx)
	e.eventually("the cache is complete", s.Synced)
}

func (e *storeEnv) eventually(what string, cond func() bool) {
	e.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			e.t.Fatalf("timeout: %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// stored returns the ConfigMap of an ID in the simulated API server.
func (e *storeEnv) stored(id string) *corev1.ConfigMap {
	obj := e.server.Stored(testNamespace, ObjectName(id))
	if obj == nil {
		return nil
	}
	return obj.(*corev1.ConfigMap)
}

// content returns the stored form of data.
func content(t testing.TB, d Data) string {
	t.Helper()
	raw, err := encode(d)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// configMap returns a ConfigMap of a user template with a content.
func configMap(id, content string) *corev1.ConfigMap {
	cm := newObject(testNamespace, id, content)
	cm.UID = types.UID("uid-" + id)
	cm.ResourceVersion = "1"
	return cm
}

// The table "The status of an entry" of section 7.2. A held template has
// the zero data and the policy of Rules.Base. A blocked template has its
// data and the text of the violation. The log has one error record for
// each held template, one warning for each blocked template, and no text
// of a ConfigMap.
func TestStoreStatusOfEachConfigMap(t *testing.T) {
	r := rulesOf(t, testRules)
	usable := valid()
	usable.Env = map[string]string{"MY_VAR": marker}
	blocked := valid()
	blocked.MemoryLimit = text("8Gi")
	blocked.Image = text("registry.example/" + marker + ":1")
	ids := map[string]string{}
	id := func(n int) string { return fmt.Sprintf("%08x-3a59-4c1e-9a3e-1c2d3e4f5a6b", n) }
	held := map[string]string{
		"version 2":       `{"version": 2, "data": {"name": "x"}}`,
		"JSON error":      `{"version": 1, "data": {`,
		"no object":       `[1, 2]`,
		"data not object": `{"version": 1, "data": "` + marker + `"}`,
		"wrong type":      `{"version": 1, "data": {"name": "x", "cpu_limit": true}}`,
		"wrong name":      `{"version": 1, "data": {"name": " ` + marker + ` "}}`,
		"empty name":      `{"version": 1, "data": {"name": ""}}`,
		"scope shared":    `{"version": 1, "data": {"name": "x", "scope": "shared"}}`,
	}
	objects := []runtime.Object{configMap(testID, content(t, usable)), configMap(idBlocked, content(t, blocked))}
	n := 100
	for cause, raw := range held {
		ids[cause] = id(n)
		objects = append(objects, configMap(id(n), raw))
		n++
	}
	noKey := configMap(idHeld, "")
	noKey.Data = map[string]string{"other": "x"}
	timed := configMap(idDeleting, content(t, usable))
	timed.Annotations = map[string]string{AnnotationDeleting: "2025-12-31T10:00:00Z"}
	untimed := configMap(idOther, content(t, usable))
	untimed.Annotations = map[string]string{AnnotationDeleting: marker}
	badName := configMap(testID, content(t, usable))
	badName.Name = NamePrefix + "Not-A-UUID"
	unlabeled := configMap(id(99), content(t, usable))
	unlabeled.Labels = map[string]string{LabelManagedBy: ManagedByValue}
	objects = append(objects, noKey, timed, untimed, badName, unlabeled)

	e := newStoreEnv(t, r, objects...)
	if e.store.Synced() {
		t.Error("Synced is true before Run")
	}
	e.run(e.store)

	want := map[string]policy.Status{
		testID:     policy.StatusUsable,
		idBlocked:  policy.StatusBlocked,
		idHeld:     policy.StatusHeld,
		idDeleting: policy.StatusDeleting,
		idOther:    policy.StatusDeleting,
	}
	for _, v := range ids {
		want[v] = policy.StatusHeld
	}
	list := e.store.List()
	if len(list) != len(want) {
		t.Errorf("List has %d entries, want %d", len(list), len(want))
	}
	for i, entry := range list {
		if i > 0 && list[i-1].ID >= entry.ID {
			t.Errorf("List is not in the order of the IDs: %s before %s", list[i-1].ID, entry.ID)
		}
		if entry.Status != want[entry.ID] {
			t.Errorf("%s: status %d, want %d", entry.ID, entry.Status, want[entry.ID])
		}
		if entry.Version != "1" {
			t.Errorf("%s: version %q, want the resource version 1", entry.ID, entry.Version)
		}
	}
	if _, ok := e.store.Get(id(99)); ok {
		t.Error("a ConfigMap with no label warren.coderpunch.io/kind is in the cache")
	}

	got, _ := e.store.Get(testID)
	if got.Data.Env["MY_VAR"] != marker || got.Policy.Env["TEAM"] != "blue" || !got.Policy.UserTemplate || got.Policy.Blocked != "" {
		t.Errorf("usable entry %+v", got)
	}
	got, _ = e.store.Get(idBlocked)
	// The image comes before the memory limit in the sequence of the
	// fields.
	if got.Policy.Blocked != "image: the server does not permit this image" || value(got.Data.MemoryLimit) != "8Gi" || got.Policy.Validate() != nil {
		t.Errorf("blocked entry: Blocked %q, data %+v, Validate %v", got.Policy.Blocked, got.Data, got.Policy.Validate())
	}
	for cause, v := range ids {
		got, _ := e.store.Get(v)
		base := r.Base(v)
		if got.Data.Name != "" || got.Data.Scope != nil || got.Policy.ID != v || got.Policy.Scope != "" || *got.Policy.IdleTimeout != *base.IdleTimeout {
			t.Errorf("held entry (%s): %+v, want the zero data and the policy of Rules.Base", cause, got)
		}
	}

	heldRecords := e.logs.records(t, "warren cannot read a user template")
	if len(heldRecords) != len(ids)+1 {
		t.Errorf("%d error records for held templates, want %d", len(heldRecords), len(ids)+1)
	}
	for _, rec := range heldRecords {
		if rec["level"] != "ERROR" || rec["template"] == nil || rec["cause"] == nil {
			t.Errorf("held record %v", rec)
		}
	}
	blockedRecords := e.logs.records(t, "a user template does not agree")
	if len(blockedRecords) != 1 || blockedRecords[0]["template"] != idBlocked || blockedRecords[0]["field"] != "image" || blockedRecords[0]["level"] != "WARN" {
		t.Errorf("blocked records %v, want one warning with the ID and the field", blockedRecords)
	}
	if n := len(e.logs.records(t, "a ConfigMap with the label of a user template has a name")); n != 1 {
		t.Errorf("%d records for the ConfigMap with no valid ID, want 1", n)
	}
	if strings.Contains(e.logs.String(), marker) {
		t.Errorf("the log has a text of a ConfigMap:\n%s", e.logs.String())
	}

	deleting := e.store.Deleting()
	if len(deleting) != 2 || !deleting[idDeleting].Equal(time.Date(2025, 12, 31, 10, 0, 0, 0, time.UTC)) || !deleting[idOther].Equal(e.clock.Now()) {
		t.Errorf("Deleting = %v, want the time of the annotation, and the time of the first sight for a value that is not a time", deleting)
	}
	// The time of the first sight stays.
	first := e.clock.Now()
	e.clock.add(time.Hour)
	e.store.SetRules(r)
	if got := e.store.Deleting()[idOther]; !got.Equal(first) {
		t.Errorf("after a new SetRules, Deleting gives %v, want the time of the first sight %v", got, first)
	}
}

// A read immediately after a write sees the new template, also before the
// event of the informer comes. The store here never gets an event.
func TestStoreReadAfterWrite(t *testing.T) {
	e := newStoreEnv(t, rulesOf(t, testRules))
	d := valid()
	d.MemoryLimit = text("1Gi")
	created, err := e.store.Create(context.Background(), testID, d)
	if err != nil {
		t.Fatal(err)
	}
	if created.Status != policy.StatusUsable || created.Version == "" || value(created.Data.MemoryLimit) != "1Gi" {
		t.Errorf("Create returned %+v", created)
	}
	got, ok := e.store.Get(testID)
	if !ok || got.Version != created.Version || value(got.Data.MemoryLimit) != "1Gi" {
		t.Errorf("Get after Create = %+v, %v", got, ok)
	}
	cm := e.stored(testID)
	if cm == nil || cm.Labels[LabelManagedBy] != ManagedByValue || cm.Labels[LabelKind] != KindValue || len(cm.Labels) != 2 {
		t.Fatalf("the ConfigMap %+v, want the two labels", cm)
	}
	var s struct {
		Version int                        `json:"version"`
		Data    map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal([]byte(cm.Data[DataKey]), &s); err != nil || s.Version != 1 || len(s.Data) != 8 || string(s.Data["image"]) != "null" {
		t.Errorf("the key %s is %q, want the version 1 and the eight fields", DataKey, cm.Data[DataKey])
	}

	d.MemoryLimit = text("2Gi")
	updated, err := e.store.Update(context.Background(), testID, created.Version, d)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := e.store.Get(testID); got.Version != updated.Version || value(got.Data.MemoryLimit) != "2Gi" {
		t.Errorf("Get after Update = %+v", got)
	}
	if list := e.store.List(); len(list) != 1 || list[0].Version != updated.Version {
		t.Errorf("List after Update = %+v", list)
	}
	// The version that the caller read is old.
	if _, err := e.store.Update(context.Background(), testID, created.Version, d); !errors.Is(err, ErrConflict) {
		t.Errorf("Update with an old version: %v, want ErrConflict", err)
	}
	if _, err := e.store.Create(context.Background(), testID, d); !errors.Is(err, ErrExists) {
		t.Errorf("Create of a name that exists: %v, want ErrExists", err)
	}
	if _, err := e.store.Update(context.Background(), idOther, "1", d); !errors.Is(err, ErrNotFound) {
		t.Errorf("Update of an ID with no ConfigMap: %v, want ErrNotFound", err)
	}
	if _, err := e.store.Create(context.Background(), "Not-A-UUID", d); err == nil {
		t.Error("Create with an ID that is not a UUID gave no error")
	}
}

// Two writes of one template, then the informer event of the first write: a
// read gives the data of the second write. A second event of a version that
// the store saw changes nothing. An event with a version of a different
// writer removes the item of the own writes.
func TestStoreLateEventOfAnOwnWrite(t *testing.T) {
	e := newStoreEnv(t, rulesOf(t, testRules))
	ctx := context.Background()
	d := valid()
	d.Name = "first"
	if _, err := e.store.Create(ctx, testID, d); err != nil {
		t.Fatal(err)
	}
	first := e.stored(testID)
	d.Name = "second"
	if _, err := e.store.Update(ctx, testID, first.ResourceVersion, d); err != nil {
		t.Fatal(err)
	}
	second := e.stored(testID)

	e.store.changed(first.DeepCopy())
	if got, _ := e.store.Get(testID); got.Data.Name != "second" {
		t.Errorf("after the late event of the first write, Get gives %q, want second", got.Data.Name)
	}
	// A new list after a broken watch gives the first object again.
	e.store.changed(first.DeepCopy())
	if got, _ := e.store.Get(testID); got.Data.Name != "second" {
		t.Errorf("after a second event of the same version, Get gives %q, want second", got.Data.Name)
	}
	e.store.changed(second.DeepCopy())
	e.store.mu.Lock()
	items := len(e.store.own)
	e.store.mu.Unlock()
	if items != 0 {
		t.Errorf("after the event of the last write, the store has %d own writes, want 0", items)
	}

	// A different writer.
	d.Name = "third"
	if _, err := e.store.Update(ctx, testID, second.ResourceVersion, d); err != nil {
		t.Fatal(err)
	}
	other := e.stored(testID)
	other.Data[DataKey] = content(t, Data{Name: "other writer", Scope: text("user")})
	if err := e.server.Store(other); err != nil {
		t.Fatal(err)
	}
	e.store.changed(e.stored(testID))
	if got, _ := e.store.Get(testID); got.Data.Name != "other writer" {
		t.Errorf("after the event of a different writer, Get gives %q, want the object of the informer", got.Data.Name)
	}
	// The informer shows the delete, after a broken watch.
	e.store.deleted(cache.DeletedFinalStateUnknown{Key: testNamespace + "/" + ObjectName(testID), Obj: e.stored(testID)})
	if _, ok := e.store.Get(testID); ok {
		t.Error("the entry stays after the delete event")
	}
}

// The informer shows a write of this store and a later write before the
// call of the write returns. The store keeps no item of own for the write:
// no later event would remove it. Get, List, and Deleting then give the
// later write, here the annotation of a delete call.
func TestStoreWriteThatTheInformerPassed(t *testing.T) {
	e := newStoreEnv(t, rulesOf(t, testRules))
	ctx := context.Background()
	if _, err := e.store.Create(ctx, testID, valid()); err != nil {
		t.Fatal(err)
	}
	v1 := e.stored(testID)
	e.store.changed(v1.DeepCopy())
	d := valid()
	d.Name = "second"
	v2 := v1.DeepCopy()
	v2.Data[DataKey] = content(t, d)
	v2, err := e.client.CoreV1().ConfigMaps(testNamespace).Update(ctx, v2, metav1.UpdateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	v3 := v2.DeepCopy()
	v3.Annotations = map[string]string{AnnotationDeleting: "2025-12-31T10:00:00Z"}
	if err := e.server.Store(v3); err != nil {
		t.Fatal(err)
	}
	v3 = e.stored(testID)
	e.store.changed(v2.DeepCopy())
	e.store.changed(v3.DeepCopy())
	e.store.wrote(testID, v1.ResourceVersion, v2)

	got, _ := e.store.Get(testID)
	if got.Status != policy.StatusDeleting || got.Version != v3.ResourceVersion {
		t.Errorf("Get gives the status %d and the version %s, want in deletion and %s", got.Status, got.Version, v3.ResourceVersion)
	}
	if _, ok := e.store.Deleting()[testID]; !ok {
		t.Error("Deleting does not have the template")
	}
	if list := e.store.List(); len(list) != 1 || list[0].Version != v3.ResourceVersion {
		t.Errorf("List = %+v", list)
	}
	e.store.mu.Lock()
	items := len(e.store.own)
	e.store.mu.Unlock()
	if items != 0 {
		t.Errorf("the store has %d own writes, want 0", items)
	}
}

// The informer shows a write of this store and then the delete of the
// ConfigMap before the call of the write returns. No later event removes an
// item of own, thus the store must keep none. The call returns the data
// that it wrote.
func TestStoreWriteThatADeletePassed(t *testing.T) {
	ctx := context.Background()
	noTemplate := func(t *testing.T, e *storeEnv) {
		t.Helper()
		if got, ok := e.store.Get(testID); ok {
			t.Errorf("Get gives the status %d after the delete of the ConfigMap, want no entry", got.Status)
		}
		if list := e.store.List(); len(list) != 0 {
			t.Errorf("List gives %d entries, want 0", len(list))
		}
	}
	d := valid()
	d.Name = "second"

	t.Run("create", func(t *testing.T) {
		e := newStoreEnv(t, rulesOf(t, testRules))
		e.client.PrependReactor("create", "configmaps", func(action k8stesting.Action) (bool, runtime.Object, error) {
			cm := action.(k8stesting.CreateAction).GetObject().(*corev1.ConfigMap).DeepCopy()
			cm.UID, cm.ResourceVersion = "uid-1", "1"
			e.store.changed(cm)
			e.store.deleted(cm)
			return true, cm.DeepCopy(), nil
		})
		got, err := e.store.Create(ctx, testID, d)
		if err != nil || got.ID != testID || got.Data.Name != "second" {
			t.Errorf("Create gives %+v, %v", got, err)
		}
		noTemplate(t, e)
	})
	// update makes a store with a template, and an update whose reply
	// comes after the calls of events.
	update := func(t *testing.T, events func(s *Store, v1, v2 *corev1.ConfigMap)) *storeEnv {
		t.Helper()
		e := newStoreEnv(t, rulesOf(t, testRules))
		v1 := configMap(testID, content(t, valid()))
		e.store.changed(v1)
		e.client.PrependReactor("update", "configmaps", func(action k8stesting.Action) (bool, runtime.Object, error) {
			v2 := action.(k8stesting.UpdateAction).GetObject().(*corev1.ConfigMap).DeepCopy()
			v2.ResourceVersion = "2"
			events(e.store, v1, v2)
			return true, v2.DeepCopy(), nil
		})
		// The caller gets the data of its write, not of a different object.
		got, err := e.store.Update(ctx, testID, "1", d)
		if err != nil || got.ID != testID || got.Version != "2" || got.Data.Name != "second" {
			t.Errorf("Update gives the version %q with the name %q, %v, want the write of this store", got.Version, got.Data.Name, err)
		}
		return e
	}
	t.Run("update", func(t *testing.T) {
		noTemplate(t, update(t, func(s *Store, _, v2 *corev1.ConfigMap) {
			s.changed(v2)
			s.deleted(v2)
		}))
	})
	// After the delete, a different writer makes a ConfigMap with the same
	// name. The write of this store must not hide it.
	other := configMap(testID, content(t, Data{Name: "other writer", Scope: text("user")}))
	other.UID, other.ResourceVersion = "uid-new", "9"
	for name, events := range map[string]func(s *Store, v1, v2 *corev1.ConfigMap){
		"new object after the delete": func(s *Store, _, v2 *corev1.ConfigMap) {
			s.changed(v2)
			s.deleted(v2)
			s.changed(other)
		},
		// A new list after a broken watch shows no delete event.
		"new object in a new list": func(s *Store, _, _ *corev1.ConfigMap) { s.changed(other) },
	} {
		t.Run(name, func(t *testing.T) {
			e := update(t, events)
			if got, _ := e.store.Get(testID); got.Data.Name != "other writer" {
				t.Errorf("Get gives %q, want the new object", got.Data.Name)
			}
		})
	}
	// An object that loses its label and gets it again has the same UID.
	// The next write of this store stays visible.
	t.Run("label removed and set again", func(t *testing.T) {
		e := update(t, func(s *Store, v1, _ *corev1.ConfigMap) {
			s.deleted(v1)
			s.changed(v1)
		})
		if got, _ := e.store.Get(testID); got.Data.Name != "second" {
			t.Errorf("Get gives %q, want the write of this store", got.Data.Name)
		}
	})
}

// A person deletes the ConfigMap of a template that this store made while
// the watch is broken. The informer never shows the object. A write or a
// delete that gets the status "not found" removes the entry.
func TestStoreNotFoundRemovesAnOwnWrite(t *testing.T) {
	ctx := context.Background()
	for name, call := range map[string]func(s *Store) error{
		"Update":       func(s *Store) error { _, err := s.Update(ctx, testID, "1", valid()); return err },
		"MarkDeleting": func(s *Store) error { return s.MarkDeleting(ctx, testID) },
		"Remove":       func(s *Store) error { return s.Remove(ctx, testID) },
	} {
		e := newStoreEnv(t, rulesOf(t, testRules))
		if _, err := e.store.Create(ctx, testID, valid()); err != nil {
			t.Fatal(err)
		}
		if err := e.client.CoreV1().ConfigMaps(testNamespace).Delete(ctx, ObjectName(testID), metav1.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
		if err := call(e.store); err != nil && !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
		if _, ok := e.store.Get(testID); ok {
			t.Errorf("%s: the entry stays after the status \"not found\"", name)
		}
	}
}

// A write of a different process comes after a write of this store, and a
// new list after a broken watch gives only the write of the different
// process. The informer shows it before the call of the write returns. Get
// gives the write of the different process, and a change with the version
// of Get is successful. An event of an older version during a write does
// not remove the write: a read after the write sees it.
func TestStoreWriteOfADifferentWriterDuringAWrite(t *testing.T) {
	e := newStoreEnv(t, rulesOf(t, testRules))
	ctx := context.Background()
	if _, err := e.store.Create(ctx, testID, valid()); err != nil {
		t.Fatal(err)
	}
	v1 := e.stored(testID)
	e.store.changed(v1.DeepCopy())
	// The write of this store: the reply comes after the events below.
	d := valid()
	d.Name = "this store"
	v2 := v1.DeepCopy()
	v2.Data[DataKey] = content(t, d)
	v2, err := e.client.CoreV1().ConfigMaps(testNamespace).Update(ctx, v2, metav1.UpdateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	foreign := v2.DeepCopy()
	foreign.Data[DataKey] = content(t, Data{Name: "other writer", Scope: text("user")})
	if err := e.server.Store(foreign); err != nil {
		t.Fatal(err)
	}
	// The new list skips the version of this store.
	e.store.changed(e.stored(testID))
	e.store.wrote(testID, v1.ResourceVersion, v2)

	got, _ := e.store.Get(testID)
	if got.Data.Name != "other writer" {
		t.Fatalf("Get gives %q, want the write of the different process", got.Data.Name)
	}
	d.Name = "after"
	if _, err := e.store.Update(ctx, testID, got.Version, d); err != nil {
		t.Errorf("Update with the version of Get: %v", err)
	}
	if got, _ := e.store.Get(testID); got.Data.Name != "after" {
		t.Errorf("Get after the update gives %q, want after", got.Data.Name)
	}

	// The informer is late: during the next write it shows the version
	// that the write replaced. The write stays visible.
	before := e.stored(testID)
	e.store.changed(before.DeepCopy())
	d.Name = "next"
	next := before.DeepCopy()
	next.Data[DataKey] = content(t, d)
	next, err = e.client.CoreV1().ConfigMaps(testNamespace).Update(ctx, next, metav1.UpdateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	e.store.changed(before.DeepCopy())
	e.store.wrote(testID, before.ResourceVersion, next)
	if got, _ := e.store.Get(testID); got.Data.Name != "next" {
		t.Errorf("after an event of the replaced version, Get gives %q, want next", got.Data.Name)
	}
}

// Two stores write the same template: one gets a conflict. The write of the
// first store then gets to the second store through its informer.
func TestStoreTwoStoresConflict(t *testing.T) {
	e := newStoreEnv(t, rulesOf(t, testRules))
	other := e.newStore(rulesOf(t, testRules))
	e.run(e.store)
	e.run(other)
	ctx := context.Background()
	d := valid()
	created, err := e.store.Create(ctx, testID, d)
	if err != nil {
		t.Fatal(err)
	}
	e.eventually("the second store sees the template", func() bool { _, ok := other.Get(testID); return ok })
	seen, _ := other.Get(testID)
	d.Name = "from the first store"
	if _, err := e.store.Update(ctx, testID, created.Version, d); err != nil {
		t.Fatal(err)
	}
	d.Name = "from the second store"
	if _, err := other.Update(ctx, testID, seen.Version, d); !errors.Is(err, ErrConflict) {
		t.Errorf("second write with the same version: %v, want ErrConflict", err)
	}
	e.eventually("the second store gets the write of the first store", func() bool {
		got, _ := other.Get(testID)
		return got.Data.Name == "from the first store"
	})
	if _, err := other.Create(ctx, testID, d); !errors.Is(err, ErrExists) {
		t.Errorf("Create of a name that exists: %v, want ErrExists", err)
	}
}

// After the administrator makes limits.memory smaller, the store gives the
// status blocked for a template above the limit, with one warning. With the
// old limit again, the template is usable.
func TestStoreSetRulesBlocks(t *testing.T) {
	large := rulesOf(t, "templates: {enabled: true, limits: {memory: 4Gi}}\n")
	small := rulesOf(t, "templates: {enabled: true, limits: {memory: 1Gi}}\n")
	d := valid()
	d.MemoryLimit = text("2Gi")
	e := newStoreEnv(t, large, configMap(testID, content(t, d)))
	e.run(e.store)
	if got, _ := e.store.Get(testID); got.Status != policy.StatusUsable {
		t.Fatalf("status %d, want usable", got.Status)
	}
	e.store.SetRules(small)
	got, _ := e.store.Get(testID)
	if got.Status != policy.StatusBlocked || got.Policy.Blocked != "memory_limit: the value must be from 16Mi to 1Gi" {
		t.Errorf("after the smaller limit: status %d, Blocked %q", got.Status, got.Policy.Blocked)
	}
	e.store.SetRules(small)
	if n := len(e.logs.records(t, "a user template does not agree")); n != 1 {
		t.Errorf("%d warnings, want 1: the template became blocked one time", n)
	}
	e.store.SetRules(large)
	if got, _ := e.store.Get(testID); got.Status != policy.StatusUsable || got.Policy.Blocked != "" {
		t.Errorf("with the old limit: status %d, Blocked %q", got.Status, got.Policy.Blocked)
	}
}

// MarkDeleting writes the annotation with the time of the call, and a read
// sees it at once. A second call sends no request. For a conflict of the
// resource version, it reads the ConfigMap again and tries one more time.
func TestStoreMarkDeleting(t *testing.T) {
	e := newStoreEnv(t, rulesOf(t, testRules))
	ctx := context.Background()
	if _, err := e.store.Create(ctx, testID, valid()); err != nil {
		t.Fatal(err)
	}
	// A different writer changes the object, and this store does not see
	// the change.
	cm := e.stored(testID)
	cm.Labels["example.test/other"] = "yes"
	if err := e.server.Store(cm); err != nil {
		t.Fatal(err)
	}
	var updates atomic.Int32
	e.client.PrependReactor("update", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		updates.Add(1)
		return false, nil, nil
	})
	if err := e.store.MarkDeleting(ctx, testID); err != nil {
		t.Fatal(err)
	}
	stored := e.stored(testID)
	if stored.Annotations[AnnotationDeleting] != "2026-01-01T00:00:00Z" || stored.Labels["example.test/other"] != "yes" {
		t.Errorf("the ConfigMap after MarkDeleting: %+v", stored.ObjectMeta)
	}
	if n := updates.Load(); n != 2 {
		t.Errorf("%d update requests, want 2: one conflict and one more attempt", n)
	}
	got, _ := e.store.Get(testID)
	if got.Status != policy.StatusDeleting {
		t.Errorf("status %d after MarkDeleting, want in deletion", got.Status)
	}
	if d := e.store.Deleting(); !d[testID].Equal(e.clock.Now()) {
		t.Errorf("Deleting = %v", d)
	}
	if err := e.store.MarkDeleting(ctx, testID); !errors.Is(err, ErrDeleting) || updates.Load() != 2 {
		t.Errorf("second MarkDeleting: %v, %d update requests, want ErrDeleting and no request", err, updates.Load())
	}
	// A different process wrote the annotation, and this store does not
	// see it: the conflict, the read again, then ErrDeleting with no
	// second write.
	if _, err := e.store.Create(ctx, idBlocked, valid()); err != nil {
		t.Fatal(err)
	}
	cm = e.stored(idBlocked)
	cm.Annotations = map[string]string{AnnotationDeleting: "2025-12-31T10:00:00Z"}
	if err := e.server.Store(cm); err != nil {
		t.Fatal(err)
	}
	if err := e.store.MarkDeleting(ctx, idBlocked); !errors.Is(err, ErrDeleting) || updates.Load() != 3 {
		t.Errorf("MarkDeleting after the annotation of a different process: %v, %d update requests, want ErrDeleting and 3", err, updates.Load())
	}
	if got := e.stored(idBlocked).Annotations[AnnotationDeleting]; got != "2025-12-31T10:00:00Z" {
		t.Errorf("the annotation changed to %q", got)
	}
	if err := e.store.MarkDeleting(ctx, idOther); !errors.Is(err, ErrNotFound) {
		t.Errorf("MarkDeleting of an ID with no ConfigMap: %v, want ErrNotFound", err)
	}
}

// contextClient is a client whose reads of a ConfigMap fail when the context
// of the call ended. The simulated cluster of client-go ignores the context.
type contextClient struct{ kubernetes.Interface }

type contextCore struct{ typedcorev1.CoreV1Interface }

type contextConfigMaps struct {
	typedcorev1.ConfigMapInterface
}

func (c contextClient) CoreV1() typedcorev1.CoreV1Interface {
	return contextCore{c.Interface.CoreV1()}
}

func (c contextCore) ConfigMaps(namespace string) typedcorev1.ConfigMapInterface {
	return contextConfigMaps{c.CoreV1Interface.ConfigMaps(namespace)}
}

func (c contextConfigMaps) Get(ctx context.Context, name string, o metav1.GetOptions) (*corev1.ConfigMap, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return c.ConfigMapInterface.Get(ctx, name, o)
}

// The API server stores the annotation, but the reply is an error. The store
// reads the ConfigMap again. Only the annotation of this call is a success.
// The read does not depend on the context of the request.
func TestStoreMarkDeletingAfterALostReply(t *testing.T) {
	const other = "2025-12-31T10:00:00Z"
	lost := apierrors.NewTimeoutError("the reply is lost", 1)
	for name, c := range map[string]struct {
		// write changes the stored object. Nil stores nothing.
		write  func(stored, sent *corev1.ConfigMap)
		want   error
		status policy.Status
	}{
		"stored":     {func(stored, sent *corev1.ConfigMap) { stored.Annotations = sent.Annotations }, nil, policy.StatusDeleting},
		"not stored": {nil, lost, policy.StatusUsable},
		"a different call wrote the annotation": {func(stored, _ *corev1.ConfigMap) {
			stored.Annotations = map[string]string{AnnotationDeleting: other}
		}, ErrDeleting, policy.StatusUsable},
		"a new object with the same name": {func(stored, sent *corev1.ConfigMap) {
			stored.UID, stored.Annotations = "uid-new", sent.Annotations
		}, lost, policy.StatusUsable},
	} {
		t.Run(name, func(t *testing.T) {
			e := newStoreEnv(t, rulesOf(t, testRules))
			e.store.client = contextClient{e.client}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if _, err := e.store.Create(ctx, testID, valid()); err != nil {
				t.Fatal(err)
			}
			e.client.PrependReactor("update", "configmaps", func(action k8stesting.Action) (bool, runtime.Object, error) {
				if c.write != nil {
					cm := e.stored(testID)
					c.write(cm, action.(k8stesting.UpdateAction).GetObject().(*corev1.ConfigMap))
					if err := e.server.Store(cm); err != nil {
						t.Error(err)
					}
				}
				// The client went away: the request has no more time.
				cancel()
				return true, nil, lost
			})
			if err := e.store.MarkDeleting(ctx, testID); !errors.Is(err, c.want) {
				t.Errorf("MarkDeleting: %v, want %v", err, c.want)
			}
			got, _ := e.store.Get(testID)
			if got.Status != c.status {
				t.Errorf("status %d, want %d", got.Status, c.status)
			}
			if _, ok := e.store.Deleting()[testID]; ok != (c.status == policy.StatusDeleting) {
				t.Errorf("Deleting has the template: %t", ok)
			}
		})
	}
}

// Remove deletes the ConfigMap with the UID of the object in the cache. The
// status "not found" is a success, and a different UID is a conflict. The
// entry goes away when the informer shows the delete.
func TestStoreRemove(t *testing.T) {
	e := newStoreEnv(t, rulesOf(t, testRules), configMap(testID, content(t, valid())))
	e.run(e.store)
	ctx := context.Background()
	if err := e.store.Remove(ctx, testID); err != nil {
		t.Fatal(err)
	}
	if e.stored(testID) != nil {
		t.Error("the ConfigMap exists after Remove")
	}
	e.eventually("the entry goes away", func() bool { _, ok := e.store.Get(testID); return !ok })
	if err := e.store.Remove(ctx, testID); err != nil {
		t.Errorf("Remove of an ID with no ConfigMap: %v", err)
	}

	// A new object with the same name and a different UID. The second
	// store does not run: its cache keeps the object that it made.
	second := e.newStore(rulesOf(t, testRules))
	if _, err := second.Create(ctx, idOther, valid()); err != nil {
		t.Fatal(err)
	}
	replaced := e.stored(idOther)
	replaced.UID = "uid-new"
	if err := e.server.Store(replaced); err != nil {
		t.Fatal(err)
	}
	if err := second.Remove(ctx, idOther); !errors.Is(err, ErrConflict) {
		t.Errorf("Remove with an old UID: %v, want ErrConflict", err)
	}
	if e.stored(idOther) == nil {
		t.Error("Remove with an old UID deleted the new object")
	}
}

// A delete with kubectl removes the template from the cache.
func TestStoreSeesADelete(t *testing.T) {
	e := newStoreEnv(t, rulesOf(t, testRules), configMap(testID, content(t, valid())))
	e.run(e.store)
	if err := e.client.CoreV1().ConfigMaps(testNamespace).Delete(context.Background(), ObjectName(testID), metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	e.eventually("the entry goes away", func() bool { _, ok := e.store.Get(testID); return !ok })
}

// The store writes each failure of the watch to the log with the level
// error. The end of a watch is not a failure.
func TestStoreWatchFailures(t *testing.T) {
	e := newStoreEnv(t, rulesOf(t, testRules))
	e.store.watchFailed(nil, errors.New(strings.Repeat("x", 300)))
	e.store.watchFailed(nil, io.EOF)
	recs := e.logs.records(t, "the watch of the ConfigMaps")
	if len(recs) != 1 || recs[0]["level"] != "ERROR" || len(recs[0]["error"].(string)) != maxErrorText {
		t.Errorf("records %v, want one error record with a text of 256 bytes", recs)
	}
}

// After the template cache is complete, the reads send no request to
// Kubernetes (R8).
func TestStoreReadsSendNoRequest(t *testing.T) {
	set, err := policy.Parse([]byte("policies:\n  - {id: a, name: A, scope: user}\n"))
	if err != nil {
		t.Fatal(err)
	}
	e := newStoreEnv(t, rulesOf(t, testRules), configMap(testID, content(t, valid())))
	e.run(e.store)
	var requests atomic.Int32
	e.client.PrependReactor("*", "*", func(action k8stesting.Action) (bool, runtime.Object, error) {
		requests.Add(1)
		return true, nil, errors.New("no request is permitted")
	})
	s := &Source{File: policy.NewStore(set), Templates: e.store}
	for _, id := range []string{testID, "a", idOther} {
		e.store.Get(id)
		s.Lookup(id)
		s.Get(id)
		s.Entry(id)
	}
	e.store.List()
	e.store.Deleting()
	s.List()
	s.Entries()
	s.Conflicts()
	s.Synced()
	if n := requests.Load(); n != 0 {
		t.Errorf("the reads sent %d requests", n)
	}
}

// Run with -race: reads, writes, events, and new rules at the same time.
func TestStoreAtTheSameTime(t *testing.T) {
	e := newStoreEnv(t, rulesOf(t, testRules))
	e.run(e.store)
	ctx := context.Background()
	if _, err := e.store.Create(ctx, testID, valid()); err != nil {
		t.Fatal(err)
	}
	other := rulesOf(t, "templates: {enabled: true, limits: {memory: 1Gi}}\n")
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(3)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				if got, ok := e.store.Get(testID); ok {
					got.Data.Name = "changed"
					if got.Policy.Env != nil {
						got.Policy.Env["CHANGED"] = "yes"
					}
				}
				e.store.List()
				e.store.Deleting()
			}
		}()
		go func() {
			defer wg.Done()
			e.store.SetRules(other)
		}()
		go func() {
			defer wg.Done()
			if got, ok := e.store.Get(testID); ok {
				_, _ = e.store.Update(ctx, testID, got.Version, valid())
			}
		}()
	}
	wg.Wait()
	if got, _ := e.store.Get(testID); got.Data.Name == "changed" || got.Policy.Env["CHANGED"] != "" {
		t.Error("a caller changed the cache through a result of Get")
	}
}
