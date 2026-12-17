# Running preflight checks with `wsm`

`wsm preflight` validates an `apps.wandb.com/v2` `WeightsAndBiases` CR before an install or upgrade. Depending on the selected configuration, the suite validates the CR itself, reads Kubernetes resources, connects to external services, checks release artifacts, and can run temporary in-cluster or object-store probes.

The checks are implemented in this repository under `pkg/preflight` and compiled into `wsm`. See the [preflight check catalog](preflight-checks-catalog.md) for the complete list of checks, their trigger fields, access requirements, and implementation status.

## Use a matching `wsm` build

`wsm` runs the operator `pkg/preflight` version it was built against. It does not download checks from the operator installed in the cluster.

For a released operator, use a `wsm` release that pins the matching operator module. For feature-branch development, pin the desired operator commit in the `wsm` repository and rebuild:

```bash
go get github.com/wandb/operator@<operator-commit>
```

```bash
make build
```

For local development without publishing a commit, use a temporary Go module replacement from the `wsm` repository:

```bash
go mod edit -replace github.com/wandb/operator=/absolute/path/to/operator
```

```bash
make build
```

Remove the local replacement before committing `wsm` module files:

```bash
go mod edit -dropreplace github.com/wandb/operator
```

The current operator module requires the Go version declared in its `go.mod` file.

## Quick start

Run the full applicable suite against the intended cluster:

```bash
wsm preflight wandb.yaml --context <kube-context> --operator-chart-version <chart-version>
```

The CR should contain its final `metadata.name`, `metadata.namespace`, backend selections, networking configuration, and Secret references. If `--wandb-namespace` is supplied, that value replaces `metadata.namespace` for the run.

For an existing operator release in a non-default namespace, include its namespace so `helmApplyModeCheck` reads the correct release:

```bash
wsm preflight wandb.yaml --context <kube-context> --operator-chart-version <chart-version> --operator-namespace <operator-namespace>
```

For a v1-to-v2 migration, acknowledge immediate takeover only after reviewing the converted CR and migration procedure:

```bash
wsm preflight converted-v2.yaml --context <kube-context> --operator-chart-version <chart-version> --operator-namespace <operator-namespace> --acknowledge-legacy-takeover
```

`wsm convert-v2` runs only static CR checks against its generated CR. After installing the v2 operator and applying that CR, run `wsm preflight` separately to execute the full online suite.

## Match bundled-operator Helm values

Four flags describe the effective optional-component values used to install the operator chart. They default to `true`; `wsm` does not currently infer them from the installed Helm release. Set them to the values used for that release so `optionalComponentConsistencyCheck` and `crdOwnershipConflictCheck` evaluate the intended configuration.

For example, if all bundled backend operators are disabled because the deployment uses external services, run:

```bash
wsm preflight wandb.yaml --context <kube-context> --operator-chart-version <chart-version> --moco-enabled=false --redis-operator-enabled=false --seaweedfs-operator-enabled=false --altinity-clickhouse-operator-enabled=false
```

The flags map to these chart values:

| `wsm` flag | Operator chart value | Default |
|---|---|---|
| `--moco-enabled` | `moco.enabled` | `true` |
| `--redis-operator-enabled` | `redis-operator.enabled` | `true` |
| `--seaweedfs-operator-enabled` | `seaweedfs-operator.enabled` | `true` |
| `--altinity-clickhouse-operator-enabled` | `altinity-clickhouse-operator.enabled` | `true` |

## What the command accesses

Checks have different access levels. The CR determines which checks and variants apply.

| Access | What happens |
|---|---|
| Static | Reads only the candidate CR. |
| Local connection | Connects from the machine running `wsm` to configured services or OCI registries. |
| Kubernetes read | Uses the selected kubeconfig context for discovery and `get`/`list` operations, including referenced Secrets. |
| Authorization review | Creates `SelfSubjectAccessReview` objects. It does not create the resources whose permissions are being reviewed. |
| Resource-create probe | Creates temporary resources such as probe Pods or a PVC, observes the result, and cleans them up. |
| External read/write probe | Writes, reads, and deletes a uniquely named temporary object in the configured object store. |

Connection checks and in-cluster connectivity checks are complementary. A local connection check validates credentials, TLS, versions, and service behavior from the `wsm` machine. An in-cluster connectivity check validates the network path from a temporary Pod but does not copy backend credentials into that Pod.

## Confirmation prompts

Before any active probe, `wsm` lists the affected checks and asks for confirmation.

Resource-create checks use a prompt similar to:

```text
These checks create resources in the cluster:
  externalMysqlInClusterCheck (resourceCreate)
  storageProvisioningProbeCheck (resourceCreate)
Run them? (If no, these will be skipped and all other checks will still run) [y/N]:
```

If an applicable object-store provider check supports the write/read/delete probe, `wsm` asks separately:

```text
These checks will write temporary objects to the configured external object store:
  externalObjectStoreS3Check (readWrite)
Run them? (If no, these will be skipped and all other checks will still run) [y/N]:
```

Declining either prompt skips only those checks. The rest of the suite continues. The external-write prompt is independent of the resource-create prompt.

There is no `--object-store-write-probe` flag. Permission for the temporary object-store probe is granted only through the confirmation prompt.

## Output and exit status

Default output prints one line per result and a final summary:

```text
[PASS] namespaceValidationCheck
[PASS] externalMysqlCheck
[SKIPPED] externalMysqlInClusterCheck

Preflight summary: 2 passed, 1 skipped, 0 failed
```

Use `--verbose` to print actionable warnings, notices, and failure explanations after the summary:

```bash
wsm preflight wandb.yaml --context <kube-context> --operator-chart-version <chart-version> --verbose
```

The outcomes are:

| Outcome | Meaning |
|---|---|
| `PASS` | The check's prerequisite is satisfied. A passing result can still include an advisory under `--verbose`. |
| `FAIL` | The prerequisite is not satisfied. |
| `UNKNOWN` | The check could not reach a conclusion, for example because discovery was forbidden or an endpoint returned an unexpected response. |
| `SKIPPED` | The check did not run because its variant was not selected, a dependency did not pass, access was declined, it was excluded by `--offline`, or it was explicitly skipped. |

The command exits non-zero if any check is `FAIL` or `UNKNOWN`. `SKIPPED` results do not make the command fail.

## Flags

| Flag | Default | Description |
|---|---|---|
| `<cr-file>` | — | Required positional path to an `apps.wandb.com/v2` CR YAML file. |
| `--context` | Current kubeconfig context | Context used for Kubernetes discovery, reads, authorization reviews, and active probes. |
| `--wandb-namespace` | CR `metadata.namespace` | Overrides the target namespace and the namespace used to resolve applicable Secret references. |
| `--offline` | `false` | Does not contact Kubernetes. Cluster checks are skipped and Secret-backed values are not resolved. Static checks and connection checks that have literal values still run. |
| `--operator-chart-version` | `2.0.0-beta.10` in the current `wsm` feature branch | Chart version checked by `releaseCompatibilityCheck`; a leading `v` is accepted. Set this to the chart version being installed or upgraded. |
| `--operator-version` | `--operator-chart-version` | Operator image version checked against the server manifest. Use when the operator image tag differs from the chart version. |
| `--operator-chart-repository` | CR image-registry mirror or public W&B repository | OCI repository used to verify that the selected operator chart exists. |
| `--operator-chart-plain-http` | `false` | Uses plain HTTP only for the operator chart registry lookup, typically for a local or air-gapped mirror. |
| `--operator-namespace` | `wandb-operators` | Namespace of the installed operator Helm release used by `helmApplyModeCheck`. |
| `--isolation-namespaces` | Unrestricted | Comma-separated namespaces watched by an operator configured with `--isolation-namespaces`; used when validating managed-infrastructure namespaces. |
| `--acknowledge-legacy-takeover` | `false` | Acknowledges that installing v2 immediately converts and takes over a detected v1 CR. |
| `--moco-enabled` | `true` | Effective `moco.enabled` Helm value. |
| `--redis-operator-enabled` | `true` | Effective `redis-operator.enabled` Helm value. |
| `--seaweedfs-operator-enabled` | `true` | Effective `seaweedfs-operator.enabled` Helm value. |
| `--altinity-clickhouse-operator-enabled` | `true` | Effective `altinity-clickhouse-operator.enabled` Helm value. |
| `--verbose` | `false` | Prints actionable warnings, notices, and failure explanations after the summary. |

Run the locally installed binary's help to verify defaults for that specific build:

```bash
wsm preflight --help
```

## Offline mode

Use offline mode when the cluster does not exist yet or the runner has no Kubernetes credentials:

```bash
wsm preflight wandb.yaml --offline --operator-chart-version <chart-version>
```

Offline mode does not mean network-isolated mode. Applicable connection checks still contact configured external services and registries from the machine running `wsm`. Checks that require Secret-backed values may be skipped because Kubernetes Secrets are not read.

No confirmation prompts are shown for cluster resource creation in offline mode because those checks are skipped. An applicable external object-store write probe can still require its independent confirmation because it runs from the local machine, not from a cluster probe Pod.

## Secrets and permissions

Credentials may be literal values or Secret references:

```yaml
password:
  valueFrom:
    secretKeyRef:
      name: mysql-credentials
      key: password
```

For an online run, referenced Secrets must already exist in their effective namespaces and the current Kubernetes identity needs permission to read them. Secret values are used only for their checks and are redacted from results, status, and logs.

The full online suite can require:

- Kubernetes discovery and version access;
- `get` and `list` on the resources described in the catalog;
- `get` on referenced Secrets and ConfigMaps;
- permission to create `SelfSubjectAccessReview` objects;
- temporary Pod and PVC permissions when active probes are accepted; and
- outbound access from both the `wsm` machine and, for in-cluster probes, the target cluster.

`installerPermissionsCheck` reports missing installation permissions before Helm encounters them. It does not grant those permissions.

## Skipping checks

Add the `skipPreflights` annotation with exact, comma-separated check names:

```yaml
metadata:
  annotations:
    skipPreflights: externalObjectStoreS3Check,hostnameConfigurationCheck
```

Skipped checks are reported as `SKIPPED` and do not affect the exit code. Prefer fixing a failed prerequisite or declining the relevant active-probe prompt. Use the annotation only when the check is intentionally inapplicable and the risk is understood.

## Registry access

`serverManifestCheck` and `releaseCompatibilityCheck` can access OCI registries even when `--offline` is set. They use available Docker registry credentials. Authenticate first when the server manifest or chart is in a private registry:

```bash
docker login <registry-host>
```

`releaseCompatibilityCheck` expects the selected chart tag to exist in `--operator-chart-repository` or its derived default. A feature-branch chart version that has not been published will fail this check even when the local operator source is valid.

## Interpreting a pass

A passing preflight run confirms only the registered prerequisites at the time of the run. It does not guarantee that later scheduling, migrations, application startup, or third-party service behavior will succeed. Review warnings with `--verbose`, and rerun the suite after material CR, credential, chart-value, cluster, or service changes.
