package preflight

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	apiv1 "github.com/wandb/operator/api/v1"
	apiv2 "github.com/wandb/operator/api/v2"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

const (
	legacyClickHouseReplicated        = "WF_CLICKHOUSE_REPLICATED"
	legacyClickHouseReplicatedCluster = "WF_CLICKHOUSE_REPLICATED_CLUSTER"
)

type legacyEnvSetting struct {
	name string
	path string
}

// RunLegacySettingsParityCheck reports v1 settings that need legacyOverrides
// so migration does not silently remove behavior from the generated workloads.
func RunLegacySettingsParityCheck(
	ctx context.Context,
	spec *apiv2.WeightsAndBiasesSpec,
	env Env,
) Result {
	if spec == nil {
		return NewResult(LegacySettingsParityCheck, OutcomeUnknown, "candidate spec is not available")
	}

	values, source, result := legacyValuesForParity(ctx, env)
	if result != nil {
		return *result
	}
	if len(values) == 0 {
		return NewResult(LegacySettingsParityCheck, OutcomePass,
			fmt.Sprintf("no legacy v1 settings require parity review%s", legacyParitySourceSuffix(source)))
	}

	settings, err := collectLegacyEnvSettings(values)
	if err != nil {
		return NewResult(LegacySettingsParityCheck, OutcomeUnknown,
			fmt.Sprintf("inspect legacy v1 settings%s: %v", legacyParitySourceSuffix(source), err))
	}
	preserved := legacyOverrideEnvCounts(spec.Wandb.LegacyOverrides)
	var missing []string
	var oidcGroupSettings []string
	for _, setting := range settings {
		if legacyOIDCGroupSetting(setting.name) {
			oidcGroupSettings = append(oidcGroupSettings, setting.path)
		}
		if preserved[setting.name] > 0 {
			preserved[setting.name]--
			continue
		}
		if legacySettingHandledByV2(spec, setting.name) {
			continue
		}
		missing = append(missing, setting.path)
	}
	oidcGroupSettings = append(oidcGroupSettings, structuredOIDCGroupSettings(values)...)
	missing = sortedUniqueStrings(missing)
	oidcGroupSettings = sortedUniqueStrings(oidcGroupSettings)

	var warnings []string
	if len(missing) > 0 {
		warnings = append(warnings, fmt.Sprintf(
			"legacy setting(s) are not represented in the candidate v2 CR: %s; add equivalent Env entries under spec.wandb.legacyOverrides before migrating",
			strings.Join(missing, ", ")))
	}
	if len(oidcGroupSettings) > 0 {
		warnings = append(warnings, fmt.Sprintf(
			"OIDC group-mapping setting(s) %s have no first-class v2 fields; keep their equivalent environment variables in spec.wandb.legacyOverrides and verify group-to-team behavior after migration",
			strings.Join(oidcGroupSettings, ", ")))
	}
	if len(warnings) > 0 {
		return NewResult(LegacySettingsParityCheck, OutcomePass, "warning: "+strings.Join(warnings, "; "))
	}

	return NewResult(LegacySettingsParityCheck, OutcomePass,
		fmt.Sprintf("legacy v1 environment settings are represented in the candidate v2 CR%s", legacyParitySourceSuffix(source)))
}

func legacyValuesForParity(ctx context.Context, env Env) (map[string]any, string, *Result) {
	if env.LegacyV1ValuesJSON != "" {
		values := map[string]any{}
		if err := json.Unmarshal([]byte(env.LegacyV1ValuesJSON), &values); err != nil {
			result := NewResult(LegacySettingsParityCheck, OutcomeUnknown,
				fmt.Sprintf("decode %s annotation: %v", apiv1.V1ValuesAnnotation, err))
			return nil, "", &result
		}
		return values, "candidate annotation", nil
	}
	if env.Reader == nil {
		result := NewResult(LegacySettingsParityCheck, OutcomeSkipped,
			"no local v1 conversion values are present and cluster reads are not available")
		return nil, "", &result
	}
	if env.CRName == "" || env.Namespace == "" {
		result := NewResult(LegacySettingsParityCheck, OutcomeUnknown,
			"metadata.name and metadata.namespace are required to look for a live v1 CR")
		return nil, "", &result
	}

	legacy := &unstructured.Unstructured{}
	legacy.SetGroupVersionKind(apiv1.GroupVersion.WithKind("WeightsAndBiases"))
	key := types.NamespacedName{Namespace: env.Namespace, Name: env.CRName}
	if err := env.Reader.Get(ctx, key, legacy); err != nil {
		if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
			return nil, "", nil
		}
		result := NewResult(LegacySettingsParityCheck, OutcomeUnknown,
			fmt.Sprintf("read live v1 WeightsAndBiases CR %s: %v", key.String(), err))
		return nil, "", &result
	}
	values, found, err := unstructured.NestedMap(legacy.Object, "spec", "values")
	if err != nil {
		result := NewResult(LegacySettingsParityCheck, OutcomeUnknown,
			fmt.Sprintf("read spec.values from live v1 WeightsAndBiases CR %s: %v", key.String(), err))
		return nil, "", &result
	}
	if !found {
		return nil, "live v1 CR", nil
	}
	return values, "live v1 CR", nil
}

func collectLegacyEnvSettings(values map[string]any) ([]legacyEnvSetting, error) {
	sections := make([]string, 0, len(values))
	for section := range values {
		sections = append(sections, section)
	}
	sort.Strings(sections)

	var settings []legacyEnvSetting
	for _, section := range sections {
		sectionMap, ok := values[section].(map[string]any)
		if !ok {
			continue
		}
		effective := map[string]string{}
		for _, source := range []string{"extraEnv", "env"} {
			raw, found := sectionMap[source]
			if !found {
				continue
			}
			envMap, ok := raw.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("spec.values.%s.%s must be an object", section, source)
			}
			for name := range envMap {
				effective[name] = fmt.Sprintf("spec.values.%s.%s.%s", section, source, name)
			}
		}
		names := make([]string, 0, len(effective))
		for name := range effective {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			settings = append(settings, legacyEnvSetting{name: name, path: effective[name]})
		}
	}
	return settings, nil
}

func legacyOverrideEnvCounts(overrides map[string]apiv2.LegacyOverrides) map[string]int {
	counts := map[string]int{}
	for _, override := range overrides {
		for _, env := range override.Env {
			if env.Name != "" {
				counts[env.Name]++
			}
		}
	}
	return counts
}

func legacySettingHandledByV2(spec *apiv2.WeightsAndBiasesSpec, name string) bool {
	clickHouse, configured := spec.ClickHouse[apiv2.DefaultInstanceName]
	if !configured {
		return false
	}
	if clickHouse.ManagedClickHouse != nil {
		return name == legacyClickHouseReplicated || name == legacyClickHouseReplicatedCluster
	}
	if clickHouse.ExternalClickHouse == nil {
		return false
	}
	switch name {
	case legacyClickHouseReplicated:
		return !clickHouse.ExternalClickHouse.Replicated.IsZero()
	case legacyClickHouseReplicatedCluster:
		return !clickHouse.ExternalClickHouse.ClusterName.IsZero()
	default:
		return false
	}
}

func legacyOIDCGroupSetting(name string) bool {
	upper := strings.ToUpper(name)
	return strings.Contains(upper, "OIDC") && strings.Contains(upper, "GROUP")
}

func structuredOIDCGroupSettings(values map[string]any) []string {
	oidc, found, err := unstructured.NestedMap(values, "global", "auth", "oidc")
	if err != nil || !found {
		return nil
	}
	var paths []string
	for key := range oidc {
		lower := strings.ToLower(key)
		if strings.Contains(lower, "group") || strings.Contains(lower, "team") {
			paths = append(paths, "spec.values.global.auth.oidc."+key)
		}
	}
	return paths
}

func sortedUniqueStrings(values []string) []string {
	seen := make(map[string]bool, len(values))
	unique := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		unique = append(unique, value)
	}
	sort.Strings(unique)
	return unique
}

func legacyParitySourceSuffix(source string) string {
	if source == "" {
		return ""
	}
	return " from " + source
}
