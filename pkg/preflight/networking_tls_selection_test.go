package preflight

import (
	"context"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
)

func TestRunNetworkingTLSSelectionCheck(t *testing.T) {
	tests := []struct {
		name        string
		tls         *apiv2.TLSConfig
		want        Outcome
		wantMessage string
	}{
		{name: "omitted TLS is disabled", want: OutcomePass, wantMessage: "disabled"},
		{name: "empty TLS is disabled", tls: &apiv2.TLSConfig{}, want: OutcomePass, wantMessage: "disabled"},
		{name: "existing Secret", tls: &apiv2.TLSConfig{SecretName: "wandb-tls"},
			want: OutcomePass, wantMessage: "existingSecret"},
		{name: "blank Secret is invalid", tls: &apiv2.TLSConfig{SecretName: "   "},
			want: OutcomeFail, wantMessage: "secretName must not contain"},
		{name: "cert-manager Issuer", tls: &apiv2.TLSConfig{
			SecretName: "wandb-tls",
			CertManager: &apiv2.CertManagerConfig{
				Issuer: "letsencrypt",
			},
		}, want: OutcomePass, wantMessage: "certManagerIssuer"},
		{name: "cert-manager ClusterIssuer", tls: &apiv2.TLSConfig{
			SecretName: "wandb-tls",
			CertManager: &apiv2.CertManagerConfig{
				ClusterIssuer: "letsencrypt-prod",
			},
		}, want: OutcomePass, wantMessage: "certManagerClusterIssuer"},
		{name: "cert-manager requires an issuer", tls: &apiv2.TLSConfig{
			SecretName:  "wandb-tls",
			CertManager: &apiv2.CertManagerConfig{},
		}, want: OutcomeFail, wantMessage: "requires exactly one"},
		{name: "issuer values are mutually exclusive", tls: &apiv2.TLSConfig{
			SecretName: "wandb-tls",
			CertManager: &apiv2.CertManagerConfig{
				Issuer:        "namespace-issuer",
				ClusterIssuer: "cluster-issuer",
			},
		}, want: OutcomeFail, wantMessage: "mutually exclusive"},
		{name: "Issuer requires output Secret", tls: &apiv2.TLSConfig{
			CertManager: &apiv2.CertManagerConfig{Issuer: "letsencrypt"},
		}, want: OutcomeFail, wantMessage: "secretName is required"},
		{name: "ClusterIssuer requires output Secret", tls: &apiv2.TLSConfig{
			CertManager: &apiv2.CertManagerConfig{ClusterIssuer: "letsencrypt-prod"},
		}, want: OutcomeFail, wantMessage: "secretName is required"},
		{name: "blank issuer is not selected", tls: &apiv2.TLSConfig{
			SecretName:  "wandb-tls",
			CertManager: &apiv2.CertManagerConfig{Issuer: "   "},
		}, want: OutcomeFail, wantMessage: "issuer must not contain"},
		{name: "padded ClusterIssuer is invalid", tls: &apiv2.TLSConfig{
			SecretName:  "wandb-tls",
			CertManager: &apiv2.CertManagerConfig{ClusterIssuer: " letsencrypt-prod "},
		}, want: OutcomeFail, wantMessage: "clusterIssuer must not contain"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := apiv2.WeightsAndBiasesSpec{Networking: apiv2.NetworkingSpec{TLS: tt.tls}}
			got := RunNetworkingTLSSelectionCheck(context.Background(), &spec, Env{})
			if got.Check != NetworkingTLSSelectionCheck {
				t.Errorf("Check = %q, want %q", got.Check, NetworkingTLSSelectionCheck)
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

func TestNetworkingTLSSelectionCheckIsStatic(t *testing.T) {
	check := Checks[NetworkingTLSSelectionCheck]
	if check.CRField != "spec" {
		t.Errorf("CRField = %q, want spec", check.CRField)
	}
	if check.Type != TypeStatic {
		t.Errorf("Type = %q, want %q", check.Type, TypeStatic)
	}
	if check.Variant != nil {
		t.Errorf("Variant = %#v; the selection check spans all networking TLS variants", check.Variant)
	}
}
