package reconciler

import (
	"testing"

	"github.com/stretchr/testify/require"
	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/observability/supportbundle"
	"github.com/wandb/operator/pkg/wandb/manifest"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestInfraServiceAccountLifecycle(t *testing.T) {
	ctx := t.Context()
	c, w := manifestSecretTestClient(t)
	for _, component := range []string{"redis", "seaweedfs", "clickhouse-keeper"} {
		require.Empty(t, reconcileInfraServiceAccount(ctx, c, w, component, "wandb-"+component, apiv2.ManagedServiceAccountSpec{}))
		key := client.ObjectKey{Name: "wandb-" + component, Namespace: w.Namespace}
		sa := &corev1.ServiceAccount{}
		require.NoError(t, c.Get(ctx, key, sa))
		require.True(t, metav1.IsControlledBy(sa, w))
		require.Equal(t, ptr.To(false), sa.AutomountServiceAccountToken)
		version := sa.ResourceVersion
		require.Empty(t, reconcileInfraServiceAccount(ctx, c, w, component, "wandb-"+component, apiv2.ManagedServiceAccountSpec{}))
		require.NoError(t, c.Get(ctx, key, sa))
		require.Equal(t, version, sa.ResourceVersion)

		sa.AutomountServiceAccountToken = ptr.To(true)
		sa.ImagePullSecrets = []corev1.LocalObjectReference{{Name: "registry"}}
		require.NoError(t, c.Update(ctx, sa))
		require.Empty(t, reconcileInfraServiceAccount(ctx, c, w, component, "wandb-"+component, apiv2.ManagedServiceAccountSpec{}))
		require.NoError(t, c.Get(ctx, key, sa))
		require.Equal(t, ptr.To(false), sa.AutomountServiceAccountToken)
		require.Equal(t, []corev1.LocalObjectReference{{Name: "registry"}}, sa.ImagePullSecrets)
	}
	require.NoError(t, common.DetachServiceAccount(ctx, c, w, client.ObjectKey{Name: "wandb-redis", Namespace: w.Namespace}, "redis", true))
	key := client.ObjectKey{Name: "wandb-redis", Namespace: w.Namespace}
	sa := &corev1.ServiceAccount{}
	require.NoError(t, c.Get(ctx, key, sa))
	require.Empty(t, sa.OwnerReferences)
	w.UID = "install-2"
	require.Empty(t, reconcileInfraServiceAccount(ctx, c, w, "redis", "wandb-redis", apiv2.ManagedServiceAccountSpec{}))
	require.NoError(t, c.Get(ctx, key, sa))
	require.True(t, metav1.IsControlledBy(sa, w))
	require.NotContains(t, sa.Labels, common.DetachedIdentityLabel)
	require.NotEmpty(t, reconcileInfraServiceAccount(ctx, c, w, "seaweedfs", "wandb-seaweedfs", apiv2.ManagedServiceAccountSpec{}))
}

func TestInfraServiceAccountRejectsUnownedAccount(t *testing.T) {
	ctx := t.Context()
	c, w := manifestSecretTestClient(t)
	sa := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "wandb-redis", Namespace: w.Namespace, Labels: common.BuildWandbLabels(w, "redis")}}
	require.NoError(t, c.Create(ctx, sa))
	conditions := reconcileInfraServiceAccount(ctx, c, w, "redis", "wandb-redis", apiv2.ManagedServiceAccountSpec{})
	require.Len(t, conditions, 1)
	require.Equal(t, metav1.ConditionFalse, conditions[0].Status)
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(sa), sa))
	require.Empty(t, sa.OwnerReferences)
	require.Nil(t, sa.AutomountServiceAccountToken)
}

func TestInfraServiceAccountReservations(t *testing.T) {
	_, w := manifestSecretTestClient(t)
	w.Spec.Wandb.ServiceAccount.ServiceAccountName = "wandb-redis"
	require.NoError(t, validateInfraServiceAccounts(w, manifest.Manifest{}))
	w.Spec.Redis = map[string]apiv2.RedisSpec{"cache": {ManagedRedis: &apiv2.ManagedRedisSpec{Name: "wandb-redis"}}}
	require.ErrorContains(t, validateInfraServiceAccounts(w, manifest.Manifest{}), "wandb-redis")
	w.Spec.Wandb.ServiceAccount.ServiceAccountName = "app"
	ch := &apiv2.ManagedClickHouseSpec{Name: "db"}
	w.Spec.ClickHouse = map[string]apiv2.ClickHouseSpec{"db": {ManagedClickHouse: ch}}
	require.NoError(t, validateInfraServiceAccounts(w, manifest.Manifest{}))
	ch.ServiceAccount.ServiceAccountName = "db-chk"
	require.ErrorContains(t, validateInfraServiceAccounts(w, manifest.Manifest{}), "db-chk")
}

func TestInfraServiceAccountCustomAndExisting(t *testing.T) {
	ctx := t.Context()
	c, w := manifestSecretTestClient(t)
	account := apiv2.ManagedServiceAccountSpec{ServiceAccountName: "custom", Annotations: map[string]string{"example.com/team": "infra"}}
	require.Empty(t, reconcileInfraServiceAccount(ctx, c, w, "redis", "cache", account))
	sa := &corev1.ServiceAccount{}
	key := client.ObjectKey{Namespace: w.Namespace, Name: "custom"}
	require.NoError(t, c.Get(ctx, key, sa))
	require.Subset(t, sa.Annotations, account.Annotations)
	account.Annotations["example.com/team"] = "storage"
	require.Empty(t, reconcileInfraServiceAccount(ctx, c, w, "redis", "cache", account))
	require.NoError(t, c.Get(ctx, key, sa))
	require.Subset(t, sa.Annotations, account.Annotations)

	sa.Annotations["platform.example.com/injected"] = "keep"
	require.NoError(t, c.Update(ctx, sa))
	account.Annotations = nil
	require.Empty(t, reconcileInfraServiceAccount(ctx, c, w, "redis", "cache", account))
	sa = &corev1.ServiceAccount{}
	require.NoError(t, c.Get(ctx, key, sa))
	require.Equal(t, map[string]string{"platform.example.com/injected": "keep"}, sa.Annotations)

	account.Create = ptr.To(false)
	account.ServiceAccountName = "existing"
	existing := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Namespace: w.Namespace, Name: "existing"}, AutomountServiceAccountToken: ptr.To(true)}
	require.NoError(t, c.Create(ctx, existing))
	require.Empty(t, reconcileInfraServiceAccount(ctx, c, w, "redis", "cache", account))
	require.NoError(t, common.DetachServiceAccount(ctx, c, w, client.ObjectKeyFromObject(existing), "redis", true))
	got := &corev1.ServiceAccount{}
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(existing), got))
	require.Equal(t, existing.ResourceVersion, got.ResourceVersion)
	require.Empty(t, got.OwnerReferences)
	require.Empty(t, got.Annotations)
	require.Equal(t, ptr.To(true), got.AutomountServiceAccountToken)
	account.ServiceAccountName = "missing"
	require.Empty(t, reconcileInfraServiceAccount(ctx, c, w, "redis", "cache", account))
	list := &corev1.ServiceAccountList{}
	require.NoError(t, c.List(ctx, list))
	require.Len(t, list.Items, 2)
}

func TestInfraServiceAccountMultipleInstances(t *testing.T) {
	_, w := manifestSecretTestClient(t)
	w.Spec.Redis = map[string]apiv2.RedisSpec{"a": {ManagedRedis: &apiv2.ManagedRedisSpec{Name: "cache-a"}}, "b": {ManagedRedis: &apiv2.ManagedRedisSpec{Name: "cache-b"}}}
	require.NoError(t, validateInfraServiceAccounts(w, manifest.Manifest{}))
	w.Spec.Redis["b"].ManagedRedis.ServiceAccount.ServiceAccountName = "cache-a"
	require.ErrorContains(t, validateInfraServiceAccounts(w, manifest.Manifest{}), "cache-a")
}

func TestInfraServiceAccountReservesOperatorNames(t *testing.T) {
	_, w := manifestSecretTestClient(t)
	w.Spec.AdminConsoleEnabled = ptr.To(false)
	for _, name := range []string{watchtowerServiceAccountName(w), supportbundle.Name(w)} {
		w.Spec.Redis = map[string]apiv2.RedisSpec{"cache": {ManagedRedis: &apiv2.ManagedRedisSpec{
			Name: "cache", ServiceAccount: apiv2.ManagedServiceAccountSpec{ServiceAccountName: name},
		}}}
		require.ErrorContains(t, validateInfraServiceAccounts(w, manifest.Manifest{}), name)
	}
}
