package preflight

import (
	"context"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
)

func TestRunFeatureAvailabilityNoticeCheck(t *testing.T) {
	enabled := true
	disabled := false
	tests := []struct {
		name        string
		spec        apiv2.WeightsAndBiasesSpec
		wantMessage string
	}{
		{name: "console defaults disabled", wantMessage: "System Console is disabled"},
		{name: "console explicitly disabled", spec: apiv2.WeightsAndBiasesSpec{AdminConsoleEnabled: &disabled},
			wantMessage: "System Console is disabled"},
		{name: "all features available", spec: apiv2.WeightsAndBiasesSpec{AdminConsoleEnabled: &enabled},
			wantMessage: "no feature availability notices"},
		{name: "external MySQL", spec: apiv2.WeightsAndBiasesSpec{AdminConsoleEnabled: &enabled,
			MySQL: map[string]apiv2.MySQLSpec{"default": {ExternalMysql: &apiv2.MysqlConnection{}}}},
			wantMessage: "external MySQL"},
		{name: "external Redis", spec: apiv2.WeightsAndBiasesSpec{AdminConsoleEnabled: &enabled,
			Redis: map[string]apiv2.RedisSpec{"default": {ExternalRedis: &apiv2.RedisConnection{}}}},
			wantMessage: "external Redis"},
		{name: "external object storage", spec: apiv2.WeightsAndBiasesSpec{AdminConsoleEnabled: &enabled,
			ObjectStore: map[string]apiv2.ObjectStoreSpec{
				"default": {ExternalObjectStore: &apiv2.ObjectStoreConnection{}},
			}}, wantMessage: "external object storage"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := RunFeatureAvailabilityNoticeCheck(context.Background(), &tt.spec, Env{})
			assertStaticCheckResult(t, got, FeatureAvailabilityNoticeCheck, OutcomePass, tt.wantMessage)
		})
	}
}

func TestNewLocalChecksAreStatic(t *testing.T) {
	for _, name := range []string{
		HostnameConfigurationCheck,
		OptionalComponentConsistencyCheck,
		FeatureAvailabilityNoticeCheck,
	} {
		check := Checks[name]
		if check.CRField != "spec" {
			t.Errorf("%s CRField = %q, want spec", name, check.CRField)
		}
		if check.Type != TypeStatic {
			t.Errorf("%s Type = %q, want %q", name, check.Type, TypeStatic)
		}
		if check.Variant != nil {
			t.Errorf("%s Variant = %#v; this check spans the full configuration", name, check.Variant)
		}
	}
}
