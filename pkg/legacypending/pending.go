// Package legacypending decodes the legacy.operator.wandb.com/*-pending
// annotations the v1→v2 conversion writes for literal v1 connection values.
//
// Each decoder returns the v2 connection field values keyed by the field's JSON
// name, which is also the data key in the <cr>-<service>-converted Secret. The
// reconciler uses them to materialize that Secret; FillLiterals uses the same
// values to show callers such as preflight the CR the reconciler will produce.
package legacypending

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	apiv1 "github.com/wandb/operator/api/v1"
	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/infra/objectstore"
)

// Connection ties a pending annotation to the CR connection object it fills.
type Connection struct {
	Annotation string
	// Path is the unstructured path to the connection object, e.g.
	// spec.mysql.default.externalMysql.
	Path   []string
	Values func(raw string) (map[string]string, error)
}

// Connections lists every pending annotation that fills a connection object.
var Connections = []Connection{
	{apiv1.MySQLPendingAnnotation, []string{"spec", "mysql", apiv2.DefaultInstanceName, "externalMysql"}, MySQLValues},
	{apiv1.RedisPendingAnnotation, []string{"spec", "redis", apiv2.DefaultInstanceName, "externalRedis"}, RedisValues},
	{apiv1.ClickHousePendingAnnotation, []string{"spec", "clickhouse", apiv2.DefaultInstanceName, "externalClickhouse"}, ClickHouseValues},
	{apiv1.BucketPendingAnnotation, []string{"spec", "objectStore", apiv2.DefaultInstanceName, "externalObjectStore"}, BucketValues},
}

// FillLiterals copies each pending annotation's values into obj as literal
// {value: ...} fields, then projects known legacy environment mappings using
// reconcile-time precedence. Fields that are already authoritative are kept.
// Annotations and legacyOverrides are left in place. obj is a WeightsAndBiases
// v2 object in unstructured form.
func FillLiterals(obj map[string]any) error {
	annotations, _, err := unstructured.NestedStringMap(obj, "metadata", "annotations")
	if err != nil {
		return fmt.Errorf("metadata.annotations: %w", err)
	}
	for _, c := range Connections {
		raw, ok := annotations[c.Annotation]
		if !ok {
			continue
		}
		values, err := c.Values(raw)
		if err != nil {
			return err
		}
		conn, _, err := unstructured.NestedMap(obj, c.Path...)
		if err != nil {
			return fmt.Errorf("%s: %w", strings.Join(c.Path, "."), err)
		}
		if conn == nil {
			conn = map[string]any{}
		}
		for field, value := range values {
			if value == "" {
				continue
			}
			if existing, ok := conn[field].(map[string]any); ok && len(existing) > 0 {
				continue
			}
			conn[field] = map[string]any{"value": value}
		}
		if err := unstructured.SetNestedMap(obj, conn, c.Path...); err != nil {
			return fmt.Errorf("%s: %w", strings.Join(c.Path, "."), err)
		}
	}
	return projectLegacyClickHouseOverrides(obj)
}

func projectLegacyClickHouseOverrides(obj map[string]any) error {
	specMap, found, err := unstructured.NestedMap(obj, "spec")
	if err != nil {
		return fmt.Errorf("spec: %w", err)
	}
	if !found {
		return nil
	}
	var spec apiv2.WeightsAndBiasesSpec
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(specMap, &spec); err != nil {
		return fmt.Errorf("decode spec for legacy environment projection: %w", err)
	}
	crName, _, err := unstructured.NestedString(obj, "metadata", "name")
	if err != nil {
		return fmt.Errorf("metadata.name: %w", err)
	}
	changed, err := ProjectClickHouseLegacyOverrides(&spec, crName)
	if err != nil || !changed {
		return err
	}
	conn := spec.ClickHouse[apiv2.DefaultInstanceName].ExternalClickHouse
	for field, value := range map[string]apiv2.ValueOrSecret{
		"replicated":  conn.Replicated,
		"clusterName": conn.ClusterName,
	} {
		if value.IsZero() {
			continue
		}
		valueMap, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&value)
		if err != nil {
			return fmt.Errorf("encode projected ClickHouse %s: %w", field, err)
		}
		if err := unstructured.SetNestedMap(obj, valueMap,
			"spec", "clickhouse", apiv2.DefaultInstanceName, "externalClickhouse", field); err != nil {
			return fmt.Errorf("set projected ClickHouse %s: %w", field, err)
		}
	}
	return nil
}

// mysqlPayload is the literal-string subset the webhook couldn't turn into typed selectors.
type mysqlPayload struct {
	Host     string `json:"host,omitempty"`
	Port     any    `json:"port,omitempty"`
	Database string `json:"database,omitempty"`
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
	CaCert   string `json:"caCert,omitempty"`
}

// MySQLValues decodes the mysql-pending annotation into externalMysql fields.
func MySQLValues(raw string) (map[string]string, error) {
	var p mysqlPayload
	if err := decodeNumbers(raw, &p); err != nil {
		return nil, fmt.Errorf("decode %s: %w", apiv1.MySQLPendingAnnotation, err)
	}
	return map[string]string{
		"host":     p.Host,
		"port":     NormalizePort(p.Port),
		"database": p.Database,
		"username": p.User,
		"sslCa":    p.CaCert,
		"password": p.Password,
	}, nil
}

// redisPayload is the literal-string subset the webhook couldn't turn into typed selectors.
type redisPayload struct {
	Host     string `json:"host,omitempty"`
	Port     any    `json:"port,omitempty"`
	Password string `json:"password,omitempty"`
	CaCert   string `json:"caCert,omitempty"`
	Tls      string `json:"tls,omitempty"`
}

// RedisValues decodes the redis-pending annotation into externalRedis fields.
func RedisValues(raw string) (map[string]string, error) {
	var p redisPayload
	if err := decodeNumbers(raw, &p); err != nil {
		return nil, fmt.Errorf("decode %s: %w", apiv1.RedisPendingAnnotation, err)
	}
	return map[string]string{
		"host":     p.Host,
		"port":     NormalizePort(p.Port),
		"password": p.Password,
		"sslCa":    p.CaCert,
		"tls":      p.Tls,
	}, nil
}

// clickHousePayload is the literal-string subset the webhook couldn't turn into
// typed selectors. Port is `any` to accept JSON number or string.
type clickHousePayload struct {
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

// ClickHouseValues decodes the clickhouse-pending annotation into
// externalClickhouse fields; v1 `port` is the HTTP interface.
func ClickHouseValues(raw string) (map[string]string, error) {
	var p clickHousePayload
	if err := decodeNumbers(raw, &p); err != nil {
		return nil, fmt.Errorf("decode %s: %w", apiv1.ClickHousePendingAnnotation, err)
	}
	return map[string]string{
		"host":       p.Host,
		"httpPort":   NormalizePort(p.Port),
		"database":   p.Database,
		"username":   p.User,
		"password":   p.Password,
		"replicated": p.Replicated,
	}, nil
}

// bucketPayload is the flat literal subset from the webhook's bucket+defaultBucket
// merge. kmsKey has no v2 home; ignored.
type bucketPayload struct {
	Provider  string `json:"provider,omitempty"`
	Name      string `json:"name,omitempty"`
	Path      string `json:"path,omitempty"`
	Region    string `json:"region,omitempty"`
	AccessKey string `json:"accessKey,omitempty"`
	SecretKey string `json:"secretKey,omitempty"`
}

// BucketValues decodes the bucket-pending annotation into externalObjectStore
// fields, deriving the endpoint, addressing and TLS settings gorilla used.
func BucketValues(raw string) (map[string]string, error) {
	var p bucketPayload
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, fmt.Errorf("decode %s: %w", apiv1.BucketPendingAnnotation, err)
	}
	name, path, query := splitBucketQuery(p.Name, p.Path)
	endpoint, port, bucket, path := objectstore.ParseLegacyBucket(p.Provider, name, path)
	// Query param beats the region field, matching gorilla's precedence.
	region := p.Region
	if v := query.Get("region"); v != "" {
		region = v
	}
	forcePathStyle, tlsEnabled := deriveBucketAddressing(p.Provider, endpoint, query)
	return map[string]string{
		"provider":       normalizeBucketProvider(p.Provider),
		"endpoint":       endpoint,
		"port":           port,
		"bucket":         bucket,
		"path":           path,
		"region":         region,
		"accessKey":      p.AccessKey,
		"secretKey":      p.SecretKey,
		"forcePathStyle": forcePathStyle,
		"tlsEnabled":     tlsEnabled,
	}, nil
}

func normalizeBucketProvider(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "gcs":
		return string(apiv2.ObjectStoreProviderGCS)
	case "az", "azure":
		return string(apiv2.ObjectStoreProviderAzure)
	default:
		return string(apiv2.ObjectStoreProviderS3)
	}
}

func decodeNumbers(raw string, v any) error {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	return dec.Decode(v)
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

// NormalizePort renders a pending port as a string; zero means unset.
func NormalizePort(v any) string {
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
