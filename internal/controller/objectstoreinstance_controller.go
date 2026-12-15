package controller

import (
	"context"

	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/reconciler"
	"github.com/wandb/operator/pkg/utils"
	seaweed "github.com/wandb/operator/pkg/vendored/seaweedfs-operator/seaweed.seaweedfs.com/v1"
	corev1 "k8s.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
)

//+kubebuilder:rbac:groups=apps.wandb.com,resources=objectstoreinstances,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=apps.wandb.com,resources=objectstoreinstances/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=apps.wandb.com,resources=objectstoreinstances/finalizers,verbs=update

type ObjectStoreInstanceReconciler struct{ client.Client }

func (r *ObjectStoreInstanceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	obj := &v2.ObjectStoreInstance{}
	if err := r.Get(ctx, req.NamespacedName, obj); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	delay, err := reconciler.ReconcileObjectStore(ctx, r.Client, obj)
	return ctrl.Result{RequeueAfter: delay}, err
}

func (r *ObjectStoreInstanceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	c, err := instanceClient(mgr)
	if err != nil {
		return err
	}
	r.Client = c
	b := ctrl.NewControllerManagedBy(mgr).For(&v2.ObjectStoreInstance{}).
		Owns(&corev1.Secret{}, builder.MatchEveryOwner).
		Watches(&v2.WeightsAndBiases{}, handler.EnqueueRequestsFromMapFunc(instanceRequests("ObjectStoreInstance")), builder.WithPredicates(predicate.Funcs{UpdateFunc: instanceParentChanged("ObjectStoreInstance")}))
	if utils.IsRegistered(mgr.GetScheme(), &seaweed.Seaweed{}) {
		b = b.Owns(&seaweed.Seaweed{}, builder.MatchEveryOwner)
	}
	return b.Complete(r)
}
