package common

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// StatefulSetNamesForPods derives the owning StatefulSet names from ordinal pod
// names ("<sts>-<n>"), deduplicated and in first-seen order. Names without an
// ordinal suffix are skipped.
func StatefulSetNamesForPods(podNames []string) []string {
	seen := map[string]struct{}{}
	var out []string
	for _, podName := range podNames {
		idx := strings.LastIndex(podName, "-")
		if idx <= 0 || idx == len(podName)-1 {
			continue
		}
		if _, err := strconv.Atoi(podName[idx+1:]); err != nil {
			continue
		}
		name := podName[:idx]
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	return out
}

// StatefulSetRolloutBlocker returns why the named StatefulSets have not all
// rolled out ("<name>: <reason>" for the first that has not, per
// StatefulSetRolledOut), or "" once they have. A StatefulSet that does not
// exist is skipped: the vendor operator may not have created it yet (pod checks
// already cover that), and a naming drift between this operator and the vendor
// must not block readiness forever.
func StatefulSetRolloutBlocker(ctx context.Context, cl client.Client, namespace string, names ...string) (string, error) {
	for _, name := range names {
		sts := &appsv1.StatefulSet{}
		if err := cl.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, sts); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return "", err
		}
		if ok, reason := StatefulSetRolledOut(sts); !ok {
			return fmt.Sprintf("%s: %s", name, reason), nil
		}
	}
	return "", nil
}

// StatefulSetRolledOut reports whether a StatefulSet has fully converged on its
// current spec: the controller has observed the latest generation, every
// replica runs the update revision, and all of them are ready. A size change
// re-renders the managed stores' StatefulSets, and readiness checks that only
// look at pod phase report healthy while the old pods are still being replaced.
func StatefulSetRolledOut(sts *appsv1.StatefulSet) (bool, string) {
	if sts == nil {
		return false, "statefulset not found"
	}
	if sts.Status.ObservedGeneration < sts.Generation {
		return false, fmt.Sprintf("generation %d not yet observed (observed %d)", sts.Generation, sts.Status.ObservedGeneration)
	}
	if sts.Status.UpdateRevision != "" && sts.Status.CurrentRevision != sts.Status.UpdateRevision {
		return false, fmt.Sprintf("revision %s rolling out (current %s)", sts.Status.UpdateRevision, sts.Status.CurrentRevision)
	}
	var desired int32 = 1
	if sts.Spec.Replicas != nil {
		desired = *sts.Spec.Replicas
	}
	if sts.Status.UpdatedReplicas < desired {
		return false, fmt.Sprintf("%d/%d replicas updated", sts.Status.UpdatedReplicas, desired)
	}
	if sts.Status.ReadyReplicas < desired {
		return false, fmt.Sprintf("%d/%d replicas ready", sts.Status.ReadyReplicas, desired)
	}
	return true, ""
}
