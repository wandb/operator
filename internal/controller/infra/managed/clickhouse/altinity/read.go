package altinity

import (
	"context"
	"fmt"
	"strconv"

	apiv2 "github.com/wandb/operator/api/v2"
	ctrlcommon "github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity/keeper"
	"github.com/wandb/operator/internal/logx"
	chiv1 "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse.altinity.com/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func readConnectionDetails(actual *chiv1.ClickHouseInstallation) *clickhouseConnInfo {
	if actual == nil || actual.Status == nil || actual.Status.Endpoint == "" {
		return nil
	}

	clickhouseHost := actual.Status.Endpoint
	clickhouseHTTPPort := strconv.Itoa(ClickHouseHTTPPort)
	clickhouseTCPPort := strconv.Itoa(ClickHouseNativePort)

	replicated, clusterName := readClusterTopology(actual)

	return &clickhouseConnInfo{
		Host:        clickhouseHost,
		HTTPPort:    clickhouseHTTPPort,
		TCPPort:     clickhouseTCPPort,
		User:        ClickHouseUser,
		Password:    ClickHousePassword,
		Database:    ClickHouseDatabase,
		Replicated:  replicated,
		ClusterName: clusterName,
	}
}

// readClusterTopology reports whether applications should use
// ReplicatedMergeTree, and the cluster their DDL runs ON CLUSTER.
func readClusterTopology(actual *chiv1.ClickHouseInstallation) (bool, string) {
	if actual.Spec.Configuration == nil {
		return false, ""
	}
	for _, cluster := range actual.Spec.Configuration.Clusters {
		if cluster == nil || cluster.Name != chiClusterName {
			continue
		}
		if cluster.Layout == nil {
			return false, ""
		}
		return cluster.Layout.ReplicasCount > 1, cluster.Name
	}
	return false, ""
}

func ReadState(
	ctx context.Context,
	k8sClient client.Client,
	specNamespacedName types.NamespacedName,
	wandbOwner client.Object,
	onDeleteRule ctrlcommon.OnDeleteRule,
) ([]metav1.Condition, *apiv2.ClickHouseConnection) {
	ctx, log := logx.WithSlog(ctx, logx.ClickHouse)
	var actual = &chiv1.ClickHouseInstallation{}

	nsnBuilder := createNsNameBuilder(specNamespacedName)

	found, err := ctrlcommon.GetResource(
		ctx, k8sClient, nsnBuilder.InstallationNsName(), ResourceTypeName, actual,
	)
	if err != nil {
		return []metav1.Condition{
			{
				Type:   ClickHouseCustomResourceType,
				Status: metav1.ConditionUnknown,
				Reason: ctrlcommon.ApiErrorReason,
			},
		}, nil
	}

	conditions := make([]metav1.Condition, 0)

	if !found {
		actual = nil
		if onDeleteRule.Policy == ctrlcommon.Purge {
			log.Debug(
				"Attempting to purge associated clickhouse resources after deletion",
				"installationName", nsnBuilder.InstallationName(),
			)
			if err := purgeAssociatedResources(ctx, k8sClient, specNamespacedName.Namespace, onDeleteRule.Selector); err != nil {
				conditions = append(conditions, metav1.Condition{
					Type:   ClickHouseCustomResourceType,
					Status: metav1.ConditionUnknown,
					Reason: ctrlcommon.ApiErrorReason,
				})
			} else {
				conditions = append(conditions, metav1.Condition{
					Type:   ClickHouseCustomResourceType,
					Status: metav1.ConditionFalse,
					Reason: ctrlcommon.PendingDeleteReason,
				})
			}
		}
	}

	var connection *apiv2.ClickHouseConnection

	if actual != nil {
		podsRunning, err := chPodsRunningStatus(ctx, k8sClient, nsnBuilder.Namespace(), actual)
		if err != nil {
			return []metav1.Condition{
				{
					Type:   ClickHouseReportedReadyType,
					Status: metav1.ConditionUnknown,
					Reason: ctrlcommon.ApiErrorReason,
				},
			}, nil
		}

		connInfo := readConnectionDetails(actual)

		connection, err = writeClickHouseConnInfo(
			ctx, k8sClient, wandbOwner, nsnBuilder, connInfo,
		)
		if err != nil {
			if err.Error() == "missing connection info" {
				return []metav1.Condition{
					{
						Type:   ClickHouseConnectionInfoType,
						Status: metav1.ConditionFalse,
						Reason: ctrlcommon.NoResourceReason,
					},
				}, nil
			}
			return []metav1.Condition{
				{
					Type:   ClickHouseConnectionInfoType,
					Status: metav1.ConditionUnknown,
					Reason: ctrlcommon.ApiErrorReason,
				},
			}, nil
		}
		if connection == nil {
			conditions = append(conditions, metav1.Condition{
				Type:   ClickHouseConnectionInfoType,
				Status: metav1.ConditionFalse,
				Reason: ctrlcommon.NoResourceReason,
			})
		} else {
			conditions = append(conditions, metav1.Condition{
				Type:   ClickHouseConnectionInfoType,
				Status: metav1.ConditionTrue,
				Reason: ctrlcommon.ResourceExistsReason,
			})
		}

		progress := keeper.InstallationProgress{DesiredTaskID: actual.Spec.TaskID.Value()}
		if actual.Status != nil {
			progress.TaskID = actual.Status.TaskID
			progress.Status = actual.Status.Status
			progress.Pods = actual.Status.Pods
		}
		rolloutBlocker, err := keeper.InstallationRolloutBlocker(ctx, k8sClient, nsnBuilder.Namespace(), progress)
		if err != nil {
			return []metav1.Condition{ctrlcommon.ApiErrorCondition(ClickHouseReportedReadyType)}, nil
		}
		if rolloutBlocker != "" {
			conditions = append(conditions, ctrlcommon.RolloutInProgressCondition(ClickHouseReportedReadyType, rolloutBlocker))
		} else {
			conditions = append(conditions, computeClickHouseReportedReadyCondition(ctx, actual, podsRunning)...)
		}
	}

	return conditions, connection
}

func chPodsRunningStatus(
	ctx context.Context, client client.Client, namespace string, chi *chiv1.ClickHouseInstallation,
) (
	map[string]bool, error,
) {
	var result = make(map[string]bool)

	if chi == nil {
		return result, nil
	}
	if chi.Status != nil && chi.Status.Pods != nil {
		for _, podName := range chi.Status.Pods {
			var pod = &corev1.Pod{}
			nsName := types.NamespacedName{Namespace: namespace, Name: podName}
			found, err := ctrlcommon.GetResource(
				ctx, client, nsName, "ClickhousePod", pod,
			)
			if err != nil {
				return result, err
			}
			if found {
				result[podName] = ctrlcommon.PodReady(pod)
			} else {
				result[podName] = false
			}
		}
	}
	return result, nil
}

func computeClickHouseReportedReadyCondition(
	ctx context.Context, chi *chiv1.ClickHouseInstallation, podsRunning map[string]bool,
) []metav1.Condition {
	log := logx.GetSlog(ctx)

	if chi == nil {
		return []metav1.Condition{}
	}

	var runningCount, podCount int
	for _, isRunning := range podsRunning {
		podCount++
		if isRunning {
			runningCount++
		}
	}

	log.Info(
		"Clickhouse pods status", "running", runningCount, "total", podCount,
	)

	status := metav1.ConditionUnknown
	reason := ctrlcommon.UnknownReason
	message := ""

	if podCount > 0 && podCount == runningCount {
		status = metav1.ConditionTrue
		reason = ctrlcommon.ResourceExistsReason
	} else if podCount > 0 {
		status = metav1.ConditionFalse
		reason = ctrlcommon.NoResourceReason
		message = fmt.Sprintf("%d of %d pods running", runningCount, podCount)
	}

	return []metav1.Condition{
		{
			Type:    ClickHouseReportedReadyType,
			Status:  status,
			Reason:  reason,
			Message: message,
		},
	}
}
