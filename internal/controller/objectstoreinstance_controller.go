package controller

import (
	"context"

	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/reconciler"
	"github.com/wandb/operator/pkg/utils"
	seaweed "github.com/wandb/operator/pkg/vendored/seaweedfs-operator/seaweed.seaweedfs.com/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

//+kubebuilder:rbac:groups=apps.wandb.com,resources=objectstoreinstances,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=apps.wandb.com,resources=objectstoreinstances/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=apps.wandb.com,resources=objectstoreinstances/finalizers,verbs=update

type ObjectStoreInstanceReconciler struct {
	client.Client
	Storage  client.Reader
	Recorder record.EventRecorder
}

func (r *ObjectStoreInstanceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	obj := &v2.ObjectStoreInstance{}
	if err := r.Get(ctx, req.NamespacedName, obj); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	delay, err := reconciler.ReconcileObjectStore(ctx, r.Client, obj, r.Storage, r.Recorder)
	return ctrl.Result{RequeueAfter: delay}, err
}

func (r *ObjectStoreInstanceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	c, err := instanceClient(mgr)
	if err != nil {
		return err
	}
	r.Client = c
	r.Recorder = mgr.GetEventRecorderFor("objectstoreinstance")
	b := ctrl.NewControllerManagedBy(mgr).For(&v2.ObjectStoreInstance{}).
		Owns(&corev1.ServiceAccount{}, builder.MatchEveryOwner).
		Owns(&corev1.Secret{}, builder.MatchEveryOwner)
	r.Storage = mgr.GetCache()
	if err := watchInstanceInputs(mgr, b, &v2.ObjectStoreInstance{}); err != nil {
		return err
	}
	watchInstanceStorage(mgr, b, &v2.ObjectStoreInstance{})
	if utils.IsRegistered(mgr.GetScheme(), &seaweed.Seaweed{}) {
		b = b.Owns(&seaweed.Seaweed{}, builder.MatchEveryOwner)
	}
	return b.Complete(r)
}
