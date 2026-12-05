// Package kubetest has helpers for tests that use the simulated cluster of
// client-go (k8s.io/client-go/kubernetes/fake). It is only for tests.
package kubetest

import (
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"sync/atomic"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

// Options configures Strict.
type Options struct {
	// Versions gives the resource versions. Tests that make more than one
	// resource strict can give one counter to all resources. Nil gives the
	// resource a counter of its own.
	Versions *atomic.Int64
	// Conflicts counts the requests that got the status 409. It can be
	// nil.
	Conflicts *atomic.Int64
	// Now gives the deletion time of an object with a finalizer. Nil means
	// time.Now.
	Now func() time.Time
}

// Strict makes the simulated API server do for one resource what the API
// server of Kubernetes does, and what the simulated cluster of client-go
// does not do:
//
//   - Each write gives the object a new resource version.
//   - An update or a merge patch with a resource version that is not the
//     current version gets the status 409. An update with no resource
//     version has no condition.
//   - A delete with a UID or a resource version that is not the current one
//     gets the status 409.
//   - A delete of an object that has a finalizer sets the deletion time. The
//     object stays until a test removes it.
//
// Without these rules, a test cannot find a write that lost its condition.
type Strict struct {
	client    *fake.Clientset
	resource  schema.GroupVersionResource
	versions  *atomic.Int64
	conflicts *atomic.Int64
	now       func() time.Time
}

// NewStrict adds the reactors of Strict for one resource to the simulated
// client. Call it before the test adds other reactors for the resource
// that must see the result: a reactor that the test adds later comes
// first.
func NewStrict(client *fake.Clientset, resource schema.GroupVersionResource, o Options) *Strict {
	s := &Strict{client: client, resource: resource, versions: o.Versions, conflicts: o.Conflicts, now: o.Now}
	if s.versions == nil {
		s.versions = new(atomic.Int64)
	}
	if s.now == nil {
		s.now = time.Now
	}
	name := resource.Resource
	client.PrependReactor("create", name, s.create)
	client.PrependReactor("update", name, s.update)
	client.PrependReactor("patch", name, s.patch)
	client.PrependReactor("delete", name, s.delete)
	return s
}

// Stored returns a copy of the object that the simulated API server has,
// or nil. It does not use the client: a reactor cannot call the client.
func (s *Strict) Stored(namespace, name string) runtime.Object {
	obj, err := s.client.Tracker().Get(s.resource, namespace, name)
	if err != nil {
		return nil
	}
	return obj.DeepCopyObject()
}

// Store writes an object to the simulated API server with a new resource
// version. The object must exist.
func (s *Strict) Store(obj runtime.Object) error {
	m, err := meta.Accessor(obj)
	if err != nil {
		return err
	}
	m.SetResourceVersion(s.next())
	return s.client.Tracker().Update(s.resource, obj, m.GetNamespace())
}

// next returns a new resource version.
func (s *Strict) next() string { return strconv.FormatInt(s.versions.Add(1), 10) }

func (s *Strict) conflict(name, text string) error {
	if s.conflicts != nil {
		s.conflicts.Add(1)
	}
	return apierrors.NewConflict(s.resource.GroupResource(), name, errors.New(text))
}

// current returns the stored object of an action and its metadata, or nil.
func (s *Strict) current(namespace, name string) (runtime.Object, metav1.Object) {
	obj := s.Stored(namespace, name)
	if obj == nil {
		return nil, nil
	}
	m, err := meta.Accessor(obj)
	if err != nil {
		return nil, nil
	}
	return obj, m
}

func (s *Strict) create(action k8stesting.Action) (bool, runtime.Object, error) {
	if m, err := meta.Accessor(action.(k8stesting.CreateAction).GetObject()); err == nil {
		m.SetResourceVersion(s.next())
	}
	return false, nil, nil
}

func (s *Strict) update(action k8stesting.Action) (bool, runtime.Object, error) {
	m, err := meta.Accessor(action.(k8stesting.UpdateAction).GetObject())
	if err != nil {
		return false, nil, nil
	}
	_, cur := s.current(action.GetNamespace(), m.GetName())
	if cur == nil {
		return false, nil, nil
	}
	if v := m.GetResourceVersion(); v != "" && v != cur.GetResourceVersion() {
		return true, nil, s.conflict(m.GetName(), "the object has been modified")
	}
	m.SetResourceVersion(s.next())
	return false, nil, nil
}

func (s *Strict) patch(action k8stesting.Action) (bool, runtime.Object, error) {
	p := action.(k8stesting.PatchAction)
	obj, cur := s.current(action.GetNamespace(), p.GetName())
	if cur == nil {
		return false, nil, nil
	}
	if p.GetPatchType() != types.MergePatchType {
		return true, nil, errors.New("the simulated API server has only the merge patch for this resource")
	}
	var change map[string]any
	if err := json.Unmarshal(p.GetPatch(), &change); err != nil {
		return true, nil, err
	}
	if m, ok := change["metadata"].(map[string]any); ok {
		if version, ok := m["resourceVersion"]; ok && version != cur.GetResourceVersion() {
			return true, nil, s.conflict(cur.GetName(), "the object has been modified")
		}
	}
	raw, _ := json.Marshal(obj)
	var object map[string]any
	_ = json.Unmarshal(raw, &object)
	MergeJSON(object, change)
	raw, _ = json.Marshal(object)
	// A new object of the same type: an unmarshal into the old object
	// would keep the fields that the patch removed.
	next := reflect.New(reflect.TypeOf(obj).Elem()).Interface().(runtime.Object)
	if err := json.Unmarshal(raw, next); err != nil {
		return true, nil, err
	}
	if err := s.Store(next); err != nil {
		return true, nil, err
	}
	return true, next, nil
}

func (s *Strict) delete(action k8stesting.Action) (bool, runtime.Object, error) {
	del := action.(k8stesting.DeleteAction)
	obj, cur := s.current(action.GetNamespace(), del.GetName())
	if cur == nil {
		return false, nil, nil
	}
	if pre := del.GetDeleteOptions().Preconditions; pre != nil {
		if pre.UID != nil && *pre.UID != cur.GetUID() {
			return true, nil, s.conflict(cur.GetName(), "the UID in the precondition is not the UID of the object")
		}
		if pre.ResourceVersion != nil && *pre.ResourceVersion != cur.GetResourceVersion() {
			return true, nil, s.conflict(cur.GetName(), "the resource version in the precondition is not the version of the object")
		}
	}
	if len(cur.GetFinalizers()) > 0 {
		if cur.GetDeletionTimestamp() == nil {
			now := metav1.NewTime(s.now())
			cur.SetDeletionTimestamp(&now)
			if err := s.Store(obj); err != nil {
				return true, nil, err
			}
		}
		return true, nil, nil
	}
	return false, nil, nil
}

// MergeJSON applies a JSON merge patch (RFC 7386) to an object.
func MergeJSON(object, patch map[string]any) {
	for key, value := range patch {
		part, isObject := value.(map[string]any)
		switch {
		case value == nil:
			delete(object, key)
		case isObject:
			target, ok := object[key].(map[string]any)
			if !ok {
				target = map[string]any{}
				object[key] = target
			}
			MergeJSON(target, part)
		default:
			object[key] = value
		}
	}
}
