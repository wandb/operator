package controller

import (
	"testing"

	moco "github.com/cybozu-go/moco/api/v1beta2"
	"github.com/stretchr/testify/require"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/reconciler"
	chk "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse-keeper.altinity.com/v1"
	chi "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse.altinity.com/v1"
	redis "github.com/wandb/operator/pkg/vendored/redis-operator/redis/v1beta2"
	replication "github.com/wandb/operator/pkg/vendored/redis-operator/redisreplication/v1beta2"
	sentinel "github.com/wandb/operator/pkg/vendored/redis-operator/redissentinel/v1beta2"
	seaweed "github.com/wandb/operator/pkg/vendored/seaweedfs-operator/seaweed.seaweedfs.com/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func TestStorageRolloutObservationEnqueuesParent(t *testing.T) {
	old := &v2.ObjectStoreInstance{}
	old.Status.Ready = true
	next := old.DeepCopy()
	update := event.UpdateEvent{ObjectOld: old, ObjectNew: next}
	require.False(t, instanceSummaryChanged(update))
	next.Status.ObservedSeaweedSpecHash = "current"
	require.True(t, instanceSummaryChanged(update))
}

// Requests contain only namespace and name. Two kinds can legitimately share
// both, so each controller must read and update only its own kind.
func TestInstanceControllerIsolation(t *testing.T) {
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, v2.AddToScheme, moco.AddToScheme, chi.AddToScheme, chk.AddToScheme, seaweed.AddToScheme, redis.AddToScheme, replication.AddToScheme, sentinel.AddToScheme} {
		require.NoError(t, add(scheme))
	}
	const name = "shared"
	const ns = "default"
	w := &v2.WeightsAndBiases{ObjectMeta: metav1.ObjectMeta{Name: "parent", Namespace: ns, UID: "parent-id"}}
	w.Spec.Redis = map[string]v2.RedisSpec{"default": {ManagedRedis: &v2.ManagedRedisSpec{Name: name, Namespace: ns}}}
	w.Spec.MySQL = map[string]v2.MySQLSpec{"default": {ManagedMysql: &v2.ManagedMysqlSpec{Name: name, Namespace: ns}}}
	w.Spec.ObjectStore = map[string]v2.ObjectStoreSpec{"default": {ManagedObjectStore: &v2.ManagedObjectStoreSpec{Name: name, Namespace: ns}}}
	w.Spec.ClickHouse = map[string]v2.ClickHouseSpec{"default": {ManagedClickHouse: &v2.ManagedClickHouseSpec{Name: name, Namespace: ns}}}
	w.Spec.Kafka.ManagedKafka = &v2.ManagedKafkaSpec{Name: name, Namespace: ns}

	cases := []struct {
		kind       string
		obj        client.Object
		controller func(client.Client) reconcile.Reconciler
	}{
		{"RedisInstance", &v2.RedisInstance{Spec: v2.RedisInstanceSpec{Managed: w.Spec.Redis["default"].ManagedRedis}}, func(c client.Client) reconcile.Reconciler { return &RedisInstanceReconciler{Client: c} }},
		{"MySQLInstance", &v2.MySQLInstance{Spec: v2.MySQLInstanceSpec{Managed: w.Spec.MySQL["default"].ManagedMysql}}, func(c client.Client) reconcile.Reconciler { return &MySQLInstanceReconciler{Client: c} }},
		{"ObjectStoreInstance", &v2.ObjectStoreInstance{Spec: v2.ObjectStoreInstanceSpec{Managed: w.Spec.ObjectStore["default"].ManagedObjectStore}}, func(c client.Client) reconcile.Reconciler { return &ObjectStoreInstanceReconciler{Client: c} }},
		{"ClickHouseInstance", &v2.ClickHouseInstance{Spec: v2.ClickHouseInstanceSpec{Managed: w.Spec.ClickHouse["default"].ManagedClickHouse}}, func(c client.Client) reconcile.Reconciler { return &ClickHouseInstanceReconciler{Client: c} }},
		{"BufstreamInstance", &v2.BufstreamInstance{Spec: v2.BufstreamInstanceSpec{Managed: w.Spec.Kafka.ManagedKafka}}, func(c client.Client) reconcile.Reconciler { return &BufstreamInstanceReconciler{Client: c} }},
	}
	var objects []client.Object
	for _, tc := range cases {
		o := tc.obj
		o.SetName(name)
		o.SetNamespace(ns)
		o.SetUID(types.UID(tc.kind))
		*reconciler.InstanceFor(o).Inputs = v2.InstanceInputs{Installation: w.Name, InstallationNamespace: ns, InstallationUID: w.UID, Key: "default"}
		i := reconciler.InstanceFor(o)
		i.Inputs.Phase, i.Inputs.BoundUID = v2.InstanceAdoptBeta, o.GetUID()
		w.Finalizers = []string{reconciler.CleanupFinalizer}
		require.NoError(t, ctrl.SetControllerReference(w, o, scheme))
		summary := v2.InstanceSummary{Ref: v2.InstanceReference{Name: name, Namespace: ns, UID: o.GetUID()}}
		group := map[string]v2.InstanceSummary{"default": summary}
		switch tc.kind {
		case "RedisInstance":
			w.Status.RedisStatus = group
		case "MySQLInstance":
			w.Status.MySQLStatus = group
		case "ObjectStoreInstance":
			w.Status.ObjectStoreStatus = group
		case "ClickHouseInstance":
			w.Status.ClickHouseStatus = group
		case "BufstreamInstance":
			w.Status.KafkaStatus = &summary
		}
		objects = append(objects, o)
	}
	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(objects...).WithObjects(objects...).WithObjects(w).Build()
			req := ctrl.Request{NamespacedName: client.ObjectKey{Namespace: ns, Name: name}}
			require.Equal(t, []ctrl.Request{{NamespacedName: client.ObjectKeyFromObject(w)}}, instanceParent(t.Context(), tc.obj))
			r := tc.controller(c)
			_, err := r.Reconcile(t.Context(), req)
			require.NoError(t, err)
			for _, other := range cases {
				got := other.obj.DeepCopyObject().(client.Object)
				require.NoError(t, c.Get(t.Context(), req.NamespacedName, got))
				require.Equal(t, other.kind == tc.kind, reconciler.InstanceFor(got).State.Adopted, other.kind)
			}
		})
	}
}
