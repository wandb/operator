package controller

import (
	"context"

	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/reconciler"
	"github.com/wandb/operator/pkg/utils"
	redis "github.com/wandb/operator/pkg/vendored/redis-operator/redis/v1beta2"
	replication "github.com/wandb/operator/pkg/vendored/redis-operator/redisreplication/v1beta2"
	sentinel "github.com/wandb/operator/pkg/vendored/redis-operator/redissentinel/v1beta2"
	corev1 "k8s.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
)

//+kubebuilder:rbac:groups="",resources=pods,verbs=patch
//+kubebuilder:rbac:groups=apps.wandb.com,resources=redisinstances,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=apps.wandb.com,resources=redisinstances/status,verbs=get;patch;update
//+kubebuilder:rbac:groups=apps.wandb.com,resources=redisinstances/finalizers,verbs=update

type RedisInstanceReconciler struct{ client.Client }

func (r *RedisInstanceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	i := &v2.RedisInstance{}
	if err := r.Get(ctx, req.NamespacedName, i); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	requeue, err := reconciler.ReconcileRedis(ctx, r.Client, i)
	if err != nil {
		return ctrl.Result{}, err
	}
	if requeue == 0 {
		return ctrl.Result{}, nil
	}
	return ctrl.Result{RequeueAfter: requeue}, nil
}

func (r *RedisInstanceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	c, err := instanceClient(mgr)
	if err != nil {
		return err
	}
	r.Client = c
	b := ctrl.NewControllerManagedBy(mgr).For(&v2.RedisInstance{}).
		Owns(&corev1.Secret{}, builder.MatchEveryOwner).
		Watches(&v2.WeightsAndBiases{}, handler.EnqueueRequestsFromMapFunc(instanceRequests("RedisInstance")), builder.WithPredicates(predicate.Funcs{UpdateFunc: instanceParentChanged("RedisInstance")}))
	for _, obj := range []client.Object{&redis.Redis{}, &replication.RedisReplication{}, &sentinel.RedisSentinel{}} {
		if utils.IsRegistered(mgr.GetScheme(), obj) {
			b = b.Owns(obj)
		}
	}
	return b.Complete(r)
}
