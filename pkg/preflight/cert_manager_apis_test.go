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

type fakeCertManagerDiscovery struct {
	resources   *metav1.APIResourceList
	err         error
	requestedGV string
}

func (*fakeCertManagerDiscovery) ServerVersion() (*k8sversion.Info, error) {
	return nil, nil
}

func (f *fakeCertManagerDiscovery) ServerResourcesForGroupVersion(groupVersion string) (*metav1.APIResourceList, error) {
	f.requestedGV = groupVersion
	return f.resources, f.err
}

func TestRunCertManagerAPIsCheck(t *testing.T) {
	allResources := &metav1.APIResourceList{
		GroupVersion: certManagerAPIVersion,
		APIResources: []metav1.APIResource{
			{Name: "certificates", Kind: "Certificate"},
			{Name: "issuers", Kind: "Issuer"},
			{Name: "clusterissuers", Kind: "ClusterIssuer"},
		},
	}

	tests := []struct {
		name        string
		discovery   KubernetesDiscovery
		want        Outcome
		wantMessage string
	}{
		{name: "missing discovery client", want: OutcomeUnknown, wantMessage: "no Kubernetes discovery client"},
		{name: "API group missing", discovery: &fakeCertManagerDiscovery{err: apierrors.NewNotFound(
			schema.GroupResource{Group: "cert-manager.io", Resource: "v1"}, "")},
			want: OutcomeFail, wantMessage: "is not served"},
		{name: "discovery failure is unknown", discovery: &fakeCertManagerDiscovery{err: errors.New("forbidden")},
			want: OutcomeUnknown, wantMessage: "discover cert-manager.io/v1"},
		{name: "empty discovery response is unknown", discovery: &fakeCertManagerDiscovery{},
			want: OutcomeUnknown, wantMessage: "discovery returned no resources"},
		{name: "all resources missing", discovery: &fakeCertManagerDiscovery{resources: &metav1.APIResourceList{
			GroupVersion: certManagerAPIVersion,
		}}, want: OutcomeFail, wantMessage: "Certificate, Issuer, ClusterIssuer"},
		{name: "one resource missing", discovery: &fakeCertManagerDiscovery{resources: &metav1.APIResourceList{
			GroupVersion: certManagerAPIVersion,
			APIResources: []metav1.APIResource{
				{Name: "certificates", Kind: "Certificate"},
				{Name: "issuers", Kind: "Issuer"},
			},
		}}, want: OutcomeFail, wantMessage: "ClusterIssuer"},
		{name: "all required resources served", discovery: &fakeCertManagerDiscovery{resources: allResources},
			want: OutcomePass, wantMessage: "serves Certificate, Issuer, and ClusterIssuer"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := RunCertManagerAPIsCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, Env{Discovery: tt.discovery})
			if got.Check != CertManagerAPIsCheck {
				t.Errorf("Check = %q, want %q", got.Check, CertManagerAPIsCheck)
			}
			if got.Outcome != tt.want {
				t.Errorf("Outcome = %q (%s), want %q", got.Outcome, got.Message, tt.want)
			}
			if !strings.Contains(got.Message, tt.wantMessage) {
				t.Errorf("Message = %q, want it to contain %q", got.Message, tt.wantMessage)
			}
			if fake, ok := tt.discovery.(*fakeCertManagerDiscovery); ok && fake.requestedGV != certManagerAPIVersion {
				t.Errorf("requested group version = %q, want %q", fake.requestedGV, certManagerAPIVersion)
			}
		})
	}
}

func TestCertManagerAPIsCheckRegistration(t *testing.T) {
	check := Checks[CertManagerAPIsCheck]
	if check.Name != CertManagerAPIsCheck {
		t.Fatalf("check.Name = %q, want %q", check.Name, CertManagerAPIsCheck)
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
