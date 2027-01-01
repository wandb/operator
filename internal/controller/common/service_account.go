package common

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

const managedAnnotationKeys = "weightsandbiases.apps.wandb.com/managed-annotation-keys"

// WriteInstanceServiceAccount leaves supplied accounts and platform-managed fields alone.
func WriteInstanceServiceAccount(ctx context.Context, c client.Client, desired *corev1.ServiceAccount) error {
	if desired == nil {
		return nil
	}
	sa := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: desired.Name, Namespace: desired.Namespace}}
	_, err := controllerutil.CreateOrUpdate(ctx, c, sa, func() error {
		if sa.ResourceVersion != "" && (len(sa.OwnerReferences) != 1 || len(desired.OwnerReferences) != 1 ||
			sa.OwnerReferences[0].UID != desired.OwnerReferences[0].UID) {
			return fmt.Errorf("unexpected owner of ServiceAccount %s", client.ObjectKeyFromObject(sa))
		}
		sa.OwnerReferences = desired.OwnerReferences
		sa.AutomountServiceAccountToken = desired.AutomountServiceAccountToken
		if sa.Labels == nil && len(desired.Labels) > 0 {
			sa.Labels = make(map[string]string)
		}
		maps.Copy(sa.Labels, desired.Labels)

		// Removing a workload identity annotation must revoke it without clearing injected keys.
		for _, key := range strings.Split(sa.Annotations[managedAnnotationKeys], ",") {
			delete(sa.Annotations, key)
		}
		delete(sa.Annotations, managedAnnotationKeys)
		if len(desired.Annotations) > 0 {
			if sa.Annotations == nil {
				sa.Annotations = make(map[string]string)
			}
			maps.Copy(sa.Annotations, desired.Annotations)
			sa.Annotations[managedAnnotationKeys] = strings.Join(slices.Sorted(maps.Keys(desired.Annotations)), ",")
		}
		return nil
	})
	return err
}
