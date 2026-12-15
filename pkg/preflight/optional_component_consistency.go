package preflight

import (
	"context"
	"fmt"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
)

// OptionalComponentConfig contains effective Helm values after defaults and user overrides are merged.
type OptionalComponentConfig struct {
	// MOCOEnabled is the effective moco.enabled value.
	MOCOEnabled bool
	// RedisOperatorEnabled is the effective redis-operator.enabled value.
	RedisOperatorEnabled bool
	// SeaweedFSOperatorEnabled is the effective seaweedfs-operator.enabled value.
	SeaweedFSOperatorEnabled bool
	// AltinityClickHouseOperatorEnabled is the effective altinity-clickhouse-operator.enabled value.
	AltinityClickHouseOperatorEnabled bool
}

func RunOptionalComponentConsistencyCheck(
	_ context.Context,
	spec *apiv2.WeightsAndBiasesSpec,
	env Env,
) Result {
	if env.OptionalComponents == nil {
		return Result{
			Check:   OptionalComponentConsistencyCheck,
			Outcome: OutcomeSkipped,
			Message: "effective Helm values are not available; optional component consistency was not checked",
		}
	}

	components := *env.OptionalComponents
	var notices []string
	notices = appendOptionalComponentNotice(notices, "moco", components.MOCOEnabled,
		hasManagedMySQL(spec))
	notices = appendOptionalComponentNotice(notices, "redis-operator", components.RedisOperatorEnabled,
		hasManagedRedis(spec))
	notices = appendOptionalComponentNotice(notices, "seaweedfs-operator", components.SeaweedFSOperatorEnabled,
		hasManagedObjectStore(spec))
	notices = appendOptionalComponentNotice(notices, "altinity-clickhouse-operator",
		components.AltinityClickHouseOperatorEnabled, hasManagedClickHouse(spec))
	if spec.Wandb.Features["weaveTrace"] {
		notices = append(notices, "weaveTrace is enabled and will deploy optional Weave workloads")
	}

	if len(notices) == 0 {
		return Result{
			Check:   OptionalComponentConsistencyCheck,
			Outcome: OutcomePass,
			Message: "optional component settings match the selected backends",
		}
	}
	return Result{
		Check:   OptionalComponentConsistencyCheck,
		Outcome: OutcomePass,
		Message: "warning: " + strings.Join(notices, "; "),
	}
}

func appendOptionalComponentNotice(notices []string, component string, enabled, required bool) []string {
	switch {
	case enabled && !required:
		return append(notices, fmt.Sprintf("%s is enabled but every corresponding backend is external", component))
	case !enabled && required:
		return append(notices, fmt.Sprintf("%s is disabled but a corresponding managed backend is selected", component))
	default:
		return notices
	}
}

func hasManagedMySQL(spec *apiv2.WeightsAndBiasesSpec) bool {
	if len(spec.MySQL) == 0 {
		return true
	}
	for _, instance := range spec.MySQL {
		if instance.ExternalMysql == nil {
			return true
		}
	}
	return false
}

func hasManagedRedis(spec *apiv2.WeightsAndBiasesSpec) bool {
	if len(spec.Redis) == 0 {
		return true
	}
	for _, instance := range spec.Redis {
		if instance.ExternalRedis == nil {
			return true
		}
	}
	return false
}

func hasManagedObjectStore(spec *apiv2.WeightsAndBiasesSpec) bool {
	if len(spec.ObjectStore) == 0 {
		return true
	}
	for _, instance := range spec.ObjectStore {
		if instance.ExternalObjectStore == nil {
			return true
		}
	}
	return false
}

func hasManagedClickHouse(spec *apiv2.WeightsAndBiasesSpec) bool {
	if len(spec.ClickHouse) == 0 {
		return true
	}
	for _, instance := range spec.ClickHouse {
		if instance.ExternalClickHouse == nil {
			return true
		}
	}
	return false
}
