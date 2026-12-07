package preflight

import (
	"context"
	"errors"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
)

func TestRunMysqlBackendSelectionCheck(t *testing.T) {
	tests := []struct {
		name        string
		spec        apiv2.WeightsAndBiasesSpec
		want        Outcome
		wantMessage string
	}{
		{name: "omitted defaults to managed", want: OutcomePass, wantMessage: "default=managed"},
		{name: "empty instance defaults to managed", spec: apiv2.WeightsAndBiasesSpec{MySQL: map[string]apiv2.MySQLSpec{
			"primary": {},
		}}, want: OutcomePass, wantMessage: "primary=managed"},
		{name: "explicit managed", spec: apiv2.WeightsAndBiasesSpec{MySQL: map[string]apiv2.MySQLSpec{
			"primary": {ManagedMysql: &apiv2.ManagedMysqlSpec{}},
		}}, want: OutcomePass, wantMessage: "primary=managed"},
		{name: "external", spec: apiv2.WeightsAndBiasesSpec{MySQL: map[string]apiv2.MySQLSpec{
			"primary": {ExternalMysql: &apiv2.MysqlConnection{}},
		}}, want: OutcomePass, wantMessage: "primary=external"},
		{name: "both", spec: apiv2.WeightsAndBiasesSpec{MySQL: map[string]apiv2.MySQLSpec{
			"primary": {ManagedMysql: &apiv2.ManagedMysqlSpec{}, ExternalMysql: &apiv2.MysqlConnection{}},
		}}, want: OutcomeFail, wantMessage: "mutually exclusive"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := RunMysqlBackendSelectionCheck(context.Background(), &tt.spec, Env{})
			assertBackendSelectionResult(t, got, MysqlBackendSelectionCheck, tt.want, tt.wantMessage)
		})
	}
}

func TestRunRedisBackendSelectionCheck(t *testing.T) {
	tests := []struct {
		name        string
		spec        apiv2.WeightsAndBiasesSpec
		want        Outcome
		wantMessage string
	}{
		{name: "omitted dev defaults to standalone", want: OutcomePass, wantMessage: "default=managedStandalone"},
		{name: "non-dev defaults to sentinel", spec: apiv2.WeightsAndBiasesSpec{Size: apiv2.SizeSmall},
			want: OutcomePass, wantMessage: "default=managedSentinel"},
		{name: "empty non-dev instance defaults to sentinel", spec: apiv2.WeightsAndBiasesSpec{
			Size: apiv2.SizeSmall,
			Redis: map[string]apiv2.RedisSpec{
				"cache": {},
			},
		}, want: OutcomePass, wantMessage: "cache=managedSentinel"},
		{name: "explicit sentinel", spec: apiv2.WeightsAndBiasesSpec{Redis: map[string]apiv2.RedisSpec{
			"cache": {ManagedRedis: &apiv2.ManagedRedisSpec{Sentinel: apiv2.RedisSentinelSpec{Enabled: true}}},
		}}, want: OutcomePass, wantMessage: "cache=managedSentinel"},
		{name: "external", spec: apiv2.WeightsAndBiasesSpec{Redis: map[string]apiv2.RedisSpec{
			"cache": {ExternalRedis: &apiv2.RedisConnection{}},
		}}, want: OutcomePass, wantMessage: "cache=external"},
		{name: "both", spec: apiv2.WeightsAndBiasesSpec{Redis: map[string]apiv2.RedisSpec{
			"cache": {ManagedRedis: &apiv2.ManagedRedisSpec{}, ExternalRedis: &apiv2.RedisConnection{}},
		}}, want: OutcomeFail, wantMessage: "mutually exclusive"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := RunRedisBackendSelectionCheck(context.Background(), &tt.spec, Env{})
			assertBackendSelectionResult(t, got, RedisBackendSelectionCheck, tt.want, tt.wantMessage)
		})
	}
}

func TestRunObjectStoreBackendSelectionCheck(t *testing.T) {
	external := func(provider string) *apiv2.ObjectStoreConnection {
		return &apiv2.ObjectStoreConnection{Provider: apiv2.ValueOrSecret{Value: provider}}
	}
	tests := []struct {
		name        string
		spec        apiv2.WeightsAndBiasesSpec
		env         Env
		want        Outcome
		wantMessage string
	}{
		{name: "omitted defaults to managed", env: Env{Resolve: literalResolver},
			want: OutcomePass, wantMessage: "default=managed"},
		{name: "external provider defaults to s3", spec: apiv2.WeightsAndBiasesSpec{ObjectStore: map[string]apiv2.ObjectStoreSpec{
			"files": {ExternalObjectStore: external("")},
		}}, env: Env{Resolve: literalResolver}, want: OutcomePass, wantMessage: "files=externalS3"},
		{name: "gcs", spec: apiv2.WeightsAndBiasesSpec{ObjectStore: map[string]apiv2.ObjectStoreSpec{
			"files": {ExternalObjectStore: external("gcs")},
		}}, env: Env{Resolve: literalResolver}, want: OutcomePass, wantMessage: "files=externalGCS"},
		{name: "azure", spec: apiv2.WeightsAndBiasesSpec{ObjectStore: map[string]apiv2.ObjectStoreSpec{
			"files": {ExternalObjectStore: external("azure")},
		}}, env: Env{Resolve: literalResolver}, want: OutcomePass, wantMessage: "files=externalAzure"},
		{name: "unsupported provider", spec: apiv2.WeightsAndBiasesSpec{ObjectStore: map[string]apiv2.ObjectStoreSpec{
			"files": {ExternalObjectStore: external("swift")},
		}}, env: Env{Resolve: literalResolver}, want: OutcomeFail, wantMessage: "must be s3, gcs, or azure"},
		{name: "provider is not normalized", spec: apiv2.WeightsAndBiasesSpec{ObjectStore: map[string]apiv2.ObjectStoreSpec{
			"files": {ExternalObjectStore: external(" s3 ")},
		}}, env: Env{Resolve: literalResolver}, want: OutcomeFail, wantMessage: "must be s3, gcs, or azure"},
		{name: "both", spec: apiv2.WeightsAndBiasesSpec{ObjectStore: map[string]apiv2.ObjectStoreSpec{
			"files": {ManagedObjectStore: &apiv2.ManagedObjectStoreSpec{}, ExternalObjectStore: external("s3")},
		}}, env: Env{Resolve: literalResolver}, want: OutcomeFail, wantMessage: "mutually exclusive"},
		{name: "secret unavailable", spec: apiv2.WeightsAndBiasesSpec{ObjectStore: map[string]apiv2.ObjectStoreSpec{
			"files": {ExternalObjectStore: &apiv2.ObjectStoreConnection{Provider: *secretRef("object-store", "provider")}},
		}}, env: Env{Resolve: func(context.Context, apiv2.ValueOrSecret) (string, error) {
			return "", ErrSecretUnavailable
		}}, want: OutcomeSkipped, wantMessage: ErrSecretUnavailable.Error()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := RunObjectStoreBackendSelectionCheck(context.Background(), &tt.spec, tt.env)
			assertBackendSelectionResult(t, got, ObjectStoreBackendSelectionCheck, tt.want, tt.wantMessage)
		})
	}
}

func TestRunClickHouseBackendSelectionCheck(t *testing.T) {
	external := func(replicated string) *apiv2.ClickHouseConnection {
		return &apiv2.ClickHouseConnection{Replicated: apiv2.ValueOrSecret{Value: replicated}}
	}
	tests := []struct {
		name        string
		spec        apiv2.WeightsAndBiasesSpec
		env         Env
		want        Outcome
		wantMessage string
	}{
		{name: "omitted defaults to managed", env: Env{Resolve: literalResolver},
			want: OutcomePass, wantMessage: "default=managed"},
		{name: "replication omitted", spec: apiv2.WeightsAndBiasesSpec{ClickHouse: map[string]apiv2.ClickHouseSpec{
			"analytics": {ExternalClickHouse: external("")},
		}}, env: Env{Resolve: literalResolver}, want: OutcomePass, wantMessage: "analytics=externalNonReplicated"},
		{name: "replicated", spec: apiv2.WeightsAndBiasesSpec{ClickHouse: map[string]apiv2.ClickHouseSpec{
			"analytics": {ExternalClickHouse: external("true")},
		}}, env: Env{Resolve: literalResolver}, want: OutcomePass, wantMessage: "analytics=externalReplicated"},
		{name: "not replicated", spec: apiv2.WeightsAndBiasesSpec{ClickHouse: map[string]apiv2.ClickHouseSpec{
			"analytics": {ExternalClickHouse: external("false")},
		}}, env: Env{Resolve: literalResolver}, want: OutcomePass, wantMessage: "analytics=externalNonReplicated"},
		{name: "invalid replication flag", spec: apiv2.WeightsAndBiasesSpec{ClickHouse: map[string]apiv2.ClickHouseSpec{
			"analytics": {ExternalClickHouse: external("sometimes")},
		}}, env: Env{Resolve: literalResolver}, want: OutcomeFail, wantMessage: "must be true or false"},
		{name: "both", spec: apiv2.WeightsAndBiasesSpec{ClickHouse: map[string]apiv2.ClickHouseSpec{
			"analytics": {ManagedClickHouse: &apiv2.ManagedClickHouseSpec{}, ExternalClickHouse: external("true")},
		}}, env: Env{Resolve: literalResolver}, want: OutcomeFail, wantMessage: "mutually exclusive"},
		{name: "resolver error", spec: apiv2.WeightsAndBiasesSpec{ClickHouse: map[string]apiv2.ClickHouseSpec{
			"analytics": {ExternalClickHouse: &apiv2.ClickHouseConnection{Replicated: *secretRef("clickhouse", "replicated")}},
		}}, env: Env{Resolve: func(context.Context, apiv2.ValueOrSecret) (string, error) {
			return "", errors.New("secret lookup failed")
		}}, want: OutcomeUnknown, wantMessage: "secret lookup failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := RunClickHouseBackendSelectionCheck(context.Background(), &tt.spec, tt.env)
			assertBackendSelectionResult(t, got, ClickHouseBackendSelectionCheck, tt.want, tt.wantMessage)
		})
	}
}

func TestBackendSelectionChecksAreStatic(t *testing.T) {
	for _, name := range []string{
		MysqlBackendSelectionCheck,
		RedisBackendSelectionCheck,
		ObjectStoreBackendSelectionCheck,
		ClickHouseBackendSelectionCheck,
	} {
		check := Checks[name]
		if check.CRField != "spec" {
			t.Errorf("%s CRField = %q, want spec", name, check.CRField)
		}
		if check.Type != TypeStatic {
			t.Errorf("%s Type = %q, want %q", name, check.Type, TypeStatic)
		}
		if check.Variant != nil {
			t.Errorf("%s Variant = %#v; selection checks span all variants", name, check.Variant)
		}
	}
}

func assertBackendSelectionResult(t *testing.T, got Result, check string, outcome Outcome, message string) {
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
