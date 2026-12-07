package preflight

import "slices"

const (
	ExternalMysqlCheck                   = "externalMysqlCheck"
	ExternalRedisCheck                   = "externalRedisCheck"
	ExternalClickHouseNonReplicatedCheck = "externalClickHouseNonReplicatedCheck"
	ExternalClickHouseReplicatedCheck    = "externalClickHouseReplicatedCheck"
	ExternalObjectStoreS3Check           = "externalObjectStoreS3Check"
	ExternalObjectStoreGCSCheck          = "externalObjectStoreGCSCheck"
	ExternalObjectStoreAzureCheck        = "externalObjectStoreAzureCheck"

	// ExternalObjectStoreCheck is the retired combined check name, retained for API compatibility
	// and as an operator skip-annotation alias.
	ExternalObjectStoreCheck = "externalObjectStoreCheck"

	ManagedMysqlAPIsCheck           = "managedMysqlApisCheck"
	ManagedRedisStandaloneAPIsCheck = "managedRedisStandaloneApisCheck"
	ManagedRedisSentinelAPIsCheck   = "managedRedisSentinelApisCheck"
	ManagedObjectStoreAPIsCheck     = "managedObjectStoreApisCheck"
	ManagedClickHouseAPIsCheck      = "managedClickHouseApisCheck"
	// ExternalClickHouseCheck is the retired combined check name, retained for API compatibility
	// and as an operator skip-annotation alias.
	ExternalClickHouseCheck = "externalClickHouseCheck"

	MysqlBackendSelectionCheck         = "mysqlBackendSelectionCheck"
	RedisBackendSelectionCheck         = "redisBackendSelectionCheck"
	ObjectStoreBackendSelectionCheck   = "objectStoreBackendSelectionCheck"
	ClickHouseBackendSelectionCheck    = "clickHouseBackendSelectionCheck"
	NetworkingSelectionCheck           = "networkingSelectionCheck"
	NetworkingTLSSelectionCheck        = "networkingTLSSelectionCheck"
	EmailSelectionCheck                = "emailSelectionCheck"
	HostnameConfigurationCheck         = "hostnameConfigurationCheck"
	OptionalComponentConsistencyCheck = "optionalComponentConsistencyCheck"
	FeatureAvailabilityNoticeCheck     = "featureAvailabilityNoticeCheck"
)

	ClusterCapacityCheck         = "clusterCapacityCheck"
	ExternalMysqlInClusterCheck  = "externalMysqlInClusterCheck"
	KubernetesCompatibilityCheck = "kubernetesCompatibilityCheck"
	CertManagerAPIsCheck         = "certManagerAPIsCheck"
	GatewayAPIsCheck             = "gatewayAPIsCheck"
const (
	WandbServiceAccountSelectionCheck             = "wandbServiceAccountSelectionCheck"
	ManagedClickHouseServiceAccountSelectionCheck = "managedClickHouseServiceAccountSelectionCheck"
	ManagedKafkaServiceAccountSelectionCheck      = "managedKafkaServiceAccountSelectionCheck"
)

var Checks = map[string]Check{
	MysqlBackendSelectionCheck: typedCheck(MysqlBackendSelectionCheck, "spec",
		TypeStatic, []ResourceReq{ReqReadOnly}, RunMysqlBackendSelectionCheck),
	RedisBackendSelectionCheck: typedCheck(RedisBackendSelectionCheck, "spec",
		TypeStatic, []ResourceReq{ReqReadOnly}, RunRedisBackendSelectionCheck),
	ObjectStoreBackendSelectionCheck: typedCheck(ObjectStoreBackendSelectionCheck, "spec",
		TypeStatic, []ResourceReq{ReqReadOnly}, RunObjectStoreBackendSelectionCheck),
	ClickHouseBackendSelectionCheck: typedCheck(ClickHouseBackendSelectionCheck, "spec",
		TypeStatic, []ResourceReq{ReqReadOnly}, RunClickHouseBackendSelectionCheck),
	NetworkingSelectionCheck: typedCheck(NetworkingSelectionCheck, "spec",
		TypeStatic, []ResourceReq{ReqReadOnly}, RunNetworkingSelectionCheck),
	NetworkingTLSSelectionCheck: typedCheck(NetworkingTLSSelectionCheck, "spec",
		TypeStatic, []ResourceReq{ReqReadOnly}, RunNetworkingTLSSelectionCheck),
	WandbServiceAccountSelectionCheck: typedCheck(WandbServiceAccountSelectionCheck, "spec",
		TypeStatic, []ResourceReq{ReqReadOnly}, RunWandbServiceAccountSelectionCheck),
	ManagedClickHouseServiceAccountSelectionCheck: typedCheck(ManagedClickHouseServiceAccountSelectionCheck, "spec",
		TypeStatic, []ResourceReq{ReqReadOnly}, RunManagedClickHouseServiceAccountSelectionCheck),
	ManagedKafkaServiceAccountSelectionCheck: typedCheck(ManagedKafkaServiceAccountSelectionCheck, "spec",
		TypeStatic, []ResourceReq{ReqReadOnly}, RunManagedKafkaServiceAccountSelectionCheck),
	EmailSelectionCheck: typedCheck(EmailSelectionCheck, "spec",
		TypeStatic, []ResourceReq{ReqReadOnly}, RunEmailSelectionCheck),
	HostnameConfigurationCheck: typedCheck(HostnameConfigurationCheck, "spec",
		TypeStatic, []ResourceReq{ReqReadOnly}, RunHostnameConfigurationCheck),
	OptionalComponentConsistencyCheck: typedCheck(OptionalComponentConsistencyCheck, "spec",
		TypeStatic, []ResourceReq{ReqReadOnly}, RunOptionalComponentConsistencyCheck),
	FeatureAvailabilityNoticeCheck: typedCheck(FeatureAvailabilityNoticeCheck, "spec",
		TypeStatic, []ResourceReq{ReqReadOnly}, RunFeatureAvailabilityNoticeCheck),

	ExternalMysqlCheck: typedCheck(ExternalMysqlCheck, "spec.mysql.*.externalMysql",
		TypeConnection, []ResourceReq{ReqReadOnly}, RunExternalMysqlCheck),
	ExternalRedisCheck: typedCheck(ExternalRedisCheck, "spec.redis.*.externalRedis",
		TypeConnection, []ResourceReq{ReqReadOnly}, RunExternalRedisCheck),
	ExternalClickHouseNonReplicatedCheck: externalClickHouseVariantCheck(
		ExternalClickHouseNonReplicatedCheck,
		VariantClickHouseExternalNonReplicated,
		RunExternalClickHouseNonReplicatedCheck,
	),
	ExternalClickHouseReplicatedCheck: externalClickHouseVariantCheck(
		ExternalClickHouseReplicatedCheck,
		VariantClickHouseExternalReplicated,
		RunExternalClickHouseReplicatedCheck,
	),
	ExternalObjectStoreS3Check: objectStoreVariantCheck(
		ExternalObjectStoreS3Check,
		VariantObjectStoreExternalS3,
		RunExternalObjectStoreS3Check,
	),
	ExternalObjectStoreGCSCheck: objectStoreVariantCheck(
		ExternalObjectStoreGCSCheck,
		VariantObjectStoreExternalGCS,
		RunExternalObjectStoreGCSCheck,
	),
	ExternalObjectStoreAzureCheck: objectStoreVariantCheck(
		ExternalObjectStoreAzureCheck,
		VariantObjectStoreExternalAzure,
		RunExternalObjectStoreAzureCheck,
	),

	ManagedMysqlAPIsCheck: managedAPIsCheck(ManagedMysqlAPIsCheck, "spec.mysql.*.managedMysql", managedMysqlAPIs),
	ManagedRedisStandaloneAPIsCheck: managedVariantAPIsCheck(
		ManagedRedisStandaloneAPIsCheck,
		"spec.redis.*.managedRedis",
		CheckVariant{Group: VariantGroupRedisBackend, Name: VariantRedisManagedStandalone},
		managedRedisStandaloneSelected,
		managedRedisStandaloneAPIs,
	),
	ManagedRedisSentinelAPIsCheck: managedVariantAPIsCheck(
		ManagedRedisSentinelAPIsCheck,
		"spec.redis.*.managedRedis",
		CheckVariant{Group: VariantGroupRedisBackend, Name: VariantRedisManagedSentinel},
		managedRedisSentinelSelected,
		managedRedisSentinelAPIs,
	),
	ManagedObjectStoreAPIsCheck: managedAPIsCheck(ManagedObjectStoreAPIsCheck, "spec.objectStore.*.managedObjectStore",
		managedObjectStoreAPIs),
	ManagedClickHouseAPIsCheck: managedAPIsCheck(ManagedClickHouseAPIsCheck, "spec.clickhouse.*.managedClickhouse",
		managedClickHouseAPIs),

	// Run before apply by callers that walk the whole registry (wsm). Reconcile doesn't gate on them: the webhook
	// already validates literal proxies, and reconcile loads the manifest itself before anything else.
	ProxyCheck: typedCheck(ProxyCheck, "spec.global.proxy",
		TypeStatic, []ResourceReq{ReqReadOnly}, RunProxyCheck),
	CustomCACertsCheck: typedCheck(CustomCACertsCheck, "spec.global.customCACerts",
		TypeStatic, []ResourceReq{ReqReadOnly}, RunCustomCACertsCheck),
	// Matches "spec" rather than "spec.wandb" so a CR that omits spec.wandb still fails instead of matching nothing.
	ServerManifestCheck: typedCheck(ServerManifestCheck, "spec",
		TypeConnection, []ResourceReq{ReqReadOnly}, RunServerManifestCheck),
	ReleaseCompatibilityCheck: typedCheck(ReleaseCompatibilityCheck, "spec",
		TypeConnection, []ResourceReq{ReqReadOnly}, RunReleaseCompatibilityCheck),
	ObjectStoreClientPathCheck: typedCheck(ObjectStoreClientPathCheck, "spec",
		TypeStatic, []ResourceReq{ReqReadOnly}, RunObjectStoreClientPathCheck),

	// In Cluster Checks
	KubernetesCompatibilityCheck: typedCheck(KubernetesCompatibilityCheck, "spec", TypeCluster,
		[]ResourceReq{ReqReadOnly}, RunKubernetesCompatibilityCheck),
	CertManagerAPIsCheck: typedCheck(CertManagerAPIsCheck, "spec", TypeCluster,
		[]ResourceReq{ReqReadOnly}, RunCertManagerAPIsCheck),
	GatewayAPIsCheck: typedCheck(GatewayAPIsCheck, "spec.networking", TypeCluster,
		[]ResourceReq{ReqReadOnly}, RunGatewayAPIsCheck),
	ClusterCapacityCheck:        withDependsOn(typedCheck(ClusterCapacityCheck, "spec", TypeCluster, []ResourceReq{ReqReadOnly}, RunClusterCapacityCheck), ServerManifestCheck),
	ExternalMysqlInClusterCheck: withCovers(typedCheck(ExternalMysqlInClusterCheck, "spec.mysql.*.externalMysql", TypeCluster, []ResourceReq{ReqResourceCreate}, RunExternalMysqlInClusterCheck), ExternalMysqlCheck),
}

// withDependsOn makes c report SKIPPED unless every named check passes first on the same run.
func withDependsOn(c Check, names ...string) Check {
	c.DependsOn = append(slices.Clone(c.DependsOn), names...)
	return c
}

// withCovers lets c's result stand in for unreachable failures of each named check on the same FieldPath.
func withCovers(c Check, names ...string) Check {
	c.Covers = append(slices.Clone(c.Covers), names...)
	return c
}
