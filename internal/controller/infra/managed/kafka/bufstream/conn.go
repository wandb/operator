package bufstream

import (
	"context"
	"fmt"
	"strconv"

	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type kafkaConnInfo struct {
	Host string
	Port string
}

func (c *kafkaConnInfo) toURL() string {
	return fmt.Sprintf("kafka://%s:%s", c.Host, c.Port)
}

func readConnectionDetails(nsnBuilder *NsNameBuilder) *kafkaConnInfo {
	return &kafkaConnInfo{
		Host: nsnBuilder.BufstreamHost(),
		Port: strconv.Itoa(KafkaListenerPort),
	}
}

func writeKafkaConnInfo(
	ctx context.Context,
	cl client.Client,
	instance *apiv2.BufstreamInstance,
	nsnBuilder *NsNameBuilder,
	connInfo *kafkaConnInfo,
) (*apiv2.KafkaConnection, error) {
	actual := &corev1.Secret{}
	nsName := nsnBuilder.ConnectionNsName()
	urlKey := "url"

	found, err := common.GetResource(ctx, cl, nsName, AppConnTypeName, actual)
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
			urlKey: connInfo.toURL(),
			"Host": connInfo.Host,
			"Port": connInfo.Port,
		},
	}

	if err := common.SetInstanceController(instance, cl.Scheme(), desired); err != nil {
		return nil, err
	}
	if _, err := common.CrudResource(ctx, cl, desired, actual); err != nil {
		return nil, err
	}

	return &apiv2.KafkaConnection{
		URL:            apiv2.ValueFromSecret(nsName.Name, urlKey, false),
		Host:           apiv2.ValueFromSecret(nsName.Name, "Host", false),
		Port:           apiv2.ValueFromSecret(nsName.Name, "Port", false),
		BrokerEndpoint: apiv2.ValueFromSecret(nsName.Name, "Host", false),
	}, nil
}
