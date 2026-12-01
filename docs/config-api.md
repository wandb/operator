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

`spec.size` (`dev`, `micro`, `small`, `medium`, `large`, `xlarge`, `xxlarge`)
selects the sizing profile for the managed stores and the W&B applications. A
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
- Persistent volumes are expanded in place where the StorageClass allows it;
  existing data is retained.

Decreasing `spec.size` is rejected by the validating webhook when any managed
store (MySQL, Redis, ClickHouse, object store, Kafka) is configured, because
Kubernetes cannot shrink a PersistentVolumeClaim. To move to a smaller profile,
switch the affected stores to external connections first, or recreate the
deployment.
