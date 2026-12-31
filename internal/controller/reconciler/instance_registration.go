package reconciler

import (
	"context"
	"fmt"
	"slices"
	"strings"

	mocoapi "github.com/cybozu-go/moco/api/v1beta2"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity"
	"github.com/wandb/operator/internal/controller/infra/managed/kafka/bufstream"
	"github.com/wandb/operator/internal/controller/infra/managed/mysql/moco"
	"github.com/wandb/operator/internal/controller/infra/managed/objectstore/seaweedfs"
	"github.com/wandb/operator/internal/controller/infra/managed/redis/opstree"
	chk "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse-keeper.altinity.com/v1"
	chi "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse.altinity.com/v1"
	redis "github.com/wandb/operator/pkg/vendored/redis-operator/redis/v1beta2"
	replication "github.com/wandb/operator/pkg/vendored/redis-operator/redisreplication/v1beta2"
	sentinel "github.com/wandb/operator/pkg/vendored/redis-operator/redissentinel/v1beta2"
	seaweed "github.com/wandb/operator/pkg/vendored/seaweedfs-operator/seaweed.seaweedfs.com/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

const InstanceAdmissionDenied = "instance-admission: purge not authorized"

func instanceOwnerMatches(obj client.Object, s *v2.InstanceInputs, releasing bool) bool {
	refs := obj.GetOwnerReferences()
	if obj.GetNamespace() != s.InstallationNamespace || (releasing && len(refs) == 0) {
		return len(refs) == 0
	}
	ref := metav1.GetControllerOf(obj)
	return len(refs) == 1 && ref != nil && ref.APIVersion == v2.GroupVersion.String() && ref.Kind == "WeightsAndBiases" && ref.UID == s.InstallationUID && ref.Name == s.Installation
}

// Validate the local binding without fetching the installation. A missing edge
// is expected for namespace overrides and releases interrupted after unlink.
func validInstanceBinding(obj client.Object) bool {
	matches := func(s *v2.InstanceInputs, name, ns string) bool {
		return obj.GetUID() != "" && obj.GetUID() == s.BoundUID && s.Key != "" && s.InstallationUID != "" && s.Installation != "" && s.InstallationNamespace != "" &&
			obj.GetName() == name && obj.GetNamespace() == ns && instanceOwnerMatches(obj, s, s.Phase == v2.InstanceDetach || s.Phase == v2.InstancePurge)
	}
	switch x := obj.(type) {
	case *v2.MySQLInstance:
		s := &x.Spec
		if m := s.Managed; m != nil {
			return len(s.External) == 0 && matches(&s.InstanceInputs, m.Name, m.Namespace)
		}
		return matches(&s.InstanceInputs, moco.DefaultSpecName(s.Installation, s.Key), s.InstallationNamespace)
	case *v2.RedisInstance:
		s := &x.Spec
		if m := s.Managed; m != nil {
			return len(s.External) == 0 && matches(&s.InstanceInputs, m.Name, m.Namespace)
		}
		return matches(&s.InstanceInputs, opstree.DefaultSpecName(s.Installation, s.Key), s.InstallationNamespace)
	case *v2.ObjectStoreInstance:
		s := &x.Spec
		if m := s.Managed; m != nil {
			return len(s.External) == 0 && matches(&s.InstanceInputs, m.Name, m.Namespace)
		}
		return matches(&s.InstanceInputs, seaweedfs.DefaultSpecName(s.Installation, s.Key), s.InstallationNamespace)
	case *v2.ClickHouseInstance:
		s := &x.Spec
		if m := s.Managed; m != nil {
			return len(s.External) == 0 && matches(&s.InstanceInputs, m.Name, m.Namespace)
		}
		return matches(&s.InstanceInputs, altinity.DefaultSpecName(s.Installation, s.Key), s.InstallationNamespace)
	case *v2.BufstreamInstance:
		m := x.Spec.Managed
		return m != nil && x.Spec.Key == v2.DefaultInstanceName && matches(&x.Spec.InstanceInputs, m.Name, m.Namespace)
	}
	return false
}

func registrationTargets(obj client.Object) serviceInventory {
	switch x := obj.(type) {
	case *v2.MySQLInstance:
		return mysqlInventory(x)
	case *v2.RedisInstance:
		return redisInventory(x)
	case *v2.ObjectStoreInstance:
		return objectStoreInventory(x)
	case *v2.ClickHouseInstance:
		return clickHouseInventory(x)
	case *v2.BufstreamInstance:
		return bufstreamInventory(x)
	default:
		panic(fmt.Sprintf("unsupported instance %T", obj))
	}
}

// Establish a GC edge only once the API server actually enforces the DELETE guard.
func activateInstance(ctx context.Context, c client.Client, w *v2.WeightsAndBiases, i Instance) error {
	if !slices.Contains(w.Finalizers, CleanupFinalizer) || i.GetUID() == "" || summaryFor(w, i.id()).Ref.UID != i.GetUID() {
		return fmt.Errorf("missing registration or W&B finalizer for %s", i.id())
	}
	err := c.Delete(ctx, i.Object, client.DryRunAll)
	if !apierrors.IsForbidden(err) || !strings.Contains(err.Error(), InstanceAdmissionDenied) {
		return fmt.Errorf("cannot confirm %s DELETE protection for %s (dry run returned %v)", i.Kind, i.GetName(), err)
	}
	if i.GetNamespace() == w.Namespace {
		if err := controllerutil.SetControllerReference(w, i.Object, c.Scheme()); err != nil {
			return err
		}
		if id := i.GetAnnotations()[trackingID]; id != "" && id == w.Annotations[trackingID] {
			trackInstance(i.Object, nil)
		}
	}
	i.Inputs.BoundUID = i.GetUID()
	i.Inputs.Phase = v2.InstanceActive
	return nil
}

func bindInstance(ctx context.Context, c client.Client, w *v2.WeightsAndBiases, i Instance) error {
	if err := activateInstance(ctx, c, w, i); err != nil {
		return err
	}
	if i.State.Adopted {
		return nil
	}
	// Probe exact addresses once. Only the explicit adoption phase can transfer ownership.
	for _, t := range registrationTargets(i.Object).targets {
		if t.parent != "" {
			continue
		}
		key := client.ObjectKey{Namespace: i.GetNamespace(), Name: t.obj.GetName()}
		err := c.Get(ctx, key, t.obj)
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return err
		}
		if legacyInstallationOwner(t.obj, w) {
			err := c.Delete(ctx, w, client.DryRunAll)
			if !apierrors.IsForbidden(err) || !strings.Contains(err.Error(), InstallationAdmissionDenied) {
				return fmt.Errorf("cannot confirm W&B DELETE protection for beta %s (dry run returned %v)", i.id(), err)
			}
			i.Inputs.Phase = v2.InstanceAdoptBeta
			return nil
		}
		if !soleOwner(t.obj, i.GetUID()) {
			return fmt.Errorf("cannot verify existing %s resource %s", i.Kind, key)
		}
	}
	return nil
}

// Retired keys and replacement installations have no previous W&B spec to compare.
func checkImmutableSettings(live, want Instance) error {
	name, create := instanceAccount(live)
	nextName, nextCreate := instanceAccount(want)
	if name != nextName || create != nextCreate {
		return fmt.Errorf("cannot change serviceAccountName or create for %s", live.id())
	}
	if ch, ok := live.Object.(*v2.ClickHouseInstance); ok && live.managed && want.managed {
		if altinity.ObjectStoragePrefix(ch.Spec.Managed) != altinity.ObjectStoragePrefix(want.Object.(*v2.ClickHouseInstance).Spec.Managed) {
			return fmt.Errorf("cannot change the object storage prefix for %s", live.id())
		}
	}
	return nil
}

func configureInstance(ctx context.Context, c client.Client, w *v2.WeightsAndBiases, i, want Instance) error {
	if err := checkImmutableSettings(i, want); err != nil {
		return err
	}
	if i.Inputs.ObjectStoreKey != want.Inputs.ObjectStoreKey || i.Inputs.ObjectStoreUID != want.Inputs.ObjectStoreUID ||
		i.Inputs.ObjectStoreName != want.Inputs.ObjectStoreName || i.Inputs.ObjectStoreNamespace != want.Inputs.ObjectStoreNamespace {
		return fmt.Errorf("cannot change the object store bound to %s", i.id())
	}
	before := i.DeepCopyObject()
	if i.Inputs.BoundUID == "" {
		if err := bindInstance(ctx, c, w, i); err != nil {
			return err
		}
	}
	if i.GetNamespace() != w.Namespace {
		trackInstance(i.Object, w)
	}
	if i.Inputs.Phase == v2.InstanceAdoptBeta && i.State.Adopted {
		i.Inputs.Phase = v2.InstanceActive
	}
	if want.Inputs.Configured {
		want.Inputs.BoundUID = i.GetUID()
		want.Inputs.Phase = i.Inputs.Phase
		if want.Inputs.Phase == v2.InstanceRetired {
			want.Inputs.Phase = v2.InstanceActive
		}
		if !want.managed {
			if err := configureExternal(ctx, c, w, i, want); err != nil {
				return err
			}
		}
		syncInstanceSpec(i.Object, want.Object)
	}
	if !validInstanceBinding(i.Object) {
		return fmt.Errorf("invalid instance binding for %s", i.id())
	}
	if !equality.Semantic.DeepEqual(before, i.Object) {
		if err := c.Update(ctx, i.Object); err != nil {
			return err
		}
	}
	return nil
}

func retireInstance(ctx context.Context, c client.Client, w *v2.WeightsAndBiases, id string, ref v2.InstanceReference) error {
	kind, _, _ := strings.Cut(id, "/")
	obj := NewInstance(kind)
	if err := c.Get(ctx, client.ObjectKey{Namespace: ref.Namespace, Name: ref.Name}, obj); err != nil {
		return err
	}
	i := InstanceFor(obj)
	if !i.Matches(w, id) || ref.UID == "" || i.State.Released != "" || !i.GetDeletionTimestamp().IsZero() {
		return fmt.Errorf("invalid retired registration %s", id)
	}
	if i.Inputs.BoundUID == "" {
		if err := bindInstance(ctx, c, w, i); err != nil {
			return err
		}
		if i.Inputs.Phase == v2.InstanceAdoptBeta {
			if err := c.Update(ctx, obj); err != nil {
				return err
			}
		}
	}
	if !validInstanceBinding(obj) {
		return fmt.Errorf("invalid retired binding for %s", id)
	}
	if i.Inputs.Phase == v2.InstanceRetired {
		return nil
	}
	if i.Inputs.Phase == v2.InstanceAdoptBeta && !i.State.Adopted {
		return fmt.Errorf("waiting for beta transfer before retiring %s", id)
	}
	i.Inputs.Phase = v2.InstanceRetired
	return c.Update(ctx, obj)
}

func requestInstanceRelease(ctx context.Context, c client.Client, i Instance, action v2.OnDeletePolicy) error {
	var phase string
	switch action {
	case v2.DetachOnDelete:
		phase = v2.InstanceDetach
	case v2.PurgeOnDelete:
		phase = v2.InstancePurge
	default:
		return fmt.Errorf("invalid release request for %s", i.id())
	}
	if i.Inputs.Phase == phase {
		return nil
	}
	if i.Inputs.Phase == v2.InstanceDetach || i.Inputs.Phase == v2.InstancePurge || i.Inputs.Phase == v2.InstanceAdoptBeta && !i.State.Adopted {
		return fmt.Errorf("conflicting release request for %s", i.id())
	}
	i.Inputs.Phase = phase
	if !validInstanceBinding(i.Object) {
		return fmt.Errorf("unverified release for %s", i.id())
	}
	return c.Update(ctx, i.Object)
}

// A removed beta key may still have a provider root directly owned by W&B.
// Reject the parent DELETE before foreground GC can reach it.
func checkLegacyRoots(ctx context.Context, reader client.Reader, w *v2.WeightsAndBiases) error {
	for _, list := range []client.ObjectList{&mocoapi.MySQLClusterList{}, &redis.RedisList{}, &replication.RedisReplicationList{}, &sentinel.RedisSentinelList{}, &chi.ClickHouseInstallationList{}, &chk.ClickHouseKeeperInstallationList{}, &seaweed.SeaweedList{}, &v2.ApplicationList{}} {
		opts := []client.ListOption{client.InNamespace(w.Namespace)}
		if _, ok := list.(*v2.ApplicationList); ok {
			opts = append(opts, client.MatchingLabels{common.WandbComponentLabel: bufstream.KafkaModuleName})
		}
		if err := reader.List(ctx, list, opts...); err != nil {
			if meta.IsNoMatchError(err) || runtime.IsNotRegisteredError(err) {
				continue
			}
			return err
		}
		if err := meta.EachListItem(list, func(obj runtime.Object) error {
			target := obj.(client.Object)
			for _, ref := range target.GetOwnerReferences() {
				if ref.UID == w.UID {
					return fmt.Errorf("%T %s still belongs to W&B, restore its key to complete adoption", target, target.GetName())
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}
