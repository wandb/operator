/*
Copyright 2025.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package reconciler

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apiErrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	apiv1 "github.com/wandb/operator/api/v1"
	apiv2 "github.com/wandb/operator/api/v2"
)

func newMigrationFixture(
	t *testing.T,
	annotations map[string]string,
	mutate func(*apiv2.WeightsAndBiases),
	seed ...ctrlClient.Object,
) (ctrlClient.Client, *apiv2.WeightsAndBiases) {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, apiv2.AddToScheme(scheme))

	wandb := &apiv2.WeightsAndBiases{
		TypeMeta: metav1.TypeMeta{APIVersion: "apps.wandb.com/v2", Kind: "WeightsAndBiases"},
		ObjectMeta: metav1.ObjectMeta{
			Name:        "wandb",
			Namespace:   "default",
			Annotations: annotations,
		},
	}
	if mutate != nil {
		mutate(wandb)
	}
	objects := append([]ctrlClient.Object{wandb}, seed...)
	client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
	return client, wandb
}

func getConvertedSecret(t *testing.T, c ctrlClient.Client) (*corev1.Secret, error) {
	t.Helper()
	var secret corev1.Secret
	err := c.Get(context.Background(), types.NamespacedName{Name: "wandb-mysql-converted", Namespace: "default"}, &secret)
	return &secret, err
}

func getRedisConvertedSecret(t *testing.T, c ctrlClient.Client) (*corev1.Secret, error) {
	t.Helper()
	var secret corev1.Secret
	err := c.Get(context.Background(), types.NamespacedName{Name: "wandb-redis-converted", Namespace: "default"}, &secret)
	return &secret, err
}

func getBucketConvertedSecret(t *testing.T, c ctrlClient.Client) (*corev1.Secret, error) {
	t.Helper()
	var secret corev1.Secret
	err := c.Get(context.Background(), types.NamespacedName{Name: "wandb-bucket-converted", Namespace: "default"}, &secret)
	return &secret, err
}

func getOIDCConvertedSecret(t *testing.T, c ctrlClient.Client) (*corev1.Secret, error) {
	t.Helper()
	var secret corev1.Secret
	err := c.Get(context.Background(), types.NamespacedName{Name: "wandb-oidc-converted", Namespace: "default"}, &secret)
	return &secret, err
}

func getClickHouseConvertedSecret(t *testing.T, c ctrlClient.Client) (*corev1.Secret, error) {
	t.Helper()
	var secret corev1.Secret
	err := c.Get(context.Background(), types.NamespacedName{Name: "wandb-clickhouse-converted", Namespace: "default"}, &secret)
	return &secret, err
}

func TestMigrateLegacyAnnotations_NoAnnotation(t *testing.T) {
	client, wandb := newMigrationFixture(t, nil, nil)
	res, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)
	require.Zero(t, res.RequeueAfter)
	require.Nil(t, wandb.Spec.MySQL[apiv2.DefaultInstanceName].ExternalMysql)

	_, err = getConvertedSecret(t, client)
	require.True(t, apiErrors.IsNotFound(err), "expected no converted Secret, got err=%v", err)
}

func TestMigrateLegacyMySQL_FullLiteralPayload(t *testing.T) {
	payload := `{"host":"mysql.example.com","port":3306,"database":"wandb_local","user":"wandb","password":"shh","caCert":"---cert---"}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.MySQLPendingAnnotation: payload,
	}, nil)

	res, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)
	require.NotZero(t, res.RequeueAfter)

	secret, err := getConvertedSecret(t, client)
	require.NoError(t, err)
	require.Equal(t, corev1.SecretTypeOpaque, secret.Type)
	require.Equal(t, []byte("mysql.example.com"), secret.Data["host"])
	require.Equal(t, []byte("3306"), secret.Data["port"])
	require.Equal(t, []byte("wandb_local"), secret.Data["database"])
	require.Equal(t, []byte("wandb"), secret.Data["username"])
	require.Equal(t, []byte("shh"), secret.Data["password"])
	require.Equal(t, []byte("---cert---"), secret.Data["sslCa"])

	var fresh apiv2.WeightsAndBiases
	require.NoError(t, client.Get(context.Background(), types.NamespacedName{Name: "wandb", Namespace: "default"}, &fresh))
	require.NotContains(t, fresh.Annotations, apiv1.MySQLPendingAnnotation)
	require.NotNil(t, fresh.Spec.MySQL[apiv2.DefaultInstanceName].ExternalMysql)
	conn := fresh.Spec.MySQL[apiv2.DefaultInstanceName].ExternalMysql
	require.Equal(t, "wandb-mysql-converted", conn.Host.SecretKeyRef().Name)
	require.Equal(t, "host", conn.Host.SecretKeyRef().Key)
	require.Equal(t, "port", conn.Port.SecretKeyRef().Key)
	require.Equal(t, "database", conn.Database.SecretKeyRef().Key)
	require.Equal(t, "username", conn.Username.SecretKeyRef().Key)
	require.Equal(t, "password", conn.Password.SecretKeyRef().Key)
	require.Equal(t, "sslCa", conn.SslCa.SecretKeyRef().Key)
	require.Nil(t, conn.Tls.SecretKeyRef())
	require.Nil(t, conn.SslCert.SecretKeyRef())
	require.Nil(t, conn.SslKey.SecretKeyRef())
	require.Nil(t, conn.URL.SecretKeyRef())
}

func TestMigrateLegacyMySQL_PartialPayload(t *testing.T) {
	payload := `{"host":"mysql.example.com","password":"shh"}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.MySQLPendingAnnotation: payload,
	}, nil)

	res, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)
	require.NotZero(t, res.RequeueAfter)

	secret, err := getConvertedSecret(t, client)
	require.NoError(t, err)
	require.Contains(t, secret.Data, "host")
	require.Contains(t, secret.Data, "password")
	require.NotContains(t, secret.Data, "port")
	require.NotContains(t, secret.Data, "database")
	require.NotContains(t, secret.Data, "username")
	require.NotContains(t, secret.Data, "sslCa")

	conn := wandb.Spec.MySQL[apiv2.DefaultInstanceName].ExternalMysql
	require.NotNil(t, conn)
	require.Equal(t, "host", conn.Host.SecretKeyRef().Key)
	require.Equal(t, "password", conn.Password.SecretKeyRef().Key)
	require.Nil(t, conn.Port.SecretKeyRef())
	require.Nil(t, conn.Database.SecretKeyRef())
	require.Nil(t, conn.Username.SecretKeyRef())
	require.Nil(t, conn.SslCa.SecretKeyRef())
}

func TestMigrateLegacyMySQL_PreSetFieldsAreRespected(t *testing.T) {
	payload := `{"host":"mysql.example.com","port":3306,"database":"wandb_local"}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.MySQLPendingAnnotation: payload,
	}, func(w *apiv2.WeightsAndBiases) {
		w.Spec.MySQL = map[string]apiv2.MySQLSpec{
			apiv2.DefaultInstanceName: {
				ExternalMysql: &apiv2.MysqlConnection{
					Host: apiv2.ValueFromSecret("preset-secret", "preset-host-key", false),
				},
			},
		}
	})

	res, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)
	require.NotZero(t, res.RequeueAfter)

	secret, err := getConvertedSecret(t, client)
	require.NoError(t, err)
	require.NotContains(t, secret.Data, "host", "host was already set by the webhook; reconciler must not overwrite")
	require.Contains(t, secret.Data, "port")
	require.Contains(t, secret.Data, "database")

	conn := wandb.Spec.MySQL[apiv2.DefaultInstanceName].ExternalMysql
	require.Equal(t, "preset-secret", conn.Host.SecretKeyRef().Name)
	require.Equal(t, "preset-host-key", conn.Host.SecretKeyRef().Key)
	require.Equal(t, "wandb-mysql-converted", conn.Port.SecretKeyRef().Name)
	require.Equal(t, "wandb-mysql-converted", conn.Database.SecretKeyRef().Name)
}

func TestMigrateLegacyMySQL_AllPreSetEmptyAnnotationPayload(t *testing.T) {
	payload := `{}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.MySQLPendingAnnotation: payload,
	}, func(w *apiv2.WeightsAndBiases) {
		w.Spec.MySQL = map[string]apiv2.MySQLSpec{
			apiv2.DefaultInstanceName: {
				ExternalMysql: &apiv2.MysqlConnection{
					Host: apiv2.ValueFromSecret("preset", "host", false),
				},
			},
		}
	})

	res, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)
	require.NotZero(t, res.RequeueAfter, "annotation removal alone still constitutes a change")

	_, err = getConvertedSecret(t, client)
	require.True(t, apiErrors.IsNotFound(err), "no literal data, so no converted Secret should be created")

	var fresh apiv2.WeightsAndBiases
	require.NoError(t, client.Get(context.Background(), types.NamespacedName{Name: "wandb", Namespace: "default"}, &fresh))
	require.NotContains(t, fresh.Annotations, apiv1.MySQLPendingAnnotation)
	require.Equal(t, "preset", fresh.Spec.MySQL[apiv2.DefaultInstanceName].ExternalMysql.Host.SecretKeyRef().Name)
}

func TestMigrateLegacyMySQL_PreExistingSecretOverwritten(t *testing.T) {
	stale := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "wandb-mysql-converted", Namespace: "default"},
		Type:       corev1.SecretTypeOpaque,
		Data: map[string][]byte{
			"host":     []byte("OLD"),
			"obsolete": []byte("OLD"),
		},
	}
	payload := `{"host":"mysql.example.com","password":"shh"}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.MySQLPendingAnnotation: payload,
	}, nil, stale)

	res, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)
	require.NotZero(t, res.RequeueAfter)

	secret, err := getConvertedSecret(t, client)
	require.NoError(t, err)
	require.Equal(t, []byte("mysql.example.com"), secret.Data["host"])
	require.NotContains(t, secret.Data, "obsolete")
}

func TestMigrateLegacyMySQL_MalformedJSON(t *testing.T) {
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.MySQLPendingAnnotation: "{not json",
	}, nil)
	_, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.Error(t, err)

	require.Contains(t, wandb.Annotations, apiv1.MySQLPendingAnnotation)
	require.Nil(t, wandb.Spec.MySQL[apiv2.DefaultInstanceName].ExternalMysql)
}

func TestMigrateLegacyMySQL_EmptyAnnotation(t *testing.T) {
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.MySQLPendingAnnotation: "",
	}, nil)
	_, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.Error(t, err)
}

func TestMigrateLegacyMySQL_PortStringified(t *testing.T) {
	payload := `{"host":"mysql.example.com","port":3307}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.MySQLPendingAnnotation: payload,
	}, nil)

	_, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)

	secret, err := getConvertedSecret(t, client)
	require.NoError(t, err)
	require.Equal(t, []byte("3307"), secret.Data["port"])
}

func TestMigrateLegacyRedis_FullLiteralPayload(t *testing.T) {
	payload := `{"host":"redis.example.com","port":6379,"password":"shh","caCert":"---cert---","tls":"true"}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.RedisPendingAnnotation: payload,
	}, nil)

	res, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)
	require.NotZero(t, res.RequeueAfter)

	secret, err := getRedisConvertedSecret(t, client)
	require.NoError(t, err)
	require.Equal(t, corev1.SecretTypeOpaque, secret.Type)
	require.Equal(t, []byte("redis.example.com"), secret.Data["host"])
	require.Equal(t, []byte("6379"), secret.Data["port"])
	require.Equal(t, []byte("shh"), secret.Data["password"])
	require.Equal(t, []byte("---cert---"), secret.Data["sslCa"])
	require.Equal(t, []byte("true"), secret.Data["tls"])

	var fresh apiv2.WeightsAndBiases
	require.NoError(t, client.Get(context.Background(), types.NamespacedName{Name: "wandb", Namespace: "default"}, &fresh))
	require.NotContains(t, fresh.Annotations, apiv1.RedisPendingAnnotation)
	conn := fresh.Spec.Redis[apiv2.DefaultInstanceName].ExternalRedis
	require.NotNil(t, conn)
	require.Equal(t, "wandb-redis-converted", conn.Host.SecretKeyRef().Name)
	require.Equal(t, "host", conn.Host.SecretKeyRef().Key)
	require.Equal(t, "port", conn.Port.SecretKeyRef().Key)
	require.Equal(t, "password", conn.Password.SecretKeyRef().Key)
	require.Equal(t, "sslCa", conn.SslCa.SecretKeyRef().Key)
	require.Equal(t, "tls", conn.Tls.SecretKeyRef().Key)
	require.Nil(t, conn.URL.SecretKeyRef())
}

func TestMigrateLegacyRedis_PreSetFieldsAreRespected(t *testing.T) {
	payload := `{"host":"redis.example.com","port":6379}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.RedisPendingAnnotation: payload,
	}, func(w *apiv2.WeightsAndBiases) {
		w.Spec.Redis = map[string]apiv2.RedisSpec{
			apiv2.DefaultInstanceName: {
				ExternalRedis: &apiv2.RedisConnection{
					Host: apiv2.ValueFromSecret("preset-secret", "preset-host-key", false),
				},
			},
		}
	})

	_, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)

	secret, err := getRedisConvertedSecret(t, client)
	require.NoError(t, err)
	require.NotContains(t, secret.Data, "host")
	require.Contains(t, secret.Data, "port")

	conn := wandb.Spec.Redis[apiv2.DefaultInstanceName].ExternalRedis
	require.Equal(t, "preset-secret", conn.Host.SecretKeyRef().Name)
	require.Equal(t, "preset-host-key", conn.Host.SecretKeyRef().Key)
	require.Equal(t, "wandb-redis-converted", conn.Port.SecretKeyRef().Name)
}

func TestMigrateLegacyRedis_MalformedJSON(t *testing.T) {
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.RedisPendingAnnotation: "{not json",
	}, nil)
	_, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.Error(t, err)

	require.Contains(t, wandb.Annotations, apiv1.RedisPendingAnnotation)
	require.Nil(t, wandb.Spec.Redis[apiv2.DefaultInstanceName].ExternalRedis)
}

func TestMigrateLegacyAnnotations_MySQLAndRedisInOneCall(t *testing.T) {
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.MySQLPendingAnnotation: `{"host":"mysql.example.com"}`,
		apiv1.RedisPendingAnnotation: `{"host":"redis.example.com"}`,
	}, nil)

	res, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)
	require.NotZero(t, res.RequeueAfter)

	var fresh apiv2.WeightsAndBiases
	require.NoError(t, client.Get(context.Background(), types.NamespacedName{Name: "wandb", Namespace: "default"}, &fresh))
	require.NotContains(t, fresh.Annotations, apiv1.MySQLPendingAnnotation)
	require.NotContains(t, fresh.Annotations, apiv1.RedisPendingAnnotation)
	require.NotNil(t, fresh.Spec.MySQL[apiv2.DefaultInstanceName].ExternalMysql)
	require.NotNil(t, fresh.Spec.Redis[apiv2.DefaultInstanceName].ExternalRedis)

	mysqlSecret, err := getConvertedSecret(t, client)
	require.NoError(t, err)
	require.Equal(t, []byte("mysql.example.com"), mysqlSecret.Data["host"])

	redisSecret, err := getRedisConvertedSecret(t, client)
	require.NoError(t, err)
	require.Equal(t, []byte("redis.example.com"), redisSecret.Data["host"])
}

func TestMigrateLegacyMySQL_PortStringValueAccepted(t *testing.T) {
	payload := `{"host":"mysql.example.com","port":"3308"}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.MySQLPendingAnnotation: payload,
	}, nil)

	_, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)

	secret, err := getConvertedSecret(t, client)
	require.NoError(t, err)
	require.Equal(t, []byte("3308"), secret.Data["port"])
}

func TestMigrateLegacyBucket_BareBucketName(t *testing.T) {
	payload := `{"name":"my-bucket","region":"us-east-1","accessKey":"AKIA","secretKey":"shh"}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.BucketPendingAnnotation: payload,
	}, nil)

	res, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)
	require.NotZero(t, res.RequeueAfter)

	secret, err := getBucketConvertedSecret(t, client)
	require.NoError(t, err)
	require.Equal(t, []byte("my-bucket"), secret.Data["bucket"])
	require.Equal(t, []byte("us-east-1"), secret.Data["region"])
	require.Equal(t, []byte("AKIA"), secret.Data["accessKey"])
	require.Equal(t, []byte("shh"), secret.Data["secretKey"])
	require.NotContains(t, secret.Data, "endpoint")
	require.NotContains(t, secret.Data, "port")
	require.Equal(t, []byte("false"), secret.Data["forcePathStyle"], "bare name means native AWS, virtual-hosted")
	require.NotContains(t, secret.Data, "tlsEnabled", "tls is meaningless without a custom endpoint")

	conn := wandb.Spec.ObjectStore[apiv2.DefaultInstanceName].ExternalObjectStore
	require.NotNil(t, conn)
	require.Equal(t, "bucket", conn.Bucket.SecretKeyRef().Key)
	require.Equal(t, "region", conn.Region.SecretKeyRef().Key)
	require.Equal(t, "accessKey", conn.AccessKey.SecretKeyRef().Key)
	require.Equal(t, "secretKey", conn.SecretKey.SecretKeyRef().Key)
	require.Nil(t, conn.Endpoint.SecretKeyRef())
	require.Nil(t, conn.Port.SecretKeyRef())
	require.Equal(t, "forcePathStyle", conn.ForcePathStyle.SecretKeyRef().Key)
}

func TestMigrateLegacyBucket_EmbeddedEndpoint(t *testing.T) {
	payload := `{"name":"minio.minio.svc:9000/wandb-bucket"}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.BucketPendingAnnotation: payload,
	}, nil)

	_, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)

	secret, err := getBucketConvertedSecret(t, client)
	require.NoError(t, err)
	require.Equal(t, []byte("minio.minio.svc"), secret.Data["endpoint"])
	require.Equal(t, []byte("9000"), secret.Data["port"])
	require.Equal(t, []byte("wandb-bucket"), secret.Data["bucket"])
	require.Equal(t, []byte("true"), secret.Data["forcePathStyle"], "custom endpoint requires path-style")
	require.Equal(t, []byte("false"), secret.Data["tlsEnabled"], "gorilla defaulted custom endpoints to http")

	conn := wandb.Spec.ObjectStore[apiv2.DefaultInstanceName].ExternalObjectStore
	require.Equal(t, "endpoint", conn.Endpoint.SecretKeyRef().Key)
	require.Equal(t, "port", conn.Port.SecretKeyRef().Key)
	require.Equal(t, "bucket", conn.Bucket.SecretKeyRef().Key)
	require.Equal(t, "forcePathStyle", conn.ForcePathStyle.SecretKeyRef().Key)
	require.Equal(t, "tlsEnabled", conn.TlsEnabled.SecretKeyRef().Key)
}

func TestMigrateLegacyBucket_HostPortEndpointWithBucketInPath(t *testing.T) {
	payload := `{
  "provider": "s3",
  "name": "minio.minio.svc.cluster.local:9000",
  "path": "lsahu-minio-bucket",
  "region": "us-east-1"
}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.BucketPendingAnnotation: payload,
	}, func(w *apiv2.WeightsAndBiases) {
		w.Spec.ObjectStore = map[string]apiv2.ObjectStoreSpec{
			apiv2.DefaultInstanceName: {
				ExternalObjectStore: &apiv2.ObjectStoreConnection{
					AccessKey: apiv2.ValueFromSecret("wandb-minio", "ACCESS_KEY", false),
					SecretKey: apiv2.ValueFromSecret("wandb-minio", "SECRET_KEY", false),
				},
			},
		}
	})

	res, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)
	require.NotZero(t, res.RequeueAfter)

	secret, err := getBucketConvertedSecret(t, client)
	require.NoError(t, err)
	require.Equal(t, []byte("minio.minio.svc.cluster.local"), secret.Data["endpoint"])
	require.Equal(t, []byte("9000"), secret.Data["port"])
	require.Equal(t, []byte("lsahu-minio-bucket"), secret.Data["bucket"])
	require.Equal(t, []byte("us-east-1"), secret.Data["region"])
	require.Equal(t, []byte("true"), secret.Data["forcePathStyle"])
	require.Equal(t, []byte("false"), secret.Data["tlsEnabled"])
	require.NotContains(t, secret.Data, "path")
	require.NotContains(t, secret.Data, "accessKey")
	require.NotContains(t, secret.Data, "secretKey")

	var fresh apiv2.WeightsAndBiases
	require.NoError(t, client.Get(context.Background(), types.NamespacedName{Name: "wandb", Namespace: "default"}, &fresh))
	require.NotContains(t, fresh.Annotations, apiv1.BucketPendingAnnotation)

	conn := fresh.Spec.ObjectStore[apiv2.DefaultInstanceName].ExternalObjectStore
	require.Equal(t, apiv2.ValueFromSecret("wandb-bucket-converted", "endpoint", false), conn.Endpoint)
	require.Equal(t, apiv2.ValueFromSecret("wandb-bucket-converted", "port", false), conn.Port)
	require.Equal(t, apiv2.ValueFromSecret("wandb-bucket-converted", "bucket", false), conn.Bucket)
	require.Equal(t, apiv2.ValueFromSecret("wandb-bucket-converted", "region", false), conn.Region)
	require.Equal(t, apiv2.ValueFromSecret("wandb-bucket-converted", "forcePathStyle", false), conn.ForcePathStyle)
	require.Equal(t, apiv2.ValueFromSecret("wandb-bucket-converted", "tlsEnabled", false), conn.TlsEnabled)
	require.Nil(t, conn.Path.SecretKeyRef())
	require.Equal(t, apiv2.ValueFromSecret("wandb-minio", "ACCESS_KEY", false), conn.AccessKey)
	require.Equal(t, apiv2.ValueFromSecret("wandb-minio", "SECRET_KEY", false), conn.SecretKey)
}

func TestMigrateLegacyBucket_HostPortEndpointWithBucketAndPrefixInPath(t *testing.T) {
	payload := `{
  "provider": "s3",
  "name": "minio.minio.svc.cluster.local:9000",
  "path": "/lsahu-minio-bucket/team/project/",
  "region": "us-east-1"
}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.BucketPendingAnnotation: payload,
	}, nil)

	_, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)

	secret, err := getBucketConvertedSecret(t, client)
	require.NoError(t, err)
	require.Equal(t, []byte("minio.minio.svc.cluster.local"), secret.Data["endpoint"])
	require.Equal(t, []byte("9000"), secret.Data["port"])
	require.Equal(t, []byte("lsahu-minio-bucket"), secret.Data["bucket"])
	require.Equal(t, []byte("team/project"), secret.Data["path"])

	conn := wandb.Spec.ObjectStore[apiv2.DefaultInstanceName].ExternalObjectStore
	require.Equal(t, "bucket", conn.Bucket.SecretKeyRef().Key)
	require.Equal(t, "path", conn.Path.SecretKeyRef().Key)
}

func TestMigrateLegacyBucket_AWSBucketWithPathIsNotEndpoint(t *testing.T) {
	payload := `{"provider":"s3","name":"my-aws-bucket","path":"prefix","region":"us-east-1"}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.BucketPendingAnnotation: payload,
	}, nil)

	_, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)

	secret, err := getBucketConvertedSecret(t, client)
	require.NoError(t, err)
	require.Equal(t, []byte("my-aws-bucket"), secret.Data["bucket"])
	require.Equal(t, []byte("prefix"), secret.Data["path"])
	require.NotContains(t, secret.Data, "endpoint")
	require.NotContains(t, secret.Data, "port")
	require.Equal(t, []byte("false"), secret.Data["forcePathStyle"])
	require.NotContains(t, secret.Data, "tlsEnabled")
}

func TestMigrateLegacyBucket_HostPortEndpointNoProvider(t *testing.T) {
	payload := `{"name":"minio.minio.svc:9000","path":"wandb-bucket","region":"us-east-1"}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.BucketPendingAnnotation: payload,
	}, nil)

	_, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)

	secret, err := getBucketConvertedSecret(t, client)
	require.NoError(t, err)
	require.Equal(t, []byte("minio.minio.svc"), secret.Data["endpoint"], "host:port name is an endpoint even without a provider")
	require.Equal(t, []byte("9000"), secret.Data["port"])
	require.Equal(t, []byte("wandb-bucket"), secret.Data["bucket"])
	require.Equal(t, []byte("true"), secret.Data["forcePathStyle"])
	require.Equal(t, []byte("false"), secret.Data["tlsEnabled"])
	require.NotContains(t, secret.Data, "path")
}

func TestMigrateLegacyBucket_HostPortEndpointQueryInPath(t *testing.T) {
	payload := `{"provider":"s3","name":"minio.example.com:9000","path":"wandb-bucket/team?tls=true"}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.BucketPendingAnnotation: payload,
	}, nil)

	_, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)

	secret, err := getBucketConvertedSecret(t, client)
	require.NoError(t, err)
	require.Equal(t, []byte("minio.example.com"), secret.Data["endpoint"])
	require.Equal(t, []byte("9000"), secret.Data["port"])
	require.Equal(t, []byte("wandb-bucket"), secret.Data["bucket"])
	require.Equal(t, []byte("team"), secret.Data["path"], "query is stripped, the prefix survives")
	require.Equal(t, []byte("true"), secret.Data["tlsEnabled"], "?tls= on the path still wins")
}

func TestMigrateLegacyBucket_HostPortEndpointIPv6(t *testing.T) {
	payload := `{"provider":"s3","name":"[fd00::1]:9000","path":"wandb-bucket"}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.BucketPendingAnnotation: payload,
	}, nil)

	_, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)

	secret, err := getBucketConvertedSecret(t, client)
	require.NoError(t, err)
	require.Equal(t, []byte("fd00::1"), secret.Data["endpoint"])
	require.Equal(t, []byte("9000"), secret.Data["port"])
	require.Equal(t, []byte("wandb-bucket"), secret.Data["bucket"])
}

func TestMigrateLegacyBucket_QueryParamOverrides(t *testing.T) {
	payload := `{"provider":"s3","name":"minio.example.com:9000/wandb","region":"us-east-1","path":"prefix?tls=true&forcePathStyle=false&region=eu-west-1"}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.BucketPendingAnnotation: payload,
	}, nil)

	_, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)

	secret, err := getBucketConvertedSecret(t, client)
	require.NoError(t, err)
	require.Equal(t, []byte("minio.example.com"), secret.Data["endpoint"])
	require.Equal(t, []byte("wandb"), secret.Data["bucket"])
	require.Equal(t, []byte("false"), secret.Data["forcePathStyle"], "explicit ?forcePathStyle= wins over the endpoint rule")
	require.Equal(t, []byte("true"), secret.Data["tlsEnabled"], "explicit ?tls= wins over the http default")
	require.Equal(t, []byte("eu-west-1"), secret.Data["region"], "?region= beats the region field, matching gorilla")
	require.Equal(t, []byte("prefix"), secret.Data["path"], "the prefix survives with its query stripped")
}

func TestMigrateLegacyBucket_PathPrefix(t *testing.T) {
	payload := `{"name":"minio.example.com:9000/wandb","path":"wandb-files/"}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.BucketPendingAnnotation: payload,
	}, nil)

	_, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)

	secret, err := getBucketConvertedSecret(t, client)
	require.NoError(t, err)
	require.Equal(t, []byte("wandb-files"), secret.Data["path"])

	conn := wandb.Spec.ObjectStore[apiv2.DefaultInstanceName].ExternalObjectStore
	require.Equal(t, "path", conn.Path.SecretKeyRef().Key)
}

func TestMigrateLegacyBucket_QueryOnlyPath(t *testing.T) {
	payload := `{"name":"my-bucket","path":"?forcePathStyle=true"}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.BucketPendingAnnotation: payload,
	}, nil)

	_, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)

	secret, err := getBucketConvertedSecret(t, client)
	require.NoError(t, err)
	require.NotContains(t, secret.Data, "path", "a query-only path carries no prefix")
	require.Equal(t, []byte("true"), secret.Data["forcePathStyle"], "explicit override applies even without an endpoint")
}

func TestMigrateLegacyBucket_QueryInName(t *testing.T) {
	payload := `{"name":"minio.example.com/wandb?tls=true"}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.BucketPendingAnnotation: payload,
	}, nil)

	_, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)

	secret, err := getBucketConvertedSecret(t, client)
	require.NoError(t, err)
	require.Equal(t, []byte("wandb"), secret.Data["bucket"], "query must be stripped from the bucket name")
	require.Equal(t, []byte("true"), secret.Data["forcePathStyle"])
	require.Equal(t, []byte("true"), secret.Data["tlsEnabled"])
}

func TestMigrateLegacyBucket_AwsEndpointInName(t *testing.T) {
	payload := `{"name":"s3.us-east-1.amazonaws.com/my-bucket"}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.BucketPendingAnnotation: payload,
	}, nil)

	_, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)

	secret, err := getBucketConvertedSecret(t, client)
	require.NoError(t, err)
	require.Equal(t, []byte("s3.us-east-1.amazonaws.com"), secret.Data["endpoint"])
	require.Equal(t, []byte("true"), secret.Data["forcePathStyle"],
		"a host in bucket.name is always an endpoint (prefixes belong in bucket.path) and gets path-style")
}

func TestMigrateLegacyBucket_CoreWeaveProvider(t *testing.T) {
	payload := `{"provider":"cw","name":"cwobject.com/my-bucket"}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.BucketPendingAnnotation: payload,
	}, nil)

	_, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)

	secret, err := getBucketConvertedSecret(t, client)
	require.NoError(t, err)
	require.Equal(t, []byte("false"), secret.Data["forcePathStyle"], "CoreWeave object storage is virtual-hosted")
	require.Equal(t, []byte("true"), secret.Data["tlsEnabled"], "CoreWeave object storage is https")
}

func TestMigrateLegacyBucket_NonS3ProviderSkipsAddressing(t *testing.T) {
	payload := `{"provider":"gcs","name":"my-gcs-bucket"}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.BucketPendingAnnotation: payload,
	}, nil)

	_, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)

	secret, err := getBucketConvertedSecret(t, client)
	require.NoError(t, err)
	require.NotContains(t, secret.Data, "forcePathStyle")
	require.NotContains(t, secret.Data, "tlsEnabled")
	conn := wandb.Spec.ObjectStore[apiv2.DefaultInstanceName].ExternalObjectStore
	require.Equal(t, string(apiv2.ObjectStoreProviderGCS), conn.Provider.Value)
	require.Nil(t, conn.Provider.SecretKeyRef())
}

func TestMigrateLegacyBucket_AzureProviderWrittenToCR(t *testing.T) {
	payload := `{"provider":"az","name":"my-azure-container"}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.BucketPendingAnnotation: payload,
	}, nil)

	_, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)

	secret, err := getBucketConvertedSecret(t, client)
	require.NoError(t, err)
	require.NotContains(t, secret.Data, "provider")
	conn := wandb.Spec.ObjectStore[apiv2.DefaultInstanceName].ExternalObjectStore
	require.Equal(t, string(apiv2.ObjectStoreProviderAzure), conn.Provider.Value)
}

func TestMigrateLegacyBucket_PreSetProviderRespected(t *testing.T) {
	payload := `{"provider":"gcs","name":"legacy-bucket"}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.BucketPendingAnnotation: payload,
	}, func(w *apiv2.WeightsAndBiases) {
		w.Spec.ObjectStore = map[string]apiv2.ObjectStoreSpec{
			apiv2.DefaultInstanceName: {
				ExternalObjectStore: &apiv2.ObjectStoreConnection{
					Provider: apiv2.LiteralValue(string(apiv2.ObjectStoreProviderAzure)),
				},
			},
		}
	})

	_, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)
	conn := wandb.Spec.ObjectStore[apiv2.DefaultInstanceName].ExternalObjectStore
	require.Equal(t, string(apiv2.ObjectStoreProviderAzure), conn.Provider.Value)
}

func TestMigrateLegacyBucket_PreSetCredentialsRespected(t *testing.T) {
	payload := `{"name":"my-bucket","accessKey":"FROM_ANNOTATION","secretKey":"FROM_ANNOTATION"}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.BucketPendingAnnotation: payload,
	}, func(w *apiv2.WeightsAndBiases) {
		w.Spec.ObjectStore = map[string]apiv2.ObjectStoreSpec{
			apiv2.DefaultInstanceName: {
				ExternalObjectStore: &apiv2.ObjectStoreConnection{
					AccessKey: apiv2.ValueFromSecret("preset", "ACCESS_KEY", false),
					SecretKey: apiv2.ValueFromSecret("preset", "SECRET_KEY", false),
				},
			},
		}
	})

	_, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)

	secret, err := getBucketConvertedSecret(t, client)
	require.NoError(t, err)
	require.NotContains(t, secret.Data, "accessKey", "webhook-set AccessKey must not be overwritten")
	require.NotContains(t, secret.Data, "secretKey", "webhook-set SecretKey must not be overwritten")
	require.Contains(t, secret.Data, "bucket")

	conn := wandb.Spec.ObjectStore[apiv2.DefaultInstanceName].ExternalObjectStore
	require.Equal(t, "preset", conn.AccessKey.SecretKeyRef().Name)
	require.Equal(t, "preset", conn.SecretKey.SecretKeyRef().Name)
	require.Equal(t, "wandb-bucket-converted", conn.Bucket.SecretKeyRef().Name)
}

func TestMigrateLegacyBucket_UnknownFieldsIgnored(t *testing.T) {
	payload := `{"name":"my-bucket","provider":"s3","path":"sub/path","kmsKey":"arn:aws:kms:..."}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.BucketPendingAnnotation: payload,
	}, nil)

	_, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err, "unknown fields should be tolerated and dropped")

	secret, err := getBucketConvertedSecret(t, client)
	require.NoError(t, err)
	require.NotContains(t, secret.Data, "provider")
	require.Equal(t, []byte("sub/path"), secret.Data["path"])
	require.NotContains(t, secret.Data, "kmsKey")
}

func TestMigrateLegacyBucket_MalformedJSON(t *testing.T) {
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.BucketPendingAnnotation: "{not json",
	}, nil)
	_, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.Error(t, err)
	require.Contains(t, wandb.Annotations, apiv1.BucketPendingAnnotation)
	require.Nil(t, wandb.Spec.ObjectStore[apiv2.DefaultInstanceName].ExternalObjectStore)
}

func TestMigrateLegacyOIDC_AllLiterals(t *testing.T) {
	payload := `{"clientId":"abc","secret":"shh","authMethod":"client_secret_post","issuer":"https://idp.example.com"}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.OIDCPendingAnnotation: payload,
	}, nil)

	res, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)
	require.NotZero(t, res.RequeueAfter)

	secret, err := getOIDCConvertedSecret(t, client)
	require.NoError(t, err)
	require.Equal(t, []byte("abc"), secret.Data["clientId"])
	require.Equal(t, []byte("shh"), secret.Data["clientSecret"])
	require.Equal(t, []byte("client_secret_post"), secret.Data["authMethod"])
	require.Equal(t, []byte("https://idp.example.com"), secret.Data["issuerUrl"])

	oidc := wandb.Spec.Wandb.OIDC
	require.Equal(t, "wandb-oidc-converted", oidc.ClientId.SecretKeyRef().Name)
	require.Equal(t, "clientId", oidc.ClientId.SecretKeyRef().Key)
	require.Equal(t, "clientSecret", oidc.ClientSecret.SecretKeyRef().Key)
	require.Equal(t, "authMethod", oidc.AuthMethod.SecretKeyRef().Key)
	require.Equal(t, "issuerUrl", oidc.IssuerUrl.SecretKeyRef().Key)

	var fresh apiv2.WeightsAndBiases
	require.NoError(t, client.Get(context.Background(), types.NamespacedName{Name: "wandb", Namespace: "default"}, &fresh))
	require.NotContains(t, fresh.Annotations, apiv1.OIDCPendingAnnotation)
}

func TestMigrateLegacyOIDC_PreSetClientSecretRespected(t *testing.T) {
	payload := `{"clientId":"abc","secret":"shh"}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.OIDCPendingAnnotation: payload,
	}, func(w *apiv2.WeightsAndBiases) {
		w.Spec.Wandb.OIDC.ClientSecret = apiv2.ValueFromSecret("preset-oidc", "PRESET", false)
	})

	_, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)

	secret, err := getOIDCConvertedSecret(t, client)
	require.NoError(t, err)
	require.Contains(t, secret.Data, "clientId")
	require.NotContains(t, secret.Data, "clientSecret")

	oidc := wandb.Spec.Wandb.OIDC
	require.Equal(t, "preset-oidc", oidc.ClientSecret.SecretKeyRef().Name)
	require.Equal(t, "PRESET", oidc.ClientSecret.SecretKeyRef().Key)
}

func TestMigrateLegacyOIDC_MalformedJSON(t *testing.T) {
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.OIDCPendingAnnotation: "{not json",
	}, nil)
	_, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.Error(t, err)
	require.Contains(t, wandb.Annotations, apiv1.OIDCPendingAnnotation)
}

func TestMigrateLegacyClickHouse_FullLiteralPayload(t *testing.T) {
	payload := `{"host":"clickhouse.example.com","port":8123,"database":"weave","user":"weave","password":"shh"}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.ClickHousePendingAnnotation: payload,
	}, nil)

	res, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)
	require.NotZero(t, res.RequeueAfter)

	secret, err := getClickHouseConvertedSecret(t, client)
	require.NoError(t, err)
	require.Equal(t, corev1.SecretTypeOpaque, secret.Type)
	require.Equal(t, []byte("clickhouse.example.com"), secret.Data["host"])
	require.Equal(t, []byte("8123"), secret.Data["httpPort"])
	require.Equal(t, []byte("weave"), secret.Data["database"])
	require.Equal(t, []byte("weave"), secret.Data["username"])
	require.Equal(t, []byte("shh"), secret.Data["password"])

	var fresh apiv2.WeightsAndBiases
	require.NoError(t, client.Get(context.Background(), types.NamespacedName{Name: "wandb", Namespace: "default"}, &fresh))
	require.NotContains(t, fresh.Annotations, apiv1.ClickHousePendingAnnotation)
	conn := fresh.Spec.ClickHouse[apiv2.DefaultInstanceName].ExternalClickHouse
	require.NotNil(t, conn)
	require.Nil(t, fresh.Spec.ClickHouse[apiv2.DefaultInstanceName].ManagedClickHouse)
	require.Equal(t, "wandb-clickhouse-converted", conn.Host.SecretKeyRef().Name)
	require.Equal(t, "host", conn.Host.SecretKeyRef().Key)
	require.Equal(t, "httpPort", conn.HTTPPort.SecretKeyRef().Key)
	require.Equal(t, "database", conn.Database.SecretKeyRef().Key)
	require.Equal(t, "username", conn.Username.SecretKeyRef().Key)
	require.Equal(t, "password", conn.Password.SecretKeyRef().Key)
	require.Nil(t, conn.TCPPort.SecretKeyRef())
	require.Nil(t, conn.URL.SecretKeyRef())
}

// Replication travels with the connection, so the drain has to land it in the
// converted Secret alongside host and database — that Secret is what the
// applications read.
// The structured global.clickhouse.replicated flag drains into the connection
// Secret. Cluster (WF_CLICKHOUSE_REPLICATED_CLUSTER) is env-only now, mapped at
// reconcile from legacyOverrides, so it never rides the pending annotation.
func TestMigrateLegacyClickHouse_DrainsReplicatedFlag(t *testing.T) {
	payload := `{"host":"clickhouse.example.com","port":8123,"replicated":"true"}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.ClickHousePendingAnnotation: payload,
	}, nil)

	_, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)

	secret, err := getClickHouseConvertedSecret(t, client)
	require.NoError(t, err)
	require.Equal(t, []byte("true"), secret.Data["replicated"])
	require.NotContains(t, secret.Data, "replicatedCluster")

	conn := wandb.Spec.ClickHouse[apiv2.DefaultInstanceName].ExternalClickHouse
	require.NotNil(t, conn)
	require.Equal(t, "wandb-clickhouse-converted", conn.Replicated.SecretKeyRef().Name)
	require.Equal(t, "replicated", conn.Replicated.SecretKeyRef().Key)
	require.Nil(t, conn.ClusterName.SecretKeyRef(), "cluster is env-only, mapped at reconcile")
}

// A payload with no replication leaves the selectors unset, so the connection
// publishes no topology and applications keep their own default.
func TestMigrateLegacyClickHouse_LeavesTopologyUnsetWhenAbsent(t *testing.T) {
	payload := `{"host":"clickhouse.example.com","port":8123}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.ClickHousePendingAnnotation: payload,
	}, nil)

	_, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)

	secret, err := getClickHouseConvertedSecret(t, client)
	require.NoError(t, err)
	require.NotContains(t, secret.Data, "replicated")
	require.NotContains(t, secret.Data, "replicatedCluster")

	conn := wandb.Spec.ClickHouse[apiv2.DefaultInstanceName].ExternalClickHouse
	require.NotNil(t, conn)
	require.Nil(t, conn.Replicated.SecretKeyRef())
	require.Nil(t, conn.ClusterName.SecretKeyRef())
}

func TestMigrateLegacyClickHouse_PartialPayload(t *testing.T) {
	payload := `{"host":"clickhouse.example.com","password":"shh"}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.ClickHousePendingAnnotation: payload,
	}, nil)

	res, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)
	require.NotZero(t, res.RequeueAfter)

	secret, err := getClickHouseConvertedSecret(t, client)
	require.NoError(t, err)
	require.Contains(t, secret.Data, "host")
	require.Contains(t, secret.Data, "password")
	require.NotContains(t, secret.Data, "httpPort")
	require.NotContains(t, secret.Data, "database")
	require.NotContains(t, secret.Data, "username")

	conn := wandb.Spec.ClickHouse[apiv2.DefaultInstanceName].ExternalClickHouse
	require.NotNil(t, conn)
	require.Equal(t, "host", conn.Host.SecretKeyRef().Key)
	require.Equal(t, "password", conn.Password.SecretKeyRef().Key)
	require.Nil(t, conn.HTTPPort.SecretKeyRef())
	require.Nil(t, conn.Database.SecretKeyRef())
	require.Nil(t, conn.Username.SecretKeyRef())
}

// TestMigrateLegacyClickHouse_PreSetFieldsAreRespected: preset selectors are
// not overwritten by the annotation drain.
func TestMigrateLegacyClickHouse_PreSetFieldsAreRespected(t *testing.T) {
	payload := `{"host":"clickhouse.example.com","password":"shh"}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.ClickHousePendingAnnotation: payload,
	}, func(w *apiv2.WeightsAndBiases) {
		w.Spec.ClickHouse = map[string]apiv2.ClickHouseSpec{
			apiv2.DefaultInstanceName: {
				ExternalClickHouse: &apiv2.ClickHouseConnection{
					Password: apiv2.ValueFromSecret("preset-ch", "PRESET", false),
				},
			},
		}
	})

	_, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)

	secret, err := getClickHouseConvertedSecret(t, client)
	require.NoError(t, err)
	require.Contains(t, secret.Data, "host")
	require.NotContains(t, secret.Data, "password", "preset password selector must be respected")

	conn := wandb.Spec.ClickHouse[apiv2.DefaultInstanceName].ExternalClickHouse
	require.Equal(t, "preset-ch", conn.Password.SecretKeyRef().Name)
	require.Equal(t, "PRESET", conn.Password.SecretKeyRef().Key)
}

func TestMigrateLegacyClickHouse_PortStringified(t *testing.T) {
	payload := `{"port":"8123"}`
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.ClickHousePendingAnnotation: payload,
	}, nil)

	_, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.NoError(t, err)

	secret, err := getClickHouseConvertedSecret(t, client)
	require.NoError(t, err)
	require.Equal(t, []byte("8123"), secret.Data["httpPort"])
}

func TestMigrateLegacyClickHouse_MalformedJSON(t *testing.T) {
	client, wandb := newMigrationFixture(t, map[string]string{
		apiv1.ClickHousePendingAnnotation: "{not json",
	}, nil)
	_, err := migrateLegacyAnnotations(context.Background(), client, wandb)
	require.Error(t, err)
	require.Contains(t, wandb.Annotations, apiv1.ClickHousePendingAnnotation)
}
