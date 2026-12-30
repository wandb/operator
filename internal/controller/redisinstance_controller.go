package controller

import (
	"context"
	"strings"

	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/reconciler"
	"github.com/wandb/operator/pkg/utils"
	redis "github.com/wandb/operator/pkg/vendored/redis-operator/redis/v1beta2"
	replication "github.com/wandb/operator/pkg/vendored/redis-operator/redisreplication/v1beta2"
	sentinel "github.com/wandb/operator/pkg/vendored/redis-operator/redissentinel/v1beta2"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
)

//+kubebuilder:rbac:groups="",resources=pods,verbs=patch
//+kubebuilder:rbac:groups=apps.wandb.com,resources=redisinstances,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=apps.wandb.com,resources=redisinstances/status,verbs=get;patch;update
//+kubebuilder:rbac:groups=apps.wandb.com,resources=redisinstances/finalizers,verbs=update

type RedisInstanceReconciler struct {
	client.Client
	Storage  client.Reader
	Recorder record.EventRecorder
}

func (r *RedisInstanceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	i := &v2.RedisInstance{}
	if err := r.Get(ctx, req.NamespacedName, i); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	delay, err := reconciler.ReconcileRedis(ctx, r.Client, i, r.Storage, r.Recorder)
	return ctrl.Result{RequeueAfter: delay}, err
}

func (r *RedisInstanceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	c, err := instanceClient(mgr)
	if err != nil {
		return err
	}
	r.Client = c
	r.Recorder = mgr.GetEventRecorderFor("redisinstance")
	r.Storage = mgr.GetCache()
	if err := mgr.GetFieldIndexer().IndexField(context.Background(), &corev1.PersistentVolumeClaim{}, reconciler.RedisClaimIndex, reconciler.RedisClaimInstances); err != nil {
		return err
	}
	b := ctrl.NewControllerManagedBy(mgr).For(&v2.RedisInstance{}).
		Owns(&corev1.ServiceAccount{}, builder.MatchEveryOwner).
		Owns(&corev1.Secret{}, builder.MatchEveryOwner).
		Watches(&appsv1.StatefulSet{}, handler.EnqueueRequestsFromMapFunc(inputRequests(mgr.GetCache(), "RedisInstance"))).
		Watches(&corev1.PersistentVolumeClaim{}, handler.EnqueueRequestsFromMapFunc(redisClaimRequests))
	if err := watchInstanceInputs(mgr, b, &v2.RedisInstance{}); err != nil {
		return err
	}
	for _, obj := range []client.Object{&redis.Redis{}, &replication.RedisReplication{}, &sentinel.RedisSentinel{}} {
		if utils.IsRegistered(mgr.GetScheme(), obj) {
			b = b.Owns(obj)
		}
	}
	return b.Complete(r)
}

// Labeled claims trigger immediate repairs. The periodic indexed check also
// covers unlabelled claims without routing unrelated storage events to Redis.
func redisClaimRequests(_ context.Context, obj client.Object) []ctrl.Request {
	name := obj.GetLabels()["app"]
	switch obj.GetLabels()["redis_setup_type"] {
	case "standalone":
	case "replication":
		name = strings.TrimSuffix(name, "-replica")
	default:
		return nil
	}
	if name == "" {
		return nil
	}
	return []ctrl.Request{{NamespacedName: client.ObjectKey{Namespace: obj.GetNamespace(), Name: name}}}
}
