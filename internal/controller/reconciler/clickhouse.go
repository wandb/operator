package reconciler

import (
	"context"

	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity/keeper"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const clickHouseObjectStoreInstance = "clickhouse"

func managedClickHouseWriteState(
	ctx context.Context,
	c client.Client,
	obj *apiv2.ClickHouseInstance,
	connection *corev1.Secret,
	waitForObjectStore bool,
) []metav1.Condition {
	log := ctrl.LoggerFrom(ctx)
	spec := obj.Spec.Managed

	// Altinity swallows the apiserver's rejection of over-long derived names, so
	// fail the status loudly here; also covers CRs that predate admission checks.
	if err := altinity.ValidateDerivedNames(spec); err != nil {
		log.Error(err, "managed ClickHouse name cannot be deployed")
		return []metav1.Condition{
			{
				Type:    common.ReconciledType,
				Status:  metav1.ConditionFalse,
				Reason:  common.InvalidNameReason,
				Message: err.Error(),
			},
			{
				Type:    altinity.ClickHouseCustomResourceType,
				Status:  metav1.ConditionFalse,
				Reason:  common.InvalidNameReason,
				Message: err.Error(),
			},
		}
	}

	objStorage, objStorageEndpoint, err := altinity.ResolveObjectStorage(ctx, spec, connection)
	if err != nil {
		log.Error(err, "object storage not ready for ClickHouse")
		return []metav1.Condition{
			{
				Type:   common.ReconciledType,
				Status: metav1.ConditionFalse,
				Reason: common.PendingCreateReason,
			},
			{
				Type:   altinity.ClickHouseCustomResourceType,
				Status: metav1.ConditionFalse,
				Reason: common.PendingCreateReason,
			},
		}
	}

	desiredKeeper, err := keeper.ToKeeperVendorSpec(ctx, obj, c.Scheme(), altinity.KeeperNsName(spec))
	if err != nil {
		log.Error(err, "failed to translate Keeper spec to vendor spec")
		return instanceError(err)
	}

	desiredServiceAccount, err := altinity.ToServiceAccount(obj, objStorage, c.Scheme())
	if err != nil {
		log.Error(err, "failed to translate ClickHouse ServiceAccount")
		return instanceError(err)
	}

	desired, err := altinity.ToClickHouseVendorSpec(ctx, obj, c.Scheme(), objStorage, objStorageEndpoint, waitForObjectStore)
	if err != nil {
		log.Error(err, "failed to translate ClickHouse spec to vendor spec")
		return instanceError(err)
	}

	return altinity.WriteState(ctx, c, client.ObjectKeyFromObject(obj), desiredServiceAccount, desiredKeeper, desired)
}
