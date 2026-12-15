# Safe detach and purge for W&B installations

**Proposal for review · Operator v2**

Based on [main at 9067529b](https://github.com/wandb/operator/tree/9067529b)
and [PR 441 at 857d1081](https://github.com/wandb/operator/tree/857d1081).

## Recommendation

Remove every Kubernetes ownership path from retention-controlled resources to
`WeightsAndBiases` **while the installation is running**, under both policies.
Use an independent instance CR as the root of each service. The
[reconciliation proposal](infra_reconciliation.md) explains the choice of
typed controllers and the status measurements behind it. W&B records instance
UIDs and installation-wide targets. Each instance records its own service
resources. Argo CD displays them in the same Application.

**Detach is safe before the finalizer runs.** The finalizer removes tracking
metadata and checks that the retained service is intact. **Purge is explicit.**
The finalizer coordinates instance controllers that delete verified resources
in dependency order, including claims Kubernetes would otherwise leave behind.

The key test is to pause W&B reconciliation and delete the CR with foreground
propagation. A detached database must still be able to restart with the same
configuration, credentials and data. Purge can wait for the operator to resume.

```mermaid
flowchart LR
    A[Argo CD Application] -. tracks .-> W[WeightsAndBiases]
    A -. displays .-> I[MySQLInstance]
    W -. records UID .-> I
    I -->|owns| M[MySQLCluster]
    I -->|owns| S[Connection Secret]
    I -. records UID .-> V[PersistentVolumeClaim]
    M -->|owns| T[StatefulSet]
    T -->|owns| P[Pod]
    P -. mounts .-> V
    W -->|owns| R[Disposable W&B application]
```

Solid arrows show Kubernetes ownership. Switching from purge to detach
requires no change to the ownership tree.

### Decisions for review

See [provider deletion controls and a protected intermediate CR](retention_alternatives.md)
for a comparison and results from a Kubernetes garbage collection experiment.

| Decision | Proposed choice | Cost |
| --- | --- | --- |
| Where to keep resource identities | Store each service's targets and claims in its instance status | More APIs to maintain. The record survives detach. |
| How to prevent premature DELETE | Reject W&B deletion during ownership migration or pending parent creates | A caller may have to retry. The admission webhook must be available. |
| How to display the installation | Show independent roots in the same Argo CD Application | They appear alongside the W&B CR. Only native descendants nest under each root. |
| How to reuse detached data | Require explicit transfer to a new installation UID | Reapplying a CR of the same name takes an extra recovery step. |

## Why change the current approach?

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

Keep the PR's migration checks and acceptance scenarios. Let provider
controllers and Kubernetes manage their own descendants. Keep the service's
inventory in the instance status through cleanup and after detach. This avoids
reconstructing every transient Pod and ReplicaSet in a second inventory.

## Which resources follow the policy?

Keep [the existing policy fields](../../../api/v2/weightsandbiases_types.go).
`spec.retentionPolicy.onDelete` defaults to `detach`. Each managed instance
inherits it unless the instance specifies an override. Reject unknown values.
Apply the same decision to every resource needed to restart that instance.

| Scope | Objects covered |
| --- | --- |
| MySQL | MOCO cluster, my.cnf ConfigMap, operator-created database password and connection Secrets, claims |
| Redis | Standalone or Sentinel and Replication roots, connection Secret, claims including scaled-down replicas |
| ClickHouse | Installation, Keeper, generated ServiceAccount, connection Secret and both sets of claims |
| Bufstream | Bufstream and etcd Applications, config, credential and connection Secrets, generated ServiceAccount and SCC RoleBinding, etcd claims |
| Object storage | Seaweed, S3 identity, connection Secret, filer and volume storage and any master claims. Include verified legacy MinIO resources during migration |
| Installation-wide | Operator-created [manifest Secrets](../../server-manifest-secrets.md), including empty and retired declarations, use the global policy. External-mode instances apply the same global policy to generated connection Secrets |

Keep the existing Seaweed → S3 Secret and Application → workload ownership
chains. Track an extra object directly only when its lifetime needs separate
handling. Customer-provided Secrets, accounts, databases, buckets and Gateways
stay outside purge. PV disposal follows the storage system's reclaim policy.

**Proposed scope for review.** The W&B server, migration and init Jobs,
Watchtower, support bundles and application ingress go away under either
policy. Keep their ordinary W&B ownership where ordering permits. Record the
direct cleanup targets needed for orphan deletion and to stop clients before
purge. Follow PR 441's [Gateway findings](https://github.com/wandb/operator/blob/857d1081/docs/retention-acceptance.md#gateway-follow-up-validation).
Remove infrastructure routes and health checks before background deletion of
a managed Gateway. With a customer Gateway, those resources follow the backend.

## How the operator recognizes its resources

Labels route events. The status entry identifies the exact object the
operator created or verified. Argo CD metadata controls display and protects
against a second deletion path.

For the `reporting` key, the operator would create a `MySQLInstance` with
the following metadata. UIDs are abbreviated throughout.

```yaml
metadata:
  labels:
    weightsandbiases.apps.wandb.com/name: team
    weightsandbiases.apps.wandb.com/namespace: ml
    weightsandbiases.apps.wandb.com/component: mysql
    weightsandbiases.apps.wandb.com/uid: w-13
  annotations:
    weightsandbiases.apps.wandb.com/instance-key: reporting
    argocd.argoproj.io/tracking-id: prod:apps.wandb.com/WeightsAndBiases:ml/team
    argocd.argoproj.io/sync-options: Prune=false,Delete=false
```

W&B records the exact logical key in a [service summary](infra_reconciliation.md#infrastructure-status).
The service field determines the kind. The reference binds the key to an
object even when the name is shortened. Keep the reference and policy after
a key is removed so cleanup can still verify the instance.

```yaml
status:
  mysqlStatus:
    reporting:
      ref: {namespace: ml, name: analytics, uid: i-21}
      onDelete: purge
      ready: true
      state: Healthy
      connectionSecretRef: {name: analytics-mysql-connection}
```

The instance records its own resource UIDs. Consumers of object storage
also pin the selected store's key and UID in their instance spec.

```yaml
status:
  adopted: true
  resources:
    MySQLCluster/analytics: m-29
    ConfigMap/analytics-mycnf: c-18
    PersistentVolumeClaim/mysql-data-moco-analytics-0: p-65
```

These examples are partial. Keep provider labels such as `moco` on the actual
provider roots. Record pending creates at the level responsible for each
write. Exclude Secret values and copies of specs from retention records.
Restrict changes to the status subresource. Allowlist resource kinds and
namespaces from provisioning. Enforce a size budget before provisioning and
test the largest supported installation. Never truncate records.

### Normal reconciliation

1. Persist the W&B cleanup finalizer before creating anything. Use one
   helper across both levels, including connection writers invoked from
   `ReadState`. Stamp association metadata on creation and apply Argo metadata
   to independent roots. Keep installation UIDs out of workload selectors.
2. Before a batch of creates, reserve the missing identities and a unique
   operation ID in the responsible controller's status. For parent writes,
   clear `RetentionReady` in the same version-checked update and reject W&B
   DELETE while pending. If deletion won the race, abandon the batch. Include
   the ID on creation and persist returned UIDs together. An instance can
   finish in-flight writes after W&B DELETE because its lifetime is independent.
   Require it to drain pending creates before acknowledging a freeze. Recover
   pending entries by live reads and matching creation IDs before loading the
   manifest. Clear failed reservations only after confirming absence and no
   requests in flight. An ambiguous result blocks adoption.
3. For existing objects, verify the recorded UID before updating. Never change
   a foreign resource to make it match. Keep retired names and removed instances
   with their last verified policy until CR deletion. Removing an entry from
   spec alone grants no permission to purge.
4. Map independent instances back to [W&B](../../../internal/controller/weightsandbiases_controller.go)
   by association and verify both UIDs. Move provider watches to instance
   controllers. Preserve native owner watches within each service and for
   disposable children. Register optional watches only for served APIs.
   Periodically reconcile to recover from missed events or stripped metadata.

**PVCs need special handling.** [StatefulSet claims default to retention](https://kubernetes.io/docs/concepts/workloads/controllers/statefulset/#persistentvolumeclaim-retention).
Use the verified provider root, its workload UID, actual claim templates,
selector and ordinal to find claims. Check for pre-existing claims before
provisioning. Record observed PVC UIDs while the workload exists, including
scaled-down claims. Use provider-specific evidence for claims created outside
StatefulSets. Preserve ambiguous claims and report the exact conflict. A name
prefix or copied label alone never authorizes deletion. Verify the whole
claim set **before deleting any service root**. MOCO can make the cluster
an owner of its PVCs. For Redis, account for both the provider finalizer and
StatefulSet retention. Set explicit retention where supported so the operator
can remove verified claims after workloads stop.

### Argo CD

Copy the W&B CR's **exact** `argocd.argoproj.io/tracking-id` and optional
`argocd.argoproj.io/installation-id` onto independent resources. The tracking
ID continues to identify the W&B CR. Omit Argo metadata when the parent is
untracked.
With [annotation or annotation+label tracking](https://argo-cd.readthedocs.io/en/stable/user-guide/resource_tracking/#non-self-referencing-annotations),
the roots appear at the Application's top level alongside W&B, without
affecting sync status. Real owner references provide nesting below each root.
Direct nesting under W&B would reintroduce the deletion path.

Merge [`Prune=false,Delete=false`](https://argo-cd.readthedocs.io/en/stable/user-guide/sync-options/#no-resource-deletion)
on tracked resources under both policies. This leaves purge ordering with the
operator even during Application deletion. Preserve unrelated options and
reject conflicting tracking IDs. Test vendor annotation propagation and
tracking changes. Label-only tracking cannot provide this behavior reliably.

## Deletion sequence

**Before accepting DELETE**, validate the effective policies and actual
dependencies. For example, `clickhouse[reporting]` may use
`objectStore[clickhouse]` or fall back to `objectStore[default]`. Retaining
ClickHouse while purging that store or its referenced credential Secret would
leave a broken database. Bufstream prefers `objectStore[bufstream]` and copies
its credentials. Check the dependency it actually uses. Reject conflicts on
create or update with both field paths. Recheck before deleting anything,
including dependencies of retired instances.

Once deletion starts, stop provisioning and freeze the accepted policies.
Run cleanup before loading telemetry configuration or the server manifest.
The existing `wandb.apps.wandb.com/cleanup` finalizer remains through retries.

W&B first requests a freeze from every recorded instance, including retired
ones. Bind each request to the W&B UID, instance UID and plan revision. Only
the authorized coordinator can change the request. Instance controllers stop
ordinary work, settle in-flight writes and acknowledge the request in their
own status. Verify all acknowledgments and actual dependencies before
authorizing any purge. Reissue the same request after a restart. Never infer
a destructive action from a missing parent or stale acknowledgment.

| Step | Detach | Purge |
| --- | --- | --- |
| Preflight | Verify retained roots and dependencies have no path to a deleting owner and no deletion timestamp. | Verify identities and capture claims before removing their workloads. |
| Stop clients | Remove disposable W&B clients and installation-only routes. Leave the service running. | Stop application clients and init Jobs before deleting the services they use. |
| Act per instance | Clear active association and operator-added Argo tracking. Preserve provenance and leave the instance frozen with its service running. | Delete consumer roots before backing stores. Wait for workloads to stop, then remove remaining configuration, credentials and claims. |
| Finish | Verify the same retained UIDs still exist without a deletion timestamp. | Verify targets are gone and repeat claim discovery for late arrivals. Persist the instance's completion acknowledgment on W&B before deleting the empty instance by UID. |

For each explicit deletion, read directly from the API server. Match the
recorded UID and instance, reject shared or foreign ownership and send
[DELETE preconditions](https://kubernetes.io/docs/reference/kubernetes-api/definitions/delete-options-v1-meta/)
for UID and resource version. Use foreground propagation for service roots
where supported. Verify completion independently of the delete response.
Keep verified workload and template identities in status through the last
claim pass. Record any newly proven late claim before acting on it. Never
substitute a new UID for a known claim at a reused name.
Handle each supporting resource even if the root is gone.

If `analytics` now has UID `m-30`, leave it alone even if its labels match
`m-29`. Report the conflict and hold the finalizer. Retry API failures and
terminating objects. A confirmed `NotFound` completes an individual purge
target. A missing instance without a recorded completion leaves its inventory
unverified and blocks cleanup. A missing required retained object is a failure.
Surface the affected kind, namespace, name and reason in a condition and Event.
Release the finalizer only after **all** instance and installation cleanup
checks pass.

## Upgrades and recovery

### Direct upgrades from beta.9 and beta.10

Support a **single in-place operator chart upgrade** from either
`2.0.0-beta.9` or `2.0.0-beta.10`. Keep the W&B CR, UID, user spec and
server version. The new manager discovers existing installations on startup
and migrates each independently. No customer reapply, intermediate release
or manual creation of instance CRs is required. The [implementation notes](infra_reconciliation.md#deletion-and-rollout-boundaries)
identify remaining rollout and manifest Secret work.

The two tags have identical W&B CRD schemas, installer hooks and webhook
templates. Neither chart renders a W&B CR or its namespace. Use one migration
algorithm driven by live objects. The [release differences](https://github.com/wandb/operator/compare/v2.0.0-beta.9...v2.0.0-beta.10)
matter when identifying Secrets and checking workload continuity.

| Source | What to look for |
| --- | --- |
| [beta.9](https://github.com/wandb/operator/blob/v2.0.0-beta.9/internal/controller/reconciler/reconcile_v2.go#L1304-L1384) | Generated Secrets can lack the manifest label. Use `status.generatedSecrets` for candidate names and verify the actual W&B owner UID. Existing customer Secrets can also appear in that map. |
| [beta.10](https://github.com/wandb/operator/blob/v2.0.0-beta.10/internal/controller/reconciler/manifest_secrets.go#L76-L150) | Include labeled empty and retired declarations. This writer could add both the label and owner to an existing ownerless Secret. Neither proves the operator created it. Also handle installations previously upgraded from beta.9. |

Preserve Secret contents. Check for customer references and corroborate
creation using the beta writer's creation-only labels and available history
alongside the exact owner UID. Leave supplied inputs out of purge. If the
evidence cannot distinguish a generated Secret from an adopted one, preserve
it and block purge pending classification. Apply this rule to pre-existing
MySQL passwords too.

### Protect the rollout before transferring ownership

1. **Guard DELETE first.** The [chart](../../../deploy/operator/templates/webhooks.yaml)
   registers a separate DELETE guard during the regular Helm upgrade. Add an earlier [pre-upgrade hook](https://helm.sh/docs/topics/charts_hooks/)
   that installs a persistent, fail-closed DELETE rule for W&B v1 and v2.
   Give it a dedicated endpoint. An old replica lacking the handler must
   fail closed. Keep this rule across hook cleanup, retries and rollback.
   Scope installer permissions separately from [CRD installer RBAC](../../../deploy/operator/templates/hooks/rbac.yaml).
   [Webhook registration takes time](https://kubernetes.io/docs/reference/access-authn-authz/extensible-admission-controllers/).
   Verify denial with server-side dry runs through both versions and recheck
   live deletion timestamps. A DELETE already accepted before enforcement
   cannot be undone. Route terminating CRs to recovery, never to adoption.
2. **Install additive schemas and roll the manager.** Use the existing
   [installer](../../../deploy/operator/templates/hooks/crd-installer-job.yaml)
   for new instance CRDs and optional status fields. Preserve existing fields
   through the reader transition. Wait for API discovery, RBAC, conversion
   and admission readiness. With hooks disabled, require equivalent ordering
   in the deployment pipeline. Refuse transfer if prerequisites are missing.
3. **Allow only one writer.** Preserve the [leader election Lease](../../../cmd/manager/main.go#L301-L303).
   Allow new Pods to serve admission before acquiring leadership. Wait for
   the new leader and termination of all beta manager Pods before recording
   or moving resources. Keep the old provider loops disabled in
   the new manager. Protect against an automatic rollback starting a beta
   writer after transfer. One option uses a new manager ServiceAccount and
   a persistent [admission rule](https://kubernetes.io/docs/reference/access-authn-authz/extensible-admission-controllers/#matching-requests-matchconditions)
   denying the old identity acquisition of that exact Lease. Verify the
   guard before transfer. This option assumes leader election is enabled.
   Vendor controllers and running workloads stay active throughout.

### Migrate each installation in place

Run this before ordinary provisioning, including [telemetry loading](../../../internal/controller/weightsandbiases_controller.go)
and manifest fetch. The proposed installation-wide migration would track
revision, installation UID, observed generation and phase separately from
the implemented per-service summaries. Keep the cleanup finalizer.
Missing migration state triggers discovery, even if the health summaries are
empty. Use live reads and version-checked writes throughout. Only provision
a fresh installation once discovery rules out existing resources.

| Phase | Durable checkpoint and restart behavior |
| --- | --- |
| Discover | Set `RetentionReady=False`. Find existing roots, companions, generated outputs, actual dependencies and claims using beta naming helpers, exact keys, namespaces and ownership evidence. Check removed keys and legacy W&B references outside the current spec. Separate disposable clients and supplied inputs. Do no creation or purge from a missing-root read. |
| Prepare | Reserve each instance identity before creation. Create it independently with provisioning suspended. Persist its UID on W&B and verified resource UIDs in instance status. Preserve current names, Secret data, provider defaults and PVC identities. Clear unverified beta health and republish outputs after adoption. |
| Transfer | Record the start of transfer before the first patch. Test UID, resource version and current ownership in a single metadata patch per object. Replace the W&B owner with the instance where legal. Preserve provider ownership and unrelated metadata. Move Argo tracking to independent roots. Record installation-wide and cross-namespace targets before unlinking them. Reread each object. |
| Verify | Confirm unchanged UIDs, dependency policies, claim coverage, credentials and the absence of any remaining path to W&B for retained resources. Store verified identities before activating any instance. A missing manifest may delay ordinary reconciliation but must not prevent inventory or cleanup of proven resources. |
| Activate | Enable each verified controller once, then resume normal reconciliation. Publish compact summaries only after reader and output checks. Set `RetentionReady=True` for the current generation, tracking metadata and migration revision after every instance and installation-wide target is safe. Server health remains a separate condition. |

On restart, compare the recorded UID with the live object. Resume an untouched
patch or accept its verified result if the previous response was lost. Stop
on a replacement UID, unexpected owner or deletion timestamp. On a spec or
tracking change, invalidate readiness and replan from the recorded identities.
Keep retired entries. Emit a condition and Event identifying the blocked
object. Never silently retry through [selector-based purge](../../../internal/controller/infra/managed/mysql/moco/read.go)
or [owner-based detach detection](https://github.com/wandb/operator/blob/v2.0.0-beta.10/internal/controller/common/detach.go).
[Ordinary merge updates](../../../internal/controller/common/resource.go) can
preserve omitted owner references.

**Completion and rollback.** Helm success reports chart deployment. Check
`RetentionReady` on each CR before treating migration as complete. DELETE
admission reads canonical v2 state by UID and resource version, verifies the
finalizer, current revision and direct references, and rejects stale or
incomplete state with a retry reason. Allow cleanup of an already terminating
CR to continue. Preserve the inventory through [v1 conversion](../../../api/v1/weightsandbiases_conversion.go)
and the [status transition](infra_reconciliation.md#v2-compatibility-contract).

Before transfer, a controlled abort can restore the beta writer after
confirming no ownership changes or active instance writers. Once any
transfer starts, resume with a migration-aware manager. Neither beta can
safely resume writing. Even an automatic Helm rollback must leave the guards
intact until a compatible release takes over.

### Recovery after detach

In the same metadata patch that clears active tracking, record the former
installation UID, original instance key and object's own UID. Recognize that state on retry. For readoption, propose
`weightsandbiases.apps.wandb.com/adopt-from-uid` on the replacement CR.
Verify the old installation is gone, each object still has the recorded UID
and the spec is compatible. Require the resource owner to approve the new UID
on the retained targets before transfer. Resume partial transfers without
regenerating credentials or replacing PVCs. This tightens today's automatic
adoption of ownerless manifest Secrets and needs product review.

Deleting the namespace, CRDs or individual backing resources, bypassing
admission and removing finalizers are outside this guarantee. An object
[already marked for deletion](https://kubernetes.io/docs/concepts/overview/working-with-objects/finalizers/#how-finalizers-work)
cannot be rescued by removing its owner reference. Report that case during
migration and require recovery from surviving data or backups.

## Acceptance criteria

Use unit tests and envtest for admission, conversion, optimistic conflicts,
interrupted creates, missing roots, same-name replacements, stale labels and
readoption. Adapt the [WESTest scenarios](https://github.com/wandb/westest/pull/67)
to assert observable outcomes independently of the operator's status records.
Run these checks on Kind with real garbage collection and provider controllers.

- Exercise foreground, background and orphan deletion through v1 and v2.
  Pause reconciliation during foreground detach, prove GC is active with a
  disposable owner and child, then restart retained Pods and read seeded data.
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
the proposed chart with the W&B server version fixed. Run each source with
detach, purge and mixed policies on separate seeded installations.

- Capture the W&B UID and spec, provider and companion UIDs, Secret content
  digests, PVC bindings, seeded data and Argo tree before the upgrade.
  Cover named instances, custom namespaces, external inputs, beta.9 unlabeled
  Secrets and beta.10 empty, retired and previously ownerless Secrets.
- Pause at each checkpoint, including immediately after a metadata patch.
  Attempt W&B deletion through both served versions. Restart the manager,
  change the policy mid-transfer, interrupt manifest access and attempt an
  automatic rollback. Verify no competing writers or premature DELETE.
  A conflict in one installation must leave other installations progressing.
- Check unchanged identities, credentials, data and policy after migration.
  Isolate any normal workload rollout, such as the [Bufstream peer settings
  change](https://github.com/wandb/operator/commit/badd11de) since beta.9,
  from the metadata transfer. Repeat the upgrade and require zero extra
  instances or ownership changes. Then verify actual detach and readoption
  or complete purge, including residual claims and unrelated resources.
