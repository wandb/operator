package v2

import (
	"testing"

	"github.com/stretchr/testify/require"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/observability/supportbundle"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestInfraServiceAccountAdmission(t *testing.T) {
	d := WeightsAndBiasesCustomDefaulter{}
	v := WeightsAndBiasesCustomValidator{}
	base := &v2.WeightsAndBiases{ObjectMeta: metav1.ObjectMeta{Name: "example", Namespace: "default"}}
	base.Spec.Wandb = v2.WandbAppSpec{Hostname: "https://wandb.example.com", Version: testPinnedVersion}
	base.Spec.SupportBundle.Enabled = ptr.To(true)
	base.Spec.Redis = map[string]v2.RedisSpec{"default": {}, "cache": {}}
	base.Spec.ObjectStore = map[string]v2.ObjectStoreSpec{"default": {}, "archive": {}}
	base.Spec.ClickHouse = map[string]v2.ClickHouseSpec{"default": {}, "analytics": {}}
	require.NoError(t, d.Default(t.Context(), base))

	for path, account := range map[string]func(*v2.WeightsAndBiases) *v2.ManagedServiceAccountSpec{
		"spec.redis[cache].managedRedis.serviceAccount": func(w *v2.WeightsAndBiases) *v2.ManagedServiceAccountSpec {
			return &w.Spec.Redis["cache"].ManagedRedis.ServiceAccount
		},
		"spec.objectStore[archive].managedObjectStore.serviceAccount": func(w *v2.WeightsAndBiases) *v2.ManagedServiceAccountSpec {
			return &w.Spec.ObjectStore["archive"].ManagedObjectStore.ServiceAccount
		},
		"spec.clickhouse[analytics].managedClickhouse.keeper.serviceAccount": func(w *v2.WeightsAndBiases) *v2.ManagedServiceAccountSpec {
			return &w.Spec.ClickHouse["analytics"].ManagedClickHouse.Keeper.ServiceAccount
		},
		"spec.clickhouse[analytics].managedClickhouse.serviceAccount": func(w *v2.WeightsAndBiases) *v2.ManagedServiceAccountSpec {
			return &w.Spec.ClickHouse["analytics"].ManagedClickHouse.ServiceAccount
		},
		"spec.kafka.managedKafka.serviceAccount": func(w *v2.WeightsAndBiases) *v2.ManagedServiceAccountSpec {
			return &w.Spec.Kafka.ManagedKafka.ServiceAccount
		},
	} {
		t.Run(path, func(t *testing.T) {
			ctx := t.Context()
			// Stored beta objects can omit both fields even though the update is defaulted.
			legacy := base.DeepCopy()
			*account(legacy) = v2.ManagedServiceAccountSpec{}
			_, err := v.ValidateUpdate(ctx, legacy, base)
			require.NoError(t, err)
			changed := base.DeepCopy()
			account(changed).ServiceAccountName = "renamed"
			_, err = v.ValidateUpdate(ctx, legacy, changed)
			require.ErrorContains(t, err, path+".serviceAccountName")
			changed = base.DeepCopy()
			account(changed).Create = ptr.To(false)
			_, err = v.ValidateUpdate(ctx, legacy, changed)
			require.ErrorContains(t, err, path+".create")

			for mode, create := range map[string]bool{"operator": true, "supplied": false} {
				t.Run(mode, func(t *testing.T) {
					old := base.DeepCopy()
					*account(old) = v2.ManagedServiceAccountSpec{Create: ptr.To(create), ServiceAccountName: "custom"}
					_, err := v.ValidateCreate(ctx, old)
					require.NoError(t, err)

					next := old.DeepCopy()
					account(next).ServiceAccountName = "renamed"
					_, err = v.ValidateUpdate(ctx, old, next)
					require.ErrorContains(t, err, path+".serviceAccountName")

					next = old.DeepCopy()
					account(next).Create = ptr.To(!create)
					_, err = v.ValidateUpdate(ctx, old, next)
					require.ErrorContains(t, err, path+".create")

					next = old.DeepCopy()
					account(next).Annotations = map[string]string{"example.com/role": "new"}
					_, err = v.ValidateUpdate(ctx, old, next)
					require.NoError(t, err)

					_, err = v.ValidateUpdate(ctx, next, old)
					require.NoError(t, err)
					reserved := supportbundle.Name(old)
					account(old).ServiceAccountName = reserved
					_, err = v.ValidateCreate(ctx, old)
					require.ErrorContains(t, err, reserved)
					finalizing := old.DeepCopy()
					finalizing.Finalizers = []string{"apps.wandb.com/cleanup"}
					_, err = v.ValidateUpdate(ctx, old, finalizing)
					require.NoError(t, err)

					disabled := old.DeepCopy()
					disabled.Spec.SupportBundle.Enabled = ptr.To(false)
					_, err = v.ValidateCreate(ctx, disabled)
					require.NoError(t, err)
					_, err = v.ValidateUpdate(ctx, disabled, old)
					require.ErrorContains(t, err, reserved)
				})
			}

			other := base.DeepCopy()
			account(other).ServiceAccountName = supportbundle.Name(other)
			other.Spec.Redis["cache"].ManagedRedis.Namespace = "data"
			other.Spec.ObjectStore["archive"].ManagedObjectStore.Namespace = "data"
			other.Spec.ClickHouse["analytics"].ManagedClickHouse.Namespace = "data"
			other.Spec.Kafka.ManagedKafka.Namespace = "data"
			_, err = v.ValidateCreate(ctx, other)
			require.NoError(t, err)
		})
	}
}

func TestServiceAccountAdmissionForReactivatedClickHouse(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, v2.AddToScheme(scheme))
	live := &v2.ClickHouseInstance{ObjectMeta: metav1.ObjectMeta{Name: "analytics", Namespace: "data", UID: "original"}}
	live.Spec.Managed = &v2.ManagedClickHouseSpec{
		Name: live.Name, Namespace: live.Namespace,
		ServiceAccount: v2.ManagedServiceAccountSpec{Create: ptr.To(false), ServiceAccountName: "supplied"},
	}
	v := WeightsAndBiasesCustomValidator{reader: fake.NewClientBuilder().WithScheme(scheme).WithObjects(live).Build()}
	old := &v2.WeightsAndBiases{}
	ref := v2.InstanceReference{Name: live.Name, Namespace: live.Namespace, UID: live.UID}
	old.Status.ClickHouseStatus = map[string]v2.InstanceSummary{"analytics": {Ref: ref}}
	next := old.DeepCopy()
	m := live.Spec.Managed.DeepCopy()
	next.Spec.ClickHouse = map[string]v2.ClickHouseSpec{"analytics": {ManagedClickHouse: m}}
	m.ServiceAccount.Annotations = map[string]string{"example.com/role": "new"}
	require.Empty(t, v.validateServiceAccountChanges(t.Context(), next, old))
	m.Keeper.ServiceAccount.ServiceAccountName = "other"
	require.ErrorContains(t, v.validateServiceAccountChanges(t.Context(), next, old).ToAggregate(), "keeper.serviceAccount.serviceAccountName")
	m.Keeper.ServiceAccount.ServiceAccountName = "analytics-chk"
	require.Empty(t, v.validateServiceAccountChanges(t.Context(), next, old))
	m.ServiceAccount.Create = ptr.To(true)
	require.ErrorContains(t, v.validateServiceAccountChanges(t.Context(), next, old).ToAggregate(), "serviceAccount.create")
	ref.UID = "replaced"
	old.Status.ClickHouseStatus["analytics"] = v2.InstanceSummary{Ref: ref}
	require.ErrorContains(t, v.validateServiceAccountChanges(t.Context(), next, old).ToAggregate(), "cannot verify")
}

func TestServiceAccountAdmissionForReactivatedRedisAndStore(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, v2.AddToScheme(scheme))
	redis := &v2.RedisInstance{ObjectMeta: metav1.ObjectMeta{Name: "cache", Namespace: "data", UID: "redis-uid"}}
	redis.Spec.Managed = &v2.ManagedRedisSpec{Name: redis.Name, Namespace: redis.Namespace}
	store := &v2.ObjectStoreInstance{ObjectMeta: metav1.ObjectMeta{Name: "archive", Namespace: "data", UID: "store-uid"}}
	store.Spec.Managed = &v2.ManagedObjectStoreSpec{Name: store.Name, Namespace: store.Namespace}
	v := WeightsAndBiasesCustomValidator{reader: fake.NewClientBuilder().WithScheme(scheme).WithObjects(redis, store).Build()}
	old := &v2.WeightsAndBiases{}
	old.Status.RedisStatus = map[string]v2.InstanceSummary{"extra": {Ref: v2.InstanceReference{Name: redis.Name, Namespace: redis.Namespace, UID: redis.UID}}}
	old.Status.ObjectStoreStatus = map[string]v2.InstanceSummary{"extra": {Ref: v2.InstanceReference{Name: store.Name, Namespace: store.Namespace, UID: store.UID}}}
	next := old.DeepCopy()
	next.Spec.Redis = map[string]v2.RedisSpec{"extra": {ManagedRedis: redis.Spec.Managed.DeepCopy()}}
	next.Spec.ObjectStore = map[string]v2.ObjectStoreSpec{"extra": {ManagedObjectStore: store.Spec.Managed.DeepCopy()}}
	cache := &next.Spec.Redis["extra"].ManagedRedis.ServiceAccount
	archive := &next.Spec.ObjectStore["extra"].ManagedObjectStore.ServiceAccount
	cache.ServiceAccountName = "other"
	archive.Create = ptr.To(false)
	changes := func() error { return v.validateServiceAccountChanges(t.Context(), next, old).ToAggregate() }
	err := changes()
	require.ErrorContains(t, err, "managedRedis.serviceAccount.serviceAccountName")
	require.ErrorContains(t, err, "managedObjectStore.serviceAccount.create")
	cache.ServiceAccountName = redis.Name
	archive.Create = ptr.To(true)
	require.NoError(t, changes())
	old.Status.RedisStatus["extra"] = old.Status.ObjectStoreStatus["extra"]
	require.ErrorContains(t, changes(), "cannot verify")
}
