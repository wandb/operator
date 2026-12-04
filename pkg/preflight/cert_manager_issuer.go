package preflight

import (
	"context"
	"fmt"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

const certManagerIssuerGroupVersion = "cert-manager.io/v1"

var certManagerIssuerGVK = schema.GroupVersionKind{
	Group: "cert-manager.io", Version: "v1", Kind: "Issuer",
}

// RunCertManagerIssuerCheck verifies the namespaced Issuer selected by the cert-manager TLS configuration.
func RunCertManagerIssuerCheck(ctx context.Context, spec *apiv2.WeightsAndBiasesSpec, env Env) Result {
	if env.Reader == nil {
		return NewResult(CertManagerIssuerCheck, OutcomeSkipped, "cluster reads are not available")
	}
	if spec == nil || spec.Networking.TLS == nil || spec.Networking.TLS.CertManager == nil {
		return NewResult(CertManagerIssuerCheck, OutcomeSkipped, "cert-manager Issuer is not selected")
	}
	if env.Namespace == "" {
		return NewResult(CertManagerIssuerCheck, OutcomeFail,
			"spec.networking.tls.certManager.issuer is configured but the CR has no namespace")
	}

	issuerName := spec.Networking.TLS.CertManager.Issuer
	if strings.TrimSpace(issuerName) != issuerName {
		return NewResult(CertManagerIssuerCheck, OutcomeFail,
			"spec.networking.tls.certManager.issuer must not contain leading or trailing whitespace")
	}
	if issuerName == "" {
		return NewResult(CertManagerIssuerCheck, OutcomeFail,
			"the cert-manager Issuer variant requires spec.networking.tls.certManager.issuer")
	}

	key := types.NamespacedName{Namespace: env.Namespace, Name: issuerName}
	issuer := &unstructured.Unstructured{}
	issuer.SetGroupVersionKind(certManagerIssuerGVK)
	if err := env.Reader.Get(ctx, key, issuer); err != nil {
		switch {
		case apierrors.IsNotFound(err):
			return NewResult(CertManagerIssuerCheck, OutcomeFail,
				fmt.Sprintf("spec.networking.tls.certManager.issuer references missing Issuer %s", key.String()))
		case meta.IsNoMatchError(err):
			return NewResult(CertManagerIssuerCheck, OutcomeFail,
				certManagerIssuerGroupVersion+" Issuer API is not served; install or repair cert-manager and its CRDs")
		default:
			return NewResult(CertManagerIssuerCheck, OutcomeUnknown,
				fmt.Sprintf("read cert-manager Issuer %s: %v", key.String(), err))
		}
	}

	status, reason, message, found, err := certManagerReadyCondition(issuer)
	if err != nil {
		return NewResult(CertManagerIssuerCheck, OutcomeUnknown,
			fmt.Sprintf("inspect Ready condition on cert-manager Issuer %s: %v", key.String(), err))
	}
	if !found {
		return NewResult(CertManagerIssuerCheck, OutcomeFail,
			fmt.Sprintf("cert-manager Issuer %s has no Ready condition", key.String()))
	}
	if status != string(metav1.ConditionTrue) {
		detail := fmt.Sprintf("cert-manager Issuer %s is not Ready (status %s", key.String(), status)
		if reason != "" {
			detail += ", reason " + reason
		}
		detail += ")"
		if message != "" {
			detail += ": " + message
		}
		return NewResult(CertManagerIssuerCheck, OutcomeFail, detail)
	}

	return NewResult(CertManagerIssuerCheck, OutcomePass,
		fmt.Sprintf("cert-manager Issuer %s is Ready", key.String()))
}

func certManagerReadyCondition(resource *unstructured.Unstructured) (
	status string,
	reason string,
	message string,
	found bool,
	err error,
) {
	conditions, present, err := unstructured.NestedSlice(resource.Object, "status", "conditions")
	if err != nil || !present {
		return "", "", "", false, err
	}
	for i, rawCondition := range conditions {
		condition, ok := rawCondition.(map[string]any)
		if !ok {
			return "", "", "", false, fmt.Errorf("condition %d is not an object", i)
		}
		conditionType, _, err := unstructured.NestedString(condition, "type")
		if err != nil {
			return "", "", "", false, fmt.Errorf("condition %d type: %w", i, err)
		}
		if conditionType != "Ready" {
			continue
		}
		status, _, err = unstructured.NestedString(condition, "status")
		if err != nil {
			return "", "", "", false, fmt.Errorf("ready condition status: %w", err)
		}
		reason, _, err = unstructured.NestedString(condition, "reason")
		if err != nil {
			return "", "", "", false, fmt.Errorf("ready condition reason: %w", err)
		}
		message, _, err = unstructured.NestedString(condition, "message")
		if err != nil {
			return "", "", "", false, fmt.Errorf("ready condition message: %w", err)
		}
		return status, reason, message, true, nil
	}
	return "", "", "", false, nil
}
