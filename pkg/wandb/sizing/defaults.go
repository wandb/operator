package sizing

import apiv2 "github.com/wandb/operator/api/v2"

// ApplyManagedBackendDefaults builds the effective backend selection used by
// admission and capacity estimation before manifest sizing is applied.
func ApplyManagedBackendDefaults(wandb *apiv2.WeightsAndBiases) {
	if wandb == nil {
		return
	}
	if wandb.Spec.Size == "" {
		wandb.Spec.Size = apiv2.SizeDev
	}
	wandb.Spec.Size = wandb.Spec.Size.Canonical()

	if wandb.Spec.MySQL == nil {
		wandb.Spec.MySQL = map[string]apiv2.MySQLSpec{}
	}
	if len(wandb.Spec.MySQL) == 0 {
		wandb.Spec.MySQL[apiv2.DefaultInstanceName] = apiv2.MySQLSpec{
			ManagedMysql: &apiv2.ManagedMysqlSpec{Telemetry: apiv2.Telemetry{Enabled: true}},
		}
	}
	for key, instance := range wandb.Spec.MySQL {
		if instance.ExternalMysql == nil && instance.ManagedMysql == nil {
			instance.ManagedMysql = &apiv2.ManagedMysqlSpec{Telemetry: apiv2.Telemetry{Enabled: true}}
			wandb.Spec.MySQL[key] = instance
		}
	}

	if wandb.Spec.Redis == nil {
		wandb.Spec.Redis = map[string]apiv2.RedisSpec{}
	}
	if len(wandb.Spec.Redis) == 0 {
		wandb.Spec.Redis[apiv2.DefaultInstanceName] = apiv2.RedisSpec{
			ManagedRedis: &apiv2.ManagedRedisSpec{Telemetry: apiv2.Telemetry{Enabled: true}},
		}
	}
	for key, instance := range wandb.Spec.Redis {
		if instance.ExternalRedis == nil && instance.ManagedRedis == nil {
			instance.ManagedRedis = &apiv2.ManagedRedisSpec{Telemetry: apiv2.Telemetry{Enabled: true}}
		}
		if instance.ManagedRedis != nil && wandb.Spec.Size != apiv2.SizeDev {
			instance.ManagedRedis.Sentinel.Enabled = true
		}
		wandb.Spec.Redis[key] = instance
	}

	if wandb.Spec.Kafka.ManagedKafka == nil {
		wandb.Spec.Kafka.ManagedKafka = &apiv2.ManagedKafkaSpec{Telemetry: apiv2.Telemetry{Enabled: true}}
	}

	if wandb.Spec.ObjectStore == nil {
		wandb.Spec.ObjectStore = map[string]apiv2.ObjectStoreSpec{}
	}
	if len(wandb.Spec.ObjectStore) == 0 {
		wandb.Spec.ObjectStore[apiv2.DefaultInstanceName] = apiv2.ObjectStoreSpec{
			ManagedObjectStore: &apiv2.ManagedObjectStoreSpec{Telemetry: apiv2.Telemetry{Enabled: true}},
		}
	}
	for key, instance := range wandb.Spec.ObjectStore {
		if instance.ExternalObjectStore == nil && instance.ManagedObjectStore == nil {
			instance.ManagedObjectStore = &apiv2.ManagedObjectStoreSpec{Telemetry: apiv2.Telemetry{Enabled: true}}
			wandb.Spec.ObjectStore[key] = instance
		}
	}

	if wandb.Spec.ClickHouse == nil {
		wandb.Spec.ClickHouse = map[string]apiv2.ClickHouseSpec{}
	}
	if len(wandb.Spec.ClickHouse) == 0 {
		wandb.Spec.ClickHouse[apiv2.DefaultInstanceName] = apiv2.ClickHouseSpec{
			ManagedClickHouse: &apiv2.ManagedClickHouseSpec{Telemetry: apiv2.Telemetry{Enabled: true}},
		}
	}
	for key, instance := range wandb.Spec.ClickHouse {
		if instance.ExternalClickHouse == nil && instance.ManagedClickHouse == nil {
			instance.ManagedClickHouse = &apiv2.ManagedClickHouseSpec{Telemetry: apiv2.Telemetry{Enabled: true}}
			wandb.Spec.ClickHouse[key] = instance
		}
	}
}
