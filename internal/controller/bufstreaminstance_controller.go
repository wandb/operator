package controller

import (
	"context"

	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/reconciler"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

//+kubebuilder:rbac:groups=apps.wandb.com,resources=bufstreaminstances,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=apps.wandb.com,resources=bufstreaminstances/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=apps.wandb.com,resources=bufstreaminstances/finalizers,verbs=update

type BufstreamInstanceReconciler struct {
	client.Client
	Storage  client.Reader
	Recorder record.EventRecorder
}

func (r *BufstreamInstanceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	obj := &v2.BufstreamInstance{}
	if err := r.Get(ctx, req.NamespacedName, obj); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	delay, err := reconciler.ReconcileBufstream(ctx, r.Client, obj, r.Storage, r.Recorder)
	return ctrl.Result{RequeueAfter: delay}, err
}

func (r *BufstreamInstanceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	c, err := instanceClient(mgr)
	if err != nil {
		return err
	}
	r.Client = c
	r.Recorder = mgr.GetEventRecorderFor("bufstreaminstance")
	r.Storage = mgr.GetCache()
	obj := &v2.BufstreamInstance{}
	b := ctrl.NewControllerManagedBy(mgr).For(obj).
		Owns(&corev1.Secret{}, builder.MatchEveryOwner).
		Owns(&corev1.ConfigMap{}, builder.MatchEveryOwner).
		Owns(&corev1.ServiceAccount{}, builder.MatchEveryOwner).
		Owns(&rbacv1.RoleBinding{}, builder.MatchEveryOwner).
		Owns(&v2.Application{}, builder.MatchEveryOwner)
	if err := watchInstanceInputs(mgr, b, obj); err != nil {
		return err
	}
	watchInstanceStorage(mgr, b, obj)
	return b.Complete(r)
}
