package reconciler

import (
	"context"
	"fmt"
	"maps"
	"time"

	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	externalredis "github.com/wandb/operator/internal/controller/infra/external/redis"
	"github.com/wandb/operator/internal/controller/infra/managed/redis/opstree"
	redis "github.com/wandb/operator/pkg/vendored/redis-operator/redis/v1beta2"
	replication "github.com/wandb/operator/pkg/vendored/redis-operator/redisreplication/v1beta2"
	sentinel "github.com/wandb/operator/pkg/vendored/redis-operator/redissentinel/v1beta2"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	redisStandalone = "Standalone"
	redisSentinel   = "Sentinel"
	redisExternal   = "External"
)

type redisService struct {
	client.Client
	instance *v2.RedisInstance
	live     map[string]client.Object
}

func ReconcileRedis(ctx context.Context, c client.Client, i *v2.RedisInstance, storage client.Reader, recorder record.EventRecorder) (time.Duration, error) {
	if !i.DeletionTimestamp.IsZero() || i.Status.Released != "" || i.Spec.Phase == "" || i.Spec.Phase == v2.InstanceRetired {
		return 0, nil
	}
	if !validInstanceBinding(i) {
		return 0, fmt.Errorf("invalid Redis binding for %s", client.ObjectKeyFromObject(i))
	}
	state := &i.Status.InstanceStatus
	before := state.DeepCopy()
	topology := i.Status.Topology
	if state.Resources == nil {
		state.Resources = map[string]types.UID{}
	}
	s := redisService{Client: c, instance: i, live: map[string]client.Object{}}
	var delay time.Duration
	var err error
	switch i.Spec.Phase {
	case v2.InstanceAdoptBeta:
		if !state.Adopted {
			err = s.adopt(ctx)
		}
	case v2.InstanceDetach:
		err = detachInstance(ctx, c, i, state)
	case v2.InstancePurge:
		delay, err = s.purge(ctx)
	case v2.InstanceActive:
		if i.Spec.Configured {
			delay, err = s.sync(ctx, storage, recorder)
		}
	default:
		return 0, fmt.Errorf("unknown Redis phase %q", i.Spec.Phase)
	}
	// Topology is outside InstanceStatus and must be persisted in the same update.
	if i.Status.Topology != topology {
		before = nil
	}
	return finishInstance(ctx, c, i, state, before, delay, err)
}

func redisConnectionName(i *v2.RedisInstance) string {
	if i.Spec.Managed == nil {
		return externalredis.ConnectionSecretNameFor(i.Spec.Key)
	}
	return opstree.CreateNsNameBuilder(client.ObjectKeyFromObject(i)).ConnectionName()
}

func redisInventory(i *v2.RedisInstance) serviceInventory {
	var inv serviceInventory
	if i.Spec.Managed != nil {
		n := opstree.CreateNsNameBuilder(client.ObjectKeyFromObject(i))
		inv.root(&sentinel.RedisSentinel{}, n.SentinelName())
		inv.root(&replication.RedisReplication{}, n.ReplicationName())
		inv.root(&redis.Redis{}, n.StandaloneName())
		inv.addInfraAccount(i.Spec.Managed.ServiceAccount, i.Name)
	}
	inv.add(&corev1.Secret{}, redisConnectionName(i))
	if i.Spec.Managed == nil {
		inv.add(&corev1.Secret{}, inputSecretName(i))
	}
	return inv
}

func (s *redisService) sync(ctx context.Context, storage client.Reader, recorder record.EventRecorder) (time.Duration, error) {
	i := s.instance
	i.Status.ConnectionSecretRef = nil
	resources := &serviceClient{Client: s.Client, owner: i, state: &i.Status.InstanceStatus}
	if err := resources.allow(redisInventory(i)); err != nil {
		return 0, err
	}
	if i.Spec.Managed == nil {
		i.Status.Topology = redisExternal
		cond := externalredis.WriteState(ctx, resources, i)
		if !meta.IsStatusConditionFalse(cond, common.ReconciledType) {
			i.Status.ConnectionSecretRef = &corev1.LocalObjectReference{Name: redisConnectionName(i)}
		}
		externalStatus(&i.Status.InstanceStatus, i.Generation, cond, i.Status.ConnectionSecretRef != nil)
		if !i.Status.Ready {
			return 5 * time.Second, nil
		}
		return time.Minute, nil
	}
	if len(i.Spec.Images) == 0 {
		return 0, fmt.Errorf("missing resolved Redis images for %s", i.Name)
	}
	// Adoption is the only path that may select standalone. Fresh services always use Sentinel.
	topology := i.Status.Topology
	switch topology {
	case redisStandalone:
		if !i.Status.Adopted || i.Status.Resources["Redis/"+i.Name] == "" {
			return 0, fmt.Errorf("unverified standalone Redis instance %s", i.Name)
		}
	case "":
		if i.Status.Adopted || i.Status.Resources["Redis/"+i.Name] != "" {
			return 0, fmt.Errorf("missing topology for existing Redis instance %s", i.Name)
		}
		topology = redisSentinel
	case redisSentinel:
	default:
		return 0, fmt.Errorf("invalid managed Redis topology %q", topology)
	}
	if err := s.load(ctx, topology, nil); err != nil {
		return 0, err
	}
	if err := s.claims(ctx, topology, storage); err != nil {
		return 0, err
	}
	i.Status.Topology = topology
	if pending, err := s.waitForRedisResize(ctx); err != nil {
		return 0, err
	} else if pending {
		i.Status.Ready = false
		i.Status.State = common.PendingState
		meta.SetStatusCondition(&i.Status.Conditions, metav1.Condition{Type: opstree.RedisReportedReadyType, Status: metav1.ConditionFalse, Reason: "WaitingForReplication", Message: "Waiting for a primary and ready Sentinel pods before resizing Redis", ObservedGeneration: i.Generation})
		return 5 * time.Second, nil
	}
	if err := resources.reconcileInfraAccount(ctx, i.Spec.Managed.ServiceAccount, i.Name); err != nil {
		return 0, err
	}
	data, err := s.provision(ctx)
	if err != nil {
		return 0, err
	}
	name := redisConnectionName(i)
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: i.Namespace, Name: name}, Type: corev1.SecretTypeOpaque, StringData: data}
	if err := ctrl.SetControllerReference(i, secret, s.Scheme()); err != nil {
		return 0, err
	}
	if err := s.apply(ctx, "Secret", secret); err != nil {
		return 0, err
	}
	i.Status.ConnectionSecretRef = &corev1.LocalObjectReference{Name: name}
	conditions, err := opstree.Observe(ctx, s.Client, i)
	if err != nil {
		return 0, err
	}
	conditions = append(conditions, metav1.Condition{Type: opstree.RedisConnectionInfoType, Status: metav1.ConditionTrue, Reason: common.ResourceExistsReason})
	status, events, _ := opstree.ComputeStatus(ctx, true, i.Status.Conditions, conditions, i.Generation)
	recordInstanceEvents(recorder, i, events)
	i.Status.State = status.State
	for _, cond := range conditions {
		cond.ObservedGeneration = i.Generation
		meta.SetStatusCondition(&i.Status.Conditions, cond)
	}
	i.Status.Ready = meta.IsStatusConditionTrue(i.Status.Conditions, opstree.RedisReportedReadyType)
	if !i.Status.Ready {
		return 5 * time.Second, nil
	}
	return time.Minute, resources.retireInfraAccounts(ctx)
}

// Only transfer and purge need all possible roots. Active reconciles read the
// selected topology once and reuse those objects for resize and provisioning.
func (s *redisService) load(ctx context.Context, topology string, legacy *v2.WeightsAndBiases) error {
	i := s.instance
	inventory := redisInventory(i)
	if i.Spec.Phase == v2.InstancePurge {
		inventory.includeRecordedAccounts(&i.Status.InstanceStatus)
	}
	for _, target := range inventory.targets {
		if target.instanceOnly && topology != "" {
			continue
		}
		obj := target.obj
		gvk, err := s.GroupVersionKindFor(obj)
		if err != nil {
			return err
		}
		if target.root && (topology == redisSentinel && gvk.Kind == "Redis" || topology == redisStandalone && gvk.Kind != "Redis") {
			continue
		}
		obj.SetNamespace(i.Namespace)
		if err := s.lookup(ctx, gvk.Kind, obj, legacy); err != nil {
			return err
		}
	}
	return nil
}

func (s *redisService) discover(ctx context.Context, legacy *v2.WeightsAndBiases) error {
	if err := s.load(ctx, "", legacy); err != nil {
		return err
	}
	i := s.instance
	selected := i.Status.Topology
	standalone := s.live["Redis"] != nil
	ha := s.live["RedisReplication"] != nil || s.live["RedisSentinel"] != nil
	switch {
	case i.Spec.Managed == nil:
		selected = redisExternal
	case standalone && ha:
		return fmt.Errorf("both standalone and Sentinel resources exist for %s", i.Name)
	case standalone:
		selected = redisStandalone
	case ha:
		selected = redisSentinel
	case selected == "":
		if s.live["Secret"] != nil {
			return fmt.Errorf("missing Redis provider for existing connection %s", redisConnectionName(i))
		}
		selected = redisSentinel
	}
	if i.Status.Topology != "" && i.Status.Topology != selected {
		return fmt.Errorf("unexpected Redis topology change from %s to %s", i.Status.Topology, selected)
	}
	if selected != redisExternal {
		if err := s.claims(ctx, selected, nil); err != nil {
			return err
		}
	}
	i.Status.Topology = selected
	return nil
}

func (s *redisService) lookup(ctx context.Context, kind string, obj client.Object, legacy *v2.WeightsAndBiases) error {
	key := client.ObjectKeyFromObject(obj)
	i := s.instance
	id := kind + "/" + key.Name
	expected := i.Status.Resources[id]
	err := s.Get(ctx, key, obj)
	if apierrors.IsNotFound(err) {
		if expected != "" && i.Spec.Phase != v2.InstancePurge {
			return fmt.Errorf("recorded %s %s disappeared", kind, key)
		}
		return nil
	}
	if err != nil {
		return err
	}
	if expected != "" && expected != obj.GetUID() {
		return fmt.Errorf("%s %s was replaced", kind, key)
	}
	if obj.GetDeletionTimestamp() != nil && i.Spec.Phase != v2.InstancePurge {
		return fmt.Errorf("%s %s is terminating", kind, key)
	}
	ref := metav1.GetControllerOf(obj)
	owned := soleOwner(obj, i.UID) && ref != nil && ref.Name == i.Name && ref.Kind == "RedisInstance" && ref.APIVersion == v2.GroupVersion.String()
	if !owned && (kind == "ServiceAccount" || legacy == nil || !legacyInstallationOwner(obj, legacy)) {
		return fmt.Errorf("unverified %s %s", kind, key)
	}
	if kind == "Secret" && key.Name == inputSecretName(i) {
		kind = "InputSecret"
	}
	if kind == "ServiceAccount" {
		kind = id
	}
	s.live[kind] = obj
	i.Status.Resources[id] = obj.GetUID()
	return nil
}

func (s *redisService) adopt(ctx context.Context) error {
	i := s.instance
	w, err := instanceParentFor(ctx, s.Client, i, "")
	if err != nil {
		return err
	}
	if err := s.discover(ctx, w); err != nil {
		return err
	}
	for _, obj := range s.live {
		if !legacyInstallationOwner(obj, w) {
			continue
		}
		old := obj.DeepCopyObject().(client.Object)
		// Install both retention settings in the same write as the new owner.
		// The parent may request purge before a manifest can be fetched.
		switch root := obj.(type) {
		case *redis.Redis:
			root.Spec.KubernetesConfig.PersistentVolumeClaimRetentionPolicy = opstree.ClaimRetention()
			if root.Spec.Storage != nil {
				root.Spec.Storage.KeepAfterDelete = true
			}
		case *replication.RedisReplication:
			root.Spec.KubernetesConfig.PersistentVolumeClaimRetentionPolicy = opstree.ClaimRetention()
			if root.Spec.Storage != nil {
				root.Spec.Storage.KeepAfterDelete = true
			}
		}
		obj.SetOwnerReferences(nil)
		if err := ctrl.SetControllerReference(i, obj, s.Scheme()); err != nil {
			return err
		}
		if err := s.Patch(ctx, obj, client.MergeFromWithOptions(old, client.MergeFromWithOptimisticLock{})); err != nil {
			return err
		}
	}
	i.Status.Adopted = true
	i.Status.State = common.PendingState
	return nil
}

func (s *redisService) purge(ctx context.Context) (time.Duration, error) {
	i := s.instance
	if _, err := instanceParentFor(ctx, s.Client, i, v2.PurgeOnDelete); err != nil {
		return 0, err
	}
	before := maps.Clone(i.Status.Resources)
	if err := s.discover(ctx, nil); err != nil {
		return 0, err
	}
	if !maps.Equal(before, i.Status.Resources) {
		return time.Second, nil
	}
	return s.deleteResources(ctx)
}

func (s *redisService) renderInputs() *v2.RedisInstance {
	i := s.instance.DeepCopy()
	i.Spec.Managed.Sentinel.Enabled = i.Status.Topology == redisSentinel
	return i
}

// A rollout during bootstrap can leave replicas pointing at a replaced pod IP
// before Sentinel has a primary to monitor. Wait to change compute until it can fail over.
func (s *redisService) waitForRedisResize(ctx context.Context) (bool, error) {
	repl, ok := s.live["RedisReplication"].(*replication.RedisReplication)
	monitor, monitored := s.live["RedisSentinel"].(*sentinel.RedisSentinel)
	if !ok || !monitored {
		return false, nil
	}
	spec := s.instance.Spec.Managed
	changed := func(live *corev1.ResourceRequirements, desired corev1.ResourceRequirements) bool {
		if live == nil {
			live = &corev1.ResourceRequirements{}
		}
		return !equality.Semantic.DeepEqual(live.Requests, desired.Requests) || !equality.Semantic.DeepEqual(live.Limits, desired.Limits)
	}
	if !changed(repl.Spec.KubernetesConfig.Resources, spec.Config.Resources) &&
		!changed(monitor.Spec.KubernetesConfig.Resources, spec.Sentinel.Config.Resources) {
		return false, nil
	}
	if repl.Status.MasterNode == "" {
		return true, nil
	}
	conditions, err := opstree.Observe(ctx, s.Client, s.instance)
	return !meta.IsStatusConditionTrue(conditions, opstree.RedisReportedReadyType), err
}

func (s *redisService) provision(ctx context.Context) (map[string]string, error) {
	i := s.renderInputs()
	if i.Status.Topology == redisStandalone {
		root, err := opstree.ToRedisStandaloneVendorSpec(ctx, i, s.Scheme())
		if err != nil {
			return nil, err
		}
		if old, ok := s.live["Redis"].(*redis.Redis); ok && old.Spec.Storage != nil {
			root.Spec.Storage.VolumeClaimTemplate = *old.Spec.Storage.VolumeClaimTemplate.DeepCopy()
		}
		if err = s.apply(ctx, "Redis", root); err != nil {
			return nil, err
		}
		return opstree.ConnectionData(root), nil
	}
	repl, err := opstree.ToRedisReplicationVendorSpec(ctx, i, s.Scheme())
	if err != nil {
		return nil, err
	}
	monitor, err := opstree.ToRedisSentinelVendorSpec(ctx, i, s.Scheme())
	if err != nil {
		return nil, err
	}
	// Resizing compute must not replace the claim template or request a volume shrink.
	if old, ok := s.live["RedisReplication"].(*replication.RedisReplication); ok && old.Spec.Storage != nil {
		repl.Spec.Storage.VolumeClaimTemplate = *old.Spec.Storage.VolumeClaimTemplate.DeepCopy()
	}
	if err = s.apply(ctx, "RedisReplication", repl); err != nil {
		return nil, err
	}
	if err = s.apply(ctx, "RedisSentinel", monitor); err != nil {
		return nil, err
	}
	return opstree.ConnectionData(monitor), nil
}

func (s *redisService) apply(ctx context.Context, kind string, desired client.Object) error {
	actual := s.live[kind]
	if actual == nil {
		if err := s.Create(ctx, desired); err != nil {
			return err
		}
		s.instance.Status.Resources[kind+"/"+desired.GetName()] = desired.GetUID()
		return nil
	}
	_, err := common.CrudResource(ctx, s.Client, desired, actual)
	return err
}
