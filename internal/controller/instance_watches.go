package controller

import (
	"context"
	"strings"

	moco "github.com/cybozu-go/moco/api/v1beta2"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/reconciler"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/sets"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
)

const instanceInputIndex = "instanceInputs"

// Index only the inputs a service actually consumes. Store credentials can
// rotate without changing the store's readiness or the installation's status.
func instanceInputs(obj client.Object) []string {
	i := reconciler.InstanceFor(obj)
	if i.State.Released != "" || i.Inputs.Phase == v2.InstanceRetired {
		return nil
	}
	keys := sets.New[string]()
	secret := func(name string) {
		if name != "" {
			keys.Insert("secret/" + obj.GetNamespace() + "/" + name)
		}
	}
	var external map[string]corev1.SecretKeySelector
	var pull []corev1.LocalObjectReference
	switch x := obj.(type) {
	case *v2.MySQLInstance:
		external, pull = x.Spec.External, x.Spec.ImagePullSecrets
		if x.Spec.Managed != nil {
			root := &moco.MySQLCluster{}
			root.Name = x.Name
			secret(root.UserSecretName())
		}
	case *v2.RedisInstance:
		external, pull = x.Spec.External, x.Spec.ImagePullSecrets
	case *v2.ObjectStoreInstance:
		external, pull = x.Spec.External, x.Spec.ImagePullSecrets
	case *v2.ClickHouseInstance:
		external, pull = x.Spec.External, x.Spec.ImagePullSecrets
	case *v2.BufstreamInstance:
		pull = x.Spec.ImagePullSecrets
	}
	for _, ref := range external {
		secret(ref.Name)
	}
	for _, ref := range pull {
		secret(ref.Name)
	}
	if uid := i.Inputs.ObjectStoreUID; uid != "" {
		keys.Insert(string(uid))
	}
	for _, uid := range i.State.Resources {
		if uid != "" {
			keys.Insert(string(uid))
		}
	}
	return keys.UnsortedList()
}

func inputRequests(cache client.Reader, kind string) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []ctrl.Request {
		keys := sets.New[string](string(obj.GetUID()))
		if _, ok := obj.(*corev1.Secret); ok {
			keys.Insert("secret/" + client.ObjectKeyFromObject(obj).String())
		}
		for _, ref := range obj.GetOwnerReferences() {
			keys.Insert(string(ref.UID))
		}
		requests := sets.New[ctrl.Request]()
		for key := range keys.Delete("") {
			var list client.ObjectList
			switch kind {
			case "MySQLInstance":
				list = &v2.MySQLInstanceList{}
			case "RedisInstance":
				list = &v2.RedisInstanceList{}
			case "ClickHouseInstance":
				list = &v2.ClickHouseInstanceList{}
			case "ObjectStoreInstance":
				list = &v2.ObjectStoreInstanceList{}
			case "BufstreamInstance":
				list = &v2.BufstreamInstanceList{}
			default:
				return nil
			}
			if err := cache.List(ctx, list, client.MatchingFields{instanceInputIndex: key}); err != nil {
				ctrl.LoggerFrom(ctx).Error(err, "Looking up service instances for input", "kind", kind)
				continue
			}
			if err := meta.EachListItem(list, func(item runtime.Object) error {
				requests.Insert(ctrl.Request{NamespacedName: client.ObjectKeyFromObject(item.(client.Object))})
				return nil
			}); err != nil {
				ctrl.LoggerFrom(ctx).Error(err, "Reading service instance list", "kind", kind)
			}
		}
		return requests.UnsortedList()
	}
}

func watchInstanceInputs(mgr ctrl.Manager, b *builder.Builder, obj client.Object) error {
	if err := mgr.GetFieldIndexer().IndexField(context.Background(), obj, instanceInputIndex, instanceInputs); err != nil {
		return err
	}
	requests := inputRequests(mgr.GetCache(), reconciler.InstanceFor(obj).Kind)
	b.Watches(&corev1.Secret{}, handler.EnqueueRequestsFromMapFunc(requests))
	switch obj.(type) {
	case *v2.ClickHouseInstance, *v2.BufstreamInstance:
		b.Watches(&v2.ObjectStoreInstance{}, handler.EnqueueRequestsFromMapFunc(requests))
	}
	return nil
}

// An ownerless PVC is only a candidate. The reconciler checks the verified
// StatefulSet, claim template, selector and ordinal before recording its UID.
func storageKeys(obj client.Object) []string {
	var keys []string
	for _, ref := range obj.GetOwnerReferences() {
		keys = append(keys, string(ref.UID))
	}
	if pvc, ok := obj.(*corev1.PersistentVolumeClaim); ok {
		keys = append(keys, "PersistentVolumeClaim/"+pvc.Name)
		if n := strings.LastIndexByte(pvc.Name, '-'); n > 0 {
			keys = append(keys, "claim/"+pvc.Name[:n])
		}
	}
	return keys
}

// All providers using native StatefulSet ownership share a single cache index.
func SetupStorageIndex(mgr ctrl.Manager) error {
	for _, target := range []client.Object{&appsv1.StatefulSet{}, &corev1.PersistentVolumeClaim{}} {
		if err := mgr.GetFieldIndexer().IndexField(context.Background(), target, reconciler.StorageIndex, storageKeys); err != nil {
			return err
		}
	}
	return nil
}

func watchInstanceStorage(mgr ctrl.Manager, b *builder.Builder, obj client.Object) {
	requests := inputRequests(mgr.GetCache(), reconciler.InstanceFor(obj).Kind)
	b.Watches(&appsv1.StatefulSet{}, handler.EnqueueRequestsFromMapFunc(requests)).
		Watches(&corev1.PersistentVolumeClaim{}, handler.EnqueueRequestsFromMapFunc(requests))
}
