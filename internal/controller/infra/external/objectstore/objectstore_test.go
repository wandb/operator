package objectstore

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	apiv2 "github.com/wandb/operator/api/v2"
)

const sourceSecretName = "ext-objectstore"

func sel(key string) apiv2.ValueOrSecret {
	return apiv2.ValueFromSecret(sourceSecretName, key, false)
}

// writeStateFixture builds a fake client seeded with a source Secret holding
// the given keys, plus a wandb whose externalObjectStore selectors point at
// the keys named in present.
func writeStateFixture(t *testing.T, sourceData map[string]string, present map[string]bool) (*apiv2.WeightsAndBiases, *corev1.Secret, []metav1.Condition, *apiv2.ObjectStoreConnection) {
	t.Helper()
	return writeStateFixtureProvider(t, "", sourceData, present)
}

func writeStateFixtureProvider(t *testing.T, provider apiv2.ObjectStoreProvider, sourceData map[string]string, present map[string]bool) (*apiv2.WeightsAndBiases, *corev1.Secret, []metav1.Condition, *apiv2.ObjectStoreConnection) {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, apiv2.AddToScheme(scheme))

	data := map[string][]byte{}
	for k, v := range sourceData {
		data[k] = []byte(v)
	}
	source := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: sourceSecretName, Namespace: "default"},
		Data:       data,
	}

	ext := &apiv2.ObjectStoreConnection{}
	if provider != "" {
		source.Data["Provider"] = []byte(string(provider))
		ext.Provider = sel("Provider")
	}
	if present["Host"] {
		ext.Endpoint = sel("Host")
	}
	if present["Port"] {
		ext.Port = sel("Port")
	}
	if present["AccessKey"] {
		ext.AccessKey = sel("AccessKey")
	}
	if present["SecretKey"] {
		ext.SecretKey = sel("SecretKey")
	}
	if present["Bucket"] {
		ext.Bucket = sel("Bucket")
	}
	if present["Path"] {
		ext.Path = sel("Path")
	}
	if present["Region"] {
		ext.Region = sel("Region")
	}
	if present["TlsEnabled"] {
		ext.TlsEnabled = sel("TlsEnabled")
	}
	if present["ForcePathStyle"] {
		ext.ForcePathStyle = sel("ForcePathStyle")
	}

	wandb := &apiv2.WeightsAndBiases{
		TypeMeta:   metav1.TypeMeta{APIVersion: "apps.wandb.com/v2", Kind: "WeightsAndBiases"},
		ObjectMeta: metav1.ObjectMeta{Name: "wandb", Namespace: "default"},
		Spec: apiv2.WeightsAndBiasesSpec{
			ObjectStore: map[string]apiv2.ObjectStoreSpec{
				apiv2.DefaultInstanceName: {ExternalObjectStore: ext},
			},
		},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(wandb, source).Build()
	conditions, conn := WriteState(context.Background(), c, wandb, apiv2.DefaultInstanceName, ext)

	written := &corev1.Secret{}
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Name: ConnectionSecretName, Namespace: "default"}, written))
	return wandb, written, conditions, conn
}

// connectionData merges Data and StringData since WriteConnectionSecret writes
// via StringData and the fake client does not run the apiserver's
// StringData->Data normalization.
func connectionData(s *corev1.Secret) map[string]string {
	out := map[string]string{}
	for k, v := range s.Data {
		out[k] = string(v)
	}
	for k, v := range s.StringData {
		out[k] = v
	}
	return out
}

func TestWriteState_MinioNoRegion(t *testing.T) {
	_, written, conditions, conn := writeStateFixture(t,
		map[string]string{
			"Host":      "minio.local",
			"Port":      "9000",
			"AccessKey": "minio",
			"SecretKey": "minio123",
			"Bucket":    "my-bucket",
		},
		map[string]bool{"Host": true, "Port": true, "AccessKey": true, "SecretKey": true, "Bucket": true},
	)
	require.Nil(t, conditions, "expected success")
	require.NotNil(t, conn)

	data := connectionData(written)
	require.Equal(t, "s3://minio:minio123@minio.local:9000/my-bucket?forcePathStyle=true", data["url"])
	require.NotContains(t, data, "Region")
}

func TestWriteState_S3URLTLSEnabled(t *testing.T) {
	_, written, conditions, _ := writeStateFixture(t,
		map[string]string{"Host": "minio.local", "Port": "9000", "Bucket": "my-bucket", "TlsEnabled": "true"},
		map[string]bool{"Host": true, "Port": true, "Bucket": true, "TlsEnabled": true},
	)
	require.Nil(t, conditions)
	require.Equal(t, "s3://minio.local:9000/my-bucket?forcePathStyle=true&tls=true", connectionData(written)["url"])
}

func TestWriteState_S3URLExplicitFalse(t *testing.T) {
	_, written, conditions, _ := writeStateFixture(t,
		map[string]string{"Host": "minio.local", "Bucket": "my-bucket", "TlsEnabled": "false", "ForcePathStyle": "false"},
		map[string]bool{"Host": true, "Bucket": true, "TlsEnabled": true, "ForcePathStyle": true},
	)
	require.Nil(t, conditions)
	require.Equal(t, "s3://minio.local/my-bucket?forcePathStyle=false&tls=false", connectionData(written)["url"])
}

func TestWriteState_AwsIamNoHostNoKeys(t *testing.T) {
	_, written, conditions, conn := writeStateFixture(t,
		map[string]string{
			"Region": "us-east-1",
			"Bucket": "my-bucket",
		},
		map[string]bool{"Region": true, "Bucket": true},
	)
	require.Nil(t, conditions, "region-only config must not fail")
	require.NotNil(t, conn)

	data := connectionData(written)
	require.Equal(t, "s3://my-bucket", data["url"], "no host means no authority, no creds")
	require.Equal(t, "us-east-1", data["Region"])
	require.NotContains(t, data, "Host")
	require.NotContains(t, data, "AccessKey")
	require.NotContains(t, data, "SecretKey")
}

func TestWriteState_HostNoPortNoKeys(t *testing.T) {
	_, written, conditions, _ := writeStateFixture(t,
		map[string]string{
			"Host":   "minio.local",
			"Bucket": "my-bucket",
		},
		map[string]bool{"Host": true, "Bucket": true},
	)
	require.Nil(t, conditions)

	data := connectionData(written)
	require.Equal(t, "s3://minio.local/my-bucket?forcePathStyle=true", data["url"], "host without port or creds")
}

func TestWriteState_FullConfig(t *testing.T) {
	_, written, conditions, conn := writeStateFixture(t,
		map[string]string{
			"Host":      "s3.example.com",
			"Port":      "443",
			"AccessKey": "access",
			"SecretKey": "secret",
			"Bucket":    "my-bucket",
			"Region":    "us-west-2",
		},
		map[string]bool{"Host": true, "Port": true, "AccessKey": true, "SecretKey": true, "Bucket": true, "Region": true},
	)
	require.Nil(t, conditions)
	require.NotNil(t, conn)

	data := connectionData(written)
	require.Equal(t, "s3://access:secret@s3.example.com:443/my-bucket?forcePathStyle=true", data["url"])
	require.Equal(t, "us-west-2", data["Region"])

	// Optional flags: only url and Bucket are required.
	require.NotNil(t, conn.URL.SecretKeyRef())
	require.False(t, *conn.URL.SecretKeyRef().Optional)
	require.NotNil(t, conn.Bucket.SecretKeyRef())
	require.False(t, *conn.Bucket.SecretKeyRef().Optional)
	for _, s := range []apiv2.ValueOrSecret{conn.Endpoint, conn.Port, conn.AccessKey, conn.SecretKey, conn.Region} {
		ref := s.SecretKeyRef()
		require.NotNil(t, ref)
		require.NotNil(t, ref.Optional)
		require.True(t, *ref.Optional)
	}
}

// TestWriteState_LiteralValues proves the value-or-secret union: non-secret
// fields are supplied as plain literals while credentials stay in a Secret, and
// both resolve into the operator connection secret.
func TestWriteState_LiteralValues(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, apiv2.AddToScheme(scheme))

	source := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: sourceSecretName, Namespace: "default"},
		Data:       map[string][]byte{"AccessKey": []byte("access"), "SecretKey": []byte("secret")},
	}
	ext := &apiv2.ObjectStoreConnection{
		Endpoint:  apiv2.LiteralValue("s3.us-west-2.amazonaws.com"),
		Port:      apiv2.LiteralValue("443"),
		Bucket:    apiv2.LiteralValue("my-wandb-bucket"),
		Region:    apiv2.LiteralValue("us-west-2"),
		AccessKey: apiv2.ValueFromSecret(sourceSecretName, "AccessKey", false),
		SecretKey: apiv2.ValueFromSecret(sourceSecretName, "SecretKey", false),
	}
	wandb := &apiv2.WeightsAndBiases{
		ObjectMeta: metav1.ObjectMeta{Name: "wandb", Namespace: "default"},
		Spec: apiv2.WeightsAndBiasesSpec{ObjectStore: map[string]apiv2.ObjectStoreSpec{
			apiv2.DefaultInstanceName: {ExternalObjectStore: ext},
		}},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(wandb, source).Build()
	conditions, conn := WriteState(context.Background(), c, wandb, apiv2.DefaultInstanceName, ext)
	require.Nil(t, conditions)
	require.NotNil(t, conn)

	written := &corev1.Secret{}
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Name: ConnectionSecretName, Namespace: "default"}, written))
	data := connectionData(written)
	require.Equal(t, "us-west-2", data["Region"])
	require.Equal(t, "my-wandb-bucket", data["Bucket"])
	require.Equal(t, "s3://access:secret@s3.us-west-2.amazonaws.com:443/my-wandb-bucket?forcePathStyle=true", data["url"])
}

func TestWriteState_PathPrefix(t *testing.T) {
	// S3-compatible endpoint with a key prefix.
	_, written, conditions, conn := writeStateFixture(t,
		map[string]string{
			"Host":      "minio.local",
			"Port":      "9000",
			"AccessKey": "minio",
			"SecretKey": "minio123",
			"Bucket":    "my-bucket",
			"Path":      "team/prefix",
		},
		map[string]bool{"Host": true, "Port": true, "AccessKey": true, "SecretKey": true, "Bucket": true, "Path": true},
	)
	require.Nil(t, conditions)
	data := connectionData(written)
	require.Equal(t, "s3://minio:minio123@minio.local:9000/my-bucket/team/prefix?forcePathStyle=true", data["url"])
	require.Equal(t, "team/prefix", data["Path"])
	require.Equal(t, "Path", conn.Path.SecretKeyRef().Key)
	require.NotNil(t, conn.Path.SecretKeyRef().Optional)
	require.True(t, *conn.Path.SecretKeyRef().Optional)

	// Native AWS with a prefix; slashes are normalized.
	_, written, conditions, _ = writeStateFixture(t,
		map[string]string{"Bucket": "my-bucket", "Path": "/prefix/"},
		map[string]bool{"Bucket": true, "Path": true},
	)
	require.Nil(t, conditions)
	data = connectionData(written)
	require.Equal(t, "s3://my-bucket/prefix", data["url"])
	require.Equal(t, "prefix", data["Path"], "the stored key is normalized, not raw")
}

func TestWriteState_GCSPathPrefix(t *testing.T) {
	_, written, conditions, _ := writeStateFixtureProvider(t, apiv2.ObjectStoreProviderGCS,
		map[string]string{"Bucket": "my-gcs-bucket", "Path": "team/prefix"},
		map[string]bool{"Bucket": true, "Path": true},
	)
	require.Nil(t, conditions)
	require.Equal(t, "gs://my-gcs-bucket/team/prefix", connectionData(written)["url"])
}

func TestWriteState_ForcePathStyleDerived(t *testing.T) {
	// Custom endpoint → path-style.
	_, written, conditions, _ := writeStateFixture(t,
		map[string]string{"Host": "minio.local", "Bucket": "b"},
		map[string]bool{"Host": true, "Bucket": true},
	)
	require.Nil(t, conditions)
	require.Equal(t, "true", connectionData(written)["ForcePathStyle"])

	// No endpoint (native AWS) → virtual-hosted.
	_, written, conditions, _ = writeStateFixture(t,
		map[string]string{"Bucket": "b"},
		map[string]bool{"Bucket": true},
	)
	require.Nil(t, conditions)
	require.Equal(t, "false", connectionData(written)["ForcePathStyle"])

	// An explicit AWS endpoint override is still a custom endpoint → path-style.
	_, written, conditions, _ = writeStateFixture(t,
		map[string]string{"Host": "s3.us-east-1.amazonaws.com", "Bucket": "b"},
		map[string]bool{"Host": true, "Bucket": true},
	)
	require.Nil(t, conditions)
	require.Equal(t, "true", connectionData(written)["ForcePathStyle"])

	// CoreWeave object storage is virtual-hosted.
	_, written, conditions, _ = writeStateFixture(t,
		map[string]string{"Host": "cwobject.com", "Bucket": "b"},
		map[string]bool{"Host": true, "Bucket": true},
	)
	require.Nil(t, conditions)
	require.Equal(t, "false", connectionData(written)["ForcePathStyle"])
}

func TestWriteState_ForcePathStyleExplicitWins(t *testing.T) {
	_, written, conditions, _ := writeStateFixture(t,
		map[string]string{"Host": "minio.local", "Bucket": "b", "ForcePathStyle": "false"},
		map[string]bool{"Host": true, "Bucket": true, "ForcePathStyle": true},
	)
	require.Nil(t, conditions)
	require.Equal(t, "false", connectionData(written)["ForcePathStyle"], "explicit CR value must not be overridden by derivation")
}

func TestWriteState_GCSWorkloadIdentity(t *testing.T) {
	_, written, conditions, conn := writeStateFixtureProvider(t, apiv2.ObjectStoreProviderGCS,
		map[string]string{"Bucket": "my-gcs-bucket"},
		map[string]bool{"Bucket": true},
	)
	require.Nil(t, conditions)
	require.NotNil(t, conn)
	require.Equal(t, ConnectionSecretName, conn.Provider.SecretKeyRef().Name)
	require.Equal(t, "Provider", conn.Provider.SecretKeyRef().Key)

	data := connectionData(written)
	require.Equal(t, "gs://my-gcs-bucket", data["url"], "workload identity carries no credentials")
	require.Equal(t, "gcs", data["Provider"])
	require.NotContains(t, data, "ForcePathStyle", "path-style is an S3-only concept")
}

func TestWriteState_GCSWithPrefixAndKey(t *testing.T) {
	_, written, conditions, _ := writeStateFixtureProvider(t, apiv2.ObjectStoreProviderGCS,
		map[string]string{
			"Bucket":    "my-gcs-bucket/sub/prefix",
			"AccessKey": "sa@project.iam.gserviceaccount.com",
			"SecretKey": "pemkey",
		},
		map[string]bool{"Bucket": true, "AccessKey": true, "SecretKey": true},
	)
	require.Nil(t, conditions)

	data := connectionData(written)
	require.Equal(t, "gs://sa%40project.iam.gserviceaccount.com:pemkey@my-gcs-bucket/sub/prefix", data["url"])
}

func TestWriteState_AzureWithKey(t *testing.T) {
	_, written, conditions, conn := writeStateFixtureProvider(t, apiv2.ObjectStoreProviderAzure,
		map[string]string{
			"AccessKey": "mystorageaccount",
			"SecretKey": "accountkey==",
			"Bucket":    "mycontainer",
		},
		map[string]bool{"AccessKey": true, "SecretKey": true, "Bucket": true},
	)
	require.Nil(t, conditions)
	require.NotNil(t, conn)
	require.Equal(t, ConnectionSecretName, conn.Provider.SecretKeyRef().Name)
	require.Equal(t, "Provider", conn.Provider.SecretKeyRef().Key)

	data := connectionData(written)
	require.Equal(t, "az://:accountkey==@mystorageaccount/mycontainer", data["url"])
	require.Equal(t, "azure", data["Provider"])
}

func TestWriteState_AzureAmbientIdentityWithPrefix(t *testing.T) {
	_, written, conditions, _ := writeStateFixtureProvider(t, apiv2.ObjectStoreProviderAzure,
		map[string]string{
			"AccessKey": "mystorageaccount",
			"Bucket":    "mycontainer/team/prefix",
		},
		map[string]bool{"AccessKey": true, "Bucket": true},
	)
	require.Nil(t, conditions)

	data := connectionData(written)
	require.Equal(t, "az://mystorageaccount/mycontainer/team/prefix", data["url"], "no key means ambient identity / AZURE_STORAGE_KEY")
}
