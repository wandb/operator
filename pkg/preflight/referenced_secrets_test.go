package preflight

import (
	"context"
	"reflect"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestReferencedSecretsCheckTags(t *testing.T) {
	check := Checks[ReferencedSecretsCheck]
	if check.Type != TypeCluster {
		t.Errorf("Type = %q, want %q", check.Type, TypeCluster)
	}
	if check.CRField != "spec" {
		t.Errorf("CRField = %q, want spec", check.CRField)
	}
	if !reflect.DeepEqual(check.ResourceReqs, []ResourceReq{ReqReadOnly}) {
		t.Errorf("ResourceReqs = %v, want [%s]", check.ResourceReqs, ReqReadOnly)
	}
}

func TestRunReferencedSecretsCheckVerifiesEverySecretVariant(t *testing.T) {
	spec := &apiv2.WeightsAndBiasesSpec{
		Global: apiv2.GlobalSpec{ImagePullSecrets: []corev1.LocalObjectReference{{Name: "registry"}}},
		Wandb: apiv2.WandbAppSpec{
			OIDC: apiv2.OidcSpec{ClientSecret: apiv2.ValueFromSecret("oidc", "client-secret", false)},
			LegacyOverrides: map[string]apiv2.LegacyOverrides{
				"api": {Env: []corev1.EnvVar{{
					Name: "TOKEN",
					ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: "legacy"},
						Key:                  "token",
					}},
				}}},
			},
		},
		Networking: apiv2.NetworkingSpec{
			TLS: &apiv2.TLSConfig{SecretName: "ingress-tls"},
			GatewayAPI: &apiv2.GatewayAPIConfig{Gateway: apiv2.GatewayConfig{
				Listeners: []apiv2.GatewayListener{{
					Name: "https",
					TLS: &apiv2.ListenerTLSConfig{CertificateRef: &apiv2.SecretRef{
						Name: "gateway-tls", Namespace: "shared-gateway",
					}},
				}},
			}},
		},
	}

	reader := secretTestReader(t,
		secret("wandb", "registry", map[string][]byte{corev1.DockerConfigJsonKey: []byte(`{"auths":{}}`)}),
		secret("wandb", "oidc", map[string][]byte{"client-secret": []byte("secret")}),
		secret("wandb", "legacy", map[string][]byte{"token": []byte("token")}),
		secret("wandb", "ingress-tls", tlsData()),
		secret("shared-gateway", "gateway-tls", tlsData()),
	)

	result := RunReferencedSecretsCheck(context.Background(), spec, Env{Reader: reader, Namespace: "wandb"})
	if result.Outcome != OutcomePass {
		t.Fatalf("result = %s %q, want pass", result.Outcome, result.Message)
	}
	if !strings.Contains(result.Message, "verified 5 Secret reference(s) across 5 Secret(s)") {
		t.Errorf("message = %q", result.Message)
	}
}

func TestRunReferencedSecretsCheckReportsAllConfigurationProblems(t *testing.T) {
	spec := &apiv2.WeightsAndBiasesSpec{
		Wandb: apiv2.WandbAppSpec{
			OIDC: apiv2.OidcSpec{ClientSecret: apiv2.ValueFromSecret("oidc", "client-secret", false)},
			Notifications: &apiv2.NotificationsSpec{Slack: &apiv2.SlackSpec{
				ClientSecret: apiv2.ValueFromSecret("missing", "client-secret", false),
			}},
			LegacyOverrides: map[string]apiv2.LegacyOverrides{
				"api": {Env: []corev1.EnvVar{{
					Name: "BINARY",
					ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: "binary"},
						Key:                  "value",
					}},
				}}},
			},
		},
	}
	reader := secretTestReader(t,
		secret("wandb", "oidc", map[string][]byte{"wrong-key": []byte("secret")}),
		secret("wandb", "binary", map[string][]byte{"value": {0xff, 0xfe}}),
	)

	result := RunReferencedSecretsCheck(context.Background(), spec, Env{Reader: reader, Namespace: "wandb"})
	if result.Outcome != OutcomeFail {
		t.Fatalf("result = %s %q, want fail", result.Outcome, result.Message)
	}
	for _, want := range []string{"missing Secret wandb/missing", "has no key \"client-secret\"", "is not valid UTF-8"} {
		if !strings.Contains(result.Message, want) {
			t.Errorf("message %q does not contain %q", result.Message, want)
		}
	}
}

func TestRunReferencedSecretsCheckAllowsMissingOptionalKey(t *testing.T) {
	optional := true
	spec := &apiv2.WeightsAndBiasesSpec{Wandb: apiv2.WandbAppSpec{
		OIDC: apiv2.OidcSpec{ClientSecret: apiv2.ValueFromSelector(corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: "oidc"},
			Key:                  "client-secret",
			Optional:             &optional,
		})},
	}}
	reader := secretTestReader(t, secret("wandb", "oidc", nil))

	result := RunReferencedSecretsCheck(context.Background(), spec, Env{Reader: reader, Namespace: "wandb"})
	if result.Outcome != OutcomePass {
		t.Fatalf("result = %s %q, want pass", result.Outcome, result.Message)
	}
}

func TestRunReferencedSecretsCheckIgnoresCertManagerOutputSecret(t *testing.T) {
	spec := &apiv2.WeightsAndBiasesSpec{Networking: apiv2.NetworkingSpec{
		TLS: &apiv2.TLSConfig{
			SecretName:  "generated-by-cert-manager",
			CertManager: &apiv2.CertManagerConfig{ClusterIssuer: "production"},
		},
		GatewayAPI: &apiv2.GatewayAPIConfig{Gateway: apiv2.GatewayConfig{
			Listeners: []apiv2.GatewayListener{{
				Name: "https",
				TLS: &apiv2.ListenerTLSConfig{CertificateRef: &apiv2.SecretRef{
					Name: "generated-by-cert-manager",
				}},
			}},
		}},
	}}

	result := RunReferencedSecretsCheck(context.Background(), spec, Env{
		Reader: secretTestReader(t), Namespace: "wandb",
	})
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "no Secret references") {
		t.Fatalf("result = %s %q, want no-reference pass", result.Outcome, result.Message)
	}
}

func TestRunReferencedSecretsCheckWithoutClusterReaderSkips(t *testing.T) {
	result := RunReferencedSecretsCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, Env{})
	if result.Outcome != OutcomeSkipped {
		t.Fatalf("result = %s %q, want skipped", result.Outcome, result.Message)
	}
}

func secretTestReader(t *testing.T, objects ...client.Object) client.Reader {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
}

func secret(namespace, name string, data map[string][]byte) *corev1.Secret {
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}, Data: data}
}

func tlsData() map[string][]byte {
	return map[string][]byte{
		corev1.TLSCertKey:       []byte("certificate"),
		corev1.TLSPrivateKeyKey: []byte("private-key"),
	}
}
