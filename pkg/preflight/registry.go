package preflight

import (
	"slices"

	apiv2 "github.com/wandb/operator/api/v2"
)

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

	ProxyCheck                                   = "proxyCheck"
	CustomCACertsCheck                           = "customCACertsCheck"
	ServerManifestCheck                          = "serverManifestCheck"
	NamespaceValidationCheck                     = "namespaceValidationCheck"
	CRNameValidationCheck                        = "crNameValidationCheck"
	ReferencedSecretsCheck                       = "referencedSecretsCheck"
	ImagePullSecretsCheck                        = "imagePullSecretsCheck"
	CACertsConfigMapCheck                        = "caCertsConfigMapCheck"
	WandbExistingServiceAccountCheck             = "wandbExistingServiceAccountCheck"
	ManagedClickHouseExistingServiceAccountCheck = "managedClickHouseExistingServiceAccountCheck"
	ManagedKafkaExistingServiceAccountCheck      = "managedKafkaExistingServiceAccountCheck"
	ExistingTLSSecretCheck                       = "existingTLSSecretCheck"
	CertManagerIssuerCheck                       = "certManagerIssuerCheck"
	CertManagerClusterIssuerCheck                = "certManagerClusterIssuerCheck"
	CertManagerControllerCheck                   = "certManagerControllerCheck"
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
	MysqlBackendSelectionCheck                   = "mysqlBackendSelectionCheck"
	RedisBackendSelectionCheck                   = "redisBackendSelectionCheck"
	ObjectStoreBackendSelectionCheck             = "objectStoreBackendSelectionCheck"
	ClickHouseBackendSelectionCheck              = "clickHouseBackendSelectionCheck"
	NetworkingSelectionCheck                     = "networkingSelectionCheck"
	NetworkingTLSSelectionCheck                  = "networkingTLSSelectionCheck"
	EmailSelectionCheck                          = "emailSelectionCheck"
	HostnameConfigurationCheck                   = "hostnameConfigurationCheck"
	OptionalComponentConsistencyCheck            = "optionalComponentConsistencyCheck"
	FeatureAvailabilityNoticeCheck               = "featureAvailabilityNoticeCheck"
	DefaultStorageClassCheck                     = "defaultStorageClassCheck"
	ManagedInfraNamespaceCheck                   = "managedInfraNamespaceCheck"
	ClusterCapacityCheck                         = "clusterCapacityCheck"
	MigrationCapacityCheck                       = "migrationCapacityCheck"
	CRDOwnershipConflictCheck                    = "crdOwnershipConflictCheck"
	NetworkingControllerReadinessCheck           = "networkingControllerReadinessCheck"
	IngressClassValidationCheck                  = "ingressClassValidationCheck"
	GatewayClassValidationCheck                  = "gatewayClassValidationCheck"
	ExternalMysqlInClusterCheck                  = "externalMysqlInClusterCheck"
	ExternalRedisInClusterCheck                  = "externalRedisInClusterCheck"
	KubernetesCompatibilityCheck                 = "kubernetesCompatibilityCheck"
	CertManagerAPIsCheck                         = "certManagerAPIsCheck"
	GatewayAPIsCheck                             = "gatewayAPIsCheck"
	InstallerPermissionsCheck                    = "installerPermissionsCheck"
	StorageProvisioningProbeCheck                = "storageProvisioningProbeCheck"
	ReleaseCompatibilityCheck                    = "releaseCompatibilityCheck"
	ObjectStoreClientPathCheck                   = "objectStoreClientPathCheck"
)

const (
	ExternalClickHouseNonReplicatedInClusterCheck = "externalClickHouseNonReplicatedInClusterCheck"
	ExternalClickHouseReplicatedInClusterCheck    = "externalClickHouseReplicatedInClusterCheck"
	ExternalObjectStoreS3InClusterCheck           = "externalObjectStoreS3InClusterCheck"
	ExternalObjectStoreGCSInClusterCheck          = "externalObjectStoreGCSInClusterCheck"
	ExternalObjectStoreAzureInClusterCheck        = "externalObjectStoreAzureInClusterCheck"
)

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
	NamespaceValidationCheck: typedCheck(NamespaceValidationCheck, "spec",
		TypeStatic, []ResourceReq{ReqReadOnly}, RunNamespaceValidationCheck),
	CRNameValidationCheck: typedCheck(CRNameValidationCheck, "spec",
		TypeStatic, []ResourceReq{ReqReadOnly}, RunCRNameValidationCheck),
	// Matches "spec" rather than "spec.wandb" so a CR that omits spec.wandb still fails instead of matching nothing.
	ServerManifestCheck: typedCheck(ServerManifestCheck, "spec",
		TypeConnection, []ResourceReq{ReqReadOnly}, RunServerManifestCheck),
	ReferencedSecretsCheck: withNamespaceDependency(typedCheck(ReferencedSecretsCheck, "spec",
		TypeCluster, []ResourceReq{ReqReadOnly}, RunReferencedSecretsCheck)),
	ImagePullSecretsCheck: withNamespaceDependency(typedCheck(ImagePullSecretsCheck, "spec.global.imagePullSecrets",
		TypeCluster, []ResourceReq{ReqReadOnly}, RunImagePullSecretsCheck)),
	CACertsConfigMapCheck: withNamespaceDependency(typedCheck(CACertsConfigMapCheck, "spec.global.caCertsConfigMap",
		TypeCluster, []ResourceReq{ReqReadOnly}, RunCACertsConfigMapCheck)),
	WandbExistingServiceAccountCheck: withNamespaceDependency(typedVariantCheck(
		WandbExistingServiceAccountCheck,
		"spec.wandb.serviceAccount",
		TypeCluster,
		[]ResourceReq{ReqReadOnly},
		CheckVariant{Group: VariantGroupWandbServiceAccount, Name: VariantServiceAccountExisting},
		func(spec *apiv2.ServiceAccountSpec) bool { return usesExistingServiceAccount(spec.Create) },
		RunWandbExistingServiceAccountCheck,
	)),
	ManagedClickHouseExistingServiceAccountCheck: withCRIdentityDependencies(typedVariantCheck(
		ManagedClickHouseExistingServiceAccountCheck,
		"spec.clickhouse.*.managedClickhouse",
		TypeCluster,
		[]ResourceReq{ReqReadOnly},
		CheckVariant{Group: VariantGroupManagedClickHouseServiceAccount, Name: VariantServiceAccountExisting},
		func(spec *apiv2.ManagedClickHouseSpec) bool {
			return usesExistingServiceAccount(spec.ServiceAccount.Create)
		},
		RunManagedClickHouseExistingServiceAccountCheck,
	)),
	ManagedKafkaExistingServiceAccountCheck: withCRIdentityDependencies(typedVariantCheck(
		ManagedKafkaExistingServiceAccountCheck,
		"spec.kafka.managedKafka",
		TypeCluster,
		[]ResourceReq{ReqReadOnly},
		CheckVariant{Group: VariantGroupManagedKafkaServiceAccount, Name: VariantServiceAccountExisting},
		func(spec *apiv2.ManagedKafkaSpec) bool { return usesExistingServiceAccount(spec.ServiceAccount.Create) },
		RunManagedKafkaExistingServiceAccountCheck,
	)),
	ExistingTLSSecretCheck: withNamespaceDependency(typedVariantCheck(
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
	)),
	CertManagerIssuerCheck: withNamespaceDependency(typedVariantCheck(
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
	)),
	CertManagerClusterIssuerCheck: typedVariantCheck(
		CertManagerClusterIssuerCheck,
		"spec",
		TypeCluster,
		[]ResourceReq{ReqReadOnly},
		CheckVariant{Group: VariantGroupNetworkingTLS, Name: VariantNetworkingTLSCertManagerClusterIssuer},
		func(spec *apiv2.WeightsAndBiasesSpec) bool {
			return spec.Networking.TLS != nil &&
				spec.Networking.TLS.CertManager != nil &&
				spec.Networking.TLS.CertManager.ClusterIssuer != "" &&
				spec.Networking.TLS.CertManager.Issuer == ""
		},
		RunCertManagerClusterIssuerCheck,
	),
	CertManagerControllerCheck: typedCheck(
		CertManagerControllerCheck,
		"spec.networking",
		TypeCluster,
		[]ResourceReq{ReqReadOnly},
		RunCertManagerControllerCheck,
	),
	ManagedIngressResourceCheck: withCRIdentityDependencies(typedVariantCheck(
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
	)),
	ExistingIngressResourceCheck: withNamespaceDependency(typedVariantCheck(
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
	)),
	ExistingGatewayResourceCheck: withNamespaceDependency(typedVariantCheck(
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
	)),
	HelmApplyModeCheck: typedCheck(
		HelmApplyModeCheck,
		"spec",
		TypeCluster,
		[]ResourceReq{ReqReadOnly},
		RunHelmApplyModeCheck,
	),
	ClickHouseIntentCheck: withCRIdentityDependencies(typedCheck(
		ClickHouseIntentCheck,
		"spec",
		TypeCluster,
		[]ResourceReq{ReqReadOnly},
		RunClickHouseIntentCheck,
	)),
	HostnameAndReapplySafetyCheck: withCRIdentityDependencies(typedCheck(
		HostnameAndReapplySafetyCheck,
		"spec",
		TypeCluster,
		[]ResourceReq{ReqReadOnly},
		RunHostnameAndReapplySafetyCheck,
	)),
	LegacySettingsParityCheck: withCRIdentityDependencies(typedCheck(
		LegacySettingsParityCheck,
		"spec",
		TypeCluster,
		[]ResourceReq{ReqReadOnly},
		RunLegacySettingsParityCheck,
	)),
	LegacyCRTakeoverCheck: withCRIdentityDependencies(typedCheck(
		LegacyCRTakeoverCheck,
		"spec",
		TypeCluster,
		[]ResourceReq{ReqReadOnly},
		RunLegacyCRTakeoverCheck,
	)),
	MigrationJobHealthCheck: withCRIdentityDependencies(typedCheck(
		MigrationJobHealthCheck,
		"spec",
		TypeCluster,
		[]ResourceReq{ReqReadOnly},
		RunMigrationJobHealthCheck,
	)),
	ConvertedSecretDriftCheck: withCRIdentityDependencies(typedCheck(
		ConvertedSecretDriftCheck,
		"spec",
		TypeCluster,
		[]ResourceReq{ReqReadOnly},
		RunConvertedSecretDriftCheck,
	)),

	// In Cluster Checks
	DefaultStorageClassCheck: typedCheck(DefaultStorageClassCheck, "spec", TypeCluster,
		[]ResourceReq{ReqReadOnly}, RunDefaultStorageClassCheck),
	ManagedInfraNamespaceCheck: typedCheck(ManagedInfraNamespaceCheck, "spec", TypeCluster,
		[]ResourceReq{ReqReadOnly}, RunManagedInfraNamespaceCheck),
	ClusterCapacityCheck: withDependsOn(
		typedCheck(ClusterCapacityCheck, "spec", TypeCluster, []ResourceReq{ReqReadOnly}, RunClusterCapacityCheck),
		ServerManifestCheck,
	),
	MigrationCapacityCheck: typedCheck(MigrationCapacityCheck, "spec", TypeCluster,
		[]ResourceReq{ReqReadOnly}, RunMigrationCapacityCheck),
	CRDOwnershipConflictCheck: typedCheck(CRDOwnershipConflictCheck, "spec", TypeCluster,
		[]ResourceReq{ReqReadOnly}, RunCRDOwnershipConflictCheck),
	NetworkingControllerReadinessCheck: typedCheck(NetworkingControllerReadinessCheck, "spec", TypeCluster,
		[]ResourceReq{ReqReadOnly}, RunNetworkingControllerReadinessCheck),
	IngressClassValidationCheck: typedCheck(IngressClassValidationCheck, "spec.networking", TypeCluster,
		[]ResourceReq{ReqReadOnly}, RunIngressClassValidationCheck),
	GatewayClassValidationCheck: typedCheck(GatewayClassValidationCheck, "spec.networking", TypeCluster,
		[]ResourceReq{ReqReadOnly}, RunGatewayClassValidationCheck),
	ExternalMysqlInClusterCheck: withNamespaceDependency(withCovers(
		typedCheck(ExternalMysqlInClusterCheck, "spec.mysql.*.externalMysql",
			TypeCluster, []ResourceReq{ReqResourceCreate}, RunExternalMysqlInClusterCheck),
		ExternalMysqlCheck,
	)),
	ExternalRedisInClusterCheck: withNamespaceDependency(withCovers(
		typedCheck(ExternalRedisInClusterCheck, "spec.redis.*.externalRedis",
			TypeCluster, []ResourceReq{ReqResourceCreate}, RunExternalRedisInClusterCheck),
		ExternalRedisCheck,
	)),
	ExternalClickHouseNonReplicatedInClusterCheck: externalClickHouseInClusterVariantCheck(
		ExternalClickHouseNonReplicatedInClusterCheck,
		ExternalClickHouseNonReplicatedCheck,
		VariantClickHouseExternalNonReplicated,
		RunExternalClickHouseNonReplicatedInClusterCheck,
	),
	ExternalClickHouseReplicatedInClusterCheck: externalClickHouseInClusterVariantCheck(
		ExternalClickHouseReplicatedInClusterCheck,
		ExternalClickHouseReplicatedCheck,
		VariantClickHouseExternalReplicated,
		RunExternalClickHouseReplicatedInClusterCheck,
	),
	ExternalObjectStoreS3InClusterCheck: objectStoreInClusterVariantCheck(
		ExternalObjectStoreS3InClusterCheck,
		ExternalObjectStoreS3Check,
		VariantObjectStoreExternalS3,
		RunExternalObjectStoreS3InClusterCheck,
	),
	ExternalObjectStoreGCSInClusterCheck: objectStoreInClusterVariantCheck(
		ExternalObjectStoreGCSInClusterCheck,
		ExternalObjectStoreGCSCheck,
		VariantObjectStoreExternalGCS,
		RunExternalObjectStoreGCSInClusterCheck,
	),
	ExternalObjectStoreAzureInClusterCheck: objectStoreInClusterVariantCheck(
		ExternalObjectStoreAzureInClusterCheck,
		ExternalObjectStoreAzureCheck,
		VariantObjectStoreExternalAzure,
		RunExternalObjectStoreAzureInClusterCheck,
	),
	ReleaseCompatibilityCheck: typedCheck(ReleaseCompatibilityCheck, "spec",
		TypeConnection, []ResourceReq{ReqReadOnly}, RunReleaseCompatibilityCheck),
	ObjectStoreClientPathCheck: typedCheck(ObjectStoreClientPathCheck, "spec",
		TypeStatic, []ResourceReq{ReqReadOnly}, RunObjectStoreClientPathCheck),
	KubernetesCompatibilityCheck: typedCheck(KubernetesCompatibilityCheck, "spec", TypeCluster,
		[]ResourceReq{ReqReadOnly}, RunKubernetesCompatibilityCheck),
	CertManagerAPIsCheck: typedCheck(CertManagerAPIsCheck, "spec", TypeCluster,
		[]ResourceReq{ReqReadOnly}, RunCertManagerAPIsCheck),
	GatewayAPIsCheck: typedCheck(GatewayAPIsCheck, "spec.networking", TypeCluster,
		[]ResourceReq{ReqReadOnly}, RunGatewayAPIsCheck),
	InstallerPermissionsCheck: typedCheck(InstallerPermissionsCheck, "spec", TypeCluster,
		[]ResourceReq{ReqAuthorizationReview}, RunInstallerPermissionsCheck),
	StorageProvisioningProbeCheck: withNamespaceDependency(typedCheck(
		StorageProvisioningProbeCheck,
		"spec",
		TypeCluster,
		[]ResourceReq{ReqResourceCreate},
		RunStorageProvisioningProbeCheck,
	)),
}

func withNamespaceDependency(c Check) Check {
	return withDependsOn(c, NamespaceValidationCheck)
}

func withCRIdentityDependencies(c Check) Check {
	return withDependsOn(c, NamespaceValidationCheck, CRNameValidationCheck)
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
