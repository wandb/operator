package reconciler

import (
	"context"
	"fmt"
	"strings"

	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/controller/infra/external"
	externalstore "github.com/wandb/operator/internal/controller/infra/external/objectstore"
	"github.com/wandb/operator/internal/controller/infra/managed/kafka/bufstream"
	"github.com/wandb/operator/internal/controller/infra/objectstore"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
)

const AdoptFromUID = "weightsandbiases.apps.wandb.com/adopt-from-uid"

func Reattaching(w *v2.WeightsAndBiases) bool {
	for _, s := range registeredInstances(w) {
		if s.State == v2.InstanceReattaching {
			return true
		}
	}
	return false
}

// A GitOps deployment may keep the annotation after recovery. Later service
// additions must use normal registration.
func needsReattachment(w *v2.WeightsAndBiases) bool {
	for _, s := range registeredInstances(w) {
		if s.Ref.UID != "" && s.State != v2.InstanceReattaching {
			return false
		}
	}
	return true
}

// CheckReattachment rejects invalid recovery requests before the new CR can
// acquire a cleanup finalizer. Admission must never trust submitted status.
func CheckReattachment(ctx context.Context, reader client.Reader, scheme *runtime.Scheme, w *v2.WeightsAndBiases) error {
	candidate := w.DeepCopy()
	candidate.Status = v2.WeightsAndBiasesStatus{}
	_, err := retainedInstances(ctx, reader, scheme, candidate, instancePlan(candidate, nil))
	return err
}

func retainedInstances(ctx context.Context, reader client.Reader, scheme *runtime.Scheme, w *v2.WeightsAndBiases, plan map[string]Instance) ([]Instance, error) {
	source := types.UID(w.Annotations[AdoptFromUID])
	if source == "" || source == w.UID || !w.DeletionTimestamp.IsZero() || len(plan) == 0 {
		return nil, fmt.Errorf("%s requires a previous installation UID and retained instances", AdoptFromUID)
	}
	stores := map[string]Instance{}
	var retained []Instance
	for _, id := range registrationOrder(plan) {
		want := plan[id]
		obj := NewInstance(want.Kind)
		key := client.ObjectKeyFromObject(want.Object)
		if err := reader.Get(ctx, key, obj); err != nil {
			return nil, fmt.Errorf("cannot reattach %s at %s: %w", id, key, err)
		}
		i := InstanceFor(obj)
		s := summaryFor(w, id)
		if !validInstanceBinding(obj) || !obj.GetDeletionTimestamp().IsZero() || i.id() != id || i.managed != want.managed ||
			i.Inputs.Installation != w.Name || i.Inputs.InstallationNamespace != w.Namespace ||
			(s.Ref.UID != "" && (s.Ref.UID != obj.GetUID() || s.Ref.Name != key.Name || s.Ref.Namespace != key.Namespace)) {
			return nil, fmt.Errorf("cannot verify retained identity for %s at %s", id, key)
		}
		if i.Inputs.InstallationUID == w.UID {
			// A previous attempt may have persisted the binding but not cleared released.
			if s.State != v2.InstanceReattaching || !i.Matches(w, id) || i.Inputs.Phase != v2.InstanceActive ||
				i.Inputs.Configured || (i.State.Released != "" && i.State.Released != v2.DetachOnDelete) {
				return nil, fmt.Errorf("invalid reattachment checkpoint for %s", id)
			}
		} else if i.Inputs.InstallationUID != source || i.Inputs.Phase != v2.InstanceDetach ||
			i.State.Released != v2.DetachOnDelete || len(obj.GetOwnerReferences()) != 0 {
			return nil, fmt.Errorf("%s has not detached from installation %s", id, source)
		}
		if err := checkRetainedSettings(i, want); err != nil {
			return nil, err
		}
		if i.Kind == "ObjectStoreInstance" {
			stores[i.Inputs.Key] = i
		}
		if dep := i.Inputs.ObjectStoreKey; dep != "" || want.Inputs.ObjectStoreKey != "" {
			store, ok := stores[dep]
			if !ok || want.Inputs.ObjectStoreKey != dep || !matchesStoreBinding(i.Inputs, v2.InstanceReference{
				Name: store.GetName(), Namespace: store.GetNamespace(), UID: store.GetUID(),
			}) {
				return nil, fmt.Errorf("cannot verify retained object store for %s", id)
			}
			if !store.managed {
				if err := checkRetainedStoreLocation(ctx, reader, i, store, w.Spec.ObjectStore[dep].ExternalObjectStore); err != nil {
					return nil, err
				}
			}
		}
		if err := verifyRetainedResources(ctx, reader, scheme, i); err != nil {
			return nil, fmt.Errorf("cannot reattach %s: %w", id, err)
		}
		retained = append(retained, i)
	}
	return retained, nil
}

// A retained external store can keep its UID while the replacement W&B spec
// points it at a new bucket. Check the original inputs before transferring ownership.
func checkRetainedStoreLocation(ctx context.Context, reader client.Reader, consumer, store Instance, next *v2.ObjectStoreConnection) error {
	refs := store.Object.(*v2.ObjectStoreInstance).Spec.External
	if len(refs) == 0 {
		return nil // The store never reached configuration.
	}
	inputs := &corev1.Secret{}
	if usesInstanceInputs(store) {
		key := client.ObjectKey{Namespace: store.GetNamespace(), Name: inputSecretName(store.Object)}
		if err := reader.Get(ctx, key, inputs); err != nil {
			return err
		}
		uid := store.State.Resources["Secret/"+key.Name]
		if (uid != "" && inputs.UID != uid) || !soleOwner(inputs, store.GetUID()) || !inputs.DeletionTimestamp.IsZero() {
			return fmt.Errorf("cannot verify retained inputs for %s", store.id())
		}
	}
	field := func(key string) v2.ValueOrSecret {
		ref, ok := refs[key]
		if !ok {
			return v2.ValueOrSecret{}
		}
		if ref.Name == inputs.Name {
			return v2.LiteralValue(string(inputs.Data[ref.Key]))
		}
		return v2.ValueFromSelector(ref)
	}
	old := v2.ObjectStoreConnection{
		Provider: field("Provider"), Bucket: field("Bucket"), Path: field("Path"),
		Endpoint: field("Host"), Port: field("Port"), Region: field("Region"), AccessKey: field("AccessKey"),
	}
	if broker, ok := consumer.Object.(*v2.BufstreamInstance); ok && next != nil {
		if err := checkRetainedBroker(ctx, reader, broker, store.GetNamespace(), &old, *next); err != nil {
			return err
		}
	}
	if next == nil || !SameStoreLocation(consumer.Kind, old, *next) {
		return fmt.Errorf("cannot change the object store location of retained %s", consumer.id())
	}
	return nil
}

// A Secret can change while detached without changing the selector. Verify
// the resolved replacement before handing over any retained resource.
func checkRetainedBroker(ctx context.Context, reader client.Reader, broker *v2.BufstreamInstance, namespace string, old *v2.ObjectStoreConnection, next v2.ObjectStoreConnection) error {
	key := bufstream.CreateNsNameBuilder(client.ObjectKeyFromObject(broker)).ConfigMapNsName()
	if broker.Status.Resources["ConfigMap/"+key.Name] == "" {
		return nil // No broker configuration was persisted.
	}
	config := &corev1.ConfigMap{}
	if err := reader.Get(ctx, key, config); err != nil {
		return err
	}
	location, err := externalstore.ResolveLocation(ctx, reader, namespace, next)
	if err != nil {
		return err
	}
	if !bufstream.MatchesRecordedStorage(broker, config, location) {
		return fmt.Errorf("cannot verify the object store location of retained BufstreamInstance/%s against its original ConfigMap", broker.Spec.Key)
	}
	if broker.Status.Adopted && location.NativeS3() && location.Region == objectstore.DefaultRegion {
		region, err := external.ResolveValue(ctx, reader, namespace, old.Region)
		if err != nil {
			return err
		}
		if strings.TrimSpace(region) == "" {
			old.Region = next.Region
		}
	}
	return nil
}

// A replacement CR has no old spec for the usual update validations.
func checkRetainedSettings(i, want Instance) error {
	if !i.managed {
		return nil
	}
	switch old := i.Object.(type) {
	case *v2.MySQLInstance:
		if n := want.Object.(*v2.MySQLInstance).Spec.Managed.Replicas; n != 0 && n < old.Spec.Managed.Replicas {
			return fmt.Errorf("cannot decrease replicas of retained %s", i.id())
		}
	case *v2.RedisInstance:
		if size := want.Object.(*v2.RedisInstance).Spec.Managed.StorageSize; size != "" && old.Spec.Managed.StorageSize != "" && size != old.Spec.Managed.StorageSize {
			return fmt.Errorf("cannot change storage size of retained %s", i.id())
		}
	}
	return checkImmutableSettings(i, want)
}

// A missing recorded root, credential or claim must not turn recovery into fresh provisioning.
func verifyRetainedResources(ctx context.Context, c client.Reader, scheme *runtime.Scheme, i Instance) error {
	verify := func(obj client.Object, name string, uid types.UID) error {
		key := client.ObjectKey{Namespace: i.GetNamespace(), Name: name}
		if err := c.Get(ctx, key, obj); err != nil {
			return err
		}
		if uid == "" || obj.GetUID() != uid || !obj.GetDeletionTimestamp().IsZero() {
			return fmt.Errorf("recorded resource %s changed", key)
		}
		return nil
	}
	for _, t := range registrationTargets(i.Object).targets {
		if _, credential := t.obj.(*corev1.Secret); !t.root && !credential {
			continue
		}
		gvk, err := apiutil.GVKForObject(t.obj, scheme)
		if err != nil {
			return err
		}
		name := t.obj.GetName()
		if uid := i.State.Resources[gvk.Kind+"/"+name]; uid != "" {
			if err := verify(t.obj, name, uid); err != nil {
				return err
			}
			owner := i.GetUID()
			if t.parent != "" {
				owner = i.State.Resources[t.parent]
			}
			if !soleOwner(t.obj, owner) {
				return fmt.Errorf("unexpected owner of %s/%s", gvk.Kind, name)
			}
		}
	}
	for id, uid := range i.State.Resources {
		if name, ok := strings.CutPrefix(id, "PersistentVolumeClaim/"); ok {
			if err := verify(&corev1.PersistentVolumeClaim{}, name, uid); err != nil {
				return err
			}
		}
	}
	return nil
}

func reattachInstances(ctx context.Context, c client.Client, w *v2.WeightsAndBiases, plan map[string]Instance) error {
	retained, err := retainedInstances(ctx, c, c.Scheme(), w, plan)
	if err != nil {
		return err
	}
	// Pin the entire set before changing any owner. DELETE stays blocked until
	// every instance has acknowledged the new installation.
	before := w.Status.DeepCopy()
	for _, i := range retained {
		setSummary(w, i.id(), v2.InstanceSummary{
			Ref:   v2.InstanceReference{Name: i.GetName(), Namespace: i.GetNamespace(), UID: i.GetUID()},
			State: v2.InstanceReattaching, OnDelete: plan[i.id()].policy,
		})
	}
	if err := updateWandbStatusIfChanged(ctx, c, w, *before); err != nil {
		return err
	}
	before = w.Status.DeepCopy()
	for _, i := range retained {
		if i.Inputs.InstallationUID != w.UID {
			if err := activateInstance(ctx, c, w, i); err != nil {
				return err
			}
			i.Inputs.InstallationUID = w.UID
			i.Inputs.Configured = false
			if i.GetNamespace() != w.Namespace {
				trackInstance(i.Object, w)
			}
			if err := c.Update(ctx, i.Object); err != nil {
				return err
			}
		}
		// The status subresource is a separate write. Keep the typed controller
		// suspended until its new binding is durable and the manifest is resolved.
		if i.State.Released != "" {
			i.State.Released = ""
			i.State.Ready = false
			i.State.ConnectionSecretRef = nil
			i.State.State = common.PendingState
			if err := c.Status().Update(ctx, i.Object); err != nil {
				return err
			}
		}
		s := summaryFor(w, i.id())
		s.State = common.PendingState
		setSummary(w, i.id(), s)
	}
	return updateWandbStatusIfChanged(ctx, c, w, *before)
}
