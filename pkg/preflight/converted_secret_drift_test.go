package preflight

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	apiv2 "github.com/wandb/operator/api/v2"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestConvertedSecretDriftCheckTags(t *testing.T) {
	check := Checks[ConvertedSecretDriftCheck]
	if check.Type != TypeCluster {
		t.Errorf("Type = %q, want %q", check.Type, TypeCluster)
	}
	if check.CRField != "spec" {
		t.Errorf("CRField = %q, want spec", check.CRField)
	}
	if !reflect.DeepEqual(check.ResourceReqs, []ResourceReq{ReqReadOnly}) {
		t.Errorf("ResourceReqs = %v, want [%s]", check.ResourceReqs, ReqReadOnly)
	}
	if check.Variant != nil || len(check.Covers) != 0 ||
		!reflect.DeepEqual(check.DependsOn, []string{NamespaceValidationCheck, CRNameValidationCheck}) {
		t.Errorf("unexpected relationships: variant=%#v covers=%v dependsOn=%v", check.Variant, check.Covers, check.DependsOn)
	}
}

func TestRunConvertedSecretDriftCheckNoConvertedSecrets(t *testing.T) {
	result := RunConvertedSecretDriftCheck(context.Background(), convertedSecretSpec(), convertedSecretEnv(convertedSecretReader{}))
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "no converted Secrets") {
		t.Fatalf("result = %s %q, want no-secret pass", result.Outcome, result.Message)
	}
}

func TestRunConvertedSecretDriftCheckAcceptsOperatorManagedKeys(t *testing.T) {
	secret := convertedSecret("wandb-mysql-converted", map[string][]byte{
		"host": []byte("mysql.internal"), "password": []byte("do-not-print"),
	})
	secret.ManagedFields = []metav1.ManagedFieldsEntry{
		convertedSecretManagedFields(convertedSecretFieldManager, time.Unix(20, 0), "host", "password"),
		convertedSecretManagedFields("kubectl", time.Unix(10, 0), "host"),
	}
	result := RunConvertedSecretDriftCheck(context.Background(), convertedSecretSpec(),
		convertedSecretEnv(convertedSecretReader{secrets: map[string]*corev1.Secret{secret.Name: secret}}))
	if result.Outcome != OutcomePass || strings.Contains(result.Message, "warning:") {
		t.Fatalf("result = %s %q, want clean pass", result.Outcome, result.Message)
	}
}

func TestRunConvertedSecretDriftCheckWarnsWithoutExposingValues(t *testing.T) {
	secret := convertedSecret("wandb-mysql-converted", map[string][]byte{
		"host": []byte("mysql.internal"), "password": []byte("do-not-print"), "manual": []byte("also-secret"),
	})
	secret.ManagedFields = []metav1.ManagedFieldsEntry{
		convertedSecretManagedFields(convertedSecretFieldManager, time.Unix(10, 0), "host", "password"),
		convertedSecretManagedFields("kubectl-edit", time.Unix(20, 0), "password", "manual"),
	}
	result := RunConvertedSecretDriftCheck(context.Background(), convertedSecretSpec(),
		convertedSecretEnv(convertedSecretReader{secrets: map[string]*corev1.Secret{secret.Name: secret}}))

	if result.Outcome != OutcomePass || !strings.HasPrefix(result.Message, "warning:") {
		t.Fatalf("result = %s %q, want advisory warning", result.Outcome, result.Message)
	}
	for _, expected := range []string{"unreferenced key \"manual\"", "key \"password\" was last managed by \"kubectl-edit\"", "separate Secret"} {
		if !strings.Contains(result.Message, expected) {
			t.Errorf("message %q does not contain %q", result.Message, expected)
		}
	}
	for _, secretValue := range []string{"mysql.internal", "do-not-print", "also-secret"} {
		if strings.Contains(result.Message, secretValue) {
			t.Errorf("message exposed Secret value %q: %q", secretValue, result.Message)
		}
	}
}

func TestRunConvertedSecretDriftCheckLeavesMissingKeysToReferencedSecretsCheck(t *testing.T) {
	secret := convertedSecret("wandb-mysql-converted", map[string][]byte{"host": []byte("mysql.internal")})
	result := RunConvertedSecretDriftCheck(context.Background(), convertedSecretSpec(),
		convertedSecretEnv(convertedSecretReader{secrets: map[string]*corev1.Secret{secret.Name: secret}}))
	if result.Outcome != OutcomePass || strings.Contains(result.Message, "warning:") {
		t.Fatalf("result = %s %q, want drift-only pass", result.Outcome, result.Message)
	}
}

func TestRunConvertedSecretDriftCheckUnavailableInputs(t *testing.T) {
	tests := []struct {
		name     string
		spec     *apiv2.WeightsAndBiasesSpec
		env      Env
		want     Outcome
		contains string
	}{
		{name: "missing spec", env: convertedSecretEnv(nil), want: OutcomeUnknown, contains: "candidate spec"},
		{name: "no reader", spec: convertedSecretSpec(), env: convertedSecretEnv(nil), want: OutcomeSkipped, contains: "cluster reads"},
		{
			name: "forbidden Secret read", spec: convertedSecretSpec(),
			env:  convertedSecretEnv(convertedSecretReader{err: errors.New("forbidden")}),
			want: OutcomeUnknown, contains: "forbidden",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := RunConvertedSecretDriftCheck(context.Background(), tt.spec, tt.env)
			if result.Outcome != tt.want || !strings.Contains(result.Message, tt.contains) {
				t.Fatalf("result = %s %q, want %s containing %q", result.Outcome, result.Message, tt.want, tt.contains)
			}
		})
	}
}

func convertedSecretSpec() *apiv2.WeightsAndBiasesSpec {
	return &apiv2.WeightsAndBiasesSpec{MySQL: map[string]apiv2.MySQLSpec{
		apiv2.DefaultInstanceName: {ExternalMysql: &apiv2.MysqlConnection{
			Host:     apiv2.ValueFromSecret("wandb-mysql-converted", "host", false),
			Password: apiv2.ValueFromSecret("wandb-mysql-converted", "password", false),
		}},
	}}
}

func convertedSecretEnv(reader client.Reader) Env {
	return Env{Reader: reader, CRName: "wandb", Namespace: "wandb"}
}

func convertedSecret(name string, data map[string][]byte) *corev1.Secret {
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "wandb"}, Data: data}
}

func convertedSecretManagedFields(manager string, timestamp time.Time, keys ...string) metav1.ManagedFieldsEntry {
	data := map[string]any{}
	for _, key := range keys {
		data["f:"+key] = map[string]any{}
	}
	fields, _ := json.Marshal(map[string]any{"f:data": data})
	managedTime := metav1.NewTime(timestamp)
	return metav1.ManagedFieldsEntry{
		Manager: manager, Operation: metav1.ManagedFieldsOperationUpdate, APIVersion: "v1",
		Time: &managedTime, FieldsType: "FieldsV1", FieldsV1: &metav1.FieldsV1{Raw: fields},
	}
}

type convertedSecretReader struct {
	client.Reader
	secrets map[string]*corev1.Secret
	err     error
}

func (r convertedSecretReader) Get(_ context.Context, key types.NamespacedName, object client.Object, _ ...client.GetOption) error {
	if r.err != nil {
		return r.err
	}
	secret, found := r.secrets[key.Name]
	if !found || secret.Namespace != key.Namespace {
		return apierrors.NewNotFound(schema.GroupResource{Resource: "secrets"}, key.Name)
	}
	secret.DeepCopyInto(object.(*corev1.Secret))
	return nil
}
