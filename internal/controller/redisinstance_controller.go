package controller

import (
	"context"
	"maps"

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
	"sigs.k8s.io/controller-runtime/pkg/event"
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
	if !i.DeletionTimestamp.IsZero() || i.Status.Released != "" {
		return ctrl.Result{}, nil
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
	// Direct reads keep UID checks and conditional writes on the same object version.
	c, err := client.New(mgr.GetConfig(), client.Options{Scheme: mgr.GetScheme(), Mapper: mgr.GetRESTMapper()})
	if err != nil {
		return err
	}
	r.Client = c
	b := ctrl.NewControllerManagedBy(mgr).For(&v2.RedisInstance{}).
		Owns(&corev1.Secret{}, builder.MatchEveryOwner).
		Watches(&v2.WeightsAndBiases{}, handler.EnqueueRequestsFromMapFunc(redisRequests), builder.WithPredicates(predicate.Funcs{
			UpdateFunc: func(e event.UpdateEvent) bool {
				old := e.ObjectOld.(*v2.WeightsAndBiases)
				w := e.ObjectNew.(*v2.WeightsAndBiases)
				return !maps.Equal(old.Status.RedisInstances, w.Status.RedisInstances)
			},
		}))
	for _, obj := range []client.Object{&redis.Redis{}, &replication.RedisReplication{}, &sentinel.RedisSentinel{}} {
		if utils.IsRegistered(mgr.GetScheme(), obj) {
			b = b.Owns(obj)
		}
	}
	return b.Complete(r)
}

func redisRequests(_ context.Context, obj client.Object) []ctrl.Request {
	w := obj.(*v2.WeightsAndBiases)
	var out []ctrl.Request
	for _, ref := range w.Status.RedisInstances {
		if ref.UID != "" {
			out = append(out, ctrl.Request{NamespacedName: client.ObjectKey{Namespace: ref.Namespace, Name: ref.Name}})
		}
	}
	return out
}

func redisParent(_ context.Context, obj client.Object) []ctrl.Request {
	i := obj.(*v2.RedisInstance)
	return []ctrl.Request{{NamespacedName: client.ObjectKey{Namespace: i.Spec.InstallationNamespace, Name: i.Spec.Installation}}}
}

// Claim discovery and detailed conditions belong to the instance controller.
func redisSummaryChanged(e event.UpdateEvent) bool {
	a, b := e.ObjectOld.(*v2.RedisInstance), e.ObjectNew.(*v2.RedisInstance)
	x, y := a.Status, b.Status
	return a.Generation != b.Generation || a.UID != b.UID ||
		!a.DeletionTimestamp.Equal(b.DeletionTimestamp) || x.Adopted != y.Adopted ||
		x.ObservedGeneration != y.ObservedGeneration || x.Released != y.Released ||
		x.Ready != y.Ready || x.State != y.State || x.ConnectionSecret != y.ConnectionSecret
}
