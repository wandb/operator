package controller

import (
	"context"
	"slices"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity"
	"github.com/wandb/operator/internal/controller/infra/managed/mysql/moco"
	"github.com/wandb/operator/internal/controller/infra/managed/objectstore/seaweedfs"
	"github.com/wandb/operator/internal/controller/infra/managed/redis/opstree"
	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
)

// statefulSetRolloutChanged admits StatefulSet events that move a managed
// store's rollout state. Infra readiness is derived from these fields, so a
// reconcile is only useful when one of them changes; everything else is noise.
func statefulSetRolloutChanged() predicate.Predicate {
	return predicate.Funcs{
		UpdateFunc: func(e event.UpdateEvent) bool {
			oldSts, ok := e.ObjectOld.(*appsv1.StatefulSet)
			if !ok {
				return false
			}
			newSts, ok := e.ObjectNew.(*appsv1.StatefulSet)
			if !ok {
				return false
			}
			return oldSts.Status.CurrentRevision != newSts.Status.CurrentRevision ||
				oldSts.Status.UpdateRevision != newSts.Status.UpdateRevision ||
				oldSts.Status.ReadyReplicas != newSts.Status.ReadyReplicas ||
				oldSts.Status.UpdatedReplicas != newSts.Status.UpdatedReplicas ||
				oldSts.Status.ObservedGeneration != newSts.Status.ObservedGeneration
		},
	}
}

// mapManagedStatefulSetToWandb enqueues every WeightsAndBiases whose managed
// stores own the StatefulSet. Vendor operators own these StatefulSets, so no
// owner reference leads back to the CR; names are matched instead.
func (r *WeightsAndBiasesReconciler) mapManagedStatefulSetToWandb(ctx context.Context, obj client.Object) []ctrl.Request {
	sts, ok := obj.(*appsv1.StatefulSet)
	if !ok {
		return nil
	}

	wandbList := &apiv2.WeightsAndBiasesList{}
	if err := r.List(ctx, wandbList); err != nil {
		return nil
	}

	key := client.ObjectKeyFromObject(sts)
	var requests []ctrl.Request
	for i := range wandbList.Items {
		wandb := &wandbList.Items[i]
		if !managedStoreOwnsStatefulSet(wandb, key) {
			continue
		}
		requests = append(requests, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(wandb)})
	}
	return requests
}

// managedStoreOwnsStatefulSet matches a StatefulSet against the names each
// vendor operator derives for the CR's managed stores. Kafka is excluded: its
// Bufstream/etcd StatefulSets are rendered through Application CRs the
// controller already owns.
func managedStoreOwnsStatefulSet(wandb *apiv2.WeightsAndBiases, sts types.NamespacedName) bool {
	for _, instance := range wandb.Spec.Redis {
		spec := instance.ManagedRedis
		if spec == nil || spec.Name == "" || spec.Namespace != sts.Namespace {
			continue
		}
		if slices.Contains(opstree.StatefulSetNames(spec.Name), sts.Name) {
			return true
		}
	}
	for _, instance := range wandb.Spec.MySQL {
		spec := instance.ManagedMysql
		if spec == nil || spec.Name == "" || spec.Namespace != sts.Namespace {
			continue
		}
		if sts.Name == moco.StatefulSetName(spec.Name) {
			return true
		}
	}
	for _, instance := range wandb.Spec.ClickHouse {
		spec := instance.ManagedClickHouse
		if spec == nil || spec.Name == "" || spec.Namespace != sts.Namespace {
			continue
		}
		if slices.ContainsFunc(altinity.StatefulSetNamePrefixes(spec), func(prefix string) bool {
			return strings.HasPrefix(sts.Name, prefix)
		}) {
			return true
		}
	}
	for _, instance := range wandb.Spec.ObjectStore {
		spec := instance.ManagedObjectStore
		if spec == nil || spec.Name == "" || spec.Namespace != sts.Namespace {
			continue
		}
		if slices.Contains(seaweedfs.StatefulSetNames(spec.Name), sts.Name) {
			return true
		}
	}
	return false
}
