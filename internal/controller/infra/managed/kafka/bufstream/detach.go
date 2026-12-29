package bufstream

import (
	"context"

	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// CheckDetached blocks spec changes when the broker Application has been detached
// from the wandb CR but its replica count no longer matches the desired spec.
func CheckDetached(
	ctx context.Context,
	cl client.Client,
	specNamespacedName types.NamespacedName,
	wandbUID types.UID,
	desiredReplicas int32,
) []metav1.Condition {
	nsnBuilder := createNsNameBuilder(specNamespacedName)
	actual := &apiv2.Application{}
	found, err := common.GetResource(ctx, cl, nsnBuilder.BufstreamNsName(), ApplicationResourceType, actual)
	if err != nil || !found {
		return nil
	}
	if !common.IsDetached(actual, wandbUID) {
		return nil
	}
	actualReplicas := int32(0)
	if actual.Spec.Replicas != nil {
		actualReplicas = *actual.Spec.Replicas
	}
	// Compare against the effective (HA-floored) broker count, the same value
	// ToBufstreamApplication builds the Deployment with. Otherwise a detached
	// cluster sized below the floor (e.g. dev sizing requests 1, floor is 2)
	// would always look mismatched and never get re-adopted on re-apply.
	if actualReplicas != effectiveBufstreamReplicas(desiredReplicas) {
		return []metav1.Condition{{
			Type:    common.ReconciledType,
			Status:  metav1.ConditionFalse,
			Reason:  common.DetachedSpecMismatch,
			Message: "detached Bufstream Application spec mismatch",
		}}
	}
	return nil
}

func DetachFinalizer(
	ctx context.Context,
	cl client.Client,
	specNamespacedName types.NamespacedName,
	wandbOwner client.Object,
) error {
	n := createNsNameBuilder(specNamespacedName)
	etcd := &apiv2.Application{}
	broker := &apiv2.Application{}
	return common.DetachResources(ctx, cl, wandbOwner,
		common.DetachTarget{Key: n.SccRoleBindingNsName(), Object: &rbacv1.RoleBinding{}},
		common.DetachTarget{
			Key: n.EtcdNsName(), Object: etcd,
			Component:    KafkaModuleName,
			AccountNames: func() []string { return []string{etcd.Spec.PodTemplate.Spec.ServiceAccountName} },
		},
		common.DetachTarget{
			Key: n.BufstreamNsName(), Object: broker,
			Component:    KafkaModuleName,
			AccountNames: func() []string { return []string{broker.Spec.PodTemplate.Spec.ServiceAccountName} },
		},
		common.DetachTarget{Key: n.ConfigMapNsName(), Object: &corev1.ConfigMap{}},
		common.DetachTarget{Key: n.CredentialsNsName(), Object: &corev1.Secret{}},
		common.DetachTarget{Key: n.ConnectionNsName(), Object: &corev1.Secret{}},
	)
}
