package mysql

import (
	"context"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
	apiv2 "github.com/wandb/operator/api/v2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

const mysqlSourceSecretName = "external-mysql"

func mysqlSel(key string) apiv2.ValueOrSecret {
	return apiv2.ValueFromSecret(mysqlSourceSecretName, key, false)
}

func TestExternalMySQLConnection(t *testing.T) {
	ctx := t.Context()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, apiv2.AddToScheme(scheme))

	source := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: mysqlSourceSecretName, Namespace: "default"},
		Data: map[string][]byte{
			"Host":     []byte("mysql.example.com"),
			"Port":     []byte("3306"),
			"Database": []byte("wandb"),
			"Username": []byte("wandb"),
			"Password": []byte("secret"),
			"SslCa":    []byte("---ca---"),
			"SslCert":  []byte("---cert---"),
			"SslKey":   []byte("---key---"),
		},
	}
	db := &apiv2.MySQLInstance{
		ObjectMeta: metav1.ObjectMeta{Name: "db", UID: "db-uid", Namespace: source.Namespace},
		Spec: apiv2.MySQLInstanceSpec{
			InstanceInputs: apiv2.InstanceInputs{Key: apiv2.DefaultInstanceName},
			External:       map[string]corev1.SecretKeySelector{},
		},
	}
	input := &apiv2.MysqlConnection{
		Host:     mysqlSel("Host"),
		Port:     mysqlSel("Port"),
		Database: mysqlSel("Database"),
		Username: mysqlSel("Username"),
		Password: mysqlSel("Password"),
		SslCa:    mysqlSel("SslCa"),
		SslCert:  mysqlSel("SslCert"),
		SslKey:   mysqlSel("SslKey"),
	}
	for name, field := range Fields(input) {
		if sel := field.SecretKeyRef(); sel != nil {
			db.Spec.External[name] = *sel
		}
	}
	sourceKey := client.ObjectKeyFromObject(source)
	reads := 0
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(db, source).WithInterceptorFuncs(interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if key == sourceKey {
				reads++
			}
			return c.Get(ctx, key, obj, opts...)
		},
	}).Build()
	require.Empty(t, WriteState(ctx, cl, db))
	require.Equal(t, 1, reads)
	conditions, output := ReadState(ctx, cl, db.Namespace, db.Spec.Key, nil)
	require.Empty(t, conditions)
	require.NotNil(t, output)
	require.Equal(t, ConnectionSecretName, output.URL.SecretKeyRef().Name)
	key := types.NamespacedName{Name: ConnectionSecretName, Namespace: db.Namespace}
	written := &corev1.Secret{}
	require.NoError(t, cl.Get(ctx, key, written))
	require.Len(t, written.OwnerReferences, 1)
	require.True(t, metav1.IsControlledBy(written, db))
	data := mysqlConnectionData(written)
	parsed, err := url.Parse(data["url"])
	require.NoError(t, err)
	require.Equal(t, "mysql", parsed.Scheme)
	require.Equal(t, "mysql.example.com:3306", parsed.Host)
	require.Equal(t, "/wandb", parsed.Path)
	require.Equal(t, "custom", parsed.Query().Get("tls"))
	require.Equal(t, caCertPath, parsed.Query().Get("ssl-ca"))
	require.Equal(t, sslCertPath, parsed.Query().Get("ssl-cert"))
	require.Equal(t, sslKeyPath, parsed.Query().Get("ssl-key"))

	require.NoError(t, cl.Get(ctx, sourceKey, source))
	require.Empty(t, source.OwnerReferences)
	source.Data["Password"] = []byte("rotated")
	require.NoError(t, cl.Update(ctx, source))
	reads = 0
	require.Empty(t, WriteState(ctx, cl, db))
	require.Equal(t, 1, reads)
	require.NoError(t, cl.Get(ctx, key, written))
	require.Equal(t, "rotated", mysqlConnectionData(written)["Password"])
	require.Len(t, written.OwnerReferences, 1)
}

func mysqlConnectionData(secret *corev1.Secret) map[string]string {
	out := map[string]string{}
	for k, v := range secret.Data {
		out[k] = string(v)
	}
	for k, v := range secret.StringData {
		out[k] = v
	}
	return out
}
