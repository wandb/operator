package reconciler

import (
	"context"

	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/infra/managed/objectstore/seaweedfs"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func managedObjectStoreWriteState(
	ctx context.Context,
	cl client.Client,
	store *apiv2.ObjectStoreInstance,
) ([]metav1.Condition, *apiv2.ObjectStoreConnection) {
	desired, err := seaweedfs.ToObjectStoreVendorSpec(ctx, store, cl.Scheme())
	if err != nil {
		return instanceError(err), nil
	}
	config, err := seaweedfs.ToObjectStoreEnvConfig(ctx, *store.Spec.Managed)
	if err != nil {
		return instanceError(err), nil
	}
	return seaweedfs.WriteState(ctx, cl, client.ObjectKeyFromObject(store), desired, config, store)
}
