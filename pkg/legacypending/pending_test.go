package legacypending

import (
	"reflect"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	apiv1 "github.com/wandb/operator/api/v1"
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
		{[]string{"spec", "objectStore", "default", "externalObjectStore", "endpoint", "value"}, "minio.example.com"},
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
