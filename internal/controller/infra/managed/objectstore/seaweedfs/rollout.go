package seaweedfs

import (
	"context"

	seaweedv1 "github.com/wandb/operator/pkg/vendored/seaweedfs-operator/seaweed.seaweedfs.com/v1"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Seaweed can acknowledge its generation while the previous pods still count as ready.
func rolloutReady(ctx context.Context, reader client.Reader, cr *seaweedv1.Seaweed) (bool, error) {
	if cr.UID == "" || !cr.DeletionTimestamp.IsZero() || cr.Status.ObservedGeneration != cr.Generation {
		return false, nil
	}
	spec := &cr.Spec
	if spec.Master == nil || spec.Volume == nil || spec.Filer == nil || spec.S3 == nil {
		return false, nil
	}
	for _, component := range []struct {
		suffix   string
		replicas int32
	}{
		{"-master", spec.Master.Replicas},
		{"-volume", spec.Volume.Replicas},
		{"-filer", spec.Filer.Replicas},
	} {
		sts := &appsv1.StatefulSet{}
		key := client.ObjectKey{Namespace: cr.Namespace, Name: cr.Name + component.suffix}
		if err := reader.Get(ctx, key, sts); err != nil {
			return false, client.IgnoreNotFound(err)
		}
		n, s := component.replicas, &sts.Status
		if !metav1.IsControlledBy(sts, cr) || !sts.DeletionTimestamp.IsZero() ||
			s.ObservedGeneration != sts.Generation || s.CurrentRevision == "" || s.CurrentRevision != s.UpdateRevision ||
			n < 1 || ptr.Deref(sts.Spec.Replicas, 1) != n || s.Replicas != n || s.UpdatedReplicas != n || s.ReadyReplicas != n {
			return false, nil
		}
	}

	dep := &appsv1.Deployment{}
	key := client.ObjectKey{Namespace: cr.Namespace, Name: cr.Name + "-s3"}
	if err := reader.Get(ctx, key, dep); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	n, s := spec.S3.Replicas, &dep.Status
	return metav1.IsControlledBy(dep, cr) && dep.DeletionTimestamp.IsZero() &&
		s.ObservedGeneration == dep.Generation && n > 0 && ptr.Deref(dep.Spec.Replicas, 1) == n &&
		s.Replicas == n && s.UpdatedReplicas == n && s.ReadyReplicas == n && s.AvailableReplicas == n, nil
}
