package reconciler

import (
	"context"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
	serverManifest "github.com/wandb/operator/pkg/wandb/manifest"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const clickHouseConnSecret = "wandb-clickhouse-connection"

func wandbWithClickHouseConnection() *apiv2.WeightsAndBiases {
	return &apiv2.WeightsAndBiases{
		ObjectMeta: metav1.ObjectMeta{Name: "wandb", Namespace: "default"},
		Status: apiv2.WeightsAndBiasesStatus{ClickHouseStatus: map[string]apiv2.InstanceSummary{
			apiv2.DefaultInstanceName: {ConnectionSecretRef: &corev1.LocalObjectReference{Name: clickHouseConnSecret}},
		}},
	}
}

func resolveClickHouseEnv(t *testing.T, wandb *apiv2.WeightsAndBiases, name, field string, published bool) (corev1.EnvVar, bool) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed adding corev1 to scheme: %v", err)
	}
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: clickHouseConnSecret, Namespace: wandb.Namespace}}
	if published {
		secret.Data = map[string][]byte{"Replicated": []byte("true"), "ClusterName": []byte("test")}
	}
	client := fake.NewClientBuilder().WithScheme(scheme).WithObjects(secret).Build()
	srcType := "clickhouse"
	if strings.HasPrefix(field, "status.") {
		srcType = "custom-resource"
	}

	envs := []serverManifest.EnvVar{
		{Name: name, Sources: []serverManifest.EnvSource{{
			Type:  srcType,
			Name:  apiv2.DefaultInstanceName,
			Field: field,
		}}},
	}
	resolved, err := resolveEnvvars(context.Background(), client, wandb, serverManifest.Manifest{}, nil, envs)
	if err != nil {
		t.Fatalf("resolveEnvvars returned error: %v", err)
	}
	for _, env := range resolved {
		if env.Name == name {
			return env, true
		}
	}
	return corev1.EnvVar{}, false
}

// Weave reads replication out of the connection Secret, the same way it reads
// host and database.
func TestResolveEnvvarsClickHouseReplicationFromConnectionSecret(t *testing.T) {
	wandb := wandbWithClickHouseConnection()

	for _, tc := range []struct {
		field string
		key   string
	}{
		{"replicated", "Replicated"},
		{"replicated-cluster", "ClusterName"},
		{"status.clickhouseStatus.default.replicated", "Replicated"},
		{"status.clickhouseStatus.default.clusterName", "ClusterName"},
	} {
		t.Run(tc.field, func(t *testing.T) {
			env, found := resolveClickHouseEnv(t, wandb, "WF_CLICKHOUSE_TEST", tc.field, true)
			if !found {
				t.Fatalf("expected an env var for field %q", tc.field)
			}
			if env.ValueFrom == nil || env.ValueFrom.SecretKeyRef == nil {
				t.Fatalf("expected a secret-backed env var, got %+v", env)
			}
			if got := env.ValueFrom.SecretKeyRef.Name; got != clickHouseConnSecret {
				t.Errorf("expected secret %q, got %q", clickHouseConnSecret, got)
			}
			if got := env.ValueFrom.SecretKeyRef.Key; got != tc.key {
				t.Errorf("expected key %q, got %q", tc.key, got)
			}
		})
	}
}

// An external ClickHouse that declared no topology publishes no selector.
// Mounting a key that isn't in the Secret keeps the container from starting, so
// the env var has to be dropped and the application left on its own default.
func TestResolveEnvvarsClickHouseReplicationSkippedWhenUnpublished(t *testing.T) {
	wandb := wandbWithClickHouseConnection()

	for _, field := range []string{"replicated", "replicated-cluster"} {
		t.Run(field, func(t *testing.T) {
			if _, found := resolveClickHouseEnv(t, wandb, "WF_CLICKHOUSE_TEST", field, false); found {
				t.Error("expected no env var when the connection publishes no topology")
			}
		})
	}
}

// The rest of the connection must keep resolving whether or not topology is
// published.
func TestResolveEnvvarsClickHouseHostUnaffectedByTopology(t *testing.T) {

	env, found := resolveClickHouseEnv(t, wandbWithClickHouseConnection(), "WF_CLICKHOUSE_HOST", "host", false)
	if !found {
		t.Fatal("expected WF_CLICKHOUSE_HOST to resolve")
	}
	if env.ValueFrom.SecretKeyRef.Key != "Host" {
		t.Errorf("expected key Host, got %q", env.ValueFrom.SecretKeyRef.Key)
	}
}
