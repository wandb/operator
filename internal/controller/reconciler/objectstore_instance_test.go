package reconciler

import (
	"testing"

	"github.com/stretchr/testify/require"
	v2 "github.com/wandb/operator/api/v2"
	seaweed "github.com/wandb/operator/pkg/vendored/seaweedfs-operator/seaweed.seaweedfs.com/v1"
	"github.com/wandb/operator/pkg/wandb/manifest"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestObjectStoreInstanceRejectsForeignS3Config(t *testing.T) {
	ctx := t.Context()
	c, w := serviceFixture(t)

	store := &seaweed.Seaweed{ObjectMeta: metav1.ObjectMeta{Name: "store", Namespace: w.Namespace}}
	require.NoError(t, ctrl.SetControllerReference(w, store, c.Scheme()))
	require.NoError(t, c.Create(ctx, store))
	cfg := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "store-s3-config", Namespace: w.Namespace}}
	require.NoError(t, ctrl.SetControllerReference(w, cfg, c.Scheme()))
	require.NoError(t, c.Create(ctx, cfg))
	require.NoError(t, reconcileInstances(ctx, c, w, nil))
	_, err := runService(t, c, w, "ObjectStoreInstance/default")
	require.ErrorContains(t, err, "unverified provider object")
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(store), store))
	require.True(t, soleOwner(store, w.UID))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(cfg), cfg))
	require.True(t, soleOwner(cfg, w.UID))
}

func TestExternalStoreActiveAndDetach(t *testing.T) {
	ctx := t.Context()
	c, w := serviceFixture(t)
	w.Spec.MySQL, w.Spec.ClickHouse, w.Spec.Kafka.ManagedKafka = nil, nil, nil
	input := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "user-credentials", Namespace: w.Namespace},
		Data:       map[string][]byte{"id": []byte("access"), "key": []byte("secret")},
	}
	require.NoError(t, c.Create(ctx, input))
	w.Spec.ObjectStore["default"] = v2.ObjectStoreSpec{ExternalObjectStore: &v2.ObjectStoreConnection{
		Endpoint:  v2.LiteralValue("s3.us-west-2.amazonaws.com"),
		Port:      v2.LiteralValue("443"),
		Bucket:    v2.LiteralValue("my-wandb-bucket"),
		Region:    v2.LiteralValue("us-west-2"),
		AccessKey: v2.ValueFromSecret(input.Name, "id", false),
		SecretKey: v2.ValueFromSecret(input.Name, "key", false),
	}}
	require.NoError(t, c.Update(ctx, w))
	require.NoError(t, reconcileInstances(ctx, c, w, &manifest.Manifest{}))
	ref := w.Status.ObjectStoreStatus["default"].Ref
	store := &v2.ObjectStoreInstance{}
	key := client.ObjectKey{Name: ref.Name, Namespace: ref.Namespace}
	require.NoError(t, c.Get(ctx, key, store))
	require.True(t, metav1.IsControlledBy(store, w))
	require.Equal(t, input.Name, store.Spec.External["SecretKey"].Name)
	require.Equal(t, inputSecretName(store), store.Spec.External["Bucket"].Name)
	trace := instanceReadTrace{Client: c, t: t}
	var outputUID types.UID
	for _, value := range []string{"secret", "rotated"} {
		input.Data["key"] = []byte(value)
		require.NoError(t, c.Update(ctx, input))
		_, err := ReconcileObjectStore(ctx, trace, store, nil, nil)
		require.NoError(t, err)
		require.True(t, store.Status.Ready)
		output := &corev1.Secret{}
		require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: w.Namespace, Name: store.Status.ConnectionSecretRef.Name}, output))
		require.True(t, metav1.IsControlledBy(output, store))
		require.Equal(t, value, output.StringData["SecretKey"])
		require.Equal(t, "us-west-2", output.StringData["Region"])
		require.Equal(t, "my-wandb-bucket", output.StringData["Bucket"])
		require.Equal(t, "s3://access:"+value+"@s3.us-west-2.amazonaws.com:443/my-wandb-bucket?forcePathStyle=true", output.StringData["url"])
		if outputUID != "" {
			require.Equal(t, outputUID, output.UID)
		}
		outputUID = output.UID
	}
	require.NoError(t, c.Delete(ctx, w))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(w), w))
	_, err := releaseInstances(ctx, c, w)
	require.NoError(t, err)
	require.NoError(t, c.Get(ctx, key, store))
	trace.detaching = true
	_, err = ReconcileObjectStore(ctx, trace, store, nil, nil)
	require.NoError(t, err)
	require.Empty(t, store.OwnerReferences)
	require.Equal(t, v2.DetachOnDelete, store.Status.Released)
	require.False(t, store.Status.Ready)
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(input), input))
	require.Empty(t, input.OwnerReferences)
	require.Equal(t, outputUID, store.Status.Resources["Secret/"+store.Status.ConnectionSecretRef.Name])
	done, err := releaseInstances(ctx, c, w)
	require.NoError(t, err)
	require.True(t, done)
}

func TestStoreSwitchRejectedBeforeReconciliation(t *testing.T) {
	for _, tc := range []struct{ consumer, dedicated string }{
		{"BufstreamInstance/default", BufstreamObjectStoreKey},
		{"ClickHouseInstance/default", ClickHouseObjectStoreKey},
	} {
		for _, original := range []string{tc.dedicated, "default"} {
			t.Run(tc.dedicated+"/from_"+original, func(t *testing.T) {
				ctx := t.Context()
				c, w := serviceFixture(t)
				if tc.dedicated == ClickHouseObjectStoreKey {
					w.Spec.Kafka.ManagedKafka = nil
				} else {
					w.Spec.ClickHouse = nil
				}
				store := v2.ObjectStoreSpec{ManagedObjectStore: w.Spec.ObjectStore["default"].ManagedObjectStore.DeepCopy()}
				store.ManagedObjectStore.Name = "dedicated"
				blocked := "waiting for ObjectStoreInstance/" + tc.dedicated + " registration"
				if original == tc.dedicated {
					w.Spec.ObjectStore[tc.dedicated] = store
					blocked = "cannot purge ObjectStoreInstance/" + original + " while detaching " + tc.consumer
				}
				w.Spec.ObjectStore[original].ManagedObjectStore.RetentionPolicy = &v2.RetentionPolicy{OnDelete: v2.PurgeOnDelete}
				require.NoError(t, c.Update(ctx, w))
				m := &manifest.Manifest{}
				require.NoError(t, reconcileInstances(ctx, c, w, nil))
				require.NoError(t, reconcileInstances(ctx, c, w, m))
				before := w.Status.DeepCopy()

				// Bypass admission. Even the pass without a manifest must leave
				// the old store active and protected from purge.
				if original == tc.dedicated {
					delete(w.Spec.ObjectStore, tc.dedicated)
				} else {
					w.Spec.ObjectStore[tc.dedicated] = store
				}
				require.NoError(t, c.Update(ctx, w))
				for _, phase := range []*manifest.Manifest{nil, m} {
					require.ErrorContains(t, reconcileInstances(ctx, c, w, phase), "cannot switch")
					require.Equal(t, before, &w.Status)
					require.ErrorContains(t, CheckInstanceDeletion(ctx, c, w), blocked)
				}
				ref := before.ObjectStoreStatus[original].Ref
				live := &v2.ObjectStoreInstance{}
				require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: ref.Namespace, Name: ref.Name}, live))
				require.Equal(t, v2.InstanceActive, live.Spec.Phase)
				consumer, err := runService(t, c, w, tc.consumer)
				require.NoError(t, err)
				require.Equal(t, ref.UID, consumer.Inputs.ObjectStoreUID)
				require.Equal(t, original, consumer.Inputs.ObjectStoreKey)
			})
		}
	}
}

func TestConsumerRejectsStoreReplacement(t *testing.T) {
	ctx := t.Context()
	c, w := serviceFixture(t)
	m := &manifest.Manifest{}
	require.NoError(t, reconcileInstances(ctx, c, w, m))
	for _, id := range []string{"BufstreamInstance/default", "ClickHouseInstance/default"} {
		live, err := runService(t, c, w, id)
		require.NoError(t, err)
		want := instancePlan(w, m)[id]
		want.Inputs.ObjectStoreUID = "replacement"
		require.ErrorContains(t, configureInstance(ctx, c, w, live, want), "cannot change the object store")
	}
	w.Spec.ClickHouse["default"].ManagedClickHouse.ObjectStorage.Prefix = "different"
	require.ErrorContains(t, reconcileInstances(ctx, c, w, m), "cannot change the object storage prefix")
}
