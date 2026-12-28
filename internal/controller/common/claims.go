package common

import (
	"context"
	"fmt"
	"slices"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	VolumeExpansionPendingReason     = "VolumeExpansionPending"
	VolumeExpansionUnsupportedReason = "VolumeExpansionUnsupported"
)

// StatefulSetClaimTarget is the storage that every claim stamped from a
// StatefulSet's volumeClaimTemplates should hold.
type StatefulSetClaimTarget struct {
	StatefulSet string
	Storage     resource.Quantity
	// SkipTemplates names claim templates that Storage does not size.
	SkipTemplates []string
}

// ClaimExpansion lists the claims that are still smaller than their target.
type ClaimExpansion struct {
	// Pending claims are on their way: the larger request is not placed yet, or
	// the volume behind it has not been resized.
	Pending []string
	// Unsupported claims were refused by the apiserver, typically because
	// their StorageClass does not allow expansion.
	Unsupported []string
}

// Blocker returns why volumes are still growing, or "" when none are.
func (e ClaimExpansion) Blocker() string {
	if len(e.Pending) == 0 {
		return ""
	}
	return "volume expansion in progress: " + strings.Join(e.Pending, "; ")
}

// Condition reports the expansion under conditionType. Unsupported claims win
// over pending ones: they are the ones that need someone to act.
func (e ClaimExpansion) Condition(conditionType string) metav1.Condition {
	switch {
	case len(e.Unsupported) > 0:
		return metav1.Condition{
			Type:    conditionType,
			Status:  metav1.ConditionFalse,
			Reason:  VolumeExpansionUnsupportedReason,
			Message: strings.Join(e.Unsupported, "; "),
		}
	case len(e.Pending) > 0:
		return metav1.Condition{
			Type:    conditionType,
			Status:  metav1.ConditionFalse,
			Reason:  VolumeExpansionPendingReason,
			Message: strings.Join(e.Pending, "; "),
		}
	}
	return metav1.Condition{Type: conditionType, Status: metav1.ConditionTrue, Reason: ResourceExistsReason}
}

// UnsupportedVolumeExpansionEvents returns a warning event when the condition
// of the given type reports claims that cannot grow.
func UnsupportedVolumeExpansionEvents(conditions []metav1.Condition, conditionType, eventReason string) []corev1.Event {
	for _, condition := range conditions {
		if condition.Type == conditionType && condition.Reason == VolumeExpansionUnsupportedReason {
			return []corev1.Event{{
				Type:    corev1.EventTypeWarning,
				Reason:  eventReason,
				Message: "Volumes cannot grow to the requested size: " + condition.Message,
			}}
		}
	}
	return nil
}

// GrowStatefulSetClaims raises the storage request of every bound claim that
// is below its target. volumeClaimTemplates are immutable, so re-rendering a
// StatefulSet with a larger template leaves its existing volumes untouched. A
// claim the apiserver refuses to expand is left alone for
// StatefulSetClaimExpansion to report.
func GrowStatefulSetClaims(ctx context.Context, cl client.Client, namespace string, targets ...StatefulSetClaimTarget) error {
	for _, target := range targets {
		claims, err := boundStatefulSetClaims(ctx, cl, namespace, target)
		if err != nil {
			return err
		}
		for i := range claims {
			if requested := claims[i].Spec.Resources.Requests[corev1.ResourceStorage]; requested.Cmp(target.Storage) >= 0 {
				continue
			}
			if err := requestStorage(ctx, cl, &claims[i], target.Storage); err != nil && !apierrors.IsForbidden(err) {
				return fmt.Errorf("grow claim %s: %w", claims[i].Name, err)
			}
		}
	}
	return nil
}

// StatefulSetClaimExpansion compares the bound claims of each target with the
// storage they should hold. It never changes a claim: a request that is still
// too small is replayed as a server-side dry run to tell a claim that can
// still grow from one the apiserver refuses.
func StatefulSetClaimExpansion(ctx context.Context, cl client.Client, namespace string, targets ...StatefulSetClaimTarget) (ClaimExpansion, error) {
	var expansion ClaimExpansion
	for _, target := range targets {
		claims, err := boundStatefulSetClaims(ctx, cl, namespace, target)
		if err != nil {
			return ClaimExpansion{}, err
		}
		for i := range claims {
			claim := &claims[i]
			requested := claim.Spec.Resources.Requests[corev1.ResourceStorage]
			if requested.Cmp(target.Storage) < 0 {
				err := requestStorage(ctx, cl, claim.DeepCopy(), target.Storage, client.DryRunAll)
				switch {
				case err == nil:
					expansion.Pending = append(expansion.Pending,
						fmt.Sprintf("%s requests %s of %s", claim.Name, requested.String(), target.Storage.String()))
				case apierrors.IsForbidden(err):
					expansion.Unsupported = append(expansion.Unsupported,
						fmt.Sprintf("%s cannot grow from %s to %s: %v", claim.Name, requested.String(), target.Storage.String(), err))
				default:
					return ClaimExpansion{}, fmt.Errorf("check claim %s: %w", claim.Name, err)
				}
				continue
			}
			if capacity := claim.Status.Capacity[corev1.ResourceStorage]; capacity.Cmp(target.Storage) < 0 {
				expansion.Pending = append(expansion.Pending,
					fmt.Sprintf("%s has %s of %s provisioned", claim.Name, capacity.String(), target.Storage.String()))
			}
		}
	}
	return expansion, nil
}

// boundStatefulSetClaims returns the bound claims of the target's current
// replicas. A missing StatefulSet or claim is skipped: pod readiness already
// covers a store that is still being created, and an unbound claim cannot be
// resized.
func boundStatefulSetClaims(ctx context.Context, cl client.Client, namespace string, target StatefulSetClaimTarget) ([]corev1.PersistentVolumeClaim, error) {
	sts := &appsv1.StatefulSet{}
	if err := cl.Get(ctx, types.NamespacedName{Namespace: namespace, Name: target.StatefulSet}, sts); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}

	var first int32
	if sts.Spec.Ordinals != nil {
		first = sts.Spec.Ordinals.Start
	}
	replicas := ptr.Deref(sts.Spec.Replicas, 1)

	var claims []corev1.PersistentVolumeClaim
	for _, template := range sts.Spec.VolumeClaimTemplates {
		if slices.Contains(target.SkipTemplates, template.Name) {
			continue
		}
		for ordinal := first; ordinal < first+replicas; ordinal++ {
			claim := corev1.PersistentVolumeClaim{}
			name := fmt.Sprintf("%s-%s-%d", template.Name, sts.Name, ordinal)
			if err := cl.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &claim); err != nil {
				if apierrors.IsNotFound(err) {
					continue
				}
				return nil, err
			}
			if claim.Status.Phase == corev1.ClaimBound {
				claims = append(claims, claim)
			}
		}
	}
	return claims, nil
}

func requestStorage(ctx context.Context, cl client.Client, claim *corev1.PersistentVolumeClaim, storage resource.Quantity, opts ...client.PatchOption) error {
	patch := client.MergeFrom(claim.DeepCopy())
	if claim.Spec.Resources.Requests == nil {
		claim.Spec.Resources.Requests = corev1.ResourceList{}
	}
	claim.Spec.Resources.Requests[corev1.ResourceStorage] = storage
	return cl.Patch(ctx, claim, patch, opts...)
}
