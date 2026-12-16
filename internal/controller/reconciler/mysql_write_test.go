package reconciler

import (
	"testing"

	mocoapi "github.com/cybozu-go/moco/api/v1beta2"
	"github.com/stretchr/testify/require"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/infra/managed/mysql/moco"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestManagedMySQLWriteWithoutParent(t *testing.T) {
	ctx := t.Context()
	scheme := runtime.NewScheme()
	require.NoError(t, v2.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, mocoapi.AddToScheme(scheme))
	db := &v2.MySQLInstance{
		ObjectMeta: metav1.ObjectMeta{Namespace: "data", Name: "db", UID: "instance-id"},
		Spec: v2.MySQLInstanceSpec{
			InstanceInputs: v2.InstanceInputs{Installation: "team", InstallationNamespace: "ml", Images: map[string]string{"mysql": "registry.test/mysql:8.4"}},
			Managed:        &v2.ManagedMysqlSpec{Name: "db", Namespace: "data", Replicas: 1, StorageSize: "1Gi"},
		},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(db).Build()
	key := client.ObjectKey{Namespace: db.Namespace, Name: db.Name + "-db-password"}
	var original *corev1.Secret
	for range 2 {
		managedMysqlWriteState(ctx, c, db)
		pw := &corev1.Secret{}
		require.NoError(t, c.Get(ctx, key, pw))
		require.True(t, metav1.IsControlledBy(pw, db))
		require.Equal(t, moco.InstanceLabels(db), pw.Labels)
		require.NotEmpty(t, pw.Data["password"])
		require.NotEmpty(t, pw.Data["rootPassword"])
		if original != nil {
			require.Equal(t, original.Data, pw.Data)
			require.Equal(t, original.ResourceVersion, pw.ResourceVersion)
		}
		original = pw
	}
	cluster := &mocoapi.MySQLCluster{}
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(db), cluster))
	require.True(t, metav1.IsControlledBy(cluster, db))
}
