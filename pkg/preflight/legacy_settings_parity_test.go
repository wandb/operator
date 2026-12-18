package preflight

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	apiv1 "github.com/wandb/operator/api/v1"
	apiv2 "github.com/wandb/operator/api/v2"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestLegacySettingsParityCheckTags(t *testing.T) {
	check := Checks[LegacySettingsParityCheck]
	if check.Type != TypeCluster {
		t.Errorf("Type = %q, want %q", check.Type, TypeCluster)
	}
	if check.CRField != "spec" {
		t.Errorf("CRField = %q, want spec", check.CRField)
	}
	if !reflect.DeepEqual(check.ResourceReqs, []ResourceReq{ReqReadOnly}) {
		t.Errorf("ResourceReqs = %v, want [%s]", check.ResourceReqs, ReqReadOnly)
	}
	if check.Variant != nil || len(check.Covers) != 0 ||
		!reflect.DeepEqual(check.DependsOn, []string{NamespaceValidationCheck, CRNameValidationCheck}) {
		t.Errorf("unexpected relationships: variant=%#v covers=%v dependsOn=%v", check.Variant, check.Covers, check.DependsOn)
	}
}

func TestRunLegacySettingsParityCheckUsesCandidateAnnotation(t *testing.T) {
	spec := &apiv2.WeightsAndBiasesSpec{Wandb: apiv2.WandbAppSpec{LegacyOverrides: map[string]apiv2.LegacyOverrides{
		"global": {Env: []corev1.EnvVar{{Name: "WANDB_BASE_URL", Value: "https://wandb.example.com"}}},
		"api":    {Env: []corev1.EnvVar{{Name: "GORILLA_CUSTOM_SETTING", Value: "enabled"}}},
	}}}
	env := legacySettingsEnv(legacySettingsErrorReader{err: errors.New("reader must not be called")})
	env.LegacyV1ValuesJSON = `{
		"global":{"extraEnv":{"WANDB_BASE_URL":"https://wandb.example.com"}},
		"api":{"env":{"GORILLA_CUSTOM_SETTING":"enabled"}}
	}`

	result := RunLegacySettingsParityCheck(context.Background(), spec, env)
	if result.Outcome != OutcomePass || strings.Contains(result.Message, "warning:") || !strings.Contains(result.Message, "candidate annotation") {
		t.Fatalf("result = %s %q, want clean candidate-annotation pass", result.Outcome, result.Message)
	}
}

func TestRunLegacySettingsParityCheckWarnsAboutMissingOverrides(t *testing.T) {
	env := legacySettingsEnv(nil)
	env.LegacyV1ValuesJSON = `{
		"global":{
			"extraEnv":{"WANDB_BASE_URL":"old","GORILLA_FROM_EXTRA":"extra"},
			"env":{"WANDB_BASE_URL":"effective"}
		},
		"app":{"env":{"GORILLA_APP_ONLY":"enabled"}}
	}`

	result := RunLegacySettingsParityCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, env)
	if result.Outcome != OutcomePass || !strings.HasPrefix(result.Message, "warning:") {
		t.Fatalf("result = %s %q, want advisory warning", result.Outcome, result.Message)
	}
	for _, expected := range []string{
		"spec.values.global.env.WANDB_BASE_URL",
		"spec.values.global.extraEnv.GORILLA_FROM_EXTRA",
		"spec.values.app.env.GORILLA_APP_ONLY",
		"spec.wandb.legacyOverrides",
	} {
		if !strings.Contains(result.Message, expected) {
			t.Errorf("message %q does not contain %q", result.Message, expected)
		}
	}
	if strings.Contains(result.Message, "spec.values.global.extraEnv.WANDB_BASE_URL") {
		t.Errorf("message reports shadowed extraEnv value: %q", result.Message)
	}
}

func TestRunLegacySettingsParityCheckWarnsAboutOIDCGroupMapping(t *testing.T) {
	spec := &apiv2.WeightsAndBiasesSpec{Wandb: apiv2.WandbAppSpec{LegacyOverrides: map[string]apiv2.LegacyOverrides{
		"api": {Env: []corev1.EnvVar{{Name: "GORILLA_OIDC_GROUP_TO_TEAM", Value: "engineering=platform"}}},
	}}}
	env := legacySettingsEnv(nil)
	env.LegacyV1ValuesJSON = `{
		"api":{"env":{"GORILLA_OIDC_GROUP_TO_TEAM":"engineering=platform"}},
		"global":{"auth":{"oidc":{"groupClaim":"groups"}}}
	}`

	result := RunLegacySettingsParityCheck(context.Background(), spec, env)
	if result.Outcome != OutcomePass || !strings.HasPrefix(result.Message, "warning:") {
		t.Fatalf("result = %s %q, want OIDC advisory warning", result.Outcome, result.Message)
	}
	for _, expected := range []string{"GORILLA_OIDC_GROUP_TO_TEAM", "global.auth.oidc.groupClaim", "group-to-team behavior"} {
		if !strings.Contains(result.Message, expected) {
			t.Errorf("message %q does not contain %q", result.Message, expected)
		}
	}
	if strings.Contains(result.Message, "not represented") {
		t.Errorf("preserved OIDC env was reported missing: %q", result.Message)
	}
}

func TestRunLegacySettingsParityCheckCountsPerSectionOverrides(t *testing.T) {
	spec := &apiv2.WeightsAndBiasesSpec{Wandb: apiv2.WandbAppSpec{LegacyOverrides: map[string]apiv2.LegacyOverrides{
		"api": {Env: []corev1.EnvVar{{Name: "GORILLA_SHARED_SETTING", Value: "api"}}},
	}}}
	env := legacySettingsEnv(nil)
	env.LegacyV1ValuesJSON = `{
		"api":{"env":{"GORILLA_SHARED_SETTING":"api"}},
		"global":{"env":{"GORILLA_SHARED_SETTING":"global"}}
	}`

	result := RunLegacySettingsParityCheck(context.Background(), spec, env)
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "warning:") ||
		!strings.Contains(result.Message, "GORILLA_SHARED_SETTING") {
		t.Fatalf("result = %s %q, want warning for one missing occurrence", result.Outcome, result.Message)
	}
}

func TestRunLegacySettingsParityCheckAcceptsPromotedClickHouseSettings(t *testing.T) {
	env := legacySettingsEnv(nil)
	env.LegacyV1ValuesJSON = `{"api":{"env":{"WF_CLICKHOUSE_REPLICATED":"true","WF_CLICKHOUSE_REPLICATED_CLUSTER":"wandb"}}}`
	tests := map[string]*apiv2.WeightsAndBiasesSpec{
		"external fields": {ClickHouse: map[string]apiv2.ClickHouseSpec{
			apiv2.DefaultInstanceName: {ExternalClickHouse: &apiv2.ClickHouseConnection{
				Replicated:  apiv2.LiteralValue("true"),
				ClusterName: apiv2.LiteralValue("wandb"),
			}},
		}},
		"managed backend": {ClickHouse: map[string]apiv2.ClickHouseSpec{
			apiv2.DefaultInstanceName: {ManagedClickHouse: &apiv2.ManagedClickHouseSpec{}},
		}},
	}
	for name, spec := range tests {
		t.Run(name, func(t *testing.T) {
			result := RunLegacySettingsParityCheck(context.Background(), spec, env)
			if result.Outcome != OutcomePass || strings.Contains(result.Message, "warning:") {
				t.Fatalf("result = %s %q, want handled-settings pass", result.Outcome, result.Message)
			}
		})
	}
}

func TestRunLegacySettingsParityCheckReadsLiveV1CR(t *testing.T) {
	live := legacySettingsV1CR(map[string]any{
		"global": map[string]any{"env": map[string]any{"WANDB_BASE_URL": "https://wandb.example.com"}},
	})
	result := RunLegacySettingsParityCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{},
		legacySettingsEnv(legacySettingsReader(t, live)))
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "WANDB_BASE_URL") || !strings.Contains(result.Message, "warning:") {
		t.Fatalf("result = %s %q, want warning from live v1 CR", result.Outcome, result.Message)
	}
}

func TestRunLegacySettingsParityCheckNoMigration(t *testing.T) {
	result := RunLegacySettingsParityCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{},
		legacySettingsEnv(legacySettingsReader(t)))
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "no legacy v1 settings") {
		t.Fatalf("result = %s %q, want non-migration pass", result.Outcome, result.Message)
	}
}

func TestRunLegacySettingsParityCheckUnavailableInputs(t *testing.T) {
	tests := []struct {
		name     string
		env      Env
		want     Outcome
		contains string
	}{
		{name: "no reader", env: legacySettingsEnv(nil), want: OutcomeSkipped, contains: "cluster reads"},
		{
			name: "invalid annotation",
			env: func() Env {
				env := legacySettingsEnv(nil)
				env.LegacyV1ValuesJSON = "{not json"
				return env
			}(),
			want: OutcomeUnknown, contains: "decode",
		},
		{
			name: "forbidden live read",
			env:  legacySettingsEnv(legacySettingsErrorReader{err: errors.New("forbidden")}),
			want: OutcomeUnknown, contains: "forbidden",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := RunLegacySettingsParityCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, tt.env)
			if result.Outcome != tt.want || !strings.Contains(result.Message, tt.contains) {
				t.Fatalf("result = %s %q, want %s containing %q", result.Outcome, result.Message, tt.want, tt.contains)
			}
		})
	}
}

func legacySettingsEnv(reader client.Reader) Env {
	return Env{Reader: reader, CRName: "wandb", CRUID: types.UID("wandb-uid"), Namespace: "wandb"}
}

func legacySettingsV1CR(values map[string]any) *unstructured.Unstructured {
	resource := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": apiv1.GroupVersion.String(),
		"kind":       "WeightsAndBiases",
		"metadata": map[string]any{
			"name": "wandb", "namespace": "wandb", "uid": "wandb-uid",
		},
		"spec": map[string]any{"values": values},
	}}
	resource.SetGroupVersionKind(apiv1.GroupVersion.WithKind("WeightsAndBiases"))
	return resource
}

func legacySettingsReader(t *testing.T, objects ...client.Object) client.Reader {
	t.Helper()
	scheme := runtime.NewScheme()
	scheme.AddKnownTypeWithName(apiv1.GroupVersion.WithKind("WeightsAndBiases"), &unstructured.Unstructured{})
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
}

type legacySettingsErrorReader struct {
	client.Reader
	err error
}

func (r legacySettingsErrorReader) Get(context.Context, types.NamespacedName, client.Object, ...client.GetOption) error {
	return r.err
}
