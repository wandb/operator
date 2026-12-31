package reconciler

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity"
	"github.com/wandb/operator/internal/observability/telemetry"
	chk "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse-keeper.altinity.com/v1"
	chi "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse.altinity.com/v1"
	seaweed "github.com/wandb/operator/pkg/vendored/seaweedfs-operator/seaweed.seaweedfs.com/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestStorageRolloutDefersOnlyBoundConsumers(t *testing.T) {
	ctx := t.Context()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, v2.AddToScheme, seaweed.AddToScheme, chi.AddToScheme, chk.AddToScheme} {
		require.NoError(t, add(scheme))
	}
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "test.yaml"), []byte("{}"), 0600))

	for _, tc := range []struct {
		name, dedicated string
	}{
		{"shared default", ""},
		{"separate broker storage", "bufstream"},
		{"separate ClickHouse storage", "clickhouse"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &v2.WeightsAndBiases{ObjectMeta: metav1.ObjectMeta{Name: "wandb", Namespace: "default", UID: "installation", Finalizers: []string{CleanupFinalizer}}}
			w.Spec.Tolerations = &[]corev1.Toleration{}
			w.Spec.Wandb = v2.WandbAppSpec{ManifestRepository: "file://" + dir, Version: "test", ServiceAccount: v2.ServiceAccountSpec{ServiceAccountName: "wandb"}}
			w.Spec.Kafka.ManagedKafka = &v2.ManagedKafkaSpec{Name: "broker", Namespace: w.Namespace, Replicas: 2}
			w.Spec.ClickHouse = map[string]v2.ClickHouseSpec{"default": {ManagedClickHouse: &v2.ManagedClickHouseSpec{
				Name: "analytics", Namespace: w.Namespace, Replicas: 1, StorageSize: "10Gi",
				Keeper: v2.ClickHouseKeeperSpec{Replicas: 1, StorageSize: "1Gi"},
			}}}
			w.Spec.ObjectStore = map[string]v2.ObjectStoreSpec{"default": {ManagedObjectStore: &v2.ManagedObjectStoreSpec{
				Name: "store", Namespace: w.Namespace, Replicas: 1, StorageSize: "10Gi", Config: v2.ObjectStoreConfig{AccessKey: "admin"},
			}}}
			// A previous healthy pass left a usable connection even though this pass updates Seaweed.
			conn := v2.ObjectStoreConnection{Bucket: v2.LiteralValue("bucket"), Endpoint: v2.LiteralValue("s3.example.com")}
			w.Status.ObjectStoreStatus = map[string]v2.ObjectStoreInfraStatus{"default": {WBInfraStatus: v2.WBInfraStatus{Ready: true}, Connection: conn}}
			// Old status can still refer to a previously dedicated store.
			w.Status.ObjectStoreStatus["bufstream"] = w.Status.ObjectStoreStatus["default"]
			w.Status.ObjectStoreStatus["clickhouse"] = w.Status.ObjectStoreStatus["default"]
			if tc.dedicated != "" {
				w.Spec.ObjectStore[tc.dedicated] = v2.ObjectStoreSpec{ExternalObjectStore: &conn}
			} else {
				// Both instances share the same PVC selector. Waiting to create one must never purge the other.
				second := w.Spec.ClickHouse["default"].ManagedClickHouse.DeepCopy()
				second.Name = "second"
				second.RetentionPolicy = &v2.RetentionPolicy{OnDelete: v2.PurgeOnDelete}
				w.Spec.ClickHouse["second"] = v2.ClickHouseSpec{ManagedClickHouse: second}
			}
			store := &seaweed.Seaweed{ObjectMeta: metav1.ObjectMeta{Name: "store", Namespace: w.Namespace, UID: "store"}}
			broker := &v2.Application{ObjectMeta: metav1.ObjectMeta{Name: "broker", Namespace: w.Namespace}}
			analytics := &chi.ClickHouseInstallation{ObjectMeta: metav1.ObjectMeta{Name: "analytics", Namespace: w.Namespace}}
			for _, obj := range []client.Object{store, broker, analytics} {
				require.NoError(t, ctrl.SetControllerReference(w, obj, scheme))
				obj.SetResourceVersion("1")
			}
			claim := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{
				Name: "data-analytics-0", Namespace: w.Namespace, Labels: altinity.BuildWandbClickhouseLabels(w),
			}}
			c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(w, store).WithObjects(w, store, broker, analytics, claim).
				WithInterceptorFuncs(interceptor.Funcs{
					// The fake client omits the API server's StringData conversion for connection Secrets.
					Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
						if s, ok := obj.(*corev1.Secret); ok && s.StringData != nil {
							s.Data = make(map[string][]byte)
							for key, value := range s.StringData {
								s.Data[key] = []byte(value)
							}
							s.StringData = nil
						}
						return c.Create(ctx, obj, opts...)
					},
				}).Build()
			var liveReads []string
			apiReader := interceptor.NewClient(c, interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					liveReads = append(liveReads, key.Name)
					return c.Get(ctx, key, obj, opts...)
				},
			})
			_, err := Reconcile(ctx, c, apiReader, record.NewFakeRecorder(20), w, telemetry.DefaultTelemetryRuntimeConfig())
			require.NoError(t, err)
			// The missing master must be detected through the same live reader as the Seaweed root.
			require.Contains(t, liveReads, "store")
			require.Contains(t, liveReads, "store-master")
			require.False(t, w.Status.ObjectStoreStatus["default"].Ready)
			require.Equal(t, common.PendingState, w.Status.ObjectStoreStatus["default"].State)
			if tc.dedicated != "" {
				require.True(t, w.Status.ObjectStoreStatus[tc.dedicated].Ready)
			} else {
				key := client.ObjectKey{Namespace: w.Namespace, Name: "second"}
				require.True(t, apierrors.IsNotFound(c.Get(ctx, key, &chi.ClickHouseInstallation{})))
				require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(claim), claim))
				require.True(t, claim.DeletionTimestamp.IsZero())
			}
			for _, obj := range []client.Object{store, broker, analytics} {
				require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(obj), obj))
			}
			require.NotEqual(t, "1", store.ResourceVersion)
			require.Equal(t, tc.dedicated == "bufstream", broker.ResourceVersion != "1", "broker updated")
			require.Equal(t, tc.dedicated == "clickhouse", analytics.ResourceVersion != "1", "ClickHouse updated, conditions %v", w.Status.ClickHouseStatus["default"].Conditions)
		})
	}
}
