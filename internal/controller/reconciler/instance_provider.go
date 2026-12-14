package reconciler

import (
	"context"
	"fmt"

	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/controller/infra/external"
	"github.com/wandb/operator/pkg/wandb/manifest"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func instanceError(err error) []metav1.Condition {
	return []metav1.Condition{{Type: common.ReconciledType, Status: metav1.ConditionFalse, Reason: common.ControllerErrorReason, Message: err.Error()}}
}

func externalStatus(state *v2.InstanceStatus, generation int64, conditions []metav1.Condition, connected bool) {
	state.State, state.Ready, state.Conditions = external.InferExternalStatus(state.Conditions, conditions, generation, connected)
}

func instanceImages(src map[string]string) map[string]manifest.ImageRef {
	images := make(map[string]manifest.ImageRef, len(src))
	for name, image := range src {
		images[name] = manifest.ImageRef{Repository: image}
	}
	return images
}

func instanceConfig(src map[string]string) map[string]manifest.InfraConfig {
	return map[string]manifest.InfraConfig{v2.DefaultInstanceName: {Images: instanceImages(src)}}
}

// Verify the exact store selected by the planner before consuming its output.
func (i Instance) loadStorage(ctx context.Context, c client.Client, w *v2.WeightsAndBiases) (bool, error) {
	key := i.Inputs.ObjectStoreKey
	if key == "" {
		return true, nil
	}
	id := "ObjectStoreInstance/" + key
	ref := w.Status.InfraInstances[id]
	if ref.UID == "" || i.Inputs.ObjectStoreUID == "" {
		return false, nil
	}
	if i.Inputs.ObjectStoreUID != ref.UID {
		return false, fmt.Errorf("object store identity changed for %s", i.id())
	}
	store := &v2.ObjectStoreInstance{}
	if err := c.Get(ctx, client.ObjectKey{Namespace: ref.Namespace, Name: ref.Name}, store); err != nil {
		return false, err
	}
	dep := InstanceFor(store)
	if !dep.Matches(w, id) || !store.DeletionTimestamp.IsZero() || dep.State.Released != "" {
		return false, fmt.Errorf("unverified object store %s", key)
	}
	if !dep.State.Ready || dep.State.ObservedGeneration != store.Generation {
		return false, nil
	}
	// ResolveInstance prefers a named key over the fallback. A retired
	// key in the parent summary must not override this verified binding.
	w.Status.ObjectStoreStatus = nil
	projectInstance(w, dep)
	return true, nil
}
