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
	"net/url"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	ctrlClient "sigs.k8s.io/controller-runtime/pkg/client"

	apiv1 "github.com/wandb/operator/api/v1"
	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/infra/objectstore"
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

// legacyMySQLPayload is the literal-string subset the webhook couldn't turn
// into typed selectors. Port is `any` to accept JSON number or string.
type legacyMySQLPayload struct {
	Host     string `json:"host,omitempty"`
	Port     any    `json:"port,omitempty"`
	Database string `json:"database,omitempty"`
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
	CaCert   string `json:"caCert,omitempty"`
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

	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var payload legacyMySQLPayload
	if err := dec.Decode(&payload); err != nil {
		return false, fmt.Errorf("decode %s: %w", apiv1.MySQLPendingAnnotation, err)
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

	fill(&conn.Host, "host", payload.Host)
	fill(&conn.Port, "port", normalizePort(payload.Port))
	fill(&conn.Database, "database", payload.Database)
	fill(&conn.Username, "username", payload.User)
	fill(&conn.SslCa, "sslCa", payload.CaCert)
	fill(&conn.Password, "password", payload.Password)

	if err := materializeConvertedSecret(ctx, c, wandb, secretName, data); err != nil {
		return false, err
	}

	setExternalInstance(&wandb.Spec.MySQL, func(s *apiv2.MySQLSpec) { s.ExternalMysql = conn })
	delete(wandb.Annotations, apiv1.MySQLPendingAnnotation)
	return true, nil
}

// legacyRedisPayload is the literal-string subset the webhook couldn't turn
// into typed selectors.
type legacyRedisPayload struct {
	Host     string `json:"host,omitempty"`
	Port     any    `json:"port,omitempty"`
	Password string `json:"password,omitempty"`
	CaCert   string `json:"caCert,omitempty"`
	Tls      string `json:"tls,omitempty"`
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

	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var payload legacyRedisPayload
	if err := dec.Decode(&payload); err != nil {
		return false, fmt.Errorf("decode %s: %w", apiv1.RedisPendingAnnotation, err)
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

	fill(&conn.Host, "host", payload.Host)
	fill(&conn.Port, "port", normalizePort(payload.Port))
	fill(&conn.Password, "password", payload.Password)
	fill(&conn.SslCa, "sslCa", payload.CaCert)
	fill(&conn.Tls, "tls", payload.Tls)

	if err := materializeConvertedSecret(ctx, c, wandb, secretName, data); err != nil {
		return false, err
	}

	setExternalInstance(&wandb.Spec.Redis, func(s *apiv2.RedisSpec) { s.ExternalRedis = conn })
	delete(wandb.Annotations, apiv1.RedisPendingAnnotation)
	return true, nil
}

// legacyClickHousePayload is the literal-string subset the webhook couldn't
// turn into typed selectors. Port is `any` to accept JSON number or string.
type legacyClickHousePayload struct {
	Host     string `json:"host,omitempty"`
	Port     any    `json:"port,omitempty"`
	Database string `json:"database,omitempty"`
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
	// Replicated carries the structured global.clickhouse.replicated flag. The
	// WF_CLICKHOUSE_REPLICATED[_CLUSTER] env vars are mapped at reconcile from
	// legacyOverrides (mapLegacyEnvToCR), which can override this.
	Replicated string `json:"replicated,omitempty"`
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

	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var payload legacyClickHousePayload
	if err := dec.Decode(&payload); err != nil {
		return false, fmt.Errorf("decode %s: %w", apiv1.ClickHousePendingAnnotation, err)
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

	fill(&conn.Host, "host", payload.Host)
	fill(&conn.HTTPPort, "httpPort", normalizePort(payload.Port))
	fill(&conn.Database, "database", payload.Database)
	fill(&conn.Username, "username", payload.User)
	fill(&conn.Password, "password", payload.Password)
	fill(&conn.Replicated, "replicated", payload.Replicated)

	if err := materializeConvertedSecret(ctx, c, wandb, secretName, data); err != nil {
		return false, err
	}

	setExternalInstance(&wandb.Spec.ClickHouse, func(s *apiv2.ClickHouseSpec) { s.ExternalClickHouse = conn })
	delete(wandb.Annotations, apiv1.ClickHousePendingAnnotation)
	return true, nil
}

// legacyBucketPayload is the flat literal subset from the webhook's
// bucket+defaultBucket merge. kmsKey has no v2 home; ignored.
type legacyBucketPayload struct {
	Provider  string `json:"provider,omitempty"`
	Name      string `json:"name,omitempty"`
	Path      string `json:"path,omitempty"`
	Region    string `json:"region,omitempty"`
	AccessKey string `json:"accessKey,omitempty"`
	SecretKey string `json:"secretKey,omitempty"`

	endpoint, port, forcePathStyle, tlsEnabled string
}

func parseLegacyBucket(raw string) (*legacyBucketPayload, error) {
	var b legacyBucketPayload
	if err := json.Unmarshal([]byte(raw), &b); err != nil {
		return nil, fmt.Errorf("decode %s: %w", apiv1.BucketPendingAnnotation, err)
	}
	name, path, query := splitBucketQuery(b.Name, b.Path)
	b.endpoint, b.port, b.Name, b.Path = objectstore.ParseLegacyBucket(b.Provider, name, path)
	b.forcePathStyle, b.tlsEnabled = deriveBucketAddressing(b.Provider, b.endpoint, query)
	// Query param beats the region field, matching gorilla's precedence.
	if region := query.Get("region"); region != "" {
		b.Region = region
	}
	return &b, nil
}

func (b *legacyBucketPayload) missingAWSRegion() bool {
	return objectstore.S3Compatible(b.Provider) && b.endpoint == "" && strings.TrimSpace(b.Region) == ""
}

// MissingLegacyRegion distinguishes a missing region from one still carried
// by the pending v1 values, including a region in the bucket URL.
func MissingLegacyRegion(raw string) bool {
	b, err := parseLegacyBucket(raw)
	return err == nil && b.missingAWSRegion()
}

// Preflight before releasing v1 owners and again on a resumed migration.
// A v1 conversion must stay readable so the administrator can set the region.
func pendingLegacyBucket(w *apiv2.WeightsAndBiases) (*legacyBucketPayload, error) {
	raw, ok := w.Annotations[apiv1.BucketPendingAnnotation]
	if !ok {
		return nil, nil
	}
	b, err := parseLegacyBucket(raw)
	if err != nil {
		return nil, err
	}
	broker, disk := ManagedStoreConsumers(w, apiv2.DefaultInstanceName)
	// Bufstream is defaulted on the first write of a converted v1 object.
	if needsV1Handoff(w) && storeKey(w, BufstreamObjectStoreKey) == apiv2.DefaultInstanceName {
		broker = true
	}
	conn := w.Spec.ObjectStore[apiv2.DefaultInstanceName].ExternalObjectStore
	if (broker || disk) && b.missingAWSRegion() &&
		(conn == nil || conn.Endpoint.IsZero() && conn.Region.IsZero()) {
		return nil, fmt.Errorf("v1 AWS S3 bucket has no region. Set spec.objectStore.default.externalObjectStore.region to the bucket's actual region to resume migration")
	}
	return b, nil
}

// migrateLegacyBucket drains the bucket-pending annotation. Webhook-set
// fields (typically AccessKey/SecretKey) are preserved.
func migrateLegacyBucket(
	ctx context.Context,
	c ctrlClient.Client,
	wandb *apiv2.WeightsAndBiases,
) (bool, error) {
	payload, err := pendingLegacyBucket(wandb)
	if err != nil || payload == nil {
		return false, err
	}
	secretName := fmt.Sprintf("%s-bucket-converted", wandb.Name)
	conn := wandb.Spec.ObjectStore[apiv2.DefaultInstanceName].ExternalObjectStore
	if conn == nil {
		conn = &apiv2.ObjectStoreConnection{}
	}

	data := map[string][]byte{}
	fill := func(target *apiv2.ValueOrSecret, dataKey, value string) {
		if !target.IsZero() || value == "" {
			return
		}
		data[dataKey] = []byte(value)
		*target = apiv2.ValueFromSecret(secretName, dataKey, false)
	}

	switch apiv2.ObjectStoreProvider(payload.Provider) {
	case apiv2.ObjectStoreProviderGCS, apiv2.ObjectStoreProviderAzure:
		fill(&conn.Provider, "provider", payload.Provider)
	}
	fill(&conn.Endpoint, "endpoint", payload.endpoint)
	fill(&conn.Port, "port", payload.port)
	fill(&conn.Bucket, "bucket", payload.Name)
	fill(&conn.Path, "path", payload.Path)
	fill(&conn.Region, "region", payload.Region)
	fill(&conn.AccessKey, "accessKey", payload.AccessKey)
	fill(&conn.SecretKey, "secretKey", payload.SecretKey)
	fill(&conn.ForcePathStyle, "forcePathStyle", payload.forcePathStyle)
	fill(&conn.TlsEnabled, "tlsEnabled", payload.tlsEnabled)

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

// splitBucketQuery strips the ?tls=/?forcePathStyle=/?region= overrides gorilla
// accepted on v1 bucket URLs; they rode in bucket.name or bucket.path.
func splitBucketQuery(name, path string) (cleanName, cleanPath string, q url.Values) {
	raw := ""
	if i := strings.IndexByte(path, '?'); i >= 0 {
		path, raw = path[:i], path[i+1:]
	}
	if i := strings.IndexByte(name, '?'); i >= 0 {
		name, raw = name[:i], name[i+1:]
	}
	query, err := url.ParseQuery(raw)
	if err != nil {
		return name, path, url.Values{}
	}
	return name, path, query
}

// deriveBucketAddressing decides forcePathStyle/tlsEnabled for a drained v1 bucket:
// explicit ?forcePathStyle=/?tls= win, else any embedded endpoint means path-style over
// http (prefixes belong in bucket.path, so a host in bucket.name is always an endpoint).
func deriveBucketAddressing(provider, endpoint string, query url.Values) (forcePathStyle, tlsEnabled string) {
	if !objectstore.S3Compatible(provider) {
		return "", ""
	}
	fps := provider != "cw" && objectstore.RequiresPathStyle(endpoint)
	if v, err := strconv.ParseBool(query.Get("forcePathStyle")); err == nil {
		fps = v
	}
	forcePathStyle = strconv.FormatBool(fps)
	if endpoint == "" {
		return forcePathStyle, ""
	}
	// gorilla defaulted S3-compatible endpoints to http, CoreWeave to https.
	tls := provider == "cw"
	if v, err := strconv.ParseBool(query.Get("tls")); err == nil {
		tls = v
	}
	return forcePathStyle, strconv.FormatBool(tls)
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
	return fmt.Sprintf("%s-clickhouse-converted", wandb.Name)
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
		ObjectMeta: metav1.ObjectMeta{
			Name:      secretName,
			Namespace: wandb.Namespace,
		},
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

func normalizePort(v any) string {
	switch p := v.(type) {
	case nil:
		return ""
	case string:
		return p
	case json.Number:
		if i, err := p.Int64(); err == nil {
			if i == 0 {
				return ""
			}
			return strconv.FormatInt(i, 10)
		}
		return string(p)
	default:
		return fmt.Sprintf("%v", p)
	}
}
