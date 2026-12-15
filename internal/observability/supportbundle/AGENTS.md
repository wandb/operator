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
make setup-envtest
go test ./internal/controller/reconciler/ -run 'SupportBundle|Watchtower'
```

- Both test sets use Go's `testing` package. Reconciler tests use envtest for
  cases that require a Kubernetes API server and a fake client for isolated checks.
- `TestOperatorHoldsEverythingItGrants` reads `config/rbac/role.yaml` and
  `deploy/operator/templates/*.yaml` through relative paths, so run it from the
  package or with `./...`.

## What a support bundle is

A `.tgz` of diagnostics for one W&B install, uploaded to the install's own
bucket. By default it includes the operator's custom resources and their
definitions. Resource selectors configure which Kubernetes objects to collect.
VictoriaMetrics, VictoriaLogs, and VictoriaTraces exports require read endpoints.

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
| `collection.go` | Builds resource selector and Victoria export arguments from the CR and telemetry endpoints |
| `collector_flags.go` | Defines the flags and option keys accepted by the pinned Lumen version |
| `workload.go` | The `Application` wrapping a suspended CronJob, with the pod spec, args, and env |
| `rbac.go` | ServiceAccount, Roles, ClusterRole, and the two ValidatingAdmissionPolicies |

## How one run works

1. **Install time.** The operator creates a ServiceAccount, Roles, RoleBindings,
   and an `Application` of kind `CronJob` in the install namespace. It also
   creates a ClusterRole and binding, plus two admission policies. The Application
   controller turns the Application into a CronJob with `suspend: true`.
   **Nothing runs yet.**
2. **Launch.** Watchtower (the in-cluster W&B management UI that replaces Console) creates a Job from that
   template, named `support-bundle-<6 hex>`. A user can also run
   `kubectl create job --from=cronjob/...`.
3. **Collect.** The pod runs `/app/bin/collector agent --support-bundle ...`
   under the support-bundle ServiceAccount:
   - Command-line flags specify the resource selectors, Victoria read endpoints,
     and export bounds.
   - It stages files in a 30 Gi `emptyDir`.
   - For Victoria data it creates a short-lived export pod in the telemetry
     namespace and execs into it.
4. **Upload.** The bundle ID is the Job name, taken from the
   `batch.kubernetes.io/job-name` pod label. Lumen uploads to `WANDB_DATA_ROOT`,
   which comes from the default object store's connection Secret. It writes the
   result to `/dev/termination-log`, where Watchtower reads it.
5. **Limits.** Each run has 60 minutes, no retries (`backoffLimit: 0`), and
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
  in `reconcile_v2.go`, before migrations and infra. It logs errors and returns
  a retry result. The caller records that result immediately and consolidates
  the recorded delays at the end of a completed reconcile. Early returns use
  their own result or error. The early call allows diagnosis and cleanup during
  a broken install. Enabling the collector still requires the default object
  store so it has somewhere to upload.
- **Admission policies are the safety net for powerful grants.** Two identities
  get dangerous permissions:
  - *The collector's ServiceAccount can create Victoria export pods.*
    `PodAdmissionPolicy` requires those pods to run as the `default` ServiceAccount
    without host network/PID/IPC, `hostPath`, or privileged containers.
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
  kinds. Bucket credentials reach the pod through `secretKeyRef` environment
  variables.
- **Hardened pod.** It runs as non-root with seccomp `RuntimeDefault`, a
  read-only root filesystem, all capabilities dropped, and fixed UID/GID 65532
  (skipped on OpenShift, which assigns its own). The writable paths are the
  `staging` and `tmp` `emptyDir` volumes.
- **Victoria exports require read endpoints.** `victoriaExports` selects each
  enabled signal with a read endpoint in `Status.TelemetryStatus.Connection`.
  Both the collector arguments and the export pod permissions use that selection.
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
- **Keep credentials in Secret references.** `TestRBACNeverGrantsSecrets`
  checks permissions, and `TestCollectionArgsHaveNoCredentials` checks the
  collector flags. `TestApplicationIsSuspendedCronJobTemplate` checks the bucket
  environment variables and that the template has no ConfigMap volume.
- **`workload.go` and `WatchtowerJobPolicy` must agree.** The policy is built
  from `collectorArgs(wandb)` and `collectorEnv(bucket)`, but its CEL (the policy
  expression language) hardcodes the container name `collector`, the volume names
  and mount paths, and the Job-name regexes. If you change any of those in
  `workload.go`, update the CEL too. Watchtower builds its Jobs independently, so
  a mismatch shows up as Watchtower Jobs being rejected at admission, not as a
  test failure here.
- **Policy changes revoke Watchtower's grants until both sides match.**
  Watchtower compares the live policy to the desired one with `DeepEqual`, so
  while a policy change rolls out, Watchtower briefly loses the right to launch
  Jobs. That is intended.
- **Keep collector flags compatible with Lumen.** When changing the flags or
  option keys in `collector_flags.go`, verify them against
  `DefaultSupportBundleVersion` and `MinSupportBundleVersion`. The minimum is
  the oldest supported override and must support every flag the operator can
  send. When bumping Lumen, also verify the environment variables
  and any pods or namespaces the collector needs permission to access.
- **Name budgets.** `Name`/`CronJobName` are capped at 52 chars so that the
  generated Job names stay within Kubernetes limits. Cluster-scoped names
  include the namespace (`<ns>.<name>`), because two installs can share a cluster.
- **Cross-namespace objects use labels, not owner references.** Roles outside
  the install namespace and all cluster-scoped objects are tracked through
  `SelectorLabels`. The reconciler refuses to touch an existing object that lacks
  them. If you change those labels, existing objects become orphaned. The same
  `app.kubernetes.io/component=support-bundle` label maps Job events back to the CR.

For history, see PRs #415, #419, and #444 (`git log -- internal/observability/supportbundle`).
