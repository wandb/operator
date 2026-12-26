package legacypending

import (
	"fmt"
	"reflect"
	"sort"

	corev1 "k8s.io/api/core/v1"

	apiv2 "github.com/wandb/operator/api/v2"
)

const (
	// ClickHouseReplicatedEnv is the v1 environment setting promoted to the typed replication field.
	ClickHouseReplicatedEnv = "WF_CLICKHOUSE_REPLICATED"
	// ClickHouseReplicatedClusterEnv is the v1 environment setting promoted to the typed cluster field.
	ClickHouseReplicatedClusterEnv = "WF_CLICKHOUSE_REPLICATED_CLUSTER"
)

// ResolveDatastoreEnv applies the reconciler's datastore-wide legacy override precedence.
func ResolveDatastoreEnv(
	overrides map[string]apiv2.LegacyOverrides,
	name string,
) (corev1.EnvVar, bool, error) {
	var globalEnv corev1.EnvVar
	var globalSet bool
	var appEnv corev1.EnvVar
	var appSet bool
	var appSrc string
	for _, key := range sortedLegacyKeys(overrides) {
		for _, env := range overrides[key].Env {
			if env.Name != name || (env.Value == "" && env.ValueFrom == nil) {
				continue
			}
			if key == apiv2.LegacyOverridesGlobalKey {
				if !globalSet {
					globalEnv, globalSet = env, true
				}
				continue
			}
			if appSet && !sameEnvBody(env, appEnv) {
				return corev1.EnvVar{}, false, fmt.Errorf(
					"legacyOverrides: %s at %q conflicts with %q; ClickHouse replication is a "+
						"property of the datastore, so every application must agree",
					name, appSrc, key)
			}
			appEnv, appSet, appSrc = env, true, key
		}
	}
	switch {
	case appSet:
		return appEnv, true, nil
	case globalSet:
		return globalEnv, true, nil
	default:
		return corev1.EnvVar{}, false, nil
	}
}

// ProjectClickHouseLegacyOverrides applies reconcile-time ClickHouse mappings to a read-only preflight copy.
func ProjectClickHouseLegacyOverrides(spec *apiv2.WeightsAndBiasesSpec, crName string) (bool, error) {
	if spec == nil || len(spec.Wandb.LegacyOverrides) == 0 {
		return false, nil
	}
	instance, ok := spec.ClickHouse[apiv2.DefaultInstanceName]
	if !ok || instance.ExternalClickHouse == nil {
		return false, nil
	}
	conn := instance.ExternalClickHouse
	changed := false

	replicated, found, err := ResolveDatastoreEnv(spec.Wandb.LegacyOverrides, ClickHouseReplicatedEnv)
	if err != nil {
		return false, err
	}
	if found {
		changed = projectLegacyEnvValue(&conn.Replicated, replicated, true,
			ClickHouseConvertedSecretName(crName)) || changed
	}

	cluster, found, err := ResolveDatastoreEnv(spec.Wandb.LegacyOverrides, ClickHouseReplicatedClusterEnv)
	if err != nil {
		return false, err
	}
	if found {
		changed = projectLegacyEnvValue(&conn.ClusterName, cluster, false,
			ClickHouseConvertedSecretName(crName)) || changed
	}

	if changed {
		instance.ExternalClickHouse = conn
		spec.ClickHouse[apiv2.DefaultInstanceName] = instance
	}
	return changed, nil
}

// ClickHouseConvertedSecretName returns the Secret name used by legacy ClickHouse migration.
func ClickHouseConvertedSecretName(crName string) string {
	return fmt.Sprintf("%s-clickhouse-converted", crName)
}

func projectLegacyEnvValue(
	target *apiv2.ValueOrSecret,
	env corev1.EnvVar,
	overrideConversionDerived bool,
	convertedSecretName string,
) bool {
	isLiteral := env.ValueFrom == nil && env.Value != ""
	hasSecretRef := env.ValueFrom != nil && env.ValueFrom.SecretKeyRef != nil
	if !isLiteral && !hasSecretRef {
		return false
	}
	if !overrideConversionDerived && !target.IsZero() {
		return false
	}
	if overrideConversionDerived {
		if ref := target.SecretKeyRef(); ref != nil && ref.Name != convertedSecretName {
			return false
		}
	}
	if hasSecretRef {
		*target = apiv2.ValueFromSelector(*env.ValueFrom.SecretKeyRef.DeepCopy())
	} else {
		*target = apiv2.LiteralValue(env.Value)
	}
	return true
}

func sameEnvBody(a, b corev1.EnvVar) bool {
	return a.Value == b.Value && reflect.DeepEqual(a.ValueFrom, b.ValueFrom)
}

func sortedLegacyKeys(overrides map[string]apiv2.LegacyOverrides) []string {
	keys := make([]string, 0, len(overrides))
	for key := range overrides {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
