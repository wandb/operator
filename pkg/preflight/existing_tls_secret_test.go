package preflight

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"reflect"
	"strings"
	"testing"
	"time"

	apiv2 "github.com/wandb/operator/api/v2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestExistingTLSSecretCheckTags(t *testing.T) {
	check := Checks[ExistingTLSSecretCheck]
	if check.Type != TypeCluster {
		t.Errorf("Type = %q, want %q", check.Type, TypeCluster)
	}
	if check.CRField != "spec" {
		t.Errorf("CRField = %q, want spec", check.CRField)
	}
	if !reflect.DeepEqual(check.ResourceReqs, []ResourceReq{ReqReadOnly}) {
		t.Errorf("ResourceReqs = %v, want [%s]", check.ResourceReqs, ReqReadOnly)
	}
	wantVariant := CheckVariant{Group: VariantGroupNetworkingTLS, Name: VariantNetworkingTLSExistingSecret}
	if check.Variant == nil || *check.Variant != wantVariant {
		t.Errorf("Variant = %#v, want %#v", check.Variant, wantVariant)
	}
}

func TestRunExistingTLSSecretCheckPassesValidSecret(t *testing.T) {
	certificate, privateKey := testTLSKeyPair(t, []string{"wandb.example.com", "alternate.example.com"},
		time.Now().Add(-time.Hour), time.Now().Add(24*time.Hour))
	reader := secretTestReader(t, tlsSecret("wandb", "wandb-tls", certificate, privateKey))
	spec := existingTLSSecretSpec("https://wandb.example.com", "wandb-tls")
	spec.Wandb.AdditionalHostnames = []string{"alternate.example.com", "wandb.example.com"}

	result := Checks[ExistingTLSSecretCheck].Run(context.Background(), spec,
		Env{Reader: reader, Namespace: "wandb"})
	if result.Outcome != OutcomePass {
		t.Fatalf("result = %s %q, want pass", result.Outcome, result.Message)
	}
	for _, hostname := range []string{"wandb.example.com", "alternate.example.com"} {
		if !strings.Contains(result.Message, hostname) {
			t.Errorf("message %q does not contain %q", result.Message, hostname)
		}
	}
}

func TestRunExistingTLSSecretCheckSkipsOtherTLSVariants(t *testing.T) {
	tests := []struct {
		name string
		tls  *apiv2.TLSConfig
	}{
		{name: "disabled"},
		{name: "empty configuration", tls: &apiv2.TLSConfig{}},
		{name: "cert-manager Issuer", tls: &apiv2.TLSConfig{SecretName: "generated", CertManager: &apiv2.CertManagerConfig{Issuer: "issuer"}}},
		{name: "cert-manager ClusterIssuer", tls: &apiv2.TLSConfig{SecretName: "generated", CertManager: &apiv2.CertManagerConfig{ClusterIssuer: "issuer"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := &apiv2.WeightsAndBiasesSpec{Networking: apiv2.NetworkingSpec{TLS: tt.tls}}
			result := Checks[ExistingTLSSecretCheck].Run(context.Background(), spec,
				Env{Reader: secretTestReader(t), Namespace: "wandb"})
			if result.Outcome != OutcomeSkipped || !strings.Contains(result.Message, "variant") {
				t.Fatalf("result = %s %q, want variant skip", result.Outcome, result.Message)
			}
		})
	}
}

func TestRunExistingTLSSecretCheckRejectsInvalidSecrets(t *testing.T) {
	now := time.Now()
	validCertificate, validKey := testTLSKeyPair(t, []string{"wandb.example.com"},
		now.Add(-time.Hour), now.Add(24*time.Hour))
	otherCertificate, otherKey := testTLSKeyPair(t, []string{"other.example.com"},
		now.Add(-time.Hour), now.Add(24*time.Hour))
	expiredCertificate, expiredKey := testTLSKeyPair(t, []string{"wandb.example.com"},
		now.Add(-48*time.Hour), now.Add(-24*time.Hour))
	futureCertificate, futureKey := testTLSKeyPair(t, []string{"wandb.example.com"},
		now.Add(24*time.Hour), now.Add(48*time.Hour))

	tests := []struct {
		name     string
		secret   *corev1.Secret
		contains []string
	}{
		{name: "wrong Secret type", secret: tlsSecret("wandb", "wandb-tls", validCertificate, validKey), contains: []string{"type is", string(corev1.SecretTypeTLS)}},
		{name: "missing TLS keys", secret: &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "wandb", Name: "wandb-tls"}, Type: corev1.SecretTypeTLS}, contains: []string{corev1.TLSCertKey, corev1.TLSPrivateKeyKey}},
		{name: "unrecognized PEM label is not reflected", secret: tlsSecret("wandb", "wandb-tls", []byte("-----BEGIN hunter2-password-----\nc2VjcmV0\n-----END hunter2-password-----\n"), validKey), contains: []string{"do not form a valid matching TLS key pair"}},
		{name: "mismatched key", secret: tlsSecret("wandb", "wandb-tls", validCertificate, otherKey), contains: []string{"do not form a valid matching TLS key pair"}},
		{name: "expired certificate", secret: tlsSecret("wandb", "wandb-tls", expiredCertificate, expiredKey), contains: []string{"expired"}},
		{name: "not yet valid certificate", secret: tlsSecret("wandb", "wandb-tls", futureCertificate, futureKey), contains: []string{"not valid until"}},
		{name: "hostname mismatch", secret: tlsSecret("wandb", "wandb-tls", otherCertificate, otherKey), contains: []string{"does not cover hostname", "wandb.example.com"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.name == "wrong Secret type" {
				tt.secret.Type = corev1.SecretTypeOpaque
			}
			reader := secretTestReader(t, tt.secret)
			result := Checks[ExistingTLSSecretCheck].Run(context.Background(),
				existingTLSSecretSpec("wandb.example.com", "wandb-tls"), Env{Reader: reader, Namespace: "wandb"})
			if result.Outcome != OutcomeFail {
				t.Fatalf("result = %s %q, want fail", result.Outcome, result.Message)
			}
			for _, want := range tt.contains {
				if !strings.Contains(result.Message, want) {
					t.Errorf("message %q does not contain %q", result.Message, want)
				}
			}
			if strings.Contains(result.Message, "hunter2") || strings.Contains(result.Message, "c2VjcmV0") {
				t.Errorf("message leaks Secret data: %q", result.Message)
			}
		})
	}
}

func TestRunExistingTLSSecretCheckMissingSecretFails(t *testing.T) {
	result := Checks[ExistingTLSSecretCheck].Run(context.Background(),
		existingTLSSecretSpec("wandb.example.com", "missing"),
		Env{Reader: secretTestReader(t), Namespace: "wandb"})
	if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "missing Secret wandb/missing") {
		t.Fatalf("result = %s %q, want missing Secret failure", result.Outcome, result.Message)
	}
}

func TestRunExistingTLSSecretCheckWithoutReaderSkips(t *testing.T) {
	result := Checks[ExistingTLSSecretCheck].Run(context.Background(),
		existingTLSSecretSpec("wandb.example.com", "wandb-tls"), Env{Namespace: "wandb"})
	if result.Outcome != OutcomeSkipped {
		t.Fatalf("result = %s %q, want skipped", result.Outcome, result.Message)
	}
}

func TestRunExistingTLSSecretCheckReadErrorIsUnknown(t *testing.T) {
	result := Checks[ExistingTLSSecretCheck].Run(context.Background(),
		existingTLSSecretSpec("wandb.example.com", "wandb-tls"), Env{
			Reader: tlsSecretErrorReader{err: errors.New("access denied")}, Namespace: "wandb",
		})
	if result.Outcome != OutcomeUnknown || !strings.Contains(result.Message, "access denied") {
		t.Fatalf("result = %s %q, want unknown access error", result.Outcome, result.Message)
	}
}

func existingTLSSecretSpec(hostname, secretName string) *apiv2.WeightsAndBiasesSpec {
	return &apiv2.WeightsAndBiasesSpec{
		Wandb:      apiv2.WandbAppSpec{Hostname: hostname},
		Networking: apiv2.NetworkingSpec{TLS: &apiv2.TLSConfig{SecretName: secretName}},
	}
}

func tlsSecret(namespace, name string, certificate, privateKey []byte) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Type:       corev1.SecretTypeTLS,
		Data: map[string][]byte{
			corev1.TLSCertKey:       certificate,
			corev1.TLSPrivateKeyKey: privateKey,
		},
	}
}

func testTLSKeyPair(t *testing.T, dnsNames []string, notBefore, notAfter time.Time) ([]byte, []byte) {
	t.Helper()
	privateKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: dnsNames[0]},
		DNSNames:     dnsNames,
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &privateKey.PublicKey, privateKey)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(privateKey)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
}

type tlsSecretErrorReader struct {
	client.Reader
	err error
}

func (r tlsSecretErrorReader) Get(context.Context, client.ObjectKey, client.Object, ...client.GetOption) error {
	return r.err
}
