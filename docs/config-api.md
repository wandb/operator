# Config API

## Creating First Config map

The operator is designed to handle multiple W&B deployments simultaneously,
which could cause confusion when configuring deployments via the UI. To address
this issue, the UI categorizes deployments by their spec.name.

Consequently, all API calls should include the spec name within the URL to
identify the corresponding configmap to create or update. Note that the state
configmaps follow the naming convention <spec.name>-config-<version>.

By providing the spec name, the operator can either create the initial configmap
or generate a new one and invoke the reconciliation function.

To enhance user experience, you can add a label named wandb.ai/console/default.
When set to true, the console will automatically use the specified spec,
eliminating the need for users to include the spec name in API calls. This makes
the API more user-friendly for developers working with multiple W&B deployments.

## Resizing a deployment

`spec.size` (`dev`, `micro`, `small`, `medium`, `large`, `xlarge`, `2xlarge`;
`xxlarge` is accepted as a legacy spelling of `2xlarge`) selects the sizing profile for the managed stores and the W&B applications. A
running deployment can be moved to a larger profile in place by editing the
field:

```bash
kubectl patch weightsandbiases wandb --type merge -p '{"spec":{"size":"medium"}}'
```

What happens next:

- The operator rewrites the vendor CRs (MySQLCluster, RedisReplication /
  RedisSentinel, ClickHouseInstallation / ClickHouseKeeperInstallation,
  Seaweed, Bufstream) with the new resources, replica counts and volume sizes.
  Each store's status moves to `Pending` and stays there until the vendor
  operator has observed the new spec **and** every backing StatefulSet has
  finished rolling (all replicas on the new revision and Ready).
- A store is only trusted once its status describes the spec that was just
  written. ClickHouse and Keeper are stamped with a `spec.taskID` derived from
  their spec, and stay `Pending` until clickhouse-operator reports that task
  `Completed`. Kafka stays `Pending` until the etcd and Bufstream Applications
  report `status.observedGeneration` for their current generation, and an
  Application is only `ready` once its workload runs the current spec at the
  requested replica count.
- Applications are only reconciled once all stores are back to `Ready`, so app
  pods are not restarted against databases that are still mid-roll.
- `status.ready` is `false` and the `Ready` condition reports `Reconciling` or
  `DependenciesNotReady` for the whole window. `status.observedGeneration` only
  catches up to `metadata.generation` after the applications have been rendered
  against the resized stores, so `kubectl wait --for=condition=Ready` is a
  reliable signal that the resize is complete.
- Redis Sentinel is re-pointed automatically. The operator stamps a fingerprint
  of the replication pods (name, UID, IP) onto the RedisSentinel CR, which
  makes the redis-operator re-run `SENTINEL MONITOR` against the new master IP
  without restarting the sentinel pods. A failover between pods that are not
  replaced leaves the fingerprint alone; Sentinel handles that on its own.
  Redis stays `Pending` (`RedisReportedReady` reason `SentinelMasterUnverified`)
  until every sentinel answers `SENTINEL GET-MASTER-ADDR-BY-NAME` with a ready
  replication pod, so the operator must be able to reach the sentinel pods on
  port 26379.
- Persistent volumes are expanded in place where the StorageClass allows it;
  existing data is retained. For the object store and Redis the operator checks
  the live PersistentVolumeClaims: the store stays `Pending` until every data
  volume both requests and has been provisioned the new size. SeaweedFS does
  not resize its own claims, so the operator grows them.
- If a StorageClass does not allow expansion, the volumes keep their current
  size and the store is **not** held back. The `SeaweedVolumeCapacity` /
  `RedisVolumeCapacity` condition reports `VolumeExpansionUnsupported` with the
  affected claims, and a matching Warning event is recorded on the
  WeightsAndBiases resource.

Decreasing `spec.size` is rejected by the validating webhook when any managed
store (MySQL, Redis, ClickHouse, object store, Kafka) is configured, because
Kubernetes cannot shrink a PersistentVolumeClaim. `2xlarge` and `xxlarge` rank
the same, so moving off either spelling to a smaller profile is rejected too. To move to a smaller profile,
switch the affected stores to external connections first, or recreate the
deployment.
