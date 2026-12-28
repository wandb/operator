package moco

import (
	"context"

	mocov1beta2 "github.com/cybozu-go/moco/api/v1beta2"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/wandb/operator/internal/controller/common"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var _ = Describe("MySQL reported readiness", func() {
	healthyCluster := func() *mocov1beta2.MySQLCluster {
		cluster := &mocov1beta2.MySQLCluster{
			ObjectMeta: metav1.ObjectMeta{Name: "mysql", Namespace: "wandb", Generation: 2},
		}
		cluster.Status.ReconcileInfo.Generation = 2
		cluster.Status.Conditions = []metav1.Condition{{Type: "Healthy", Status: metav1.ConditionTrue}}
		return cluster
	}

	It("is online when moco is current and the StatefulSet has rolled", func() {
		conditions := computeMySQLReportedReadyCondition(context.Background(), healthyCluster(), "")
		Expect(conditions).To(ConsistOf(SatisfyAll(
			HaveField("Type", MySQLReportedReadyType),
			HaveField("Status", metav1.ConditionTrue),
		)))
	})

	It("holds at RolloutInProgress until moco observes the new generation", func() {
		cluster := healthyCluster()
		cluster.Generation = 3
		conditions := computeMySQLReportedReadyCondition(context.Background(), cluster, "")
		Expect(conditions).To(ConsistOf(SatisfyAll(
			HaveField("Status", metav1.ConditionFalse),
			HaveField("Reason", common.RolloutInProgressReason),
		)))
		state, _ := inferInfraState(context.Background(), true, append(conditions,
			metav1.Condition{Type: MySQLCustomResourceType, Status: metav1.ConditionTrue, Reason: common.ResourceExistsReason},
			metav1.Condition{Type: MySQLConnectionInfoType, Status: metav1.ConditionTrue, Reason: common.ResourceExistsReason},
		))
		Expect(state).To(Equal(common.PendingState))
	})

	It("holds at RolloutInProgress while the StatefulSet is still rolling, even if moco says Healthy", func() {
		conditions := computeMySQLReportedReadyCondition(context.Background(), healthyCluster(), "moco-mysql: revision x rolling out")
		Expect(conditions).To(ConsistOf(SatisfyAll(
			HaveField("Status", metav1.ConditionFalse),
			HaveField("Reason", common.RolloutInProgressReason),
			HaveField("Message", ContainSubstring("rolling out")),
		)))
	})

	It("treats a freshly rewritten MySQLCluster as pending", func() {
		cond := common.CrudActionCondition(MySQLCustomResourceType, common.UpdateAction)
		state, _ := inferInfraState(context.Background(), true, []metav1.Condition{cond})
		Expect(state).To(Equal(common.PendingState))
	})
})
