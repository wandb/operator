package preflight

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

func TestExistingGatewayResourceCheckTags(t *testing.T) {
	check := Checks[ExistingGatewayResourceCheck]
	if check.Type != TypeCluster {
		t.Errorf("Type = %q, want %q", check.Type, TypeCluster)
	}
	if check.CRField != "spec" {
		t.Errorf("CRField = %q, want spec", check.CRField)
	}
	if !reflect.DeepEqual(check.ResourceReqs, []ResourceReq{ReqReadOnly}) {
		t.Errorf("ResourceReqs = %v, want [%s]", check.ResourceReqs, ReqReadOnly)
	}
	wantVariant := CheckVariant{Group: VariantGroupNetworking, Name: VariantNetworkingExistingGateway}
	if check.Variant == nil || *check.Variant != wantVariant {
		t.Errorf("Variant = %#v, want %#v", check.Variant, wantVariant)
	}
}

func TestRunExistingGatewayResourceCheckNamespaceAdmission(t *testing.T) {
	all := gatewayv1.NamespacesFromAll
	selector := gatewayv1.NamespacesFromSelector
	tests := []struct {
		name      string
		gatewayNS string
		listener  gatewayv1.Listener
		want      Outcome
		contains  string
	}{
		{
			name:      "same namespace default policy",
			gatewayNS: "wandb",
			listener:  httpGatewayListener("web", nil),
			want:      OutcomePass,
			contains:  "admit HTTPRoutes",
		},
		{
			name:      "cross namespace all policy",
			gatewayNS: "gateway-system",
			listener:  httpGatewayListener("web", &gatewayv1.RouteNamespaces{From: &all}),
			want:      OutcomePass,
			contains:  "namespace wandb",
		},
		{
			name:      "cross namespace default same policy",
			gatewayNS: "gateway-system",
			listener:  httpGatewayListener("web", nil),
			want:      OutcomeFail,
			contains:  "permits only Same",
		},
		{
			name:      "namespace name selector admits",
			gatewayNS: "gateway-system",
			listener: httpGatewayListener("web", &gatewayv1.RouteNamespaces{
				From:     &selector,
				Selector: &metav1.LabelSelector{MatchLabels: map[string]string{namespaceNameLabel: "wandb"}},
			}),
			want:     OutcomePass,
			contains: "listener(s) web",
		},
		{
			name:      "namespace name selector rejects",
			gatewayNS: "gateway-system",
			listener: httpGatewayListener("web", &gatewayv1.RouteNamespaces{
				From:     &selector,
				Selector: &metav1.LabelSelector{MatchLabels: map[string]string{namespaceNameLabel: "other"}},
			}),
			want:     OutcomeFail,
			contains: "does not select namespace wandb",
		},
		{
			name:      "arbitrary namespace selector is inconclusive",
			gatewayNS: "gateway-system",
			listener: httpGatewayListener("web", &gatewayv1.RouteNamespaces{
				From:     &selector,
				Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"gateway-access": "true"}},
			}),
			want:     OutcomeUnknown,
			contains: "requires cluster-scoped Namespace access",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := existingGatewaySpec(tt.gatewayNS, "web")
			gateway := gatewayResource(tt.gatewayNS, "shared", tt.listener)
			result := Checks[ExistingGatewayResourceCheck].Run(context.Background(), spec, Env{
				Reader: gatewayTestReader(t, gateway), Namespace: "wandb",
			})
			if result.Outcome != tt.want || !strings.Contains(result.Message, tt.contains) {
				t.Fatalf("result = %s %q, want %s containing %q", result.Outcome, result.Message, tt.want, tt.contains)
			}
		})
	}
}

func TestRunExistingGatewayResourceCheckListenerValidation(t *testing.T) {
	all := gatewayv1.NamespacesFromAll
	otherGroup := gatewayv1.Group("example.com")
	tests := []struct {
		name         string
		listenerName *string
		listeners    []gatewayv1.Listener
		want         Outcome
		contains     string
	}{
		{
			name: "selected listener is missing", listenerName: ptr.To("missing"),
			listeners: []gatewayv1.Listener{httpGatewayListener("web", &gatewayv1.RouteNamespaces{From: &all})},
			want:      OutcomeFail, contains: `no listener named "missing"`,
		},
		{
			name: "selected listener protocol is incompatible", listenerName: ptr.To("tcp"),
			listeners: []gatewayv1.Listener{{Name: "tcp", Protocol: gatewayv1.TCPProtocolType, Port: 9000}},
			want:      OutcomeFail, contains: `protocol "TCP" does not support HTTPRoute`,
		},
		{
			name: "selected listener excludes HTTPRoute", listenerName: ptr.To("web"),
			listeners: []gatewayv1.Listener{{
				Name: "web", Protocol: gatewayv1.HTTPProtocolType, Port: 80,
				AllowedRoutes: &gatewayv1.AllowedRoutes{
					Namespaces: &gatewayv1.RouteNamespaces{From: &all},
					Kinds:      []gatewayv1.RouteGroupKind{{Group: &otherGroup, Kind: "OtherRoute"}},
				},
			}},
			want: OutcomeFail, contains: "does not include gateway.networking.k8s.io/HTTPRoute",
		},
		{
			name: "unsectioned reference finds usable listener",
			listeners: []gatewayv1.Listener{
				{Name: "tcp", Protocol: gatewayv1.TCPProtocolType, Port: 9000},
				httpGatewayListener("web", &gatewayv1.RouteNamespaces{From: &all}),
			},
			want: OutcomePass, contains: "listener(s) web",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := existingGatewaySpec("gateway-system", "")
			spec.Networking.GatewayAPI.ListenerName = tt.listenerName
			gateway := gatewayResource("gateway-system", "shared", tt.listeners...)
			result := Checks[ExistingGatewayResourceCheck].Run(context.Background(), spec, Env{
				Reader: gatewayTestReader(t, gateway), Namespace: "wandb",
			})
			if result.Outcome != tt.want || !strings.Contains(result.Message, tt.contains) {
				t.Fatalf("result = %s %q, want %s containing %q", result.Outcome, result.Message, tt.want, tt.contains)
			}
		})
	}
}

func TestRunExistingGatewayResourceCheckMissingGateway(t *testing.T) {
	result := Checks[ExistingGatewayResourceCheck].Run(context.Background(), existingGatewaySpec("gateway-system", "web"), Env{
		Reader: gatewayTestReader(t), Namespace: "wandb",
	})
	if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "missing Gateway gateway-system/shared") {
		t.Fatalf("result = %s %q, want missing Gateway failure", result.Outcome, result.Message)
	}
}

func TestRunExistingGatewayResourceCheckSelectsVariant(t *testing.T) {
	spec := existingGatewaySpec("wandb", "web")
	spec.Networking.GatewayAPI.Gateway.Managed = true
	result := Checks[ExistingGatewayResourceCheck].Run(context.Background(), spec, Env{
		Reader: gatewayTestReader(t), Namespace: "wandb",
	})
	if result.Outcome != OutcomeSkipped {
		t.Fatalf("result = %s %q, want skipped", result.Outcome, result.Message)
	}
}

func TestRunExistingGatewayResourceCheckReadErrorIsUnknown(t *testing.T) {
	result := Checks[ExistingGatewayResourceCheck].Run(context.Background(), existingGatewaySpec("gateway-system", "web"), Env{
		Reader: gatewayErrorReader{err: errors.New("forbidden")}, Namespace: "wandb",
	})
	if result.Outcome != OutcomeUnknown || !strings.Contains(result.Message, "forbidden") {
		t.Fatalf("result = %s %q, want unknown read failure", result.Outcome, result.Message)
	}
}

func existingGatewaySpec(gatewayNamespace, listenerName string) *apiv2.WeightsAndBiasesSpec {
	spec := &apiv2.WeightsAndBiasesSpec{
		Networking: apiv2.NetworkingSpec{
			Mode: apiv2.NetworkingModeGatewayAPI,
			GatewayAPI: &apiv2.GatewayAPIConfig{Gateway: apiv2.GatewayConfig{
				GatewayRef: &apiv2.GatewayReference{Name: "shared", Namespace: gatewayNamespace},
			}},
		},
	}
	if listenerName != "" {
		spec.Networking.GatewayAPI.ListenerName = &listenerName
	}
	return spec
}

func httpGatewayListener(name string, namespaces *gatewayv1.RouteNamespaces) gatewayv1.Listener {
	listener := gatewayv1.Listener{Name: gatewayv1.SectionName(name), Protocol: gatewayv1.HTTPProtocolType, Port: 80}
	if namespaces != nil {
		listener.AllowedRoutes = &gatewayv1.AllowedRoutes{Namespaces: namespaces}
	}
	return listener
}

func gatewayResource(namespace, name string, listeners ...gatewayv1.Listener) *gatewayv1.Gateway {
	return &gatewayv1.Gateway{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Spec: gatewayv1.GatewaySpec{
			GatewayClassName: "shared-class",
			Listeners:        listeners,
		},
	}
}

func gatewayTestReader(t *testing.T, objects ...client.Object) client.Reader {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := gatewayv1.Install(scheme); err != nil {
		t.Fatal(err)
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
}

type gatewayErrorReader struct {
	client.Reader
	err error
}

func (r gatewayErrorReader) Get(context.Context, client.ObjectKey, client.Object, ...client.GetOption) error {
	return r.err
}
