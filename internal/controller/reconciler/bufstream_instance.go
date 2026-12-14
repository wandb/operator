package reconciler

import (
	"cmp"
	"context"
	"time"

	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/infra/managed/kafka/bufstream"
	"github.com/wandb/operator/pkg/utils"
	"github.com/wandb/operator/pkg/wandb/manifest"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type bufstreamService struct{ *v2.BufstreamInstance }

func ReconcileBufstream(ctx context.Context, c client.Client, obj *v2.BufstreamInstance) (time.Duration, error) {
	return reconcileService(ctx, c, bufstreamService{obj}, planBufstream)
}

func planBufstream(w *v2.WeightsAndBiases, key string, m *manifest.Manifest) (Instance, bool) {
	k := w.Spec.Kafka.ManagedKafka
	if k == nil || key != v2.DefaultInstanceName {
		return Instance{}, false
	}
	obj := &v2.BufstreamInstance{Spec: v2.BufstreamInstanceSpec{Managed: k.DeepCopy()}}
	return plannedInstance(w, bufstreamService{obj}.instance(), key, k.Name, k.Namespace, k.ManagedInfraSpec, m.Kafka.Images, "bufstream"), true
}

func (s bufstreamService) instance() Instance {
	return Instance{
		Object:     s.BufstreamInstance,
		Kind:       "BufstreamInstance",
		Inputs:     &s.Spec.InstanceInputs,
		State:      &s.Status.InstanceStatus,
		Connection: s.Status.Connection,
		managed:    s.Spec.Managed != nil,
	}
}

func (s bufstreamService) validAddress() bool {
	spec := s.Spec.Managed
	return spec != nil && spec.Name == s.Name && spec.Namespace == s.Namespace
}

func (s bufstreamService) inventory(_ *v2.WeightsAndBiases) serviceInventory {
	obj := s.BufstreamInstance
	var inv serviceInventory
	n := bufstream.CreateNsNameBuilder(client.ObjectKeyFromObject(obj))
	inv.root(&v2.Application{}, n.BufstreamName())
	inv.root(&v2.Application{}, n.EtcdName())
	inv.add(&corev1.Secret{}, n.CredentialsName())
	inv.add(&corev1.ConfigMap{}, n.ConfigMapName())
	if utils.IsOpenShift() {
		inv.add(&rbacv1.RoleBinding{}, n.SccRoleBindingName())
	}
	sa := obj.Spec.Managed.ServiceAccount
	if sa.Create == nil || *sa.Create {
		inv.add(&corev1.ServiceAccount{}, cmp.Or(sa.ServiceAccountName, obj.Name))
	}
	inv.add(&corev1.Secret{}, n.ConnectionName())
	return inv
}

func (s bufstreamService) provision(ctx context.Context, c client.Client, w *v2.WeightsAndBiases) error {
	obj := s.BufstreamInstance
	nn := client.ObjectKeyFromObject(obj)
	old := obj.Status.Conditions
	gen := obj.Generation

	m := manifest.Manifest{Kafka: manifest.KafkaConfig{Images: instanceImages(obj.Spec.Images)}}
	w.Spec.Kafka.ManagedKafka = obj.Spec.Managed
	cond := bufstream.WriteInstance(ctx, c, obj, w, m)
	observed, conn := bufstream.ReadState(ctx, c, nn, obj)
	status, _, _ := bufstream.ComputeStatus(ctx, true, old, append(cond, observed...), utils.Coalesce(conn, &obj.Status.Connection), gen)
	obj.Status.WBInfraStatus = status.WBInfraStatus
	obj.Status.Connection = status.Connection
	obj.Status.Ready = obj.Status.Ready && conn != nil
	return nil
}
