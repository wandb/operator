package reconciler

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity"
	"github.com/wandb/operator/internal/controller/infra/managed/mysql/moco"
	"github.com/wandb/operator/internal/controller/infra/managed/objectstore/seaweedfs"
	"github.com/wandb/operator/pkg/wandb/manifest"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const creationID = "apps.wandb.com/instance-creation-id"

// Instance exposes only the lifecycle fields shared by the typed service controllers.
type Instance struct {
	client.Object
	Kind    string
	Inputs  *v2.InstanceInputs
	State   *v2.InstanceStatus
	managed bool
	policy  v2.OnDeletePolicy
}

func InstanceFor(o client.Object) Instance {
	switch obj := o.(type) {
	case *v2.MySQLInstance:
		return Instance{Object: obj, Kind: "MySQLInstance", Inputs: &obj.Spec.InstanceInputs, State: &obj.Status.InstanceStatus, managed: obj.Spec.Managed != nil}
	case *v2.ObjectStoreInstance:
		return Instance{Object: obj, Kind: "ObjectStoreInstance", Inputs: &obj.Spec.InstanceInputs, State: &obj.Status.InstanceStatus, managed: obj.Spec.Managed != nil}
	case *v2.ClickHouseInstance:
		return Instance{Object: obj, Kind: "ClickHouseInstance", Inputs: &obj.Spec.InstanceInputs, State: &obj.Status.InstanceStatus, managed: obj.Spec.Managed != nil}
	case *v2.BufstreamInstance:
		return Instance{Object: obj, Kind: "BufstreamInstance", Inputs: &obj.Spec.InstanceInputs, State: &obj.Status.InstanceStatus, managed: obj.Spec.Managed != nil}
	default:
		panic(fmt.Sprintf("unsupported service instance %T", o))
	}
}

func NewInstance(kind string) client.Object {
	switch kind {
	case "MySQLInstance":
		return &v2.MySQLInstance{}
	case "ObjectStoreInstance":
		return &v2.ObjectStoreInstance{}
	case "ClickHouseInstance":
		return &v2.ClickHouseInstance{}
	case "BufstreamInstance":
		return &v2.BufstreamInstance{}
	default:
		return nil
	}
}

func (i Instance) id() string { return i.Kind + "/" + i.Inputs.Key }

func (i Instance) Matches(w *v2.WeightsAndBiases, id string) bool {
	ref := w.Status.InfraInstances[id]
	return i.id() == id && i.Inputs.InstallationUID == w.UID && i.Inputs.Installation == w.Name && i.Inputs.InstallationNamespace == w.Namespace &&
		ref.Name == i.GetName() && ref.Namespace == i.GetNamespace() && len(i.GetOwnerReferences()) == 0 &&
		((ref.UID != "" && ref.UID == i.GetUID()) || (ref.UID == "" && ref.CreationID != "" && ref.CreationID == i.GetAnnotations()[creationID]))
}

func instancePlan(w *v2.WeightsAndBiases, m *manifest.Manifest) map[string]Instance {
	plan := map[string]Instance{}
	configured := m != nil
	if m == nil {
		m = &manifest.Manifest{}
	}
	add := func(obj client.Object, key, name, namespace string, infra v2.ManagedInfraSpec, images map[string]manifest.ImageRef, dependency string) {
		i := InstanceFor(obj)
		i.SetName(name)
		i.SetNamespace(namespace)
		*i.Inputs = v2.InstanceInputs{Installation: w.Name, InstallationNamespace: w.Namespace, InstallationUID: w.UID, Key: key, Configured: configured}
		if i.managed {
			if dependency != "" {
				if _, ok := w.Spec.ObjectStore[dependency]; !ok {
					dependency = v2.DefaultInstanceName
				}
				i.Inputs.ObjectStoreKey = dependency
				i.Inputs.ObjectStoreUID = w.Status.InfraInstances["ObjectStoreInstance/"+dependency].UID
			}
			if len(images) > 0 {
				i.Inputs.Images = map[string]string{}
				for k, image := range images {
					i.Inputs.Images[k] = image.GetImage("")
				}
			}
		} else {
			i.Inputs.ExternalGeneration = w.Generation
		}
		i.policy = w.GetRetentionPolicy(infra).OnDelete
		if i.policy != v2.PurgeOnDelete {
			i.policy = v2.DetachOnDelete
		}
		plan[i.id()] = i
	}
	for key, sp := range w.Spec.MySQL {
		managed := sp.ManagedMysql
		name, ns, infra := moco.DefaultSpecName(w.Name, key), w.Namespace, v2.ManagedInfraSpec{}
		if managed != nil {
			name, ns, infra = managed.Name, managed.Namespace, managed.ManagedInfraSpec
		}
		cfg, _ := infraSizingConfig(m.Mysql, key)
		add(&v2.MySQLInstance{Spec: v2.MySQLInstanceSpec{Managed: managed.DeepCopy()}}, key, name, ns, infra, cfg.Images, "")
	}
	for key, sp := range w.Spec.ObjectStore {
		managed := sp.ManagedObjectStore
		name, ns, infra := seaweedfs.DefaultSpecName(w.Name, key), w.Namespace, v2.ManagedInfraSpec{}
		if managed != nil {
			name, ns, infra = managed.Name, managed.Namespace, managed.ManagedInfraSpec
		}
		cfg, _ := infraSizingConfig(m.Bucket, key)
		add(&v2.ObjectStoreInstance{Spec: v2.ObjectStoreInstanceSpec{Managed: managed.DeepCopy()}}, key, name, ns, infra, cfg.Images, "")
	}
	for key, sp := range w.Spec.ClickHouse {
		managed := sp.ManagedClickHouse
		name, ns, infra := altinity.DefaultSpecName(w.Name, key), w.Namespace, v2.ManagedInfraSpec{}
		if managed != nil {
			name, ns, infra = managed.Name, managed.Namespace, managed.ManagedInfraSpec
		}
		cfg, _ := infraSizingConfig(m.Clickhouse, key)
		keeper, _ := infraSizingConfig(m.ClickhouseKeeper, key)
		images := map[string]manifest.ImageRef{"server": cfg.Images["server"], "keeper": keeper.Images["keeper"]}
		add(&v2.ClickHouseInstance{Spec: v2.ClickHouseInstanceSpec{Managed: managed.DeepCopy()}}, key, name, ns, infra, images, clickHouseObjectStoreInstance)
	}
	if k := w.Spec.Kafka.ManagedKafka; k != nil {
		add(&v2.BufstreamInstance{Spec: v2.BufstreamInstanceSpec{Managed: k.DeepCopy()}}, v2.DefaultInstanceName, k.Name, k.Namespace, k.ManagedInfraSpec, m.Kafka.Images, "bufstream")
	}
	return plan
}

func syncInstanceSpec(live, want client.Object) bool {
	switch obj := live.(type) {
	case *v2.MySQLInstance:
		desired := want.(*v2.MySQLInstance)
		if equality.Semantic.DeepEqual(obj.Spec, desired.Spec) {
			return false
		}
		obj.Spec = desired.Spec
	case *v2.ObjectStoreInstance:
		desired := want.(*v2.ObjectStoreInstance)
		if equality.Semantic.DeepEqual(obj.Spec, desired.Spec) {
			return false
		}
		obj.Spec = desired.Spec
	case *v2.ClickHouseInstance:
		desired := want.(*v2.ClickHouseInstance)
		if equality.Semantic.DeepEqual(obj.Spec, desired.Spec) {
			return false
		}
		obj.Spec = desired.Spec
	case *v2.BufstreamInstance:
		desired := want.(*v2.BufstreamInstance)
		if equality.Semantic.DeepEqual(obj.Spec, desired.Spec) {
			return false
		}
		obj.Spec = desired.Spec
	}
	return true
}

func projectInstance(w *v2.WeightsAndBiases, i Instance) {
	key := i.Inputs.Key
	summary := v2.WBInfraStatus{State: common.PendingState}
	if i.State.Adopted && i.State.ObservedGeneration == i.GetGeneration() {
		summary.Ready = i.State.Ready
		summary.State = i.State.State
	}
	switch obj := i.Object.(type) {
	case *v2.MySQLInstance:
		if w.Status.MySQLStatus == nil {
			w.Status.MySQLStatus = map[string]v2.MysqlInfraStatus{}
		}
		w.Status.MySQLStatus[key] = v2.MysqlInfraStatus{WBInfraStatus: summary, Connection: obj.Status.Connection}
	case *v2.ObjectStoreInstance:
		if w.Status.ObjectStoreStatus == nil {
			w.Status.ObjectStoreStatus = map[string]v2.ObjectStoreInfraStatus{}
		}
		w.Status.ObjectStoreStatus[key] = v2.ObjectStoreInfraStatus{WBInfraStatus: summary, Connection: obj.Status.Connection}
	case *v2.ClickHouseInstance:
		if w.Status.ClickHouseStatus == nil {
			w.Status.ClickHouseStatus = map[string]v2.ClickHouseInfraStatus{}
		}
		w.Status.ClickHouseStatus[key] = v2.ClickHouseInfraStatus{WBInfraStatus: summary, Connection: obj.Status.Connection}
	case *v2.BufstreamInstance:
		w.Status.KafkaStatus = v2.KafkaInfraStatus{WBInfraStatus: summary, Connection: obj.Status.Connection}
	}
}

// Reserve names before creating independent objects. A restart between creation
// and recording the UID can resume only with the original creation token.
func reconcileInstances(ctx context.Context, c client.Client, w *v2.WeightsAndBiases, m *manifest.Manifest) error {
	plan := instancePlan(w, m)
	if len(plan) == 0 {
		return nil
	}
	before := w.Status.DeepCopy()
	if w.Status.InfraInstances == nil {
		w.Status.InfraInstances = map[string]v2.InstanceRef{}
	}
	keys := slices.Sorted(maps.Keys(plan))
	for _, id := range keys {
		want := plan[id]
		ref, exists := w.Status.InfraInstances[id]
		if !exists {
			ref = v2.InstanceRef{Name: want.GetName(), Namespace: want.GetNamespace(), CreationID: uuid.NewString()}
		}
		if ref.Name != want.GetName() || ref.Namespace != want.GetNamespace() {
			return fmt.Errorf("cannot move existing %s", id)
		}
		ref.OnDelete = want.policy
		w.Status.InfraInstances[id] = ref
	}
	if err := updateWandbStatusIfChanged(ctx, c, w, *before); err != nil {
		return err
	}
	before = w.Status.DeepCopy()
	// Register stores first so deletion remains safe even if manifest resolution fails.
	slices.SortStableFunc(keys, func(a, b string) int {
		return strings.Compare(plan[a].Inputs.ObjectStoreKey, plan[b].Inputs.ObjectStoreKey)
	})
	for _, id := range keys {
		ref := w.Status.InfraInstances[id]
		if m == nil && ref.UID != "" {
			continue
		}
		want := plan[id]
		if dep := want.Inputs.ObjectStoreKey; dep != "" {
			want.Inputs.ObjectStoreUID = w.Status.InfraInstances["ObjectStoreInstance/"+dep].UID
		}
		live := NewInstance(want.Kind)
		err := c.Get(ctx, client.ObjectKeyFromObject(want.Object), live)
		if apierrors.IsNotFound(err) && ref.UID == "" {
			live = want.DeepCopyObject().(client.Object)
			live.SetAnnotations(map[string]string{creationID: ref.CreationID})
			trackInstance(live, w)
			if err = c.Create(ctx, live); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		i := InstanceFor(live)
		if !i.Matches(w, id) || !i.GetDeletionTimestamp().IsZero() || i.State.Released != "" || i.managed != want.managed {
			return fmt.Errorf("cannot take over or change mode of %s", id)
		}
		old := maps.Clone(live.GetAnnotations())
		trackInstance(live, w)
		if (m != nil && syncInstanceSpec(live, want.Object)) || !maps.Equal(old, live.GetAnnotations()) {
			if err = c.Update(ctx, live); err != nil {
				return err
			}
		}
		ref.UID = live.GetUID()
		ref.CreationID = ""
		w.Status.InfraInstances[id] = ref
		if m != nil {
			projectInstance(w, InstanceFor(live))
		}
	}
	return updateWandbStatusIfChanged(ctx, c, w, *before)
}

func releaseInstances(ctx context.Context, c client.Client, w *v2.WeightsAndBiases) (bool, error) {
	before := w.Status.DeepCopy()
	plan := instancePlan(w, nil)
	live := map[string]Instance{}
	blocked := map[string]bool{}
	// A key may have been removed or the fallback store changed since the
	// instance was provisioned. Follow the binding actually used by each consumer.
	for id, ref := range w.Status.InfraInstances {
		kind, _, _ := strings.Cut(id, "/")
		obj := NewInstance(kind)
		if obj == nil {
			return false, fmt.Errorf("unknown kind for %s", id)
		}
		err := c.Get(ctx, client.ObjectKey{Namespace: ref.Namespace, Name: ref.Name}, obj)
		if apierrors.IsNotFound(err) && ref.Purged {
			continue
		}
		if err != nil {
			return false, err
		}
		i := InstanceFor(obj)
		if !i.Matches(w, id) || ref.UID == "" {
			return false, fmt.Errorf("identity of %s changed during cleanup", id)
		}
		if key := i.Inputs.ObjectStoreKey; key != "" && !ref.Purged {
			blocked["ObjectStoreInstance/"+key] = true
		}
		live[id] = i
	}
	done := true
	for id, i := range live {
		ref := w.Status.InfraInstances[id]
		if ref.Purged {
			if i.State.Released != v2.PurgeOnDelete {
				return false, fmt.Errorf("missing purge confirmation for %s", id)
			}
			if err := deleteInstanceObject(ctx, c, i.Object); err != nil {
				return false, err
			}
			done = false
			continue
		}
		if ref.Release == "" {
			ref.Release = ref.OnDelete
			if current, ok := plan[id]; ok {
				ref.Release = current.policy
			}
			if blocked[id] && ref.Release == v2.PurgeOnDelete {
				done = false
				continue
			}
			w.Status.InfraInstances[id] = ref
			done = false
		} else if ref.Release != i.State.Released {
			done = false
		} else if ref.Release == v2.PurgeOnDelete {
			ref.Purged = true
			w.Status.InfraInstances[id] = ref
			done = false
		}
	}
	return done, updateWandbStatusIfChanged(ctx, c, w, *before)
}

func (i Instance) Connection() any {
	switch obj := i.Object.(type) {
	case *v2.MySQLInstance:
		return obj.Status.Connection
	case *v2.ObjectStoreInstance:
		return obj.Status.Connection
	case *v2.ClickHouseInstance:
		return obj.Status.Connection
	case *v2.BufstreamInstance:
		return obj.Status.Connection
	}
	return nil
}

// CheckInstanceDeletion rejects a partial beta migration before Kubernetes can
// start foreground garbage collection. Use the live instance, including retired keys.
func CheckInstanceDeletion(ctx context.Context, reader client.Reader, w *v2.WeightsAndBiases) error {
	plan := instancePlan(w, nil)
	for id := range plan {
		if w.Status.InfraInstances[id].UID == "" {
			return fmt.Errorf("waiting for %s registration", id)
		}
	}
	for id, ref := range w.Status.InfraInstances {
		kind, _, _ := strings.Cut(id, "/")
		obj := NewInstance(kind)
		if obj == nil || ref.UID == "" {
			return fmt.Errorf("invalid instance reference for %s", id)
		}
		if err := reader.Get(ctx, client.ObjectKey{Namespace: ref.Namespace, Name: ref.Name}, obj); err != nil {
			return err
		}
		i := InstanceFor(obj)
		if !i.Matches(w, id) || !i.State.Adopted || i.State.Released != "" || !i.GetDeletionTimestamp().IsZero() {
			return fmt.Errorf("waiting for %s ownership transfer", id)
		}
		policy := ref.OnDelete
		if want, ok := plan[id]; ok {
			if want.managed != i.managed || client.ObjectKeyFromObject(want.Object) != client.ObjectKeyFromObject(obj) {
				return fmt.Errorf("configuration changed for %s", id)
			}
			policy = want.policy
		}
		if key := i.Inputs.ObjectStoreKey; key != "" {
			storeID := "ObjectStoreInstance/" + key
			store := w.Status.InfraInstances[storeID]
			onDelete := store.OnDelete
			if want, ok := plan[storeID]; ok {
				onDelete = want.policy
			}
			if store.UID == "" || store.UID != i.Inputs.ObjectStoreUID {
				return fmt.Errorf("waiting for %s dependency on %s", id, storeID)
			}
			if policy != v2.PurgeOnDelete && onDelete == v2.PurgeOnDelete {
				return fmt.Errorf("cannot purge %s while detaching %s", storeID, id)
			}
		}
	}
	return nil
}
