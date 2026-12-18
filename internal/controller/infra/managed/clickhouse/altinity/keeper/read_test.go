package keeper

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	chkv1 "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse-keeper.altinity.com/v1"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

var _ = Describe("Keeper readiness", func() {
	It("is ready when all pods are running", func() {
		conds := computeKeeperReadyCondition(context.Background(), map[string]bool{"a": true, "b": true, "c": true})
		Expect(conds).To(HaveLen(1))
		Expect(conds[0].Type).To(Equal(KeeperReportedReadyType))
		Expect(conds[0].Status).To(Equal(metav1.ConditionTrue))
	})

	It("is not ready when some pods are not running", func() {
		conds := computeKeeperReadyCondition(context.Background(), map[string]bool{"a": true, "b": false, "c": true})
		Expect(conds[0].Status).To(Equal(metav1.ConditionFalse))
		Expect(conds[0].Message).To(ContainSubstring("2 of 3"))
	})

	It("is unknown when no pods are reported yet", func() {
		conds := computeKeeperReadyCondition(context.Background(), map[string]bool{})
		Expect(conds[0].Status).To(Equal(metav1.ConditionUnknown))
	})
})

var _ = Describe("Altinity installation rollout detection", func() {
	pods := []string{"chi-clickhouse-default-0-0-0", "chi-clickhouse-default-0-1-0"}
	host := func(name string, rolling bool) *appsv1.StatefulSet {
		sts := &appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "wandb", Generation: 1},
			Spec:       appsv1.StatefulSetSpec{Replicas: ptr.To[int32](1)},
			Status: appsv1.StatefulSetStatus{
				ObservedGeneration: 1, Replicas: 1, ReadyReplicas: 1, UpdatedReplicas: 1,
				CurrentRevision: "a", UpdateRevision: "a",
			},
		}
		if rolling {
			sts.Status.UpdateRevision = "b"
		}
		return sts
	}
	newClient := func(objs ...client.Object) client.Client {
		scheme := runtime.NewScheme()
		Expect(appsv1.AddToScheme(scheme)).To(Succeed())
		return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
	}

	It("is settled when the operator is done and every host StatefulSet has rolled", func() {
		cl := newClient(host("chi-clickhouse-default-0-0", false), host("chi-clickhouse-default-0-1", false))
		blocker, err := InstallationRolloutBlocker(context.Background(), cl, "wandb", InstallationProgress{Status: chkv1.StatusCompleted, Pods: pods})
		Expect(err).NotTo(HaveOccurred())
		Expect(blocker).To(BeEmpty())
	})

	It("reports an in-progress operator reconcile before looking at StatefulSets", func() {
		blocker, err := InstallationRolloutBlocker(context.Background(), newClient(), "wandb", InstallationProgress{Status: chkv1.StatusInProgress, Pods: pods})
		Expect(err).NotTo(HaveOccurred())
		Expect(blocker).To(ContainSubstring("in progress"))
	})

	It("names the host StatefulSet that is still rolling", func() {
		cl := newClient(host("chi-clickhouse-default-0-0", false), host("chi-clickhouse-default-0-1", true))
		blocker, err := InstallationRolloutBlocker(context.Background(), cl, "wandb", InstallationProgress{Status: chkv1.StatusCompleted, Pods: pods})
		Expect(err).NotTo(HaveOccurred())
		Expect(blocker).To(HavePrefix("chi-clickhouse-default-0-1:"))
	})
})
