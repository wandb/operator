package reconciler

import (
	"context"
	"encoding/json"
	"testing"

	mocoapi "github.com/cybozu-go/moco/api/v1beta2"
	"github.com/stretchr/testify/require"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/pkg/wandb/manifest"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

func TestMySQLInstanceExternalCredentials(t *testing.T) {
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
	require.True(t, soleOwner(out, w.Status.MySQLStatus["default"].Ref.UID))
	db := registeredMySQL(t, c, w)
	payload, err := json.Marshal(db.Spec)
	require.NoError(t, err)
	require.NotContains(t, string(payload), "db.example")
	require.Equal(t, src.Name, db.Spec.External["Password"].Name)
	inputs := &corev1.Secret{}
	inputKey := client.ObjectKey{Namespace: w.Namespace, Name: inputSecretName(db)}
	require.NoError(t, c.Get(ctx, inputKey, inputs))
	require.True(t, metav1.IsControlledBy(inputs, db))
	require.Equal(t, "db.example", string(inputs.Data["Host"]))
	uid := inputs.UID
	original := w.Spec.MySQL["default"].ExternalMysql.DeepCopy()
	// Drop all literals, then restore them. Credentials must never remain in the cleared Secret.
	selectors := original.DeepCopy()
	selectors.Host, selectors.Port, selectors.Username, selectors.Database = original.Password, original.Password, original.Password, original.Password
	for _, config := range []*v2.MysqlConnection{selectors, original} {
		w.Spec.MySQL["default"] = v2.MySQLSpec{ExternalMysql: config}
		require.NoError(t, c.Update(ctx, w))
		require.NoError(t, reconcileInstances(ctx, c, w, &manifest.Manifest{}))
		require.NoError(t, c.Get(ctx, inputKey, inputs))
		require.Equal(t, uid, inputs.UID)
		if config == selectors {
			require.Empty(t, inputs.Data)
		}
		instance, err := runService(t, c, w, id)
		require.NoError(t, err)
		require.True(t, instance.State.Ready)
	}
	require.NoError(t, c.Delete(ctx, w))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(w), w))
	_, err = releaseInstances(ctx, c, w)
	require.NoError(t, err)
	_, err = runService(t, c, w, id)
	require.NoError(t, err)
	require.True(t, apierrors.IsNotFound(c.Get(ctx, key, out)))
	require.True(t, apierrors.IsNotFound(c.Get(ctx, inputKey, inputs)))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(src), src))
	require.Empty(t, src.OwnerReferences)
	require.Equal(t, []byte("original"), src.Data["password"])
}

func mysqlFixture(t *testing.T) (client.Client, *v2.WeightsAndBiases) {
	t.Helper()
	c, w := serviceFixture(t)
	w.Spec.ClickHouse, w.Spec.ObjectStore, w.Spec.Kafka.ManagedKafka = nil, nil, nil
	spec := w.Spec.MySQL["default"].ManagedMysql
	spec.StorageSize, spec.Replicas = "1Gi", 1
	require.NoError(t, c.Update(t.Context(), w))
	return c, w
}

func registeredMySQL(t *testing.T, c client.Client, w *v2.WeightsAndBiases) *v2.MySQLInstance {
	t.Helper()
	ref := w.Status.MySQLStatus["default"].Ref
	db := &v2.MySQLInstance{}
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Name: ref.Name, Namespace: ref.Namespace}, db))
	require.Equal(t, ref.UID, db.UID)
	return db
}

func TestMySQLAdmissionBeforeAttachment(t *testing.T) {
	ctx := t.Context()
	c, w := mysqlFixture(t)
	unguarded := c.(protectedInstanceClient).Client
	require.ErrorContains(t, reconcileInstances(ctx, unguarded, w, nil), "cannot confirm MySQLInstance DELETE protection")
	db := registeredMySQL(t, c, w)
	require.Empty(t, db.OwnerReferences)
	require.Empty(t, db.Spec.BoundUID)
	require.Error(t, CheckInstanceDeletion(ctx, c, w))
	require.NoError(t, reconcileInstances(ctx, c, w, nil))
	bound := registeredMySQL(t, c, w)
	require.Equal(t, db.UID, bound.Spec.BoundUID)
	require.True(t, metav1.IsControlledBy(bound, w))
	require.Equal(t, v2.InstanceActive, bound.Spec.Phase)
	require.False(t, bound.Spec.Configured)
	require.NoError(t, CheckInstanceDeletion(ctx, c, w))

	legacy := &mocoapi.MySQLCluster{ObjectMeta: metav1.ObjectMeta{Name: "old-db", Namespace: w.Namespace}}
	require.NoError(t, controllerutil.SetControllerReference(w, legacy, c.Scheme()))
	require.NoError(t, c.Create(ctx, legacy))
	require.ErrorContains(t, CheckInstanceDeletion(ctx, c, w), "old-db")
}

type mysqlReadTrace struct {
	client.Client
	t     *testing.T
	reads map[string]int
}

func (c mysqlReadTrace) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if _, ok := obj.(*v2.WeightsAndBiases); ok {
		c.t.Fatal("active MySQL read W&B")
	}
	c.reads[key.Name]++
	return c.Client.Get(ctx, key, obj, opts...)
}

func (c mysqlReadTrace) List(context.Context, client.ObjectList, ...client.ListOption) error {
	c.t.Fatal("active MySQL scanned the API server")
	return nil
}

func TestMySQLActiveReconcile(t *testing.T) {
	ctx := t.Context()
	c, w := mysqlFixture(t)
	w.Spec.Global.ImageRegistry = "images.local"
	w.Spec.Global.ImagePullSecrets = []corev1.LocalObjectReference{{Name: "regcred"}}
	require.NoError(t, c.Update(ctx, w))
	m := &manifest.Manifest{Mysql: map[string]manifest.InfraConfig{"default": {Images: map[string]manifest.ImageRef{"mysql": {Repository: "moco/mysql", Tag: "8.4"}}}}}
	require.NoError(t, reconcileInstances(ctx, c, w, m))
	db := registeredMySQL(t, c, w)
	require.Equal(t, v2.InstanceActive, db.Spec.Phase)
	require.Equal(t, "images.local/moco/mysql:8.4", db.Spec.Images["mysql"])
	require.Equal(t, w.Spec.Global.ImagePullSecrets, db.Spec.ImagePullSecrets)
	require.Empty(t, db.Annotations[trackingID])
	require.False(t, db.Status.Adopted)
	_, err := ReconcileMySQL(ctx, c, db, nil)
	require.NoError(t, err)
	cluster := &mocoapi.MySQLCluster{}
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(db), cluster))
	require.True(t, metav1.IsControlledBy(cluster, db))
	cluster.Status.Conditions = []metav1.Condition{{Type: "Healthy", Status: metav1.ConditionTrue, Reason: "Ready", LastTransitionTime: metav1.Now()}}
	require.NoError(t, c.Update(ctx, cluster))
	credentials := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: cluster.UserSecretName(), Namespace: db.Namespace}, Data: map[string][]byte{"WRITABLE_PASSWORD": []byte("test")}}
	require.NoError(t, c.Create(ctx, credentials))
	_, err = ReconcileMySQL(ctx, c, db, nil)
	require.NoError(t, err)
	require.True(t, db.Status.Ready)
	// The Secret survived its create, but the status write recording its UID was lost.
	pwID := "Secret/db-db-password"
	pwUID := db.Status.Resources[pwID]
	require.NotEmpty(t, pwUID)
	delete(db.Status.Resources, pwID)
	require.NoError(t, c.Status().Update(ctx, db))
	trace := mysqlReadTrace{Client: c, t: t, reads: map[string]int{}}
	_, err = ReconcileMySQL(ctx, trace, db, nil)
	require.NoError(t, err)
	require.True(t, db.Status.Ready)
	require.Equal(t, pwUID, db.Status.Resources[pwID])
	require.Equal(t, 1, trace.reads["db-db-password"])
	require.Equal(t, 1, trace.reads["db-mycnf"])
	require.Equal(t, 1, trace.reads["db-connection"])
	require.False(t, db.Status.Adopted)
	cm := &corev1.ConfigMap{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: db.Namespace, Name: "db-mycnf"}, cm))
	cm.OwnerReferences = nil
	require.NoError(t, c.Update(ctx, cm))
	_, err = ReconcileMySQL(ctx, trace, db, nil)
	require.NoError(t, err)
	require.False(t, db.Status.Ready)
	require.Nil(t, db.Status.ConnectionSecretRef)
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(cm), cm))
	require.Empty(t, cm.OwnerReferences)
}

func TestMySQLOrphanAndRelease(t *testing.T) {
	for _, policy := range []v2.OnDeletePolicy{v2.DetachOnDelete, v2.PurgeOnDelete} {
		t.Run(string(policy), func(t *testing.T) {
			ctx := t.Context()
			c, w := mysqlFixture(t)
			w.Spec.RetentionPolicy.OnDelete = policy
			require.NoError(t, c.Update(ctx, w))
			require.NoError(t, reconcileInstances(ctx, c, w, nil))
			db := registeredMySQL(t, c, w)
			bad := db.DeepCopy()
			bad.Spec.Phase = v2.InstancePurge
			_, err := ReconcileMySQL(ctx, c, bad, nil)
			require.ErrorContains(t, err, "unverified")
			require.NoError(t, c.Delete(ctx, w))
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(w), w))
			db = registeredMySQL(t, c, w)
			db.OwnerReferences = nil
			require.NoError(t, c.Update(ctx, db))
			done, err := releaseInstances(ctx, c, w)
			require.NoError(t, err)
			require.False(t, done)
			db = registeredMySQL(t, c, w)
			_, err = ReconcileMySQL(ctx, c, db, nil)
			require.NoError(t, err)
			require.Equal(t, policy, db.Status.Released)
			done, err = releaseInstances(ctx, c, w)
			require.NoError(t, err)
			if policy == v2.DetachOnDelete {
				require.True(t, done)
				require.Equal(t, db.UID, registeredMySQL(t, c, w).UID)
			} else {
				require.False(t, done)
				require.True(t, w.Status.MySQLStatus["default"].Purged)
				require.Equal(t, db.UID, registeredMySQL(t, c, w).UID)
				_, err = releaseInstances(ctx, c, w)
				require.NoError(t, err)
				require.True(t, apierrors.IsNotFound(c.Get(ctx, client.ObjectKeyFromObject(db), db)))
			}
		})
	}
}

func TestMySQLBindingRejectsReplacements(t *testing.T) {
	ctx := t.Context()
	c, w := mysqlFixture(t)
	require.NoError(t, reconcileInstances(ctx, c, w, &manifest.Manifest{}))
	db := registeredMySQL(t, c, w)
	for name, change := range map[string]func(*v2.MySQLInstance){
		"child UID":  func(x *v2.MySQLInstance) { x.UID = "replacement" },
		"parent UID": func(x *v2.MySQLInstance) { x.OwnerReferences[0].UID = "other" },
		"owner kind": func(x *v2.MySQLInstance) { x.OwnerReferences[0].Kind = "Other" },
		"multiple owners": func(x *v2.MySQLInstance) {
			x.OwnerReferences = append(x.OwnerReferences, metav1.OwnerReference{UID: "extra"})
		},
		"unlinked active": func(x *v2.MySQLInstance) { x.OwnerReferences = nil },
		"managed address": func(x *v2.MySQLInstance) { x.Spec.Managed.Name = "foreign" },
	} {
		t.Run(name, func(t *testing.T) {
			bad := db.DeepCopy()
			change(bad)
			_, err := ReconcileMySQL(ctx, c, bad, nil)
			require.ErrorContains(t, err, "invalid MySQL binding")
		})
	}
	require.True(t, apierrors.IsNotFound(c.Get(ctx, client.ObjectKeyFromObject(db), &mocoapi.MySQLCluster{})))
}

func TestMySQLNamespaceOverride(t *testing.T) {
	ctx := t.Context()
	c, w := mysqlFixture(t)
	w.Spec.MySQL["default"].ManagedMysql.Namespace = "data"
	require.NoError(t, c.Update(ctx, w))
	require.NoError(t, reconcileInstances(ctx, c, w, &manifest.Manifest{}))
	db := registeredMySQL(t, c, w)
	require.Equal(t, "data", db.Namespace)
	require.Empty(t, db.OwnerReferences)
	require.Equal(t, w.Annotations[trackingID], db.Annotations[trackingID])
	conn := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: db.Namespace, Name: "db-connection"}, Data: map[string][]byte{"Host": []byte("remote")}}
	require.NoError(t, controllerutil.SetControllerReference(db, conn, c.Scheme()))
	require.NoError(t, c.Create(ctx, conn))
	db.Status.ObservedGeneration = db.Generation
	db.Status.Ready = true
	db.Status.ConnectionSecretRef = &corev1.LocalObjectReference{Name: conn.Name}
	db.Status.Resources = map[string]types.UID{"Secret/" + conn.Name: conn.UID}
	require.NoError(t, c.Status().Update(ctx, db))
	require.NoError(t, reconcileInstances(ctx, c, w, &manifest.Manifest{}))
	local := &corev1.Secret{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: w.Namespace, Name: conn.Name}, local))
	require.True(t, metav1.IsControlledBy(local, w))
	require.Equal(t, conn.Data, local.Data)
	require.True(t, w.Status.MySQLStatus["default"].Ready)
	local.OwnerReferences = nil
	require.NoError(t, c.Update(ctx, local))
	require.ErrorContains(t, reconcileInstances(ctx, c, w, &manifest.Manifest{}), "cannot overwrite")
}

func TestMySQLRetireAfterInterruptedRegistration(t *testing.T) {
	ctx := t.Context()
	c, w := mysqlFixture(t)
	require.ErrorContains(t, reconcileInstances(ctx, c.(protectedInstanceClient).Client, w, nil), "cannot confirm")
	delete(w.Spec.MySQL, "default")
	require.NoError(t, c.Update(ctx, w))
	require.NoError(t, reconcileInstances(ctx, c, w, nil))
	db := registeredMySQL(t, c, w)
	require.Equal(t, v2.InstanceRetired, db.Spec.Phase)
	require.True(t, metav1.IsControlledBy(db, w))
	require.NoError(t, CheckInstanceDeletion(ctx, c, w))
}
