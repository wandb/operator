# Separating infrastructure reconciliation from W&B

**Operator v2 implementation and proposed follow-up work**

For the previous and current ownership models, see
[Infrastructure ownership and reconciliation](infrastructure_walkthrough.md).

The manager runs **one controller per service kind** and creates one
namespaced resource per configured instance. The `apps.wandb.com/v2` W&B
spec stays compatible. W&B resolves the server manifest and sizing and
coordinates the installation. Third-party operators still run the workloads.

Existing **2.0.0-beta.9 and 2.0.0-beta.10** installations must upgrade in
place. The [migration plan](resource_retention.md#upgrades-and-recovery)
adopts existing resources during the operator upgrade, preserves identities
and data, and blocks W&B deletion until ownership is verified. Customers
keep the same W&B CR and server version.

For [retention](resource_retention.md), W&B owns all five kinds through
Kubernetes controller references when they share a namespace. An admission
webhook rejects premature deletion of any instance. Each instance owns its
service resources and records their UIDs and claims locally. W&B keeps one
summary per key. A namespace override uses an explicit UID binding and
[Argo CD tracking](resource_retention.md#argo-cd).

The [pre-GA status change](#v2-compatibility-contract) replaces individual
connection selectors with one Secret reference. **Update WSM and the copy
bundled with Watchtower before release.** Reducing Application status is
a separate proposal. The estimates below model both changes together.

## Implemented service controllers

The [instance planner](../../../internal/controller/reconciler/instances.go)
registers objects by key, namespace, name and UID. It reserves
a creation token before creating each object. A retry can complete an
interrupted registration without claiming an unrelated object by name.
Registration and ownership transfer can proceed before the server manifest
is available. Provisioning waits for the sized spec.

| Existing W&B input | API type | Controller | Managed resources |
| --- | --- | --- | --- |
| `spec.mysql[key]` | [`MySQLInstance`](../../../api/v2/mysqlinstance_types.go) | [`MySQLInstanceReconciler`](../../../internal/controller/mysqlinstance_controller.go) | MOCO MySQLCluster, my.cnf and connection Secret |
| `spec.objectStore[key]` | [`ObjectStoreInstance`](../../../api/v2/objectstoreinstance_types.go) | [`ObjectStoreInstanceReconciler`](../../../internal/controller/objectstoreinstance_controller.go) | Seaweed, its S3 configuration and connection Secret |
| `spec.clickhouse[key]` | [`ClickHouseInstance`](../../../api/v2/clickhouseinstance_types.go) | [`ClickHouseInstanceReconciler`](../../../internal/controller/clickhouseinstance_controller.go) | ClickHouseInstallation, Keeper, managed service account and connection Secret |
| `spec.kafka.managedKafka` | [`BufstreamInstance`](../../../api/v2/bufstreaminstance_types.go) | [`BufstreamInstanceReconciler`](../../../internal/controller/bufstreaminstance_controller.go) | Bufstream and etcd Applications, configuration, managed credentials, service account, optional SCC binding and connection Secret |
| `spec.redis[key]` | [`RedisInstance`](../../../api/v2/redisinstance_types.go) | [`RedisInstanceReconciler`](../../../internal/controller/redisinstance_controller.go) | Standalone or Sentinel roots and connection Secret |

Each controller takes a concrete instance type through its own phase switch.
For example, an active [MySQL reconcile](../../../internal/controller/reconciler/mysql_instance.go)
manages my.cnf and the MOCO cluster, observes health and publishes the
connection Secret. An active [ClickHouse reconcile](../../../internal/controller/reconciler/clickhouse_instance.go)
handles Keeper, the server and the connection Secret. Neither loads W&B or
the server manifest. The controllers share [lifecycle checks and status updates](../../../internal/controller/reconciler/instance_reconcile.go).
Only adoption and purge need live inventory discovery. Active storage checks
use indexed StatefulSet and PVC cache lookups. MySQL also checks new claim
names before creating or enlarging a cluster.

W&B resolves the manifest, sizing, defaults, images, registry, pull Secret
references and effective policies. It still handles database initialization,
migrations and application rollout. The [service summary](../../../api/v2/infra_instance_types.go)
on W&B contains identity, policy, health, a connection Secret reference and
cleanup progress. Detailed conditions and resource identities stay on the
instance. The [schema comparison](infrastructure_walkthrough.md#schema-size)
shows how the smaller W&B status and five additional CRDs affect the
generated YAML. The W&B v2 spec schema is unchanged.

### Credentials and dependencies

MOCO generates the `moco-<cluster>` user Secret. The MySQL controller reads
`WRITABLE_PASSWORD` and writes `<cluster>-connection` for the init Job and
applications. The Oracle-era `<cluster>-db-password` Secret was still created
by beta.9 and beta.10. [Adoption](resource_retention.md#upgrades-and-recovery)
preserves verified copies. Active reconciliation never creates or reads it.

External MySQL, Redis, ClickHouse and object stores receive `spec.external`
Secret key selectors. [W&B writes literal inputs](../../../internal/controller/reconciler/instance_credentials.go)
to a private instance-owned Secret. User-supplied Secrets remain outside the
service inventory. The controllers watch input Secrets and their own provider
objects. Each publishes a connection Secret in its service namespace.
For a namespace override, W&B projects a verified copy into its namespace for
the init Job and applications. That copy belongs to W&B. The service keeps
its original Secret on detach.

Managed ClickHouse and [Bufstream](../../../internal/controller/reconciler/bufstream_instance.go)
select `objectStore[clickhouse]` or `objectStore[bufstream]`, respectively,
falling back to `objectStore[default]`. They pin the store's key, namespace,
name and UID. [Dependency watches](../../../internal/controller/instance_watches.go)
include the store and its output Secret. A consumer waits for the bound,
active store to be ready at its current generation and verifies the
connection Secret's identity and owner. Cross-namespace consumers keep
an instance-owned copy in their own namespace. ClickHouse also keeps a
private copy for external stores so it can verify the disk endpoint before
rotating credentials. Neither service supports changing its storage
destination. The binding and ClickHouse disk prefix survive retirement
and reattachment. The W&B DELETE guard rejects purging a store required
by a retained consumer. Purge waits for consumers before removing their store.

ClickHouse and Keeper use Altinity's `Retain` PVC reclaim policy in both
modes. A Keeper StatefulSet can reappear briefly during vendor teardown.
If the provider has already deleted its claim, Kubernetes allocates a new
one with a different UID. During purge, the controller removes ClickHouse
first. It sets `spec.stop` on Keeper, waits for Altinity to acknowledge the stopped
generation and verifies zero replicas before deleting Keeper. It waits for
the workloads to disappear, then explicitly removes verified PVCs.

## Redis topology

The [`RedisInstance`](../../../api/v2/redisinstance_types.go) and its
[controller](../../../internal/controller/redisinstance_controller.go) handle
standalone and Sentinel deployments. Each key in W&B `spec.redis` gets a
namespaced instance. Run `kubectl get redisinstances -n <namespace>`
to see the active topology, state and readiness.

| Installation | Behavior |
| --- | --- |
| New managed Redis, including `dev` | Three Redis pods with persistent storage and three Sentinel pods. Budget for six pods and three claims per key. The existing Sentinel switch remains accepted for spec compatibility. |
| Existing beta.9 or beta.10 standalone | Transfer the Redis and connection Secret owner references in place. Keep the same endpoint and PVC. Size changes adjust compute and may restart the pod. Standalone stays standalone until a separate data migration can be verified. |
| Existing Sentinel | Adopt RedisReplication, RedisSentinel, the connection Secret and verified claims. Monitor the primary by its pod DNS name so IP changes during a rollout can be resolved. |
| External Redis | Resolve the supplied endpoint and credentials through selectors. Manage the generated connection Secret and any private literal inputs. |

The [instance reconciler](../../../internal/controller/reconciler/redis_instance.go)
pins topology from live resources and stops on conflicting roots or ownership.
It waits for an elected primary and ready data and Sentinel pods before changing
replication compute. Resizing preserves existing claim templates. Volume expansion
is separate work. [Claim discovery](../../../internal/controller/reconciler/redis_storage.go)
checks the StatefulSet owner, template, provider or installation labels and
recorded UIDs. Missing roots during normal reconciliation never trigger purge.

## Instance lifecycle

[Registration](../../../internal/controller/reconciler/instance_registration.go)
starts with the W&B cleanup finalizer and a creation token. W&B records the
returned instance UID in its summary before binding the child. A server-side
dry-run DELETE must return the expected denial from the instance guard.
Only then does W&B set `spec.boundUID` and attach a controller reference
where the namespace permits it. W&B probes the expected resource names
once during binding to choose the initial phase.

| `spec.phase` | Work |
| --- | --- |
| Empty (pending) | Wait for registration without an owner reference or provisioning. |
| `AdoptBeta` | For existing beta resources, confirm W&B DELETE protection, verify the live installation and inventory, transfer direct ownership in place and acknowledge with `status.adopted`. W&B then sets `Active`. |
| `Active` | Fresh instances start here after binding. Provision from resolved inputs once `spec.configured` is true. |
| `Retired` | When W&B removes a key, stop provisioning and preserve the binding and last effective policy. The instance still participates in W&B deletion. |
| `Detach` | Verify the live release request, unlink from W&B and acknowledge. Leave downstream resources untouched and the retained instance inactive. |
| `Purge` | Verify the live request and inventory, record UIDs, remove roots in service order, wait for workloads and clean up verified remaining artifacts. W&B records completion and deletes the empty instance last. |

## Deletion and rollout boundaries

Both [validating webhooks](../../../deploy/operator/templates/webhooks.yaml)
fail closed. The [W&B guard](../../../internal/webhook/v2/instance_retention.go)
blocks W&B DELETE through v2 during incomplete registration or transfer,
on legacy provider roots still controlled by W&B, or on unsafe dependency
policies. The [instance guard](../../../internal/webhook/v2/instance_admission.go)
restricts writes to the operator with narrow exceptions for orphaning and
foreground cleanup. It denies user and GC DELETE, including late retries
after unlink. An operator DELETE needs matching UID and resource version
preconditions, a terminating installation and both purge confirmations.

Helm and Kustomize supply `POD_NAMESPACE` and `POD_SERVICE_ACCOUNT` through
the downward API. Supply both in custom deployments. When using an existing
service account, explicitly set `wandb-operator.serviceAccount.name`.

Keep the guards registered while attached or retained instances exist.
Removing protection exposes native references to GC. A detached instance
can block namespace teardown. Direct deletion of provider resources and
namespace deletion are outside the W&B deletion guarantee.

The [pre-upgrade barrier and rollback safeguards](resource_retention.md#upgrades-and-recovery)
remain release work. Do not restart a beta writer after adoption begins.
Installation-wide manifest Secrets still use the original W&B finalizer.
Foreground deletion can race their detach.

### Checking an upgrade

Run `./bin/westest run local-kind-operator-upgrade --param fromOperatorVersion=2.0.0-beta.10 --operator-repo ../operator --keep`
from the westest checkout. Use `2.0.0-beta.9` for the other supported
baseline. Keep the server version fixed. Use the run-specific kubeconfig.

1. During `install-old`, record W&B, provider, generated Secret and PVC
   UIDs. Record the Redis kind and put a short-lived test key in Redis.
2. After `upgrade`, compare the same UIDs and read the key. Verify that
   each same-namespace instance references the W&B UID, transferred
   instances report `status.adopted` and configured keys reach `Active`.
   Check provider ownership against each instance UID and verify any
   cross-namespace projections.
3. Use a fresh run per policy. Pause reconciliation with admission still
   serving and delete W&B with foreground propagation. Confirm GC cannot
   delete the instances. Resume reconciliation. For detach, restart the
   retained workloads and verify UIDs and the test key. For purge, check
   that both the recorded UIDs and their names disappear, including Keeper
   PVCs. Destroy the specific run with westest when finished.

## Historical baseline on main

The [parent reconciler](https://github.com/wandb/operator/blob/9067529b/internal/controller/reconciler/reconcile_v2.go#L212-L305)
resolves the manifest and sizing, then runs five write, five read and five
status inference calls. Four services iterate instance maps. Kafka is a
singleton. A five-second migration retry or an [Application status event](https://github.com/wandb/operator/blob/9067529b/internal/controller/weightsandbiases_controller.go#L141-L152)
can repeat this entire sequence. An unready provider sends the installation
back through it after a minute. This couples retries even when none of the
other providers needs work.

[Redis inference](https://github.com/wandb/operator/blob/9067529b/internal/controller/reconciler/redis.go#L209-L255)
illustrates a second cost. Each instance deep-copies W&B before updating
its part of status. The [comparison helper](https://github.com/wandb/operator/blob/9067529b/internal/controller/reconciler/status_update.go)
skips unchanged writes. Several changed instances can each trigger a full W&B
status update in the same pass. Actual write rates still need measurement.

### Schema size and object size tell different stories

For [main at 9067529b](https://github.com/wandb/operator/tree/9067529b),
the [generated W&B CRD](https://github.com/wandb/operator/blob/9067529b/config/crd/bases/apps.wandb.com_weightsandbiases.yaml)
is 386,183 bytes of YAML. Its v2 OpenAPI schema is 131,041 bytes as compact
UTF-8 JSON. The table measures schema property values separately, excluding
the enclosing keys and separators.

| W&B v2 schema | Total bytes | Five infrastructure fields | Main contributor |
| --- | ---: | ---: | --- |
| `spec` | 89,671 | 62,934 (70%) | Five copies of managed `affinity` account for 37,880 bytes |
| `status` | 41,235 | 19,952 (48%) | Infra connection schemas account for 15,923 bytes. `wandb.applications` adds another 16,127 bytes outside infra |

A map's schema appears once regardless of how many instances run. Splitting
controllers leaves the 89,671-byte spec schema in place. Each new CRD adds
schema even when Go types are shared. Compact status reduces live object
size immediately after the writer switches. The W&B schema shrinks only
when obsolete status fields can be removed safely.

For actual objects, I measured 89 distinct ready v2 installations in local
WESTest `cluster/wandb-cr.redacted.yaml` snapshots. I selected the highest
numeric resource version per UID among ready samples with Applications and
`mysqlStatus.default`. They had 13–14 Applications and 5–6 infrastructure
instances. These historical test runs measure serialized size. Production
traffic and write frequency may differ.

| Compact JSON, measured per installation | Median bytes |
| --- | ---: |
| W&B spec | 2,399 |
| W&B status | 16,947 |
| `status.wandb.applications` alone | 8,382 |
| Five infrastructure status fields combined | 6,988 |
| Of those, connection objects alone | 3,634 |

**Application already has its own controller**, yet W&B [copies its whole status](https://github.com/wandb/operator/blob/9067529b/internal/controller/reconciler/reconcile_v2.go#L707),
including [workload, rollout and autoscaler details](https://github.com/wandb/operator/blob/9067529b/api/v2/application_types.go#L105-L119).
Creating infrastructure CRs and copying their statuses would repeat this cost.

I reserialized the same samples, leaving unrelated status fields unchanged.
All 454 infrastructure entries with published connections had one distinct
Secret name across their nonempty selectors.

| Cumulative change to the samples | Median W&B status bytes |
| --- | ---: |
| Keep only `ready` per Application | 8,921 |
| Also keep just `ready`, `state` and `connectionSecretRef.name` per service instance | 2,371 |
| Also simulate one retention entry per instance | 3,332 |

The last row uses each installation's namespace, generated instance names,
36-character UIDs and `detach`. It excludes dependency edges, retired
instances, installation-wide targets and in-flight cleanup. Measure those
separately before setting a size budget.

## Alternatives

| Design | Reconciliation and status | Retention and API cost |
| --- | --- | --- |
| Provider settings or DELETE admission alone | Same parent loop, writes and schema | Useful [additional safeguards](retention_alternatives.md). They cannot keep all service dependencies alive on their own. |
| [PR 441](https://github.com/wandb/operator/pull/441) or independent roots with a W&B inventory | Both keep provider work in W&B. The PR adds graph discovery and ConfigMap writes. The parent inventory grows with claims. | Independent roots solve the GC race without new kinds. Choose this if deletion is the only goal. |
| Split Go functions or run separate workers against W&B | Functions still share a retry. Separate queues can isolate work, but workers need coordination around the same status resource version. | No new API. Still needs an independent retention design and somewhere to store instance state. |
| One infrastructure CR for the whole installation | Moves work out of W&B but keeps all services on one retry schedule and one status object. | One new schema. Mixed detach and purge still need per-instance bookkeeping inside it. |
| One shared `InfrastructureInstance` kind, one object per instance | With its own controller it can isolate retries and hold local status just as well as five kinds. A passive ownership wrapper leaves the loop intact. | One new schema. A typed union combines five schemas and has to validate the selected branch. Reading configuration back from W&B couples the instance to a parent that can disappear. |
| **Typed instance kinds with controllers** | Each kind watches its own inputs and resources. Each instance has its own retry key, status and cleanup record. | Protected ownership needs admission. Adds five schemas, watches, RBAC, upgrades and compatibility tests. Provider changes can evolve separately. |

The case for separate kinds is the difference between a Redis topology, a
MySQL cluster, a ClickHouse/Keeper pair and a Bufstream/etcd pair.
Each has its own validation, outputs and recovery steps. Each controller
can retry a single key without running provisioning for another service.

## Ownership and dependencies

```mermaid
flowchart TD
    W[WeightsAndBiases] --> M[MySQLInstance]
    W --> R[RedisInstance]
    W --> C[ClickHouseInstance]
    W --> B[BufstreamInstance]
    W --> O[ObjectStoreInstance]
    M --> DB[MOCO MySQLCluster]
    R --> P[RedisReplication and RedisSentinel]
    C --> H[ClickHouse and Keeper]
    B --> A[Bufstream and etcd Applications]
    O --> S[Seaweed]
    C -. reads .-> O
    B -. reads .-> O
```

Solid arrows show same-namespace Kubernetes ownership for a managed
installation using a shared store and new Redis. A second Redis key creates
a second `RedisInstance`. Bufstream is the only supported Kafka
implementation. The [deletion sequence](resource_retention.md#deletion-sequence)
also applies to external connections and retired keys.

## v2 compatibility contract

**Spec compatibility is required.** Keep today's field names, types,
defaults, managed and external forms, instance keys, name overrides and
retention precedence. Keep `spec.kafka` as a singleton. Preserve literal and Secret
inputs and the v1 conversion path. Resolve sizing and dependencies into
operator-created instances without rewriting user spec or requiring users
to apply child manifests. The existing W&B API remains the user interface.

### Infrastructure status

The pre-GA status contract changes for all five services. The maps
`mysqlStatus`, `redisStatus`, `objectStoreStatus` and `clickhouseStatus` keep
the keys from the spec. The singleton `kafkaStatus` describes a
`BufstreamInstance` directly. Existing `ready` and `state` paths are stable.
Application and telemetry status are unchanged.

```yaml
status:
  mysqlStatus:
    default:
      ref: {name: wandb-mysql, namespace: ml, uid: i-21}
      onDelete: detach
      ready: true
      state: Healthy
      connectionSecretRef: {name: wandb-mysql-connection}
```

- W&B reserves `ref.creationID` before creation. It replaces that token with
  the verified instance UID. An old beta health entry alone cannot authorize
  adoption or deletion.
- The instance publishes `connectionSecretRef` for its generated Secret in
  the service namespace. W&B projects the reference and health only for
  an active, registered instance at the current generation. Credentials stay in Secrets.
  The [pod resolver](../../../internal/controller/reconciler/pods.go) also
  handles older manifests that read dotted ClickHouse topology fields.
- Removing a key sets `state: Retired` and clears readiness and the Secret
  reference. W&B keeps the UID and last effective policy for cleanup.
  Health updates preserve these fields and any release checkpoints.
- During deletion, W&B requests `release` on the summary and waits for
  `status.released` on the instance. W&B records `purged: true` before
  deleting an empty instance so retries can distinguish a completed purge
  from an unexpected loss.

## Release prerequisites

1. **Update WSM and Watchtower before shipping.** WSM's MySQL admin commands
   in `pkg/appadmin/mysql.go` read `status.mysqlStatus.default.connection`.
   Update WSM to read `status.mysqlStatus.default.connectionSecretRef.name`
   in the W&B namespace, then refresh the WSM version bundled with Watchtower.
   Read `Host`, `Port`, `Database`, `Username` and `Password` from the Secret.
   Preserve optional `Tls`, `SslCa`, `SslCert` and `SslKey` handling. Fall back
   to the old selectors for beta.9 and beta.10. Test both shapes with TLS,
   without TLS and while a connection is pending. The operator publishes
   only the new shape.
2. **Validate both direct upgrades.** Run the
   [upgrade matrix](resource_retention.md#beta-upgrade-matrix) against
   beta.9 and beta.10. Check v1 conversion, old manifests, data and resource
   identity, mixed deletion policies, shared stores and interrupted adoption.
   Helm rollback leaves the newer CRD installed. Prevent a beta writer
   from restarting after transfer begins.
3. **Verify installation-wide retention.** Cover manifest Secrets and
   the [remaining migration safeguards](resource_retention.md#upgrades-and-recovery).
   Measure status size, writes, retries and conflicts before deciding whether
   to reduce Application entries.
