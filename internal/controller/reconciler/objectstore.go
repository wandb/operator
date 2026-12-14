package reconciler

import (
	"context"

	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/controller/infra/managed/objectstore/seaweedfs"
	"github.com/wandb/operator/pkg/wandb/manifest"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func managedObjectStoreWriteState(
	ctx context.Context,
	client client.Client,
	owner client.Object,
	wandb *apiv2.WeightsAndBiases,
	spec *apiv2.ManagedObjectStoreSpec,
	mfst manifest.Manifest,
) ([]metav1.Condition, *apiv2.ObjectStoreConnection) {
	log := ctrl.LoggerFrom(ctx)
	var specNamespacedName = managedObjectStoreSpecNamespacedName(spec)

	desiredCr, err := seaweedfs.ToObjectStoreVendorSpec(ctx, wandb, spec, client.Scheme(), mfst)
	if err != nil {
		log.Error(err, "failed to translate object store spec to vendor spec")
		return []metav1.Condition{
			{
				Type:   common.ReconciledType,
				Status: metav1.ConditionFalse,
				Reason: common.ControllerErrorReason,
			},
		}, nil
	}

	desiredConfig, err := seaweedfs.ToObjectStoreEnvConfig(ctx, *spec)
	if err != nil {
		log.Error(err, "failed to translate object store envConfig to vendor spec")
		return []metav1.Condition{
			{
				Type:   common.ReconciledType,
				Status: metav1.ConditionFalse,
				Reason: common.ControllerErrorReason,
			},
		}, nil
	}

	if err := common.SetInstanceController(owner, client.Scheme(), desiredCr); err != nil {
		return instanceError(err), nil
	}
	conditions, connection := seaweedfs.WriteState(ctx, client, specNamespacedName, desiredCr, desiredConfig, owner)
	return conditions, connection
}

func managedObjectStoreSpecNamespacedName(spec *apiv2.ManagedObjectStoreSpec) types.NamespacedName {
	return types.NamespacedName{
		Namespace: spec.Namespace,
		Name:      spec.Name,
	}
}
