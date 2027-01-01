package controller

import (
	"testing"

	moco "github.com/cybozu-go/moco/api/v1beta2"
	"github.com/stretchr/testify/require"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/reconciler"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestMySQLClusterServed(t *testing.T) {
	mapper := meta.NewDefaultRESTMapper(nil)
	served, err := mysqlClusterServed(mapper)
	require.NoError(t, err)
	require.False(t, served)

	mapper.Add(moco.GroupVersion.WithKind("MySQLCluster"), meta.RESTScopeNamespace)
	served, err = mysqlClusterServed(mapper)
	require.NoError(t, err)
	require.True(t, served)
}

func TestMySQLSecretRequests(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, v2.AddToScheme(scheme))
	managed := &v2.MySQLInstance{ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "team"}}
	managed.Spec.Managed = &v2.ManagedMysqlSpec{}
	managed.Spec.ImagePullSecrets = []corev1.LocalObjectReference{{Name: "registry"}}
	external := &v2.MySQLInstance{ObjectMeta: metav1.ObjectMeta{Name: "external", Namespace: "team"}}
	external.Spec.External = map[string]corev1.SecretKeySelector{
		"Username": {LocalObjectReference: corev1.LocalObjectReference{Name: "creds"}, Key: "username"},
		"Password": {LocalObjectReference: corev1.LocalObjectReference{Name: "creds"}, Key: "password"},
		"SslCa":    {LocalObjectReference: corev1.LocalObjectReference{Name: "ca"}, Key: "cert"},
	}
	require.ElementsMatch(t, []string{"secret/team/creds", "secret/team/ca"}, instanceInputs(external))
	shared := external.DeepCopy()
	shared.Name = "shared"
	other := external.DeepCopy()
	other.Namespace = "other"
	cache := fake.NewClientBuilder().WithScheme(scheme).
		WithIndex(&v2.MySQLInstance{}, instanceInputIndex, instanceInputs).
		WithObjects(managed, external, shared, other).Build()
	requests := inputRequests(cache, "MySQLInstance")
	check := func(name string, want ...string) {
		t.Helper()
		var expected []ctrl.Request
		for _, db := range want {
			expected = append(expected, ctrl.Request{NamespacedName: client.ObjectKey{Namespace: "team", Name: db}})
		}
		secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "team", Name: name}}
		require.ElementsMatch(t, expected, requests(t.Context(), secret))
	}
	check("moco-db", "db")
	check("registry", "db")
	check("moco-external")
	check("creds", "external", "shared")
	check("ca", "external", "shared")
	check("unrelated")
	delete(external.Spec.External, "SslCa")
	require.NoError(t, cache.Update(t.Context(), external))
	check("ca", "shared")
}

func TestMySQLStorageRequests(t *testing.T) {
	cluster := metav1.OwnerReference{APIVersion: moco.GroupVersion.String(), Kind: "MySQLCluster", Name: "db"}
	set := metav1.OwnerReference{APIVersion: appsv1.SchemeGroupVersion.String(), Kind: "StatefulSet", Name: "moco-db"}
	foreign := metav1.OwnerReference{APIVersion: "unrelated.example/v1", Kind: "MySQLCluster", Name: "db"}
	for _, tc := range []struct {
		name   string
		obj    client.Object
		owners []metav1.OwnerReference
		want   []string
	}{
		{"moco-db", &appsv1.StatefulSet{}, []metav1.OwnerReference{cluster}, []string{"db"}},
		{"moco-archive", &appsv1.StatefulSet{}, nil, []string{"archive"}},
		{"custom", &appsv1.StatefulSet{}, []metav1.OwnerReference{cluster}, []string{"db"}},
		{"custom-claim", &corev1.PersistentVolumeClaim{}, []metav1.OwnerReference{cluster}, []string{"db"}},
		{"other-claim", &corev1.PersistentVolumeClaim{}, []metav1.OwnerReference{set}, []string{"db"}},
		{"mysql-data-moco-prod-moco-db-12", &corev1.PersistentVolumeClaim{}, nil, []string{"prod-moco-db"}},
		{"data-moco-db-0", &corev1.PersistentVolumeClaim{}, nil, []string{"db"}},
		{"mysql-data-moco-db-1", &corev1.PersistentVolumeClaim{}, []metav1.OwnerReference{set, cluster}, []string{"db"}},
		{"mysql-data-moco-archive-2", &corev1.PersistentVolumeClaim{}, []metav1.OwnerReference{cluster}, []string{"archive", "db"}},
		{"data-moco-db-backup", &corev1.PersistentVolumeClaim{}, nil, nil},
		{"data-moco-db-01", &corev1.PersistentVolumeClaim{}, nil, nil},
		{"data-other-db-0", &corev1.PersistentVolumeClaim{}, []metav1.OwnerReference{foreign}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.obj.SetName(tc.name)
			tc.obj.SetNamespace("team")
			tc.obj.SetOwnerReferences(tc.owners)
			var expected []ctrl.Request
			for _, name := range tc.want {
				expected = append(expected, ctrl.Request{NamespacedName: client.ObjectKey{Namespace: "team", Name: name}})
			}
			require.ElementsMatch(t, expected, mysqlStorageRequests(t.Context(), tc.obj))
		})
	}
}

func TestMySQLStorageIndex(t *testing.T) {
	ctx := t.Context()
	cache := fake.NewClientBuilder().
		WithIndex(&appsv1.StatefulSet{}, reconciler.MySQLStorageIndex, mysqlStorageInstances).
		WithIndex(&corev1.PersistentVolumeClaim{}, reconciler.MySQLStorageIndex, mysqlStorageInstances).
		WithObjects(
			&appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "moco-db", Namespace: "team"}},
			&appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "moco-db-other", Namespace: "team"}},
			&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "mysql-data-moco-db-0", Namespace: "other"}},
			&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "mysql-data-moco-db-other-0", Namespace: "team"}},
		).Build()
	opts := []client.ListOption{client.InNamespace("team"), client.MatchingFields{reconciler.MySQLStorageIndex: "db"}}
	var sets appsv1.StatefulSetList
	require.NoError(t, cache.List(ctx, &sets, opts...))
	require.Len(t, sets.Items, 1)
	require.Equal(t, "moco-db", sets.Items[0].Name)
	var claims corev1.PersistentVolumeClaimList
	require.NoError(t, cache.List(ctx, &claims, opts...))
	require.Empty(t, claims.Items)
	newClaim := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "mysql-data-moco-db-1", Namespace: "team"}}
	require.NoError(t, cache.Create(ctx, newClaim))
	require.NoError(t, cache.List(ctx, &claims, opts...))
	require.Len(t, claims.Items, 1)
	require.Equal(t, newClaim.Name, claims.Items[0].Name)
}
