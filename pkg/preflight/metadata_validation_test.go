package preflight

import (
	"context"
	"reflect"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
)

func TestMetadataValidationCheckTags(t *testing.T) {
	for _, name := range []string{NamespaceValidationCheck, CRNameValidationCheck} {
		t.Run(name, func(t *testing.T) {
			check := Checks[name]
			if check.Type != TypeStatic {
				t.Errorf("Type = %q, want %q", check.Type, TypeStatic)
			}
			if check.CRField != "spec" {
				t.Errorf("CRField = %q, want spec", check.CRField)
			}
			if !reflect.DeepEqual(check.ResourceReqs, []ResourceReq{ReqReadOnly}) {
				t.Errorf("ResourceReqs = %v, want [%s]", check.ResourceReqs, ReqReadOnly)
			}
		})
	}
}

func TestRunNamespaceValidationCheck(t *testing.T) {
	tests := []struct {
		name      string
		namespace string
		outcome   Outcome
		contains  string
	}{
		{name: "missing", outcome: OutcomeFail, contains: "--wandb-namespace"},
		{name: "whitespace", namespace: " wandb ", outcome: OutcomeFail, contains: "leading or trailing whitespace"},
		{name: "invalid", namespace: "WandB_Production", outcome: OutcomeFail, contains: "invalid"},
		{name: "valid", namespace: "wandb-production", outcome: OutcomePass, contains: "wandb-production"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := RunNamespaceValidationCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, Env{Namespace: tt.namespace})
			if result.Outcome != tt.outcome || !strings.Contains(result.Message, tt.contains) {
				t.Fatalf("result = %s %q, want %s containing %q", result.Outcome, result.Message, tt.outcome, tt.contains)
			}
		})
	}
}

func TestRunCRNameValidationCheck(t *testing.T) {
	tests := []struct {
		name     string
		crName   string
		outcome  Outcome
		contains string
	}{
		{name: "missing", outcome: OutcomeFail, contains: "metadata.name is required"},
		{name: "whitespace", crName: " wandb ", outcome: OutcomeFail, contains: "leading or trailing whitespace"},
		{name: "invalid", crName: "WandB_Production", outcome: OutcomeFail, contains: "invalid"},
		{name: "valid", crName: "wandb-production", outcome: OutcomePass, contains: "wandb-production"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := RunCRNameValidationCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, Env{CRName: tt.crName})
			if result.Outcome != tt.outcome || !strings.Contains(result.Message, tt.contains) {
				t.Fatalf("result = %s %q, want %s containing %q", result.Outcome, result.Message, tt.outcome, tt.contains)
			}
		})
	}
}
