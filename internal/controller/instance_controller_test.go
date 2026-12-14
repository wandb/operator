package controller

import (
	"testing"

	moco "github.com/cybozu-go/moco/api/v1beta2"
	"github.com/stretchr/testify/require"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/reconciler"
	chk "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse-keeper.altinity.com/v1"
	chi "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse.altinity.com/v1"
	seaweed "github.com/wandb/operator/pkg/vendored/seaweedfs-operator/seaweed.seaweedfs.com/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// Requests contain only namespace and name. Two kinds can legitimately share
// both, so each controller must read and update only its own kind.
func TestInstanceControllerIsolation(t *testing.T) {
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, v2.AddToScheme, moco.AddToScheme, chi.AddToScheme, chk.AddToScheme, seaweed.AddToScheme} {
		require.NoError(t, add(scheme))
	}
	const name = "shared"
	const ns = "default"
	w := &v2.WeightsAndBiases{ObjectMeta: metav1.ObjectMeta{Name: "parent", Namespace: ns, UID: "parent-id"}}
	w.Spec.MySQL = map[string]v2.MySQLSpec{"default": {ManagedMysql: &v2.ManagedMysqlSpec{Name: name, Namespace: ns}}}
	w.Spec.ObjectStore = map[string]v2.ObjectStoreSpec{"default": {ManagedObjectStore: &v2.ManagedObjectStoreSpec{Name: name, Namespace: ns}}}
	w.Spec.ClickHouse = map[string]v2.ClickHouseSpec{"default": {ManagedClickHouse: &v2.ManagedClickHouseSpec{Name: name, Namespace: ns}}}
	w.Spec.Kafka.ManagedKafka = &v2.ManagedKafkaSpec{Name: name, Namespace: ns}
	w.Status.InfraInstances = map[string]v2.InstanceRef{}
	cases := []struct {
		kind       string
		obj        client.Object
		controller func(client.Client) reconcile.Reconciler
	}{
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
		w.Status.InfraInstances[tc.kind+"/default"] = v2.InstanceRef{Name: name, Namespace: ns, UID: o.GetUID()}
		objects = append(objects, o)
	}
	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(objects...).WithObjects(objects...).WithObjects(w).Build()
			req := ctrl.Request{NamespacedName: client.ObjectKey{Namespace: ns, Name: name}}
			require.Equal(t, []ctrl.Request{req}, instanceRequests(tc.kind)(t.Context(), w))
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
