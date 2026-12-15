package preflight

import (
	"context"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
)

func TestRunOptionalComponentConsistencyCheck(t *testing.T) {
	allEnabled := &OptionalComponentConfig{
		MOCOEnabled: true, RedisOperatorEnabled: true, SeaweedFSOperatorEnabled: true,
		AltinityClickHouseOperatorEnabled: true,
	}
	allDisabled := &OptionalComponentConfig{}
	tests := []struct {
		name        string
		spec        apiv2.WeightsAndBiasesSpec
		components  *OptionalComponentConfig
		want        Outcome
		wantMessage string
	}{
		{name: "chart values unavailable", want: OutcomeSkipped, wantMessage: "not available"},
		{name: "default managed backends match enabled operators", components: allEnabled,
			want: OutcomePass, wantMessage: "match"},
		{name: "managed backends require operators", components: allDisabled,
			want: OutcomePass, wantMessage: "moco is disabled"},
		{name: "external MySQL does not need moco", components: allEnabled, spec: apiv2.WeightsAndBiasesSpec{
			MySQL: map[string]apiv2.MySQLSpec{"default": {ExternalMysql: &apiv2.MysqlConnection{}}},
		}, want: OutcomePass, wantMessage: "moco is enabled"},
		{name: "external Redis does not need redis operator", components: allEnabled, spec: apiv2.WeightsAndBiasesSpec{
			Redis: map[string]apiv2.RedisSpec{"default": {ExternalRedis: &apiv2.RedisConnection{}}},
		}, want: OutcomePass, wantMessage: "redis-operator is enabled"},
		{name: "external object store does not need SeaweedFS operator", components: allEnabled,
			spec: apiv2.WeightsAndBiasesSpec{ObjectStore: map[string]apiv2.ObjectStoreSpec{
				"default": {ExternalObjectStore: &apiv2.ObjectStoreConnection{}},
			}}, want: OutcomePass, wantMessage: "seaweedfs-operator is enabled"},
		{name: "external ClickHouse does not need Altinity operator", components: allEnabled,
			spec: apiv2.WeightsAndBiasesSpec{ClickHouse: map[string]apiv2.ClickHouseSpec{
				"default": {ExternalClickHouse: &apiv2.ClickHouseConnection{}},
			}}, want: OutcomePass, wantMessage: "altinity-clickhouse-operator is enabled"},
		{name: "mixed MySQL needs moco", components: &OptionalComponentConfig{
			RedisOperatorEnabled: true, SeaweedFSOperatorEnabled: true, AltinityClickHouseOperatorEnabled: true,
		}, spec: apiv2.WeightsAndBiasesSpec{MySQL: map[string]apiv2.MySQLSpec{
			"managed": {}, "external": {ExternalMysql: &apiv2.MysqlConnection{}},
		}}, want: OutcomePass, wantMessage: "moco is disabled"},
		{name: "enabled Weave is reported", components: allEnabled, spec: apiv2.WeightsAndBiasesSpec{
			Wandb: apiv2.WandbAppSpec{Features: map[string]bool{"weaveTrace": true}},
		}, want: OutcomePass, wantMessage: "weaveTrace is enabled"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := RunOptionalComponentConsistencyCheck(context.Background(), &tt.spec,
				Env{OptionalComponents: tt.components})
			assertStaticCheckResult(t, got, OptionalComponentConsistencyCheck, tt.want, tt.wantMessage)
		})
	}
}
