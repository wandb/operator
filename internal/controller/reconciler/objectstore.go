package reconciler

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"

	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/infra/managed/objectstore/seaweedfs"
	seaweed "github.com/wandb/operator/pkg/vendored/seaweedfs-operator/seaweed.seaweedfs.com/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Hash only the desired spec, before the API server applies defaults and metadata.
func desiredSeaweed(ctx context.Context, cl client.Client, store *apiv2.ObjectStoreInstance) (*seaweed.Seaweed, string, error) {
	desired, err := seaweedfs.ToObjectStoreVendorSpec(ctx, store, cl.Scheme())
	if err != nil {
		return nil, "", err
	}
	data, err := json.Marshal(desired.Spec)
	if err != nil {
		return nil, "", err
	}
	return desired, fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

// W&B and its consumers can all start before the store controller after an operator upgrade.
func observedStoreSpec(ctx context.Context, cl client.Client, store *apiv2.ObjectStoreInstance) (bool, error) {
	if store.Spec.Managed == nil {
		return true, nil
	}
	_, hash, err := desiredSeaweed(ctx, cl, store)
	return err == nil && hash == store.Status.ObservedSeaweedSpecHash, err
}

func managedObjectStoreWriteState(
	ctx context.Context,
	cl client.Client,
	store *apiv2.ObjectStoreInstance,
) ([]metav1.Condition, *apiv2.ObjectStoreConnection) {
	desired, hash, err := desiredSeaweed(ctx, cl, store)
	if err != nil {
		return instanceError(err), nil
	}
	store.Status.ObservedSeaweedSpecHash = hash
	config, err := seaweedfs.ToObjectStoreEnvConfig(ctx, *store.Spec.Managed)
	if err != nil {
		return instanceError(err), nil
	}
	return seaweedfs.WriteState(ctx, cl, client.ObjectKeyFromObject(store), desired, config, store)
}
