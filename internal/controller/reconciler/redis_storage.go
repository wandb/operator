package reconciler

import (
	"context"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"time"

	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/sets"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const RedisClaimIndex = "redisInstanceClaim"

func claimFor(name, sts string) bool {
	index := strings.LastIndexByte(name, '-')
	if index < 0 || !strings.HasSuffix(name[:index], "-"+sts) {
		return false
	}
	ord := name[index+1:]
	if ord == "" {
		return false
	}
	n, err := strconv.Atoi(ord)
	return err == nil && n >= 0 && strconv.Itoa(n) == ord
}

// RedisClaimInstances indexes candidates only. An orphan can lose its labels
// and owner, and custom volume template names may contain hyphens.
func RedisClaimInstances(obj client.Object) []string {
	pvc := obj.(*corev1.PersistentVolumeClaim)
	last := strings.LastIndexByte(pvc.Name, '-')
	if last < 0 {
		return nil
	}
	names := sets.New[string]()
	base := pvc.Name[:last]
	for {
		_, workload, ok := strings.Cut(base, "-")
		if !ok || workload == "" {
			break
		}
		if claimFor(pvc.Name, workload) && possibleRedisClaim(pvc, workload) {
			names.Insert(workload, strings.TrimSuffix(workload, "-replica"))
		}
		base = workload
	}
	return names.Delete("").UnsortedList()
}

func possibleRedisClaim(pvc *corev1.PersistentVolumeClaim, name string) bool {
	return pvc.Labels["app"] == "" || pvc.Labels["app"] == name ||
		strings.HasPrefix(pvc.Name, name+"-"+name+"-") || strings.HasPrefix(pvc.Name, "redis-data-"+name+"-")
}

func (s *redisService) claims(ctx context.Context, topology string, storage client.Reader) error {
	i := s.instance
	name, kind, setup := i.Name, "Redis", "standalone"
	if topology == redisSentinel {
		name += "-replica"
		kind = "RedisReplication"
		setup = "replication"
	}
	root := i.Status.Resources[kind+"/"+name]
	sts := &appsv1.StatefulSet{}
	err := s.Get(ctx, client.ObjectKey{Namespace: i.Namespace, Name: name}, sts)
	if client.IgnoreNotFound(err) != nil {
		return err
	}
	id := "StatefulSet/" + name
	if err == nil {
		if root == "" || len(sts.OwnerReferences) != 1 || sts.OwnerReferences[0].UID != root {
			return fmt.Errorf("unverified Redis StatefulSet %s", name)
		}
		i.Status.Resources[id] = sts.UID
	} else if i.Spec.Phase == v2.InstancePurge {
		delete(i.Status.Resources, id)
	}
	// A leftover standalone claim is evidence of an earlier installation even when its CR is missing.
	initial := topology == redisSentinel && i.Status.Topology == ""
	if initial {
		if err := s.Get(ctx, client.ObjectKey{Namespace: i.Namespace, Name: i.Name}, &appsv1.StatefulSet{}); err == nil {
			return fmt.Errorf("standalone Redis workload %q still exists", i.Name)
		} else if !apierrors.IsNotFound(err) {
			return err
		}
	}
	claims := &corev1.PersistentVolumeClaimList{}
	opts := []client.ListOption{client.InNamespace(i.Namespace)}
	if storage == nil {
		storage = s.Client
	} else {
		opts = append(opts, client.MatchingFields{RedisClaimIndex: i.Name})
	}
	if err := storage.List(ctx, claims, opts...); err != nil {
		return err
	}
	seen := map[string]bool{}
	for j := range claims.Items {
		pvc := &claims.Items[j]
		if initial && claimFor(pvc.Name, i.Name) &&
			possibleRedisClaim(pvc, i.Name) {
			return fmt.Errorf("standalone Redis claim %s still exists", pvc.Name)
		}
		if !claimFor(pvc.Name, name) {
			continue
		}
		key := "PersistentVolumeClaim/" + pvc.Name
		uid := i.Status.Resources[key]
		template := false
		for _, t := range sts.Spec.VolumeClaimTemplates {
			if pvc.Name[:strings.LastIndexByte(pvc.Name, '-')] == t.Name+"-"+name {
				template = true
			}
		}

		// An unrelated StatefulSet such as "other-cache" has the same ordinal suffix as "cache".
		if uid == "" && !template && !possibleRedisClaim(pvc, name) {
			continue
		}
		seen[key] = true
		if uid != "" && uid != pvc.UID {
			return fmt.Errorf("recorded Redis claim %s was replaced", pvc.Name)
		}
		if root == "" {
			return fmt.Errorf("existing Redis claim %s predates this instance", pvc.Name)
		}
		for _, ref := range pvc.OwnerReferences {
			if ref.UID != root && ref.UID != i.Status.Resources[id] {
				return fmt.Errorf("shared Redis claim %s", pvc.Name)
			}
		}
		typed := pvc.Labels["app"] == name && pvc.Labels["redis_setup_type"] == setup
		labelled := true
		labels := common.InstanceLabels(i.Spec.InstanceInputs, "redis")
		for k, v := range labels {
			if existing, ok := pvc.Labels[k]; ok && existing != v {
				return fmt.Errorf("foreign Redis claim %s", pvc.Name)
			} else if !ok {
				labelled = false
			}
		}
		if uid == "" && (!template || (!typed && !labelled)) {
			return fmt.Errorf("unverified Redis claim %s", pvc.Name)
		}
		i.Status.Resources[key] = pvc.UID
		if !labelled && i.Spec.Phase == v2.InstanceActive {
			original := pvc.DeepCopy()
			if pvc.Labels == nil {
				pvc.Labels = map[string]string{}
			}
			maps.Copy(pvc.Labels, labels)
			if err := s.Patch(ctx, pvc, client.MergeFromWithOptions(original, client.MergeFromWithOptimisticLock{})); err != nil {
				return err
			}
		}
	}
	if i.Spec.Phase != v2.InstancePurge {
		for id := range i.Status.Resources {
			if strings.HasPrefix(id, "PersistentVolumeClaim/") && !seen[id] {
				return fmt.Errorf("recorded Redis claim %s disappeared", id)
			}
		}
	}
	return nil
}

func deleteRedisObject(ctx context.Context, c client.Client, obj client.Object) error {
	if obj.GetDeletionTimestamp() != nil {
		return nil
	}
	uid, rv := obj.GetUID(), obj.GetResourceVersion()
	return client.IgnoreNotFound(c.Delete(ctx, obj, client.Preconditions{UID: &uid, ResourceVersion: &rv}))
}

func (s *redisService) deleteResources(ctx context.Context) (time.Duration, error) {
	i := s.instance
	for _, kind := range []string{"RedisSentinel", "RedisReplication", "Redis"} {
		if obj := s.live[kind]; obj != nil {
			return 2 * time.Second, deleteRedisObject(ctx, s.Client, obj)
		}
	}
	if i.Spec.Managed != nil {
		names := []string{i.Name}
		if i.Status.Topology == redisSentinel {
			names = []string{i.Name + "-replica", i.Name + "-sentinel"}
		}
		for _, name := range names {
			if err := s.Get(ctx, client.ObjectKey{Namespace: i.Namespace, Name: name}, &appsv1.StatefulSet{}); err == nil {
				return 2 * time.Second, nil
			} else if !apierrors.IsNotFound(err) {
				return 0, err
			}
		}
	}
	for _, kind := range []string{"Secret", "InputSecret"} {
		if secret := s.live[kind]; secret != nil {
			return 2 * time.Second, deleteRedisObject(ctx, s.Client, secret)
		}
	}
	pending := false
	for id, uid := range i.Status.Resources {
		name, ok := strings.CutPrefix(id, "PersistentVolumeClaim/")
		if !ok {
			continue
		}
		pvc := &corev1.PersistentVolumeClaim{}
		err := s.Get(ctx, client.ObjectKey{Name: name, Namespace: i.Namespace}, pvc)
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return 0, err
		}
		if uid != pvc.UID {
			return 0, fmt.Errorf("recorded Redis claim %s was replaced", name)
		}
		if err := deleteRedisObject(ctx, s.Client, pvc); err != nil {
			return 0, err
		}
		pending = true
	}
	if pending {
		return 2 * time.Second, nil
	}
	i.Status.Released = v2.PurgeOnDelete
	i.Status.Ready = false
	return 0, nil
}
