package reconciler

import (
	"testing"

	"github.com/stretchr/testify/require"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	chi "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse.altinity.com/v1"
	"github.com/wandb/operator/pkg/wandb/manifest"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestStorageRolloutDefersConsumersAfterOperatorUpgrade(t *testing.T) {
	ctx := t.Context()
	c, w := serviceFixture(t)
	require.NoError(t, reconcileInstances(ctx, c, w, &manifest.Manifest{}))
	store := &v2.ObjectStoreInstance{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: w.Namespace, Name: "store"}, store))
	store.Status.ObservedGeneration = store.Generation
	store.Status.State = common.HealthyState
	store.Status.ConnectionSecretRef = &corev1.LocalObjectReference{Name: "store-connection"}
	_, current, err := desiredSeaweed(ctx, c, store)
	require.NoError(t, err)
	require.NotEmpty(t, current)

	// The binary can change the rendered pod templates without changing the W&B or instance generation.
	for _, hash := range []string{"", "previous-renderer", current} {
		store.Status.ObservedSeaweedSpecHash = hash
		store.Status.Ready = hash != current
		require.NoError(t, c.Status().Update(ctx, store))
		require.NoError(t, reconcileInstances(ctx, c, w, &manifest.Manifest{}))
		summary := w.Status.ObjectStoreStatus["default"]
		require.Equal(t, store.UID, summary.Ref.UID)
		require.False(t, summary.Ready)
		if hash != current {
			require.Equal(t, common.PendingState, summary.State)
			require.Nil(t, summary.ConnectionSecretRef)
		}
		for id, target := range map[string]client.Object{
			"BufstreamInstance/default":  &v2.Application{},
			"ClickHouseInstance/default": &chi.ClickHouseInstallation{},
		} {
			i, err := runService(t, c, w, id)
			require.NoError(t, err)
			require.Equal(t, common.PendingState, i.State.State)
			require.True(t, apierrors.IsNotFound(c.Get(ctx, client.ObjectKeyFromObject(i.Object), target)))
		}
	}

	store.Status.Ready = true
	require.NoError(t, c.Status().Update(ctx, store))
	require.NoError(t, reconcileInstances(ctx, c, w, &manifest.Manifest{}))
	require.True(t, w.Status.ObjectStoreStatus["default"].Ready)
	require.Equal(t, store.Status.ConnectionSecretRef, w.Status.ObjectStoreStatus["default"].ConnectionSecretRef)
	for _, id := range []string{"BufstreamInstance/default", "ClickHouseInstance/default"} {
		ready, err := instanceObjectStore(ctx, c, *instancePlan(w, nil)[id].Inputs)
		require.NoError(t, err)
		require.NotNil(t, ready)
		require.Equal(t, store.UID, ready.UID)
	}
}
