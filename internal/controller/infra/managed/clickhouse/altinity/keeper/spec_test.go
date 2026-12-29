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

	It("uses the supplied Keeper identity independently of the server", func() {
		w := keeperWandb()
		m := w.Spec.ClickHouse[apiv2.DefaultInstanceName].ManagedClickHouse
		m.ServiceAccount.ServiceAccountName = "server"
		m.Keeper.ServiceAccount.ServiceAccountName = "coordination"
		m.Keeper.StorageSize = "1Gi"
		chk, err := ToKeeperVendorSpec(context.Background(), w, m, keeperScheme(), keeperNsName(), manifest.Manifest{})
		Expect(err).NotTo(HaveOccurred())
		pod := chk.Spec.Templates.PodTemplates[0].Spec
		Expect(pod.ServiceAccountName).To(Equal("coordination"))
		Expect(pod.AutomountServiceAccountToken).To(HaveValue(BeFalse()))
	})

	It("builds a CHK with explicit replicas, storage, and a hardened pod", func() {
		wandb := keeperWandb()
		wandb.Spec.ClickHouse[apiv2.DefaultInstanceName].ManagedClickHouse.Keeper = apiv2.ClickHouseKeeperSpec{
			Replicas:    5,
			StorageSize: "20Gi",
			Config: apiv2.ClickHouseConfig{
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("250m")},
				},
			},
		}

		chk, err := ToKeeperVendorSpec(context.Background(), wandb, wandb.Spec.ClickHouse[apiv2.DefaultInstanceName].ManagedClickHouse, keeperScheme(), keeperNsName(), manifest.Manifest{})
		Expect(err).NotTo(HaveOccurred())
		Expect(chk).NotTo(BeNil())
		Expect(chk.Name).To(Equal("clickhouse-chk"))
		Expect(chk.Namespace).To(Equal("wandb"))

		Expect(chk.Spec.Configuration.Clusters).To(HaveLen(1))
		Expect(chk.Spec.Configuration.Clusters[0].Layout.ReplicasCount).To(Equal(5))
		Expect(chk.Spec.Configuration.Settings.Get("path").String()).To(Equal("/var/lib/clickhouse-keeper/"))

		Expect(chk.Spec.Templates.VolumeClaimTemplates).To(HaveLen(1))
		storage := chk.Spec.Templates.VolumeClaimTemplates[0].Spec.Resources.Requests[corev1.ResourceStorage]
		Expect(storage).To(Equal(resource.MustParse("20Gi")))

		Expect(chk.Spec.Templates.PodTemplates).To(HaveLen(1))
		Expect(chk.Spec.Templates.PodTemplates[0].Spec.ServiceAccountName).To(Equal("clickhouse-chk"))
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

	It("uses the Keeper image from the server manifest", func() {
		wandb := keeperWandb()
		wandb.Spec.Global.ImageRegistry = "myregistry.io"
		mfst := manifest.Manifest{
			ClickhouseKeeper: map[string]manifest.InfraConfig{
				"default": {
					Images: map[string]manifest.ImageRef{
						"keeper": {Registry: "docker.io", Repository: "altinity/clickhouse-keeper", Tag: "25.8"},
					},
				},
			},
		}

		chk, err := ToKeeperVendorSpec(context.Background(), wandb, wandb.Spec.ClickHouse[apiv2.DefaultInstanceName].ManagedClickHouse, keeperScheme(), keeperNsName(), mfst)
		Expect(err).NotTo(HaveOccurred())
		Expect(chk.Spec.Templates.PodTemplates[0].Spec.Containers[0].Image).
			To(Equal("myregistry.io/docker.io/altinity/clickhouse-keeper:25.8"))
	})

	It("errors when keeper storage size is unset (no operator defaults)", func() {
		wandb := keeperWandb()
		wandb.Spec.ClickHouse[apiv2.DefaultInstanceName].ManagedClickHouse.Keeper = apiv2.ClickHouseKeeperSpec{}
		_, err := ToKeeperVendorSpec(context.Background(), wandb, wandb.Spec.ClickHouse[apiv2.DefaultInstanceName].ManagedClickHouse, keeperScheme(), keeperNsName(), manifest.Manifest{})
		Expect(err).To(HaveOccurred())
	})

	It("omits fixed IDs in OpenShift mode", func() {
		utils.SetOpenShiftMode(true)
		wandb := keeperWandb()
		chk, err := ToKeeperVendorSpec(context.Background(), wandb, wandb.Spec.ClickHouse[apiv2.DefaultInstanceName].ManagedClickHouse, keeperScheme(), keeperNsName(), manifest.Manifest{})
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

// keeperNsName mirrors what altinity.KeeperNsName derives for keeperWandb().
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

func keeperWandb() *apiv2.WeightsAndBiases {
	tolerations := []corev1.Toleration{}
	return &apiv2.WeightsAndBiases{
		TypeMeta: metav1.TypeMeta{
			APIVersion: apiv2.GroupVersion.String(),
			Kind:       "WeightsAndBiases",
		},
		ObjectMeta: metav1.ObjectMeta{Name: "wandb", Namespace: "wandb"},
		Spec: apiv2.WeightsAndBiasesSpec{
			Tolerations: &tolerations,
			ClickHouse: map[string]apiv2.ClickHouseSpec{
				apiv2.DefaultInstanceName: {
					ManagedClickHouse: &apiv2.ManagedClickHouseSpec{
						Name:      "clickhouse",
						Namespace: "wandb",
						Keeper: apiv2.ClickHouseKeeperSpec{
							Replicas:    3,
							StorageSize: "10Gi",
						},
					},
				},
			},
		},
	}
}
