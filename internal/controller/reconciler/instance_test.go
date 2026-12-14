package reconciler

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wandb/operator/pkg/wandb/manifest"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	mocoapi "github.com/cybozu-go/moco/api/v1beta2"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity"
	"github.com/wandb/operator/internal/controller/infra/managed/mysql/moco"
	chk "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse-keeper.altinity.com/v1"
	chi "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse.altinity.com/v1"
	seaweed "github.com/wandb/operator/pkg/vendored/seaweedfs-operator/seaweed.seaweedfs.com/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func serviceFixture(t *testing.T) (client.Client, *v2.WeightsAndBiases) {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, v2.AddToScheme, mocoapi.AddToScheme, chi.AddToScheme, chk.AddToScheme, seaweed.AddToScheme} {
		require.NoError(t, add(scheme))
	}
	w := &v2.WeightsAndBiases{ObjectMeta: metav1.ObjectMeta{Name: "example", Namespace: "default", UID: "original", Finalizers: []string{CleanupFinalizer}, Annotations: map[string]string{trackingID: "sample:apps.wandb.com/WeightsAndBiases:default/example"}}}
	w.Spec.RetentionPolicy.OnDelete = v2.DetachOnDelete
	w.Spec.MySQL = map[string]v2.MySQLSpec{"default": {ManagedMysql: &v2.ManagedMysqlSpec{Name: "db", Namespace: w.Namespace}}}
	w.Spec.ClickHouse = map[string]v2.ClickHouseSpec{"default": {ManagedClickHouse: &v2.ManagedClickHouseSpec{Name: "example-clickhouse", Namespace: w.Namespace}}}
	w.Spec.Kafka.ManagedKafka = &v2.ManagedKafkaSpec{Name: "broker", Namespace: w.Namespace}
	w.Spec.ObjectStore = map[string]v2.ObjectStoreSpec{"default": {ManagedObjectStore: &v2.ManagedObjectStoreSpec{Name: "store", Namespace: w.Namespace}}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(w, &v2.MySQLInstance{}, &v2.ObjectStoreInstance{}, &v2.ClickHouseInstance{}, &v2.BufstreamInstance{}).WithInterceptorFuncs(interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, o client.Object, opts ...client.CreateOption) error {
			o.SetUID(types.UID(uuid.NewString()))
			return c.Create(ctx, o, opts...)
		},
	}).WithObjects(w).Build()
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(w), w))
	return c, w
}

func runService(t *testing.T, c client.Client, w *v2.WeightsAndBiases, id string) (Instance, error) {
	t.Helper()
	ref := w.Status.InfraInstances[id]
	kind, _, _ := strings.Cut(id, "/")
	obj := NewInstance(kind)
	err := c.Get(t.Context(), client.ObjectKey{Name: ref.Name, Namespace: ref.Namespace}, obj)
	if err != nil {
		return Instance{}, err
	}
	_, err = ReconcileInstance(t.Context(), c, obj)
	return InstanceFor(obj), err
}

func TestBetaInstanceTransfer(t *testing.T) {
	for _, policy := range []v2.OnDeletePolicy{v2.DetachOnDelete, v2.PurgeOnDelete} {
		t.Run(string(policy), func(t *testing.T) {
			ctx := t.Context()
			c, w := serviceFixture(t)
			w.Spec.RetentionPolicy.OnDelete = policy
			require.NoError(t, c.Update(ctx, w))
			create := func(o client.Object, name string, owner client.Object) {
				t.Helper()
				o.SetNamespace(w.Namespace)
				o.SetName(name)
				if owner != nil {
					require.NoError(t, ctrl.SetControllerReference(owner, o, c.Scheme()))
				}
				require.NoError(t, c.Create(ctx, o))
			}
			mysql := &mocoapi.MySQLCluster{}
			create(mysql, "db", w)
			sts := &appsv1.StatefulSet{}
			sts.Spec.VolumeClaimTemplates = []corev1.PersistentVolumeClaim{{ObjectMeta: metav1.ObjectMeta{Name: "data"}}}
			create(sts, "moco-db", mysql)
			claim := &corev1.PersistentVolumeClaim{}
			create(claim, "data-moco-db-0", nil)
			other := &corev1.PersistentVolumeClaim{}
			create(other, "data-moco-db-backup", nil)
			pw := &corev1.Secret{Data: map[string][]byte{"password": []byte("unchanged"), "rootPassword": []byte("original")}}
			pw.Labels = moco.BuildWandbMysqlLabels(w)
			create(pw, "db-db-password", nil)
			store := &seaweed.Seaweed{}
			create(store, "store", w)
			config := &corev1.Secret{}
			create(config, "store-s3-config", store)
			ch := &chi.ClickHouseInstallation{}
			create(ch, "example-clickhouse", w)
			keeper := &chk.ClickHouseKeeperInstallation{}
			create(keeper, altinity.KeeperNsName(w.Spec.ClickHouse["default"].ManagedClickHouse).Name, w)
			broker, etcd := &v2.Application{}, &v2.Application{}
			create(broker, "broker", w)
			create(etcd, "broker-etcd", w)
			require.Error(t, CheckInstanceDeletion(ctx, c, w))
			require.NoError(t, reconcileInstances(ctx, c, w, nil))
			require.Len(t, w.Status.InfraInstances, 4)
			require.Error(t, CheckInstanceDeletion(ctx, c, w))
			for id, ref := range w.Status.InfraInstances {
				i, err := runService(t, c, w, id)
				require.NoError(t, err)
				require.True(t, i.State.Adopted)
				require.Equal(t, ref.UID, i.GetUID())
				require.Empty(t, i.GetOwnerReferences())
				require.Equal(t, w.Annotations[trackingID], i.GetAnnotations()[trackingID])
			}
			require.NoError(t, CheckInstanceDeletion(ctx, c, w))
			ownerByResource := map[client.Object]string{mysql: "MySQLInstance", pw: "MySQLInstance", store: "ObjectStoreInstance", ch: "ClickHouseInstance", keeper: "ClickHouseInstance", etcd: "BufstreamInstance", broker: "BufstreamInstance"}
			unchanged := func(o client.Object) {
				t.Helper()
				uid := o.GetUID()
				require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(o), o))
				require.Equal(t, uid, o.GetUID())
			}
			check := func() {
				for o, kind := range ownerByResource {
					unchanged(o)
					require.True(t, soleOwner(o, w.Status.InfraInstances[kind+"/default"].UID))
				}
				unchanged(config)
				require.True(t, soleOwner(config, store.UID))
				unchanged(claim)
				require.Equal(t, moco.BuildWandbMysqlLabels(w), claim.Labels)
				require.Equal(t, []byte("unchanged"), pw.Data["password"])
			}
			check()
			mixed := w.DeepCopy()
			mixed.Spec.RetentionPolicy.OnDelete = v2.DetachOnDelete
			mixed.Spec.ObjectStore["default"].ManagedObjectStore.RetentionPolicy = &v2.RetentionPolicy{OnDelete: v2.PurgeOnDelete}
			require.ErrorContains(t, CheckInstanceDeletion(ctx, c, mixed), "cannot purge")
			require.NoError(t, c.Delete(ctx, w))
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(w), w))
			done := false
			for round := 0; round < 24 && !done; round++ {
				var err error
				done, err = releaseInstances(ctx, c, w)
				require.NoError(t, err)
				if round == 0 && policy == v2.PurgeOnDelete {
					require.Empty(t, w.Status.InfraInstances["ObjectStoreInstance/default"].Release)
				}
				for id, ref := range w.Status.InfraInstances {
					if ref.Purged || ref.Release == "" {
						continue
					}
					i, err := runService(t, c, w, id)
					require.NoError(t, err)
					if policy == v2.DetachOnDelete {
						require.Empty(t, i.GetAnnotations()[trackingID])
						require.Equal(t, policy, i.State.Released)
					}
				}
				if err := c.Get(ctx, client.ObjectKeyFromObject(keeper), keeper); err == nil && keeper.Spec.Stop.IsTrue() && keeper.Status == nil {
					// Confirm a retry cannot proceed on the desired stop flag alone.
					_, err := runService(t, c, w, "ClickHouseInstance/default")
					require.NoError(t, err)
					unchanged(keeper)
					keeper.Status = &chk.Status{Status: chk.StatusCompleted, NormalizedCRCompleted: keeper.DeepCopy()}
					require.NoError(t, c.Update(ctx, keeper))
				}
				// The fake API has no garbage collector for provider-owned dependents.
				for parent, child := range map[client.Object]client.Object{mysql: sts, store: config} {
					if apierrors.IsNotFound(c.Get(ctx, client.ObjectKeyFromObject(parent), parent)) {
						require.NoError(t, client.IgnoreNotFound(c.Delete(ctx, child)))
					}
				}
			}
			require.True(t, done)
			unchanged(other)
			require.Empty(t, other.Labels)
			if policy == v2.DetachOnDelete {
				check()
				return
			}
			for o := range ownerByResource {
				require.True(t, apierrors.IsNotFound(c.Get(ctx, client.ObjectKeyFromObject(o), o)))
			}
			require.True(t, apierrors.IsNotFound(c.Get(ctx, client.ObjectKeyFromObject(claim), claim)))
		})
	}
}

func TestManagedProviderCreation(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("run make test to configure envtest")
	}
	f, w := serviceFixture(t)
	repo := filepath.Join("..", "..", "..")
	env := &envtest.Environment{Scheme: f.Scheme(), ErrorIfCRDPathMissing: true, CRDDirectoryPaths: []string{filepath.Join(repo, "config/crd/bases"), filepath.Join(repo, "pkg/vendored/moco/crds"), filepath.Join(repo, "pkg/vendored/seaweedfs-operator/crds"), filepath.Join(repo, "pkg/vendored/altinity-clickhouse/crds")}}
	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, env.Stop()) })
	c, err := client.New(cfg, client.Options{Scheme: f.Scheme()})
	require.NoError(t, err)
	ctx := t.Context()
	w.ResourceVersion = ""
	w.UID = ""
	w.Spec.Size = v2.SizeDev
	w.Spec.RetentionPolicy.OnDelete = v2.PurgeOnDelete
	w.Spec.Wandb.Hostname = "https://example.test"
	w.Spec.Wandb.Features = map[string]bool{}
	db := w.Spec.MySQL["default"].ManagedMysql
	db.StorageSize = "10Gi"
	db.Replicas = 1
	store := w.Spec.ObjectStore["default"].ManagedObjectStore
	store.Config.AccessKey = "example"
	store.StorageSize = "10Gi"
	store.Replicas = 1
	store.Copies = 1
	click := w.Spec.ClickHouse["default"].ManagedClickHouse
	click.StorageSize = "10Gi"
	click.Replicas = 1
	click.Keeper.Replicas = 1
	click.Keeper.StorageSize = "1Gi"
	click.ObjectStorage.Prefix = "clickhouse/"
	k := w.Spec.Kafka.ManagedKafka
	k.StorageSize = "1Gi"
	k.Replicas = 1
	require.NoError(t, c.Create(ctx, w))
	require.NoError(t, reconcileInstances(ctx, c, w, nil))
	for id := range w.Status.InfraInstances {
		_, err := runService(t, c, w, id)
		require.NoError(t, err)
	}
	require.NoError(t, reconcileInstances(ctx, c, w, &manifest.Manifest{}))
	check := func(id string, targets ...string) Instance {
		t.Helper()
		i, err := runService(t, c, w, id+"/default")
		require.NoError(t, err)
		for _, cond := range i.State.Conditions {
			require.NotEqual(t, "ApiError", cond.Reason, "%s: %v", id, cond)
			require.NotEqual(t, "ControllerError", cond.Reason, "%s: %v", id, cond)
		}
		for _, target := range targets {
			require.NotEmpty(t, i.State.Resources[target], "%s missing, conditions %v", target, i.State.Conditions)
		}
		return i
	}
	for pass := range 2 {
		check("MySQLInstance", "MySQLCluster/db", "Secret/db-db-password", "ConfigMap/db-mycnf")
		i := check("ObjectStoreInstance", "Seaweed/store", "Secret/store-s3-config", "Secret/store-objectstore-connection")
		if pass == 0 {
			// Beta adoption initially assigns a controller reference. The
			// connection writer uses a plain reference to that same UID.
			secret := &corev1.Secret{}
			key := client.ObjectKey{Namespace: w.Namespace, Name: "store-objectstore-connection"}
			require.NoError(t, c.Get(ctx, key, secret))
			require.NoError(t, common.SetInstanceController(i.Object, c.Scheme(), secret))
			require.NoError(t, c.Update(ctx, secret))
		}
		// There is no SeaweedFS operator in envtest to report readiness.
		i.State.Ready = true
		require.NoError(t, c.Status().Update(ctx, i.Object))
		check("ClickHouseInstance", "ClickHouseInstallation/example-clickhouse", "ClickHouseKeeperInstallation/"+altinity.KeeperNsName(click).Name)
		server := &chi.ClickHouseInstallation{}
		require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: w.Namespace, Name: click.Name}, server))
		require.Equal(t, chi.PVCReclaimPolicyRetain, server.Spec.Templates.VolumeClaimTemplates[0].PVCReclaimPolicy)
		check("BufstreamInstance", "Application/broker", "Application/broker-etcd", "Secret/broker-storage-credentials", "ConfigMap/broker-config")
	}
	require.NoError(t, reconcileInstances(ctx, c, w, &manifest.Manifest{}))
	require.True(t, w.Status.ObjectStoreStatus["default"].Ready)
	require.Empty(t, w.Status.ObjectStoreStatus["default"].Conditions)
	require.NoError(t, CheckInstanceDeletion(ctx, c, w))
}

func TestServiceInstanceRejectsForeignAndReplacedObjects(t *testing.T) {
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

func TestServiceInstanceExternalCredentials(t *testing.T) {
	ctx := t.Context()
	c, w := serviceFixture(t)
	src := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "user-secret", Namespace: w.Namespace}, Data: map[string][]byte{"password": []byte("original")}}
	require.NoError(t, c.Create(ctx, src))
	w.Spec.Kafka.ManagedKafka = nil
	w.Spec.ObjectStore = nil
	w.Spec.ClickHouse = nil
	w.Spec.MySQL["default"] = v2.MySQLSpec{ExternalMysql: &v2.MysqlConnection{
		Host: v2.LiteralValue("db.example"), Port: v2.LiteralValue("3306"), Database: v2.LiteralValue("db"), Username: v2.LiteralValue("user"), Password: v2.ValueFromSecret(src.Name, "password", false)}}
	w.Spec.RetentionPolicy.OnDelete = v2.PurgeOnDelete
	require.NoError(t, c.Update(ctx, w))
	require.NoError(t, reconcileInstances(ctx, c, w, &manifest.Manifest{}))
	const id = "MySQLInstance/default"
	for range 2 {
		_, err := runService(t, c, w, id)
		require.NoError(t, err)
	}
	out := &corev1.Secret{}
	key := client.ObjectKey{Namespace: w.Namespace, Name: "wandb-mysql-connection"}
	require.NoError(t, c.Get(ctx, key, out))
	require.True(t, soleOwner(out, w.Status.InfraInstances[id].UID))
	require.NoError(t, c.Delete(ctx, w))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(w), w))
	_, err := releaseInstances(ctx, c, w)
	require.NoError(t, err)
	_, err = runService(t, c, w, id)
	require.NoError(t, err)
	require.True(t, apierrors.IsNotFound(c.Get(ctx, key, out)))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(src), src))
	require.Empty(t, src.OwnerReferences)
	require.Equal(t, []byte("original"), src.Data["password"])
}
