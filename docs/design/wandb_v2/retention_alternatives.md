# Can deletion protection simplify W&B retention?

**Design review · Operator v2**

The [five typed controllers](infra_reconciliation.md) use the protected
intermediate CR design. Same-namespace instances have a native W&B owner
reference so Argo CD can display the ownership tree. A namespace override
uses explicit UID registration and annotation tracking. The [two admission
guards](resource_retention.md#deletion-sequence) protect both arrangements.

Independent service roots would also prevent a W&B cascade. Choosing typed
controllers additionally isolates provider retries and moves detailed
status and cleanup records off the W&B CR. Native ownership makes instance
admission mandatory while the tree is attached. The guard also protects
detached instances from queued GC requests.

The distinction is who receives DELETE. Admission can reject a request for
one object. It has no effect on a separate request for a sibling or child.
Once Kubernetes accepts DELETE, a [finalizer](https://kubernetes.io/docs/concepts/overview/working-with-objects/finalizers/#how-finalizers-work)
can delay removal but cannot cancel the deletion.

## Provider controls

The original review checked the [chart dependencies](../../../deploy/operator/Chart.yaml),
rendered webhook rules, CRD schemas and upstream controller sources for the
image versions below. None of these defaults rejected deletion of the whole
service CR. Recheck those findings when upgrading providers.

| Provider | Controls at the reviewed version | Implication for W&B |
| --- | --- | --- |
| MOCO 0.36.0 | The [MySQLCluster validator](https://github.com/cybozu-go/moco/blob/v0.36.0/api/v1beta2/mysqlcluster_webhook.go#L51-L87) handles CREATE and UPDATE. DELETE validation is a no-op. [MOCO adds the cluster owner UID to PVC templates](https://github.com/cybozu-go/moco/blob/v0.36.0/controllers/mysqlcluster_controller.go#L1923-L1950). | Losing the cluster can also lose claims, even with StatefulSet retention. Keep the cluster and its separate my.cnf ConfigMap alive together. |
| Opstree Redis 0.22.2 | [Redis and RedisReplication finalizers](https://github.com/OT-CONTAINER-KIT/redis-operator/blob/v0.22.2/internal/k8sutils/finalizer.go#L21-L79) skip explicit PVC deletion with `spec.storage.keepAfterDelete: true`. A separate [StatefulSet setting](https://github.com/OT-CONTAINER-KIT/redis-operator/blob/v0.22.2/internal/k8sutils/statefulset.go#L285) comes from `spec.kubernetesConfig.persistentVolumeClaimRetentionPolicy`. | [Our builders](../../../internal/controller/infra/managed/redis/opstree/spec.go) set both for managed Redis. The beta defaults let the provider issue its own PVC DELETE even when the StatefulSet retained claims. Neither setting preserves Redis, Replication or Sentinel CRs. |
| Altinity ClickHouse and Keeper 0.26.3 | The [storage management policy](../../../pkg/vendored/altinity-clickhouse/crds/clickhouse.altinity.com_clickhouseinstallations.yaml#L1855) supports `reclaimPolicy: Retain` for PVCs. | Both ClickHouse and Keeper use `Retain`. Preserving disks alone loses the service configuration and can leave ClickHouse without Keeper. |
| SeaweedFS 1.0.32 | The [API](https://github.com/seaweedfs/seaweedfs-operator/blob/1.0.32/api/v1/seaweed_types.go#L178-L188) exposes `enablePVReclaim` and `pvReclaimPolicy`. The [validator](https://github.com/seaweedfs/seaweedfs-operator/blob/1.0.32/api/v1/seaweed_webhook.go#L62-L64) handles CREATE and UPDATE and is [disabled in our chart](../../../deploy/operator/values.yaml#L151-L157). | Verify actual PV behavior before relying on those fields. Keep the Seaweed CR, filer metadata, S3 identity and volume data together. |
| Bufstream and etcd | `BufstreamInstance` reconciles two [Application CRs](../../../internal/controller/infra/managed/kafka/bufstream/spec.go). | Both Applications, configuration, credentials, identity and etcd claims need the same lifetime. |

Redis uses `keepAfterDelete: true`, `whenDeleted: Retain` and
`whenScaled: Retain` under both W&B policies. [New managed Redis](infra_reconciliation.md#redis-topology)
uses Sentinel. Adopted standalone instances keep their existing topology
and storage. The controller verifies remaining claims before explicit
purge. MOCO can cascade to claims immediately, so MySQL checks claim
identity and sharing before deleting the cluster.

## Three ways to use admission

| Choice | Behavior on W&B deletion | Operational cost |
| --- | --- | --- |
| Guard existing vendor CRs | A policy can match DELETE on an existing CRD. No new W&B type is required. | Every independently owned Secret, ConfigMap and other dependency still needs protection or a different owner. Broad rules on shared kinds can interfere with unrelated workloads. |
| W&B owns a protected intermediate CR | Makes a native W&B → instance → service tree possible in the same namespace. The guard denies GC even after unlink. Only the operator can delete a verified, purged instance. | Foreground deletion can stall. Removing the policy or its binding before detach exposes retained data. Orphan deletion still needs explicit purge. |
| Independent intermediate CR owns service resources | W&B records the instance UID. Kubernetes cascades only when that instance is explicitly deleted. Detach leaves the service tree intact. | Adds an API, RBAC, migration and recovery procedures. Argo CD shows the instance alongside W&B, with its owned children below it. |

### Historical Kind experiment

On Kubernetes **1.32.2**, I used a ConfigMap as the parent with a simulated
W&B cleanup finalizer. It owned a synthetic `InfrastructureInstance` CR with
`blockOwnerDeletion: true` and a separate control ConfigMap. The instance
owned another ConfigMap. A [ValidatingAdmissionPolicy](https://kubernetes.io/docs/reference/access-authn-authz/validating-admission-policy/)
with a Deny binding rejected DELETE when `oldObject.spec.deletionProtection`
was true. An unprotected instance confirmed GC had discovered the new kind.

| Propagation | Observed with a protected, W&B-owned instance |
| --- | --- |
| Foreground | GC deleted the direct sibling. It retried the denied instance DELETE. With the instance in the GC cache, the parent's `foregroundDeletion` finalizer remained until I removed the instance's owner reference. |
| Background | After releasing the parent finalizer, the parent disappeared. GC retried the denied DELETE and the instance kept a dangling reference until patched. |
| Orphan | Kubernetes removed the owner reference. The direct sibling also survived. |

The protected instance and its child kept their UIDs without deletion
timestamps in all three cases. After unlinking, disabling protection and
explicitly deleting the instance removed its child. An initial run immediately
after CRD creation also showed why [foreground blocking depends on GC discovery](https://kubernetes.io/docs/concepts/architecture/garbage-collection/#foreground-cascading-deletion).
The parent lost its foreground finalizer while the protected CR still referenced it.

I repeated all three modes with an independent instance and a parent UID
label. The parent disappeared and the instance and child survived. A direct
DELETE of the child succeeded despite protection on the instance. These tests
exercise Kubernetes admission and GC with a synthetic policy. The actual
operator webhooks, vendor restarts, data durability and Argo CD rendering
require separate [release checks](resource_retention.md#acceptance-criteria).

## Applying the findings to instance controllers

A local boolean was sufficient for the Kind experiment. The operator needs
a live check against a different object before it can authorize deletion.
The [instance webhook](../../../internal/webhook/v2/instance_admission.go)
verifies the operator identity, matching UID and resource version, a
terminating parent and both purge confirmations. The [W&B webhook](../../../internal/webhook/v2/instance_retention.go)
checks registration, ownership transfer and dependency policies before
foreground GC can start. Both ship in [Helm](../../../deploy/operator/templates/webhooks.yaml).

- **Register.** Bind a pending instance after recording its UID and checking
  admission with a server-side dry run. Transfer existing provider resources
  only during `AdoptBeta`. Active controllers use the resolved child spec.
- **Detach.** Remove the parent owner reference or copied Argo tracking,
  acknowledge and stop reconciling. Keep the instance and its downstream
  credentials, service configuration and storage. Admission stays enabled.
- **Purge.** Verify identities and claims. Remove consumer roots before
  backing stores. Wait for workloads and clean remaining verified objects
  before authorizing DELETE of the empty instance.

An endpoint outage blocks admission. Removing the rule can expose an
attached instance to GC. Retained instances can block namespace termination.
[Rollout and recovery](resource_retention.md#upgrades-and-recovery) must
account for these constraints before release.
