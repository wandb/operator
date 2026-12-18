package preflight

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
)

func RunMysqlBackendSelectionCheck(_ context.Context, spec *apiv2.WeightsAndBiasesSpec, _ Env) Result {
	selected := map[string]VariantName{}
	if len(spec.MySQL) == 0 {
		selected[apiv2.DefaultInstanceName] = VariantMySQLManaged
	}
	for name, mysql := range spec.MySQL {
		switch {
		case mysql.ManagedMysql != nil && mysql.ExternalMysql != nil:
			return backendSelectionFailure(MysqlBackendSelectionCheck, "mysql", name,
				"managedMysql and externalMysql are mutually exclusive")
		case mysql.ExternalMysql != nil:
			selected[name] = VariantMySQLExternal
		default:
			selected[name] = VariantMySQLManaged
		}
	}
	return backendSelectionPass(MysqlBackendSelectionCheck, selected)
}

func RunRedisBackendSelectionCheck(_ context.Context, spec *apiv2.WeightsAndBiasesSpec, _ Env) Result {
	selected := map[string]VariantName{}
	selectManaged := func(redis apiv2.RedisSpec) VariantName {
		if redis.ManagedRedis != nil && redis.ManagedRedis.Sentinel.Enabled {
			return VariantRedisManagedSentinel
		}
		size := spec.Size
		if size == "" {
			size = apiv2.SizeDev
		}
		if size != apiv2.SizeDev {
			return VariantRedisManagedSentinel
		}
		return VariantRedisManagedStandalone
	}

	if len(spec.Redis) == 0 {
		selected[apiv2.DefaultInstanceName] = selectManaged(apiv2.RedisSpec{})
	}
	for name, redis := range spec.Redis {
		switch {
		case redis.ManagedRedis != nil && redis.ExternalRedis != nil:
			return backendSelectionFailure(RedisBackendSelectionCheck, "redis", name,
				"managedRedis and externalRedis are mutually exclusive")
		case redis.ExternalRedis != nil:
			selected[name] = VariantRedisExternal
		default:
			selected[name] = selectManaged(redis)
		}
	}
	return backendSelectionPass(RedisBackendSelectionCheck, selected)
}

func RunObjectStoreBackendSelectionCheck(ctx context.Context, spec *apiv2.WeightsAndBiasesSpec, env Env) Result {
	selected := map[string]VariantName{}
	if len(spec.ObjectStore) == 0 {
		selected[apiv2.DefaultInstanceName] = VariantObjectStoreManaged
	}
	for name, objectStore := range spec.ObjectStore {
		switch {
		case objectStore.ManagedObjectStore != nil && objectStore.ExternalObjectStore != nil:
			return backendSelectionFailure(ObjectStoreBackendSelectionCheck, "objectStore", name,
				"managedObjectStore and externalObjectStore are mutually exclusive")
		case objectStore.ExternalObjectStore == nil:
			selected[name] = VariantObjectStoreManaged
		default:
			provider := ""
			if !objectStore.ExternalObjectStore.Provider.IsZero() {
				if env.Resolve == nil {
					return Result{Check: ObjectStoreBackendSelectionCheck, Outcome: OutcomeUnknown,
						Message: "no value resolver configured for external object-store provider"}
				}
				var err error
				provider, err = env.Resolve(ctx, objectStore.ExternalObjectStore.Provider)
				if err != nil {
					return resolveFailure(ObjectStoreBackendSelectionCheck, fmt.Errorf("provider: %w", err))
				}
			}
			switch apiv2.ObjectStoreProvider(provider) {
			case "", apiv2.ObjectStoreProviderS3:
				selected[name] = VariantObjectStoreExternalS3
			case apiv2.ObjectStoreProviderGCS:
				selected[name] = VariantObjectStoreExternalGCS
			case apiv2.ObjectStoreProviderAzure:
				selected[name] = VariantObjectStoreExternalAzure
			default:
				return backendSelectionFailure(ObjectStoreBackendSelectionCheck, "objectStore", name,
					"externalObjectStore provider must be s3, gcs, or azure")
			}
		}
	}
	return backendSelectionPass(ObjectStoreBackendSelectionCheck, selected)
}

func RunClickHouseBackendSelectionCheck(ctx context.Context, spec *apiv2.WeightsAndBiasesSpec, env Env) Result {
	selected := map[string]VariantName{}
	if len(spec.ClickHouse) == 0 {
		selected[apiv2.DefaultInstanceName] = VariantClickHouseManaged
	}
	for name, clickHouse := range spec.ClickHouse {
		switch {
		case clickHouse.ManagedClickHouse != nil && clickHouse.ExternalClickHouse != nil:
			return backendSelectionFailure(ClickHouseBackendSelectionCheck, "clickhouse", name,
				"managedClickhouse and externalClickhouse are mutually exclusive")
		case clickHouse.ExternalClickHouse == nil:
			selected[name] = VariantClickHouseManaged
		default:
			replicated := ""
			if !clickHouse.ExternalClickHouse.Replicated.IsZero() {
				if env.Resolve == nil {
					return Result{Check: ClickHouseBackendSelectionCheck, Outcome: OutcomeUnknown,
						Message: "no value resolver configured for external ClickHouse replication mode"}
				}
				var err error
				replicated, err = env.Resolve(ctx, clickHouse.ExternalClickHouse.Replicated)
				if err != nil {
					return resolveFailure(ClickHouseBackendSelectionCheck, fmt.Errorf("replicated: %w", err))
				}
			}
			replicated = strings.TrimSpace(replicated)
			if replicated == "" {
				selected[name] = VariantClickHouseExternalNonReplicated
				continue
			}
			enabled, err := strconv.ParseBool(replicated)
			if err != nil {
				return backendSelectionFailure(ClickHouseBackendSelectionCheck, "clickhouse", name,
					"externalClickhouse replicated must be true or false")
			}
			if enabled {
				selected[name] = VariantClickHouseExternalReplicated
			} else {
				selected[name] = VariantClickHouseExternalNonReplicated
			}
		}
	}
	return backendSelectionPass(ClickHouseBackendSelectionCheck, selected)
}

func backendSelectionFailure(check, service, instance, message string) Result {
	return Result{
		Check:   check,
		Outcome: OutcomeFail,
		Message: fmt.Sprintf("spec.%s.%s: %s", service, instance, message),
	}
}

func backendSelectionPass(check string, selected map[string]VariantName) Result {
	instances := make([]string, 0, len(selected))
	for instance := range selected {
		instances = append(instances, instance)
	}
	sort.Strings(instances)
	parts := make([]string, 0, len(instances))
	for _, instance := range instances {
		parts = append(parts, fmt.Sprintf("%s=%s", instance, selected[instance]))
	}
	return Result{Check: check, Outcome: OutcomePass, Message: "selected backends: " + strings.Join(parts, ", ")}
}
