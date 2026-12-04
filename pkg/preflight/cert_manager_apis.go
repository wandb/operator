package preflight

import (
	"context"
	"fmt"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

const certManagerAPIVersion = "cert-manager.io/v1"

var requiredCertManagerResources = []struct {
	name string
	kind string
}{
	{name: "certificates", kind: "Certificate"},
	{name: "issuers", kind: "Issuer"},
	{name: "clusterissuers", kind: "ClusterIssuer"},
}

// RunCertManagerAPIsCheck verifies that the cert-manager CRDs required by the
// operator chart and supported TLS configurations are served by the API server.
func RunCertManagerAPIsCheck(_ context.Context, _ *apiv2.WeightsAndBiasesSpec, env Env) Result {
	if env.Discovery == nil {
		return NewResult(CertManagerAPIsCheck, OutcomeUnknown,
			"no Kubernetes discovery client available")
	}

	resources, err := env.Discovery.ServerResourcesForGroupVersion(certManagerAPIVersion)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return NewResult(CertManagerAPIsCheck, OutcomeFail,
				fmt.Sprintf("cert-manager API %s is not served; install cert-manager and its CRDs", certManagerAPIVersion))
		}
		return NewResult(CertManagerAPIsCheck, OutcomeUnknown,
			fmt.Sprintf("discover %s: %v", certManagerAPIVersion, err))
	}
	if resources == nil {
		return NewResult(CertManagerAPIsCheck, OutcomeUnknown,
			fmt.Sprintf("discovery returned no resources for %s", certManagerAPIVersion))
	}

	served := make(map[string]string, len(resources.APIResources))
	for _, resource := range resources.APIResources {
		served[resource.Name] = resource.Kind
	}

	missing := make([]string, 0, len(requiredCertManagerResources))
	for _, required := range requiredCertManagerResources {
		if served[required.name] != required.kind {
			missing = append(missing, required.kind)
		}
	}
	if len(missing) > 0 {
		return NewResult(CertManagerAPIsCheck, OutcomeFail,
			fmt.Sprintf("cert-manager API %s does not serve required resources: %s; install or repair the cert-manager CRDs",
				certManagerAPIVersion, strings.Join(missing, ", ")))
	}

	return NewResult(CertManagerAPIsCheck, OutcomePass,
		fmt.Sprintf("cert-manager API %s serves Certificate, Issuer, and ClusterIssuer", certManagerAPIVersion))
}
