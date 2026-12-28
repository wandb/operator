package opstree

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	"github.com/wandb/operator/internal/controller/common"
	redisreplicationv1beta2 "github.com/wandb/operator/pkg/vendored/redis-operator/redisreplication/v1beta2"
	redissentinelv1beta2 "github.com/wandb/operator/pkg/vendored/redis-operator/redissentinel/v1beta2"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ReplicationTopologyAnnotation is stamped on the RedisSentinel CR with a
// fingerprint of the replication pods it monitors. The opstree sentinel
// controller only re-runs SENTINEL MONITOR when the RedisSentinel CR changes or
// the RedisReplication CR emits an event; a StatefulSet roll that brings the
// same-named master back under a new pod IP does neither, so sentinels keep
// pointing at the dead IP. Changing this annotation forces that reconcile.
const ReplicationTopologyAnnotation = "wandb.apps.wandb.com/redis-replication-topology"

// stampReplicationTopology sets ReplicationTopologyAnnotation on the desired
// RedisSentinel when the replication fleet is settled. While it is not, the
// annotation is left off so CrudResource keeps whatever value is on the live CR.
func stampReplicationTopology(
	ctx context.Context,
	cl client.Client,
	sentinel *redissentinelv1beta2.RedisSentinel,
	replication *redisreplicationv1beta2.RedisReplication,
) error {
	if sentinel == nil || replication == nil || replication.Spec.Size == nil {
		return nil
	}
	pods, err := replicationPods(ctx, cl, replication)
	if err != nil {
		return err
	}
	fingerprint, ok := replicationTopologyFingerprint(pods, *replication.Spec.Size)
	if !ok {
		return nil
	}
	annotations := sentinel.GetAnnotations()
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations[ReplicationTopologyAnnotation] = fingerprint
	sentinel.SetAnnotations(annotations)
	return nil
}

// replicationPods fetches the ordinal pods of a RedisReplication StatefulSet.
// Missing pods are omitted so callers can tell a partial fleet from a full one.
func replicationPods(
	ctx context.Context, cl client.Client, replication *redisreplicationv1beta2.RedisReplication,
) ([]corev1.Pod, error) {
	if replication == nil || replication.Spec.Size == nil || *replication.Spec.Size == 0 {
		return nil, nil
	}
	pods := make([]corev1.Pod, 0, int(*replication.Spec.Size))
	for i := 0; i < int(*replication.Spec.Size); i++ {
		pod := &corev1.Pod{}
		nsName := types.NamespacedName{Namespace: replication.Namespace, Name: fmt.Sprintf("%s-%d", replication.Name, i)}
		found, err := common.GetResource(ctx, cl, nsName, "RedisReplicaPod", pod)
		if err != nil {
			return nil, err
		}
		if found {
			pods = append(pods, *pod)
		}
	}
	return pods, nil
}

// replicationTopologyFingerprint hashes the identity of a settled replication
// fleet. It returns ok=false while any pod is missing or not Ready so the
// sentinel nudge lands once, after the new master is elected, rather than on
// every intermediate state of the roll. Roles are left out: a failover between
// pods that stay put is Sentinel's own doing, and re-running SENTINEL MONITOR
// then would only make it forget the replicas and peers it just reconfigured.
func replicationTopologyFingerprint(pods []corev1.Pod, expected int32) (string, bool) {
	if expected == 0 || len(pods) != int(expected) {
		return "", false
	}
	lines := make([]string, 0, len(pods))
	for i := range pods {
		pod := &pods[i]
		if !common.PodReady(pod) || pod.Status.PodIP == "" {
			return "", false
		}
		lines = append(lines, strings.Join([]string{pod.Name, string(pod.UID), pod.Status.PodIP}, "|"))
	}
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:]), true
}
