package legacypending

import (
	"context"
	"reflect"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	apiv1 "github.com/wandb/operator/api/v1"
	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/pkg/preflight"
)

func TestFillLiterals(t *testing.T) {
	selector := map[string]any{"valueFrom": map[string]any{"secretKeyRef": map[string]any{"name": "db", "key": "password"}}}
	obj := map[string]any{
		"metadata": map[string]any{
			"name": "wandb",
			"annotations": map[string]any{
				apiv1.MySQLPendingAnnotation:      `{"host":"mysql.example.com","port":3306,"database":"wandb","user":"wandb","password":"literal"}`,
				apiv1.RedisPendingAnnotation:      `{"host":"redis.example.com","port":"6379"}`,
				apiv1.ClickHousePendingAnnotation: `{"host":"ch.example.com","port":8123,"replicated":"false"}`,
				apiv1.BucketPendingAnnotation:     `{"provider":"s3","name":"minio.example.com:9000/wandb","region":"us-east-1"}`,
			},
		},
		"spec": map[string]any{
			"mysql": map[string]any{"default": map[string]any{"externalMysql": map[string]any{"password": selector}}},
			"wandb": map[string]any{"legacyOverrides": map[string]any{
				apiv2.LegacyOverridesGlobalKey: map[string]any{"env": []any{
					map[string]any{"name": ClickHouseReplicatedEnv, "value": "true"},
					map[string]any{"name": ClickHouseReplicatedClusterEnv, "value": "analytics"},
				}},
			}},
		},
	}

	if err := FillLiterals(obj); err != nil {
		t.Fatalf("FillLiterals: %v", err)
	}

	wantMysql := map[string]any{
		"host":     map[string]any{"value": "mysql.example.com"},
		"port":     map[string]any{"value": "3306"},
		"database": map[string]any{"value": "wandb"},
		"username": map[string]any{"value": "wandb"},
		"password": selector,
	}
	gotMysql, _, _ := unstructured.NestedMap(obj, "spec", "mysql", "default", "externalMysql")
	if !reflect.DeepEqual(gotMysql, wantMysql) {
		t.Errorf("externalMysql = %v, want %v", gotMysql, wantMysql)
	}
	for _, tc := range []struct {
		path []string
		want string
	}{
		{[]string{"spec", "redis", "default", "externalRedis", "port", "value"}, "6379"},
		{[]string{"spec", "clickhouse", "default", "externalClickhouse", "httpPort", "value"}, "8123"},
		{[]string{"spec", "clickhouse", "default", "externalClickhouse", "replicated", "value"}, "true"},
		{[]string{"spec", "clickhouse", "default", "externalClickhouse", "clusterName", "value"}, "analytics"},
		{[]string{"spec", "objectStore", "default", "externalObjectStore", "endpoint", "value"}, "minio.example.com"},
		{[]string{"spec", "objectStore", "default", "externalObjectStore", "provider", "value"}, "s3"},
		{[]string{"spec", "objectStore", "default", "externalObjectStore", "port", "value"}, "9000"},
		{[]string{"spec", "objectStore", "default", "externalObjectStore", "bucket", "value"}, "wandb"},
		{[]string{"spec", "objectStore", "default", "externalObjectStore", "region", "value"}, "us-east-1"},
		{[]string{"spec", "objectStore", "default", "externalObjectStore", "forcePathStyle", "value"}, "true"},
		{[]string{"spec", "objectStore", "default", "externalObjectStore", "tlsEnabled", "value"}, "false"},
	} {
		if got, _, _ := unstructured.NestedString(obj, tc.path...); got != tc.want {
			t.Errorf("%v = %q, want %q", tc.path, got, tc.want)
		}
	}
	if _, ok := obj["metadata"].(map[string]any)["annotations"].(map[string]any)[apiv1.BucketPendingAnnotation]; !ok {
		t.Error("pending annotation was removed")
	}
	var wandb apiv2.WeightsAndBiases
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj, &wandb); err != nil {
		t.Fatal(err)
	}
	conn := wandb.Spec.ClickHouse[apiv2.DefaultInstanceName].ExternalClickHouse
	resolve := func(_ context.Context, value apiv2.ValueOrSecret) (string, error) { return value.Value, nil }
	nonReplicated := preflight.RunExternalClickHouseNonReplicatedCheck(context.Background(), conn,
		preflight.Env{Resolve: resolve})
	if nonReplicated.Outcome != preflight.OutcomeSkipped {
		t.Fatalf("non-replicated result = %#v, want skipped", nonReplicated)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	replicated := preflight.RunExternalClickHouseReplicatedCheck(ctx, conn, preflight.Env{Resolve: resolve})
	if replicated.Outcome == preflight.OutcomeSkipped {
		t.Fatalf("replicated result = %#v, want selected check to run", replicated)
	}
}

func TestProjectClickHouseLegacyOverridesUsesApplicationPrecedence(t *testing.T) {
	spec := &apiv2.WeightsAndBiasesSpec{
		Wandb: apiv2.WandbAppSpec{LegacyOverrides: map[string]apiv2.LegacyOverrides{
			apiv2.LegacyOverridesGlobalKey: {Env: []corev1.EnvVar{
				{Name: ClickHouseReplicatedEnv, Value: "true"},
			}},
			"parquet": {Env: []corev1.EnvVar{
				{Name: ClickHouseReplicatedEnv, Value: "false"},
				{Name: ClickHouseReplicatedClusterEnv, Value: "analytics"},
			}},
		}},
		ClickHouse: map[string]apiv2.ClickHouseSpec{
			apiv2.DefaultInstanceName: {ExternalClickHouse: &apiv2.ClickHouseConnection{}},
		},
	}
	changed, err := ProjectClickHouseLegacyOverrides(spec, "wandb")
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("projection did not change the external ClickHouse connection")
	}
	conn := spec.ClickHouse[apiv2.DefaultInstanceName].ExternalClickHouse
	if conn.Replicated.Value != "false" || conn.ClusterName.Value != "analytics" {
		t.Fatalf("projected connection = %#v, want app replication false and analytics cluster", conn)
	}
}

func TestFillLiteralsKeepsExistingBucketProvider(t *testing.T) {
	obj := map[string]any{
		"metadata": map[string]any{"annotations": map[string]any{
			apiv1.BucketPendingAnnotation: `{"provider":"gcs","name":"legacy-bucket"}`,
		}},
		"spec": map[string]any{"objectStore": map[string]any{
			"default": map[string]any{"externalObjectStore": map[string]any{
				"provider": map[string]any{"value": "azure"},
			}},
		}},
	}
	if err := FillLiterals(obj); err != nil {
		t.Fatal(err)
	}
	got, _, _ := unstructured.NestedString(obj,
		"spec", "objectStore", "default", "externalObjectStore", "provider", "value")
	if got != "azure" {
		t.Fatalf("provider = %q, want existing azure provider", got)
	}
}

func TestLegacyCloudBucketsSelectProviderPreflightVariant(t *testing.T) {
	tests := []struct {
		provider string
		want     string
	}{
		{provider: "gcs", want: "default=externalGCS"},
		{provider: "az", want: "default=externalAzure"},
	}
	for _, tt := range tests {
		t.Run(tt.provider, func(t *testing.T) {
			src := &apiv1.WeightsAndBiases{Spec: apiv1.WeightsAndBiasesSpec{
				Values: apiv1.Object{Object: map[string]any{
					"app": map[string]any{"image": map[string]any{"tag": "0.86.2"}},
					"global": map[string]any{"bucket": map[string]any{
						"provider": tt.provider,
						"name":     "legacy-bucket",
					}},
				}},
			}}
			converted := &apiv2.WeightsAndBiases{}
			if err := src.ConvertTo(converted); err != nil {
				t.Fatal(err)
			}
			obj, err := runtime.DefaultUnstructuredConverter.ToUnstructured(converted)
			if err != nil {
				t.Fatal(err)
			}
			if err := FillLiterals(obj); err != nil {
				t.Fatal(err)
			}
			var wandb apiv2.WeightsAndBiases
			if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj, &wandb); err != nil {
				t.Fatal(err)
			}
			result := preflight.RunObjectStoreBackendSelectionCheck(context.Background(), &wandb.Spec, preflight.Env{
				Resolve: func(_ context.Context, value apiv2.ValueOrSecret) (string, error) {
					return value.Value, nil
				},
			})
			if result.Outcome != preflight.OutcomePass || !strings.Contains(result.Message, tt.want) {
				t.Fatalf("result = %#v, want pass containing %q", result, tt.want)
			}
		})
	}
}

func TestBucketValuesNormalizesProvider(t *testing.T) {
	for _, tt := range []struct {
		provider string
		want     string
	}{
		{"gcs", "gcs"},
		{"GCS", "gcs"},
		{"az", "azure"},
		{"azure", "azure"},
		{"s3", "s3"},
		{"cw", "s3"},
		{"minio", "s3"},
		{"", "s3"},
	} {
		t.Run(tt.provider, func(t *testing.T) {
			values, err := BucketValues(`{"provider":"` + tt.provider + `","name":"bucket"}`)
			if err != nil {
				t.Fatal(err)
			}
			if values["provider"] != tt.want {
				t.Fatalf("provider = %q, want %q", values["provider"], tt.want)
			}
		})
	}
}

func TestFillLiteralsRejectsBadAnnotation(t *testing.T) {
	obj := map[string]any{"metadata": map[string]any{"annotations": map[string]any{apiv1.MySQLPendingAnnotation: "{"}}}
	if err := FillLiterals(obj); err == nil {
		t.Fatal("expected a decode error")
	}
}

func TestBucketValuesQueryOverrides(t *testing.T) {
	values, err := BucketValues(`{"provider":"s3","name":"s3.example.com/wandb?tls=true&forcePathStyle=false&region=eu-west-1","region":"us-east-1"}`)
	if err != nil {
		t.Fatalf("BucketValues: %v", err)
	}
	if values["tlsEnabled"] != "true" || values["forcePathStyle"] != "false" || values["region"] != "eu-west-1" {
		t.Errorf("values = %v", values)
	}
}

func TestNormalizePort(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want string
	}{{`{"port":3306}`, "3306"}, {`{"port":"3306"}`, "3306"}, {`{"port":0}`, ""}, {`{}`, ""}} {
		values, err := MySQLValues(tc.raw)
		if err != nil {
			t.Fatalf("MySQLValues(%s): %v", tc.raw, err)
		}
		if values["port"] != tc.want {
			t.Errorf("MySQLValues(%s) port = %q, want %q", tc.raw, values["port"], tc.want)
		}
	}
}
