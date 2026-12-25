package kube

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	_ "time/tzdata" // for a system that has no time zone database

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	k8stesting "k8s.io/client-go/testing"

	"github.com/coderpunch/warren/internal/backend"
	"github.com/coderpunch/warren/internal/metrics"
	"github.com/coderpunch/warren/internal/policy"
	"github.com/coderpunch/warren/internal/schedule"
)

// schedulePolicies has the policies of the tests of the scheduled reset. The
// schedule "30 * * * *" has a time at minute 30 of each hour. The clock of
// the tests starts at 2026-01-01 00:00 UTC.
const schedulePolicies = `
policies:
  - {id: hourly, name: Hourly, scope: user, storage: {retention: 240h}, reset: {schedule: "30 * * * *"}}
  - {id: temp, name: Temp, scope: user, storage: {type: ephemeral}, reset: {schedule: "30 * * * *"}}
  - {id: quarter, name: Quarter, scope: user, reset: {schedule: "45 * * * *"}}
  - {id: plain, name: Plain, scope: user}
`

// hourlyText is the text of the schedule of the policies "hourly" and
// "temp".
const hourlyText = "30 * * * * UTC"

func parsePolicies(t *testing.T, file string) *policy.Set {
	t.Helper()
	set, err := policy.Parse([]byte(file))
	if err != nil {
		t.Fatal(err)
	}
	return set
}

// scheduleEnv makes a test environment with the policies of the scheduled
// reset. No sandbox stops because it is idle. The log has all levels.
func scheduleEnv(t *testing.T, mod func(*Config)) (*testEnv, *syncBuffer) {
	t.Helper()
	logs := &syncBuffer{}
	e := newTestEnv(t, func(c *Config) {
		c.Policies = policy.NewStore(parsePolicies(t, schedulePolicies))
		c.IdleTimeout = 0
		c.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
		if mod != nil {
			mod(c)
		}
	})
	return e, logs
}

func hourlyRef(user string) backend.Request { return templateRef("hourly", user) }

// setClock moves the simulated clock to the time hh:mm:ss of 2026-01-01.
func (e *testEnv) setClock(hh, mm, ss int) {
	e.t.Helper()
	at := time.Date(2026, 1, 1, hh, mm, ss, 0, time.UTC)
	if at.Before(e.clock.Now()) {
		e.t.Fatalf("the clock cannot go back to %s", at)
	}
	e.clock.Advance(at.Sub(e.clock.Now()))
}

// settle waits until the queue of a manager is empty and no worker has an
// entry.
func (e *testEnv) settle(m *Manager) {
	e.t.Helper()
	waitFor(e.t, "end of the scheduled resets", func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return len(m.resetQueue) == 0 && len(m.resetActive) == 0 && len(m.resetQueued) == 0
	})
}

// reapAndSettle does one run of the reaper and waits for the workers.
func (e *testEnv) reapAndSettle(m *Manager) {
	e.t.Helper()
	m.Reap(context.Background())
	e.settle(m)
}

// volumeUID returns the UID of a volume in the simulated API server, or an
// empty UID.
func (e *testEnv) volumeUID(name string) types.UID {
	if v := e.storedVolume(name); v != nil {
		return v.UID
	}
	return ""
}

// volumeMark returns the mark of a volume in the simulated API server.
func (e *testEnv) volumeMark(name string) string {
	if v := e.storedVolume(name); v != nil {
		return v.Annotations[AnnotationResetSchedule]
	}
	return ""
}

// setVolumeAnnotation changes an annotation of a volume in the simulated API
// server, and waits for the cache. An empty value removes it.
func (e *testEnv) setVolumeAnnotation(name, key, value string) {
	e.t.Helper()
	v := e.storedVolume(name)
	if v == nil {
		e.t.Fatalf("no volume %s", name)
	}
	if value == "" {
		delete(v.Annotations, key)
	} else {
		v.Annotations[key] = value
	}
	e.storeVolume(v)
	e.waitVolumeVersion(name)
}

// idleVolume makes a stopped sandbox with a volume, and does one run of the
// reaper. The volume then has its mark of the time with no use. In the run
// that writes that mark, the patch of the schedule mark gets a conflict.
func (e *testEnv) idleVolume(req backend.Request) string {
	e.t.Helper()
	name := e.stoppedVolume(req)
	e.reapAndSettle(e.m)
	e.waitVolumeVersion(name)
	return name
}

// queued returns the sandbox names in the queue of a manager.
func queued(m *Manager) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, item := range m.resetQueue {
		out = append(out, item.name)
	}
	return out
}

// markAt returns the mark of the schedule of the policy "hourly" with a time.
func markAt(t time.Time) string { return hourlyText + "|" + t.UTC().Format(timeFormat) }

// holdPodDeletes makes the delete request of a pod set its deletion time
// only, as for a pod whose node is slow. The pod stays until release. The
// function hold selects the pods.
func (e *testEnv) holdPodDeletes(hold func(name string) bool) (release func()) {
	var on atomic.Bool
	on.Store(true)
	e.client.PrependReactor("delete", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		name := action.(k8stesting.DeleteAction).GetName()
		if !on.Load() || !hold(name) {
			return false, nil, nil
		}
		obj, err := e.client.Tracker().Get(podResource, testNamespace, name)
		if err != nil {
			return false, nil, nil
		}
		pod := obj.(*corev1.Pod).DeepCopy()
		if pod.DeletionTimestamp == nil {
			now := metav1.NewTime(e.clock.Now())
			pod.DeletionTimestamp = &now
			_ = e.client.Tracker().Update(podResource, pod, testNamespace)
		}
		return true, nil, nil
	})
	return func() {
		on.Store(false)
		list, err := e.client.Tracker().List(podResource, corev1.SchemeGroupVersion.WithKind("Pod"), testNamespace)
		if err != nil {
			return
		}
		for _, p := range list.(*corev1.PodList).Items {
			if p.DeletionTimestamp != nil {
				_ = e.client.Tracker().Delete(podResource, testNamespace, p.Name)
			}
		}
	}
}

// makeVolumes makes stopped sandboxes of a policy with volumes, without a
// start, and waits for the cache of the manager.
func (e *testEnv) makeVolumes(m *Manager, template string, n int) []string {
	e.t.Helper()
	pol, ok := m.cfg.Policies.Get(template)
	if !ok {
		e.t.Fatalf("no policy %s", template)
	}
	var names []string
	for i := range n {
		req := templateRef(template, fmt.Sprintf("user-%d", i))
		if _, err := e.client.CoreV1().PersistentVolumeClaims(testNamespace).Create(context.Background(), m.buildVolume(req.Ref.Name(), req, pol), metav1.CreateOptions{}); err != nil {
			e.t.Fatal(err)
		}
		names = append(names, req.Ref.Name())
	}
	waitFor(e.t, "volumes in the cache", func() bool {
		for _, name := range names {
			if m.volume(name) == nil {
				return false
			}
		}
		return true
	})
	return names
}

// A volume with no mark gets a mark and stays.
func TestScheduleMarksAVolumeWithNoMark(t *testing.T) {
	e, _ := scheduleEnv(t, nil)
	name := e.idleVolume(hourlyRef("alice"))
	uid := e.volumeUID(name)
	e.setVolumeAnnotation(name, AnnotationResetSchedule, "")
	e.setClock(0, 40, 0)
	e.reapAndSettle(e.m)
	if got, want := e.volumeMark(name), markAt(e.clock.Now()); got != want {
		t.Errorf("mark = %q, want %q", got, want)
	}
	if e.volumeUID(name) != uid {
		t.Error("warren reset a volume that had no mark")
	}
}

// The objects that warren makes for a policy with a schedule have the mark
// in their create request. For a policy with no key "reset", no object has
// the annotation.
func TestScheduleMarkAtTheCreation(t *testing.T) {
	e, _ := scheduleEnv(t, nil)
	e.setClock(0, 5, 0)
	for _, req := range []backend.Request{hourlyRef("alice"), templateRef("temp", "alice"), templateRef("plain", "alice")} {
		e.acquire(req).Release()
	}
	want := markAt(e.clock.Now())
	for _, a := range e.client.Actions() {
		if !a.Matches("create", "persistentvolumeclaims") && !a.Matches("create", "pods") {
			continue
		}
		obj := a.(k8stesting.CreateAction).GetObject().(metav1.Object)
		mark, marked := obj.GetAnnotations()[AnnotationResetSchedule]
		template := obj.GetLabels()[LabelTemplate]
		_, isPod := obj.(*corev1.Pod)
		switch {
		case template == "plain":
			if marked {
				t.Errorf("an object of a policy with no schedule has the mark %q", mark)
			}
		case isPod && template == "hourly":
			// The volume has the mark of a pod that uses a volume.
			if marked {
				t.Errorf("a pod that uses a volume has the mark %q", mark)
			}
		case mark != want:
			t.Errorf("mark of a %T of %s in the create request = %q, want %q", obj, template, mark, want)
		}
	}
}

// A volume that warren makes 10 seconds before a time of the schedule has
// its mark from the creation. Warren resets it at that time.
func TestScheduleResetsAVolumeMadeBeforeTheTime(t *testing.T) {
	e, _ := scheduleEnv(t, nil)
	e.setClock(0, 29, 50)
	name := e.stoppedVolume(hourlyRef("alice"))
	uid := e.volumeUID(name)
	e.setClock(0, 30, 10)
	e.reapAndSettle(e.m)
	if got := e.volumeUID(name); got == "" || got == uid {
		t.Errorf("volume after the time of the schedule = %q, want a new volume", got)
	}
}

// A mark that is not correct is never a time. The volume stays and gets a
// new mark.
func TestScheduleReplacesAMarkThatIsNotCorrect(t *testing.T) {
	for _, tc := range []struct {
		name string
		mark func(now time.Time) string
	}{
		{"no separator", func(time.Time) string { return hourlyText }},
		{"time not valid", func(time.Time) string { return hourlyText + "|yesterday" }},
		{"time in the future", func(now time.Time) string { return markAt(now.Add(2 * time.Minute)) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := scheduleEnv(t, nil)
			name := e.idleVolume(hourlyRef("alice"))
			uid := e.volumeUID(name)
			e.setClock(0, 31, 0)
			e.setVolumeAnnotation(name, AnnotationResetSchedule, tc.mark(e.clock.Now()))
			e.reapAndSettle(e.m)
			if e.volumeUID(name) != uid {
				t.Error("warren reset a volume with a mark that is not correct")
			}
			if got, want := e.volumeMark(name), markAt(e.clock.Now()); got != want {
				t.Errorf("mark = %q, want %q", got, want)
			}
		})
	}
}

// The clocks of two warren processes can be different. A mark with a time
// 30 seconds after the present time is correct, and its volume is not due.
func TestScheduleAcceptsAMarkOfASecondClock(t *testing.T) {
	e, _ := scheduleEnv(t, nil)
	name := e.stoppedVolume(hourlyRef("alice"))
	uid := e.volumeUID(name)
	e.setClock(0, 30, 10)
	mark := markAt(e.clock.Now().Add(30 * time.Second))
	e.setVolumeAnnotation(name, AnnotationResetSchedule, mark)
	e.reapAndSettle(e.m)
	if e.volumeMark(name) != mark || e.volumeUID(name) != uid {
		t.Errorf("volume after the run: mark = %q, reset = %v; want the same mark and no reset", e.volumeMark(name), e.volumeUID(name) != uid)
	}
}

// nowHook returns a Config.Now function that calls the hook one time, at
// the first call after the test arms it. The hook gets the time that the
// call returns.
func nowHook(c *Config) (arm func(hook func())) {
	inner := c.Now
	var next atomic.Pointer[func()]
	c.Now = func() time.Time {
		t := inner()
		if hook := next.Swap(nil); hook != nil {
			(*hook)()
		}
		return t
	}
	return func(hook func()) { next.Store(&hook) }
}

// A start makes a volume while a run of the reaper is in progress. The mark
// of its creation is after the start of the run, and a time of the schedule
// is between the two times. The run does not change the mark, and warren
// does not reset the volume for that time.
func TestScheduleObjectMadeDuringARun(t *testing.T) {
	var arm func(func())
	e, _ := scheduleEnv(t, func(c *Config) { arm = nowHook(c) })
	req := hourlyRef("alice")
	name := req.Ref.Name()
	e.setClock(0, 29, 55)
	arm(func() {
		// The run started at 00:29:55. The volume comes at 00:30:05.
		e.clock.Advance(10 * time.Second)
		if _, err := e.client.CoreV1().PersistentVolumeClaims(testNamespace).Create(context.Background(),
			e.m.buildVolume(name, req, e.policy(req)), metav1.CreateOptions{}); err != nil {
			t.Error(err)
		}
		for deadline := time.Now().Add(5 * time.Second); e.m.volume(name) == nil && time.Now().Before(deadline); {
			time.Sleep(5 * time.Millisecond)
		}
	})
	e.reapAndSettle(e.m)
	created := markAt(time.Date(2026, 1, 1, 0, 30, 5, 0, time.UTC))
	uid := e.volumeUID(name)
	if uid == "" || e.volumeMark(name) != created {
		t.Fatalf("volume after the run: mark %q, want %q", e.volumeMark(name), created)
	}
	e.waitVolumeVersion(name)
	e.setClock(0, 40, 0)
	e.reapAndSettle(e.m)
	if e.volumeUID(name) != uid {
		t.Error("warren reset a volume for a time of the schedule before its creation")
	}
	// The next time of the schedule resets it.
	e.waitVolumeVersion(name)
	e.setClock(1, 31, 0)
	e.reapAndSettle(e.m)
	if got := e.volumeUID(name); got == uid || got == "" {
		t.Errorf("volume after the next time of the schedule = %q, want a new volume", got)
	}
}

// The policy file gets a new schedule while a run of the reaper is in
// progress. A time of the new schedule is between the start of the run and
// the change. The new mark has a time after the change, thus the next run
// finds no object due.
func TestScheduleChangeDuringARun(t *testing.T) {
	var arm func(func())
	e, _ := scheduleEnv(t, func(c *Config) { arm = nowHook(c) })
	name := e.idleVolume(hourlyRef("alice"))
	uid := e.volumeUID(name)
	e.setClock(0, 59, 55)
	arm(func() {
		e.clock.Advance(10 * time.Second)
		e.usePolicies("policies:\n  - {id: hourly, name: Hourly, scope: user, reset: {schedule: \"0 * * * *\"}}\n")
	})
	e.reapAndSettle(e.m)
	change := time.Date(2026, 1, 1, 1, 0, 5, 0, time.UTC)
	if got, want := e.volumeMark(name), "0 * * * * UTC|"+change.Format(timeFormat); got != want {
		t.Fatalf("mark after the change = %q, want %q", got, want)
	}
	e.waitVolumeVersion(name)
	e.setClock(1, 1, 0)
	e.reapAndSettle(e.m)
	if e.volumeUID(name) != uid {
		t.Error("warren reset a volume for a time of a new schedule before the change")
	}
}

// A policy with no schedule, and a policy with "none" over a schedule of
// the defaults: the reaper removes the mark of each volume and each pod.
func TestScheduleRemovesTheMarkWithNoSchedule(t *testing.T) {
	for _, file := range []string{
		"policies:\n" +
			"  - {id: hourly, name: Hourly, scope: user}\n" +
			"  - {id: temp, name: Temp, scope: user, storage: {type: ephemeral}}\n",
		"defaults:\n  reset: {schedule: \"30 * * * *\"}\n" +
			"policies:\n" +
			"  - {id: hourly, name: Hourly, scope: user, reset: {schedule: none}}\n" +
			"  - {id: temp, name: Temp, scope: user, storage: {type: ephemeral}, reset: {schedule: none, timeZone: Europe/Berlin}}\n",
	} {
		e, _ := scheduleEnv(t, nil)
		volume := e.idleVolume(hourlyRef("alice"))
		uid := e.volumeUID(volume)
		temp := templateRef("temp", "alice")
		e.acquire(temp).Release()
		pod := e.m.pod(temp.Ref.Name())
		if pod.Annotations[AnnotationResetSchedule] == "" {
			t.Fatal("the pod of a policy with a schedule has no mark")
		}
		e.usePolicies(file)
		e.setClock(0, 31, 0)
		e.reapAndSettle(e.m)
		if _, marked := e.storedVolume(volume).Annotations[AnnotationResetSchedule]; marked || e.volumeUID(volume) != uid {
			t.Errorf("volume after the run: mark %q, reset %v; want no mark and no reset", e.volumeMark(volume), e.volumeUID(volume) != uid)
		}
		cur, err := e.client.CoreV1().Pods(testNamespace).Get(context.Background(), pod.Name, metav1.GetOptions{})
		if err != nil || cur.UID != pod.UID {
			t.Fatalf("the pod did not stay: %v", err)
		}
		if mark, marked := cur.Annotations[AnnotationResetSchedule]; marked {
			t.Errorf("pod after the run has the mark %q", mark)
		}
	}
}

// gatedPolicies is a policy store whose Get and Lookup wait for a
// condition.
type gatedPolicies struct {
	*policy.Store
	gate func()
}

func (g gatedPolicies) Get(id string) (policy.Policy, bool) {
	g.gate()
	return g.Store.Get(id)
}

func (g gatedPolicies) Lookup(id string) (policy.Policy, policy.Status) {
	g.gate()
	return g.Store.Lookup(id)
}

// Two managers write the mark of one volume in the same run. One patch gets
// a conflict, and that is not an error.
func TestScheduleTwoManagersWriteOneMark(t *testing.T) {
	e, logs := scheduleEnv(t, nil)
	name := e.stoppedVolume(hourlyRef("alice"))
	e.setVolumeAnnotation(name, AnnotationResetSchedule, "")
	cfg := e.m.cfg
	atGate := make(chan struct{}, 1)
	cfg.Policies = gatedPolicies{Store: e.m.cfg.Policies.(*policy.Store), gate: func() {
		select {
		case atGate <- struct{}{}:
		default:
		}
		// The second manager read its cache. It continues when the first
		// manager wrote the mark.
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			if e.volumeMark(name) != "" {
				return
			}
		}
	}}
	second := e.startManager(cfg, false)
	waitFor(t, "volume in the cache of the second manager", func() bool {
		v := second.volume(name)
		return v != nil && v.ResourceVersion == e.storedVolume(name).ResourceVersion
	})
	before := e.conflicts.Load()
	done := make(chan struct{})
	go func() {
		defer close(done)
		second.reapSchedules(context.Background(), nil)
	}()
	// If the first manager wrote the mark before the second manager read its
	// cache, the second manager would see the mark and send no patch.
	select {
	case <-atGate:
	case <-time.After(10 * time.Second):
		t.Fatal("the second manager did not read the policies")
	}
	e.m.reapSchedules(context.Background(), nil)
	<-done
	if n := e.conflicts.Load() - before; n != 1 {
		t.Errorf("refused patches = %d, want 1", n)
	}
	if e.volumeMark(name) == "" {
		t.Error("the volume has no mark")
	}
	if strings.Contains(logs.String(), "level=ERROR") {
		t.Errorf("the log has an error:\n%s", logs.String())
	}
}

// Two managers with different schedule texts replace the mark of each other
// at each run, and no reset occurs. With the same text again, the volume
// keeps one mark.
func TestScheduleTwoManagersWithDifferentTexts(t *testing.T) {
	e, _ := scheduleEnv(t, nil)
	name := e.idleVolume(hourlyRef("alice"))
	uid := e.volumeUID(name)
	other := policy.NewStore(parsePolicies(t, "policies:\n  - {id: hourly, name: Hourly, scope: user, reset: {schedule: \"30 * * * 1-5\"}}\n"))
	cfg := e.m.cfg
	cfg.Policies = other
	second := e.newManager(cfg)
	for i := range 3 {
		e.clock.Advance(30 * time.Minute)
		second.Reap(context.Background())
		if got := e.volumeMark(name); !strings.HasPrefix(got, "30 * * * 1,2,3,4,5 UTC|") {
			t.Fatalf("run %d of the second manager: mark %q", i, got)
		}
		e.waitVolumeVersion(name)
		waitFor(t, "volume in the cache of the second manager", func() bool {
			return second.volume(name).ResourceVersion == e.storedVolume(name).ResourceVersion
		})
		e.clock.Advance(30 * time.Minute)
		e.reapAndSettle(e.m)
		if got := e.volumeMark(name); !strings.HasPrefix(got, hourlyText+"|") {
			t.Fatalf("run %d of the first manager: mark %q", i, got)
		}
		e.waitVolumeVersion(name)
		waitFor(t, "volume in the cache of the second manager", func() bool {
			return second.volume(name).ResourceVersion == e.storedVolume(name).ResourceVersion
		})
	}
	e.settle(second)
	if e.volumeUID(name) != uid {
		t.Fatal("a reset occurred while the two managers had different schedule texts")
	}
	other.Replace(parsePolicies(t, schedulePolicies))
	mark := e.volumeMark(name)
	second.Reap(context.Background())
	e.reapAndSettle(e.m)
	if e.volumeMark(name) != mark {
		t.Errorf("mark with the same text = %q, want %q", e.volumeMark(name), mark)
	}
}

// At the next time of the schedule, the pod goes away. The sandbox has a
// new, empty volume with a new mark, and it is a stopped instance. The new
// volume stays until the next time of the schedule.
func TestScheduledResetOfASandboxInUse(t *testing.T) {
	e, _ := scheduleEnv(t, nil)
	req := hourlyRef("alice")
	name := req.Ref.Name()
	e.acquire(req).Release()
	old := e.volumeUID(name)
	e.setClock(0, 31, 0)
	e.reapAndSettle(e.m)
	if e.m.pod(name) != nil || len(e.pods()) != 0 {
		t.Error("the pod did not go away")
	}
	uid := e.volumeUID(name)
	if uid == "" || uid == old {
		t.Fatalf("volume after the reset = %q, want a new volume", uid)
	}
	if got, want := e.volumeMark(name), markAt(e.clock.Now()); got != want {
		t.Errorf("mark of the new volume = %q, want %q", got, want)
	}
	if v := e.storedVolume(name); v.Annotations[AnnotationCreatedBy] != "alice" {
		t.Errorf("account of the new volume = %q, want alice", v.Annotations[AnnotationCreatedBy])
	}
	list := e.m.Instances("hourly")
	if len(list) != 1 || list[0].ID != name || list[0].Status != StatusStopped || list[0].CreatedBy != "alice" {
		t.Errorf("instances after the reset = %+v, want one stopped instance of alice", list)
	}

	// R4: one time of the schedule gives one reset.
	e.waitVolumeVersion(name)
	e.setClock(1, 29, 0)
	e.reapAndSettle(e.m)
	if e.volumeUID(name) != uid {
		t.Error("warren reset the new volume before the next time of the schedule")
	}
	// Each time of the schedule also resets a volume that no pod used after
	// the last reset.
	e.waitVolumeVersion(name)
	e.setClock(1, 31, 0)
	e.reapAndSettle(e.m)
	if got := e.volumeUID(name); got == uid || got == "" {
		t.Errorf("volume after the next time of the schedule = %q, want a new volume", got)
	}
}

// A sandbox with no pod: the new volume keeps the time from which no person
// used the sandbox. With a retention time of 10 days and a schedule for each
// week, warren deletes the volume after 10 days.
func TestScheduledResetKeepsTheRetentionTime(t *testing.T) {
	e, _ := scheduleEnv(t, nil)
	e.usePolicies("policies:\n  - {id: weekly, name: Weekly, scope: user, storage: {retention: 240h}, reset: {schedule: \"@weekly\"}}\n")
	// 2026-01-02 is a Friday. The times of the schedule are the Sundays
	// 2026-01-04 and 2026-01-11 at 00:00.
	e.clock.Advance(24 * time.Hour)
	req := templateRef("weekly", "alice")
	name := e.stoppedVolume(req)
	e.reapAndSettle(e.m)
	unused := e.storedVolume(name).Annotations[AnnotationUnusedSince]
	if unused != e.clock.Now().Format(timeFormat) {
		t.Fatalf("unused-since = %q", unused)
	}
	uid := e.volumeUID(name)
	for _, day := range []int{4, 11} {
		e.waitVolumeVersion(name)
		e.clock.Advance(time.Date(2026, 1, day, 0, 1, 0, 0, time.UTC).Sub(e.clock.Now()))
		e.reapAndSettle(e.m)
		v := e.storedVolume(name)
		if v == nil || v.UID == uid {
			t.Fatalf("no reset on day %d", day)
		}
		uid = v.UID
		if got := v.Annotations[AnnotationUnusedSince]; got != unused {
			t.Errorf("unused-since of the new volume of day %d = %q, want %q", day, got, unused)
		}
	}
	// Ten days after 2026-01-02 00:00.
	e.waitVolumeVersion(name)
	e.clock.Advance(time.Date(2026, 1, 12, 0, 1, 0, 0, time.UTC).Sub(e.clock.Now()))
	e.reapAndSettle(e.m)
	if e.storedVolume(name) != nil {
		t.Error("warren did not delete the volume at the end of its retention time")
	}
}

// A sandbox with a pod that uses the volume: remove reports the pod, and
// the new volume of a scheduled reset has no annotation unused-since.
func TestScheduledResetOfASandboxWithAPod(t *testing.T) {
	e, _ := scheduleEnv(t, nil)
	req := hourlyRef("alice")
	name := req.Ref.Name()
	e.acquire(req).Release()
	// The volume has a mark of the time with no use. The reaper cannot
	// remove it in this test.
	e.setVolumeAnnotation(name, AnnotationUnusedSince, e.clock.Now().Format(timeFormat))
	e.client.PrependReactor("patch", "persistentvolumeclaims", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if strings.Contains(string(action.(k8stesting.PatchAction).GetPatch()), AnnotationUnusedSince) {
			return true, nil, errors.New("refused by the test")
		}
		return false, nil, nil
	})
	e.setClock(0, 31, 0)
	e.reapAndSettle(e.m)
	v := e.storedVolume(name)
	if v == nil || v.Annotations[AnnotationResetSchedule] != markAt(e.clock.Now()) {
		t.Fatalf("volume after the reset = %+v", v)
	}
	if got, ok := v.Annotations[AnnotationUnusedSince]; ok {
		t.Errorf("the new volume of a sandbox with a pod has unused-since %q", got)
	}

	// remove reports the pod.
	e.acquire(req).Release()
	e.m.mu.Lock()
	e.m.stateLocked(name).resetting = true
	e.m.mu.Unlock()
	old, hadPod, deadline, err := e.m.remove(context.Background(), req.Ref, clearOptions{reason: "api"})
	e.m.mu.Lock()
	e.m.stateLocked(name).resetting = false
	e.m.mu.Unlock()
	if err != nil || old == nil || !hadPod || !deadline.IsZero() {
		t.Errorf("remove = %v, %v, %v, %v; want the old volume, true, the zero time, nil", old != nil, hadPod, deadline, err)
	}
}

// Kubernetes refuses the new volume. The result is that of the delete
// operation, and the log has an error.
func TestScheduledResetCannotMakeTheNewVolume(t *testing.T) {
	e, logs := scheduleEnv(t, func(c *Config) { c.ResetVolumeWait = 100 * time.Millisecond })
	name := e.stoppedVolume(hourlyRef("alice"))
	e.client.PrependReactor("create", "persistentvolumeclaims", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(corev1.Resource("persistentvolumeclaims"), name, errors.New("exceeded quota"))
	})
	e.setClock(0, 31, 0)
	e.reapAndSettle(e.m)
	if e.storedVolume(name) != nil {
		t.Error("the old volume stayed")
	}
	waitFor(t, "cache with no volume", func() bool { return e.m.volume(name) == nil })
	if list := e.m.Instances("hourly"); len(list) != 0 {
		t.Errorf("instances = %+v, want none", list)
	}
	if n := strings.Count(logs.String(), `level=ERROR msg="a scheduled reset deleted the files, but warren cannot make the empty volume.`); n != 1 {
		t.Errorf("error records = %d, want 1:\n%s", n, logs.String())
	}
}

// R5: a schedule that an administrator adds does not delete a volume that is
// one year old before the first time of the schedule. A change of the
// schedule text writes a new mark.
func TestScheduleThatAnAdministratorAdds(t *testing.T) {
	e, _ := scheduleEnv(t, nil)
	name := e.idleVolume(templateRef("plain", "alice"))
	uid := e.volumeUID(name)
	if _, marked := e.storedVolume(name).Annotations[AnnotationResetSchedule]; marked {
		t.Fatal("a volume of a policy with no schedule has a mark")
	}
	e.clock.Advance(365 * 24 * time.Hour)
	e.usePolicies("policies:\n  - {id: plain, name: Plain, scope: user, reset: {schedule: \"30 * * * *\"}}\n")
	e.reapAndSettle(e.m)
	added := e.clock.Now()
	if got := e.volumeMark(name); got != markAt(added) {
		t.Fatalf("mark = %q, want %q", got, markAt(added))
	}
	e.waitVolumeVersion(name)
	e.clock.Advance(29 * time.Minute)
	e.reapAndSettle(e.m)
	if e.volumeUID(name) != uid {
		t.Fatal("warren reset an old volume before the first time of a new schedule")
	}
	// A different text writes a new mark.
	e.waitVolumeVersion(name)
	e.usePolicies("policies:\n  - {id: plain, name: Plain, scope: user, reset: {schedule: \"10 4 * * *\", timeZone: Europe/Berlin}}\n")
	e.reapAndSettle(e.m)
	if got, want := e.volumeMark(name), "10 4 * * * Europe/Berlin|"+e.clock.Now().Format(timeFormat); got != want {
		t.Errorf("mark after a change of the schedule = %q, want %q", got, want)
	}
	if e.volumeUID(name) != uid {
		t.Error("a change of the schedule reset the volume")
	}
}

// R6, R7, R8: a new manager finds a mark from before a time of the schedule.
// It does the reset after the delete delay. In the delay, no volume goes
// away, and the log record has the number of due sandboxes.
func TestScheduleNewManagerDoesAMissedReset(t *testing.T) {
	e, _ := scheduleEnv(t, func(c *Config) { c.VolumeDeleteDelay = 10 * time.Minute })
	first := e.stoppedVolume(hourlyRef("alice"))
	second := e.stoppedVolume(hourlyRef("bob"))
	uids := []types.UID{e.volumeUID(first), e.volumeUID(second)}
	// No warren process operates from 00:00 to 02:00.
	e.setClock(2, 0, 0)
	logs := &syncBuffer{}
	cfg := e.m.cfg
	cfg.Logger = slog.New(slog.NewTextHandler(logs, nil))
	m := e.newManager(cfg)
	e.reapAndSettle(m)
	e.clock.Advance(9 * time.Minute)
	e.reapAndSettle(m)
	if e.volumeUID(first) != uids[0] || e.volumeUID(second) != uids[1] {
		t.Fatal("a volume went away in the delete delay")
	}
	if n := strings.Count(logs.String(), `msg="sandboxes are due for a scheduled reset.`); n != 1 {
		t.Errorf("records of due sandboxes = %d, want 1:\n%s", n, logs.String())
	}
	if !strings.Contains(logs.String(), "policy=hourly sandboxes=2 schedule_time=2026-01-01T01:30:00Z delay_end=2026-01-01T02:10:00Z") {
		t.Errorf("the record does not have the number and the times:\n%s", logs.String())
	}
	e.clock.Advance(2 * time.Minute)
	e.reapAndSettle(m)
	for i, name := range []string{first, second} {
		if got := e.volumeUID(name); got == "" || got == uids[i] {
			t.Errorf("volume %d after the delay = %q, want a new volume", i, got)
		}
	}
}

// A pod with an open lease goes away. Done of the lease closes before the
// delete request, and the cause is the scheduled reset.
func TestScheduledResetGivesTheNotice(t *testing.T) {
	e, _ := scheduleEnv(t, func(c *Config) { c.NoticeWait = 10 * time.Second })
	req := hourlyRef("alice")
	name := req.Ref.Name()
	l := e.acquire(req)
	defer l.Release()
	deletesAtDone := make(chan int, 1)
	go func() {
		<-l.Done()
		deletesAtDone <- e.podDeletes(name)
		l.Notified()
	}()
	e.setClock(0, 31, 0)
	start := time.Now()
	e.reapAndSettle(e.m)
	waitDone(t, l, causeScheduledReset)
	if n := <-deletesAtDone; n != 0 {
		t.Errorf("delete requests at the notice = %d, want 0", n)
	}
	if time.Since(start) > 5*time.Second {
		t.Error("the reset waited for the end of the notice time after Notified")
	}
	if e.podDeletes(name) != 1 || e.volumeDeletes(name) != 1 {
		t.Errorf("delete requests: pod %d, volume %d; want 1 and 1", e.podDeletes(name), e.volumeDeletes(name))
	}
}

// A pod of a policy with ephemeral storage goes away, and its Secret and its
// network policy go away. The sandbox is not in the instance list.
func TestScheduledResetOfAnEphemeralPod(t *testing.T) {
	e, logs := scheduleEnv(t, nil)
	req := templateRef("temp", "alice")
	name := req.Ref.Name()
	e.acquire(req).Release()
	start := e.m.pod(name).Labels[LabelStart]
	e.setClock(0, 31, 0)
	e.reapAndSettle(e.m)
	waitFor(t, "end of the pod", func() bool { return e.m.pod(name) == nil })
	if list := e.m.Instances("temp"); len(list) != 0 {
		t.Errorf("instances = %+v, want none", list)
	}
	if !strings.Contains(logs.String(), `msg="sandbox deleted" log=audit sandbox=`+name+` reason=scheduled_reset`) {
		t.Errorf("no audit record of the stop:\n%s", logs.String())
	}
	// The fake cluster has no garbage collector. The reaper deletes the
	// Secret and the network policy that have no pod.
	e.clock.Advance(3 * time.Minute)
	e.reapAndSettle(e.m)
	if n := len(e.secrets()); n != 0 {
		t.Errorf("Secrets after the reset = %d, want 0", n)
	}
	if _, ok := e.networkPolicies()[start]; ok {
		t.Error("the network policy of the pod stayed")
	}
}

// The object decides, and not the storage type of the policy at this time.
// A pod from before a change to persistent storage has its mark, and warren
// stops it at the next time of the schedule.
func TestScheduleStopsAPodFromBeforeAChangeToPersistent(t *testing.T) {
	e, _ := scheduleEnv(t, nil)
	req := templateRef("temp", "alice")
	name := req.Ref.Name()
	e.acquire(req).Release()
	uid := e.m.pod(name).UID
	e.usePolicies("policies:\n  - {id: temp, name: Temp, scope: user, storage: {type: persistent}, reset: {schedule: \"30 * * * *\"}}\n")
	e.setClock(0, 10, 0)
	e.reapAndSettle(e.m)
	if p := e.m.pod(name); p == nil || p.UID != uid {
		t.Fatal("the pod went away before the time of the schedule")
	}
	e.setClock(0, 31, 0)
	e.reapAndSettle(e.m)
	waitFor(t, "end of the pod", func() bool { return e.m.pod(name) == nil })
	if e.storedVolume(name) != nil {
		t.Error("the reset of a pod made a volume")
	}
}

// After a change to ephemeral storage, the reset of the old volume stops
// the due pods of the sandbox. Warren makes no new volume.
func TestScheduleResetsAVolumeAfterAChangeToEphemeral(t *testing.T) {
	e, _ := scheduleEnv(t, nil)
	req := hourlyRef("alice")
	name := e.stoppedVolume(req)
	e.usePolicies("policies:\n  - {id: hourly, name: Hourly, scope: user, storage: {type: ephemeral}, reset: {schedule: \"30 * * * *\"}}\n")
	e.setClock(0, 5, 0)
	e.acquire(req).Release()
	if usesVolume(e.m.pod(name)) {
		t.Fatal("the new pod uses the volume")
	}
	e.setClock(0, 31, 0)
	e.reapAndSettle(e.m)
	waitFor(t, "end of the pod", func() bool { return e.m.pod(name) == nil })
	if e.storedVolume(name) != nil {
		t.Error("the old volume stayed, or warren made a new volume")
	}
	if list := e.m.Instances("hourly"); len(list) != 0 {
		t.Errorf("instances = %+v, want none", list)
	}
}

// After a change to ephemeral storage, a pod that started after a time of
// the schedule continues when warren resets the old volume late.
func TestScheduleKeepsAPodFromAfterTheTime(t *testing.T) {
	e, _ := scheduleEnv(t, nil)
	req := hourlyRef("alice")
	name := e.stoppedVolume(req)
	e.usePolicies("policies:\n  - {id: hourly, name: Hourly, scope: user, storage: {type: ephemeral}, reset: {schedule: \"30 * * * *\"}}\n")
	e.setClock(0, 31, 0)
	e.acquire(req).Release()
	uid := e.m.pod(name).UID
	deletes := e.podDeletes(name)
	e.setClock(0, 32, 0)
	e.reapAndSettle(e.m)
	if e.storedVolume(name) != nil {
		t.Error("the old volume stayed")
	}
	if p := e.m.pod(name); p == nil || p.UID != uid || p.DeletionTimestamp != nil {
		t.Fatal("warren stopped a pod from after the time of the schedule")
	}
	if e.podDeletes(name) != deletes {
		t.Error("warren sent a delete request for the pod")
	}
	if list := e.m.Instances("hourly"); len(list) != 1 || list[0].Status != StatusRunning {
		t.Errorf("instances = %+v, want the running pod", list)
	}
}

// R9: a volume of a policy that is not in the file, or whose policy has a
// different scope, stays. The reaper removes its mark.
func TestScheduleKeepsTheVolumesOfOrphans(t *testing.T) {
	for _, file := range []string{
		"policies:\n  - {id: plain, name: Plain, scope: user}\n",
		"policies:\n  - {id: hourly, name: Hourly, scope: chat, reset: {schedule: \"30 * * * *\"}}\n",
	} {
		e, _ := scheduleEnv(t, nil)
		name := e.idleVolume(hourlyRef("alice"))
		uid := e.volumeUID(name)
		e.usePolicies(file)
		e.setClock(0, 31, 0)
		e.reapAndSettle(e.m)
		v := e.storedVolume(name)
		if v == nil || v.UID != uid {
			t.Fatalf("policies %q: the volume of an orphan did not stay", file)
		}
		if mark, marked := v.Annotations[AnnotationResetSchedule]; marked {
			t.Errorf("policies %q: the volume of an orphan has the mark %q", file, mark)
		}
	}
}

// A policy goes away from the file, a time of the schedule passes, and the
// policy comes back. That is a new schedule: no reset before its next time.
func TestSchedulePolicyThatComesBack(t *testing.T) {
	e, _ := scheduleEnv(t, nil)
	name := e.idleVolume(hourlyRef("alice"))
	uid := e.volumeUID(name)
	e.usePolicies("policies:\n  - {id: plain, name: Plain, scope: user}\n")
	e.setClock(0, 10, 0)
	e.reapAndSettle(e.m)
	if e.volumeMark(name) != "" {
		t.Fatal("the mark of the orphan stayed")
	}
	e.waitVolumeVersion(name)
	e.setClock(0, 45, 0)
	e.usePolicies(schedulePolicies)
	e.reapAndSettle(e.m)
	if got := e.volumeMark(name); got != markAt(e.clock.Now()) {
		t.Fatalf("mark after the return = %q", got)
	}
	e.waitVolumeVersion(name)
	e.setClock(1, 29, 0)
	e.reapAndSettle(e.m)
	if e.volumeUID(name) != uid {
		t.Error("warren did a reset that was due while the policy was not in the file")
	}
}

// Step 2: a volume whose annotation context-id is not valid, and a volume
// whose name is not the name of the sandbox of that annotation. Each entry
// fails with one warning, and the volume stays.
func TestScheduledResetOfAVolumeThatDoesNotAgree(t *testing.T) {
	e, logs := scheduleEnv(t, nil)
	bad := e.stoppedVolume(hourlyRef("alice"))
	other := e.stoppedVolume(hourlyRef("bob"))
	e.setVolumeAnnotation(bad, AnnotationContext, "nothing \"valid\"")
	e.setVolumeAnnotation(other, AnnotationContext, "user:mallory")
	uids := []types.UID{e.volumeUID(bad), e.volumeUID(other)}
	e.setClock(0, 31, 0)
	e.reapAndSettle(e.m)
	if e.volumeUID(bad) != uids[0] || e.volumeUID(other) != uids[1] {
		t.Error("a volume that does not agree with its labels went away")
	}
	out := logs.String()
	for _, name := range []string{bad, other} {
		if n := strings.Count(out, `level=WARN msg="a scheduled reset did not complete. No file was deleted. Warren tries again." sandbox=`+name+" "); n != 1 {
			t.Errorf("warnings for %s = %d, want 1:\n%s", name, n, out)
		}
	}
	if strings.Contains(out, "mallory") || strings.Contains(out, "valid\\\"") {
		t.Error("the log has the text of the annotation")
	}
}

// The entries of the sandboxes that have a pod come before the entries of
// the sandboxes with no pod.
func TestScheduleQueueSequence(t *testing.T) {
	e, _ := scheduleEnv(t, nil)
	var idle []string
	for _, user := range []string{"a", "b", "c"} {
		idle = append(idle, e.stoppedVolume(hourlyRef(user)))
	}
	var used []string
	for _, user := range []string{"x", "y"} {
		e.acquire(hourlyRef(user)).Release()
		used = append(used, hourlyRef(user).Ref.Name())
	}
	m := e.startManager(e.m.cfg, false)
	e.setClock(0, 31, 0)
	m.Reap(context.Background())
	got := queued(m)
	if len(got) != 5 {
		t.Fatalf("queue = %v, want 5 entries", got)
	}
	// The order in each group is the order of the names.
	slices.Sort(used)
	slices.Sort(idle)
	if want := append(used, idle...); !slices.Equal(got, want) {
		t.Errorf("queue = %v, want %v: first the sandboxes with a pod", got, want)
	}
	for i, name := range got {
		_, hasPod := e.storedPod(name)
		if hasPod != (i < len(used)) {
			t.Errorf("entry %d of the queue: sandbox with a pod = %v", i, hasPod)
		}
	}
}

// storedPod returns the UID of a pod in the simulated API server.
func (e *testEnv) storedPod(name string) (types.UID, bool) {
	obj, err := e.client.Tracker().Get(podResource, testNamespace, name)
	if err != nil {
		return "", false
	}
	return obj.(*corev1.Pod).UID, true
}

// Warren does not reset a sandbox with a start in progress. A subsequent
// run resets it.
func TestScheduleWaitsForAStart(t *testing.T) {
	e, _ := scheduleEnv(t, nil)
	name := e.stoppedVolume(hourlyRef("alice"))
	uid := e.volumeUID(name)
	e.m.mu.Lock()
	e.m.stateLocked(name).starting = true
	e.m.mu.Unlock()
	e.setClock(0, 31, 0)
	e.reapAndSettle(e.m)
	if e.volumeUID(name) != uid {
		t.Fatal("warren reset a sandbox with a start in progress")
	}
	e.m.mu.Lock()
	e.m.stateLocked(name).starting = false
	e.m.mu.Unlock()
	e.waitVolumeVersion(name)
	e.reapAndSettle(e.m)
	if got := e.volumeUID(name); got == "" || got == uid {
		t.Errorf("volume after the start = %q, want a new volume", got)
	}
}

// 20 due sandboxes whose pods do not end until the test releases them:
// exactly 4 resets are in progress at the same time. After the release,
// all 20 complete.
func TestScheduleHasFourWorkers(t *testing.T) {
	e, _ := scheduleEnv(t, func(c *Config) { c.ResetPodWait = time.Minute })
	var names []string
	uids := map[string]types.UID{}
	for i := range 20 {
		req := hourlyRef(fmt.Sprintf("user-%d", i))
		e.acquire(req).Release()
		names = append(names, req.Ref.Name())
		uids[req.Ref.Name()] = e.volumeUID(req.Ref.Name())
	}
	release := e.holdPodDeletes(func(string) bool { return true })
	active := func() int {
		e.m.mu.Lock()
		defer e.m.mu.Unlock()
		return len(e.m.resetActive)
	}
	var most atomic.Int32
	stop := make(chan struct{})
	var sampler sync.WaitGroup
	sampler.Go(func() {
		for {
			if n := int32(active()); n > most.Load() {
				most.Store(n)
			}
			select {
			case <-stop:
				return
			case <-time.After(time.Millisecond):
			}
		}
	})
	e.setClock(0, 31, 0)
	e.m.Reap(context.Background())
	waitFor(t, "4 resets in progress", func() bool { return active() == 4 })
	time.Sleep(100 * time.Millisecond)
	if n := active(); n != 4 {
		t.Errorf("resets in progress = %d, want 4", n)
	}
	release()
	e.settle(e.m)
	close(stop)
	sampler.Wait()
	if n := most.Load(); n != 4 {
		t.Errorf("maximum of resets at the same time = %d, want 4", n)
	}
	for _, name := range names {
		if got := e.volumeUID(name); got == "" || got == uids[name] {
			t.Errorf("volume of %s after the release = %q, want a new volume", name, got)
		}
	}
}

// The reaper never waits for a worker. A sandbox is in the queue one time.
func TestScheduleReaperDoesNotWait(t *testing.T) {
	e, _ := scheduleEnv(t, nil)
	m := e.startManager(e.m.cfg, false)
	names := e.makeVolumes(m, "hourly", 1000)
	e.setClock(0, 31, 0)
	for range 2 {
		done := make(chan struct{})
		go func() {
			defer close(done)
			m.Reap(context.Background())
		}()
		select {
		case <-done:
		case <-time.After(60 * time.Second):
			t.Fatal("Reap did not return")
		}
	}
	got := queued(m)
	seen := map[string]bool{}
	for _, name := range got {
		if seen[name] {
			t.Fatalf("the queue has %s two times", name)
		}
		seen[name] = true
	}
	if len(got) != len(names) {
		t.Errorf("entries = %d, want %d", len(got), len(names))
	}
}

// The reset operation of the management API replaces the volume between the
// run of the reaper and the worker. The new volume stays, and the result is
// "dropped". The new volume gets the mark of the entry, thus only the UID
// (C3) shows that the volume is different.
func TestScheduleEntryAfterAResetOfTheAPI(t *testing.T) {
	e, _ := scheduleEnv(t, nil)
	logs := &syncBuffer{}
	cfg := e.m.cfg
	cfg.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	cfg.Metrics = metrics.New("test")
	m := e.startManager(cfg, false)
	req := hourlyRef("alice")
	name := e.stoppedVolume(req)
	waitFor(t, "volume in the cache", func() bool { return m.volume(name) != nil })
	e.setClock(0, 31, 0)
	m.Reap(context.Background())
	if got := queued(m); len(got) != 1 {
		t.Fatalf("queue = %v", got)
	}
	m.mu.Lock()
	mark := m.resetQueue[0].mark
	m.mu.Unlock()
	if err := m.Reset(context.Background(), req.Ref); err != nil {
		t.Fatal(err)
	}
	uid := e.volumeUID(name)
	e.setVolumeAnnotation(name, AnnotationResetSchedule, mark)
	waitFor(t, "new volume in the cache", func() bool {
		v := m.volume(name)
		return v != nil && v.ResourceVersion == e.storedVolume(name).ResourceVersion
	})
	deletes := e.volumeDeletes(name)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.startResetWorkers(ctx)
	e.settle(m)
	if e.volumeUID(name) != uid || e.volumeDeletes(name) != deletes {
		t.Error("the worker replaced the volume of the reset operation")
	}
	if strings.Contains(logs.String(), "reason=scheduled_reset") {
		t.Errorf("the log has a record of a scheduled reset:\n%s", logs.String())
	}
	if !strings.Contains(metricsText(cfg.Metrics), `warren_scheduled_resets_total{result="dropped"} 1`) {
		t.Error("the result is not dropped")
	}
}

// An entry with the UID of a volume that a completed reset removed changes
// nothing. The new volume gets the mark of the entry, thus only the UID
// (C3) shows that the volume is different.
func TestScheduleEntryOfAVolumeThatIsGone(t *testing.T) {
	e, _ := scheduleEnv(t, nil)
	name := e.stoppedVolume(hourlyRef("alice"))
	old := e.storedVolume(name)
	e.setClock(0, 31, 0)
	e.reapAndSettle(e.m)
	uid := e.volumeUID(name)
	if uid == old.UID {
		t.Fatal("no reset")
	}
	e.setVolumeAnnotation(name, AnnotationResetSchedule, old.Annotations[AnnotationResetSchedule])
	deletes := e.volumeDeletes(name)
	e.m.mu.Lock()
	e.m.resetQueue = append(e.m.resetQueue, resetItem{name: name, volume: true, uid: old.UID,
		mark: old.Annotations[AnnotationResetSchedule], since: e.m.policiesSince(), template: "hourly"})
	e.m.resetQueued[name] = true
	e.m.signalResetLocked()
	e.m.mu.Unlock()
	e.settle(e.m)
	if e.volumeUID(name) != uid || e.volumeDeletes(name) != deletes {
		t.Error("the worker changed the volume of a different reset")
	}
}

// Two managers find one sandbox due. The result is one reset. The new volume
// stays after the second manager ends its entry.
func TestScheduleTwoManagersFindOneSandbox(t *testing.T) {
	e, _ := scheduleEnv(t, nil)
	name := e.stoppedVolume(hourlyRef("alice"))
	second := e.startManager(e.m.cfg, false)
	waitFor(t, "volume in the cache", func() bool { return second.volume(name) != nil })
	e.setClock(0, 31, 0)
	second.Reap(context.Background())
	e.reapAndSettle(e.m)
	uid := e.volumeUID(name)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	second.startResetWorkers(ctx)
	e.settle(second)
	if e.volumeUID(name) != uid || e.volumeDeletes(name) != 1 {
		t.Errorf("delete requests = %d, want 1; the new volume must stay", e.volumeDeletes(name))
	}
}

// Step 8: the annotation unused-since changes between the read and the
// delete request. The request gets a conflict, and the second request
// deletes the volume.
func TestScheduledResetReadsAgainAfterAConflict(t *testing.T) {
	e, _ := scheduleEnv(t, nil)
	name := e.stoppedVolume(hourlyRef("alice"))
	uid := e.volumeUID(name)
	e.beforeVolumeRequest("delete", name, func(v *corev1.PersistentVolumeClaim) {
		v.Annotations[AnnotationUnusedSince] = "2026-01-01T00:20:00Z"
	})
	e.setClock(0, 31, 0)
	before := e.conflicts.Load()
	e.reapAndSettle(e.m)
	if n := e.conflicts.Load() - before; n != 1 {
		t.Errorf("refused requests = %d, want 1", n)
	}
	if n := e.volumeDeletes(name); n != 2 {
		t.Errorf("delete requests = %d, want 2", n)
	}
	if got := e.volumeUID(name); got == "" || got == uid {
		t.Errorf("volume = %q, want a new volume", got)
	}
}

// Step 8: the delete request of the volume gives an error. If the API
// server deleted the volume all the same, for example at the end of the
// time for the reply, the reset continues: the log has the audit record, the
// new volume is there, and the result is "done". If the volume stays, the
// result is "failed" with no file deleted. One failed read after the error
// does not change the result.
func TestScheduledResetAfterADeleteError(t *testing.T) {
	for _, tc := range []struct{ deleted, failedRead bool }{{true, false}, {false, false}, {true, true}, {false, true}} {
		deleted := tc.deleted
		t.Run(fmt.Sprintf("deleted=%t failedRead=%t", deleted, tc.failedRead), func(t *testing.T) {
			reg := metrics.New("test")
			e, logs := scheduleEnv(t, func(c *Config) { c.Metrics = reg })
			name := e.stoppedVolume(hourlyRef("alice"))
			uid := e.volumeUID(name)
			var once sync.Once
			e.client.PrependReactor("delete", "persistentvolumeclaims", func(action k8stesting.Action) (bool, runtime.Object, error) {
				if action.(k8stesting.DeleteAction).GetName() != name {
					return false, nil, nil
				}
				handled := false
				once.Do(func() {
					handled = true
					if deleted {
						_ = e.client.Tracker().Delete(volumeResource, testNamespace, name)
					}
				})
				if !handled {
					return false, nil, nil
				}
				return true, nil, apierrors.NewServerTimeout(volumeResource.GroupResource(), "delete", 1)
			})
			if tc.failedRead {
				e.failReadAfterDelete(name)
			}
			e.setClock(0, 31, 0)
			e.reapAndSettle(e.m)
			out := logs.String()
			records := strings.Count(out, `msg="volume deleted" log=audit sandbox=`+name+" reason=scheduled_reset ")
			got := e.volumeUID(name)
			if deleted {
				if got == "" || got == uid {
					t.Errorf("volume = %q, want a new volume", got)
				}
				if records != 1 {
					t.Errorf("audit records of the delete = %d, want 1:\n%s", records, out)
				}
				if !strings.Contains(metricsText(reg), `warren_scheduled_resets_total{result="done"} 1`) ||
					!strings.Contains(metricsText(reg), `warren_volume_deletes_total{reason="scheduled_reset"} 1`) {
					t.Errorf("the metrics do not show a completed reset:\n%s", metricsText(reg))
				}
				if strings.Contains(out, `msg="a scheduled reset`) {
					t.Errorf("the log has a warning or an error of the reset:\n%s", out)
				}
				if n := len(e.m.Instances("hourly")); n != 1 {
					t.Errorf("instances = %d, want 1", n)
				}
				return
			}
			if got != uid || records != 0 {
				t.Errorf("volume = %q and audit records = %d, want the old volume and no record", got, records)
			}
			if !strings.Contains(out, `msg="a scheduled reset did not complete. No file was deleted. Warren tries again." sandbox=`+name) {
				t.Errorf("the log has no warning:\n%s", out)
			}
		})
	}
}

// C4: the mark of the volume changes between the first read of the worker
// and the read before the delete request. The volume stays. The new mark is
// correct, and its time 00:10 is before the time 00:30 of the schedule. Thus
// only C4 refuses it.
func TestScheduledResetStopsWhenTheMarkChanges(t *testing.T) {
	e, _ := scheduleEnv(t, nil)
	name := e.stoppedVolume(hourlyRef("alice"))
	uid := e.volumeUID(name)
	if got, want := e.volumeMark(name), markAt(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)); got != want {
		t.Fatalf("mark = %q, want %q", got, want)
	}
	var gets atomic.Int32
	e.client.PrependReactor("get", "persistentvolumeclaims", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.(k8stesting.GetAction).GetName() == name && gets.Add(1) == 2 {
			v := e.storedVolume(name)
			v.Annotations[AnnotationResetSchedule] = markAt(time.Date(2026, 1, 1, 0, 10, 0, 0, time.UTC))
			e.storeVolume(v)
		}
		return false, nil, nil
	})
	e.setClock(0, 31, 0)
	e.reapAndSettle(e.m)
	if gets.Load() < 2 {
		t.Fatalf("read requests of the worker = %d, want 2", gets.Load())
	}
	if e.volumeUID(name) != uid || e.volumeDeletes(name) != 0 {
		t.Error("the worker deleted a volume whose mark changed")
	}
}

// R5, C2: an administrator removes or changes the schedule while sandboxes
// are in the queue. No more reset starts. The next run removes or replaces
// the marks.
func TestScheduleChangeWhileSandboxesAreInTheQueue(t *testing.T) {
	for _, tc := range []struct {
		file string
		mark string // the prefix of the mark after the next run
	}{
		{"policies:\n  - {id: hourly, name: Hourly, scope: user}\n", ""},
		{"policies:\n  - {id: hourly, name: Hourly, scope: user, reset: {schedule: \"40 * * * *\"}}\n", "40 * * * * UTC|"},
	} {
		e, _ := scheduleEnv(t, nil)
		m := e.startManager(e.m.cfg, false)
		names := e.makeVolumes(m, "hourly", 20)
		uids := map[string]types.UID{}
		for _, name := range names {
			uids[name] = e.volumeUID(name)
		}
		e.setClock(0, 31, 0)
		m.Reap(context.Background())
		if n := len(queued(m)); n != 20 {
			t.Fatalf("queue = %d entries, want 20", n)
		}
		e.usePolicies(tc.file)
		ctx, cancel := context.WithCancel(context.Background())
		m.startResetWorkers(ctx)
		e.settle(m)
		for _, name := range names {
			if e.volumeUID(name) != uids[name] {
				t.Fatalf("a reset started after the change of the schedule (%q)", tc.file)
			}
			waitFor(t, "volume in the cache", func() bool {
				return m.volume(name).ResourceVersion == e.storedVolume(name).ResourceVersion
			})
		}
		e.reapAndSettle(m)
		for _, name := range names {
			if got := e.volumeMark(name); (tc.mark == "" && got != "") || !strings.HasPrefix(got, tc.mark) {
				t.Errorf("mark after the next run = %q, want the prefix %q", got, tc.mark)
			}
		}
		cancel()
	}
}

// R8, C2: a different change of the policy file while sandboxes are in the
// queue. No more reset starts. After the delete delay, the reaper adds the
// sandboxes again, and warren resets them.
func TestScheduleOtherChangeWhileSandboxesAreInTheQueue(t *testing.T) {
	var store *clockedPolicies
	e, _ := scheduleEnv(t, func(c *Config) {
		c.VolumeDeleteDelay = 10 * time.Minute
		store = &clockedPolicies{Store: c.Policies.(*policy.Store), now: c.Now}
		c.Policies = store
	})
	m := e.startManager(e.m.cfg, false)
	names := e.makeVolumes(m, "hourly", 3)
	uids := map[string]types.UID{}
	for _, name := range names {
		uids[name] = e.volumeUID(name)
	}
	// A time of the schedule passes, and the delay after the start ends.
	e.clock.Advance(70 * time.Minute)
	m.Reap(context.Background())
	if n := len(queued(m)); n != 3 {
		t.Fatalf("queue = %d entries, want 3", n)
	}
	store.replace(parsePolicies(t, schedulePolicies+"  - {id: extra, name: Extra, scope: user}\n"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.startResetWorkers(ctx)
	e.settle(m)
	e.reapAndSettle(m)
	for _, name := range names {
		if e.volumeUID(name) != uids[name] {
			t.Fatal("a reset started in the delete delay")
		}
	}
	e.clock.Advance(11 * time.Minute)
	e.reapAndSettle(m)
	for _, name := range names {
		if got := e.volumeUID(name); got == "" || got == uids[name] {
			t.Errorf("volume after the delay = %q, want a new volume", got)
		}
	}
}

// clockedPolicies is a policy store whose time of a change comes from the
// simulated clock. The time of policy.Store comes from the clock of the
// computer.
type clockedPolicies struct {
	*policy.Store
	now     func() time.Time
	changed atomic.Pointer[time.Time]
}

func (c *clockedPolicies) replace(set *policy.Set) {
	now := c.now()
	c.changed.Store(&now)
	c.Store.Replace(set)
}

func (c *clockedPolicies) ChangedAt() time.Time {
	if t := c.changed.Load(); t != nil {
		return *t
	}
	return time.Time{}
}

// R9, C5: an administrator removes the policy while its sandbox is in the
// queue. The volume stays, and warren makes no empty volume.
func TestScheduleRemovedPolicyWhileInTheQueue(t *testing.T) {
	e, _ := scheduleEnv(t, nil)
	m := e.startManager(e.m.cfg, false)
	name := e.makeVolumes(m, "hourly", 1)[0]
	uid := e.volumeUID(name)
	e.setClock(0, 31, 0)
	m.Reap(context.Background())
	e.usePolicies("policies:\n  - {id: plain, name: Plain, scope: user}\n")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.startResetWorkers(ctx)
	e.settle(m)
	if e.volumeUID(name) != uid || e.volumeDeletes(name) != 0 {
		t.Error("the volume of a removed policy did not stay")
	}
}

// unclockedPolicies is a Policies value with no method ChangedAt. A change
// of its set does not change policiesSince, thus condition C2 does not
// refuse an entry after the change.
type unclockedPolicies struct{ s *policy.Store }

func (u unclockedPolicies) Get(id string) (policy.Policy, bool) { return u.s.Get(id) }
func (u unclockedPolicies) Lookup(id string) (policy.Policy, policy.Status) {
	return u.s.Lookup(id)
}
func (u unclockedPolicies) Synced() bool          { return true }
func (u unclockedPolicies) List() []policy.Policy { return u.s.List() }

// R9, C5: the policy of an entry is gone, or has a different scope with the
// same schedule, and policiesSince does not change. Only C5 refuses the
// entry. The volume stays, and the result is "dropped".
func TestScheduleOrphanWhileInTheQueue(t *testing.T) {
	for name, file := range map[string]string{
		"no policy":       "policies:\n  - {id: plain, name: Plain, scope: user}\n",
		"different scope": "policies:\n  - {id: hourly, name: Hourly, scope: chat, storage: {retention: 240h}, reset: {schedule: \"30 * * * *\"}}\n",
	} {
		t.Run(name, func(t *testing.T) {
			store := policy.NewStore(parsePolicies(t, schedulePolicies))
			e, _ := scheduleEnv(t, func(c *Config) { c.Policies = unclockedPolicies{store} })
			cfg := e.m.cfg
			reg := metrics.New("test")
			cfg.Metrics = reg
			m := e.startManager(cfg, false)
			volume := e.makeVolumes(m, "hourly", 1)[0]
			uid := e.volumeUID(volume)
			e.setClock(0, 31, 0)
			m.Reap(context.Background())
			if got := queued(m); len(got) != 1 {
				t.Fatalf("queue = %v", got)
			}
			since := m.policiesSince()
			store.Replace(parsePolicies(t, file))
			if !m.policiesSince().Equal(since) {
				t.Fatal("the change of the set changed policiesSince")
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			m.startResetWorkers(ctx)
			e.settle(m)
			if e.volumeUID(volume) != uid || e.volumeDeletes(volume) != 0 {
				t.Error("the volume of an orphan did not stay")
			}
			if !strings.Contains(metricsText(reg), `warren_scheduled_resets_total{result="dropped"} 1`) {
				t.Error("the result is not dropped")
			}
		})
	}
}

// reapVolumes deletes a volume because of its retention time in the run
// that finds it due. The worker makes no new volume.
func TestScheduleVolumeAtTheEndOfItsRetentionTime(t *testing.T) {
	e, logs := scheduleEnv(t, nil)
	e.usePolicies("policies:\n  - {id: hourly, name: Hourly, scope: user, storage: {retention: 1h}, reset: {schedule: \"30 * * * *\"}}\n")
	name := e.stoppedVolume(hourlyRef("alice"))
	e.reapAndSettle(e.m)
	e.waitVolumeVersion(name)
	e.setClock(1, 1, 0)
	e.reapAndSettle(e.m)
	waitFor(t, "cache with no volume", func() bool { return e.m.volume(name) == nil })
	if e.storedVolume(name) != nil {
		t.Error("warren made a new volume for a volume at the end of its retention time")
	}
	if n := strings.Count(logs.String(), `msg="volume created"`); n != 1 {
		t.Errorf("records of new volumes = %d, want 1 for the start:\n%s", n, logs.String())
	}
}

// A sandbox whose pod has a deletion time is not in the queue. After the pod
// is gone, a subsequent run resets the sandbox.
func TestScheduleWaitsForAPodInDeletion(t *testing.T) {
	e, _ := scheduleEnv(t, nil)
	req := hourlyRef("alice")
	name := req.Ref.Name()
	e.acquire(req).Release()
	uid := e.volumeUID(name)
	release := e.holdPodDeletes(func(string) bool { return true })
	if err := e.client.CoreV1().Pods(testNamespace).Delete(context.Background(), name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "pod in deletion", func() bool { p := e.m.pod(name); return p != nil && p.DeletionTimestamp != nil })
	e.setClock(0, 31, 0)
	e.m.Reap(context.Background())
	if got := queued(e.m); len(got) != 0 {
		t.Fatalf("queue = %v, want no entry", got)
	}
	e.settle(e.m)
	if e.volumeUID(name) != uid {
		t.Fatal("warren reset a sandbox with a pod in deletion")
	}
	release()
	waitFor(t, "end of the pod", func() bool { return e.m.pod(name) == nil })
	e.waitVolumeVersion(name)
	e.reapAndSettle(e.m)
	if got := e.volumeUID(name); got == "" || got == uid {
		t.Errorf("volume after the end of the pod = %q, want a new volume", got)
	}
}

// Step 4: an operation on the sandbox starts between the run of the reaper
// and the worker. The worker does not wait for it: the result is "dropped",
// and the volume stays.
func TestScheduledResetDropsABusySandbox(t *testing.T) {
	for name, set := range map[string]func(*state, time.Time){
		"starting":   func(st *state, _ time.Time) { st.starting = true },
		"creating":   func(st *state, now time.Time) { st.creating, st.createStart = true, now },
		"resetting":  func(st *state, _ time.Time) { st.resetting = true },
		"volumeBusy": func(st *state, _ time.Time) { st.volumeBusy = true },
	} {
		t.Run(name, func(t *testing.T) {
			e, _ := scheduleEnv(t, func(c *Config) { c.ResetPodWait = time.Second })
			cfg := e.m.cfg
			reg := metrics.New("test")
			cfg.Metrics = reg
			m := e.startManager(cfg, false)
			volume := e.makeVolumes(m, "hourly", 1)[0]
			uid := e.volumeUID(volume)
			e.setClock(0, 31, 0)
			m.Reap(context.Background())
			if got := queued(m); len(got) != 1 {
				t.Fatalf("queue = %v", got)
			}
			m.mu.Lock()
			set(m.stateLocked(volume), m.now())
			m.mu.Unlock()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			m.startResetWorkers(ctx)
			e.settle(m)
			if e.volumeUID(volume) != uid || e.volumeDeletes(volume) != 0 {
				t.Errorf("the worker deleted the volume of a sandbox with %s", name)
			}
			if !strings.Contains(metricsText(reg), `warren_scheduled_resets_total{result="dropped"} 1`) {
				t.Error("the result is not dropped")
			}
		})
	}
}

// Step 5: a pod of the sandbox gets a deletion time between the run of the
// reaper and the worker. The volume cannot go away before that pod, thus the
// worker does not wait for it: the result is "dropped", and the volume keeps
// its mark.
func TestScheduledResetDropsASandboxWithAPodInDeletion(t *testing.T) {
	e, _ := scheduleEnv(t, func(c *Config) { c.ResetPodWait = time.Second })
	cfg := e.m.cfg
	reg := metrics.New("test")
	cfg.Metrics = reg
	m := e.startManager(cfg, false)
	req := hourlyRef("alice")
	name := req.Ref.Name()
	e.acquire(req).Release()
	waitFor(t, "volume and pod in the cache", func() bool { return m.volume(name) != nil && m.pod(name) != nil })
	uid, mark := e.volumeUID(name), e.volumeMark(name)
	e.setClock(0, 31, 0)
	m.Reap(context.Background())
	if got := queued(m); len(got) != 1 {
		t.Fatalf("queue = %v", got)
	}
	release := e.holdPodDeletes(func(string) bool { return true })
	defer release()
	if err := e.client.CoreV1().Pods(testNamespace).Delete(context.Background(), name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "pod in deletion", func() bool { p := m.pod(name); return p != nil && p.DeletionTimestamp != nil })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.startResetWorkers(ctx)
	e.settle(m)
	if e.volumeUID(name) != uid || e.volumeDeletes(name) != 0 {
		t.Error("the worker deleted the volume of a sandbox with a pod in deletion")
	}
	if got := e.volumeMark(name); got != mark {
		t.Errorf("mark = %q, want %q", got, mark)
	}
	if !strings.Contains(metricsText(reg), `warren_scheduled_resets_total{result="dropped"} 1`) {
		t.Error("the result is not dropped")
	}
}

// The delete operation of the management API during a scheduled reset waits
// for the end of that reset, and then deletes the sandbox. The sandbox is
// then not in the instance list.
func TestDeleteDuringAScheduledReset(t *testing.T) {
	e, logs := scheduleEnv(t, nil)
	req := hourlyRef("alice")
	name := req.Ref.Name()
	e.acquire(req).Release()
	release := e.holdPodDeletes(func(string) bool { return true })
	defer release()
	e.setClock(0, 31, 0)
	e.m.Reap(context.Background())
	waitFor(t, "scheduled reset that waits for the pod", func() bool {
		p := e.m.pod(name)
		e.m.mu.Lock()
		defer e.m.mu.Unlock()
		st := e.m.sandboxes[name]
		return st != nil && st.resetting && p != nil && p.DeletionTimestamp != nil
	})
	done := make(chan error, 1)
	go func() { done <- e.m.Delete(context.Background(), req.Ref) }()
	select {
	case err := <-done:
		t.Fatalf("Delete returned during the scheduled reset: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Delete after the scheduled reset: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Delete did not return after the scheduled reset")
	}
	e.settle(e.m)
	if !strings.Contains(logs.String(), `msg="volume created" log=audit user=alice template=hourly context=user:alice sandbox=`+name+" size=1Gi reason=scheduled_reset") {
		t.Errorf("the scheduled reset did not complete:\n%s", logs.String())
	}
	if e.storedVolume(name) != nil {
		t.Error("the volume of the scheduled reset stays after the delete operation")
	}
	waitFor(t, "cache with no volume", func() bool { return e.m.volume(name) == nil })
	if got := e.m.Instances("hourly"); len(got) != 0 {
		t.Errorf("instances = %v, want none", got)
	}
}

// 4 sandboxes whose pods do not end after the delete request, and a fifth
// sandbox. Each of the 4 entries fails at Config.ResetPodWait with one
// warning, and its volume stays. Warren resets the fifth.
func TestScheduleTimeLimitForThePods(t *testing.T) {
	e, logs := scheduleEnv(t, func(c *Config) { c.ResetPodWait = 300 * time.Millisecond })
	stuck := map[string]bool{}
	uids := map[string]types.UID{}
	for i := range 4 {
		req := hourlyRef(fmt.Sprintf("slow-%d", i))
		e.acquire(req).Release()
		stuck[req.Ref.Name()] = true
		uids[req.Ref.Name()] = e.volumeUID(req.Ref.Name())
	}
	fifth := e.stoppedVolume(hourlyRef("fifth"))
	uid := e.volumeUID(fifth)
	e.holdPodDeletes(func(name string) bool { return stuck[name] })
	e.setClock(0, 31, 0)
	e.reapAndSettle(e.m)
	if got := e.volumeUID(fifth); got == "" || got == uid {
		t.Errorf("volume of the fifth sandbox = %q, want a new volume", got)
	}
	for name := range stuck {
		if e.volumeUID(name) != uids[name] || e.volumeDeletes(name) != 0 {
			t.Errorf("the volume of %s did not stay", name)
		}
		if n := strings.Count(logs.String(), `msg="a scheduled reset did not complete. No file was deleted. Warren tries again." sandbox=`+name+" "); n != 1 {
			t.Errorf("warnings for %s = %d, want 1", name, n)
		}
		e.m.mu.Lock()
		if st := e.m.sandboxes[name]; st != nil && st.resetting {
			t.Errorf("%s: resetting is set after the time limit", name)
		}
		e.m.mu.Unlock()
	}
}

// After 1 failure, the reaper adds the sandbox again after 1 minute and not
// before. After 2 failures, the wait is 2 minutes. After a completed reset,
// the failure record is gone.
func TestScheduleWaitsAfterAFailure(t *testing.T) {
	e, _ := scheduleEnv(t, nil)
	name := e.stoppedVolume(hourlyRef("alice"))
	var fail atomic.Bool
	fail.Store(true)
	var reads atomic.Int32
	e.client.PrependReactor("get", "persistentvolumeclaims", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.(k8stesting.GetAction).GetName() != name {
			return false, nil, nil
		}
		reads.Add(1)
		if fail.Load() {
			return true, nil, apierrors.NewInternalError(errors.New("the read failed"))
		}
		return false, nil, nil
	})
	failures := func() int {
		e.m.mu.Lock()
		defer e.m.mu.Unlock()
		return e.m.resetFailures[name].count
	}
	attempts := func(want int32) {
		t.Helper()
		e.reapAndSettle(e.m)
		if got := reads.Load(); got != want {
			t.Fatalf("attempts at %s = %d, want %d", e.clock.Now().Format("15:04:05"), got, want)
		}
	}
	e.setClock(0, 31, 0)
	attempts(1)
	if failures() != 1 {
		t.Fatalf("failures = %d, want 1", failures())
	}
	e.clock.Advance(59 * time.Second)
	attempts(1)
	e.clock.Advance(2 * time.Second)
	attempts(2)
	if failures() != 2 {
		t.Fatalf("failures = %d, want 2", failures())
	}
	e.clock.Advance(119 * time.Second)
	attempts(2)
	fail.Store(false)
	e.clock.Advance(2 * time.Second)
	e.reapAndSettle(e.m)
	if reads.Load() < 3 {
		t.Fatal("no attempt after 2 minutes")
	}
	e.m.mu.Lock()
	_, kept := e.m.resetFailures[name]
	e.m.mu.Unlock()
	if kept {
		t.Error("the failure record stayed after a completed reset")
	}
}

// Kubernetes does not remove the old volume in Config.ResetVolumeWait. The
// entry fails with one error, and the worker takes the next entry. After
// the removal, the sandbox is not in the instance list.
func TestScheduleTimeLimitForTheVolume(t *testing.T) {
	e, logs := scheduleEnv(t, func(c *Config) { c.ResetVolumeWait = 200 * time.Millisecond })
	// The 4 slow sandboxes have a pod, thus their entries come first, and
	// they hold the 4 workers.
	var slow []string
	for i := range 4 {
		req := hourlyRef(fmt.Sprintf("slow-%d", i))
		e.acquire(req).Release()
		e.protect(req.Ref.Name())
		slow = append(slow, req.Ref.Name())
	}
	other := e.stoppedVolume(hourlyRef("bob"))
	uid := e.volumeUID(other)
	e.setClock(0, 31, 0)
	e.reapAndSettle(e.m)
	if n := strings.Count(logs.String(), `level=ERROR msg="a scheduled reset deleted the files, but warren cannot make the empty volume.`); n != 4 {
		t.Errorf("error records = %d, want 4:\n%s", n, logs.String())
	}
	if got := e.volumeUID(other); got == "" || got == uid {
		t.Errorf("volume of the fifth sandbox = %q, want a new volume", got)
	}
	for _, name := range slow {
		if err := e.client.Tracker().Delete(volumeResource, testNamespace, name); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "cache with no volume", func() bool { return e.m.volume(name) == nil })
	}
	if list := e.m.Instances("hourly"); len(list) != 1 || list[0].ID != other {
		t.Errorf("instances = %+v, want only the fifth sandbox", list)
	}
}

// The counter of the results increases for done, dropped, and failed. The
// gauge shows the due sandboxes.
func TestScheduleMetrics(t *testing.T) {
	reg := metrics.New("test")
	e, _ := scheduleEnv(t, func(c *Config) { c.Metrics = reg })
	good := e.stoppedVolume(hourlyRef("alice"))
	bad := e.stoppedVolume(hourlyRef("bob"))
	e.setVolumeAnnotation(bad, AnnotationContext, "no context")
	e.setClock(0, 31, 0)
	e.m.Reap(context.Background())
	text := metricsText(reg)
	if !strings.Contains(text, "warren_scheduled_resets_due 2\n") {
		t.Errorf("gauge after the first run:\n%s", text)
	}
	e.settle(e.m)
	// An entry of a volume that is gone.
	e.m.mu.Lock()
	e.m.resetQueue = append(e.m.resetQueue, resetItem{name: "wr-gone", volume: true, uid: "uid-gone", since: e.m.policiesSince()})
	e.m.resetQueued["wr-gone"] = true
	e.m.signalResetLocked()
	e.m.mu.Unlock()
	e.settle(e.m)
	e.waitVolumeVersion(good)
	e.reapAndSettle(e.m)
	text = metricsText(reg)
	for _, want := range []string{
		`warren_scheduled_resets_total{result="done"} 1`,
		`warren_scheduled_resets_total{result="dropped"} 1`,
		`warren_scheduled_resets_total{result="failed"} 1`,
		// The sandbox that failed is still due.
		`warren_scheduled_resets_due 1`,
	} {
		if !strings.Contains(text, want+"\n") {
			t.Errorf("the metrics have no line %q:\n%s", want, text)
		}
	}
	if err := e.client.CoreV1().PersistentVolumeClaims(testNamespace).Delete(context.Background(), bad, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "cache with no volume", func() bool { return e.m.volume(bad) == nil })
	e.reapAndSettle(e.m)
	if text := metricsText(reg); !strings.Contains(text, "warren_scheduled_resets_due 0\n") {
		t.Errorf("gauge after the resets:\n%s", text)
	}
}

// After a scheduled reset, the three audit records have the reason
// scheduled_reset, and the record "volume deleted" has the time of the
// schedule. The two counters of the stops and of the volumes have that
// reason.
func TestScheduledResetRecords(t *testing.T) {
	reg := metrics.New("test")
	e, logs := scheduleEnv(t, func(c *Config) { c.Metrics = reg })
	req := hourlyRef("alice")
	name := req.Ref.Name()
	e.acquire(req).Release()
	e.setClock(0, 31, 0)
	e.reapAndSettle(e.m)
	out := logs.String()
	for _, want := range []string{
		`msg="sandbox deleted" log=audit sandbox=` + name + ` reason=scheduled_reset template=hourly`,
		`msg="volume deleted" log=audit sandbox=` + name + ` reason=scheduled_reset template=hourly context=user:alice schedule_time=2026-01-01T00:30:00Z`,
		`msg="volume created" log=audit user=alice template=hourly context=user:alice sandbox=` + name + ` size=1Gi reason=scheduled_reset`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the log has no record %q:\n%s", want, out)
		}
	}
	text := metricsText(reg)
	for _, want := range []string{
		`warren_sandbox_reaps_total{reason="scheduled_reset"} 1`,
		`warren_volume_deletes_total{reason="scheduled_reset"} 1`,
	} {
		if !strings.Contains(text, want+"\n") {
			t.Errorf("the metrics have no line %q", want)
		}
	}
}

// The records of the reset operation of the management API do not change.
func TestResetOperationRecords(t *testing.T) {
	e, logs := scheduleEnv(t, nil)
	req := hourlyRef("alice")
	name := req.Ref.Name()
	e.acquire(req).Release()
	if err := e.m.Reset(context.Background(), req.Ref); err != nil {
		t.Fatal(err)
	}
	out := logs.String()
	for _, want := range []string{
		`msg="sandbox deleted" log=audit sandbox=` + name + ` reason=api template=hourly`,
		`msg="volume deleted" log=audit sandbox=` + name + ` reason=api template=hourly context=user:alice` + "\n",
		`msg="volume created" log=audit user=alice template=hourly context=user:alice sandbox=` + name + ` size=1Gi reason=reset` + "\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the log has no record %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "scheduled_reset") || strings.Contains(out, "schedule_time") {
		t.Errorf("the records of the reset operation have the scheduled reset:\n%s", out)
	}
}

// Drain while a reset waits for the end of a pod: the reset ends with no
// delete request of the volume, and the volume keeps its mark.
func TestDrainBeforeTheDeleteRequest(t *testing.T) {
	reg := metrics.New("test")
	e, _ := scheduleEnv(t, func(c *Config) { c.Metrics = reg })
	req := hourlyRef("alice")
	name := req.Ref.Name()
	e.acquire(req).Release()
	mark := e.volumeMark(name)
	e.holdPodDeletes(func(string) bool { return true })
	e.setClock(0, 31, 0)
	e.m.Reap(context.Background())
	waitFor(t, "pod in deletion", func() bool { p := e.m.pod(name); return p != nil && p.DeletionTimestamp != nil })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := e.m.Drain(ctx); err != nil {
		t.Fatalf("Drain = %v", err)
	}
	e.m.mu.Lock()
	active := len(e.m.resetActive)
	e.m.mu.Unlock()
	if active != 0 {
		t.Errorf("resets in progress after Drain = %d", active)
	}
	if e.volumeDeletes(name) != 0 || e.volumeMark(name) != mark {
		t.Error("the reset deleted the volume, or changed its mark, after Drain")
	}
	if !strings.Contains(metricsText(reg), `warren_scheduled_resets_total{result="dropped"} 1`+"\n") {
		t.Error("the result is not dropped")
	}
}

// Drain after the delete request of a volume returns after the new volume
// exists.
func TestDrainAfterTheDeleteRequest(t *testing.T) {
	e, _ := scheduleEnv(t, nil)
	name := e.stoppedVolume(hourlyRef("alice"))
	uid := e.volumeUID(name)
	e.protect(name)
	e.setClock(0, 31, 0)
	e.m.Reap(context.Background())
	waitFor(t, "volume in deletion", func() bool { v := e.storedVolume(name); return v != nil && v.DeletionTimestamp != nil })
	done := make(chan error, 1)
	go func() { done <- e.m.Drain(context.Background()) }()
	select {
	case err := <-done:
		t.Fatalf("Drain returned before the new volume: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if err := e.client.Tracker().Delete(volumeResource, testNamespace, name); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Drain did not return")
	}
	if got := e.volumeUID(name); got == "" || got == uid {
		t.Errorf("volume at the return of Drain = %q, want a new volume", got)
	}
}

// After Drain, a run of the reaper adds no entry, and a worker takes no
// entry that is in the queue.
func TestNoResetAfterDrain(t *testing.T) {
	e, _ := scheduleEnv(t, nil)
	m := e.startManager(e.m.cfg, false)
	name := e.makeVolumes(m, "hourly", 1)[0]
	uid := e.volumeUID(name)
	if err := m.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.setClock(0, 31, 0)
	m.Reap(context.Background())
	// The last part of a run that started before Drain.
	m.reapSchedules(context.Background(), nil)
	if got := queued(m); len(got) != 0 {
		t.Fatalf("queue after Drain = %v", got)
	}
	d, ok := m.resetDue(resetItem{name: name, volume: true, uid: uid, mark: e.volumeMark(name), since: m.policiesSince()}, e.storedVolume(name), m.now())
	if ok {
		t.Errorf("resetDue after Drain = %s, true", d)
	}
	m.mu.Lock()
	m.resetQueue = append(m.resetQueue, resetItem{name: name, volume: true, uid: uid, mark: e.volumeMark(name), since: m.policiesSince()})
	m.resetQueued[name] = true
	m.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.startResetWorkers(ctx)
	m.mu.Lock()
	m.signalResetLocked()
	m.mu.Unlock()
	time.Sleep(100 * time.Millisecond)
	if got := queued(m); len(got) != 1 || e.volumeUID(name) != uid {
		t.Errorf("queue after Drain = %v, volume changed = %v; want the entry and no change", got, e.volumeUID(name) != uid)
	}
}

// In a rollout, the old process does not read the policy file after the stop
// signal, and it does not know the leases of the new process. After Drain, its
// reaper stops no sandbox and changes no volume.
func TestNoStopAfterDrain(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name string
		req  backend.Request
		wait time.Duration
	}{
		{"a policy that the old process does not know", templateRef("added", "alice"), 0},
		{"a user who comes back in the new process", userRef("alice"), 31 * time.Minute},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newTestEnv(t, nil)
			name := c.req.Ref.Name()
			cfg := e.m.cfg
			set, err := policy.Parse([]byte("policies:\n  - {id: personal, name: Personal, scope: user, storage: {type: ephemeral}}\n  - {id: added, name: Added, scope: user, storage: {type: ephemeral}}\n"))
			if err != nil {
				t.Fatal(err)
			}
			cfg.Policies = policy.NewStore(set)
			next := e.newManager(cfg)
			if c.wait > 0 {
				// The user is idle in the old process.
				e.acquire(c.req).Release()
				e.clock.Advance(time.Second)
				e.acquire(c.req).Release()
				e.clock.Advance(c.wait)
			}
			short, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			res := e.acquireAsync(short, next, c.req)
			waitFor(t, "pod in the cache of the old process", func() bool { return e.m.pod(name) != nil })
			if !podReady(e.m.pod(name)) {
				e.makeReady(name)
			}
			r := <-res
			if r.err != nil {
				t.Fatal(r.err)
			}
			defer r.lease.Release()
			if err := e.m.Drain(ctx); err != nil {
				t.Fatal(err)
			}
			e.m.Reap(ctx)
			select {
			case <-r.lease.Done():
				t.Error("the old process closed the lease of the new process")
			default:
			}
			if n := e.podDeletes(name); n != 0 {
				t.Errorf("delete requests of the old process = %d, want 0", n)
			}
		})
	}
}

// A process stops with no Drain after the delete request: it never makes
// the new volume. A new manager finds no volume. The sandbox is not in the
// instance list, and the next start makes a new volume. The test stops the
// make of the new volume in place of the process.
func TestStopWithNoDrainAfterTheDeleteRequest(t *testing.T) {
	e, _ := scheduleEnv(t, func(c *Config) { c.ResetVolumeWait = 100 * time.Millisecond })
	req := hourlyRef("alice")
	name := e.stoppedVolume(req)
	uid := e.volumeUID(name)
	var dead atomic.Bool
	dead.Store(true)
	e.client.PrependReactor("create", "persistentvolumeclaims", func(k8stesting.Action) (bool, runtime.Object, error) {
		if dead.Load() {
			return true, nil, errors.New("the process stopped")
		}
		return false, nil, nil
	})
	e.setClock(0, 31, 0)
	e.reapAndSettle(e.m)
	dead.Store(false)
	m := e.newManager(e.m.cfg)
	if e.storedVolume(name) != nil || m.volume(name) != nil {
		t.Fatal("the volume stayed")
	}
	if list := m.Instances("hourly"); len(list) != 0 {
		t.Errorf("instances = %+v, want none", list)
	}
	if err := m.Start(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "pod of the start", func() bool { return m.pod(name) != nil })
	if got := e.volumeUID(name); got == "" || got == uid {
		t.Errorf("volume after the start = %q, want a new volume", got)
	}
}

// After a start and after a change of the policy file, the log has one
// warning for each policy with a schedule. A second run writes no second
// warning. A policy with no object gets the record also.
func TestScheduleRecordOfTheNextTime(t *testing.T) {
	e, logs := scheduleEnv(t, nil)
	e.stoppedVolume(hourlyRef("alice"))
	e.stoppedVolume(hourlyRef("bob"))
	e.setClock(0, 10, 0)
	e.reapAndSettle(e.m)
	e.reapAndSettle(e.m)
	const text = `level=WARN msg="a schedule clears the files of sandboxes. If this is not correct, change the policy file."`
	out := logs.String()
	for _, want := range []string{
		text + ` policy=hourly schedule="30 * * * * UTC" next=2026-01-01T00:30:00Z sandboxes=2`,
		text + ` policy=temp schedule="30 * * * * UTC" next=2026-01-01T00:30:00Z sandboxes=0`,
		text + ` policy=quarter schedule="45 * * * * UTC" next=2026-01-01T00:45:00Z sandboxes=0`,
	} {
		if n := strings.Count(out, want+"\n"); n != 1 {
			t.Errorf("records %q = %d, want 1:\n%s", want, n, out)
		}
	}
	if n := strings.Count(out, text); n != 3 {
		t.Errorf("records = %d, want 3: one for each policy with a schedule", n)
	}
	e.usePolicies(schedulePolicies)
	e.reapAndSettle(e.m)
	if n := strings.Count(logs.String(), text); n != 6 {
		t.Errorf("records after a change of the policy file = %d, want 6", n)
	}
}

// getOnly is a Policies value with no method List.
type getOnly struct{ s *policy.Store }

func (g getOnly) Get(id string) (policy.Policy, bool)             { return g.s.Get(id) }
func (g getOnly) Lookup(id string) (policy.Policy, policy.Status) { return g.s.Lookup(id) }
func (g getOnly) Synced() bool                                    { return true }

// A Policies value with no method List gives a record only for a policy
// that has an object.
func TestScheduleRecordWithNoList(t *testing.T) {
	e, logs := scheduleEnv(t, func(c *Config) { c.Policies = getOnly{policy.NewStore(parsePolicies(t, schedulePolicies))} })
	e.stoppedVolume(hourlyRef("alice"))
	e.reapAndSettle(e.m)
	out := logs.String()
	if n := strings.Count(out, `msg="a schedule clears the files of sandboxes.`); n != 1 || !strings.Contains(out, "policy=hourly") {
		t.Errorf("records = %d, want 1 for the policy hourly:\n%s", n, out)
	}
}

// A time of the schedule comes in the delete delay: the log gets a warning
// with the new number of due sandboxes. A run with the same number writes no
// record. A policy with no due sandbox gets no record.
func TestScheduleRecordOfDueSandboxes(t *testing.T) {
	e, _ := scheduleEnv(t, func(c *Config) { c.VolumeDeleteDelay = 10 * time.Minute })
	e.stoppedVolume(hourlyRef("alice"))
	e.stoppedVolume(hourlyRef("bob"))
	e.stoppedVolume(templateRef("quarter", "alice"))
	e.setClock(0, 25, 0)
	logs := &syncBuffer{}
	cfg := e.m.cfg
	cfg.Logger = slog.New(slog.NewTextHandler(logs, nil))
	m := e.newManager(cfg)
	const text = `msg="sandboxes are due for a scheduled reset. Warren resets them after the delay. If this is not correct, change the policy file in that time."`
	e.reapAndSettle(m)
	if strings.Contains(logs.String(), text) {
		t.Fatalf("a record before the time of the schedule:\n%s", logs.String())
	}
	e.setClock(0, 31, 0)
	e.reapAndSettle(m)
	e.setClock(0, 32, 0)
	e.reapAndSettle(m)
	out := logs.String()
	if n := strings.Count(out, text); n != 1 {
		t.Errorf("records = %d, want 1:\n%s", n, out)
	}
	if !strings.Contains(out, text+" policy=hourly sandboxes=2 schedule_time=2026-01-01T00:30:00Z delay_end=2026-01-01T00:35:00Z\n") {
		t.Errorf("the record does not have the number and the times:\n%s", out)
	}
}

// An administrator adds a schedule with no time in the delete delay. In the
// delay, no sandbox is due. The log has only the first record.
func TestScheduleAddedWithNoTimeInTheDelay(t *testing.T) {
	reg := metrics.New("test")
	e, logs := scheduleEnv(t, func(c *Config) {
		c.VolumeDeleteDelay = 10 * time.Minute
		c.Metrics = reg
	})
	e.clock.Advance(time.Since(e.clock.Now()))
	e.stoppedVolume(templateRef("plain", "alice"))
	e.usePolicies("policies:\n  - {id: plain, name: Plain, scope: user, reset: {schedule: \"2099-01-04T04:00\"}}\n")
	e.reapAndSettle(e.m)
	e.clock.Advance(5 * time.Minute)
	e.reapAndSettle(e.m)
	out := logs.String()
	if n := strings.Count(out, `msg="a schedule clears the files of sandboxes.`); n != 1 || !strings.Contains(out, "next=2099-01-04T04:00:00Z") {
		t.Errorf("first records = %d, want 1 with the next time:\n%s", n, out)
	}
	if strings.Contains(out, `msg="sandboxes are due for a scheduled reset.`) {
		t.Errorf("a record of due sandboxes:\n%s", out)
	}
	if !strings.Contains(metricsText(reg), "warren_scheduled_resets_due 0\n") {
		t.Error("the gauge is not 0")
	}
}

// New sets the time limits of a scheduled reset.
func TestScheduledResetDefaults(t *testing.T) {
	e, _ := scheduleEnv(t, nil)
	if e.m.cfg.ResetPodWait != 30*time.Second || e.m.cfg.ResetVolumeWait != 40*time.Second {
		t.Errorf("time limits = %s and %s, want 30s and 40s", e.m.cfg.ResetPodWait, e.m.cfg.ResetVolumeWait)
	}
	f := resetFailure{}
	for i, want := range []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute, 30 * time.Minute, 30 * time.Minute} {
		f.count = i + 1
		if got := f.backoff(); got != want {
			t.Errorf("wait after %d failures = %s, want %s", f.count, got, want)
		}
	}
	// A schedule mark has no character "|" in its text part.
	s, err := schedule.Parse("@weekly", "Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2027, 1, 4, 3, 0, 10, 0, time.UTC)
	if got, want := scheduleMark(s, at), "0 0 * * 0 Europe/Berlin|2027-01-04T03:00:10Z"; got != want {
		t.Errorf("mark = %q, want %q", got, want)
	}
}
