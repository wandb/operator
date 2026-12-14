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
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	redisStandalone = "Standalone"
	redisSentinel   = "Sentinel"
	redisExternal   = "External"
	redisOwnerUID   = "weightsandbiases.apps.wandb.com/redis-uid"
)

type redisService struct {
	client.Client
	instance *v2.RedisInstance
	parent   *v2.WeightsAndBiases
	ref      v2.InstanceRef
	live     map[string]client.Object
}

func ReconcileRedis(ctx context.Context, c client.Client, i *v2.RedisInstance) (time.Duration, error) {
	w := &v2.WeightsAndBiases{}
	if err := c.Get(ctx, client.ObjectKey{Namespace: i.Spec.InstallationNamespace, Name: i.Spec.Installation}, w); err != nil {
		return 0, client.IgnoreNotFound(err)
	}
	ref := w.Status.RedisInstances[i.Spec.Key]
	if ref.UID == "" || !matchesRedisRef(w, i.Spec.Key, i) || i.Status.Released != "" || !i.DeletionTimestamp.IsZero() {
		return 0, nil
	}
	if ref.Release != "" && w.DeletionTimestamp.IsZero() {
		return 0, fmt.Errorf("cannot release Redis for a running installation")
	}
	if !w.DeletionTimestamp.IsZero() && ref.Release == "" {
		return 0, nil
	}
	spec, active := w.Spec.Redis[i.Spec.Key]
	if !active && ref.Release == "" {
		return 0, nil
	}
	if active && (redisAddress(w, i.Spec.Key) != client.ObjectKeyFromObject(i) || (spec.ManagedRedis == nil) != (i.Spec.Managed == nil)) {
		return 0, fmt.Errorf("unexpected Redis instance for installation")
	}
	if m := i.Spec.Managed; m != nil && (m.Name != i.Name || m.Namespace != i.Namespace) {
		return 0, fmt.Errorf("configured Redis address does not match instance")
	}
	s := redisService{Client: c, instance: i, parent: w, ref: ref, live: map[string]client.Object{}}
	before := i.Status.DeepCopy()
	if i.Status.Resources == nil {
		i.Status.Resources = map[string]types.UID{}
	}
	delay, err := s.sync(ctx)
	if err != nil {
		i.Status.Ready = false
		i.Status.State = common.ErrorState
		meta.SetStatusCondition(&i.Status.Conditions, metav1.Condition{Type: "Ready", Status: metav1.ConditionFalse, Reason: "ReconcileFailed", Message: err.Error(), ObservedGeneration: i.Generation})
	} else {
		meta.RemoveStatusCondition(&i.Status.Conditions, "Ready")
	}
	if len(i.Status.Resources) == 0 {
		i.Status.Resources = nil
	}
	i.Status.ObservedGeneration = i.Generation
	if !equality.Semantic.DeepEqual(before, &i.Status) {
		if statusErr := c.Status().Update(ctx, i); statusErr != nil {
			return 0, statusErr
		}
	}
	return delay, err
}

func (s *redisService) sync(ctx context.Context) (time.Duration, error) {
	i := s.instance
	previous := maps.Clone(i.Status.Resources)
	if err := s.discover(ctx); err != nil {
		return 0, err
	}
	if !i.Status.Adopted {
		if err := s.adopt(ctx); err != nil {
			return 0, err
		}
		i.Status.Adopted = true
		i.Status.State = common.PendingState
		return time.Second, nil
	}
	switch s.ref.Release {
	case v2.DetachOnDelete:
		trackInstance(i, nil)
		if err := s.Update(ctx, i); err != nil {
			return 0, err
		}
		i.Status.Released = v2.DetachOnDelete
		return 0, nil
	case v2.PurgeOnDelete:
		// Persist newly discovered claims before removing the workload that proves their identity.
		if !maps.Equal(previous, i.Status.Resources) {
			return time.Second, nil
		}
		return s.purge(ctx)
	}
	if i.Spec.Managed != nil && len(i.Spec.Images) == 0 {
		return 0, nil
	}
	if pending, err := s.waitForRedisResize(ctx); err != nil {
		return 0, err
	} else if pending {
		i.Status.Ready = false
		i.Status.State = common.PendingState
		meta.SetStatusCondition(&i.Status.Conditions, metav1.Condition{Type: opstree.RedisReportedReadyType, Status: metav1.ConditionFalse, Reason: "WaitingForReplication", Message: "Waiting for a primary and ready Sentinel pods before resizing Redis", ObservedGeneration: i.Generation})
		return 5 * time.Second, nil
	}
	data, err := s.provision(ctx)
	if err != nil {
		return 0, err
	}
	name := s.connectionName()
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: s.parent.Namespace, Name: name}, Type: corev1.SecretTypeOpaque, StringData: data}
	if i.Namespace == secret.Namespace {
		if err := ctrl.SetControllerReference(i, secret, s.Scheme()); err != nil {
			return 0, err
		}
	} else {
		secret.Annotations = map[string]string{redisOwnerUID: string(i.UID)}
	}
	if err := s.apply(ctx, "Secret", secret); err != nil {
		return 0, err
	}
	i.Status.ConnectionSecret = name
	if i.Spec.Managed == nil {
		i.Status.Ready = true
		i.Status.State = common.HealthyState
		return time.Minute, nil
	}
	conditions, err := opstree.Observe(ctx, s.Client, i)
	if err != nil {
		return 0, err
	}
	conditions = append(conditions, metav1.Condition{Type: opstree.RedisConnectionInfoType, Status: metav1.ConditionTrue, Reason: common.ResourceExistsReason})
	status, _, _ := opstree.ComputeStatus(ctx, true, i.Status.Conditions, conditions, nil, i.Generation)
	i.Status.State = status.State
	for _, cond := range conditions {
		cond.ObservedGeneration = i.Generation
		meta.SetStatusCondition(&i.Status.Conditions, cond)
	}
	i.Status.Ready = meta.IsStatusConditionTrue(i.Status.Conditions, opstree.RedisReportedReadyType)
	if !i.Status.Ready {
		return 5 * time.Second, nil
	}
	return time.Minute, nil
}

func (s *redisService) connectionName() string {
	if s.instance.Spec.Managed == nil {
		return externalredis.ConnectionSecretNameFor(s.instance.Spec.Key)
	}
	return opstree.CreateNsNameBuilder(client.ObjectKeyFromObject(s.instance)).ConnectionName()
}

func (s *redisService) discover(ctx context.Context) error {
	i := s.instance
	if i.Spec.Managed != nil {
		n := opstree.CreateNsNameBuilder(client.ObjectKeyFromObject(i))
		if err := s.lookup(ctx, "Redis", n.StandaloneNsName(), &redis.Redis{}); err != nil {
			return err
		}
		if err := s.lookup(ctx, "RedisReplication", n.ReplicationNsName(), &replication.RedisReplication{}); err != nil {
			return err
		}
		if err := s.lookup(ctx, "RedisSentinel", n.SentinelNsName(), &sentinel.RedisSentinel{}); err != nil {
			return err
		}
	}
	if err := s.lookup(ctx, "Secret", client.ObjectKey{Namespace: s.parent.Namespace, Name: s.connectionName()}, &corev1.Secret{}); err != nil {
		return err
	}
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
			return fmt.Errorf("missing Redis provider for existing connection %s", s.connectionName())
		}
		selected = redisSentinel
	}
	if i.Status.Topology != "" && i.Status.Topology != selected {
		return fmt.Errorf("unexpected Redis topology change from %s to %s", i.Status.Topology, selected)
	}
	if selected != redisExternal {
		if err := s.claims(ctx, selected); err != nil {
			return err
		}
	}
	i.Status.Topology = selected
	return nil
}

func (s *redisService) lookup(ctx context.Context, kind string, key client.ObjectKey, obj client.Object) error {
	i := s.instance
	id := kind + "/" + key.Name
	expected := i.Status.Resources[id]
	err := s.Get(ctx, key, obj)
	if apierrors.IsNotFound(err) {
		if expected != "" && s.ref.Release != v2.PurgeOnDelete {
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
	if obj.GetDeletionTimestamp() != nil && s.ref.Release != v2.PurgeOnDelete {
		return fmt.Errorf("%s %s is terminating", kind, key)
	}
	refs := obj.GetOwnerReferences()
	owned := len(refs) == 1 && refs[0].UID == i.UID
	if kind == "Secret" && key.Namespace != i.Namespace {
		owned = len(refs) == 0 && obj.GetAnnotations()[redisOwnerUID] == string(i.UID)
	}
	beta := !i.Status.Adopted && len(refs) == 1 && refs[0].UID == s.parent.UID && refs[0].Kind == "WeightsAndBiases" && key.Namespace == s.parent.Namespace
	if !owned && !beta {
		return fmt.Errorf("refusing to adopt foreign %s %s", kind, key)
	}
	s.live[kind] = obj
	i.Status.Resources[id] = obj.GetUID()
	return nil
}

func (s *redisService) adopt(ctx context.Context) error {
	i := s.instance
	for _, obj := range s.live {
		refs := obj.GetOwnerReferences()
		if len(refs) != 1 || refs[0].UID != s.parent.UID {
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
	return nil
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
	if s.instance.Spec.Managed == nil {
		connection := s.parent.Spec.Redis[s.instance.Spec.Key].ExternalRedis
		if connection == nil {
			return nil, fmt.Errorf("missing external Redis settings for %q", s.instance.Spec.Key)
		}
		data, conds := externalredis.ConnectionData(ctx, s.Client, s.parent.Namespace, connection)
		if len(conds) > 0 {
			return nil, fmt.Errorf("resolve external Redis: %s", conds[0].Message)
		}
		return data, nil
	}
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
