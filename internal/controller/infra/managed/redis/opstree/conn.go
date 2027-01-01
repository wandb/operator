package opstree

import (
	"fmt"
	"net/url"

	redisv1beta2 "github.com/wandb/operator/pkg/vendored/redis-operator/redis/v1beta2"
	redissentinelv1beta2 "github.com/wandb/operator/pkg/vendored/redis-operator/redissentinel/v1beta2"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func readStandaloneConnectionDetails(standaloneActual *redisv1beta2.Redis) *redisConnInfo {
	redisHost := fmt.Sprintf("%s.%s.svc.cluster.local", standaloneActual.Name, standaloneActual.GetNamespace())
	redisPort := "6379"

	return &redisConnInfo{
		Host: redisHost,
		Port: redisPort,
	}
}

func readSentinelConnectionDetails(sentinelActual *redissentinelv1beta2.RedisSentinel) *redisConnInfo {
	sentinelHost := fmt.Sprintf("%s-sentinel.%s.svc.cluster.local", sentinelActual.Name, sentinelActual.GetNamespace())
	sentinelPort := "26379"
	masterName := DefaultSentinelGroup
	if cfg := sentinelActual.Spec.RedisSentinelConfig; cfg != nil && cfg.MasterGroupName != "" {
		masterName = cfg.MasterGroupName
	}

	return &redisConnInfo{
		SentinelHost:   sentinelHost,
		SentinelPort:   sentinelPort,
		SentinelMaster: masterName,
	}
}

// ConnectionData is published only after the provider identity is verified.
func ConnectionData(obj client.Object) map[string]string {
	var info *redisConnInfo
	switch root := obj.(type) {
	case *redisv1beta2.Redis:
		info = readStandaloneConnectionDetails(root)
	case *redissentinelv1beta2.RedisSentinel:
		info = readSentinelConnectionDetails(root)
	default:
		return nil
	}
	return map[string]string{"url": info.toURL(), "Host": info.Host, "Port": info.Port}
}

type redisConnInfo struct {
	Host           string
	Port           string
	SentinelHost   string
	SentinelPort   string
	SentinelMaster string
}

func (c *redisConnInfo) toURL() string {
	if c.SentinelHost != "" {
		return fmt.Sprintf("redis://%s:%s?master=%s", c.SentinelHost, c.SentinelPort, url.QueryEscape(c.SentinelMaster))
	}
	return fmt.Sprintf("redis://%s:%s", c.Host, c.Port)
}
