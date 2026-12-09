package preflight

import (
	"context"
	"reflect"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
)

func TestHelmApplyModeCheckTags(t *testing.T) {
	check := Checks[HelmApplyModeCheck]
	if check.Type != TypeCluster {
		t.Errorf("Type = %q, want %q", check.Type, TypeCluster)
	}
	if check.CRField != "spec" {
		t.Errorf("CRField = %q, want spec", check.CRField)
	}
	if !reflect.DeepEqual(check.ResourceReqs, []ResourceReq{ReqReadOnly}) {
		t.Errorf("ResourceReqs = %v, want [%s]", check.ResourceReqs, ReqReadOnly)
	}
	if check.Variant != nil {
		t.Errorf("Variant = %#v, want nil", check.Variant)
	}
}

func TestRunHelmApplyModeCheck(t *testing.T) {
	tests := []struct {
		name     string
		config   *HelmApplyModeContext
		want     Outcome
		contains string
	}{
		{name: "operator reconcile has no installer context", want: OutcomeSkipped, contains: "not available"},
		{
			name:   "release lookup failed",
			config: &HelmApplyModeContext{ReleaseName: "wandb-operator", ReleaseNamespace: "operators", ReleaseLookupFailure: "forbidden"},
			want:   OutcomeUnknown, contains: "forbidden",
		},
		{
			name:   "fresh install",
			config: &HelmApplyModeContext{ReleaseName: "wandb-operator", ReleaseNamespace: "operators"},
			want:   OutcomePass, contains: "not installed",
		},
		{
			name:   "helm 3 release conflicts with auto plus force conflicts",
			config: &HelmApplyModeContext{ReleaseFound: true, UpgradeApplyMode: HelmApplyModeAuto, ForceConflicts: true},
			want:   OutcomeFail, contains: "WSM must explicitly enable server-side apply to migrate the release",
		},
		{
			name:   "explicit client-side release conflicts with auto plus force conflicts",
			config: &HelmApplyModeContext{ReleaseFound: true, ReleaseApplyMethod: HelmApplyModeClientSide, UpgradeApplyMode: HelmApplyModeAuto, ForceConflicts: true},
			want:   OutcomeFail, contains: "resolves to client-side apply",
		},
		{
			name:   "server-side release is compatible with auto plus force conflicts",
			config: &HelmApplyModeContext{ReleaseFound: true, ReleaseApplyMethod: HelmApplyModeServerSide, UpgradeApplyMode: HelmApplyModeAuto, ForceConflicts: true},
			want:   OutcomePass, contains: "both use server-side apply",
		},
		{
			name:   "explicit server-side migration is supported",
			config: &HelmApplyModeContext{ReleaseFound: true, ReleaseApplyMethod: HelmApplyModeClientSide, UpgradeApplyMode: "true", ForceConflicts: true},
			want:   OutcomePass, contains: "will migrate from client-side",
		},
		{
			name:   "server-side downgrade is rejected",
			config: &HelmApplyModeContext{ReleaseFound: true, ReleaseApplyMethod: HelmApplyModeServerSide, UpgradeApplyMode: "false"},
			want:   OutcomeFail, contains: "planned upgrade selects client-side apply",
		},
		{
			name:   "unknown stored method",
			config: &HelmApplyModeContext{ReleaseFound: true, ReleaseApplyMethod: "future", UpgradeApplyMode: HelmApplyModeAuto},
			want:   OutcomeUnknown, contains: `unknown stored apply method "future"`,
		},
		{
			name:   "unknown planned mode",
			config: &HelmApplyModeContext{ReleaseFound: true, ReleaseApplyMethod: HelmApplyModeServerSide, UpgradeApplyMode: "sometimes"},
			want:   OutcomeUnknown, contains: `unknown server-side apply mode "sometimes"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := Checks[HelmApplyModeCheck].Run(context.Background(), &apiv2.WeightsAndBiasesSpec{}, Env{HelmApplyMode: tt.config})
			if result.Outcome != tt.want || !strings.Contains(result.Message, tt.contains) {
				t.Fatalf("result = %s %q, want %s containing %q", result.Outcome, result.Message, tt.want, tt.contains)
			}
		})
	}
}
