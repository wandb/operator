package preflight

import (
	"context"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
)

func TestRunWandbServiceAccountSelectionCheck(t *testing.T) {
	tests := []struct {
		name        string
		account     apiv2.ServiceAccountSpec
		want        Outcome
		wantMessage string
	}{
		{name: "create defaults true", want: OutcomePass, wantMessage: "created"},
		{name: "created", account: apiv2.ServiceAccountSpec{Create: boolPointer(true)},
			want: OutcomePass, wantMessage: "created"},
		{name: "existing", account: apiv2.ServiceAccountSpec{Create: boolPointer(false)},
			want: OutcomePass, wantMessage: "existing"},
		{name: "existing with explicit name", account: apiv2.ServiceAccountSpec{
			Create: boolPointer(false), ServiceAccountName: "wandb-runtime",
		}, want: OutcomePass, wantMessage: "existing"},
		{name: "padded name", account: apiv2.ServiceAccountSpec{ServiceAccountName: " wandb-runtime "},
			want: OutcomeFail, wantMessage: "must not contain"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := apiv2.WeightsAndBiasesSpec{Wandb: apiv2.WandbAppSpec{ServiceAccount: tt.account}}
			got := RunWandbServiceAccountSelectionCheck(context.Background(), &spec, Env{})
			assertServiceAccountSelectionResult(t, got, WandbServiceAccountSelectionCheck, tt.want, tt.wantMessage)
		})
	}
}

func TestRunManagedClickHouseServiceAccountSelectionCheck(t *testing.T) {
	tests := []struct {
		name        string
		clickHouse  map[string]apiv2.ClickHouseSpec
		want        Outcome
		wantMessage string
	}{
		{name: "omitted ClickHouse defaults to managed and created", want: OutcomePass,
			wantMessage: "default=created"},
		{name: "empty instance defaults to managed and created", clickHouse: map[string]apiv2.ClickHouseSpec{
			"analytics": {},
		}, want: OutcomePass, wantMessage: "analytics=created"},
		{name: "managed account defaults to created", clickHouse: map[string]apiv2.ClickHouseSpec{
			"analytics": {ManagedClickHouse: &apiv2.ManagedClickHouseSpec{}},
		}, want: OutcomePass, wantMessage: "analytics=created"},
		{name: "existing account", clickHouse: map[string]apiv2.ClickHouseSpec{
			"analytics": {ManagedClickHouse: &apiv2.ManagedClickHouseSpec{
				ServiceAccount: apiv2.ManagedServiceAccountSpec{Create: boolPointer(false)},
			}},
		}, want: OutcomePass, wantMessage: "analytics=existing"},
		{name: "reports each managed instance", clickHouse: map[string]apiv2.ClickHouseSpec{
			"created": {ManagedClickHouse: &apiv2.ManagedClickHouseSpec{}},
			"existing": {ManagedClickHouse: &apiv2.ManagedClickHouseSpec{
				ServiceAccount: apiv2.ManagedServiceAccountSpec{Create: boolPointer(false)},
			}},
		}, want: OutcomePass, wantMessage: "created=created, existing=existing"},
		{name: "external instances do not select managed accounts", clickHouse: map[string]apiv2.ClickHouseSpec{
			"external": {ExternalClickHouse: &apiv2.ClickHouseConnection{}},
		}, want: OutcomeSkipped, wantMessage: "no managed ClickHouse"},
		{name: "padded account name", clickHouse: map[string]apiv2.ClickHouseSpec{
			"analytics": {ManagedClickHouse: &apiv2.ManagedClickHouseSpec{
				ServiceAccount: apiv2.ManagedServiceAccountSpec{ServiceAccountName: " clickhouse "},
			}},
		}, want: OutcomeFail, wantMessage: "must not contain"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := apiv2.WeightsAndBiasesSpec{ClickHouse: tt.clickHouse}
			got := RunManagedClickHouseServiceAccountSelectionCheck(context.Background(), &spec, Env{})
			assertServiceAccountSelectionResult(t, got, ManagedClickHouseServiceAccountSelectionCheck,
				tt.want, tt.wantMessage)
		})
	}
}

func TestRunManagedKafkaServiceAccountSelectionCheck(t *testing.T) {
	tests := []struct {
		name        string
		managed     *apiv2.ManagedKafkaSpec
		want        Outcome
		wantMessage string
	}{
		{name: "omitted managed Kafka defaults to created", want: OutcomePass, wantMessage: "created"},
		{name: "create defaults true", managed: &apiv2.ManagedKafkaSpec{},
			want: OutcomePass, wantMessage: "created"},
		{name: "created", managed: &apiv2.ManagedKafkaSpec{
			ServiceAccount: apiv2.ManagedServiceAccountSpec{Create: boolPointer(true)},
		}, want: OutcomePass, wantMessage: "created"},
		{name: "existing", managed: &apiv2.ManagedKafkaSpec{
			ServiceAccount: apiv2.ManagedServiceAccountSpec{Create: boolPointer(false)},
		}, want: OutcomePass, wantMessage: "existing"},
		{name: "padded account name", managed: &apiv2.ManagedKafkaSpec{
			ServiceAccount: apiv2.ManagedServiceAccountSpec{ServiceAccountName: " kafka "},
		}, want: OutcomeFail, wantMessage: "must not contain"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := apiv2.WeightsAndBiasesSpec{Kafka: apiv2.KafkaSpec{ManagedKafka: tt.managed}}
			got := RunManagedKafkaServiceAccountSelectionCheck(context.Background(), &spec, Env{})
			assertServiceAccountSelectionResult(t, got, ManagedKafkaServiceAccountSelectionCheck,
				tt.want, tt.wantMessage)
		})
	}
}

func TestServiceAccountSelectionChecksAreStatic(t *testing.T) {
	for _, name := range []string{
		WandbServiceAccountSelectionCheck,
		ManagedClickHouseServiceAccountSelectionCheck,
		ManagedKafkaServiceAccountSelectionCheck,
	} {
		check := Checks[name]
		if check.CRField != "spec" {
			t.Errorf("%s CRField = %q, want spec", name, check.CRField)
		}
		if check.Type != TypeStatic {
			t.Errorf("%s Type = %q, want %q", name, check.Type, TypeStatic)
		}
		if check.Variant != nil {
			t.Errorf("%s Variant = %#v; selection checks span both service-account variants", name, check.Variant)
		}
	}
}

func boolPointer(value bool) *bool {
	return &value
}

func assertServiceAccountSelectionResult(
	t *testing.T,
	got Result,
	check string,
	outcome Outcome,
	message string,
) {
	t.Helper()
	if got.Check != check {
		t.Errorf("Check = %q, want %q", got.Check, check)
	}
	if got.Outcome != outcome {
		t.Errorf("Outcome = %q (%s), want %q", got.Outcome, got.Message, outcome)
	}
	if !strings.Contains(got.Message, message) {
		t.Errorf("Message = %q, want it to contain %q", got.Message, message)
	}
}
