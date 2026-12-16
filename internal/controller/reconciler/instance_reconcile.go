package reconciler

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func recordInstanceEvents(recorder record.EventRecorder, instance client.Object, events []corev1.Event) {
	if recorder == nil {
		return
	}
	for _, event := range events {
		recorder.Event(instance, event.Type, event.Reason, event.Message)
	}
}

func finishInstance(ctx context.Context, c client.Client, obj client.Object, state, before *v2.InstanceStatus, delay time.Duration, err error) (time.Duration, error) {
	if err != nil {
		state.Ready = false
		state.State = common.ErrorState
		meta.SetStatusCondition(&state.Conditions, metav1.Condition{Type: "InstanceReady", Status: metav1.ConditionFalse, Reason: "ReconciliationFailed", Message: err.Error(), ObservedGeneration: obj.GetGeneration()})
	} else {
		meta.RemoveStatusCondition(&state.Conditions, "InstanceReady")
	}
	if len(state.Resources) == 0 {
		state.Resources = nil
	}
	state.ObservedGeneration = obj.GetGeneration()
	if !equality.Semantic.DeepEqual(before, state) {
		if statusErr := c.Status().Update(ctx, obj); statusErr != nil {
			return 0, statusErr
		}
	}
	return delay, err
}

// Only adoption and release require an uncached read of the installation.
func instanceParentFor(ctx context.Context, reader client.Reader, obj client.Object, action v2.OnDeletePolicy) (*v2.WeightsAndBiases, error) {
	i := InstanceFor(obj)
	w := &v2.WeightsAndBiases{}
	if err := reader.Get(ctx, client.ObjectKey{Namespace: i.Inputs.InstallationNamespace, Name: i.Inputs.Installation}, w); err != nil {
		return nil, err
	}
	s := summaryFor(w, i.id())
	if !i.Matches(w, i.id()) || s.Ref.UID != obj.GetUID() || !slices.Contains(w.Finalizers, CleanupFinalizer) ||
		s.Release != action || w.DeletionTimestamp.IsZero() != (action == "") {
		return nil, fmt.Errorf("unverified command for %s", i.id())
	}
	return w, nil
}

func adoptInstance(ctx context.Context, c *serviceClient, obj client.Object, inv serviceInventory) error {
	w, err := instanceParentFor(ctx, c.Client, obj, "")
	if err != nil {
		return err
	}
	if _, err := c.discover(ctx, w, inv, false); err != nil {
		return err
	}
	c.state.Adopted = true
	c.state.State = common.PendingState
	return nil
}

func detachInstance(ctx context.Context, c client.Client, obj client.Object, state *v2.InstanceStatus) error {
	w, err := instanceParentFor(ctx, c, obj, v2.DetachOnDelete)
	if err != nil {
		return err
	}
	old := obj.DeepCopyObject().(client.Object)
	obj.SetOwnerReferences(nil)
	if obj.GetNamespace() != w.Namespace {
		trackInstance(obj, nil)
	}
	if len(old.GetOwnerReferences()) > 0 || !maps.Equal(old.GetAnnotations(), obj.GetAnnotations()) {
		if err := c.Patch(ctx, obj, client.MergeFromWithOptions(old, client.MergeFromWithOptimisticLock{})); err != nil {
			return err
		}
	}
	state.Released = v2.DetachOnDelete
	state.Ready = false
	return nil
}

func purgeInstance(ctx context.Context, c *serviceClient, obj client.Object, inv serviceInventory) (time.Duration, error) {
	w, err := instanceParentFor(ctx, c.Client, obj, v2.PurgeOnDelete)
	if err != nil {
		return 0, err
	}
	previous := maps.Clone(c.state.Resources)
	live, err := c.discover(ctx, w, inv, true)
	if err != nil {
		return 0, err
	}
	if !maps.Equal(previous, c.state.Resources) {
		return time.Second, nil
	}
	return c.purgeResources(ctx, live)
}
