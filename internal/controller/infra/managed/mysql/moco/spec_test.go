package moco

import (
	"context"

	mocov1beta2 "github.com/cybozu-go/moco/api/v1beta2"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/pkg/utils"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

var _ = Describe("Moco MySQL specs", func() {
	BeforeEach(func() {
		utils.SetOpenShiftMode(false)
	})

	It("uses the final image, pull Secrets and installation labels with the instance as controller", func() {
		db := mocoInstance()
		db.Spec.ImagePullSecrets = []corev1.LocalObjectReference{{Name: "registry-creds"}}
		cluster, cm, err := ToMocoMySQLClusterSpec(db, mocoScheme())
		Expect(err).NotTo(HaveOccurred())
		pod := cluster.Spec.PodTemplate.Spec
		Expect(*pod.Containers[0].Image).To(Equal(db.Spec.Images["mysql"]))
		Expect(pod.ImagePullSecrets).To(HaveLen(1))
		Expect(*pod.ImagePullSecrets[0].Name).To(Equal("registry-creds"))
		for _, obj := range []metav1.Object{cluster, cm} {
			Expect(obj.GetNamespace()).To(Equal(db.Namespace))
			Expect(obj.GetLabels()).To(Equal(map[string]string{
				common.WandbNameLabel:      "team",
				common.WandbNamespaceLabel: "ml",
				common.WandbComponentLabel: "moco",
			}))
			Expect(obj.GetOwnerReferences()).To(HaveLen(1))
			Expect(metav1.IsControlledBy(obj, db)).To(BeTrue())
			Expect(metav1.GetControllerOf(obj).Kind).To(Equal("MySQLInstance"))
		}
	})

	It("rejects unresolved managed inputs", func() {
		db := mocoInstance()
		db.Spec.Images = nil
		_, _, err := ToMocoMySQLClusterSpec(db, mocoScheme())
		Expect(err).To(HaveOccurred())
	})

	It("keeps the existing connection Secret under the MySQL controller", func() {
		ctx := context.Background()
		db := mocoInstance()
		cluster, _, err := ToMocoMySQLClusterSpec(db, mocoScheme())
		Expect(err).NotTo(HaveOccurred())
		creds := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: db.Namespace, Name: "moco-" + db.Name},
			Data:       map[string][]byte{"WRITABLE_PASSWORD": []byte("updated")},
		}
		key := types.NamespacedName{Namespace: db.Namespace, Name: db.Name + "-connection"}
		original := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name, UID: "secret-uid", OwnerReferences: []metav1.OwnerReference{{
			Kind: "MySQLInstance", APIVersion: apiv2.GroupVersion.String(), Name: db.Name, UID: db.UID,
		}}}}
		cl := fake.NewClientBuilder().WithScheme(mocoScheme()).WithObjects(db, cluster, creds, original).Build()
		_, conn := ReadState(ctx, cl, db)
		Expect(conn).NotTo(BeNil())
		Expect(conn.URL.SecretKeyRef().Name).To(Equal(key.Name))
		secret := &corev1.Secret{}
		Expect(cl.Get(ctx, key, secret)).To(Succeed())
		Expect(secret.UID).To(Equal(original.UID))
		Expect(secret.OwnerReferences).To(HaveLen(1))
		Expect(metav1.IsControlledBy(secret, db)).To(BeTrue())
	})

	It("renders hardened pod and container security settings", func() {
		cluster, _, err := ToMocoMySQLClusterSpec(mocoInstance(), mocoScheme())
		Expect(err).NotTo(HaveOccurred())
		Expect(cluster).NotTo(BeNil())

		podSpec := cluster.Spec.PodTemplate.Spec
		expectMocoPodSecurityContext(podSpec.SecurityContext)
		Expect(podSpec.Containers).To(HaveLen(1))
		Expect(*podSpec.Containers[0].Name).To(Equal("mysqld"))
		expectMocoContainerSecurityContext(podSpec.Containers[0].SecurityContext)

		Expect(cluster.Spec.PodTemplate.OverwriteContainers).To(HaveLen(5))
		for _, overwrite := range cluster.Spec.PodTemplate.OverwriteContainers {
			Expect(overwrite.Name).To(BeElementOf(
				mocov1beta2.AgentContainerName,
				mocoCopyInitContainerName,
				mocov1beta2.InitContainerName,
				mocov1beta2.SlowQueryLogAgentContainerName,
				mocov1beta2.ExporterContainerName,
			))
			Expect(overwrite.SecurityContext).NotTo(BeNil())
			expectMocoContainerSecurityContext((*corev1ac.SecurityContextApplyConfiguration)(overwrite.SecurityContext))
		}
	})

	It("omits fixed Moco IDs in OpenShift mode", func() {
		utils.SetOpenShiftMode(true)

		cluster, _, err := ToMocoMySQLClusterSpec(mocoInstance(), mocoScheme())
		Expect(err).NotTo(HaveOccurred())
		Expect(cluster).NotTo(BeNil())

		podSpec := cluster.Spec.PodTemplate.Spec
		expectMocoOpenShiftPodSecurityContext(podSpec.SecurityContext)
		expectMocoOpenShiftContainerSecurityContext(podSpec.Containers[0].SecurityContext)
		for _, overwrite := range cluster.Spec.PodTemplate.OverwriteContainers {
			expectMocoOpenShiftContainerSecurityContext((*corev1ac.SecurityContextApplyConfiguration)(overwrite.SecurityContext))
		}
	})

	It("enables local_infile for LOAD DATA LOCAL INFILE bulk writes", func() {
		_, cm, err := ToMocoMySQLClusterSpec(mocoInstance(), mocoScheme())
		Expect(err).NotTo(HaveOccurred())
		Expect(cm.Data).To(HaveKeyWithValue("local_infile", "ON"))
	})

	It("sets mysqld_exporter collectors only when telemetry is enabled", func() {
		// A non-empty Collectors list is what makes Moco inject the mysqld_exporter sidecar.
		db := mocoInstance()
		db.Spec.Managed.Telemetry.Enabled = true
		enabled, _, err := ToMocoMySQLClusterSpec(db, mocoScheme())
		Expect(err).NotTo(HaveOccurred())
		Expect(enabled.Spec.Collectors).NotTo(BeEmpty())

		disabled, _, err := ToMocoMySQLClusterSpec(mocoInstance(), mocoScheme())
		Expect(err).NotTo(HaveOccurred())
		Expect(disabled.Spec.Collectors).To(BeEmpty())
	})

	DescribeTable("refuses to forward a replica count Moco rejects",
		func(replicas int32) {
			ctx := context.Background()
			nn := types.NamespacedName{Name: "mysql", Namespace: "wandb"}
			cl := fake.NewClientBuilder().WithScheme(mocoScheme()).Build()

			db := mocoInstance()
			db.Spec.Managed.Replicas = replicas
			desired, cm, err := ToMocoMySQLClusterSpec(db, mocoScheme())
			Expect(err).NotTo(HaveOccurred())

			conditions := WriteState(ctx, cl, db, desired, cm)

			reconciled, found := lo.Find(conditions, func(c metav1.Condition) bool {
				return c.Type == common.ReconciledType
			})
			Expect(found).To(BeTrue())
			Expect(reconciled.Status).To(Equal(metav1.ConditionFalse))
			Expect(reconciled.Reason).To(Equal(InvalidReplicaCountReason))

			// an invalid count must not create a cluster
			got := &mocov1beta2.MySQLCluster{}
			Expect(apierrors.IsNotFound(cl.Get(ctx, nn, got))).To(BeTrue())
		},
		Entry("even count", int32(2)),
		Entry("zero / unset", int32(0)),
	)

	It("backstops a scale-down the webhook can't see, leaving the cluster untouched", func() {
		ctx := context.Background()
		nn := types.NamespacedName{Name: "mysql", Namespace: "wandb"}

		existing := &mocov1beta2.MySQLCluster{
			ObjectMeta: metav1.ObjectMeta{Name: "mysql", Namespace: "wandb"},
			Spec:       mocov1beta2.MySQLClusterSpec{Replicas: 3},
		}
		cl := fake.NewClientBuilder().WithScheme(mocoScheme()).WithObjects(existing).Build()

		db := mocoInstance()
		db.Spec.Managed.Replicas = 1
		desired, cm, err := ToMocoMySQLClusterSpec(db, mocoScheme())
		Expect(err).NotTo(HaveOccurred())

		conditions := WriteState(ctx, cl, db, desired, cm)

		reconciled, found := lo.Find(conditions, func(c metav1.Condition) bool {
			return c.Type == common.ReconciledType
		})
		Expect(found).To(BeTrue())
		Expect(reconciled.Status).To(Equal(metav1.ConditionFalse))
		Expect(reconciled.Reason).To(Equal(ScaleDownUnsupportedReason))
		Expect(reconciled.Message).To(ContainSubstring("from 3 to 1 replicas"))

		got := &mocov1beta2.MySQLCluster{}
		Expect(cl.Get(ctx, nn, got)).To(Succeed())
		Expect(got.Spec.Replicas).To(Equal(int32(3)))
	})
})

func mocoScheme() *runtime.Scheme {
	scheme := runtime.NewScheme()
	Expect(apiv2.AddToScheme(scheme)).To(Succeed())
	Expect(mocov1beta2.AddToScheme(scheme)).To(Succeed())
	Expect(corev1.AddToScheme(scheme)).To(Succeed())
	return scheme
}

func mocoInstance() *apiv2.MySQLInstance {
	return &apiv2.MySQLInstance{
		ObjectMeta: metav1.ObjectMeta{Name: "mysql", Namespace: "wandb", UID: "db-uid"},
		Spec: apiv2.MySQLInstanceSpec{
			InstanceInputs: apiv2.InstanceInputs{
				Installation:          "team",
				InstallationNamespace: "ml",
				Images:                map[string]string{"mysql": "registry.test/moco/mysql:8.4"},
			},
			Managed: &apiv2.ManagedMysqlSpec{Name: "mysql", Namespace: "wandb", Replicas: 3, StorageSize: "10Gi"},
		},
	}
}

func expectMocoPodSecurityContext(securityContext *corev1ac.PodSecurityContextApplyConfiguration) {
	Expect(securityContext).NotTo(BeNil())
	Expect(securityContext.RunAsUser).NotTo(BeNil())
	Expect(*securityContext.RunAsUser).To(Equal(mocoMySQLRunAsUser))
	Expect(securityContext.RunAsGroup).NotTo(BeNil())
	Expect(*securityContext.RunAsGroup).To(Equal(mocoMySQLRunAsGroup))
	Expect(securityContext.RunAsNonRoot).NotTo(BeNil())
	Expect(*securityContext.RunAsNonRoot).To(BeTrue())
	Expect(securityContext.FSGroup).NotTo(BeNil())
	Expect(*securityContext.FSGroup).To(Equal(mocoMySQLFSGroup))
	Expect(securityContext.FSGroupChangePolicy).NotTo(BeNil())
	Expect(*securityContext.FSGroupChangePolicy).To(Equal(corev1.FSGroupChangeOnRootMismatch))
	Expect(securityContext.SeccompProfile).NotTo(BeNil())
	Expect(securityContext.SeccompProfile.Type).NotTo(BeNil())
	Expect(*securityContext.SeccompProfile.Type).To(Equal(corev1.SeccompProfileTypeRuntimeDefault))
}

func expectMocoContainerSecurityContext(securityContext *corev1ac.SecurityContextApplyConfiguration) {
	Expect(securityContext).NotTo(BeNil())
	Expect(securityContext.RunAsUser).NotTo(BeNil())
	Expect(*securityContext.RunAsUser).To(Equal(mocoMySQLRunAsUser))
	Expect(securityContext.RunAsGroup).NotTo(BeNil())
	Expect(*securityContext.RunAsGroup).To(Equal(mocoMySQLRunAsGroup))
	Expect(securityContext.RunAsNonRoot).NotTo(BeNil())
	Expect(*securityContext.RunAsNonRoot).To(BeTrue())
	Expect(securityContext.AllowPrivilegeEscalation).NotTo(BeNil())
	Expect(*securityContext.AllowPrivilegeEscalation).To(BeFalse())
	Expect(securityContext.ReadOnlyRootFilesystem).To(HaveValue(BeTrue()))
	Expect(securityContext.Capabilities).NotTo(BeNil())
	Expect(securityContext.Capabilities.Drop).To(ContainElement(mocoMySQLCapabilityAll))
	Expect(securityContext.SeccompProfile).NotTo(BeNil())
	Expect(securityContext.SeccompProfile.Type).NotTo(BeNil())
	Expect(*securityContext.SeccompProfile.Type).To(Equal(corev1.SeccompProfileTypeRuntimeDefault))
}

func expectMocoOpenShiftPodSecurityContext(securityContext *corev1ac.PodSecurityContextApplyConfiguration) {
	Expect(securityContext).NotTo(BeNil())
	Expect(securityContext.RunAsUser).To(BeNil())
	Expect(securityContext.RunAsGroup).To(BeNil())
	Expect(securityContext.FSGroup).To(BeNil())
	Expect(securityContext.FSGroupChangePolicy).To(BeNil())
	Expect(securityContext.RunAsNonRoot).NotTo(BeNil())
	Expect(*securityContext.RunAsNonRoot).To(BeTrue())
	Expect(securityContext.SeccompProfile).NotTo(BeNil())
	Expect(securityContext.SeccompProfile.Type).NotTo(BeNil())
	Expect(*securityContext.SeccompProfile.Type).To(Equal(corev1.SeccompProfileTypeRuntimeDefault))
}

func expectMocoOpenShiftContainerSecurityContext(securityContext *corev1ac.SecurityContextApplyConfiguration) {
	Expect(securityContext).NotTo(BeNil())
	Expect(securityContext.RunAsUser).To(BeNil())
	Expect(securityContext.RunAsGroup).To(BeNil())
	Expect(securityContext.RunAsNonRoot).NotTo(BeNil())
	Expect(*securityContext.RunAsNonRoot).To(BeTrue())
	Expect(securityContext.AllowPrivilegeEscalation).NotTo(BeNil())
	Expect(*securityContext.AllowPrivilegeEscalation).To(BeFalse())
	Expect(securityContext.ReadOnlyRootFilesystem).To(HaveValue(BeTrue()))
	Expect(securityContext.Capabilities).NotTo(BeNil())
	Expect(securityContext.Capabilities.Drop).To(ContainElement(mocoMySQLCapabilityAll))
	Expect(securityContext.SeccompProfile).NotTo(BeNil())
	Expect(securityContext.SeccompProfile.Type).NotTo(BeNil())
	Expect(*securityContext.SeccompProfile.Type).To(Equal(corev1.SeccompProfileTypeRuntimeDefault))
}
