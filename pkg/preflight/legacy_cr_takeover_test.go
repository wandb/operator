package preflight

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	apiv1 "github.com/wandb/operator/api/v1"
	apiv2 "github.com/wandb/operator/api/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestLegacyCRTakeoverCheckTags(t *testing.T) {
	check := Checks[LegacyCRTakeoverCheck]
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

func TestRunLegacyCRTakeoverCheckBlocksUntilAcknowledged(t *testing.T) {
	env := legacyTakeoverEnv(legacyTakeoverReader(t, legacyTakeoverV1CR("legacy", map[string]any{"global": map[string]any{"host": "https://wandb.example.com"}})))

	result := RunLegacyCRTakeoverCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, env)
	if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "--acknowledge-legacy-takeover") ||
		!strings.Contains(result.Message, "taken over immediately") || !strings.Contains(result.Message, "wandb/legacy") {
		t.Fatalf("result = %s %q, want actionable takeover failure", result.Outcome, result.Message)
	}

	env.LegacyCRTakeoverAcknowledged = true
	result = RunLegacyCRTakeoverCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, env)
	if result.Outcome != OutcomePass || !strings.HasPrefix(result.Message, "notice:") {
		t.Fatalf("result = %s %q, want acknowledged takeover notice", result.Outcome, result.Message)
	}
}

func TestRunLegacyCRTakeoverCheckUsesCandidateConversionEvidence(t *testing.T) {
	env := legacyTakeoverEnv(nil)
	env.ConvertedFromV1 = true

	result := RunLegacyCRTakeoverCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, env)
	if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "--acknowledge-legacy-takeover") {
		t.Fatalf("result = %s %q, want takeover acknowledgement failure", result.Outcome, result.Message)
	}
}

func TestRunLegacyCRTakeoverCheckDoesNotBlockNativeV2View(t *testing.T) {
	nativeV2View := legacyTakeoverV1CR("wandb", map[string]any{})
	nativeV2View.Object["spec"] = map[string]any{"chart": map[string]any{}, "values": map[string]any{}}
	nativeV2View.SetManagedFields([]metav1.ManagedFieldsEntry{{
		Manager: "wsm", Operation: metav1.ManagedFieldsOperationApply, APIVersion: apiv2.GroupVersion.String(),
		FieldsType: "FieldsV1", FieldsV1: &metav1.FieldsV1{Raw: []byte(`{"f:spec":{}}`)},
	}})

	result := RunLegacyCRTakeoverCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{},
		legacyTakeoverEnv(legacyTakeoverReader(t, nativeV2View)))
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "no existing legacy-backed") {
		t.Fatalf("result = %s %q, want native-v2 pass", result.Outcome, result.Message)
	}
}

func TestRunLegacyCRTakeoverCheckRecognizesEmptyV1FromManagedFields(t *testing.T) {
	legacy := legacyTakeoverV1CR("wandb", map[string]any{})
	legacy.Object["spec"] = map[string]any{"chart": map[string]any{}, "values": map[string]any{}}
	legacy.SetManagedFields([]metav1.ManagedFieldsEntry{{
		Manager: "kubectl", Operation: metav1.ManagedFieldsOperationApply, APIVersion: apiv1.GroupVersion.String(),
		FieldsType: "FieldsV1", FieldsV1: &metav1.FieldsV1{Raw: []byte(`{"f:spec":{}}`)},
	}})

	detected, err := hasLegacyV1Source(legacy)
	if err != nil || !detected {
		t.Fatalf("hasLegacyV1Source() = %v, %v, want true, nil", detected, err)
	}
}

func TestRunLegacyCRTakeoverCheckUnavailableInputs(t *testing.T) {
	tests := []struct {
		name     string
		env      Env
		want     Outcome
		contains string
	}{
		{name: "no reader", env: legacyTakeoverEnv(nil), want: OutcomeUnknown, contains: "cluster reads"},
		{name: "no live v1 CR", env: legacyTakeoverEnv(legacyTakeoverReader(t)), want: OutcomePass, contains: "no existing legacy-backed"},
		{
			name: "forbidden live read",
			env:  legacyTakeoverEnv(legacyTakeoverErrorReader{err: errors.New("forbidden")}),
			want: OutcomeUnknown, contains: "forbidden",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := RunLegacyCRTakeoverCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, tt.env)
			if result.Outcome != tt.want || !strings.Contains(result.Message, tt.contains) {
				t.Fatalf("result = %s %q, want %s containing %q", result.Outcome, result.Message, tt.want, tt.contains)
			}
		})
	}
}

func legacyTakeoverEnv(reader client.Reader) Env {
	return Env{Reader: reader, CRName: "wandb", CRUID: types.UID("wandb-uid"), Namespace: "wandb"}
}

func legacyTakeoverV1CR(name string, values map[string]any) *unstructured.Unstructured {
	resource := legacySettingsV1CR(values)
	resource.SetName(name)
	return resource
}

func legacyTakeoverReader(t *testing.T, objects ...client.Object) client.Reader {
	t.Helper()
	scheme := runtime.NewScheme()
	scheme.AddKnownTypeWithName(apiv1.GroupVersion.WithKind("WeightsAndBiases"), &unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(apiv1.GroupVersion.WithKind("WeightsAndBiasesList"), &unstructured.UnstructuredList{})
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
}

type legacyTakeoverErrorReader struct {
	client.Reader
	err error
}

func (r legacyTakeoverErrorReader) List(context.Context, client.ObjectList, ...client.ListOption) error {
	return r.err
}
