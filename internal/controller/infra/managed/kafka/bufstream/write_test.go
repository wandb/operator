package bufstream

import (
	"testing"

	"github.com/stretchr/testify/require"
	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestWriteInstance(t *testing.T) {
	setOpenShiftMode(t, true)
	ctx := t.Context()
	instance := testInstance()
	instance.Spec.InstallationNamespace = "another-namespace"
	scheme := testScheme(t)
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, rbacv1.AddToScheme(scheme))
	c := fake.NewClientBuilder().WithScheme(scheme).Build()
	n := CreateNsNameBuilder(client.ObjectKeyFromObject(instance))
	s := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "store-connection", Namespace: instance.Namespace, ResourceVersion: "123"},
		Data:       map[string][]byte{"Bucket": []byte("files"), "Host": []byte("store.local"), "AccessKey": []byte("access"), "SecretKey": []byte("initial")},
	}
	sync := func() {
		t.Helper()
		cond := WriteInstance(ctx, c, instance, s)
		require.False(t, meta.IsStatusConditionFalse(cond, common.ReconciledType))
		_, conn := ReadState(ctx, c, instance)
		require.NotNil(t, conn)
	}
	sync()
	for key, obj := range map[client.ObjectKey]client.Object{
		n.CredentialsNsName():    &corev1.Secret{},
		n.ConnectionNsName():     &corev1.Secret{},
		n.ConfigMapNsName():      &corev1.ConfigMap{},
		n.SccRoleBindingNsName(): &rbacv1.RoleBinding{},
		n.ServiceAccountNsName(): &corev1.ServiceAccount{},
		n.EtcdNsName():           &apiv2.Application{},
	} {
		require.NoError(t, c.Get(ctx, key, obj))
		require.True(t, metav1.IsControlledBy(obj, instance), "%T %s", obj, key)
	}

	app := &apiv2.Application{}
	etcd := &apiv2.Application{}
	require.NoError(t, c.Get(ctx, n.BufstreamNsName(), app))
	require.True(t, metav1.IsControlledBy(app, instance))
	require.Equal(t, instance.Spec.InstallationNamespace, app.Labels[common.WandbNamespaceLabel])
	require.NoError(t, c.Get(ctx, n.EtcdNsName(), etcd))
	etcdVersion := etcd.ResourceVersion
	brokerVersion := app.ResourceVersion

	sync()
	require.NoError(t, c.Get(ctx, n.BufstreamNsName(), app))
	require.Equal(t, brokerVersion, app.ResourceVersion)
	s.ResourceVersion = "124"
	s.Data["SecretKey"] = []byte("rotated")
	sync()
	creds := &corev1.Secret{}
	require.NoError(t, c.Get(ctx, n.CredentialsNsName(), creds))
	require.Equal(t, "rotated", creds.StringData[EnvStorageSecretAccessKey])
	require.NoError(t, c.Get(ctx, n.BufstreamNsName(), app))
	require.NotEqual(t, brokerVersion, app.ResourceVersion)
	require.Equal(t, s.ResourceVersion, app.Spec.PodTemplate.Annotations["apps.wandb.com/object-store-version"])
	require.NoError(t, c.Get(ctx, n.EtcdNsName(), etcd))
	require.Equal(t, etcdVersion, etcd.ResourceVersion)

	delete(s.Data, "SecretKey")
	require.True(t, meta.IsStatusConditionFalse(WriteInstance(ctx, c, instance, s), common.ReconciledType))
	require.NoError(t, c.Get(ctx, n.CredentialsNsName(), creds))
	require.Equal(t, "rotated", creds.StringData[EnvStorageSecretAccessKey])
}
