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
