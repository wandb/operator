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
	"github.com/wandb/operator/internal/controller/infra/managed/redis/opstree"
	"github.com/wandb/operator/pkg/wandb/manifest"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	redisCreateID  = "weightsandbiases.apps.wandb.com/redis-creation-id"
	trackingID     = "argocd.argoproj.io/tracking-id"
	installationID = "argocd.argoproj.io/installation-id"
	syncOptions    = "argocd.argoproj.io/sync-options"
)

func redisPolicy(w *v2.WeightsAndBiases, spec v2.RedisSpec) v2.OnDeletePolicy {
	policy := w.Spec.RetentionPolicy
	if spec.ManagedRedis != nil {
		policy = w.GetRetentionPolicy(spec.ManagedRedis.ManagedInfraSpec)
	}
	if policy.OnDelete == v2.PurgeOnDelete {
		return v2.PurgeOnDelete
	}
	return v2.DetachOnDelete
}

func redisSpec(w *v2.WeightsAndBiases, key string, m *manifest.Manifest) v2.RedisInstanceSpec {
	s := v2.RedisInstanceSpec{Installation: w.Name, InstallationNamespace: w.Namespace, InstallationUID: w.UID, Key: key}
	managed := w.Spec.Redis[key].ManagedRedis
	if managed == nil {
		s.ExternalGeneration = w.Generation
		return s
	}
	s.Managed = managed.DeepCopy()
	s.Managed.Affinity = w.GetAffinity(managed.ManagedInfraSpec)
	s.Managed.Tolerations = w.GetTolerations(managed.ManagedInfraSpec)
	s.ImagePullSecrets = w.Spec.Global.ImagePullSecrets
	if m != nil {
		cfg, _ := infraSizingConfig(m.Redis, key)
		s.Images = opstree.ResolveImages(cfg.Images, w.Spec.Global.ImageRegistry)
	}
	return s
}

func redisAddress(w *v2.WeightsAndBiases, key string) client.ObjectKey {
	if m := w.Spec.Redis[key].ManagedRedis; m != nil {
		return client.ObjectKey{Namespace: m.Namespace, Name: m.Name}
	}
	return client.ObjectKey{Namespace: w.Namespace, Name: opstree.DefaultSpecName(w.Name, key)}
}

// A non-self-referencing tracking annotation displays the independent instance alongside W&B.
func trackInstance(i client.Object, w *v2.WeightsAndBiases) {
	annotations := i.GetAnnotations()
	if annotations == nil {
		annotations = map[string]string{}
	}
	var options []string
	for _, option := range strings.Split(annotations[syncOptions], ",") {
		option = strings.TrimSpace(option)
		if option != "" && option != "Prune=false" && option != "Delete=false" {
			options = append(options, option)
		}
	}
	delete(annotations, trackingID)
	delete(annotations, installationID)
	delete(annotations, syncOptions)
	if w != nil && w.Annotations[trackingID] != "" {
		annotations[trackingID] = w.Annotations[trackingID]
		if id := w.Annotations[installationID]; id != "" {
			annotations[installationID] = id
		}
		options = append(options, "Prune=false", "Delete=false")
	}
	if len(options) > 0 {
		annotations[syncOptions] = strings.Join(options, ",")
	}
	i.SetAnnotations(annotations)
}

func matchesRedisRef(w *v2.WeightsAndBiases, key string, i *v2.RedisInstance) bool {
	ref := w.Status.RedisInstances[key]
	return i.Namespace == ref.Namespace && i.Name == ref.Name && i.Spec.Key == key &&
		i.Spec.InstallationUID == w.UID && i.Spec.Installation == w.Name && i.Spec.InstallationNamespace == w.Namespace &&
		len(i.OwnerReferences) == 0 && ((ref.UID != "" && i.UID == ref.UID) ||
		(ref.UID == "" && ref.CreationID != "" && ref.CreationID == i.Annotations[redisCreateID]))
}

// Reserve each identity before creation. The child waits for a recorded UID before touching Redis.
// A nil manifest allows a beta installation to transfer ownership even if the registry is unavailable.
func reconcileRedisInstances(ctx context.Context, c client.Client, w *v2.WeightsAndBiases, m *manifest.Manifest) error {
	before := w.Status.DeepCopy()
	if w.Status.RedisInstances == nil {
		w.Status.RedisInstances = map[string]v2.InstanceRef{}
	}
	keys := slices.Sorted(maps.Keys(w.Spec.Redis))
	desired := map[string]v2.RedisInstanceSpec{}
	for _, key := range keys {
		addr := redisAddress(w, key)
		ref, ok := w.Status.RedisInstances[key]
		if !ok {
			ref = v2.InstanceRef{Name: addr.Name, Namespace: addr.Namespace, CreationID: uuid.NewString()}
		} else if ref.Name != addr.Name || ref.Namespace != addr.Namespace {
			return fmt.Errorf("existing Redis instance for %q is at %s/%s", key, ref.Namespace, ref.Name)
		}
		ref.OnDelete = redisPolicy(w, w.Spec.Redis[key])
		w.Status.RedisInstances[key] = ref
		desired[key] = redisSpec(w, key, m)
	}
	if err := updateWandbStatusIfChanged(ctx, c, w, *before); err != nil {
		return err
	}
	before = w.Status.DeepCopy()
	if w.Status.RedisStatus == nil {
		w.Status.RedisStatus = map[string]v2.RedisInfraStatus{}
	}
	for _, key := range keys {
		ref := w.Status.RedisInstances[key]
		if m == nil && ref.UID != "" {
			continue
		}
		i := &v2.RedisInstance{}
		err := c.Get(ctx, client.ObjectKey{Namespace: ref.Namespace, Name: ref.Name}, i)
		if apierrors.IsNotFound(err) && ref.UID == "" {
			i.ObjectMeta = metav1.ObjectMeta{Namespace: ref.Namespace, Name: ref.Name, Annotations: map[string]string{redisCreateID: ref.CreationID}}
			i.Spec = desired[key]
			trackInstance(i, w)
			if err = c.Create(ctx, i); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		if !matchesRedisRef(w, key, i) || !i.DeletionTimestamp.IsZero() || i.Status.Released != "" {
			return fmt.Errorf("refusing to take over Redis instance %q at %s/%s", key, i.Namespace, i.Name)
		}
		if (i.Spec.Managed == nil) != (desired[key].Managed == nil) {
			return fmt.Errorf("cannot switch Redis instance %q between managed and external", key)
		}
		old := i.DeepCopy()
		if m != nil {
			i.Spec = desired[key]
		}
		trackInstance(i, w)
		if !equality.Semantic.DeepEqual(old.Spec, i.Spec) || !maps.Equal(old.Annotations, i.Annotations) {
			if err := c.Update(ctx, i); err != nil {
				return err
			}
		}
		ref.UID = i.UID
		ref.CreationID = ""
		w.Status.RedisInstances[key] = ref
		if m == nil {
			continue
		}
		summary := v2.RedisInfraStatus{WBInfraStatus: v2.WBInfraStatus{State: common.PendingState}}
		if i.Status.ObservedGeneration == i.Generation && i.Status.Adopted {
			summary.State = i.Status.State
			summary.Ready = i.Status.Ready && i.Status.ConnectionSecret != ""
		}
		if name := i.Status.ConnectionSecret; name != "" {
			summary.Connection = v2.RedisConnection{URL: v2.ValueFromSecret(name, "url", false), Host: v2.ValueFromSecret(name, "Host", false), Port: v2.ValueFromSecret(name, "Port", false)}
			if i.Spec.Managed == nil {
				summary.Connection.Password = v2.ValueFromSecret(name, "Password", true)
				summary.Connection.Tls = v2.ValueFromSecret(name, "Tls", true)
				summary.Connection.SslCa = v2.ValueFromSecret(name, "SslCa", true)
			}
		}
		w.Status.RedisStatus[key] = summary
	}
	return updateWandbStatusIfChanged(ctx, c, w, *before)
}

// The instance controller serializes release with any in-flight writes for this key.
func releaseRedisInstances(ctx context.Context, c client.Client, w *v2.WeightsAndBiases) (bool, error) {
	before := w.Status.DeepCopy()
	done := true
	for key, ref := range w.Status.RedisInstances {
		i := &v2.RedisInstance{}
		err := c.Get(ctx, client.ObjectKey{Name: ref.Name, Namespace: ref.Namespace}, i)
		if apierrors.IsNotFound(err) && (ref.Purged || ref.UID == "") {
			continue
		}
		if err != nil {
			return false, err
		}
		if !matchesRedisRef(w, key, i) {
			return false, fmt.Errorf("identity of Redis instance %q changed during cleanup", key)
		}
		if ref.Purged {
			if i.Status.Released != v2.PurgeOnDelete {
				return false, fmt.Errorf("missing purge confirmation for Redis instance %q", key)
			}
			if i.DeletionTimestamp.IsZero() {
				err = c.Delete(ctx, i, client.Preconditions{UID: &i.UID, ResourceVersion: &i.ResourceVersion})
				if client.IgnoreNotFound(err) != nil {
					return false, err
				}
			}
			done = false
			continue
		}
		if ref.Release == "" {
			ref.UID = i.UID
			ref.Release = ref.OnDelete
			if spec, ok := w.Spec.Redis[key]; ok {
				ref.Release = redisPolicy(w, spec)
			}
			w.Status.RedisInstances[key] = ref
			done = false
		} else if i.Status.Released != ref.Release {
			done = false
		} else if ref.Release == v2.PurgeOnDelete {
			ref.Purged = true
			w.Status.RedisInstances[key] = ref
			done = false
		}
	}
	return done, updateWandbStatusIfChanged(ctx, c, w, *before)
}
