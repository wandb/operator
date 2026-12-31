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

var certManagerClusterIssuerGVK = schema.GroupVersionKind{
	Group: "cert-manager.io", Version: "v1", Kind: "ClusterIssuer",
}

// RunCertManagerIssuerCheck verifies the namespaced Issuer selected by the cert-manager TLS configuration.
func RunCertManagerIssuerCheck(ctx context.Context, spec *apiv2.WeightsAndBiasesSpec, env Env) Result {
	if env.Reader == nil {
		return NewResult(CertManagerIssuerCheck, OutcomeSkipped, "cluster reads are not available")
	}
	if spec == nil || spec.Networking.TLS == nil || spec.Networking.TLS.CertManager == nil {
		return NewResult(CertManagerIssuerCheck, OutcomeSkipped, "cert-manager Issuer is not selected")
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

	return runCertManagerIssuerReadinessCheck(
		ctx,
		env,
		CertManagerIssuerCheck,
		"Issuer",
		"spec.networking.tls.certManager.issuer",
		certManagerIssuerGVK,
		types.NamespacedName{Namespace: env.Namespace, Name: issuerName},
	)
}

// RunCertManagerClusterIssuerCheck verifies the cluster-scoped ClusterIssuer selected by the TLS configuration.
func RunCertManagerClusterIssuerCheck(ctx context.Context, spec *apiv2.WeightsAndBiasesSpec, env Env) Result {
	if env.Reader == nil {
		return NewResult(CertManagerClusterIssuerCheck, OutcomeSkipped, "cluster reads are not available")
	}
	if spec == nil || spec.Networking.TLS == nil || spec.Networking.TLS.CertManager == nil {
		return NewResult(CertManagerClusterIssuerCheck, OutcomeSkipped, "cert-manager ClusterIssuer is not selected")
	}
	issuerName := spec.Networking.TLS.CertManager.ClusterIssuer
	if strings.TrimSpace(issuerName) != issuerName {
		return NewResult(CertManagerClusterIssuerCheck, OutcomeFail,
			"spec.networking.tls.certManager.clusterIssuer must not contain leading or trailing whitespace")
	}
	if issuerName == "" {
		return NewResult(CertManagerClusterIssuerCheck, OutcomeFail,
			"the cert-manager ClusterIssuer variant requires spec.networking.tls.certManager.clusterIssuer")
	}

	return runCertManagerIssuerReadinessCheck(
		ctx,
		env,
		CertManagerClusterIssuerCheck,
		"ClusterIssuer",
		"spec.networking.tls.certManager.clusterIssuer",
		certManagerClusterIssuerGVK,
		types.NamespacedName{Name: issuerName},
	)
}

func runCertManagerIssuerReadinessCheck(
	ctx context.Context,
	env Env,
	checkName string,
	kind string,
	fieldPath string,
	gvk schema.GroupVersionKind,
	key types.NamespacedName,
) Result {
	issuer := &unstructured.Unstructured{}
	issuer.SetGroupVersionKind(gvk)
	displayName := key.String()
	if key.Namespace == "" {
		displayName = key.Name
	}
	if err := env.Reader.Get(ctx, key, issuer); err != nil {
		switch {
		case apierrors.IsNotFound(err):
			return NewResult(checkName, OutcomeFail,
				fmt.Sprintf("%s references missing %s %s", fieldPath, kind, displayName))
		case meta.IsNoMatchError(err):
			return NewResult(checkName, OutcomeFail,
				fmt.Sprintf("%s %s API is not served; install or repair cert-manager and its CRDs",
					certManagerIssuerGroupVersion, kind))
		default:
			return NewResult(checkName, OutcomeUnknown,
				fmt.Sprintf("read cert-manager %s %s: %v", kind, displayName, err))
		}
	}
	if issuer.GetDeletionTimestamp() != nil {
		return NewResult(checkName, OutcomeFail,
			fmt.Sprintf("cert-manager %s %s is terminating", kind, displayName))
	}

	status, reason, message, found, err := certManagerReadyCondition(issuer)
	if err != nil {
		return NewResult(checkName, OutcomeUnknown,
			fmt.Sprintf("inspect Ready condition on cert-manager %s %s: %v", kind, displayName, err))
	}
	if !found {
		return NewResult(checkName, OutcomeFail,
			fmt.Sprintf("cert-manager %s %s has no Ready condition", kind, displayName))
	}
	if status != string(metav1.ConditionTrue) {
		detail := fmt.Sprintf("cert-manager %s %s is not Ready (status %s", kind, displayName, status)
		if reason != "" {
			detail += ", reason " + reason
		}
		detail += ")"
		if message != "" {
			detail += ": " + message
		}
		return NewResult(checkName, OutcomeFail, detail)
	}

	return NewResult(checkName, OutcomePass,
		fmt.Sprintf("cert-manager %s %s is Ready", kind, displayName))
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
