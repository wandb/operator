package preflight

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestCACertsConfigMapCheckTags(t *testing.T) {
	check := Checks[CACertsConfigMapCheck]
	if check.Type != TypeCluster {
		t.Errorf("Type = %q, want %q", check.Type, TypeCluster)
	}
	if check.CRField != "spec.global.caCertsConfigMap" {
		t.Errorf("CRField = %q", check.CRField)
	}
	if !reflect.DeepEqual(check.ResourceReqs, []ResourceReq{ReqReadOnly}) {
		t.Errorf("ResourceReqs = %v, want [%s]", check.ResourceReqs, ReqReadOnly)
	}
}

func TestRunCACertsConfigMapCheckPassesDataAndBinaryData(t *testing.T) {
	now := time.Now()
	dataCA := testCertPEM(t, "data-root", now.Add(-time.Hour), now.Add(24*time.Hour))
	binaryCA := testCertPEM(t, "binary-root", now.Add(-time.Hour), now.Add(24*time.Hour))
	name := "corp-ca-certs"
	reader := secretTestReader(t, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: "wandb", Name: name},
		Data:       map[string]string{"data.crt": dataCA},
		BinaryData: map[string][]byte{"binary.crt": []byte(binaryCA)},
	})

	result := RunCACertsConfigMapCheck(context.Background(), &name, Env{Reader: reader, Namespace: "wandb"})
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "2 currently valid CA certificate(s)") {
		t.Fatalf("result = %s %q, want pass with two certificates", result.Outcome, result.Message)
	}
}

func TestRunCACertsConfigMapCheckReportsInvalidEntries(t *testing.T) {
	now := time.Now()
	validCA := testCertPEM(t, "corp-root", now.Add(-time.Hour), now.Add(24*time.Hour))
	name := "corp-ca-certs"
	reader := secretTestReader(t, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: "wandb", Name: name},
		Data: map[string]string{
			"ignored.pem": validCA,
			"invalid.crt": "not a certificate",
		},
	})

	result := RunCACertsConfigMapCheck(context.Background(), &name, Env{Reader: reader, Namespace: "wandb"})
	if result.Outcome != OutcomeFail {
		t.Fatalf("result = %s %q, want fail", result.Outcome, result.Message)
	}
	for _, want := range []string{"ignored.pem", "does not end in .crt", "invalid.crt", "contains no PEM certificate"} {
		if !strings.Contains(result.Message, want) {
			t.Errorf("message %q does not contain %q", result.Message, want)
		}
	}
}

func TestRunCACertsConfigMapCheckMissingOrEmptyConfigMapFails(t *testing.T) {
	name := "corp-ca-certs"
	for _, tt := range []struct {
		name     string
		reader   client.Reader
		contains string
	}{
		{name: "missing", reader: secretTestReader(t), contains: "missing ConfigMap wandb/corp-ca-certs"},
		{name: "empty", reader: secretTestReader(t, &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Namespace: "wandb", Name: name},
		}), contains: "contains no CA certificate entries"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			result := RunCACertsConfigMapCheck(context.Background(), &name, Env{Reader: tt.reader, Namespace: "wandb"})
			if result.Outcome != OutcomeFail || !strings.Contains(result.Message, tt.contains) {
				t.Fatalf("result = %s %q, want fail containing %q", result.Outcome, result.Message, tt.contains)
			}
		})
	}
}

func TestRunCACertsConfigMapCheckRequiresNamespace(t *testing.T) {
	name := "corp-ca-certs"
	result := RunCACertsConfigMapCheck(context.Background(), &name, Env{Reader: secretTestReader(t)})
	if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "CR has no namespace") {
		t.Fatalf("result = %s %q, want namespace failure", result.Outcome, result.Message)
	}
}

func TestRunCACertsConfigMapCheckRejectsWhitespaceInName(t *testing.T) {
	name := " corp-ca-certs "
	result := RunCACertsConfigMapCheck(context.Background(), &name, Env{Reader: secretTestReader(t), Namespace: "wandb"})
	if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "leading or trailing whitespace") {
		t.Fatalf("result = %s %q, want name failure", result.Outcome, result.Message)
	}
}

func TestRunCACertsConfigMapCheckWithoutReaderSkips(t *testing.T) {
	name := "corp-ca-certs"
	result := RunCACertsConfigMapCheck(context.Background(), &name, Env{Namespace: "wandb"})
	if result.Outcome != OutcomeSkipped {
		t.Fatalf("result = %s %q, want skipped", result.Outcome, result.Message)
	}
}

func TestRunCACertsConfigMapCheckReadErrorIsUnknown(t *testing.T) {
	name := "corp-ca-certs"
	result := RunCACertsConfigMapCheck(context.Background(), &name, Env{
		Reader: imagePullSecretErrorReader{err: errors.New("access denied")}, Namespace: "wandb",
	})
	if result.Outcome != OutcomeUnknown || !strings.Contains(result.Message, "access denied") {
		t.Fatalf("result = %s %q, want unknown access error", result.Outcome, result.Message)
	}
}
