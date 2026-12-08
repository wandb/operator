package preflight

import (
	"context"
	"errors"
	"strings"
	"testing"

	mocov1beta2 "github.com/cybozu-go/moco/api/v1beta2"
	apiv2 "github.com/wandb/operator/api/v2"
	keeperv1 "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse-keeper.altinity.com/v1"
	clickhousev1 "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse.altinity.com/v1"
	redisv1beta2 "github.com/wandb/operator/pkg/vendored/redis-operator/redis/v1beta2"
	redisreplicationv1beta2 "github.com/wandb/operator/pkg/vendored/redis-operator/redisreplication/v1beta2"
	redissentinelv1beta2 "github.com/wandb/operator/pkg/vendored/redis-operator/redissentinel/v1beta2"
	seaweedv1 "github.com/wandb/operator/pkg/vendored/seaweedfs-operator/seaweed.seaweedfs.com/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func mapperWith(gvks ...schema.GroupVersionKind) meta.RESTMapper {
	groupVersions := make([]schema.GroupVersion, 0, len(gvks))
	seen := map[schema.GroupVersion]bool{}
	for _, gvk := range gvks {
		gv := gvk.GroupVersion()
		if !seen[gv] {
			groupVersions = append(groupVersions, gv)
			seen[gv] = true
		}
	}
	mapper := meta.NewDefaultRESTMapper(groupVersions)
	for _, gvk := range gvks {
		mapper.Add(gvk, meta.RESTScopeNamespace)
	}
	return mapper
}

func TestManagedBackendAPIChecks(t *testing.T) {
	errorMapper := meta.NewLazyRESTMapperLoader(func() (meta.RESTMapper, error) {
		return nil, errors.New("discovery forbidden")
	})

	tests := []struct {
		name        string
		check       string
		spec        any
		mapper      meta.RESTMapper
		want        Outcome
		wantMessage string
	}{
		{name: "MySQL without mapper", check: ManagedMysqlAPIsCheck, spec: &apiv2.ManagedMysqlSpec{},
			want: OutcomeUnknown, wantMessage: "no cluster API discovery"},
		{name: "MySQL discovery error", check: ManagedMysqlAPIsCheck, spec: &apiv2.ManagedMysqlSpec{}, mapper: errorMapper,
			want: OutcomeUnknown, wantMessage: "discovery forbidden"},
		{name: "MySQL API missing", check: ManagedMysqlAPIsCheck, spec: &apiv2.ManagedMysqlSpec{}, mapper: mapperWith(),
			want: OutcomeFail, wantMessage: "MySQLCluster"},
		{name: "MySQL API served", check: ManagedMysqlAPIsCheck, spec: &apiv2.ManagedMysqlSpec{}, mapper: mapperWith(mocoMySQLClusterGVK),
			want: OutcomePass, wantMessage: "required APIs are served"},

		{name: "standalone Redis selected", check: ManagedRedisStandaloneAPIsCheck, spec: &apiv2.ManagedRedisSpec{}, mapper: mapperWith(opstreeRedisGVK),
			want: OutcomePass, wantMessage: "required APIs are served"},
		{name: "standalone Redis API missing", check: ManagedRedisStandaloneAPIsCheck, spec: &apiv2.ManagedRedisSpec{}, mapper: mapperWith(),
			want: OutcomeFail, wantMessage: "Redis"},
		{name: "standalone Redis not selected", check: ManagedRedisStandaloneAPIsCheck,
			spec: &apiv2.ManagedRedisSpec{Sentinel: apiv2.RedisSentinelSpec{Enabled: true}},
			want: OutcomeSkipped, wantMessage: "managedStandalone"},

		{name: "sentinel Redis selected", check: ManagedRedisSentinelAPIsCheck,
			spec:   &apiv2.ManagedRedisSpec{Sentinel: apiv2.RedisSentinelSpec{Enabled: true}},
			mapper: mapperWith(opstreeReplicationGVK, opstreeSentinelGVK),
			want:   OutcomePass, wantMessage: "required APIs are served"},
		{name: "sentinel Redis API missing", check: ManagedRedisSentinelAPIsCheck,
			spec:   &apiv2.ManagedRedisSpec{Sentinel: apiv2.RedisSentinelSpec{Enabled: true}},
			mapper: mapperWith(opstreeReplicationGVK),
			want:   OutcomeFail, wantMessage: "RedisSentinel"},
		{name: "sentinel Redis not selected", check: ManagedRedisSentinelAPIsCheck, spec: &apiv2.ManagedRedisSpec{},
			want: OutcomeSkipped, wantMessage: "managedSentinel"},

		{name: "object-store API served", check: ManagedObjectStoreAPIsCheck, spec: &apiv2.ManagedObjectStoreSpec{}, mapper: mapperWith(seaweedGVK),
			want: OutcomePass, wantMessage: "required APIs are served"},
		{name: "object-store API missing", check: ManagedObjectStoreAPIsCheck, spec: &apiv2.ManagedObjectStoreSpec{}, mapper: mapperWith(),
			want: OutcomeFail, wantMessage: "Seaweed"},

		{name: "ClickHouse APIs served", check: ManagedClickHouseAPIsCheck, spec: &apiv2.ManagedClickHouseSpec{},
			mapper: mapperWith(altinityInstallationGVK, altinityKeeperInstallGVK),
			want:   OutcomePass, wantMessage: "required APIs are served"},
		{name: "ClickHouse Keeper API missing", check: ManagedClickHouseAPIsCheck, spec: &apiv2.ManagedClickHouseSpec{},
			mapper: mapperWith(altinityInstallationGVK),
			want:   OutcomeFail, wantMessage: "ClickHouseKeeperInstallation"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			check := Checks[tt.check]
			got := check.Run(context.Background(), tt.spec, Env{Mapper: tt.mapper})
			if got.Check != tt.check {
				t.Errorf("Check = %q, want %q", got.Check, tt.check)
			}
			if got.Outcome != tt.want {
				t.Errorf("Outcome = %q (%s), want %q", got.Outcome, got.Message, tt.want)
			}
			if !strings.Contains(got.Message, tt.wantMessage) {
				t.Errorf("Message = %q, want it to contain %q", got.Message, tt.wantMessage)
			}
		})
	}
}

func TestManagedBackendAPICheckRegistration(t *testing.T) {
	tests := []struct {
		name    string
		field   string
		variant *CheckVariant
	}{
		{name: ManagedMysqlAPIsCheck, field: "spec.mysql.*.managedMysql"},
		{name: ManagedRedisStandaloneAPIsCheck, field: "spec.redis.*.managedRedis",
			variant: &CheckVariant{Group: VariantGroupRedisBackend, Name: VariantRedisManagedStandalone}},
		{name: ManagedRedisSentinelAPIsCheck, field: "spec.redis.*.managedRedis",
			variant: &CheckVariant{Group: VariantGroupRedisBackend, Name: VariantRedisManagedSentinel}},
		{name: ManagedObjectStoreAPIsCheck, field: "spec.objectStore.*.managedObjectStore"},
		{name: ManagedClickHouseAPIsCheck, field: "spec.clickhouse.*.managedClickhouse"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			check := Checks[tt.name]
			if check.Name != tt.name {
				t.Fatalf("check.Name = %q, want %q", check.Name, tt.name)
			}
			if check.CRField != tt.field {
				t.Errorf("CRField = %q, want %q", check.CRField, tt.field)
			}
			if check.Type != TypeCluster {
				t.Errorf("Type = %q, want %q", check.Type, TypeCluster)
			}
			if len(check.ResourceReqs) != 1 || check.ResourceReqs[0] != ReqReadOnly {
				t.Errorf("ResourceReqs = %v, want [%s]", check.ResourceReqs, ReqReadOnly)
			}
			if tt.variant == nil && check.Variant != nil {
				t.Errorf("Variant = %#v, want nil", check.Variant)
			}
			if tt.variant != nil && (check.Variant == nil || *check.Variant != *tt.variant) {
				t.Errorf("Variant = %#v, want %#v", check.Variant, tt.variant)
			}
		})
	}
}

func TestManagedBackendGVKsMatchReconcilerTypes(t *testing.T) {
	tests := []struct {
		name string
		got  schema.GroupVersionKind
		gv   schema.GroupVersion
		kind string
	}{
		{name: "MOCO MySQL", got: mocoMySQLClusterGVK, gv: mocov1beta2.GroupVersion, kind: "MySQLCluster"},
		{name: "Redis", got: opstreeRedisGVK, gv: redisv1beta2.GroupVersion, kind: "Redis"},
		{name: "RedisReplication", got: opstreeReplicationGVK, gv: redisreplicationv1beta2.GroupVersion, kind: "RedisReplication"},
		{name: "RedisSentinel", got: opstreeSentinelGVK, gv: redissentinelv1beta2.GroupVersion, kind: "RedisSentinel"},
		{name: "Seaweed", got: seaweedGVK, gv: seaweedv1.GroupVersion, kind: "Seaweed"},
		{name: "ClickHouse", got: altinityInstallationGVK, gv: clickhousev1.SchemeGroupVersion, kind: "ClickHouseInstallation"},
		{name: "ClickHouse Keeper", got: altinityKeeperInstallGVK, gv: keeperv1.SchemeGroupVersion, kind: "ClickHouseKeeperInstallation"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got.GroupVersion() != tt.gv || tt.got.Kind != tt.kind {
				t.Errorf("GVK = %s, want %s, Kind=%s", tt.got, tt.gv, tt.kind)
			}
		})
	}
}
