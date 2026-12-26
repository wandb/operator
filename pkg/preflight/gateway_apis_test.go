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

type fakeGatewayAPIDiscovery struct {
	resources   *metav1.APIResourceList
	err         error
	requestedGV string
}

func (*fakeGatewayAPIDiscovery) ServerVersion() (*k8sversion.Info, error) {
	return nil, nil
}

func (f *fakeGatewayAPIDiscovery) ServerResourcesForGroupVersion(groupVersion string) (*metav1.APIResourceList, error) {
	f.requestedGV = groupVersion
	return f.resources, f.err
}

func TestRunGatewayAPIsCheck(t *testing.T) {
	allResources := &metav1.APIResourceList{
		GroupVersion: gatewayAPIVersion,
		APIResources: []metav1.APIResource{
			{Name: "gateways", Kind: "Gateway"},
			{Name: "httproutes", Kind: "HTTPRoute"},
		},
	}

	tests := []struct {
		name        string
		mode        apiv2.NetworkingMode
		discovery   KubernetesDiscovery
		want        Outcome
		wantMessage string
	}{
		{name: "networking disabled", want: OutcomeSkipped, wantMessage: "not selected"},
		{name: "Ingress selected", mode: apiv2.NetworkingModeIngress,
			want: OutcomeSkipped, wantMessage: "not selected"},
		{name: "missing discovery client", mode: apiv2.NetworkingModeGatewayAPI,
			want: OutcomeUnknown, wantMessage: "no Kubernetes discovery client"},
		{name: "API group missing", mode: apiv2.NetworkingModeGatewayAPI,
			discovery: &fakeGatewayAPIDiscovery{err: apierrors.NewNotFound(
				schema.GroupResource{Group: "gateway.networking.k8s.io", Resource: "v1"}, "")},
			want: OutcomeFail, wantMessage: "is not served"},
		{name: "discovery failure is unknown", mode: apiv2.NetworkingModeGatewayAPI,
			discovery: &fakeGatewayAPIDiscovery{err: errors.New("forbidden")},
			want:      OutcomeUnknown, wantMessage: "discover gateway.networking.k8s.io/v1"},
		{name: "empty discovery response is unknown", mode: apiv2.NetworkingModeGatewayAPI,
			discovery: &fakeGatewayAPIDiscovery{},
			want:      OutcomeUnknown, wantMessage: "discovery returned no resources"},
		{name: "all resources missing", mode: apiv2.NetworkingModeGatewayAPI,
			discovery: &fakeGatewayAPIDiscovery{resources: &metav1.APIResourceList{
				GroupVersion: gatewayAPIVersion,
			}}, want: OutcomeFail, wantMessage: "Gateway, HTTPRoute"},
		{name: "HTTPRoute missing", mode: apiv2.NetworkingModeGatewayAPI,
			discovery: &fakeGatewayAPIDiscovery{resources: &metav1.APIResourceList{
				GroupVersion: gatewayAPIVersion,
				APIResources: []metav1.APIResource{
					{Name: "gateways", Kind: "Gateway"},
				},
			}}, want: OutcomeFail, wantMessage: "HTTPRoute"},
		{name: "all required resources served", mode: apiv2.NetworkingModeGatewayAPI,
			discovery: &fakeGatewayAPIDiscovery{resources: allResources},
			want:      OutcomePass, wantMessage: "serves Gateway and HTTPRoute"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := RunGatewayAPIsCheck(context.Background(), &apiv2.NetworkingSpec{Mode: tt.mode}, Env{Discovery: tt.discovery})
			if got.Check != GatewayAPIsCheck {
				t.Errorf("Check = %q, want %q", got.Check, GatewayAPIsCheck)
			}
			if got.Outcome != tt.want {
				t.Errorf("Outcome = %q (%s), want %q", got.Outcome, got.Message, tt.want)
			}
			if !strings.Contains(got.Message, tt.wantMessage) {
				t.Errorf("Message = %q, want it to contain %q", got.Message, tt.wantMessage)
			}
			if fake, ok := tt.discovery.(*fakeGatewayAPIDiscovery); ok && fake.requestedGV != gatewayAPIVersion {
				t.Errorf("requested group version = %q, want %q", fake.requestedGV, gatewayAPIVersion)
			}
		})
	}
}

func TestGatewayAPIsCheckRegistration(t *testing.T) {
	check := Checks[GatewayAPIsCheck]
	if check.Name != GatewayAPIsCheck {
		t.Fatalf("check.Name = %q, want %q", check.Name, GatewayAPIsCheck)
	}
	if check.CRField != "spec.networking" {
		t.Errorf("CRField = %q, want spec.networking", check.CRField)
	}
	if check.Type != TypeCluster {
		t.Errorf("Type = %q, want %q", check.Type, TypeCluster)
	}
	if len(check.ResourceReqs) != 1 || check.ResourceReqs[0] != ReqReadOnly {
		t.Errorf("ResourceReqs = %v, want [%s]", check.ResourceReqs, ReqReadOnly)
	}
}
