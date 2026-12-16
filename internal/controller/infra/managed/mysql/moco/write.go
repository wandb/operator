package moco

import (
	"context"
	"fmt"

	mocov1beta2 "github.com/cybozu-go/moco/api/v1beta2"
	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/logx"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	ResourceTypeName = "InnoDBCluster"
	AppConnTypeName  = "MySQLAppConn"

	// InvalidReplicaCountReason: manifest sizing yielded a replica count Moco rejects.
	InvalidReplicaCountReason = "InvalidReplicaCount"

	// ScaleDownUnsupportedReason: a reconcile would shrink the running cluster, which Moco forbids.
	ScaleDownUnsupportedReason = "ScaleDownUnsupported"
)

func WriteState(
	ctx context.Context,
	cl client.Client,
	db *apiv2.MySQLInstance,
	desired *mocov1beta2.MySQLCluster,
	confMap *corev1.ConfigMap,
) []metav1.Condition {
	ctx, _ = logx.WithSlog(ctx, logx.Mysql)
	var actual = &mocov1beta2.MySQLCluster{}

	found, err := common.GetResource(
		ctx, cl, client.ObjectKeyFromObject(db), ResourceTypeName, actual,
	)
	if err != nil {
		return []metav1.Condition{
			{
				Type:   common.ReconciledType,
				Status: metav1.ConditionFalse,
				Reason: common.ApiErrorReason,
			},
			{
				Type:   MySQLCustomResourceType,
				Status: metav1.ConditionUnknown,
				Reason: common.ApiErrorReason,
			},
		}
	}
	if !found {
		actual = nil
	}

	// MOCO's mutating admission webhook fills in spec.serverIDBase with a random
	// positive integer on Create; its validating webhook requires the value to
	// stay positive on Update. Our generated desired spec leaves the field at
	// zero, which would re-trip validation. Preserve the live value.
	if actual != nil {
		desired.Spec.ServerIDBase = actual.Spec.ServerIDBase
	}

	// Sizing is resolved from the manifest at reconcile time, after the CR
	// admission webhook runs, so a bad value reaches here unvalidated.
	if !apiv2.ValidMysqlReplicaCount(desired.Spec.Replicas) {
		return []metav1.Condition{
			{
				Type:   common.ReconciledType,
				Status: metav1.ConditionFalse,
				Reason: InvalidReplicaCountReason,
				Message: fmt.Sprintf(
					"manifest sizing produced %d MySQL replicas; Moco requires a positive odd number",
					desired.Spec.Replicas,
				),
			},
		}
	}

	// Backstop for the webhook's scale-down check: the webhook only sees the CR
	// (explicit edits), not the manifest-resolved count or the live cluster.
	// Catch those shrinks here instead of letting Moco reject them opaquely.
	if actual != nil && desired.Spec.Replicas < actual.Spec.Replicas {
		return []metav1.Condition{
			{
				Type:   common.ReconciledType,
				Status: metav1.ConditionFalse,
				Reason: ScaleDownUnsupportedReason,
				Message: fmt.Sprintf(
					"cannot scale managed MySQL down from %d to %d replicas; Moco does not support in-place replica reduction (use its manual stop-clustering procedure)",
					actual.Spec.Replicas, desired.Spec.Replicas,
				),
			},
			{
				Type:   MySQLCustomResourceType,
				Status: metav1.ConditionTrue,
				Reason: common.ResourceExistsReason,
			},
		}
	}

	if err := checkNewClaims(ctx, cl, db, actual, desired); err != nil {
		return []metav1.Condition{{
			Type: common.ReconciledType, Status: metav1.ConditionFalse,
			Reason: "ClaimPreflightFailed", Message: err.Error(),
		}}
	}

	result := make([]metav1.Condition, 0)

	if confMap != nil {
		var actualConfMap = &corev1.ConfigMap{}
		cmNsName := types.NamespacedName{Name: confMap.Name, Namespace: confMap.Namespace}
		cmFound, cmErr := common.GetResource(ctx, cl, cmNsName, "ConfigMap", actualConfMap)
		if cmErr != nil {
			result = append(result, metav1.Condition{
				Type:   common.ReconciledType,
				Status: metav1.ConditionFalse,
				Reason: common.ApiErrorReason,
			})
		} else {
			if !cmFound {
				actualConfMap = nil
			}
			if _, cmErr := common.CrudResource(ctx, cl, confMap, actualConfMap); cmErr != nil {
				result = append(result, metav1.Condition{
					Type:   common.ReconciledType,
					Status: metav1.ConditionFalse,
					Reason: common.ApiErrorReason,
				})
			}
		}
	}

	action, err := common.CrudResource(ctx, cl, desired, actual)
	if err != nil {
		result = append(result, metav1.Condition{
			Type:   common.ReconciledType,
			Status: metav1.ConditionFalse,
			Reason: common.ApiErrorReason,
		})
	}

	switch action {
	case common.CreateAction:
		result = append(result, metav1.Condition{
			Type:   MySQLCustomResourceType,
			Status: metav1.ConditionFalse,
			Reason: common.PendingCreateReason,
		})
	case common.DeleteAction:
		result = append(result, metav1.Condition{
			Type:   MySQLCustomResourceType,
			Status: metav1.ConditionFalse,
			Reason: common.PendingDeleteReason,
		})
	case common.UpdateAction, common.UnchangedAction:
		result = append(result, metav1.Condition{
			Type:   MySQLCustomResourceType,
			Status: metav1.ConditionTrue,
			Reason: common.ResourceExistsReason,
		})
	case common.NoAction:
		result = append(result, metav1.Condition{
			Type:   MySQLCustomResourceType,
			Status: metav1.ConditionFalse,
			Reason: common.NoResourceReason,
		})
	}

	return result
}

// StatefulSets reuse a pre-existing claim by name. Check each new ordinal before
// creating or growing the cluster, while a collision can still be stopped.
func checkNewClaims(ctx context.Context, c client.Reader, db *apiv2.MySQLInstance, actual, desired *mocov1beta2.MySQLCluster) error {
	var first int32
	if actual != nil {
		first = actual.Spec.Replicas
	}
	for i := first; i < desired.Spec.Replicas; i++ {
		for _, template := range desired.Spec.VolumeClaimTemplates {
			key := client.ObjectKey{Namespace: db.Namespace, Name: template.Name + "-" + desired.PodName(int(i))}
			uid := db.Status.Resources["PersistentVolumeClaim/"+key.Name]
			claim := &corev1.PersistentVolumeClaim{}
			err := c.Get(ctx, key, claim)
			if apierrors.IsNotFound(err) && uid == "" {
				continue
			}
			if err != nil {
				return fmt.Errorf("cannot verify MySQL claim %s: %w", key, err)
			}
			if uid == "" || uid != claim.UID || !claim.DeletionTimestamp.IsZero() {
				return fmt.Errorf("cannot reuse unverified or terminating MySQL claim %s", key)
			}
			for _, ref := range claim.OwnerReferences {
				if ref.UID == "" || (ref.UID != db.Status.Resources["MySQLCluster/"+db.Name] &&
					ref.UID != db.Status.Resources["StatefulSet/"+desired.PrefixedName()]) {
					return fmt.Errorf("cannot reuse shared MySQL claim %s", key)
				}
			}
		}
	}
	return nil
}
