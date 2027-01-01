package reconciler

import (
	"context"
	"fmt"
	"slices"

	v1 "github.com/wandb/operator/api/v1"
	v2 "github.com/wandb/operator/api/v2"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

const v1Finalizer = "finalizer.app.wandb.com"

func convertedFromV1(w *v2.WeightsAndBiases) bool {
	return w.Annotations[v1.V1ChartAnnotation] != "" && w.Annotations[v1.V1ValuesAnnotation] != ""
}

func needsV1Handoff(w *v2.WeightsAndBiases) bool {
	if controllerutil.ContainsFinalizer(w, v1Finalizer) {
		return true
	}
	// v1 handoff mode can leave its unlabelled state Secrets behind. Once
	// v2 releases its finalizer on DELETE, never start the handoff again.
	return w.DeletionTimestamp.IsZero() && !controllerutil.ContainsFinalizer(w, CleanupFinalizer) && convertedFromV1(w)
}

// HandoffV1 leaves the old Helm release intact. Its workloads may still
// provide services that are external from the v2 operator's perspective.
func HandoffV1(ctx context.Context, c client.Client, reader client.Reader, w *v2.WeightsAndBiases) error {
	if !needsV1Handoff(w) {
		return nil
	}
	if !w.DeletionTimestamp.IsZero() || w.UID == "" {
		return fmt.Errorf("cannot take over a terminating or unidentified v1 installation")
	}
	if _, err := pendingLegacyBucket(w); err != nil {
		return err
	}
	// Match v1's discoverAndPatchResources. A live metadata list avoids
	// starting extra informers or fetching Secret payloads for this one pass.
	for _, kind := range []schema.GroupVersionKind{
		appsv1.SchemeGroupVersion.WithKind("Deployment"),
		appsv1.SchemeGroupVersion.WithKind("StatefulSet"),
		appsv1.SchemeGroupVersion.WithKind("DaemonSet"),
		networkingv1.SchemeGroupVersion.WithKind("Ingress"),
		corev1.SchemeGroupVersion.WithKind("Service"),
		corev1.SchemeGroupVersion.WithKind("ConfigMap"),
		corev1.SchemeGroupVersion.WithKind("Secret"),
		rbacv1.SchemeGroupVersion.WithKind("Role"),
		rbacv1.SchemeGroupVersion.WithKind("RoleBinding"),
	} {
		list := &metav1.PartialObjectMetadataList{}
		list.SetGroupVersionKind(kind.GroupVersion().WithKind(kind.Kind + "List"))
		if err := reader.List(ctx, list, client.InNamespace(w.Namespace)); err != nil {
			return fmt.Errorf("list %s for v1 handoff: %w", kind.Kind, err)
		}
		for n := range list.Items {
			obj := &list.Items[n]
			obj.SetGroupVersionKind(kind)
			if err := handoffV1Owner(ctx, c, w, obj); err != nil {
				return fmt.Errorf("hand off %s %s: %w", kind.Kind, obj.Name, err)
			}
		}
	}
	// Keep DELETE blocked until all dependent patches succeed. A conflict
	// leaves the original finalizer in place and retries the same handoff.
	controllerutil.AddFinalizer(w, CleanupFinalizer)
	controllerutil.RemoveFinalizer(w, v1Finalizer)
	return c.Update(ctx, w)
}

func handoffV1Owner(ctx context.Context, c client.Client, w *v2.WeightsAndBiases, obj *metav1.PartialObjectMetadata) error {
	legacy := func(ref metav1.OwnerReference) bool {
		return ref.APIVersion == v1.GroupVersion.String() && ref.Kind == "WeightsAndBiases" &&
			ref.Name == w.Name && ref.UID == w.UID
	}
	if !slices.ContainsFunc(obj.OwnerReferences, legacy) {
		return nil
	}
	before := obj.DeepCopy()
	// Only the v1 controller's private caches should follow the CR through
	// deletion. Helm-managed resources must survive independently.
	if obj.Kind == "Secret" && isV1StateSecret(w.Name, obj.Name) {
		for n, ref := range obj.OwnerReferences {
			if legacy(ref) && ref.Controller != nil && *ref.Controller {
				obj.OwnerReferences[n].APIVersion = v2.GroupVersion.String()
			}
		}
	}
	obj.OwnerReferences = slices.DeleteFunc(obj.OwnerReferences, legacy)
	return client.IgnoreNotFound(c.Patch(ctx, obj, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})))
}

func isV1StateSecret(installation, name string) bool {
	switch name {
	case installation + "-spec-active", installation + "-spec-user", installation + "-latest-cached-release":
		return true
	}
	return false
}
