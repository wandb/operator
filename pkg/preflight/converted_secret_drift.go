package preflight

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	apiv2 "github.com/wandb/operator/api/v2"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// Keep in sync with internal/controller.WeightsAndBiasesFieldManager. Importing
// the controller package here would create a controller -> preflight cycle.
const convertedSecretFieldManager = "weightsandbiases-controller"

var convertedSecretComponents = []string{"bucket", "clickhouse", "mysql", "oidc", "redis"}

// RunConvertedSecretDriftCheck reports hand-managed data in conversion-owned
// Secrets without reading Secret values into the result.
func RunConvertedSecretDriftCheck(
	ctx context.Context,
	spec *apiv2.WeightsAndBiasesSpec,
	env Env,
) Result {
	if spec == nil {
		return NewResult(ConvertedSecretDriftCheck, OutcomeUnknown, "candidate spec is not available")
	}
	if env.Reader == nil {
		return NewResult(ConvertedSecretDriftCheck, OutcomeSkipped, "cluster reads are not available")
	}
	if env.CRName == "" || env.Namespace == "" {
		return NewResult(ConvertedSecretDriftCheck, OutcomeFail,
			"metadata.name and metadata.namespace are required to inspect converted Secrets")
	}

	expectedKeys := expectedConvertedSecretKeys(spec, env.CRName, env.Namespace)
	var problems []string
	found := 0
	for _, component := range convertedSecretComponents {
		name := env.CRName + "-" + component + "-converted"
		key := types.NamespacedName{Namespace: env.Namespace, Name: name}
		secret := &corev1.Secret{}
		if err := env.Reader.Get(ctx, key, secret); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return NewResult(ConvertedSecretDriftCheck, OutcomeUnknown,
				fmt.Sprintf("read converted Secret %s: %v", key.String(), err))
		}
		found++

		for _, dataKey := range sortedSecretDataKeys(secret.Data) {
			if !expectedKeys[name][dataKey] {
				problems = append(problems, fmt.Sprintf(
					"Secret %s contains unreferenced key %q that a conversion rerun may remove",
					key.String(), dataKey))
			}
		}

		lastManagers, err := lastSecretDataKeyManagers(secret.ManagedFields)
		if err != nil {
			return NewResult(ConvertedSecretDriftCheck, OutcomeUnknown,
				fmt.Sprintf("inspect managed fields for converted Secret %s: %v", key.String(), err))
		}
		for _, dataKey := range sortedExpectedDataKeys(expectedKeys[name]) {
			if _, exists := secret.Data[dataKey]; !exists {
				continue
			}
			managers := lastManagers[dataKey]
			for _, manager := range managers {
				if manager == "" || manager == convertedSecretFieldManager {
					continue
				}
				problems = append(problems, fmt.Sprintf(
					"Secret %s key %q was last managed by %q instead of %q; a conversion rerun may replace its value",
					key.String(), dataKey, manager, convertedSecretFieldManager))
			}
		}
	}

	problems = uniqueSorted(problems)
	if len(problems) > 0 {
		return NewResult(ConvertedSecretDriftCheck, OutcomePass,
			"warning: "+strings.Join(problems, "; ")+". Move hand-managed data to a separate Secret and update the CR references before rerunning conversion")
	}
	if found == 0 {
		return NewResult(ConvertedSecretDriftCheck, OutcomePass, "no converted Secrets were found")
	}
	return NewResult(ConvertedSecretDriftCheck, OutcomePass,
		fmt.Sprintf("no hand-managed drift was found in %d converted Secret(s)", found))
}

func expectedConvertedSecretKeys(
	spec *apiv2.WeightsAndBiasesSpec,
	crName, namespace string,
) map[string]map[string]bool {
	expected := make(map[string]map[string]bool, len(convertedSecretComponents))
	for _, component := range convertedSecretComponents {
		expected[crName+"-"+component+"-converted"] = map[string]bool{}
	}
	for _, reference := range collectSecretReferences(spec) {
		if reference.namespace != "" && reference.namespace != namespace {
			continue
		}
		keys, converted := expected[reference.name]
		if !converted {
			continue
		}
		for _, key := range reference.keys {
			if key.name != "" {
				keys[key.name] = true
			}
		}
	}
	return expected
}

func sortedSecretDataKeys(data map[string][]byte) []string {
	keys := make([]string, 0, len(data))
	for key := range data {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func sortedExpectedDataKeys(expected map[string]bool) []string {
	keys := make([]string, 0, len(expected))
	for key := range expected {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

type secretDataFieldManager struct {
	manager string
	time    time.Time
	hasTime bool
}

func lastSecretDataKeyManagers(entries []metav1.ManagedFieldsEntry) (map[string][]string, error) {
	touches := map[string][]secretDataFieldManager{}
	for _, entry := range entries {
		if entry.FieldsV1 == nil || len(entry.FieldsV1.Raw) == 0 {
			continue
		}
		fields := map[string]any{}
		if err := json.Unmarshal(entry.FieldsV1.Raw, &fields); err != nil {
			return nil, fmt.Errorf("decode managed fields for manager %q: %w", entry.Manager, err)
		}
		data, ok := fields["f:data"].(map[string]any)
		if !ok {
			continue
		}
		for field := range data {
			if !strings.HasPrefix(field, "f:") {
				continue
			}
			touch := secretDataFieldManager{manager: entry.Manager}
			if entry.Time != nil {
				touch.time = entry.Time.Time
				touch.hasTime = true
			}
			key := strings.TrimPrefix(field, "f:")
			touches[key] = append(touches[key], touch)
		}
	}

	last := make(map[string][]string, len(touches))
	for key, keyTouches := range touches {
		latestTime, hasLatestTime := time.Time{}, false
		for _, touch := range keyTouches {
			if touch.hasTime && (!hasLatestTime || touch.time.After(latestTime)) {
				latestTime, hasLatestTime = touch.time, true
			}
		}
		seen := map[string]bool{}
		for _, touch := range keyTouches {
			if hasLatestTime && (!touch.hasTime || !touch.time.Equal(latestTime)) {
				continue
			}
			if !seen[touch.manager] {
				last[key] = append(last[key], touch.manager)
				seen[touch.manager] = true
			}
		}
		sort.Strings(last[key])
	}
	return last, nil
}
