package preflight

import (
	"context"
	"fmt"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	utilversion "k8s.io/apimachinery/pkg/util/version"
	k8sversion "k8s.io/apimachinery/pkg/version"
)

const (
	minimumSupportedKubernetesVersion       = "1.30"
	requiredAdmissionRegistrationAPIVersion = "admissionregistration.k8s.io/v1"
	requiredValidatingAdmissionPolicyKind   = "ValidatingAdmissionPolicy"
	requiredValidatingAdmissionPolicyName   = "validatingadmissionpolicies"
)

var minimumKubernetesVersion = utilversion.MustParseMajorMinor(minimumSupportedKubernetesVersion)

// KubernetesDiscovery is the read-only discovery surface required by
// kubernetesCompatibilityCheck.
type KubernetesDiscovery interface {
	ServerVersion() (*k8sversion.Info, error)
	ServerResourcesForGroupVersion(groupVersion string) (*metav1.APIResourceList, error)
}

// RunKubernetesCompatibilityCheck verifies the Kubernetes version and APIs the
// operator chart requires before any workloads are installed.
func RunKubernetesCompatibilityCheck(_ context.Context, _ *apiv2.WeightsAndBiasesSpec, env Env) Result {
	if env.Discovery == nil {
		return NewResult(KubernetesCompatibilityCheck, OutcomeUnknown,
			"no Kubernetes discovery client available")
	}

	serverInfo, err := env.Discovery.ServerVersion()
	if err != nil {
		return NewResult(KubernetesCompatibilityCheck, OutcomeUnknown,
			fmt.Sprintf("read Kubernetes server version: %v", err))
	}
	if serverInfo == nil || strings.TrimSpace(serverInfo.GitVersion) == "" {
		return NewResult(KubernetesCompatibilityCheck, OutcomeUnknown,
			"Kubernetes server version response did not include gitVersion")
	}

	serverVersion, err := utilversion.ParseGeneric(serverInfo.GitVersion)
	if err != nil {
		return NewResult(KubernetesCompatibilityCheck, OutcomeUnknown,
			fmt.Sprintf("parse Kubernetes server version %q: %v", serverInfo.GitVersion, err))
	}
	serverMajorMinor := utilversion.MajorMinor(serverVersion.Major(), serverVersion.Minor())
	if serverMajorMinor.LessThan(minimumKubernetesVersion) {
		return NewResult(KubernetesCompatibilityCheck, OutcomeFail,
			fmt.Sprintf("Kubernetes %s is below the supported minimum %s",
				serverInfo.GitVersion, minimumSupportedKubernetesVersion))
	}

	resources, err := env.Discovery.ServerResourcesForGroupVersion(requiredAdmissionRegistrationAPIVersion)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return NewResult(KubernetesCompatibilityCheck, OutcomeFail,
				fmt.Sprintf("Kubernetes %s does not serve required API %s %s",
					serverInfo.GitVersion, requiredAdmissionRegistrationAPIVersion,
					requiredValidatingAdmissionPolicyKind))
		}
		return NewResult(KubernetesCompatibilityCheck, OutcomeUnknown,
			fmt.Sprintf("discover %s: %v", requiredAdmissionRegistrationAPIVersion, err))
	}
	if resources == nil {
		return NewResult(KubernetesCompatibilityCheck, OutcomeUnknown,
			fmt.Sprintf("discovery returned no resources for %s", requiredAdmissionRegistrationAPIVersion))
	}
	for _, resource := range resources.APIResources {
		if resource.Name == requiredValidatingAdmissionPolicyName && resource.Kind == requiredValidatingAdmissionPolicyKind {
			return NewResult(KubernetesCompatibilityCheck, OutcomePass,
				fmt.Sprintf("Kubernetes %s meets the supported minimum %s and serves %s %s",
					serverInfo.GitVersion, minimumSupportedKubernetesVersion,
					requiredAdmissionRegistrationAPIVersion, requiredValidatingAdmissionPolicyKind))
		}
	}

	return NewResult(KubernetesCompatibilityCheck, OutcomeFail,
		fmt.Sprintf("Kubernetes %s does not serve required API %s %s",
			serverInfo.GitVersion, requiredAdmissionRegistrationAPIVersion,
			requiredValidatingAdmissionPolicyKind))
}
