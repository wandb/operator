package controller

import (
	"context"
	"maps"
	"strings"

	moco "github.com/cybozu-go/moco/api/v1beta2"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/reconciler"
	"github.com/wandb/operator/pkg/utils"
	chk "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse-keeper.altinity.com/v1"
	chi "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse.altinity.com/v1"
	seaweed "github.com/wandb/operator/pkg/vendored/seaweedfs-operator/seaweed.seaweedfs.com/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
)

//+kubebuilder:rbac:groups=apps.wandb.com,resources=mysqlinstances;objectstoreinstances;clickhouseinstances;bufstreaminstances,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=apps.wandb.com,resources=mysqlinstances/status;objectstoreinstances/status;clickhouseinstances/status;bufstreaminstances/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=apps.wandb.com,resources=mysqlinstances/finalizers;objectstoreinstances/finalizers;clickhouseinstances/finalizers;bufstreaminstances/finalizers,verbs=update

type instanceReconciler struct {
	client.Client
	kind string
}

func (r *instanceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	obj := reconciler.NewInstance(r.kind)
	if err := r.Get(ctx, req.NamespacedName, obj); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	delay, err := reconciler.ReconcileInstance(ctx, r.Client, obj)
	if err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: delay}, nil
}

var providerRoots = map[string][]client.Object{
	"MySQLInstance":       {&moco.MySQLCluster{}},
	"ObjectStoreInstance": {&seaweed.Seaweed{}},
	"ClickHouseInstance":  {&chi.ClickHouseInstallation{}, &chk.ClickHouseKeeperInstallation{}},
	"BufstreamInstance":   {&v2.Application{}},
}

func SetupInstanceControllers(mgr ctrl.Manager) error {
	c, err := client.New(mgr.GetConfig(), client.Options{Scheme: mgr.GetScheme(), Mapper: mgr.GetRESTMapper()})
	if err != nil {
		return err
	}
	for kind, roots := range providerRoots {
		r := &instanceReconciler{Client: c, kind: kind}
		b := ctrl.NewControllerManagedBy(mgr).For(reconciler.NewInstance(kind)).
			Owns(&corev1.Secret{}, builder.MatchEveryOwner).
			Owns(&corev1.ConfigMap{}, builder.MatchEveryOwner).
			Watches(&v2.WeightsAndBiases{}, handler.EnqueueRequestsFromMapFunc(r.requests), builder.WithPredicates(predicate.Funcs{UpdateFunc: r.parentChanged}))
		for _, root := range roots {
			if kind == "BufstreamInstance" || utils.IsRegistered(mgr.GetScheme(), root) {
				b = b.Owns(root, builder.MatchEveryOwner)
			}
		}
		if err := b.Complete(r); err != nil {
			return err
		}
	}
	return nil
}

func (r *instanceReconciler) parentChanged(e event.UpdateEvent) bool {
	a, b := e.ObjectOld.(*v2.WeightsAndBiases), e.ObjectNew.(*v2.WeightsAndBiases)
	if a.Generation != b.Generation || !maps.Equal(a.Status.InfraInstances, b.Status.InfraInstances) {
		return true
	}
	if r.kind == "ClickHouseInstance" || r.kind == "BufstreamInstance" {
		return !equality.Semantic.DeepEqual(a.Status.ObjectStoreStatus, b.Status.ObjectStoreStatus)
	}
	return false
}

func (r *instanceReconciler) requests(_ context.Context, obj client.Object) []ctrl.Request {
	w := obj.(*v2.WeightsAndBiases)
	var out []ctrl.Request
	for id, ref := range w.Status.InfraInstances {
		if ref.UID != "" && strings.HasPrefix(id, r.kind+"/") {
			out = append(out, ctrl.Request{NamespacedName: client.ObjectKey{Namespace: ref.Namespace, Name: ref.Name}})
		}
	}
	return out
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
		x.ObservedGeneration != y.ObservedGeneration || x.State != y.State || x.Ready != y.Ready || !equality.Semantic.DeepEqual(a.Connection(), b.Connection())
}
