package reconciler

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity"
	"github.com/wandb/operator/internal/controller/infra/managed/mysql/moco"
	"github.com/wandb/operator/pkg/wandb/manifest"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestMySQLInstanceConnectionWarning(t *testing.T) {
	ctx := t.Context()
	c, w := mysqlFixture(t)
	require.NoError(t, reconcileInstances(ctx, c, w, &manifest.Manifest{}))
	db := registeredMySQL(t, c, w)
	db.SetGroupVersionKind(v2.GroupVersion.WithKind("MySQLInstance"))
	db.Status.Conditions = []metav1.Condition{{Type: moco.MySQLReportedReadyType, Status: metav1.ConditionTrue, LastTransitionTime: metav1.Now()}}
	recorder := record.NewFakeRecorder(4)
	recorder.IncludeObject = true
	_, err := ReconcileMySQL(ctx, c, db, nil, recorder)
	require.NoError(t, err)
	require.Equal(t, common.ErrorState, db.Status.State)
	require.Len(t, recorder.Events, 1)
	event := <-recorder.Events
	require.Contains(t, event, "Warning MySQLConnectionInfoUnavailable")
	require.Contains(t, event, "kind=MySQLInstance")
}

func TestClickHouseInstanceInvalidNameWarning(t *testing.T) {
	ctx := t.Context()
	c, w := serviceFixture(t)
	spec := w.Spec.ClickHouse["default"].ManagedClickHouse
	spec.Name = strings.Repeat("a", altinity.MaxSpecNameLength()+1)
	w.Spec.ObjectStore["default"] = v2.ObjectStoreSpec{ExternalObjectStore: &v2.ObjectStoreConnection{
		Bucket: v2.LiteralValue("bucket"), AccessKey: v2.LiteralValue("id"), SecretKey: v2.LiteralValue("secret"),
	}}
	require.NoError(t, c.Update(ctx, w))
	require.NoError(t, reconcileInstances(ctx, c, w, &manifest.Manifest{}))
	_, err := runService(t, c, w, "ObjectStoreInstance/default")
	require.NoError(t, err)
	obj := &v2.ClickHouseInstance{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: spec.Namespace, Name: spec.Name}, obj))
	obj.SetGroupVersionKind(v2.GroupVersion.WithKind("ClickHouseInstance"))
	obj.Status.Conditions = []metav1.Condition{{Type: altinity.ClickHouseReportedReadyType, Status: metav1.ConditionTrue, LastTransitionTime: metav1.Now()}}
	recorder := record.NewFakeRecorder(4)
	recorder.IncludeObject = true
	_, err = ReconcileClickHouse(ctx, c, obj, nil, recorder)
	require.NoError(t, err)
	require.Equal(t, common.ErrorState, obj.Status.State)
	require.Len(t, recorder.Events, 1)
	event := <-recorder.Events
	require.Contains(t, event, "Warning ClickHouseInvalidName")
	require.Contains(t, event, "kind=ClickHouseInstance")
}
