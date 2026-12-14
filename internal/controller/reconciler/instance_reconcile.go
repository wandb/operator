package reconciler

import (
	"context"
	"fmt"
	"maps"
	"time"

	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func ReconcileInstance(ctx context.Context, c client.Client, obj client.Object) (time.Duration, error) {
	i := InstanceFor(obj)
	if !i.GetDeletionTimestamp().IsZero() || i.State.Released != "" {
		return 0, nil
	}
	w := &v2.WeightsAndBiases{}
	if err := c.Get(ctx, client.ObjectKey{Name: i.Inputs.Installation, Namespace: i.Inputs.InstallationNamespace}, w); err != nil {
		return 0, client.IgnoreNotFound(err)
	}
	ref := w.Status.InfraInstances[i.id()]
	if ref.UID == "" || !i.Matches(w, i.id()) {
		return 0, nil
	}
	if !w.DeletionTimestamp.IsZero() && ref.Release == "" {
		return 0, nil
	}
	if ref.Release != "" && w.DeletionTimestamp.IsZero() {
		return 0, fmt.Errorf("release requested for a running installation")
	}
	plan, active := instancePlan(w, nil)[i.id()]
	if !active && ref.Release == "" {
		return 0, nil
	}
	if active && (client.ObjectKeyFromObject(plan.Object) != client.ObjectKeyFromObject(obj) || plan.managed != i.managed) {
		return 0, fmt.Errorf("instance identity or mode changed for %s", i.id())
	}
	if !i.validAddress() {
		return 0, fmt.Errorf("provider address differs from instance %s", i.id())
	}
	before := i.DeepCopyObject().(client.Object)
	delay, err := i.reconcile(ctx, c, w, ref)
	if err != nil {
		i.State.Ready = false
		i.State.State = common.ErrorState
		meta.SetStatusCondition(&i.State.Conditions, metav1.Condition{Type: "InstanceReady", Status: metav1.ConditionFalse, Reason: "ReconciliationFailed", Message: err.Error(), ObservedGeneration: i.GetGeneration()})
	} else {
		meta.RemoveStatusCondition(&i.State.Conditions, "InstanceReady")
	}
	if len(i.State.Resources) == 0 {
		i.State.Resources = nil
	}
	i.State.ObservedGeneration = i.GetGeneration()
	if !equality.Semantic.DeepEqual(before, obj) {
		if statusErr := c.Status().Update(ctx, obj); statusErr != nil {
			return 0, statusErr
		}
	}
	return delay, err
}

func (i Instance) validAddress() bool {
	if !i.managed {
		return i.Kind != "BufstreamInstance" && i.GetNamespace() == i.Inputs.InstallationNamespace
	}
	switch obj := i.Object.(type) {
	case *v2.MySQLInstance:
		return obj.Spec.Managed.Name == obj.Name && obj.Spec.Managed.Namespace == obj.Namespace
	case *v2.ObjectStoreInstance:
		return obj.Spec.Managed.Name == obj.Name && obj.Spec.Managed.Namespace == obj.Namespace
	case *v2.ClickHouseInstance:
		return obj.Spec.Managed.Name == obj.Name && obj.Spec.Managed.Namespace == obj.Namespace
	case *v2.BufstreamInstance:
		return obj.Spec.Managed.Name == obj.Name && obj.Spec.Managed.Namespace == obj.Namespace
	}
	return false
}

func (i Instance) reconcile(ctx context.Context, c client.Client, w *v2.WeightsAndBiases, ref v2.InstanceRef) (time.Duration, error) {
	if i.State.Resources == nil {
		i.State.Resources = map[string]types.UID{}
	}
	previous := maps.Clone(i.State.Resources)
	sc := &serviceClient{Client: c, i: i, targets: map[string]serviceTarget{}}
	live, err := sc.discover(ctx, w, ref.Release == v2.PurgeOnDelete)
	if err != nil {
		return 0, err
	}
	if !i.State.Adopted {
		i.State.Adopted = true
		i.State.State = common.PendingState
		return time.Second, nil
	}
	switch ref.Release {
	case v2.DetachOnDelete:
		old := i.DeepCopyObject().(client.Object)
		trackInstance(i.Object, nil)
		if !maps.Equal(old.GetAnnotations(), i.GetAnnotations()) {
			if err := c.Patch(ctx, i.Object, client.MergeFromWithOptions(old, client.MergeFromWithOptimisticLock{})); err != nil {
				return 0, err
			}
		}
		i.State.Released = v2.DetachOnDelete
		return 0, nil
	case v2.PurgeOnDelete:
		if !maps.Equal(previous, i.State.Resources) {
			return time.Second, nil
		}
		return i.purge(ctx, c, live)
	}
	if !i.Inputs.Configured {
		return 0, nil
	}
	ready, err := i.loadStorage(ctx, c, w)
	if err != nil {
		return 0, err
	}
	if !ready {
		i.State.State = common.PendingState
		i.State.Ready = false
		return 5 * time.Second, nil
	}
	if err := i.provision(ctx, sc, w); err != nil {
		return 0, err
	}
	if !i.State.Ready {
		return 5 * time.Second, nil
	}
	return time.Minute, nil
}
