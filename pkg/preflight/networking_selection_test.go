package preflight

import (
	"context"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
)

func TestRunNetworkingSelectionCheck(t *testing.T) {
	managed := func(value bool) *bool { return &value }
	value := func(value string) *string { return &value }
	tests := []struct {
		name        string
		networking  apiv2.NetworkingSpec
		want        Outcome
		wantMessage string
	}{
		{name: "omitted mode selects none", want: OutcomePass, wantMessage: "none"},
		{
			name: "none ignores inactive configuration",
			networking: apiv2.NetworkingSpec{
				Ingress:    &apiv2.IngressConfig{IngressClassName: value("nginx")},
				GatewayAPI: &apiv2.GatewayAPIConfig{},
			},
			want: OutcomePass, wantMessage: "none",
		},
		{name: "unknown mode", networking: apiv2.NetworkingSpec{Mode: "load-balancer"},
			want: OutcomeFail, wantMessage: "must be none, ingress, or gateway"},
		{name: "ingress requires config", networking: apiv2.NetworkingSpec{Mode: apiv2.NetworkingModeIngress},
			want: OutcomeFail, wantMessage: "ingress is required"},
		{
			name: "ingress rejects gateway config",
			networking: apiv2.NetworkingSpec{
				Mode:       apiv2.NetworkingModeIngress,
				Ingress:    &apiv2.IngressConfig{IngressClassName: value("nginx")},
				GatewayAPI: &apiv2.GatewayAPIConfig{},
			},
			want: OutcomeFail, wantMessage: "gatewayAPI must not be set",
		},
		{
			name: "ingress requires class name",
			networking: apiv2.NetworkingSpec{
				Mode:    apiv2.NetworkingModeIngress,
				Ingress: &apiv2.IngressConfig{},
			},
			want: OutcomeFail, wantMessage: "ingressClassName is required",
		},
		{
			name: "ingress rejects blank class name",
			networking: apiv2.NetworkingSpec{
				Mode:    apiv2.NetworkingModeIngress,
				Ingress: &apiv2.IngressConfig{IngressClassName: value("   ")},
			},
			want: OutcomeFail, wantMessage: "ingressClassName is required",
		},
		{
			name: "ingress managed defaults true",
			networking: apiv2.NetworkingSpec{
				Mode:    apiv2.NetworkingModeIngress,
				Ingress: &apiv2.IngressConfig{IngressClassName: value("nginx")},
			},
			want: OutcomePass, wantMessage: "managedIngress",
		},
		{
			name: "managed ingress",
			networking: apiv2.NetworkingSpec{
				Mode:    apiv2.NetworkingModeIngress,
				Ingress: &apiv2.IngressConfig{Managed: managed(true), IngressClassName: value("nginx")},
			},
			want: OutcomePass, wantMessage: "managedIngress",
		},
		{
			name: "existing ingress",
			networking: apiv2.NetworkingSpec{
				Mode:    apiv2.NetworkingModeIngress,
				Ingress: &apiv2.IngressConfig{Managed: managed(false), IngressClassName: value("nginx")},
			},
			want: OutcomePass, wantMessage: "existingIngress",
		},
		{name: "gateway rejects ingress config", networking: apiv2.NetworkingSpec{
			Mode: apiv2.NetworkingModeGatewayAPI, Ingress: &apiv2.IngressConfig{},
		}, want: OutcomeFail, wantMessage: "ingress must not be set"},
		{name: "gateway requires config", networking: apiv2.NetworkingSpec{Mode: apiv2.NetworkingModeGatewayAPI},
			want: OutcomeFail, wantMessage: "gatewayAPI is required"},
		{
			name: "managed gateway requires class name",
			networking: apiv2.NetworkingSpec{
				Mode:       apiv2.NetworkingModeGatewayAPI,
				GatewayAPI: &apiv2.GatewayAPIConfig{Gateway: apiv2.GatewayConfig{Managed: true}},
			},
			want: OutcomeFail, wantMessage: "gatewayClassName is required",
		},
		{
			name: "managed gateway rejects reference",
			networking: apiv2.NetworkingSpec{
				Mode: apiv2.NetworkingModeGatewayAPI,
				GatewayAPI: &apiv2.GatewayAPIConfig{Gateway: apiv2.GatewayConfig{
					Managed: true, GatewayClassName: value("nginx"), GatewayRef: &apiv2.GatewayReference{Name: "shared"},
				}},
			},
			want: OutcomeFail, wantMessage: "gatewayRef must not be set",
		},
		{
			name: "managed gateway",
			networking: apiv2.NetworkingSpec{
				Mode: apiv2.NetworkingModeGatewayAPI,
				GatewayAPI: &apiv2.GatewayAPIConfig{Gateway: apiv2.GatewayConfig{
					Managed: true, GatewayClassName: value("nginx"),
				}},
			},
			want: OutcomePass, wantMessage: "managedGateway",
		},
		{
			name: "existing gateway requires reference",
			networking: apiv2.NetworkingSpec{
				Mode:       apiv2.NetworkingModeGatewayAPI,
				GatewayAPI: &apiv2.GatewayAPIConfig{},
			},
			want: OutcomeFail, wantMessage: "gatewayRef is required",
		},
		{
			name: "existing gateway requires reference name",
			networking: apiv2.NetworkingSpec{
				Mode: apiv2.NetworkingModeGatewayAPI,
				GatewayAPI: &apiv2.GatewayAPIConfig{Gateway: apiv2.GatewayConfig{
					GatewayRef: &apiv2.GatewayReference{},
				}},
			},
			want: OutcomeFail, wantMessage: "gatewayRef.name is required",
		},
		{
			name: "existing gateway",
			networking: apiv2.NetworkingSpec{
				Mode: apiv2.NetworkingModeGatewayAPI,
				GatewayAPI: &apiv2.GatewayAPIConfig{Gateway: apiv2.GatewayConfig{
					GatewayRef: &apiv2.GatewayReference{Name: "shared"},
				}},
			},
			want: OutcomePass, wantMessage: "existingGateway",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := apiv2.WeightsAndBiasesSpec{Networking: tt.networking}
			got := RunNetworkingSelectionCheck(context.Background(), &spec, Env{})
			if got.Check != NetworkingSelectionCheck {
				t.Errorf("Check = %q, want %q", got.Check, NetworkingSelectionCheck)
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

func TestNetworkingSelectionCheckIsStatic(t *testing.T) {
	check := Checks[NetworkingSelectionCheck]
	if check.CRField != "spec" {
		t.Errorf("CRField = %q, want spec", check.CRField)
	}
	if check.Type != TypeStatic {
		t.Errorf("Type = %q, want %q", check.Type, TypeStatic)
	}
	if check.Variant != nil {
		t.Errorf("Variant = %#v; the selection check spans all networking variants", check.Variant)
	}
}
