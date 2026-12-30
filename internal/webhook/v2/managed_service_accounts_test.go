package v2

import (
	"testing"

	"github.com/stretchr/testify/require"
	apiv2 "github.com/wandb/operator/api/v2"
	"k8s.io/utils/ptr"
)

func TestManagedServiceAccountDefaults(t *testing.T) {
	w := &apiv2.WeightsAndBiases{}
	w.Name = "test"
	w.Namespace = "test-ns"
	w.Spec.Redis = map[string]apiv2.RedisSpec{"cache": {}, "default": {}}
	applyRedisDefaults(w, nil)
	applyObjectStoreDefaults(w)
	applyClickHouseDefaults(w)
	ch := w.Spec.ClickHouse[apiv2.DefaultInstanceName].ManagedClickHouse
	accounts := map[string]*apiv2.ManagedServiceAccountSpec{
		"test-redis":       &w.Spec.Redis["default"].ManagedRedis.ServiceAccount,
		"test-cache-redis": &w.Spec.Redis["cache"].ManagedRedis.ServiceAccount,
		"test-seaweedfs":   &w.Spec.ObjectStore[apiv2.DefaultInstanceName].ManagedObjectStore.ServiceAccount,
		"test-chk":         &ch.Keeper.ServiceAccount,
	}
	for name, account := range accounts {
		require.Equal(t, name, account.ServiceAccountName)
		require.Equal(t, ptr.To(true), account.Create)
		account.Create = ptr.To(false)
		account.ServiceAccountName = "custom-" + name
		account.Annotations = map[string]string{"example.com/team": "ops"}
	}
	before := w.DeepCopy()
	applyRedisDefaults(w, nil)
	applyObjectStoreDefaults(w)
	applyClickHouseDefaults(w)
	require.Equal(t, before, w)
}

func TestCrossNamespaceSuppliedServiceAccountValidation(t *testing.T) {
	validator := &WeightsAndBiasesCustomValidator{}
	base := func() *apiv2.WeightsAndBiases {
		w := &apiv2.WeightsAndBiases{}
		w.Name = "test"
		w.Namespace = "test-ns"
		w.Spec.Wandb.Hostname = "wandb.example.com"
		w.Spec.Wandb.Version = "0.79.0"
		applyRedisDefaults(w, nil)
		applyObjectStoreDefaults(w)
		applyClickHouseDefaults(w)
		return w
	}

	w := base()
	w.Spec.Redis["default"].ManagedRedis.Namespace = "other-ns"
	w.Spec.Redis["default"].ManagedRedis.ServiceAccount = apiv2.ManagedServiceAccountSpec{Create: ptr.To(false), ServiceAccountName: "existing"}
	_, err := validator.ValidateCreate(t.Context(), w)
	require.ErrorContains(t, err, "installation namespace")

	w.Spec.Redis["default"].ManagedRedis.ServiceAccount.Create = ptr.To(true)
	_, err = validator.ValidateCreate(t.Context(), w)
	require.NoError(t, err)

	w = base()
	w.Spec.ObjectStore["default"].ManagedObjectStore.Namespace = "other-ns"
	w.Spec.ObjectStore["default"].ManagedObjectStore.ServiceAccount = apiv2.ManagedServiceAccountSpec{Create: ptr.To(false), ServiceAccountName: "existing"}
	_, err = validator.ValidateCreate(t.Context(), w)
	require.ErrorContains(t, err, "installation namespace")

	w = base()
	w.Spec.ClickHouse["default"].ManagedClickHouse.Namespace = "other-ns"
	w.Spec.ClickHouse["default"].ManagedClickHouse.Keeper.ServiceAccount = apiv2.ManagedServiceAccountSpec{Create: ptr.To(false), ServiceAccountName: "existing"}
	_, err = validator.ValidateCreate(t.Context(), w)
	require.ErrorContains(t, err, "installation namespace")
}
