package external

import (
	"context"
	"fmt"

	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func ResolveSecretKey(ctx context.Context, c client.Reader, namespace string, sel corev1.SecretKeySelector) (string, error) {
	return resolveSecretKey(ctx, c, namespace, sel, nil)
}

func resolveSecretKey(ctx context.Context, c client.Reader, namespace string, sel corev1.SecretKeySelector, cache map[string]*corev1.Secret) (string, error) {
	if sel.Name == "" {
		return "", nil
	}
	secret := cache[sel.Name]
	if secret == nil {
		if c == nil {
			return "", fmt.Errorf("cannot verify secret %s/%s", namespace, sel.Name)
		}
		secret = &corev1.Secret{}
		found, err := common.GetResource(ctx, c, types.NamespacedName{Namespace: namespace, Name: sel.Name}, "Secret", secret)
		if err != nil {
			return "", err
		}
		if !found {
			return "", fmt.Errorf("secret %s/%s not found", namespace, sel.Name)
		}
		if cache != nil {
			cache[sel.Name] = secret
		}
	}
	val, ok := secret.Data[sel.Key]
	if !ok {
		if sel.Optional != nil && *sel.Optional {
			return "", nil
		}
		return "", fmt.Errorf("key %q not found in secret %s/%s", sel.Key, namespace, sel.Name)
	}
	return string(val), nil
}

func connectionOwnerRef(c client.Client, owner client.Object) (metav1.OwnerReference, error) {
	gvk, err := c.GroupVersionKindFor(owner)
	if err != nil {
		return metav1.OwnerReference{}, fmt.Errorf("could not get GVK for connection owner: %w", err)
	}
	return *metav1.NewControllerRef(owner, gvk), nil
}

func WriteConnectionSecret(
	ctx context.Context,
	c client.Client,
	owner client.Object,
	nsName types.NamespacedName,
	data map[string]string,
) []metav1.Condition {
	actual := &corev1.Secret{}
	found, err := common.GetResource(ctx, c, nsName, "Secret", actual)
	if err != nil {
		return []metav1.Condition{{
			Type:   common.ReconciledType,
			Status: metav1.ConditionFalse,
			Reason: common.ApiErrorReason,
		}}
	}
	if !found {
		actual = nil
	}

	ownerRef, err := connectionOwnerRef(c, owner)
	if err != nil {
		return []metav1.Condition{{
			Type:   common.ReconciledType,
			Status: metav1.ConditionFalse,
			Reason: common.ControllerErrorReason,
		}}
	}

	desired := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:            nsName.Name,
			Namespace:       nsName.Namespace,
			OwnerReferences: []metav1.OwnerReference{ownerRef},
		},
		Type:       corev1.SecretTypeOpaque,
		StringData: data,
	}

	if _, err = common.CrudResource(ctx, c, desired, actual); err != nil {
		return []metav1.Condition{{
			Type:   common.ReconciledType,
			Status: metav1.ConditionFalse,
			Reason: common.ApiErrorReason,
		}}
	}
	return nil
}

func ResolveFields(
	ctx context.Context,
	c client.Reader,
	namespace string,
	fields map[string]corev1.SecretKeySelector,
) (map[string]string, error) {
	data := map[string]string{}
	// A rotation during reconciliation must not mix keys from different versions of a Secret.
	cache := map[string]*corev1.Secret{}
	for key, sel := range fields {
		val, err := resolveSecretKey(ctx, c, namespace, sel, cache)
		if err != nil {
			return nil, fmt.Errorf("field %q: %w", key, err)
		}
		if val != "" {
			data[key] = val
		}
	}
	return data, nil
}

// ResolveValue returns a ValueOrSecret's literal value, or reads the referenced
// Secret key. An unset value yields "".
func ResolveValue(ctx context.Context, c client.Reader, namespace string, v apiv2.ValueOrSecret) (string, error) {
	if v.Value != "" {
		return v.Value, nil
	}
	if ref := v.SecretKeyRef(); ref != nil {
		return ResolveSecretKey(ctx, c, namespace, *ref)
	}
	return "", nil
}

func InferExternalStatus(
	oldConditions, newConditions []metav1.Condition,
	generation int64,
	hasConnection bool,
) (string, bool, []metav1.Condition) {
	hasCurrentReconciledCondition := false
	for _, condition := range newConditions {
		if condition.Type == common.ReconciledType {
			hasCurrentReconciledCondition = true
			break
		}
	}
	if hasConnection && !hasCurrentReconciledCondition {
		newConditions = append(newConditions, metav1.Condition{
			Type:   common.ReconciledType,
			Status: metav1.ConditionTrue,
			Reason: common.ResourceExistsReason,
		})
	}

	updatedConditions := common.ComputeConditionUpdates(
		oldConditions,
		newConditions,
		generation,
		common.DefaultConditionExpiry,
	)

	ready := hasConnection
	for _, condition := range newConditions {
		if condition.Type == common.ReconciledType && condition.Status != metav1.ConditionTrue {
			ready = false
			break
		}
	}

	state := common.HealthyState
	if !ready {
		state = common.ErrorState
	}
	return state, ready, updatedConditions
}

func ReadConnectionSecret(
	ctx context.Context,
	c client.Client,
	nsName types.NamespacedName,
	newConditions []metav1.Condition,
) (*corev1.Secret, []metav1.Condition, bool) {
	secret := &corev1.Secret{}
	found, err := common.GetResource(ctx, c, nsName, "Secret", secret)
	if err != nil {
		return nil, append(newConditions, metav1.Condition{
			Type:   common.ReconciledType,
			Status: metav1.ConditionFalse,
			Reason: common.ApiErrorReason,
		}), false
	}
	if !found {
		return nil, newConditions, false
	}
	return secret, newConditions, true
}
