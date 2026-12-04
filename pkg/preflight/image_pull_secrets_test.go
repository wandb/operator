package preflight

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestImagePullSecretsCheckTags(t *testing.T) {
	check := Checks[ImagePullSecretsCheck]
	if check.Type != TypeCluster {
		t.Errorf("Type = %q, want %q", check.Type, TypeCluster)
	}
	if check.CRField != "spec.global.imagePullSecrets" {
		t.Errorf("CRField = %q", check.CRField)
	}
	if !reflect.DeepEqual(check.ResourceReqs, []ResourceReq{ReqReadOnly}) {
		t.Errorf("ResourceReqs = %v, want [%s]", check.ResourceReqs, ReqReadOnly)
	}
}

func TestRunImagePullSecretsCheckPassesMultipleSecrets(t *testing.T) {
	references := []corev1.LocalObjectReference{{Name: "registry-a"}, {Name: "registry-b"}}
	reader := secretTestReader(t,
		imagePullSecret("wandb", "registry-a", validDockerConfig("registry-a.example.com")),
		imagePullSecret("wandb", "registry-b", validDockerConfig("registry-b.example.com")),
	)

	result := RunImagePullSecretsCheck(context.Background(), &references, Env{Reader: reader, Namespace: "wandb"})
	if result.Outcome != OutcomePass {
		t.Fatalf("result = %s %q, want pass", result.Outcome, result.Message)
	}
	if !strings.Contains(result.Message, "verified 2 image-pull Secret reference(s) across 2 Secret(s)") {
		t.Errorf("message = %q", result.Message)
	}
}

func TestRunImagePullSecretsCheckReportsEveryInvalidSecret(t *testing.T) {
	references := []corev1.LocalObjectReference{
		{Name: "missing"},
		{Name: "opaque"},
		{Name: "missing-key"},
		{Name: "invalid-json"},
	}
	opaque := imagePullSecret("wandb", "opaque", validDockerConfig("registry.example.com"))
	opaque.Type = corev1.SecretTypeOpaque
	reader := secretTestReader(t,
		opaque,
		imagePullSecret("wandb", "missing-key", nil),
		imagePullSecret("wandb", "invalid-json", []byte("not-json")),
	)

	result := RunImagePullSecretsCheck(context.Background(), &references, Env{Reader: reader, Namespace: "wandb"})
	if result.Outcome != OutcomeFail {
		t.Fatalf("result = %s %q, want fail", result.Outcome, result.Message)
	}
	for _, want := range []string{
		"missing Secret wandb/missing",
		"wandb/opaque has type \"Opaque\"",
		"wandb/missing-key has no non-empty \".dockerconfigjson\" key",
		"wandb/invalid-json key \".dockerconfigjson\" is not valid Docker configuration JSON",
	} {
		if !strings.Contains(result.Message, want) {
			t.Errorf("message %q does not contain %q", result.Message, want)
		}
	}
}

func TestRunImagePullSecretsCheckRequiresNamespace(t *testing.T) {
	references := []corev1.LocalObjectReference{{Name: "registry"}}
	result := RunImagePullSecretsCheck(context.Background(), &references, Env{Reader: secretTestReader(t)})
	if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "CR has no namespace") {
		t.Fatalf("result = %s %q, want namespace failure", result.Outcome, result.Message)
	}
}

func TestRunImagePullSecretsCheckWithoutReaderSkips(t *testing.T) {
	references := []corev1.LocalObjectReference{{Name: "registry"}}
	result := RunImagePullSecretsCheck(context.Background(), &references, Env{Namespace: "wandb"})
	if result.Outcome != OutcomeSkipped {
		t.Fatalf("result = %s %q, want skipped", result.Outcome, result.Message)
	}
}

func TestRunImagePullSecretsCheckReadErrorIsUnknown(t *testing.T) {
	references := []corev1.LocalObjectReference{{Name: "registry"}}
	result := RunImagePullSecretsCheck(context.Background(), &references, Env{
		Reader: imagePullSecretErrorReader{err: errors.New("access denied")}, Namespace: "wandb",
	})
	if result.Outcome != OutcomeUnknown || !strings.Contains(result.Message, "access denied") {
		t.Fatalf("result = %s %q, want unknown access error", result.Outcome, result.Message)
	}
}

type imagePullSecretErrorReader struct {
	client.Reader
	err error
}

func (r imagePullSecretErrorReader) Get(context.Context, client.ObjectKey, client.Object, ...client.GetOption) error {
	return r.err
}

func imagePullSecret(namespace, name string, dockerConfig []byte) *corev1.Secret {
	data := map[string][]byte{}
	if dockerConfig != nil {
		data[corev1.DockerConfigJsonKey] = dockerConfig
	}
	secret := secret(namespace, name, data)
	secret.Type = corev1.SecretTypeDockerConfigJson
	return secret
}

func validDockerConfig(host string) []byte {
	return []byte(`{"auths":{"` + host + `":{"username":"user","password":"password","auth":"dXNlcjpwYXNzd29yZA=="}}}`)
}
