package preflight

import (
	"context"

	apiv2 "github.com/wandb/operator/api/v2"
)

const gatewayAPIVersion = "gateway.networking.k8s.io/v1"

var requiredGatewayAPIResources = []apiResourceRequirement{
	{name: "gateways", kind: "Gateway"},
	{name: "httproutes", kind: "HTTPRoute"},
}

// RunGatewayAPIsCheck verifies that the stable Gateway API resources used by
// the operator are served when the CR selects Gateway networking.
func RunGatewayAPIsCheck(_ context.Context, spec *apiv2.NetworkingSpec, env Env) Result {
	if spec.Mode != apiv2.NetworkingModeGatewayAPI {
		return NewResult(GatewayAPIsCheck, OutcomeSkipped, "Gateway API networking is not selected")
	}

	return checkDiscoveredAPIResources(
		GatewayAPIsCheck,
		env.Discovery,
		gatewayAPIVersion,
		requiredGatewayAPIResources,
		"install or repair the Gateway API standard-channel CRDs",
	)
}
