package controller

import (
	"context"
	"maps"
	"strings"

	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/reconciler"
	"k8s.io/apimachinery/pkg/api/equality"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
)

// Direct reads keep UID checks and conditional writes on the same object version.
func instanceClient(mgr ctrl.Manager) (client.Client, error) {
	return client.New(mgr.GetConfig(), client.Options{Scheme: mgr.GetScheme(), Mapper: mgr.GetRESTMapper()})
}

func instanceParentChanged(e event.UpdateEvent) bool {
	a, b := e.ObjectOld.(*v2.WeightsAndBiases), e.ObjectNew.(*v2.WeightsAndBiases)
	return a.Generation != b.Generation || !maps.Equal(a.Status.InfraInstances, b.Status.InfraInstances)
}

func storeConsumerChanged(e event.UpdateEvent) bool {
	a, b := e.ObjectOld.(*v2.WeightsAndBiases), e.ObjectNew.(*v2.WeightsAndBiases)
	return instanceParentChanged(e) || !equality.Semantic.DeepEqual(a.Status.ObjectStoreStatus, b.Status.ObjectStoreStatus)
}

func instanceRequests(kind string) handler.MapFunc {
	return func(_ context.Context, obj client.Object) []ctrl.Request {
		w := obj.(*v2.WeightsAndBiases)
		var out []ctrl.Request
		for id, ref := range w.Status.InfraInstances {
			if ref.UID != "" && strings.HasPrefix(id, kind+"/") {
				out = append(out, ctrl.Request{NamespacedName: client.ObjectKey{Namespace: ref.Namespace, Name: ref.Name}})
			}
		}
		return out
	}
}

func instanceParent(_ context.Context, obj client.Object) []ctrl.Request {
	i := reconciler.InstanceFor(obj)
	return []ctrl.Request{{NamespacedName: client.ObjectKey{Namespace: i.Inputs.InstallationNamespace, Name: i.Inputs.Installation}}}
}

func instanceSummaryChanged(e event.UpdateEvent) bool {
	a, b := reconciler.InstanceFor(e.ObjectOld), reconciler.InstanceFor(e.ObjectNew)
	x, y := a.State, b.State
	return a.GetGeneration() != b.GetGeneration() || a.GetUID() != b.GetUID() ||
		!a.GetDeletionTimestamp().Equal(b.GetDeletionTimestamp()) || x.Adopted != y.Adopted || x.Released != y.Released ||
		x.ObservedGeneration != y.ObservedGeneration || x.State != y.State || x.Ready != y.Ready || !equality.Semantic.DeepEqual(a.Connection, b.Connection)
}
