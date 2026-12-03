package preflight

import (
	"context"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
)

func RunNetworkingTLSSelectionCheck(_ context.Context, spec *apiv2.WeightsAndBiasesSpec, _ Env) Result {
	tls := spec.Networking.TLS
	if tls == nil {
		return networkingTLSSelectionPass(VariantNetworkingTLSDisabled)
	}

	secretName := strings.TrimSpace(tls.SecretName)
	if secretName != tls.SecretName {
		return networkingTLSSelectionFailure("secretName must not contain leading or trailing whitespace")
	}
	if tls.CertManager == nil {
		if secretName == "" {
			return networkingTLSSelectionPass(VariantNetworkingTLSDisabled)
		}
		return networkingTLSSelectionPass(VariantNetworkingTLSExistingSecret)
	}

	issuer := strings.TrimSpace(tls.CertManager.Issuer)
	clusterIssuer := strings.TrimSpace(tls.CertManager.ClusterIssuer)
	if issuer != tls.CertManager.Issuer {
		return networkingTLSSelectionFailure("certManager.issuer must not contain leading or trailing whitespace")
	}
	if clusterIssuer != tls.CertManager.ClusterIssuer {
		return networkingTLSSelectionFailure("certManager.clusterIssuer must not contain leading or trailing whitespace")
	}
	switch {
	case issuer != "" && clusterIssuer != "":
		return networkingTLSSelectionFailure("certManager.issuer and certManager.clusterIssuer are mutually exclusive")
	case issuer == "" && clusterIssuer == "":
		return networkingTLSSelectionFailure("certManager requires exactly one of issuer or clusterIssuer")
	case secretName == "":
		return networkingTLSSelectionFailure("secretName is required for cert-manager to populate the TLS Secret")
	case issuer != "":
		return networkingTLSSelectionPass(VariantNetworkingTLSCertManagerIssuer)
	default:
		return networkingTLSSelectionPass(VariantNetworkingTLSCertManagerClusterIssuer)
	}
}

func networkingTLSSelectionPass(variant VariantName) Result {
	return Result{
		Check:   NetworkingTLSSelectionCheck,
		Outcome: OutcomePass,
		Message: "selected networking TLS: " + string(variant),
	}
}

func networkingTLSSelectionFailure(message string) Result {
	return Result{
		Check:   NetworkingTLSSelectionCheck,
		Outcome: OutcomeFail,
		Message: "spec.networking.tls: " + message,
	}
}
