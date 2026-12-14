package reconciler

import (
	"testing"

	"github.com/stretchr/testify/require"
	seaweed "github.com/wandb/operator/pkg/vendored/seaweedfs-operator/seaweed.seaweedfs.com/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestObjectStoreInstanceRejectsForeignS3Config(t *testing.T) {
	ctx := t.Context()
	c, w := serviceFixture(t)
	require.NoError(t, reconcileInstances(ctx, c, w, nil))
	store := &seaweed.Seaweed{ObjectMeta: metav1.ObjectMeta{Name: "store", Namespace: w.Namespace}}
	require.NoError(t, ctrl.SetControllerReference(w, store, c.Scheme()))
	require.NoError(t, c.Create(ctx, store))
	cfg := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "store-s3-config", Namespace: w.Namespace}}
	require.NoError(t, ctrl.SetControllerReference(w, cfg, c.Scheme()))
	require.NoError(t, c.Create(ctx, cfg))
	_, err := runService(t, c, w, "ObjectStoreInstance/default")
	require.ErrorContains(t, err, "unverified provider Secret")
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(store), store))
	require.True(t, soleOwner(store, w.UID))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(cfg), cfg))
	require.True(t, soleOwner(cfg, w.UID))
}
