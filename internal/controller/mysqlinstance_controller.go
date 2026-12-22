package controller

import (
	"context"
	"regexp"
	"strings"

	moco "github.com/cybozu-go/moco/api/v1beta2"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/reconciler"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
)

//+kubebuilder:rbac:groups=apps.wandb.com,resources=mysqlinstances,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=apps.wandb.com,resources=mysqlinstances/status,verbs=get;update;patch
//+kubebuilder:rbac:groups=apps.wandb.com,resources=mysqlinstances/finalizers,verbs=update

type MySQLInstanceReconciler struct {
	client.Client
	Storage  client.Reader
	Recorder record.EventRecorder
}

func (r *MySQLInstanceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	obj := &v2.MySQLInstance{}
	if err := r.Get(ctx, req.NamespacedName, obj); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	delay, err := reconciler.ReconcileMySQL(ctx, r.Client, obj, r.Storage, r.Recorder)
	return ctrl.Result{RequeueAfter: delay}, err
}

func (r *MySQLInstanceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	c, err := instanceClient(mgr)
	if err != nil {
		return err
	}
	r.Client = c
	r.Recorder = mgr.GetEventRecorderFor("mysqlinstance")
	ctx := context.Background()
	indexer := mgr.GetFieldIndexer()
	b := ctrl.NewControllerManagedBy(mgr).For(&v2.MySQLInstance{}).
		Owns(&corev1.Secret{}, builder.MatchEveryOwner).
		Owns(&corev1.ConfigMap{}, builder.MatchEveryOwner)
	if err := watchInstanceInputs(mgr, b, &v2.MySQLInstance{}); err != nil {
		return err
	}
	served, err := mysqlClusterServed(mgr.GetRESTMapper())
	if err != nil {
		return err
	}
	if served {
		b = b.Owns(&moco.MySQLCluster{}, builder.MatchEveryOwner)
	}
	// The manager client bypasses the PVC cache. Only the cache can query these indices.
	r.Storage = mgr.GetCache()
	for _, obj := range []client.Object{&appsv1.StatefulSet{}, &corev1.PersistentVolumeClaim{}} {
		if err := indexer.IndexField(ctx, obj, reconciler.MySQLStorageIndex, mysqlStorageInstances); err != nil {
			return err
		}
		b = b.Watches(obj, handler.EnqueueRequestsFromMapFunc(mysqlStorageRequests))
	}
	return b.Complete(r)
}

// External-only installations can omit MOCO even though the scheme includes its types.
func mysqlClusterServed(mapper meta.RESTMapper) (bool, error) {
	kind := moco.GroupVersion.WithKind("MySQLCluster")
	_, err := mapper.RESTMapping(kind.GroupKind(), kind.Version)
	if meta.IsNoMatchError(err) {
		return false, nil
	}
	return err == nil, err
}

// Retained claims may lack both labels and owners. Names only route events and
// select audit candidates. The reconciler verifies ownership before acting.
var mysqlClaimName = regexp.MustCompile(`^.+?-moco-(.+)-(0|[1-9][0-9]*)$`)

func mysqlStorageInstances(obj client.Object) []string {
	names := sets.New[string]()
	addSet := func(set string) {
		if name, ok := strings.CutPrefix(set, "moco-"); ok {
			names.Insert(name)
		}
	}
	for _, ref := range obj.GetOwnerReferences() {
		group, _, _ := strings.Cut(ref.APIVersion, "/")
		switch {
		case group == moco.GroupVersion.Group && ref.Kind == "MySQLCluster":
			names.Insert(ref.Name)
		case group == appsv1.GroupName && ref.Kind == "StatefulSet":
			addSet(ref.Name)
		}
	}
	switch o := obj.(type) {
	case *appsv1.StatefulSet:
		addSet(o.Name)
	case *corev1.PersistentVolumeClaim:
		if match := mysqlClaimName.FindStringSubmatch(o.Name); match != nil {
			names.Insert(match[1])
		}
	}
	return names.Delete("").UnsortedList()
}

func mysqlStorageRequests(_ context.Context, obj client.Object) []ctrl.Request {
	var requests []ctrl.Request
	for _, name := range mysqlStorageInstances(obj) {
		requests = append(requests, ctrl.Request{NamespacedName: client.ObjectKey{Namespace: obj.GetNamespace(), Name: name}})
	}
	return requests
}
