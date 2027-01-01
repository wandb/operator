package controller

import (
	"testing"

	"github.com/stretchr/testify/require"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/reconciler"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestBufstreamInputRequests(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, v2.AddToScheme(scheme))
	instance := &v2.BufstreamInstance{
		ObjectMeta: metav1.ObjectMeta{Namespace: "brokers", Name: "events"},
		Spec: v2.BufstreamInstanceSpec{
			InstanceInputs:   v2.InstanceInputs{Phase: v2.InstanceActive, ObjectStoreUID: "store-id", ObjectStoreNamespace: "storage", ObjectStoreName: "files"},
			ImagePullSecrets: []corev1.LocalObjectReference{{Name: "pull"}},
		},
		Status: v2.InstanceStatus{Resources: map[string]types.UID{
			"Application/events-etcd":                  "app-id",
			"StatefulSet/events-etcd":                  "sts-id",
			"PersistentVolumeClaim/data-events-etcd-0": "claim-id",
		}},
	}
	retired := instance.DeepCopy()
	retired.Name, retired.Spec.Phase = "retired", v2.InstanceRetired
	detached := instance.DeepCopy()
	detached.Name, detached.Status.Released = "detached", v2.DetachOnDelete
	cache := fake.NewClientBuilder().WithScheme(scheme).
		WithIndex(&v2.BufstreamInstance{}, instanceInputIndex, instanceInputs).
		WithObjects(instance, retired, detached).Build()
	requests := inputRequests(cache, "BufstreamInstance")
	want := []ctrl.Request{{NamespacedName: client.ObjectKeyFromObject(instance)}}
	// A Secret in the store's namespace may rotate with no store status change.
	for _, target := range []client.Object{
		&v2.ObjectStoreInstance{ObjectMeta: metav1.ObjectMeta{Namespace: "storage", Name: "files", UID: "store-id"}},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "storage", Name: "files-connection", OwnerReferences: []metav1.OwnerReference{{UID: "store-id"}}}},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "brokers", Name: "pull"}},
		&appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{OwnerReferences: []metav1.OwnerReference{{UID: "app-id"}}}},
		&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{OwnerReferences: []metav1.OwnerReference{{UID: "sts-id"}}}},
		&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{UID: "claim-id"}},
	} {
		require.Equal(t, want, requests(t.Context(), target), "%T", target)
	}
	for _, other := range []client.Object{
		&v2.ObjectStoreInstance{ObjectMeta: metav1.ObjectMeta{Namespace: "storage", Name: "files", UID: "replacement-id"}},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "other", Name: "pull"}},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "storage", Name: "files-connection"}},
		&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: "brokers", Name: "data-events-etcd-0", UID: "foreign-id"}},
	} {
		require.Empty(t, requests(t.Context(), other))
	}
}

func TestBufstreamStorageIndex(t *testing.T) {
	index := reconciler.StorageIndex
	workload := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Namespace: "brokers", Name: "events-etcd", UID: "sts-id", OwnerReferences: []metav1.OwnerReference{{UID: "app-id"}}}}
	claim := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: "brokers", Name: "data-events-etcd-0", UID: "claim-id"}}
	other := claim.DeepCopy()
	other.Name = "data-other-etcd-0"
	other.UID = "other-id"
	cache := fake.NewClientBuilder().
		WithIndex(&appsv1.StatefulSet{}, index, storageKeys).
		WithIndex(&corev1.PersistentVolumeClaim{}, index, storageKeys).
		WithObjects(workload, claim, other).Build()
	sets := &appsv1.StatefulSetList{}
	require.NoError(t, cache.List(t.Context(), sets, client.MatchingFields{index: "app-id"}))
	require.Len(t, sets.Items, 1)
	require.Equal(t, workload.UID, sets.Items[0].UID)
	// A retained etcd claim can have no owner. Both the initial template
	// lookup and repair of an already recorded claim must still find it.
	for _, key := range []string{"claim/data-events-etcd", "PersistentVolumeClaim/data-events-etcd-0"} {
		claims := &corev1.PersistentVolumeClaimList{}
		require.NoError(t, cache.List(t.Context(), claims, client.MatchingFields{index: key}))
		require.Len(t, claims.Items, 1)
		require.Equal(t, claim.UID, claims.Items[0].UID)
	}
}
