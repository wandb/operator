# Separating infrastructure reconciliation from W&B

**Operator v2 implementation and proposed follow-up work**

The manager runs **one controller per service kind** and creates one
namespaced resource per configured instance. The `apps.wandb.com/v2` W&B
spec stays compatible. W&B resolves the server manifest and sizing and
coordinates the installation. Third-party operators still run the workloads.

Existing **2.0.0-beta.9 and 2.0.0-beta.10** installations must upgrade in
place. The [migration plan](resource_retention.md#upgrades-and-recovery)
adopts existing resources during the operator upgrade, preserves identities
and data, and blocks W&B deletion until ownership is verified. Customers
keep the same W&B CR and server version.

For [retention](resource_retention.md), each instance owns its service
resources and records their UIDs and claims locally. W&B keeps a reference,
policy and dependencies for each instance. **No instance is a Kubernetes
dependent of W&B.** This protects detach during controller downtime. Direct
deletion of an instance can have a separate, optional guard.

I propose **a pre-GA change to the v2 status contract** once readers are
ready. Application summaries can ship independently of the infrastructure
controllers. With one connection Secret reference per instance and basic
retention records, the estimated median status drops from 16,947 to 3,332
bytes. Separate controllers isolate retries.

## Implemented service controllers

The [instance planner](../../../internal/controller/reconciler/instances.go)
registers independent objects by key, namespace, name and UID. It reserves
a creation token before creating each object. A retry can complete an
interrupted registration without claiming an unrelated object by name.
Registration and ownership transfer can proceed before the server manifest
is available. Provisioning waits for the sized spec.

| Existing W&B input | API type | Controller | Managed resources |
| --- | --- | --- | --- |
| `spec.mysql[key]` | [`MySQLInstance`](../../../api/v2/mysqlinstance_types.go) | [`MySQLInstanceReconciler`](../../../internal/controller/mysqlinstance_controller.go) | MOCO MySQLCluster, my.cnf, password and connection Secrets |
| `spec.objectStore[key]` | [`ObjectStoreInstance`](../../../api/v2/objectstoreinstance_types.go) | [`ObjectStoreInstanceReconciler`](../../../internal/controller/objectstoreinstance_controller.go) | Seaweed, its S3 configuration and connection Secret |
| `spec.clickhouse[key]` | [`ClickHouseInstance`](../../../api/v2/clickhouseinstance_types.go) | [`ClickHouseInstanceReconciler`](../../../internal/controller/clickhouseinstance_controller.go) | ClickHouseInstallation, Keeper, managed service account and connection Secret |
| `spec.kafka.managedKafka` | [`BufstreamInstance`](../../../api/v2/bufstreaminstance_types.go) | [`BufstreamInstanceReconciler`](../../../internal/controller/bufstreaminstance_controller.go) | Bufstream and etcd Applications, configuration, managed credentials, service account, optional SCC binding and connection Secret |
| `spec.redis[key]` | [`RedisInstance`](../../../api/v2/redisinstance_types.go) | [`RedisInstanceReconciler`](../../../internal/controller/redisinstance_controller.go) | Standalone or Sentinel roots and connection Secret |

The manager registers each controller separately. Each watches its own
provider resources and reconciles one instance key at a time. The service
files define the desired configuration, provisioning logic and shutdown
order. For example, [ClickHouse](../../../internal/controller/reconciler/clickhouse_instance.go)
stops Keeper after the server is gone, and [Bufstream](../../../internal/controller/reconciler/bufstream_instance.go)
removes its broker before etcd.

MySQL, ObjectStore, ClickHouse and Bufstream share the
[adoption and release checks](../../../internal/controller/reconciler/instance_reconcile.go)
and [resource inventory](../../../internal/controller/reconciler/instance_inventory.go).
They record provider and volume UIDs in instance status. An external instance
owns only the generated connection Secret. The inventory checks direct
beta ownership before transfer. It only accepts an ownerless
MOCO password Secret alongside a verified cluster, matching installation
labels and both password keys. Seaweed retains ownership of its S3 config.

W&B stores `status.infraInstances` keyed by `Kind/key` and
`status.redisInstances` keyed by Redis instance name. Each service summary
still publishes state, readiness and connection selectors. Detailed provider
conditions live on the instance. The two reference maps add 1,434 bytes to
the generated W&B CRD YAML relative to `9067529b`. The larger status
reduction discussed below remains a proposal.

ClickHouse and Bufstream bind to the UID of their selected object store.
The [DELETE guard](../../../internal/webhook/v2/instance_retention.go)
rejects an incomplete transfer and a plan that purges the store of a
retained consumer. Purge waits for the store's consumers and then removes
the store. A retired key remains in the inventory until W&B deletion.

ClickHouse and Keeper use Altinity's `Retain` PVC reclaim policy in both
modes. A Keeper StatefulSet can reappear briefly during vendor teardown.
If the provider has already deleted its claim, Kubernetes allocates a new
one with a different UID. During purge, the controller removes ClickHouse first. It sets
`spec.stop` on Keeper, waits for Altinity to acknowledge the stopped
generation and verifies zero replicas before deleting Keeper. It waits for
the workloads to disappear, then explicitly removes verified PVCs.

## Redis topology

The [`RedisInstance`](../../../api/v2/redisinstance_types.go) and its
[controller](../../../internal/controller/redisinstance_controller.go) handle
standalone and Sentinel deployments. Keep configuring `spec.redis` on W&B. Each key gets one
independent namespaced instance. Run `kubectl get redisinstances -n <namespace>`
to see the active topology, state and readiness.

| Installation | Behavior |
| --- | --- |
| New managed Redis, including `dev` | Three Redis pods with persistent storage and three Sentinel pods. Budget for six pods and three claims per key. The existing Sentinel switch remains accepted for spec compatibility. |
| Existing beta.9 or beta.10 standalone | Transfer the Redis and connection Secret owner references in place. Keep the same endpoint and PVC. Size changes adjust compute and may restart the pod. Standalone stays standalone until a separate data migration can be verified. |
| Existing Sentinel | Adopt RedisReplication, RedisSentinel, the connection Secret and verified claims. Monitor the primary by its pod DNS name so IP changes during a rollout can be resolved. |
| External Redis | Keep the supplied endpoint and credentials on W&B. Manage the generated connection Secret only. |

The [instance reconciler](../../../internal/controller/reconciler/redis_instance.go)
pins topology from live resources and stops on conflicting roots or ownership.
It waits for an elected primary and ready data and Sentinel pods before changing
replication compute. Resizing preserves existing claim templates. Volume expansion
is separate work. [Claim discovery](../../../internal/controller/reconciler/redis_storage.go)
checks the StatefulSet owner, template, provider or installation labels and
recorded UIDs. Missing roots during normal reconciliation never trigger purge.

## Deletion and rollout boundaries

The Helm DELETE webhook rejects W&B deletion until adoption completes.
With annotation tracking, Argo CD can show an instance at the Application
root. Detach removes the copied tracking metadata and stops reconciliation.
Purge deletes verified provider objects, waits for their workloads to disappear,
then removes the output Secret and inventoried PVCs. The parent waits for
acknowledgement before finishing cleanup.

**Rollout boundary.** The admission guard takes
effect once the new Helm webhook is active. The cluster-wide pre-upgrade
barrier and rollback protections in the [migration plan](resource_retention.md#upgrades-and-recovery)
remain release work. Do not run a beta writer after adoption begins. Direct
instance or namespace deletion is outside the W&B deletion guarantee.
Installation-wide manifest Secrets still use the original W&B finalizer.
Until that migration lands, foreground deletion can race their detach.

### Checking an upgrade

Run `./bin/westest run local-kind-operator-upgrade --param fromOperatorVersion=2.0.0-beta.10 --operator-repo ../operator --keep`
from the westest checkout. Use `2.0.0-beta.9` for the other supported
baseline. Keep the server version fixed. Use the run-specific kubeconfig.

1. During `install-old`, record W&B, provider, generated Secret and PVC
   UIDs. Record the Redis kind and put a short-lived test key in Redis.
2. After `upgrade`, compare the same UIDs and read the key. Verify that
   every instance has no owner and reports `status.adopted`. Verify the
   provider roots now reference the corresponding instance UID.
3. In a disposable run, delete W&B with foreground propagation. Check
   retained identities and the test key for detach. For purge, check that
   both the recorded UIDs and their names disappear, including Keeper PVCs. Use a fresh run per policy.
   Destroy the specific run with westest when finished.

## Baseline before the pilot

The [parent reconciler](https://github.com/wandb/operator/blob/9067529b/internal/controller/reconciler/reconcile_v2.go#L212-L305)
resolves the manifest and sizing, then runs five write, five read and five
status inference calls. Four services iterate instance maps. Kafka is a
singleton. A five-second migration retry or an [Application status event](../../../internal/controller/weightsandbiases_controller.go#L141-L152)
can repeat this entire sequence. An unready provider sends the installation
back through it after a minute. This couples retries even when none of the
other providers needs work.

[Redis inference](https://github.com/wandb/operator/blob/9067529b/internal/controller/reconciler/redis.go#L209-L255)
illustrates a second cost. Each instance deep-copies W&B before updating
its part of status. The [comparison helper](../../../internal/controller/reconciler/status_update.go)
skips unchanged writes. Several changed instances can each trigger a full W&B
status update in the same pass. Actual write rates still need measurement.

### Schema size and object size tell different stories

For [main at 9067529b](https://github.com/wandb/operator/tree/9067529b),
the [generated W&B CRD](../../../config/crd/bases/apps.wandb.com_weightsandbiases.yaml)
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

**Application already has its own controller**, yet W&B [copies its whole status](../../../internal/controller/reconciler/reconcile_v2.go#L707),
including [workload, rollout and autoscaler details](../../../api/v2/application_types.go#L105-L119).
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
| **Typed instance kinds with controllers** | Each kind watches its own inputs and resources. Each instance has its own retry key, status and cleanup record. | Same independent ownership as the shared kind. Adds five schemas, watches, RBAC, upgrades and compatibility tests. Provider changes can evolve separately. |

The case for separate kinds is the difference between a Redis topology, a
MySQL cluster, a ClickHouse/Keeper pair and a Bufstream/etcd pair.
Each has its own validation, outputs and recovery steps. Share lifecycle code
across them. If the pilot shows the only provider-specific state is a reference
and a connection Secret, prefer the single kind instead.

## Proposed ownership and work

```mermaid
flowchart TD
    A[Argo CD Application] -. displays .-> W[WeightsAndBiases]
    A -. displays .-> R[RedisInstance]
    W -. desired inputs and policy .-> R
    R -. readiness and connection reference .-> W
    R -->|owns| P[RedisReplication and RedisSentinel]
    R -->|owns| S[Generated Secret in the same namespace]
    P -->|owns| T[Provider workloads]
    W -->|owns| C[Disposable server Application]
```

Solid edges represent Kubernetes ownership. Each service kind follows
the `<Service>Instance` convention so its name stays independent of the
application that uses it. A second Redis key creates a second `RedisInstance`.
The other kinds are `MySQLInstance`, `ClickHouseInstance`,
`ObjectStoreInstance` and `BufstreamInstance`.

Bufstream is the only supported Kafka implementation. The operator
creates one `BufstreamInstance` for `spec.kafka.managedKafka`. Its controller
manages the Bufstream and etcd Applications together.

The implementation reads installation identity, external connection settings and
release requests from `WeightsAndBiases`. Supporting another application
will require a way to resolve those inputs for its parent kind.

1. **W&B plans the installation.** Resolve the manifest, sizing, instance
   keys, global defaults, policy and dependencies once per changed input.
   Write each instance only when its effective inputs change. Include the
   installation UID, original key, typed inputs and Secret references. Avoid
   copying the entire W&B spec, manifest or credential values. W&B keeps
   support tooling, networking, migration ordering, database initialization,
   topic requirements and server rollout.
2. **Each instance reconciles one service.** Watch its provider roots, claims,
   configuration, referenced Secrets and dependencies. Move write, read,
   status inference and service cleanup here. A retry for `redis[cache]`
   does no MySQL work. External mode only resolves connections and manages
   generated outputs under the global policy. Never own customer inputs.
   Keep cross-namespace outputs explicit and UID-checked.
   Publish conditions, `observedGeneration`, a connection Secret reference
   and a revision that changes on rotation. Keep detailed diagnostics here.
3. **Dependencies wake their consumers.** ClickHouse and Bufstream watch the
   selected object store (`clickhouse` or `bufstream`, falling back to
   `default`). Record the actual dependency UID. A changed store or rotated
   Secret must invalidate the dependent's readiness until applied. Refuse a
   plan that would purge a dependency of a retained service.
4. **W&B alone writes W&B status.** Watch instance and Application changes.
   Check the recorded UID, current desired inputs, `observedGeneration` and
   readiness before advancing. Handle deletion, replacement and connection
   changes even if readiness stays true. Coalesce ordinary changes into one
   parent status update per pass, skipping unchanged results. Keep durable
   cleanup checkpoints separate. Filter detail-only updates after the
   corresponding status summary ships.

### Deletion is an explicit handoff

During normal operation, track each instance in the same Argo CD Application
using the [non-self-referencing annotation](resource_retention.md#argo-cd).
Native children nest under the instance. Guard creation and migration so
every instance is recorded before W&B can disappear. The W&B finalizer
freezes the accepted plan and stops disposable clients. Send lifecycle
requests only to the recorded UID and wait for acknowledgments tied to the
request. A missing parent never authorizes purge.

- **Detach** stops W&B-driven updates. Finish outstanding writes, remove active
  W&B and Argo tracking and retain the instance, its last resolved inputs,
  ownership, credentials and claim records. Leave vendor controllers running.
  Freeze further instance-driven changes until explicit adoption. Verify that
  retained workloads can restart without W&B, including Bufstream Applications.
- **Purge** preflights identities and claims, then requests teardown in
  dependency order. Each instance removes verified roots, waits for workloads
  and verifies residual claims and companions. Only after acknowledgment does
  W&B delete the empty instance by UID. Deleting it first would let foreground
  GC race ordered cleanup again.

## v2 compatibility contract

**Spec compatibility is required.** Keep today's field names, types,
defaults, managed and external forms, instance keys, name overrides and
retention precedence. Keep `spec.kafka` as a singleton. Preserve literal and Secret
inputs and the v1 conversion path. Resolve sizing and dependencies into
operator-created instances without rewriting user spec or requiring users
to apply child manifests. No reference-based spec or new API version is
needed for this proposal.

**The proposed status change breaks readers of detailed fields.** This
example shows the parent summaries for one Application and one MySQL
instance. Other status fields are omitted for clarity.

```yaml
status:
  observedGeneration: 12
  ready: true
  wandb:
    applications:
      api: {ready: true}
  mysqlStatus:
    default:
      ready: true
      state: Healthy
      connectionSecretRef: {name: wandb-mysql-connection}
```

- Keep installation conditions, readiness, migration and init progress,
  networking, telemetry, generated Secret references and support tooling.
  Preserve the four keyed `*Status` maps and flat `kafkaStatus`, so the
  [kubectl columns](../../../api/v2/weightsandbiases_types.go#L31-L38) and
  Watchtower's `backend/api/crstatus/crstatus.go` retain their state paths.
- Stop mirroring workload details into `status.wandb.applications`. Read them
  from the Application. Keep provider conditions, generation and rotation
  details on each instance. Report blockers in the parent Ready condition.
- Replace per-field `connection` selectors with one reference to the generated
  Secret in the W&B namespace. Define required and optional keys per service.
  Consumers must handle absent optional keys, including TLS and ClickHouse
  topology. A missing required output blocks readiness. Keep customer-supplied
  Secret references in spec. Never copy credential values into status.
- Keep [`status.retention`](resource_retention.md#how-the-operator-recognizes-its-resources)
  separate from health summaries. Preserve verified UIDs, dependencies,
  retired instances and pending work across upgrades, status writes and
  retries. Loss of a health field never authorizes deletion.

## Rollout and decision gates

1. **Prepare readers first.** Add optional status fields to the CRD. Teach
   WSM (`pkg/appadmin/mysql.go`), including the version in Watchtower, to
   read the new Secret reference and fall back to old selectors on older
   clusters. Share key mappings across [pod configuration](../../../internal/controller/reconciler/pods.go#L233-L340),
   [custom CAs](../../../internal/controller/reconciler/custom_ca.go),
   [support bundles](../../../internal/observability/supportbundle/workload.go)
   and provider dependencies. Test published manifests that use dotted
   [ClickHouse status paths](../../../hack/testing-manifests/server-manifest/0.86.0/manifest.yaml#L409-L418).
   Resolve those inputs through the connection mapping so old manifests
   continue to work. Audit dashboards, scripts and Application detail readers.
2. **Switch writers before GA if approved.** Publish the changed paths and
   minimum reader versions. Batch ordinary status writes. Reduce Application
   entries first. Switch each provider to its summary as its instance
   controller takes over in the following step. Avoid permanent dual
   publication. If the status break is deferred, keep publishing the current
   fields and measure the cost.
3. **Pilot Redis with two keys.** Cover standalone, replication, Sentinel
   and external mode. Redis has no object store dependency. Stop the legacy
   writer before [transferring ownership](resource_retention.md#upgrades-and-recovery).
   Do not promise installation-wide detach until all legacy owner paths are
   gone. Require zero unrelated provider passes on retry, zero provider
   writes on Application-only changes and correct Secret rotation. Measure
   writes, conflicts and bytes across parent and children. Test shared stores,
   mixed policies and [retention scenarios](resource_retention.md#acceptance-criteria)
   before expanding.
4. **Prove direct upgrades from both betas.** The
   [upgrade matrix](resource_retention.md#beta-upgrade-matrix) must pass
   from beta.9 and beta.10 before enabling this design for existing installs.
   Test unchanged manifests and defaults, v1 round trips, new readers on old
   status and missing or stale summaries. Keep the legacy status available
   until each service's inventory and replacement outputs are verified.
   Helm rollback leaves the newer CRD installed. Keep old fields optional
   while a supported rollback target writes them. Once ownership transfer
   starts, recovery requires a migration-aware manager. Retire obsolete
   fields only after the rollback window closes and schema removal is
   explicitly approved.

