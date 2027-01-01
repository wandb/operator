package reconciler

import (
	"testing"

	"github.com/stretchr/testify/require"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/pkg/wandb/manifest"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestBufstreamInstanceRejectsForeignAndReplacedObjects(t *testing.T) {
	ctx := t.Context()
	c, w := serviceFixture(t)
	w.Spec.RetentionPolicy.OnDelete = v2.PurgeOnDelete
	require.NoError(t, c.Update(ctx, w))
	broker := &v2.Application{ObjectMeta: metav1.ObjectMeta{Name: "broker", Namespace: w.Namespace}}
	require.NoError(t, ctrl.SetControllerReference(w, broker, c.Scheme()))
	require.NoError(t, c.Create(ctx, broker))
	foreign := &v2.Application{ObjectMeta: metav1.ObjectMeta{Name: "broker-etcd", Namespace: w.Namespace}}
	require.NoError(t, c.Create(ctx, foreign))
	require.NoError(t, reconcileInstances(ctx, c, w, nil))
	_, err := runService(t, c, w, "BufstreamInstance/default")
	require.ErrorContains(t, err, "refusing to adopt foreign")
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(broker), broker))
	require.True(t, soleOwner(broker, w.UID))
	require.NoError(t, ctrl.SetControllerReference(w, foreign, c.Scheme()))
	require.NoError(t, c.Update(ctx, foreign))
	i, err := runService(t, c, w, "BufstreamInstance/default")
	require.NoError(t, err)
	require.True(t, i.State.Adopted)
	require.NoError(t, c.Delete(ctx, w))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(w), w))
	_, err = releaseInstances(ctx, c, w)
	require.NoError(t, err)
	workload := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: broker.Name, Namespace: w.Namespace}}
	require.NoError(t, c.Create(ctx, workload))
	_, err = runService(t, c, w, "BufstreamInstance/default")
	require.ErrorContains(t, err, "Deployment/broker")
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(broker), broker))
	require.True(t, soleOwner(broker, i.GetUID()))
	require.NoError(t, c.Delete(ctx, workload))
	require.NoError(t, c.Delete(ctx, broker))
	replacement := &v2.Application{ObjectMeta: metav1.ObjectMeta{Name: broker.Name, Namespace: broker.Namespace}}
	require.NoError(t, c.Create(ctx, replacement))
	_, err = runService(t, c, w, "BufstreamInstance/default")
	require.ErrorContains(t, err, "was replaced")
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(replacement), replacement))
	require.Empty(t, replacement.OwnerReferences)
}

func adoptBetaBufstream(t *testing.T, conn v2.ObjectStoreConnection, withConfig bool) (client.Client, *v2.WeightsAndBiases, Instance) {
	t.Helper()
	ctx := t.Context()
	c, w := serviceFixture(t)
	w.Spec.MySQL, w.Spec.ClickHouse = nil, nil
	conn.Bucket = v2.LiteralValue("files")
	w.Spec.ObjectStore["default"] = v2.ObjectStoreSpec{ExternalObjectStore: &conn}
	require.NoError(t, c.Update(ctx, w))
	require.NoError(t, c.Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "storage", Namespace: w.Namespace},
		Data: map[string][]byte{
			"provider": []byte("s3"), "empty": {}, "region": []byte("us-east-1"), "other": []byte("us-west-2"),
		},
	}))
	app := &v2.Application{ObjectMeta: metav1.ObjectMeta{Name: "broker", Namespace: w.Namespace}}
	require.NoError(t, ctrl.SetControllerReference(w, app, c.Scheme()))
	require.NoError(t, c.Create(ctx, app))
	if withConfig {
		config := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Name: "broker-config", Namespace: w.Namespace},
			Data:       map[string]string{"bufstream.yaml": "data:\n  s3:\n    uri: s3://files/broker\n    region: us-east-1\n"},
		}
		require.NoError(t, ctrl.SetControllerReference(w, config, c.Scheme()))
		require.NoError(t, c.Create(ctx, config))
	}
	require.NoError(t, reconcileInstances(ctx, c, w, nil))
	broker, err := runService(t, c, w, "BufstreamInstance/default")
	require.NoError(t, err)
	require.True(t, broker.State.Adopted)
	return c, w, reconcileStoreAndBroker(t, c, w)
}

func reconcileStoreAndBroker(t *testing.T, c client.Client, w *v2.WeightsAndBiases) Instance {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, reconcileInstances(ctx, c, w, &manifest.Manifest{}))
	store, err := runService(t, c, w, "ObjectStoreInstance/default")
	require.NoError(t, err)
	require.True(t, store.State.Ready)
	// The fake client does not convert Secret stringData to data.
	source := &corev1.Secret{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: w.Namespace, Name: store.State.ConnectionSecretRef.Name}, source))
	source.Data = map[string][]byte{}
	for key, value := range source.StringData {
		source.Data[key] = []byte(value)
	}
	require.NoError(t, c.Update(ctx, source))
	broker, err := runService(t, c, w, "BufstreamInstance/default")
	require.NoError(t, err)
	return broker
}

func detachBetaBufstream(t *testing.T, c client.Client, w *v2.WeightsAndBiases) *v2.WeightsAndBiases {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, c.Delete(ctx, w))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(w), w))
	_, err := releaseInstances(ctx, c, w)
	require.NoError(t, err)
	for _, id := range []string{"ObjectStoreInstance/default", "BufstreamInstance/default"} {
		_, err := runService(t, c, w, id)
		require.NoError(t, err)
	}
	done, err := releaseInstances(ctx, c, w)
	require.NoError(t, err)
	require.True(t, done)
	return recreateInstallation(t, c, w)
}

func TestBufstreamBetaRegionRecovery(t *testing.T) {
	secret := func(key string) v2.ValueOrSecret { return v2.ValueFromSecret("storage", key, false) }
	for name, conn := range map[string]v2.ObjectStoreConnection{
		"omitted":               {},
		"literal":               {Region: v2.LiteralValue("us-east-1")},
		"region Secret":         {Region: secret("region")},
		"empty region Secret":   {Region: secret("empty")},
		"missing optional key":  {Region: v2.ValueFromSecret("storage", "absent", true)},
		"provider Secret":       {Provider: secret("provider")},
		"empty endpoint Secret": {Endpoint: secret("empty")},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			c, w, broker := adoptBetaBufstream(t, conn, true)
			require.NotNil(t, broker.State.ConnectionSecretRef, "%v", broker.State.Conditions)
			config := &corev1.ConfigMap{}
			require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: w.Namespace, Name: "broker-config"}, config))
			require.Contains(t, config.Data["bufstream.yaml"], "region: us-east-1")
			require.Equal(t, config.UID, broker.State.Resources["ConfigMap/broker-config"])

			next := detachBetaBufstream(t, c, w)
			target := next.Spec.ObjectStore["default"].ExternalObjectStore
			target.Region = v2.LiteralValue("us-west-2")
			require.Error(t, CheckReattachment(ctx, c, c.Scheme(), next))
			target.Region = v2.LiteralValue("us-east-1")
			if ref := conn.Region.SecretKeyRef(); ref != nil && ref.Key == "region" {
				target.Region = conn.Region
			}
			require.NoError(t, CheckReattachment(ctx, c, c.Scheme(), next))
			require.NoError(t, c.Update(ctx, next))
			require.NoError(t, reconcileInstances(ctx, c, next, nil))
			require.Equal(t, broker.GetUID(), next.Status.KafkaStatus.Ref.UID)
		})
	}
}

func TestBufstreamBetaRegionRequiresMatchingConfig(t *testing.T) {
	t.Run("missing config", func(t *testing.T) {
		c, w, broker := adoptBetaBufstream(t, v2.ObjectStoreConnection{}, false)
		require.Nil(t, broker.State.ConnectionSecretRef)
		require.True(t, apierrors.IsNotFound(c.Get(t.Context(), client.ObjectKey{Namespace: w.Namespace, Name: "broker-config"}, &corev1.ConfigMap{})))
	})
	t.Run("different region in Secret", func(t *testing.T) {
		c, w, broker := adoptBetaBufstream(t, v2.ObjectStoreConnection{Region: v2.ValueFromSecret("storage", "other", false)}, true)
		require.Nil(t, broker.State.ConnectionSecretRef)
		config := &corev1.ConfigMap{}
		require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: w.Namespace, Name: "broker-config"}, config))
		require.Contains(t, config.Data["bufstream.yaml"], "region: us-east-1")
	})
	t.Run("same selector changed while detached", func(t *testing.T) {
		ctx := t.Context()
		conn := v2.ObjectStoreConnection{Region: v2.ValueFromSecret("storage", "empty", false)}
		c, w, broker := adoptBetaBufstream(t, conn, true)
		require.NotNil(t, broker.State.ConnectionSecretRef)
		next := detachBetaBufstream(t, c, w)
		secret := &corev1.Secret{}
		require.NoError(t, c.Get(ctx, client.ObjectKey{Name: "storage", Namespace: w.Namespace}, secret))
		secret.Data["empty"] = []byte("us-west-2")
		require.NoError(t, c.Update(ctx, secret))
		require.Error(t, CheckReattachment(ctx, c, c.Scheme(), next))
		require.Error(t, reconcileInstances(ctx, c, next, nil))
		require.Empty(t, registeredInstances(next))
	})
	t.Run("replaced config after detach", func(t *testing.T) {
		ctx := t.Context()
		c, w, broker := adoptBetaBufstream(t, v2.ObjectStoreConnection{}, true)
		require.NotNil(t, broker.State.ConnectionSecretRef)
		next := detachBetaBufstream(t, c, w)
		next.Spec.ObjectStore["default"].ExternalObjectStore.Region = v2.LiteralValue("us-east-1")
		config := &corev1.ConfigMap{}
		require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: w.Namespace, Name: "broker-config"}, config))
		require.NoError(t, c.Delete(ctx, config))
		config.ResourceVersion, config.UID = "", ""
		require.NoError(t, c.Create(ctx, config))
		require.NotEqual(t, broker.State.Resources["ConfigMap/broker-config"], config.UID)
		require.Error(t, CheckReattachment(ctx, c, c.Scheme(), next))
		require.Error(t, reconcileInstances(ctx, c, next, nil))
		require.Empty(t, registeredInstances(next))
	})
}

func TestBufstreamActiveAndDetach(t *testing.T) {
	ctx := t.Context()
	c, w := serviceFixture(t)
	w.Spec.ObjectStore["default"].ManagedObjectStore.Namespace = "data"
	w.Spec.Global.ImageRegistry = "registry.local"
	w.Spec.Global.ImagePullSecrets = []corev1.LocalObjectReference{{Name: "pull-secret"}}
	w.Spec.Tolerations = &[]corev1.Toleration{{Key: "broker", Operator: corev1.TolerationOpExists}}
	w.Spec.Affinity = &corev1.Affinity{NodeAffinity: &corev1.NodeAffinity{}}
	require.NoError(t, c.Update(ctx, w))
	m := &manifest.Manifest{Kafka: manifest.KafkaConfig{Images: map[string]manifest.ImageRef{
		"etcd":      {Repository: "etcd", Tag: "3.5"},
		"bufstream": {Repository: "bufstream", Tag: "1.0"},
	}}}
	require.NoError(t, reconcileInstances(ctx, c, w, m))
	obj := &v2.BufstreamInstance{}
	key := client.ObjectKey{Name: "broker", Namespace: w.Namespace}
	require.NoError(t, c.Get(ctx, key, obj))
	require.True(t, metav1.IsControlledBy(obj, w))
	require.Equal(t, v2.InstanceActive, obj.Spec.Phase)
	require.False(t, obj.Status.Adopted)
	trace := instanceReadTrace{Client: c, t: t}
	_, err := ReconcileBufstream(ctx, trace, obj, nil, nil)
	require.NoError(t, err)
	require.Equal(t, common.PendingState, obj.Status.State)
	require.True(t, apierrors.IsNotFound(c.Get(ctx, key, &v2.Application{})))

	store := &v2.ObjectStoreInstance{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: "store", Namespace: "data"}, store))
	source := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: store.Namespace, Name: connectionName(store)}, Data: map[string][]byte{
		"Bucket": []byte("files"), "Host": []byte("store.data.svc"), "AccessKey": []byte("access"), "SecretKey": []byte("secret"),
	}}
	require.NoError(t, ctrl.SetControllerReference(store, source, c.Scheme()))
	require.NoError(t, c.Create(ctx, source))
	store.Status.Ready = true
	_, store.Status.ObservedSeaweedSpecHash, err = desiredSeaweed(ctx, c, store)
	require.NoError(t, err)
	store.Status.ObservedGeneration = store.Generation
	store.Status.Resources = map[string]types.UID{"Secret/" + source.Name: source.UID}
	store.Status.ConnectionSecretRef = &corev1.LocalObjectReference{Name: source.Name}
	require.NoError(t, c.Status().Update(ctx, store))

	claim := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: w.Namespace, Name: "data-broker-etcd-1"}}
	require.NoError(t, c.Create(ctx, claim))
	_, err = ReconcileBufstream(ctx, trace, obj, nil, nil)
	require.ErrorContains(t, err, "data-broker-etcd-1")
	require.True(t, apierrors.IsNotFound(c.Get(ctx, key, &v2.Application{})))
	require.NoError(t, c.Delete(ctx, claim))
	_, err = ReconcileBufstream(ctx, trace, obj, nil, nil)
	require.NoError(t, err)
	require.NotNil(t, obj.Status.ConnectionSecretRef)
	local := &corev1.Secret{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: w.Namespace, Name: storeInputName(obj)}, local))
	require.True(t, metav1.IsControlledBy(local, obj))
	require.Equal(t, source.Data, local.Data)
	for name, image := range map[string]string{"broker": "registry.local/bufstream:1.0", "broker-etcd": "registry.local/etcd:3.5"} {
		app := &v2.Application{}
		require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: w.Namespace, Name: name}, app))
		require.True(t, metav1.IsControlledBy(app, obj))
		pod := app.Spec.PodTemplate.Spec
		require.Equal(t, image, pod.Containers[0].Image)
		require.Equal(t, w.Spec.Global.ImagePullSecrets, pod.ImagePullSecrets)
		require.Equal(t, w.Spec.Affinity, pod.Affinity)
		require.Equal(t, *w.Spec.Tolerations, pod.Tolerations)
		app.Status.Ready = true
		require.NoError(t, c.Update(ctx, app))
	}
	_, err = ReconcileBufstream(ctx, trace, obj, nil, nil)
	require.NoError(t, err)
	require.True(t, obj.Status.Ready)

	require.NoError(t, c.Delete(ctx, w))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(w), w))
	_, err = releaseInstances(ctx, c, w)
	require.NoError(t, err)
	require.NoError(t, c.Get(ctx, key, obj))
	trace.detaching = true
	_, err = ReconcileBufstream(ctx, trace, obj, nil, nil)
	require.NoError(t, err)
	require.Empty(t, obj.OwnerReferences)
	require.Equal(t, v2.DetachOnDelete, obj.Status.Released)
	require.False(t, obj.Status.Ready)
	version := obj.ResourceVersion
	_, err = ReconcileBufstream(ctx, trace, obj, nil, nil)
	require.NoError(t, err)
	require.Equal(t, version, obj.ResourceVersion)
}
