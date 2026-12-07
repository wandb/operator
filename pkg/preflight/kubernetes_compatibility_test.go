package preflight

import (
	"context"
	"errors"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8sversion "k8s.io/apimachinery/pkg/version"
)

type fakeKubernetesDiscovery struct {
	version      *k8sversion.Info
	versionErr   error
	resources    *metav1.APIResourceList
	resourcesErr error
	requestedGV  string
}

func (f *fakeKubernetesDiscovery) ServerVersion() (*k8sversion.Info, error) {
	return f.version, f.versionErr
}

func (f *fakeKubernetesDiscovery) ServerResourcesForGroupVersion(groupVersion string) (*metav1.APIResourceList, error) {
	f.requestedGV = groupVersion
	return f.resources, f.resourcesErr
}

func TestRunKubernetesCompatibilityCheck(t *testing.T) {
	requiredResources := &metav1.APIResourceList{
		GroupVersion: requiredAdmissionRegistrationAPIVersion,
		APIResources: []metav1.APIResource{{
			Name: requiredValidatingAdmissionPolicyName,
			Kind: requiredValidatingAdmissionPolicyKind,
		}},
	}

	tests := []struct {
		name        string
		discovery   KubernetesDiscovery
		want        Outcome
		wantMessage string
	}{
		{name: "missing discovery client", want: OutcomeUnknown, wantMessage: "no Kubernetes discovery client"},
		{name: "version endpoint error", discovery: &fakeKubernetesDiscovery{versionErr: errors.New("forbidden")},
			want: OutcomeUnknown, wantMessage: "read Kubernetes server version"},
		{name: "empty version response", discovery: &fakeKubernetesDiscovery{},
			want: OutcomeUnknown, wantMessage: "did not include gitVersion"},
		{name: "invalid server version", discovery: &fakeKubernetesDiscovery{version: &k8sversion.Info{GitVersion: "unknown"}},
			want: OutcomeUnknown, wantMessage: "parse Kubernetes server version"},
		{name: "below minimum", discovery: &fakeKubernetesDiscovery{version: &k8sversion.Info{GitVersion: "v1.29.9"}},
			want: OutcomeFail, wantMessage: "below the supported minimum 1.30"},
		{name: "required API group missing", discovery: &fakeKubernetesDiscovery{
			version: &k8sversion.Info{GitVersion: "v1.30.0"},
			resourcesErr: apierrors.NewNotFound(schema.GroupResource{
				Group: "admissionregistration.k8s.io", Resource: "v1",
			}, ""),
		}, want: OutcomeFail, wantMessage: "does not serve required API"},
		{name: "discovery error is unknown", discovery: &fakeKubernetesDiscovery{
			version: &k8sversion.Info{GitVersion: "v1.30.0"}, resourcesErr: errors.New("discovery unavailable"),
		}, want: OutcomeUnknown, wantMessage: "discover admissionregistration.k8s.io/v1"},
		{name: "empty discovery response is unknown", discovery: &fakeKubernetesDiscovery{
			version: &k8sversion.Info{GitVersion: "v1.30.0"},
		}, want: OutcomeUnknown, wantMessage: "discovery returned no resources"},
		{name: "required resource missing", discovery: &fakeKubernetesDiscovery{
			version:   &k8sversion.Info{GitVersion: "v1.30.0"},
			resources: &metav1.APIResourceList{GroupVersion: requiredAdmissionRegistrationAPIVersion},
		}, want: OutcomeFail, wantMessage: "does not serve required API"},
		{name: "minimum version passes", discovery: &fakeKubernetesDiscovery{
			version: &k8sversion.Info{GitVersion: "v1.30.0"}, resources: requiredResources,
		}, want: OutcomePass, wantMessage: "meets the supported minimum 1.30"},
		{name: "provider version passes", discovery: &fakeKubernetesDiscovery{
			version: &k8sversion.Info{GitVersion: "v1.31.4-eks-123456"}, resources: requiredResources,
		}, want: OutcomePass, wantMessage: "serves admissionregistration.k8s.io/v1 ValidatingAdmissionPolicy"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := RunKubernetesCompatibilityCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, Env{Discovery: tt.discovery})
			if got.Check != KubernetesCompatibilityCheck {
				t.Errorf("Check = %q, want %q", got.Check, KubernetesCompatibilityCheck)
			}
			if got.Outcome != tt.want {
				t.Errorf("Outcome = %q (%s), want %q", got.Outcome, got.Message, tt.want)
			}
			if !strings.Contains(got.Message, tt.wantMessage) {
				t.Errorf("Message = %q, want it to contain %q", got.Message, tt.wantMessage)
			}
		})
	}
}

func TestKubernetesCompatibilityCheckRegistration(t *testing.T) {
	check := Checks[KubernetesCompatibilityCheck]
	if check.Name != KubernetesCompatibilityCheck {
		t.Fatalf("check.Name = %q, want %q", check.Name, KubernetesCompatibilityCheck)
	}
	if check.CRField != "spec" {
		t.Errorf("CRField = %q, want spec", check.CRField)
	}
	if check.Type != TypeCluster {
		t.Errorf("Type = %q, want %q", check.Type, TypeCluster)
	}
	if len(check.ResourceReqs) != 1 || check.ResourceReqs[0] != ReqReadOnly {
		t.Errorf("ResourceReqs = %v, want [%s]", check.ResourceReqs, ReqReadOnly)
	}
}
