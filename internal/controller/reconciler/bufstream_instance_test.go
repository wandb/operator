package reconciler

import (
	"testing"

	"github.com/stretchr/testify/require"
	v2 "github.com/wandb/operator/api/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestBufstreamInstanceRejectsForeignAndReplacedObjects(t *testing.T) {
	ctx := t.Context()
	c, w := serviceFixture(t)
	require.NoError(t, reconcileInstances(ctx, c, w, nil))
	broker := &v2.Application{ObjectMeta: metav1.ObjectMeta{Name: "broker", Namespace: w.Namespace}}
	require.NoError(t, ctrl.SetControllerReference(w, broker, c.Scheme()))
	require.NoError(t, c.Create(ctx, broker))
	foreign := &v2.Application{ObjectMeta: metav1.ObjectMeta{Name: "broker-etcd", Namespace: w.Namespace}}
	require.NoError(t, c.Create(ctx, foreign))
	_, err := runService(t, c, w, "BufstreamInstance/default")
	require.ErrorContains(t, err, "refusing to adopt foreign")
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(broker), broker))
	require.True(t, soleOwner(broker, w.UID))
	require.NoError(t, ctrl.SetControllerReference(w, foreign, c.Scheme()))
	require.NoError(t, c.Update(ctx, foreign))
	i, err := runService(t, c, w, "BufstreamInstance/default")
	require.NoError(t, err)
	require.True(t, i.State.Adopted)
	require.NoError(t, c.Delete(ctx, broker))
	replacement := &v2.Application{ObjectMeta: metav1.ObjectMeta{Name: broker.Name, Namespace: broker.Namespace}}
	require.NoError(t, c.Create(ctx, replacement))
	_, err = runService(t, c, w, "BufstreamInstance/default")
	require.ErrorContains(t, err, "was replaced")
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(replacement), replacement))
	require.Empty(t, replacement.OwnerReferences)
}
