package preflight

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestCertManagerIssuerCheckTags(t *testing.T) {
	check := Checks[CertManagerIssuerCheck]
	if check.Type != TypeCluster {
		t.Errorf("Type = %q, want %q", check.Type, TypeCluster)
	}
	if check.CRField != "spec" {
		t.Errorf("CRField = %q, want spec", check.CRField)
	}
	if !reflect.DeepEqual(check.ResourceReqs, []ResourceReq{ReqReadOnly}) {
		t.Errorf("ResourceReqs = %v, want [%s]", check.ResourceReqs, ReqReadOnly)
	}
	wantVariant := CheckVariant{Group: VariantGroupNetworkingTLS, Name: VariantNetworkingTLSCertManagerIssuer}
	if check.Variant == nil || *check.Variant != wantVariant {
		t.Errorf("Variant = %#v, want %#v", check.Variant, wantVariant)
	}
}

func TestRunCertManagerIssuerCheckPassesReadyIssuer(t *testing.T) {
	issuer := testCertManagerIssuer("wandb", "production", []any{
		map[string]any{"type": "Ready", "status": "True", "reason": "Verified"},
	})
	result := Checks[CertManagerIssuerCheck].Run(context.Background(),
		certManagerIssuerSpec("production"), Env{Reader: secretTestReader(t, issuer), Namespace: "wandb"})
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "wandb/production is Ready") {
		t.Fatalf("result = %s %q, want ready pass", result.Outcome, result.Message)
	}
}

func TestRunCertManagerIssuerCheckSkipsOtherTLSVariants(t *testing.T) {
	tests := []struct {
		name string
		tls  *apiv2.TLSConfig
	}{
		{name: "disabled"},
		{name: "existing Secret", tls: &apiv2.TLSConfig{SecretName: "wandb-tls"}},
		{name: "ClusterIssuer", tls: &apiv2.TLSConfig{SecretName: "generated", CertManager: &apiv2.CertManagerConfig{ClusterIssuer: "production"}}},
		{name: "ambiguous issuer configuration", tls: &apiv2.TLSConfig{SecretName: "generated", CertManager: &apiv2.CertManagerConfig{Issuer: "namespaced", ClusterIssuer: "cluster"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := &apiv2.WeightsAndBiasesSpec{Networking: apiv2.NetworkingSpec{TLS: tt.tls}}
			result := Checks[CertManagerIssuerCheck].Run(context.Background(), spec,
				Env{Reader: secretTestReader(t), Namespace: "wandb"})
			if result.Outcome != OutcomeSkipped || !strings.Contains(result.Message, "variant") {
				t.Fatalf("result = %s %q, want variant skip", result.Outcome, result.Message)
			}
		})
	}
}

func TestRunCertManagerIssuerCheckRejectsNotReadyIssuer(t *testing.T) {
	tests := []struct {
		name       string
		conditions []any
		contains   []string
	}{
		{name: "Ready false", conditions: []any{map[string]any{
			"type": "Ready", "status": "False", "reason": "ErrInitIssuer", "message": "failed to initialize issuer",
		}}, contains: []string{"not Ready", "ErrInitIssuer", "failed to initialize issuer"}},
		{name: "Ready unknown", conditions: []any{map[string]any{
			"type": "Ready", "status": "Unknown", "reason": "Pending",
		}}, contains: []string{"not Ready", "status Unknown", "Pending"}},
		{name: "no Ready condition", conditions: []any{map[string]any{
			"type": "Healthy", "status": "True",
		}}, contains: []string{"has no Ready condition"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			issuer := testCertManagerIssuer("wandb", "production", tt.conditions)
			result := Checks[CertManagerIssuerCheck].Run(context.Background(),
				certManagerIssuerSpec("production"), Env{Reader: secretTestReader(t, issuer), Namespace: "wandb"})
			if result.Outcome != OutcomeFail {
				t.Fatalf("result = %s %q, want fail", result.Outcome, result.Message)
			}
			for _, want := range tt.contains {
				if !strings.Contains(result.Message, want) {
					t.Errorf("message %q does not contain %q", result.Message, want)
				}
			}
		})
	}
}

func TestRunCertManagerIssuerCheckMissingIssuerFails(t *testing.T) {
	result := Checks[CertManagerIssuerCheck].Run(context.Background(),
		certManagerIssuerSpec("missing"), Env{Reader: secretTestReader(t), Namespace: "wandb"})
	if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "missing Issuer wandb/missing") {
		t.Fatalf("result = %s %q, want missing Issuer failure", result.Outcome, result.Message)
	}
}

func TestRunCertManagerIssuerCheckWithoutReaderSkips(t *testing.T) {
	result := Checks[CertManagerIssuerCheck].Run(context.Background(),
		certManagerIssuerSpec("production"), Env{Namespace: "wandb"})
	if result.Outcome != OutcomeSkipped {
		t.Fatalf("result = %s %q, want skipped", result.Outcome, result.Message)
	}
}

func TestRunCertManagerIssuerCheckReadErrors(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		want     Outcome
		contains string
	}{
		{name: "RBAC error is unknown", err: errors.New("forbidden"), want: OutcomeUnknown, contains: "forbidden"},
		{name: "missing API is a failure", err: &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: "cert-manager.io", Kind: "Issuer"}}, want: OutcomeFail, contains: "API is not served"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := Checks[CertManagerIssuerCheck].Run(context.Background(),
				certManagerIssuerSpec("production"), Env{
					Reader: certManagerIssuerErrorReader{err: tt.err}, Namespace: "wandb",
				})
			if result.Outcome != tt.want || !strings.Contains(result.Message, tt.contains) {
				t.Fatalf("result = %s %q, want %s containing %q", result.Outcome, result.Message, tt.want, tt.contains)
			}
		})
	}
}

func certManagerIssuerSpec(name string) *apiv2.WeightsAndBiasesSpec {
	return &apiv2.WeightsAndBiasesSpec{Networking: apiv2.NetworkingSpec{TLS: &apiv2.TLSConfig{
		SecretName: "generated", CertManager: &apiv2.CertManagerConfig{Issuer: name},
	}}}
}

func testCertManagerIssuer(namespace, name string, conditions []any) *unstructured.Unstructured {
	issuer := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": certManagerIssuerGroupVersion,
		"kind":       "Issuer",
		"metadata": map[string]any{
			"namespace": namespace,
			"name":      name,
		},
		"status": map[string]any{"conditions": conditions},
	}}
	issuer.SetGroupVersionKind(certManagerIssuerGVK)
	return issuer
}

type certManagerIssuerErrorReader struct {
	client.Reader
	err error
}

func (r certManagerIssuerErrorReader) Get(context.Context, client.ObjectKey, client.Object, ...client.GetOption) error {
	return r.err
}
