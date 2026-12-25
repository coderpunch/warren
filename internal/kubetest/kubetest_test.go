package kubetest

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
)

// Each write gives a new resource version. An update with an old version,
// a merge patch with an old version, and a delete with a wrong UID get the
// status 409. A delete of an object with a finalizer sets the deletion
// time.
func TestStrict(t *testing.T) {
	client := fake.NewSimpleClientset()
	var conflicts atomic.Int64
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s := NewStrict(client, corev1.SchemeGroupVersion.WithResource("configmaps"), Options{Conflicts: &conflicts, Now: func() time.Time { return now }})
	ctx := context.Background()
	maps := client.CoreV1().ConfigMaps("ns")

	made, err := maps.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "a", UID: "uid-a"}, Data: map[string]string{"k": "1"}}, metav1.CreateOptions{})
	if err != nil || made.ResourceVersion != "1" {
		t.Fatalf("Create = %v, %v, want the version 1", made, err)
	}
	made.Data["k"] = "2"
	changed, err := maps.Update(ctx, made, metav1.UpdateOptions{})
	if err != nil || changed.ResourceVersion != "2" {
		t.Fatalf("Update = %v, %v, want the version 2", changed, err)
	}
	if _, err := maps.Update(ctx, made, metav1.UpdateOptions{}); !apierrors.IsConflict(err) {
		t.Errorf("Update with an old version: %v, want 409", err)
	}
	if _, err := maps.Patch(ctx, "a", types.MergePatchType, []byte(`{"metadata":{"resourceVersion":"1"}}`), metav1.PatchOptions{}); !apierrors.IsConflict(err) {
		t.Errorf("patch with an old version: %v, want 409", err)
	}
	patched, err := maps.Patch(ctx, "a", types.MergePatchType, []byte(`{"data":{"k":null,"n":"3"}}`), metav1.PatchOptions{})
	if err != nil || patched.ResourceVersion != "3" || patched.Data["n"] != "3" || patched.Data["k"] != "" {
		t.Errorf("merge patch = %+v, %v", patched, err)
	}
	if _, err := maps.Patch(ctx, "a", types.StrategicMergePatchType, []byte(`{}`), metav1.PatchOptions{}); err == nil {
		t.Error("a strategic merge patch gave no error")
	}
	wrong := types.UID("uid-b")
	if err := maps.Delete(ctx, "a", metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &wrong}}); !apierrors.IsConflict(err) {
		t.Errorf("Delete with a wrong UID: %v, want 409", err)
	}
	old := "1"
	if err := maps.Delete(ctx, "a", metav1.DeleteOptions{Preconditions: &metav1.Preconditions{ResourceVersion: &old}}); !apierrors.IsConflict(err) {
		t.Errorf("Delete with an old version: %v, want 409", err)
	}
	if n := conflicts.Load(); n != 4 {
		t.Errorf("%d conflicts, want 4", n)
	}

	held := s.Stored("ns", "a").(*corev1.ConfigMap)
	held.Finalizers = []string{"example.test/hold"}
	if err := s.Store(held); err != nil {
		t.Fatal(err)
	}
	right := types.UID("uid-a")
	if err := maps.Delete(ctx, "a", metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &right}}); err != nil {
		t.Fatal(err)
	}
	got := s.Stored("ns", "a").(*corev1.ConfigMap)
	if got.DeletionTimestamp == nil || !got.DeletionTimestamp.Time.Equal(now) {
		t.Errorf("an object with a finalizer after Delete: %+v, want the deletion time", got.ObjectMeta)
	}
	got.Finalizers = nil
	if err := s.Store(got); err != nil {
		t.Fatal(err)
	}
	if err := maps.Delete(ctx, "a", metav1.DeleteOptions{}); err != nil || s.Stored("ns", "a") != nil {
		t.Errorf("Delete with no finalizer: %v, the object stays: %v", err, s.Stored("ns", "a") != nil)
	}
}
