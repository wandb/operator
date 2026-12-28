package seaweedfs

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/wandb/operator/internal/controller/common"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var _ = Describe("SeaweedFS status", func() {
	It("does not report healthy from component readiness alone", func() {
		status, _, _ := ComputeStatus(
			context.Background(),
			true,
			nil,
			[]metav1.Condition{
				{Type: SeaweedCustomResourceType, Status: metav1.ConditionTrue},
				{Type: SeaweedConnectionInfoType, Status: metav1.ConditionTrue},
				{Type: SeaweedReportedReadyType, Status: metav1.ConditionTrue},
			},
			nil,
			1,
		)

		Expect(status.Ready).To(BeFalse())
		Expect(status.State).To(Equal(common.PendingState))
	})

	It("reports an allocation failure as an error", func() {
		status, _, _ := ComputeStatus(
			context.Background(),
			true,
			nil,
			[]metav1.Condition{
				{Type: SeaweedCustomResourceType, Status: metav1.ConditionTrue},
				{Type: SeaweedConnectionInfoType, Status: metav1.ConditionTrue},
				{Type: SeaweedReportedReadyType, Status: metav1.ConditionTrue},
				{Type: SeaweedWritableType, Status: metav1.ConditionFalse, Reason: "AllocationFailed"},
			},
			nil,
			1,
		)

		Expect(status.Ready).To(BeFalse())
		Expect(status.State).To(Equal(common.ErrorState))
	})

	It("reports healthy only after allocation succeeds", func() {
		status, _, _ := ComputeStatus(
			context.Background(),
			true,
			nil,
			[]metav1.Condition{
				{Type: SeaweedCustomResourceType, Status: metav1.ConditionTrue},
				{Type: SeaweedConnectionInfoType, Status: metav1.ConditionTrue},
				{Type: SeaweedReportedReadyType, Status: metav1.ConditionTrue},
				{Type: SeaweedWritableType, Status: metav1.ConditionTrue, Reason: "AllocationSucceeded"},
				{Type: SeaweedS3ReachableType, Status: metav1.ConditionTrue, Reason: "EndpointReachable"},
			},
			nil,
			1,
		)

		Expect(status.Ready).To(BeTrue())
		Expect(status.State).To(Equal(common.HealthyState))
	})

	It("warns about volumes that cannot grow while leaving a working store healthy", func() {
		status, events, _ := ComputeStatus(
			context.Background(),
			true,
			nil,
			[]metav1.Condition{
				{Type: SeaweedCustomResourceType, Status: metav1.ConditionTrue},
				{Type: SeaweedConnectionInfoType, Status: metav1.ConditionTrue},
				{Type: SeaweedReportedReadyType, Status: metav1.ConditionTrue},
				{Type: SeaweedWritableType, Status: metav1.ConditionTrue, Reason: "AllocationSucceeded"},
				{Type: SeaweedS3ReachableType, Status: metav1.ConditionTrue, Reason: "EndpointReachable"},
				{
					Type: SeaweedVolumeCapacityType, Status: metav1.ConditionFalse,
					Reason:  common.VolumeExpansionUnsupportedReason,
					Message: "mount0-seaweedfs-volume-0 cannot grow from 5Gi to 10Gi",
				},
			},
			nil,
			1,
		)

		Expect(status.Ready).To(BeTrue())
		Expect(status.State).To(Equal(common.HealthyState))
		Expect(events).To(ContainElement(SatisfyAll(
			HaveField("Type", corev1.EventTypeWarning),
			HaveField("Reason", "SeaweedVolumeExpansionUnsupported"),
			HaveField("Message", ContainSubstring("mount0-seaweedfs-volume-0")),
		)))
	})
})
