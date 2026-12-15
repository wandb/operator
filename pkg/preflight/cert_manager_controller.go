package preflight

import (
	"context"
	"fmt"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
)

const certManagerControllerIdentity = "cert-manager.io/controller"

var certManagerControllerIdentifiers = []string{"cert-manager-controller"}

// RunCertManagerControllerCheck verifies that the actual cert-manager controller,
// rather than only its CRDs, has a ready workload in the cluster.
func RunCertManagerControllerCheck(
	ctx context.Context,
	spec *apiv2.NetworkingSpec,
	env Env,
) Result {
	if !certManagerTLSSelected(spec) {
		return NewResult(CertManagerControllerCheck, OutcomeSkipped,
			"a valid cert-manager Issuer or ClusterIssuer TLS variant is not selected")
	}
	if env.Reader == nil {
		return NewResult(CertManagerControllerCheck, OutcomeSkipped, "cluster reads are not available")
	}

	status, err := findControllerWorkload(
		ctx,
		env.Reader,
		certManagerControllerIdentity,
		certManagerControllerIdentifiers,
		"cert-manager controller",
	)
	if err != nil {
		return NewResult(CertManagerControllerCheck, OutcomeUnknown, err.Error())
	}
	if status.readyWorkload != "" {
		return NewResult(CertManagerControllerCheck, OutcomePass,
			fmt.Sprintf("cert-manager controller is ready (%s)", status.readyWorkload))
	}
	if len(status.candidates) > 0 {
		return NewResult(CertManagerControllerCheck, OutcomeFail,
			"cert-manager controller has no ready workload; found "+strings.Join(status.candidates, ", "))
	}
	return NewResult(CertManagerControllerCheck, OutcomeFail,
		"cert-manager controller was not found; install cert-manager and wait for its controller Deployment to become Available")
}

func certManagerTLSSelected(spec *apiv2.NetworkingSpec) bool {
	if spec == nil || spec.TLS == nil || spec.TLS.CertManager == nil {
		return false
	}
	issuer := strings.TrimSpace(spec.TLS.CertManager.Issuer)
	clusterIssuer := strings.TrimSpace(spec.TLS.CertManager.ClusterIssuer)
	return (issuer != "") != (clusterIssuer != "")
}
