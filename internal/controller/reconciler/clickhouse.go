package reconciler

import (
	"context"

	"github.com/wandb/operator/internal/controller/infra/objectstore"

	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity/keeper"
	"github.com/wandb/operator/pkg/wandb/manifest"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// clickHouseObjectStoreInstance is the object-store instance name managed
// ClickHouse prefers for its S3 disk; ResolveInstance falls back to the
// default instance when it is not provisioned.
const clickHouseObjectStoreInstance = "clickhouse"

func managedClickHouseWriteState(
	ctx context.Context,
	client client.Client,
	owner client.Object,
	wandb *apiv2.WeightsAndBiases,
	spec *apiv2.ManagedClickHouseSpec,
	mfst manifest.Manifest,
) []metav1.Condition {
	log := ctrl.LoggerFrom(ctx)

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

	// ClickHouse table data lives in the object store: use the "clickhouse"
	// instance when provisioned, otherwise the default instance.
	objStoreStatus, _ := apiv2.ResolveSummary(wandb.Status.ObjectStoreStatus, clickHouseObjectStoreInstance)
	objStoreSpec, _ := apiv2.ResolveInstance(wandb.Spec.ObjectStore, clickHouseObjectStoreInstance)
	waitForObjectStore := objStoreSpec.ManagedObjectStore != nil

	// Resolve the bucket connection; wait and requeue if it isn't ready yet.
	objStorage, objStorageEndpoint, err := altinity.ResolveObjectStorage(ctx, client, spec, objectstore.ConnectionFromSummary(objStoreStatus))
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

	// Translate the Keeper and ClickHouse CRs; WriteState writes Keeper first.
	desiredKeeper, err := keeper.ToKeeperVendorSpec(ctx, wandb, spec, client.Scheme(), altinity.KeeperNsName(spec), mfst)
	if err != nil {
		log.Error(err, "failed to translate Keeper spec to vendor spec")
		return []metav1.Condition{
			{
				Type:   common.ReconciledType,
				Status: metav1.ConditionFalse,
				Reason: common.ControllerErrorReason,
			},
		}
	}

	desiredServiceAccount, err := altinity.ToServiceAccount(wandb, spec, objStorage, client.Scheme())
	if err != nil {
		log.Error(err, "failed to translate ClickHouse ServiceAccount")
		return []metav1.Condition{
			{
				Type:   common.ReconciledType,
				Status: metav1.ConditionFalse,
				Reason: common.ControllerErrorReason,
			},
		}
	}

	desired, err := altinity.ToClickHouseVendorSpec(ctx, wandb, spec, client.Scheme(), objStorage, objStorageEndpoint, waitForObjectStore, mfst)
	if err != nil {
		log.Error(err, "failed to translate ClickHouse spec to vendor spec")
		return []metav1.Condition{
			{
				Type:   common.ReconciledType,
				Status: metav1.ConditionFalse,
				Reason: common.ControllerErrorReason,
			},
		}
	}

	specNamespacedName := managedClickHouseSpecNamespacedName(spec)

	if err := common.SetInstanceController(owner, client.Scheme(), desiredServiceAccount, desiredKeeper, desired); err != nil {
		return instanceError(err)
	}
	results := make([]metav1.Condition, 0)
	results = append(results, altinity.WriteState(ctx, client, specNamespacedName, desiredServiceAccount, desiredKeeper, desired)...)

	return results
}

func managedClickHouseSpecNamespacedName(spec *apiv2.ManagedClickHouseSpec) types.NamespacedName {
	return types.NamespacedName{
		Namespace: spec.Namespace,
		Name:      spec.Name,
	}
}
