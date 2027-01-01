package reconciler

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/pkg/wandb/manifest"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func recreateInstallation(t *testing.T, c client.Client, old *v2.WeightsAndBiases) *v2.WeightsAndBiases {
	t.Helper()
	old.Finalizers = nil
	require.NoError(t, c.Update(t.Context(), old))
	next := &v2.WeightsAndBiases{ObjectMeta: metav1.ObjectMeta{
		Name: old.Name, Namespace: old.Namespace, Finalizers: []string{CleanupFinalizer},
		Annotations: map[string]string{AdoptFromUID: string(old.UID), trackingID: "new-app"},
	}, Spec: old.Spec}
	require.NoError(t, c.Create(t.Context(), next))
	require.NotEqual(t, old.UID, next.UID)
	return next
}

func detachedMySQL(t *testing.T, namespace string) (client.Client, *v2.WeightsAndBiases, *v2.MySQLInstance) {
	t.Helper()
	ctx := t.Context()
	c, w := serviceFixture(t)
	w.Spec.Kafka.ManagedKafka, w.Spec.ObjectStore, w.Spec.ClickHouse = nil, nil, nil
	w.Spec.MySQL["default"].ManagedMysql.Namespace = namespace
	require.NoError(t, c.Update(ctx, w))
	require.NoError(t, reconcileInstances(ctx, c, w, &manifest.Manifest{}))
	db := detachMySQL(t, c, w)
	return c, recreateInstallation(t, c, w), db
}

func detachMySQL(t *testing.T, c client.Client, w *v2.WeightsAndBiases) *v2.MySQLInstance {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, CheckInstanceDeletion(ctx, c, w))
	require.NoError(t, c.Delete(ctx, w))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(w), w))
	for range 2 {
		done, err := releaseInstances(ctx, c, w)
		require.NoError(t, err)
		require.False(t, done)
	}
	db, err := runService(t, c, w, "MySQLInstance/default")
	require.NoError(t, err)
	require.Equal(t, v2.DetachOnDelete, db.State.Released)
	done, err := releaseInstances(ctx, c, w)
	require.NoError(t, err)
	require.True(t, done)
	return db.Object.(*v2.MySQLInstance)
}

func TestReattachRequiresExplicitReleasedIdentity(t *testing.T) {
	for name, change := range map[string]func(*v2.WeightsAndBiases, *v2.MySQLInstance){
		"no annotation":   func(w *v2.WeightsAndBiases, _ *v2.MySQLInstance) { delete(w.Annotations, AdoptFromUID) },
		"wrong UID":       func(w *v2.WeightsAndBiases, _ *v2.MySQLInstance) { w.Annotations[AdoptFromUID] = "other" },
		"wrong name":      func(_ *v2.WeightsAndBiases, db *v2.MySQLInstance) { db.Spec.Installation = "other" },
		"wrong namespace": func(_ *v2.WeightsAndBiases, db *v2.MySQLInstance) { db.Spec.InstallationNamespace = "other" },
		"wrong key":       func(_ *v2.WeightsAndBiases, db *v2.MySQLInstance) { db.Spec.Key = "other" },
		"wrong binding":   func(_ *v2.WeightsAndBiases, db *v2.MySQLInstance) { db.Spec.BoundUID = "other" },
		"fewer replicas": func(w *v2.WeightsAndBiases, db *v2.MySQLInstance) {
			db.Spec.Managed.Replicas = 3
			w.Spec.MySQL["default"].ManagedMysql.Replicas = 1
		},
		"owned": func(_ *v2.WeightsAndBiases, db *v2.MySQLInstance) {
			db.OwnerReferences = []metav1.OwnerReference{{UID: "other"}}
		},
		"purging":     func(_ *v2.WeightsAndBiases, db *v2.MySQLInstance) { db.Spec.Phase = v2.InstancePurge },
		"unconfirmed": func(_ *v2.WeightsAndBiases, db *v2.MySQLInstance) { db.Status.Released = "" },
		"purged":      func(_ *v2.WeightsAndBiases, db *v2.MySQLInstance) { db.Status.Released = v2.PurgeOnDelete },
		"missing sibling": func(w *v2.WeightsAndBiases, _ *v2.MySQLInstance) {
			w.Spec.MySQL["second"] = v2.MySQLSpec{ManagedMysql: &v2.ManagedMysqlSpec{Name: "second", Namespace: w.Namespace}}
		},
		"missing provider": func(_ *v2.WeightsAndBiases, db *v2.MySQLInstance) {
			db.Status.Resources = map[string]types.UID{"MySQLCluster/db": "missing"}
		},
		"missing connection": func(_ *v2.WeightsAndBiases, db *v2.MySQLInstance) {
			db.Status.Resources = map[string]types.UID{"Secret/" + connectionName(db): "missing"}
		},
		"missing PVC": func(_ *v2.WeightsAndBiases, db *v2.MySQLInstance) {
			db.Status.Resources = map[string]types.UID{"PersistentVolumeClaim/data-moco-db-0": "missing"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			c, w, db := detachedMySQL(t, "default")
			change(w, db)
			require.NoError(t, c.Update(ctx, w))
			status := db.Status
			require.NoError(t, c.Update(ctx, db))
			db.Status = status
			require.NoError(t, c.Status().Update(ctx, db))
			require.Error(t, reconcileInstances(ctx, c, w, nil))
			got := &v2.MySQLInstance{}
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(db), got))
			require.Equal(t, db.Spec, got.Spec)
			require.Equal(t, db.Status, got.Status)
			require.Equal(t, db.OwnerReferences, got.OwnerReferences)
			require.Empty(t, w.Status.MySQLStatus["default"].Ref.UID)
			var list v2.MySQLInstanceList
			require.NoError(t, c.List(ctx, &list))
			require.Len(t, list.Items, 1)
		})
	}
}

func TestReattachKeepsRedisStorageSize(t *testing.T) {
	db := &v2.RedisInstance{Spec: v2.RedisInstanceSpec{Managed: &v2.ManagedRedisSpec{StorageSize: "10Gi"}}}
	want := db.DeepCopy()
	want.Spec.Managed.StorageSize = "5Gi"
	require.ErrorContains(t, checkRetainedSettings(InstanceFor(db), InstanceFor(want)), "storage size")
}

func TestReattachKeepsExternalStore(t *testing.T) {
	ctx := t.Context()
	c, w := serviceFixture(t)
	w.Spec.MySQL = nil
	w.Spec.ObjectStore["default"] = v2.ObjectStoreSpec{ExternalObjectStore: &v2.ObjectStoreConnection{
		Bucket: v2.LiteralValue("original"), Endpoint: v2.ValueFromSecret("store", "host", false),
		SecretKey: v2.LiteralValue("initial"),
	}}
	w.Spec.ObjectStore["bufstream"] = v2.ObjectStoreSpec{ExternalObjectStore: &v2.ObjectStoreConnection{
		Bucket: v2.LiteralValue("broker"), Region: v2.LiteralValue("us-east-1"),
	}}
	require.NoError(t, c.Update(ctx, w))
	require.NoError(t, reconcileInstances(ctx, c, w, &manifest.Manifest{}))
	require.NoError(t, c.Delete(ctx, w))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(w), w))
	_, err := releaseInstances(ctx, c, w)
	require.NoError(t, err)
	for _, id := range []string{"ObjectStoreInstance/default", "ObjectStoreInstance/bufstream", "BufstreamInstance/default", "ClickHouseInstance/default"} {
		_, err := runService(t, c, w, id)
		require.NoError(t, err)
	}
	done, err := releaseInstances(ctx, c, w)
	require.NoError(t, err)
	require.True(t, done)

	next := recreateInstallation(t, c, w)
	store := next.Spec.ObjectStore["default"].ExternalObjectStore
	store.Bucket = v2.LiteralValue("replacement")
	require.ErrorContains(t, CheckReattachment(ctx, c, c.Scheme(), next), "cannot change the object store location")
	require.ErrorContains(t, reconcileInstances(ctx, c, next, nil), "cannot change the object store location")
	require.Empty(t, registeredInstances(next))
	store.Bucket = v2.LiteralValue("original")
	broker := next.Spec.ObjectStore["bufstream"].ExternalObjectStore
	broker.Region = v2.LiteralValue("us-gov-west-1")
	require.ErrorContains(t, CheckReattachment(ctx, c, c.Scheme(), next), "cannot change the object store location of retained BufstreamInstance")
	broker.Region = v2.LiteralValue("us-east-1")
	ch := next.Spec.ClickHouse["default"].ManagedClickHouse
	ch.ObjectStorage.Prefix = "other"
	require.ErrorContains(t, CheckReattachment(ctx, c, c.Scheme(), next), "cannot change the object storage prefix")
	ch.ObjectStorage.Prefix = "/clickhouse/"
	store.SecretKey = v2.LiteralValue("rotated")
	require.NoError(t, CheckReattachment(ctx, c, c.Scheme(), next))
	require.NoError(t, reconcileInstances(ctx, c, next, nil))
}

func TestReattachRejectsReplacedClaim(t *testing.T) {
	ctx := t.Context()
	c, w, db := detachedMySQL(t, "default")
	claim := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: db.Namespace, Name: "data-moco-db-0"}}
	require.NoError(t, c.Create(ctx, claim))
	db.Status.Resources = map[string]types.UID{"PersistentVolumeClaim/" + claim.Name: "previous-uid"}
	require.NoError(t, c.Status().Update(ctx, db))
	require.ErrorContains(t, CheckReattachment(ctx, c, c.Scheme(), w), "recorded resource default/data-moco-db-0 changed")
	require.ErrorContains(t, reconcileInstances(ctx, c, w, nil), "recorded resource default/data-moco-db-0 changed")
	require.Empty(t, registeredInstances(w))
}

func TestReattachCanDetachAgain(t *testing.T) {
	ctx := t.Context()
	c, w, db := detachedMySQL(t, "default")
	original := db.UID
	require.NoError(t, reconcileInstances(ctx, c, w, nil))
	db = detachMySQL(t, c, w)
	require.Equal(t, original, db.UID)
	require.Equal(t, w.UID, db.Spec.InstallationUID)
	require.Empty(t, db.OwnerReferences)
	next := recreateInstallation(t, c, w)
	require.NoError(t, reconcileInstances(ctx, c, next, nil))
	require.Equal(t, original, next.Status.MySQLStatus["default"].Ref.UID)
}

type interruptedReattachment struct{ client.Client }

func (c interruptedReattachment) Status() client.SubResourceWriter {
	return failedReleaseReset{c.Client.Status()}
}

type failedReleaseReset struct{ client.SubResourceWriter }

func (s failedReleaseReset) Update(ctx context.Context, obj client.Object, opts ...client.SubResourceUpdateOption) error {
	if _, ok := obj.(*v2.MySQLInstance); ok {
		return errors.New("interrupted after owner update")
	}
	return s.SubResourceWriter.Update(ctx, obj, opts...)
}

func TestReattachResumesAfterOwnerWrite(t *testing.T) {
	for _, ns := range []string{"default", "shared"} {
		t.Run(ns, func(t *testing.T) {
			ctx := t.Context()
			c, w, db := detachedMySQL(t, ns)
			claim := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "data-moco-db-0"}}
			require.NoError(t, c.Create(ctx, claim))
			db.Status.Resources = map[string]types.UID{"PersistentVolumeClaim/" + claim.Name: claim.UID}
			require.NoError(t, c.Status().Update(ctx, db))
			require.ErrorContains(t, reconcileInstances(ctx, interruptedReattachment{c}, w, nil), "interrupted")
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(w), w))
			require.True(t, Reattaching(w))
			require.ErrorContains(t, CheckInstanceDeletion(ctx, c, w), "reattachment")
			require.Equal(t, db.UID, w.Status.MySQLStatus["default"].Ref.UID)
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(db), db))
			require.Equal(t, w.UID, db.Spec.InstallationUID)
			require.Equal(t, v2.DetachOnDelete, db.Status.Released)
			require.False(t, db.Spec.Configured)
			require.NoError(t, reconcileInstances(ctx, c, w, nil))
			require.False(t, Reattaching(w))
			require.NoError(t, CheckInstanceDeletion(ctx, c, w))
			require.NoError(t, reconcileInstances(ctx, c, w, &manifest.Manifest{}))
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(db), db))
			require.True(t, db.Spec.Configured)
			require.Empty(t, db.Status.Released)
			require.Equal(t, claim.UID, db.Status.Resources["PersistentVolumeClaim/"+claim.Name])
			if ns == w.Namespace {
				require.True(t, metav1.IsControlledBy(db, w))
			} else {
				require.Empty(t, db.OwnerReferences)
				require.Equal(t, w.Annotations[trackingID], db.Annotations[trackingID])
			}
			w.Spec.MySQL["new"] = v2.MySQLSpec{ManagedMysql: &v2.ManagedMysqlSpec{Name: "new", Namespace: ns}}
			require.NoError(t, c.Update(ctx, w))
			require.NoError(t, reconcileInstances(ctx, c, w, nil))
			require.NotEmpty(t, w.Status.MySQLStatus["new"].Ref.UID)
		})
	}
}
