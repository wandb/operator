package preflight

import (
	"context"
	"fmt"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
)

func RunNetworkingSelectionCheck(_ context.Context, spec *apiv2.WeightsAndBiasesSpec, _ Env) Result {
	networking := spec.Networking
	switch networking.Mode {
	case apiv2.NetworkingModeNone:
		return networkingSelectionPass(VariantNetworkingNone)
	case apiv2.NetworkingModeIngress:
		if networking.GatewayAPI != nil {
			return networkingSelectionFailure("gatewayAPI must not be set when mode is ingress")
		}
		if networking.Ingress == nil {
			return networkingSelectionFailure("ingress is required when mode is ingress")
		}
		if networking.Ingress.IngressClassName == nil || strings.TrimSpace(*networking.Ingress.IngressClassName) == "" {
			return networkingSelectionFailure("ingress.ingressClassName is required when mode is ingress")
		}
		if networking.Ingress.Managed == nil || *networking.Ingress.Managed {
			return networkingSelectionPass(VariantNetworkingManagedIngress)
		}
		return networkingSelectionPass(VariantNetworkingExistingIngress)
	case apiv2.NetworkingModeGatewayAPI:
		if networking.Ingress != nil {
			return networkingSelectionFailure("ingress must not be set when mode is gateway")
		}
		if networking.GatewayAPI == nil {
			return networkingSelectionFailure("gatewayAPI is required when mode is gateway")
		}
		gateway := networking.GatewayAPI.Gateway
		if gateway.Managed {
			if gateway.GatewayClassName == nil || strings.TrimSpace(*gateway.GatewayClassName) == "" {
				return networkingSelectionFailure("gatewayAPI.gateway.gatewayClassName is required for a managed Gateway")
			}
			if gateway.GatewayRef != nil {
				return networkingSelectionFailure("gatewayAPI.gateway.gatewayRef must not be set for a managed Gateway")
			}
			return networkingSelectionPass(VariantNetworkingManagedGateway)
		}
		if gateway.GatewayRef == nil {
			return networkingSelectionFailure("gatewayAPI.gateway.gatewayRef is required for an existing Gateway")
		}
		if strings.TrimSpace(gateway.GatewayRef.Name) == "" {
			return networkingSelectionFailure("gatewayAPI.gateway.gatewayRef.name is required for an existing Gateway")
		}
		return networkingSelectionPass(VariantNetworkingExistingGateway)
	default:
		return networkingSelectionFailure(fmt.Sprintf("mode %q must be none, ingress, or gateway", networking.Mode))
	}
}

func networkingSelectionPass(variant VariantName) Result {
	return Result{
		Check:   NetworkingSelectionCheck,
		Outcome: OutcomePass,
		Message: "selected networking: " + string(variant),
	}
}

func networkingSelectionFailure(message string) Result {
	return Result{
		Check:   NetworkingSelectionCheck,
		Outcome: OutcomeFail,
		Message: "spec.networking: " + message,
	}
}
