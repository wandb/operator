package reconciler

import (
	"context"

	apiv2 "github.com/wandb/operator/api/v2"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func updateWandbStatusIfChanged(
	ctx context.Context,
	c client.Client,
	wandb *apiv2.WeightsAndBiases,
	statusBefore apiv2.WeightsAndBiasesStatus,
) error {
	if apiequality.Semantic.DeepEqual(statusBefore, wandb.Status) {
		return nil
	}
	statusUpdate := wandb.DeepCopy()
	if err := c.Status().Update(ctx, statusUpdate); err != nil {
		return err
	}
	// The status response contains the persisted spec, which does not include reconcile-time defaults.
	// Keep the working spec intact while carrying forward the resource version for later writes.
	wandb.ResourceVersion = statusUpdate.ResourceVersion
	return nil
}
