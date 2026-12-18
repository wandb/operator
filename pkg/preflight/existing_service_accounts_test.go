package preflight

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity"
	"github.com/wandb/operator/internal/controller/infra/managed/kafka/bufstream"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestExistingServiceAccountCheckTags(t *testing.T) {
	tests := []struct {
		name  string
		field string
		group VariantGroup
	}{
		{WandbExistingServiceAccountCheck, "spec.wandb.serviceAccount", VariantGroupWandbServiceAccount},
		{ManagedClickHouseExistingServiceAccountCheck, "spec.clickhouse.*.managedClickhouse", VariantGroupManagedClickHouseServiceAccount},
		{ManagedKafkaExistingServiceAccountCheck, "spec.kafka.managedKafka", VariantGroupManagedKafkaServiceAccount},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			check := Checks[tt.name]
			if check.Type != TypeCluster {
				t.Errorf("Type = %q, want %q", check.Type, TypeCluster)
			}
			if check.CRField != tt.field {
				t.Errorf("CRField = %q, want %q", check.CRField, tt.field)
			}
			if !reflect.DeepEqual(check.ResourceReqs, []ResourceReq{ReqReadOnly}) {
				t.Errorf("ResourceReqs = %v, want [%s]", check.ResourceReqs, ReqReadOnly)
			}
			wantVariant := CheckVariant{Group: tt.group, Name: VariantServiceAccountExisting}
			if check.Variant == nil || *check.Variant != wantVariant {
				t.Errorf("Variant = %#v, want %#v", check.Variant, wantVariant)
			}
		})
	}
}

func TestRunWandbExistingServiceAccountCheck(t *testing.T) {
	reader := secretTestReader(t,
		serviceAccount("wandb", defaultWandbServiceAccountName),
		serviceAccount("wandb", "workload-identity"),
	)
	tests := []struct {
		name     string
		spec     apiv2.ServiceAccountSpec
		want     Outcome
		contains string
	}{
		{name: "created variant skips", spec: apiv2.ServiceAccountSpec{Create: ptr.To(true)}, want: OutcomeSkipped, contains: "variant"},
		{name: "default existing account", spec: apiv2.ServiceAccountSpec{Create: ptr.To(false)}, want: OutcomePass, contains: "wandb/wandb-app"},
		{name: "named existing account", spec: apiv2.ServiceAccountSpec{Create: ptr.To(false), ServiceAccountName: "workload-identity"}, want: OutcomePass, contains: "wandb/workload-identity"},
		{name: "missing existing account", spec: apiv2.ServiceAccountSpec{Create: ptr.To(false), ServiceAccountName: "missing"}, want: OutcomeFail, contains: "missing ServiceAccount wandb/missing"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := Checks[WandbExistingServiceAccountCheck].Run(context.Background(), &tt.spec,
				Env{Reader: reader, Namespace: "wandb"})
			if result.Outcome != tt.want || !strings.Contains(result.Message, tt.contains) {
				t.Fatalf("result = %s %q, want %s containing %q", result.Outcome, result.Message, tt.want, tt.contains)
			}
		})
	}
}

func TestRunManagedClickHouseExistingServiceAccountCheck(t *testing.T) {
	defaultName := altinity.DefaultSpecName("wandb", "analytics")
	reader := secretTestReader(t,
		serviceAccount("wandb", defaultName),
		serviceAccount("data", "clickhouse-identity"),
	)
	tests := []struct {
		name     string
		spec     apiv2.ManagedClickHouseSpec
		env      Env
		want     Outcome
		contains string
	}{
		{name: "created variant skips", spec: apiv2.ManagedClickHouseSpec{ServiceAccount: apiv2.ManagedServiceAccountSpec{Create: ptr.To(true)}}, env: Env{Reader: reader}, want: OutcomeSkipped, contains: "variant"},
		{name: "derives default account", spec: apiv2.ManagedClickHouseSpec{ServiceAccount: apiv2.ManagedServiceAccountSpec{Create: ptr.To(false)}}, env: Env{Reader: reader, CRName: "wandb", Namespace: "wandb", FieldPath: "spec.clickhouse.analytics.managedClickhouse"}, want: OutcomePass, contains: "wandb/" + defaultName},
		{name: "uses managed namespace and explicit account", spec: apiv2.ManagedClickHouseSpec{Namespace: "data", ServiceAccount: apiv2.ManagedServiceAccountSpec{Create: ptr.To(false), ServiceAccountName: "clickhouse-identity"}}, env: Env{Reader: reader, Namespace: "wandb", FieldPath: "spec.clickhouse.default.managedClickhouse"}, want: OutcomePass, contains: "data/clickhouse-identity"},
		{name: "missing account", spec: apiv2.ManagedClickHouseSpec{Namespace: "data", ServiceAccount: apiv2.ManagedServiceAccountSpec{Create: ptr.To(false), ServiceAccountName: "missing"}}, env: Env{Reader: reader, FieldPath: "spec.clickhouse.default.managedClickhouse"}, want: OutcomeFail, contains: "missing ServiceAccount data/missing"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := Checks[ManagedClickHouseExistingServiceAccountCheck].Run(context.Background(), &tt.spec, tt.env)
			if result.Outcome != tt.want || !strings.Contains(result.Message, tt.contains) {
				t.Fatalf("result = %s %q, want %s containing %q", result.Outcome, result.Message, tt.want, tt.contains)
			}
		})
	}
}

func TestRunManagedKafkaExistingServiceAccountCheck(t *testing.T) {
	defaultName := bufstream.DefaultSpecName("wandb", apiv2.DefaultInstanceName)
	reader := secretTestReader(t,
		serviceAccount("wandb", defaultName),
		serviceAccount("streaming", "kafka-identity"),
	)
	tests := []struct {
		name     string
		spec     apiv2.ManagedKafkaSpec
		env      Env
		want     Outcome
		contains string
	}{
		{name: "created variant skips", spec: apiv2.ManagedKafkaSpec{ServiceAccount: apiv2.ManagedServiceAccountSpec{Create: ptr.To(true)}}, env: Env{Reader: reader}, want: OutcomeSkipped, contains: "variant"},
		{name: "derives default account", spec: apiv2.ManagedKafkaSpec{ServiceAccount: apiv2.ManagedServiceAccountSpec{Create: ptr.To(false)}}, env: Env{Reader: reader, CRName: "wandb", Namespace: "wandb", FieldPath: "spec.kafka.managedKafka"}, want: OutcomePass, contains: "wandb/" + defaultName},
		{name: "uses managed namespace and explicit account", spec: apiv2.ManagedKafkaSpec{Namespace: "streaming", ServiceAccount: apiv2.ManagedServiceAccountSpec{Create: ptr.To(false), ServiceAccountName: "kafka-identity"}}, env: Env{Reader: reader, Namespace: "wandb", FieldPath: "spec.kafka.managedKafka"}, want: OutcomePass, contains: "streaming/kafka-identity"},
		{name: "missing account", spec: apiv2.ManagedKafkaSpec{Namespace: "streaming", ServiceAccount: apiv2.ManagedServiceAccountSpec{Create: ptr.To(false), ServiceAccountName: "missing"}}, env: Env{Reader: reader, FieldPath: "spec.kafka.managedKafka"}, want: OutcomeFail, contains: "missing ServiceAccount streaming/missing"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := Checks[ManagedKafkaExistingServiceAccountCheck].Run(context.Background(), &tt.spec, tt.env)
			if result.Outcome != tt.want || !strings.Contains(result.Message, tt.contains) {
				t.Fatalf("result = %s %q, want %s containing %q", result.Outcome, result.Message, tt.want, tt.contains)
			}
		})
	}
}

func TestRunExistingServiceAccountCheckWithoutReaderSkips(t *testing.T) {
	spec := apiv2.ServiceAccountSpec{Create: ptr.To(false), ServiceAccountName: "existing"}
	result := Checks[WandbExistingServiceAccountCheck].Run(context.Background(), &spec, Env{Namespace: "wandb"})
	if result.Outcome != OutcomeSkipped {
		t.Fatalf("result = %s %q, want skipped", result.Outcome, result.Message)
	}
}

func TestRunExistingServiceAccountCheckReadErrorIsUnknown(t *testing.T) {
	spec := apiv2.ServiceAccountSpec{Create: ptr.To(false), ServiceAccountName: "existing"}
	result := Checks[WandbExistingServiceAccountCheck].Run(context.Background(), &spec, Env{
		Reader: serviceAccountErrorReader{err: errors.New("access denied")}, Namespace: "wandb",
	})
	if result.Outcome != OutcomeUnknown || !strings.Contains(result.Message, "access denied") {
		t.Fatalf("result = %s %q, want unknown access error", result.Outcome, result.Message)
	}
}

type serviceAccountErrorReader struct {
	client.Reader
	err error
}

func (r serviceAccountErrorReader) Get(context.Context, client.ObjectKey, client.Object, ...client.GetOption) error {
	return r.err
}

func serviceAccount(namespace, name string) *corev1.ServiceAccount {
	return &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
}
