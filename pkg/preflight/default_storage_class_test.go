package preflight

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestDefaultStorageClassCheckTags(t *testing.T) {
	check := Checks[DefaultStorageClassCheck]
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

func TestRunDefaultStorageClassCheckIncludesDefaultManagedKafka(t *testing.T) {
	spec := externalOnlyStorageSpec()
	result := RunDefaultStorageClassCheck(context.Background(), spec, Env{Reader: storageClassReader(t)})
	if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "requires a default StorageClass") {
		t.Fatalf("result = %+v, want omitted Kafka to select the managed default", result)
	}
}

func TestRunDefaultStorageClassCheckUsesEffectiveManagedDefaults(t *testing.T) {
	reader := storageClassReader(t)
	tests := []struct {
		name string
		spec *apiv2.WeightsAndBiasesSpec
	}{
		{name: "omitted backend maps", spec: &apiv2.WeightsAndBiasesSpec{}},
		{name: "external backends with omitted Kafka", spec: externalOnlyStorageSpec()},
		{name: "empty MySQL instance", spec: func() *apiv2.WeightsAndBiasesSpec {
			spec := externalOnlyStorageSpec()
			spec.MySQL[apiv2.DefaultInstanceName] = apiv2.MySQLSpec{}
			return spec
		}()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := RunDefaultStorageClassCheck(context.Background(), tt.spec, Env{Reader: reader})
			if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "requires a default StorageClass") {
				t.Fatalf("result = %+v, want effective managed backend to require a default StorageClass", result)
			}
		})
	}
}

func TestRunDefaultStorageClassCheckRequiresReaderForManagedInfrastructure(t *testing.T) {
	result := RunDefaultStorageClassCheck(context.Background(), managedStorageSpec("mysql"), Env{})
	if result.Outcome != OutcomeSkipped || !strings.Contains(result.Message, "cluster reads") {
		t.Fatalf("result = %+v, want skipped without cluster reads", result)
	}
}

func TestRunDefaultStorageClassCheckRecognizesEveryManagedBackend(t *testing.T) {
	reader := storageClassReader(t, defaultStorageClass("standard", defaultStorageClassAnnotation, storagev1.VolumeBindingImmediate))
	for _, backend := range []string{"mysql", "redis", "objectStore", "clickhouse", "kafka"} {
		t.Run(backend, func(t *testing.T) {
			result := RunDefaultStorageClassCheck(context.Background(), managedStorageSpec(backend), Env{Reader: reader})
			if result.Outcome != OutcomePass {
				t.Fatalf("result = %+v, want pass", result)
			}
		})
	}
}

func TestRunDefaultStorageClassCheckFailsWithoutDefault(t *testing.T) {
	reader := storageClassReader(t, storagev1.StorageClass{
		ObjectMeta:  metav1.ObjectMeta{Name: "non-default"},
		Provisioner: "example.csi.io",
	})
	result := RunDefaultStorageClassCheck(context.Background(), managedStorageSpec("mysql"), Env{Reader: reader})
	if result.Outcome != OutcomeFail || !strings.Contains(result.Message, defaultStorageClassAnnotation) {
		t.Fatalf("result = %+v, want missing-default failure with remediation", result)
	}
}

func TestRunDefaultStorageClassCheckAcceptsStableAndBetaAnnotations(t *testing.T) {
	for _, annotation := range []string{defaultStorageClassAnnotation, betaDefaultStorageClassAnnotation} {
		t.Run(annotation, func(t *testing.T) {
			reader := storageClassReader(t, defaultStorageClass("standard", annotation, storagev1.VolumeBindingImmediate))
			result := RunDefaultStorageClassCheck(context.Background(), managedStorageSpec("redis"), Env{Reader: reader})
			if result.Outcome != OutcomePass || !strings.Contains(result.Message, "standard") {
				t.Fatalf("result = %+v, want passing default class", result)
			}
		})
	}
}

func TestRunDefaultStorageClassCheckWarnsForMultipleDefaults(t *testing.T) {
	reader := storageClassReader(t,
		defaultStorageClass("zonal", defaultStorageClassAnnotation, storagev1.VolumeBindingWaitForFirstConsumer),
		defaultStorageClass("standard", defaultStorageClassAnnotation, storagev1.VolumeBindingImmediate),
	)
	result := RunDefaultStorageClassCheck(context.Background(), managedStorageSpec("objectStore"), Env{Reader: reader})
	if result.Outcome != OutcomePass || !strings.HasPrefix(result.Message, "warning:") ||
		!strings.Contains(result.Message, "standard, zonal") ||
		!strings.Contains(result.Message, "WaitForFirstConsumer") {
		t.Fatalf("result = %+v, want deterministic multiple-default warning", result)
	}
}

func TestRunDefaultStorageClassCheckReportsWaitForFirstConsumer(t *testing.T) {
	reader := storageClassReader(t,
		defaultStorageClass("zonal", defaultStorageClassAnnotation, storagev1.VolumeBindingWaitForFirstConsumer))
	result := RunDefaultStorageClassCheck(context.Background(), managedStorageSpec("clickhouse"), Env{Reader: reader})
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "WaitForFirstConsumer") ||
		!strings.Contains(result.Message, "consumer Pod") {
		t.Fatalf("result = %+v, want informational deferred-binding result", result)
	}
}

func TestRunDefaultStorageClassCheckReportsListErrors(t *testing.T) {
	result := RunDefaultStorageClassCheck(context.Background(), managedStorageSpec("kafka"), Env{
		Reader: failingStorageClassReader{Reader: storageClassReader(t)},
	})
	if result.Outcome != OutcomeUnknown || !strings.Contains(result.Message, "list StorageClasses") {
		t.Fatalf("result = %+v, want unknown list error", result)
	}
}

type failingStorageClassReader struct {
	client.Reader
}

func (failingStorageClassReader) List(context.Context, client.ObjectList, ...client.ListOption) error {
	return errors.New("forbidden")
}

func managedStorageSpec(backend string) *apiv2.WeightsAndBiasesSpec {
	spec := &apiv2.WeightsAndBiasesSpec{}
	switch backend {
	case "mysql":
		spec.MySQL = map[string]apiv2.MySQLSpec{apiv2.DefaultInstanceName: {ManagedMysql: &apiv2.ManagedMysqlSpec{}}}
	case "redis":
		spec.Redis = map[string]apiv2.RedisSpec{apiv2.DefaultInstanceName: {ManagedRedis: &apiv2.ManagedRedisSpec{}}}
	case "objectStore":
		spec.ObjectStore = map[string]apiv2.ObjectStoreSpec{apiv2.DefaultInstanceName: {ManagedObjectStore: &apiv2.ManagedObjectStoreSpec{}}}
	case "clickhouse":
		spec.ClickHouse = map[string]apiv2.ClickHouseSpec{apiv2.DefaultInstanceName: {ManagedClickHouse: &apiv2.ManagedClickHouseSpec{}}}
	case "kafka":
		spec.Kafka.ManagedKafka = &apiv2.ManagedKafkaSpec{}
	}
	return spec
}

func defaultStorageClass(name, annotation string, mode storagev1.VolumeBindingMode) storagev1.StorageClass {
	return storagev1.StorageClass{
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Annotations: map[string]string{annotation: "true"},
		},
		Provisioner:       "example.csi.io",
		VolumeBindingMode: &mode,
	}
}

func storageClassReader(t *testing.T, classes ...storagev1.StorageClass) client.Reader {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := storagev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	objects := make([]client.Object, len(classes))
	for i := range classes {
		objects[i] = classes[i].DeepCopy()
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
}
