package preflight

import (
	"context"
	"fmt"
	"sort"
	"strings"

	apiv1 "github.com/wandb/operator/api/v1"
	apiv2 "github.com/wandb/operator/api/v2"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// RunLegacyCRTakeoverCheck blocks a v2 install until the user acknowledges
// that an existing v1 CR is converted and taken over immediately.
func RunLegacyCRTakeoverCheck(
	ctx context.Context,
	spec *apiv2.WeightsAndBiasesSpec,
	env Env,
) Result {
	if spec == nil {
		return NewResult(LegacyCRTakeoverCheck, OutcomeUnknown, "candidate spec is not available")
	}

	var legacyCRs []string
	if env.ConvertedFromV1 {
		if env.CRName == "" || env.Namespace == "" {
			return NewResult(LegacyCRTakeoverCheck, OutcomeUnknown,
				"metadata.name and metadata.namespace are required to identify the legacy v1 CR")
		}
		legacyCRs = append(legacyCRs, client.ObjectKey{Namespace: env.Namespace, Name: env.CRName}.String())
	} else {
		if env.Reader == nil {
			return NewResult(LegacyCRTakeoverCheck, OutcomeUnknown,
				"cluster reads are not available; cannot determine whether a legacy v1 CR will be taken over")
		}
		if env.Namespace == "" {
			return NewResult(LegacyCRTakeoverCheck, OutcomeUnknown,
				"metadata.namespace is required to look for live v1 CRs")
		}

		resources := &unstructured.UnstructuredList{}
		resources.SetGroupVersionKind(apiv1.GroupVersion.WithKind("WeightsAndBiasesList"))
		if err := env.Reader.List(ctx, resources, client.InNamespace(env.Namespace)); err != nil {
			if meta.IsNoMatchError(err) {
				return NewResult(LegacyCRTakeoverCheck, OutcomePass, "no existing v1 CR was found")
			}
			return NewResult(LegacyCRTakeoverCheck, OutcomeUnknown,
				fmt.Sprintf("list live v1 WeightsAndBiases CRs in namespace %s: %v", env.Namespace, err))
		}

		for i := range resources.Items {
			resource := &resources.Items[i]
			legacyDetected, err := hasLegacyV1Source(resource)
			if err != nil {
				return NewResult(LegacyCRTakeoverCheck, OutcomeUnknown,
					fmt.Sprintf("inspect live v1 WeightsAndBiases CR %s/%s: %v",
						resource.GetNamespace(), resource.GetName(), err))
			}
			if legacyDetected {
				legacyCRs = append(legacyCRs,
					client.ObjectKey{Namespace: resource.GetNamespace(), Name: resource.GetName()}.String())
			}
		}
	}

	if len(legacyCRs) == 0 {
		return NewResult(LegacyCRTakeoverCheck, OutcomePass,
			"no existing legacy-backed v1 CR was found")
	}

	sort.Strings(legacyCRs)
	targets := strings.Join(legacyCRs, ", ")
	resourceNoun := "CR"
	reviewInstruction := "Review the converted v2 CR"
	confirmInstruction := "confirm the converted v2 CR"
	if len(legacyCRs) > 1 {
		resourceNoun = "CRs"
		reviewInstruction = "Review each converted v2 CR"
		confirmInstruction = "confirm each converted v2 CR"
	}
	if !env.LegacyCRTakeoverAcknowledged {
		return NewResult(LegacyCRTakeoverCheck, OutcomeFail, fmt.Sprintf(
			"existing apps.wandb.com/v1 WeightsAndBiases %s %s will be converted and taken over immediately when the v2 operator is installed; v1 and v2 workloads may overlap during migration. %s, then rerun with --acknowledge-legacy-takeover",
			resourceNoun, targets, reviewInstruction))
	}

	return NewResult(LegacyCRTakeoverCheck, OutcomePass, fmt.Sprintf(
		"notice: acknowledged immediate conversion and takeover of existing apps.wandb.com/v1 WeightsAndBiases %s %s; %s and migration capacity before installing the v2 operator",
		resourceNoun, targets, confirmInstruction))
}

// A v2 object can be served through the v1 conversion endpoint. Only preserved
// v1 source data or a v1 managed-fields entry proves that takeover applies.
func hasLegacyV1Source(resource *unstructured.Unstructured) (bool, error) {
	annotations := resource.GetAnnotations()
	if annotations[apiv1.V1ChartAnnotation] != "" || annotations[apiv1.V1ValuesAnnotation] != "" {
		return true, nil
	}

	for _, field := range []string{"chart", "values"} {
		value, found, err := unstructured.NestedFieldNoCopy(resource.Object, "spec", field)
		if err != nil {
			return false, fmt.Errorf("read spec.%s: %w", field, err)
		}
		if !found || value == nil {
			continue
		}
		object, ok := value.(map[string]any)
		if !ok || len(object) > 0 {
			return true, nil
		}
	}

	for _, managedField := range resource.GetManagedFields() {
		if managedField.APIVersion == apiv1.GroupVersion.String() {
			return true, nil
		}
	}
	return false, nil
}
