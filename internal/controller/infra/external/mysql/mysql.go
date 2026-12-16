package mysql

import (
	"context"
	"fmt"
	"net/url"

	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/infra/external"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const ConnectionSecretName = "wandb-mysql-connection"
const caCertPath = "/etc/ssl/certs/mysql_ca.pem"
const sslCertPath = "/etc/ssl/certs/mysql_ssl_cert.pem"
const sslKeyPath = "/etc/ssl/certs/mysql_ssl_key.pem"

// ConnectionSecretNameFor returns the connection secret name for an instance. The
// reserved default instance keeps the historical name for backward
// compatibility; other instances are suffixed with their key.
func ConnectionSecretNameFor(key string) string {
	if key == "" || key == apiv2.DefaultInstanceName {
		return ConnectionSecretName
	}
	return fmt.Sprintf("%s-%s", ConnectionSecretName, key)
}

func Fields(spec *apiv2.MysqlConnection) map[string]apiv2.ValueOrSecret {
	return map[string]apiv2.ValueOrSecret{
		"Host":     spec.Host,
		"Port":     spec.Port,
		"Database": spec.Database,
		"Username": spec.Username,
		"Password": spec.Password,
		"Tls":      spec.Tls,
		"SslCa":    spec.SslCa,
		"SslCert":  spec.SslCert,
		"SslKey":   spec.SslKey,
	}
}

func WriteState(ctx context.Context, c client.Client, db *apiv2.MySQLInstance) []metav1.Condition {
	data, err := external.ResolveFields(ctx, c, db.Namespace, db.Spec.External)
	if err != nil {
		ctrl.LoggerFrom(ctx).Error(err, "failed to resolve external mysql fields")
		return []metav1.Condition{{
			Type:   "Reconciled",
			Status: metav1.ConditionFalse,
			Reason: "ApiError",
		}}
	}

	dbUrl := url.URL{
		Scheme: "mysql",
		Host:   fmt.Sprintf("%s:%s", data["Host"], data["Port"]),
		User:   url.UserPassword(data["Username"], data["Password"]),
		Path:   data["Database"],
	}
	values := dbUrl.Query()
	if tls, ok := data["Tls"]; ok {
		values.Set("tls", tls)
	}
	if _, ok := data["SslCa"]; ok {
		if values.Get("tls") == "" {
			values.Set("tls", "custom")
		}
		values.Set("ssl-ca", caCertPath)
	}
	if _, ok := data["SslCert"]; ok {
		values.Set("ssl-cert", sslCertPath)
	}
	if _, ok := data["SslKey"]; ok {
		values.Set("ssl-key", sslKeyPath)
	}
	dbUrl.RawQuery = values.Encode()

	data["url"] = dbUrl.String()

	nsName := types.NamespacedName{Namespace: db.Namespace, Name: ConnectionSecretNameFor(db.Spec.Key)}
	return external.WriteConnectionSecret(ctx, c, db, nsName, data)
}

func ReadState(
	ctx context.Context,
	c client.Client,
	namespace string,
	key string,
	newConditions []metav1.Condition,
) ([]metav1.Condition, *corev1.LocalObjectReference) {
	nsName := types.NamespacedName{Namespace: namespace, Name: ConnectionSecretNameFor(key)}
	_, conditions, found := external.ReadConnectionSecret(ctx, c, nsName, newConditions)
	if !found {
		return conditions, nil
	}

	return conditions, &corev1.LocalObjectReference{Name: nsName.Name}
}
