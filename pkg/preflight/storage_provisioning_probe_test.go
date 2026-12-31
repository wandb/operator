package preflight

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	apiv2 "github.com/wandb/operator/api/v2"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestStorageProvisioningProbeCheckTags(t *testing.T) {
	check := Checks[StorageProvisioningProbeCheck]
	if check.Type != TypeCluster || check.CRField != "spec" || !check.Requires(ReqResourceCreate) {
		t.Fatalf("unexpected tags: type=%q field=%q requirements=%v",
			check.Type, check.CRField, check.ResourceReqs)
	}
	if got, want := check.DependsOn, []string{NamespaceValidationCheck}; !reflect.DeepEqual(got, want) {
		t.Fatalf("DependsOn = %v, want %v", got, want)
	}
}

func TestRunStorageProvisioningProbeCheckSkipsWithoutWriteClient(t *testing.T) {
	result := RunStorageProvisioningProbeCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, Env{})
	if result.Outcome != OutcomeSkipped || !strings.Contains(result.Message, "not enabled") {
		t.Fatalf("result = %#v, want skipped because resource creation is disabled", result)
	}
}

func TestRunStorageProvisioningProbeCheckIncludesDefaultManagedKafka(t *testing.T) {
	spec := externalOnlyStorageSpec()
	probeClient := newStorageProvisioningTestClient(t)
	result := RunStorageProvisioningProbeCheck(context.Background(), spec, Env{
		Client:    probeClient,
		Namespace: "wandb",
	})
	if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "no default StorageClass") {
		t.Fatalf("result = %#v, want omitted Kafka to require storage provisioning", result)
	}
}

func TestRunStorageProvisioningProbeCheckRequiresOneDefaultStorageClass(t *testing.T) {
	tests := []struct {
		name    string
		classes []storagev1.StorageClass
		message string
	}{
		{name: "none", message: "no default StorageClass"},
		{
			name: "multiple",
			classes: []storagev1.StorageClass{
				storageProvisioningTestClass("zonal", storagev1.VolumeBindingImmediate),
				storageProvisioningTestClass("regional", storagev1.VolumeBindingImmediate),
			},
			message: "multiple default StorageClasses exist (regional, zonal)",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			objects := make([]client.Object, 0, len(tt.classes))
			for i := range tt.classes {
				objects = append(objects, &tt.classes[i])
			}
			probeClient := newStorageProvisioningTestClient(t, objects...)
			result := RunStorageProvisioningProbeCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, Env{
				Client:    probeClient,
				Namespace: "wandb",
			})
			if result.Outcome != OutcomeFail || !strings.Contains(result.Message, tt.message) {
				t.Fatalf("result = %#v, want fail containing %q", result, tt.message)
			}
			if probeClient.pvcCreated {
				t.Fatal("probe created a PVC without exactly one default StorageClass")
			}
		})
	}
}

func TestRunStorageProvisioningProbeCheckBindsImmediatePVCAndCleansUp(t *testing.T) {
	storageClass := storageProvisioningTestClass("fast", storagev1.VolumeBindingImmediate)
	probeClient := newStorageProvisioningTestClient(t, &storageClass)
	probeClient.bindPVC = true

	result := RunStorageProvisioningProbeCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, Env{
		Client:    probeClient,
		Namespace: "wandb",
	})
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, `StorageClass "fast" provisioned volume`) {
		t.Fatalf("result = %#v, want successful provisioning", result)
	}
	if !probeClient.pvcCreated || probeClient.podCreated {
		t.Fatalf("created PVC=%t Pod=%t, want only PVC", probeClient.pvcCreated, probeClient.podCreated)
	}
	assertStorageProvisioningProbeIsolated(t, probeClient, storageClass.Name)
	assertStorageProvisioningProbeCleanedUp(t, probeClient)
}

func TestRunStorageProvisioningProbeCheckUsesConsumerForWaitForFirstConsumer(t *testing.T) {
	storageClass := storageProvisioningTestClass("topology-aware", storagev1.VolumeBindingWaitForFirstConsumer)
	probeClient := newStorageProvisioningTestClient(t, &storageClass)
	probeClient.bindPVC = true
	probeClient.requireConsumer = true

	result := RunStorageProvisioningProbeCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, Env{
		Client:    probeClient,
		Namespace: "wandb",
	})
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "temporary consumer Pod") {
		t.Fatalf("result = %#v, want successful WaitForFirstConsumer provisioning", result)
	}
	if !probeClient.pvcCreated || !probeClient.podCreated || probeClient.consumer == nil {
		t.Fatalf("created PVC=%t Pod=%t, want both", probeClient.pvcCreated, probeClient.podCreated)
	}
	if got := probeClient.consumer.Spec.Volumes[0].PersistentVolumeClaim.ClaimName; got != probeClient.pvcName {
		t.Errorf("consumer claim = %q, want %q", got, probeClient.pvcName)
	}
	if probeClient.consumer.Spec.AutomountServiceAccountToken == nil || *probeClient.consumer.Spec.AutomountServiceAccountToken {
		t.Error("consumer Pod must not mount a service-account token")
	}
	assertStorageProvisioningProbeIsolated(t, probeClient, storageClass.Name)
	assertStorageProvisioningProbeCleanedUp(t, probeClient)
}

func TestRunStorageProvisioningProbeCheckSkipsWithoutStorageClassCreatePermission(t *testing.T) {
	storageClass := storageProvisioningTestClass("fast", storagev1.VolumeBindingImmediate)
	probeClient := newStorageProvisioningTestClient(t, &storageClass)
	probeClient.storageClassCreateError = apierrors.NewForbidden(
		schema.GroupResource{Group: storagev1.GroupName, Resource: "storageclasses"}, "", fmt.Errorf("denied"))

	result := RunStorageProvisioningProbeCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, Env{
		Client: probeClient, Namespace: "wandb",
	})
	if result.Outcome != OutcomeSkipped || !strings.Contains(result.Message, "permission to create") {
		t.Fatalf("result = %#v, want safe skip when probe isolation is unavailable", result)
	}
	if probeClient.pvcCreated {
		t.Fatal("probe created a PVC without an isolated StorageClass")
	}
}

func TestRunStorageProvisioningProbeCheckDoesNotMatchExistingPVAndOverridesRetain(t *testing.T) {
	storageClass := storageProvisioningTestClass("fast", storagev1.VolumeBindingImmediate)
	storageClass.ReclaimPolicy = ptr.To(corev1.PersistentVolumeReclaimRetain)
	existingPV := &corev1.PersistentVolume{
		ObjectMeta: metav1.ObjectMeta{Name: "existing-volume"},
		Spec: corev1.PersistentVolumeSpec{
			StorageClassName: storageClass.Name,
			AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Capacity:         corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("20Gi")},
		},
	}
	probeClient := newStorageProvisioningTestClient(t, &storageClass, existingPV)
	probeClient.bindPVC = true

	result := RunStorageProvisioningProbeCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, Env{
		Client: probeClient, Namespace: "wandb",
	})
	if result.Outcome != OutcomePass {
		t.Fatalf("result = %#v, want isolated provisioning success", result)
	}
	assertStorageProvisioningProbeIsolated(t, probeClient, storageClass.Name)
	if got := existingPV.Spec.PersistentVolumeReclaimPolicy; got != "" {
		t.Fatalf("existing PV reclaim policy was changed to %q", got)
	}
	assertStorageProvisioningProbeCleanedUp(t, probeClient)
}

func TestRunStorageProvisioningProbeCheckFailsWhenPVCDoesNotBind(t *testing.T) {
	originalTimeout := storageProvisioningProbeTimeout
	originalInterval := storageProvisioningProbePollInterval
	storageProvisioningProbeTimeout = 15 * time.Millisecond
	storageProvisioningProbePollInterval = time.Millisecond
	t.Cleanup(func() {
		storageProvisioningProbeTimeout = originalTimeout
		storageProvisioningProbePollInterval = originalInterval
	})

	storageClass := storageProvisioningTestClass("broken", storagev1.VolumeBindingImmediate)
	probeClient := newStorageProvisioningTestClient(t, &storageClass)
	result := RunStorageProvisioningProbeCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, Env{
		Client:    probeClient,
		Namespace: "wandb",
	})
	if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "did not bind") ||
		!strings.Contains(result.Message, "verify the CSI provisioner") {
		t.Fatalf("result = %#v, want actionable binding failure", result)
	}
	assertStorageProvisioningProbeCleanedUp(t, probeClient)
}

func TestStorageProvisioningProbeUsesManagedStorageDefaultsAndExplicitBackends(t *testing.T) {
	if !usesManagedStorage(&apiv2.WeightsAndBiasesSpec{}) {
		t.Fatal("omitted backend configuration should select managed defaults")
	}
	if !usesManagedStorage(externalOnlyStorageSpec()) {
		t.Fatal("omitted Kafka should select the managed default even when the other backends are external")
	}
	spec := externalOnlyStorageSpec()
	spec.Kafka.ManagedKafka = &apiv2.ManagedKafkaSpec{}
	if !usesManagedStorage(spec) {
		t.Fatal("managed Kafka should require storage provisioning")
	}
}

type storageProvisioningTestClient struct {
	client.Client
	nextName                 int
	bindPVC                  bool
	requireConsumer          bool
	pvcCreated               bool
	podCreated               bool
	pvcDeleted               bool
	podDeleted               bool
	pvcName                  string
	podName                  string
	consumer                 *corev1.Pod
	storageClassCreateError  error
	probeStorageClass        *storagev1.StorageClass
	probeStorageClassDeleted bool
	probePVCStorageClass     string
}

func newStorageProvisioningTestClient(t *testing.T, objects ...client.Object) *storageProvisioningTestClient {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := storagev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return &storageProvisioningTestClient{
		Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build(),
	}
}

func (c *storageProvisioningTestClient) Create(ctx context.Context, object client.Object, opts ...client.CreateOption) error {
	if _, ok := object.(*storagev1.StorageClass); ok && c.storageClassCreateError != nil {
		return c.storageClassCreateError
	}
	if object.GetName() == "" && object.GetGenerateName() != "" {
		c.nextName++
		object.SetName(fmt.Sprintf("%s%d", object.GetGenerateName(), c.nextName))
	}
	if err := c.Client.Create(ctx, object, opts...); err != nil {
		return err
	}
	switch typed := object.(type) {
	case *storagev1.StorageClass:
		c.probeStorageClass = typed.DeepCopy()
	case *corev1.PersistentVolumeClaim:
		c.pvcCreated = true
		c.pvcName = typed.Name
		if typed.Spec.StorageClassName != nil {
			c.probePVCStorageClass = *typed.Spec.StorageClassName
		}
	case *corev1.Pod:
		c.podCreated = true
		c.podName = typed.Name
		c.consumer = typed.DeepCopy()
	}
	return nil
}

func (c *storageProvisioningTestClient) Get(ctx context.Context, key client.ObjectKey, object client.Object, opts ...client.GetOption) error {
	if err := c.Client.Get(ctx, key, object, opts...); err != nil {
		return err
	}
	if pvc, ok := object.(*corev1.PersistentVolumeClaim); ok && c.bindPVC && (!c.requireConsumer || c.podCreated) {
		pvc.Status.Phase = corev1.ClaimBound
		pvc.Spec.VolumeName = "pv-for-" + pvc.Name
	}
	return nil
}

func (c *storageProvisioningTestClient) Delete(ctx context.Context, object client.Object, opts ...client.DeleteOption) error {
	switch object.(type) {
	case *storagev1.StorageClass:
		c.probeStorageClassDeleted = true
	case *corev1.PersistentVolumeClaim:
		c.pvcDeleted = true
	case *corev1.Pod:
		c.podDeleted = true
	}
	return c.Client.Delete(ctx, object, opts...)
}

func assertStorageProvisioningProbeIsolated(t *testing.T, probeClient *storageProvisioningTestClient, sourceClass string) {
	t.Helper()
	if probeClient.probeStorageClass == nil {
		t.Fatal("temporary StorageClass was not created")
	}
	if probeClient.probeStorageClass.Name == sourceClass || probeClient.probePVCStorageClass != probeClient.probeStorageClass.Name {
		t.Fatalf("probe class=%q PVC class=%q source class=%q, want a unique class used by the PVC",
			probeClient.probeStorageClass.Name, probeClient.probePVCStorageClass, sourceClass)
	}
	if probeClient.probeStorageClass.ReclaimPolicy == nil ||
		*probeClient.probeStorageClass.ReclaimPolicy != corev1.PersistentVolumeReclaimDelete {
		t.Fatalf("probe reclaim policy = %v, want Delete", probeClient.probeStorageClass.ReclaimPolicy)
	}
	if len(storageProvisioningProbeDefaultClasses([]storagev1.StorageClass{*probeClient.probeStorageClass})) != 0 {
		t.Fatal("temporary StorageClass must not be marked as default")
	}
}

func assertStorageProvisioningProbeCleanedUp(t *testing.T, probeClient *storageProvisioningTestClient) {
	t.Helper()
	if !probeClient.pvcDeleted || (probeClient.podCreated && !probeClient.podDeleted) {
		t.Fatalf("cleanup PVC=%t Pod=%t, want all created resources deleted",
			probeClient.pvcDeleted, probeClient.podDeleted)
	}
	if !probeClient.probeStorageClassDeleted {
		t.Fatal("temporary StorageClass was not deleted")
	}
	pvc := &corev1.PersistentVolumeClaim{}
	err := probeClient.Client.Get(context.Background(), client.ObjectKey{Namespace: "wandb", Name: probeClient.pvcName}, pvc)
	if !apierrors.IsNotFound(err) {
		t.Fatalf("PVC still exists after cleanup: %v", err)
	}
	if probeClient.podCreated {
		pod := &corev1.Pod{}
		err = probeClient.Client.Get(context.Background(), client.ObjectKey{Namespace: "wandb", Name: probeClient.podName}, pod)
		if !apierrors.IsNotFound(err) {
			t.Fatalf("Pod still exists after cleanup: %v", err)
		}
	}
}

func storageProvisioningTestClass(name string, mode storagev1.VolumeBindingMode) storagev1.StorageClass {
	return storagev1.StorageClass{
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Annotations: map[string]string{storageProvisioningProbeDefaultAnnotation: "true"},
		},
		Provisioner:       "test.csi.example.com",
		VolumeBindingMode: &mode,
	}
}

func externalOnlyStorageSpec() *apiv2.WeightsAndBiasesSpec {
	return &apiv2.WeightsAndBiasesSpec{
		MySQL: map[string]apiv2.MySQLSpec{
			apiv2.DefaultInstanceName: {ExternalMysql: &apiv2.MysqlConnection{}},
		},
		Redis: map[string]apiv2.RedisSpec{
			apiv2.DefaultInstanceName: {ExternalRedis: &apiv2.RedisConnection{}},
		},
		ObjectStore: map[string]apiv2.ObjectStoreSpec{
			apiv2.DefaultInstanceName: {ExternalObjectStore: &apiv2.ObjectStoreConnection{}},
		},
		ClickHouse: map[string]apiv2.ClickHouseSpec{
			apiv2.DefaultInstanceName: {ExternalClickHouse: &apiv2.ClickHouseConnection{}},
		},
	}
}
