package keeper

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	chkv1 "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse-keeper.altinity.com/v1"
	"github.com/wandb/operator/pkg/wandb/manifest"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func desiredKeeper(cpu string) *chkv1.ClickHouseKeeperInstallation {
	GinkgoHelper()
	wandb := keeperWandb()
	spec := wandb.Spec.ClickHouse[apiv2.DefaultInstanceName].ManagedClickHouse
	spec.Keeper.Config.Resources.Requests = corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(cpu)}
	chk, err := ToKeeperVendorSpec(context.Background(), wandb, spec, keeperScheme(), keeperNsName(), manifest.Manifest{})
	Expect(err).NotTo(HaveOccurred())
	return chk
}

var _ = Describe("Altinity task correlation", func() {
	DescribeTable("only a completed status for the current spec's task vouches for it",
		func(progress InstallationProgress, want string) {
			Expect(progress.unfinishedTask()).To(Equal(want))
		},
		Entry("completed the desired task",
			InstallationProgress{DesiredTaskID: "wandb-b", TaskID: "wandb-b", Status: chkv1.StatusCompleted}, ""),
		Entry("completed status left over from the previous spec",
			InstallationProgress{DesiredTaskID: "wandb-b", TaskID: "wandb-a", Status: chkv1.StatusCompleted},
			"clickhouse-operator has not started task wandb-b"),
		Entry("no status yet",
			InstallationProgress{DesiredTaskID: "wandb-b"},
			"clickhouse-operator has not started task wandb-b"),
		Entry("working on the desired task",
			InstallationProgress{DesiredTaskID: "wandb-b", TaskID: "wandb-b", Status: chkv1.StatusInProgress},
			"clickhouse-operator reconcile in progress"),
		Entry("gave up on the desired task",
			InstallationProgress{DesiredTaskID: "wandb-b", TaskID: "wandb-b", Status: chkv1.StatusAborted},
			`clickhouse-operator has not completed task wandb-b (status "Aborted")`),
		Entry("installation written before task ids were stamped",
			InstallationProgress{TaskID: "auto-1234", Status: chkv1.StatusCompleted}, ""),
	)

	It("derives the same task id for the same spec and a new one when the spec changes", func() {
		first, err := SpecTaskID(desiredKeeper("250m").Spec)
		Expect(err).NotTo(HaveOccurred())
		Expect(first.Value()).To(MatchRegexp(`^wandb-[0-9a-f]{16}$`))
		Expect(first.IsAutoId()).To(BeFalse())

		for i := 0; i < 20; i++ {
			again, err := SpecTaskID(desiredKeeper("250m").Spec)
			Expect(err).NotTo(HaveOccurred())
			Expect(again.Value()).To(Equal(first.Value()))
		}

		resized, err := SpecTaskID(desiredKeeper("500m").Spec)
		Expect(err).NotTo(HaveOccurred())
		Expect(resized.Value()).NotTo(Equal(first.Value()))
	})

	It("stamps the task id on the CHK and only rewrites it when the spec changes", func() {
		scheme := keeperScheme()
		cl := fake.NewClientBuilder().WithScheme(scheme).Build()
		live := func() *chkv1.ClickHouseKeeperInstallation {
			GinkgoHelper()
			chk := &chkv1.ClickHouseKeeperInstallation{}
			Expect(cl.Get(context.Background(), keeperNsName(), chk)).To(Succeed())
			return chk
		}

		conditions := WriteState(context.Background(), cl, keeperNsName(), desiredKeeper("250m"))
		Expect(conditions).To(ConsistOf(HaveField("Reason", common.PendingCreateReason)))
		created := live().Spec.TaskID.Value()
		want, err := SpecTaskID(desiredKeeper("250m").Spec)
		Expect(err).NotTo(HaveOccurred())
		Expect(created).To(Equal(want.Value()))

		conditions = WriteState(context.Background(), cl, keeperNsName(), desiredKeeper("250m"))
		Expect(conditions).To(ConsistOf(HaveField("Reason", common.ResourceExistsReason)))
		Expect(live().Spec.TaskID.Value()).To(Equal(created))

		conditions = WriteState(context.Background(), cl, keeperNsName(), desiredKeeper("500m"))
		Expect(conditions).To(ConsistOf(HaveField("Reason", common.PendingUpdateReason)))
		Expect(live().Spec.TaskID.Value()).NotTo(Equal(created))
	})

	It("holds Keeper at RolloutInProgress on a Completed status that predates the resize", func() {
		scheme := keeperScheme()
		Expect(corev1.AddToScheme(scheme)).To(Succeed())
		Expect(appsv1.AddToScheme(scheme)).To(Succeed())

		previous, err := SpecTaskID(desiredKeeper("250m").Spec)
		Expect(err).NotTo(HaveOccurred())
		resized := desiredKeeper("500m")
		current, err := SpecTaskID(resized.Spec)
		Expect(err).NotTo(HaveOccurred())
		resized.Spec.TaskID = current

		// The old fleet: settled, ready, and still on the previous size.
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "chk-clickhouse-chk-default-0-0-0", Namespace: "wandb"},
			Status: corev1.PodStatus{
				Phase:      corev1.PodRunning,
				Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			},
		}
		host := &appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{Name: "chk-clickhouse-chk-default-0-0", Namespace: "wandb", Generation: 1},
			Spec:       appsv1.StatefulSetSpec{Replicas: ptr.To[int32](1)},
			Status: appsv1.StatefulSetStatus{
				ObservedGeneration: 1, Replicas: 1, ReadyReplicas: 1, UpdatedReplicas: 1,
				CurrentRevision: "a", UpdateRevision: "a",
			},
		}
		readyCondition := func(statusTaskID string) metav1.Condition {
			GinkgoHelper()
			chk := resized.DeepCopy()
			chk.Status = &chkv1.Status{Status: chkv1.StatusCompleted, TaskID: statusTaskID, Pods: []string{pod.Name}}
			cl := fake.NewClientBuilder().WithScheme(scheme).
				WithObjects(chk, pod.DeepCopy(), host.DeepCopy()).Build()
			conditions := ReadState(context.Background(), cl, client.ObjectKeyFromObject(chk))
			Expect(conditions).To(HaveLen(1))
			Expect(conditions[0].Type).To(Equal(KeeperReportedReadyType))
			return conditions[0]
		}

		stale := readyCondition(previous.Value())
		Expect(stale.Status).To(Equal(metav1.ConditionFalse))
		Expect(stale.Reason).To(Equal(common.RolloutInProgressReason))
		Expect(stale.Message).To(Equal("clickhouse-operator has not started task " + current.Value()))

		Expect(readyCondition(current.Value()).Status).To(Equal(metav1.ConditionTrue))
	})
})
