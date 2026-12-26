// Package kube is the Kubernetes backend of warren. It starts one pod for
// each sandbox when a request needs it, waits until the pod is ready, and
// stops a pod that had no use for some time.
//
// All state is in Kubernetes: the labels and annotations of the pods, and
// one Secret for each pod. After a restart, warren finds its pods again.
package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"

	"github.com/coderpunch/warren/internal/backend"
	"github.com/coderpunch/warren/internal/metrics"
	"github.com/coderpunch/warren/internal/policy"
	"github.com/coderpunch/warren/internal/schedule"
	"github.com/coderpunch/warren/internal/scope"
)

const timeFormat = time.RFC3339

// Config configures a Manager.
type Config struct {
	Client kubernetes.Interface
	// ConfirmClient reads the pod of a request while the pod watch does not
	// operate. It must have no limit of the request rate: a read that waits
	// for its place in a limit looks like an API server that does not answer.
	ConfirmClient kubernetes.Interface
	// Namespace is the namespace for all sandboxes.
	Namespace string
	// Image is the container image of a sandbox, for a policy that sets no
	// image.
	Image string
	// Policies gives the settings of a sandbox for its template ID.
	Policies Policies
	// Templates gives the user templates in deletion, and deletes their
	// ConfigMaps (docs/specs/06-writable-templates.md, section 7.7). It is
	// nil with the user templates off.
	Templates Templates
	// Network has the data for the network policies of the sandboxes.
	Network NetworkConfig
	// IdleTimeout is the time after which warren stops a sandbox that had
	// no use. Zero means that warren never stops an idle sandbox.
	IdleTimeout time.Duration
	// MaxLifetime is the maximum age of a pod, for a policy that sets no
	// value. Warren then stops the pod, also during use. Zero means no
	// maximum lifetime.
	MaxLifetime time.Duration
	// StartTimeout is the maximum time that a pod can be not ready. After
	// that time warren deletes the pod.
	StartTimeout time.Duration
	// MaxPerUser is the maximum number of sandboxes that one user can
	// start. Zero means no limit.
	MaxPerUser int
	// MaxTotal is the maximum number of sandboxes. Zero means no limit.
	MaxTotal int
	// MaxVolumesPerUser is the maximum number of volumes of the chat scope
	// and the model scope, and of the user templates in each scope, that
	// the starts of one user can make. Zero means no limit. The other
	// scopes of a file policy have one volume for each user or policy.
	MaxVolumesPerUser int
	// MaxVolumes is the maximum number of volumes. Zero means no limit.
	MaxVolumes int
	// VolumeDeleteDelay is the time after the start of warren, and after a
	// change of the policies, in which the reaper deletes no volume and
	// does no scheduled reset. In that time an administrator can correct a
	// retention time or a schedule that is wrong.
	VolumeDeleteDelay time.Duration
	// ReapInterval is the time between two runs of the reaper.
	ReapInterval time.Duration
	// NoticeWait is the maximum time that a stop waits until the holders of
	// the leases on the pod gave the notice to their clients. The wait uses
	// the clock of the operating system, not Now.
	NoticeWait time.Duration
	// ResetPodWait is the maximum time from the start of a scheduled reset
	// to the delete request of its volume. ResetVolumeWait is the maximum
	// time from that delete request to the new volume. The two waits use
	// the clock of the operating system, not Now.
	ResetPodWait, ResetVolumeWait time.Duration

	Logger  *slog.Logger
	Metrics *metrics.Metrics

	// Port is the port of Open Terminal in a pod. Tests change it.
	Port int
	// Dial makes one connection attempt to the test pod, for the test of the
	// network policies. It returns nil only when the test pod answers. Tests
	// change it.
	Dial func(ctx context.Context, address string) error
	// CanaryInterval is the time between two tests of the network policies.
	// CanaryPoll and CanaryPause are the wait times in one test.
	CanaryInterval, CanaryPoll, CanaryPause time.Duration
	// CanaryRetry is the time before the next test of a runtime class while
	// its recorded result is not "the cluster applies network policies". A
	// test that was not possible keeps the recorded result of a previous
	// test. After tests in sequence whose test pod did not start, the wait
	// becomes longer, to a maximum of 15 times CanaryRetry. That maximum is
	// also the time after a test in which a network policy possibly
	// permitted warren, for a class with the proof.
	CanaryRetry time.Duration
	// Verify makes sure that a key operates on a target. Tests change it.
	Verify func(ctx context.Context, target backend.Target) error
	// Now gives the time. Tests change it.
	Now func() time.Time
}

// Policies gives the policy for a template ID. A template is a file policy
// or a user template (docs/specs/06-writable-templates.md).
type Policies interface {
	// Get returns the policy of a usable or a blocked template.
	Get(id string) (policy.Policy, bool)
	// Lookup returns the policy and the status of a template ID
	// (docs/specs/06-writable-templates.md, section 7.3).
	Lookup(id string) (policy.Policy, policy.Status)
	// Synced reports whether the source of the policies is complete.
	// Before that, each user template looks absent.
	Synced() bool
}

// Templates gives the user templates in deletion. *template.Store
// implements it.
type Templates interface {
	// Deleting returns the IDs of the templates in deletion. The value is
	// the time of the delete call.
	Deleting() map[string]time.Time
	// Remove deletes the ConfigMap of a template. The status "not found"
	// is a success.
	Remove(ctx context.Context, id string) error
}

// errWait means that a sandbox cannot start at this time. The caller must
// wait and try again.
var errWait = errors.New("the sandbox cannot start at this time")

// errStopFailed means that a delete request of tryAcquire failed. The caller
// must wait for pollInterval and try again: a failed request also wakes the
// callers that wait, and thus the caller itself.
var errStopFailed = errors.New("cannot stop the pod of the sandbox at this time")

// errBadKey means that a sandbox refused the key that warren has for it.
var errBadKey = errors.New("the sandbox refused its key")

// errSecretRead means that warren cannot read the Secret with the key of a
// sandbox. Warren then made no key check, thus the error shows nothing about
// the pod.
var errSecretRead = errors.New("cannot read the Secret of the sandbox")

// state is the data that warren keeps in memory for one sandbox.
type state struct {
	// leases has the open requests and WebSockets. The number of leases is
	// the size of the set.
	leases map[*lease]struct{}
	// lastActivity is the time of the last start or end of a lease.
	lastActivity time.Time
	// persisted is the activity time that is in the pod annotation.
	persisted time.Time

	// key is the API key of the pod with the UID keyUID.
	key    string
	keyUID types.UID
	// verified is the UID of the pod on which the key operates.
	verified types.UID
	// restarts is the restart count of the container at the key check. A
	// container that started again can have a different key.
	restarts int32
	// read is the last read of the pod from the API server (refer to
	// currentPod). answer is the newest read that showed the state of the pod.
	// The cache can be older than answer: refer to knownPodLocked.
	read, answer *podRead
	// unconfirmed is the time of the last lease on the last known address, or of
	// the mark after a loss of the pod watch. It is zero after a later read
	// that confirms the address (refer to confirmLeases).
	unconfirmed time.Time

	// creating is true from the start request until the informer shows
	// the pod.
	creating    bool
	createStart time.Time
	owner       string
	// coldStart is true until the first lease after a start.
	coldStart bool

	// starting is true while the start request runs.
	starting bool

	// deleting is the UID of the pod for which warren sent a delete
	// request. It is empty when no delete is in progress.
	deleting types.UID
	// leased is the UID of the last pod that gave a lease in this process.
	// A pod "gave no lease" when the field does not have its UID. failed is
	// the UID of the last pod that counted as a start failure
	// (docs/specs/07-kata-microvm.md, section 5.3). Thus each pod counts
	// one time, also when its delete request fails and a second stop
	// follows.
	leased types.UID
	failed types.UID

	// unreachable is the UID of a ready pod that warren could not use.
	// unreachableSince is the time of the first failure of a sequence of
	// failures, and unreachableLast is the time of the last failure.
	unreachable      types.UID
	unreachableSince time.Time
	unreachableLast  time.Time
	// secretWarned is the time of the last log record about a failed read
	// of the Secret of the pod.
	secretWarned time.Time
	// nodeBlocked is the UID of the pod for which warren made sure that its
	// network policy does not permit the addresses of its node.
	nodeBlocked types.UID

	// volumePending is true from a start request that makes a volume until
	// the cache shows the volume. volumeCounts is true when that volume
	// counts for the volume limit of the user (refer to unbounded).
	volumePending bool
	volumeCounts  bool
	// template is the template ID of the last start request. userTemplate is
	// true when a user template gave the policy of that start.
	template     string
	userTemplate bool
	// unschedulable is the UID of the pod for which warren wrote a log
	// record, because Kubernetes found no node for it. stuck is the UID of
	// the pod for which warren wrote a log record, because the pod stays
	// in deletion.
	unschedulable types.UID
	stuck         types.UID
	// noSandbox is the UID of the pod for which warren wrote a log record,
	// because its node does not make the pod sandbox.
	noSandbox types.UID
	// waiting is the UID of the pod whose container cannot start.
	// waitingReasons has the causes for which warren wrote a log record for
	// that pod. waitingSince is the time at which warren saw a cause that
	// stops the pod first. It is zero while warren saw no such cause.
	waiting        types.UID
	waitingReasons []string
	waitingSince   time.Time
	// resetting is true while a reset operation runs. No start and no
	// lease is possible in that time.
	resetting bool
	// volumeBusy is true while the reaper changes or deletes the volume.
	// No start is possible in that time.
	volumeBusy bool
	// kept has the labels of the volume that a reset replaces. It is not nil
	// from the delete request of a reset until the reset ends. The sandbox
	// keeps its place in the volume limits in that time.
	kept map[string]string
}

// keyOperates reports whether warren examined the key on this pod, and its
// container did not start again since then.
func (st *state) keyOperates(pod *corev1.Pod) bool {
	return st.verified == pod.UID && st.restarts == containerRestarts(pod)
}

// Manager implements backend.Backend with Kubernetes pods.
type Manager struct {
	cfg Config
	// started is the time of the start of warren. Run sets it again when the
	// caches are complete.
	started time.Time

	informer cache.SharedIndexInformer
	// podWatch knows whether the informer shows each change of a pod.
	podWatch *podWatch
	// confirmLimit is the constant confirmLimit. Tests change it.
	confirmLimit time.Duration
	// volumes is the cache of the volumes of warren.
	volumes cache.SharedIndexInformer
	factory informers.SharedInformerFactory

	mu        sync.Mutex
	sandboxes map[string]*state
	wake      chan struct{}
	// reads has the common data of the reads of currentPod.
	reads podReads
	// badKeys counts, for each sandbox name, the pods that refused their
	// key. It is not in the state, because the state goes away with a pod.
	badKeys map[string]badKey
	// startFailures counts, for each sandbox name, the start failures of
	// the sandbox (docs/specs/07-kata-microvm.md, section 5.3). It is not in
	// the state, because the state goes away with a pod.
	startFailures map[string]startFailure
	// fileObjects has, for each sandbox name, the time of the last log
	// record about a request of a user template for a sandbox of a file
	// policy (refer to refuseFileObject). It is not in the state, because a
	// refused request keeps no state.
	fileObjects map[string]time.Time
	// volumesReported is the policy time for which warren wrote the log
	// record about the volumes.
	volumesReported time.Time
	// networkReady is true after warren made sure one time that the sandbox
	// namespace has the policy that refuses all connections.
	networkReady atomic.Bool
	// otherPolicies is the number of network policies in the sandbox
	// namespace that warren did not make and that the configuration does
	// not accept. It is -1 until warren examined the namespace.
	otherPolicies atomic.Int32
	// policyProblem is the text of the last problem with the network policy
	// of the namespace, for the readiness report. The reaper writes it.
	policyProblem atomic.Value
	// classes has the record of the test of the network plugin for each
	// runtime class in use (docs/specs/07-kata-microvm.md, section 5.2.2).
	// The empty key is the class "no value". proof has the network policies of
	// the last test with the proof: refer to keepPolicies. classMu protects
	// the map, the records, and proof. Warren does not hold classMu while it
	// calls the Kubernetes API.
	classMu sync.Mutex
	classes map[string]*classState
	proof   proofPolicies
	// canaryNow gives the time for the sequence of the tests and for the
	// rule of the warning. The sequence waits with the clock of the
	// operating system, thus this is time.Now. Tests change it.
	canaryNow func() time.Time
	// canaryWait is the maximum time that the test waits until its pod is
	// ready: canaryStartTimeout. Tests change it.
	canaryWait time.Duration
	// canarySource gives the address from which warren connects to the
	// address of the test pod: sourceAddress. Tests change it.
	canarySource func(address string) netip.Addr
	// classesReported is the policy time for which warren wrote the log
	// records about the pods with a different runtime class. m.mu protects
	// it.
	classesReported time.Time
	// hosts has the node addresses that are in the network policies of the
	// sandboxes. The reaper records a new address after a run that wrote all
	// policies, and it removes an address before it writes the policies
	// without that address. A policy that warren makes between two runs gets
	// the addresses of this record: refer to policyHosts. The caller must
	// hold mu.
	hosts map[string]bool
	// kick asks Run for one run of the reaper at this time.
	kick chan struct{}

	// resetQueue has the entries of the scheduled resets in the sequence of
	// their arrival, and resetQueued has their sandbox names. A name stays
	// in resetQueued until a worker ends its entry. m.mu protects the two.
	resetQueue  []resetItem
	resetQueued map[string]bool
	// resetWake wakes one worker of the queue. It has room for one signal.
	resetWake chan struct{}
	// resetActive has the cancel function of each scheduled reset in
	// progress, by sandbox name. m.mu protects it.
	resetActive map[string]context.CancelFunc
	// resetFailures has the scheduled resets that failed in sequence, by
	// sandbox name. m.mu protects it.
	resetFailures map[string]resetFailure
	// schedulesReported is the policy time for which warren wrote the log
	// records about the schedules. dueReported is the number of due
	// sandboxes of the last record of each policy. m.mu protects the two.
	schedulesReported time.Time
	dueReported       map[string]int
	// draining is true after the call of Drain. m.mu protects it.
	draining bool
	// stopTests ends the tests of the network plugin, and tests closes at
	// their end. Run sets the two. m.mu protects them.
	stopTests context.CancelFunc
	tests     chan struct{}
	// resetsDue is the number of sandboxes that the last run of the reaper
	// found due for a scheduled reset.
	resetsDue atomic.Int64
	// holds has the record of each user template in deletion that this
	// process saw, by template ID. m.mu protects it.
	holds map[string]*deleteRecord
}

// badKey is the record of pods of one sandbox that refused their key.
type badKey struct {
	count int
	last  time.Time
	// uid is the UID of the last pod that counted. Several requests can
	// examine one pod at the same time, and each pod counts one time.
	uid types.UID
}

// unreachableLimit is the time after which warren stops a ready pod that it
// cannot connect to.
const unreachableLimit = 60 * time.Second

// secretWarnInterval is the minimum time between two log records about a
// failed read of the Secret of one sandbox.
const secretWarnInterval = time.Minute

// maxBadKeys is the number of pods in sequence that can refuse their key
// before warren reports an error to the caller and waits before the next
// start. Warren replaces the first pod immediately. The count of start
// failures uses the same number (refer to backoff).
const maxBadKeys = 2

// startFailure is the record of the start failures of one sandbox.
type startFailure struct {
	count int
	last  time.Time
}

// backoff returns the time after the last failure that warren waits before
// the next start, for a count of pods that refused their key or of start
// failures. A count of less than maxBadKeys gives no wait. The count
// maxBadKeys gives 5 seconds, and each more failure makes the wait 2 times
// longer, to a maximum of 5 minutes.
func backoff(count int) time.Duration {
	if count < maxBadKeys {
		return 0
	}
	d := 5 * time.Second << min(count-maxBadKeys, 6)
	return min(d, 5*time.Minute)
}

// errPodRefused marks a create request of a pod that Kubernetes refused
// with the status 403 or 422 (docs/specs/07-kata-microvm.md, section 5.3,
// event A). The status 403 includes each refusal of an admission step: a
// RuntimeClass that does not exist, the Pod Security Standard, a
// LimitRange, and a ResourceQuota that is full.
var errPodRefused = errors.New("the cluster refused the create request of the pod")

// podRefusedError is the error of a refused create request of a pod. Its
// text is the message of the Kubernetes API. It matches errPodRefused.
type podRefusedError struct{ error }

func (e podRefusedError) Unwrap() error        { return e.error }
func (e podRefusedError) Is(target error) bool { return target == errPodRefused }

// failureReasons are the stop reasons of a pod that counts as a start
// failure when it gave no lease in this process (event B).
var failureReasons = map[string]bool{"failed": true, "start_error": true, "not_ready": true}

// New makes a Manager. Call Run to start it.
func New(cfg Config) (*Manager, error) {
	if cfg.Client == nil || cfg.ConfirmClient == nil || cfg.Namespace == "" || cfg.Image == "" || cfg.Policies == nil {
		return nil, errors.New("kube: client, confirm client, namespace, image, and policies are necessary")
	}
	if err := cfg.Network.validate(cfg.Namespace); err != nil {
		return nil, err
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.StartTimeout <= 0 {
		cfg.StartTimeout = 10 * time.Minute
	}
	if cfg.ReapInterval <= 0 {
		cfg.ReapInterval = 30 * time.Second
	}
	if cfg.NoticeWait <= 0 {
		cfg.NoticeWait = 2 * time.Second
	}
	if cfg.Port == 0 {
		cfg.Port = terminalPort
	}
	if cfg.Dial == nil {
		cfg.Dial = dialCanary
	}
	if cfg.CanaryInterval <= 0 {
		cfg.CanaryInterval = time.Hour
	}
	if cfg.CanaryPoll <= 0 {
		cfg.CanaryPoll = time.Second
	}
	if cfg.CanaryPause <= 0 {
		cfg.CanaryPause = canaryPause
	}
	if cfg.CanaryRetry <= 0 {
		cfg.CanaryRetry = time.Minute
	}
	if cfg.ResetPodWait <= 0 {
		cfg.ResetPodWait = 30 * time.Second
	}
	if cfg.ResetVolumeWait <= 0 {
		cfg.ResetVolumeWait = 40 * time.Second
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	m := &Manager{
		cfg:           cfg,
		started:       cfg.Now(),
		sandboxes:     map[string]*state{},
		wake:          make(chan struct{}),
		badKeys:       map[string]badKey{},
		startFailures: map[string]startFailure{},
		fileObjects:   map[string]time.Time{},
		kick:          make(chan struct{}, 1),
		resetQueued:   map[string]bool{},
		resetWake:     make(chan struct{}, 1),
		resetActive:   map[string]context.CancelFunc{},
		resetFailures: map[string]resetFailure{},
		dueReported:   map[string]int{},
		holds:         map[string]*deleteRecord{},
		classes:       map[string]*classState{},
		canaryNow:     time.Now,
		canaryWait:    canaryStartTimeout,
		podWatch:      newPodWatch(),
		confirmLimit:  confirmLimit,
		canarySource:  sourceAddress,
	}
	if m.cfg.Verify == nil {
		m.cfg.Verify = verifyKey
	}
	m.factory = informers.NewSharedInformerFactoryWithOptions(podWatchClient{cfg.Client, m.podWatch}, 0,
		informers.WithNamespace(cfg.Namespace),
		informers.WithTweakListOptions(func(o *metav1.ListOptions) { o.LabelSelector = managedSelector }))
	m.informer = m.factory.Core().V1().Pods().Informer()
	if _, err := m.informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj any) { m.podChanged(obj, false) },
		UpdateFunc: func(old, obj any) {
			// After a gap in the watch, one event can replace a pod with
			// a new pod of the same name. No delete event comes for the
			// old pod.
			before, ok := old.(*corev1.Pod)
			if after, isPod := obj.(*corev1.Pod); ok && isPod && before.UID != after.UID {
				m.podChanged(old, true)
			}
			m.podChanged(obj, false)
			m.nodeChanged(obj)
		},
		DeleteFunc: func(obj any) { m.podChanged(obj, true) },
	}); err != nil {
		return nil, err
	}
	m.otherPolicies.Store(-1)
	m.volumes = m.factory.Core().V1().PersistentVolumeClaims().Informer()
	if _, err := m.volumes.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    func(obj any) { m.volumeChanged(obj) },
		UpdateFunc: func(_, obj any) { m.volumeChanged(obj) },
		DeleteFunc: func(obj any) { m.volumeChanged(obj) },
	}); err != nil {
		return nil, err
	}
	cfg.Metrics.SetSandboxCounts(m.counts)
	cfg.Metrics.SetVolumeCount(func() int { return len(m.volumes.GetStore().List()) })
	cfg.Metrics.SetScheduledResetsDue(func() int { return int(m.resetsDue.Load()) })
	cfg.Metrics.SetNetworkTestProven(m.provenClasses)
	cfg.Metrics.SetNetworkTestLastResult(m.lastResults)
	return m, nil
}

func (m *Manager) now() time.Time { return m.cfg.Now() }

// policiesSince returns the time from which the current policies apply: the
// start of warren, or the last change of the policy file.
func (m *Manager) policiesSince() time.Time {
	since := m.started
	if p, ok := m.cfg.Policies.(interface{ ChangedAt() time.Time }); ok {
		if t := p.ChangedAt(); t.After(since) {
			since = t
		}
	}
	return since
}

// Run starts the pod cache, the reaper, and the test of the network plugin.
// It returns when the context ends.
//
// No sandbox starts before the namespace refuses all connections that the
// policy of a sandbox does not permit, before the reaper examined the
// network policies of the namespace, and before the test of its runtime
// class showed that the cluster applies the policies: refer to readyFor and
// NotReadyReason. Run does not wait
// for these conditions. The reaper must operate in all conditions: the
// sandboxes from before a restart of warren need their idle stop and their
// network policies also while warren can start no sandbox, and only the
// reaper can make a resource quota free that stops the test pod.
func (m *Manager) Run(ctx context.Context) error {
	m.factory.Start(ctx.Done())
	// Before the template cache is complete, each user template looks
	// absent. Without this wait, the first run of the reaper would stop
	// their pods (docs/specs/06-writable-templates.md, section 7.6).
	if !cache.WaitForCacheSync(ctx.Done(), m.informer.HasSynced, m.volumes.HasSynced, m.cfg.Policies.Synced) {
		return errors.New("kube: the cache of the pods, the volumes, and the user templates did not start")
	}
	// The caches can need more time than the delete delay. The delay counts
	// from the first run of the reaper: that run writes the record with the
	// number of volumes, and an administrator needs the time after it. Only
	// the reaper and the workers read the field, and they start after this.
	m.started = m.now()
	go m.reportPodWatch(ctx)
	go m.confirmLeases(ctx)
	m.startResetWorkers(ctx)
	// One run of the reaper before the first test: it makes the network
	// policy of the namespace, and it examines the network policies of the
	// namespace and of the pods that exist.
	m.Reap(ctx)
	// The test has its own goroutine. One test can wait some minutes for its
	// pod, and the reaper must not wait for it. Drain ends the tests before
	// the end of ctx.
	testCtx, stopTests := context.WithCancel(ctx)
	defer stopTests()
	tests := make(chan struct{})
	m.mu.Lock()
	m.stopTests, m.tests = stopTests, tests
	if m.draining {
		stopTests()
	}
	m.mu.Unlock()
	go func() {
		defer close(tests)
		m.runEnforcementTests(testCtx)
	}()
	defer func() { <-tests }()

	ticker := time.NewTicker(m.cfg.ReapInterval)
	defer ticker.Stop()
	ready := false
	for {
		if !ready && m.Ready() {
			ready = true
			m.cfg.Logger.Info("sandbox backend ready", "namespace", m.cfg.Namespace,
				"sandboxes", len(m.informer.GetStore().List()), "volumes", len(m.volumes.GetStore().List()))
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			m.Reap(ctx)
		case <-m.kick:
			// A pod got a node that is not in the network policies.
			m.Reap(ctx)
		}
	}
}

// runEnforcementTests does the test of the network plugin for each runtime
// class in use again and again, until the context ends. A network plugin can
// stop or change while warren operates, and an administrator can correct a
// network plugin. The tests of the classes come one after the other: refer
// to enforcementStep.
func (m *Manager) runEnforcementTests(ctx context.Context) {
	for {
		wait := m.cfg.ReapInterval
		// The test needs the policy of the namespace. With no such policy,
		// the test is not possible. The reaper makes the policy.
		if m.networkReady.Load() {
			wait = m.enforcementStep(ctx)
		}
		if wait <= 0 {
			if ctx.Err() != nil {
				return
			}
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// nodeChanged asks for a run of the reaper when a pod has a node address
// that is not in the network policies of the sandboxes. Warren knows the
// node of a pod only after the start request, thus the policy of a new pod
// on a new node does not have the address of that node.
func (m *Manager) nodeChanged(obj any) {
	pod, ok := obj.(*corev1.Pod)
	if !ok || pod.DeletionTimestamp != nil {
		return
	}
	m.mu.Lock()
	known := true
	for _, cidr := range m.podHosts(pod) {
		known = known && m.hosts[cidr]
	}
	m.mu.Unlock()
	if !known {
		select {
		case m.kick <- struct{}{}:
		default:
		}
	}
}

// Synced reports whether the cache has the current state of the cluster,
// and the source of the policies is complete. Without it, warren cannot see
// the sandboxes, or it does not know the user templates.
func (m *Manager) Synced() bool {
	return m.informer.HasSynced() && m.volumes.HasSynced() && m.cfg.Policies.Synced()
}

// Ready reports whether a sandbox can start: the cache has the current state
// of the cluster, the sandbox namespace refuses the connections that no
// policy permits, and one runtime class or more has the proof that the
// cluster applies network policies (docs/specs/07-kata-microvm.md, section
// 5.2.6). A sandbox of a class with no proof does not start: refer to
// readyFor. The operations that only stop or delete need Synced only.
func (m *Manager) Ready() bool {
	ready, _ := m.Readiness()
	return ready
}

// readyFor reports whether a sandbox of a runtime class can start, or can
// get a lease: the prerequisites of Ready are true, and the class has the
// proof.
func (m *Manager) readyFor(class string) bool {
	return m.prerequisite() == "" && m.classProven(class)
}

// Readiness returns the readiness and the lines of the readiness report
// (docs/specs/07-kata-microvm.md, section 5.2.6). A line has no line feed.
//
//   - A condition that comes before the proof of a class is not true: false,
//     and the text of the first such condition.
//   - No class of the list has the proof: false, and one line for each class
//     of the list.
//   - One class or more has the proof: true, the line "ok", and one line for
//     each class that has no proof or whose last test had no result.
//
// The lines of the classes are in the order of classList.
func (m *Manager) Readiness() (ready bool, lines []string) {
	if reason := m.prerequisite(); reason != "" {
		return false, []string{strings.ReplaceAll(reason, "\n", " ")}
	}
	for _, class := range m.classList() {
		proven, line := m.classReport(class)
		ready = ready || proven
		if line != "" {
			lines = append(lines, line)
		}
	}
	if ready {
		return true, append([]string{"ok"}, lines...)
	}
	return false, lines
}

// NotReadyReason returns the cause for which no sandbox can start, or an
// empty text when warren is ready. The text has the lines of Readiness, with
// one line feed between two lines and none at the end.
func (m *Manager) NotReadyReason() string {
	ready, lines := m.Readiness()
	if ready {
		return ""
	}
	return strings.Join(lines, "\n")
}

// provenClasses returns the result of the test for each runtime class of
// the list: true for a class that has the proof. It is the function of the
// metric warren_network_test_proven.
func (m *Manager) provenClasses() map[string]bool {
	out := map[string]bool{}
	for _, class := range m.classList() {
		out[class] = m.classProven(class)
	}
	return out
}

// lastResults returns the time of the last test with a result for each
// runtime class of the list that had such a test. It is the function of the
// metric warren_network_test_last_result_timestamp_seconds.
func (m *Manager) lastResults() map[string]time.Time {
	out := map[string]time.Time{}
	list := m.classList()
	m.classMu.Lock()
	defer m.classMu.Unlock()
	for _, class := range list {
		if st := m.classes[class]; st != nil && !st.resultAt.IsZero() {
			out[class] = st.resultAt
		}
	}
	return out
}

// prerequisite returns the first condition that comes before the proof of a
// runtime class and is not true, or an empty text.
func (m *Manager) prerequisite() string {
	switch {
	case !m.informer.HasSynced() || !m.volumes.HasSynced():
		return "the cache of the pods and the volumes is not ready"
	case !m.cfg.Policies.Synced():
		return "the cache of the user templates is not ready"
	case !m.networkReady.Load():
		return withCause("the sandbox namespace has no network policy that refuses all connections", &m.policyProblem)
	case m.otherPolicies.Load() < 0:
		return "warren did not examine the network policies of the sandbox namespace"
	}
	return ""
}

// withCause adds the text of a problem to a condition, if there is one.
func withCause(condition string, problem *atomic.Value) string {
	if text, _ := problem.Load().(string); text != "" {
		return condition + ": " + text
	}
	return condition
}

// podChanged is the handler for each pod event.
func (m *Manager) podChanged(obj any, deleted bool) {
	if tomb, ok := obj.(cache.DeletedFinalStateUnknown); ok {
		obj = tomb.Obj
	}
	pod, ok := obj.(*corev1.Pod)
	if !ok {
		return
	}
	m.mu.Lock()
	if st := m.sandboxes[pod.Name]; st != nil {
		// The pod stops: a warren process decided it, or a person or
		// Kubernetes deletes it. Give the notice to the leases of this
		// process. A lease that has the notice already gets no second one.
		if _, decided := pod.Annotations[AnnotationStopReason]; decided || deleted || pod.DeletionTimestamp != nil {
			m.announceLocked(pod.Name, pod.UID, pod.Annotations[AnnotationStopReason])
		}
		m.announceLostLocked(pod.Name)
		if deleted {
			if st.deleting == pod.UID {
				st.deleting = ""
			}
			if st.keyUID == pod.UID {
				st.key, st.keyUID = "", ""
			}
			if st.verified == pod.UID {
				st.verified = ""
			}
			m.dropLocked(pod.Name)
		} else if pod.DeletionTimestamp == nil {
			st.creating = false
		}
	}
	m.wakeLocked()
	m.mu.Unlock()
}

// wakeLocked wakes all callers that wait for a pod or a volume. The caller
// must hold m.mu.
func (m *Manager) wakeLocked() {
	close(m.wake)
	m.wake = make(chan struct{})
}

// volumeChanged is the handler for each volume event.
func (m *Manager) volumeChanged(obj any) {
	if tomb, ok := obj.(cache.DeletedFinalStateUnknown); ok {
		obj = tomb.Obj
	}
	pvc, ok := obj.(*corev1.PersistentVolumeClaim)
	if !ok {
		return
	}
	m.mu.Lock()
	if st := m.sandboxes[pvc.Name]; st != nil {
		// The cache now counts the volume.
		st.volumePending = false
	}
	m.wakeLocked()
	m.mu.Unlock()
}

// volumeGone reports whether the volume of a pod is in deletion.
func (m *Manager) volumeGone(pod *corev1.Pod) bool {
	if !usesVolume(pod) {
		return false
	}
	v := m.volume(pod.Name)
	return v != nil && v.DeletionTimestamp != nil
}

// volume returns the volume of a sandbox from the cache.
func (m *Manager) volume(name string) *corev1.PersistentVolumeClaim {
	obj, ok, err := m.volumes.GetStore().GetByKey(m.cfg.Namespace + "/" + name)
	if err != nil || !ok {
		return nil
	}
	pvc, _ := obj.(*corev1.PersistentVolumeClaim)
	return pvc
}

func (m *Manager) waiter() <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.wake
}

// stateLocked returns the state of a sandbox. The caller must hold m.mu.
func (m *Manager) stateLocked(name string) *state {
	st := m.sandboxes[name]
	if st == nil {
		st = &state{}
		m.sandboxes[name] = st
	}
	return st
}

// dropLocked removes the state of a sandbox that has no pod, no lease, and
// no operation in progress. An answer that the pod is gone keeps the state for
// goneTime: the cache can show an older pod of the sandbox in that time (refer
// to cacheBehind). The caller must hold m.mu.
func (m *Manager) dropLocked(name string) {
	st := m.sandboxes[name]
	if st != nil && len(st.leases) == 0 && !st.starting && !st.creating && st.deleting == "" &&
		!st.resetting && !st.volumeBusy && m.pod(name) == nil &&
		(st.answer == nil || !st.answer.gone() || m.now().Sub(st.answer.started) > goneTime) {
		delete(m.sandboxes, name)
	}
}

func (m *Manager) pod(name string) *corev1.Pod {
	obj, ok, err := m.informer.GetStore().GetByKey(m.cfg.Namespace + "/" + name)
	if err != nil || !ok {
		return nil
	}
	pod, _ := obj.(*corev1.Pod)
	return pod
}

func podReady(pod *corev1.Pod) bool {
	if pod.Status.Phase != corev1.PodRunning || pod.Status.PodIP == "" || pod.DeletionTimestamp != nil {
		return false
	}
	for _, c := range pod.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

// podAddresses returns all addresses of a pod.
func podAddresses(pod *corev1.Pod) []string {
	ips := []string{pod.Status.PodIP}
	for _, p := range pod.Status.PodIPs {
		if p.IP != pod.Status.PodIP {
			ips = append(ips, p.IP)
		}
	}
	return ips
}

func podTerminal(pod *corev1.Pod) bool {
	return pod.Status.Phase == corev1.PodFailed || pod.Status.Phase == corev1.PodSucceeded
}

// pollInterval is the maximum time between two looks at a sandbox while a
// caller waits. The pod events usually wake the caller before that time.
const pollInterval = time.Second

// newVolumePause is the time between two attempts to delete the new volume of
// a start that failed, when the volume changed at the same time.
const newVolumePause = 100 * time.Millisecond

// Acquire gives a lease on a sandbox. It starts the sandbox if it does not
// exist, and waits until it is ready or until the context ends. When the
// context ends first, the start continues, and a subsequent call can
// succeed.
//
// Acquire returns ErrNotReady while warren is not ready for the runtime
// class of the sandbox, also to a caller that waits at that time. A lease
// that a caller has stays.
func (m *Manager) Acquire(ctx context.Context, req backend.Request) (backend.Lease, error) {
	name := req.Ref.Name()
	for {
		wake := m.waiter()
		// Without the pod cache, warren cannot see or count the sandboxes.
		// Warren can also become not ready while the caller waits. Thus each
		// step examines the readiness, not only the first one.
		if !m.requestReady(name, req.Ref.TemplateID) {
			return nil, backend.ErrNotReady
		}
		l, err := m.tryAcquire(ctx, name, req)
		if errors.Is(err, errStopFailed) {
			// A nil channel never wakes the wait.
			wake, err = nil, nil
		}
		if err != nil {
			return nil, err
		}
		if l != nil {
			return l, nil
		}
		timer := time.NewTimer(pollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return nil, backend.ErrNotReady
			}
			return nil, ctx.Err()
		case <-wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// requestReady reports whether a step of Acquire can continue
// (docs/specs/07-kata-microvm.md, section 5.2.5). The runtime class is the
// class of the pod of the sandbox, when the cache has a pod that is not in
// deletion and did not stop. If not, it is the class of the policy. A
// sandbox that operates with the class of a previous policy file thus
// continues while the class of its pod has the proof. If the policy is not
// in the source, the check is Ready, as before the runtime classes: if
// warren is ready, start then returns its error.
func (m *Manager) requestReady(name, templateID string) bool {
	if pod := m.pod(name); pod != nil && pod.DeletionTimestamp == nil && !podTerminal(pod) {
		return m.readyFor(podClass(pod))
	}
	if pol, ok := m.cfg.Policies.Get(templateID); ok {
		return m.readyFor(pol.RuntimeClassName)
	}
	return m.Ready()
}

// tryAcquire does one step. It returns a lease, or nil if the caller must
// wait. It returns errStopFailed if the caller must wait with no wake.
func (m *Manager) tryAcquire(ctx context.Context, name string, req backend.Request) (backend.Lease, error) {
	pod := m.pod(name)
	m.mu.Lock()
	// Read the state, but do not make it. A request that the limit
	// refuses must not leave a record.
	st := m.sandboxes[name]
	deleting := pod != nil && st != nil && st.deleting == pod.UID
	resetting := st != nil && st.resetting
	bad := m.badKeys[name]
	failure := m.startFailures[name]
	m.mu.Unlock()

	switch {
	case resetting:
		// A reset deletes the pod and the volume. Wait for its end.
		return nil, nil
	case pod == nil:
		if bad.count > 0 && m.now().Sub(bad.last) < backoff(bad.count) {
			// A sandbox that refuses its key again and again must not
			// make warren start and delete pods with no end.
			return nil, fmt.Errorf("the sandbox refused its key %d times; warren waits before the next start", bad.count)
		}
		if m.startWait(failure) {
			// The pods of the sandbox did not start. Warren makes no pod
			// in the wait (docs/specs/07-kata-microvm.md, section 5.3).
			return nil, backend.ErrStartFailed
		}
		if err := m.start(ctx, req, false); !errors.Is(err, errWait) {
			return nil, err
		}
		return nil, nil
	case pod.Labels[LabelManagedBy] != ManagedByValue:
		// The cache has only the pods of warren. This check is a second
		// protection.
		return nil, fmt.Errorf("a pod with the name %s exists, and warren did not make it", name)
	case templateMade(pod.Labels) != req.Ref.UserTemplate:
		// This case comes before each case that uses or stops the pod.
		return nil, m.otherPod(ctx, pod, req.Ref)
	case pod.DeletionTimestamp != nil || deleting || stopDecided(pod):
		// A pod that a warren process decided to stop gets no new lease.
		// The caller waits, as for a pod in deletion.
		return nil, nil
	case usesVolume(pod) && m.onFileVolume(req.Ref):
		// A file policy took the volume in the middle of the start of this
		// pod, and the start could not delete the pod (refer to
		// volumeStaysWithTemplate).
		if m.deletePod(ctx, pod, "no_policy", false) != nil {
			return nil, errStopFailed
		}
		return nil, m.refuseFileObject(req.Ref, backend.ErrStartFailed)
	case podTerminal(pod):
		if m.deletePod(ctx, pod, "failed", false) != nil {
			return nil, errStopFailed
		}
		return nil, nil
	case !podReady(pod):
		return nil, nil
	case m.volumeGone(pod):
		// The files of this pod go away with its volume. The reaper deletes
		// the pod, and the next start makes a new volume.
		return nil, nil
	}
	// The cache can be older than the cluster, and the address of the pod can
	// belong to a different sandbox now. From here, pod is the newest state
	// that warren can get. Nothing goes to the address before this line. A pod
	// that the API server does not confirm gives no lease, unless the API
	// server does not answer (refer to currentPod). Warren deletes nothing
	// because of that: the pod watch gives the correct state later.
	if pod = m.currentPod(ctx, name, pod.UID); pod == nil {
		m.cfg.Logger.Debug("sandbox not usable at this time", "sandbox", name, "error", errPodChanged.Error())
		return nil, nil
	}
	// The "internet" mode permits public addresses. If the pods of the
	// cluster have public addresses, a sandbox could connect to them. On a
	// cluster with IPv4 and IPv6, a pod has one address of each family, and
	// only the second one can be public.
	for _, ip := range podAddresses(pod) {
		addr, err := netip.ParseAddr(ip)
		if err != nil || m.cfg.Network.Blocked(addr) {
			continue
		}
		_ = m.deletePod(ctx, pod, "public_address", false)
		m.cfg.Logger.Error("a sandbox has an address that the internet mode does not refuse. Warren stopped it. "+
			"Add the pod network of the cluster to the blocked networks of the configuration (--egress-blocked-cidrs).",
			"sandbox", name, "address", addr.String())
		return nil, fmt.Errorf("the pod network of the cluster has the public address %s", addr)
	}
	// The start request made the network policy before Kubernetes selected
	// a node for the pod.
	if err := m.blockNode(ctx, pod); err != nil {
		m.cfg.Logger.Debug("sandbox not usable at this time: its network policy does not have the address of its node",
			"sandbox", name, "error", err.Error())
		return nil, nil
	}

	target, err := m.target(ctx, pod)
	if errors.Is(err, errBadKey) {
		// A different process made the pod, or the key changed. The pod
		// has no use for warren.
		m.mu.Lock()
		bad := m.badKeys[name]
		if bad.uid != pod.UID {
			bad.count++
			bad.last = m.now()
			bad.uid = pod.UID
			m.badKeys[name] = bad
		}
		m.mu.Unlock()
		stopErr := m.deletePod(ctx, pod, "bad_key", false)
		if bad.count >= maxBadKeys {
			m.cfg.Logger.Warn("a sandbox refuses its key again. Examine the image of the sandbox.",
				"sandbox", name, "count", bad.count)
			return nil, fmt.Errorf("the sandbox refused its key %d times", bad.count)
		}
		if stopErr != nil {
			return nil, errStopFailed
		}
		return nil, nil
	}
	if err != nil {
		m.cfg.Logger.Debug("sandbox not usable at this time", "sandbox", name, "error", err.Error())
		if ctx.Err() != nil || errors.Is(err, errPodChanged) {
			// The request ended in the middle of the check, or the pod
			// changed. That shows nothing about the sandbox.
			return nil, nil
		}
		if errors.Is(err, errSecretRead) {
			// The cause is the Kubernetes API, and not the pod. A new pod
			// would not help, and the files of the pod could be lost.
			m.mu.Lock()
			st := m.stateLocked(name)
			now := m.now()
			warn := now.Sub(st.secretWarned) >= secretWarnInterval
			if warn {
				st.secretWarned = now
			}
			m.mu.Unlock()
			if warn {
				m.cfg.Logger.Warn("warren cannot read the Secret with the key of a sandbox. The sandbox continues, but its requests must wait. "+
					"Examine the Role of warren and the Kubernetes API.", "sandbox", name, "error", err.Error())
			}
			return nil, nil
		}
		// The pod is ready for Kubernetes, but warren cannot use it. The
		// usual cause is a network policy that does not permit warren. Such
		// a pod would stay with no end.
		m.mu.Lock()
		st := m.stateLocked(name)
		now := m.now()
		// The time counts for failures in sequence only. After a long time
		// with no attempt, warren does not know that the pod was not usable
		// in that time: one failure then starts a new sequence.
		if st.unreachable != pod.UID || now.Sub(st.unreachableLast) > unreachableLimit {
			st.unreachable, st.unreachableSince = pod.UID, now
		}
		st.unreachableLast = now
		tooLong := now.Sub(st.unreachableSince) > unreachableLimit
		m.mu.Unlock()
		if tooLong {
			m.cfg.Logger.Error("warren cannot connect to a sandbox that is ready. Warren stops it. Examine the network policies: "+
				"the pod labels in the configuration of warren must be the labels of the warren pods.",
				"sandbox", name, "error", err.Error())
			_ = m.deletePod(ctx, pod, "unreachable", false)
			return nil, fmt.Errorf("warren cannot connect to the sandbox: %w", err)
		}
		return nil, nil
	}

	// The key check and the write of the node address took time. Warren can
	// be not ready now. A caller that waited must get no lease then, as a new
	// caller gets none. The lease needs the proof of the class of the pod.
	if !m.readyFor(podClass(pod)) {
		return nil, backend.ErrNotReady
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st = m.stateLocked(name)
	// The pod can be in deletion, a different pod, or at a different address
	// since the first look. A stop of the pod sets the delete mark in a hold
	// of m.mu, and then gives the notice to the leases in the set. A new state
	// of the pod also gives the notice in a hold of m.mu. This hold examines
	// the mark and the state, and it adds the lease. Thus no lease can miss
	// the notice.
	if cur := usablePod(m.knownPodLocked(name, pod.UID), pod.UID); cur == nil || cur.Status.PodIP != pod.Status.PodIP ||
		st.deleting == pod.UID || st.resetting {
		return nil, nil
	}
	l := &lease{
		m: m, name: name, target: target, uid: pod.UID,
		done: make(chan struct{}), notified: make(chan struct{}),
	}
	if st.leases == nil {
		st.leases = map[*lease]struct{}{}
	}
	st.leases[l] = struct{}{}
	// The pod started: its stop is not a start failure, and the count of
	// the sandbox starts again.
	st.leased = pod.UID
	delete(m.startFailures, name)
	st.lastActivity = m.now()
	if st.coldStart {
		st.coldStart = false
		m.cfg.Metrics.ColdStart(m.now().Sub(st.createStart))
	}
	return l, nil
}

// stopDecided reports whether a warren process decided to stop a pod: the
// pod has the annotation of the stop reason.
func stopDecided(pod *corev1.Pod) bool {
	_, ok := pod.Annotations[AnnotationStopReason]
	return ok
}

type lease struct {
	m      *Manager
	name   string
	target backend.Target
	once   sync.Once
	// uid is the UID of the pod of the lease. A stop of a different pod
	// with the same name gives no notice to the lease.
	uid types.UID
	// done closes when warren decides to stop the pod, when the pod stops,
	// or when the pod has a new address. cause is the text for the client,
	// and announced is true after done closed. The caller must hold m.mu for
	// cause and announced.
	done      chan struct{}
	cause     string
	announced bool
	// notified closes when the holder calls Notified or Release.
	notified   chan struct{}
	notifyOnce sync.Once
}

func (l *lease) Target() backend.Target { return l.target }

func (l *lease) Done() <-chan struct{} { return l.done }

func (l *lease) Cause() string {
	l.m.mu.Lock()
	defer l.m.mu.Unlock()
	return l.cause
}

func (l *lease) Notified() {
	l.notifyOnce.Do(func() { close(l.notified) })
}

func (l *lease) Release() {
	// A holder that ends has no client to tell.
	l.Notified()
	l.once.Do(func() {
		l.m.mu.Lock()
		defer l.m.mu.Unlock()
		st := l.m.sandboxes[l.name]
		if st == nil {
			return
		}
		delete(st.leases, l)
		st.lastActivity = l.m.now()
		l.m.dropLocked(l.name)
	})
}

// announceLocked gives the notice of a stop to the leases of a sandbox on
// the pod with this UID. It sets the text of the cause, and then it closes
// Done of each lease that did not get the notice before. It returns these
// leases. The caller must hold m.mu.
func (m *Manager) announceLocked(name string, uid types.UID, reason string) []*lease {
	st := m.sandboxes[name]
	if st == nil {
		return nil
	}
	var out []*lease
	for l := range st.leases {
		if l.uid == uid && l.announceLocked(reason) {
			out = append(out, l)
		}
	}
	return out
}

// announceLocked gives the notice of a stop to one lease. It returns false if
// the lease got the notice before. The caller must hold m.mu.
func (l *lease) announceLocked(reason string) bool {
	if l.announced {
		return false
	}
	// The mark makes sure that Done closes one time only. A second close of a
	// channel stops the process.
	l.cause = causeText(reason)
	l.announced = true
	close(l.done)
	return true
}

// Texts for the client at a stop that warren decides. Each text has a
// maximum of 123 bytes, the limit of a WebSocket close message. No text has
// data of a user or the name of a Kubernetes object.
const (
	causeMaxLifetime    = "The terminal restarts: maximum lifetime"
	causeScheduledReset = "The terminal restarts: scheduled reset"
	causeAPI            = "The terminal stops: a management operation"
	causeAPIRestart     = "The terminal restarts: a management operation"
	causeTemplate       = "The terminal stops: a person deleted it"
	causeConfiguration  = "The terminal stops: its configuration changed"
	causeDefault        = "The terminal stops"
)

// causeText returns the text for the client for the reason of a stop. Each
// reason that has no text of its own gets the default text, also a reason
// that warren does not know and the empty reason.
func causeText(reason string) string {
	switch reason {
	case "max_lifetime":
		return causeMaxLifetime
	case "scheduled_reset":
		return causeScheduledReset
	case "api":
		return causeAPI
	case "api_restart":
		return causeAPIRestart
	case "template_deleted":
		return causeTemplate
	case "no_policy", "network_changed":
		return causeConfiguration
	}
	return causeDefault
}

// stopReasons are the reasons of a stop that warren knows.
var stopReasons = map[string]bool{
	"max_lifetime": true, "scheduled_reset": true, "api": true, "api_restart": true, "template_deleted": true,
	"no_policy": true, "network_changed": true, "volume_gone": true, "public_address": true, "failed": true,
	"start_error": true, "not_ready": true, "bad_key": true, "unreachable": true, "no_network_policy": true,
	"idle": true, "other": true,
}

// knownReason returns the reason of a stop annotation, or "other" for a
// value that warren does not know. A different version of warren, or a
// person, can write a value. The value then does not get into the metrics
// and the log.
func knownReason(value string) string {
	if stopReasons[value] {
		return value
	}
	return "other"
}

// createStale is the time after which warren does not wait for the pod of
// a start request to show in the cache.
const createStale = 20 * time.Second

// start sends the start request for a sandbox, if no start is in progress.
// It waits for the result until ctx ends. The start request continues after
// that time.
//
// With exempt, the limit for each user does not apply. A manager who starts
// the sandbox of a chat or a model uses it for other users.
//
// A blocked template starts no sandbox: start then returns an error that
// wraps backend.ErrTemplateRules, and makes no state record and no object.
func (m *Manager) start(ctx context.Context, req backend.Request, exempt bool) error {
	name := req.Ref.Name()
	owner := ownerDigest(req.UserID)
	pol, err := m.requestPolicy(req.Ref)
	if err != nil {
		m.countRefusal(err)
		return err
	}
	// A caller can wait before this call, for example for the end of the
	// previous pod. Warren can become not ready in that time. A new pod
	// needs the proof of the runtime class of the policy.
	if !m.readyFor(pol.RuntimeClassName) {
		return backend.ErrNotReady
	}
	// This check comes before the limits: the user cannot correct the cause
	// with the end of a different sandbox. ensureVolume examines the volume
	// of the API server.
	if err := m.refuseFileVolume(req.Ref); err != nil {
		return err
	}

	m.mu.Lock()
	st := m.stateLocked(name)
	if st.starting || (st.creating && m.now().Sub(st.createStart) < createStale) {
		m.mu.Unlock()
		return nil
	}
	// The pods of the sandbox did not start. Warren makes no pod in the wait
	// (docs/specs/07-kata-microvm.md, section 5.3). The start goroutine adds
	// a refused create request to the count in the same hold of m.mu in
	// which it ends the start. Thus this check sees each failure of a start
	// that ended, and the limit of 2 attempts with no wait holds. The checks
	// of the callers are only a short cut.
	if m.startWait(m.startFailures[name]) {
		m.dropLocked(name)
		m.mu.Unlock()
		return backend.ErrStartFailed
	}
	// A network policy of a different owner can permit what the policies of
	// warren refuse.
	if err := m.foreignPolicies(); err != nil {
		m.dropLocked(name)
		m.mu.Unlock()
		return err
	}
	// A reset or the reaper works on the volume. The caller must wait.
	if st.resetting || st.volumeBusy {
		m.mu.Unlock()
		return errWait
	}
	// The volume is in deletion. The event of its end wakes the caller.
	old := m.volume(name)
	if pol.Persistent() && old != nil && old.DeletionTimestamp != nil {
		m.dropLocked(name)
		m.mu.Unlock()
		return errWait
	}
	// The caller read the cache before this lock. If the pod came into the
	// cache after that, the caller must wait for it. Without this check,
	// the pod of this sandbox counts for the limit of its own start.
	if pod := m.pod(name); pod != nil && pod.DeletionTimestamp == nil && !podTerminal(pod) {
		m.dropLocked(name)
		m.mu.Unlock()
		return nil
	}
	ownerCount, total := m.countLocked(owner)
	userLimit := !exempt && m.cfg.MaxPerUser > 0 && ownerCount >= m.cfg.MaxPerUser
	if userLimit || (m.cfg.MaxTotal > 0 && total >= m.cfg.MaxTotal) {
		m.dropLocked(name)
		m.mu.Unlock()
		m.cfg.Metrics.Create("limit")
		m.cfg.Logger.Warn("sandbox limit", "log", "audit", "user", req.UserID, "sandbox", name,
			"user_sandboxes", ownerCount, "total_sandboxes", total)
		if userLimit {
			return backend.ErrLimit
		}
		return backend.ErrCapacity
	}
	newVolume := pol.Persistent() && old == nil
	if newVolume {
		ownerVolumes, volumes := m.volumeCountLocked(owner)
		// The limit for each user is for the scopes in which one user can
		// have very many sandboxes. A person who manages the template is
		// exempt, as for the pod limit. The total limit has no exemption.
		userLimit := !exempt && unbounded(req.Ref.Kind, pol.UserTemplate) && m.cfg.MaxVolumesPerUser > 0 && ownerVolumes >= m.cfg.MaxVolumesPerUser
		if userLimit || (m.cfg.MaxVolumes > 0 && volumes >= m.cfg.MaxVolumes) {
			m.dropLocked(name)
			m.mu.Unlock()
			m.cfg.Metrics.Create("volume_limit")
			m.cfg.Logger.Warn("volume limit", "log", "audit", "user", req.UserID, "sandbox", name,
				"user_volumes", ownerVolumes, "total_volumes", volumes)
			if userLimit {
				return backend.ErrVolumeLimit
			}
			return backend.ErrCapacity
		}
	}
	st.volumePending = newVolume
	st.volumeCounts = unbounded(req.Ref.Kind, pol.UserTemplate)
	st.template, st.userTemplate = req.Ref.TemplateID, pol.UserTemplate
	st.starting = true
	st.creating = true
	st.createStart = m.now()
	st.owner = owner
	st.coldStart = true
	m.mu.Unlock()

	done := make(chan error, 1)
	go func() {
		// Do not use the context of the request. If the client goes away
		// in the middle of the start, the objects must be complete.
		c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		created, err := m.createObjects(c, name, req, pol)
		m.mu.Lock()
		st.starting = false
		if err != nil || !created {
			st.creating = false
			st.coldStart = false
			// The start can have made the volume. The cache then counts it
			// in a short time.
			st.volumePending = false
			m.dropLocked(name)
		}
		// Event A of docs/specs/07-kata-microvm.md, section 5.3: the count
		// changes in the same hold of m.mu that ends the start. A caller
		// that sees the end of the start thus also sees the count. The log
		// record comes after the unlock.
		refused := 0
		if errors.Is(err, errPodRefused) {
			refused = m.countStartFailureLocked(name)
		}
		m.mu.Unlock()
		switch {
		case errors.Is(err, errWait):
			// The volume changed after the read of this start, or it is in
			// deletion. This is not a failure. The caller tries again.
			done <- err
			return
		case errors.Is(err, backend.ErrTemplateRules):
			// The second read of the policy in createObjects refused
			// the start.
			m.cfg.Metrics.Create("rules")
			done <- err
			return
		case errors.Is(err, backend.ErrStartFailed):
			// The volume is of a file policy, and the start is of a user
			// template. refuseFileObject wrote the log record.
			m.cfg.Metrics.Create("error")
			done <- err
			return
		case err != nil:
			m.cfg.Metrics.Create("error")
			m.cfg.Logger.Warn("cannot start a sandbox", "sandbox", name, "error", err.Error())
			if refused > 0 {
				// Event A. The pod has no node.
				m.logStartFailure(name, req.Ref.TemplateID, pol.RuntimeClassName, "", "refused", refused, "error", clipText(err.Error()))
			}
			done <- fmt.Errorf("start sandbox: %w", err)
			return
		case created:
			m.cfg.Metrics.Create("ok")
		}
		done <- nil
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return nil
	}
}

// foreignPolicies returns the error of a start while the sandbox namespace
// has network policies that warren did not make, or while warren did not
// examine them.
func (m *Manager) foreignPolicies() error {
	n := m.otherPolicies.Load()
	switch {
	case n < 0:
		return errors.New("warren cannot examine the network policies of the sandbox namespace")
	case n > 0:
		return fmt.Errorf("the sandbox namespace has %d network policies that warren did not make", n)
	}
	return nil
}

// countLocked counts the sandboxes of one owner and all sandboxes. It
// includes the start requests that the cache does not show at this time.
func (m *Manager) countLocked(owner string) (ownerCount, total int) {
	seen := map[string]bool{}
	for _, obj := range m.informer.GetStore().List() {
		pod := obj.(*corev1.Pod)
		if pod.DeletionTimestamp != nil || podTerminal(pod) {
			continue
		}
		seen[pod.Name] = true
		total++
		if pod.Labels[LabelOwner] == owner {
			ownerCount++
		}
	}
	for name, st := range m.sandboxes {
		if st.creating && !seen[name] {
			total++
			if st.owner == owner {
				ownerCount++
			}
		}
	}
	return ownerCount, total
}

// refusal returns the error of a start for the result of a lookup of the
// policy, or nil for a usable template
// (docs/specs/06-writable-templates.md, sections 7.3 and 7.5). A blocked
// template gives an error that wraps backend.ErrTemplateRules. A held
// template and a template cache that is not complete give
// backend.ErrNotReady: the condition can end with no action of the user. A
// template in deletion has no policy.
func refusal(id string, pol policy.Policy, status policy.Status) error {
	switch status {
	case policy.StatusUsable:
		return nil
	case policy.StatusBlocked:
		return &backend.RulesError{Violation: pol.Blocked}
	case policy.StatusHeld, policy.StatusUnknown:
		return backend.ErrNotReady
	}
	return fmt.Errorf("no policy has the ID %q", id)
}

// countRefusal counts a start that the template rules refuse, in the
// metric of the start requests. The function that returns the error first
// calls it, thus each refused start counts one time.
func (m *Manager) countRefusal(err error) {
	if errors.Is(err, backend.ErrTemplateRules) {
		m.cfg.Metrics.Create("rules")
	}
}

// operationRefusal examines a start or a restart operation of the
// management API before it examines or stops a pod. It reads the policy
// with Lookup. It returns backend.ErrNotReady when warren is not ready for
// the runtime class of that policy (docs/specs/07-kata-microvm.md, section
// 5.2.5). For a template ID with no policy, the check is Ready, as before
// the runtime classes. It also returns backend.ErrNotReady when the source
// of the policy changed (refer to requestPolicy). Then it returns the error
// of a start for a blocked template, and counts the refusal: a pod that
// operates continues, and no start is possible.
func (m *Manager) operationRefusal(ref scope.Ref) error {
	id := ref.TemplateID
	pol, status := m.cfg.Policies.Lookup(id)
	if sourceChanged(ref, pol, status) {
		return backend.ErrNotReady
	}
	switch status {
	case policy.StatusUsable, policy.StatusBlocked, policy.StatusHeld:
		if !m.readyFor(pol.RuntimeClassName) {
			return backend.ErrNotReady
		}
	default:
		if !m.Ready() {
			return backend.ErrNotReady
		}
	}
	if status == policy.StatusBlocked {
		err := refusal(id, pol, status)
		m.countRefusal(err)
		return err
	}
	return nil
}

// unbounded reports whether one user can have very many volumes of a scope:
// a user makes a new chat at each time, and Open WebUI does not examine each
// model ID (docs/protocol.md, section 6). Each scope of a user template is
// such a scope: one person can make very many user templates
// (docs/specs/06-writable-templates.md, section 7.4). userTemplate is the
// field UserTemplate of the policy.
func unbounded(kind scope.Kind, userTemplate bool) bool {
	return userTemplate || kind == scope.KindChat || kind == scope.KindModel
}

// orphan reports whether an object has no policy at this time: its policy
// is not in the file, or the policy has a different scope. A sandbox name
// includes the scope, thus no request can get to such an object. pol and
// status are the result of podPolicy or volumePolicy for the object.
//
// An object of a held template, of a template in deletion, or of a template
// that the template cache does not know at this time is not an orphan: its
// policy can come back with no change of the object
// (docs/specs/06-writable-templates.md, section 7.3).
func orphan(pol policy.Policy, status policy.Status, labels map[string]string) bool {
	switch status {
	case policy.StatusUsable, policy.StatusBlocked:
		return string(pol.Scope) != labels[LabelScope]
	case policy.StatusAbsent:
		return true
	}
	return false
}

// orphanPod is orphan for a pod.
func (m *Manager) orphanPod(labels map[string]string) bool {
	pol, status := m.podPolicy(labels)
	return orphan(pol, status, labels)
}

// orphanVolume is orphan for a volume.
func (m *Manager) orphanVolume(labels map[string]string) bool {
	pol, status := m.volumePolicy(labels)
	return orphan(pol, status, labels)
}

// countsForOwner reports whether a volume with these labels counts for the
// volume limit of its owner. The volume must have a usable or a blocked
// policy with its scope, and the scope must be unbounded. A volume of a held
// template or of a template in deletion counts only for the total.
func (m *Manager) countsForOwner(labels map[string]string) bool {
	pol, status := m.volumePolicy(labels)
	if status != policy.StatusUsable && status != policy.StatusBlocked {
		return false
	}
	return string(pol.Scope) == labels[LabelScope] && unbounded(pol.Scope, pol.UserTemplate)
}

// volumeCountLocked counts the volumes of one owner that count for the
// volume limit of a user (refer to unbounded), and all volumes. A volume
// with no policy counts only for the total: its user cannot use it and
// cannot give it back. It includes the start requests whose volume the
// cache does not show at this time.
func (m *Manager) volumeCountLocked(owner string) (ownerCount, total int) {
	seen, live := map[string]bool{}, map[string]bool{}
	for _, obj := range m.volumes.GetStore().List() {
		pvc := obj.(*corev1.PersistentVolumeClaim)
		seen[pvc.Name] = true
		if pvc.DeletionTimestamp != nil {
			continue
		}
		live[pvc.Name] = true
		total++
		if pvc.Labels[LabelOwner] == owner && m.countsForOwner(pvc.Labels) {
			ownerCount++
		}
	}
	for name, st := range m.sandboxes {
		// A reset replaces the volume of this sandbox. The old volume is in
		// deletion or gone, and the cache does not show the new volume.
		if st.kept != nil && !live[name] {
			total++
			if st.kept[LabelOwner] == owner && m.countsForOwner(st.kept) {
				ownerCount++
			}
		}
		if st.volumePending && !seen[name] {
			total++
			if st.owner == owner && st.volumeCounts {
				ownerCount++
			}
		}
	}
	return ownerCount, total
}

// ensureVolume makes the volume of a sandbox, if it does not exist. It
// reports false if the volume is in deletion. The caller must then try
// again later. If it made the volume, it returns the UID of the volume. For
// a start of a user template, a volume of a file policy gives
// backend.ErrStartFailed.
func (m *Manager) ensureVolume(ctx context.Context, name string, req backend.Request, pol policy.Policy) (bool, types.UID, error) {
	pvcs := m.cfg.Client.CoreV1().PersistentVolumeClaims(m.cfg.Namespace)
	// Read the volume from the API server. The cache can be late, and a
	// sandbox must not start on a volume that the reaper marked as unused.
	cur, err := pvcs.Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		var made *corev1.PersistentVolumeClaim
		made, err = pvcs.Create(ctx, m.buildVolume(name, req, pol), metav1.CreateOptions{})
		if err == nil {
			// All requests share this quantity, and String writes to it.
			size := pol.Storage.Size.DeepCopy()
			m.cfg.Logger.Info("volume created", "log", "audit", "user", req.UserID, "template", req.Ref.TemplateID,
				"context", req.Ref.ContextID(), "sandbox", name, "size", size.String())
			return true, made.UID, nil
		}
		if !apierrors.IsAlreadyExists(err) {
			return false, "", fmt.Errorf("make the volume: %w", err)
		}
		cur, err = pvcs.Get(ctx, name, metav1.GetOptions{})
	}
	if err != nil {
		return false, "", fmt.Errorf("read the volume: %w", err)
	}
	if cur.Labels[LabelManagedBy] != ManagedByValue {
		return false, "", fmt.Errorf("a volume with the name %s exists, and warren did not make it", name)
	}
	if cur.DeletionTimestamp != nil {
		return false, "", nil
	}
	// This check comes before each write to the volume.
	if mustRefuse(req.Ref, cur.Labels) {
		return false, "", m.refuseFileObject(req.Ref, backend.ErrStartFailed)
	}
	if cur.Spec.VolumeName == "" && !volumeMatches(cur, pol) {
		// The volume never got storage, thus it has no data, and Kubernetes
		// does not let a claim change its class. Without this delete, a
		// corrected policy does not repair a sandbox whose first volume
		// could not bind. The conditions keep a volume that got storage, or
		// that a different process replaced, after the read.
		err := pvcs.Delete(ctx, name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{
			UID: &cur.UID, ResourceVersion: &cur.ResourceVersion,
		}})
		if err != nil && !apierrors.IsNotFound(err) && !apierrors.IsConflict(err) {
			return false, "", fmt.Errorf("delete the volume that never got storage: %w", err)
		}
		if err == nil {
			m.cfg.Metrics.VolumeDelete("unbound")
			m.cfg.Logger.Info("volume deleted", "log", "audit", "sandbox", name, "reason", "unbound",
				"template", cur.Labels[LabelTemplate], "context", cur.Annotations[AnnotationContext])
			return m.replaceVolume(ctx, name, req, pol, cur)
		}
		// The caller tries again and makes the volume of the current policy.
		return false, "", nil
	}
	if _, marked := cur.Annotations[AnnotationUnusedSince]; marked {
		// The volume is in use again. The resource version makes the change
		// conditional: it fails if a different process changed or deleted
		// the volume after the read. The caller then tries again.
		patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{
			"resourceVersion": cur.ResourceVersion,
			"annotations":     map[string]any{AnnotationUnusedSince: nil},
		}})
		patched, err := pvcs.Patch(ctx, name, types.MergePatchType, patch, metav1.PatchOptions{})
		if apierrors.IsNotFound(err) || apierrors.IsConflict(err) {
			return false, "", nil
		}
		if err != nil {
			return false, "", fmt.Errorf("mark the volume as used: %w", err)
		}
		if patched.DeletionTimestamp != nil {
			return false, "", nil
		}
	}
	return true, "", nil
}

// replaceVolume makes the volume of the current policy in place of a volume
// that never got storage, after the delete request for that volume. The new
// volume stays on the account of the same user: the old volume can be the
// record of a sandbox after a reset. The function returns no UID, thus a
// start that fails does not remove the new volume.
func (m *Manager) replaceVolume(ctx context.Context, name string, req backend.Request, pol policy.Policy, old *corev1.PersistentVolumeClaim) (bool, types.UID, error) {
	pvcs := m.cfg.Client.CoreV1().PersistentVolumeClaims(m.cfg.Namespace)
	req.UserID = old.Annotations[AnnotationCreatedBy]
	for {
		wake := m.waiter()
		_, err := pvcs.Create(ctx, m.buildVolume(name, req, pol), metav1.CreateOptions{})
		if err == nil {
			size := pol.Storage.Size.DeepCopy()
			m.cfg.Logger.Info("volume created", "log", "audit", "user", req.UserID, "template", req.Ref.TemplateID,
				"context", req.Ref.ContextID(), "sandbox", name, "size", size.String(), "reason", "unbound")
			return true, "", nil
		}
		if !apierrors.IsAlreadyExists(err) {
			return false, "", fmt.Errorf("make the volume: %w", err)
		}
		// The old volume has the name until Kubernetes removes it.
		if cur, err := pvcs.Get(ctx, name, metav1.GetOptions{}); err == nil && cur.UID != old.UID {
			// A different process made a volume. The caller tries again.
			return false, "", nil
		}
		timer := time.NewTimer(pollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false, "", nil
		case <-wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// volumeMatches reports whether a volume has the storage class and the size
// of a policy. A policy with no class uses the default class of the cluster,
// and Kubernetes writes that class to the volume. Thus a policy with no class
// matches each class.
func volumeMatches(pvc *corev1.PersistentVolumeClaim, pol policy.Policy) bool {
	if want := pol.Storage.StorageClassName; want != "" && (pvc.Spec.StorageClassName == nil || *pvc.Spec.StorageClassName != want) {
		return false
	}
	have, ok := pvc.Spec.Resources.Requests[corev1.ResourceStorage]
	return pol.Storage.Size == nil || (ok && have.Cmp(*pol.Storage.Size) == 0)
}

// createObjects makes the volume, the Secret, and the pod. It reports
// whether it made the pod. It returns errWait if the volume is not usable at
// this time. If the pod exists already, it returns false with no error.
//
// For a start of a user template, it reads the volume again after it made the
// pod (volumeStaysWithTemplate).
//
// It reads the policy again after it made the volume, and again after it
// made the pod (docs/specs/06-writable-templates.md, section 7.5). If the
// template is not usable at that time, or its scope is not the scope of the
// request, it removes what this start made, and returns the error that
// start gives for that status. Thus a delete of the template, a change of
// its scope, or a change of the rules in the time of the start leaves no
// new object.
func (m *Manager) createObjects(ctx context.Context, name string, req backend.Request, pol policy.Policy) (bool, error) {
	pods := m.cfg.Client.CoreV1().Pods(m.cfg.Namespace)
	secrets := m.cfg.Client.CoreV1().Secrets(m.cfg.Namespace)

	// The cache can be late. If the pod exists, there is nothing to make.
	if p, err := pods.Get(ctx, name, metav1.GetOptions{}); err == nil {
		if p.Labels[LabelManagedBy] != ManagedByValue {
			return false, fmt.Errorf("a pod with the name %s exists, and warren did not make it", name)
		}
		return false, nil
	} else if !apierrors.IsNotFound(err) {
		return false, err
	}

	// newVolume is the UID of a volume that this start made.
	var newVolume types.UID
	if pol.Persistent() {
		ok, uid, err := m.ensureVolume(ctx, name, req, pol)
		if err != nil {
			return false, err
		}
		if !ok {
			return false, errWait
		}
		newVolume = uid
	}
	// readAgain reads the policy of the request again.
	readAgain := func() error {
		p, err := m.requestPolicy(req.Ref)
		if err != nil {
			return err
		}
		if p.Scope != req.Ref.Kind {
			return fmt.Errorf("no policy has the ID %q", req.Ref.TemplateID)
		}
		return nil
	}
	// secretName is the name of the Secret of this start. The pod of this
	// start has it as the label LabelStart.
	var secretName string
	// removeNewVolume deletes the volume of this start when the start does
	// not make the pod. The volume is empty. If it stayed, it would count
	// for the limits, and it would show as a stopped sandbox.
	//
	// A different warren process can find the volume and make its pod at
	// the same time. The volume then has the files of a user and stays.
	removeNewVolume := func() {
		if newVolume == "" {
			return
		}
		// The context of the start can be at its end. That is a usual cause
		// of the failure.
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		pvcs := m.cfg.Client.CoreV1().PersistentVolumeClaims(m.cfg.Namespace)
		// remove does one attempt. again is true when the volume changed at
		// the same time, and the caller must try again.
		remove := func() (deleted, again bool, err error) {
			p, err := pods.Get(c, name, metav1.GetOptions{})
			if err == nil && (secretName == "" || p.Labels[LabelStart] != secretName) {
				return false, false, nil
			}
			if err != nil && !apierrors.IsNotFound(err) {
				return false, false, err
			}
			if !req.Ref.UserTemplate {
				err := pvcs.Delete(c, name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &newVolume}})
				return err == nil, false, err
			}
			// A start of a file policy in a different process can take the
			// volume at the same time (adoptVolume). It then stays.
			cur, err := pvcs.Get(c, name, metav1.GetOptions{})
			if err != nil || cur.UID != newVolume || cur.DeletionTimestamp != nil || !templateMade(cur.Labels) {
				return false, false, err
			}
			deleted, err = m.deleteTemplateVolume(c, cur)
			return deleted, !deleted && err == nil, err
		}
		deleted, again, err := remove()
		for again {
			// Kubernetes writes a new volume some times, for example for its
			// storage class. No later pass deletes this volume.
			select {
			case <-c.Done():
				again, err = false, c.Err()
			case <-time.After(newVolumePause):
				deleted, again, err = remove()
			}
		}
		switch {
		case deleted:
			m.cfg.Metrics.VolumeDelete("start_failed")
			m.cfg.Logger.Info("volume deleted", "log", "audit", "sandbox", name, "reason", "start_failed",
				"user", req.UserID, "template", req.Ref.TemplateID, "context", req.Ref.ContextID())
		case err != nil && !apierrors.IsNotFound(err):
			m.cfg.Logger.Warn("cannot delete the empty volume of a start that failed", "sandbox", name, "error", err.Error())
		}
	}
	if err := readAgain(); err != nil {
		removeNewVolume()
		return false, err
	}

	// Each start has a new key in a new Secret.
	key, err := newKey()
	if err != nil {
		removeNewVolume()
		return false, err
	}
	secretName, err = newSecretName(name)
	if err != nil {
		removeNewVolume()
		return false, err
	}
	made, err := secrets.Create(ctx, m.buildSecret(name, secretName, req, key), metav1.CreateOptions{})
	if err != nil {
		removeNewVolume()
		return false, err
	}
	// removeStartObjects deletes the Secret and the network policy of this
	// start request only.
	networkPolicies := m.cfg.Client.NetworkingV1().NetworkPolicies(m.cfg.Namespace)
	var policyUID types.UID
	removeStartObjects := func() {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		_ = secrets.Delete(c, secretName, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &made.UID}})
		if policyUID != "" {
			_ = networkPolicies.Delete(c, secretName, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &policyUID}})
		}
	}

	// The network policy comes before the pod. The pod must not operate at
	// a time when only the policy of the namespace applies to it: it would
	// not be wrong, but warren could not connect to the sandbox.
	podSpec := m.buildPod(name, secretName, req, pol)
	madePolicy, err := networkPolicies.Create(ctx, m.buildNetworkPolicy(secretName, podSpec.Labels, pol, m.policyHosts()), metav1.CreateOptions{})
	if err != nil {
		removeStartObjects()
		removeNewVolume()
		return false, fmt.Errorf("make the network policy: %w", err)
	}
	policyUID = madePolicy.UID

	// The change of the source of the volume is the last step before the pod.
	// A start that fails before this step changes no volume of a user
	// template. A volume that this start made has the correct source.
	if pol.Persistent() && newVolume == "" && !req.Ref.UserTemplate {
		ok, err := m.adoptVolume(ctx, name, req, readAgain)
		if err == nil && !ok {
			err = errWait
		}
		if err != nil {
			removeStartObjects()
			return false, err
		}
	}

	pod, err := pods.Create(ctx, podSpec, metav1.CreateOptions{})
	if err != nil && !apierrors.IsAlreadyExists(err) && !apierrors.IsForbidden(err) && !apierrors.IsInvalid(err) {
		// Kubernetes can make the pod and still give an error, for example
		// when the time for the reply ends. Without its Secret, that pod
		// could not start, and all requests would wait for it. The label
		// shows that it is the pod of this start.
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		if p, readErr := pods.Get(c, name, metav1.GetOptions{}); readErr == nil && p.Labels[LabelStart] == secretName {
			pod, err = p, nil
		}
		cancel()
	}
	if err != nil {
		removeStartObjects()
		if apierrors.IsAlreadyExists(err) {
			// A different process made the pod at the same time. That
			// pod has the Secret of its own start, and it uses the volume.
			return false, nil
		}
		removeNewVolume()
		if apierrors.IsForbidden(err) || apierrors.IsInvalid(err) {
			// An admission step or the validation refused the pod. This
			// is a start failure of the sandbox.
			return false, podRefusedError{err}
		}
		return false, err
	}
	err = readAgain()
	if err == nil && pol.Persistent() && req.Ref.UserTemplate {
		err = m.volumeStaysWithTemplate(ctx, req.Ref)
	}
	if err != nil {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		zero := int64(0)
		// The pod is new, and the policy does not permit it. Delete it
		// with no grace period, as for the check of the user namespace
		// below.
		if derr := pods.Delete(c, name, metav1.DeleteOptions{GracePeriodSeconds: &zero, Preconditions: &metav1.Preconditions{UID: &pod.UID}}); derr != nil && !apierrors.IsNotFound(derr) {
			// The reaper stops the pod: it has no policy, or the policy
			// refuses the start. If the volume is of a file policy,
			// tryAcquire gives no lease on the pod, and stops it.
			m.cfg.Logger.Warn("cannot delete the pod of a start that the policy refused", "sandbox", name, "error", errorText(derr))
		}
		removeStartObjects()
		removeNewVolume()
		return false, err
	}
	if pol.UserNamespace != nil && *pol.UserNamespace && (pod.Spec.HostUsers == nil || *pod.Spec.HostUsers) {
		// An API server that does not have the feature UserNamespacesSupport
		// removes the field and gives no error. The pod would operate with
		// the user IDs of the node.
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		zero := int64(0)
		err := pods.Delete(c, name, metav1.DeleteOptions{GracePeriodSeconds: &zero, Preconditions: &metav1.Preconditions{UID: &pod.UID}})
		if err != nil && !apierrors.IsNotFound(err) {
			// The reaper deletes the Secret and the network policy after the pod.
			return false, fmt.Errorf("the cluster ignores the user namespace of the policy (userNamespace: true), and warren cannot delete the pod: %w", err)
		}
		removeStartObjects()
		removeNewVolume()
		return false, errors.New("the cluster ignores the user namespace of the policy (userNamespace: true). " +
			"The API server must have the feature UserNamespacesSupport")
	}

	// The pod owns its Secret. Kubernetes deletes the Secret with the pod.
	patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{"ownerReferences": []map[string]any{{
		"apiVersion": "v1", "kind": "Pod", "name": pod.Name, "uid": pod.UID,
	}}}})
	if _, err := secrets.Patch(ctx, secretName, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
		m.cfg.Logger.Warn("cannot set the owner of a Secret. The reaper deletes it later.", "sandbox", name, "error", err.Error())
	}
	if _, err := networkPolicies.Patch(ctx, secretName, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
		m.cfg.Logger.Warn("cannot set the owner of a network policy. The reaper sets it later.", "sandbox", name, "error", err.Error())
	}

	m.mu.Lock()
	st := m.stateLocked(name)
	st.key, st.keyUID = key, pod.UID
	m.mu.Unlock()

	m.cfg.Logger.Info("sandbox created", "log", "audit", "user", req.UserID, "template", req.Ref.TemplateID,
		"context", req.Ref.ContextID(), "sandbox", name)
	return true, nil
}

// target returns the address and the key of a ready pod. On the first use
// of a pod, it makes sure that the key operates. The pod is the result of
// currentPod.
func (m *Manager) target(ctx context.Context, pod *corev1.Pod) (backend.Target, error) {
	m.mu.Lock()
	st := m.stateLocked(pod.Name)
	key := ""
	if st.keyUID == pod.UID {
		key = st.key
	}
	verified := st.keyOperates(pod)
	m.mu.Unlock()

	if key == "" || !verified {
		// Warren started again, or the container started again. Read the
		// key from the Secret of the pod.
		secretName := podSecretName(pod)
		if secretName == "" {
			return backend.Target{}, errBadKey
		}
		secret, err := m.cfg.Client.CoreV1().Secrets(m.cfg.Namespace).Get(ctx, secretName, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return backend.Target{}, errBadKey
		}
		if err != nil {
			return backend.Target{}, fmt.Errorf("%w: %w", errSecretRead, err)
		}
		for _, o := range secret.OwnerReferences {
			if o.Kind == "Pod" && o.UID != pod.UID {
				return backend.Target{}, errBadKey
			}
		}
		key = string(secret.Data[secretKeyName])
		if key == "" {
			return backend.Target{}, errBadKey
		}
		// Keep the key now. If the key check fails for a short time, the
		// subsequent attempts must not read the Secret again.
		m.mu.Lock()
		st = m.stateLocked(pod.Name)
		st.key, st.keyUID = key, pod.UID
		m.mu.Unlock()
	}
	target := backend.Target{
		URL:    &url.URL{Scheme: "http", Host: net.JoinHostPort(pod.Status.PodIP, strconv.Itoa(m.cfg.Port))},
		APIKey: key,
	}
	if !verified {
		// The steps before took time, and the check sends the key to the
		// address. Make sure that the pod still has it.
		if !m.samePod(ctx, pod) {
			return backend.Target{}, errPodChanged
		}
		// The health route needs no key. A pod with a wrong key is thus
		// "ready" for Kubernetes (docs/open-terminal-api.md, section 4.1).
		err := m.cfg.Verify(ctx, target)
		// The check took time. Make sure that the pod is the same pod, also
		// after an error: a different sandbox at the address refuses the key.
		if !m.samePod(ctx, pod) {
			return backend.Target{}, errPodChanged
		}
		if err != nil {
			return backend.Target{}, err
		}
	}
	m.mu.Lock()
	st = m.stateLocked(pod.Name)
	st.key, st.keyUID, st.verified, st.restarts = key, pod.UID, pod.UID, containerRestarts(pod)
	st.unreachable = ""
	delete(m.badKeys, pod.Name)
	m.mu.Unlock()
	return target, nil
}

var verifyClient = &http.Client{
	Timeout:   3 * time.Second,
	Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10},
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// verifyKey sends one request that needs the key.
func verifyKey(ctx context.Context, target backend.Target) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.URL.String()+"/files/cwd", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+target.APIKey)
	resp, err := verifyClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return errBadKey
	}
	return fmt.Errorf("key check: status %d", resp.StatusCode)
}

// podStop is the record of one stop that beginStop started.
type podStop struct {
	pod    *corev1.Pod
	reason string
	// leases got the notice of this stop in this process.
	leases []*lease
}

// deletePod stops a pod and records the reason. With idleOnly, it does
// nothing if the sandbox has a lease. It gives the notice to the leases on
// the pod first, and it waits a maximum of Config.NoticeWait for them.
func (m *Manager) deletePod(ctx context.Context, pod *corev1.Pod, reason string, idleOnly bool) error {
	_, err := m.stopPod(ctx, pod, reason, idleOnly)
	return err
}

// stopPod is deletePod. It also reports whether this call sent the delete
// request. It sends none when a different caller has the stop of the pod.
func (m *Manager) stopPod(ctx context.Context, pod *corev1.Pod, reason string, idleOnly bool) (bool, error) {
	stop := m.beginStop(ctx, pod, reason, idleOnly)
	if stop == nil {
		return false, nil
	}
	m.awaitNotice(ctx, []*podStop{stop})
	return true, m.sendDelete(ctx, stop)
}

// beginStop does the first two steps of a stop. It sets the delete mark and
// gives the notice to the leases on the pod. Then it writes the annotation
// of the stop reason to the pod, except for an idle stop. It returns nil if
// there is nothing more to do: a stop of the pod is in progress, the sandbox
// has a lease and idleOnly is true, or the pod is gone.
func (m *Manager) beginStop(ctx context.Context, pod *corev1.Pod, reason string, idleOnly bool) *podStop {
	m.mu.Lock()
	st := m.stateLocked(pod.Name)
	if st.deleting == pod.UID || (idleOnly && len(st.leases) > 0) {
		m.mu.Unlock()
		return nil
	}
	// From here, tryAcquire gives no new lease on the pod.
	st.deleting = pod.UID
	// Only the caller with the delete mark gets here. A pod that gave no
	// lease in this process and that warren stops with a reason of
	// failureReasons is a start failure (docs/specs/07-kata-microvm.md,
	// section 5.3, event B). Each pod counts one time: the stop of a pod
	// that is gone, in deletion, or that a process decided to stop before
	// does not count again.
	// The count changes in this hold of m.mu, as for event A.
	failure := failureReasons[reason] && st.leased != pod.UID && st.failed != pod.UID && m.firstStop(pod)
	count := 0
	if failure {
		st.failed = pod.UID
		count = m.countStartFailureLocked(pod.Name)
	}
	leases := m.announceLocked(pod.Name, pod.UID, reason)
	m.mu.Unlock()
	if failure {
		m.podStartFailed(pod, reason, count)
	}

	// The idle stop writes no annotation. In this process the pod has no
	// lease, and a lease of a different process gets the notice from the
	// deletion time of the pod.
	if reason != "idle" && !m.annotated(pod) {
		// The UID in the patch makes sure that warren marks only the pod
		// that it examined, and not a new pod with the same name.
		patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{
			"uid":         pod.UID,
			"annotations": map[string]string{AnnotationStopReason: reason},
		}})
		_, err := m.cfg.Client.CoreV1().Pods(m.cfg.Namespace).Patch(ctx, pod.Name, types.MergePatchType, patch, metav1.PatchOptions{})
		switch {
		case err == nil:
		case apierrors.IsNotFound(err) || ((apierrors.IsConflict(err) || apierrors.IsInvalid(err)) && m.replaced(ctx, pod)):
			// The pod is gone, or the name has a different pod. No delete
			// request follows.
			m.endStop(pod, true)
			return nil
		default:
			// The notice to the leases of this process does not depend on
			// the annotation.
			m.cfg.Logger.Warn("cannot write the stop reason to a sandbox", "sandbox", pod.Name, "reason", reason, "error", err.Error())
		}
	}
	return &podStop{pod: pod, reason: reason, leases: leases}
}

// endStop removes the delete mark of a stop that sent no delete request or
// whose delete request gave an error, and wakes the callers that wait for the
// stop. With gone, the API server does not have the pod. If the cache still
// shows it, the mark stays, as after a successful delete request: the event
// that removes the pod from the cache also removes the mark. Without this, a
// caller would wake itself and send the same request again with no pause.
func (m *Manager) endStop(pod *corev1.Pod, gone bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	// The handler of the event takes m.mu after the change of the cache. Thus
	// it cannot remove the mark before this look at the cache.
	if cur := m.pod(pod.Name); gone && cur != nil && cur.UID == pod.UID {
		return
	}
	if st := m.sandboxes[pod.Name]; st != nil && st.deleting == pod.UID {
		st.deleting = ""
		m.dropLocked(pod.Name)
	}
	m.wakeLocked()
}

// replaced reports whether the pod is gone, or a new pod has its name. It
// reads the pod from the API server. A refused write of the annotation does
// not show this: the status 409 or 422 is also the reply of an admission
// policy that the pod violates. After a failed read, the answer is false: the
// delete request has the UID of the pod, and it cannot delete a new pod.
func (m *Manager) replaced(ctx context.Context, pod *corev1.Pod) bool {
	cur, err := m.cfg.Client.CoreV1().Pods(m.cfg.Namespace).Get(ctx, pod.Name, metav1.GetOptions{})
	if err != nil {
		return apierrors.IsNotFound(err)
	}
	return cur.UID != pod.UID
}

// firstStop reports whether no stop of a pod occurred before: the cache has
// the pod with the same UID and with no deletion time, and no warren
// process wrote the annotation of the stop reason.
func (m *Manager) firstStop(pod *corev1.Pod) bool {
	cur := m.pod(pod.Name)
	return cur != nil && cur.UID == pod.UID && cur.DeletionTimestamp == nil && !stopDecided(cur) && !stopDecided(pod)
}

// startWait reports whether the start failures of a sandbox give a wait at
// this time.
func (m *Manager) startWait(f startFailure) bool {
	return f.count > 0 && m.now().Sub(f.last) < backoff(f.count)
}

// startFailed records one start failure of a sandbox
// (docs/specs/07-kata-microvm.md, section 5.3). It adds 1 to the count of
// the sandbox and writes one log record. The caller must not hold m.mu.
func (m *Manager) startFailed(name, template, class, node, reason string, fields ...any) {
	m.mu.Lock()
	count := m.countStartFailureLocked(name)
	m.mu.Unlock()
	m.logStartFailure(name, template, class, node, reason, count, fields...)
}

// countStartFailureLocked adds 1 to the count of the start failures of a
// sandbox, and returns the new count. The caller holds m.mu.
func (m *Manager) countStartFailureLocked(name string) int {
	f := m.startFailures[name]
	f.count++
	f.last = m.now()
	m.startFailures[name] = f
	return f.count
}

// logStartFailure writes the log record of one start failure. The record
// has the policy ID, and not the policy name: a user can set the name of a
// template. fields are the fields of the cause. The caller must not hold
// m.mu: a slow log must not stop the other callers.
func (m *Manager) logStartFailure(name, template, class, node, reason string, count int, fields ...any) {
	args := append([]any{"sandbox", name, "template", template, "runtime_class", class, "node", node, "reason", reason, "count", count}, fields...)
	m.cfg.Logger.Warn("a sandbox did not start", args...)
}

// podStartFailed writes the log record of the start failure of a pod that
// warren stops with a reason of failureReasons. count is the new count of
// the sandbox. The fields of the cause depend on the reason. For the reason
// start_error, the record of startError gives the cause.
func (m *Manager) podStartFailed(pod *corev1.Pod, reason string, count int) {
	var fields []any
	switch reason {
	case "failed":
		fields = []any{"pod_reason", clipText(pod.Status.Reason), "pod_message", clipText(pod.Status.Message)}
	case "not_ready":
		conditions := []string{}
		for _, c := range pod.Status.Conditions {
			if c.Status != corev1.ConditionTrue {
				conditions = append(conditions, clipText(fmt.Sprintf("%s=%s: %s", c.Type, c.Reason, c.Message)))
			}
		}
		waiting := []string{}
		for _, list := range [][]corev1.ContainerStatus{pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses} {
			for _, c := range list {
				if w := c.State.Waiting; w != nil {
					waiting = append(waiting, clipText(w.Reason))
				}
			}
		}
		fields = []any{"conditions", conditions, "waiting", waiting}
	}
	m.logStartFailure(pod.Name, pod.Labels[LabelTemplate], podClass(pod), pod.Spec.NodeName, reason, count, fields...)
}

// annotated reports whether the pod, or the pod with the same UID in the
// cache, has the annotation of the stop reason. The first reason then stays.
func (m *Manager) annotated(pod *corev1.Pod) bool {
	if stopDecided(pod) {
		return true
	}
	cur := m.pod(pod.Name)
	return cur != nil && cur.UID == pod.UID && stopDecided(cur)
}

// awaitNotice waits until each lease of the stops got the notice to its
// client, or ended. The maximum time is Config.NoticeWait, for all stops
// together. It does not hold m.mu. A holder that is slow must not keep a pod
// that warren decided to stop.
func (m *Manager) awaitNotice(ctx context.Context, stops []*podStop) {
	var wait []<-chan struct{}
	for _, stop := range stops {
		for _, l := range stop.leases {
			wait = append(wait, l.notified)
		}
	}
	if len(wait) == 0 {
		return
	}
	timer := time.NewTimer(m.cfg.NoticeWait)
	defer timer.Stop()
	for _, ch := range wait {
		select {
		case <-ch:
		case <-timer.C:
			return
		case <-ctx.Done():
			return
		}
	}
}

// sendDelete sends the delete request of a stop, and records the reason. If
// the request fails, it removes the delete mark (refer to endStop). A pod
// that is gone is not an error.
func (m *Manager) sendDelete(ctx context.Context, stop *podStop) error {
	pod, reason := stop.pod, stop.reason
	// Delete only the pod that warren examined, and not a new pod with the
	// same name.
	err := m.cfg.Client.CoreV1().Pods(m.cfg.Namespace).Delete(ctx, pod.Name, metav1.DeleteOptions{
		Preconditions: &metav1.Preconditions{UID: &pod.UID},
	})
	if err != nil {
		m.endStop(pod, apierrors.IsNotFound(err))
		if apierrors.IsNotFound(err) {
			return nil
		}
		m.cfg.Logger.Warn("cannot delete a sandbox", "sandbox", pod.Name, "reason", reason, "error", err.Error())
		return err
	}
	m.cfg.Metrics.Reap(reason)
	m.cfg.Logger.Info("sandbox deleted", "log", "audit", "sandbox", pod.Name, "reason", reason,
		"template", pod.Labels[LabelTemplate], "context", pod.Annotations[AnnotationContext])
	return nil
}

// counts returns the number of ready sandboxes and of sandboxes that start.
func (m *Manager) counts() (ready, starting int) {
	for _, obj := range m.informer.GetStore().List() {
		pod := obj.(*corev1.Pod)
		switch {
		case pod.DeletionTimestamp != nil || podTerminal(pod):
		case podReady(pod):
			ready++
		default:
			starting++
		}
	}
	return ready, starting
}

// Instance is the data of one sandbox for the management API.
type Instance struct {
	ID        string
	ContextID string
	Status    string
	CreatedBy string
}

// Status values of an instance. Open WebUI shows "running" as in operation
// and all other values as stopped (docs/protocol.md, section 4.6).
const (
	StatusRunning  = "running"
	StatusStarting = "starting"
	StatusStopped  = "stopped"
)

func podStatus(pod *corev1.Pod) string {
	switch {
	case pod == nil || pod.DeletionTimestamp != nil || podTerminal(pod):
		return StatusStopped
	case podReady(pod):
		return StatusRunning
	}
	return StatusStarting
}

// InstanceStatus returns the status of one sandbox. A pod of the other
// source is not a pod of the sandbox: refer to ownPolicy.
func (m *Manager) InstanceStatus(ref scope.Ref) string {
	pod := m.pod(ref.Name())
	if pod != nil && templateMade(pod.Labels) != ref.UserTemplate {
		return StatusStopped
	}
	return podStatus(pod)
}

// Instances returns the sandboxes of one template. A sandbox that has a
// volume and no pod is a stopped sandbox.
func (m *Manager) Instances(templateID string) []Instance {
	var out []Instance
	seen := map[string]bool{}
	for _, obj := range m.informer.GetStore().List() {
		pod := obj.(*corev1.Pod)
		if pod.Labels[LabelTemplate] != templateID || pod.DeletionTimestamp != nil || m.orphanPod(pod.Labels) {
			continue
		}
		seen[pod.Name] = true
		out = append(out, Instance{
			ID:        pod.Name,
			ContextID: pod.Annotations[AnnotationContext],
			Status:    podStatus(pod),
			CreatedBy: pod.Annotations[AnnotationCreatedBy],
		})
	}
	for _, obj := range m.volumes.GetStore().List() {
		pvc := obj.(*corev1.PersistentVolumeClaim)
		// An object of a previous scope of the policy is not in the list.
		// Open WebUI would send an operation for it to a different sandbox.
		if pvc.Labels[LabelTemplate] != templateID || pvc.DeletionTimestamp != nil || seen[pvc.Name] || m.orphanVolume(pvc.Labels) {
			continue
		}
		out = append(out, Instance{
			ID:        pvc.Name,
			ContextID: pvc.Annotations[AnnotationContext],
			Status:    StatusStopped,
			CreatedBy: pvc.Annotations[AnnotationCreatedBy],
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Start sends the start request for a sandbox, for the management API. It
// does not wait until the sandbox is ready. If the previous pod is failed
// or in deletion, it waits until that pod is gone.
func (m *Manager) Start(ctx context.Context, req backend.Request) error {
	return m.startBy(ctx, req, "")
}

// startBy is Start for a caller that knows the user that started the
// sandbox before. An empty value means that the caller does not know it.
func (m *Manager) startBy(ctx context.Context, req backend.Request, by string) error {
	// The check of the runtime class comes before the delete of a failed
	// pod: with no proof of the class, the next pod could not start. A
	// blocked template starts no sandbox. Without this check, the start
	// operation for a pod that operates would be successful
	// (docs/specs/06-writable-templates.md, section 7.5).
	if err := m.operationRefusal(req.Ref); err != nil {
		return err
	}
	// The checks of the source come before each use of the pod and of the
	// volume, also before the read of their user.
	if err := m.refuseFileVolume(req.Ref); err != nil {
		return err
	}
	name := req.Ref.Name()
	pod := m.pod(name)
	other := pod != nil && templateMade(pod.Labels) != req.Ref.UserTemplate
	if other && req.Ref.UserTemplate {
		// The policy of the pod is gone. The next run of the reaper stops
		// the pod.
		return backend.ErrNotReady
	}
	// A pod that warren decided to stop is a pod in deletion. The caller
	// that decided the stop sends the delete request.
	stopping := pod != nil && m.stopping(pod)
	if pod != nil && !stopping && !podTerminal(pod) && !other {
		return nil
	}
	// The sandbox stays on the account of the user that started it first.
	// The previous pod has that user. If there is no pod, the volume has it.
	if pod != nil {
		if v := pod.Annotations[AnnotationCreatedBy]; v != "" {
			by = v
		}
	} else if v := m.volume(name); v != nil {
		if v := v.Annotations[AnnotationCreatedBy]; v != "" {
			by = v
		}
	}
	switch {
	case by != "":
		req.UserID = by
	case req.Ref.Kind != scope.KindUser:
		// No user started this sandbox. For a chat, a model, or a shared
		// sandbox, Open WebUI does not examine the user ID of the body: a
		// manager can send the ID of each user (docs/protocol.md, section
		// 4.6). The sandbox goes on the account of no user. Without this,
		// the pods and the volumes that a manager makes use up the limits
		// of that user. A request of a user always has a user ID, thus the
		// empty ID is the account of no user.
		req.UserID = ""
	}
	if pod != nil {
		gone := false
		if stopping {
			var err error
			if gone, err = m.waitStopped(ctx, name, pod.UID); err != nil {
				return err
			}
			if !gone && !podTerminal(pod) && !other {
				// The stop ended with no delete request. The pod operates.
				return nil
			}
		}
		if !gone {
			reason := "failed"
			if other {
				// A file policy got the ID of a user template.
				reason = "no_policy"
			}
			if err := m.deletePod(ctx, pod, reason, false); err != nil {
				return fmt.Errorf("stop sandbox: %w", err)
			}
			if err := m.waitGone(ctx, name, pod.UID); err != nil {
				return err
			}
		}
		if m.pod(name) != nil {
			return nil
		}
	}
	// A person who can call the management API manages the template. The
	// sandbox of a chat or a model is for other users, thus the limit for
	// each user does not apply to this start.
	for {
		wake := m.waiter()
		// The start operation obeys the wait after start failures
		// (docs/specs/07-kata-microvm.md, section 5.3).
		m.mu.Lock()
		failure := m.startFailures[name]
		m.mu.Unlock()
		if m.startWait(failure) {
			return backend.ErrStartFailed
		}
		err := m.start(ctx, req, true)
		if !errors.Is(err, errWait) {
			return err
		}
		// The reaper or a reset works on the volume, or the volume is in
		// deletion. Wait for the end of that work.
		timer := time.NewTimer(pollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// Stop deletes the pod of a sandbox. The data of the sandbox stays. If a
// different stop of the pod is in progress, Stop waits until that stop sends
// its delete request. If a start is in progress, Stop waits for its pod. For a
// user template, it returns errFileObject for a pod of a file policy.
func (m *Manager) Stop(ctx context.Context, ref scope.Ref) error {
	// A stop needs the cache only. When the cluster applies no network
	// policies, an administrator must be able to stop the sandboxes.
	if !m.Synced() {
		return backend.ErrNotReady
	}
	name := ref.Name()
	for {
		wake := m.waiter()
		// Read the state before the pod. The pod comes into the cache
		// before the handler removes the mark of the start.
		m.mu.Lock()
		st := m.sandboxes[name]
		starting := st != nil && (st.starting || (st.creating && m.now().Sub(st.createStart) < createStale))
		m.mu.Unlock()
		if pod := m.pod(name); pod != nil {
			if mustRefuse(ref, pod.Labels) {
				return m.refuseFileObject(ref, errFileObject)
			}
			return m.stopFor(ctx, pod, "api", false)
		}
		if !starting {
			return nil
		}
		timer := time.NewTimer(pollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// stopping reports whether warren stops a pod: the pod has a deletion time
// or the annotation of the stop reason, or this process has the delete mark
// on it.
func (m *Manager) stopping(pod *corev1.Pod) bool {
	if pod.DeletionTimestamp != nil || stopDecided(pod) {
		return true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.sandboxes[pod.Name]
	return st != nil && st.deleting == pod.UID
}

// stopEventWait is the maximum time for which a stop operation waits, after
// its delete request, until the cache shows the stop.
const stopEventWait = 2 * time.Second

// stopFor stops a pod for an operation of the management API. A different
// caller can have the stop of the pod: the reaper, a request, or a second
// operation. stopFor then waits for that stop. If that stop ends with no
// delete request, the next look stops the pod. With gone, stopFor returns
// when the pod is gone. Else it returns when the cache shows the pod with a
// deletion time or shows that it is gone, thus the status after the stop is
// correct. After its own delete request, the stop is successful, and it waits
// a maximum of stopEventWait for the cache.
func (m *Manager) stopFor(ctx context.Context, pod *corev1.Pod, reason string, gone bool) error {
	sent := false
	var limit time.Time
	for {
		wake := m.waiter()
		cur := m.pod(pod.Name)
		if cur == nil || cur.UID != pod.UID {
			return nil
		}
		if cur.DeletionTimestamp == nil && !sent {
			var err error
			if sent, err = m.stopPod(ctx, cur, reason, false); err != nil {
				return fmt.Errorf("stop sandbox: %w", err)
			}
			limit = time.Now().Add(stopEventWait)
		}
		wait := pollInterval
		if !gone {
			if cur.DeletionTimestamp != nil || (sent && !time.Now().Before(limit)) {
				return nil
			}
			if sent {
				wait = min(wait, time.Until(limit))
			}
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			if sent && !gone {
				return nil
			}
			return ctx.Err()
		case <-wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// waitStopped waits until the pod with this UID is not in the cache. It
// returns false if the stop of the pod ended with no delete request: the
// pod then has no deletion time, no annotation of the stop reason, and no
// delete mark.
func (m *Manager) waitStopped(ctx context.Context, name string, uid types.UID) (bool, error) {
	for {
		wake := m.waiter()
		// Read the mark before the pod. A delete event removes the pod
		// from the cache before the handler removes the mark.
		m.mu.Lock()
		st := m.sandboxes[name]
		marked := st != nil && st.deleting == uid
		m.mu.Unlock()
		p := m.pod(name)
		if p == nil || p.UID != uid {
			return true, nil
		}
		if p.DeletionTimestamp == nil && !stopDecided(p) && !marked {
			return false, nil
		}
		timer := time.NewTimer(pollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false, ctx.Err()
		case <-wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// waitGone waits until the pod with this UID is not in the cache.
func (m *Manager) waitGone(ctx context.Context, name string, uid types.UID) error {
	for {
		wake := m.waiter()
		if p := m.pod(name); p == nil || p.UID != uid {
			return nil
		}
		timer := time.NewTimer(pollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// Restart stops a sandbox, waits until its pod is gone, and starts it again.
// The sandbox stays on the account of the user that started it.
//
// For a blocked template, Restart returns an error that wraps
// backend.ErrTemplateRules, and the pod continues: the pod could not start
// again. In the wait after start failures, Restart returns
// backend.ErrStartFailed, and the pod continues. The pod also continues when
// restartRefusal gives an error.
func (m *Manager) Restart(ctx context.Context, req backend.Request) error {
	// The check of the runtime class and the check of the wait after start
	// failures come before the delete of the pod: a restart must not stop a
	// sandbox that cannot start again (docs/specs/07-kata-microvm.md,
	// sections 5.2.5 and 5.3, open item O23). The same applies to the
	// checks of restartRefusal. startBy and start examine all conditions
	// again: they can change after the stop.
	if err := m.operationRefusal(req.Ref); err != nil {
		return err
	}
	if err := m.refuseFileVolume(req.Ref); err != nil {
		return err
	}
	name := req.Ref.Name()
	m.mu.Lock()
	failure := m.startFailures[name]
	m.mu.Unlock()
	if m.startWait(failure) {
		return backend.ErrStartFailed
	}
	by := ""
	if pod := m.pod(name); pod != nil {
		if mustRefuse(req.Ref, pod.Labels) {
			// The reaper stops the pod: refer to startBy.
			return backend.ErrNotReady
		}
		// For the sandbox of a chat, a model, or a template, Open WebUI
		// sends the ID of the manager (docs/protocol.md, section 4.6).
		by = pod.Annotations[AnnotationCreatedBy]
		if err := m.restartRefusal(pod, req.Ref.TemplateID); err != nil {
			return err
		}
		if err := m.stopFor(ctx, pod, "api_restart", true); err != nil {
			return err
		}
	}
	return m.startBy(ctx, req, by)
}

// restartRefusal returns the error that start would give after the stop of
// the pod of a restart: for a network policy of a different owner, and for
// the limits of all sandboxes and of all volumes. The place of the pod itself
// is free after its stop. The limits for each user do not apply to a restart.
func (m *Manager) restartRefusal(pod *corev1.Pod, templateID string) error {
	if err := m.foreignPolicies(); err != nil {
		return err
	}
	owner := pod.Labels[LabelOwner]
	pol, known := m.cfg.Policies.Get(templateID)
	m.mu.Lock()
	pods, total := m.countLocked(owner)
	if pod.DeletionTimestamp == nil && !podTerminal(pod) {
		pods, total = pods-1, total-1
	}
	volumes, totalVolumes := m.volumeCountLocked(owner)
	// The pod of a previous policy can have no volume.
	newVolume := known && pol.Persistent() && m.volume(pod.Name) == nil
	m.mu.Unlock()
	switch {
	case m.cfg.MaxTotal > 0 && total >= m.cfg.MaxTotal:
		m.cfg.Metrics.Create("limit")
		m.cfg.Logger.Warn("sandbox limit", "log", "audit", "user", pod.Annotations[AnnotationCreatedBy], "sandbox", pod.Name,
			"user_sandboxes", pods, "total_sandboxes", total)
		return backend.ErrCapacity
	case newVolume && m.cfg.MaxVolumes > 0 && totalVolumes >= m.cfg.MaxVolumes:
		m.cfg.Metrics.Create("volume_limit")
		m.cfg.Logger.Warn("volume limit", "log", "audit", "user", pod.Annotations[AnnotationCreatedBy], "sandbox", pod.Name,
			"user_volumes", volumes, "total_volumes", totalVolumes)
		return backend.ErrCapacity
	}
	return nil
}

// Delete stops a sandbox and deletes its volume. The sandbox is then not in
// the instance list. The next request starts it again with an empty home
// directory. Delete is the operation that gives a volume back.
func (m *Manager) Delete(ctx context.Context, ref scope.Ref) error {
	return m.clear(ctx, ref, clearOptions{reason: "api"})
}

// Reset stops a sandbox and clears its files. It does not start the sandbox
// again. The sandbox stays in the instance list as a stopped sandbox: warren
// gives it a new, empty volume. Warren has no database, thus the volume is
// the record of a sandbox that has no pod.
func (m *Manager) Reset(ctx context.Context, ref scope.Ref) error {
	return m.clear(ctx, ref, clearOptions{keep: true, reason: "api"})
}

// clearOptions has the differences between the callers of clear.
type clearOptions struct {
	keep bool // make a new, empty volume
	// reason is "api" or "scheduled_reset". It is the reason of the records
	// and the metrics of the stops and of the delete of the volume.
	reason string
	item   *resetItem // the entry of a scheduled reset. It is nil for the management API.
}

// clear removes the pod and the volume of a sandbox. With keep, it then
// makes a new volume for a sandbox that had one.
//
// A user template never clears a pod or a volume of a file policy: clear
// then returns errFileObject.
//
// With the entry of a scheduled reset, clear returns errNotDue when the
// sandbox is not due at this time, and an error that wraps errAfterDelete
// when a failure comes after the delete request of the volume.
func (m *Manager) clear(ctx context.Context, ref scope.Ref, opt clearOptions) error {
	if !m.Synced() {
		return backend.ErrNotReady
	}
	name := ref.Name()
	// The conditions C1 to C7 examine the source for a scheduled reset.
	if opt.item == nil {
		if err := m.refuseFileSandbox(ref); err != nil {
			return err
		}
	}
	m.mu.Lock()
	st := m.stateLocked(name)
	// A scheduled reset does not wait for a different operation on the
	// sandbox. The reaper adds the sandbox again after that operation.
	if opt.item != nil && (st.starting || (st.creating && m.now().Sub(st.createStart) < createStale) || st.resetting || st.volumeBusy) {
		m.dropLocked(name)
		m.mu.Unlock()
		return errNotDue
	}
	// The management API waits for the end of a scheduled reset, as a start
	// waits. A scheduled reset can hold the sandbox for some time, and the
	// operation of the person must not fail because of it.
	for opt.item == nil && st.resetting && m.resetActive[name] != nil {
		wake := m.wake
		m.mu.Unlock()
		timer := time.NewTimer(pollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			m.mu.Lock()
			m.dropLocked(name)
			m.mu.Unlock()
			return ctx.Err()
		case <-wake:
			timer.Stop()
		case <-timer.C:
		}
		m.mu.Lock()
		// The end of the other reset can remove the state of the sandbox.
		st = m.stateLocked(name)
	}
	if st.resetting {
		m.mu.Unlock()
		return errors.New("a reset of this sandbox is in progress")
	}
	// From here, no request can start the sandbox or get a lease on it, and
	// the reaper does not change its volume.
	st.resetting = true
	m.mu.Unlock()

	old, hadPod, deadline, err := m.remove(ctx, ref, opt)
	if err == nil && opt.keep && old != nil {
		reason, unusedSince := "reset", ""
		if opt.item != nil {
			reason = opt.reason
			// The retention time continues to count for a sandbox that no
			// person uses. Without this, it would start again at each time
			// of the schedule.
			if !hadPod {
				unusedSince = old.Annotations[AnnotationUnusedSince]
			}
		}
		err = m.emptyVolume(ctx, ref, old, reason, deadline, unusedSince)
	}

	m.mu.Lock()
	st.resetting = false
	st.kept = nil
	m.dropLocked(name)
	m.wakeLocked()
	m.mu.Unlock()
	return err
}

// resetWait is the time for which a reset continues to wait for the end of
// the old volume after the end of its request. It is also the maximum time
// in which the reset makes the new volume.
const resetWait = 30 * time.Second

// errAfterDelete means that a reset failed after the delete request of the
// volume. The files are gone.
var errAfterDelete = errors.New("the reset failed after the delete request of the volume")

// afterDeleteError wraps an error and errAfterDelete. Its text is the text
// of the error only.
type afterDeleteError struct{ err error }

func (e afterDeleteError) Error() string   { return e.err.Error() }
func (e afterDeleteError) Unwrap() []error { return []error{e.err, errAfterDelete} }

// emptyVolume makes a new volume in place of the volume that a reset
// deleted, and waits until the cache shows it. The new volume stays on the
// account of the same user. If the policy of the sandbox keeps no files at
// this time, there is nothing to make.
//
// reason is the reason of the log record. With a deadline, the work ends at
// that time. With the zero time, it ends resetWait after the call. The new
// volume gets the annotation unused-since with the value unusedSince, if
// that text is not empty.
func (m *Manager) emptyVolume(ctx context.Context, ref scope.Ref, old *corev1.PersistentVolumeClaim, reason string, deadline time.Time, unusedSince string) error {
	// A blocked template keeps files, thus it gets the volume. A held
	// template and a template in deletion get none
	// (docs/specs/06-writable-templates.md, section 7.3). The labels of the
	// old volume give the policy: a user template must not get the sandbox
	// of a file policy that went away in the time of the reset. The new
	// volume keeps the source of the old volume.
	pol, status := m.volumePolicy(old.Labels)
	ref.UserTemplate = templateMade(old.Labels)
	if (status != policy.StatusUsable && status != policy.StatusBlocked) || !pol.Persistent() || pol.Scope != ref.Kind {
		return nil
	}
	// Do not use the context of the request. The old volume is gone. If the
	// client goes away now, the sandbox must not stay with no volume: it
	// would not be in the instance list.
	var cancel context.CancelFunc
	if deadline.IsZero() {
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), resetWait)
	} else {
		ctx, cancel = context.WithDeadline(context.WithoutCancel(ctx), deadline)
	}
	defer cancel()
	wait := func(wake <-chan struct{}) bool {
		timer := time.NewTimer(pollInterval)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-wake:
		case <-timer.C:
		}
		return true
	}
	name := ref.Name()
	req := backend.Request{Ref: ref, UserID: old.Annotations[AnnotationCreatedBy]}
	pvcs := m.cfg.Client.CoreV1().PersistentVolumeClaims(m.cfg.Namespace)
	for {
		pvc := m.buildVolume(name, req, pol)
		if unusedSince != "" {
			pvc.Annotations[AnnotationUnusedSince] = unusedSince
		}
		_, err := pvcs.Create(ctx, pvc, metav1.CreateOptions{})
		if apierrors.IsAlreadyExists(err) {
			// A different process made the volume. It is empty.
			break
		}
		if err == nil {
			size := pol.Storage.Size.DeepCopy()
			m.cfg.Logger.Info("volume created", "log", "audit", "user", req.UserID, "template", ref.TemplateID,
				"context", ref.ContextID(), "sandbox", name, "size", size.String(), "reason", reason)
			break
		}
		// A ResourceQuota can count the deleted volume for a short time.
		if !wait(nil) {
			return afterDeleteError{fmt.Errorf("the reset deleted the files, but warren cannot make the empty volume. "+
				"The sandbox is not in the instance list: %w", err)}
		}
	}
	// A start reads the account of the sandbox and the volume limits from
	// the cache. Keep the mark of the reset until the cache has the volume.
	for {
		wake := m.waiter()
		if v := m.volume(name); (v != nil && v.UID != old.UID && v.DeletionTimestamp == nil) || !wait(wake) {
			return nil
		}
	}
}

// remove deletes the pod and the volume of a sandbox. It returns the volume
// that it deleted or found in deletion, or nil if the sandbox had none. It
// also reports whether it found a pod that uses the volume, and the end of
// the wait of a scheduled reset (refer to emptyVolume). The caller must set
// the resetting mark first. With keep, the caller makes a new volume: the
// function then does not stop at the end of ctx after the delete request of
// the volume, and the sandbox keeps its place in the volume limits.
//
// For a request of a user template, remove examines the source of each pod
// before the first delete request of the volume, and of the volume after each
// read. A different process can make them, or change the source of the
// volume, at each time.
//
// With the entry of a scheduled reset, remove examines the sandbox again
// before the first stop of a pod and before the delete request of the volume
// (docs/specs/05-scheduled-reset.md, section 4.3.2). It returns errNotDue
// when the sandbox is not due. After the delete request, it continues for
// Config.ResetVolumeWait, also when ctx ends.
func (m *Manager) remove(ctx context.Context, ref scope.Ref, opt clearOptions) (old *corev1.PersistentVolumeClaim, hadPod bool, deadline time.Time, err error) {
	wait := func(wake <-chan struct{}) error {
		timer := time.NewTimer(pollInterval)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wake:
		case <-timer.C:
		}
		return nil
	}
	name := ref.Name()
	pvcs := m.cfg.Client.CoreV1().PersistentVolumeClaims(m.cfg.Namespace)
	if opt.item != nil {
		// Time went by since the run of the reaper. A client, a different
		// warren process, or a change of the policy file can have made the
		// reset wrong. Read the volume from the API server: the cache can be
		// late.
		cur, err := pvcs.Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return nil, false, time.Time{}, errNotDue
		}
		if err != nil {
			return nil, false, time.Time{}, fmt.Errorf("read the volume: %w", err)
		}
		if _, due := m.resetDue(*opt.item, cur, m.now()); !due || cur.Labels[LabelManagedBy] != ManagedByValue {
			return nil, false, time.Time{}, errNotDue
		}
		// The volume cannot go away before a pod in deletion, and such a
		// pod can stay with no limit.
		if pod := m.pod(name); pod != nil && pod.DeletionTimestamp != nil {
			return nil, false, time.Time{}, errNotDue
		}
	}
	// stop stops a pod of the sandbox. A scheduled reset stops a pod that
	// has its home directory in the pod only when that pod is due with its
	// own mark: a pod from after the time of the schedule keeps its files.
	stop := func(pod *corev1.Pod) error {
		if opt.item != nil && !usesVolume(pod) {
			item := resetItem{name: pod.Name, uid: pod.UID, mark: pod.Annotations[AnnotationResetSchedule],
				since: opt.item.since, template: pod.Labels[LabelTemplate]}
			if _, due := m.resetDue(item, pod, m.now()); !due {
				return nil
			}
		}
		if err := m.deletePod(ctx, pod, opt.reason, false); err != nil {
			return fmt.Errorf("stop sandbox: %w", err)
		}
		return nil
	}
	// A start request from before the mark can still make a pod. Wait for
	// its result, then remove the pod.
	for {
		wake := m.waiter()
		pod := m.pod(name)
		m.mu.Lock()
		st := m.sandboxes[name]
		starting := st != nil && (st.starting || (st.creating && m.now().Sub(st.createStart) < createStale))
		m.mu.Unlock()
		if pod == nil && !starting {
			break
		}
		if pod != nil && opt.item == nil && mustRefuse(ref, pod.Labels) {
			return nil, hadPod, time.Time{}, m.refuseFileObject(ref, errFileObject)
		}
		if pod != nil && usesVolume(pod) {
			hadPod = true
		}
		if pod != nil && pod.DeletionTimestamp == nil {
			if err := stop(pod); err != nil {
				return nil, hadPod, time.Time{}, err
			}
		}
		// A scheduled reset does not wait for the end of a pod that does
		// not use the volume.
		if pod != nil && opt.item != nil && !usesVolume(pod) && !starting {
			break
		}
		if err := wait(wake); err != nil {
			return nil, hadPod, time.Time{}, err
		}
	}

	// gone is the UID of the volume for which this function sent the delete
	// request, or which it found in deletion. A failure after that time
	// wraps errAfterDelete.
	var gone types.UID
	after := func(err error) error {
		if gone != "" {
			return afterDeleteError{err}
		}
		return err
	}
	// again waits after an error of the Kubernetes API, and reports whether
	// the reset must try again. After the delete request of the volume, one
	// failed request must not end a reset: the result would be a delete. A
	// scheduled reset tries until the end of ctx. A reset of the management
	// API tries for resetWait from the first error in sequence: its ctx can
	// have no end while its client waits.
	var failed time.Time
	// detached is true after a reset of the management API replaced ctx.
	detached := false
	again := func() bool {
		if gone == "" || !opt.keep {
			return false
		}
		if failed.IsZero() {
			failed = m.now()
		}
		if opt.item == nil && m.now().Sub(failed) >= resetWait {
			return false
		}
		// A nil channel never wakes the wait: a failed stop wakes all
		// callers, and the next attempt must not follow immediately.
		return wait(nil) == nil
	}
	for {
		wake := m.waiter()
		if gone != "" {
			// After the delete request, wait for the cache. Read the API
			// server only when the cache does not show the volume.
			if v := m.volume(name); v != nil {
				if v.UID != gone {
					// A different process made a new volume. It is empty.
					return nil, hadPod, deadline, nil
				}
				// A different warren process can make a pod in this time.
				// The volume cannot go away while a pod uses it.
				if pod := m.pod(name); pod != nil && pod.DeletionTimestamp == nil {
					if err := stop(pod); err != nil {
						if again() {
							continue
						}
						return nil, hadPod, deadline, after(err)
					}
				}
				// This pass had no error. A later error starts a new sequence.
				failed = time.Time{}
				if err := wait(wake); err != nil {
					return nil, hadPod, deadline, after(err)
				}
				continue
			}
		}
		cur, err := pvcs.Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			if opt.item != nil && gone == "" {
				return nil, hadPod, time.Time{}, errNotDue
			}
			return old, hadPod, deadline, nil
		}
		if err != nil {
			if again() {
				continue
			}
			return nil, hadPod, deadline, after(fmt.Errorf("read the volume: %w", err))
		}
		failed = time.Time{}
		// d is the time of the schedule of a scheduled reset.
		var d time.Time
		if opt.item != nil && gone == "" {
			// The volume of this read must still be due. A volume in
			// deletion is not the work of this reset.
			var due bool
			if d, due = m.resetDue(*opt.item, cur, m.now()); !due {
				return nil, hadPod, time.Time{}, errNotDue
			}
		}
		if cur.Labels[LabelManagedBy] != ManagedByValue {
			return nil, hadPod, deadline, after(fmt.Errorf("a volume with the name %s exists, and warren did not make it", name))
		}
		if gone != "" && cur.UID != gone {
			return nil, hadPod, deadline, nil
		}
		if gone == "" && opt.item == nil && mustRefuse(ref, cur.Labels) {
			return nil, hadPod, deadline, m.refuseFileObject(ref, errFileObject)
		}
		if opt.keep && old == nil {
			m.mu.Lock()
			m.stateLocked(name).kept = cur.Labels
			m.mu.Unlock()
			if opt.item == nil && !detached {
				detached = true
				// From here the files go away. If the client goes away, the
				// reset must still make the new volume. If not, the result
				// is a delete.
				request := ctx
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(context.WithoutCancel(request))
				defer cancel()
				defer context.AfterFunc(request, func() { time.AfterFunc(resetWait, cancel) })()
			}
		}
		switch {
		case cur.DeletionTimestamp != nil:
		case opt.item != nil && gone == "":
			// The request has the state of the read above. A change after
			// that read, for example by a different warren process, gives
			// a conflict, and the next pass reads the volume again. From the
			// request, the reset continues for Config.ResetVolumeWait, also
			// when Drain or the time limit ends ctx.
			deleteCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), m.cfg.ResetVolumeWait)
			err := pvcs.Delete(deleteCtx, name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{
				UID: &cur.UID, ResourceVersion: &cur.ResourceVersion,
			}})
			switch {
			case apierrors.IsConflict(err):
				cancel()
				continue
			case apierrors.IsNotFound(err):
				cancel()
				return nil, hadPod, time.Time{}, errNotDue
			case err != nil && m.volumeStays(deleteCtx, name, cur.UID):
				cancel()
				return nil, hadPod, time.Time{}, fmt.Errorf("delete the volume: %w", err)
			}
			// Without an error, or with an error after which the volume is
			// gone, in deletion, or replaced, the request deleted the
			// volume.
			defer cancel()
			ctx = deleteCtx
			deadline, _ = deleteCtx.Deadline()
			m.cfg.Metrics.VolumeDelete(opt.reason)
			m.cfg.Logger.Info("volume deleted", "log", "audit", "sandbox", name, "reason", opt.reason,
				"template", cur.Labels[LabelTemplate], "context", cur.Annotations[AnnotationContext],
				"schedule_time", d.UTC().Format(timeFormat))
		case opt.item == nil:
			conditions := &metav1.Preconditions{UID: &cur.UID}
			if ref.UserTemplate {
				// A file policy can start on the volume after the read above,
				// in a different process, and change its source. The request
				// then gets a conflict, and the next pass reads the volume
				// again.
				conditions.ResourceVersion = &cur.ResourceVersion
			}
			err := pvcs.Delete(ctx, name, metav1.DeleteOptions{Preconditions: conditions})
			if ref.UserTemplate && apierrors.IsConflict(err) {
				continue
			}
			if err != nil && !apierrors.IsNotFound(err) {
				// The context of the request can be at its end. That is a
				// possible cause of the error.
				readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
				stays := apierrors.IsConflict(err) || m.volumeStays(readCtx, name, cur.UID)
				cancel()
				if stays {
					return nil, hadPod, deadline, after(fmt.Errorf("delete the volume: %w", err))
				}
			}
			// As for a scheduled reset, the request deleted the volume also
			// with an error after which the volume does not stay.
			if !apierrors.IsNotFound(err) {
				m.cfg.Metrics.VolumeDelete(opt.reason)
				m.cfg.Logger.Info("volume deleted", "log", "audit", "sandbox", name, "reason", opt.reason,
					"template", cur.Labels[LabelTemplate], "context", cur.Annotations[AnnotationContext])
			}
		}
		gone, old = cur.UID, cur
		// Kubernetes removes the volume when no pod uses it.
		if err := wait(wake); err != nil {
			return nil, hadPod, deadline, after(err)
		}
	}
}

// volumeStays reports whether the volume with the UID uid is in the API
// server with no deletion time, after a delete request of that volume that
// gave an error. The API server can delete the volume and still give an
// error, for example when the time for the reply ends. A read that gives an
// error tells nothing, thus the function reads again each pollInterval until
// one read is successful or ctx ends. At the end of ctx it returns true: the
// next run of the reaper finds the volume due again if it stays, and a person
// can send the operation again.
func (m *Manager) volumeStays(ctx context.Context, name string, uid types.UID) bool {
	for {
		v, err := m.cfg.Client.CoreV1().PersistentVolumeClaims(m.cfg.Namespace).Get(ctx, name, metav1.GetOptions{})
		if err == nil {
			return v.UID == uid && v.DeletionTimestamp == nil
		}
		if apierrors.IsNotFound(err) {
			return false
		}
		timer := time.NewTimer(pollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return true
		case <-timer.C:
		}
	}
}

// resetItem is one entry of the queue of scheduled resets.
type resetItem struct {
	name   string    // the sandbox name. It is the key of the queue.
	volume bool      // true: the due object is the volume. false: it is the pod.
	uid    types.UID // the UID of the due object
	mark   string    // the value of its annotation reset-schedule
	since  time.Time // the value of policiesSince() in the reaper run
	// template is the label template of the object, for the warning and
	// the error of a failed entry. The object can be gone at that time.
	// This field is an addition to the five fields of the specification
	// (docs/specs/05-scheduled-reset.md, section 4.3.1).
	template string
}

// errNotDue means that a scheduled reset must not continue. No file went away.
var errNotDue = errors.New("the sandbox is not due for a scheduled reset")

// resetWorkers is the number of workers of the queue of scheduled resets,
// thus the maximum number of scheduled resets at the same time.
const resetWorkers = 4

// resetFailure is the record of the scheduled resets of one sandbox that
// failed in sequence.
type resetFailure struct {
	count int
	last  time.Time
}

// backoff returns the time after the last failure in which the reaper does
// not add the sandbox to the queue again.
func (f resetFailure) backoff() time.Duration {
	d := time.Minute << min(max(f.count-1, 0), 5)
	return min(d, 30*time.Minute)
}

// markClockSkew is the maximum time by which the time of a correct mark can
// be after the present time. Two warren processes can have clocks that are
// not equal.
const markClockSkew = time.Minute

// scheduleMark returns the mark of an object for a schedule, with the time
// t from which the schedule applies to the object.
func scheduleMark(s *schedule.Schedule, t time.Time) string {
	return s.String() + "|" + t.UTC().Format(timeFormat)
}

// markTime returns the time of a mark, if the mark is correct for the
// schedule at the time now. A mark is not correct when it has no valid form,
// when it has the text of a different schedule, or when its time is more
// than markClockSkew after now. Warren never uses such a mark as a time.
func markTime(mark string, s *schedule.Schedule, now time.Time) (time.Time, bool) {
	text, at, found := strings.Cut(mark, "|")
	if !found || s.None() || text != s.String() {
		return time.Time{}, false
	}
	t, err := time.Parse(timeFormat, at)
	if err != nil || t.Sub(now) > markClockSkew {
		return time.Time{}, false
	}
	return t, true
}

// deleteDelay reports whether the delete delay applies at the time now: the
// time of --volume-delete-delay after the policy time since.
func (m *Manager) deleteDelay(since, now time.Time) bool {
	return m.cfg.VolumeDeleteDelay > 0 && now.Sub(since) < m.cfg.VolumeDeleteDelay
}

// startResetWorkers starts the workers of the queue of scheduled resets.
// They end with ctx.
func (m *Manager) startResetWorkers(ctx context.Context) {
	for range resetWorkers {
		go m.resetWorker(ctx)
	}
}

// signalResetLocked wakes one worker. A full channel is not an error: a
// worker then has the signal already. The caller must hold m.mu.
func (m *Manager) signalResetLocked() {
	select {
	case m.resetWake <- struct{}{}:
	default:
	}
}

// resetWorker takes the entries of the queue, one at a time, until ctx
// ends.
func (m *Manager) resetWorker(ctx context.Context) {
	for {
		if item, resetCtx, ok := m.takeReset(ctx); ok {
			m.endReset(resetCtx, item, m.scheduledReset(resetCtx, item))
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-m.resetWake:
		}
	}
}

// takeReset takes the first entry of the queue. It returns false when the
// queue is empty, or when warren stops. The context of the reset ends after
// Config.ResetPodWait, or when Drain cancels it.
func (m *Manager) takeReset(ctx context.Context) (resetItem, context.Context, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ctx.Err() != nil || m.draining || len(m.resetQueue) == 0 {
		return resetItem{}, nil, false
	}
	item := m.resetQueue[0]
	m.resetQueue[0] = resetItem{}
	m.resetQueue = m.resetQueue[1:]
	resetCtx, cancel := context.WithTimeout(ctx, m.cfg.ResetPodWait)
	m.resetActive[item.name] = cancel
	// One signal wakes one worker. Wake the next worker for the next entry.
	if len(m.resetQueue) > 0 {
		m.signalResetLocked()
	}
	return item, resetCtx, true
}

// endReset ends an entry of the queue with the result of its reset, and
// writes the records of the result. The records come before the end of the
// entry: a caller that waits for the end of the entries finds them.
func (m *Manager) endReset(ctx context.Context, item resetItem, err error) {
	result := "failed"
	switch {
	case err == nil:
		result = "done"
	case errors.Is(err, errAfterDelete):
		// No object has the record of the sandbox now. No second try is
		// possible.
	case errors.Is(err, errNotDue) || errors.Is(ctx.Err(), context.Canceled):
		// Drain, or the end of Run, ended the context before the delete
		// request of the volume. The mark stays, and a subsequent run of the
		// reaper, also of the next warren process, adds the sandbox again.
		result = "dropped"
	}
	var failure resetFailure
	m.mu.Lock()
	switch {
	case result == "done":
		delete(m.resetFailures, item.name)
	case result == "failed" && !errors.Is(err, errAfterDelete):
		failure = m.resetFailures[item.name]
		failure.count++
		failure.last = m.now()
		m.resetFailures[item.name] = failure
	}
	m.mu.Unlock()

	m.cfg.Metrics.ScheduledReset(result)
	switch {
	case result == "dropped":
		m.cfg.Logger.Debug("a scheduled reset did not start", "sandbox", item.name)
	case errors.Is(err, errAfterDelete):
		m.cfg.Logger.Error("a scheduled reset deleted the files, but warren cannot make the empty volume. The sandbox is not in the instance list.",
			"sandbox", item.name, "template", item.template, "error", err.Error())
	case result == "failed":
		m.cfg.Logger.Warn("a scheduled reset did not complete. No file was deleted. Warren tries again.",
			"sandbox", item.name, "template", item.template, "error", err.Error(),
			"failures", failure.count, "wait", failure.backoff().String())
	}

	m.mu.Lock()
	cancel := m.resetActive[item.name]
	delete(m.resetActive, item.name)
	delete(m.resetQueued, item.name)
	m.wakeLocked()
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// scheduledReset does the scheduled reset of one entry of the queue. For a
// volume, it is the reset operation of the management API with more
// conditions. For a pod that has its home directory in the pod, it is the
// stop of the pod.
func (m *Manager) scheduledReset(ctx context.Context, item resetItem) error {
	if !item.volume {
		pod := m.pod(item.name)
		if pod == nil {
			return errNotDue
		}
		if _, due := m.resetDue(item, pod, m.now()); !due {
			return errNotDue
		}
		// The delete request has the UID of the pod. The function does not
		// wait for the end of the pod: the files go away with the pod.
		return m.deletePod(ctx, pod, "scheduled_reset", false)
	}
	v := m.volume(item.name)
	if v == nil {
		return errNotDue
	}
	// The annotation context-id comes from a request. The error texts do
	// not contain it.
	kind, value, err := scope.ParseContextID(v.Annotations[AnnotationContext])
	if err != nil {
		return errors.New("the annotation context-id of the volume is not valid")
	}
	ref := scope.Ref{TemplateID: v.Labels[LabelTemplate], Kind: kind, Value: value, UserTemplate: templateMade(v.Labels)}
	if ref.Name() != v.Name || string(ref.Kind) != v.Labels[LabelScope] {
		return errors.New("the volume does not agree with its labels and its annotation context-id")
	}
	return m.clear(ctx, ref, clearOptions{keep: true, reason: "scheduled_reset", item: &item})
}

// resetDue applies the conditions C1 to C7 to the object of an entry, with
// the policies of this time. With ok, d is the time D of the schedule
// (docs/specs/05-scheduled-reset.md, section 4.3.2).
func (m *Manager) resetDue(item resetItem, obj metav1.Object, now time.Time) (d time.Time, ok bool) {
	labels := obj.GetLabels()
	// Read the policy before the policy time. A change of the file writes
	// the time first, thus a policy of the new file comes with a new time.
	policyOf := m.podPolicy
	if item.volume {
		policyOf = m.volumePolicy
	}
	pol, status := policyOf(labels)
	found := status == policy.StatusUsable || status == policy.StatusBlocked
	since := m.policiesSince()
	m.mu.Lock()
	draining := m.draining
	m.mu.Unlock()
	mark, marked := obj.GetAnnotations()[AnnotationResetSchedule]
	switch {
	case draining: // C1
	case !since.Equal(item.since) || m.deleteDelay(since, now): // C2
	case obj.GetUID() != item.uid || obj.GetDeletionTimestamp() != nil: // C3
	case !marked || mark != item.mark: // C4
	case !found || string(pol.Scope) != labels[LabelScope]: // C5: the condition of orphan
	default:
		at, correct := markTime(mark, pol.Reset, now) // C6
		d = pol.Reset.Prev(now)
		if correct && d.After(at) { // C7
			return d, true
		}
	}
	return time.Time{}, false
}

// Drain stops the scheduled resets and the test of the network plugin for
// the stop of warren. From its call, the reaper starts no run and a worker
// takes no entry. Drain ends each reset that did not send the delete request
// of its volume. It also ends the test in progress, which then deletes its
// pod and its network policy, and no more test starts. Drain returns nil
// when no worker has an entry and the test ended. It returns the error of
// ctx when ctx ends first.
func (m *Manager) Drain(ctx context.Context) error {
	m.mu.Lock()
	m.draining = true
	for _, cancel := range m.resetActive {
		cancel()
	}
	tests := m.tests
	if m.stopTests != nil {
		m.stopTests()
	}
	m.mu.Unlock()
	if tests != nil {
		select {
		case <-tests:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	for {
		wake := m.waiter()
		m.mu.Lock()
		active := len(m.resetActive)
		m.mu.Unlock()
		if active == 0 {
			return nil
		}
		timer := time.NewTimer(pollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// WaitReady waits until a sandbox is ready. It returns earlier when the
// sandbox has no pod and no start request, when its pod failed, or when the
// context ends.
func (m *Manager) WaitReady(ctx context.Context, ref scope.Ref) {
	name := ref.Name()
	for {
		wake := m.waiter()
		pod := m.pod(name)
		m.mu.Lock()
		st := m.sandboxes[name]
		starting := st != nil && (st.starting || st.creating)
		m.mu.Unlock()
		if (pod == nil && !starting) || (pod != nil && (podReady(pod) || podTerminal(pod))) {
			return
		}
		timer := time.NewTimer(pollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// TemplateObjects returns the objects of a user template
// (docs/specs/06-writable-templates.md, sections 5.3 and 7.7): the pods and
// the volumes in the caches that have the template label with the ID and the
// source SourceTemplate, also in deletion, and the starts in progress for the
// template. The scope label has no effect. An object of a file policy with
// the ID does not count. It reads only the caches, and it changes nothing.
// The caller makes sure that the caches are complete.
func (m *Manager) TemplateObjects(id string) (pods, volumes, starts int) {
	return m.countObjects(id, false)
}

// ObjectsWithID is TemplateObjects for the objects of the two sources: of a
// user template and of a file policy with the ID.
func (m *Manager) ObjectsWithID(id string) (pods, volumes, starts int) {
	return m.countObjects(id, true)
}

// countObjects counts the objects with the template ID. With all, it counts
// the objects of the two sources. If not, it counts only the objects of the
// user template.
func (m *Manager) countObjects(id string, all bool) (pods, volumes, starts int) {
	if id == "" {
		return 0, 0, 0
	}
	for _, obj := range m.informer.GetStore().List() {
		if l := obj.(*corev1.Pod).Labels; l[LabelTemplate] == id && (all || templateMade(l)) {
			pods++
		}
	}
	for _, obj := range m.volumes.GetStore().List() {
		if l := obj.(*corev1.PersistentVolumeClaim).Labels; l[LabelTemplate] == id && (all || templateMade(l)) {
			volumes++
		}
	}
	now := m.now()
	m.mu.Lock()
	for _, st := range m.sandboxes {
		if st.template == id && (all || st.userTemplate) && (st.starting || (st.creating && now.Sub(st.createStart) < createStale)) {
			starts++
		}
	}
	m.mu.Unlock()
	return pods, volumes, starts
}

// deleteTemplatePass does one pass of step 2 of the delete of a user
// template (docs/specs/06-writable-templates.md, section 7.7). It stops each
// pod of the template with the reason template_deleted, and it sends the
// delete request of each volume of the template. It does not change an object
// of a file policy with the same ID. It never waits for the end
// of an object. It returns the objects that stay (TemplateObjects), and
// whether a delete request of a pod failed.
//
// A pass does not set the marks resetting and volumeBusy: these marks
// protect a sandbox that continues, and a sandbox of a template in deletion
// does not continue.
func (m *Manager) deleteTemplatePass(ctx context.Context, id string) (pods, volumes, starts int, failed bool) {
	// The stops of a pass are as the stops of a run of the reaper: the
	// notice to all leases first, then one wait, then the delete requests.
	var stops []*podStop
	for _, obj := range m.informer.GetStore().List() {
		pod := obj.(*corev1.Pod)
		if pod.Labels[LabelTemplate] != id || !templateMade(pod.Labels) || pod.DeletionTimestamp != nil {
			continue
		}
		if s := m.beginStop(ctx, pod, "template_deleted", false); s != nil {
			stops = append(stops, s)
		}
	}
	m.awaitNotice(ctx, stops)
	for _, s := range stops {
		// sendDelete writes the failure to the log. The next pass tries
		// again.
		if m.sendDelete(ctx, s) != nil {
			failed = true
		}
	}
	m.deleteTemplateVolumes(ctx, id)
	pods, volumes, starts = m.TemplateObjects(id)
	return pods, volumes, starts, failed
}

// deleteTemplateVolumes sends the delete request of each volume of a user
// template that has no deletion time, with the UID of the volume. It does
// not wait for the pod of a volume: Kubernetes removes a volume when no pod
// uses it. The delay of --volume-delete-delay does not apply: the delete of
// a template is an explicit operation of a person.
//
// Kubernetes accepts a second delete request for a volume in deletion: each
// volume has a finalizer. The cache can show a volume without the deletion
// time of a previous pass, or of a different process. Thus the request has
// the resource version of the cache also, and only a request that deleted
// the volume counts and writes the record.
func (m *Manager) deleteTemplateVolumes(ctx context.Context, id string) {
	for _, obj := range m.volumes.GetStore().List() {
		pvc := obj.(*corev1.PersistentVolumeClaim)
		if pvc.Labels[LabelTemplate] != id || !templateMade(pvc.Labels) || pvc.DeletionTimestamp != nil {
			continue
		}
		deleted, err := m.deleteTemplateVolume(ctx, pvc)
		switch {
		case deleted:
			m.cfg.Metrics.VolumeDelete("template_deleted")
			m.cfg.Logger.Info("volume deleted", "log", "audit", "sandbox", pvc.Name, "reason", "template_deleted",
				"template", id, "context", pvc.Annotations[AnnotationContext])
		case err != nil:
			m.cfg.Logger.Warn("cannot delete a volume of a user template in deletion. Warren tries again.",
				"sandbox", pvc.Name, "template", id, "error", errorText(err))
		}
	}
}

// deleteTemplateVolume sends the delete request of one volume of a user
// template, with the UID and the resource version of the cache. It reports
// whether the request deleted the volume. A volume that is gone, in
// deletion, or replaced is not an error: a reset, the reaper, or a
// different warren process works on the same volume. A volume that a file
// policy took after the read of the cache (adoptVolume) stays.
func (m *Manager) deleteTemplateVolume(ctx context.Context, pvc *corev1.PersistentVolumeClaim) (bool, error) {
	pvcs := m.cfg.Client.CoreV1().PersistentVolumeClaims(m.cfg.Namespace)
	uid, version := pvc.UID, pvc.ResourceVersion
	for attempt := 0; ; attempt++ {
		err := pvcs.Delete(ctx, pvc.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{
			UID: &uid, ResourceVersion: &version,
		}})
		switch {
		case err == nil:
			return true, nil
		case apierrors.IsNotFound(err):
			return false, nil
		case !apierrors.IsConflict(err):
			return false, err
		case attempt > 0:
			// The next pass reads the volume again.
			return false, nil
		}
		// A change after the read of the cache, for example a mark of the
		// reaper, also gives a conflict. Read the volume again.
		cur, err := pvcs.Get(ctx, pvc.Name, metav1.GetOptions{})
		switch {
		case apierrors.IsNotFound(err):
			return false, nil
		case err != nil:
			return false, err
		case cur.UID != uid || cur.DeletionTimestamp != nil || cur.Labels[LabelTemplate] != pvc.Labels[LabelTemplate] || !templateMade(cur.Labels):
			return false, nil
		}
		version = cur.ResourceVersion
	}
}

// maxErrorText is the maximum number of bytes of an error text of
// Kubernetes in a log record of the delete of a user template.
const maxErrorText = 256

// errorText returns the error text of Kubernetes for a log record, with a
// maximum of maxErrorText bytes (docs/specs/06-writable-templates.md,
// section 5.6).
func errorText(err error) string {
	text := err.Error()
	if len(text) > maxErrorText {
		text = text[:maxErrorText]
	}
	return text
}

// DeleteTemplate does step 2 of the delete of a user template for the
// management API (docs/specs/06-writable-templates.md, sections 5.4 and
// 7.7). It does passes until no object of the template stays, or until the
// context ends. Between two passes it waits for an event of a pod or a
// volume, or for pollInterval. After a delete request of a pod that failed,
// it always waits for pollInterval. It returns the numbers of the last pass.
// When a file policy gets the ID, it does no more pass: the volumes are then
// volumes of the file policy (refer to ownPolicy).
//
// It needs complete caches. If not, it returns backend.ErrNotReady.
func (m *Manager) DeleteTemplate(ctx context.Context, id string) (pods, volumes, starts int, err error) {
	if !m.Synced() {
		return 0, 0, 0, backend.ErrNotReady
	}
	for {
		// Get the channel before the pass: an event in the pass must wake
		// the wait.
		wake := m.waiter()
		if m.filePolicy(id) {
			pods, volumes, starts = m.TemplateObjects(id)
			return pods, volumes, starts, nil
		}
		var failed bool
		pods, volumes, starts, failed = m.deleteTemplatePass(ctx, id)
		if pods+volumes+starts == 0 {
			return 0, 0, 0, nil
		}
		if failed {
			// The failed request closed the channel of this call. A nil
			// channel never wakes the wait.
			wake = nil
		}
		timer := time.NewTimer(pollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return pods, volumes, starts, nil
		case <-wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}
