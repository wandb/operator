# OLM Bundle Overview

This repository generates an Operator Lifecycle Manager (OLM) bundle that can
be submitted to
[community-operators-prod](https://github.com/redhat-openshift-ecosystem/community-operators-prod)
under `operators/wandb-operator/<version>/`.

The published 1.x packages (`1.0.0`, `1.21.2`, `1.22.0`) are the Helm-era
operator and live in [`olm/olm-catalog/`](../olm-catalog/) as a snapshot. Do not
generate into that directory. New versions are produced with `make bundle` /
`make bundle-community`.

## Generate the bundle

Use `operator-sdk` and `kustomize` (`make kustomize` installs it). Staging a
community bundle also requires `python3`.

### Release builds

Build from the [release tag](../../docs/releasing.md#tagged-release) in a clean
checkout. The manager image, CRDs, RBAC, webhook registrations, deployment and
catalog metadata must agree. For example, a manager without the instance
retention webhook cannot answer the admission requests a newer bundle sends.
Set `VERSION` to the published version without the leading `v`.

```bash
git fetch --tags
git switch --detach "v${VERSION}"
make bundle
```

`make bundle` reads the chart's `appVersion`, checks that `HEAD` matches tag
`v<VERSION>` and rejects changes to the packaging inputs. It renders the
committed manifests into `./bundle`, writes `bundle.Dockerfile` and runs
`operator-sdk bundle validate`. For a mirrored release, set
`IMAGE_TAG_BASE=<registry>/<repo>/operator` to keep the same checks.

### Development builds

Set `IMG` to an image built from the current checkout. This runs `make manifests`
and uses the local configuration. Give a preview a distinct version when
staging it alongside a release.

```bash
make bundle IMG=localhost/operator:dev VERSION=2.0.0-dev.1
```

### Rebuilding the historical beta.10 bundle

The beta.10 release predates the community bundle tooling. In a separate clean
clone, use the [original packaging revision](https://github.com/wandb/operator/pull/468).
Its build uses the three CRDs from the beta.10 tag and the matching webhook
configuration. Later releases use their own source tags.

```bash
git fetch --tags
git switch --detach 846b0c7a86a4cbe17d508982a4c365eac7082621
make bundle-community VERSION=2.0.0-beta.10
```

## Stage a community-operators-prod directory

```bash
make bundle-community
```

This stamps community-only metadata onto `./bundle` and copies the result to
`dist/community-operators/operators/wandb-operator/<VERSION>/`:

| File | Purpose |
| --- | --- |
| `manifests/` | Eight CRDs, ClusterServiceVersion (CSV), RBAC and Services |
| `metadata/annotations.yaml` | Package `wandb-operator`, channel, `com.redhat.openshift.versions: v4.19` |
| `metadata/dependencies.yaml` | OLM package deps (see below) |
| `tests/scorecard/` | Scorecard config |
| `bundle.Dockerfile` | Scratch image for the version directory |

### Knobs

| Variable | Default | Notes |
| --- | --- | --- |
| `VERSION` | chart `appVersion` | Bundle/CSV version (no leading `v`). |
| `IMAGE_TAG_BASE` | Public W&B operator repository | Repository for a release or its mirror. The tag is `VERSION`. |
| `IMG` | Release image | Override with a development image built from the checkout. |
| `CHANNELS` | `beta` | Channel(s) this bundle is added to. Prereleases go to `beta`. |
| `DEFAULT_CHANNEL` | `stable` | Package default channel. Stays `stable` so 1.x installs are not auto-upgraded onto a beta. |
| `BUNDLE_MATURITY` | `beta` | CSV `spec.maturity`. Use `stable` for GA. |
| `BUNDLE_REPLACES` | empty | CSV `spec.replaces`. Empty for the first bundle in a channel; set `wandb-operator.v1.22.0` (or the previous 2.x) when a channel should upgrade from an earlier bundle. |
| `OPENSHIFT_VERSIONS` | `v4.19` | `com.redhat.openshift.versions`; a floor (4.19 and later). OpenShift 4.19 is Kubernetes 1.32, matching CSV `minKubeVersion: 1.32.0`. |

`operator-sdk bundle validate` only requires the default-channel annotation to
be non-empty, so `channels=beta` with `default=stable` is a valid bundle even
though `stable` does not contain this version. A catalog needs the `stable`
channel from another bundle, though; see
[Build a test catalog](#build-a-test-catalog).

### Publishing a GA 2.x

```bash
make bundle-community VERSION=2.0.0 CHANNELS=stable,beta \
  BUNDLE_MATURITY=stable BUNDLE_REPLACES=wandb-operator.v1.22.0
```

Package-level [`ci.yaml`](https://github.com/redhat-openshift-ecosystem/community-operators-prod/blob/main/operators/wandb-operator/ci.yaml)
already exists upstream (`replaces-mode` and reviewers). Do not copy a second
`ci.yaml` into the version directory.

## Validate like the pipeline

The hosted pipeline runs `check_osdk_bundle_validate_operator_framework` and
`check_osdk_bundle_validate_operatorhub`, which map to:

```bash
D=dist/community-operators/operators/wandb-operator/<VERSION>
operator-sdk bundle validate $D --select-optional suite=operatorframework
operator-sdk bundle validate $D --select-optional name=operatorhub
operator-sdk bundle validate $D --select-optional name=community
```

Expect a warning about "APIs which were deprecated and removed in v1.25" for
`cronjobs`, `horizontalpodautoscalers`, `poddisruptionbudgets`,
`endpointslices`, `events`. The validator cannot see API versions in RBAC
rules and flags any rule naming those resources; the 1.22.0 bundle carried the
same warning and merged.

Optionally build the staged image to prove the Dockerfile is self-contained:

```bash
(cd $D && docker build -f bundle.Dockerfile -t wandb-operator-bundle:<VERSION> .)
```

## Build a test catalog

`make catalog-build` adds a pushed bundle image to an `opm` index. `opm`
rejects a package whose default channel is not in the catalog, and the default
knobs put this bundle in `beta` only while naming `stable` as the default. So
`catalog-build` stops unless one of these holds:

```bash
# On top of a catalog that already has the stable channel, as in production.
make catalog-build CATALOG_BASE_IMG=<catalog-with-stable> \
  BUNDLE_IMGS=<bundle-image> CATALOG_IMG=<catalog-image>

# Standalone, to test this bundle alone. Do not submit a bundle built this way.
make bundle bundle-build DEFAULT_CHANNEL=beta BUNDLE_IMG=<bundle-image>
docker push <bundle-image>
make catalog-build DEFAULT_CHANNEL=beta \
  BUNDLE_IMGS=<bundle-image> CATALOG_IMG=<catalog-image>
```

## Submit a community-operators-prod PR

1. Fork [community-operators-prod](https://github.com/redhat-openshift-ecosystem/community-operators-prod).
2. Copy the staged directory:

   ```bash
   cp -R dist/community-operators/operators/wandb-operator/<VERSION> \
     /path/to/community-operators-prod/operators/wandb-operator/
   ```

3. One signed-off commit (`git commit -s`; author must match the sign-off), PR
   title `operator wandb-operator (<VERSION>)`. Only the new version directory
   may change: one bundle per PR, no edits to other versions or files.
4. Fill in the PR template checklist. Authors listed in `ci.yaml` `reviewers`
   get auto-merge once the pipeline is green; otherwise a listed reviewer
   comments `/approve`.
5. If `acquire-lease` or another task flakes, comment
   `/pipeline restart operator-hosted-pipeline`.

Typical failures: cert-manager CRs left in manifests, missing
`com.redhat.openshift.versions`, unresolvable `olm.package` versions,
`alm-examples` missing a public kind, or a `replaces` target that is not in the
same channel.

## Catalog dependencies

`metadata/dependencies.yaml` declares operators that exist in
community-operators-prod. OLM installs these when the wandb-operator
Subscription is created.

```yaml
dependencies:
  - type: olm.package
    value: { packageName: clickhouse, version: ">=0.26.3" }
  - type: olm.package
    value: { packageName: grafana-operator, version: ">=5.21.0" }
  - type: olm.package
    value: { packageName: victoriametrics-operator, version: ">=0.66.3" }
  - type: olm.package
    value: { packageName: redis-operator, version: ">=0.22.2" }
```

Grafana and VictoriaMetrics are optional Helm chart deps (telemetry); they are
required OLM deps so a catalog install always pulls them.

Redis: the catalog now carries redis-operator 0.25.0+ (Helm pins 0.22.2), so
the package dependency and the `redisreplications` / `redissentinels`
`required` CRDs are declared. Catalog releases <= 0.15.1 cannot reconcile the
HA Redis CRs this operator writes, hence the floor.

The OLM-installed redis-operator does not carry the Helm chart's
`featureGates.GenerateConfigInInitContainer=true`
(see [redis_runtime_security.md](../../docs/design/wandb_v2/redis_runtime_security.md)).
Without it, managed Redis runs under a read-only root but the image entrypoint
cannot write `/etc/redis`, so Redis starts in protected mode and its probes fail.
Users must set it on the dependency Subscription after install:

```sh
oc patch subscription -n <operator-ns> <redis-operator-subscription> --type merge \
  -p '{"spec":{"config":{"env":[{"name":"FEATURE_GATES","value":"GenerateConfigInInitContainer=true"}]}}}'
```

OLM offers no way for a dependent bundle to set this on the dependency; the
CSV description calls it out as a prerequisite.

### Managed MySQL and object store

Moco and SeaweedFS are not in the catalog. On an OLM-only cluster, use
`spec.mysql.default.externalMysql` and
`spec.objectStore.default.externalObjectStore` (and bring your own ingress on
OpenShift). The bundle sample follows that shape. The generated ClusterRole
still includes Moco/SeaweedFS verbs so out-of-band installs keep working.

## Sample CRs (`alm-examples`)

[`config/olm/samples/`](../../config/olm/samples/) provides creation examples
for the three public v2 APIs, `WeightsAndBiases`, `Application` and `ActionRun`. The
`WeightsAndBiases` v2 sample requires `spec.wandb.hostname` and
`spec.wandb.version` (a published W&B Server version). Secret references use
`valueFrom.secretKeyRef`.

The CSV lists the five service instance CRDs as owned and marks them with
`operators.operatorframework.io/internal-objects` so OpenShift hides their
creation forms. Only the operator can create these objects. The SDK can warn
about missing examples for those five kinds even when validation passes.
Configuration and readiness are exposed through `WeightsAndBiases`.

The conversion webhook still reads W&B objects stored as v1. Only v2 is served.
Maintain the [CSV](../../config/manifests/bases/operator.clusterserviceversion.yaml)
directly. Running `operator-sdk generate kustomize manifests` would advertise
the unserved v1 API again.

`TestOLMInstanceVisibility` checks the internal and owned CRDs.
`TestOLMSamplesAreAdmitted` checks the samples and runs applicable admission
handlers. The Application sample's image must run under OpenShift's
`restricted-v2` SCC (arbitrary non-root UID).

The ActionRun sample runs the Application sample's triage command, which must
print at least one JSON result line or the run ends in `InvalidResults`
(`TestOLMApplicationSampleTriageEmitsResult`).

## Metrics

An OLM install serves manager metrics on `:8443` over HTTPS with a
self-signed certificate, and checks each request with TokenReview and
SubjectAccessReview. To scrape it, bind the bundle's `operator-metrics-reader`
ClusterRole to the scraper's ServiceAccount and send its token. The Helm chart
serves the same port as plain HTTP for the bundled telemetry stack.

## Upgrade from 1.22.0

A 2.x bundle that `replaces` `wandb-operator.v1.22.0` is a v1 -> v2 CRD
conversion: the storage version is v2, conversion/defaulting/validation
webhooks are required, and OLM must install those webhooks before the new CRD
is applied. The beta channel does not set `replaces`, so existing 1.22.0
installs are untouched until a GA bundle is published to `stable`.

## Directory layout

```
$ tree dist/community-operators/operators/wandb-operator/<VERSION>

<VERSION>
├── bundle.Dockerfile
├── manifests
│   ├── apps.wandb.com_actionruns.yaml
│   ├── apps.wandb.com_applications.yaml
│   ├── apps.wandb.com_weightsandbiases.yaml
│   ├── ...
│   └── wandb-operator.clusterserviceversion.yaml
├── metadata
│   ├── annotations.yaml
│   └── dependencies.yaml
└── tests
    └── scorecard
        └── config.yaml
```
