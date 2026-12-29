package seaweedfs

import (
	"context"
	"fmt"

	"github.com/wandb/operator/internal/controller/common"
	seaweedv1 "github.com/wandb/operator/pkg/vendored/seaweedfs-operator/seaweed.seaweedfs.com/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func CheckDetached(
	ctx context.Context,
	cl client.Client,
	specNamespacedName types.NamespacedName,
	wandbUID types.UID,
	desiredReplicas int32,
) []metav1.Condition {
	nsnBuilder := createNsNameBuilder(specNamespacedName)
	actual := &seaweedv1.Seaweed{}
	found, err := common.GetResource(ctx, cl, nsnBuilder.SpecNsName(), ResourceTypeName, actual)
	if err != nil || !found {
		return nil
	}
	if !common.IsDetached(actual, wandbUID) {
		return nil
	}

	if desiredReplicas > 0 && actual.Spec.Volume != nil && actual.Spec.Volume.Replicas != desiredReplicas {
		return []metav1.Condition{
			{
				Type:    common.ReconciledType,
				Status:  metav1.ConditionFalse,
				Reason:  common.DetachedSpecMismatch,
				Message: fmt.Sprintf("detached Seaweed CR spec mismatch: volume replicas want %d, have %d", desiredReplicas, actual.Spec.Volume.Replicas),
			},
		}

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
	sw := &seaweedv1.Seaweed{}
	return common.DetachResources(ctx, cl, wandbOwner,
		common.DetachTarget{
			Key: n.SpecNsName(), Object: sw,
			Component: ObjectStoreModuleName, MarkAccount: true,
			AccountNames: func() []string { return seaweedAccounts(sw) },
		},
		common.DetachTarget{Key: n.ConnectionNsName(), Object: &corev1.Secret{}},
	)
}

func seaweedAccounts(sw *seaweedv1.Seaweed) []string {
	var names []string
	if m := sw.Spec.Master; m != nil {
		names = append(names, ptr.Deref(m.ServiceAccountName, ""))
	}
	if v := sw.Spec.Volume; v != nil {
		names = append(names, ptr.Deref(v.ServiceAccountName, ""))
	}
	if f := sw.Spec.Filer; f != nil {
		names = append(names, ptr.Deref(f.ServiceAccountName, ""))
	}
	if s := sw.Spec.S3; s != nil {
		names = append(names, ptr.Deref(s.ServiceAccountName, ""))
	}
	return names
}
