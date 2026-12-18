package bufstream

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	apiv2 "github.com/wandb/operator/api/v2"
	ctrlcommon "github.com/wandb/operator/internal/controller/common"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func kafkaApplication(nsName types.NamespacedName, generation, observed int64, ready bool) *apiv2.Application {
	return &apiv2.Application{
		ObjectMeta: metav1.ObjectMeta{Name: nsName.Name, Namespace: nsName.Namespace, Generation: generation},
		Status:     apiv2.ApplicationStatus{ObservedGeneration: observed, Ready: ready},
	}
}

func kafkaReportedReady(t *testing.T, bufstreamApp, etcdApp func(types.NamespacedName) *apiv2.Application) (metav1.Condition, string) {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, apiv2.AddToScheme(scheme))

	wandb := testWandb()
	spec := wandb.Spec.Kafka.ManagedKafka
	nsName := types.NamespacedName{Namespace: spec.Namespace, Name: spec.Name}
	builder := createNsNameBuilder(nsName)
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		bufstreamApp(builder.BufstreamNsName()), etcdApp(builder.EtcdNsName()),
	).Build()

	conditions, connection := ReadState(context.Background(), cl, nsName, wandb, ctrlcommon.OnDeleteRule{})
	require.NotNil(t, connection)
	for _, condition := range conditions {
		if condition.Type == KafkaReportedReadyType {
			state, _ := inferInfraState(context.Background(), true, applyDefaultConditions(conditions))
			return condition, state
		}
	}
	require.Fail(t, "no KafkaReportedReady condition")
	return metav1.Condition{}, ""
}

func TestReadState_ReadyOnceBothApplicationsObservedTheirGeneration(t *testing.T) {
	settled := func(nsName types.NamespacedName) *apiv2.Application { return kafkaApplication(nsName, 2, 2, true) }

	condition, state := kafkaReportedReady(t, settled, settled)
	require.Equal(t, metav1.ConditionTrue, condition.Status)
	require.Equal(t, ctrlcommon.HealthyState, state)
}

func TestReadState_HoldsOnReadyFromAnOlderBrokerGeneration(t *testing.T) {
	settled := func(nsName types.NamespacedName) *apiv2.Application { return kafkaApplication(nsName, 2, 2, true) }
	// A resize just rewrote the spec; Ready still describes the previous brokers.
	resized := func(nsName types.NamespacedName) *apiv2.Application { return kafkaApplication(nsName, 3, 2, true) }

	condition, state := kafkaReportedReady(t, resized, settled)
	require.Equal(t, metav1.ConditionFalse, condition.Status)
	require.Equal(t, ctrlcommon.RolloutInProgressReason, condition.Reason)
	require.Equal(t, "wandb-kafka Application has not reconciled generation 3 (observed 2)", condition.Message)
	require.Equal(t, ctrlcommon.PendingState, state)
}

func TestReadState_HoldsOnReadyFromAnOlderEtcdGeneration(t *testing.T) {
	settled := func(nsName types.NamespacedName) *apiv2.Application { return kafkaApplication(nsName, 2, 2, true) }
	resized := func(nsName types.NamespacedName) *apiv2.Application { return kafkaApplication(nsName, 5, 4, true) }

	condition, state := kafkaReportedReady(t, settled, resized)
	require.Equal(t, ctrlcommon.RolloutInProgressReason, condition.Reason)
	require.Contains(t, condition.Message, "has not reconciled generation 5 (observed 4)")
	require.Equal(t, ctrlcommon.PendingState, state)
}

func TestReadState_ToleratesApplicationsWithoutObservedGeneration(t *testing.T) {
	// Status written before the field existed, or pruned by a CRD that predates it.
	legacy := func(nsName types.NamespacedName) *apiv2.Application { return kafkaApplication(nsName, 4, 0, true) }

	condition, _ := kafkaReportedReady(t, legacy, legacy)
	require.Equal(t, metav1.ConditionTrue, condition.Status)
}
