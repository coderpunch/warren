package kube

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/coderpunch/warren/internal/backend"
	"github.com/coderpunch/warren/internal/kubetest"
	"github.com/coderpunch/warren/internal/policy"
	"github.com/coderpunch/warren/internal/template"
)

// The tests of this file have a file policy and a user template with the
// same ID (docs/specs/06-writable-templates.md, section 7.3). They use the
// real template cache and the real source of policies.

const (
	sharedID  = "0b0e2f4c-3a59-4c1e-9a3e-1c2d3e4f5a6b"
	renamedID = "1b0e2f4c-3a59-4c1e-9a3e-1c2d3e4f5a6b"

	// sourceRules has a user template network with internet access, a short
	// retention time, and a schedule. The file policy has none of them. Thus
	// a rule of the template that applies to an object of the policy shows.
	sourceRules = `
templates:
  enabled: true
  scopes: [user, shared]
  networkProfiles: {internet: {egress: internet, dns: true}}
  base:
    storage: {retention: 1h}
    reset: {schedule: "0 * * * *", timeZone: UTC}
policies:
  - {id: other, name: Other, scope: user, storage: {type: ephemeral}}
`
	usableData  = `{"version": 1, "data": {"name": "T", "scope": "user", "network_profile": "internet"}}`
	blockedData = `{"version": 1, "data": {"name": "T", "scope": "user", "network_profile": "internet", "env": {"OPEN_TERMINAL_API_KEY": "x"}}}`
	heldData    = `{"version": 2, "data": {}}`
	// ephemeralFile is a storage entry of a file policy.
	ephemeralFile = ", storage: {type: ephemeral}"
)

// withFilePolicy returns sourceRules with a file policy with the ID.
func withFilePolicy(id, more string) string {
	return sourceRules + "  - {id: " + id + ", name: File, scope: user, network: {egress: none}" + more + "}\n"
}

// sourceEnv is a test environment with the real source of policies.
type sourceEnv struct {
	*testEnv
	files  *policy.Store
	source *template.Source
	store  *template.Store
	logs   *syncBuffer
}

func newSourceEnv(t *testing.T, file string, mod func(*Config)) *sourceEnv {
	t.Helper()
	set := parsePolicies(t, file)
	e := &sourceEnv{files: policy.NewStore(set), logs: &syncBuffer{}}
	e.source = &template.Source{File: e.files}
	rules := template.NewRules(set.TemplateRules())
	e.source.SetRules(rules)
	e.testEnv = newTestEnv(t, func(c *Config) {
		client := c.Client.(*fake.Clientset)
		var uid atomic.Int64
		client.PrependReactor("create", "configmaps", func(a k8stesting.Action) (bool, runtime.Object, error) {
			a.(k8stesting.CreateAction).GetObject().(*corev1.ConfigMap).UID = types.UID(fmt.Sprintf("cm-%d", uid.Add(1)))
			return false, nil, nil
		})
		kubetest.NewStrict(client, corev1.SchemeGroupVersion.WithResource("configmaps"), kubetest.Options{Now: c.Now})
		c.Logger = slog.New(slog.NewJSONHandler(e.logs, nil))
		store, err := template.NewStore(template.StoreConfig{Client: client, Namespace: testNamespace, Logger: c.Logger, Now: c.Now}, rules)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		store.Run(ctx)
		waitFor(t, "the template cache", store.Synced)
		// Refer to startManager: a watch of the simulated cluster must
		// operate before the first write.
		waitFor(t, "the watch of the ConfigMaps", func() bool {
			for _, a := range client.Actions() {
				if a.Matches("watch", "configmaps") {
					return true
				}
			}
			return false
		})
		time.Sleep(20 * time.Millisecond)
		e.source.Templates, e.store = store, store
		c.Policies, c.Templates = e.source, store
		if mod != nil {
			mod(c)
		}
	})
	return e
}

// makeTemplate makes the ConfigMap of the user template with the ID
// sharedID, and waits for its status in the template cache.
func (e *sourceEnv) makeTemplate(data string, deleting bool, want policy.Status) {
	e.t.Helper()
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: template.ObjectName(sharedID), Namespace: testNamespace,
			Labels: map[string]string{template.LabelManagedBy: template.ManagedByValue, template.LabelKind: template.KindValue}},
		Data: map[string]string{template.DataKey: data},
	}
	if _, err := e.client.CoreV1().ConfigMaps(testNamespace).Create(context.Background(), cm, metav1.CreateOptions{}); err != nil {
		e.t.Fatal(err)
	}
	waitFor(e.t, "the user template", func() bool { _, ok := e.store.Get(sharedID); return ok })
	if deleting {
		if err := e.store.MarkDeleting(context.Background(), sharedID); err != nil {
			e.t.Fatal(err)
		}
	}
	if entry, _ := e.store.Get(sharedID); entry.Status != want {
		e.t.Fatalf("status of the user template = %v, want %v", entry.Status, want)
	}
}

// file replaces the policy file.
func (e *sourceEnv) file(text string) { e.files.Replace(parsePolicies(e.t, text)) }

// reapFor does runs of the reaper with a time between two runs, and waits
// for the scheduled resets of each run.
func (e *sourceEnv) reapFor(runs int, step time.Duration) {
	e.t.Helper()
	for range runs {
		e.reapAndSettle(e.m)
		time.Sleep(10 * time.Millisecond) // The caches get the writes of the run.
		e.clock.Advance(step)
	}
}

// wantVolume makes sure that a volume is the same object, that it is not in
// deletion, and that it has a source.
func (e *sourceEnv) wantVolume(name string, uid types.UID, source string) *corev1.PersistentVolumeClaim {
	e.t.Helper()
	v := e.storedVolume(name)
	if v == nil || v.UID != uid || v.DeletionTimestamp != nil {
		e.t.Fatalf("the volume %s went away, or it is in deletion or replaced: %+v", name, v)
	}
	if v.Labels[LabelSource] != source {
		e.t.Errorf("the volume %s has the source %q, want %q", name, v.Labels[LabelSource], source)
	}
	return v
}

// A file policy goes away, or gets a new ID, while the ConfigMap of a user
// template has its ID. In each status of the template, the pod of the policy
// stops with the reason no_policy, its network policy gets no permission,
// and its volumes stay with no mark, also after the delete delay, the
// retention time, and the schedule of the template. The delete of the
// template ends.
func TestFilePolicyGoneKeepsItsObjects(t *testing.T) {
	cases := []struct {
		name, data string
		deleting   bool
		status     policy.Status
		after      string
	}{
		{"in deletion", usableData, true, policy.StatusDeleting, sourceRules},
		{"usable", usableData, false, policy.StatusUsable, sourceRules},
		{"held", heldData, false, policy.StatusHeld, sourceRules},
		{"blocked", blockedData, false, policy.StatusBlocked, sourceRules},
		{"in deletion, new ID of the policy", usableData, true, policy.StatusDeleting, withFilePolicy(renamedID, "")},
		{"usable, new ID of the policy", usableData, false, policy.StatusUsable, withFilePolicy(renamedID, "")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// The policy has a schedule and a retention time of its own: the
			// volumes get the marks.
			e := newSourceEnv(t, withFilePolicy(sharedID, `, storage: {retention: 1000h}, reset: {schedule: "0 0 1 1 *", timeZone: UTC}`),
				func(c *Config) { c.VolumeDeleteDelay, c.IdleTimeout = 10*time.Minute, 0 })
			alice, bob := fileRef(sharedID, "alice"), fileRef(sharedID, "bob")
			lease := e.acquire(alice)
			defer lease.Release()
			e.acquire(bob).Release()
			e.stop(bob)
			e.makeTemplate(c.data, c.deleting, c.status)
			// A volume of a version of warren with no source label.
			e.makeTemplateVolume("wr-old", sharedID, "user")
			old := e.storedVolume("wr-old")
			delete(old.Labels, LabelSource)
			e.storeVolume(old)
			e.reapFor(3, time.Minute)
			unused, inUse := bob.Ref.Name(), alice.Ref.Name()
			uids := map[string]types.UID{unused: e.volumeUID(unused), inUse: e.volumeUID(inUse), "wr-old": e.volumeUID("wr-old")}
			if e.wantVolume(unused, uids[unused], SourceFile).Annotations[AnnotationUnusedSince] == "" {
				t.Fatal("the unused volume has no mark")
			}
			np := e.policyOf(alice)
			if np.Labels[LabelSource] != SourceFile || e.m.pod(inUse).Labels[LabelSource] != SourceFile || e.secrets()[0].Labels[LabelSource] != SourceFile {
				t.Error("a pod, a Secret, or a network policy does not have the source label")
			}
			var wider atomic.Bool
			e.client.PrependReactor("*", "networkpolicies", func(a k8stesting.Action) (bool, runtime.Object, error) {
				if u, ok := a.(k8stesting.UpdateAction); ok && a.GetVerb() == "update" {
					if got := u.GetObject().(*networkingv1.NetworkPolicy); got.Name == np.Name && len(got.Spec.Egress) > len(np.Spec.Egress) {
						wider.Store(true)
					}
				}
				return false, nil, nil
			})

			e.file(c.after)
			e.reapFor(1, time.Minute)
			waitDone(t, lease, causeConfiguration)
			waitFor(t, "end of the pod", func() bool { return e.m.pod(inUse) == nil })
			e.reapFor(20, 10*time.Minute)

			for name, uid := range uids {
				source := SourceFile
				if name == "wr-old" {
					source = ""
				}
				v := e.wantVolume(name, uid, source)
				if len(v.Annotations) > 2 || v.Annotations[AnnotationUnusedSince] != "" || v.Annotations[AnnotationResetSchedule] != "" {
					t.Errorf("the volume %s has a mark: %v", name, v.Annotations)
				}
			}
			if wider.Load() {
				t.Error("the network policy of the pod got more access")
			}
			stops := logRecords(t, e.logs, "sandbox deleted")
			if n := len(withReason(stops, "no_policy")); n != 1 || len(withReason(stops, "api")) != 1 || len(stops) != 2 {
				t.Errorf("stops of pods: %v, want one with the reason no_policy", stops)
			}
			_, exists := e.store.Get(sharedID)
			if exists == c.deleting {
				t.Errorf("the ConfigMap exists: %v, in deletion: %v", exists, c.deleting)
			}
			const stay = "sandboxes or volumes with the ID of a deleted user template stay."
			records := 0
			for _, line := range strings.Split(e.logs.String(), "\n") {
				if strings.Contains(line, stay) && strings.Contains(line, `"volumes":3`) {
					records++
				}
			}
			if want := map[bool]int{true: 1, false: 0}[c.deleting]; records != want {
				t.Errorf("%d records about the volumes that stay, want %d", records, want)
			}
		})
	}
}

// A user template that has the ID of a previous file policy: no request and
// no operation of the management API uses, stops, or changes the pod and the
// volume of the policy. The log has one record in fileObjectWarnInterval.
func TestTemplateRequestsForAFileSandbox(t *testing.T) {
	e := newSourceEnv(t, withFilePolicy(sharedID, ""), nil)
	file, req := fileRef(sharedID, "alice"), templateRef(sharedID, "alice")
	name := req.Ref.Name()
	lease := e.acquire(file)
	defer lease.Release()
	e.makeTemplate(usableData, false, policy.StatusUsable)
	e.file(sourceRules)
	ctx := context.Background()
	acquire := func() error {
		c, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		defer cancel()
		_, err := e.m.Acquire(c, req)
		return err
	}
	operations := []struct {
		name string
		do   func() error
		want error
	}{
		{"acquire", acquire, backend.ErrStartFailed},
		{"start", func() error { return e.m.Start(ctx, req) }, backend.ErrStartFailed},
		{"restart", func() error { return e.m.Restart(ctx, req) }, backend.ErrStartFailed},
		{"stop", func() error { return e.m.Stop(ctx, req.Ref) }, errFileObject},
		{"reset", func() error { return e.m.Reset(ctx, req.Ref) }, errFileObject},
		{"delete", func() error { return e.m.Delete(ctx, req.Ref) }, errFileObject},
	}
	version, pod := e.storedVolume(name).ResourceVersion, e.m.pod(name).UID
	examine := func(when string, withPod bool) {
		t.Helper()
		for _, op := range operations {
			if op.name == "stop" && !withPod {
				continue // There is no pod to stop, and the operation changes nothing.
			}
			if err := op.do(); !errors.Is(err, op.want) {
				t.Errorf("%s, %s: %v, want %v", when, op.name, err, op.want)
			}
		}
		if v := e.storedVolume(name); v == nil || v.ResourceVersion != version || v.DeletionTimestamp != nil {
			t.Errorf("%s: the volume of the file policy changed: %+v", when, v)
		}
		if s := e.m.InstanceStatus(req.Ref); s != StatusStopped {
			t.Errorf("%s: status = %q", when, s)
		}
		if list := e.m.Instances(sharedID); len(list) != 0 {
			t.Errorf("%s: instances = %+v", when, list)
		}
	}
	examine("with the pod", true)
	if p := e.m.pod(name); p == nil || p.UID != pod || p.DeletionTimestamp != nil || stopDecided(p) || e.podDeletes(name) != 0 {
		t.Fatalf("an operation of the template changed the pod: %+v", p)
	}
	if isDone(lease) {
		t.Error("the lease on the pod of the policy ended")
	}
	e.m.Reap(ctx)
	waitFor(t, "end of the pod", func() bool { return e.m.pod(name) == nil })
	examine("with no pod", false)

	const text = "a user template has the ID of a previous file policy"
	count := func() (n int) {
		for _, line := range strings.Split(e.logs.String(), "\n") {
			if strings.Contains(line, text) && strings.Contains(line, `"sandbox":"`+name+`","template":"`+sharedID+`"`) {
				n++
			}
		}
		return n
	}
	if n := count(); n != 1 {
		t.Errorf("%d records about the refused requests, want 1", n)
	}
	e.clock.Advance(fileObjectWarnInterval)
	e.m.Reap(ctx)
	examine("after the interval", false)
	if n := count(); n != 2 {
		t.Errorf("%d records after the interval, want 2", n)
	}
	if n := len(e.pods()); n != 0 {
		t.Errorf("%d pods, want none", n)
	}
	// A sandbox of the template with a different user operates.
	e.acquire(templateRef(sharedID, "bob")).Release()
	// After an administrator deletes the volume, the template has the name.
	if err := e.client.CoreV1().PersistentVolumeClaims(testNamespace).Delete(ctx, name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	e.waitVolumeVersion(name)
	e.acquire(req).Release()
	e.wantVolume(name, e.volumeUID(name), SourceTemplate)
}

// The pod of a file policy with no volume: a request of the user template
// waits for the end of the pod, and does not stop it.
func TestTemplateRequestWaitsForAFilePod(t *testing.T) {
	e := newSourceEnv(t, withFilePolicy(sharedID, ephemeralFile), nil)
	req := templateRef(sharedID, "alice")
	name := req.Ref.Name()
	e.acquire(fileRef(sharedID, "alice")).Release()
	e.makeTemplate(usableData, false, policy.StatusUsable)
	e.file(sourceRules)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := e.m.Acquire(ctx, req); !errors.Is(err, backend.ErrNotReady) {
		t.Errorf("Acquire = %v, want ErrNotReady", err)
	}
	for op, err := range map[string]error{"start": e.m.Start(context.Background(), req), "restart": e.m.Restart(context.Background(), req)} {
		if !errors.Is(err, backend.ErrNotReady) {
			t.Errorf("%s = %v, want ErrNotReady", op, err)
		}
	}
	if err := e.m.Delete(context.Background(), req.Ref); !errors.Is(err, errFileObject) {
		t.Errorf("delete = %v", err)
	}
	if n := e.podDeletes(name); n != 0 {
		t.Fatalf("%d delete requests for the pod of the file policy", n)
	}
	e.m.Reap(context.Background())
	waitFor(t, "end of the pod", func() bool { return e.m.pod(name) == nil })
	e.acquire(req).Release()
	if got := e.m.pod(name).Labels[LabelSource]; got != SourceTemplate {
		t.Errorf("source of the new pod = %q", got)
	}
}

// A file policy gets the ID of a user template. The pod of the template gives
// no lease to the users of the policy, and it stops. The volume has the
// source of the file policy before the new pod exists. A volume that the
// file policy did not use keeps its source. When the file policy goes away
// again, the delete of the template deletes only the second volume.
func TestFilePolicyTakesATemplateVolume(t *testing.T) {
	for _, by := range []string{"request", "start operation", "restart operation", "reaper"} {
		t.Run(by, func(t *testing.T) {
			t.Parallel()
			e := newSourceEnv(t, sourceRules, func(c *Config) { c.IdleTimeout = 0 })
			e.makeTemplate(usableData, false, policy.StatusUsable)
			alice, bob, file := templateRef(sharedID, "alice"), templateRef(sharedID, "bob"), fileRef(sharedID, "alice")
			name, other := alice.Ref.Name(), bob.Ref.Name()
			e.acquire(alice).Release()
			e.acquire(bob).Release()
			e.stop(bob)
			uid, otherUID, pod := e.volumeUID(name), e.volumeUID(other), e.m.pod(name).UID
			e.wantVolume(name, uid, SourceTemplate)
			var early atomic.Bool
			e.client.PrependReactor("create", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
				if v := e.storedVolume(name); v == nil || v.Labels[LabelSource] != SourceFile {
					early.Store(true)
				}
				return false, nil, nil
			})

			e.file(withFilePolicy(sharedID, ""))
			reason := "no_policy"
			switch by {
			case "request":
			case "start operation":
				if err := e.m.Start(context.Background(), file); err != nil {
					t.Fatal(err)
				}
			case "restart operation":
				reason = "api_restart"
				if err := e.m.Restart(context.Background(), file); err != nil {
					t.Fatal(err)
				}
			case "reaper":
				e.m.Reap(context.Background())
				waitFor(t, "end of the pod of the template", func() bool { return e.m.pod(name) == nil })
				e.wantVolume(name, uid, SourceTemplate)
			}
			if p := e.m.pod(name); by != "request" && p != nil && p.UID == pod {
				t.Errorf("the pod of the template operates after the %s", by)
			}
			res := e.acquireAsync(context.Background(), e.m, file)
			waitFor(t, "pod of the file policy", func() bool { p := e.m.pod(name); return p != nil && p.UID != pod })
			e.makeReady(name)
			r := <-res
			if r.err != nil {
				t.Fatal(r.err)
			}
			defer r.lease.Release()
			if got := e.m.pod(name).Labels[LabelSource]; got != SourceFile || early.Load() {
				t.Errorf("source of the pod = %q, pod before the change of the volume: %v", got, early.Load())
			}
			e.waitVolumeVersion(name)
			if n := len(withReason(logRecords(t, e.logs, "sandbox deleted"), reason)); n != 1 {
				t.Errorf("%d stops with the reason %s, want 1", n, reason)
			}
			e.wantVolume(name, uid, SourceFile)
			e.reapFor(3, time.Minute)
			e.wantVolume(other, otherUID, SourceTemplate)

			if err := e.store.MarkDeleting(context.Background(), sharedID); err != nil {
				t.Fatal(err)
			}
			e.reapFor(2, time.Minute)
			e.wantVolume(other, otherUID, SourceTemplate)
			e.file(sourceRules)
			e.reapFor(6, time.Minute)
			e.wantVolume(name, uid, SourceFile)
			if v := e.storedVolume(other); v != nil {
				t.Errorf("the volume of the template stays: %+v", v)
			}
			if _, ok := e.store.Get(sharedID); ok {
				t.Error("the delete of the template did not end")
			}
		})
	}
}

// The change of the source of a volume: with a conflict, the start reads the
// volume again. With a different error, the start makes no pod, and leaves
// no Secret and no network policy.
func TestAdoptVolumeErrors(t *testing.T) {
	for _, conflict := range []bool{true, false} {
		e := newSourceEnv(t, sourceRules, nil)
		e.makeTemplate(usableData, false, policy.StatusUsable)
		req, file := templateRef(sharedID, "alice"), fileRef(sharedID, "alice")
		name := req.Ref.Name()
		e.acquire(req).Release()
		e.stop(req)
		uid := e.volumeUID(name)
		e.file(withFilePolicy(sharedID, ""))
		if conflict {
			e.beforeVolumeRequest("patch", name, func(v *corev1.PersistentVolumeClaim) {
				v.Annotations["example.test/mark"] = "yes"
			})
			e.acquire(file).Release()
			e.wantVolume(name, uid, SourceFile)
			if e.conflicts.Load() == 0 {
				t.Error("the test made no conflict")
			}
			continue
		}
		objects := func() string {
			var names []string
			for _, s := range e.secrets() {
				names = append(names, "secret/"+s.Name)
			}
			for n := range e.networkPolicies() {
				names = append(names, "networkpolicy/"+n)
			}
			sort.Strings(names)
			return strings.Join(names, " ")
		}
		before := objects()
		e.client.PrependReactor("patch", "persistentvolumeclaims", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, errors.New("refused by the test")
		})
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := e.m.Acquire(ctx, file); err == nil || !strings.Contains(err.Error(), "refused by the test") {
			t.Errorf("Acquire = %v, want the error of the patch", err)
		}
		if after := objects(); len(e.pods()) != 0 || after != before {
			t.Errorf("%d pods after the start, and these objects:\n%s\nbefore the start:\n%s", len(e.pods()), after, before)
		}
		e.wantVolume(name, uid, SourceTemplate)
	}
}

// A different process changes the source of the volume between a read and a
// delete request of a user template: the volume stays. This is the case for
// the reset, the delete, and the delete of the template.
func TestTemplateDeletesLoseAgainstAFilePolicy(t *testing.T) {
	adopt := func(v *corev1.PersistentVolumeClaim) { v.Labels[LabelSource] = SourceFile }
	for name, do := range map[string]func(e *sourceEnv, req backend.Request) error{
		"reset":  func(e *sourceEnv, req backend.Request) error { return e.m.Reset(context.Background(), req.Ref) },
		"delete": func(e *sourceEnv, req backend.Request) error { return e.m.Delete(context.Background(), req.Ref) },
		"delete of the template": func(e *sourceEnv, _ backend.Request) error {
			if err := e.store.MarkDeleting(context.Background(), sharedID); err != nil {
				return err
			}
			if _, volumes, _, err := e.m.DeleteTemplate(context.Background(), sharedID); volumes != 0 || err != nil {
				return fmt.Errorf("DeleteTemplate = %d volumes, %v", volumes, err)
			}
			return errFileObject
		},
	} {
		e := newSourceEnv(t, sourceRules, nil)
		e.makeTemplate(usableData, false, policy.StatusUsable)
		req := templateRef(sharedID, "alice")
		volume := e.stoppedVolume(req)
		uid := e.volumeUID(volume)
		e.waitVolumeVersion(volume)
		e.beforeVolumeRequest("delete", volume, adopt)
		if err := do(e, req); !errors.Is(err, errFileObject) {
			t.Errorf("%s: %v, want errFileObject", name, err)
		}
		e.wantVolume(volume, uid, SourceFile)
	}
}

// The API server refuses the pod of a user template, and a file policy took
// the new volume of that start at the same time. The volume stays.
func TestFailedTemplateStartKeepsAnAdoptedVolume(t *testing.T) {
	for _, adopted := range []bool{true, false} {
		e := newSourceEnv(t, sourceRules, nil)
		e.makeTemplate(usableData, false, policy.StatusUsable)
		req := templateRef(sharedID, "alice")
		name := req.Ref.Name()
		e.client.PrependReactor("create", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
			if v := e.storedVolume(name); adopted && v != nil {
				v.Labels[LabelSource] = SourceFile
				e.storeVolume(v)
			}
			return true, nil, apierrors.NewForbidden(corev1.Resource("pods"), name, errors.New("test"))
		})
		if _, err := e.m.Acquire(context.Background(), req); err == nil {
			t.Fatal("no error of the start")
		}
		if v := e.storedVolume(name); (v != nil) != adopted {
			t.Errorf("adopted %v: volume after the start: %+v", adopted, v)
		}
	}
}

// Kubernetes refuses the pod of a user template and writes the new volume of
// that start at the same time, some times. The volume goes away.
func TestFailedTemplateStartDeletesAVolumeThatChanges(t *testing.T) {
	e := newSourceEnv(t, sourceRules, nil)
	e.makeTemplate(usableData, false, policy.StatusUsable)
	req := templateRef(sharedID, "alice")
	name := req.Ref.Name()
	e.client.PrependReactor("create", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(corev1.Resource("pods"), name, errors.New("test"))
	})
	var writes atomic.Int64
	e.client.PrependReactor("delete", "persistentvolumeclaims", func(k8stesting.Action) (bool, runtime.Object, error) {
		if v := e.storedVolume(name); v != nil && writes.Add(1) <= 5 {
			e.storeVolume(v)
		}
		return false, nil, nil
	})
	if _, err := e.m.Acquire(context.Background(), req); err == nil {
		t.Fatal("no error of the start")
	}
	if v := e.storedVolume(name); v != nil || e.conflicts.Load() != 5 {
		t.Errorf("volume after the start: %+v, %d conflicts, want 5", v, e.conflicts.Load())
	}
	if n := len(withReason(logRecords(t, e.logs, "volume deleted"), "start_failed")); n != 1 {
		t.Errorf("%d records of the delete, want 1", n)
	}
}

// The volume cache does not show the volume of a file policy: the start of a
// user template finds the source on the API server, before it writes an
// object.
func TestTemplateStartReadsTheSourceFromTheAPIServer(t *testing.T) {
	e := newSourceEnv(t, withFilePolicy(sharedID, ""), nil)
	name := e.stoppedVolume(fileRef(sharedID, "alice"))
	e.makeTemplate(usableData, false, policy.StatusUsable)
	e.file(sourceRules)
	e.m.Reap(context.Background())
	e.waitVolumeVersion(name)
	version := e.storedVolume(name).ResourceVersion
	req := templateRef(sharedID, "alice")
	pol, _ := e.source.Lookup(sharedID)
	e.client.ClearActions()
	// createObjects does not read the cache. start examines the cache first.
	if made, err := e.m.createObjects(context.Background(), name, req, pol); made || !errors.Is(err, backend.ErrStartFailed) {
		t.Errorf("createObjects = %v, %v, want ErrStartFailed", made, err)
	}
	for _, a := range e.client.Actions() {
		if verb := a.GetVerb(); verb != "get" {
			t.Errorf("the start sent the request %s %s", verb, a.GetResource().Resource)
		}
	}
	if v := e.storedVolume(name); v == nil || v.ResourceVersion != version {
		t.Errorf("the volume of the file policy changed: %+v", v)
	}
}

// A second process has a file policy with the ID. It takes the volume, uses
// it, and stops its pod between the volume read and the pod create request of
// a start of the user template. The template gets no lease on the volume, also
// when the delete requests of the new pod and of its Secret fail.
func TestTemplateStartLosesAgainstADifferentProcess(t *testing.T) {
	for _, fails := range []bool{false, true} {
		t.Run(fmt.Sprintf("the deletes fail: %v", fails), func(t *testing.T) {
			e := newSourceEnv(t, sourceRules, nil)
			e.makeTemplate(usableData, false, policy.StatusUsable)
			req, file := templateRef(sharedID, "alice"), fileRef(sharedID, "alice")
			name := e.stoppedVolume(req)
			uid := e.volumeUID(name)

			cfg := e.m.cfg
			cfg.Policies, cfg.Templates = policy.NewStore(parsePolicies(t, withFilePolicy(sharedID, ""))), nil
			other := e.newManager(cfg)
			var once sync.Once
			var refuse, refuseSecret atomic.Bool
			cfg = e.m.cfg
			cfg.Client = &createHook{Interface: e.client, before: func() error {
				once.Do(func() {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					res := e.acquireAsync(ctx, other, file)
					waitFor(t, "pod of the file policy", func() bool { return e.m.pod(name) != nil })
					e.makeReady(name)
					r := <-res
					if r.err != nil {
						t.Errorf("lease of the file policy: %v", r.err)
						return
					}
					r.lease.Release()
					if err := other.Stop(ctx, file.Ref); err != nil {
						t.Error(err)
					}
					waitFor(t, "end of the pod of the file policy", func() bool { return len(e.pods()) == 0 })
					refuse.Store(fails)
					refuseSecret.Store(fails)
				})
				return nil
			}}
			e.client.PrependReactor("delete", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
				if refuse.Swap(false) {
					return true, nil, errors.New("refused by the test")
				}
				return false, nil, nil
			})
			e.client.PrependReactor("delete", "secrets", func(k8stesting.Action) (bool, runtime.Object, error) {
				if refuseSecret.Swap(false) {
					return true, nil, errors.New("refused by the test")
				}
				return false, nil, nil
			})
			m := e.newManager(cfg)
			if err := m.start(context.Background(), req, false); !errors.Is(err, backend.ErrStartFailed) {
				t.Errorf("start = %v, want ErrStartFailed", err)
			}
			if n := len(e.pods()); n != map[bool]int{false: 0, true: 1}[fails] {
				t.Fatalf("%d pods after the start", n)
			}
			if fails {
				// The cache can still have the pod of the file policy, which was
				// also ready.
				uid := e.pods()[0].UID
				e.setStatus(name, readyStatus)
				waitFor(t, "ready pod in the cache", func() bool { p := m.pod(name); return p != nil && p.UID == uid && podReady(p) })
				waitFor(t, "source in the cache", func() bool { return !templateMade(m.volume(name).Labels) })
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if _, err := m.Acquire(ctx, req); !errors.Is(err, backend.ErrStartFailed) {
				t.Errorf("Acquire = %v, want ErrStartFailed", err)
			}
			if n := len(e.pods()); n != 0 {
				t.Errorf("%d pods stay", n)
			}
			e.wantVolume(name, uid, SourceFile)
		})
	}
}

// The read of the volume after the pod create request fails. The start does
// not know the source of the volume, thus it removes its pod and its Secret.
// The volume stays.
func TestTemplateStartNeedsTheSecondReadOfTheVolume(t *testing.T) {
	e := newSourceEnv(t, sourceRules, nil)
	e.makeTemplate(usableData, false, policy.StatusUsable)
	req := templateRef(sharedID, "alice")
	name := e.stoppedVolume(req)
	uid := e.volumeUID(name)
	// The Secret of the previous pod stays until a run of the reaper.
	secrets := len(e.secrets())
	var fail atomic.Bool
	e.client.PrependReactor("get", "persistentvolumeclaims", func(k8stesting.Action) (bool, runtime.Object, error) {
		if fail.Swap(false) {
			return true, nil, errors.New("refused by the test")
		}
		return false, nil, nil
	})
	cfg := e.m.cfg
	cfg.Client = &createHook{Interface: e.client, before: func() error {
		fail.Store(true)
		return nil
	}}
	m := e.newManager(cfg)
	if err := m.start(context.Background(), req, false); err == nil || errors.Is(err, errWait) {
		t.Errorf("start = %v, want the error of the read", err)
	}
	if fail.Load() {
		t.Error("the start did not read the volume again")
	}
	if p, s := len(e.pods()), len(e.secrets())-secrets; p != 0 || s != 0 {
		t.Errorf("%d pods and %d Secrets of the start stay", p, s)
	}
	e.wantVolume(name, uid, SourceTemplate)
}

// The policy of an ID changes between a user template and a file policy
// after the request got its permission, or in the middle of its start. The
// request gets ErrNotReady: a new request then gets the rules of the new
// policy. The start leaves no object.
func TestSourceChangesDuringARequest(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, fromFile := range []bool{true, false} {
		before, after, req := sourceRules, withFilePolicy(sharedID, ""), templateRef(sharedID, "alice")
		if fromFile {
			before, after, req = after, before, fileRef(sharedID, "alice")
		}
		e := newSourceEnv(t, before, nil)
		e.makeTemplate(usableData, false, policy.StatusUsable)
		var change atomic.Bool
		change.Store(true)
		e.client.PrependReactor("create", "persistentvolumeclaims", func(k8stesting.Action) (bool, runtime.Object, error) {
			if change.Swap(false) {
				e.file(after)
			}
			return false, nil, nil
		})
		if _, err := e.m.Acquire(ctx, req); !errors.Is(err, backend.ErrNotReady) {
			t.Errorf("from a file policy %v: change in the start: %v, want ErrNotReady", fromFile, err)
		}
		for name, err := range map[string]error{"start": e.m.Start(ctx, req), "restart": e.m.Restart(ctx, req)} {
			if !errors.Is(err, backend.ErrNotReady) {
				t.Errorf("from a file policy %v: %s after the change: %v, want ErrNotReady", fromFile, name, err)
			}
		}
		if len(e.pods()) != 0 || len(e.volumes()) != 0 || len(e.secrets()) != 0 {
			t.Errorf("from a file policy %v: %d pods, %d volumes, %d Secrets stay", fromFile, len(e.pods()), len(e.volumes()), len(e.secrets()))
		}
	}
}

// The file policy goes away in the time of a reset of its volume. The reset
// makes no volume for the user template. A reset of a volume of a user
// template under a file policy keeps the source of the volume.
func TestResetKeepsTheSource(t *testing.T) {
	e := newSourceEnv(t, withFilePolicy(sharedID, ""), nil)
	e.makeTemplate(usableData, false, policy.StatusUsable)
	req := fileRef(sharedID, "alice")
	name := e.stoppedVolume(req)
	e.protect(name)
	done := make(chan error, 1)
	go func() { done <- e.m.Reset(context.Background(), req.Ref) }()
	waitFor(t, "volume in deletion", func() bool { v := e.storedVolume(name); return v != nil && v.DeletionTimestamp != nil })
	e.file(sourceRules)
	if err := e.client.Tracker().Delete(volumeResource, testNamespace, name); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if v := e.storedVolume(name); v != nil {
		t.Errorf("the reset made a volume for the user template: %+v", v.Labels)
	}

	bob := templateRef(sharedID, "bob")
	volume := e.stoppedVolume(bob)
	uid := e.volumeUID(volume)
	e.file(withFilePolicy(sharedID, ""))
	if err := e.m.Reset(context.Background(), fileRef(sharedID, "bob").Ref); err != nil {
		t.Fatal(err)
	}
	if v := e.storedVolume(volume); v == nil || v.UID == uid || v.Labels[LabelSource] != SourceTemplate {
		t.Errorf("volume after the reset under the file policy: %+v", v)
	}
}

// A file policy gets the ID of a template in the time of the delete call. The
// call does no more pass.
func TestTemplateDeleteStopsForAFilePolicy(t *testing.T) {
	e := newSourceEnv(t, sourceRules, nil)
	e.makeTemplate(usableData, false, policy.StatusUsable)
	req := templateRef(sharedID, "alice")
	name := e.stoppedVolume(req)
	uid := e.volumeUID(name)
	if err := e.store.MarkDeleting(context.Background(), sharedID); err != nil {
		t.Fatal(err)
	}
	e.file(withFilePolicy(sharedID, ""))
	pods, volumes, starts, err := e.m.DeleteTemplate(context.Background(), sharedID)
	if pods != 0 || volumes != 1 || starts != 0 || err != nil {
		t.Errorf("DeleteTemplate = %d, %d, %d, %v; want one volume", pods, volumes, starts, err)
	}
	e.wantVolume(name, uid, SourceTemplate)
}

// The delete call of a user template does not stop the pod of a previous file
// policy, and does not wait for it.
func TestTemplateDeleteKeepsAFilePod(t *testing.T) {
	e := newSourceEnv(t, withFilePolicy(sharedID, ""), nil)
	req := fileRef(sharedID, "alice")
	name := req.Ref.Name()
	lease := e.acquire(req)
	defer lease.Release()
	e.makeTemplate(usableData, true, policy.StatusDeleting)
	e.file(sourceRules)
	uid := e.volumeUID(name)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if pods, volumes, starts, err := e.m.DeleteTemplate(ctx, sharedID); pods+volumes+starts != 0 || err != nil {
		t.Errorf("DeleteTemplate = %d, %d, %d, %v; want no object", pods, volumes, starts, err)
	}
	if p := e.m.pod(name); p == nil || stopDecided(p) || e.podDeletes(name) != 0 || isDone(lease) {
		t.Errorf("the delete of the template stopped the pod of the file policy: %+v", p)
	}
	e.wantVolume(name, uid, SourceFile)
}

// The normal life of the objects of a user template with no file policy:
// the volume limit of a user counts them, the scheduled reset and the
// retention time of the template apply, and a volume of a previous file
// policy does not count for the user.
func TestTemplateObjectsKeepTheirRules(t *testing.T) {
	e := newSourceEnv(t, sourceRules, func(c *Config) { c.MaxVolumesPerUser, c.IdleTimeout = 1, 0 })
	e.makeTemplate(usableData, false, policy.StatusUsable)
	file := &corev1.PersistentVolumeClaim{ObjectMeta: templateObject("wr-file", sharedID, "user")}
	file.Labels[LabelSource], file.Labels[LabelOwner] = SourceFile, ownerDigest("alice")
	if _, err := e.client.CoreV1().PersistentVolumeClaims(testNamespace).Create(context.Background(), file, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	e.waitVolumeVersion("wr-file")
	req := templateRef(sharedID, "alice")
	name := req.Ref.Name()
	e.acquire(req).Release()
	first := e.volumeUID(name)
	e.waitVolumeVersion(name)
	second := sharedRef(sharedID, "alice")
	if _, err := e.m.Acquire(context.Background(), second); !errors.Is(err, backend.ErrVolumeLimit) {
		t.Errorf("start above the volume limit: %v", err)
	}
	if list := e.m.Instances(sharedID); len(list) != 1 || list[0].Status != StatusRunning || e.m.InstanceStatus(req.Ref) != StatusRunning {
		t.Errorf("instances = %+v", list)
	}
	e.reapFor(1, 61*time.Minute)
	e.reapFor(1, time.Second)
	waitFor(t, "end of the pod at the scheduled reset", func() bool { return e.m.pod(name) == nil })
	reset := e.volumeUID(name)
	if reset == first || reset == "" || e.storedVolume(name).Labels[LabelSource] != SourceTemplate {
		t.Errorf("volume after the scheduled reset: %+v", e.storedVolume(name))
	}
	if err := e.m.Reset(context.Background(), req.Ref); err != nil {
		t.Fatal(err)
	}
	e.wantVolume(name, e.volumeUID(name), SourceTemplate)
	e.reapFor(8, 15*time.Minute)
	if v := e.storedVolume(name); v != nil {
		t.Errorf("the volume stays after its retention time: %v", v.Annotations)
	}
	if v := e.storedVolume("wr-file"); v == nil || len(v.Annotations) != 0 {
		t.Errorf("volume of the file policy: %+v", v)
	}
}
