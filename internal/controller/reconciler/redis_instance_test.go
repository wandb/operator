package reconciler

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/infra/managed/redis/opstree"
	redis "github.com/wandb/operator/pkg/vendored/redis-operator/redis/v1beta2"
	replication "github.com/wandb/operator/pkg/vendored/redis-operator/redisreplication/v1beta2"
	sentinel "github.com/wandb/operator/pkg/vendored/redis-operator/redissentinel/v1beta2"
	"github.com/wandb/operator/pkg/wandb/manifest"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

func TestRedisInstances(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("run make test to configure envtest")
	}
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, v2.AddToScheme, redis.AddToScheme, sentinel.AddToScheme, replication.AddToScheme} {
		require.NoError(t, add(scheme))
	}
	repo := filepath.Join("..", "..", "..")
	env := &envtest.Environment{Scheme: scheme, ErrorIfCRDPathMissing: true, CRDDirectoryPaths: []string{
		filepath.Join(repo, "config/crd/bases"), filepath.Join(repo, "pkg/vendored/redis-operator/crds"),
	}}
	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, env.Stop()) })
	raw, err := client.New(cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)
	c := protectedInstanceClient{raw}
	ctx := t.Context()
	storage, err := cache.New(cfg, cache.Options{Scheme: scheme})
	require.NoError(t, err)
	require.NoError(t, storage.IndexField(ctx, &corev1.PersistentVolumeClaim{}, RedisClaimIndex, RedisClaimInstances))
	cacheCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- storage.Start(cacheCtx) }()
	t.Cleanup(func() { stop(); require.NoError(t, <-done) })
	require.True(t, storage.WaitForCacheSync(ctx))
	waitCached := func(t *testing.T, pvc *corev1.PersistentVolumeClaim) {
		t.Helper()
		require.Eventually(t, func() bool {
			return storage.Get(ctx, client.ObjectKeyFromObject(pvc), &corev1.PersistentVolumeClaim{}) == nil
		}, 5*time.Second, 10*time.Millisecond)
	}
	key := func(name string) client.ObjectKey { return client.ObjectKey{Name: name, Namespace: "default"} }
	managed := func(name string) v2.RedisSpec {
		return v2.RedisSpec{ManagedRedis: &v2.ManagedRedisSpec{Name: name, Namespace: "default", StorageSize: "1Gi"}}
	}
	parent := func(t *testing.T, name string, instances map[string]v2.RedisSpec) *v2.WeightsAndBiases {
		w := &v2.WeightsAndBiases{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: name, Finalizers: []string{CleanupFinalizer}, Annotations: map[string]string{trackingID: "test:apps.wandb.com/WeightsAndBiases:default/" + name}}}
		w.Spec.Wandb.Hostname = "https://example.test"
		w.Spec.Wandb.Features = map[string]bool{}
		w.Spec.Size = v2.SizeDev
		w.Spec.Redis = instances
		require.NoError(t, c.Create(ctx, w))
		return w
	}
	instance := func(t *testing.T, name string) *v2.RedisInstance {
		i := &v2.RedisInstance{}
		require.NoError(t, c.Get(ctx, key(name), i))
		return i
	}
	reconcile := func(t *testing.T, name string) *v2.RedisInstance {
		_, err := ReconcileRedis(ctx, c, instance(t, name), storage, nil)
		require.NoError(t, err)
		return instance(t, name)
	}
	createWorkload := func(t *testing.T, owner client.Object, pvc *corev1.PersistentVolumeClaim) *appsv1.StatefulSet {
		t.Helper()
		sts := &appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{Name: pvc.Labels["app"], Namespace: "default"},
			Spec: appsv1.StatefulSetSpec{
				ServiceName: pvc.Labels["app"], Selector: &metav1.LabelSelector{MatchLabels: pvc.Labels},
				Template:             corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: pvc.Labels}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "redis", Image: "redis:7"}}}},
				VolumeClaimTemplates: []corev1.PersistentVolumeClaim{{ObjectMeta: metav1.ObjectMeta{Name: "data"}, Spec: pvc.Spec}},
			},
		}
		require.NoError(t, ctrl.SetControllerReference(owner, sts, scheme))
		require.NoError(t, c.Create(ctx, sts))
		require.NoError(t, c.Create(ctx, pvc))
		waitCached(t, pvc)
		return sts
	}
	m := &manifest.Manifest{}
	redisTemplate := func(t *testing.T, w *v2.WeightsAndBiases) *v2.RedisInstance {
		t.Helper()
		plan, ok := planRedis(w, v2.DefaultInstanceName, m)
		require.True(t, ok)
		return plan.Object.(*v2.RedisInstance)
	}
	t.Run("new dev and named instances use Sentinel and release independently", func(t *testing.T) {
		second := managed("reports")
		second.ManagedRedis.RetentionPolicy = &v2.RetentionPolicy{OnDelete: v2.PurgeOnDelete}
		second.ManagedRedis.Sentinel.Config.MasterName = "custom"
		w := parent(t, "two", map[string]v2.RedisSpec{"default": managed("cache"), "reports": second})
		require.NoError(t, reconcileInstances(ctx, c, w, m))
		for _, name := range []string{"cache", "reports"} {
			reconcile(t, name)
			i := reconcile(t, name)
			require.True(t, metav1.IsControlledBy(i, w))
			require.Empty(t, i.Annotations[trackingID])
			require.Equal(t, v2.InstanceActive, i.Spec.Phase)
			require.False(t, i.Status.Adopted)
			sa := &corev1.ServiceAccount{}
			require.NoError(t, c.Get(ctx, key(name), sa))
			require.True(t, metav1.IsControlledBy(sa, i))
			require.Equal(t, sa.UID, i.Status.Resources["ServiceAccount/"+name])
			require.NotNil(t, sa.AutomountServiceAccountToken)
			require.False(t, *sa.AutomountServiceAccountToken)
			require.Equal(t, redisSentinel, i.Status.Topology)
			require.True(t, apierrors.IsNotFound(c.Get(ctx, key(name), &redis.Redis{})))
			for n, obj := range map[string]client.Object{name: &sentinel.RedisSentinel{}, name + "-replica": &replication.RedisReplication{}, name + "-connection": &corev1.Secret{}} {
				require.NoError(t, c.Get(ctx, key(n), obj))
				require.True(t, metav1.IsControlledBy(obj, i))
				owner := metav1.GetControllerOf(obj)
				require.Equal(t, "apps.wandb.com/v2", owner.APIVersion)
				require.Equal(t, "RedisInstance", owner.Kind)
			}
		}
		out := &corev1.Secret{}
		require.NoError(t, c.Get(ctx, key("reports-connection"), out))
		require.Equal(t, "redis://reports-sentinel.default.svc.cluster.local:26379?master=custom", string(out.Data["url"]))
		root := &replication.RedisReplication{}
		require.NoError(t, c.Get(ctx, key("reports-replica"), root))
		require.EqualValues(t, 3, *root.Spec.Size)
		monitor := &sentinel.RedisSentinel{}
		require.NoError(t, c.Get(ctx, key("reports"), monitor))
		require.EqualValues(t, 3, *monitor.Spec.Size)
		pvc := testRedisPVC("data-reports-replica-0", "reports-replica")
		pvc.Labels["redis_setup_type"] = "replication"
		createWorkload(t, root, pvc)
		unrelated := testRedisPVC("data-other-reports-replica-0", "other-reports-replica")
		require.NoError(t, c.Create(ctx, unrelated))
		recorded := reconcile(t, "reports")
		require.Equal(t, pvc.UID, recorded.Status.Resources["PersistentVolumeClaim/"+pvc.Name])
		require.Equal(t, recorded.ResourceVersion, reconcile(t, "reports").ResourceVersion)
		require.NoError(t, c.Get(ctx, key("reports"), monitor))
		require.EqualValues(t, 1, monitor.Generation)
		trace := instanceReadTrace{Client: c, t: t, byKind: map[string]int{}}
		_, err := ReconcileRedis(ctx, trace, recorded, storage, nil)
		require.NoError(t, err)
		require.Equal(t, 1, trace.byKind["RedisReplication"])
		require.Equal(t, 1, trace.byKind["RedisSentinel"])
		require.Zero(t, trace.byKind["Redis"])
		first := instance(t, "cache")
		w.Spec.Size = v2.SizeSmall
		require.NoError(t, c.Update(ctx, w))
		require.NoError(t, reconcileInstances(ctx, c, w, m))
		require.Equal(t, first.UID, reconcile(t, "cache").UID)
		require.NoError(t, c.Delete(ctx, w))
		require.NoError(t, c.Get(ctx, key(w.Name), w))
		for range 20 {
			// Simulate the absent PVC protection controller once a delete has been requested.
			claim := &corev1.PersistentVolumeClaim{}
			if c.Get(ctx, key(pvc.Name), claim) == nil && !claim.DeletionTimestamp.IsZero() {
				require.Equal(t, pvc.UID, claim.UID)
				require.Equal(t, []string{"kubernetes.io/pvc-protection"}, claim.Finalizers)
				claim.Finalizers = nil
				require.NoError(t, c.Update(ctx, claim))
			}
			// envtest has no garbage collector. The controller must wait for the provider workload.
			if apierrors.IsNotFound(c.Get(ctx, key(root.Name), &replication.RedisReplication{})) {
				sts := &appsv1.StatefulSet{}
				if c.Get(ctx, key(root.Name), sts) == nil {
					require.NoError(t, c.Get(ctx, key(pvc.Name), &corev1.PersistentVolumeClaim{}))
					require.NoError(t, c.Delete(ctx, sts))
				}
			}
			done, err := releaseInstances(ctx, c, w)
			require.NoError(t, err)
			if done {
				break
			}
			for _, name := range []string{"cache", "reports"} {
				child := &v2.RedisInstance{}
				if c.Get(ctx, key(name), child) == nil {
					if !child.DeletionTimestamp.IsZero() {
						require.Equal(t, v2.PurgeOnDelete, child.Status.Released)
						require.True(t, w.Status.RedisStatus[child.Spec.Key].Purged)
						require.Equal(t, []string{metav1.FinalizerDeleteDependents}, child.Finalizers)
						child.Finalizers = nil
						require.NoError(t, c.Update(ctx, child))
						continue
					}
					_, err := ReconcileRedis(ctx, c, child, storage, nil)
					require.NoError(t, err)
				}
			}
		}
		done, err := releaseInstances(ctx, c, w)
		require.NoError(t, err)
		require.True(t, done)
		require.True(t, apierrors.IsNotFound(c.Get(ctx, key(pvc.Name), &corev1.PersistentVolumeClaim{})))
		require.NoError(t, c.Get(ctx, key(unrelated.Name), &corev1.PersistentVolumeClaim{}))
		require.True(t, apierrors.IsNotFound(c.Get(ctx, key("reports"), &corev1.ServiceAccount{})))
		detached := instance(t, "cache")
		retained := &corev1.ServiceAccount{}
		require.NoError(t, c.Get(ctx, key("cache"), retained))
		require.Equal(t, first.Status.Resources["ServiceAccount/cache"], retained.UID)
		require.Equal(t, v2.DetachOnDelete, detached.Status.Released)
		require.Empty(t, detached.Annotations[trackingID])
		require.Empty(t, detached.OwnerReferences)
		require.False(t, detached.Status.Ready)
		require.NoError(t, c.Get(ctx, key("cache-replica"), &replication.RedisReplication{}))
		for n, obj := range map[string]client.Object{"reports": &v2.RedisInstance{}, "reports-replica": &replication.RedisReplication{}, "reports-connection": &corev1.Secret{}} {
			require.True(t, apierrors.IsNotFound(c.Get(ctx, key(n), obj)))
		}
	})
	t.Run("beta standalone retains root and endpoint through upgrade and resize", func(t *testing.T) {
		w := parent(t, "beta", map[string]v2.RedisSpec{"default": managed("legacy")})
		template := redisTemplate(t, w)
		old, err := opstree.ToRedisStandaloneVendorSpec(ctx, template, scheme)
		require.NoError(t, err)
		old.Spec.ServiceAccountName = nil
		old.Spec.KubernetesConfig.PersistentVolumeClaimRetentionPolicy = nil
		old.Spec.Storage.KeepAfterDelete = false
		secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "legacy-connection"}, StringData: opstree.ConnectionData(old)}
		for _, obj := range []client.Object{old, secret} {
			obj.SetOwnerReferences(nil)
			require.NoError(t, ctrl.SetControllerReference(w, obj, scheme))
			require.NoError(t, c.Create(ctx, obj))
		}
		require.NoError(t, reconcileInstances(ctx, c, w, nil))
		pvc := testRedisPVC("data-legacy-0", "legacy")
		createWorkload(t, old, pvc)
		initial := reconcile(t, "legacy")
		require.Equal(t, pvc.UID, initial.Status.Resources["PersistentVolumeClaim/data-legacy-0"])
		require.Equal(t, redisStandalone, initial.Status.Topology)
		adopted := &redis.Redis{}
		require.NoError(t, c.Get(ctx, key("legacy"), adopted))
		require.True(t, adopted.Spec.Storage.KeepAfterDelete)
		require.Equal(t, opstree.ClaimRetention(), adopted.Spec.KubernetesConfig.PersistentVolumeClaimRetentionPolicy)
		w.Spec.Size = v2.SizeSmall
		require.NoError(t, c.Update(ctx, w))
		sized := manifest.Manifest{Redis: map[string]manifest.InfraConfig{"default": {Sizing: map[v2.Size]manifest.SizingConfig{v2.SizeSmall: {Resources: &corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("128Mi")}}, VolumeSize: "4Gi"}}}}}
		w.Spec.Redis["default"].ManagedRedis.StorageSize = ""
		ApplyInfraSizing(w, sized)
		require.NoError(t, reconcileInstances(ctx, c, w, &sized))
		for range 2 {
			reconcile(t, "legacy")
		}
		live := &redis.Redis{}
		require.NoError(t, c.Get(ctx, key("legacy"), live))
		require.Equal(t, old.UID, live.UID)
		require.Equal(t, "legacy", *live.Spec.ServiceAccountName)
		require.Equal(t, "128Mi", live.Spec.KubernetesConfig.Resources.Requests.Memory().String())
		require.Equal(t, "1Gi", live.Spec.Storage.VolumeClaimTemplate.Spec.Resources.Requests.Storage().String())
		claim := &corev1.PersistentVolumeClaim{}
		require.NoError(t, c.Get(ctx, key("data-legacy-0"), claim))
		require.Equal(t, pvc.UID, claim.UID)
		require.True(t, metav1.IsControlledBy(live, initial))
		out := &corev1.Secret{}
		require.NoError(t, c.Get(ctx, key("legacy-connection"), out))
		require.Equal(t, secret.UID, out.UID)
		require.Equal(t, secret.Data, out.Data)
		require.True(t, apierrors.IsNotFound(c.Get(ctx, key("legacy"), &sentinel.RedisSentinel{})))
		require.True(t, apierrors.IsNotFound(c.Get(ctx, key("legacy-replica"), &replication.RedisReplication{})))
		require.NoError(t, c.Delete(ctx, live))
		_, err = ReconcileRedis(ctx, c, instance(t, "legacy"), storage, nil)
		require.ErrorContains(t, err, "disappeared")
		require.NoError(t, c.Get(ctx, key("legacy-connection"), out))
	})
	t.Run("beta Sentinel adoption resumes after an interrupted transfer without a manifest", func(t *testing.T) {
		w := parent(t, "ha-beta", map[string]v2.RedisSpec{"default": managed("existing-ha")})
		w.Spec.Redis["default"].ManagedRedis.Sentinel.Enabled = true
		require.NoError(t, c.Update(ctx, w))
		template := redisTemplate(t, w)
		repl, err := opstree.ToRedisReplicationVendorSpec(ctx, template, scheme)
		require.NoError(t, err)
		monitor, err := opstree.ToRedisSentinelVendorSpec(ctx, template, scheme)
		require.NoError(t, err)
		monitor.Spec.RedisSentinelConfig.ResolveHostnames = "no"
		connection := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: w.Namespace, Name: "existing-ha-connection"}, StringData: opstree.ConnectionData(monitor)}
		objects := []client.Object{repl, monitor, connection}
		for _, obj := range objects {
			obj.SetOwnerReferences(nil)
			require.NoError(t, controllerutil.SetOwnerReference(w, obj, scheme))
			require.NoError(t, c.Create(ctx, obj))
		}
		require.NoError(t, reconcileInstances(ctx, c, w, nil))
		i := instance(t, "existing-ha")
		repl.SetOwnerReferences(nil)
		require.NoError(t, ctrl.SetControllerReference(i, repl, scheme))
		require.NoError(t, c.Update(ctx, repl))
		adopted := reconcile(t, i.Name)
		require.True(t, adopted.Status.Adopted)
		require.Equal(t, redisSentinel, adopted.Status.Topology)
		for _, obj := range objects {
			uid := obj.GetUID()
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(obj), obj))
			require.True(t, metav1.IsControlledBy(obj, adopted))
			require.Equal(t, uid, obj.GetUID())
		}
		require.Equal(t, "no", monitor.Spec.RedisSentinelConfig.ResolveHostnames)
		require.NoError(t, reconcileInstances(ctx, c, w, m))
		reconcile(t, i.Name)
		require.NoError(t, c.Get(ctx, key(monitor.Name), monitor))
		require.Equal(t, "yes", monitor.Spec.RedisSentinelConfig.ResolveHostnames)
		require.True(t, apierrors.IsNotFound(c.Get(ctx, key(i.Name), &redis.Redis{})))
	})
	t.Run("resize waits for an elected primary and ready Sentinel pods", func(t *testing.T) {
		w := parent(t, "sizing", map[string]v2.RedisSpec{"default": managed("starting")})
		require.NoError(t, reconcileInstances(ctx, c, w, m))
		reconcile(t, "starting")
		reconcile(t, "starting")
		w.Spec.Size = v2.SizeSmall
		w.Spec.Redis["default"].ManagedRedis.Config.Resources.Requests = corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("128Mi")}
		require.NoError(t, c.Update(ctx, w))
		require.NoError(t, reconcileInstances(ctx, c, w, m))
		pending := reconcile(t, "starting")
		require.False(t, pending.Status.Ready)
		root := &replication.RedisReplication{}
		require.NoError(t, c.Get(ctx, key("starting-replica"), root))
		require.Empty(t, root.Spec.KubernetesConfig.Resources.Requests)
		root.Status.MasterNode = "starting-replica-0"
		require.NoError(t, c.Status().Update(ctx, root))
		reconcile(t, "starting")
		require.NoError(t, c.Get(ctx, key("starting-replica"), root))
		require.Empty(t, root.Spec.KubernetesConfig.Resources.Requests)
		monitor := &sentinel.RedisSentinel{}
		require.NoError(t, c.Get(ctx, key("starting"), monitor))
		require.Equal(t, "yes", monitor.Spec.RedisSentinelConfig.ResolveHostnames)
		for name, owner := range map[string]client.Object{"starting-sentinel": monitor, "starting-replica": root} {
			pvc := testRedisPVC("data-"+name+"-0", name)
			pvc.Labels["redis_setup_type"] = "replication"
			sts := createWorkload(t, owner, pvc)
			for _, suffix := range []string{"-0", "-1", "-2"} {
				pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: name + suffix}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "test", Image: "redis:7"}}}}
				require.NoError(t, ctrl.SetControllerReference(sts, pod, scheme))
				require.NoError(t, c.Create(ctx, pod))
				pod.Status.Phase = corev1.PodRunning
				pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
				require.NoError(t, c.Status().Update(ctx, pod))
			}
		}
		reconcile(t, "starting")
		require.NoError(t, c.Get(ctx, key("starting-replica"), root))
		require.Equal(t, "128Mi", root.Spec.KubernetesConfig.Resources.Requests.Memory().String())
	})
	t.Run("ambiguous topology does not modify either root", func(t *testing.T) {
		w := parent(t, "mixed", map[string]v2.RedisSpec{"default": managed("both")})
		i := redisTemplate(t, w)
		root, err := opstree.ToRedisStandaloneVendorSpec(ctx, i, scheme)
		require.NoError(t, err)
		i.Spec.Managed.Sentinel.Enabled = true
		monitor, err := opstree.ToRedisSentinelVendorSpec(ctx, i, scheme)
		require.NoError(t, err)
		for _, obj := range []client.Object{root, monitor} {
			obj.SetOwnerReferences(nil)
			require.NoError(t, ctrl.SetControllerReference(w, obj, scheme))
			require.NoError(t, c.Create(ctx, obj))
		}
		require.NoError(t, reconcileInstances(ctx, c, w, m))
		_, err = ReconcileRedis(ctx, c, instance(t, "both"), storage, nil)
		require.ErrorContains(t, err, "both standalone")
		for _, obj := range []client.Object{root, monitor} {
			require.NoError(t, c.Get(ctx, key("both"), obj))
			require.True(t, metav1.IsControlledBy(obj, w))
			require.Nil(t, obj.GetDeletionTimestamp())
		}
	})
	t.Run("orphaned standalone data blocks provisioning", func(t *testing.T) {
		w := parent(t, "orphan", map[string]v2.RedisSpec{"default": managed("orphaned")})
		pvc := testRedisPVC("data-orphaned-0", "orphaned")
		require.NoError(t, c.Create(ctx, pvc))
		waitCached(t, pvc)
		require.NoError(t, reconcileInstances(ctx, c, w, m))
		_, err := ReconcileRedis(ctx, c, instance(t, "orphaned"), storage, nil)
		require.ErrorContains(t, err, "standalone Redis claim")
		require.True(t, apierrors.IsNotFound(c.Get(ctx, key("orphaned-replica"), &replication.RedisReplication{})))
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(pvc), pvc))
	})
	t.Run("replacement provider UID blocks purge", func(t *testing.T) {
		w := parent(t, "foreign", map[string]v2.RedisSpec{"default": managed("reuse")})
		w.Spec.RetentionPolicy.OnDelete = v2.PurgeOnDelete
		require.NoError(t, c.Update(ctx, w))
		require.NoError(t, reconcileInstances(ctx, c, w, m))
		reconcile(t, "reuse")
		i := reconcile(t, "reuse")
		copy := i.DeepCopy()
		copy.Spec.Managed.Sentinel.Enabled = true
		monitor, err := opstree.ToRedisSentinelVendorSpec(ctx, copy, scheme)
		require.NoError(t, err)
		require.NoError(t, c.Delete(ctx, monitor))
		require.NoError(t, c.Create(ctx, monitor))
		require.NoError(t, c.Delete(ctx, w))
		require.NoError(t, c.Get(ctx, key(w.Name), w))
		_, err = releaseInstances(ctx, c, w)
		require.NoError(t, err)
		_, err = ReconcileRedis(ctx, c, instance(t, i.Name), storage, nil)
		require.ErrorContains(t, err, "replaced")
		require.NoError(t, c.Get(ctx, key("reuse"), monitor))
		require.NoError(t, c.Get(ctx, key("reuse-replica"), &replication.RedisReplication{}))
	})
	t.Run("external credentials stay out of the instance", func(t *testing.T) {
		source := &v2.RedisConnection{Host: v2.ValueOrSecret{Value: "external.example"}, Port: v2.ValueOrSecret{Value: "6379"}, Password: v2.ValueOrSecret{Value: "test"}}
		w := parent(t, "external", map[string]v2.RedisSpec{"default": {ExternalRedis: source}})
		w.Spec.RetentionPolicy.OnDelete = v2.PurgeOnDelete
		require.NoError(t, c.Update(ctx, w))
		require.NoError(t, reconcileInstances(ctx, c, w, m))
		name := w.Status.RedisStatus["default"].Ref.Name
		reconcile(t, name)
		i := reconcile(t, name)
		require.Nil(t, i.Spec.Managed)
		require.True(t, i.Status.Ready)
		require.Equal(t, redisExternal, i.Status.Topology)
		require.NoError(t, reconcileInstances(ctx, c, w, m))
		require.True(t, w.Status.RedisStatus["default"].Ready)
		require.True(t, apierrors.IsNotFound(c.Get(ctx, key(name), &redis.Redis{})))
		input := &corev1.Secret{}
		require.Equal(t, inputSecretName(i), i.Spec.External["Password"].Name)
		require.NoError(t, c.Get(ctx, key(inputSecretName(i)), input))
		require.True(t, metav1.IsControlledBy(input, i))
		require.Equal(t, input.UID, i.Status.Resources["Secret/"+input.Name])

		customer := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "customer-password", Namespace: w.Namespace}, StringData: map[string]string{"password": "initial"}}
		require.NoError(t, c.Create(ctx, customer))
		w.Spec.Redis["default"].ExternalRedis.Password = v2.ValueFromSecret(customer.Name, "password", false)
		require.NoError(t, c.Update(ctx, w))
		require.NoError(t, reconcileInstances(ctx, c, w, m))
		i = reconcile(t, name)
		require.NoError(t, c.Get(ctx, key(input.Name), input))
		require.NotContains(t, input.Data, "Password")
		customer.Data["password"] = []byte("rotated")
		require.NoError(t, c.Update(ctx, customer))
		trace := instanceReadTrace{Client: c, t: t, byKind: map[string]int{}}
		_, err := ReconcileRedis(ctx, trace, i, storage, nil)
		require.NoError(t, err)
		require.Equal(t, 3, trace.byKind["Secret"])
		output := &corev1.Secret{}
		require.NoError(t, c.Get(ctx, key(redisConnectionName(i)), output))
		require.Equal(t, "rotated", string(output.Data["Password"]))

		require.NoError(t, c.Delete(ctx, w))
		require.NoError(t, c.Get(ctx, key(w.Name), w))
		_, err = releaseInstances(ctx, c, w)
		require.NoError(t, err)
		for range 5 {
			i = reconcile(t, name)
			if i.Status.Released != "" {
				break
			}
		}
		require.Equal(t, v2.PurgeOnDelete, i.Status.Released)
		require.True(t, apierrors.IsNotFound(c.Get(ctx, key(output.Name), output)))
		require.True(t, apierrors.IsNotFound(c.Get(ctx, key(input.Name), input)))
		require.NoError(t, c.Get(ctx, key(customer.Name), customer))
		require.Empty(t, customer.OwnerReferences)
	})
	t.Run("namespace override retains the original connection after detach", func(t *testing.T) {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "redis-data"}}
		require.NoError(t, c.Create(ctx, ns))
		spec := managed("isolated")
		spec.ManagedRedis.Namespace = ns.Name
		w := parent(t, "other-namespace", map[string]v2.RedisSpec{"default": spec})
		require.NoError(t, reconcileInstances(ctx, c, w, m))
		i := &v2.RedisInstance{}
		k := client.ObjectKey{Namespace: ns.Name, Name: spec.ManagedRedis.Name}
		require.NoError(t, c.Get(ctx, k, i))
		require.Empty(t, i.OwnerReferences)
		require.Equal(t, w.Annotations[trackingID], i.Annotations[trackingID])
		_, err := ReconcileRedis(ctx, c, i, storage, nil)
		require.NoError(t, err)
		source := &corev1.Secret{}
		require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: ns.Name, Name: redisConnectionName(i)}, source))
		require.True(t, metav1.IsControlledBy(source, i))
		i.Status.Ready = true
		require.NoError(t, c.Status().Update(ctx, i))
		require.NoError(t, reconcileInstances(ctx, c, w, m))
		local := &corev1.Secret{}
		require.NoError(t, c.Get(ctx, key(source.Name), local))
		require.True(t, metav1.IsControlledBy(local, w))
		require.Equal(t, source.Data, local.Data)
		require.NoError(t, c.Delete(ctx, w))
		require.NoError(t, c.Get(ctx, key(w.Name), w))
		_, err = releaseInstances(ctx, c, w)
		require.NoError(t, err)
		require.NoError(t, c.Get(ctx, k, i))
		trace := instanceReadTrace{Client: c, t: t, byKind: map[string]int{}, detaching: true}
		for range 2 {
			_, err = ReconcileRedis(ctx, trace, i, nil, nil)
			require.NoError(t, err)
		}
		require.Equal(t, map[string]int{"WeightsAndBiases": 1}, trace.byKind)
		require.Equal(t, v2.DetachOnDelete, i.Status.Released)
		require.Empty(t, i.Annotations[trackingID])
		version := source.ResourceVersion
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(source), source))
		require.Equal(t, version, source.ResourceVersion)
		sa := &corev1.ServiceAccount{}
		require.NoError(t, c.Get(ctx, k, sa))
		require.True(t, metav1.IsControlledBy(sa, i))
		done, err := releaseInstances(ctx, c, w)
		require.NoError(t, err)
		require.True(t, done)
		next := recreateInstallation(t, c, w)
		require.NoError(t, reconcileInstances(ctx, c, next, nil))
		require.NoError(t, reconcileInstances(ctx, c, next, m))
		require.NoError(t, c.Get(ctx, k, i))
		require.Equal(t, next.UID, i.Spec.InstallationUID)
		_, err = ReconcileRedis(ctx, c, i, storage, nil)
		require.NoError(t, err)
		require.Equal(t, sa.UID, i.Status.Resources["ServiceAccount/"+sa.Name])
		require.NoError(t, c.Get(ctx, k, sa))
		require.True(t, metav1.IsControlledBy(sa, i))
	})
}

func testRedisPVC(name, app string) *corev1.PersistentVolumeClaim {
	return &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", Labels: map[string]string{"app": app, "redis_setup_type": "standalone"}},
		Spec:       corev1.PersistentVolumeClaimSpec{AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}, Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")}}},
	}
}
