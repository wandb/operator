package moco

import (
	"context"
	"fmt"

	mocov1beta2 "github.com/cybozu-go/moco/api/v1beta2"
	apiv2 "github.com/wandb/operator/api/v2"
	ctrlcommon "github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/logx"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func readConnectionDetails(ctx context.Context, c client.Client, actual *mocov1beta2.MySQLCluster) *mysqlConnInfo {
	log := logx.GetSlog(ctx)

	cred := &corev1.Secret{}
	secretName := actual.UserSecretName()
	if err := c.Get(ctx, types.NamespacedName{Name: secretName, Namespace: actual.Namespace}, cred); err != nil {
		log.Error("Failed to get Moco credentials", logx.ErrAttr(err), "Secret", secretName)
		return nil
	}
	pw := string(cred.Data["WRITABLE_PASSWORD"])
	if pw == "" {
		return nil
	}
	return &mysqlConnInfo{
		Host:     fmt.Sprintf("%s.%s.svc.cluster.local", actual.PrimaryServiceName(), actual.Namespace),
		Port:     "3306",
		User:     "moco-writable",
		Database: "wandb_local",
		Password: pw,
	}
}

func ReadState(
	ctx context.Context,
	k8sClient client.Client,
	db *apiv2.MySQLInstance,
) ([]metav1.Condition, *corev1.LocalObjectReference) {
	ctx, _ = logx.WithSlog(ctx, logx.Mysql)

	var actual = &mocov1beta2.MySQLCluster{}
	conditions := make([]metav1.Condition, 0)
	nsnBuilder := createNsNameBuilder(client.ObjectKeyFromObject(db))

	found, err := ctrlcommon.GetResource(
		ctx, k8sClient, nsnBuilder.ClusterNsName(), ResourceTypeName, actual,
	)
	if err != nil {
		return []metav1.Condition{
			{
				Type:   MySQLCustomResourceType,
				Status: metav1.ConditionUnknown,
				Reason: ctrlcommon.ApiErrorReason,
			},
		}, nil
	}
	if !found {
		return conditions, nil
	}

	connInfo := readConnectionDetails(ctx, k8sClient, actual)
	if connInfo == nil {
		return []metav1.Condition{{
			Type:   MySQLConnectionInfoType,
			Status: metav1.ConditionFalse,
			Reason: ctrlcommon.NoResourceReason,
		}}, nil
	}
	connection, err := writeMySQLConnInfo(ctx, k8sClient, db, nsnBuilder, connInfo)
	if err != nil {
		return []metav1.Condition{{
			Type:   MySQLConnectionInfoType,
			Status: metav1.ConditionUnknown,
			Reason: ctrlcommon.ApiErrorReason,
		}}, nil
	}

	conditions = append(conditions, metav1.Condition{
		Type:   MySQLConnectionInfoType,
		Status: metav1.ConditionTrue,
		Reason: ctrlcommon.ResourceExistsReason,
	})
	conditions = append(conditions, computeMySQLReportedReadyCondition(ctx, actual)...)
	return conditions, connection
}

func computeMySQLReportedReadyCondition(_ context.Context, clusterCR *mocov1beta2.MySQLCluster) []metav1.Condition {
	if clusterCR == nil {
		return []metav1.Condition{}
	}
	for _, c := range clusterCR.Status.Conditions {
		if c.Type == "Healthy" && c.Status == metav1.ConditionTrue {
			return []metav1.Condition{{Type: MySQLReportedReadyType, Status: metav1.ConditionTrue, Reason: "Online"}}
		}
	}
	return []metav1.Condition{{Type: MySQLReportedReadyType, Status: metav1.ConditionFalse, Reason: "NotReady"}}
}
