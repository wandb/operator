package opstree

import (
	"context"
	"fmt"
	"maps"

	apiv2 "github.com/wandb/operator/api/v2"
	ctrlcommon "github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/logx"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func Observe(ctx context.Context, c client.Client, i *apiv2.RedisInstance) ([]metav1.Condition, error) {
	if i.Status.Topology == "Standalone" {
		pods, err := observePods(ctx, c, i, "Redis/"+i.Name, i.Name, 1)
		if err != nil {
			return nil, err
		}
		return computeStandaloneReportedReadyCondition(ctx, pods), nil
	}
	sentinel, err := observePods(ctx, c, i, "RedisSentinel/"+i.Name, i.Name+"-sentinel", sentinelCount)
	if err != nil {
		return nil, err
	}
	data, err := observePods(ctx, c, i, "RedisReplication/"+i.Name+"-replica", i.Name+"-replica", replicaCount)
	if err != nil {
		return nil, err
	}
	return computeSentinelReportedReadyCondition(ctx, sentinel, data), nil
}

func observePods(ctx context.Context, c client.Client, i *apiv2.RedisInstance, root, name string, count int) (map[string]bool, error) {
	ready := map[string]bool{}
	sts := &appsv1.StatefulSet{}
	if err := c.Get(ctx, client.ObjectKey{Namespace: i.Namespace, Name: name}, sts); err != nil {
		return ready, client.IgnoreNotFound(err)
	}
	if len(sts.OwnerReferences) != 1 || sts.OwnerReferences[0].UID != i.Status.Resources[root] {
		return nil, fmt.Errorf("unverified Redis StatefulSet %s", name)
	}
	labels := map[string]string{ctrlcommon.WandbNameLabel: i.Spec.Installation, ctrlcommon.WandbNamespaceLabel: i.Spec.InstallationNamespace, ctrlcommon.WandbComponentLabel: RedisModuleName}
	for ord := range count {
		podName := fmt.Sprintf("%s-%d", name, ord)
		ready[podName] = false
		pod := &corev1.Pod{}
		if err := c.Get(ctx, client.ObjectKey{Namespace: i.Namespace, Name: podName}, pod); apierrors.IsNotFound(err) {
			continue
		} else if err != nil {
			return nil, err
		}
		if !metav1.IsControlledBy(pod, sts) || pod.DeletionTimestamp != nil {
			continue
		}
		if !ctrlcommon.HasAllLabelKeys(pod.Labels, labels) {
			before := pod.DeepCopy()
			if pod.Labels == nil {
				pod.Labels = map[string]string{}
			}
			maps.Copy(pod.Labels, labels)
			if err := c.Patch(ctx, pod, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
				return nil, err
			}
		}
		ready[podName] = podReady(pod)
	}
	return ready, nil
}

func computeStandaloneReportedReadyCondition(
	ctx context.Context, podsRunning map[string]bool,
) []metav1.Condition {
	log := logx.GetSlog(ctx)
	var runningCount, podCount int

	for _, isRunning := range podsRunning {
		podCount++
		if isRunning {
			runningCount++
		}
	}
	log.Info("Redis Standalone pods status", "running", runningCount, "total", podCount)

	status := metav1.ConditionUnknown
	reason := ctrlcommon.UnknownReason
	message := ""

	if podCount > 0 && podCount == runningCount {
		status = metav1.ConditionTrue
		reason = ctrlcommon.ResourceExistsReason
	} else if podCount > 0 {
		status = metav1.ConditionFalse
		reason = ctrlcommon.ResourceExistsReason
		log.Info("Redis Standalone pods not all running", "running", runningCount, "total", podCount)
	}

	return []metav1.Condition{
		{
			Type:    RedisReportedReadyType,
			Status:  status,
			Reason:  reason,
			Message: message,
		},
	}
}

func computeSentinelReportedReadyCondition(
	ctx context.Context, sentinelPodsRunning, replicationPodsRunning map[string]bool,
) []metav1.Condition {
	log := logx.GetSlog(ctx)

	var sentinelRunningCount, sentinelPodCount int
	for _, isRunning := range sentinelPodsRunning {
		sentinelPodCount++
		if isRunning {
			sentinelRunningCount++
		}
	}
	log.Info("Redis Sentinel pods status", "running", sentinelRunningCount, "total", sentinelPodCount)

	var replicationRunningCount, replicationPodCount int
	for _, isRunning := range replicationPodsRunning {
		replicationPodCount++
		if isRunning {
			replicationRunningCount++
		}
	}
	log.Info("Redis Replication pods status", "running", replicationRunningCount, "total", replicationPodCount)

	status := metav1.ConditionUnknown
	reason := ctrlcommon.UnknownReason
	message := ""

	allPodsRunning := sentinelPodCount > 0 && sentinelPodCount == sentinelRunningCount &&
		replicationPodCount > 0 && replicationPodCount == replicationRunningCount
	atLeastOneEach := sentinelRunningCount > 0 && replicationRunningCount > 0
	eitherZero := sentinelRunningCount == 0 || replicationRunningCount == 0

	if allPodsRunning {
		status = metav1.ConditionTrue
		reason = ctrlcommon.ResourceExistsReason
	} else if eitherZero {
		status = metav1.ConditionFalse
		reason = ctrlcommon.ResourceExistsReason
		message = fmt.Sprintf("sentinel: %d/%d running, replication: %d/%d running", sentinelRunningCount, sentinelPodCount, replicationRunningCount, replicationPodCount)
	} else if atLeastOneEach {
		status = metav1.ConditionFalse
		reason = "degraded"
		message = fmt.Sprintf("sentinel: %d/%d running, replication: %d/%d running", sentinelRunningCount, sentinelPodCount, replicationRunningCount, replicationPodCount)
	}

	return []metav1.Condition{
		{
			Type:    RedisReportedReadyType,
			Status:  status,
			Reason:  reason,
			Message: message,
		},
	}
}

func podReady(pod *corev1.Pod) bool {
	if pod.DeletionTimestamp != nil || pod.Status.Phase != corev1.PodRunning {
		return false
	}
	for _, c := range pod.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}
