package reconciler

import (
	"context"
	"errors"
	"testing"

	mocov1beta2 "github.com/cybozu-go/moco/api/v1beta2"
	"github.com/stretchr/testify/require"
	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity/keeper"
	"github.com/wandb/operator/internal/controller/infra/managed/kafka/bufstream"
	"github.com/wandb/operator/internal/controller/infra/managed/mysql/moco"
	"github.com/wandb/operator/internal/controller/infra/managed/objectstore/seaweedfs"
	"github.com/wandb/operator/internal/controller/infra/managed/redis/opstree"
	"github.com/wandb/operator/internal/controller/infra/objectstore"
	"github.com/wandb/operator/internal/observability/telemetry"
	chkv1 "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse-keeper.altinity.com/v1"
	chiv1 "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse.altinity.com/v1"
	redis "github.com/wandb/operator/pkg/vendored/redis-operator/redis/v1beta2"
	replication "github.com/wandb/operator/pkg/vendored/redis-operator/redisreplication/v1beta2"
	sentinel "github.com/wandb/operator/pkg/vendored/redis-operator/redissentinel/v1beta2"
	seaweed "github.com/wandb/operator/pkg/vendored/seaweedfs-operator/seaweed.seaweedfs.com/v1"
	"github.com/wandb/operator/pkg/wandb/manifest"
	admissionv1 "k8s.io/api/admissionregistration/v1"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/record"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

// The fake client has no garbage collector. Verify the owner references that
// determine whether Kubernetes will delete the workload and its dependencies.
func TestManagedInfraRetention(t *testing.T) {
	for _, tc := range []struct {
		name   string
		policy apiv2.OnDeletePolicy
		custom bool
	}{
		{"detach defaults", apiv2.DetachOnDelete, false},
		{"detach custom accounts", apiv2.DetachOnDelete, true},
		{"purge", apiv2.PurgeOnDelete, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			c, w := manifestSecretTestClient(t)
			scheme := c.Scheme()
			require.NoError(t, appsv1.AddToScheme(scheme))
			require.NoError(t, rbacv1.AddToScheme(scheme))
			require.NoError(t, mocov1beta2.AddToScheme(scheme))
			require.NoError(t, chkv1.AddToScheme(scheme))
			require.NoError(t, chiv1.AddToScheme(scheme))
			require.NoError(t, redis.AddToScheme(scheme))
			require.NoError(t, replication.AddToScheme(scheme))
			require.NoError(t, sentinel.AddToScheme(scheme))
			require.NoError(t, seaweed.AddToScheme(scheme))
			w.Spec.RetentionPolicy.OnDelete = tc.policy
			w.Spec.Tolerations = &[]corev1.Toleration{}
			account := func(name string) apiv2.ManagedServiceAccountSpec {
				if !tc.custom {
					return apiv2.ManagedServiceAccountSpec{}
				}
				return apiv2.ManagedServiceAccountSpec{ServiceAccountName: "custom-" + name}
			}
			var objects []client.Object
			add := func(objs ...client.Object) {
				t.Helper()
				for _, obj := range objs {
					require.NoError(t, c.Create(ctx, obj))
					objects = append(objects, obj)
				}
			}
			addSA := func(name string) {
				t.Helper()
				sa := &corev1.ServiceAccount{}
				require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: w.Namespace, Name: name}, sa))
				objects = append(objects, sa)
			}
			mfst := manifest.Manifest{}
			storage := objectstore.ConnInfo{Provider: apiv2.ObjectStoreProviderS3, URI: "s3://bucket", Bucket: "bucket", Endpoint: "seaweedfs", Port: "8333", Region: "us-east-1"}
			ch := &apiv2.ManagedClickHouseSpec{Name: "wandb-chi", Namespace: w.Namespace, StorageSize: "1Gi", Replicas: 1, ServiceAccount: account("server"), Keeper: apiv2.ClickHouseKeeperSpec{StorageSize: "1Gi", Replicas: 3, ServiceAccount: account("keeper")}}
			chi, err := altinity.ToClickHouseVendorSpec(ctx, w, ch, scheme, &storage, "http://seaweedfs:8333/bucket/clickhouse/", false, mfst)
			require.NoError(t, err)
			chk, err := keeper.ToKeeperVendorSpec(ctx, w, ch, scheme, altinity.KeeperNsName(ch), mfst)
			require.NoError(t, err)
			chSA, err := altinity.ToServiceAccount(w, ch, &storage, scheme)
			require.NoError(t, err)
			require.Equal(t, chi.Spec.Templates.PodTemplates[0].Spec.ServiceAccountName, chSA.Name)
			add(chi, chk, chSA)
			require.Empty(t, reconcileInfraServiceAccount(ctx, c, w, keeper.KeeperModuleName, chk.Name, ch.Keeper.ServiceAccount))
			addSA(chk.Spec.Templates.PodTemplates[0].Spec.ServiceAccountName)

			k := &apiv2.ManagedKafkaSpec{Name: "wandb-kafka", Namespace: w.Namespace, StorageSize: "1Gi", Replicas: 2, ServiceAccount: account("broker")}
			w.Spec.Kafka.ManagedKafka = k
			n := bufstream.CreateNsNameBuilder(managedKafkaSpecNamespacedName(k))
			kafkaSA, err := bufstream.ToServiceAccount(w, n, storage, scheme)
			require.NoError(t, err)
			binding, err := bufstream.ToSccRoleBinding(w, n, scheme)
			require.NoError(t, err)
			etcd, err := bufstream.ToEtcdApplication(w, n, scheme, mfst)
			require.NoError(t, err)
			broker, err := bufstream.ToBufstreamApplication(w, n, storage, false, scheme, mfst)
			require.NoError(t, err)
			require.Equal(t, kafkaSA.Name, binding.Subjects[0].Name)
			require.Equal(t, kafkaSA.Name, etcd.Spec.PodTemplate.Spec.ServiceAccountName)
			require.Equal(t, kafkaSA.Name, broker.Spec.PodTemplate.Spec.ServiceAccountName)
			add(kafkaSA, binding, etcd, broker)

			r := &apiv2.ManagedRedisSpec{Name: "wandb-redis", Namespace: w.Namespace, StorageSize: "1Gi", ServiceAccount: account("cache")}
			require.Empty(t, reconcileInfraServiceAccount(ctx, c, w, opstree.RedisModuleName, r.Name, r.ServiceAccount))
			standalone, err := opstree.ToRedisStandaloneVendorSpec(ctx, w, r, scheme, mfst)
			require.NoError(t, err)
			addSA(*standalone.Spec.ServiceAccountName)
			add(standalone)
			r.Sentinel.Enabled = true
			replicas, err := opstree.ToRedisReplicationVendorSpec(ctx, w, r, scheme, mfst)
			require.NoError(t, err)
			monitor, err := opstree.ToRedisSentinelVendorSpec(ctx, w, r, scheme, mfst)
			require.NoError(t, err)
			require.Equal(t, standalone.Spec.ServiceAccountName, replicas.Spec.ServiceAccountName)
			require.Equal(t, standalone.Spec.ServiceAccountName, monitor.Spec.ServiceAccountName)
			add(replicas, monitor)

			o := &apiv2.ManagedObjectStoreSpec{Name: "wandb-seaweedfs", Namespace: w.Namespace, StorageSize: "10Gi", Replicas: 1, Copies: 1, ServiceAccount: account("s3")}
			require.Empty(t, reconcileInfraServiceAccount(ctx, c, w, seaweedfs.ObjectStoreModuleName, o.Name, o.ServiceAccount))
			sw, err := seaweedfs.ToObjectStoreVendorSpec(ctx, w, o, scheme, mfst)
			require.NoError(t, err)
			addSA(*sw.Spec.Master.ServiceAccountName)
			add(sw)

			db := &apiv2.ManagedMysqlSpec{Name: "wandb-mysql", Namespace: w.Namespace, StorageSize: "10Gi", Replicas: 1}
			mysql, config, err := moco.ToMocoMySQLClusterSpec(ctx, *db, w, scheme, mfst)
			require.NoError(t, err)
			require.Equal(t, config.Name, *mysql.Spec.MySQLConfigMapName)
			add(mysql, config)
			for _, obj := range objects {
				require.True(t, metav1.IsControlledBy(obj, w), "%T %s", obj, obj.GetName())
			}
			if tc.custom {
				// The last applied workloads still reference the previous names.
				ch.ServiceAccount.ServiceAccountName = "next-server"
				ch.Keeper.ServiceAccount.ServiceAccountName = "next-keeper"
				k.ServiceAccount.ServiceAccountName = "next-broker"
				r.ServiceAccount.ServiceAccountName = "next-redis"
				o.ServiceAccount.ServiceAccountName = "next-storage"
			}
			for range 2 {
				require.NoError(t, runClickHouseRetentionFinalizer(ctx, c, w, "default", apiv2.ClickHouseSpec{ManagedClickHouse: ch}))
				require.NoError(t, runRetentionFinalizer(ctx, c, w, k.ManagedInfraSpec, kafkaPurgeFinalizer, kafkaDetachFinalizer))
				require.NoError(t, runRedisRetentionFinalizer(ctx, c, w, "default", apiv2.RedisSpec{ManagedRedis: r}))
				require.NoError(t, runObjectStoreRetentionFinalizer(ctx, c, w, "archive", apiv2.ObjectStoreSpec{ManagedObjectStore: o}))
				require.NoError(t, runMysqlRetentionFinalizer(ctx, c, w, "default", apiv2.MySQLSpec{ManagedMysql: db}))
			}
			for _, obj := range objects {
				require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(obj), obj))
				require.Equal(t, tc.policy == apiv2.DetachOnDelete, common.IsDetached(obj, w.UID), "%T %s", obj, obj.GetName())
			}
		})
	}
}

func TestDetachSkipsSuppliedServiceAccounts(t *testing.T) {
	ctx := t.Context()
	c, w := manifestSecretTestClient(t)

	sa := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "external", Namespace: w.Namespace}}
	require.NoError(t, c.Create(ctx, sa))
	for _, component := range []string{altinity.ClickhouseModuleName, keeper.KeeperModuleName, bufstream.KafkaModuleName, opstree.RedisModuleName, seaweedfs.ObjectStoreModuleName} {
		require.NoError(t, common.DetachServiceAccount(ctx, c, w, client.ObjectKeyFromObject(sa), component, true))
	}
	got := &corev1.ServiceAccount{}
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(sa), got))
	require.Equal(t, sa.ResourceVersion, got.ResourceVersion)
}

func TestRedisRetentionRetryAndInstanceOverride(t *testing.T) {
	ctx := t.Context()
	c, w := manifestSecretTestClient(t)
	require.NoError(t, appsv1.AddToScheme(c.Scheme()))
	require.NoError(t, redis.AddToScheme(c.Scheme()))
	require.NoError(t, replication.AddToScheme(c.Scheme()))
	require.NoError(t, sentinel.AddToScheme(c.Scheme()))
	w.Spec.RetentionPolicy.OnDelete = apiv2.PurgeOnDelete
	cache := &apiv2.ManagedRedisSpec{Name: "cache", Namespace: w.Namespace, StorageSize: "1Gi"}
	cache.RetentionPolicy = &apiv2.RetentionPolicy{OnDelete: apiv2.DetachOnDelete}
	spec := apiv2.RedisSpec{ManagedRedis: cache}
	workload, err := opstree.ToRedisStandaloneVendorSpec(ctx, w, cache, c.Scheme(), manifest.Manifest{})
	require.NoError(t, err)
	require.NoError(t, c.Create(ctx, workload))
	require.Empty(t, reconcileInfraServiceAccount(ctx, c, w, opstree.RedisModuleName, cache.Name, cache.ServiceAccount))
	key := client.ObjectKeyFromObject(workload)
	other := metav1.OwnerReference{APIVersion: "v1", Kind: "Secret", Name: "another", UID: "other"}
	sa := &corev1.ServiceAccount{}
	require.NoError(t, c.Get(ctx, key, sa))
	sa.OwnerReferences = append(sa.OwnerReferences, other)
	require.NoError(t, c.Update(ctx, sa))
	failing := interceptor.NewClient(c, interceptor.Funcs{Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
		if _, ok := obj.(*corev1.ServiceAccount); ok {
			return errors.New("account update failed")
		}
		return c.Update(ctx, obj, opts...)
	}})
	require.ErrorContains(t, runRedisRetentionFinalizer(ctx, failing, w, "cache", spec), "account update failed")
	require.NoError(t, c.Get(ctx, key, workload))
	require.True(t, metav1.IsControlledBy(workload, w))
	require.NoError(t, runRedisRetentionFinalizer(ctx, c, w, "cache", spec))
	require.NoError(t, c.Get(ctx, key, sa))
	require.Equal(t, []metav1.OwnerReference{other}, sa.OwnerReferences)
	require.NoError(t, c.Get(ctx, key, workload))
	require.True(t, common.IsDetached(workload, w.UID))
}

func TestDetachReadsPastStaleServiceAccountCache(t *testing.T) {
	ctx := t.Context()
	c, w := manifestSecretTestClient(t)
	for _, add := range []func(*runtime.Scheme) error{
		admissionv1.AddToScheme, appsv1.AddToScheme, batchv1.AddToScheme, networkingv1.AddToScheme, rbacv1.AddToScheme, gatewayv1.Install,
		redis.AddToScheme, replication.AddToScheme, sentinel.AddToScheme,
	} {
		require.NoError(t, add(c.Scheme()))
	}
	cache := &apiv2.ManagedRedisSpec{
		Name: "cache", Namespace: w.Namespace, StorageSize: "1Gi",
		ServiceAccount: apiv2.ManagedServiceAccountSpec{ServiceAccountName: "cache-new"},
	}
	w.Finalizers = []string{CleanupFinalizer}
	w.Spec.RetentionPolicy.OnDelete = apiv2.DetachOnDelete
	w.Spec.Redis = map[string]apiv2.RedisSpec{"cache": {ManagedRedis: cache}}
	require.NoError(t, c.Update(ctx, w))
	workload, err := opstree.ToRedisStandaloneVendorSpec(ctx, w, cache, c.Scheme(), manifest.Manifest{})
	require.NoError(t, err)
	require.NoError(t, c.Create(ctx, workload))
	require.Empty(t, reconcileInfraServiceAccount(ctx, c, w, opstree.RedisModuleName, cache.Name, cache.ServiceAccount))
	require.NoError(t, c.Delete(ctx, w))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(w), w))

	stale := interceptor.NewClient(c, interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
		if _, ok := obj.(*corev1.ServiceAccount); ok {
			return apierrors.NewNotFound(corev1.Resource("serviceaccounts"), key.Name)
		}
		return c.Get(ctx, key, obj, opts...)
	}})
	_, err = Reconcile(ctx, stale, c, record.NewFakeRecorder(10), w, telemetry.TelemetryRuntimeConfig{})
	require.NoError(t, err)

	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(workload), workload))
	require.True(t, common.IsDetached(workload, w.UID))
	sa := &corev1.ServiceAccount{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: w.Namespace, Name: "cache-new"}, sa))
	require.True(t, common.IsDetached(sa, w.UID), "retained workload must keep its account")
}

func TestRetainedKafkaWithExistingAccount(t *testing.T) {
	ctx := t.Context()
	c, w := manifestSecretTestClient(t)
	require.NoError(t, rbacv1.AddToScheme(c.Scheme()))
	k := &apiv2.ManagedKafkaSpec{Name: "events", Namespace: w.Namespace, StorageSize: "1Gi", ServiceAccount: apiv2.ManagedServiceAccountSpec{ServiceAccountName: "provided", Create: ptr.To(false)}}
	w.Spec.Kafka.ManagedKafka = k
	n := bufstream.CreateNsNameBuilder(managedKafkaSpecNamespacedName(k))
	binding, err := bufstream.ToSccRoleBinding(w, n, c.Scheme())
	require.NoError(t, err)
	app, err := bufstream.ToEtcdApplication(w, n, c.Scheme(), manifest.Manifest{})
	require.NoError(t, err)
	sa := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "provided", Namespace: w.Namespace}}
	for _, obj := range []client.Object{app, binding, sa} {
		require.NoError(t, c.Create(ctx, obj))
	}
	version := sa.ResourceVersion
	require.NoError(t, kafkaDetachFinalizer(ctx, c, w))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(binding), binding))
	require.Empty(t, binding.OwnerReferences)
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(sa), sa))
	require.Equal(t, version, sa.ResourceVersion)
}
