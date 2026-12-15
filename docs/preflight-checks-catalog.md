# Preflight checks catalog

This page lists every preflight check, both implemented and planned, grouped by the service it validates. For each check it says what a **pass** confirms. To run the checks, see [Running preflight checks with wsm](preflight-checks.md). To add one, see [Contributing a preflight check](contributing-preflight-checks.md).

A check runs when its CR field is present in the CR. `*` matches every instance name in the `mysql`, `redis`, `objectStore` and `clickhouse` maps.

**Implemented** column:

- ✅ Registered in `pkg/preflight/registry.go`.
- 🚧 Written on a feature branch, not yet merged.
- (blank) Planned.

Rows inherited from the original extension plan without a registry name keep `—` in the **Check** cell.
Feedback-driven additions use a proposed check name so implementation work can refer to them consistently;
the name is not final until it is registered in `pkg/preflight/registry.go`.

**Type** column:

- **static**: reads the CR only, and runs with `--offline`.
- **cluster**: makes read-only Kubernetes API calls, unless noted.
- **connection**: dials an external service from the machine running the check.

The feedback-driven tables at the end also call out the exact access a check needs. **Cluster read** means
Kubernetes `get`, `list`, or discovery only. **Authorization review** means creating a
`SelfSubjectAccessReview`, which evaluates permissions without creating the target resource. **Resource create**
means an active probe creates a temporary object and must clean it up. **Network egress** means the runner opens a
connection to a registry or service endpoint.

## MySQL

| Check | CR field | Type | A pass confirms | Implemented |
|---|---|---|---|---|
| `externalMysqlCheck` | `spec.mysql.*.externalMysql` | connection | `host` and `port` are set. A connection succeeds using the same TLS settings the operator puts in the app's DSN. The credentials authenticate, and the database exists (the operator never creates it). | ✅ |
| — (extends `externalMysqlCheck`) | `spec.mysql.*.externalMysql` | connection | The server is MySQL 8.0.0 or newer. | ✅ |
| — (extends `externalMysqlCheck`) | `spec.mysql.*.externalMysql` | connection | The user has the schema-level DDL and DML privileges that W&B migrations need. | ✅ |
| — (extends `externalMysqlCheck`) | `spec.mysql.*.externalMysql` | connection | The database uses `utf8mb4`/`utf8mb4_general_ci`; other values produce a passing advisory. Server defaults are also reported. | ✅ |
| `externalMysqlInClusterCheck` | `spec.mysql.*.externalMysql` | cluster (creates a probe pod) | A probe pod in the CR's namespace opens a TCP connection to `host:port`. This means the app's network path works: cluster DNS, VPC-only hosts, and egress policies. No credentials are sent. | 🚧 `feat/installer-auth-and-in-cluster-probes` |
| `managedMysqlApisCheck` | `spec.mysql.*.managedMysql` | cluster | The MOCO `MySQLCluster` API (`moco.cybozu.com/v1beta2`) is served, so the MOCO operator is installed. | ✅ |

## Redis

| Check | CR field | Type | A pass confirms | Implemented |
|---|---|---|---|---|
| `externalRedisCheck` | `spec.redis.*.externalRedis` | connection | `host` and `port` are valid. Redis is reachable over TCP, or over TLS when a TLS setting or CA is given. `AUTH` + `PING` succeed. | ✅ |
| — (extends `externalRedisCheck`) | `spec.redis.*.externalRedis` | connection | `INFO server` reports Redis 7.0.0 or newer. If the version is unavailable, the result is unknown. | ✅ |
| `externalRedisInClusterCheck` | `spec.redis.*.externalRedis` | cluster (creates a probe pod) | A probe Pod in the CR's namespace opens a TCP connection to `host:port`, proving the application's cluster DNS, private-network, and egress path. Authentication and TLS remain the responsibility of `externalRedisCheck`; no credentials are sent by this probe. | 🚧 `feat/installer-auth-and-in-cluster-probes` |
| `managedRedisApisCheck` | `spec.redis.*.managedRedis` | cluster | The OpsTree Redis APIs are served: `Redis`, or `RedisReplication` + `RedisSentinel` in sentinel mode. | ✅ |

## ClickHouse

| Check | CR field | Type | A pass confirms | Implemented |
|---|---|---|---|---|
| `externalClickHouseCheck` | `spec.clickhouse.*.externalClickhouse` | connection | `replicated` is a valid boolean and has a `clusterName` when true. A query over HTTP succeeds and the database exists. The native `tcpPort` is reachable. When replicated, the cluster is defined in `system.clusters` and Keeper/ZooKeeper is reachable. | ✅ |
| `externalClickHouseNonReplicatedInClusterCheck` | `spec.clickhouse.*.externalClickhouse` | cluster (creates probe pods) | For a non-replicated external ClickHouse, the HTTP endpoint and the native endpoint when selected are reachable from the CR namespace. URL credentials are not copied into probe Pods. | 🚧 `feat/installer-auth-and-in-cluster-probes` |
| `externalClickHouseReplicatedInClusterCheck` | `spec.clickhouse.*.externalClickhouse` | cluster (creates probe pods) | For a replicated external ClickHouse, the HTTP endpoint and the native endpoint when selected are reachable from the CR namespace. Replication topology and Keeper remain validated by the local replicated check. | 🚧 `feat/installer-auth-and-in-cluster-probes` |
| `managedClickHouseApisCheck` | `spec.clickhouse.*.managedClickhouse` | cluster | The Altinity `ClickHouseInstallation` and `ClickHouseKeeperInstallation` APIs are served. | ✅ |

## Object store

| Check | CR field | Type | A pass confirms | Implemented |
|---|---|---|---|---|
| `externalObjectStoreCheck` | `spec.objectStore.*.externalObjectStore` | connection | The bucket or container exists and the credentials can access it. **S3/S3-compatible:** a signed `HeadBucket` succeeds and the region matches. **GCS:** the service account gets a token and can list objects. **Azure:** the account key is accepted and the container exists. Ambient credentials (IAM role, workload identity) report `SKIPPED`. | ✅ |
| — (extends `externalObjectStoreCheck`) | `spec.objectStore.*.externalObjectStore` | connection | Optional: a write/read/delete probe object succeeds, which proves the credentials can do more than read. | |
| `externalObjectStoreS3InClusterCheck` | `spec.objectStore.*.externalObjectStore` | cluster (creates a probe pod) | The effective AWS S3 or S3-compatible endpoint is reachable from the CR namespace. Access keys and signed requests are not placed in the Pod. | 🚧 `feat/installer-auth-and-in-cluster-probes` |
| `externalObjectStoreGCSInClusterCheck` | `spec.objectStore.*.externalObjectStore` | cluster (creates probe pods) | The GCS Storage API is reachable from the CR namespace; the OAuth token endpoint is also checked for explicit service-account credentials. | 🚧 `feat/installer-auth-and-in-cluster-probes` |
| `externalObjectStoreAzureInClusterCheck` | `spec.objectStore.*.externalObjectStore` | cluster (creates a probe pod) | The selected storage account's Azure Blob endpoint is reachable from the CR namespace. The storage account key is not placed in the Pod. | 🚧 `feat/installer-auth-and-in-cluster-probes` |
| `managedObjectStoreApisCheck` | `spec.objectStore.*.managedObjectStore` | cluster | The SeaweedFS `Seaweed` API is served. | ✅ |

## Managed infrastructure

| Check | CR field | Type | A pass confirms | Implemented |
|---|---|---|---|---|
| `defaultStorageClassCheck` | `spec` when managed infrastructure is configured | cluster | A cluster default StorageClass exists, so PVCs for managed services can select a class. Multiple defaults produce a warning, and `WaitForFirstConsumer` is reported as deferred binding rather than a failure. | ✅ |
| `managedInfraNamespaceCheck` | `spec` when managed infrastructure uses a custom namespace | cluster | Every custom managed-infrastructure namespace exists. If `--isolation-namespaces` restricts the operator cache, every custom namespace is included in that watch scope. | ✅ |
| `clusterCapacityCheck` | `spec` | cluster | Some nodes are ready, schedulable, and tolerated by `spec.tolerations`. Together they have enough allocatable CPU and memory for the manifest's requests at `spec.size`, and every pod fits on at least one node. Pods already running are ignored, so a pass is necessary but not sufficient. | 🚧 `feat/Read-only-K8s-access-preflight` |
| `migrationCapacityCheck` | `spec` when legacy v1 application Deployments remain | cluster | Ready cluster capacity covers the manifest-derived v2 profile plus the active or desired legacy v1 application footprint during migration overlap. Failures call out a discovered Cluster Autoscaler `--max-nodes-total` limit when applicable. | ✅ |
| `crdOwnershipConflictCheck` | `spec` plus effective bundled-operator Helm settings | cluster | Pre-existing MOCO, Redis, SeaweedFS, and Altinity CRDs are either owned by the selected operator Helm release or by `wandb-crd-installer`, with no competing field manager owning their specs. Disabled bundled operators are ignored. | ✅ |
| `networkingControllerReadinessCheck` | `spec.networking` | cluster | The selected Ingress controller has a ready Deployment or Pod, or the selected GatewayClass has been accepted by its controller. AWS Load Balancer Controller configurations also report actionable warnings for unsafe target type and missing per-Service health-check paths. | ✅ |

## Installer authorization

| Check | CR field | Type | A pass confirms | Implemented |
|---|---|---|---|---|
| `installerPermissionsCheck` | `spec` | cluster (authorization review) | The kube context, API server, and OpenAPI endpoint respond, and the current installer identity may create or update the operator chart's required namespaces, CRDs, RBAC, admission resources, namespaced resources, and W&B CR. Existing ServiceAccounts selected by the CR are readable. | 🚧 `feat/installer-auth-and-in-cluster-probes` |

## Networking

| Check | CR field | Type | A pass confirms | Implemented |
|---|---|---|---|---|
| `ingressClassValidationCheck` | `spec.networking` (`mode: ingress`) | cluster | The named IngressClass exists and identifies a controller, or, if none is named, exactly one non-terminating default IngressClass exists. | ✅ |
| — | `spec.networking` (`mode: gateway`) | cluster | The Gateway API is served. | |
| `gatewayClassValidationCheck` | `spec.networking` (`mode: gateway`) | cluster | The managed class, or the class selected by an existing Gateway, exists and is `Accepted`. A managed `nginx` class also has the ClientSettingsPolicy API the operator creates. | ✅ |
| — | `spec.networking` (`mode: gateway`, existing Gateway) | cluster | The Gateway and listener exist, and the listener admits routes from the W&B namespace. | |
| `existingTLSSecretCheck` | `spec.networking.tls.secretName` | cluster | The existing TLS Secret contains a valid, unexpired certificate and private key covering the configured hostname. | ✅ |
| `certManagerIssuerCheck` | `spec.networking.tls.certManager.issuer` | cluster | The selected namespaced cert-manager Issuer exists and is `Ready`. | ✅ |
| `certManagerClusterIssuerCheck` | `spec.networking.tls.certManager.clusterIssuer` | cluster | The selected cluster-scoped cert-manager ClusterIssuer exists, is not terminating, and is `Ready`. | ✅ |
| `certManagerControllerCheck` | `spec.networking.tls.certManager` | cluster | The cert-manager controller itself has an available Deployment or ready Pod; the presence of only CRDs, webhook or CA injector components is insufficient. | ✅ |

## Global settings

| Check | CR field | Type | A pass confirms | Implemented |
|---|---|---|---|---|
| `proxyCheck` | `spec.global.proxy` | static | The proxy URLs are valid `http`/`https` URLs, including Secret-backed ones. Any credentials come only from Secrets. No `noProxy` entry is empty or contains a comma. | ✅ |
| — (extends `proxyCheck`) | `spec.global.proxy` | static | `noProxy` covers in-cluster addresses (advisory). The operator already adds the in-cluster entries itself, so this is a low priority. | |
| `customCACertsCheck` | `spec.global.customCACerts` | static | Every entry is complete PEM containing only `CERTIFICATE` blocks. Every certificate parses and is a CA, and each entry has at least one currently valid CA. Expired cross-signs are reported but don't fail the check. | ✅ |
| — | `spec.global.caCertsConfigMap` | cluster | The ConfigMap exists and every certificate in it parses as PEM. | |
| — | `spec.global.imagePullSecrets` | cluster | Each referenced Secret exists and is of type `kubernetes.io/dockerconfigjson`. | |
| — | `spec.wandb.serviceAccount` | cluster | When `create: false`, the named ServiceAccount exists. | |

## W&B server

| Check | CR field | Type | A pass confirms | Implemented |
|---|---|---|---|---|
| `serverManifestCheck` | `spec` | connection | The manifest for `spec.wandb.version` is published in the effective manifest repository: `spec.wandb.manifestRepository`, or the one derived from `spec.global.imageRegistry`. When an operator version is given, it also satisfies the manifest's `requiredOperatorVersion`. | ✅ |

## Additional feedback-driven checks

These proposals come from install and upgrade failures reported in `#operator-v2-feedback`. They are
deduplicated against the original extension plan and the checks above:

- External service completeness (`S1`) is already covered by the four external-service checks.
- Object-store endpoint parsing and provider-specific access (`S2`) are already covered by
  `externalObjectStoreCheck`.
- Registry reachability, credentials, and OCI manifest pulls (`C9`) are already covered by
  `serverManifestCheck`; image-pull Secret validation is already planned under Global settings.
- Where an item extends a planned check, the row below describes only the uncovered behavior. For example,
  `defaultStorageClassCheck` remains the read-only prerequisite check, while
  `storageProvisioningProbeCheck` actively proves that the CSI path can bind a volume.

### Cluster and installer prerequisites

| Proposed check | Pri | Stage | What it tests | Required access | On failure | Source |
|---|---|---|---|---|---|---|
| `certManagerControllerCheck` | P1 | in-cluster | Extends the planned TLS check by confirming the cert-manager controller is deployed and Available, not merely that its CRDs and an Issuer exist. | API discovery; `get`/`list` Deployments and Pods in the cert-manager namespace. | Block | C1 |
| `storageProvisioningProbeCheck` | P1 | probe | Extends `defaultStorageClassCheck` by creating a throwaway PVC, and a consumer Pod when `WaitForFirstConsumer` applies, then confirming the volume binds through the selected CSI driver. | Cluster read for StorageClasses; `create`, `get`, and `delete` PVCs and probe Pods in the probe namespace. | Block | C2 · 🚧 `feat/installer-auth-and-in-cluster-probes` |
| `kubernetesCompatibilityCheck` | P1 | in-cluster | The API server meets the supported Kubernetes minimum and serves required APIs such as `admissionregistration.k8s.io/v1` `ValidatingAdmissionPolicy`. | Kubernetes version endpoint and API discovery; no workload writes. | Block | C3 |
| `nodeArchitectureCheck` | P2 | in-cluster | Every schedulable node uses a supported architecture, currently `amd64`, unless the caller explicitly accepts an override. | Cluster-scoped `list` on Nodes. | Block, or warn with an explicit override | C4 |
| `networkingControllerReadinessCheck` | P2 | in-cluster | Extends the planned Ingress/Gateway checks by confirming the selected controller is running. For ALB, it also validates `target-type: ip` and per-Service health-check paths. | API discovery; read IngressClasses, GatewayClasses, Deployments, Pods, Ingresses, Gateways, and Services in the relevant namespaces. | Block for a missing controller; warn for unsafe ALB annotations | C5 |
| `crdOwnershipConflictCheck` | P1 | in-cluster | Pre-existing MOCO, Altinity, and other bundled CRDs do not have field managers or ownership metadata that will conflict with the chart's server-side apply, unless the bundled operator is disabled. | Cluster-scoped `get`/`list` on CRDs, including metadata and `managedFields`; read-only access to the selected chart values. | Block | C6 |
| `helmApplyModeCheck` | P1 | local + in-cluster | The installed release's Helm apply mode and the local Helm/wsm versions agree on client-side versus server-side apply and conflict handling. | Read local tool versions/config; `get` Helm release Secrets or ConfigMaps in the release namespace. | Block on upgrade | C7 |
| `telemetryCRDLifecycleCheck` | P2 | in-cluster | When full telemetry is enabled, VictoriaMetrics and Grafana CRDs are already served and the CRD-installer hook has not been disabled or suppressed by the GitOps path. | API discovery; cluster-scoped `get`/`list` on the required CRDs; read-only access to release/GitOps configuration. | Block when full telemetry is selected | C8 |
| `releaseCompatibilityCheck` | P1 | local + connection | wsm, Watchtower, the operator chart, and the requested server release form a supported combination; the normalized chart version exists in the OCI registry. | Read local version metadata and chart inputs; network egress to the OCI registry. | Block | C10 |
| `installerPermissionsCheck` | P2 | in-cluster | The kube context resolves, the API server and OpenAPI discovery respond, the target namespace exists or may be created, and the installer is authorized for required cluster-scoped resources. | API discovery and namespace read; `create` `SelfSubjectAccessReview`; no CRD or ClusterRole is actually created. | Block | C11 |
| `migrationCapacityCheck` | P1 | in-cluster | Extends `clusterCapacityCheck` by including the running v1 footprint during overlap and ensuring configured autoscaler maxima can reach the required capacity. | Cluster-scoped read on Nodes; read Pods and workload controllers in the v1/v2 namespaces; read autoscaler configuration when present. | Block | C12 |

### Service and CR consistency

| Proposed check | Pri | Stage | What it tests | Required access | On failure | Source |
|---|---|---|---|---|---|---|
| `referencedSecretsCheck` | P1 | local + in-cluster | Every Secret reference in the CR resolves to an existing Secret with the expected keys; values used as environment variables are valid UTF-8; configurations split across multiple Secrets are all represented. | `get` on referenced Secrets in the CR and managed-infrastructure namespaces; no Secret writes. | Block | S3 |
| `clickHouseIntentCheck` | P1 | local + in-cluster | Exactly one of managed or external ClickHouse is selected, and that intent agrees with any existing `ClickHouseInstallation` owned by or associated with the deployment. | Read the CR locally; API discovery and `get`/`list` ClickHouseInstallation resources. | Block | S4 |
| `clickHouseCompatibilityCheck` | P2 | local + connection | Extends `externalClickHouseCheck` by comparing the server version with the target manifest's minimum and ensuring HTTP/native protocol, TLS, ports, and replication settings agree with the connector. | Read referenced Secrets when used; network egress to ClickHouse HTTP and native endpoints; registry access for the target server manifest. | Warn, or block when enabled OLAP features require a newer version | S5 |
| `hostnameAndReapplySafetyCheck` | P1 | local + in-cluster | The hostname is non-empty and not localhost, networking mode is explicit, and applying the candidate CR over the live CR will not clear hostname or networking fields. | Read the candidate CR locally; `get` the live WeightsAndBiases CR for a read-only diff. | Block | S6 |
| `optionalComponentConsistencyCheck` | P3 | local | Bundled MOCO, Redis, SeaweedFS, and Weave toggles are consistent with the managed or external services declared in the CR and chart values. | Read-only access to the CR and chart values; no cluster access. | Warn | S8 |
| `objectStoreClientPathCheck` | P2 | probe | Browser-style CORS and Range requests accept the W&B origin, schemes are consistent, and the endpoint is resolvable from the intended SDK client path or is routed through `bucketProxy`. | Network egress to the object-store endpoint. An optional in-cluster vantage point additionally requires temporary probe-Pod create/get/delete. | Warn | N1 |
| `featureAvailabilityNoticeCheck` | P3 | local | The user is notified when Console is disabled or when external MySQL, Redis, or S3 means related managed-infrastructure dashboards will have no scrape data. | Read-only access to the CR; no cluster access. | Informational | A1 |

### Migration-specific checks

These checks only apply when a v1 CR, converted resources, or an existing migration is present.

| Proposed check | Pri | Stage | What it tests | Required access | On failure | Source |
|---|---|---|---|---|---|---|
| `legacyCRTakeoverCheck` | P1 | migration | An existing `apps.wandb.com/v1` WeightsAndBiases CR is detected before installation and the user explicitly acknowledges immediate conversion and takeover. | API discovery and `get`/`list` on v1 WeightsAndBiases CRs; local acknowledgement state; no CR writes. | Block until acknowledged | M1 |
| `legacySettingsParityCheck` | P2 | migration | v1 environment variables, `extraEnv`, OIDC group mapping, and settings without direct v2 fields are reported with their required `legacyOverrides` mapping. | Read the v1 and candidate v2 CRs or conversion input locally; cluster `get` only when reading the live v1 CR. | Warn | S7 |
| `migrationJobHealthCheck` | P2 | migration | No failed or stale `wandb-gorilla` migration Job exists, and the CR is not stuck with migration reason `Failed`, especially after a server-version change. | `get`/`list` Jobs and the WeightsAndBiases CR in the deployment namespace. | Warn; block a version bump | M2 |
| `convertedSecretDriftCheck` | P3 | migration | Operator-owned `wandb-*-converted` Secrets contain no hand-added keys or values that a conversion rerun would replace. | `get` on converted Secrets in the deployment namespace; no Secret writes. | Warn | M3 |
