package reconciler

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	mocoapi "github.com/cybozu-go/moco/api/v1beta2"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	externalredis "github.com/wandb/operator/internal/controller/infra/external/redis"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity"
	"github.com/wandb/operator/internal/controller/infra/managed/mysql/moco"
	chk "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse-keeper.altinity.com/v1"
	chi "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse.altinity.com/v1"
	seaweed "github.com/wandb/operator/pkg/vendored/seaweedfs-operator/seaweed.seaweedfs.com/v1"
	"github.com/wandb/operator/pkg/wandb/manifest"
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
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

// Reconciler-only fixtures have no webhook server. Controller envtest covers the actual admission probe.
type protectedInstanceClient struct{ client.Client }

func (c protectedInstanceClient) Delete(ctx context.Context, obj client.Object, opts ...client.DeleteOption) error {
	options := (&client.DeleteOptions{}).ApplyOptions(opts)
	if _, parent := obj.(*v2.WeightsAndBiases); !parent && len(options.DryRun) > 0 {
		return apierrors.NewForbidden(v2.GroupVersion.WithResource("instances").GroupResource(), obj.GetName(), errors.New(InstanceAdmissionDenied))
	}
	if _, ok := obj.(*v2.WeightsAndBiases); ok && len(options.DryRun) > 0 {
		return apierrors.NewForbidden(v2.GroupVersion.WithResource("weightsandbiases").GroupResource(), obj.GetName(), errors.New(InstallationAdmissionDenied))
	}
	return c.Client.Delete(ctx, obj, opts...)
}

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
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(w, &v2.RedisInstance{}, &v2.MySQLInstance{}, &v2.ObjectStoreInstance{}, &v2.ClickHouseInstance{}, &v2.BufstreamInstance{}).WithInterceptorFuncs(interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, o client.Object, opts ...client.CreateOption) error {
			o.SetUID(types.UID(uuid.NewString()))
			return c.Create(ctx, o, opts...)
		},
	}).WithObjects(w).Build()
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(w), w))
	return protectedInstanceClient{c}, w
}

func runService(t *testing.T, c client.Client, w *v2.WeightsAndBiases, id string) (Instance, error) {
	t.Helper()
	ref := summaryFor(w, id).Ref
	kind, _, _ := strings.Cut(id, "/")
	obj := NewInstance(kind)
	err := c.Get(t.Context(), client.ObjectKey{Name: ref.Name, Namespace: ref.Namespace}, obj)
	if err != nil {
		return Instance{}, err
	}
	switch i := obj.(type) {
	case *v2.RedisInstance:
		_, err = ReconcileRedis(t.Context(), c, i, nil, nil)
	case *v2.MySQLInstance:
		_, err = ReconcileMySQL(t.Context(), c, i, nil, nil)
	case *v2.ObjectStoreInstance:
		_, err = ReconcileObjectStore(t.Context(), c, i, nil, nil)
	case *v2.ClickHouseInstance:
		_, err = ReconcileClickHouse(t.Context(), c, i, nil, nil)
	case *v2.BufstreamInstance:
		_, err = ReconcileBufstream(t.Context(), c, i, nil, nil)
	default:
		t.Fatalf("unhandled instance %T", obj)
	}
	return InstanceFor(obj), err
}

func TestBetaInstanceTransfer(t *testing.T) {
	for _, policy := range []v2.OnDeletePolicy{v2.DetachOnDelete, v2.PurgeOnDelete} {
		t.Run(string(policy), func(t *testing.T) {
			ctx := t.Context()
			c, w := serviceFixture(t)
			w.Spec.Redis = map[string]v2.RedisSpec{"default": {ExternalRedis: &v2.RedisConnection{Host: v2.LiteralValue("example.test")}}}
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
			redisConn := &corev1.Secret{}
			create(redisConn, externalredis.ConnectionSecretNameFor("default"), w)
			mysql := &mocoapi.MySQLCluster{}
			create(mysql, "db", w)
			sts := &appsv1.StatefulSet{}
			sts.Spec.VolumeClaimTemplates = []corev1.PersistentVolumeClaim{{ObjectMeta: metav1.ObjectMeta{Name: "data"}}}
			create(sts, "moco-db", mysql)
			claim := &corev1.PersistentVolumeClaim{}
			create(claim, "data-moco-db-0", mysql)
			other := &corev1.PersistentVolumeClaim{}
			create(other, "data-moco-db-backup", nil)
			pw := &corev1.Secret{Data: map[string][]byte{"password": []byte("unchanged"), "rootPassword": []byte("original")}}
			pw.Labels = common.BuildWandbLabels(w, moco.MysqlModuleName)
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
			require.Len(t, registeredInstances(w), 5)
			require.Error(t, CheckInstanceDeletion(ctx, c, w))
			for id, summary := range registeredInstances(w) {
				i, err := runService(t, c, w, id)
				require.NoError(t, err)
				require.True(t, i.State.Adopted)
				require.Equal(t, summary.Ref.UID, i.GetUID())
				require.True(t, metav1.IsControlledBy(i.Object, w))
				require.Empty(t, i.GetAnnotations()[trackingID])
			}
			require.NoError(t, CheckInstanceDeletion(ctx, c, w))
			ownerByResource := map[client.Object]string{redisConn: "RedisInstance", mysql: "MySQLInstance", pw: "MySQLInstance", store: "ObjectStoreInstance", ch: "ClickHouseInstance", keeper: "ClickHouseInstance", etcd: "BufstreamInstance", broker: "BufstreamInstance"}
			unchanged := func(o client.Object) {
				t.Helper()
				uid := o.GetUID()
				require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(o), o))
				require.Equal(t, uid, o.GetUID())
			}
			check := func() {
				for o, kind := range ownerByResource {
					unchanged(o)
					require.True(t, soleOwner(o, summaryFor(w, kind+"/default").Ref.UID))
				}
				unchanged(config)
				require.True(t, soleOwner(config, store.UID))
				unchanged(claim)
				require.Equal(t, common.BuildWandbLabels(w, moco.MysqlModuleName), claim.Labels)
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
					require.Empty(t, w.Status.ObjectStoreStatus["default"].Release)
				}
				for id, summary := range registeredInstances(w) {
					if summary.Purged || summary.Release == "" {
						continue
					}
					i, err := runService(t, c, w, id)
					require.NoError(t, err)
					if policy == v2.DetachOnDelete {
						require.Empty(t, i.GetAnnotations()[trackingID])
						require.Empty(t, i.GetOwnerReferences())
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
				replacement := recreateInstallation(t, c, w)
				require.NoError(t, reconcileInstances(ctx, c, replacement, nil))
				require.NoError(t, CheckInstanceDeletion(ctx, c, replacement))
				for id, original := range registeredInstances(w) {
					s := summaryFor(replacement, id)
					require.Equal(t, original.Ref.UID, s.Ref.UID)
					require.Empty(t, s.Release)
					i, err := runService(t, c, replacement, id)
					require.NoError(t, err)
					require.True(t, i.State.Adopted)
					require.Empty(t, i.State.Released)
					require.Equal(t, replacement.UID, i.Inputs.InstallationUID)
					require.True(t, metav1.IsControlledBy(i.Object, replacement))
				}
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
	raw, err := client.New(cfg, client.Options{Scheme: f.Scheme()})
	require.NoError(t, err)
	c := protectedInstanceClient{raw}
	ctx := t.Context()
	w.ResourceVersion = ""
	w.UID = ""
	w.Spec.Size = v2.SizeDev
	w.Spec.RetentionPolicy.OnDelete = v2.DetachOnDelete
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
	for id := range registeredInstances(w) {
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
	for range 2 {
		mysql := check("MySQLInstance", "MySQLCluster/db", "ConfigMap/db-mycnf")
		require.NotContains(t, mysql.State.Resources, "Secret/db-db-password")
		i := check("ObjectStoreInstance", "ServiceAccount/store", "Seaweed/store", "Secret/store-s3-config", "Secret/store-objectstore-connection")
		secret := &corev1.Secret{}
		require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: w.Namespace, Name: "store-objectstore-connection"}, secret))
		require.True(t, metav1.IsControlledBy(secret, i.Object))
		// There is no SeaweedFS operator in envtest to report readiness.
		i.State.Ready = true
		require.NoError(t, c.Status().Update(ctx, i.Object))
		check("ClickHouseInstance", "ServiceAccount/"+click.Name, "ServiceAccount/"+altinity.KeeperNsName(click).Name, "ClickHouseInstallation/example-clickhouse", "ClickHouseKeeperInstallation/"+altinity.KeeperNsName(click).Name)
		server := &chi.ClickHouseInstallation{}
		require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: w.Namespace, Name: click.Name}, server))
		require.Equal(t, chi.PVCReclaimPolicyRetain, server.Spec.Templates.VolumeClaimTemplates[0].PVCReclaimPolicy)
		check("BufstreamInstance", "ServiceAccount/"+k.Name, "Application/broker", "Application/broker-etcd", "Secret/broker-storage-credentials", "ConfigMap/broker-config")
	}
	require.NoError(t, reconcileInstances(ctx, c, w, &manifest.Manifest{}))
	require.True(t, w.Status.ObjectStoreStatus["default"].Ready)
	require.Equal(t, "store-objectstore-connection", w.Status.ObjectStoreStatus["default"].ConnectionSecretRef.Name)
	require.NoError(t, CheckInstanceDeletion(ctx, c, w))
	_, err = runMysqlInitJob(ctx, c, w, manifest.Manifest{})
	require.NoError(t, err)
	original := registeredInstances(w)
	accounts := map[string]types.UID{}
	for id, s := range original {
		kind, _, _ := strings.Cut(id, "/")
		obj := NewInstance(kind)
		require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: s.Ref.Namespace, Name: s.Ref.Name}, obj))
		for resource, uid := range InstanceFor(obj).State.Resources {
			if name, ok := strings.CutPrefix(resource, "ServiceAccount/"); ok {
				accounts[name] = uid
			}
		}
	}
	require.Len(t, accounts, 4)
	verifyAccounts := func() {
		t.Helper()
		for name, uid := range accounts {
			sa := &corev1.ServiceAccount{}
			require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: w.Namespace, Name: name}, sa))
			require.Equal(t, uid, sa.UID)
			require.NotNil(t, metav1.GetControllerOf(sa))
			require.NotEqual(t, w.UID, metav1.GetControllerOf(sa).UID)
		}
	}
	require.NoError(t, c.Delete(ctx, w))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(w), w))
	_, err = releaseInstances(ctx, c, w)
	require.NoError(t, err)
	for id := range original {
		i, err := runService(t, c, w, id)
		require.NoError(t, err)
		require.Equal(t, v2.DetachOnDelete, i.State.Released)
		require.Empty(t, i.GetOwnerReferences())
	}
	done, err := releaseInstances(ctx, c, w)
	require.NoError(t, err)
	require.True(t, done)
	verifyAccounts()
	// Envtest has no garbage collector. Verify the temporary account stays with the deleting installation.
	initAccount := &corev1.ServiceAccount{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: w.Namespace, Name: "db-moco-init"}, initAccount))
	require.True(t, soleOwner(initAccount, w.UID))
	require.True(t, metav1.IsControlledBy(initAccount, w))
	next := recreateInstallation(t, c, w)
	require.NoError(t, CheckReattachment(ctx, c, c.Scheme(), next))
	require.NoError(t, reconcileInstances(ctx, c, next, nil))
	require.NoError(t, reconcileInstances(ctx, c, next, &manifest.Manifest{}))
	for id, s := range original {
		require.Equal(t, s.Ref.UID, summaryFor(next, id).Ref.UID)
		i, err := runService(t, c, next, id)
		require.NoError(t, err)
		require.True(t, metav1.IsControlledBy(i.Object, next))
	}
	verifyAccounts()
}

type instanceReadTrace struct {
	client.Client
	t         *testing.T
	detaching bool
	byName    map[string]int
	byKind    map[string]int
}

func (c instanceReadTrace) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	_, parent := obj.(*v2.WeightsAndBiases)
	if c.detaching != parent {
		c.t.Fatalf("unexpected read of %T %s during instance reconciliation (detaching=%v)", obj, key, c.detaching)
	}
	if c.byName != nil {
		c.byName[key.Name]++
	}
	if c.byKind != nil {
		gvk, err := c.GroupVersionKindFor(obj)
		require.NoError(c.t, err)
		c.byKind[gvk.Kind]++
	}
	return c.Client.Get(ctx, key, obj, opts...)
}

func (c instanceReadTrace) List(context.Context, client.ObjectList, ...client.ListOption) error {
	c.t.Fatal("unexpected service inventory scan")
	return nil
}
