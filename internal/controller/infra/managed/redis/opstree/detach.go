package opstree

import (
	"context"

	"github.com/wandb/operator/internal/controller/common"
	redisv1beta2 "github.com/wandb/operator/pkg/vendored/redis-operator/redis/v1beta2"
	redisreplicationv1beta2 "github.com/wandb/operator/pkg/vendored/redis-operator/redisreplication/v1beta2"
	redissentinelv1beta2 "github.com/wandb/operator/pkg/vendored/redis-operator/redissentinel/v1beta2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func CheckDetached(
	ctx context.Context,
	cl client.Client,
	specNamespacedName types.NamespacedName,
	wandbUID types.UID,
) []metav1.Condition {
	nsnBuilder := createNsNameBuilder(specNamespacedName)
	actual := &redisv1beta2.Redis{}
	found, err := common.GetResource(ctx, cl, nsnBuilder.StandaloneNsName(), StandaloneType, actual)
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
	wandbOwner client.Object,
) error {
	n := createNsNameBuilder(specNamespacedName)
	redis := &redisv1beta2.Redis{}
	sentinel := &redissentinelv1beta2.RedisSentinel{}
	replicas := &redisreplicationv1beta2.RedisReplication{}
	return common.DetachResources(ctx, cl, wandbOwner,
		common.DetachTarget{
			Key: n.StandaloneNsName(), Object: redis,
			Component: RedisModuleName, MarkAccount: true,
			AccountNames: func() []string { return []string{ptr.Deref(redis.Spec.ServiceAccountName, "")} },
		},
		common.DetachTarget{
			Key: n.SentinelNsName(), Object: sentinel,
			Component: RedisModuleName, MarkAccount: true,
			AccountNames: func() []string { return []string{ptr.Deref(sentinel.Spec.ServiceAccountName, "")} },
		},
		common.DetachTarget{
			Key: n.ReplicationNsName(), Object: replicas,
			Component: RedisModuleName, MarkAccount: true,
			AccountNames: func() []string { return []string{ptr.Deref(replicas.Spec.ServiceAccountName, "")} },
		},
		common.DetachTarget{Key: n.ConnectionNsName(), Object: &corev1.Secret{}},
	)
}
