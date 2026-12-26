package preflight

import (
	"context"

	apiv2 "github.com/wandb/operator/api/v2"
)

const certManagerAPIVersion = "cert-manager.io/v1"

var requiredCertManagerResources = []apiResourceRequirement{
	{name: "certificates", kind: "Certificate"},
	{name: "issuers", kind: "Issuer"},
	{name: "clusterissuers", kind: "ClusterIssuer"},
}

// RunCertManagerAPIsCheck verifies that the cert-manager CRDs required by the
// operator chart and supported TLS configurations are served by the API server.
func RunCertManagerAPIsCheck(_ context.Context, _ *apiv2.WeightsAndBiasesSpec, env Env) Result {
	return checkDiscoveredAPIResources(
		CertManagerAPIsCheck,
		env.Discovery,
		certManagerAPIVersion,
		requiredCertManagerResources,
		"install or repair cert-manager and its CRDs",
	)
}
