package controller

import (
	"context"

	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/reconciler"
	"github.com/wandb/operator/pkg/utils"
	chk "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse-keeper.altinity.com/v1"
	chi "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse.altinity.com/v1"
	corev1 "k8s.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
)

//+kubebuilder:rbac:groups=apps.wandb.com,resources=clickhouseinstances,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=apps.wandb.com,resources=clickhouseinstances/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=apps.wandb.com,resources=clickhouseinstances/finalizers,verbs=update

type ClickHouseInstanceReconciler struct{ client.Client }

func (r *ClickHouseInstanceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	obj := &v2.ClickHouseInstance{}
	if err := r.Get(ctx, req.NamespacedName, obj); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	delay, err := reconciler.ReconcileClickHouse(ctx, r.Client, obj)
	return ctrl.Result{RequeueAfter: delay}, err
}

func (r *ClickHouseInstanceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	c, err := instanceClient(mgr)
	if err != nil {
		return err
	}
	r.Client = c
	b := ctrl.NewControllerManagedBy(mgr).For(&v2.ClickHouseInstance{}).
		Owns(&corev1.Secret{}, builder.MatchEveryOwner).
		Watches(&v2.WeightsAndBiases{}, handler.EnqueueRequestsFromMapFunc(instanceRequests("ClickHouseInstance")), builder.WithPredicates(predicate.Funcs{UpdateFunc: instanceParentChanged("ClickHouseInstance")}))
	for _, root := range []client.Object{&chi.ClickHouseInstallation{}, &chk.ClickHouseKeeperInstallation{}} {
		if utils.IsRegistered(mgr.GetScheme(), root) {
			b = b.Owns(root, builder.MatchEveryOwner)
		}
	}
	return b.Complete(r)
}
