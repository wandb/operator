package opstree

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/wandb/operator/internal/controller/common"
	redisreplicationv1beta2 "github.com/wandb/operator/pkg/vendored/redis-operator/redisreplication/v1beta2"
	redissentinelv1beta2 "github.com/wandb/operator/pkg/vendored/redis-operator/redissentinel/v1beta2"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	sentinelPort         = "26379"
	sentinelProbeTimeout = 2 * time.Second

	// SentinelMasterUnverifiedReason holds Redis back while a sentinel does not
	// advertise a ready replication pod as master.
	SentinelMasterUnverifiedReason = "SentinelMasterUnverified"
)

// sentinelMasterQuery asks the sentinel at addr which host it advertises as
// the master of masterGroup.
type sentinelMasterQuery func(ctx context.Context, addr, masterGroup string) (string, error)

// querySentinelMaster is read-only: it never changes what a sentinel monitors.
func querySentinelMaster(ctx context.Context, addr, masterGroup string) (string, error) {
	sentinel := redis.NewSentinelClient(&redis.Options{
		Addr:         addr,
		DialTimeout:  sentinelProbeTimeout,
		ReadTimeout:  sentinelProbeTimeout,
		WriteTimeout: sentinelProbeTimeout,
		MaxRetries:   -1,
		// Sentinel speaks RESP2 and rejects the CLIENT SETINFO handshake.
		Protocol:        2,
		DisableIdentity: true,
	})
	defer func() { _ = sentinel.Close() }()

	ctx, cancel := context.WithTimeout(ctx, sentinelProbeTimeout)
	defer cancel()
	master, err := sentinel.GetMasterAddrByName(ctx, masterGroup).Result()
	if errors.Is(err, redis.Nil) {
		return "", fmt.Errorf("no master registered for %q", masterGroup)
	}
	if err != nil {
		return "", err
	}
	if len(master) == 0 {
		return "", fmt.Errorf("empty master address for %q", masterGroup)
	}
	return master[0], nil
}

// sentinelMasterUnverified reports why clients resolving the master through
// Sentinel could still be sent to a pod that is gone, or "" once every ready
// sentinel advertises a ready replication pod. Pod and StatefulSet readiness
// cannot tell: a replication roll hands the master a new IP, and the sentinels
// keep advertising the old one until redis-operator re-runs SENTINEL MONITOR,
// which it acknowledges nowhere in the API.
func sentinelMasterUnverified(
	ctx context.Context,
	cl client.Client,
	query sentinelMasterQuery,
	sentinel *redissentinelv1beta2.RedisSentinel,
	replication *redisreplicationv1beta2.RedisReplication,
) (string, error) {
	sentinels, err := sentinelPods(ctx, cl, sentinel)
	if err != nil {
		return "", err
	}
	replicas, err := replicationPods(ctx, cl, replication)
	if err != nil {
		return "", err
	}
	return sentinelMasterBlocker(ctx, query, sentinelMasterGroup(sentinel), sentinels, replicas), nil
}

func sentinelMasterBlocker(
	ctx context.Context,
	query sentinelMasterQuery,
	masterGroup string,
	sentinels, replicas []corev1.Pod,
) string {
	verified := 0
	for i := range sentinels {
		sentinel := &sentinels[i]
		if !common.PodReady(sentinel) || sentinel.Status.PodIP == "" {
			continue
		}
		master, err := query(ctx, net.JoinHostPort(sentinel.Status.PodIP, sentinelPort), masterGroup)
		if err != nil {
			return fmt.Sprintf("sentinel %s: cannot verify the master of %q: %v", sentinel.Name, masterGroup, err)
		}
		if !isReadyReplica(master, replicas) {
			return fmt.Sprintf(
				"sentinel %s advertises %s as the master of %q, which is not a ready replication pod",
				sentinel.Name, master, masterGroup,
			)
		}
		verified++
	}
	if verified == 0 {
		return fmt.Sprintf("no ready sentinel to verify the master of %q", masterGroup)
	}
	return ""
}

// isReadyReplica matches by pod IP, or by pod name for sentinels configured to
// announce hostnames.
func isReadyReplica(master string, replicas []corev1.Pod) bool {
	for i := range replicas {
		replica := &replicas[i]
		if !common.PodReady(replica) {
			continue
		}
		if master == replica.Status.PodIP || master == replica.Name || strings.HasPrefix(master, replica.Name+".") {
			return true
		}
	}
	return false
}

func sentinelMasterGroup(sentinel *redissentinelv1beta2.RedisSentinel) string {
	if config := sentinel.Spec.RedisSentinelConfig; config != nil && config.MasterGroupName != "" {
		return config.MasterGroupName
	}
	return DefaultSentinelGroup
}

// sentinelPods fetches the ordinal pods of the sentinel StatefulSet, omitting
// any that do not exist.
func sentinelPods(
	ctx context.Context, cl client.Client, sentinel *redissentinelv1beta2.RedisSentinel,
) ([]corev1.Pod, error) {
	if sentinel == nil || sentinel.Spec.Size == nil {
		return nil, nil
	}
	pods := make([]corev1.Pod, 0, int(*sentinel.Spec.Size))
	for i := 0; i < int(*sentinel.Spec.Size); i++ {
		pod := &corev1.Pod{}
		nsName := types.NamespacedName{Namespace: sentinel.Namespace, Name: fmt.Sprintf("%s-sentinel-%d", sentinel.Name, i)}
		found, err := common.GetResource(ctx, cl, nsName, "RedisSentinelPod", pod)
		if err != nil {
			return nil, err
		}
		if found {
			pods = append(pods, *pod)
		}
	}
	return pods, nil
}
