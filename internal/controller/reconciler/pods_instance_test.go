package reconciler

import (
	"context"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
	serverManifest "github.com/wandb/operator/pkg/wandb/manifest"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func mysqlURLSelector(secretName string) apiv2.ValueOrSecret {
	return apiv2.ValueFromSecret(secretName, "url", false)
}

func wandbWithTwoMysqlInstances() *apiv2.WeightsAndBiases {
	return &apiv2.WeightsAndBiases{
		ObjectMeta: metav1.ObjectMeta{Name: "wb", Namespace: "default"},
		Status: apiv2.WeightsAndBiasesStatus{
			MySQLStatus: map[string]apiv2.MysqlInfraStatus{
				apiv2.DefaultInstanceName: {Connection: apiv2.MysqlConnection{URL: mysqlURLSelector("default-conn")}},
				"analytics":               {Connection: apiv2.MysqlConnection{URL: mysqlURLSelector("analytics-conn")}},
			},
		},
	}
}

func resolveSingleMysqlEnv(t *testing.T, wandb *apiv2.WeightsAndBiases, instance string) corev1.EnvVar {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed adding corev1 to scheme: %v", err)
	}
	client := fake.NewClientBuilder().WithScheme(scheme).Build()

	envs := []serverManifest.EnvVar{
		{Name: "MYSQL", Sources: []serverManifest.EnvSource{{Type: "mysql", Name: instance}}},
	}
	resolved, err := resolveEnvvars(context.Background(), client, wandb, serverManifest.Manifest{}, nil, envs)
	if err != nil {
		t.Fatalf("resolveEnvvars returned error: %v", err)
	}
	return mustFindEnvVar(t, resolved, "MYSQL")
}

func TestResolveEnvvarsMysqlRoutesToNamedInstance(t *testing.T) {
	env := resolveSingleMysqlEnv(t, wandbWithTwoMysqlInstances(), "analytics")
	if env.ValueFrom == nil || env.ValueFrom.SecretKeyRef == nil {
		t.Fatalf("expected secret-backed env var, got %+v", env)
	}
	if got := env.ValueFrom.SecretKeyRef.Name; got != "analytics-conn" {
		t.Fatalf("expected analytics-conn, got %q", got)
	}
}

func TestResolveEnvvarsMysqlEmptyInstanceUsesDefault(t *testing.T) {
	env := resolveSingleMysqlEnv(t, wandbWithTwoMysqlInstances(), "")
	if env.ValueFrom == nil || env.ValueFrom.SecretKeyRef == nil {
		t.Fatalf("expected secret-backed env var, got %+v", env)
	}
	if got := env.ValueFrom.SecretKeyRef.Name; got != "default-conn" {
		t.Fatalf("expected default-conn, got %q", got)
	}
}

func TestResolveEnvvarsMysqlMissingInstanceFallsBackToDefault(t *testing.T) {
	env := resolveSingleMysqlEnv(t, wandbWithTwoMysqlInstances(), "does-not-exist")
	if env.ValueFrom == nil || env.ValueFrom.SecretKeyRef == nil {
		t.Fatalf("expected secret-backed env var, got %+v", env)
	}
	if got := env.ValueFrom.SecretKeyRef.Name; got != "default-conn" {
		t.Fatalf("expected fallback to default-conn, got %q", got)
	}
}

func TestResolveEnvvarsMysqlPreferredInstance(t *testing.T) {
	// Setup: Cover the published connection for each supported database layout.
	cases := []struct {
		name            string
		instances       []string
		preferLightRuns bool
		wantSecret      string
	}{
		{
			name:            "configured light runs takes precedence",
			instances:       []string{"light-runs", "metadata", "default"},
			preferLightRuns: true,
			wantSecret:      "light-runs-conn",
		},
		{
			name:       "split metadata and default use metadata",
			instances:  []string{"metadata", "default"},
			wantSecret: "metadata-conn",
		},
		{
			name:       "default only uses default",
			instances:  []string{"default"},
			wantSecret: "default-conn",
		},
		{
			name:       "removed light runs instance uses metadata despite stale status",
			instances:  []string{"light-runs", "metadata", "default"},
			wantSecret: "metadata-conn",
		},
		{
			name:            "configured light runs without a connection skips the env var",
			instances:       []string{"metadata", "default"},
			preferLightRuns: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Setup: Publish a different connection secret for each available instance.
			wandb := &apiv2.WeightsAndBiases{}
			wandb.Status.MySQLStatus = make(map[string]apiv2.MysqlInfraStatus)
			for _, instance := range tc.instances {
				wandb.Status.MySQLStatus[instance] = apiv2.MysqlInfraStatus{
					Connection: apiv2.MysqlConnection{URL: mysqlURLSelector(instance + "-conn")},
				}
			}
			if tc.preferLightRuns {
				wandb.Spec.MySQL = map[string]apiv2.MySQLSpec{"light-runs": {}}
			}
			envs := []serverManifest.EnvVar{{
				Name: "GORILLA_LIGHT_RUN_STORE_ADDRESS",
				Sources: []serverManifest.EnvSource{{
					Type: "mysql", Name: "metadata", PreferredName: "light-runs",
				}},
			}}

			// Run: Resolve the shared database environment variable.
			resolved, err := resolveEnvvars(context.Background(), nil, wandb, serverManifest.Manifest{}, nil, envs)

			// Assert: Use the intended secret, or omit the variable while its connection is unavailable.
			if err != nil {
				t.Fatalf("resolveEnvvars returned error: %v", err)
			}
			if tc.wantSecret == "" {
				if len(resolved) != 0 {
					t.Fatalf("expected no env var, got %+v", resolved)
				}
				return
			}
			env := mustFindEnvVar(t, resolved, "GORILLA_LIGHT_RUN_STORE_ADDRESS")
			if env.ValueFrom == nil || env.ValueFrom.SecretKeyRef == nil {
				t.Fatalf("expected secret-backed env var, got %+v", env)
			}
			if got := env.ValueFrom.SecretKeyRef.Name; got != tc.wantSecret {
				t.Fatalf("expected %q, got %q", tc.wantSecret, got)
			}
		})
	}
}
