package reconciler

import (
	"testing"

	"github.com/stretchr/testify/require"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/pkg/wandb/manifest"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestInfraAccountReservations(t *testing.T) {
	_, w := serviceFixture(t)
	w.Spec.Wandb.ServiceAccount.ServiceAccountName = "apps"
	w.Spec.Redis = map[string]v2.RedisSpec{"default": {ManagedRedis: &v2.ManagedRedisSpec{Name: "cache"}}, "other": {ManagedRedis: &v2.ManagedRedisSpec{Name: "other"}}}
	s := w.Spec.Redis["other"].ManagedRedis
	s.ServiceAccount.Create = ptr.To(false)
	for _, name := range []string{"apps", "example-watchtower", "db-moco-init", "cache", "store", "broker", "example-clickhouse", "example-clickhouse-chk"} {
		s.ServiceAccount.ServiceAccountName = name
		require.ErrorContains(t, ValidateInfraServiceAccounts(w, nil), name)
		s.Namespace = "isolated"
		require.NoError(t, ValidateInfraServiceAccounts(w, nil))
		s.Namespace = ""
	}
	s.ServiceAccount.ServiceAccountName = "migration"
	require.NoError(t, ValidateInfraServiceAccounts(w, nil))
	m := &manifest.Manifest{Migrations: map[string]manifest.MigrationJob{"db": {ServiceAccount: &manifest.MigrationServiceAccount{Name: "migration"}}}}
	require.ErrorContains(t, ValidateInfraServiceAccounts(w, m), "migration/db")
}

func TestMySQLInitAccountReservations(t *testing.T) {
	c, w := serviceFixture(t)
	w.Spec.MySQL["reports"] = v2.MySQLSpec{ManagedMysql: &v2.ManagedMysqlSpec{Name: "analytics", Namespace: "data"}}
	account := &w.Spec.ObjectStore["default"].ManagedObjectStore.ServiceAccount
	account.ServiceAccountName = "analytics-moco-init"
	require.ErrorContains(t, reconcileInstances(t.Context(), c, w, nil), "MySQL init/reports")
	require.Empty(t, registeredInstances(w))

	w.Spec.ObjectStore["default"].ManagedObjectStore.Namespace = "data"
	require.NoError(t, ValidateInfraServiceAccounts(w, nil))
	m := &manifest.Manifest{Migrations: map[string]manifest.MigrationJob{"db": {ServiceAccount: &manifest.MigrationServiceAccount{Name: account.ServiceAccountName}}}}
	require.ErrorContains(t, ValidateInfraServiceAccounts(w, m), "migration/db")
	w.Spec.MySQL["reports"] = v2.MySQLSpec{ExternalMysql: &v2.MysqlConnection{}}
	require.NoError(t, ValidateInfraServiceAccounts(w, m))
}

func TestInfraAccountLifecycle(t *testing.T) {
	ctx := t.Context()
	cl, w := serviceFixture(t)
	obj := &v2.ObjectStoreInstance{ObjectMeta: metav1.ObjectMeta{Name: "store", Namespace: "other", UID: "store-uid"}}
	obj.Spec.Managed = w.Spec.ObjectStore["default"].ManagedObjectStore
	obj.Status.Resources = map[string]types.UID{}
	c := &serviceClient{Client: cl, owner: obj, state: &obj.Status}
	spec := &obj.Spec.Managed.ServiceAccount
	reconcile := func() error {
		require.NoError(t, c.allow(objectStoreInventory(obj)))
		return c.reconcileInfraAccount(ctx, *spec, obj.Name)
	}
	spec.Annotations = map[string]string{"example.com/role": "storage"}
	require.NoError(t, reconcile())
	key := client.ObjectKeyFromObject(obj)
	sa := &corev1.ServiceAccount{}
	require.NoError(t, cl.Get(ctx, key, sa))
	require.True(t, metav1.IsControlledBy(sa, obj))
	require.Equal(t, ptr.To(false), sa.AutomountServiceAccountToken)
	require.Equal(t, "storage", sa.Annotations["example.com/role"])
	sa.Annotations["example.com/injected"] = "preserve"
	sa.ImagePullSecrets = []corev1.LocalObjectReference{{Name: "pull"}}
	require.NoError(t, cl.Update(ctx, sa))
	spec.Annotations = nil
	require.NoError(t, reconcile())
	require.NoError(t, cl.Get(ctx, key, sa))
	require.Equal(t, map[string]string{"example.com/injected": "preserve"}, sa.Annotations)
	require.Equal(t, "pull", sa.ImagePullSecrets[0].Name)
	spec.Create = ptr.To(false)
	require.ErrorContains(t, reconcile(), "instance-owned")
	spec.Create = nil
	spec.ServiceAccountName = "replacement"
	require.NoError(t, reconcile())
	sts := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "rolling", Namespace: key.Namespace}}
	sts.Spec.Template.Spec.ServiceAccountName = key.Name
	require.NoError(t, cl.Create(ctx, sts))
	require.NoError(t, c.retireInfraAccounts(ctx))
	require.NoError(t, cl.Get(ctx, key, sa))
	require.NoError(t, verifyRetainedResources(ctx, cl, cl.Scheme(), InstanceFor(obj)))
	require.NoError(t, cl.Delete(ctx, sts))
	require.NoError(t, c.retireInfraAccounts(ctx))
	require.True(t, apierrors.IsNotFound(cl.Get(ctx, key, sa)))
	require.NotContains(t, c.state.Resources, "ServiceAccount/store")
	key.Name = spec.ServiceAccountName
	require.NoError(t, cl.Get(ctx, key, sa))
	require.NoError(t, cl.Delete(ctx, sa))
	sa.ResourceVersion = ""
	require.NoError(t, cl.Create(ctx, sa))
	require.ErrorContains(t, reconcile(), "unexpected identity")
	require.ErrorContains(t, verifyRetainedResources(ctx, cl, cl.Scheme(), InstanceFor(obj)), "changed")
}

func TestInfraAccountSupplied(t *testing.T) {
	ctx := t.Context()
	cl, w := serviceFixture(t)
	obj := &v2.ObjectStoreInstance{ObjectMeta: metav1.ObjectMeta{Name: "cache", Namespace: w.Namespace, UID: "cache-uid"}}
	sa := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "customer", Namespace: w.Namespace}, AutomountServiceAccountToken: ptr.To(true)}
	require.NoError(t, cl.Create(ctx, sa))
	before := sa.DeepCopy()
	spec := v2.ManagedServiceAccountSpec{Create: ptr.To(false), ServiceAccountName: sa.Name}
	obj.Spec.Managed = &v2.ManagedObjectStoreSpec{ServiceAccount: spec}
	c := &serviceClient{Client: cl, owner: obj, state: &obj.Status}
	require.NoError(t, c.allow(objectStoreInventory(obj)))
	require.NotContains(t, c.targets, "ServiceAccount/customer")
	require.NoError(t, c.reconcileInfraAccount(ctx, spec, obj.Name))
	obj.Spec.Managed.ServiceAccount.Create = ptr.To(true)
	require.NoError(t, c.allow(objectStoreInventory(obj)))
	require.ErrorContains(t, c.reconcileInfraAccount(ctx, obj.Spec.Managed.ServiceAccount, obj.Name), "unexpected owner")
	require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(sa), sa))
	require.Equal(t, before, sa)
}
