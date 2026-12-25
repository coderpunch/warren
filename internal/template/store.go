package template

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"

	"github.com/coderpunch/warren/internal/policy"
)

// Errors of the write methods of Store.
var (
	// ErrExists means that Kubernetes has a ConfigMap with the name.
	ErrExists = errors.New("template: a ConfigMap with the name exists")
	// ErrConflict means that the ConfigMap changed after the caller read
	// it.
	ErrConflict = errors.New("template: the ConfigMap changed")
	// ErrNotFound means that the cache has no ConfigMap for the ID.
	ErrNotFound = errors.New("template: no ConfigMap for the ID")
	// ErrDeleting means that the template is in deletion: the ConfigMap
	// has the annotation AnnotationDeleting from before the call.
	ErrDeleting = errors.New("template: the template is in deletion")
	// errID means that a text is not a template ID.
	errID = errors.New("template: the ID is not a UUID in lower-case letters")
)

// maxErrorText is the maximum number of bytes of an error text of
// Kubernetes in a log record.
const maxErrorText = 256

// maxShown is the number of resource versions of an ID that the store keeps
// in the list shown.
const maxShown = 16

// maxGone is the number of UIDs of deleted objects that the store keeps in
// the list gone.
const maxGone = 1024

// checkTimeout is the maximum time of the read that examines whether a
// failed write of the annotation AnnotationDeleting is in Kubernetes.
const checkTimeout = 5 * time.Second

// StoreConfig configures a Store.
type StoreConfig struct {
	Client kubernetes.Interface
	// Namespace is the sandbox namespace.
	Namespace string
	Logger    *slog.Logger
	// Now gives the time. Tests change it. Nil means time.Now.
	Now func() time.Time
}

// Store is the template cache: a copy of the ConfigMaps of the user
// templates in memory, with an informer (docs/specs/06-writable-templates.md,
// section 7.2). It keeps the result of Rules.Policy for each ConfigMap.
// Thus a read is a read of memory.
//
// The informer owns its cache. A late event of an older version replaces a
// newer object there. Thus the store keeps the objects that this process
// wrote in a second map, own, until the informer shows them. A read after a
// write in the same process sees the write.
type Store struct {
	client       kubernetes.Interface
	namespace    string
	logger       *slog.Logger
	now          func() time.Time
	factory      informers.SharedInformerFactory
	registration cache.ResourceEventHandlerRegistration

	mu    sync.Mutex
	rules Rules
	// seen has the last object of the informer for each ID.
	seen map[string]*corev1.ConfigMap
	// own has the objects that this process wrote and that the informer
	// did not show.
	own map[string]*ownWrite
	// shown has the last resource versions that the informer showed for
	// each ID, in the sequence of the events. It has a maximum of maxShown
	// versions.
	shown map[string][]string
	// gone has the UIDs of the last objects that the informer removed. It
	// has a maximum of maxGone UIDs.
	gone []types.UID
	// entries has the entry of each ID, from the object of own or of seen.
	entries map[string]Entry
	// marked has the time when this process saw the annotation
	// AnnotationDeleting first, for each ID.
	marked map[string]time.Time
	// ignored has the names of ConfigMaps with no valid ID that the store
	// wrote to the log.
	ignored map[string]bool
}

// ownWrite is the last object that this process wrote for one ID, as the
// API server returned it, and the resource versions of the writes of this
// process that the informer did not show, in the sequence of the writes.
type ownWrite struct {
	object   *corev1.ConfigMap
	versions []string
}

// NewStore makes a store with the template rules of the start. Call Run to
// start the informer.
func NewStore(cfg StoreConfig, r Rules) (*Store, error) {
	if cfg.Client == nil || cfg.Namespace == "" {
		return nil, errors.New("template: client and namespace are necessary")
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	s := &Store{
		client:    cfg.Client,
		namespace: cfg.Namespace,
		logger:    cfg.Logger,
		now:       cfg.Now,
		rules:     r,
		seen:      map[string]*corev1.ConfigMap{},
		own:       map[string]*ownWrite{},
		shown:     map[string][]string{},
		entries:   map[string]Entry{},
		marked:    map[string]time.Time{},
		ignored:   map[string]bool{},
	}
	s.factory = informers.NewSharedInformerFactoryWithOptions(cfg.Client, 0,
		informers.WithNamespace(cfg.Namespace),
		informers.WithTweakListOptions(func(o *metav1.ListOptions) { o.LabelSelector = Selector }))
	informer := s.factory.Core().V1().ConfigMaps().Informer()
	// After the first list, a broken watch keeps the last content. No
	// template goes away from the cache because of a fault.
	if err := informer.SetWatchErrorHandler(s.watchFailed); err != nil {
		return nil, err
	}
	reg, err := informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    s.changed,
		UpdateFunc: func(_, obj any) { s.changed(obj) },
		DeleteFunc: s.deleted,
	})
	if err != nil {
		return nil, err
	}
	s.registration = reg
	return s, nil
}

// Run starts the informer. It selects the ConfigMaps of the sandbox
// namespace with the label warren.coderpunch.io/kind=template. It does not
// wait: the informer stops when the context ends.
func (s *Store) Run(ctx context.Context) {
	s.factory.Start(ctx.Done())
}

// Synced reports whether the informer has its first complete list, and the
// store has each object of it.
func (s *Store) Synced() bool { return s.registration.HasSynced() }

// watchFailed writes each failure of the list or the watch to the log. The
// end of a watch is not a failure.
func (s *Store) watchFailed(_ *cache.Reflector, err error) {
	if errors.Is(err, io.EOF) || errors.Is(err, context.Canceled) || apierrors.IsResourceExpired(err) || apierrors.IsGone(err) {
		return
	}
	s.logger.Error("the watch of the ConfigMaps of the user templates failed", "error", truncate(err.Error(), maxErrorText))
}

// truncate cuts a text to a maximum number of bytes.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// record is one log record. The store writes the records after it releases
// its lock.
type record struct {
	level slog.Level
	msg   string
	args  []any
}

func (s *Store) write(records []record) {
	for _, r := range records {
		s.logger.Log(context.Background(), r.level, r.msg, r.args...)
	}
}

// changed takes an object of the informer.
func (s *Store) changed(obj any) {
	cm, ok := obj.(*corev1.ConfigMap)
	if !ok {
		return
	}
	id, ok := idOf(cm.Name)
	if !ok {
		s.ignore(cm.Name)
		return
	}
	// A real API server sends a delete event for an object that loses the
	// label. The simulated cluster of client-go does not filter a watch.
	if cm.Labels[LabelKind] != KindValue {
		s.forget(id, cm.UID)
		return
	}
	s.mu.Lock()
	prev := s.seen[id]
	if prev != nil && prev.UID != cm.UID {
		// A new list after a broken watch shows no delete event for an
		// object that has a new object with the same name.
		s.addGone(prev.UID)
	}
	s.seen[id] = cm
	if prev == nil || prev.ResourceVersion != cm.ResourceVersion {
		shown := append(s.shown[id], cm.ResourceVersion)
		if len(shown) > maxShown {
			shown = slices.Clone(shown[len(shown)-maxShown:])
		}
		s.shown[id] = shown
	}
	// A new list after a broken watch gives an object again. Only a new
	// version changes the writes of this process.
	if item := s.own[id]; item != nil && (prev == nil || prev.ResourceVersion != cm.ResourceVersion) {
		if i := slices.Index(item.versions, cm.ResourceVersion); i >= 0 {
			item.versions = item.versions[i+1:]
			if len(item.versions) == 0 {
				delete(s.own, id)
			}
		} else {
			// A different writer changed the object.
			delete(s.own, id)
		}
	}
	records := s.rebuild(id)
	s.mu.Unlock()
	s.write(records)
}

// ignore writes one log record for a ConfigMap with the label and a name
// that gives no template ID. The name has the form of an object name, and
// it is not text of a user of the management API.
func (s *Store) ignore(name string) {
	s.mu.Lock()
	first := !s.ignored[name]
	s.ignored[name] = true
	s.mu.Unlock()
	if first {
		s.logger.Warn("a ConfigMap with the label of a user template has a name that gives no template ID. Warren ignores it.",
			"configmap", truncate(name, 253), "label", Selector)
	}
}

// deleted takes the delete event of the informer.
func (s *Store) deleted(obj any) {
	if tomb, ok := obj.(cache.DeletedFinalStateUnknown); ok {
		obj = tomb.Obj
	}
	cm, ok := obj.(*corev1.ConfigMap)
	if !ok {
		return
	}
	if id, ok := idOf(cm.Name); ok {
		s.forget(id, cm.UID)
	}
}

// addGone keeps the UID of an object that the informer removed. The caller
// holds the lock.
func (s *Store) addGone(uid types.UID) {
	s.gone = append(s.gone, uid)
	if len(s.gone) > maxGone {
		s.gone = slices.Clone(s.gone[len(s.gone)-maxGone:])
	}
}

// forget removes an ID from the cache. uid is the UID of its object.
func (s *Store) forget(id string, uid types.UID) {
	s.mu.Lock()
	s.addGone(uid)
	delete(s.seen, id)
	delete(s.own, id)
	delete(s.shown, id)
	records := s.rebuild(id)
	s.mu.Unlock()
	s.write(records)
}

// notFound removes the write of this process for an object that the API
// server does not have. After a gap in the watch, no event of the informer
// removes it. An object that the informer has goes away with its delete
// event.
func (s *Store) notFound(id string, uid types.UID) {
	s.mu.Lock()
	var records []record
	if item := s.own[id]; item != nil && item.object.UID == uid && s.seen[id] == nil {
		delete(s.own, id)
		records = s.rebuild(id)
	}
	s.mu.Unlock()
	s.write(records)
}

// object returns the object of an ID: the object of own, or the object of
// the informer. The caller holds the lock. The caller must not change the
// result.
func (s *Store) object(id string) *corev1.ConfigMap {
	if item := s.own[id]; item != nil {
		return item.object
	}
	return s.seen[id]
}

// rebuild makes the entry of an ID again. The caller holds the lock. It
// returns the log records for a new status.
func (s *Store) rebuild(id string) []record {
	cm := s.object(id)
	prev, had := s.entries[id]
	if cm == nil {
		delete(s.entries, id)
		delete(s.marked, id)
		return nil
	}
	if _, ok := cm.Annotations[AnnotationDeleting]; ok {
		if _, ok := s.marked[id]; !ok {
			s.marked[id] = s.now()
		}
	} else {
		delete(s.marked, id)
	}
	e, cause, field := s.entry(id, cm)
	s.entries[id] = e
	if had && prev.Status == e.Status {
		return nil
	}
	switch e.Status {
	case policy.StatusHeld:
		return []record{{slog.LevelError, "warren cannot read a user template. No person can use it until an administrator corrects or deletes its ConfigMap.",
			[]any{"template", id, "cause", cause}}}
	case policy.StatusBlocked:
		return []record{{slog.LevelWarn, "a user template does not agree with the template rules. It cannot start a sandbox, and its sandboxes continue.",
			[]any{"template", id, "field", field}}}
	}
	return nil
}

// entry makes the entry of a ConfigMap (the table "The status of an entry"
// of section 7.2). For a held template it also gives the cause, and for a
// blocked template the field.
func (s *Store) entry(id string, cm *corev1.ConfigMap) (e Entry, cause, field string) {
	e = Entry{ID: id, Version: cm.ResourceVersion}
	if _, ok := cm.Annotations[AnnotationDeleting]; ok {
		e.Status = policy.StatusDeleting
		e.Data, _ = decode(cm)
		return e, "", ""
	}
	d, cause := decode(cm)
	if cause != "" {
		e.Status, e.Policy = policy.StatusHeld, s.rules.Base(id)
		return e, cause, ""
	}
	p, v := s.rules.Policy(id, d)
	switch {
	case v != nil && v.Held:
		e.Status, e.Policy = policy.StatusHeld, s.rules.Base(id)
		return e, "the field " + v.Field + " violates its rule", ""
	case v != nil:
		p.Blocked = v.Text
		e.Status, e.Data, e.Policy = policy.StatusBlocked, d, p
		return e, "", v.Field
	}
	e.Status, e.Data, e.Policy = policy.StatusUsable, d, p
	return e, "", ""
}

// SetRules gives the store new template rules. The store makes each entry
// again.
func (s *Store) SetRules(r Rules) {
	s.mu.Lock()
	s.rules = r
	ids := map[string]bool{}
	for id := range s.seen {
		ids[id] = true
	}
	for id := range s.own {
		ids[id] = true
	}
	var records []record
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		records = append(records, s.rebuild(id)...)
	}
	s.mu.Unlock()
	s.write(records)
}

// Get returns the entry of an ID, in each status. It reads only the cache.
// The result shares no data with the cache.
func (s *Store) Get(id string) (Entry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[id]
	if !ok {
		return Entry{}, false
	}
	return e.clone(), true
}

// List returns each entry, in each status, in the order of the IDs. It
// reads only the cache.
func (s *Store) List() []Entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Entry, 0, len(s.entries))
	for _, id := range slices.Sorted(maps.Keys(s.entries)) {
		out = append(out, s.entries[id].clone())
	}
	return out
}

// Deleting returns the IDs of the templates in deletion. The value is the
// time of the annotation AnnotationDeleting. For a value that is not a time
// in the form of RFC 3339, it is the time when this process saw the
// annotation first. It reads only the cache.
func (s *Store) Deleting() map[string]time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]time.Time{}
	for id, first := range s.marked {
		cm := s.object(id)
		if cm == nil {
			continue
		}
		if t, err := time.Parse(time.RFC3339, cm.Annotations[AnnotationDeleting]); err == nil {
			out[id] = t
		} else {
			out[id] = first
		}
	}
	return out
}

// current returns a copy of the object of an ID, or nil.
func (s *Store) current(id string) *corev1.ConfigMap {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cm := s.object(id); cm != nil {
		return cm.DeepCopy()
	}
	return nil
}

// wrote keeps an object that this process wrote, and returns its entry.
// base is the resource version that the write replaced, or empty for a
// create.
func (s *Store) wrote(id, base string, cm *corev1.ConfigMap) Entry {
	s.mu.Lock()
	if !s.passed(id, base, cm) {
		item := s.own[id]
		if item == nil {
			item = &ownWrite{}
			s.own[id] = item
		}
		item.object = cm
		item.versions = append(item.versions, cm.ResourceVersion)
	}
	records := s.rebuild(id)
	e := s.entries[id]
	if have := s.object(id); have == nil || have.UID != cm.UID {
		// The object is gone, or a new object has its name. The caller gets
		// the data that it wrote.
		e, _, _ = s.entry(id, cm)
	}
	e = e.clone()
	s.mu.Unlock()
	s.write(records)
	return e
}

// passed reports whether the informer showed a write of this process, a
// version of the object after that write, or the delete of the object. The
// informer can show them before the call of the write returns. An item of
// own for such a write would stay with no end: no later event removes it.
// The caller holds the lock.
//
// The informer shows the versions of an object in their sequence. A create
// gives the first version of an object (its UID). A write with the version
// base gives the version that comes directly after base. Thus the version
// of the informer comes after the write in two cases: the object of the
// informer has the UID of a create and a different version, or the
// informer showed base and then a different version.
func (s *Store) passed(id, base string, cm *corev1.ConfigMap) bool {
	shown := s.shown[id]
	if slices.Contains(shown, cm.ResourceVersion) {
		return true
	}
	seen := s.seen[id]
	// An object that gets its label again has the UID of a removed object.
	if cm.UID != "" && (seen == nil || seen.UID != cm.UID) && slices.Contains(s.gone, cm.UID) {
		return true
	}
	if seen == nil || cm.UID == "" || seen.UID != cm.UID || seen.ResourceVersion == base {
		return false
	}
	return base == "" || slices.Contains(shown, base)
}

// Create makes the ConfigMap of a new template. The caller examines the
// data with Rules.Policy first: the store never writes data that violates
// the rules. ErrExists means that Kubernetes has a ConfigMap with the name.
func (s *Store) Create(ctx context.Context, id string, d Data) (Entry, error) {
	if !ValidID(id) {
		return Entry{}, errID
	}
	content, err := encode(d)
	if err != nil {
		return Entry{}, err
	}
	out, err := s.client.CoreV1().ConfigMaps(s.namespace).Create(ctx, newObject(s.namespace, id, content), metav1.CreateOptions{})
	switch {
	case apierrors.IsAlreadyExists(err):
		return Entry{}, ErrExists
	case err != nil:
		return Entry{}, err
	}
	return s.wrote(id, "", out), nil
}

// Update writes new data with the resource version that the caller read.
// ErrConflict means that the object changed. ErrNotFound means that the
// cache has no object for the ID, or that Kubernetes has none.
func (s *Store) Update(ctx context.Context, id, version string, d Data) (Entry, error) {
	cm := s.current(id)
	if cm == nil {
		return Entry{}, ErrNotFound
	}
	content, err := encode(d)
	if err != nil {
		return Entry{}, err
	}
	cm.ResourceVersion = version
	if cm.Labels == nil {
		cm.Labels = map[string]string{}
	}
	cm.Labels[LabelManagedBy], cm.Labels[LabelKind] = ManagedByValue, KindValue
	cm.Data = map[string]string{DataKey: content}
	return s.update(ctx, id, cm)
}

// update sends an update request. The resource version of cm is the
// version that the write replaces.
func (s *Store) update(ctx context.Context, id string, cm *corev1.ConfigMap) (Entry, error) {
	base := cm.ResourceVersion
	out, err := s.client.CoreV1().ConfigMaps(s.namespace).Update(ctx, cm, metav1.UpdateOptions{})
	switch {
	case apierrors.IsConflict(err):
		return Entry{}, ErrConflict
	case apierrors.IsNotFound(err):
		s.notFound(id, cm.UID)
		return Entry{}, ErrNotFound
	case err != nil:
		return Entry{}, err
	}
	return s.wrote(id, base, out), nil
}

// MarkDeleting writes the annotation AnnotationDeleting with the time of
// this call (step 1 of section 5.4). For a template that has the
// annotation, it writes nothing and returns ErrDeleting. For a conflict of
// the resource version, it reads the ConfigMap from Kubernetes again and
// tries one more time. For a different error of the write, it examines
// whether Kubernetes stored the annotation.
func (s *Store) MarkDeleting(ctx context.Context, id string) error {
	cm := s.current(id)
	if cm == nil {
		return ErrNotFound
	}
	for attempt := 0; ; attempt++ {
		if _, ok := cm.Annotations[AnnotationDeleting]; ok {
			return ErrDeleting
		}
		if cm.Annotations == nil {
			cm.Annotations = map[string]string{}
		}
		cm.Annotations[AnnotationDeleting] = s.now().UTC().Format(time.RFC3339)
		_, err := s.update(ctx, id, cm)
		if err != nil && !errors.Is(err, ErrConflict) && !errors.Is(err, ErrNotFound) {
			return s.examineMark(ctx, id, cm, err)
		}
		if !errors.Is(err, ErrConflict) || attempt > 0 {
			return err
		}
		if cm, err = s.client.CoreV1().ConfigMaps(s.namespace).Get(ctx, ObjectName(id), metav1.GetOptions{}); err != nil {
			if apierrors.IsNotFound(err) {
				return ErrNotFound
			}
			return err
		}
	}
}

// examineMark examines a write of the annotation AnnotationDeleting that
// returned the error cause. Kubernetes can store a write and answer with an
// error, for example a timeout. The delete then starts, thus the caller
// must not report that nothing changed. sent is the object of the write.
// The read does not depend on the context of the request: a request that
// ended can be the cause of the error.
func (s *Store) examineMark(ctx context.Context, id string, sent *corev1.ConfigMap, cause error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), checkTimeout)
	defer cancel()
	cm, err := s.client.CoreV1().ConfigMaps(s.namespace).Get(ctx, sent.Name, metav1.GetOptions{})
	if err != nil || cm.UID != sent.UID {
		return cause
	}
	switch mark, ok := cm.Annotations[AnnotationDeleting]; {
	case !ok:
		return cause
	case mark != sent.Annotations[AnnotationDeleting]:
		// A different call wrote the annotation.
		return ErrDeleting
	}
	s.wrote(id, sent.ResourceVersion, cm)
	return nil
}

// Remove deletes the ConfigMap of an ID, with the UID of the object in the
// cache. The status "not found" is a success. Remove adds no write of this
// process: the entry goes away when the informer shows the delete.
func (s *Store) Remove(ctx context.Context, id string) error {
	cm := s.current(id)
	if cm == nil {
		return nil
	}
	uid := cm.UID
	err := s.client.CoreV1().ConfigMaps(s.namespace).Delete(ctx, cm.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}})
	switch {
	case err == nil:
		return nil
	case apierrors.IsNotFound(err):
		s.notFound(id, uid)
		return nil
	case apierrors.IsConflict(err):
		return ErrConflict
	}
	return err
}

// clone returns a copy of e that shares no data with e.
func (e Entry) clone() Entry {
	e.Data = e.Data.clone()
	e.Policy.Users = slices.Clone(e.Policy.Users)
	e.Policy.Spec = e.Policy.Spec.Clone()
	return e
}
