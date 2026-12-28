package opstree

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/wandb/operator/internal/controller/common"
	rediscommon "github.com/wandb/operator/pkg/vendored/redis-operator/common/v1beta2"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// statefulSetTarget is what a Redis CR asks of the StatefulSet redis-operator
// renders from it. A nil field is not compared.
type statefulSetTarget struct {
	name      string
	replicas  *int32
	resources *corev1.ResourceRequirements
}

// rolloutBlocker returns why the target StatefulSets have not all converged on
// their CRs ("<name>: <reason>" for the first that has not), or "" once they
// have. A StatefulSet that does not exist is skipped, as in
// common.StatefulSetRolloutBlocker.
func rolloutBlocker(ctx context.Context, cl client.Client, namespace string, targets ...statefulSetTarget) (string, error) {
	for _, target := range targets {
		sts := &appsv1.StatefulSet{}
		if err := cl.Get(ctx, types.NamespacedName{Namespace: namespace, Name: target.name}, sts); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return "", err
		}
		if reason := target.unappliedSpec(sts); reason != "" {
			return fmt.Sprintf("%s: %s", target.name, reason), nil
		}
		if ok, reason := common.StatefulSetRolledOut(sts); !ok {
			return fmt.Sprintf("%s: %s", target.name, reason), nil
		}
	}
	return "", nil
}

// unappliedSpec reports what the StatefulSet has yet to pick up from its CR.
// The opstree CRs expose no observed generation, so this is the only sign that
// redis-operator still has a spec change to apply; until it does, the old
// StatefulSet reads as fully rolled out. Only values the CR sets are compared,
// so nothing the StatefulSet carries beyond them can hold Redis back.
func (t statefulSetTarget) unappliedSpec(sts *appsv1.StatefulSet) string {
	if current := ptr.Deref(sts.Spec.Replicas, 1); t.replicas != nil && current != *t.replicas {
		return fmt.Sprintf("replicas %d not yet applied (currently %d)", *t.replicas, current)
	}
	if t.resources == nil {
		return ""
	}
	for i := range sts.Spec.Template.Spec.Containers {
		container := &sts.Spec.Template.Spec.Containers[i]
		// redis-operator names the Redis container after its StatefulSet.
		if container.Name != sts.Name {
			continue
		}
		if reason := unappliedResources("request", t.resources.Requests, container.Resources.Requests); reason != "" {
			return reason
		}
		return unappliedResources("limit", t.resources.Limits, container.Resources.Limits)
	}
	return ""
}

// nodeConfClaimTemplate is the claim template redis-operator adds for cluster
// node configuration; it is not sized by the CR's data storage.
const nodeConfClaimTemplate = "node-conf"

// claimTargets is the data storage a Redis CR asks of the StatefulSet
// redis-operator renders from it. The claim template is immutable, so a larger
// size only ever shows on the live claims: unappliedSpec cannot see it.
func claimTargets(statefulSet string, storage *rediscommon.Storage) []common.StatefulSetClaimTarget {
	if storage == nil {
		return nil
	}
	size, ok := storage.VolumeClaimTemplate.Spec.Resources.Requests[corev1.ResourceStorage]
	if !ok {
		return nil
	}
	return []common.StatefulSetClaimTarget{{
		StatefulSet:   statefulSet,
		Storage:       size,
		SkipTemplates: []string{nodeConfClaimTemplate},
	}}
}

func unappliedResources(kind string, want, current corev1.ResourceList) string {
	// Sorted so the reported reason is stable across reconciles.
	for _, name := range slices.Sorted(maps.Keys(want)) {
		quantity := want[name]
		if applied, ok := current[name]; !ok || applied.Cmp(quantity) != 0 {
			return fmt.Sprintf("%s %s %s not yet applied", name, kind, quantity.String())
		}
	}
	return ""
}
