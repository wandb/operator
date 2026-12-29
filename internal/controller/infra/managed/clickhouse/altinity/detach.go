package altinity

import (
	"context"

	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity/keeper"
	chkv1 "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse-keeper.altinity.com/v1"
	chiv1 "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse.altinity.com/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func CheckDetached(
	ctx context.Context,
	cl client.Client,
	specNamespacedName types.NamespacedName,
	wandbUID types.UID,
) []metav1.Condition {
	nsnBuilder := createNsNameBuilder(specNamespacedName)
	actual := &chiv1.ClickHouseInstallation{}
	found, err := common.GetResource(ctx, cl, nsnBuilder.InstallationNsName(), ResourceTypeName, actual)
	if err != nil || !found {
		return nil
	}
	if !common.IsDetached(actual, wandbUID) {
		return nil
	}
	return nil
}

func DetachFinalizer(
	ctx context.Context,
	cl client.Client,
	specNamespacedName types.NamespacedName,
	keeperKey types.NamespacedName,
	wandbOwner client.Object,
) error {
	n := createNsNameBuilder(specNamespacedName)
	chk := &chkv1.ClickHouseKeeperInstallation{}
	chi := &chiv1.ClickHouseInstallation{}
	return common.DetachResources(ctx, cl, wandbOwner,
		common.DetachTarget{
			Key: keeperKey, Object: chk,
			Component: keeper.KeeperModuleName, MarkAccount: true,
			AccountNames: func() []string { return templateAccounts(chk.Spec.Templates) },
		},
		common.DetachTarget{
			Key: n.InstallationNsName(), Object: chi,
			Component:    ClickhouseModuleName,
			AccountNames: func() []string { return templateAccounts(chi.Spec.Templates) },
		},
		common.DetachTarget{Key: n.ConnectionNsName(), Object: &corev1.Secret{}},
	)
}

func templateAccounts(templates *chiv1.Templates) []string {
	if templates == nil {
		return nil
	}
	var names []string
	for _, pod := range templates.PodTemplates {
		names = append(names, pod.Spec.ServiceAccountName)
	}
	return names
}
