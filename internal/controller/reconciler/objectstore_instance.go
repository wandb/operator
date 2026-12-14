package reconciler

import (
	"context"
	"fmt"
	"time"

	v2 "github.com/wandb/operator/api/v2"
	externalstore "github.com/wandb/operator/internal/controller/infra/external/objectstore"
	"github.com/wandb/operator/internal/controller/infra/managed/objectstore/seaweedfs"
	"github.com/wandb/operator/pkg/utils"
	seaweed "github.com/wandb/operator/pkg/vendored/seaweedfs-operator/seaweed.seaweedfs.com/v1"
	"github.com/wandb/operator/pkg/wandb/manifest"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type objectStoreService struct{ *v2.ObjectStoreInstance }

func ReconcileObjectStore(ctx context.Context, c client.Client, obj *v2.ObjectStoreInstance) (time.Duration, error) {
	return reconcileService(ctx, c, objectStoreService{obj}, planObjectStore)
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
	return plannedInstance(w, objectStoreService{obj}.instance(), key, name, ns, infra, cfg.Images, ""), true
}

func (s objectStoreService) instance() Instance {
	return Instance{
		Object:     s.ObjectStoreInstance,
		Kind:       "ObjectStoreInstance",
		Inputs:     &s.Spec.InstanceInputs,
		State:      &s.Status.InstanceStatus,
		Connection: s.Status.Connection,
		managed:    s.Spec.Managed != nil,
	}
}

func (s objectStoreService) validAddress() bool {
	spec := s.Spec.Managed
	if spec == nil {
		return s.Namespace == s.Spec.InstallationNamespace
	}
	return spec.Name == s.Name && spec.Namespace == s.Namespace
}

func (s objectStoreService) inventory(_ *v2.WeightsAndBiases) serviceInventory {
	obj := s.ObjectStoreInstance
	var inv serviceInventory
	if obj.Spec.Managed == nil {
		inv.add(&corev1.Secret{}, externalstore.ConnectionSecretNameFor(obj.Spec.Key))
		return inv
	}
	n := seaweedfs.CreateNsNameBuilder(client.ObjectKeyFromObject(obj))
	inv.root(&seaweed.Seaweed{}, obj.Name)
	inv.add(&corev1.Secret{}, n.ConfigName()).parent = "Seaweed/" + obj.Name
	inv.add(&corev1.Secret{}, n.ConnectionName())
	return inv
}

func (s objectStoreService) provision(ctx context.Context, c client.Client, w *v2.WeightsAndBiases) error {
	obj := s.ObjectStoreInstance
	key := obj.Spec.Key
	nn := client.ObjectKeyFromObject(obj)
	old := obj.Status.Conditions
	gen := obj.Generation

	if obj.Spec.Managed == nil {
		conn := w.Spec.ObjectStore[key].ExternalObjectStore
		if conn == nil {
			return fmt.Errorf("missing external object store configuration for %s", key)
		}
		cond, output := externalstore.WriteState(ctx, c, obj, key, conn)
		if output != nil {
			obj.Status.Connection = *output
		}
		externalStatus(&obj.Status.InstanceStatus, obj.Generation, cond, output != nil)
		return nil
	}
	m := manifest.Manifest{Bucket: instanceConfig(obj.Spec.Images)}
	cond, conn := managedObjectStoreWriteState(ctx, c, obj, w, obj.Spec.Managed, m)
	cond = append(cond, seaweedfs.ReadState(ctx, c, nn)...)
	status, _, _ := seaweedfs.ComputeStatus(ctx, true, old, cond, utils.Coalesce(conn, &obj.Status.Connection), gen)
	obj.Status.WBInfraStatus = status.WBInfraStatus
	obj.Status.Connection = status.Connection
	obj.Status.Ready = obj.Status.Ready && conn != nil
	return nil
}
