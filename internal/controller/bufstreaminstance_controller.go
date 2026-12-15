package controller

import (
	"context"

	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/reconciler"
	corev1 "k8s.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
)

//+kubebuilder:rbac:groups=apps.wandb.com,resources=bufstreaminstances,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=apps.wandb.com,resources=bufstreaminstances/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=apps.wandb.com,resources=bufstreaminstances/finalizers,verbs=update

type BufstreamInstanceReconciler struct{ client.Client }

func (r *BufstreamInstanceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	obj := &v2.BufstreamInstance{}
	if err := r.Get(ctx, req.NamespacedName, obj); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	delay, err := reconciler.ReconcileBufstream(ctx, r.Client, obj)
	return ctrl.Result{RequeueAfter: delay}, err
}

func (r *BufstreamInstanceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	c, err := instanceClient(mgr)
	if err != nil {
		return err
	}
	r.Client = c
	b := ctrl.NewControllerManagedBy(mgr).For(&v2.BufstreamInstance{}).
		Owns(&corev1.Secret{}, builder.MatchEveryOwner).
		Owns(&corev1.ConfigMap{}, builder.MatchEveryOwner).
		Watches(&v2.WeightsAndBiases{}, handler.EnqueueRequestsFromMapFunc(instanceRequests("BufstreamInstance")), builder.WithPredicates(predicate.Funcs{UpdateFunc: instanceParentChanged("BufstreamInstance")}))
	b = b.Owns(&v2.Application{}, builder.MatchEveryOwner)
	return b.Complete(r)
}
