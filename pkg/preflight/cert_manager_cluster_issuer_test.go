package preflight

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	apiv2 "github.com/wandb/operator/api/v2"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestCertManagerClusterIssuerCheckTags(t *testing.T) {
	check := Checks[CertManagerClusterIssuerCheck]
	if check.Type != TypeCluster {
		t.Errorf("Type = %q, want %q", check.Type, TypeCluster)
	}
	if check.CRField != "spec" {
		t.Errorf("CRField = %q, want spec", check.CRField)
	}
	if !reflect.DeepEqual(check.ResourceReqs, []ResourceReq{ReqReadOnly}) {
		t.Errorf("ResourceReqs = %v, want [%s]", check.ResourceReqs, ReqReadOnly)
	}
	wantVariant := CheckVariant{Group: VariantGroupNetworkingTLS, Name: VariantNetworkingTLSCertManagerClusterIssuer}
	if check.Variant == nil || *check.Variant != wantVariant {
		t.Errorf("Variant = %#v, want %#v", check.Variant, wantVariant)
	}
	if len(check.DependsOn) != 0 {
		t.Errorf("DependsOn = %v, want no dependencies for a cluster-scoped resource", check.DependsOn)
	}
}

func TestRunCertManagerClusterIssuerCheckPassesReadyIssuer(t *testing.T) {
	issuer := testCertManagerClusterIssuer("production", []any{
		map[string]any{"type": "Ready", "status": "True", "reason": "Verified"},
	})
	result := Checks[CertManagerClusterIssuerCheck].Run(context.Background(),
		certManagerClusterIssuerSpec("production"), Env{Reader: secretTestReader(t, issuer)})
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "ClusterIssuer production is Ready") {
		t.Fatalf("result = %s %q, want ready pass", result.Outcome, result.Message)
	}
}

func TestRunCertManagerClusterIssuerCheckSkipsOtherTLSVariants(t *testing.T) {
	tests := []struct {
		name string
		tls  *apiv2.TLSConfig
	}{
		{name: "disabled"},
		{name: "existing Secret", tls: &apiv2.TLSConfig{SecretName: "wandb-tls"}},
		{name: "namespaced Issuer", tls: &apiv2.TLSConfig{
			SecretName: "generated", CertManager: &apiv2.CertManagerConfig{Issuer: "production"},
		}},
		{name: "ambiguous issuer configuration", tls: &apiv2.TLSConfig{
			SecretName: "generated", CertManager: &apiv2.CertManagerConfig{
				Issuer: "namespaced", ClusterIssuer: "cluster",
			},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := &apiv2.WeightsAndBiasesSpec{Networking: apiv2.NetworkingSpec{TLS: tt.tls}}
			result := Checks[CertManagerClusterIssuerCheck].Run(context.Background(), spec,
				Env{Reader: secretTestReader(t)})
			if result.Outcome != OutcomeSkipped || !strings.Contains(result.Message, "variant") {
				t.Fatalf("result = %s %q, want variant skip", result.Outcome, result.Message)
			}
		})
	}
}

func TestRunCertManagerClusterIssuerCheckRejectsInvalidIssuer(t *testing.T) {
	tests := []struct {
		name        string
		conditions  []any
		wantMessage string
	}{
		{name: "Ready false", conditions: []any{map[string]any{
			"type": "Ready", "status": "False", "reason": "ErrInitIssuer", "message": "failed to initialize issuer",
		}}, wantMessage: "ErrInitIssuer"},
		{name: "Ready unknown", conditions: []any{map[string]any{
			"type": "Ready", "status": "Unknown", "reason": "Pending",
		}}, wantMessage: "status Unknown"},
		{name: "Ready missing", conditions: []any{map[string]any{
			"type": "Healthy", "status": "True",
		}}, wantMessage: "has no Ready condition"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			issuer := testCertManagerClusterIssuer("production", tt.conditions)
			result := Checks[CertManagerClusterIssuerCheck].Run(context.Background(),
				certManagerClusterIssuerSpec("production"), Env{Reader: secretTestReader(t, issuer)})
			if result.Outcome != OutcomeFail || !strings.Contains(result.Message, tt.wantMessage) {
				t.Fatalf("result = %s %q, want failure containing %q", result.Outcome, result.Message, tt.wantMessage)
			}
		})
	}
}

func TestRunCertManagerClusterIssuerCheckRejectsTerminatingIssuer(t *testing.T) {
	issuer := testCertManagerClusterIssuer("production", []any{
		map[string]any{"type": "Ready", "status": "True"},
	})
	deletedAt := metav1.NewTime(time.Now())
	issuer.SetDeletionTimestamp(&deletedAt)
	issuer.SetFinalizers([]string{"test"})
	result := Checks[CertManagerClusterIssuerCheck].Run(context.Background(),
		certManagerClusterIssuerSpec("production"), Env{Reader: secretTestReader(t, issuer)})
	if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "terminating") {
		t.Fatalf("result = %s %q, want terminating failure", result.Outcome, result.Message)
	}
}

func TestRunCertManagerClusterIssuerCheckMissingIssuerFails(t *testing.T) {
	result := Checks[CertManagerClusterIssuerCheck].Run(context.Background(),
		certManagerClusterIssuerSpec("missing"), Env{Reader: secretTestReader(t)})
	if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "missing ClusterIssuer missing") {
		t.Fatalf("result = %s %q, want missing ClusterIssuer failure", result.Outcome, result.Message)
	}
}

func TestRunCertManagerClusterIssuerCheckValidatesName(t *testing.T) {
	result := Checks[CertManagerClusterIssuerCheck].Run(context.Background(),
		certManagerClusterIssuerSpec(" production "), Env{Reader: secretTestReader(t)})
	if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "leading or trailing whitespace") {
		t.Fatalf("result = %s %q, want whitespace failure", result.Outcome, result.Message)
	}
}

func TestRunCertManagerClusterIssuerCheckWithoutReaderSkips(t *testing.T) {
	result := Checks[CertManagerClusterIssuerCheck].Run(context.Background(),
		certManagerClusterIssuerSpec("production"), Env{})
	if result.Outcome != OutcomeSkipped {
		t.Fatalf("result = %s %q, want skipped", result.Outcome, result.Message)
	}
}

func TestRunCertManagerClusterIssuerCheckReadErrors(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		want     Outcome
		contains string
	}{
		{name: "RBAC error is unknown", err: errors.New("forbidden"), want: OutcomeUnknown, contains: "forbidden"},
		{name: "missing API is a failure", err: &meta.NoKindMatchError{
			GroupKind: schema.GroupKind{Group: "cert-manager.io", Kind: "ClusterIssuer"},
		}, want: OutcomeFail, contains: "ClusterIssuer API is not served"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := Checks[CertManagerClusterIssuerCheck].Run(context.Background(),
				certManagerClusterIssuerSpec("production"), Env{Reader: certManagerIssuerErrorReader{err: tt.err}})
			if result.Outcome != tt.want || !strings.Contains(result.Message, tt.contains) {
				t.Fatalf("result = %s %q, want %s containing %q", result.Outcome, result.Message, tt.want, tt.contains)
			}
		})
	}
}

func certManagerClusterIssuerSpec(name string) *apiv2.WeightsAndBiasesSpec {
	return &apiv2.WeightsAndBiasesSpec{Networking: apiv2.NetworkingSpec{TLS: &apiv2.TLSConfig{
		SecretName: "generated", CertManager: &apiv2.CertManagerConfig{ClusterIssuer: name},
	}}}
}

func testCertManagerClusterIssuer(name string, conditions []any) *unstructured.Unstructured {
	issuer := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": certManagerIssuerGroupVersion,
		"kind":       "ClusterIssuer",
		"metadata":   map[string]any{"name": name},
		"status":     map[string]any{"conditions": conditions},
	}}
	issuer.SetGroupVersionKind(certManagerClusterIssuerGVK)
	return issuer
}
