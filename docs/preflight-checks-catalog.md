# Preflight checks catalog

This page lists every preflight check, both implemented and planned, grouped by the service it validates. For each check it says what a **pass** confirms. To run the checks, see [Running preflight checks with wsm](preflight-checks.md). To add one, see [Contributing a preflight check](contributing-preflight-checks.md).

A check runs when its CR field is present in the CR. `*` matches every instance name in the `mysql`, `redis`, `objectStore` and `clickhouse` maps.

**Status on `feat/Preflight-Check-feature`** column:

- ✅ **Implemented**: registered in `pkg/preflight/registry.go` and backed by an implementation on this branch.
- 🟨 **Partial**: registered and runnable, but part of the behavior described in the row is still missing.
- ⏸ **Deferred**: deliberately not implemented yet.
- ❌ **Not implemented**: proposed behavior has no registered check or implementation on this branch.

Rows without a separate registry entry use `—` in the **Check** cell and identify the registered check that contains
the behavior. Retired combined names are not treated as implementations; the catalog names the provider or topology
variants that actually run.

**Type** column:

- **static**: reads the CR only, and runs with `--offline`.
- **cluster**: makes read-only Kubernetes API calls, unless noted.
- **connection**: dials an external service from the machine running the check.

The feedback-driven tables at the end also call out the exact access a check needs. **Cluster read** means
Kubernetes `get`, `list`, or discovery only. **Authorization review** means creating a
`SelfSubjectAccessReview`, which evaluates permissions without creating the target resource. **Resource create**
means an active probe creates a temporary object and must clean it up. **Network egress** means the runner opens a
connection to a registry or service endpoint.

## Current implementation gaps

- ❌ `nodeArchitectureCheck` has no registered check or implementation.
- ⏸ `telemetryCRDLifecycleCheck` remains deferred with the rest of the telemetry preflight work.
- 🟨 `objectStoreClientPathCheck` implements the local configuration analysis, but not the active browser-style CORS,
  Range, client-DNS, or in-cluster client-path probe.
- ⏸ The proposed `noProxy` in-cluster-address advisory is not implemented. The operator injects its required
  in-cluster exclusions, so the current `proxyCheck` validates only user-supplied syntax.

## Configuration selection and CR identity

| Check | CR field | Type | A pass confirms | Status on `feat/Preflight-Check-feature` |
|---|---|---|---|---|
| `namespaceValidationCheck` | `metadata.namespace` or the caller's namespace override | static | The effective target namespace is present and is a valid DNS label. Namespace-dependent checks declare this check in `DependsOn`. | ✅ Implemented |
| `crNameValidationCheck` | `metadata.name` | static | The W&B CR name is present and is a valid DNS subdomain. Checks that discover CR-owned resources declare this check in `DependsOn`. | ✅ Implemented |
| `mysqlBackendSelectionCheck` | `spec.mysql` | static | Each instance selects exactly one managed or external MySQL backend; an omitted map selects the managed default. | ✅ Implemented |
| `redisBackendSelectionCheck` | `spec.redis` | static | Each instance selects external Redis, managed standalone Redis, or managed sentinel Redis according to the CR and size defaults. | ✅ Implemented |
| `objectStoreBackendSelectionCheck` | `spec.objectStore` | static | Each instance selects managed storage or exactly one supported external provider: S3, GCS, or Azure. | ✅ Implemented |
| `clickHouseBackendSelectionCheck` | `spec.clickhouse` | static | Each instance selects managed ClickHouse, external non-replicated ClickHouse, or external replicated ClickHouse; an omitted map selects the managed default. | ✅ Implemented |
| `networkingSelectionCheck` | `spec.networking` | static | Networking selects exactly one valid variant: none, managed Ingress, existing Ingress, managed Gateway, or existing Gateway. | ✅ Implemented |
| `networkingTLSSelectionCheck` | `spec.networking.tls` | static | TLS selects exactly one valid variant: disabled, existing Secret, cert-manager Issuer, or cert-manager ClusterIssuer. | ✅ Implemented |
| `wandbServiceAccountSelectionCheck` | `spec.wandb.serviceAccount` | static | The W&B workload selects an operator-created or existing ServiceAccount, and any configured name has valid whitespace. | ✅ Implemented |
| `managedClickHouseServiceAccountSelectionCheck` | `spec.clickhouse.*.managedClickhouse.serviceAccount` | static | Each managed ClickHouse instance selects an operator-created or existing ServiceAccount. | ✅ Implemented |
| `managedKafkaServiceAccountSelectionCheck` | `spec.kafka.managedKafka.serviceAccount` | static | Managed Kafka selects an operator-created or existing ServiceAccount. | ✅ Implemented |
| `emailSelectionCheck` | `spec.wandb.notifications.email` | static | Email notifications use exactly one complete configuration: sink URL or SMTP. | ✅ Implemented |
| `hostnameConfigurationCheck` | `spec.wandb.hostname` | static | The hostname is a valid HTTP(S) hostname or URL and is not localhost or another loopback address. | ✅ Implemented |

## MySQL

| Check | CR field | Type | A pass confirms | Status on `feat/Preflight-Check-feature` |
|---|---|---|---|---|
| `externalMysqlCheck` | `spec.mysql.*.externalMysql` | connection | `host` and `port` are set. A connection succeeds using the same TLS settings the operator puts in the app's DSN. The credentials authenticate, and the database exists (the operator never creates it). | ✅ Implemented |
| — (part of `externalMysqlCheck`) | `spec.mysql.*.externalMysql` | connection | The server is MySQL 8.0.0 or newer. | ✅ Implemented |
| — (part of `externalMysqlCheck`) | `spec.mysql.*.externalMysql` | connection | The effective MySQL grant has the schema-level DDL and DML privileges that W&B migrations need. | ✅ Implemented |
| — (part of `externalMysqlCheck`) | `spec.mysql.*.externalMysql` | connection | The database uses `utf8mb4`/`utf8mb4_general_ci`; other values produce a passing advisory. Server defaults are also reported. | ✅ Implemented |
| `externalMysqlInClusterCheck` | `spec.mysql.*.externalMysql` | cluster (creates a probe Pod) | A probe Pod in the CR's namespace opens a TCP connection to `host:port`. This means the app's network path works: cluster DNS, VPC-only hosts, and egress policies. No credentials are sent. | ✅ Implemented |
| `managedMysqlApisCheck` | `spec.mysql.*.managedMysql` | cluster | The MOCO `MySQLCluster` API (`moco.cybozu.com/v1beta2`) is served, so the MOCO operator is installed. | ✅ Implemented |

## Redis

| Check | CR field | Type | A pass confirms | Status on `feat/Preflight-Check-feature` |
|---|---|---|---|---|
| `externalRedisCheck` | `spec.redis.*.externalRedis` | connection | `host` and `port` are valid. Redis is reachable over TCP, or over TLS when a TLS setting or CA is given. `AUTH` + `PING` succeed. | ✅ Implemented |
| — (part of `externalRedisCheck`) | `spec.redis.*.externalRedis` | connection | `INFO server` reports Redis 7.0.0 or newer. If the version is unavailable, the result is unknown. | ✅ Implemented |
| `externalRedisInClusterCheck` | `spec.redis.*.externalRedis` | cluster (creates a probe Pod) | A probe Pod in the CR's namespace opens a TCP connection to `host:port`, proving the application's cluster DNS, private-network, and egress path. Authentication and TLS remain the responsibility of `externalRedisCheck`; no credentials are sent by this probe. | ✅ Implemented |
| `managedRedisStandaloneApisCheck` | `spec.redis.*.managedRedis` | cluster | In standalone mode, the OpsTree `Redis` API is served. | ✅ Implemented |
| `managedRedisSentinelApisCheck` | `spec.redis.*.managedRedis` | cluster | In sentinel mode, the OpsTree `RedisReplication` and `RedisSentinel` APIs are served. | ✅ Implemented |

## ClickHouse

| Check | CR field | Type | A pass confirms | Status on `feat/Preflight-Check-feature` |
|---|---|---|---|---|
| `externalClickHouseNonReplicatedCheck` | `spec.clickhouse.*.externalClickhouse` | connection | A non-replicated connection has compatible protocol, TLS, ports, and target-manifest version; the database can be queried and the native endpoint is reachable when selected. | ✅ Implemented |
| `externalClickHouseReplicatedCheck` | `spec.clickhouse.*.externalClickhouse` | connection | A replicated connection names a valid cluster, passes the same compatibility and connectivity checks, and has a usable topology and Keeper/ZooKeeper path. | ✅ Implemented |
| `externalClickHouseNonReplicatedInClusterCheck` | `spec.clickhouse.*.externalClickhouse` | cluster (creates probe Pods) | For a non-replicated external ClickHouse, the HTTP endpoint and the native endpoint when selected are reachable from the CR namespace. URL credentials are not copied into probe Pods. | ✅ Implemented |
| `externalClickHouseReplicatedInClusterCheck` | `spec.clickhouse.*.externalClickhouse` | cluster (creates probe Pods) | For a replicated external ClickHouse, the HTTP endpoint and the native endpoint when selected are reachable from the CR namespace. Replication topology and Keeper remain validated by the connection check. | ✅ Implemented |
| `managedClickHouseApisCheck` | `spec.clickhouse.*.managedClickhouse` | cluster | The Altinity `ClickHouseInstallation` and `ClickHouseKeeperInstallation` APIs are served. | ✅ Implemented |

## Object store

| Check | CR field | Type | A pass confirms | Status on `feat/Preflight-Check-feature` |
|---|---|---|---|---|
| `externalObjectStoreS3Check` | `spec.objectStore.*.externalObjectStore` | connection | For AWS S3 or an S3-compatible service, a signed `HeadBucket` succeeds, the bucket exists, and the region is consistent. | ✅ Implemented |
| `externalObjectStoreGCSCheck` | `spec.objectStore.*.externalObjectStore` | connection | For GCS, explicit service-account credentials can obtain a token and list objects in the bucket. | ✅ Implemented |
| `externalObjectStoreAzureCheck` | `spec.objectStore.*.externalObjectStore` | connection | For Azure, the account key is accepted and the selected container exists. | ✅ Implemented |
| — (optional mode of the three provider checks) | `spec.objectStore.*.externalObjectStore` | connection (read/write) | When the caller authorizes it, a temporary object can be written, read, and deleted. | ✅ Implemented |
| `externalObjectStoreS3InClusterCheck` | `spec.objectStore.*.externalObjectStore` | cluster (creates a probe Pod) | The effective AWS S3 or S3-compatible endpoint is reachable from the CR namespace. Access keys and signed requests are not placed in the Pod. | ✅ Implemented |
| `externalObjectStoreGCSInClusterCheck` | `spec.objectStore.*.externalObjectStore` | cluster (creates probe Pods) | The GCS Storage API is reachable from the CR namespace; the OAuth token endpoint is also checked for explicit service-account credentials. | ✅ Implemented |
| `externalObjectStoreAzureInClusterCheck` | `spec.objectStore.*.externalObjectStore` | cluster (creates a probe Pod) | The selected storage account's Azure Blob endpoint is reachable from the CR namespace. The storage account key is not placed in the Pod. | ✅ Implemented |
| `managedObjectStoreApisCheck` | `spec.objectStore.*.managedObjectStore` | cluster | The SeaweedFS `Seaweed` API is served. | ✅ Implemented |

## Managed infrastructure

| Check | CR field | Type | A pass confirms | Status on `feat/Preflight-Check-feature` |
|---|---|---|---|---|
| `defaultStorageClassCheck` | `spec` when managed infrastructure is configured | cluster | A cluster default StorageClass exists, so PVCs for managed services can select a class. Multiple defaults produce a warning, and `WaitForFirstConsumer` is reported as deferred binding rather than a failure. | ✅ Implemented |
| `storageProvisioningProbeCheck` | `spec` when managed infrastructure is configured | cluster (creates a PVC and possibly a Pod) | The default StorageClass can bind a temporary PVC. For `WaitForFirstConsumer`, a consumer Pod triggers provisioning before cleanup. | ✅ Implemented |
| `managedInfraNamespaceCheck` | `spec` when managed infrastructure uses a custom namespace | cluster | Every custom managed-infrastructure namespace exists. If `--isolation-namespaces` restricts the operator cache, every custom namespace is included in that watch scope. | ✅ Implemented |
| `clusterCapacityCheck` | `spec` | cluster | Some nodes are ready, schedulable, and tolerated by `spec.tolerations`. Together they have enough allocatable CPU and memory for the manifest's requests at `spec.size`, and every Pod fits on at least one node. Pods already running are ignored, so a pass is necessary but not sufficient. | ✅ Implemented |
| `migrationCapacityCheck` | `spec` when legacy v1 application Deployments remain | cluster | Ready cluster capacity covers the manifest-derived v2 profile plus the active or desired legacy v1 application footprint during migration overlap. Failures call out a discovered Cluster Autoscaler `--max-nodes-total` limit when applicable. | ✅ Implemented |
| `nodeArchitectureCheck` | `spec` | cluster | Every schedulable node uses a supported architecture, currently `amd64`, unless the caller explicitly accepts an override. | ❌ Not implemented |
| `crdOwnershipConflictCheck` | `spec` plus effective bundled-operator Helm settings | cluster | Pre-existing MOCO, Redis, SeaweedFS, and Altinity CRDs are either owned by the selected operator Helm release or by `wandb-crd-installer`, with no competing field manager owning their specs. Disabled bundled operators are ignored. | ✅ Implemented |
| `networkingControllerReadinessCheck` | `spec.networking` | cluster | The selected Ingress controller has a ready Deployment or Pod, or the selected GatewayClass has been accepted by its controller. AWS Load Balancer Controller configurations also report actionable warnings for unsafe target type and missing per-Service health-check paths. | ✅ Implemented |

## Installer authorization

| Check | CR field | Type | A pass confirms | Status on `feat/Preflight-Check-feature` |
|---|---|---|---|---|
| `installerPermissionsCheck` | `spec` | cluster (authorization review) | The kube context, API server, and OpenAPI endpoint respond, and the current installer identity may create or update the operator chart's required namespaces, CRDs, RBAC, admission resources, namespaced resources, and W&B CR. Existing ServiceAccounts selected by the CR are readable. | ✅ Implemented |

## Networking

| Check | CR field | Type | A pass confirms | Status on `feat/Preflight-Check-feature` |
|---|---|---|---|---|
| `managedIngressResourceCheck` | `spec.networking` (managed Ingress) | cluster | The operator's target Ingress name is free, already owned by this CR, or is an adoptable v1 Helm resource. | ✅ Implemented |
| `existingIngressResourceCheck` | `spec.networking` (existing Ingress) | cluster | The referenced or discovered Ingress uses the selected class and routes every configured W&B hostname. | ✅ Implemented |
| `ingressClassValidationCheck` | `spec.networking` (`mode: ingress`) | cluster | The named IngressClass exists and identifies a controller, or, if none is named, exactly one non-terminating default IngressClass exists. | ✅ Implemented |
| `gatewayAPIsCheck` | `spec.networking` (`mode: gateway`) | cluster | The stable Gateway, GatewayClass, HTTPRoute, and ReferenceGrant APIs required by the operator are served. | ✅ Implemented |
| `gatewayClassValidationCheck` | `spec.networking` (`mode: gateway`) | cluster | The managed class, or the class selected by an existing Gateway, exists and is `Accepted`. A managed `nginx` class also has the ClientSettingsPolicy API the operator creates. | ✅ Implemented |
| `existingGatewayResourceCheck` | `spec.networking` (`mode: gateway`, existing Gateway) | cluster | The Gateway and selected listener exist, and the listener admits routes from the W&B namespace. | ✅ Implemented |
| `certManagerAPIsCheck` | `spec` | cluster | The cert-manager v1 Certificate, Issuer, and ClusterIssuer APIs are served. | ✅ Implemented |
| `existingTLSSecretCheck` | `spec.networking.tls.secretName` | cluster | The existing TLS Secret contains a valid, unexpired certificate and private key covering the configured hostname. | ✅ Implemented |
| `certManagerIssuerCheck` | `spec.networking.tls.certManager.issuer` | cluster | The selected namespaced cert-manager Issuer exists and is `Ready`. | ✅ Implemented |
| `certManagerClusterIssuerCheck` | `spec.networking.tls.certManager.clusterIssuer` | cluster | The selected cluster-scoped cert-manager ClusterIssuer exists, is not terminating, and is `Ready`. | ✅ Implemented |
| `certManagerControllerCheck` | `spec.networking.tls.certManager` | cluster | The cert-manager controller itself has an available Deployment or ready Pod; the presence of only CRDs, webhook, or CA injector components is insufficient. | ✅ Implemented |

## Global settings

| Check | CR field | Type | A pass confirms | Status on `feat/Preflight-Check-feature` |
|---|---|---|---|---|
| `proxyCheck` | `spec.global.proxy` | static | The proxy URLs are valid `http`/`https` URLs, including Secret-backed ones. Any credentials come only from Secrets. No `noProxy` entry is empty or contains a comma. | ✅ Implemented |
| — (proposed extension to `proxyCheck`) | `spec.global.proxy` | static | `noProxy` covers in-cluster addresses. | ⏸ Deferred; the operator injects required in-cluster entries |
| `customCACertsCheck` | `spec.global.customCACerts` | static | Every entry is complete PEM containing only `CERTIFICATE` blocks. Every certificate parses and is a CA, and each entry has at least one currently valid CA. Expired cross-signs are reported but don't fail the check. | ✅ Implemented |
| `caCertsConfigMapCheck` | `spec.global.caCertsConfigMap` | cluster | The ConfigMap exists and its configured certificate data parses as PEM. | ✅ Implemented |
| `imagePullSecretsCheck` | `spec.global.imagePullSecrets` | cluster | Each referenced Secret exists, uses a supported Docker credential type, and contains valid registry-auth JSON. | ✅ Implemented |
| `referencedSecretsCheck` | all Secret references in `spec` | cluster | Every referenced Secret and key exists, environment-bound values are valid UTF-8, and all references are represented. | ✅ Implemented |
| `wandbExistingServiceAccountCheck` | `spec.wandb.serviceAccount` | cluster | When W&B selects an existing ServiceAccount, the named account exists. | ✅ Implemented |
| `managedClickHouseExistingServiceAccountCheck` | `spec.clickhouse.*.managedClickhouse.serviceAccount` | cluster | When managed ClickHouse selects an existing ServiceAccount, the named account exists in its effective namespace. | ✅ Implemented |
| `managedKafkaExistingServiceAccountCheck` | `spec.kafka.managedKafka.serviceAccount` | cluster | When managed Kafka selects an existing ServiceAccount, the named account exists in its effective namespace. | ✅ Implemented |

## W&B server

| Check | CR field | Type | A pass confirms | Status on `feat/Preflight-Check-feature` |
|---|---|---|---|---|
| `serverManifestCheck` | `spec` | connection | The manifest for `spec.wandb.version` is published in the effective manifest repository: `spec.wandb.manifestRepository`, or the one derived from `spec.global.imageRegistry`. When an operator version is given, it also satisfies the manifest's `requiredOperatorVersion`. | ✅ Implemented |
| `releaseCompatibilityCheck` | `spec` plus caller-supplied versions | connection | Server, operator chart, operator, and WSM versions are pinned and compatible where knowable before install; the selected chart tag exists in the OCI registry. The manifest remains authoritative for the server/operator constraint, and Watchtower is bundled with the operator image. | ✅ Implemented |

## Additional feedback-driven checks

These proposals come from install and upgrade failures reported in `#operator-v2-feedback`. They are
deduplicated against the original extension plan and the checks above:

- External service completeness (`S1`) is already covered by the checks for the four external-service families.
- Object-store endpoint parsing and provider-specific access (`S2`) are already covered by
  `externalObjectStoreS3Check`, `externalObjectStoreGCSCheck`, and `externalObjectStoreAzureCheck`.
- Registry reachability, credentials, and OCI manifest pulls (`C9`) are already covered by
  `serverManifestCheck`; image-pull Secret validation is covered by `imagePullSecretsCheck` under Global settings.
- Where an item extends another check, the row below describes only the additional behavior. For example,
  `defaultStorageClassCheck` remains the read-only prerequisite check, while
  `storageProvisioningProbeCheck` actively proves that the CSI path can bind a volume.

### Cluster and installer prerequisites

| Proposed check | Pri | Stage | What it tests | Required access | On failure | Source | Status on `feat/Preflight-Check-feature` |
|---|---|---|---|---|---|---|---|
| `certManagerControllerCheck` | P1 | in-cluster | Confirms the cert-manager controller is deployed and Available, not merely that its CRDs and an Issuer exist. | API discovery; `get`/`list` Deployments and Pods in the cert-manager namespace. | Block | C1 | ✅ Implemented |
| `storageProvisioningProbeCheck` | P1 | probe | Extends `defaultStorageClassCheck` by creating a throwaway PVC, and a consumer Pod when `WaitForFirstConsumer` applies, then confirming the volume binds through the selected CSI driver. | Cluster read for StorageClasses; `create`, `get`, and `delete` PVCs and probe Pods in the probe namespace. | Block | C2 | ✅ Implemented |
| `kubernetesCompatibilityCheck` | P1 | in-cluster | The API server meets the supported Kubernetes minimum and serves required APIs such as `admissionregistration.k8s.io/v1` `ValidatingAdmissionPolicy`. | Kubernetes version endpoint and API discovery; no workload writes. | Block | C3 | ✅ Implemented |
| `nodeArchitectureCheck` | P2 | in-cluster | Every schedulable node uses a supported architecture, currently `amd64`, unless the caller explicitly accepts an override. | Cluster-scoped `list` on Nodes. | Block, or warn with an explicit override | C4 | ❌ Not implemented |
| `networkingControllerReadinessCheck` | P2 | in-cluster | Confirms the selected Ingress/Gateway controller is running. For ALB, it also validates `target-type: ip` and per-Service health-check paths. | API discovery; read IngressClasses, GatewayClasses, Deployments, Pods, Ingresses, Gateways, and Services in the relevant namespaces. | Block for a missing controller; warn for unsafe ALB annotations | C5 | ✅ Implemented |
| `crdOwnershipConflictCheck` | P1 | in-cluster | Pre-existing MOCO, Altinity, and other bundled CRDs do not have field managers or ownership metadata that will conflict with the chart's server-side apply, unless the bundled operator is disabled. | Cluster-scoped `get`/`list` on CRDs, including metadata and `managedFields`; read-only access to the selected chart values. | Block | C6 | ✅ Implemented |
| `helmApplyModeCheck` | P1 | local + in-cluster | The installed release's Helm apply mode and the local Helm/wsm versions agree on client-side versus server-side apply and conflict handling. | Read local tool versions/config; `get` Helm release Secrets or ConfigMaps in the release namespace. | Block on upgrade | C7 | ✅ Implemented |
| `telemetryCRDLifecycleCheck` | P2 | in-cluster | When full telemetry is enabled, VictoriaMetrics and Grafana CRDs are already served and the CRD-installer hook has not been disabled or suppressed by the GitOps path. | API discovery; cluster-scoped `get`/`list` on the required CRDs; read-only access to release/GitOps configuration. | Block when full telemetry is selected | C8 | ⏸ Deferred with telemetry preflight work |
| `releaseCompatibilityCheck` | P1 | local + connection | WSM, the operator chart, operator image, and requested server release are compatible where knowable before install; the normalized chart version exists in the OCI registry. Watchtower is bundled with the operator image. | Read local version metadata and chart inputs; network egress to the OCI registry. | Block | C10 | ✅ Implemented |
| `installerPermissionsCheck` | P2 | in-cluster | The kube context resolves, the API server and OpenAPI discovery respond, the target namespace exists or may be created, and the installer is authorized for required cluster-scoped resources. | API discovery and namespace read; `create` `SelfSubjectAccessReview`; no CRD or ClusterRole is actually created. | Block | C11 | ✅ Implemented |
| `migrationCapacityCheck` | P1 | in-cluster | Extends `clusterCapacityCheck` by including the running v1 footprint during overlap and ensuring configured autoscaler maxima can reach the required capacity. | Cluster-scoped read on Nodes; read Pods and workload controllers in the v1/v2 namespaces; read autoscaler configuration when present. | Block | C12 | ✅ Implemented |

### Service and CR consistency

| Proposed check | Pri | Stage | What it tests | Required access | On failure | Source | Status on `feat/Preflight-Check-feature` |
|---|---|---|---|---|---|---|---|
| `referencedSecretsCheck` | P1 | local + in-cluster | Every Secret reference in the CR resolves to an existing Secret with the expected keys; values used as environment variables are valid UTF-8; configurations split across multiple Secrets are all represented. | `get` on referenced Secrets in the CR and managed-infrastructure namespaces; no Secret writes. | Block | S3 | ✅ Implemented |
| `clickHouseIntentCheck` | P1 | local + in-cluster | Exactly one of managed or external ClickHouse is selected, and that intent agrees with any existing `ClickHouseInstallation` owned by or associated with the deployment. | Read the CR locally; API discovery and `get`/`list` ClickHouseInstallation resources. | Block | S4 | ✅ Implemented |
| `clickHouseCompatibilityCheck` | P2 | local + connection | Compares the server version with the target manifest's minimum and ensures HTTP/native protocol, TLS, ports, and replication settings agree with the connector. | Read referenced Secrets when used; network egress to ClickHouse HTTP and native endpoints; registry access for the target server manifest. | Warn, or block when enabled OLAP features require a newer version | S5 | ✅ Implemented inside `externalClickHouseNonReplicatedCheck` and `externalClickHouseReplicatedCheck`; no standalone registry entry |
| `hostnameAndReapplySafetyCheck` | P1 | local + in-cluster | Networking mode is explicit, and applying the candidate CR over the live CR will not clear hostname or networking fields. Loopback-hostname policy remains in `hostnameConfigurationCheck` so its documented local-development opt-out does not disable reapply protection. | Read the candidate CR locally; `get` the live WeightsAndBiases CR for a read-only diff. | Block | S6 | ✅ Implemented |
| `optionalComponentConsistencyCheck` | P3 | local | Bundled MOCO, Redis, SeaweedFS, and Weave toggles are consistent with the managed or external services declared in the CR and chart values. | Read-only access to the CR and chart values; no cluster access. | Warn | S8 | ✅ Implemented |
| `objectStoreClientPathCheck` | P2 | local + probe | The local portion checks `bucketProxy`, URL schemes, mixed content, and private or cluster-local endpoint risks. The proposed active portion would test browser-style CORS and Range behavior plus client-path DNS from the appropriate network vantage point. | Current implementation reads the CR only. The remaining probe needs network egress and may require temporary probe-Pod create/get/delete for an in-cluster vantage point. | Warn | N1 | 🟨 Partial; active CORS, Range, client-DNS, and in-cluster probes are not implemented |
| `featureAvailabilityNoticeCheck` | P3 | local | The user is notified when Console is disabled or when external MySQL, Redis, or S3 means related managed-infrastructure dashboards will have no scrape data. | Read-only access to the CR; no cluster access. | Informational | A1 | ✅ Implemented |

### Migration-specific checks

These checks only apply when a v1 CR, converted resources, or an existing migration is present.

| Proposed check | Pri | Stage | What it tests | Required access | On failure | Source | Status on `feat/Preflight-Check-feature` |
|---|---|---|---|---|---|---|---|
| `legacyCRTakeoverCheck` | P1 | migration | An existing `apps.wandb.com/v1` WeightsAndBiases CR is detected before installation and the user explicitly acknowledges immediate conversion and takeover. | API discovery and `get`/`list` on v1 WeightsAndBiases CRs; local acknowledgement state; no CR writes. | Block until acknowledged | M1 | ✅ Implemented |
| `legacySettingsParityCheck` | P2 | migration | v1 environment variables, `extraEnv`, OIDC group mapping, and settings without direct v2 fields are reported with their required `legacyOverrides` mapping. | Read the v1 and candidate v2 CRs or conversion input locally; cluster `get` only when reading the live v1 CR. | Warn | S7 | ✅ Implemented |
| `migrationJobHealthCheck` | P2 | migration | No failed or stale `wandb-gorilla` migration Job exists, and the CR is not stuck with migration reason `Failed`, especially after a server-version change. | `get`/`list` Jobs and the WeightsAndBiases CR in the deployment namespace. | Warn; block a version bump | M2 | ✅ Implemented |
| `convertedSecretDriftCheck` | P3 | migration | Operator-owned `wandb-*-converted` Secrets contain no hand-added keys or values that a conversion rerun would replace. | `get` on converted Secrets in the deployment namespace; no Secret writes. | Warn | M3 | ✅ Implemented |
