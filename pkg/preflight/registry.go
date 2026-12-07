package preflight

import (
	"slices"

	apiv2 "github.com/wandb/operator/api/v2"
)

const (
	ExternalMysqlCheck       = "externalMysqlCheck"
	ExternalRedisCheck       = "externalRedisCheck"
	ExternalClickHouseCheck  = "externalClickHouseCheck"
	ExternalObjectStoreCheck = "externalObjectStoreCheck"

	ManagedMysqlAPIsCheck       = "managedMysqlApisCheck"
	ManagedRedisAPIsCheck       = "managedRedisApisCheck"
	ManagedObjectStoreAPIsCheck = "managedObjectStoreApisCheck"
	ManagedClickHouseAPIsCheck  = "managedClickHouseApisCheck"

	ProxyCheck                                   = "proxyCheck"
	CustomCACertsCheck                           = "customCACertsCheck"
	ServerManifestCheck                          = "serverManifestCheck"
	ReferencedSecretsCheck                       = "referencedSecretsCheck"
	ImagePullSecretsCheck                        = "imagePullSecretsCheck"
	CACertsConfigMapCheck                        = "caCertsConfigMapCheck"
	WandbExistingServiceAccountCheck             = "wandbExistingServiceAccountCheck"
	ManagedClickHouseExistingServiceAccountCheck = "managedClickHouseExistingServiceAccountCheck"
	ManagedKafkaExistingServiceAccountCheck      = "managedKafkaExistingServiceAccountCheck"
	ExistingTLSSecretCheck                       = "existingTLSSecretCheck"
	CertManagerIssuerCheck                       = "certManagerIssuerCheck"
	ManagedIngressResourceCheck                  = "managedIngressResourceCheck"
	ExistingIngressResourceCheck                 = "existingIngressResourceCheck"
	ExistingGatewayResourceCheck                 = "existingGatewayResourceCheck"
	HelmApplyModeCheck                           = "helmApplyModeCheck"
	ClickHouseIntentCheck                        = "clickHouseIntentCheck"
	HostnameAndReapplySafetyCheck                = "hostnameAndReapplySafetyCheck"
	LegacySettingsParityCheck                    = "legacySettingsParityCheck"
	LegacyCRTakeoverCheck                        = "legacyCRTakeoverCheck"
	MigrationJobHealthCheck                      = "migrationJobHealthCheck"
	ConvertedSecretDriftCheck                    = "convertedSecretDriftCheck"

	ClusterCapacityCheck        = "clusterCapacityCheck"
	ExternalMysqlInClusterCheck = "externalMysqlInClusterCheck"
)

var Checks = map[string]Check{
	ExternalMysqlCheck: typedCheck(ExternalMysqlCheck, "spec.mysql.*.externalMysql",
		TypeConnection, []ResourceReq{ReqReadOnly}, RunExternalMysqlCheck),
	ExternalRedisCheck: typedCheck(ExternalRedisCheck, "spec.redis.*.externalRedis",
		TypeConnection, []ResourceReq{ReqReadOnly}, RunExternalRedisCheck),
	ExternalClickHouseCheck: typedCheck(ExternalClickHouseCheck, "spec.clickhouse.*.externalClickhouse",
		TypeConnection, []ResourceReq{ReqReadOnly}, RunExternalClickHouseCheck),
	ExternalObjectStoreCheck: typedCheck(ExternalObjectStoreCheck, "spec.objectStore.*.externalObjectStore",
		TypeConnection, []ResourceReq{ReqReadOnly}, RunExternalObjectStoreCheck),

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
	ReferencedSecretsCheck: typedCheck(ReferencedSecretsCheck, "spec",
		TypeCluster, []ResourceReq{ReqReadOnly}, RunReferencedSecretsCheck),
	ImagePullSecretsCheck: typedCheck(ImagePullSecretsCheck, "spec.global.imagePullSecrets",
		TypeCluster, []ResourceReq{ReqReadOnly}, RunImagePullSecretsCheck),
	CACertsConfigMapCheck: typedCheck(CACertsConfigMapCheck, "spec.global.caCertsConfigMap",
		TypeCluster, []ResourceReq{ReqReadOnly}, RunCACertsConfigMapCheck),
	WandbExistingServiceAccountCheck: typedVariantCheck(
		WandbExistingServiceAccountCheck,
		"spec.wandb.serviceAccount",
		TypeCluster,
		[]ResourceReq{ReqReadOnly},
		CheckVariant{Group: VariantGroupWandbServiceAccount, Name: VariantServiceAccountExisting},
		func(spec *apiv2.ServiceAccountSpec) bool { return usesExistingServiceAccount(spec.Create) },
		RunWandbExistingServiceAccountCheck,
	),
	ManagedClickHouseExistingServiceAccountCheck: typedVariantCheck(
		ManagedClickHouseExistingServiceAccountCheck,
		"spec.clickhouse.*.managedClickhouse",
		TypeCluster,
		[]ResourceReq{ReqReadOnly},
		CheckVariant{Group: VariantGroupManagedClickHouseServiceAccount, Name: VariantServiceAccountExisting},
		func(spec *apiv2.ManagedClickHouseSpec) bool {
			return usesExistingServiceAccount(spec.ServiceAccount.Create)
		},
		RunManagedClickHouseExistingServiceAccountCheck,
	),
	ManagedKafkaExistingServiceAccountCheck: typedVariantCheck(
		ManagedKafkaExistingServiceAccountCheck,
		"spec.kafka.managedKafka",
		TypeCluster,
		[]ResourceReq{ReqReadOnly},
		CheckVariant{Group: VariantGroupManagedKafkaServiceAccount, Name: VariantServiceAccountExisting},
		func(spec *apiv2.ManagedKafkaSpec) bool { return usesExistingServiceAccount(spec.ServiceAccount.Create) },
		RunManagedKafkaExistingServiceAccountCheck,
	),
	ExistingTLSSecretCheck: typedVariantCheck(
		ExistingTLSSecretCheck,
		"spec",
		TypeCluster,
		[]ResourceReq{ReqReadOnly},
		CheckVariant{Group: VariantGroupNetworkingTLS, Name: VariantNetworkingTLSExistingSecret},
		func(spec *apiv2.WeightsAndBiasesSpec) bool {
			return spec.Networking.TLS != nil &&
				spec.Networking.TLS.CertManager == nil &&
				spec.Networking.TLS.SecretName != ""
		},
		RunExistingTLSSecretCheck,
	),
	CertManagerIssuerCheck: typedVariantCheck(
		CertManagerIssuerCheck,
		"spec",
		TypeCluster,
		[]ResourceReq{ReqReadOnly},
		CheckVariant{Group: VariantGroupNetworkingTLS, Name: VariantNetworkingTLSCertManagerIssuer},
		func(spec *apiv2.WeightsAndBiasesSpec) bool {
			return spec.Networking.TLS != nil &&
				spec.Networking.TLS.CertManager != nil &&
				spec.Networking.TLS.CertManager.Issuer != "" &&
				spec.Networking.TLS.CertManager.ClusterIssuer == ""
		},
		RunCertManagerIssuerCheck,
	),
	ManagedIngressResourceCheck: typedVariantCheck(
		ManagedIngressResourceCheck,
		"spec",
		TypeCluster,
		[]ResourceReq{ReqReadOnly},
		CheckVariant{Group: VariantGroupNetworking, Name: VariantNetworkingManagedIngress},
		func(spec *apiv2.WeightsAndBiasesSpec) bool {
			return spec.Networking.Mode == apiv2.NetworkingModeIngress &&
				(spec.Networking.Ingress == nil || spec.Networking.Ingress.Managed == nil ||
					*spec.Networking.Ingress.Managed)
		},
		RunManagedIngressResourceCheck,
	),
	ExistingIngressResourceCheck: typedVariantCheck(
		ExistingIngressResourceCheck,
		"spec",
		TypeCluster,
		[]ResourceReq{ReqReadOnly},
		CheckVariant{Group: VariantGroupNetworking, Name: VariantNetworkingExistingIngress},
		func(spec *apiv2.WeightsAndBiasesSpec) bool {
			return spec.Networking.Mode == apiv2.NetworkingModeIngress &&
				spec.Networking.Ingress != nil &&
				spec.Networking.Ingress.Managed != nil &&
				!*spec.Networking.Ingress.Managed
		},
		RunExistingIngressResourceCheck,
	),
	ExistingGatewayResourceCheck: typedVariantCheck(
		ExistingGatewayResourceCheck,
		"spec",
		TypeCluster,
		[]ResourceReq{ReqReadOnly},
		CheckVariant{Group: VariantGroupNetworking, Name: VariantNetworkingExistingGateway},
		func(spec *apiv2.WeightsAndBiasesSpec) bool {
			return spec.Networking.Mode == apiv2.NetworkingModeGatewayAPI &&
				spec.Networking.GatewayAPI != nil &&
				!spec.Networking.GatewayAPI.Gateway.Managed
		},
		RunExistingGatewayResourceCheck,
	),
	HelmApplyModeCheck: typedCheck(
		HelmApplyModeCheck,
		"spec",
		TypeCluster,
		[]ResourceReq{ReqReadOnly},
		RunHelmApplyModeCheck,
	),
	ClickHouseIntentCheck: typedCheck(
		ClickHouseIntentCheck,
		"spec",
		TypeCluster,
		[]ResourceReq{ReqReadOnly},
		RunClickHouseIntentCheck,
	),
	HostnameAndReapplySafetyCheck: typedCheck(
		HostnameAndReapplySafetyCheck,
		"spec",
		TypeCluster,
		[]ResourceReq{ReqReadOnly},
		RunHostnameAndReapplySafetyCheck,
	),
	LegacySettingsParityCheck: typedCheck(
		LegacySettingsParityCheck,
		"spec",
		TypeCluster,
		[]ResourceReq{ReqReadOnly},
		RunLegacySettingsParityCheck,
	),
	LegacyCRTakeoverCheck: typedCheck(
		LegacyCRTakeoverCheck,
		"spec",
		TypeCluster,
		[]ResourceReq{ReqReadOnly},
		RunLegacyCRTakeoverCheck,
	),
	MigrationJobHealthCheck: typedCheck(
		MigrationJobHealthCheck,
		"spec",
		TypeCluster,
		[]ResourceReq{ReqReadOnly},
		RunMigrationJobHealthCheck,
	),
	ConvertedSecretDriftCheck: typedCheck(
		ConvertedSecretDriftCheck,
		"spec",
		TypeCluster,
		[]ResourceReq{ReqReadOnly},
		RunConvertedSecretDriftCheck,
	),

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
