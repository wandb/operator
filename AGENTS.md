# AGENTS.md

Guidance for AI agents working in this repository. Read this before making changes.

## What this is

The **Weights & Biases Kubernetes operator** (`github.com/wandb/operator`) — a
Kubebuilder/controller-runtime operator that installs and reconciles a W&B
deployment plus its backing infrastructure (MySQL, Redis, ClickHouse, Kafka,
object storage) on a cluster. Built with Go and the Operator SDK; deployed via
Helm/Kustomize; developed locally with Kind + Tilt.

## Operator v1 vs. v2

"v1" and "v2" mean two different things here. Don't mix them up.

- **Operator version.** `main` is **Operator v2**. Operator v1 is the legacy
  line. It lives on the [`v1` branch](https://github.com/wandb/operator/tree/v1),
  ships from `v1.x.y` tags ([docs/releasing-v1.md](docs/releasing-v1.md)), and
  is the `wandb/operator` chart in the old `charts.wandb.ai` Helm repo. Operator
  v1 rendered the `operator-wandb` Helm chart from an untyped `spec.values` map.
  Operator v2 reconciles typed specs directly and manages the backing infra
  itself. v2 ships the operator image and its OCI Helm chart together from
  `v2.x.y` tags on `main` ([docs/releasing.md](docs/releasing.md)).
  - Fixes for v1 installs go to the `v1` branch, not `main`.
- **CRD API version.** The `apps.wandb.com/v1` `WeightsAndBiases` type in
  `api/v1/` is still served by Operator v2, but only as a conversion spoke.
  `api/v2/` is the hub/storage version and the only one the reconcilers read.
  - The conversion webhook adopts an existing v1 CR in place.
  - v1 Helm values with no typed v2 field are carried through
    `spec.wandb.legacyOverrides`
    ([docs/design/wandb_v2/legacy_overrides.md](docs/design/wandb_v2/legacy_overrides.md)).
  - When you change v2 types, keep the v1 ↔ v2 conversion lossless.
- Migration runbook for users: [docs/migrating-v1-to-v2.md](docs/migrating-v1-to-v2.md).

## Architecture map

| Path | What lives here |
|------|-----------------|
| `api/v1/`, `api/v2/` | CRD Go types (`*_types.go`). **`v2` is the storage/hub version; `v1` is a conversion spoke.** |
| `cmd/manager/` | Operator manager entrypoint (`main.go`). |
| `cmd/crd-installer/` | Standalone job that installs/updates CRDs (embeds CRDs from `internal/crdinstaller/crds`). |
| `internal/controller/` | Reconcilers. `weightsandbiases_controller.go` and `application_controller.go` are the top-level controllers. |
| `internal/controller/reconciler/` | The v2 reconcile logic, split by concern (`mysql.go`, `redis.go`, `clickhouse.go`, `kafka.go`, `objectstore.go`, `ingress.go`, `gateway.go`, `telemetry_*.go`, `reconcile_v2.go`, …). |
| `internal/controller/infra/managed/` vs `infra/external/` | Each backing service can be **managed** (operator provisions it) or **external** (user supplies a connection). This managed/external split is a core concept. |
| `internal/controller/common/` | Shared reconcile helpers — conditions, labels, retention, detach, state. |
| `internal/webhook/v2/` | Defaulting + validation + conversion webhooks for the CRDs. |
| `pkg/wandb/` | W&B server spec/manifest/status handling (manifest source resolution, channels). |
| `pkg/vendored/` | **Generated/vendored** third-party operator types & CRDs (Moco, Strimzi-Kafka, SeaweedFS, Altinity-ClickHouse, Argo-Rollouts, Redis, Gateway API). Do not hand-edit. |
| `config/` | Kustomize bases, CRD bases/patches, RBAC, manager config. |
| `hack/testing-manifests/` | Local-dev/test fixtures: sample `WeightsAndBiases` CRs (`wandb/`), a Helm chart for external infra (`test-infra/`), cert-manager/seaweedfs/telemetry manifests, and versioned local server manifests (`server-manifest/`). Used by Tilt and tests, not shipped. |
| `docs/design/wandb_v2/` | Design docs for the v2 architecture and infra reconciliation. |

## The server manifest

A **server manifest** is the W&B-published description of a given W&B server
version: which applications to run, their infra requirements (bucket,
clickhouse, kafka, mysql, redis), generated secrets, DB migrations, feature
flags, and shared env-var/volume groups (see `Manifest` in
[pkg/wandb/manifest/manifest.go](pkg/wandb/manifest/manifest.go)).

- The CR points at one via `spec.wandb.manifestRepository` + `spec.wandb.version`.
  The reconciler resolves it through `manifest.GetServerManifest(...)` — an OCI
  artifact pulled with ORAS, or a `file://` path for local manifests.
- **It drives reconciliation.** [reconcile_v2.go](internal/controller/reconciler/reconcile_v2.go)
  loads the manifest, then uses it to apply infra sizing, generate secrets,
  create Kafka topics, run the MySQL init job and migrations, and reconcile each
  application. The CRD describes *desired W&B/infra shape*; the manifest supplies
  the *version-specific contents* the reconciler fills that shape with.
- **Published manifests are generated upstream** from
  [wandb/core `onprem/server-manifest`](https://github.com/wandb/core/tree/master/onprem/server-manifest)
  and published as OCI artifacts — they are **not** authored in this repo.
- For local work, `hack/testing-manifests/server-manifest/<version>/` holds
  checked-in copies (e.g. `0.79.0`). Set `manifestSource="local"` in
  `tilt-settings.star` (with a matching `wandbVersion`) to reconcile against them
  instead of the published repository.

## Critical workflow rules

- **API types are the source of truth, but generated artifacts must be kept in
  sync by hand.** After editing any `api/**/*_types.go`, run:
  ```bash
  make manifests generate sync-crd-embed
  ```
  This regenerates deepcopy methods, the CRD YAML in `config/crd/bases/`, and the
  embedded CRDs used by the crd-installer. CI fails if these are out of date.
- **Tilt does NOT regenerate CRDs automatically** when API types change — it only
  recompiles the controller binary. See [DEVELOPMENT.md](DEVELOPMENT.md) for the
  full "what to run when X changes" matrix. When in doubt, restart Tilt.
- **Don't edit generated files**: `zz_generated.deepcopy.go`, `config/crd/bases/*`,
  `internal/crdinstaller/crds/*`, and anything under `pkg/vendored/`. Edit the
  source and regenerate.
- **Counterfeiter fakes**: regenerate with `go generate ./...` after changing a
  mocked interface.
- **Skills live in `.agents/skills/<name>/`.** `.claude/skills` is only a
  symlink to it so Claude Code can find them. Add and edit skills under
  `.agents/skills/`. Never put files in `.claude/skills` or replace the symlink
  with a real directory.

## Build / test / lint

- `make test` — runs `manifests generate sync-crd-embed vet` + unit tests via
  envtest (downloads binaries on first run); produces `coverage.html`.
- `make lint` — golangci-lint. `make lint-fix` to autofix.
- `make build` — regenerates, vets, and builds the manager + crd-installer binaries.
- **Always run `make lint` and `make test` before considering a task complete.**
- Tests use **Ginkgo/Gomega** (`suite_test.go` files set up envtest). CI runs
  `make test-coverage` and `make build` on Go 1.25.

## Commit & PR conventions

- PR titles (and the squash commit) **must follow Conventional Commits** — a CI
  check enforces it. Allowed types: `fix`, `feat`, `docs`, `style`, `refactor`,
  `perf`, `test`, `build`, `ci`, `chore`, `revert`.
- The subject **must start with an uppercase letter** (e.g.
  `feat: Add retention policy validation`).
- Commit types do **not** bump versions on `main`. Operator v2 has no
  semantic-release. `CHANGELOG.md` is the old Operator v1 changelog (last entry
  1.22.0); don't edit it by hand.

## Releasing and versioning (Operator v2)

Full runbook: [docs/releasing.md](docs/releasing.md). What to keep in mind when
changing code or the chart:

- **One version, three places, one artifact pair.** A release is an annotated
  `v2.x.y` (or `v2.x.y-beta.N` / `-rc.N`) tag on a commit already on `main`.
  - `.github/workflows/release.yaml` refuses the tag unless all three of these
    equal the tag without the `v`: `version` and `appVersion` in
    `deploy/operator/Chart.yaml`, and `wandb-operator.image.tag` in
    `deploy/operator/values.yaml`.
  - It then pushes the image to `us-docker.pkg.dev/wandb-production/public/wandb/operator:<ver>`
    and the chart to `oci://us-docker.pkg.dev/wandb-production/public/wandb/charts/operator`,
    and creates a GitHub Release with auto-generated notes.

- **Code vs. chart.** The image is the Go code. It holds `/manager` (operator),
  `/crd-installer` (CRDs embedded at build time), `/watchtower` (binary pulled
  from the public `watchtower-releases` GAR repository, pinned by `WATCHTOWER_VERSION` in
  the `Dockerfile`) and Grafana plugins. The chart (`deploy/operator/`) is
  everything that installs the image:
  - The operator Deployment is rendered by the `wandb-base` subchart, aliased
    as `wandb-operator`. Its `values.yaml` block is where the image, args and
    env live.
  - RBAC, webhooks, cert-manager certs, and the pre-install/pre-upgrade
    `crd-installer` hook Job, which runs the *same image tag*.
  - Third-party operator subcharts (moco, redis-operator, seaweedfs-operator,
    altinity-clickhouse-operator, victoria-metrics-operator, grafana-operator,
    prometheus-operator-crds).
  - The local `deploy/telemetry` chart (`file://../telemetry`, its own
    `version: 0.1.0`). It holds the Grafana dashboards and telemetry UI.
- **What follows from that.**
  - CRD/API changes reach users only through a new image. The chart doesn't
    template CRDs; the hook Job installs whatever is embedded in the image.
  - Chart-only changes (RBAC, values, dashboards, subchart bumps) still ship
    as a full release, because chart version and image tag must match.
  - New Go code that needs new RBAC, args, or env must land with the matching
    chart change in the same PR.
- **Code vs. CRD vs. CR changes.** These reach a cluster in different ways:

  | Change | How it reaches a cluster | Release needed? |
  |--------|--------------------------|-----------------|
  | **Code only** (reconcilers, `pkg/`; no `api/` or chart change) | New image. The existing chart works as is, so for dev/testing you can pin a dev image with `--set wandb-operator.image.tag=<tag>` on `helm upgrade`. | Yes for users (only tagged releases go to users), but it's low risk: no schema change, and rolling back is just the old image. |
  | **CRD** (`api/**/*_types.go`, kubebuilder markers, `config/crd/patches/`) | Only through `helm install/upgrade`: the `crd-installer` hook Job server-side-applies the CRDs embedded in that image *before* the new manager starts. | Yes. It must also go through Helm, never by swapping the Deployment image. |
  | **CR** (a `WeightsAndBiases`/`Application` object, e.g. `hack/testing-manifests/wandb/*.yaml`) | `kubectl apply`. The webhooks default/validate it and the running operator reconciles it. | No. It's user data, not shipped code. |
  | **Chart** (templates, values, RBAC, subcharts, dashboards) | `helm upgrade` | Yes (chart version must equal image tag). |

  CRD rules, because CRDs are cluster-scoped and outlive any one release:
  - **Swapping only the image skips the CRD update.** Running new code against
    old CRDs means the apiserver silently prunes fields the old schema doesn't
    know, so new fields are dropped on write.
  - **Helm doesn't roll CRDs back.** The hook runs on install/upgrade, not
    rollback, so after `helm rollback` the *old* operator runs against the
    *new* CRDs. CRD changes must therefore be backward compatible: add
    optional fields, don't rename/remove fields or change types or make
    something required.
  - **CRDs are shared cluster-wide.** One operator upgrade changes the schema
    for every W&B install on the cluster.
  - **`v2` is the storage version.** Any `v2` field change must also round-trip
    through the `v1` conversion (`api/v1/weightsandbiases_conversion*.go`).
  - Regenerate with `make manifests generate sync-crd-embed`; that's what puts
    the new CRDs into the image.
- **Subchart dependencies.** After changing `dependencies` in `Chart.yaml`, run
  `helm dependency build deploy/operator` and commit `Chart.lock`. CI
  (`chart-validation.yaml`) fails if `Chart.lock` drifts. `charts/*.tgz` is
  build output and isn't committed.
- **Validate chart edits** like CI does:
  - `ct lint --all --config deploy/ct.yaml`
  - `helm lint --strict deploy/operator`, both bare and with each
    `deploy/operator/profiles/*.yaml`
  - `helm template ... --include-crds` with the same profiles
- **Dev builds aren't releases.**
  - `internal-image-publish.yaml` only accepts `dev-<name>-<sha>` image tags.
  - `internal-chart-publish.yaml` only accepts a `-dev.<sha>` chart version
    already set in `Chart.yaml`.
  - Never offer either to users.
  - Tags and published artifacts are immutable. A broken release gets a new
    version, not a re-tag.

## Code style

### Comments
- **Do NOT add inline comments that simply restate what the code does.**
- Only comment to explain WHY, not WHAT — business logic, non-obvious behavior,
  important context.
- **Keep comments concise.** Prefer a short one-liner; only expand to multiple
  lines when the context genuinely can't be conveyed briefly.

```go
// Bad
// increment the counter
count++

// Good — explains a non-obvious constraint
// apiserver bounces v2 → v1 → v2 on admission; stash raw values so the round-trip is lossless
```

### Dependencies
- Scripts should explicitly check for required tools (e.g. `jq`) and fail with a
  clear message if missing. Don't add fallbacks for missing dependencies unless
  asked.

## Where to learn more

- [README.md](README.md) — local dev setup (Kind, Tilt, Kubebuilder, Kustomize).
- [DEVELOPMENT.md](DEVELOPMENT.md) — the regenerate-on-change flow and common issues.
- [docs/config-api.md](docs/config-api.md), [docs/infra-connection-settings.md](docs/infra-connection-settings.md),
  [docs/monitoring.md](docs/monitoring.md) — CR config, external infra, telemetry.
