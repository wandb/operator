# Safe detach and purge for W&B installations

**Operator v2 implementation and remaining release requirements**

## Recommendation

The [five service controllers](infra_reconciliation.md) use a protected
Kubernetes ownership tree. W&B controls each same-namespace instance.
The instance controls its provider roots and generated dependencies.
Changing the policy leaves the tree intact. A namespace override uses
an explicit registration by UID because Kubernetes cannot connect owners
and dependents across namespaces.

**Detach** removes the link from W&B to the instance. The inactive instance
keeps its service, credentials, configuration and claim inventory. A replacement
installation can [reattach the retained instances](#recovery-after-detach).
**Purge** orders deletion by dependency and removes the empty instance last.
[Two admission guards](#deletion-sequence) keep Kubernetes garbage collection
(GC) from bypassing these decisions. The [admission comparison](retention_alternatives.md)
describes the tradeoffs and an earlier GC experiment.

```mermaid
flowchart LR
    W[WeightsAndBiases] -->|owns| I[MySQLInstance]
    I -->|owns| M[MySQLCluster]
    I -->|owns| S[Connection Secret]
    I -. records UID .-> V[PersistentVolumeClaim]
    M -->|owns| T[StatefulSet]
    T -->|owns| P[Pod]
    P -. mounts .-> V
    W -->|owns| R[Disposable W&B application]
```

Solid arrows show native ownership in one namespace. During foreground
deletion GC can delete the disposable application while reconciliation is
paused. Admission must still deny DELETE on the instance. The key release
test is to resume reconciliation and restart the retained database with the
same configuration, credentials and data.

## Why the beta design needed to change

- During [foreground deletion](https://kubernetes.io/docs/concepts/architecture/garbage-collection/#foreground-cascading-deletion),
  Kubernetes can start deleting dependents while the W&B cleanup finalizer is
  pending. A plain owner reference still participates. Setting
  `blockOwnerDeletion: false` only changes what blocks the parent's removal.
- [Beta selectors](https://github.com/wandb/operator/blob/v2.0.0-beta.10/internal/controller/common/retention.go) contain
  the installation name, namespace and component. With two MySQL instances,
  [purging one](https://github.com/wandb/operator/blob/v2.0.0-beta.10/internal/controller/infra/managed/mysql/moco/purge.go)
  can select both instances' claims and Secrets. Orphan deletion can also strip
  the very references that purge relies on.
- [PR 441](https://github.com/wandb/operator/pull/441) establishes useful
  migration, Argo CD and real-cluster tests. Its [discovery loop](https://github.com/wandb/operator/blob/857d1081/internal/controller/retention/discovery.go)
  lists many resource kinds and reconstructs vendor ownership, including
  short-lived Pods and ReplicaSets. Its [client wrapper](https://github.com/wandb/operator/blob/857d1081/internal/controller/retention/client.go)
  intercepts writes and maintains a separate ConfigMap inventory. Meanwhile
  [manifest Secrets](https://github.com/wandb/operator/blob/857d1081/internal/controller/reconciler/manifest_secrets.go)
  still acquire W&B references and rely on detach during deletion.

Provider controllers and Kubernetes still manage their own descendants.
Each service keeps its inventory in instance status through cleanup and
after detach. This avoids reconstructing every transient Pod and ReplicaSet
in a second inventory.

## Which resources follow the policy?

The existing [`spec.retentionPolicy.onDelete`](../../../api/v2/weightsandbiases_types.go)
defaults to `detach`. Each managed instance inherits this policy unless
the instance specifies an override. The same decision applies to its
service resources.

| Scope | Objects covered |
| --- | --- |
| MySQL | MOCO cluster, my.cnf ConfigMap, connection Secret, verified legacy password Secret if adopted, claims |
| Redis | Standalone or Sentinel and Replication roots, connection Secret, claims including scaled-down replicas |
| ClickHouse | Installation, Keeper, generated ServiceAccount, connection Secret and both sets of claims |
| Bufstream | Bufstream and etcd Applications, config, credential and connection Secrets, generated ServiceAccount and SCC RoleBinding, etcd claims |
| Object storage | Seaweed, its S3 configuration Secret, connection Secret and verified claims |
| External services | Generated connection Secrets and private input Secrets for literal values follow the global policy |
| Cross-namespace dependencies | An instance-owned local copy of a verified store connection stays with its consumer |

The Seaweed → S3 Secret and Application → workload ownership chains stay
intact. Supplied Secrets, accounts, databases, buckets and Gateways stay
outside purge. The storage system's reclaim policy determines PV disposal.
The W&B copy of a cross-namespace connection is disposable.

For ClickHouse servers and Bufstream, choose `serviceAccountName` and
`create` when you first configure the instance. Both settings are immutable,
including when you reattach the instance. They default to the managed
instance name and `true`. You can add, change or remove annotations on
operator-created accounts. With `create: false`, manage annotations on the
supplied account directly. When the support bundle is enabled, its
ServiceAccount name is reserved in the W&B namespace.

Choose storage when you first configure managed ClickHouse or Bufstream.
Each uses its dedicated entry in `spec.objectStore` if present and falls
back to `default` otherwise.

| Consumer | Dedicated key | Data that depends on the original location |
| --- | --- | --- |
| Managed ClickHouse | `clickhouse` | Local disk metadata points to table data under each instance's `managedClickhouse.objectStorage.prefix` (default `clickhouse/`). |
| Bufstream | `bufstream` | The broker's etcd metadata points to objects under the configured bucket path and cluster name. |

The operator rejects switching stores, redirecting the selected store or
changing a ClickHouse prefix. Reattaching retained instances requires the
same locations. You can still resize a managed store and rotate credentials.
External ClickHouse connections have no operator-managed disk.

For AWS S3, set `externalObjectStore.region` when configuring a store for
managed ClickHouse or Bufstream. You can supply a literal or a Secret
reference. Create any Secrets referenced by `provider`, `endpoint` or
`region` in the W&B namespace before applying the CR. Admission resolves
those values and requires a nonempty region for native AWS S3. The region
is immutable from creation, even before the first disk or broker is
provisioned. S3-compatible stores with a custom `endpoint` do not require a
region. For v1 upgrades, see [resuming a migration with a missing region](../../migrating-v1-to-v2.md#resume-a-migration-paused-for-a-missing-aws-region).

Bufstream in beta.9 and beta.10 used `us-east-1` when the AWS region was
omitted, a Secret value was empty or an optional key was absent. Adoption
preserves that default only when the original broker ConfigMap confirms the
destination. Specify `us-east-1` explicitly when reattaching those brokers.
The operator checks the resolved destination against the recorded ConfigMap
before transferring ownership, even when the Secret references are unchanged.

For Azure, keep the storage account name or its Secret reference stable.
See [Rotating Azure credentials for Bufstream](../../infra-connection-settings.md#rotating-azure-credentials-for-bufstream).

If a referenced Secret redirects storage, the controller keeps the existing
disk or broker configuration and reports an error until you restore the
original location. It checks the ClickHouseInstallation or broker ConfigMap
and stops reconciliation if the recorded resource is missing.

**Remaining scope.** Installation-wide [manifest Secrets](../../server-manifest-secrets.md)
still depend on the W&B finalizer. Foreground deletion can race their
detach. Verify how disposable application clients, init Jobs and routes
stop before purge, including orphan deletion. Cover both managed and
customer Gateways using [PR 441's Gateway findings](https://github.com/wandb/operator/blob/857d1081/docs/retention-acceptance.md#gateway-follow-up-validation).

## How the operator recognizes its resources

W&B binds an exact logical key to an instance name, namespace and UID
in a [service summary](infra_reconciliation.md#infrastructure-status).
The field identifies the kind. These partial examples use abbreviated UIDs.

```yaml
status:
  mysqlStatus:
    reporting:
      ref: {namespace: ml, name: analytics, uid: i-21}
      onDelete: purge
      ready: true
      state: Healthy
      connectionSecretRef: {name: analytics-connection}
```

The matching instance records both sides of the binding and the resource
UIDs it has verified. Labels help find candidates. They cannot authorize
adoption or deletion by themselves.

```yaml
kind: MySQLInstance
metadata:
  name: analytics
  namespace: ml
  uid: i-21
  ownerReferences:
    - apiVersion: apps.wandb.com/v2
      kind: WeightsAndBiases
      name: team
      uid: w-13
      controller: true
      blockOwnerDeletion: true
spec:
  installation: team
  installationNamespace: ml
  installationUID: w-13
  key: reporting
  boundUID: i-21
  phase: Active
  configured: true
status:
  resources:
    MySQLCluster/analytics: m-29
    ConfigMap/analytics-mycnf: c-18
    PersistentVolumeClaim/mysql-data-moco-analytics-0: p-65
```

### Normal reconciliation

1. [W&B registers each instance](../../../internal/controller/reconciler/instance_registration.go)
   after persisting its cleanup finalizer. The parent reserves `ref.creationID`
   before creating a pending instance with an empty phase and no owner.
   It records the returned UID before granting the instance authority to
   act. A retry can match a create whose response was lost.
2. A server-side dry-run DELETE must return the expected denial from the
   instance guard. W&B then binds that UID and adds a controller reference
   in the same namespace. An existing beta installation can require
   [one-time adoption](#migrate-each-installation-in-place). A fresh instance
   enters `Active` directly and waits for `spec.configured` before provisioning.
3. Each active instance reconciles its typed inputs and checks its local
   binding. Its controller watches provider resources and [input Secrets
   and dependencies](infra_reconciliation.md#credentials-and-dependencies).
   No active instance has to load W&B, the server manifest or the beta
   inventory to decide what to provision.
4. Removing a key sets `Retired`, suspends provisioning and clears its
   connection reference and readiness on W&B. The registration and last
   effective policy remain available for deletion.

**PVCs need special handling.** [StatefulSet claims default to retention](https://kubernetes.io/docs/concepts/workloads/controllers/statefulset/#persistentvolumeclaim-retention).
The [shared inventory](../../../internal/controller/reconciler/instance_inventory.go)
and [Redis storage checks](../../../internal/controller/reconciler/redis_storage.go)
use provider ownership, workload identities, templates, claim names, labels
and recorded UIDs. Active observation uses indexed cache lookups. Purge
verifies claims while their workloads still exist. A reused name with a
different UID blocks destructive work. MOCO can own its claims directly.
Redis explicitly retains claims at both the provider and StatefulSet levels.
[Redis topology](infra_reconciliation.md#redis-topology) stays fixed during
adoption, including standalone instances. New managed instances use Sentinel.

### Argo CD

Same-namespace controller references provide a native path from W&B to
the instance and its children. For a namespace override, [the operator](../../../internal/controller/reconciler/instance_tracking.go)
copies W&B's `argocd.argoproj.io/tracking-id` and optional
`argocd.argoproj.io/installation-id` when W&B is tracked. The ID still
identifies W&B. With [annotation or annotation+label tracking](https://argo-cd.readthedocs.io/en/stable/user-guide/resource_tracking/#non-self-referencing-annotations),
the instance can appear at the Application's top level. This fallback
depends on annotation tracking.

For these tracked instances the operator adds
[`Prune=false,Delete=false`](https://argo-cd.readthedocs.io/en/stable/user-guide/sync-options/#no-resource-deletion).
Detach removes the copied tracking and those options while preserving
other sync options. Verify tree rendering, Git prune and Application
deletion with a real Argo CD installation before release.

## Deletion sequence

The [Helm chart](../../../deploy/operator/templates/webhooks.yaml) and
[Kustomize configuration](../../../config/webhook/kustomization.yaml) register two
fail-closed validating webhooks.

| Guard | Decision |
| --- | --- |
| [`/validate-instance-retention`](../../../internal/webhook/v2/instance_retention.go) | On W&B DELETE through v2, read live state and match UID and resource version. Verify registration, the cleanup finalizer, completed transfers, policies and actual store bindings, including retired keys. Reject provider roots still directly owned by W&B. |
| [`/validate-instance`](../../../internal/webhook/v2/instance_admission.go) | Restrict writes on all five instance kinds and their status to the operator. Allow only the exact metadata changes needed to complete orphaning or foreground cleanup. Reject user and GC DELETE, including retries queued before detach. Verify operator purge requests against the live parent. |

The [W&B finalizer](../../../internal/controller/reconciler/instances.go)
`wandb.apps.wandb.com/cleanup` records `release` in each summary before
setting the instance phase to `Detach` or `Purge`. Current keys use the effective policy in the deleting
spec. Retired keys use their last recorded policy. The [instance release
helpers](../../../internal/controller/reconciler/instance_reconcile.go)
verify the terminating installation UID, finalizer, child identity and
matching request. A missing parent never authorizes release.

### Detach

The instance removes the W&B owner reference or cross-namespace Argo
tracking with an optimistic metadata patch. Orphan propagation or an
interrupted detach can leave the reference already absent. The controller
sets `status.released: detach` and `status.ready: false`. W&B checks the
acknowledgment and absence of owner references before finishing cleanup.

Detach leaves provider resources, credentials and claims untouched. A
released instance is inactive. It performs no health checks, drift repair
or credential rotation. Vendor controllers can continue managing their
own descendants. The instance retains its original binding and inventory.

### Purge

1. W&B follows the object store key, namespace, name and UID recorded by
   ClickHouse and Bufstream. Admission rejects retaining a consumer while
   purging its store. W&B withholds a store's purge request until its
   consumers have confirmed cleanup. Retired instances keep their original
   storage dependency until cleanup.
2. The service controller verifies live ownership and checkpoints newly
   discovered UIDs before deleting anything. Explicit deletes use
   [UID and resource version preconditions](https://kubernetes.io/docs/reference/kubernetes-api/definitions/delete-options-v1-meta/).
   A conflicting owner or replacement UID blocks cleanup.
3. Remove service roots in order. Remove the Bufstream broker before etcd,
   Redis Sentinel before replication, and ClickHouse before Keeper.
   Wait for Altinity to acknowledge a stopped Keeper with zero replicas.
   Wait for workloads to disappear, then remove verified remaining
   configuration, credentials and claims.
4. The instance sets `status.released: purge`. W&B persists `purged: true`
   before deleting the empty instance. The instance webhook requires
   both confirmations, phase `Purge`, matching UID and resource version
   preconditions and the terminating W&B registration. Only a completed
   purge makes a missing instance acceptable on retry.

The W&B cleanup finalizer remains until every release is complete and
the other installation cleanup actions have finished.

## Upgrades and recovery

### Direct upgrades from beta.9 and beta.10

Support a **single in-place operator chart upgrade** from either
`2.0.0-beta.9` or `2.0.0-beta.10`. Keep the W&B CR, UID, user spec and
server version. The new manager discovers existing installations on startup
and migrates each independently. No customer reapply, intermediate release
or manual creation of instance CRs is required. The [implementation notes](infra_reconciliation.md#deletion-and-rollout-boundaries)
identify remaining rollout and manifest Secret work.

The CRD installer runs while the beta controller can still reconcile. During
this window the API server must keep each service's legacy `connection`
object. Otherwise a ready store can appear to have no bucket or endpoint,
and the beta controller can overwrite the live Bufstream configuration.
Registration replaces the beta status with a new summary. The instance
controller then publishes `connectionSecretRef` when the service is ready.

The two tags have identical W&B CRD schemas, installer hooks and webhook
templates. Neither chart renders a W&B CR or its namespace. Use one migration
algorithm driven by live objects. The [release differences](https://github.com/wandb/operator/compare/v2.0.0-beta.9...v2.0.0-beta.10)
matter when identifying Secrets and checking workload continuity. The
following manifest Secret classification remains release work.

| Source | What to look for |
| --- | --- |
| [beta.9](https://github.com/wandb/operator/blob/v2.0.0-beta.9/internal/controller/reconciler/reconcile_v2.go#L1304-L1384) | Generated Secrets can lack the manifest label. Use `status.generatedSecrets` for candidate names and verify the actual W&B owner UID. Existing customer Secrets can also appear in that map. |
| [beta.10](https://github.com/wandb/operator/blob/v2.0.0-beta.10/internal/controller/reconciler/manifest_secrets.go#L76-L150) | Include labeled empty and retired declarations. This writer could add both the label and owner to an existing ownerless Secret. Neither proves the operator created it. Also handle installations previously upgraded from beta.9. |

Preserve Secret contents. Check for customer references and corroborate
creation using the beta writer's creation-only labels and available history
alongside the exact owner UID. Leave supplied inputs out of purge. If the
evidence cannot distinguish a generated Secret from an adopted one, preserve
it and block purge pending classification.

### Protect the rollout before transferring ownership

The regular Helm upgrade installs both guards. Per-instance dry runs check
enforcement during binding. Neither covers the entire chart upgrade or
prevents a rollback from restarting the old writer. The following deployment
safeguards remain **release requirements**.

1. **Guard DELETE first.** Add a persistent fail-closed barrier before
   the regular upgrade, for example through a [pre-upgrade hook](https://helm.sh/docs/topics/charts_hooks/).
   Keep the guard across hook cleanup, retries and rollback. Check the v2 endpoint
   with server-side dry runs because [registration takes time](https://kubernetes.io/docs/reference/access-authn-authz/extensible-admission-controllers/).
   Route installations already terminating to recovery. Admission cannot
   undo an accepted deletion.
2. **Install schemas and roll the manager.** Use the existing [installer](../../../deploy/operator/templates/hooks/crd-installer-job.yaml).
   Verify API discovery, RBAC, conversion, admission and the
   [pre-GA status reader transition](infra_reconciliation.md#release-prerequisites).
   Keep the W&B spec compatible through [v1 conversion](../../../api/v1/weightsandbiases_conversion.go).
   With hooks disabled, enforce equivalent ordering in the deployment pipeline.
3. **Keep one writer.** Preserve the [leader election Lease](../../../cmd/manager/main.go).
   Ensure no beta manager can resume writing after transfer begins, including
   during automatic rollback. Verify that a new leader serves admission
   before transferring ownership. Keep vendor controllers running.

### Migrate each installation in place

1. Register the instance and verify instance admission as for a fresh
   installation. Probe the expected resource names at binding time. If
   W&B still owns beta resources, a W&B dry-run DELETE must also return
   the expected denial before entering `AdoptBeta`.
2. In `AdoptBeta`, verify the live non-terminating W&B registration. Check
   resource ownership and claims. Transfer direct W&B references to the
   instance in place and preserve provider-owned descendants. An ownerless
   `<cluster>-db-password` Secret from the betas additionally requires the
   verified cluster, matching installation labels and both `password` and
   `rootPassword` keys. Detach preserves that Secret. Purge requires its
   recorded UID and instance ownership. MOCO manages its own user Secret.
3. Persist verified UIDs and `status.adopted: true`. W&B can then set
   `Active`, or `Retired` for a removed registered key. Registration and
   transfer can progress while the manifest is unavailable. Provisioning
   waits for configured inputs.
4. On retry, accept an already transferred resource only after verifying
   its identity. Stop on unexpected ownership or replacement. If a removed
   beta key left a provider root directly owned by W&B, restore that key
   to complete adoption before deleting W&B.

**Completion and rollback.** Verify the registered instance UIDs, ownership,
adoption acknowledgments and data after Helm succeeds. Helm rollback leaves
the new CRDs installed. Before transfer, a controlled abort requires proof
that no ownership changes or active instance writers remain. After transfer
starts, recover with a migration-aware manager and keep both guards in place.

### Recovery after detach

Use foreground or background deletion when you plan to recover W&B.
Both passed application data readback. See the [known issue with orphan
deletion](#known-issue-with-orphan-deletion) before choosing a propagation policy.

Recreate the `WeightsAndBiases` CR with the **same name and namespace** and
the **previous W&B UID** in the `weightsandbiases.apps.wandb.com/adopt-from-uid`
annotation. Kubernetes assigns the replacement a new UID. Reusing the name
alone leaves the retained instances detached.

1. Start with the original installation manifest. Keep the service keys,
   managed or external modes, resource names, namespaces and object store
   dependencies. Keep the original sizing for recovery. Restore any
   customer-supplied Secrets the installation needs.
2. Check that the old W&B CR is gone and the instances have finished detaching.
   For example, inspect a retained MySQL instance with the command below.
   The output should show the old W&B UID, `Detach` and `detach`. Verify the
   same source UID on the other retained instances.

   ```sh
   kubectl -n wandb get mysqlinstance wandb-mysql \
     -o jsonpath='{.spec.installationUID}{" "}{.spec.phase}{" "}{.status.released}{"\n"}'
   ```

3. Add the annotation to the original manifest and apply it. The following
   example shows just the metadata. Replace the example UID with the value
   from step 2. Omit server-managed metadata and status.

   ```yaml
   metadata:
     name: wandb
     namespace: wandb
     annotations:
       weightsandbiases.apps.wandb.com/adopt-from-uid: "<previous-wandb-uid>"
   ```

4. Wait for the instance summaries on W&B to report ready. Verify that
   each `ref.uid` matches the original instance UID and that the application
   can read existing data. You can then remove the annotation. Use the
   replacement's UID for a future recovery.

The initial request must resolve every requested instance to a detached
instance from that installation. Leave out optional services that were
purged or that you want to provision later. Add them after recovery. Moving
an installation or renaming its instances requires a separate migration.

[Admission](../../../internal/webhook/v2/instance_retention.go) checks the
live objects before accepting the request. The [registration
path](../../../internal/controller/reconciler/instance_reattachment.go) repeats
the checks, records all instance UIDs in W&B status as `Reattaching`, and
restores the bindings in dependency order. During this step, admission
blocks parent deletion and changes to the request or infrastructure settings.
The operator confirms DELETE protection before restoring each same-namespace
owner reference. Cross-namespace instances regain their explicit binding
and Argo CD tracking. The provider resources retain their existing owners.

If interrupted, reconciliation resumes from the recorded UIDs. It clears
the release acknowledgment only after persisting the new owner and
installation UID. The typed controller waits for resolved configuration
before reconciling. The original resource inventory and Redis topology
survive, including standalone Redis adopted during a beta upgrade.

This procedure covers infrastructure instances. Installation-wide manifest
Secrets have the [separate retention limitations](#which-resources-follow-the-policy)
described above. Permanent decommissioning of detached instances still needs
a supported procedure. A retained instance can block namespace teardown.

Endpoint failures block admission. Removing the webhook configuration
exposes attached instances to GC. Keep the guards in place while attached
or retained instances exist. Namespace or CRD deletion, direct deletion
of backing resources and bypassing admission or finalizers are outside
the W&B deletion guarantee. An object [already marked for deletion](https://kubernetes.io/docs/concepts/overview/working-with-objects/finalizers/#how-finalizers-work)
cannot be rescued by removing its owner reference.

#### Known issue with orphan deletion

Deleting W&B with `--cascade=orphan` and `onDelete: detach` can block
same-name recovery. Kubernetes can remove ownership from application
resources before the operator runs its cleanup. The original Ingress
and support-bundle ServiceAccount can then remain with no owner. The new
installation refuses to take over either object by name.

The [Westest](https://github.com/wandb/westest/pull/67) scenario
`local-kind-retention-detach-orphan` reproduces this through the v2
endpoint. After all 18 retained pods restarted, all five instances
reattached with the original 11 volume bindings. The replacement application
could not become ready, so the data readback never ran.

#### Foreground deletion after a v1 upgrade

For a W&B UID originally stored as v1, the Kubernetes garbage collector
can still look up the disabled v1 endpoint during foreground deletion.
The [migration guide](../../migrating-v1-to-v2.md#known-migration-caveats)
describes the symptoms and diagnostics. This limitation applies to
converted UIDs. W&B objects created through v2 use v2 from the start.

## Acceptance criteria

Use unit tests and envtest for admission, conversion, optimistic conflicts,
interrupted creates, missing roots, same-name replacements, stale labels and
retained instance protection. Adapt the [WESTest scenarios](https://github.com/wandb/westest/pull/67)
to assert observable outcomes independently of the operator's status records.
Run these checks on Kind with real garbage collection and provider controllers.

- Exercise foreground, background and orphan deletion through v2. Verify
  that the v1 endpoint is absent after [upgrading stored v1 objects](../../migrating-v1-to-v2.md).
  Pause reconciliation while admission is serving during foreground detach,
  prove GC is active with a disposable owner and child, then resume and
  restart retained Pods to read seeded data.
- Purge one of two same-component instances. Retain the sibling, unrelated
  claims and supplied inputs. Change policy immediately before DELETE, interrupt
  purge and create a late claim. Check for leaks after the CR disappears.
- Run the [beta upgrade matrix](#beta-upgrade-matrix) with legacy and
  compact status. Interrupt a status update during purge and verify pending
  work survives.
- Measure status size and admission latency at maximum supported scale.
  Confirm that routine reconciles do not rewrite unchanged status or list
  every Pod, ReplicaSet and Secret in the namespace for retention.
- Exercise Argo CD Git prune and Application cascade separately in both
  annotation modes. Inspect the resource tree and sync status before deletion,
  then verify detach and purge outcomes, including both Gateway modes.

### Beta upgrade matrix

Extend WESTest `local-kind-operator-upgrade`. Pin `fromOperatorVersion`
explicitly to **2.0.0-beta.9** and **2.0.0-beta.10** in separate runs. Start
each with its published chart and image, then upgrade the same release to
the new chart with the W&B server version fixed. Run each source with
detach, purge and mixed policies on separate seeded installations.

- Capture the W&B UID and spec, provider and companion UIDs, Secret content
  digests, PVC bindings, seeded data and Argo tree before the upgrade.
  Cover named instances, custom namespaces, external inputs, beta.9 unlabeled
  Secrets and beta.10 empty, retired and previously ownerless Secrets.
- Pause at each checkpoint, including immediately after a metadata patch.
  Attempt W&B deletion through v2 and verify the retired v1 endpoint
  returns 404 after the CRD upgrade. Restart the manager,
  change the policy mid-transfer, interrupt manifest access and attempt an
  automatic rollback. Verify no competing writers or premature DELETE.
  A conflict in one installation must leave other installations progressing.
- Check unchanged identities, credentials, data and policy after migration.
  Isolate any normal workload rollout, such as the [Bufstream peer settings
  change](https://github.com/wandb/operator/commit/badd11de) since beta.9,
  from the metadata transfer. Repeat the upgrade and require zero extra
  instances or ownership changes. Check native nesting for all five kinds,
  cross-namespace tracking and projection ownership. Verify inactive retained
  instances and restartability for detach, or complete purge with no leaked
  claims and no changes to unrelated resources.
