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
	"github.com/wandb/operator/pkg/wandb/manifest"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const InstallationAdmissionDenied = "instance-retention: installation deletion blocked"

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
	case *v2.RedisInstance:
		return Instance{Object: obj, Kind: "RedisInstance", Inputs: &obj.Spec.InstanceInputs, State: &obj.Status.InstanceStatus, managed: obj.Spec.Managed != nil}
	case *v2.MySQLInstance:
		return Instance{Object: obj, Kind: "MySQLInstance", Inputs: &obj.Spec.InstanceInputs, State: &obj.Status, managed: obj.Spec.Managed != nil}
	case *v2.ObjectStoreInstance:
		return Instance{Object: obj, Kind: "ObjectStoreInstance", Inputs: &obj.Spec.InstanceInputs, State: &obj.Status.InstanceStatus, managed: obj.Spec.Managed != nil}
	case *v2.ClickHouseInstance:
		return Instance{Object: obj, Kind: "ClickHouseInstance", Inputs: &obj.Spec.InstanceInputs, State: &obj.Status, managed: obj.Spec.Managed != nil}
	case *v2.BufstreamInstance:
		return Instance{Object: obj, Kind: "BufstreamInstance", Inputs: &obj.Spec.InstanceInputs, State: &obj.Status, managed: obj.Spec.Managed != nil}
	default:
		panic(fmt.Sprintf("unsupported service instance %T", o))
	}
}

func NewInstance(kind string) client.Object {
	switch kind {
	case "RedisInstance":
		return &v2.RedisInstance{}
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
	ref := summaryFor(w, id).Ref
	ownersOK := len(i.GetOwnerReferences()) == 0
	if i.Inputs.BoundUID != "" {
		ownersOK = i.Inputs.BoundUID == i.GetUID() && instanceOwnerMatches(i.Object, i.Inputs, !w.DeletionTimestamp.IsZero())
	}
	return i.id() == id && i.Inputs.InstallationUID == w.UID && i.Inputs.Installation == w.Name && i.Inputs.InstallationNamespace == w.Namespace &&
		ref.Name == i.GetName() && ref.Namespace == i.GetNamespace() && ownersOK &&
		((ref.UID != "" && ref.UID == i.GetUID()) || (ref.UID == "" && ref.CreationID != "" && ref.CreationID == i.GetAnnotations()[creationID]))
}

func instancePlan(w *v2.WeightsAndBiases, m *manifest.Manifest) map[string]Instance {
	plan := map[string]Instance{}
	configured := m != nil
	if m == nil {
		m = &manifest.Manifest{}
	}
	add := func(i Instance, ok bool) {
		if ok {
			i.Inputs.Configured = configured
			plan[i.id()] = i
		}
	}
	for key := range w.Spec.Redis {
		add(planRedis(w, key, m))
	}
	for key := range w.Spec.MySQL {
		add(planMySQL(w, key, m))
	}
	for key := range w.Spec.ObjectStore {
		add(planObjectStore(w, key, m))
	}
	for key := range w.Spec.ClickHouse {
		add(planClickHouse(w, key, m))
	}
	add(planBufstream(w, v2.DefaultInstanceName, m))
	return plan
}

func plannedInstance(w *v2.WeightsAndBiases, i Instance, key, name, namespace string, infra v2.ManagedInfraSpec, dependency string) Instance {
	i.SetName(name)
	i.SetNamespace(namespace)
	*i.Inputs = v2.InstanceInputs{Installation: w.Name, InstallationNamespace: w.Namespace, InstallationUID: w.UID, Key: key}
	if i.managed && dependency != "" {
		if _, ok := w.Spec.ObjectStore[dependency]; !ok {
			dependency = v2.DefaultInstanceName
		}
		i.Inputs.ObjectStoreKey = dependency
		setStoreBinding(i.Inputs, w.Status.ObjectStoreStatus[dependency].Ref)
	}
	i.policy = instancePolicy(w, infra)
	return i
}

func instancePolicy(w *v2.WeightsAndBiases, infra v2.ManagedInfraSpec) v2.OnDeletePolicy {
	if w.GetRetentionPolicy(infra).OnDelete == v2.PurgeOnDelete {
		return v2.PurgeOnDelete
	}
	return v2.DetachOnDelete
}

func syncInstanceSpec(live, want client.Object) {
	switch obj := live.(type) {
	case *v2.MySQLInstance:
		obj.Spec = want.(*v2.MySQLInstance).Spec
	case *v2.RedisInstance:
		obj.Spec = want.(*v2.RedisInstance).Spec
	case *v2.ObjectStoreInstance:
		obj.Spec = want.(*v2.ObjectStoreInstance).Spec
	case *v2.ClickHouseInstance:
		obj.Spec = want.(*v2.ClickHouseInstance).Spec
	case *v2.BufstreamInstance:
		obj.Spec = want.(*v2.BufstreamInstance).Spec
	}
}

func connectionSecretRef(url v2.ValueOrSecret) *corev1.LocalObjectReference {
	if ref := url.SecretKeyRef(); ref != nil && ref.Name != "" {
		return &ref.LocalObjectReference
	}
	return nil
}

// Refresh only the projection. Registration and release checkpoints must
// survive every health change, including a pending generation.
func projectInstance(ctx context.Context, c client.Client, w *v2.WeightsAndBiases, i Instance) error {
	s := summaryFor(w, i.id())
	s.Ready = false
	s.State = common.PendingState
	s.ConnectionSecretRef = nil
	active := i.Inputs.Phase == v2.InstanceActive && i.Inputs.Configured && i.Inputs.BoundUID == i.GetUID()
	current := active && i.State.ObservedGeneration == i.GetGeneration()
	if store, ok := i.Object.(*v2.ObjectStoreInstance); ok && current && i.State.Ready {
		var err error
		current, err = observedStoreSpec(ctx, c, store)
		if err != nil {
			return err
		}
	}
	if current {
		s.State = i.State.State
		if ref := i.State.ConnectionSecretRef; ref != nil && ref.Name != "" {
			s.ConnectionSecretRef = ref.DeepCopy()
			s.Ready = i.State.Ready
		}
	}
	if s.Ready && i.GetNamespace() != w.Namespace {
		if err := projectConnection(ctx, c, w, i); err != nil {
			return err
		}
	}
	setSummary(w, i.id(), s)
	return nil
}

// Register stores before consumers so even a partially configured installation
// records the store UID its consumers depend on.
func registrationOrder(plan map[string]Instance) []string {
	keys := slices.Sorted(maps.Keys(plan))
	slices.SortStableFunc(keys, func(a, b string) int {
		return strings.Compare(plan[a].Inputs.ObjectStoreKey, plan[b].Inputs.ObjectStoreKey)
	})
	return keys
}

// Reserve names before creating service instances. A restart between creation
// and recording the UID can resume only with the original creation token.
func reconcileInstances(ctx context.Context, c client.Client, w *v2.WeightsAndBiases, m *manifest.Manifest) error {
	plan := instancePlan(w, m)
	if err := CheckSupportBundleAccount(w); err != nil {
		return err
	}
	if _, requested := w.Annotations[AdoptFromUID]; requested && needsReattachment(w) {
		if err := reattachInstances(ctx, c, w, plan); err != nil {
			return err
		}
	}
	before := w.Status.DeepCopy()
	// Keep retired identities for cleanup without serving stale connection data.
	for id, summary := range registeredInstances(w) {
		if _, active := plan[id]; !active {
			if summary.State != v2.InstanceRetired {
				if err := retireInstance(ctx, c, w, id, summary.Ref); err != nil {
					return err
				}
			}
			summary.Ready = false
			summary.State = v2.InstanceRetired
			summary.ConnectionSecretRef = nil
			setSummary(w, id, summary)
		}
	}
	keys := registrationOrder(plan)
	for _, id := range keys {
		want := plan[id]
		summary := summaryFor(w, id)
		if summary.Ref == (v2.InstanceReference{}) {
			// Beta health summaries have no verified identity.
			summary = v2.InstanceSummary{Ref: v2.InstanceReference{Name: want.GetName(), Namespace: want.GetNamespace(), CreationID: uuid.NewString()}, State: common.PendingState}
		}
		if summary.Ref.Name != want.GetName() || summary.Ref.Namespace != want.GetNamespace() {
			return fmt.Errorf("cannot move existing %s", id)
		}
		summary.OnDelete = want.policy
		setSummary(w, id, summary)
	}
	if err := updateWandbStatusIfChanged(ctx, c, w, *before); err != nil {
		return err
	}
	before = w.Status.DeepCopy()
	for _, id := range keys {
		summary := summaryFor(w, id)
		if m == nil && summary.Ref.UID != "" && summary.Ref.CreationID == "" {
			continue
		}
		want := plan[id]
		if dep := want.Inputs.ObjectStoreKey; dep != "" {
			setStoreBinding(want.Inputs, w.Status.ObjectStoreStatus[dep].Ref)
		}
		live := NewInstance(want.Kind)
		err := c.Get(ctx, client.ObjectKeyFromObject(want.Object), live)
		if apierrors.IsNotFound(err) && summary.Ref.UID == "" {
			live = want.DeepCopyObject().(client.Object)
			live.SetAnnotations(map[string]string{creationID: summary.Ref.CreationID})
			if want.GetNamespace() != w.Namespace {
				trackInstance(live, w)
			}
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
		summary.Ref.UID = live.GetUID()
		// Keep the reservation until activation so retries still run without a manifest.
		if i.Inputs.BoundUID == "" {
			setSummary(w, id, summary)
			if err = updateWandbStatusIfChanged(ctx, c, w, *before); err != nil {
				return err
			}
			before = w.Status.DeepCopy()
		}
		if err = configureInstance(ctx, c, w, i, want); err != nil {
			return err
		}
		summary.Ref.CreationID = ""
		setSummary(w, id, summary)
		if m != nil {
			if err = projectInstance(ctx, c, w, InstanceFor(live)); err != nil {
				return err
			}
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
	for id, summary := range registeredInstances(w) {
		kind, _, _ := strings.Cut(id, "/")
		obj := NewInstance(kind)
		if obj == nil {
			return false, fmt.Errorf("unknown kind for %s", id)
		}
		err := c.Get(ctx, client.ObjectKey{Namespace: summary.Ref.Namespace, Name: summary.Ref.Name}, obj)
		if apierrors.IsNotFound(err) && summary.Purged {
			continue
		}
		if err != nil {
			return false, err
		}
		i := InstanceFor(obj)
		if !i.Matches(w, id) || summary.Ref.UID == "" {
			return false, fmt.Errorf("identity of %s changed during cleanup", id)
		}
		if !summary.Purged {
			for _, key := range []string{i.Inputs.ObjectStoreKey, i.Inputs.PreviousObjectStoreKey} {
				if key != "" {
					blocked["ObjectStoreInstance/"+key] = true
				}
			}
		}
		live[id] = i
	}
	done := true
	for id, i := range live {
		summary := summaryFor(w, id)
		if summary.Purged {
			if i.State.Released != v2.PurgeOnDelete {
				return false, fmt.Errorf("missing purge confirmation for %s", id)
			}
			if err := deleteInstanceObject(ctx, c, i.Object); err != nil {
				return false, err
			}
			done = false
			continue
		}
		if summary.Release == "" {
			summary.Release = summary.OnDelete
			if current, ok := plan[id]; ok {
				summary.Release = current.policy
			}
			if blocked[id] && summary.Release == v2.PurgeOnDelete {
				done = false
				continue
			}
			setSummary(w, id, summary)
			done = false
		} else if summary.Release == v2.DetachOnDelete && i.State.Released == summary.Release && len(i.GetOwnerReferences()) != 0 {
			return false, fmt.Errorf("instance %s still attached after detach", id)
		} else if summary.Release != i.State.Released {
			done = false
		} else if summary.Release == v2.PurgeOnDelete {
			summary.Purged = true
			setSummary(w, id, summary)
			done = false
		}
	}
	if err := updateWandbStatusIfChanged(ctx, c, w, *before); err != nil {
		return false, err
	}
	for id, i := range live {
		if action := summaryFor(w, id).Release; action != "" && i.State.Released == "" {
			if err := requestInstanceRelease(ctx, c, i, action); err != nil {
				return false, err
			}
		}
	}
	return done, nil
}

// CheckInstanceDeletion rejects a partial beta migration before Kubernetes can
// start foreground garbage collection. Use the live instance, including retired keys.
func CheckInstanceDeletion(ctx context.Context, reader client.Reader, w *v2.WeightsAndBiases) error {
	if needsV1Handoff(w) {
		return fmt.Errorf("waiting for the v1 operator ownership handoff")
	}
	if Reattaching(w) {
		return fmt.Errorf("waiting for instance reattachment")
	}
	plan := instancePlan(w, nil)
	registered := registeredInstances(w)
	if len(registered) > 0 && !slices.Contains(w.Finalizers, CleanupFinalizer) {
		return fmt.Errorf("waiting for the W&B cleanup finalizer")
	}
	for id := range plan {
		if summaryFor(w, id).Ref.UID == "" {
			return fmt.Errorf("waiting for %s registration", id)
		}
	}
	for id, summary := range registered {
		kind, _, _ := strings.Cut(id, "/")
		obj := NewInstance(kind)
		if obj == nil || summary.Ref.UID == "" {
			return fmt.Errorf("invalid instance reference for %s", id)
		}
		if err := reader.Get(ctx, client.ObjectKey{Namespace: summary.Ref.Namespace, Name: summary.Ref.Name}, obj); err != nil {
			return err
		}
		i := InstanceFor(obj)
		phase := i.Inputs.Phase
		complete := validInstanceBinding(obj) && (phase == v2.InstanceActive || phase == v2.InstanceRetired || (phase == v2.InstanceAdoptBeta && i.State.Adopted))
		if !i.Matches(w, id) || !complete || i.State.Released != "" || !i.GetDeletionTimestamp().IsZero() {
			return fmt.Errorf("waiting for %s ownership transfer", id)
		}
		policy := summary.OnDelete
		if want, ok := plan[id]; ok {
			if want.managed != i.managed || client.ObjectKeyFromObject(want.Object) != client.ObjectKeyFromObject(obj) {
				return fmt.Errorf("configuration changed for %s", id)
			}
			policy = want.policy
		}
		if policy != v2.DetachOnDelete && policy != v2.PurgeOnDelete {
			return fmt.Errorf("invalid deletion policy for %s", id)
		}
		for _, key := range []string{i.Inputs.ObjectStoreKey, i.Inputs.PreviousObjectStoreKey} {
			if key == "" {
				continue
			}
			storeID := "ObjectStoreInstance/" + key
			store := summaryFor(w, storeID)
			onDelete := store.OnDelete
			if want, ok := plan[storeID]; ok {
				onDelete = want.policy
			}
			if store.Ref.UID == "" || (key == i.Inputs.ObjectStoreKey && (store.Ref.UID != i.Inputs.ObjectStoreUID || store.Ref.Name != i.Inputs.ObjectStoreName || store.Ref.Namespace != i.Inputs.ObjectStoreNamespace)) {
				return fmt.Errorf("waiting for %s dependency on %s", id, storeID)
			}
			if policy != v2.PurgeOnDelete && onDelete == v2.PurgeOnDelete {
				return fmt.Errorf("cannot purge %s while detaching %s", storeID, id)
			}
		}
	}
	return checkLegacyRoots(ctx, reader, w)
}
