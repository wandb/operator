package reconciler

import (
	"testing"

	"github.com/stretchr/testify/require"
	v2 "github.com/wandb/operator/api/v2"
	chk "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse-keeper.altinity.com/v1"
	altinitytypes "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/common/types"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
)

func TestClickHouseInstanceWaitsForStoppedKeeper(t *testing.T) {
	ctx := t.Context()
	c, w := serviceFixture(t)
	keeper := &chk.ClickHouseKeeperInstallation{ObjectMeta: metav1.ObjectMeta{Name: "keeper", Namespace: w.Namespace, Generation: 4}}
	keeper.Spec.Stop = altinitytypes.NewStringBool(true)
	require.NoError(t, c.Create(ctx, keeper))
	applied := keeper.DeepCopy()
	applied.Generation--
	keeper.Status = &chk.Status{Status: chk.StatusCompleted, NormalizedCRCompleted: applied}
	sts := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "keeper-0", Namespace: w.Namespace}}
	zero := int32(0)
	sts.Spec.Replicas = &zero
	require.NoError(t, ctrl.SetControllerReference(keeper, sts, c.Scheme()))
	require.NoError(t, c.Create(ctx, sts))
	svc := clickHouseService{&v2.ClickHouseInstance{ObjectMeta: metav1.ObjectMeta{Namespace: w.Namespace}}}
	svc.Status.Resources = map[string]types.UID{"StatefulSet/" + sts.Name: sts.UID}
	check := func(want bool) {
		t.Helper()
		stopped, err := svc.stopKeeper(ctx, c, keeper)
		require.NoError(t, err)
		require.Equal(t, want, stopped)
	}
	check(false)
	applied.Generation = keeper.Generation
	sts.Status.Replicas = 1
	require.NoError(t, c.Status().Update(ctx, sts))
	check(false)
	sts.Status.Replicas = 0
	require.NoError(t, c.Status().Update(ctx, sts))
	check(true)
}
