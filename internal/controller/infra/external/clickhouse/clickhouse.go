package clickhouse

import (
	"context"
	"fmt"

	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/infra/external"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const ConnectionSecretName = "wandb-clickhouse-connection"

func ConnectionSecretNameFor(key string) string {
	if key == "" || key == apiv2.DefaultInstanceName {
		return ConnectionSecretName
	}
	return fmt.Sprintf("%s-%s", ConnectionSecretName, key)
}

func Fields(spec *apiv2.ClickHouseConnection) map[string]apiv2.ValueOrSecret {
	if spec == nil {
		return nil
	}
	return map[string]apiv2.ValueOrSecret{
		"url":         spec.URL,
		"Host":        spec.Host,
		"HTTPPort":    spec.HTTPPort,
		"TCPPort":     spec.TCPPort,
		"User":        spec.Username,
		"Password":    spec.Password,
		"Database":    spec.Database,
		"Replicated":  spec.Replicated,
		"ClusterName": spec.ClusterName,
	}
}

func WriteState(
	ctx context.Context,
	c client.Client,
	obj *apiv2.ClickHouseInstance,
) []metav1.Condition {
	logger := ctrl.LoggerFrom(ctx)
	data, err := external.ResolveFields(ctx, c, obj.Namespace, obj.Spec.External)
	if err != nil {
		logger.Error(err, "failed to resolve external clickhouse fields")
		return []metav1.Condition{{
			Type:   "Reconciled",
			Status: metav1.ConditionFalse,
			Reason: "ApiError",
		}}
	}

	nsName := types.NamespacedName{Namespace: obj.Namespace, Name: ConnectionSecretNameFor(obj.Spec.Key)}
	return external.WriteConnectionSecret(ctx, c, obj, nsName, data)
}

func ReadState(
	ctx context.Context,
	c client.Client,
	obj *apiv2.ClickHouseInstance,
	newConditions []metav1.Condition,
) ([]metav1.Condition, *apiv2.ClickHouseConnection) {
	nsName := types.NamespacedName{Namespace: obj.Namespace, Name: ConnectionSecretNameFor(obj.Spec.Key)}
	secret, conditions, found := external.ReadConnectionSecret(ctx, c, nsName, newConditions)
	if !found {
		return conditions, nil
	}

	conn := &apiv2.ClickHouseConnection{
		URL:      apiv2.ValueFromSecret(nsName.Name, "url", false),
		Host:     apiv2.ValueFromSecret(nsName.Name, "Host", false),
		HTTPPort: apiv2.ValueFromSecret(nsName.Name, "HTTPPort", false),
		TCPPort:  apiv2.ValueFromSecret(nsName.Name, "TCPPort", false),
		Username: apiv2.ValueFromSecret(nsName.Name, "User", false),
		Password: apiv2.ValueFromSecret(nsName.Name, "Password", false),
		Database: apiv2.ValueFromSecret(nsName.Name, "Database", false),
	}

	// Topology is optional for an external ClickHouse: the field is left unset
	// when the user declared nothing, so consumers fall back to their own default
	// instead of mounting a key that isn't there.
	if _, ok := secret.Data["Replicated"]; ok {
		conn.Replicated = apiv2.ValueFromSecret(nsName.Name, "Replicated", false)
	}
	if _, ok := secret.Data["ClusterName"]; ok {
		conn.ClusterName = apiv2.ValueFromSecret(nsName.Name, "ClusterName", false)
	}

	return conditions, conn
}
