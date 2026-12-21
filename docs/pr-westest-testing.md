# PR WESTest testing

[The PR workflow](../.github/workflows/pr-westest.yaml) runs eight local Kind
scenarios against the PR merge commit's operator checkout:

- `local-kind-ingress`
- `local-kind-gateway`
- `local-kind-external`
- `local-kind-oidc-pkce`
- `local-kind-oidc-implicit`
- `local-kind-proxy`
- `local-kind-proxy-auth`
- `local-kind-proxy-tls`

`local-kind-airgap` and `local-kind-airgap-enforce` are temporarily excluded
because mirroring their dependencies hits Docker Hub's anonymous pull limits.

Non-draft PRs targeting `main` run when opened, updated, reopened, or
marked ready for review. New updates or conversion back to draft cancel older
runs. Fork PRs and Dependabot-triggered runs skip these tests.

Setup resolves the latest published stable application version once and passes
that version and its server-manifest digest to every scenario. This keeps the
application consistent across the matrix while testing the local operator.

Each scenario gets an `ubuntu-latest-8-cores` runner, with up to five scenarios
in parallel. The workflow prepares the Grafana plugins required by the
operator Dockerfile, then mounts the checkout read-only
into the public WESTest container pinned by the workflow's `image-tag` input.

The runner [pulls the Kind node through GAR](nightly-westest-testing.md#container-and-chart-versions)
and caches the operator's Go base image from the same mirror. WESTest invokes
`docker build` without build arguments, so the runner tags that local copy
with the name the Dockerfile uses by default.

The shared [runner action](../.github/actions/westest-run/action.yml) passes
`--operator-repo /src/operator` to both `westest config` and `westest run` and
explicitly enables local builds. For the enabled scenarios, WESTest builds the
checkout's Dockerfile, loads that image directly into Kind, and installs a
writable copy of the local chart, including its sibling chart dependencies and
local CRDs.

The shared action retains support for airgap scenarios. WESTest mirrors the
published dependencies, then builds the checkout's operator image and packages
its chart into the temporary test registry. The deployment pulls the PR-built
image and chart from that registry.
The enforce variant also blocks public egress from the Kind nodes. The runner
uses its bundled WSM executable and mounts the work directory at the same
absolute path inside and outside the container so the sibling registry can
read its TLS files. It also sets `XDG_CACHE_HOME` to the shared work directory's
`cache` subdirectory, keeping the targets of Terraform's module symlinks visible
to the host Docker daemon.

Operator artifacts stay within the test environment; the workflow does not
publish them to a release registry. The separate
[nightly workflow](nightly-westest-testing.md) continues to test published charts.

Each scenario has a 60-minute execution budget plus 11 minutes for cancellation
cleanup, within a 90-minute job limit. Failures do not cancel sibling scenarios.
The action retains the usual automatic teardown and uploads only an allowlisted
`summary.json`, identifying the operator checkout by commit SHA. Full logs remain
in Actions; credentials, Terraform state, and kubeconfigs are not uploaded.
