package preflight

import (
	"fmt"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

type apiResourceRequirement struct {
	name string
	kind string
}

func checkDiscoveredAPIResources(
	check string,
	discovery KubernetesDiscovery,
	groupVersion string,
	requirements []apiResourceRequirement,
	remediation string,
) Result {
	if discovery == nil {
		return NewResult(check, OutcomeUnknown, "no Kubernetes discovery client available")
	}

	resources, err := discovery.ServerResourcesForGroupVersion(groupVersion)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return NewResult(check, OutcomeFail,
				fmt.Sprintf("API %s is not served; %s", groupVersion, remediation))
		}
		return NewResult(check, OutcomeUnknown, fmt.Sprintf("discover %s: %v", groupVersion, err))
	}
	if resources == nil {
		return NewResult(check, OutcomeUnknown,
			fmt.Sprintf("discovery returned no resources for %s", groupVersion))
	}

	served := make(map[string]string, len(resources.APIResources))
	for _, resource := range resources.APIResources {
		served[resource.Name] = resource.Kind
	}

	missing := make([]string, 0, len(requirements))
	kinds := make([]string, 0, len(requirements))
	for _, required := range requirements {
		kinds = append(kinds, required.kind)
		if served[required.name] != required.kind {
			missing = append(missing, required.kind)
		}
	}
	if len(missing) > 0 {
		return NewResult(check, OutcomeFail,
			fmt.Sprintf("API %s does not serve required resources: %s; %s",
				groupVersion, strings.Join(missing, ", "), remediation))
	}

	return NewResult(check, OutcomePass,
		fmt.Sprintf("API %s serves %s", groupVersion, formatResourceKinds(kinds)))
}

func formatResourceKinds(kinds []string) string {
	switch len(kinds) {
	case 0:
		return "the required resources"
	case 1:
		return kinds[0]
	case 2:
		return kinds[0] + " and " + kinds[1]
	default:
		return strings.Join(kinds[:len(kinds)-1], ", ") + ", and " + kinds[len(kinds)-1]
	}
}
