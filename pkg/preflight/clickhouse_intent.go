package preflight

import (
	"context"
	"fmt"
	"sort"
	"strings"

	apiv1 "github.com/wandb/operator/api/v1"
	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

type managedClickHouseIntent struct {
	instance string
	key      types.NamespacedName
}

// RunClickHouseIntentCheck verifies backend selection and ensures existing
// ClickHouseInstallation resources agree with the selected managed instances.
func RunClickHouseIntentCheck(ctx context.Context, spec *apiv2.WeightsAndBiasesSpec, env Env) Result {
	intents, problems := selectedClickHouseIntents(spec, env)
	if len(problems) > 0 {
		return NewResult(ClickHouseIntentCheck, OutcomeFail, strings.Join(problems, "; "))
	}
	if env.Reader == nil {
		return NewResult(ClickHouseIntentCheck, OutcomeSkipped, "cluster reads are not available")
	}

	resources := &unstructured.UnstructuredList{}
	resources.SetGroupVersionKind(schema.GroupVersionKind{
		Group: altinityInstallationGVK.Group, Version: altinityInstallationGVK.Version,
		Kind: altinityInstallationGVK.Kind + "List",
	})
	if err := env.Reader.List(ctx, resources); err != nil {
		if meta.IsNoMatchError(err) {
			return NewResult(ClickHouseIntentCheck, OutcomePass,
				"notice: the ClickHouseInstallation API is not served, so no existing managed ClickHouse resource can conflict; API availability is checked separately")
		}
		return NewResult(ClickHouseIntentCheck, OutcomeUnknown,
			fmt.Sprintf("list existing ClickHouseInstallation resources: %v", err))
	}

	expected := make(map[types.NamespacedName]managedClickHouseIntent, len(intents))
	for _, intent := range intents {
		expected[intent.key] = intent
	}
	found := make(map[types.NamespacedName]bool, len(intents))
	var conflicts []string
	for i := range resources.Items {
		resource := &resources.Items[i]
		key := types.NamespacedName{Namespace: resource.GetNamespace(), Name: resource.GetName()}
		intent, isExpected := expected[key]
		associated := clickHouseInstallationAssociatedWithCR(resource, env)

		switch {
		case isExpected && !associated:
			conflicts = append(conflicts, fmt.Sprintf(
				"ClickHouseInstallation %s matches managed instance %q but is not associated with this CR",
				key.String(), intent.instance))
		case isExpected && resource.GetDeletionTimestamp() != nil:
			conflicts = append(conflicts, fmt.Sprintf(
				"ClickHouseInstallation %s for managed instance %q is terminating", key.String(), intent.instance))
		case isExpected:
			found[key] = true
		case associated:
			conflicts = append(conflicts, fmt.Sprintf(
				"ClickHouseInstallation %s is associated with this CR but no managed ClickHouse instance selects it",
				key.String()))
		}
	}

	if len(conflicts) > 0 {
		sort.Strings(conflicts)
		return NewResult(ClickHouseIntentCheck, OutcomeFail,
			"ClickHouse backend intent conflicts with existing resources: "+strings.Join(conflicts, "; "))
	}

	var existing []string
	for key := range found {
		existing = append(existing, key.String())
	}
	sort.Strings(existing)
	if len(existing) > 0 {
		return NewResult(ClickHouseIntentCheck, OutcomePass,
			"ClickHouse backend intent matches existing managed resource(s): "+strings.Join(existing, ", "))
	}
	return NewResult(ClickHouseIntentCheck, OutcomePass,
		"ClickHouse backend intent is internally consistent and no conflicting managed resources exist")
}

func selectedClickHouseIntents(
	spec *apiv2.WeightsAndBiasesSpec,
	env Env,
) ([]managedClickHouseIntent, []string) {
	if spec == nil || len(spec.ClickHouse) == 0 {
		return nil, []string{"spec.clickhouse must contain at least one instance"}
	}
	if env.CRName == "" || env.Namespace == "" {
		return nil, []string{"cannot compare ClickHouse intent because the CR name or namespace is empty"}
	}

	instances := make([]string, 0, len(spec.ClickHouse))
	for instance := range spec.ClickHouse {
		instances = append(instances, instance)
	}
	sort.Strings(instances)

	var intents []managedClickHouseIntent
	var problems []string
	seen := map[types.NamespacedName]string{}
	for _, instance := range instances {
		configured := spec.ClickHouse[instance]
		path := fmt.Sprintf("spec.clickhouse.%s", instance)
		switch {
		case configured.ManagedClickHouse != nil && configured.ExternalClickHouse != nil:
			problems = append(problems, path+" must select exactly one backend; both managedClickhouse and externalClickhouse are set")
		case configured.ManagedClickHouse == nil && configured.ExternalClickHouse == nil:
			problems = append(problems, path+" must select exactly one backend; neither managedClickhouse nor externalClickhouse is set")
		case configured.ManagedClickHouse != nil:
			managed := configured.ManagedClickHouse
			namespace := managed.Namespace
			if namespace == "" {
				namespace = env.Namespace
			}
			name := managed.Name
			if name == "" {
				name = altinity.DefaultSpecName(env.CRName, instance)
			}
			if strings.TrimSpace(namespace) != namespace || strings.TrimSpace(name) != name || namespace == "" || name == "" {
				problems = append(problems, path+" resolves to an empty or whitespace-padded ClickHouseInstallation name or namespace")
				continue
			}
			key := types.NamespacedName{Namespace: namespace, Name: name}
			if previous, duplicate := seen[key]; duplicate {
				problems = append(problems, fmt.Sprintf("%s and spec.clickhouse.%s select the same ClickHouseInstallation %s",
					path, previous, key.String()))
				continue
			}
			seen[key] = instance
			intents = append(intents, managedClickHouseIntent{instance: instance, key: key})
		}
	}
	return intents, problems
}

func clickHouseInstallationAssociatedWithCR(resource *unstructured.Unstructured, env Env) bool {
	labels := resource.GetLabels()
	if labels[common.WandbNameLabel] == env.CRName &&
		labels[common.WandbNamespaceLabel] == env.Namespace &&
		labels[common.WandbComponentLabel] == altinity.ClickhouseModuleName {
		return true
	}
	for _, owner := range resource.GetOwnerReferences() {
		if (owner.APIVersion == apiv1.GroupVersion.String() || owner.APIVersion == apiv2.GroupVersion.String()) &&
			owner.Kind == "WeightsAndBiases" && owner.Name == env.CRName &&
			(owner.UID == "" || env.CRUID == "" || owner.UID == env.CRUID) {
			return true
		}
	}
	return false
}
