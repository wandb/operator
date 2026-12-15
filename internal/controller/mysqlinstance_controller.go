package controller

import (
	"context"

	moco "github.com/cybozu-go/moco/api/v1beta2"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/reconciler"
	"github.com/wandb/operator/pkg/utils"
	corev1 "k8s.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
)

//+kubebuilder:rbac:groups=apps.wandb.com,resources=mysqlinstances,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=apps.wandb.com,resources=mysqlinstances/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=apps.wandb.com,resources=mysqlinstances/finalizers,verbs=update

type MySQLInstanceReconciler struct{ client.Client }

func (r *MySQLInstanceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	obj := &v2.MySQLInstance{}
	if err := r.Get(ctx, req.NamespacedName, obj); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	delay, err := reconciler.ReconcileMySQL(ctx, r.Client, obj)
	return ctrl.Result{RequeueAfter: delay}, err
}

func (r *MySQLInstanceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	c, err := instanceClient(mgr)
	if err != nil {
		return err
	}
	r.Client = c
	b := ctrl.NewControllerManagedBy(mgr).For(&v2.MySQLInstance{}).
		Owns(&corev1.Secret{}, builder.MatchEveryOwner).
		Owns(&corev1.ConfigMap{}, builder.MatchEveryOwner).
		Watches(&v2.WeightsAndBiases{}, handler.EnqueueRequestsFromMapFunc(instanceRequests("MySQLInstance")), builder.WithPredicates(predicate.Funcs{UpdateFunc: instanceParentChanged("MySQLInstance")}))
	if utils.IsRegistered(mgr.GetScheme(), &moco.MySQLCluster{}) {
		b = b.Owns(&moco.MySQLCluster{}, builder.MatchEveryOwner)
	}
	return b.Complete(r)
}
