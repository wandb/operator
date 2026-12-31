package sizing

import (
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/pkg/wandb/manifest"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

func TestEstimateDemandAppliesManagedBackendDefaults(t *testing.T) {
	serverManifest := manifest.Manifest{
		Mysql:            defaultInfraSizing("1", 2),
		Redis:            defaultInfraSizing("500m", 1),
		Clickhouse:       defaultInfraSizing("2", 2),
		ClickhouseKeeper: defaultInfraSizing("250m", 3),
		Bucket:           defaultInfraSizing("750m", 4),
		Kafka: manifest.KafkaConfig{Sizing: map[apiv2.Size]manifest.KafkaSizingConfig{
			apiv2.SizeSmall: {Replicas: 2, Resources: cpuResources("1500m")},
		}},
	}
	demand := demandByComponent(EstimateDemand(&apiv2.WeightsAndBiases{
		Spec: apiv2.WeightsAndBiasesSpec{Size: apiv2.SizeSmall},
	}, serverManifest))

	for component, replicas := range map[string]int32{
		"mysql/default":             2,
		"redis/default":             3,
		"redis/default/sentinel":    3,
		"clickhouse/default":        2,
		"clickhouse/default/keeper": 3,
		"objectstore/default":       4,
		"kafka":                     2,
	} {
		got, ok := demand[component]
		if !ok {
			t.Errorf("demand omits admission-defaulted component %q", component)
			continue
		}
		if got.Replicas != replicas {
			t.Errorf("%s replicas = %d, want %d", component, got.Replicas, replicas)
		}
	}
}

func TestEstimateDemandCountsDistinctRedisAndSentinelResources(t *testing.T) {
	demand := demandByComponent(EstimateDemand(&apiv2.WeightsAndBiases{Spec: apiv2.WeightsAndBiasesSpec{
		Size: apiv2.SizeSmall,
		Redis: map[string]apiv2.RedisSpec{
			"cache": {ManagedRedis: &apiv2.ManagedRedisSpec{
				Config: apiv2.RedisConfig{Resources: *cpuResources("2")},
				Sentinel: apiv2.RedisSentinelSpec{Enabled: true, Config: apiv2.RedisSentinelConfig{
					Resources: *cpuResources("500m"),
				}},
			}},
		},
	}}, manifest.Manifest{}))

	redis := demand["redis/cache"]
	sentinel := demand["redis/cache/sentinel"]
	if redis.Replicas != 3 || redis.CPU.MilliValue() != 2000 {
		t.Errorf("Redis demand = %d replicas at %dm, want 3 at 2000m", redis.Replicas, redis.CPU.MilliValue())
	}
	if sentinel.Replicas != 3 || sentinel.CPU.MilliValue() != 500 {
		t.Errorf("Sentinel demand = %d replicas at %dm, want 3 at 500m",
			sentinel.Replicas, sentinel.CPU.MilliValue())
	}
}

func defaultInfraSizing(cpu string, replicas int32) map[string]manifest.InfraConfig {
	return map[string]manifest.InfraConfig{apiv2.DefaultInstanceName: {
		Sizing: map[apiv2.Size]manifest.SizingConfig{
			apiv2.SizeSmall: {Replicas: replicas, Resources: cpuResources(cpu)},
		},
	}}
}

func cpuResources(cpu string) *corev1.ResourceRequirements {
	return &corev1.ResourceRequirements{Requests: corev1.ResourceList{
		corev1.ResourceCPU: resource.MustParse(cpu),
	}}
}

func demandByComponent(items []PodDemand) map[string]PodDemand {
	result := make(map[string]PodDemand, len(items))
	for _, item := range items {
		result[item.Component] = item
	}
	return result
}
