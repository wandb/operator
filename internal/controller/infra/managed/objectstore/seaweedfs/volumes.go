package seaweedfs

import (
	ctrlcommon "github.com/wandb/operator/internal/controller/common"
	seaweedv1 "github.com/wandb/operator/pkg/vendored/seaweedfs-operator/seaweed.seaweedfs.com/v1"
	corev1 "k8s.io/api/core/v1"
)

// claimTargets lists the persistent storage a Seaweed CR asks for: the volume
// servers' data disks and the filer's metadata disk. The seaweedfs operator
// only warns when these outgrow the claim templates it already rendered, so
// this operator resizes and verifies the claims itself.
func claimTargets(cr *seaweedv1.Seaweed) []ctrlcommon.StatefulSetClaimTarget {
	if cr == nil {
		return nil
	}
	var targets []ctrlcommon.StatefulSetClaimTarget
	if volume := cr.Spec.Volume; volume != nil {
		if storage, ok := volume.Requests[corev1.ResourceStorage]; ok {
			targets = append(targets, ctrlcommon.StatefulSetClaimTarget{StatefulSet: cr.Name + "-volume", Storage: storage})
		}
	}
	if filer := cr.Spec.Filer; filer != nil && filer.Persistence != nil && filer.Persistence.Enabled {
		if storage, ok := filer.Persistence.Resources.Requests[corev1.ResourceStorage]; ok {
			targets = append(targets, ctrlcommon.StatefulSetClaimTarget{StatefulSet: cr.Name + "-filer", Storage: storage})
		}
	}
	return targets
}
