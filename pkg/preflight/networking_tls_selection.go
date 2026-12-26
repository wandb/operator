package preflight

import (
	"context"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
)

func RunNetworkingTLSSelectionCheck(_ context.Context, spec *apiv2.WeightsAndBiasesSpec, _ Env) Result {
	tls := spec.Networking.TLS
	if tls == nil {
		return NewResult(NetworkingTLSSelectionCheck, OutcomePass,
			"selected networking TLS: "+string(VariantNetworkingTLSDisabled))
	}

	secretName := strings.TrimSpace(tls.SecretName)
	if secretName != tls.SecretName {
		return NewResult(NetworkingTLSSelectionCheck, OutcomeFail,
			"spec.networking.tls: secretName must not contain leading or trailing whitespace")
	}
	if tls.CertManager == nil {
		if secretName == "" {
			return NewResult(NetworkingTLSSelectionCheck, OutcomePass,
				"selected networking TLS: "+string(VariantNetworkingTLSDisabled))
		}
		return NewResult(NetworkingTLSSelectionCheck, OutcomePass,
			"selected networking TLS: "+string(VariantNetworkingTLSExistingSecret))
	}

	issuer := strings.TrimSpace(tls.CertManager.Issuer)
	clusterIssuer := strings.TrimSpace(tls.CertManager.ClusterIssuer)
	if issuer != tls.CertManager.Issuer {
		return NewResult(NetworkingTLSSelectionCheck, OutcomeFail,
			"spec.networking.tls: certManager.issuer must not contain leading or trailing whitespace")
	}
	if clusterIssuer != tls.CertManager.ClusterIssuer {
		return NewResult(NetworkingTLSSelectionCheck, OutcomeFail,
			"spec.networking.tls: certManager.clusterIssuer must not contain leading or trailing whitespace")
	}
	switch {
	case issuer != "" && clusterIssuer != "":
		return NewResult(NetworkingTLSSelectionCheck, OutcomeFail,
			"spec.networking.tls: certManager.issuer and certManager.clusterIssuer are mutually exclusive")
	case issuer == "" && clusterIssuer == "":
		return NewResult(NetworkingTLSSelectionCheck, OutcomeFail,
			"spec.networking.tls: certManager requires exactly one of issuer or clusterIssuer")
	case secretName == "":
		return NewResult(NetworkingTLSSelectionCheck, OutcomeFail,
			"spec.networking.tls: secretName is required for cert-manager to populate the TLS Secret")
	case issuer != "":
		return NewResult(NetworkingTLSSelectionCheck, OutcomePass,
			"selected networking TLS: "+string(VariantNetworkingTLSCertManagerIssuer))
	default:
		return NewResult(NetworkingTLSSelectionCheck, OutcomePass,
			"selected networking TLS: "+string(VariantNetworkingTLSCertManagerClusterIssuer))
	}
}
