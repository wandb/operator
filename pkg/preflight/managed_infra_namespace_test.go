package preflight

import (
	"context"
	"errors"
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

func TestManagedInfraNamespaceCheckTags(t *testing.T) {
	check := Checks[ManagedInfraNamespaceCheck]
	if check.Type != TypeCluster {
		t.Errorf("Type = %q, want %q", check.Type, TypeCluster)
	}
	if check.CRField != "spec" {
		t.Errorf("CRField = %q, want spec", check.CRField)
	}
	if !reflect.DeepEqual(check.ResourceReqs, []ResourceReq{ReqReadOnly}) {
		t.Errorf("ResourceReqs = %v, want [%s]", check.ResourceReqs, ReqReadOnly)
	}
	if len(check.DependsOn) != 0 {
		t.Errorf("DependsOn = %v, want no dependencies", check.DependsOn)
	}
}

func TestRunManagedInfraNamespaceCheckSkipsWithoutCustomNamespaces(t *testing.T) {
	for _, tt := range []struct {
		name string
		spec *apiv2.WeightsAndBiasesSpec
	}{
		{name: "external only", spec: &apiv2.WeightsAndBiasesSpec{MySQL: map[string]apiv2.MySQLSpec{
			apiv2.DefaultInstanceName: {ExternalMysql: &apiv2.MysqlConnection{}},
		}}},
		{name: "managed default namespace", spec: managedInfraNamespaceSpec("mysql", "")},
		{name: "managed CR namespace", spec: managedInfraNamespaceSpec("redis", "wandb")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			result := RunManagedInfraNamespaceCheck(context.Background(), tt.spec, Env{Namespace: "wandb"})
			if result.Outcome != OutcomeSkipped || !strings.Contains(result.Message, "no managed infrastructure") {
				t.Fatalf("result = %+v, want skipped without custom namespaces", result)
			}
		})
	}
}

func TestRunManagedInfraNamespaceCheckRequiresReader(t *testing.T) {
	result := RunManagedInfraNamespaceCheck(context.Background(), managedInfraNamespaceSpec("mysql", "database"), Env{
		Namespace: "wandb",
	})
	if result.Outcome != OutcomeSkipped || !strings.Contains(result.Message, "cluster reads") {
		t.Fatalf("result = %+v, want skipped without cluster reads", result)
	}
}

func TestRunManagedInfraNamespaceCheckRecognizesEveryManagedBackend(t *testing.T) {
	reader := namespaceReader(t, "infrastructure")
	for _, backend := range []string{"mysql", "redis", "objectStore", "clickhouse", "kafka"} {
		t.Run(backend, func(t *testing.T) {
			result := RunManagedInfraNamespaceCheck(context.Background(),
				managedInfraNamespaceSpec(backend, "infrastructure"),
				Env{Namespace: "wandb", Reader: reader})
			if result.Outcome != OutcomePass || !strings.Contains(result.Message, "infrastructure") {
				t.Fatalf("result = %+v, want passing custom namespace", result)
			}
		})
	}
}

func TestRunManagedInfraNamespaceCheckFailsForMissingNamespace(t *testing.T) {
	result := RunManagedInfraNamespaceCheck(context.Background(), managedInfraNamespaceSpec("objectStore", "storage"), Env{
		Namespace: "wandb",
		Reader:    namespaceReader(t),
	})
	if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "create the missing") ||
		!strings.Contains(result.Message, "spec.objectStore.default.managedObjectStore.namespace") {
		t.Fatalf("result = %+v, want actionable missing-namespace failure", result)
	}
}

func TestRunManagedInfraNamespaceCheckValidatesIsolationScope(t *testing.T) {
	spec := managedInfraNamespaceSpec("clickhouse", "analytics")
	reader := namespaceReader(t, "analytics")

	failed := RunManagedInfraNamespaceCheck(context.Background(), spec, Env{
		Namespace:           "wandb",
		Reader:              reader,
		IsolationNamespaces: []string{"wandb"},
	})
	if failed.Outcome != OutcomeFail || !strings.Contains(failed.Message, "--isolation-namespaces must include: analytics") {
		t.Fatalf("failed = %+v, want missing watch-scope failure", failed)
	}

	passed := RunManagedInfraNamespaceCheck(context.Background(), spec, Env{
		Namespace:           "wandb",
		Reader:              reader,
		IsolationNamespaces: []string{"wandb", "analytics"},
	})
	if passed.Outcome != OutcomePass || !strings.Contains(passed.Message, "included in --isolation-namespaces") {
		t.Fatalf("passed = %+v, want passing watch-scope validation", passed)
	}
}

func TestRunManagedInfraNamespaceCheckReportsReadErrors(t *testing.T) {
	result := RunManagedInfraNamespaceCheck(context.Background(), managedInfraNamespaceSpec("kafka", "streaming"), Env{
		Namespace: "wandb",
		Reader:    failingNamespaceReader{Reader: namespaceReader(t)},
	})
	if result.Outcome != OutcomeUnknown || !strings.Contains(result.Message, "read namespace") {
		t.Fatalf("result = %+v, want unknown read error", result)
	}
}

type failingNamespaceReader struct {
	client.Reader
}

func (failingNamespaceReader) Get(context.Context, client.ObjectKey, client.Object, ...client.GetOption) error {
	return errors.New("forbidden")
}

func managedInfraNamespaceSpec(backend, namespace string) *apiv2.WeightsAndBiasesSpec {
	spec := &apiv2.WeightsAndBiasesSpec{}
	switch backend {
	case "mysql":
		spec.MySQL = map[string]apiv2.MySQLSpec{apiv2.DefaultInstanceName: {
			ManagedMysql: &apiv2.ManagedMysqlSpec{Namespace: namespace},
		}}
	case "redis":
		spec.Redis = map[string]apiv2.RedisSpec{apiv2.DefaultInstanceName: {
			ManagedRedis: &apiv2.ManagedRedisSpec{Namespace: namespace},
		}}
	case "objectStore":
		spec.ObjectStore = map[string]apiv2.ObjectStoreSpec{apiv2.DefaultInstanceName: {
			ManagedObjectStore: &apiv2.ManagedObjectStoreSpec{Namespace: namespace},
		}}
	case "clickhouse":
		spec.ClickHouse = map[string]apiv2.ClickHouseSpec{apiv2.DefaultInstanceName: {
			ManagedClickHouse: &apiv2.ManagedClickHouseSpec{Namespace: namespace},
		}}
	case "kafka":
		spec.Kafka.ManagedKafka = &apiv2.ManagedKafkaSpec{Namespace: namespace}
	}
	return spec
}

func namespaceReader(t *testing.T, namespaces ...string) client.Reader {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	objects := make([]client.Object, len(namespaces))
	for i, namespace := range namespaces {
		objects[i] = &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace}}
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
}
