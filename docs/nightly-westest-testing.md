# Nightly WESTest testing

[The nightly workflow](../.github/workflows/nightly.yaml) builds an operator image
and chart on `main`, then tests that chart with the published WESTest container.
Manual runs can select an existing chart with `operator_version` to skip the build.
This input is required on other branches. The daily 07:00
UTC schedule remains commented out until the first cloud runs and cleanup have
been validated.

## Scenarios and branch selection

| Scenario | Where it runs | GitHub environment |
| --- | --- | --- |
| `local-kind-ingress` | Any dispatched branch | None |
| `local-kind-gateway` | Any dispatched branch | None |
| `local-kind-oidc-pkce` | Any dispatched branch | None |
| `local-kind-oidc-implicit` | Any dispatched branch | None |
| `local-kind-proxy` | Any dispatched branch | None |
| `local-kind-external` | Any dispatched branch | None |
| `local-kind-proxy-auth` | Any dispatched branch | None |
| `local-kind-proxy-tls` | Any dispatched branch | None |
| `local-kind-operator-upgrade` | Any dispatched branch | None |
| `aws-eks-s3-irsa` | `refs/heads/main` only | `westest-aws` |
| `aws-eks-s3-pod-identity` | `refs/heads/main` only | `westest-aws` |
| `aws-eks-s3-byob` | `refs/heads/main` only | `westest-aws` |
| `aws-eks-provider-services` | `refs/heads/main` only | `westest-aws` |
| `aws-eks-s3-ingress-nginx` | `refs/heads/main` only | `westest-aws` |

An empty `scenario` input selects all nine local scenarios and, on main, all five AWS
scenarios. A named scenario selects only that scenario. Unsupported names
and attempts to select a cloud scenario on another ref fail during setup. There
is no pull-request trigger for these provisioning tests.

The separate [PR WESTest workflow](pr-westest-testing.md) runs eight local
Kind scenarios against the PR's operator checkout. Its airgap scenarios are
temporarily excluded because dependency mirroring hits Docker Hub's anonymous
pull limits.

The nightly local matrix covers external datastores, authenticated proxy egress, and
TLS-intercepting proxy CA trust alongside the baseline routing and OIDC checks.
`local-kind-app-test-data` is not yet enabled for nightly use.

GCP scenarios are temporarily disabled for both default and named runs while
VPC Service Controls blocks service account impersonation. The nightly build
still uses Google Cloud to publish images and charts.

Local tests use `RUNNER_HEAVY` (default `ubuntu-latest-8-cores`), with up to five
scenarios in parallel. Cloud tests use `RUNNER_LIGHT` (default `ubuntu-latest`),
with up to two scenarios in parallel. A failed scenario does not cancel its
siblings. Runs on the same ref are serialized, and a new dispatch does not cancel
an active run.

## Container and chart versions

The action uses a fixed public image repository. The
[nightly workflow](../.github/workflows/nightly.yaml) pins the WESTest release
with `WESTEST_IMAGE_TAG`.

```text
us-docker.pkg.dev/wandb-production/public/westest/westest:${WESTEST_IMAGE_TAG}
```

To test a different WESTest release, change `WESTEST_IMAGE_TAG` in the workflow.
The action's `image-tag` input accepts Docker tags only; full image references,
repository paths and digest overrides are rejected before credentials are prepared.

The image contains WESTest, its scenarios and Terraform fixtures, Terraform,
Helm, kubectl, Kind, Docker CLI, the AWS and Google Cloud CLIs, the GKE auth plugin,
and the W&B Python CLI. Tests no longer download a release binary or install
these tools on the host. The image is publicly pullable without a GitHub App
installation token.

The host still needs Docker CLI and GNU coreutils `timeout`. The wrapper checks
both before preparing credentials or starting containers and reports a clear
dependency error if either is missing.

The shared [Docker action](../.github/actions/westest-run/action.yml) mounts a
fresh runner-local work directory at `/work`. Local tests also mount the Docker
socket and use host networking so WESTest can reach Kind's API and application
ports. The image entrypoint configures scenario hostnames in its own `/etc/hosts`.
Cloud tests mount their credentials but do not mount the Docker socket or use
host networking.

For ordinary scenarios, both `westest config` and `westest run` receive
`--param operatorVersion=<chart version>`. The operator-upgrade scenario instead
receives `--param fromOperatorVersion=<baseline>` and
`--param toOperatorVersion=<chart version>`, so only its second phase installs
the chart under test. These parameters override scenario phase defaults;
setting only `WESTEST_OPERATOR_CHART_VERSION` would leave scenario-pinned chart
versions in effect.

The upgrade baseline is pinned by `OPERATOR_UPGRADE_FROM_VERSION` in the workflow,
currently `2.0.0-beta.8`. Manual runs can override it with `upgrade_from_version`.
The destination always uses the resolved `chart_version`: either the new build
or the supplied `operator_version`. Identical starting and destination versions
are rejected before starting Docker. The application version remains fixed across
both phases. Advance the baseline through a reviewed change, eventually selecting
a supported stable v2 release; it is not resolved from a moving latest tag.

For example, to test a published beta-to-beta upgrade:

```bash
gh workflow run nightly.yaml --repo wandb/operator --ref main \
  -f scenario=local-kind-operator-upgrade \
  -f upgrade_from_version=2.0.0-beta.8 -f operator_version=2.0.0-beta.9
```

The reusable [nightly build](../.github/workflows/nightly-build.yaml) publishes
only when the nightly workflow calls it on `main`.

- Scheduled runs use `<base>-nightly-<UTC timestamp>`.
- Manual builds default to `<base>-dev-[<dev_tag>-]<UTC timestamp>`. The optional
  label is sanitized, and the `channel` input can select `nightly` instead.
- The image tag and chart version are identical. The image is published under
  `us-docker.pkg.dev/wandb-production/public/wandb/operator`, and the chart under
  `oci://us-docker.pkg.dev/wandb-production/public/wandb/charts/operator`.
- Setting `operator_version` skips the build and tests that published chart.

## Application versions

Operator tests use already released application versions. Setup anonymously lists
tags in `us-docker.pkg.dev/wandb-production/public/wandb/server-manifest` and chooses
the highest semantic version matching exactly `X.Y.Z`. RC, beta, daily, and other
prerelease application builds are not eligible; their validation belongs in Core.
The optional `app_version` dispatch input selects an exact `X.Y.Z` for reproduction,
but that version must also have a published stable server manifest.

Core publishes the stable manifest after its release job succeeds, so the public
manifest is the publication signal. A release becomes eligible when its stable
manifest tag appears. Setup reads the selected manifest and verifies its SHA-256
digest against the registry response before any scenario starts. Registry errors,
missing selected manifests, and digest mismatches fail setup without falling back
to another version.

The resulting version is resolved once and passed as `--param appVersion=<version>`
to both `westest config` and `westest run` for every local and cloud scenario.
The operator-upgrade scenario applies that same version to both phases, holding
the application constant while the operator changes. The setup summary and each
scenario's public summary record the application version and manifest
digest resolved at setup. A fresh workflow run resolves the latest release again;
use `app_version` to reproduce an earlier run's selected version:

```bash
gh workflow run nightly.yaml --repo wandb/operator --ref main \
  -f scenario=local-kind-operator-upgrade \
  -f upgrade_from_version=2.0.0-beta.8 -f operator_version=2.0.0-beta.9 \
  -f app_version=0.85.1
```

Application selection requires no GitHub token, registry credentials, or Core
repository access. It uses the public Registry V2 API directly. The manifest digest
provides the recorded artifact identity; setup does not look up the Core commit.

## Cloud authentication

The cloud test job requests `id-token: write` and selects its GitHub environment
before requesting credentials. The local test job has no cloud credentials.

### AWS

The IRSA and EKS Pod Identity scenarios use workload roles for S3 access.
The BYOB, provider services and ingress-nginx scenarios each create a
dedicated IAM user and access key for their S3 bucket. WESTest removes the key,
inline policy and user during teardown.

All five scenarios keep the control plane and application IP allowlists enabled.
`aws-eks-s3-letsencrypt` stays disabled because its HTTP-01 challenge requires
public access on port 80. The benchmark scenarios are outside the nightly suite.
Each scenario uses its own `WESTEST_CLUSTER_NAME` prefix to avoid collisions
between concurrent runs.

`aws-actions/configure-aws-credentials` assumes
`arn:aws:iam::770934259321:role/WestestGitHubActions` through GitHub OIDC, requesting
a four-hour session. The AWS trust policy checks the repository's `westest-aws`
environment subject and the STS audience. The environment replaces the branch
in the subject, so the matrix, cloud job and Docker wrapper all enforce `main`.

The Docker action writes the temporary access key, secret and session token to a
mode-0600 credentials file under the `Sandbox` profile and mounts it read-only at
`/root/.aws`. WESTest explicitly uses this profile. Credentials are not supplied
as Docker command-line arguments. The action sets:

```text
WESTEST_CLOUD_OPT_IN=1
WESTEST_AWS_PROFILE=Sandbox
WESTEST_AWS_REGION=us-west-2
WESTEST_AWS_IAM_PATH=/westest/
WESTEST_AWS_ROLE_PERMISSIONS_BOUNDARY_ARN=arn:aws:iam::770934259321:policy/WestestWorkloadBoundary
WESTEST_AWS_USER_PERMISSIONS_BOUNDARY_ARN=arn:aws:iam::770934259321:policy/WestestTestUserBoundary
```

The Sandbox exception allows access keys for tagged test users. [WESTest
0.10.2](https://github.com/wandb/westest/releases/tag/v0.10.2) adds the `-s3`
suffix that the CI role requires for users under `/westest/`.

`aws-eks-alb-acm` is paused for both default and named runs until Terraform applies
the [Sandbox KMS permissions](https://github.com/wandb/core/pull/70148) needed to
attach ACM certificates. Only this scenario uses `WESTEST_AWS_ROUTE53_ZONE_ID`
and `WESTEST_AWS_ROUTE53_ZONE_NAME`. They select the existing delegated
`westest-aws.wandb.ml` zone for ACM validation and the ALB hostname.

### GCP (paused)

`google-github-actions/auth` uses the provider
`projects/27586067691/locations/global/workloadIdentityPools/westest-github/providers/github`
to impersonate `westest-ci@playground-111.iam.gserviceaccount.com`. The provider
checks the repository identity, main ref, `westest-gcp` environment, and allowed
event type.

The action's external-account credential file retains its refreshable GitHub
OIDC credential source and service-account impersonation configuration. The
Docker action copies it to a private, read-only mount and sets both
`GOOGLE_APPLICATION_CREDENTIALS` and `CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE` to
the container path. This supports Terraform, gcloud and GKE authentication
throughout provisioning and teardown without passing a short-lived standalone
access token. Tests target `playground-111` in `us-west1` with
`WESTEST_CLOUD_OPT_IN=1`.

The managed-certificate Ingress and both managed-certificate Gateway scenarios
use WESTest's default Cloud DNS zone `westest-gcp` (`westest-gcp.wandb.ml`) in
`playground-111`. That zone must be publicly delegated. The CI identity needs
the existing DNS and Certificate Manager permissions. The Gateway scenarios also
need project IAM read access and permission to grant ExternalDNS `roles/dns.reader`.
The provider-services scenario needs Cloud SQL and Memorystore permissions.
These are declared in
[core's WESTest provisioning permissions](https://github.com/wandb/core/blob/master/terraform/terraform-workspaces/modules/westest-ci/provisioning-permissions.md).
No additional workflow secrets or DNS inputs are required for the default zone.

`WESTEST_LICENSE` is an optional repository/environment secret if a deployment
requires a license; when present it is mounted as a private file. This workflow
adds no required repository secret for cleanup recovery.

## First-run prerequisites and validation

1. Check that the [WESTest CI role and permissions boundaries](https://github.com/wandb/core/tree/main/terraform/terraform-workspaces/modules/westest-ci)
   are applied in AWS Sandbox and that the `westest-aws` GitHub environment
   restricts deployments to main.
2. Confirm the configured runners are available and the repository variable
   `CI_WORKLOAD_IDENTITY_PROVIDER` identifies the operator's Google provider.
3. After merging, dispatch each AWS scenario on main against a published chart.
   Confirm GitHub OIDC login, EKS provisioning, S3 access and teardown for each
   scenario. For static S3 credentials, verify the IAM user and access key are
   removed. Local tests cannot mint the same GitHub identity.
4. Check Sandbox for leftover resources, including the known etcd PVC cleanup
   issue, before enabling the cron.

For example, substitute a published chart for `$CHART_VERSION`:

```bash
gh workflow run nightly.yaml --repo wandb/operator --ref main \
  -f scenario=aws-eks-s3-irsa -f operator_version="$CHART_VERSION"
gh workflow run nightly.yaml --repo wandb/operator --ref main \
  -f scenario=aws-eks-s3-byob -f operator_version="$CHART_VERSION"
```

To test a published chart with a branch's local scenario, supply the chart
version when dispatching that branch.

```bash
gh workflow run nightly.yaml --repo wandb/operator --ref my-branch \
  -f scenario=local-kind-ingress -f operator_version="$CHART_VERSION"
```

## Timeouts, results and cleanup follow-ups

Local runs have a 60-minute execution budget, followed by up to 11 minutes for
WESTest's 10-minute cancellation cleanup. The operator-upgrade scenario gets
90 minutes for its two deployment phases, with the same 11-minute cleanup grace.
Cloud runs have a 75-minute execution budget and 46 minutes for WESTest's
45-minute cancellation cleanup. The wrapper
sends SIGINT first, and preserves the timeout's nonzero exit status. Job limits
are 90 minutes for ordinary local scenarios, 120 minutes for the operator upgrade,
and 180 minutes for cloud scenarios, leaving time for setup and finalization.
Normal success and failure use WESTest's automatic teardown. The always-run
summary step also stops a container whose Docker client was interrupted, allowing
its normal teardown window. Force cancellation or runner loss can still interrupt
cleanup.

The Actions log contains the live WESTest output. Each scenario uploads only an
allowlisted `summary.json`: scenario, provider, image, chart version, application
version, resolved server manifest digest, container name, exit code,
duration when available, and the number of cleanup checkpoints
remaining. Upgrade summaries also record the starting chart version alongside
the destination chart version. The job summary flags remaining checkpoints. The
report job includes both local and cloud outcomes; `WESTEST_SLACK_WEBHOOK` remains
optional for failure notifications.

**Failed cloud cleanup recovery is deferred.** Raw Terraform state, WESTest
checkpoints, kubeconfigs, credential files and run logs are not uploaded from
this public repository. There is no encrypted recovery bundle, recovery secret,
or automated retry after WESTest's normal teardown. Runner-local state disappears
when GitHub deletes the runner. If cleanup fails, use the cloud account's resource
inventory and the run/cluster identifiers in the Actions log to find and clean up
remaining resources; do not assume the absence of a checkpoint proves cleanup
completed after a forced interruption.

Follow-up work includes a secure recovery mechanism for failed teardown and the
etcd PVC cleanup issue observed during local AWS/GCP validation. Keep the cron
disabled until cleanup behavior is acceptable for unattended runs.

Offline wrapper and matrix checks run in the regular PR test workflow:

```bash
python3 -B -m unittest discover -s hack/scripts -p test_nightly_westest.py
```
