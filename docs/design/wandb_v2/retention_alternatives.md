# Can deletion protection simplify W&B retention?

**Design review · Operator v2**

For deletion alone, [independent service roots](resource_retention.md)
are sufficient. Provider storage controls can add a second safeguard.
A single namespaced `InfrastructureInstance` kind can also provide an
independent lifetime for every managed service.

Taking reconciliation and status into account, the [revised proposal](infra_reconciliation.md)
favors typed instance controllers, starting with Redis. The admission findings
below apply equally to one kind or five. Neither choice requires a webhook
to intercept garbage collection of an instance when W&B is deleted.

The distinction is who receives DELETE. Admission can reject a request for
one object. It has no effect on a separate request for a sibling or child.
Once Kubernetes accepts DELETE, a [finalizer](https://kubernetes.io/docs/concepts/overview/working-with-objects/finalizers/#how-finalizers-work)
can delay removal but cannot cancel the deletion.

## Provider controls

I checked the [pinned dependencies](../../../deploy/operator/Chart.yaml),
rendered webhook rules, CRD schemas and upstream controller sources. The
versions below are controller image versions. None of the shipped defaults
offers a switch that rejects deletion of the whole service CR.

| Provider | What the shipped version supports | Implication for W&B |
| --- | --- | --- |
| MOCO 0.36.0 | The [MySQLCluster validator](https://github.com/cybozu-go/moco/blob/v0.36.0/api/v1beta2/mysqlcluster_webhook.go#L51-L87) handles CREATE and UPDATE. DELETE validation is a no-op. [MOCO adds the cluster owner UID to PVC templates](https://github.com/cybozu-go/moco/blob/v0.36.0/controllers/mysqlcluster_controller.go#L1923-L1950). | Losing the cluster can also lose claims, even with StatefulSet retention. Keep the cluster and its separate my.cnf ConfigMap alive together. |
| Opstree Redis 0.22.2 | [Redis and RedisReplication finalizers](https://github.com/OT-CONTAINER-KIT/redis-operator/blob/v0.22.2/internal/k8sutils/finalizer.go#L21-L79) skip explicit PVC deletion with `spec.storage.keepAfterDelete: true`. A separate [StatefulSet setting](https://github.com/OT-CONTAINER-KIT/redis-operator/blob/v0.22.2/internal/k8sutils/statefulset.go#L285) comes from `spec.kubernetesConfig.persistentVolumeClaimRetentionPolicy`. | [Our builders](../../../internal/controller/infra/managed/redis/opstree/spec.go) now set both for the Redis pilot. The beta defaults let the provider issue its own PVC DELETE even when the StatefulSet retained claims. Neither setting preserves Redis, Replication or Sentinel CRs. |
| Altinity ClickHouse and Keeper 0.26.3 | The [storage management policy](../../../pkg/vendored/altinity-clickhouse/crds/clickhouse.altinity.com_clickhouseinstallations.yaml#L1855) supports `reclaimPolicy: Retain` for PVCs. | Check the generated storage settings for both installations. Preserving disks alone loses the service configuration and can leave ClickHouse without Keeper. |
| SeaweedFS 1.0.32 | The [API](https://github.com/seaweedfs/seaweedfs-operator/blob/1.0.32/api/v1/seaweed_types.go#L178-L188) exposes `enablePVReclaim` and `pvReclaimPolicy`. The [validator](https://github.com/seaweedfs/seaweedfs-operator/blob/1.0.32/api/v1/seaweed_webhook.go#L62-L64) handles CREATE and UPDATE and is [disabled in our chart](../../../deploy/operator/values.yaml#L151-L157). | Verify actual PV behavior before relying on those fields. Keep the Seaweed CR, filer metadata, S3 identity and volume data together. |
| Bufstream and etcd | W&B reconciles two [Application CRs](../../../internal/controller/infra/managed/kafka/bufstream/spec.go). | Both Applications, configuration, credentials, identity and etcd claims need the same lifetime. |

For Redis, test `keepAfterDelete: true` plus `whenDeleted: Retain` and
`whenScaled: Retain` under **both** W&B policies. That gives W&B control of
explicit PVC purge. Deploy this only with verified claim cleanup, or purge
could leave claims behind. For MOCO, check claim identity and sharing before
deleting the cluster since Kubernetes can start cascading immediately.

## Three ways to use admission

| Choice | Behavior on W&B deletion | Operational cost |
| --- | --- | --- |
| Guard existing vendor CRs | A policy can match DELETE on an existing CRD. No new W&B type is required. | Every independently owned Secret, ConfigMap and other dependency still needs protection or a different owner. Broad rules on shared kinds can interfere with unrelated workloads. |
| W&B owns a protected intermediate CR | Makes a native W&B → instance → service tree possible in the same namespace. The guard must reject GC until the W&B controller disconnects the instance. | Foreground deletion can stall. Removing the policy or its binding before detach exposes retained data. Orphan deletion still needs explicit purge. |
| Independent intermediate CR owns service resources | W&B records the instance UID. Kubernetes cascades only when that instance is explicitly deleted. Detach leaves the service tree intact. | Adds an API, RBAC, migration and recovery procedures. Argo CD shows the instance alongside W&B, with its owned children below it. |

### What I verified on Kind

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
exercise Kubernetes admission and GC. They do not establish vendor restart,
data durability or Argo CD rendering.

## Applying the findings to instance controllers

Share the retention protocol across kinds. Put each instance in the service
namespace. Keep cross-namespace resources and shared dependencies explicit
because namespaced Kubernetes ownership cannot span namespaces.

- **Provision** an independent instance with a reference to the installation
  UID, component and original key. Attach the provider CRs and generated
  dependencies to it. Preserve internal provider ownership. Leave the W&B CR
  out of the instance's owner references. Track the instance in Argo CD with
  the W&B tracking annotation.
- **Detach** by clearing active management and Argo tracking while retaining
  the instance UID and its children. Keep any direct-delete protection enabled.
  The instance holds the record needed for deliberate readoption.
- **Purge** by verifying ownership, dependencies and claims first. Stop clients,
  then have the instance controller remove verified service resources in
  order, including residual PVCs. Authorize a UID-checked DELETE of the empty
  instance last. A single foreground DELETE cannot order sibling cleanup.

For a local boolean check, prefer a narrowly scoped ValidatingAdmissionPolicy
on Kubernetes 1.30+ with a Deny binding and fail-closed evaluation. Restrict
who can change the protection field or authorize purge. Use a validating
webhook if approval needs live checks against other objects. Define recovery
for namespace termination, operator uninstall and unavailable webhooks before
enabling enforcement. A direct-delete guard on the instance is an additional
feature. The absence of the W&B owner reference makes detach safe even if
that guard is missing.
