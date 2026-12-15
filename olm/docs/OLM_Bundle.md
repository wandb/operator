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

Requires `operator-sdk`, `kustomize` (`make kustomize` installs it), and
`python3`.

```bash
# Uses deploy/operator/Chart.yaml appVersion and the public v2 image.
make bundle

# Optional overrides
make bundle VERSION=2.0.0-beta.10 IMG=us-docker.pkg.dev/wandb-production/public/wandb/operator:2.0.0-beta.10
```

This writes `./bundle` (manifests, metadata, scorecard tests) and
`bundle.Dockerfile` at the repo root, then runs `operator-sdk bundle validate`.
Both are regenerated from scratch on every run.

### CRDs follow the manager image

OLM installs the CRDs in the bundle, so they have to be the ones the manager
image was built with. A newer schema would accept fields that manager never
reads.

- With the released image (the default, `<repo>:<VERSION>`), the CRDs are
  taken from the git tag `v<VERSION>`, not from the checkout. The tag must be
  present locally (`git fetch --tags`).
- With any other `IMG`, the CRDs come from the checkout, so `IMG` must be an
  image built from it.
- `BUNDLE_CRD_REF` overrides the git ref, for example for a mirrored copy of
  a released image: `IMG=<mirror>/operator:2.0.0-beta.10 BUNDLE_CRD_REF=v2.0.0-beta.10`.

Only the CRDs are swapped. RBAC, webhooks and the manager Deployment still
come from the checkout, so build a release bundle from a checkout close to
its tag.

## Stage a community-operators-prod directory

```bash
make bundle-community
# or
make bundle-community VERSION=2.0.0-beta.10
```

This stamps community-only metadata onto `./bundle` and copies the result to
`dist/community-operators/operators/wandb-operator/<VERSION>/`:

| File | Purpose |
| --- | --- |
| `manifests/` | CRDs (`WeightsAndBiases` v1+v2, `Application`, `ActionRun`), CSV, RBAC, Services |
| `metadata/annotations.yaml` | Package `wandb-operator`, channel, `com.redhat.openshift.versions: v4.19` |
| `metadata/dependencies.yaml` | OLM package deps (see below) |
| `tests/scorecard/` | Scorecard config |
| `bundle.Dockerfile` | Scratch image for the version directory |

### Knobs

| Variable | Default | Notes |
| --- | --- | --- |
| `VERSION` | chart `appVersion` | Bundle/CSV version (no leading `v`). |
| `BUNDLE_CRD_REF` | `v<VERSION>` for the released image, else empty | Git ref the bundled CRDs are taken from; empty uses the checkout. See [CRDs follow the manager image](#crds-follow-the-manager-image). |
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
`alm-examples` missing an owned kind, or a `replaces` target that is not in the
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

[`config/olm/samples/`](../../config/olm/samples/) feeds `alm-examples`; there
must be one example per owned CRD version or the pipeline flags it. The
`WeightsAndBiases` v2 sample must satisfy the validating webhook:
`spec.wandb.hostname` and `spec.wandb.version` (a published W&B Server version)
are required, and secret references use `valueFrom.secretKeyRef`.

The v1 sample is converted to v2 on admission and then validated like any v2
object. The conversion needs a server version (`values.app.image.tag`), and
v1 defaults to an operator-managed Ingress, which v2 rejects without an
ingress class, so the sample sets `values.ingress.install: false`.

`TestOLMSamplesAreAdmitted` runs every sample through conversion, defaulting
and validation. The Application sample's image must run under OpenShift's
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
