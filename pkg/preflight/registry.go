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
	// ExternalObjectStoreCheck is the retired combined check name, retained for API compatibility and as an operator
	// skip-annotation alias.
	ExternalObjectStoreCheck = "externalObjectStoreCheck"
	// ExternalClickHouseCheck is the retired combined check name, retained for API compatibility and as an operator
	// skip-annotation alias.
	ExternalClickHouseCheck = "externalClickHouseCheck"

	ManagedMysqlAPIsCheck       = "managedMysqlApisCheck"
	ManagedRedisAPIsCheck       = "managedRedisApisCheck"
	ManagedObjectStoreAPIsCheck = "managedObjectStoreApisCheck"
	ManagedClickHouseAPIsCheck  = "managedClickHouseApisCheck"

	ProxyCheck                 = "proxyCheck"
	CustomCACertsCheck         = "customCACertsCheck"
	ServerManifestCheck        = "serverManifestCheck"
	ReleaseCompatibilityCheck  = "releaseCompatibilityCheck"
	ObjectStoreClientPathCheck = "objectStoreClientPathCheck"

	ClusterCapacityCheck        = "clusterCapacityCheck"
	ExternalMysqlInClusterCheck = "externalMysqlInClusterCheck"
)

var Checks = map[string]Check{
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
	ManagedRedisAPIsCheck: managedAPIsCheck(ManagedRedisAPIsCheck, "spec.redis.*.managedRedis", managedRedisAPIs),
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
