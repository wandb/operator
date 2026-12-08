# AGENTS.md

Scope: `internal/observability/supportbundle`. The repo-root `AGENTS.md` covers the
repo-wide build, lint, commit, and style rules. This file only adds what is
specific to this package. There is no separate design doc in `docs/`, so this
file is the design reference.

## Commands

```bash
# from the repo root
go test ./internal/observability/supportbundle/...
go test ./internal/observability/supportbundle/ -run TestOperatorHoldsEverythingItGrants -v

# the reconciler side (apply, delete, ownership, Watchtower gating)
go test ./internal/controller/reconciler/ -run 'SupportBundle|Watchtower'
```

- Both test sets use plain `testing` with the controller-runtime fake client, not
  Ginkgo or envtest.
- `TestOperatorHoldsEverythingItGrants` reads `config/rbac/role.yaml` and
  `deploy/operator/templates/*.yaml` through relative paths, so run it from the
  package or with `./...`.

## What a support bundle is

A `.tgz` of diagnostics for one W&B install, uploaded to the install's own
bucket. It contains:

- cluster info and Kubernetes objects
- pod logs from the last 24h, capped at 50 MB
- a DNS check
- if the telemetry stack is up, the last 24h of VictoriaMetrics/Logs/Traces

A secret-masking pass runs over everything before upload. The
collector is **Lumen** (`us-docker.pkg.dev/wandb-production/public/wandb/lumen`),
an external binary. This repo only configures and launches it.

## Code layout

| Place | Role |
|-------|------|
| This package | **Pure builders.** It takes the CR (and `telemetry.TelemetryRuntimeConfig`) and returns the desired objects. It makes no client calls. |
| `internal/controller/reconciler/support_bundle.go` | Applies and deletes those objects, checks ownership, and writes `Status.SupportBundle`. |
| `internal/controller/reconciler/watchtower.go` | Grants Watchtower the right to launch collections, but only after this package's Job policy is in place. |
| `pkg/observability/supportbundle/image.go` | Lumen image repo and `DefaultSupportBundleVersion`. Users can override the version with `spec.supportBundle.version`. |
| `internal/controller/weightsandbiases_controller.go` | `mapSupportBundleJobToWandb` maps Job events back to the CR by label, so status updates when a run starts or ends. |

| File here | Builds |
|-----------|--------|
| `config.go` | Names, labels, the `Enabled`/`Version`/`Image` helpers |
| `collection.go` + `collection_types.go` | The ConfigMap holding the Lumen collection spec, plus the redactors (the masking rules) |
| `workload.go` | The `Application` wrapping a suspended CronJob, with the pod spec, args, and env |
| `rbac.go` | ServiceAccount, Roles, ClusterRole, and the two ValidatingAdmissionPolicies |

## How one run works

1. **Install time.** The operator creates these objects in the install
   namespace: a ConfigMap (`full.yaml`), a ServiceAccount, Roles and
   RoleBindings, and an `Application` of kind `CronJob`. Outside the namespace it
   creates a ClusterRole and binding, plus two admission policies. The Application
   controller turns the Application into a real CronJob with `suspend: true`.
   **Nothing runs yet.**
2. **Launch.** Watchtower (the in-cluster W&B management UI that replaces Console) creates a Job from that
   template, named `support-bundle-<6 hex>`. A user can also run
   `kubectl create job --from=cronjob/...`.
3. **Collect.** The pod runs `/app/bin/collector agent --support-bundle ...`
   under the support-bundle ServiceAccount:
   - It reads the spec from `/etc/support-bundle/full.yaml`.
   - It stages files in a 30 Gi `emptyDir`.
   - For the DNS check it creates a test pod in `default`.
   - For Victoria data it creates a short-lived export pod in the telemetry
     namespace and execs into it.
4. **Upload.** The bundle ID is the Job name, taken from the
   `batch.kubernetes.io/job-name` pod label. Lumen uploads to `WANDB_DATA_ROOT`,
   which comes from the default object store's connection Secret. It writes the
   result to `/dev/termination-log`, where Watchtower reads it.
5. **Limits.** Each run has 30 minutes, no retries (`backoffLimit: 0`), and
   one run at a time. Finished Jobs are deleted after 24h.
6. **Managing bundles.** Watchtower also creates short "manager" Jobs
   (`support-bundle-list-*` / `-delete-*`) that run `sleep 300` with only the
   bucket env. It execs into them to list or delete bundles in the bucket.

## Design decisions (and why)

- **A suspended template, not an operator-run collection.** A bundle is needed
  rarely and on demand, usually when something is already wrong. Running it as a
  normal Job means it doesn't need the operator to be healthy and can be
  watched with plain `kubectl`. It also keeps the collector's broad read access
  out of the operator process. The schedule `0 0 * * *` is only there because a
  CronJob requires one.
- **It never blocks or fails the install.** `reconcileSupportBundle` runs early
  in `reconcile_v2.go`, before migrations and infra. It only logs its errors, and
  its requeue result is merged in at the end. The point is to collect
  diagnostics from a broken install, so it must not depend on that install
  working. The one exception: it waits for the default object store, because
  there is nowhere to upload without it.
- **Admission policies are the safety net for powerful grants.** Two identities
  get dangerous permissions:
  - *The collector's ServiceAccount can create pods* (for the DNS test and the
    Victoria export pod). `PodAdmissionPolicy` limits pods created by that
    ServiceAccount: they must run as the `default` SA, with no host network/PID/IPC,
    no `hostPath`, and no privileged containers. Without this, the
    ServiceAccount could start a privileged pod.
  - *Watchtower can create Jobs.* `WatchtowerJobPolicy` lets Watchtower create
    exactly two shapes of Job: this collector with its exact image, command,
    args, env, volumes, mounts, and security context, or a manager Job. Without
    this, Watchtower could run any image as the collector's ServiceAccount.
- **Policy first, grants second.** The reconciler applies the admission policies
  before anything else. If the cluster has no `ValidatingAdmissionPolicy` API
  (`NoMatch`), it waits instead of installing the collector without them.
  `reconcileWatchtowerRBAC` only adds the Job create/delete and `pods/exec`
  rules once the Job policy and its binding exist and **exactly match** what this
  package builds.
- **Least privilege, and no Secrets.** The Roles only cover the namespaces the
  collectors touch. The ClusterRole only allows `get`/`list` on cluster-scoped
  kinds. Bucket credentials reach the pod only as `secretKeyRef` env vars, never
  through RBAC or the ConfigMap.
- **Hardened pod.** It runs as non-root with seccomp `RuntimeDefault`, a
  read-only root filesystem, all capabilities dropped, and fixed UID/GID 65532
  (skipped on OpenShift, which assigns its own). The writable paths are the
  `staging` and `tmp` `emptyDir` volumes.
- **Telemetry is optional and decided at render time.** The Victoria collectors
  are added to the spec only when telemetry is enabled **and**
  `Status.TelemetryStatus.Ready`. The telemetry namespace gets read and export
  grants only in that case, so the collector never gets pointed at, or allowed
  into, a stack that isn't there.
- **Turning it off vs deleting the install.** Setting
  `spec.supportBundle.enabled: false` waits for any running collection to finish
  before cleanup (`deleteSupportBundle(..., true)`). Deleting the CR stops
  running Jobs right away so the finalizer can't hang.

## Invariants that are easy to break

- **The operator must hold every permission it grants.** Kubernetes rejects a
  Role that escalates beyond its creator. If you add a rule in `rbac.go`, also
  add it to the `+kubebuilder:rbac` markers in `reconciler/support_bundle.go` (then
  `make manifests`) **and** to
  `deploy/operator/templates/wandb-operator-support-bundle-role.yaml`.
  `TestOperatorHoldsEverythingItGrants` checks both.
- **Never grant Secrets.** `TestRBACNeverGrantsSecrets` and
  `TestConfigMapHasNoCredentials` enforce this.
- **`workload.go` and `WatchtowerJobPolicy` must agree.** The policy is built
  from `collectorArgs()` and `collectorEnv()`, but its CEL (the policy
  expression language) hardcodes the container name `collector`, the volume names
  and mount paths, and the Job-name regexes. If you change any of those in
  `workload.go`, update the CEL too. Watchtower builds its Jobs independently, so
  a mismatch shows up as Watchtower Jobs being rejected at admission, not as a
  test failure here.
- **Policy changes revoke Watchtower's grants until both sides match.**
  Watchtower compares the live policy to the desired one with `DeepEqual`, so
  while a policy change rolls out, Watchtower briefly loses the right to launch
  Jobs. That is intended.
- **The Lumen collector decodes the spec strictly.** `collection_types.go` holds
  only the fields the operator writes. An unknown or misspelled field makes the
  whole collection fail. Check field names against the pinned Lumen version.
- **Bumping Lumen.** Change `DefaultSupportBundleVersion`, then check the
  collection schema (`lumen.wandb.ai/v1alpha1`), the collector flags in
  `collectorArgs`, the env names, and any new pods or namespaces the collector
  touches (those need RBAC plus operator-held permissions).
- **Redactors must cover every file the collectors produce.** If a new collector
  writes to a new path, add the path to `defaultRedactors.FileSelector`.
- **Adding a collector.** Add a `CollectorName`, include it in
  `allCollectors` or a preset, render it in `renderCollection`, and grant its RBAC
  in `Roles`. If it is gated on a preset, use `presetCollects`. Then add
  redactor paths for it.
- **Name budgets.** `Name`/`CronJobName` are capped at 52 chars so that the
  generated Job names stay within Kubernetes limits. Cluster-scoped names
  include the namespace (`<ns>.<name>`), because two installs can share a cluster.
- **Cross-namespace objects use labels, not owner references.** Roles outside
  the install namespace and all cluster-scoped objects are tracked through
  `SelectorLabels`. The reconciler refuses to touch an existing object that lacks
  them. If you change those labels, existing objects become orphaned. The same
  `app.kubernetes.io/component=support-bundle` label maps Job events back to the CR.
- **The DNS namespaces are fixed by Lumen.** The collector always uses `default`
  and `kube-system`. They are not configurable here.

For history, see PRs #415, #419, and #444 (`git log -- internal/observability/supportbundle`).
