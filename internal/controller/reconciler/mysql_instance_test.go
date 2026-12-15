package reconciler

import (
	"testing"

	"github.com/stretchr/testify/require"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/pkg/wandb/manifest"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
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
