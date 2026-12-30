package keeper

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/pkg/utils"
	chkv1 "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse-keeper.altinity.com/v1"
	chiv1 "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse.altinity.com/v1"
	"github.com/wandb/operator/pkg/wandb/manifest"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
)

var _ = Describe("Keeper vendor spec", func() {
	BeforeEach(func() {
		utils.SetOpenShiftMode(false)
	})

	It("builds a CHK with explicit replicas, storage, and a hardened pod", func() {
		obj := keeperInstance()
		obj.Spec.Managed.Keeper = apiv2.ClickHouseKeeperSpec{
			Replicas:    5,
			StorageSize: "20Gi",
			Config: apiv2.ClickHouseConfig{
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("250m")},
				},
			},
		}

		chk, err := ToKeeperVendorSpec(context.Background(), obj, keeperScheme(), keeperNsName())
		Expect(err).NotTo(HaveOccurred())
		Expect(chk).NotTo(BeNil())
		Expect(metav1.IsControlledBy(chk, obj)).To(BeTrue())
		Expect(chk.Name).To(Equal("clickhouse-chk"))
		Expect(chk.Namespace).To(Equal("wandb"))

		Expect(chk.Spec.Configuration.Clusters).To(HaveLen(1))
		Expect(chk.Spec.Configuration.Clusters[0].Layout.ReplicasCount).To(Equal(5))
		Expect(chk.Spec.Configuration.Settings.Get("path").String()).To(Equal("/var/lib/clickhouse-keeper/"))

		Expect(chk.Spec.Templates.VolumeClaimTemplates).To(HaveLen(1))
		Expect(string(chk.Spec.Templates.VolumeClaimTemplates[0].PVCReclaimPolicy)).To(Equal("Retain"))
		storage := chk.Spec.Templates.VolumeClaimTemplates[0].Spec.Resources.Requests[corev1.ResourceStorage]
		Expect(storage).To(Equal(resource.MustParse("20Gi")))

		Expect(chk.Spec.Templates.PodTemplates).To(HaveLen(1))
		Expect(chk.Spec.Templates.PodTemplates[0].Spec.ServiceAccountName).To(Equal(chk.Name))
		Expect(chk.Spec.Templates.PodTemplates[0].Spec.AutomountServiceAccountToken).To(HaveValue(BeFalse()))
		container := chk.Spec.Templates.PodTemplates[0].Spec.Containers[0]
		Expect(container.Image).To(Equal(KeeperImage(manifest.ImageRef{}, "")))
		Expect(container.Name).To(Equal(keeperContainerName))
		Expect(container.SecurityContext.ReadOnlyRootFilesystem).To(HaveValue(BeTrue()))
		Expect(container.SecurityContext.AllowPrivilegeEscalation).To(HaveValue(BeFalse()))
		Expect(container.SecurityContext.Capabilities.Drop).To(ConsistOf(corev1.Capability("ALL")))
		Expect(container.Resources.Requests[corev1.ResourceCPU]).To(Equal(resource.MustParse("250m")))
		Expect(container.VolumeMounts).To(ConsistOf(corev1.VolumeMount{
			Name:      keeperLogVolumeName,
			MountPath: keeperLogMountPath,
		}))
		Expect(chk.Spec.Templates.PodTemplates[0].Spec.Volumes).To(ConsistOf(corev1.Volume{
			Name: keeperLogVolumeName,
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{},
			},
		}))

		sc := chk.Spec.Templates.PodTemplates[0].Spec.SecurityContext
		Expect(sc).NotTo(BeNil())
		Expect(sc.RunAsUser).NotTo(BeNil())
		Expect(*sc.RunAsUser).To(Equal(keeperRunAsUser))
		Expect(sc.RunAsNonRoot).NotTo(BeNil())
		Expect(*sc.RunAsNonRoot).To(BeTrue())
	})

	It("applies the registry to the default Keeper image", func() {
		Expect(KeeperImage(manifest.ImageRef{}, "myregistry.io")).To(Equal("myregistry.io/" + defaultKeeperImage))
	})

	It("uses the resolved Keeper image", func() {
		obj := keeperInstance()
		obj.Spec.Images["keeper"] = KeeperImage(manifest.ImageRef{Registry: "docker.io", Repository: "altinity/clickhouse-keeper", Tag: "25.8"}, "myregistry.io")

		chk, err := ToKeeperVendorSpec(context.Background(), obj, keeperScheme(), keeperNsName())
		Expect(err).NotTo(HaveOccurred())
		Expect(chk.Spec.Templates.PodTemplates[0].Spec.Containers[0].Image).
			To(Equal("myregistry.io/docker.io/altinity/clickhouse-keeper:25.8"))
	})

	It("errors when keeper storage size is unset (no operator defaults)", func() {
		obj := keeperInstance()
		obj.Spec.Managed.Keeper = apiv2.ClickHouseKeeperSpec{}
		_, err := ToKeeperVendorSpec(context.Background(), obj, keeperScheme(), keeperNsName())
		Expect(err).To(HaveOccurred())
	})

	It("omits fixed IDs in OpenShift mode", func() {
		utils.SetOpenShiftMode(true)
		obj := keeperInstance()
		chk, err := ToKeeperVendorSpec(context.Background(), obj, keeperScheme(), keeperNsName())
		Expect(err).NotTo(HaveOccurred())
		sc := chk.Spec.Templates.PodTemplates[0].Spec.SecurityContext
		Expect(sc.RunAsUser).To(BeNil())
		Expect(sc.RunAsGroup).To(BeNil())
		Expect(sc.FSGroup).To(BeNil())
		containerSC := chk.Spec.Templates.PodTemplates[0].Spec.Containers[0].SecurityContext
		Expect(containerSC.ReadOnlyRootFilesystem).To(HaveValue(BeTrue()))
		Expect(containerSC.RunAsUser).To(BeNil())
		Expect(containerSC.RunAsGroup).To(BeNil())
		Expect(sc.RunAsNonRoot).NotTo(BeNil())
		Expect(*sc.RunAsNonRoot).To(BeTrue())
	})
})

// keeperNsName mirrors what altinity.KeeperNsName derives for keeperInstance().
func keeperNsName() types.NamespacedName {
	return types.NamespacedName{Namespace: "wandb", Name: InstallationName("clickhouse")}
}

func keeperScheme() *runtime.Scheme {
	scheme := runtime.NewScheme()
	Expect(apiv2.AddToScheme(scheme)).To(Succeed())
	Expect(chiv1.AddToScheme(scheme)).To(Succeed())
	Expect(chkv1.AddToScheme(scheme)).To(Succeed())
	return scheme
}

func keeperInstance() *apiv2.ClickHouseInstance {
	return &apiv2.ClickHouseInstance{
		ObjectMeta: metav1.ObjectMeta{Name: "clickhouse", Namespace: "wandb", UID: "clickhouse-id"},
		Spec: apiv2.ClickHouseInstanceSpec{
			InstanceInputs: apiv2.InstanceInputs{
				Installation: "wandb", InstallationNamespace: "wandb",
				Images: map[string]string{"keeper": KeeperImage(manifest.ImageRef{}, "")},
			},
			Managed: &apiv2.ManagedClickHouseSpec{
				Name: "clickhouse", Namespace: "wandb",
				Keeper: apiv2.ClickHouseKeeperSpec{
					Replicas: 3, StorageSize: "10Gi",
				},
			},
		},
	}
}
