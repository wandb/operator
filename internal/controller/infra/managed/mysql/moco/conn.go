package moco

import (
	"context"
	"fmt"
	"net/url"

	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type mysqlConnInfo struct {
	Host     string
	Port     string
	User     string
	Password string
	Database string
}

func (c *mysqlConnInfo) toURL() string {
	password := url.QueryEscape(c.Password)
	return fmt.Sprintf("mysql://%s:%s@%s:%s/%s", c.User, password, c.Host, c.Port, c.Database)
}

func writeMySQLConnInfo(
	ctx context.Context,
	c client.Client,
	db *apiv2.MySQLInstance,
	nsnBuilder *NsNameBuilder,
	connInfo *mysqlConnInfo,
) (*apiv2.MysqlConnection, error) {
	actual := &corev1.Secret{}
	nsName := nsnBuilder.ConnectionNsName()
	urlKey := "url"

	found, err := common.GetResource(ctx, c, nsName, AppConnTypeName, actual)
	if err != nil {
		return nil, err
	}
	if !found {
		actual = nil
	}

	desired := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      nsName.Name,
			Namespace: nsName.Namespace,
		},
		Type: corev1.SecretTypeOpaque,
		StringData: map[string]string{
			urlKey:     connInfo.toURL(),
			"Host":     connInfo.Host,
			"Port":     connInfo.Port,
			"Database": connInfo.Database,
			"Username": connInfo.User,
			"Password": connInfo.Password,
		},
	}

	if err := common.SetInstanceController(db, c.Scheme(), desired); err != nil {
		return nil, err
	}
	if _, err := common.CrudResource(ctx, c, desired, actual); err != nil {
		return nil, err
	}

	return &apiv2.MysqlConnection{
		URL:      apiv2.ValueFromSecret(nsName.Name, urlKey, false),
		Host:     apiv2.ValueFromSecret(nsName.Name, "Host", false),
		Port:     apiv2.ValueFromSecret(nsName.Name, "Port", false),
		Database: apiv2.ValueFromSecret(nsName.Name, "Database", false),
		Username: apiv2.ValueFromSecret(nsName.Name, "Username", false),
		Password: apiv2.ValueFromSecret(nsName.Name, "Password", false),
	}, nil
}
