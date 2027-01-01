package reconciler

import (
	"context"
	"fmt"

	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/controller/infra/external"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func instanceError(err error) []metav1.Condition {
	return []metav1.Condition{{Type: common.ReconciledType, Status: metav1.ConditionFalse, Reason: common.ControllerErrorReason, Message: err.Error()}}
}

func externalStatus(state *v2.InstanceStatus, generation int64, conditions []metav1.Condition, connected bool) {
	state.State, state.Ready, state.Conditions = external.InferExternalStatus(state.Conditions, conditions, generation, connected)
}

func setStoreBinding(inputs *v2.InstanceInputs, ref v2.InstanceReference) {
	inputs.ObjectStoreName, inputs.ObjectStoreNamespace, inputs.ObjectStoreUID = ref.Name, ref.Namespace, ref.UID
}

// A different instance under the same name must never supply storage credentials.
func instanceObjectStore(ctx context.Context, c client.Client, inputs v2.InstanceInputs) (*v2.ObjectStoreInstance, error) {
	if inputs.ObjectStoreUID == "" {
		return nil, nil
	}
	key := client.ObjectKey{Name: inputs.ObjectStoreName, Namespace: inputs.ObjectStoreNamespace}
	store := &v2.ObjectStoreInstance{}
	if err := c.Get(ctx, key, store); err != nil {
		return nil, err
	}
	s := &store.Spec
	if !validInstanceBinding(store) || store.UID != inputs.ObjectStoreUID || s.Key != inputs.ObjectStoreKey ||
		s.InstallationUID != inputs.InstallationUID || s.Installation != inputs.Installation || s.InstallationNamespace != inputs.InstallationNamespace ||
		!store.DeletionTimestamp.IsZero() || store.Status.Released != "" {
		return nil, fmt.Errorf("unverified object store %s", key)
	}
	if s.Phase != v2.InstanceActive || !s.Configured || !store.Status.Ready || store.Status.ObservedGeneration != store.Generation {
		return nil, nil
	}
	if current, err := observedStoreSpec(ctx, c, store); err != nil || !current {
		return nil, err
	}
	return store, nil
}
