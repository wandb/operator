package reconciler

import (
	"context"
	"fmt"
	"slices"
	"time"

	v2 "github.com/wandb/operator/api/v2"
	externalstore "github.com/wandb/operator/internal/controller/infra/external/objectstore"
	"github.com/wandb/operator/internal/controller/infra/managed/objectstore/seaweedfs"
	seaweed "github.com/wandb/operator/pkg/vendored/seaweedfs-operator/seaweed.seaweedfs.com/v1"
	"github.com/wandb/operator/pkg/wandb/manifest"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func ReconcileObjectStore(ctx context.Context, c client.Client, store *v2.ObjectStoreInstance, storage client.Reader, recorder record.EventRecorder) (time.Duration, error) {
	if !store.DeletionTimestamp.IsZero() || store.Status.Released != "" || store.Spec.Phase == "" || store.Spec.Phase == v2.InstanceRetired {
		return 0, nil
	}
	if !validInstanceBinding(store) {
		return 0, fmt.Errorf("invalid object store binding for %s", client.ObjectKeyFromObject(store))
	}
	before := store.Status.DeepCopy()
	if store.Status.Resources == nil {
		store.Status.Resources = map[string]types.UID{}
	}
	resources := &serviceClient{Client: c, owner: store, state: &store.Status}
	var delay time.Duration
	var err error
	switch store.Spec.Phase {
	case v2.InstanceAdoptBeta:
		if !store.Status.Adopted {
			err = adoptInstance(ctx, resources, store, objectStoreInventory(store))
		}
	case v2.InstanceDetach:
		err = detachInstance(ctx, c, store, &store.Status)
	case v2.InstancePurge:
		delay, err = purgeInstance(ctx, resources, store, objectStoreInventory(store))
	case v2.InstanceActive:
		if store.Spec.Configured {
			delay, err = syncObjectStore(ctx, resources, store, storage, recorder)
		}
	default:
		return 0, fmt.Errorf("unknown object store phase %q", store.Spec.Phase)
	}
	return finishInstance(ctx, c, store, &store.Status, before, delay, err)
}

func planObjectStore(w *v2.WeightsAndBiases, key string, m *manifest.Manifest) (Instance, bool) {
	sp, ok := w.Spec.ObjectStore[key]
	if !ok {
		return Instance{}, false
	}

	managed := sp.ManagedObjectStore
	name, ns, infra := seaweedfs.DefaultSpecName(w.Name, key), w.Namespace, v2.ManagedInfraSpec{}
	if managed != nil {
		name, ns, infra = managed.Name, managed.Namespace, managed.ManagedInfraSpec
	}
	cfg, _ := infraSizingConfig(m.Bucket, key)
	obj := &v2.ObjectStoreInstance{Spec: v2.ObjectStoreInstanceSpec{Managed: managed.DeepCopy()}}
	plan := plannedInstance(w, InstanceFor(obj), key, name, ns, infra, "")
	if managed != nil {
		obj.Spec.Managed.Affinity = w.GetAffinity(infra)
		obj.Spec.Managed.Tolerations = w.GetTolerations(infra)
		obj.Spec.ImagePullSecrets = slices.Clone(w.Spec.Global.ImagePullSecrets)
		obj.Spec.Images = map[string]string{"seaweedfs": seaweedfs.SeaweedImage(cfg.Images["seaweedfs"], w.Spec.Global.ImageRegistry)}
	}
	return plan, true
}

func objectStoreInventory(obj *v2.ObjectStoreInstance) serviceInventory {
	var inv serviceInventory
	if obj.Spec.Managed == nil {
		inv.add(&corev1.Secret{}, externalstore.ConnectionSecretNameFor(obj.Spec.Key))
		inv.add(&corev1.Secret{}, inputSecretName(obj))
		return inv
	}
	n := seaweedfs.CreateNsNameBuilder(client.ObjectKeyFromObject(obj))
	inv.root(&seaweed.Seaweed{}, obj.Name)
	inv.addInfraAccount(obj.Spec.Managed.ServiceAccount, obj.Name)
	inv.add(&corev1.Secret{}, n.ConfigName()).parent = "Seaweed/" + obj.Name
	inv.add(&corev1.Secret{}, n.ConnectionName())
	return inv
}

func syncObjectStore(ctx context.Context, c *serviceClient, store *v2.ObjectStoreInstance, storage client.Reader, recorder record.EventRecorder) (time.Duration, error) {
	if err := c.allow(objectStoreInventory(store)); err != nil {
		return 0, err
	}
	store.Status.ConnectionSecretRef = nil
	if store.Spec.Managed == nil {
		if len(store.Spec.External) == 0 {
			return 0, fmt.Errorf("missing external object store configuration for %s", store.Spec.Key)
		}
		cond, output := externalstore.WriteState(ctx, c, store)
		if output != nil {
			store.Status.ConnectionSecretRef = connectionSecretRef(output.URL)
		}
		externalStatus(&store.Status, store.Generation, cond, store.Status.ConnectionSecretRef != nil)
	} else {
		if err := c.reconcileInfraAccount(ctx, store.Spec.Managed.ServiceAccount, store.Name); err != nil {
			return 0, err
		}
		cond, conn := managedObjectStoreWriteState(ctx, c, store)
		cond = append(cond, seaweedfs.ReadState(ctx, c, client.ObjectKeyFromObject(store))...)
		status, events, _ := seaweedfs.ComputeStatus(ctx, true, store.Status.Conditions, cond, store.Generation)
		recordInstanceEvents(recorder, store, events)
		store.Status.WBInfraStatus = status
		if conn != nil {
			store.Status.ConnectionSecretRef = connectionSecretRef(conn.URL)
		}
		store.Status.Ready = status.Ready && store.Status.ConnectionSecretRef != nil
		if err := c.observeStorage(ctx, storage, store.Spec.InstanceInputs); err != nil {
			return 0, err
		}
	}
	if !store.Status.Ready {
		return 5 * time.Second, nil
	}
	return time.Minute, c.retireInfraAccounts(ctx)
}
