package altinity

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity/keeper"
	chiv1 "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse.altinity.com/v1"
	"github.com/wandb/operator/pkg/wandb/manifest"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func desiredClickHouse(cpu string) (*apiv2.WeightsAndBiases, *chiv1.ClickHouseInstallation) {
	GinkgoHelper()
	wandb := clickHouseWandb()
	spec := wandb.Spec.ClickHouse[apiv2.DefaultInstanceName].ManagedClickHouse
	spec.Config.Resources.Requests = corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(cpu)}
	chi, err := ToClickHouseVendorSpec(
		context.Background(), wandb, spec, clickHouseScheme(), testObjectStorageConn(), testObjectStorageEndpoint, true, manifest.Manifest{},
	)
	Expect(err).NotTo(HaveOccurred())
	return wandb, chi
}

func clickHouseTaskID(chi *chiv1.ClickHouseInstallation) string {
	GinkgoHelper()
	spec := chi.Spec
	spec.TaskID = nil
	taskID, err := keeper.SpecTaskID(spec)
	Expect(err).NotTo(HaveOccurred())
	return taskID.Value()
}

var _ = Describe("ClickHouse installation task id", func() {
	nsName := types.NamespacedName{Namespace: "wandb", Name: "clickhouse"}

	It("is stable across renders of the same spec", func() {
		_, chi := desiredClickHouse("500m")
		want := clickHouseTaskID(chi)
		for i := 0; i < 20; i++ {
			_, again := desiredClickHouse("500m")
			Expect(clickHouseTaskID(again)).To(Equal(want))
		}
		_, resized := desiredClickHouse("2")
		Expect(clickHouseTaskID(resized)).NotTo(Equal(want))
	})

	It("stamps the task id on the CHI and only rewrites it when the spec changes", func() {
		cl := fake.NewClientBuilder().WithScheme(clickHouseScheme()).Build()
		write := func(cpu string) (metav1.Condition, string) {
			GinkgoHelper()
			_, desired := desiredClickHouse(cpu)
			conditions := writeClickHouseInstallation(context.Background(), cl, nsName, desired)
			Expect(conditions).To(HaveLen(1))
			Expect(desired.Spec.TaskID).To(BeNil(), "the rendered spec must stay untouched")

			live := &chiv1.ClickHouseInstallation{}
			Expect(cl.Get(context.Background(), client.ObjectKeyFromObject(desired), live)).To(Succeed())
			Expect(live.Spec.TaskID.Value()).To(Equal(clickHouseTaskID(desired)))
			return conditions[0], live.Spec.TaskID.Value()
		}

		condition, created := write("500m")
		Expect(condition.Reason).To(Equal(common.PendingCreateReason))

		condition, unchanged := write("500m")
		Expect(condition.Reason).To(Equal(common.ResourceExistsReason))
		Expect(unchanged).To(Equal(created))

		condition, resized := write("2")
		Expect(condition.Reason).To(Equal(common.PendingUpdateReason))
		Expect(resized).NotTo(Equal(created))
	})

	It("holds ClickHouse at RolloutInProgress on a Completed status that predates the resize", func() {
		scheme := clickHouseScheme()
		Expect(corev1.AddToScheme(scheme)).To(Succeed())
		Expect(appsv1.AddToScheme(scheme)).To(Succeed())

		_, before := desiredClickHouse("500m")
		previous := clickHouseTaskID(before)
		wandb, resized := desiredClickHouse("2")
		current := clickHouseTaskID(resized)

		// The old fleet: settled, ready, and still on the previous size.
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "chi-clickhouse-default-0-0-0", Namespace: "wandb"},
			Status: corev1.PodStatus{
				Phase:      corev1.PodRunning,
				Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			},
		}
		host := &appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{Name: "chi-clickhouse-default-0-0", Namespace: "wandb", Generation: 1},
			Spec:       appsv1.StatefulSetSpec{Replicas: ptr.To[int32](1)},
			Status: appsv1.StatefulSetStatus{
				ObservedGeneration: 1, Replicas: 1, ReadyReplicas: 1, UpdatedReplicas: 1,
				CurrentRevision: "a", UpdateRevision: "a",
			},
		}
		reportedReady := func(statusTaskID string) metav1.Condition {
			GinkgoHelper()
			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pod.DeepCopy(), host.DeepCopy()).Build()
			Expect(writeClickHouseInstallation(context.Background(), cl, nsName, resized)).
				To(ConsistOf(HaveField("Reason", common.PendingCreateReason)))
			live := &chiv1.ClickHouseInstallation{}
			Expect(cl.Get(context.Background(), client.ObjectKeyFromObject(resized), live)).To(Succeed())
			live.Status = &chiv1.Status{
				Status:   chiv1.StatusCompleted,
				TaskID:   statusTaskID,
				Pods:     []string{pod.Name},
				Endpoint: "clickhouse-clickhouse.wandb.svc.cluster.local",
			}
			Expect(cl.Update(context.Background(), live)).To(Succeed())

			conditions, _ := ReadState(context.Background(), cl, nsName, wandb, common.OnDeleteRule{})
			for _, condition := range conditions {
				if condition.Type == ClickHouseReportedReadyType {
					return condition
				}
			}
			Fail("no ClickHouseReportedReady condition")
			return metav1.Condition{}
		}

		stale := reportedReady(previous)
		Expect(stale.Status).To(Equal(metav1.ConditionFalse))
		Expect(stale.Reason).To(Equal(common.RolloutInProgressReason))
		Expect(stale.Message).To(Equal("clickhouse-operator has not started task " + current))

		Expect(reportedReady(current).Status).To(Equal(metav1.ConditionTrue))
	})
})
