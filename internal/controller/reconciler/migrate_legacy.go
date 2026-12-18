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
	"encoding/json"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"

	apiv1 "github.com/wandb/operator/api/v1"
	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/pkg/legacypending"
)

// migrateLegacyAnnotations drains `legacy.operator.wandb.com/*-pending`
// annotations into materialized Secrets and typed spec references. Returns
// a Requeue result when any change was applied.
func migrateLegacyAnnotations(
	ctx context.Context,
	c ctrlClient.Client,
	wandb *apiv2.WeightsAndBiases,
) (ctrl.Result, error) {
	mysqlChanged, err := migrateLegacyMySQL(ctx, c, wandb)
	if err != nil {
		return ctrl.Result{}, err
	}
	redisChanged, err := migrateLegacyRedis(ctx, c, wandb)
	if err != nil {
		return ctrl.Result{}, err
	}
	bucketChanged, err := migrateLegacyBucket(ctx, c, wandb)
	if err != nil {
		return ctrl.Result{}, err
	}
	oidcChanged, err := migrateLegacyOIDC(ctx, c, wandb)
	if err != nil {
		return ctrl.Result{}, err
	}
	clickHouseChanged, err := migrateLegacyClickHouse(ctx, c, wandb)
	if err != nil {
		return ctrl.Result{}, err
	}
	if !mysqlChanged && !redisChanged && !bucketChanged && !oidcChanged && !clickHouseChanged {
		return ctrl.Result{}, nil
	}

	if err := c.Update(ctx, wandb); err != nil {
		return ctrl.Result{}, fmt.Errorf("update CR after legacy migration: %w", err)
	}
	return ctrl.Result{RequeueAfter: time.Second}, nil
}

// migrateLegacyMySQL drains the mysql-pending annotation into a Secret +
// externalMysql selectors. Fields the webhook already set are preserved;
// only zero selectors are filled. Returns (changed, err).
func migrateLegacyMySQL(
	ctx context.Context,
	c ctrlClient.Client,
	wandb *apiv2.WeightsAndBiases,
) (bool, error) {
	raw, ok := wandb.Annotations[apiv1.MySQLPendingAnnotation]
	if !ok {
		return false, nil
	}

	values, err := legacypending.MySQLValues(raw)
	if err != nil {
		return false, err
	}

	secretName := fmt.Sprintf("%s-mysql-converted", wandb.Name)
	conn := wandb.Spec.MySQL[apiv2.DefaultInstanceName].ExternalMysql
	if conn == nil {
		conn = &apiv2.MysqlConnection{}
	}

	data := map[string][]byte{}
	fill := func(target *apiv2.ValueOrSecret, dataKey, value string) {
		if !target.IsZero() || value == "" {
			return
		}
		data[dataKey] = []byte(value)
		*target = apiv2.ValueFromSecret(secretName, dataKey, false)
	}

	fill(&conn.Host, "host", values["host"])
	fill(&conn.Port, "port", values["port"])
	fill(&conn.Database, "database", values["database"])
	fill(&conn.Username, "username", values["username"])
	fill(&conn.SslCa, "sslCa", values["sslCa"])
	fill(&conn.Password, "password", values["password"])

	if err := materializeConvertedSecret(ctx, c, wandb, secretName, data); err != nil {
		return false, err
	}

	setExternalInstance(&wandb.Spec.MySQL, func(s *apiv2.MySQLSpec) { s.ExternalMysql = conn })
	delete(wandb.Annotations, apiv1.MySQLPendingAnnotation)
	return true, nil
}

// migrateLegacyRedis drains the redis-pending annotation. Mirrors
// migrateLegacyMySQL — only zero externalRedis selectors are filled.
func migrateLegacyRedis(
	ctx context.Context,
	c ctrlClient.Client,
	wandb *apiv2.WeightsAndBiases,
) (bool, error) {
	raw, ok := wandb.Annotations[apiv1.RedisPendingAnnotation]
	if !ok {
		return false, nil
	}

	values, err := legacypending.RedisValues(raw)
	if err != nil {
		return false, err
	}

	secretName := fmt.Sprintf("%s-redis-converted", wandb.Name)
	conn := wandb.Spec.Redis[apiv2.DefaultInstanceName].ExternalRedis
	if conn == nil {
		conn = &apiv2.RedisConnection{}
	}

	data := map[string][]byte{}
	fill := func(target *apiv2.ValueOrSecret, dataKey, value string) {
		if !target.IsZero() || value == "" {
			return
		}
		data[dataKey] = []byte(value)
		*target = apiv2.ValueFromSecret(secretName, dataKey, false)
	}

	fill(&conn.Host, "host", values["host"])
	fill(&conn.Port, "port", values["port"])
	fill(&conn.Password, "password", values["password"])
	fill(&conn.SslCa, "sslCa", values["sslCa"])
	fill(&conn.Tls, "tls", values["tls"])

	if err := materializeConvertedSecret(ctx, c, wandb, secretName, data); err != nil {
		return false, err
	}

	setExternalInstance(&wandb.Spec.Redis, func(s *apiv2.RedisSpec) { s.ExternalRedis = conn })
	delete(wandb.Annotations, apiv1.RedisPendingAnnotation)
	return true, nil
}

// migrateLegacyClickHouse drains the clickhouse-pending annotation into a
// Secret + externalClickhouse selectors (v1 `port` fills HTTPPort).
func migrateLegacyClickHouse(
	ctx context.Context,
	c ctrlClient.Client,
	wandb *apiv2.WeightsAndBiases,
) (bool, error) {
	raw, ok := wandb.Annotations[apiv1.ClickHousePendingAnnotation]
	if !ok {
		return false, nil
	}

	values, err := legacypending.ClickHouseValues(raw)
	if err != nil {
		return false, err
	}

	secretName := clickHouseConvertedSecretName(wandb)
	conn := wandb.Spec.ClickHouse[apiv2.DefaultInstanceName].ExternalClickHouse
	if conn == nil {
		conn = &apiv2.ClickHouseConnection{}
	}

	data := map[string][]byte{}
	fill := func(target *apiv2.ValueOrSecret, dataKey, value string) {
		if !target.IsZero() || value == "" {
			return
		}
		data[dataKey] = []byte(value)
		*target = apiv2.ValueFromSecret(secretName, dataKey, false)
	}

	fill(&conn.Host, "host", values["host"])
	fill(&conn.HTTPPort, "httpPort", values["httpPort"])
	fill(&conn.Database, "database", values["database"])
	fill(&conn.Username, "username", values["username"])
	fill(&conn.Password, "password", values["password"])
	fill(&conn.Replicated, "replicated", values["replicated"])

	if err := materializeConvertedSecret(ctx, c, wandb, secretName, data); err != nil {
		return false, err
	}

	setExternalInstance(&wandb.Spec.ClickHouse, func(s *apiv2.ClickHouseSpec) { s.ExternalClickHouse = conn })
	delete(wandb.Annotations, apiv1.ClickHousePendingAnnotation)
	return true, nil
}

// migrateLegacyBucket drains the bucket-pending annotation. Webhook-set
// fields (typically AccessKey/SecretKey) are preserved.
func migrateLegacyBucket(
	ctx context.Context,
	c ctrlClient.Client,
	wandb *apiv2.WeightsAndBiases,
) (bool, error) {
	raw, ok := wandb.Annotations[apiv1.BucketPendingAnnotation]
	if !ok {
		return false, nil
	}

	values, err := legacypending.BucketValues(raw)
	if err != nil {
		return false, err
	}

	secretName := fmt.Sprintf("%s-bucket-converted", wandb.Name)
	conn := wandb.Spec.ObjectStore[apiv2.DefaultInstanceName].ExternalObjectStore
	if conn == nil {
		conn = &apiv2.ObjectStoreConnection{}
	}
	if conn.Provider.IsZero() && values["provider"] != "" {
		conn.Provider = apiv2.LiteralValue(values["provider"])
	}

	data := map[string][]byte{}
	fill := func(target *apiv2.ValueOrSecret, dataKey, value string) {
		if !target.IsZero() || value == "" {
			return
		}
		data[dataKey] = []byte(value)
		*target = apiv2.ValueFromSecret(secretName, dataKey, false)
	}

	for _, f := range []struct {
		target *apiv2.ValueOrSecret
		key    string
	}{
		{&conn.Endpoint, "endpoint"},
		{&conn.Port, "port"},
		{&conn.Bucket, "bucket"},
		{&conn.Path, "path"},
		{&conn.Region, "region"},
		{&conn.AccessKey, "accessKey"},
		{&conn.SecretKey, "secretKey"},
		{&conn.ForcePathStyle, "forcePathStyle"},
		{&conn.TlsEnabled, "tlsEnabled"},
	} {
		fill(f.target, f.key, values[f.key])
	}

	if err := materializeConvertedSecret(ctx, c, wandb, secretName, data); err != nil {
		return false, err
	}

	setExternalInstance(&wandb.Spec.ObjectStore, func(s *apiv2.ObjectStoreSpec) { s.ExternalObjectStore = conn })
	delete(wandb.Annotations, apiv1.BucketPendingAnnotation)
	return true, nil
}

// setExternalInstance applies fn to the default instance of an infra map,
// creating the map and/or default entry when absent.
func setExternalInstance[T any](m *map[string]T, fn func(*T)) {
	if *m == nil {
		*m = map[string]T{}
	}
	instance := (*m)[apiv2.DefaultInstanceName]
	fn(&instance)
	(*m)[apiv2.DefaultInstanceName] = instance
}

// legacyOIDCPayload is the literal-string subset the webhook couldn't turn
// into typed selectors.
type legacyOIDCPayload struct {
	ClientId   string `json:"clientId,omitempty"`
	Secret     string `json:"secret,omitempty"`
	AuthMethod string `json:"authMethod,omitempty"`
	Issuer     string `json:"issuer,omitempty"`
}

// migrateLegacyOIDC drains the oidc-pending annotation. Only zero
// spec.wandb.oidc selectors are filled.
func migrateLegacyOIDC(
	ctx context.Context,
	c ctrlClient.Client,
	wandb *apiv2.WeightsAndBiases,
) (bool, error) {
	raw, ok := wandb.Annotations[apiv1.OIDCPendingAnnotation]
	if !ok {
		return false, nil
	}

	var payload legacyOIDCPayload
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return false, fmt.Errorf("decode %s: %w", apiv1.OIDCPendingAnnotation, err)
	}

	secretName := fmt.Sprintf("%s-oidc-converted", wandb.Name)
	oidc := &wandb.Spec.Wandb.OIDC

	data := map[string][]byte{}
	fill := func(target *apiv2.ValueOrSecret, dataKey, value string) {
		if !target.IsZero() || value == "" {
			return
		}
		data[dataKey] = []byte(value)
		*target = apiv2.ValueFromSecret(secretName, dataKey, false)
	}

	fill(&oidc.ClientId, "clientId", payload.ClientId)
	fill(&oidc.ClientSecret, "clientSecret", payload.Secret)
	fill(&oidc.AuthMethod, "authMethod", payload.AuthMethod)
	fill(&oidc.IssuerUrl, "issuerUrl", payload.Issuer)

	if err := materializeConvertedSecret(ctx, c, wandb, secretName, data); err != nil {
		return false, err
	}

	delete(wandb.Annotations, apiv1.OIDCPendingAnnotation)
	return true, nil
}

func clickHouseConvertedSecretName(wandb *apiv2.WeightsAndBiases) string {
	return legacypending.ClickHouseConvertedSecretName(wandb.Name)
}

// upsertConvertedSecretKeys merges data into an existing (or new) opaque Secret
// without dropping keys other writers set — unlike materializeConvertedSecret,
// which replaces Data. The env mapper adds keys to the same <cr>-*-converted
// Secret migrateLegacy* already populated.
func upsertConvertedSecretKeys(
	ctx context.Context,
	c ctrlClient.Client,
	wandb *apiv2.WeightsAndBiases,
	secretName string,
	data map[string][]byte,
) error {
	if len(data) == 0 {
		return nil
	}
	secret := &corev1.Secret{
			Name:      secretName,
			Namespace: wandb.Namespace,
	}
	if _, err := ctrl.CreateOrUpdate(ctx, c, secret, func() error {
		secret.Type = corev1.SecretTypeOpaque
		if secret.Data == nil {
			secret.Data = map[string][]byte{}
		}
		for k, v := range data {
			secret.Data[k] = v
		}
		return nil
	}); err != nil {
		return fmt.Errorf("upsert %s: %w", secretName, err)
	}
	return nil
}

// materializeConvertedSecret CreateOrUpdates an opaque Secret with data,
// no-op when empty. Safe to call on partial-migration retries.
func materializeConvertedSecret(
	ctx context.Context,
	c ctrlClient.Client,
	wandb *apiv2.WeightsAndBiases,
	secretName string,
	data map[string][]byte,
) error {
	if len(data) == 0 {
		return nil
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      secretName,
			Namespace: wandb.Namespace,
		},
	}
	if _, err := ctrl.CreateOrUpdate(ctx, c, secret, func() error {
		secret.Type = corev1.SecretTypeOpaque
		secret.Data = data
		return nil
	}); err != nil {
		return fmt.Errorf("create or update %s: %w", secretName, err)
	}
	return nil
}
