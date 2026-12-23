# Conditional engineering handoff

**Jira epic** · [ONPREM-374 — CIS Kubernetes Hardening — Operator v2 and Self-Managed Deployments](https://coreweave.atlassian.net/browse/ONPREM-374) · 21 tasks assigned to Jonathan Meeks

**Discovery epic** · [ONPREM-225](https://coreweave.atlassian.net/browse/ONPREM-225)

| Item | Status | Task | Jira | PR |
| --- | --- | --- | --- | --- |
| [K1](#fix-K1) | DEVELOPED | Set metrics-server Pod seccomp | [ONPREM-353](https://coreweave.atlassian.net/browse/ONPREM-353) | [wsm#177](https://github.com/wandb/wsm/pull/177) |
| [O3](#fix-O3) | OPEN | Harden MOCO controller Pods | [ONPREM-354](https://coreweave.atlassian.net/browse/ONPREM-354) | — |
| [D1](#fix-D1) | OPEN | Isolate MySQL initialization | [ONPREM-355](https://coreweave.atlassian.net/browse/ONPREM-355) | — |
| [D2](#fix-D2) | OPEN | Harden the MySQL Job | [ONPREM-356](https://coreweave.atlassian.net/browse/ONPREM-356) | — |
| [D3](#fix-D3) | OPEN | Mount MySQL connection files | [ONPREM-357](https://coreweave.atlassian.net/browse/ONPREM-357) | — |
| [D4](#fix-D4) | OPEN | Isolate ClickHouse Keeper identity | [ONPREM-358](https://coreweave.atlassian.net/browse/ONPREM-358) | — |
| [D5](#fix-D5) | OPEN | Isolate Redis identity | [ONPREM-359](https://coreweave.atlassian.net/browse/ONPREM-359) | — |
| [D6](#fix-D6) | OPEN | Isolate SeaweedFS identity | [ONPREM-360](https://coreweave.atlassian.net/browse/ONPREM-360) | — |
| [T1](#fix-T1) | OPEN | Give collectors distinct identities | [ONPREM-361](https://coreweave.atlassian.net/browse/ONPREM-361) | — |
| [T2](#fix-T2) | OPEN | Set log-agent Pod seccomp | [ONPREM-362](https://coreweave.atlassian.net/browse/ONPREM-362) | — |
| [T4](#fix-T4) | OPEN | Harden Victoria containers | [ONPREM-363](https://coreweave.atlassian.net/browse/ONPREM-363) | — |
| [T5](#fix-T5) | OPEN | Test non-root Victoria images | [ONPREM-364](https://coreweave.atlassian.net/browse/ONPREM-364) | — |
| [T6](#fix-T6) | OPEN | Replace the API proxy scrape | [ONPREM-365](https://coreweave.atlassian.net/browse/ONPREM-365) | — |
| [T7](#fix-T7) | OPEN | Separate telemetry token consumers | [ONPREM-366](https://coreweave.atlassian.net/browse/ONPREM-366) | — |
| [T8](#fix-T8) | OPEN | Declare non-root reload helpers | [ONPREM-367](https://coreweave.atlassian.net/browse/ONPREM-367) | — |
| [A1](#fix-A1) | OPEN | Opt out of unused tokens | [ONPREM-368](https://coreweave.atlassian.net/browse/ONPREM-368) | — |
| [A2](#fix-A2) | OPEN | Declare non-root application templates | [ONPREM-369](https://coreweave.atlassian.net/browse/ONPREM-369) | — |
| [A3](#fix-A3) | OPEN | Move application Secrets to files | [ONPREM-370](https://coreweave.atlassian.net/browse/ONPREM-370) | — |
| [A5](#fix-A5) | OPEN | Require non-root Watchtower startup | [ONPREM-371](https://coreweave.atlassian.net/browse/ONPREM-371) | — |
| [W1](#fix-W1) | OPEN | Remove only unused Secret watches | [ONPREM-372](https://coreweave.atlassian.net/browse/ONPREM-372) | — |
| [W2](#fix-W2) | OPEN | Make the API token projection explicit | [ONPREM-373](https://coreweave.atlassian.net/browse/ONPREM-373) | — |

CIS Kubernetes 2.1.0 · onprem-op-v2-kind v02 · wsm-2.0.0-beta10-20261223-143528 · kind-wandb · [RFC v01](rfc.md) · [Profile](profile.json) · [Consolidation](../consolidated-v01/consolidated.md)

Grouped by component type. The analysis uses the saved snapshot, release sources and offline handler tests. No cluster tests, changes, approvals or exemption decisions were made.

21 independently testable options. [Full analysis](deployment-analysis-v02.md) · [Run inventory](../_run.md)

[Watchtower dependencies, release comparison and test results](deployment-analysis-v02.md#watchtower-check)

**Source baseline** · WSM 19f5509 [defaults to beta.10](../../../../../../../../../wsm/cmd/wsm/deploy_v2.go). The [operator Pod](../5.2.7/results/pods.json) at `$.items[19].spec.containers[0].image` reports 2.0.0-beta.10 and [api](../5.2.7/results/pods.json) at `$.items[24].spec.containers[0].image` reports 0.86.0. Source paths open the sibling checkouts. Read operator files at `v2.0.0-beta.10` (b8ac4b5b) and core at `server/v0.86.0` (9fa63aea8ec) with git show for release behavior. Image labels are version clues, without a verified source-to-image attestation.

The operator checkout 9067529b is 23 commits later. Its telemetry chart adds a second proxy consumer for volume metrics and changes VictoriaLogs and VictoriaTraces image versions. Repeat compatibility checks on the target branch. The beta.10 MySQL, application Pod and account builders remain unchanged in the inspected checkout. WSM can reuse shared controllers. A matching name or image does not establish installation ownership.

**Without human follow-up** covers the stated technical change only. **Yes** means a bounded change can be built and tested from known inputs. **Partially** means a testable portion exists, but compatibility, ownership or a remaining decision limits closure. **No** means configuration alone cannot settle the item safely. No rating authorizes a rollout.

**Success** estimates whether the change addresses the cited technical condition. **Breakage** estimates whether making that change would disrupt existing behavior. HIGH means direct evidence or a strong dependency, MEDIUM means plausible with material uncertainty, LOW means little supporting evidence and UNKNOWN means the available facts cannot support a prediction. These are independent qualitative judgments. A workload change cannot establish cluster admission enforcement. Rows asking for a judgment retain that question even when a related field can be changed.

## Test boundaries

Use an isolated installation matching the captured versions, take a baseline, change one generator at a time and compare rendered resources with the reconciled Pods after restart. Retain the manifest diff, relevant test results and observed before/after behavior. Stop if the target cannot be matched, if a controller ignores a setting, if functionality degrades or if the next step requires a policy choice. Never change customer-owned infrastructure, shared releases, stored evidence or the running assessment cluster.

For K1, limit changes to the metrics-server patch installed directly by WSM. For controller options, split each independently managed kind and image into separate test runs. For T6, qualify a replacement route only. For A1 and A3, work only on verified non-clients or supported file readers and stop at an unresolved application contract.

## Kind and cluster services

<a id="fix-K1"></a>
### K1 · Set metrics-server Pod seccomp

**Jira task** · [ONPREM-353](https://coreweave.atlassian.net/browse/ONPREM-353)

**Status — Passed local testing on 2026-12-23.** Pending merge of [WSM PR #177](https://github.com/wandb/wsm/pull/177).

On `kind-wandb`, the metrics-server Deployment template and running Pod both declared `RuntimeDefault` at the Pod and container levels. The Deployment was 1/1 ready, and the node and Pod metrics APIs returned live CPU and memory samples.

**CIS 5.6.2** · Without human follow-up **Yes**

Extend the Kind metrics-server patch to set spec.template.spec.securityContext.seccompProfile.type to RuntimeDefault. Keep the existing container declaration.

**Success HIGH** — The existing container already specifies RuntimeDefault and the WSM patch can set the missing Pod field directly.

**Breakage LOW** — The effective container profile should stay the same.

**Verification** — Recreate Kind, verify the Pod field and compare metrics API availability and resource samples.

**Source** · [wsm/pkg/kind/kind.go](../../../../../../../../../wsm/pkg/kind/kind.go)

| CIS and RFC row | Component | Observed configuration or open issue | Capture and JSON path |
|---|---|---|---|
| [5.6.2 · Q54.05](rfc-5.6.2.md#Q54) | kube-system | kube-system/metrics-server-8c9bcf5f5-9n88n · Pod profile omitted · metrics-server {'type': 'RuntimeDefault'} | [pods.json](../5.6.2/results/pods.json) `$.items[12]` · [review.json](../5.6.2/results/review.json) `$.rows[12]` |

## Operator and controllers

<a id="fix-O3"></a>
### O3 · Harden MOCO controller Pods

**Jira task** · [ONPREM-354](https://coreweave.atlassian.net/browse/ONPREM-354)

**CIS 5.2.8, 5.2.9, 5.6.2, 5.6.3** · Without human follow-up **Partially**

Use a supported MOCO chart version or maintained overlay to set Pod RuntimeDefault and drop ALL in both replicas. Check the pinned subchart before adding values.

**Success MEDIUM** — The two replicas share one deployment but the exposure of these fields is uncertain.

**Breakage MEDIUM** — The controller serves admission and coordinates database lifecycle operations.

**Verification** — Check rendered fields, leader failover, webhook admission, database creation and backup.

**Source** · [operator/deploy/operator/Chart.yaml](../../../../../../../../../operator/deploy/operator/Chart.yaml) · [operator/deploy/operator/values.yaml](../../../../../../../../../operator/deploy/operator/values.yaml)

| CIS and RFC row | Component | Observed configuration or open issue | Capture and JSON path |
|---|---|---|---|
| [5.2.8 · Q35.15](rfc-5.2.8.md#Q35) | wandb-operators | wandb-operators/moco-controller-6556cf8b7-8mvs9 / moco-controller · add none, drop none | [pods.json](../5.2.8/results/pods.json) `$.items[15]` · [observations.json](../5.2.8/results/observations.json) `$.rows[15]` |
| [5.2.8 · Q35.16](rfc-5.2.8.md#Q35) | wandb-operators | wandb-operators/moco-controller-6556cf8b7-cwwh2 / moco-controller · add none, drop none | [pods.json](../5.2.8/results/pods.json) `$.items[16]` · [observations.json](../5.2.8/results/observations.json) `$.rows[16]` |
| [5.2.9 · Q37.17](rfc-5.2.9.md#Q37) | wandb-operators | wandb-operators/moco-controller-6556cf8b7-8mvs9 / moco-controller · add none, drop none | [pods.json](../5.2.9/results/pods.json) `$.items[15]` · [observations.json](../5.2.9/results/observations.json) `$.rows[15]` |
| [5.2.9 · Q37.18](rfc-5.2.9.md#Q37) | wandb-operators | wandb-operators/moco-controller-6556cf8b7-cwwh2 / moco-controller · add none, drop none | [pods.json](../5.2.9/results/pods.json) `$.items[16]` · [observations.json](../5.2.9/results/observations.json) `$.rows[16]` |
| [5.6.2 · Q54.15](rfc-5.6.2.md#Q54) | wandb-operators | wandb-operators/moco-controller-6556cf8b7-8mvs9 · Pod profile omitted · moco-controller omitted | [pods.json](../5.6.2/results/pods.json) `$.items[15]` · [review.json](../5.6.2/results/review.json) `$.rows[15]` |
| [5.6.2 · Q54.16](rfc-5.6.2.md#Q54) | wandb-operators | wandb-operators/moco-controller-6556cf8b7-cwwh2 · Pod profile omitted · moco-controller omitted | [pods.json](../5.6.2/results/pods.json) `$.items[16]` · [review.json](../5.6.2/results/review.json) `$.rows[16]` |
| [5.6.3 · Q55.52](rfc-5.6.3.md#Q55) | wandb-operators | wandb-operators/moco-controller-6556cf8b7-8mvs9 · Pod {"runAsNonRoot":true} · moco-controller {"allowPrivilegeEscalation":false,"readOnlyRootFilesystem":true} | [pods.json](../5.6.3/results/pods.json) `$.items[15]` · [review.json](../5.6.3/results/review.json) `$.rows[15]` |
| [5.6.3 · Q55.53](rfc-5.6.3.md#Q55) | wandb-operators | wandb-operators/moco-controller-6556cf8b7-cwwh2 · Pod {"runAsNonRoot":true} · moco-controller {"allowPrivilegeEscalation":false,"readOnlyRootFilesystem":true} | [pods.json](../5.6.3/results/pods.json) `$.items[16]` · [review.json](../5.6.3/results/review.json) `$.rows[16]` |

## Managed databases and storage

<a id="fix-D1"></a>
### D1 · Isolate MySQL initialization

**Jira task** · [ONPREM-355](https://coreweave.atlassian.net/browse/ONPREM-355)

**CIS 5.1.5, 5.1.6** · Without human follow-up **Yes**

Create a dedicated unbound ServiceAccount before creating the moco-init Job, set serviceAccountName and disable automount on both. Preserve the direct imagePullSecrets and connection Secret references.

**Success HIGH** — The operator builds this Job directly before the shared W&B account exists.

**Breakage LOW** — The command uses a MySQL connection and no Kubernetes API call.

**Verification** — Test a clean private-registry install, Job completion, retry and upgrade without patching an immutable Job.

**Source** · [operator/internal/controller/reconciler/mysql.go](../../../../../../../../../operator/internal/controller/reconciler/mysql.go)

| CIS and RFC row | Component | Observed configuration or open issue | Capture and JSON path |
|---|---|---|---|
| [5.1.5 · Q08.08](rfc-5.1.5.md#Q08) | wandb | wandb/wandb-mysql-moco-init-9sk5g · account default, automount omitted | [pods.json](../5.1.5/results/pods.json) `$.items[48]` |
| [5.1.6 · Q09.97](rfc-5.1.6.md#Q09) | wandb · pods | wandb/wandb-mysql-moco-init-9sk5g · override omitted, account default, joined setting unknown, projections token | [pods.json](../5.1.6/results/pods.json) `$.items[48]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].pods[25]` |

<a id="fix-D2"></a>
### D2 · Harden the MySQL Job

**Jira task** · [ONPREM-356](https://coreweave.atlassian.net/browse/ONPREM-356)

The [moco-init status](../5.2.7/results/pods.json) at `$.items[48].status.containerStatuses[0].user.linux.uid` reports 10000.

**CIS 5.2.6, 5.2.7, 5.2.8, 5.2.9, 5.6.2, 5.6.3** · Without human follow-up **Yes**

Set Pod RuntimeDefault and runAsNonRoot, disallow escalation and drop ALL on moco-init. Keep the image’s observed UID 10000.

**Success HIGH** — The generator directly controls the PodSpec and status already reports a nonzero UID.

**Breakage LOW** — The shell and database client use a network connection without an observed privileged operation.

**Verification** — Confirm the image declares a numeric nonzero user, then bootstrap and repeat the idempotent database creation.

**Source** · [operator/internal/controller/reconciler/mysql.go](../../../../../../../../../operator/internal/controller/reconciler/mysql.go)

| CIS and RFC row | Component | Observed configuration or open issue | Capture and JSON path |
|---|---|---|---|
| [5.2.6 · Q29.18](rfc-5.2.6.md#Q29) | wandb · Job | wandb/wandb-mysql-moco-init / moco-init · allowPrivilegeEscalation omitted, privileged omitted, estimate unknown | [jobs.json](../5.2.6/results/jobs.json) `$.items[0]` · [observations.json](../5.2.6/results/observations.json) `$.rows[192]` |
| [5.2.6 · Q29.25](rfc-5.2.6.md#Q29) | wandb · Pod | wandb/wandb-mysql-moco-init-9sk5g / moco-init · allowPrivilegeEscalation omitted, privileged omitted, estimate unknown | [pods.json](../5.2.6/results/pods.json) `$.items[48]` · [observations.json](../5.2.6/results/observations.json) `$.rows[59]` |
| [5.2.7 · Q33.30](rfc-5.2.7.md#Q33) | wandb · Job | wandb/wandb-mysql-moco-init / moco-init · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [jobs.json](../5.2.7/results/jobs.json) `$.items[0]` · [observations.json](../5.2.7/results/observations.json) `$.rows[192]` |
| [5.2.8 · Q35.14](rfc-5.2.8.md#Q35) | wandb | wandb/wandb-mysql-moco-init-9sk5g / moco-init · add none, drop none | [pods.json](../5.2.8/results/pods.json) `$.items[48]` · [observations.json](../5.2.8/results/observations.json) `$.rows[59]` |
| [5.2.9 · Q37.16](rfc-5.2.9.md#Q37) | wandb | wandb/wandb-mysql-moco-init-9sk5g / moco-init · add none, drop none | [pods.json](../5.2.9/results/pods.json) `$.items[48]` · [observations.json](../5.2.9/results/observations.json) `$.rows[59]` |
| [5.6.2 · Q54.14](rfc-5.6.2.md#Q54) | wandb | wandb/wandb-mysql-moco-init-9sk5g · Pod profile omitted · moco-init omitted | [pods.json](../5.6.2/results/pods.json) `$.items[48]` · [review.json](../5.6.2/results/review.json) `$.rows[48]` |
| [5.6.3 · Q55.41](rfc-5.6.3.md#Q55) | wandb | wandb/wandb-mysql-moco-init-9sk5g · Pod {} · moco-init absent | [pods.json](../5.6.3/results/pods.json) `$.items[48]` · [review.json](../5.6.3/results/review.json) `$.rows[48]` |

<a id="fix-D3"></a>
### D3 · Mount MySQL connection files

**Jira task** · [ONPREM-357](https://coreweave.atlassian.net/browse/ONPREM-357)

**CIS 5.4.1** · Without human follow-up **Yes**

Mount the five connection keys as read-only files and update mysqlCmd to consume them together. Use a protected client option file for credentials and validate the database identifier.

**Success HIGH** — The initialization command and all five inputs are defined in the same Job builder.

**Breakage MEDIUM** — Incorrect quoting, permissions or option-file encoding could prevent first install.

**Verification** — Use synthetic passwords with special characters, verify database creation and ensure credentials stay out of arguments and logs.

**Source** · [operator/internal/controller/reconciler/mysql.go](../../../../../../../../../operator/internal/controller/reconciler/mysql.go)

**WILL CAUSE BREAKAGE** if applied alone — Deleting the five MYSQL_* environment bindings without updating mysqlCmd removes the inputs used to select and create the intended database. See mysql.go lines 375–418.

| CIS and RFC row | Component | Observed configuration or open issue | Capture and JSON path |
|---|---|---|---|
| [5.4.1 · Q44.56](rfc-5.4.1.md#Q44) | wandb · Job | wandb/wandb-mysql-moco-init / moco-init · Secret wandb-mysql-connection via env (5 references) · mounted Secrets on workload none | [jobs.json](../5.4.1/results/jobs.json) `$.items[0]` · [review.json](../5.4.1/results/review.json) `$.rows[157]` |
| [5.4.1 · Q44.101](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/wandb-mysql-moco-init-9sk5g / moco-init · Secret wandb-mysql-connection via env (5 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[48]` · [review.json](../5.4.1/results/review.json) `$.rows[48]` |

<a id="fix-D4"></a>
### D4 · Isolate ClickHouse Keeper identity

**Jira task** · [ONPREM-358](https://coreweave.atlassian.net/browse/ONPREM-358)

**CIS 5.1.5, 5.1.6** · Without human follow-up **Partially**

Give ClickHouse Keeper a dedicated unbound account with automount disabled. Pass it through the reconciled vendor spec where supported and preserve registry credentials.

**Success MEDIUM** — The live workload uses default but the vendor controller may override or omit these fields.

**Breakage MEDIUM** — Inherited pull secrets, sidecars or identity integrations can depend on the original account.

**Verification** — Check vendor schema and regenerated Pods, pull from a private registry and verify readiness, writes, failover and restore.

**Source** · [operator/internal/controller/infra/managed/clickhouse/altinity/keeper/spec.go](../../../../../../../../../operator/internal/controller/infra/managed/clickhouse/altinity/keeper/spec.go)

| CIS and RFC row | Component | Observed configuration or open issue | Capture and JSON path |
|---|---|---|---|
| [5.1.5 · Q08.05](rfc-5.1.5.md#Q08) | wandb | wandb/chk-wandb-chk-default-0-0-0 · account default, automount omitted | [pods.json](../5.1.5/results/pods.json) `$.items[26]` |
| [5.1.6 · Q09.81](rfc-5.1.6.md#Q09) | wandb · pods | wandb/chk-wandb-chk-default-0-0-0 · override omitted, account default, joined setting unknown, projections token | [pods.json](../5.1.6/results/pods.json) `$.items[26]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].pods[3]` |

<a id="fix-D5"></a>
### D5 · Isolate Redis identity

**Jira task** · [ONPREM-359](https://coreweave.atlassian.net/browse/ONPREM-359)

**CIS 5.1.5, 5.1.6** · Without human follow-up **Partially**

Give Redis a dedicated unbound account with automount disabled. Pass it through the reconciled vendor spec where supported and preserve registry credentials.

**Success MEDIUM** — The live workload uses default but the vendor controller may override or omit these fields.

**Breakage MEDIUM** — Inherited pull secrets, sidecars or identity integrations can depend on the original account.

**Verification** — Check vendor schema and regenerated Pods, pull from a private registry and verify readiness, writes, failover and restore.

**Source** · [operator/internal/controller/infra/managed/redis/opstree/spec.go](../../../../../../../../../operator/internal/controller/infra/managed/redis/opstree/spec.go)

| CIS and RFC row | Component | Observed configuration or open issue | Capture and JSON path |
|---|---|---|---|
| [5.1.5 · Q08.09](rfc-5.1.5.md#Q08) | wandb | wandb/wandb-redis-0 · account default, automount omitted | [pods.json](../5.1.5/results/pods.json) `$.items[49]` |
| [5.1.6 · Q09.98](rfc-5.1.6.md#Q09) | wandb · pods | wandb/wandb-redis-0 · override omitted, account default, joined setting unknown, projections token | [pods.json](../5.1.6/results/pods.json) `$.items[49]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].pods[26]` |

<a id="fix-D6"></a>
### D6 · Isolate SeaweedFS identity

**Jira task** · [ONPREM-360](https://coreweave.atlassian.net/browse/ONPREM-360)

**CIS 5.1.5, 5.1.6** · Without human follow-up **Partially**

Give SeaweedFS a dedicated unbound account with automount disabled. Pass it through the reconciled vendor spec where supported and preserve registry credentials.

**Success MEDIUM** — The live workload uses default but the vendor controller may override or omit these fields.

**Breakage MEDIUM** — Inherited pull secrets, sidecars or identity integrations can depend on the original account.

**Verification** — Check vendor schema and regenerated Pods, pull from a private registry and verify readiness, writes, failover and restore.

**Source** · [operator/internal/controller/infra/managed/objectstore/seaweedfs/spec.go](../../../../../../../../../operator/internal/controller/infra/managed/objectstore/seaweedfs/spec.go)

| CIS and RFC row | Component | Observed configuration or open issue | Capture and JSON path |
|---|---|---|---|
| [5.1.5 · Q08.10](rfc-5.1.5.md#Q08) | wandb | wandb/wandb-seaweedfs-filer-0 · account default, automount omitted | [pods.json](../5.1.5/results/pods.json) `$.items[50]` |
| [5.1.5 · Q08.11](rfc-5.1.5.md#Q08) | wandb | wandb/wandb-seaweedfs-master-0 · account default, automount omitted | [pods.json](../5.1.5/results/pods.json) `$.items[51]` |
| [5.1.5 · Q08.12](rfc-5.1.5.md#Q08) | wandb | wandb/wandb-seaweedfs-s3-f7f6b95c9-pxln7 · account default, automount omitted | [pods.json](../5.1.5/results/pods.json) `$.items[52]` |
| [5.1.5 · Q08.13](rfc-5.1.5.md#Q08) | wandb | wandb/wandb-seaweedfs-volume-0 · account default, automount omitted | [pods.json](../5.1.5/results/pods.json) `$.items[53]` |
| [5.1.6 · Q09.99](rfc-5.1.6.md#Q09) | wandb · pods | wandb/wandb-seaweedfs-filer-0 · override omitted, account default, joined setting unknown, projections token | [pods.json](../5.1.6/results/pods.json) `$.items[50]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].pods[27]` |
| [5.1.6 · Q09.100](rfc-5.1.6.md#Q09) | wandb · pods | wandb/wandb-seaweedfs-master-0 · override omitted, account default, joined setting unknown, projections token | [pods.json](../5.1.6/results/pods.json) `$.items[51]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].pods[28]` |
| [5.1.6 · Q09.101](rfc-5.1.6.md#Q09) | wandb · pods | wandb/wandb-seaweedfs-s3-f7f6b95c9-pxln7 · override omitted, account default, joined setting unknown, projections token | [pods.json](../5.1.6/results/pods.json) `$.items[52]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].pods[29]` |
| [5.1.6 · Q09.102](rfc-5.1.6.md#Q09) | wandb · pods | wandb/wandb-seaweedfs-volume-0 · override omitted, account default, joined setting unknown, projections token | [pods.json](../5.1.6/results/pods.json) `$.items[53]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].pods[30]` |

## Observability

<a id="fix-T1"></a>
### T1 · Give collectors distinct identities

**Jira task** · [ONPREM-361](https://coreweave.atlassian.net/browse/ONPREM-361)

**CIS 5.1.5, 5.1.6** · Without human follow-up **Yes**

Generate dedicated accounts for the OTLP gateway and log agent, with automount disabled on accounts and Pods. Retain the log agent’s existing false setting.

**Success HIGH** — The chart owns both templates and the log agent already runs without an automatic token.

**Breakage LOW** — The gateway configuration must still resolve its exporters and pull credentials.

**Verification** — Verify account creation order, image pulls, OTLP delivery and log ingestion after restart.

**Source** · [operator/deploy/telemetry/templates/telemetry-otlp-gateway.yaml](../../../../../../../../../operator/deploy/telemetry/templates/telemetry-otlp-gateway.yaml)

| CIS and RFC row | Component | Observed configuration or open issue | Capture and JSON path |
|---|---|---|---|
| [5.1.5 · Q08.06](rfc-5.1.5.md#Q08) | wandb | wandb/victoria-log-agent-46pxt · account default, automount false | [pods.json](../5.1.5/results/pods.json) `$.items[36]` |
| [5.1.5 · Q08.07](rfc-5.1.5.md#Q08) | wandb | wandb/victoria-otlp-gateway-dc856d756-r6bj7 · account default, automount omitted | [pods.json](../5.1.5/results/pods.json) `$.items[37]` |
| [5.1.6 · Q09.91](rfc-5.1.6.md#Q09) | wandb · pods | wandb/victoria-otlp-gateway-dc856d756-r6bj7 · override omitted, account default, joined setting unknown, projections token | [pods.json](../5.1.6/results/pods.json) `$.items[37]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].pods[14]` |

<a id="fix-T2"></a>
### T2 · Set log-agent Pod seccomp

**Jira task** · [ONPREM-362](https://coreweave.atlassian.net/browse/ONPREM-362)

**CIS 5.6.2, 5.6.3** · Without human follow-up **Yes**

Declare RuntimeDefault on the DaemonSet Pod while preserving the current UID, read-only log input and writable cursor directory.

**Success HIGH** — The directly rendered Pod lacks the field and needs no vendor schema change.

**Breakage LOW** — The expected file and network operations have no identified custom profile requirement.

**Verification** — Check every node, rotate logs and confirm cursor recovery and delivery.

**Source** · [operator/deploy/telemetry/templates/telemetry-otlp-gateway.yaml](../../../../../../../../../operator/deploy/telemetry/templates/telemetry-otlp-gateway.yaml)

| CIS and RFC row | Component | Observed configuration or open issue | Capture and JSON path |
|---|---|---|---|
| [5.6.2 · Q54.08](rfc-5.6.2.md#Q54) | wandb | wandb/victoria-log-agent-46pxt · Pod profile omitted · otel-collector omitted | [pods.json](../5.6.2/results/pods.json) `$.items[36]` · [review.json](../5.6.2/results/review.json) `$.rows[36]` |
| [5.6.3 · Q55.29](rfc-5.6.3.md#Q55) | wandb | wandb/victoria-log-agent-46pxt · Pod {} · otel-collector {"allowPrivilegeEscalation":false,"capabilities":{"drop":["ALL"]},"readOnlyRootFilesystem":true,"runAsUser":0} | [pods.json](../5.6.3/results/pods.json) `$.items[36]` · [review.json](../5.6.3/results/review.json) `$.rows[36]` |

<a id="fix-T4"></a>
### T4 · Harden Victoria containers

**Jira task** · [ONPREM-363](https://coreweave.atlassian.net/browse/ONPREM-363)

**CIS 5.2.6, 5.2.8, 5.2.9, 5.6.2, 5.6.3** · Without human follow-up **Partially**

Set Pod RuntimeDefault, disable escalation and drop ALL through the pinned Victoria custom resources or supported operator defaults. Include config-init and config-reloader, keeping their identities separate.

**Success MEDIUM** — The chart supplies four resource specs but the vendor operator generates the final Pods.

**Breakage MEDIUM** — Generated helpers and storage processes can require permissions that the parent CR does not express.

**Verification** — Verify every generated container, reload configuration, ingest and query metrics, logs and traces after restart.

**Source** · [operator/deploy/telemetry/templates/telemetry-victoria-core.yaml](../../../../../../../../../operator/deploy/telemetry/templates/telemetry-victoria-core.yaml) · [operator/deploy/operator/values.yaml](../../../../../../../../../operator/deploy/operator/values.yaml)

| CIS and RFC row | Component | Observed configuration or open issue | Capture and JSON path |
|---|---|---|---|
| [5.2.6 · Q29.12](rfc-5.2.6.md#Q29) | wandb · Deployment | wandb/vlsingle-victoria-logs / vlsingle · allowPrivilegeEscalation omitted, privileged omitted, estimate unknown | [deployments.json](../5.2.6/results/deployments.json) `$.items[26]` · [observations.json](../5.2.6/results/observations.json) `$.rows[101]` |
| [5.2.6 · Q29.13](rfc-5.2.6.md#Q29) | wandb · Deployment | wandb/vmagent-victoria-agent / vmagent · allowPrivilegeEscalation omitted, privileged omitted, estimate unknown | [deployments.json](../5.2.6/results/deployments.json) `$.items[27]` · [observations.json](../5.2.6/results/observations.json) `$.rows[102]` |
| [5.2.6 · Q29.14](rfc-5.2.6.md#Q29) | wandb · Deployment | wandb/vmagent-victoria-agent / config-reloader · allowPrivilegeEscalation omitted, privileged omitted, estimate unknown | [deployments.json](../5.2.6/results/deployments.json) `$.items[27]` · [observations.json](../5.2.6/results/observations.json) `$.rows[103]` |
| [5.2.6 · Q29.15](rfc-5.2.6.md#Q29) | wandb · Deployment | wandb/vmagent-victoria-agent / config-init · allowPrivilegeEscalation omitted, privileged omitted, estimate unknown | [deployments.json](../5.2.6/results/deployments.json) `$.items[27]` · [observations.json](../5.2.6/results/observations.json) `$.rows[104]` |
| [5.2.6 · Q29.16](rfc-5.2.6.md#Q29) | wandb · Deployment | wandb/vmsingle-victoria-instance / vmsingle · allowPrivilegeEscalation omitted, privileged omitted, estimate unknown | [deployments.json](../5.2.6/results/deployments.json) `$.items[28]` · [observations.json](../5.2.6/results/observations.json) `$.rows[105]` |
| [5.2.6 · Q29.17](rfc-5.2.6.md#Q29) | wandb · Deployment | wandb/vtsingle-victoria-traces / vtsingle · allowPrivilegeEscalation omitted, privileged omitted, estimate unknown | [deployments.json](../5.2.6/results/deployments.json) `$.items[29]` · [observations.json](../5.2.6/results/observations.json) `$.rows[106]` |
| [5.2.6 · Q29.19](rfc-5.2.6.md#Q29) | wandb · Pod | wandb/vlsingle-victoria-logs-7866bd8545-fl8fd / vlsingle · allowPrivilegeEscalation omitted, privileged omitted, estimate unknown | [pods.json](../5.2.6/results/pods.json) `$.items[38]` · [observations.json](../5.2.6/results/observations.json) `$.rows[46]` |
| [5.2.6 · Q29.20](rfc-5.2.6.md#Q29) | wandb · Pod | wandb/vmagent-victoria-agent-795c865f78-jlfpm / vmagent · allowPrivilegeEscalation omitted, privileged omitted, estimate unknown | [pods.json](../5.2.6/results/pods.json) `$.items[39]` · [observations.json](../5.2.6/results/observations.json) `$.rows[47]` |
| [5.2.6 · Q29.21](rfc-5.2.6.md#Q29) | wandb · Pod | wandb/vmagent-victoria-agent-795c865f78-jlfpm / config-reloader · allowPrivilegeEscalation omitted, privileged omitted, estimate unknown | [pods.json](../5.2.6/results/pods.json) `$.items[39]` · [observations.json](../5.2.6/results/observations.json) `$.rows[48]` |
| [5.2.6 · Q29.22](rfc-5.2.6.md#Q29) | wandb · Pod | wandb/vmagent-victoria-agent-795c865f78-jlfpm / config-init · allowPrivilegeEscalation omitted, privileged omitted, estimate unknown | [pods.json](../5.2.6/results/pods.json) `$.items[39]` · [observations.json](../5.2.6/results/observations.json) `$.rows[49]` |
| [5.2.6 · Q29.23](rfc-5.2.6.md#Q29) | wandb · Pod | wandb/vmsingle-victoria-instance-5cd7678bc7-zjfjz / vmsingle · allowPrivilegeEscalation omitted, privileged omitted, estimate unknown | [pods.json](../5.2.6/results/pods.json) `$.items[40]` · [observations.json](../5.2.6/results/observations.json) `$.rows[50]` |
| [5.2.6 · Q29.24](rfc-5.2.6.md#Q29) | wandb · Pod | wandb/vtsingle-victoria-traces-7666bf4c7c-4g7vs / vtsingle · allowPrivilegeEscalation omitted, privileged omitted, estimate unknown | [pods.json](../5.2.6/results/pods.json) `$.items[41]` · [observations.json](../5.2.6/results/observations.json) `$.rows[51]` |
| [5.2.6 · Q29.26](rfc-5.2.6.md#Q29) | wandb · ReplicaSet | wandb/vlsingle-victoria-logs-7866bd8545 / vlsingle · allowPrivilegeEscalation omitted, privileged omitted, estimate unknown | [replicasets.json](../5.2.6/results/replicasets.json) `$.items[33]` · [observations.json](../5.2.6/results/observations.json) `$.rows[171]` |
| [5.2.6 · Q29.27](rfc-5.2.6.md#Q29) | wandb · ReplicaSet | wandb/vmagent-victoria-agent-795c865f78 / vmagent · allowPrivilegeEscalation omitted, privileged omitted, estimate unknown | [replicasets.json](../5.2.6/results/replicasets.json) `$.items[34]` · [observations.json](../5.2.6/results/observations.json) `$.rows[172]` |
| [5.2.6 · Q29.28](rfc-5.2.6.md#Q29) | wandb · ReplicaSet | wandb/vmagent-victoria-agent-795c865f78 / config-reloader · allowPrivilegeEscalation omitted, privileged omitted, estimate unknown | [replicasets.json](../5.2.6/results/replicasets.json) `$.items[34]` · [observations.json](../5.2.6/results/observations.json) `$.rows[173]` |
| [5.2.6 · Q29.29](rfc-5.2.6.md#Q29) | wandb · ReplicaSet | wandb/vmagent-victoria-agent-795c865f78 / config-init · allowPrivilegeEscalation omitted, privileged omitted, estimate unknown | [replicasets.json](../5.2.6/results/replicasets.json) `$.items[34]` · [observations.json](../5.2.6/results/observations.json) `$.rows[174]` |
| [5.2.6 · Q29.30](rfc-5.2.6.md#Q29) | wandb · ReplicaSet | wandb/vmsingle-victoria-instance-5cd7678bc7 / vmsingle · allowPrivilegeEscalation omitted, privileged omitted, estimate unknown | [replicasets.json](../5.2.6/results/replicasets.json) `$.items[35]` · [observations.json](../5.2.6/results/observations.json) `$.rows[175]` |
| [5.2.6 · Q29.31](rfc-5.2.6.md#Q29) | wandb · ReplicaSet | wandb/vtsingle-victoria-traces-7666bf4c7c / vtsingle · allowPrivilegeEscalation omitted, privileged omitted, estimate unknown | [replicasets.json](../5.2.6/results/replicasets.json) `$.items[36]` · [observations.json](../5.2.6/results/observations.json) `$.rows[176]` |
| [5.2.8 · Q35.08](rfc-5.2.8.md#Q35) | wandb | wandb/vlsingle-victoria-logs-7866bd8545-fl8fd / vlsingle · add none, drop none | [pods.json](../5.2.8/results/pods.json) `$.items[38]` · [observations.json](../5.2.8/results/observations.json) `$.rows[46]` |
| [5.2.8 · Q35.09](rfc-5.2.8.md#Q35) | wandb | wandb/vmagent-victoria-agent-795c865f78-jlfpm / vmagent · add none, drop none | [pods.json](../5.2.8/results/pods.json) `$.items[39]` · [observations.json](../5.2.8/results/observations.json) `$.rows[47]` |
| [5.2.8 · Q35.10](rfc-5.2.8.md#Q35) | wandb | wandb/vmagent-victoria-agent-795c865f78-jlfpm / config-reloader · add none, drop none | [pods.json](../5.2.8/results/pods.json) `$.items[39]` · [observations.json](../5.2.8/results/observations.json) `$.rows[48]` |
| [5.2.8 · Q35.11](rfc-5.2.8.md#Q35) | wandb | wandb/vmagent-victoria-agent-795c865f78-jlfpm / config-init · add none, drop none | [pods.json](../5.2.8/results/pods.json) `$.items[39]` · [observations.json](../5.2.8/results/observations.json) `$.rows[49]` |
| [5.2.8 · Q35.12](rfc-5.2.8.md#Q35) | wandb | wandb/vmsingle-victoria-instance-5cd7678bc7-zjfjz / vmsingle · add none, drop none | [pods.json](../5.2.8/results/pods.json) `$.items[40]` · [observations.json](../5.2.8/results/observations.json) `$.rows[50]` |
| [5.2.8 · Q35.13](rfc-5.2.8.md#Q35) | wandb | wandb/vtsingle-victoria-traces-7666bf4c7c-4g7vs / vtsingle · add none, drop none | [pods.json](../5.2.8/results/pods.json) `$.items[41]` · [observations.json](../5.2.8/results/observations.json) `$.rows[51]` |
| [5.2.9 · Q37.10](rfc-5.2.9.md#Q37) | wandb | wandb/vlsingle-victoria-logs-7866bd8545-fl8fd / vlsingle · add none, drop none | [pods.json](../5.2.9/results/pods.json) `$.items[38]` · [observations.json](../5.2.9/results/observations.json) `$.rows[46]` |
| [5.2.9 · Q37.11](rfc-5.2.9.md#Q37) | wandb | wandb/vmagent-victoria-agent-795c865f78-jlfpm / vmagent · add none, drop none | [pods.json](../5.2.9/results/pods.json) `$.items[39]` · [observations.json](../5.2.9/results/observations.json) `$.rows[47]` |
| [5.2.9 · Q37.12](rfc-5.2.9.md#Q37) | wandb | wandb/vmagent-victoria-agent-795c865f78-jlfpm / config-reloader · add none, drop none | [pods.json](../5.2.9/results/pods.json) `$.items[39]` · [observations.json](../5.2.9/results/observations.json) `$.rows[48]` |
| [5.2.9 · Q37.13](rfc-5.2.9.md#Q37) | wandb | wandb/vmagent-victoria-agent-795c865f78-jlfpm / config-init · add none, drop none | [pods.json](../5.2.9/results/pods.json) `$.items[39]` · [observations.json](../5.2.9/results/observations.json) `$.rows[49]` |
| [5.2.9 · Q37.14](rfc-5.2.9.md#Q37) | wandb | wandb/vmsingle-victoria-instance-5cd7678bc7-zjfjz / vmsingle · add none, drop none | [pods.json](../5.2.9/results/pods.json) `$.items[40]` · [observations.json](../5.2.9/results/observations.json) `$.rows[50]` |
| [5.2.9 · Q37.15](rfc-5.2.9.md#Q37) | wandb | wandb/vtsingle-victoria-traces-7666bf4c7c-4g7vs / vtsingle · add none, drop none | [pods.json](../5.2.9/results/pods.json) `$.items[41]` · [observations.json](../5.2.9/results/observations.json) `$.rows[51]` |
| [5.6.2 · Q54.09](rfc-5.6.2.md#Q54) | wandb | wandb/vlsingle-victoria-logs-7866bd8545-fl8fd · Pod profile omitted · vlsingle omitted | [pods.json](../5.6.2/results/pods.json) `$.items[38]` · [review.json](../5.6.2/results/review.json) `$.rows[38]` |
| [5.6.2 · Q54.10](rfc-5.6.2.md#Q54) | wandb | wandb/vmagent-victoria-agent-795c865f78-jlfpm · Pod profile omitted · vmagent omitted, config-reloader omitted, config-init omitted | [pods.json](../5.6.2/results/pods.json) `$.items[39]` · [review.json](../5.6.2/results/review.json) `$.rows[39]` |
| [5.6.2 · Q54.11](rfc-5.6.2.md#Q54) | wandb | wandb/vmsingle-victoria-instance-5cd7678bc7-zjfjz · Pod profile omitted · vmsingle omitted | [pods.json](../5.6.2/results/pods.json) `$.items[40]` · [review.json](../5.6.2/results/review.json) `$.rows[40]` |
| [5.6.2 · Q54.12](rfc-5.6.2.md#Q54) | wandb | wandb/vtsingle-victoria-traces-7666bf4c7c-4g7vs · Pod profile omitted · vtsingle omitted | [pods.json](../5.6.2/results/pods.json) `$.items[41]` · [review.json](../5.6.2/results/review.json) `$.rows[41]` |
| [5.6.3 · Q55.31](rfc-5.6.3.md#Q55) | wandb | wandb/vlsingle-victoria-logs-7866bd8545-fl8fd · Pod {} · vlsingle absent | [pods.json](../5.6.3/results/pods.json) `$.items[38]` · [review.json](../5.6.3/results/review.json) `$.rows[38]` |
| [5.6.3 · Q55.32](rfc-5.6.3.md#Q55) | wandb | wandb/vmagent-victoria-agent-795c865f78-jlfpm · Pod {} · vmagent absent, config-reloader absent, config-init absent | [pods.json](../5.6.3/results/pods.json) `$.items[39]` · [review.json](../5.6.3/results/review.json) `$.rows[39]` |
| [5.6.3 · Q55.33](rfc-5.6.3.md#Q55) | wandb | wandb/vmsingle-victoria-instance-5cd7678bc7-zjfjz · Pod {} · vmsingle absent | [pods.json](../5.6.3/results/pods.json) `$.items[40]` · [review.json](../5.6.3/results/review.json) `$.rows[40]` |
| [5.6.3 · Q55.34](rfc-5.6.3.md#Q55) | wandb | wandb/vtsingle-victoria-traces-7666bf4c7c-4g7vs · Pod {} · vtsingle absent | [pods.json](../5.6.3/results/pods.json) `$.items[41]` · [review.json](../5.6.3/results/review.json) `$.rows[41]` |

<a id="fix-T5"></a>
### T5 · Test non-root Victoria images

**Jira task** · [ONPREM-364](https://coreweave.atlassian.net/browse/ONPREM-364)

**CIS 5.2.7** · Without human follow-up **Partially**

Exercise a nonzero image-supported UID and writable paths independently for each Victoria main process. Leave the existing non-root helpers unchanged.

**Success MEDIUM** — Status reports UID zero for the four main processes but does not prove a root requirement.

**Breakage MEDIUM** — Changing ownership assumptions may block writes or queue recovery.

**Verification** — Use disposable fresh and restored data, test remote write and retention and stop on access errors.

**Source** · [operator/deploy/telemetry/templates/telemetry-victoria-core.yaml](../../../../../../../../../operator/deploy/telemetry/templates/telemetry-victoria-core.yaml)

| CIS and RFC row | Component | Observed configuration or open issue | Capture and JSON path |
|---|---|---|---|
| [5.2.7 · Q31.09](rfc-5.2.7.md#Q31) | wandb · Pod | wandb/vlsingle-victoria-logs-7866bd8545-fl8fd / vlsingle · reported UID 0, requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [pods.json](../5.2.7/results/pods.json) `$.items[38]` · [observations.json](../5.2.7/results/observations.json) `$.rows[46]` |
| [5.2.7 · Q31.10](rfc-5.2.7.md#Q31) | wandb · Pod | wandb/vmagent-victoria-agent-795c865f78-jlfpm / vmagent · reported UID 0, requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [pods.json](../5.2.7/results/pods.json) `$.items[39]` · [observations.json](../5.2.7/results/observations.json) `$.rows[47]` |
| [5.2.7 · Q31.11](rfc-5.2.7.md#Q31) | wandb · Pod | wandb/vmsingle-victoria-instance-5cd7678bc7-zjfjz / vmsingle · reported UID 0, requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [pods.json](../5.2.7/results/pods.json) `$.items[40]` · [observations.json](../5.2.7/results/observations.json) `$.rows[50]` |
| [5.2.7 · Q31.12](rfc-5.2.7.md#Q31) | wandb · Pod | wandb/vtsingle-victoria-traces-7666bf4c7c-4g7vs / vtsingle · reported UID 0, requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [pods.json](../5.2.7/results/pods.json) `$.items[41]` · [observations.json](../5.2.7/results/observations.json) `$.rows[51]` |
| [5.2.7 · Q33.17](rfc-5.2.7.md#Q33) | wandb · Deployment | wandb/vlsingle-victoria-logs / vlsingle · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [deployments.json](../5.2.7/results/deployments.json) `$.items[26]` · [observations.json](../5.2.7/results/observations.json) `$.rows[101]` |
| [5.2.7 · Q33.18](rfc-5.2.7.md#Q33) | wandb · Deployment | wandb/vmagent-victoria-agent / vmagent · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [deployments.json](../5.2.7/results/deployments.json) `$.items[27]` · [observations.json](../5.2.7/results/observations.json) `$.rows[102]` |
| [5.2.7 · Q33.21](rfc-5.2.7.md#Q33) | wandb · Deployment | wandb/vmsingle-victoria-instance / vmsingle · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [deployments.json](../5.2.7/results/deployments.json) `$.items[28]` · [observations.json](../5.2.7/results/observations.json) `$.rows[105]` |
| [5.2.7 · Q33.22](rfc-5.2.7.md#Q33) | wandb · Deployment | wandb/vtsingle-victoria-traces / vtsingle · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [deployments.json](../5.2.7/results/deployments.json) `$.items[29]` · [observations.json](../5.2.7/results/observations.json) `$.rows[106]` |
| [5.2.7 · Q33.47](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/vlsingle-victoria-logs-7866bd8545 / vlsingle · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[33]` · [observations.json](../5.2.7/results/observations.json) `$.rows[171]` |
| [5.2.7 · Q33.48](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/vmagent-victoria-agent-795c865f78 / vmagent · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[34]` · [observations.json](../5.2.7/results/observations.json) `$.rows[172]` |
| [5.2.7 · Q33.51](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/vmsingle-victoria-instance-5cd7678bc7 / vmsingle · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[35]` · [observations.json](../5.2.7/results/observations.json) `$.rows[175]` |
| [5.2.7 · Q33.52](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/vtsingle-victoria-traces-7666bf4c7c / vtsingle · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[36]` · [observations.json](../5.2.7/results/observations.json) `$.rows[176]` |

<a id="fix-T6"></a>
### T6 · Replace the API proxy scrape

**Jira task** · [ONPREM-365](https://coreweave.atlassian.net/browse/ONPREM-365)

**CIS 5.1.10, 5.1.14** · Without human follow-up **Partially**

Prove a supported authenticated metrics route with equivalent series before removing the node proxy permission. Keep proxy access while either chart version still uses the proxy path.

**Success MEDIUM** — The chart couples a proxy route and grant, and node support for alternatives is unverified.

**Breakage HIGH** — A failed migration can silently remove cAdvisor metrics and, on newer source, volume metrics.

**Verification** — Compare per-node samples, authorization, TLS and dashboards before and after switching. Stop on missing series.

**Source** · [operator/deploy/telemetry/templates/telemetry-scrapes.yaml](../../../../../../../../../operator/deploy/telemetry/templates/telemetry-scrapes.yaml) · [operator/deploy/telemetry/values.yaml](../../../../../../../../../operator/deploy/telemetry/values.yaml)

**WILL CAUSE BREAKAGE** if applied alone — Removing the only effective nodes/proxy GET grant while the beta.10 cAdvisor proxy scrape is active denies that scrape. The chart uses the API server path and its token in telemetry-scrapes.yaml lines 15–41.

| CIS and RFC row | Component | Observed configuration or open issue | Capture and JSON path |
|---|---|---|---|
| [5.1.10 · Q13.07](rfc-5.1.10.md#Q13) | Cluster-wide | ServiceAccount wandb/vmagent-victoria-agent via wandb-operator-vmagent-nodes-proxy → wandb-operator-vmagent-nodes-proxy rule 0 · get on nodes/proxy · API core | [clusterbindings.json](../5.1.10/results/clusterbindings.json) `$.items[87]` · [clusterroles.json](../5.1.10/results/clusterroles.json) `$.items[112].rules[0]` · [grants.json](../5.1.10/results/grants.json) `$.rows[17]` |
| [5.1.14 · Q17.25](rfc-5.1.14.md#Q17) | Cluster-wide | ServiceAccount wandb/vmagent-victoria-agent via wandb-operator-vmagent-nodes-proxy → wandb-operator-vmagent-nodes-proxy rule 0 · get on nodes/proxy · API core | [clusterbindings.json](../5.1.14/results/clusterbindings.json) `$.items[87]` · [clusterroles.json](../5.1.14/results/clusterroles.json) `$.items[112].rules[0]` · [grants.json](../5.1.14/results/grants.json) `$.rows[68]` |

<a id="fix-T7"></a>
### T7 · Separate telemetry token consumers

**Jira task** · [ONPREM-366](https://coreweave.atlassian.net/browse/ONPREM-366)

**CIS 5.1.6** · Without human follow-up **Partially**

Test token opt-out for each standalone Victoria data service and Grafana separately where the controller allows it. Keep VMagent discovery and scrape credentials intact.

**Success MEDIUM** — The custom resources and dashboards have separate generators and no uniform token switch was established.

**Breakage MEDIUM** — Sidecars and dynamically loaded integrations can use the API.

**Verification** — Verify ingestion, queries, dashboard provisioning, discovery and restart for each changed service.

**Source** · [operator/deploy/telemetry/templates/telemetry-victoria-core.yaml](../../../../../../../../../operator/deploy/telemetry/templates/telemetry-victoria-core.yaml) · [operator/deploy/operator/templates/telemetry-grafana.yaml](../../../../../../../../../operator/deploy/operator/templates/telemetry-grafana.yaml)

| CIS and RFC row | Component | Observed configuration or open issue | Capture and JSON path |
|---|---|---|---|
| [5.1.6 · Q09.70](rfc-5.1.6.md#Q09) | wandb · accounts | wandb/grafana-sa · automount omitted | [accounts.json](../5.1.6/results/accounts.json) `$.items[63]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].accounts[1]` |
| [5.1.6 · Q09.72](rfc-5.1.6.md#Q09) | wandb · accounts | wandb/vlsingle-victoria-logs · automount omitted | [accounts.json](../5.1.6/results/accounts.json) `$.items[65]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].accounts[3]` |
| [5.1.6 · Q09.74](rfc-5.1.6.md#Q09) | wandb · accounts | wandb/vmsingle-victoria-instance · automount omitted | [accounts.json](../5.1.6/results/accounts.json) `$.items[67]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].accounts[5]` |
| [5.1.6 · Q09.75](rfc-5.1.6.md#Q09) | wandb · accounts | wandb/vtsingle-victoria-traces · automount omitted | [accounts.json](../5.1.6/results/accounts.json) `$.items[68]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].accounts[6]` |
| [5.1.6 · Q09.87](rfc-5.1.6.md#Q09) | wandb · pods | wandb/grafana-deployment-6dd884bf7b-gd88m · override omitted, account grafana-sa, joined setting unknown, projections token | [pods.json](../5.1.6/results/pods.json) `$.items[32]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].pods[9]` |
| [5.1.6 · Q09.92](rfc-5.1.6.md#Q09) | wandb · pods | wandb/vlsingle-victoria-logs-7866bd8545-fl8fd · override omitted, account vlsingle-victoria-logs, joined setting unknown, projections token | [pods.json](../5.1.6/results/pods.json) `$.items[38]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].pods[15]` |
| [5.1.6 · Q09.94](rfc-5.1.6.md#Q09) | wandb · pods | wandb/vmsingle-victoria-instance-5cd7678bc7-zjfjz · override omitted, account vmsingle-victoria-instance, joined setting unknown, projections token | [pods.json](../5.1.6/results/pods.json) `$.items[40]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].pods[17]` |
| [5.1.6 · Q09.95](rfc-5.1.6.md#Q09) | wandb · pods | wandb/vtsingle-victoria-traces-7666bf4c7c-4g7vs · override omitted, account vtsingle-victoria-traces, joined setting unknown, projections token | [pods.json](../5.1.6/results/pods.json) `$.items[41]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].pods[18]` |

<a id="fix-T8"></a>
### T8 · Declare non-root reload helpers

**Jira task** · [ONPREM-367](https://coreweave.atlassian.net/browse/ONPREM-367)

[VMagent status](../5.2.7/results/pods.json) at `$.items[39].status` separates the main UID from config-init and config-reloader.

**CIS 5.2.7** · Without human follow-up **Partially**

Request non-root execution for VMagent config-init and config-reloader through a supported helper override. Avoid changing the main process in the same step.

**Success MEDIUM** — The helpers report UID 65532, though separate override support needs verification.

**Breakage LOW** — The current helper image already starts without UID zero.

**Verification** — Check both generated identities, initial configuration and hot reload.

**Source** · [operator/deploy/telemetry/templates/telemetry-victoria-core.yaml](../../../../../../../../../operator/deploy/telemetry/templates/telemetry-victoria-core.yaml)

| CIS and RFC row | Component | Observed configuration or open issue | Capture and JSON path |
|---|---|---|---|
| [5.2.7 · Q33.19](rfc-5.2.7.md#Q33) | wandb · Deployment | wandb/vmagent-victoria-agent / config-reloader · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [deployments.json](../5.2.7/results/deployments.json) `$.items[27]` · [observations.json](../5.2.7/results/observations.json) `$.rows[103]` |
| [5.2.7 · Q33.20](rfc-5.2.7.md#Q33) | wandb · Deployment | wandb/vmagent-victoria-agent / config-init · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [deployments.json](../5.2.7/results/deployments.json) `$.items[27]` · [observations.json](../5.2.7/results/observations.json) `$.rows[104]` |
| [5.2.7 · Q33.49](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/vmagent-victoria-agent-795c865f78 / config-reloader · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[34]` · [observations.json](../5.2.7/results/observations.json) `$.rows[173]` |
| [5.2.7 · Q33.50](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/vmagent-victoria-agent-795c865f78 / config-init · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[34]` · [observations.json](../5.2.7/results/observations.json) `$.rows[174]` |

## W&B application workloads

<a id="fix-A1"></a>
### A1 · Opt out of unused tokens

**Jira task** · [ONPREM-368](https://coreweave.atlassian.net/browse/ONPREM-368)

**CIS 5.1.2, 5.1.6** · Without human follow-up **Partially**

Disable automount per verified non-client Pod first and separate API consumers from the shared wandb identity. Keep explicit credentials for Kubernetes-backed secrets, leader election and cloud identity where exercised.

**Success MEDIUM** — The operator generates Pod templates but a mounted token does not prove actual use.

**Breakage MEDIUM** — The server has in-cluster clients that fall back to kubeconfig only if available.

**Verification** — Test secret CRUD, leader failover, workers, object storage and migrations before changing shared defaults.

**Source** · [operator/internal/controller/reconciler/reconcile_v2.go](../../../../../../../../../operator/internal/controller/reconciler/reconcile_v2.go) · [operator/internal/controller/reconciler/rbac.go](../../../../../../../../../operator/internal/controller/reconciler/rbac.go) · [core/services/gorilla/internal/k8s/secrets.go](../../../../../../../../../core/services/gorilla/internal/k8s/secrets.go) · [core/services/gorilla/internal/k8s/leaderelection.go](../../../../../../../../../core/services/gorilla/internal/k8s/leaderelection.go)

| CIS and RFC row | Component | Observed configuration or open issue | Capture and JSON path |
|---|---|---|---|
| [5.1.2 · Q04.29](rfc-5.1.2.md#Q04) | wandb | ServiceAccount wandb/wandb via wandb → wandb rule 0 · get on secrets · API core | [bindings.json](../5.1.2/results/bindings.json) `$.items[24]` · [roles.json](../5.1.2/results/roles.json) `$.items[23].rules[0]` · [matching-grants.json](../5.1.2/results/matching-grants.json) `$.rows[11]` |
| [5.1.6 · Q09.76](rfc-5.1.6.md#Q09) | wandb · accounts | wandb/wandb · automount true | [accounts.json](../5.1.6/results/accounts.json) `$.items[69]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].accounts[7]` |
| [5.1.6 · Q09.79](rfc-5.1.6.md#Q09) | wandb · pods | wandb/anaconda2-6db9588596-pvjqt · override omitted, account wandb, joined setting true, projections token | [pods.json](../5.1.6/results/pods.json) `$.items[23]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].pods[0]` |
| [5.1.6 · Q09.80](rfc-5.1.6.md#Q09) | wandb · pods | wandb/api-74478f9b86-pbz8t · override omitted, account wandb, joined setting true, projections token | [pods.json](../5.1.6/results/pods.json) `$.items[24]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].pods[1]` |
| [5.1.6 · Q09.82](rfc-5.1.6.md#Q09) | wandb · pods | wandb/executor-dfd8f957f-wfxtd · override omitted, account wandb, joined setting true, projections token | [pods.json](../5.1.6/results/pods.json) `$.items[27]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].pods[4]` |
| [5.1.6 · Q09.83](rfc-5.1.6.md#Q09) | wandb · pods | wandb/filemeta-6ff46c6d77-2nc5g · override omitted, account wandb, joined setting true, projections token | [pods.json](../5.1.6/results/pods.json) `$.items[28]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].pods[5]` |
| [5.1.6 · Q09.84](rfc-5.1.6.md#Q09) | wandb · pods | wandb/flat-run-fields-updater-7684df4766-fm9qh · override omitted, account wandb, joined setting true, projections token | [pods.json](../5.1.6/results/pods.json) `$.items[29]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].pods[6]` |
| [5.1.6 · Q09.85](rfc-5.1.6.md#Q09) | wandb · pods | wandb/frontend-5f88cd6684-275xl · override omitted, account wandb, joined setting true, projections token | [pods.json](../5.1.6/results/pods.json) `$.items[30]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].pods[7]` |
| [5.1.6 · Q09.86](rfc-5.1.6.md#Q09) | wandb · pods | wandb/glue-857d69d6bc-gkkxn · override omitted, account wandb, joined setting true, projections token | [pods.json](../5.1.6/results/pods.json) `$.items[31]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].pods[8]` |
| [5.1.6 · Q09.88](rfc-5.1.6.md#Q09) | wandb · pods | wandb/metric-observer-56cdbcfd66-jbcdl · override omitted, account wandb, joined setting true, projections token | [pods.json](../5.1.6/results/pods.json) `$.items[33]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].pods[10]` |
| [5.1.6 · Q09.90](rfc-5.1.6.md#Q09) | wandb · pods | wandb/parquet-5c46749fb8-xs789 · override omitted, account wandb, joined setting true, projections token | [pods.json](../5.1.6/results/pods.json) `$.items[35]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].pods[12]` |
| [5.1.6 · Q09.104](rfc-5.1.6.md#Q09) | wandb · pods | wandb/weave-7cbcfb8f7c-p57s5 · override omitted, account wandb, joined setting true, projections token | [pods.json](../5.1.6/results/pods.json) `$.items[55]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].pods[32]` |
| [5.1.6 · Q09.105](rfc-5.1.6.md#Q09) | wandb · pods | wandb/weave-trace-78d5c486cd-lq55c · override omitted, account wandb, joined setting true, projections token | [pods.json](../5.1.6/results/pods.json) `$.items[56]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].pods[33]` |
| [5.1.6 · Q09.106](rfc-5.1.6.md#Q09) | wandb · pods | wandb/weave-trace-evaluate-model-worker-694c6997d8-zzm44 · override omitted, account wandb, joined setting true, projections token | [pods.json](../5.1.6/results/pods.json) `$.items[57]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].pods[34]` |
| [5.1.6 · Q09.107](rfc-5.1.6.md#Q09) | wandb · pods | wandb/weave-trace-worker-6797b7c48b-hbwtl · override omitted, account wandb, joined setting true, projections token | [pods.json](../5.1.6/results/pods.json) `$.items[58]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].pods[35]` |

<a id="fix-A2"></a>
### A2 · Declare non-root application templates

**Jira task** · [ONPREM-369](https://coreweave.atlassian.net/browse/ONPREM-369)

**CIS 5.2.7** · Without human follow-up **Yes**

Enable the workload security profile’s runAsNonRoot for images verified to run under a numeric nonzero UID. Check every init container before applying the setting.

**Success HIGH** — The application builder supports this field and the captured application containers report nonzero UIDs.

**Breakage LOW** — A different image tag or a named image user can still prevent startup.

**Verification** — Render each service and start the exact release images, including migrations and worker entrypoints. Stop on an unverified UID.

**Source** · [operator/internal/controller/reconciler/pods.go](../../../../../../../../../operator/internal/controller/reconciler/pods.go) · [operator/internal/controller/reconciler/reconcile_v2.go](../../../../../../../../../operator/internal/controller/reconciler/reconcile_v2.go)

| CIS and RFC row | Component | Observed configuration or open issue | Capture and JSON path |
|---|---|---|---|
| [5.2.7 · Q33.08](rfc-5.2.7.md#Q33) | wandb · Deployment | wandb/anaconda2 / anaconda2 · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [deployments.json](../5.2.7/results/deployments.json) `$.items[15]` · [observations.json](../5.2.7/results/observations.json) `$.rows[89]` |
| [5.2.7 · Q33.09](rfc-5.2.7.md#Q33) | wandb · Deployment | wandb/api / api · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [deployments.json](../5.2.7/results/deployments.json) `$.items[16]` · [observations.json](../5.2.7/results/observations.json) `$.rows[90]` |
| [5.2.7 · Q33.10](rfc-5.2.7.md#Q33) | wandb · Deployment | wandb/executor / executor · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [deployments.json](../5.2.7/results/deployments.json) `$.items[17]` · [observations.json](../5.2.7/results/observations.json) `$.rows[91]` |
| [5.2.7 · Q33.11](rfc-5.2.7.md#Q33) | wandb · Deployment | wandb/filemeta / filemeta · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [deployments.json](../5.2.7/results/deployments.json) `$.items[18]` · [observations.json](../5.2.7/results/observations.json) `$.rows[92]` |
| [5.2.7 · Q33.12](rfc-5.2.7.md#Q33) | wandb · Deployment | wandb/flat-run-fields-updater / flat-run-fields-updater · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [deployments.json](../5.2.7/results/deployments.json) `$.items[19]` · [observations.json](../5.2.7/results/observations.json) `$.rows[93]` |
| [5.2.7 · Q33.13](rfc-5.2.7.md#Q33) | wandb · Deployment | wandb/frontend / frontend · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [deployments.json](../5.2.7/results/deployments.json) `$.items[20]` · [observations.json](../5.2.7/results/observations.json) `$.rows[94]` |
| [5.2.7 · Q33.14](rfc-5.2.7.md#Q33) | wandb · Deployment | wandb/glue / glue · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [deployments.json](../5.2.7/results/deployments.json) `$.items[21]` · [observations.json](../5.2.7/results/observations.json) `$.rows[95]` |
| [5.2.7 · Q33.15](rfc-5.2.7.md#Q33) | wandb · Deployment | wandb/metric-observer / metric-observer · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [deployments.json](../5.2.7/results/deployments.json) `$.items[23]` · [observations.json](../5.2.7/results/observations.json) `$.rows[98]` |
| [5.2.7 · Q33.16](rfc-5.2.7.md#Q33) | wandb · Deployment | wandb/parquet / parquet · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [deployments.json](../5.2.7/results/deployments.json) `$.items[24]` · [observations.json](../5.2.7/results/observations.json) `$.rows[99]` |
| [5.2.7 · Q33.25](rfc-5.2.7.md#Q33) | wandb · Deployment | wandb/weave / weave · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [deployments.json](../5.2.7/results/deployments.json) `$.items[34]` · [observations.json](../5.2.7/results/observations.json) `$.rows[112]` |
| [5.2.7 · Q33.26](rfc-5.2.7.md#Q33) | wandb · Deployment | wandb/weave / weave-cache-clear · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [deployments.json](../5.2.7/results/deployments.json) `$.items[34]` · [observations.json](../5.2.7/results/observations.json) `$.rows[113]` |
| [5.2.7 · Q33.27](rfc-5.2.7.md#Q33) | wandb · Deployment | wandb/weave-trace / weave-trace · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [deployments.json](../5.2.7/results/deployments.json) `$.items[35]` · [observations.json](../5.2.7/results/observations.json) `$.rows[114]` |
| [5.2.7 · Q33.28](rfc-5.2.7.md#Q33) | wandb · Deployment | wandb/weave-trace-evaluate-model-worker / weave-trace-evaluate-model-worker · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [deployments.json](../5.2.7/results/deployments.json) `$.items[36]` · [observations.json](../5.2.7/results/observations.json) `$.rows[115]` |
| [5.2.7 · Q33.29](rfc-5.2.7.md#Q33) | wandb · Deployment | wandb/weave-trace-worker / weave-trace-worker · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [deployments.json](../5.2.7/results/deployments.json) `$.items[37]` · [observations.json](../5.2.7/results/observations.json) `$.rows[116]` |
| [5.2.7 · Q33.31](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/anaconda2-6db9588596 / anaconda2 · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[15]` · [observations.json](../5.2.7/results/observations.json) `$.rows[152]` |
| [5.2.7 · Q33.32](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/api-679dbbc954 / api · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[16]` · [observations.json](../5.2.7/results/observations.json) `$.rows[153]` |
| [5.2.7 · Q33.33](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/api-74478f9b86 / api · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[17]` · [observations.json](../5.2.7/results/observations.json) `$.rows[154]` |
| [5.2.7 · Q33.34](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/executor-74dcd7c84c / executor · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[18]` · [observations.json](../5.2.7/results/observations.json) `$.rows[155]` |
| [5.2.7 · Q33.35](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/executor-dfd8f957f / executor · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[19]` · [observations.json](../5.2.7/results/observations.json) `$.rows[156]` |
| [5.2.7 · Q33.36](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/filemeta-6ff46c6d77 / filemeta · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[20]` · [observations.json](../5.2.7/results/observations.json) `$.rows[157]` |
| [5.2.7 · Q33.37](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/filemeta-f9c9b8c9c / filemeta · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[21]` · [observations.json](../5.2.7/results/observations.json) `$.rows[158]` |
| [5.2.7 · Q33.38](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/flat-run-fields-updater-7684df4766 / flat-run-fields-updater · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[22]` · [observations.json](../5.2.7/results/observations.json) `$.rows[159]` |
| [5.2.7 · Q33.39](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/flat-run-fields-updater-fbcdf88f8 / flat-run-fields-updater · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[23]` · [observations.json](../5.2.7/results/observations.json) `$.rows[160]` |
| [5.2.7 · Q33.40](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/frontend-5f88cd6684 / frontend · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[24]` · [observations.json](../5.2.7/results/observations.json) `$.rows[161]` |
| [5.2.7 · Q33.41](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/glue-57555f6bcf / glue · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[25]` · [observations.json](../5.2.7/results/observations.json) `$.rows[162]` |
| [5.2.7 · Q33.42](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/glue-857d69d6bc / glue · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[26]` · [observations.json](../5.2.7/results/observations.json) `$.rows[163]` |
| [5.2.7 · Q33.43](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/metric-observer-56cdbcfd66 / metric-observer · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[28]` · [observations.json](../5.2.7/results/observations.json) `$.rows[166]` |
| [5.2.7 · Q33.44](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/metric-observer-857667f966 / metric-observer · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[29]` · [observations.json](../5.2.7/results/observations.json) `$.rows[167]` |
| [5.2.7 · Q33.45](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/parquet-5c46749fb8 / parquet · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[30]` · [observations.json](../5.2.7/results/observations.json) `$.rows[168]` |
| [5.2.7 · Q33.46](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/parquet-6f68897696 / parquet · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[31]` · [observations.json](../5.2.7/results/observations.json) `$.rows[169]` |
| [5.2.7 · Q33.55](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/weave-54b84b69ff / weave · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[41]` · [observations.json](../5.2.7/results/observations.json) `$.rows[182]` |
| [5.2.7 · Q33.56](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/weave-54b84b69ff / weave-cache-clear · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[41]` · [observations.json](../5.2.7/results/observations.json) `$.rows[183]` |
| [5.2.7 · Q33.57](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/weave-7cbcfb8f7c / weave · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[42]` · [observations.json](../5.2.7/results/observations.json) `$.rows[184]` |
| [5.2.7 · Q33.58](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/weave-7cbcfb8f7c / weave-cache-clear · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[42]` · [observations.json](../5.2.7/results/observations.json) `$.rows[185]` |
| [5.2.7 · Q33.59](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/weave-trace-558dd4cd59 / weave-trace · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[43]` · [observations.json](../5.2.7/results/observations.json) `$.rows[186]` |
| [5.2.7 · Q33.60](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/weave-trace-78d5c486cd / weave-trace · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[44]` · [observations.json](../5.2.7/results/observations.json) `$.rows[187]` |
| [5.2.7 · Q33.61](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/weave-trace-evaluate-model-worker-694c6997d8 / weave-trace-evaluate-model-worker · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[45]` · [observations.json](../5.2.7/results/observations.json) `$.rows[188]` |
| [5.2.7 · Q33.62](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/weave-trace-evaluate-model-worker-864bfb77c / weave-trace-evaluate-model-worker · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[46]` · [observations.json](../5.2.7/results/observations.json) `$.rows[189]` |
| [5.2.7 · Q33.63](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/weave-trace-worker-5459569b75 / weave-trace-worker · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[47]` · [observations.json](../5.2.7/results/observations.json) `$.rows[190]` |
| [5.2.7 · Q33.64](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/weave-trace-worker-6797b7c48b / weave-trace-worker · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[48]` · [observations.json](../5.2.7/results/observations.json) `$.rows[191]` |

<a id="fix-A3"></a>
### A3 · Move application Secrets to files

**Jira task** · [ONPREM-370](https://coreweave.atlassian.net/browse/ONPREM-370)

**CIS 5.4.1** · Without human follow-up **Partially**

Introduce file-backed readers for each supported consumer before replacing SecretKeyRef and composite environment expansion. Preserve precedence and define reload behavior per process.

**Success MEDIUM** — The operator builds intermediate variables and application settings may still require environment input.

**Breakage MEDIUM** — Missing expansion, newlines or stale credentials can break startup or rotation.

**Verification** — Test each consumer with synthetic data through startup, TLS, rotation and rollback. Stop for a missing file interface.

**Source** · [operator/internal/controller/reconciler/pods.go](../../../../../../../../../operator/internal/controller/reconciler/pods.go) · [operator/internal/controller/reconciler/legacy_env_mapping.go](../../../../../../../../../operator/internal/controller/reconciler/legacy_env_mapping.go) · [core/services/gorilla/cmd/config.go](../../../../../../../../../core/services/gorilla/cmd/config.go)

| CIS and RFC row | Component | Observed configuration or open issue | Capture and JSON path |
|---|---|---|---|
| [5.4.1 · Q44.02](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/anaconda2 / anaconda2 · Secret wandb-otel-connection via env (3 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[15]` · [review.json](../5.4.1/results/review.json) `$.rows[74]` |
| [5.4.1 · Q44.03](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/api / api · Secret wandb-mysql-connection via env (8 references) · mounted Secrets on workload wandb-internal-signer | [deployments.json](../5.4.1/results/deployments.json) `$.items[16]` · [review.json](../5.4.1/results/review.json) `$.rows[75]` |
| [5.4.1 · Q44.04](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/api / api · Secret wandb-objectstore-connection via env (5 references) · mounted Secrets on workload wandb-internal-signer | [deployments.json](../5.4.1/results/deployments.json) `$.items[16]` · [review.json](../5.4.1/results/review.json) `$.rows[75]` |
| [5.4.1 · Q44.05](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/api / api · Secret wandb-redis-connection via env (10 references) · mounted Secrets on workload wandb-internal-signer | [deployments.json](../5.4.1/results/deployments.json) `$.items[16]` · [review.json](../5.4.1/results/review.json) `$.rows[75]` |
| [5.4.1 · Q44.06](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/api / api · Secret wandb-session-key via env (1 references) · mounted Secrets on workload wandb-internal-signer | [deployments.json](../5.4.1/results/deployments.json) `$.items[16]` · [review.json](../5.4.1/results/review.json) `$.rows[75]` |
| [5.4.1 · Q44.07](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/api / api · Secret wandb-kafka-connection via env (3 references) · mounted Secrets on workload wandb-internal-signer | [deployments.json](../5.4.1/results/deployments.json) `$.items[16]` · [review.json](../5.4.1/results/review.json) `$.rows[75]` |
| [5.4.1 · Q44.08](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/api / api · Secret wandb-otel-connection via env (10 references) · mounted Secrets on workload wandb-internal-signer | [deployments.json](../5.4.1/results/deployments.json) `$.items[16]` · [review.json](../5.4.1/results/review.json) `$.rows[75]` |
| [5.4.1 · Q44.09](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/executor / executor · Secret wandb-mysql-connection via env (8 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[17]` · [review.json](../5.4.1/results/review.json) `$.rows[76]` |
| [5.4.1 · Q44.10](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/executor / executor · Secret wandb-objectstore-connection via env (5 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[17]` · [review.json](../5.4.1/results/review.json) `$.rows[76]` |
| [5.4.1 · Q44.11](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/executor / executor · Secret wandb-redis-connection via env (10 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[17]` · [review.json](../5.4.1/results/review.json) `$.rows[76]` |
| [5.4.1 · Q44.12](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/executor / executor · Secret wandb-session-key via env (1 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[17]` · [review.json](../5.4.1/results/review.json) `$.rows[76]` |
| [5.4.1 · Q44.13](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/executor / executor · Secret wandb-otel-connection via env (10 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[17]` · [review.json](../5.4.1/results/review.json) `$.rows[76]` |
| [5.4.1 · Q44.14](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/filemeta / filemeta · Secret wandb-mysql-connection via env (6 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[18]` · [review.json](../5.4.1/results/review.json) `$.rows[77]` |
| [5.4.1 · Q44.15](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/filemeta / filemeta · Secret wandb-objectstore-connection via env (5 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[18]` · [review.json](../5.4.1/results/review.json) `$.rows[77]` |
| [5.4.1 · Q44.16](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/filemeta / filemeta · Secret wandb-redis-connection via env (9 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[18]` · [review.json](../5.4.1/results/review.json) `$.rows[77]` |
| [5.4.1 · Q44.17](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/filemeta / filemeta · Secret wandb-session-key via env (1 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[18]` · [review.json](../5.4.1/results/review.json) `$.rows[77]` |
| [5.4.1 · Q44.18](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/filemeta / filemeta · Secret wandb-otel-connection via env (10 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[18]` · [review.json](../5.4.1/results/review.json) `$.rows[77]` |
| [5.4.1 · Q44.19](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/flat-run-fields-updater / flat-run-fields-updater · Secret wandb-mysql-connection via env (6 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[19]` · [review.json](../5.4.1/results/review.json) `$.rows[78]` |
| [5.4.1 · Q44.20](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/flat-run-fields-updater / flat-run-fields-updater · Secret wandb-objectstore-connection via env (5 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[19]` · [review.json](../5.4.1/results/review.json) `$.rows[78]` |
| [5.4.1 · Q44.21](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/flat-run-fields-updater / flat-run-fields-updater · Secret wandb-redis-connection via env (9 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[19]` · [review.json](../5.4.1/results/review.json) `$.rows[78]` |
| [5.4.1 · Q44.22](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/flat-run-fields-updater / flat-run-fields-updater · Secret wandb-session-key via env (1 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[19]` · [review.json](../5.4.1/results/review.json) `$.rows[78]` |
| [5.4.1 · Q44.23](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/flat-run-fields-updater / flat-run-fields-updater · Secret wandb-kafka-connection via env (3 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[19]` · [review.json](../5.4.1/results/review.json) `$.rows[78]` |
| [5.4.1 · Q44.24](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/flat-run-fields-updater / flat-run-fields-updater · Secret wandb-otel-connection via env (10 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[19]` · [review.json](../5.4.1/results/review.json) `$.rows[78]` |
| [5.4.1 · Q44.25](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/glue / glue · Secret wandb-mysql-connection via env (8 references) · mounted Secrets on workload wandb-internal-signer | [deployments.json](../5.4.1/results/deployments.json) `$.items[21]` · [review.json](../5.4.1/results/review.json) `$.rows[80]` |
| [5.4.1 · Q44.26](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/glue / glue · Secret wandb-objectstore-connection via env (5 references) · mounted Secrets on workload wandb-internal-signer | [deployments.json](../5.4.1/results/deployments.json) `$.items[21]` · [review.json](../5.4.1/results/review.json) `$.rows[80]` |
| [5.4.1 · Q44.27](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/glue / glue · Secret wandb-redis-connection via env (9 references) · mounted Secrets on workload wandb-internal-signer | [deployments.json](../5.4.1/results/deployments.json) `$.items[21]` · [review.json](../5.4.1/results/review.json) `$.rows[80]` |
| [5.4.1 · Q44.28](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/glue / glue · Secret wandb-session-key via env (1 references) · mounted Secrets on workload wandb-internal-signer | [deployments.json](../5.4.1/results/deployments.json) `$.items[21]` · [review.json](../5.4.1/results/review.json) `$.rows[80]` |
| [5.4.1 · Q44.29](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/glue / glue · Secret wandb-otel-connection via env (10 references) · mounted Secrets on workload wandb-internal-signer | [deployments.json](../5.4.1/results/deployments.json) `$.items[21]` · [review.json](../5.4.1/results/review.json) `$.rows[80]` |
| [5.4.1 · Q44.31](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/metric-observer / metric-observer · Secret wandb-mysql-connection via env (6 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[23]` · [review.json](../5.4.1/results/review.json) `$.rows[82]` |
| [5.4.1 · Q44.32](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/metric-observer / metric-observer · Secret wandb-objectstore-connection via env (5 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[23]` · [review.json](../5.4.1/results/review.json) `$.rows[82]` |
| [5.4.1 · Q44.33](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/metric-observer / metric-observer · Secret wandb-redis-connection via env (9 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[23]` · [review.json](../5.4.1/results/review.json) `$.rows[82]` |
| [5.4.1 · Q44.34](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/metric-observer / metric-observer · Secret wandb-session-key via env (1 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[23]` · [review.json](../5.4.1/results/review.json) `$.rows[82]` |
| [5.4.1 · Q44.35](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/metric-observer / metric-observer · Secret wandb-kafka-connection via env (3 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[23]` · [review.json](../5.4.1/results/review.json) `$.rows[82]` |
| [5.4.1 · Q44.36](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/metric-observer / metric-observer · Secret wandb-otel-connection via env (10 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[23]` · [review.json](../5.4.1/results/review.json) `$.rows[82]` |
| [5.4.1 · Q44.37](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/parquet / parquet · Secret wandb-mysql-connection via env (8 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[24]` · [review.json](../5.4.1/results/review.json) `$.rows[83]` |
| [5.4.1 · Q44.38](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/parquet / parquet · Secret wandb-objectstore-connection via env (5 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[24]` · [review.json](../5.4.1/results/review.json) `$.rows[83]` |
| [5.4.1 · Q44.39](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/parquet / parquet · Secret wandb-redis-connection via env (10 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[24]` · [review.json](../5.4.1/results/review.json) `$.rows[83]` |
| [5.4.1 · Q44.40](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/parquet / parquet · Secret wandb-session-key via env (1 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[24]` · [review.json](../5.4.1/results/review.json) `$.rows[83]` |
| [5.4.1 · Q44.41](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/parquet / parquet · Secret wandb-otel-connection via env (10 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[24]` · [review.json](../5.4.1/results/review.json) `$.rows[83]` |
| [5.4.1 · Q44.44](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/weave-trace / weave-trace · Secret wandb-chi-connection via env (5 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[35]` · [review.json](../5.4.1/results/review.json) `$.rows[94]` |
| [5.4.1 · Q44.45](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/weave-trace / weave-trace · Secret wandb-kafka-connection via env (3 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[35]` · [review.json](../5.4.1/results/review.json) `$.rows[94]` |
| [5.4.1 · Q44.46](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/weave-trace / weave-trace · Secret weave-worker-auth via env (1 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[35]` · [review.json](../5.4.1/results/review.json) `$.rows[94]` |
| [5.4.1 · Q44.47](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/weave-trace / weave-trace · Secret wandb-otel-connection via env (12 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[35]` · [review.json](../5.4.1/results/review.json) `$.rows[94]` |
| [5.4.1 · Q44.48](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/weave-trace-evaluate-model-worker / weave-trace-evaluate-model-worker · Secret wandb-chi-connection via env (5 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[36]` · [review.json](../5.4.1/results/review.json) `$.rows[95]` |
| [5.4.1 · Q44.49](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/weave-trace-evaluate-model-worker / weave-trace-evaluate-model-worker · Secret wandb-kafka-connection via env (3 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[36]` · [review.json](../5.4.1/results/review.json) `$.rows[95]` |
| [5.4.1 · Q44.50](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/weave-trace-evaluate-model-worker / weave-trace-evaluate-model-worker · Secret weave-worker-auth via env (1 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[36]` · [review.json](../5.4.1/results/review.json) `$.rows[95]` |
| [5.4.1 · Q44.51](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/weave-trace-evaluate-model-worker / weave-trace-evaluate-model-worker · Secret wandb-otel-connection via env (12 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[36]` · [review.json](../5.4.1/results/review.json) `$.rows[95]` |
| [5.4.1 · Q44.52](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/weave-trace-worker / weave-trace-worker · Secret wandb-chi-connection via env (5 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[37]` · [review.json](../5.4.1/results/review.json) `$.rows[96]` |
| [5.4.1 · Q44.53](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/weave-trace-worker / weave-trace-worker · Secret wandb-kafka-connection via env (3 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[37]` · [review.json](../5.4.1/results/review.json) `$.rows[96]` |
| [5.4.1 · Q44.54](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/weave-trace-worker / weave-trace-worker · Secret weave-worker-auth via env (1 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[37]` · [review.json](../5.4.1/results/review.json) `$.rows[96]` |
| [5.4.1 · Q44.55](rfc-5.4.1.md#Q44) | wandb · Deployment | wandb/weave-trace-worker / weave-trace-worker · Secret wandb-otel-connection via env (12 references) · mounted Secrets on workload none | [deployments.json](../5.4.1/results/deployments.json) `$.items[37]` · [review.json](../5.4.1/results/review.json) `$.rows[96]` |
| [5.4.1 · Q44.57](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/anaconda2-6db9588596-pvjqt / anaconda2 · Secret wandb-otel-connection via env (3 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[23]` · [review.json](../5.4.1/results/review.json) `$.rows[23]` |
| [5.4.1 · Q44.58](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/api-74478f9b86-pbz8t / api · Secret wandb-mysql-connection via env (8 references) · mounted Secrets on workload wandb-internal-signer | [pods.json](../5.4.1/results/pods.json) `$.items[24]` · [review.json](../5.4.1/results/review.json) `$.rows[24]` |
| [5.4.1 · Q44.59](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/api-74478f9b86-pbz8t / api · Secret wandb-objectstore-connection via env (5 references) · mounted Secrets on workload wandb-internal-signer | [pods.json](../5.4.1/results/pods.json) `$.items[24]` · [review.json](../5.4.1/results/review.json) `$.rows[24]` |
| [5.4.1 · Q44.60](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/api-74478f9b86-pbz8t / api · Secret wandb-redis-connection via env (10 references) · mounted Secrets on workload wandb-internal-signer | [pods.json](../5.4.1/results/pods.json) `$.items[24]` · [review.json](../5.4.1/results/review.json) `$.rows[24]` |
| [5.4.1 · Q44.61](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/api-74478f9b86-pbz8t / api · Secret wandb-session-key via env (1 references) · mounted Secrets on workload wandb-internal-signer | [pods.json](../5.4.1/results/pods.json) `$.items[24]` · [review.json](../5.4.1/results/review.json) `$.rows[24]` |
| [5.4.1 · Q44.62](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/api-74478f9b86-pbz8t / api · Secret wandb-kafka-connection via env (3 references) · mounted Secrets on workload wandb-internal-signer | [pods.json](../5.4.1/results/pods.json) `$.items[24]` · [review.json](../5.4.1/results/review.json) `$.rows[24]` |
| [5.4.1 · Q44.63](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/api-74478f9b86-pbz8t / api · Secret wandb-otel-connection via env (10 references) · mounted Secrets on workload wandb-internal-signer | [pods.json](../5.4.1/results/pods.json) `$.items[24]` · [review.json](../5.4.1/results/review.json) `$.rows[24]` |
| [5.4.1 · Q44.65](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/executor-dfd8f957f-wfxtd / executor · Secret wandb-mysql-connection via env (8 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[27]` · [review.json](../5.4.1/results/review.json) `$.rows[27]` |
| [5.4.1 · Q44.66](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/executor-dfd8f957f-wfxtd / executor · Secret wandb-objectstore-connection via env (5 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[27]` · [review.json](../5.4.1/results/review.json) `$.rows[27]` |
| [5.4.1 · Q44.67](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/executor-dfd8f957f-wfxtd / executor · Secret wandb-redis-connection via env (10 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[27]` · [review.json](../5.4.1/results/review.json) `$.rows[27]` |
| [5.4.1 · Q44.68](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/executor-dfd8f957f-wfxtd / executor · Secret wandb-session-key via env (1 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[27]` · [review.json](../5.4.1/results/review.json) `$.rows[27]` |
| [5.4.1 · Q44.69](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/executor-dfd8f957f-wfxtd / executor · Secret wandb-otel-connection via env (10 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[27]` · [review.json](../5.4.1/results/review.json) `$.rows[27]` |
| [5.4.1 · Q44.70](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/filemeta-6ff46c6d77-2nc5g / filemeta · Secret wandb-mysql-connection via env (6 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[28]` · [review.json](../5.4.1/results/review.json) `$.rows[28]` |
| [5.4.1 · Q44.71](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/filemeta-6ff46c6d77-2nc5g / filemeta · Secret wandb-objectstore-connection via env (5 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[28]` · [review.json](../5.4.1/results/review.json) `$.rows[28]` |
| [5.4.1 · Q44.72](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/filemeta-6ff46c6d77-2nc5g / filemeta · Secret wandb-redis-connection via env (9 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[28]` · [review.json](../5.4.1/results/review.json) `$.rows[28]` |
| [5.4.1 · Q44.73](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/filemeta-6ff46c6d77-2nc5g / filemeta · Secret wandb-session-key via env (1 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[28]` · [review.json](../5.4.1/results/review.json) `$.rows[28]` |
| [5.4.1 · Q44.74](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/filemeta-6ff46c6d77-2nc5g / filemeta · Secret wandb-otel-connection via env (10 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[28]` · [review.json](../5.4.1/results/review.json) `$.rows[28]` |
| [5.4.1 · Q44.75](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/flat-run-fields-updater-7684df4766-fm9qh / flat-run-fields-updater · Secret wandb-mysql-connection via env (6 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[29]` · [review.json](../5.4.1/results/review.json) `$.rows[29]` |
| [5.4.1 · Q44.76](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/flat-run-fields-updater-7684df4766-fm9qh / flat-run-fields-updater · Secret wandb-objectstore-connection via env (5 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[29]` · [review.json](../5.4.1/results/review.json) `$.rows[29]` |
| [5.4.1 · Q44.77](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/flat-run-fields-updater-7684df4766-fm9qh / flat-run-fields-updater · Secret wandb-redis-connection via env (9 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[29]` · [review.json](../5.4.1/results/review.json) `$.rows[29]` |
| [5.4.1 · Q44.78](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/flat-run-fields-updater-7684df4766-fm9qh / flat-run-fields-updater · Secret wandb-session-key via env (1 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[29]` · [review.json](../5.4.1/results/review.json) `$.rows[29]` |
| [5.4.1 · Q44.79](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/flat-run-fields-updater-7684df4766-fm9qh / flat-run-fields-updater · Secret wandb-kafka-connection via env (3 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[29]` · [review.json](../5.4.1/results/review.json) `$.rows[29]` |
| [5.4.1 · Q44.80](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/flat-run-fields-updater-7684df4766-fm9qh / flat-run-fields-updater · Secret wandb-otel-connection via env (10 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[29]` · [review.json](../5.4.1/results/review.json) `$.rows[29]` |
| [5.4.1 · Q44.81](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/glue-857d69d6bc-gkkxn / glue · Secret wandb-mysql-connection via env (8 references) · mounted Secrets on workload wandb-internal-signer | [pods.json](../5.4.1/results/pods.json) `$.items[31]` · [review.json](../5.4.1/results/review.json) `$.rows[31]` |
| [5.4.1 · Q44.82](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/glue-857d69d6bc-gkkxn / glue · Secret wandb-objectstore-connection via env (5 references) · mounted Secrets on workload wandb-internal-signer | [pods.json](../5.4.1/results/pods.json) `$.items[31]` · [review.json](../5.4.1/results/review.json) `$.rows[31]` |
| [5.4.1 · Q44.83](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/glue-857d69d6bc-gkkxn / glue · Secret wandb-redis-connection via env (9 references) · mounted Secrets on workload wandb-internal-signer | [pods.json](../5.4.1/results/pods.json) `$.items[31]` · [review.json](../5.4.1/results/review.json) `$.rows[31]` |
| [5.4.1 · Q44.84](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/glue-857d69d6bc-gkkxn / glue · Secret wandb-session-key via env (1 references) · mounted Secrets on workload wandb-internal-signer | [pods.json](../5.4.1/results/pods.json) `$.items[31]` · [review.json](../5.4.1/results/review.json) `$.rows[31]` |
| [5.4.1 · Q44.85](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/glue-857d69d6bc-gkkxn / glue · Secret wandb-otel-connection via env (10 references) · mounted Secrets on workload wandb-internal-signer | [pods.json](../5.4.1/results/pods.json) `$.items[31]` · [review.json](../5.4.1/results/review.json) `$.rows[31]` |
| [5.4.1 · Q44.87](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/metric-observer-56cdbcfd66-jbcdl / metric-observer · Secret wandb-mysql-connection via env (6 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[33]` · [review.json](../5.4.1/results/review.json) `$.rows[33]` |
| [5.4.1 · Q44.88](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/metric-observer-56cdbcfd66-jbcdl / metric-observer · Secret wandb-objectstore-connection via env (5 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[33]` · [review.json](../5.4.1/results/review.json) `$.rows[33]` |
| [5.4.1 · Q44.89](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/metric-observer-56cdbcfd66-jbcdl / metric-observer · Secret wandb-redis-connection via env (9 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[33]` · [review.json](../5.4.1/results/review.json) `$.rows[33]` |
| [5.4.1 · Q44.90](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/metric-observer-56cdbcfd66-jbcdl / metric-observer · Secret wandb-session-key via env (1 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[33]` · [review.json](../5.4.1/results/review.json) `$.rows[33]` |
| [5.4.1 · Q44.91](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/metric-observer-56cdbcfd66-jbcdl / metric-observer · Secret wandb-kafka-connection via env (3 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[33]` · [review.json](../5.4.1/results/review.json) `$.rows[33]` |
| [5.4.1 · Q44.92](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/metric-observer-56cdbcfd66-jbcdl / metric-observer · Secret wandb-otel-connection via env (10 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[33]` · [review.json](../5.4.1/results/review.json) `$.rows[33]` |
| [5.4.1 · Q44.94](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/parquet-5c46749fb8-xs789 / parquet · Secret wandb-mysql-connection via env (8 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[35]` · [review.json](../5.4.1/results/review.json) `$.rows[35]` |
| [5.4.1 · Q44.95](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/parquet-5c46749fb8-xs789 / parquet · Secret wandb-objectstore-connection via env (5 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[35]` · [review.json](../5.4.1/results/review.json) `$.rows[35]` |
| [5.4.1 · Q44.96](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/parquet-5c46749fb8-xs789 / parquet · Secret wandb-redis-connection via env (10 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[35]` · [review.json](../5.4.1/results/review.json) `$.rows[35]` |
| [5.4.1 · Q44.97](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/parquet-5c46749fb8-xs789 / parquet · Secret wandb-session-key via env (1 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[35]` · [review.json](../5.4.1/results/review.json) `$.rows[35]` |
| [5.4.1 · Q44.98](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/parquet-5c46749fb8-xs789 / parquet · Secret wandb-otel-connection via env (10 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[35]` · [review.json](../5.4.1/results/review.json) `$.rows[35]` |
| [5.4.1 · Q44.103](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/weave-trace-78d5c486cd-lq55c / weave-trace · Secret wandb-chi-connection via env (5 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[56]` · [review.json](../5.4.1/results/review.json) `$.rows[56]` |
| [5.4.1 · Q44.104](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/weave-trace-78d5c486cd-lq55c / weave-trace · Secret wandb-kafka-connection via env (3 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[56]` · [review.json](../5.4.1/results/review.json) `$.rows[56]` |
| [5.4.1 · Q44.105](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/weave-trace-78d5c486cd-lq55c / weave-trace · Secret weave-worker-auth via env (1 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[56]` · [review.json](../5.4.1/results/review.json) `$.rows[56]` |
| [5.4.1 · Q44.106](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/weave-trace-78d5c486cd-lq55c / weave-trace · Secret wandb-otel-connection via env (12 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[56]` · [review.json](../5.4.1/results/review.json) `$.rows[56]` |
| [5.4.1 · Q44.107](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/weave-trace-evaluate-model-worker-694c6997d8-zzm44 / weave-trace-evaluate-model-worker · Secret wandb-chi-connection via env (5 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[57]` · [review.json](../5.4.1/results/review.json) `$.rows[57]` |
| [5.4.1 · Q44.108](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/weave-trace-evaluate-model-worker-694c6997d8-zzm44 / weave-trace-evaluate-model-worker · Secret wandb-kafka-connection via env (3 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[57]` · [review.json](../5.4.1/results/review.json) `$.rows[57]` |
| [5.4.1 · Q44.109](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/weave-trace-evaluate-model-worker-694c6997d8-zzm44 / weave-trace-evaluate-model-worker · Secret weave-worker-auth via env (1 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[57]` · [review.json](../5.4.1/results/review.json) `$.rows[57]` |
| [5.4.1 · Q44.110](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/weave-trace-evaluate-model-worker-694c6997d8-zzm44 / weave-trace-evaluate-model-worker · Secret wandb-otel-connection via env (12 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[57]` · [review.json](../5.4.1/results/review.json) `$.rows[57]` |
| [5.4.1 · Q44.111](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/weave-trace-worker-6797b7c48b-hbwtl / weave-trace-worker · Secret wandb-chi-connection via env (5 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[58]` · [review.json](../5.4.1/results/review.json) `$.rows[58]` |
| [5.4.1 · Q44.112](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/weave-trace-worker-6797b7c48b-hbwtl / weave-trace-worker · Secret wandb-kafka-connection via env (3 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[58]` · [review.json](../5.4.1/results/review.json) `$.rows[58]` |
| [5.4.1 · Q44.113](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/weave-trace-worker-6797b7c48b-hbwtl / weave-trace-worker · Secret weave-worker-auth via env (1 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[58]` · [review.json](../5.4.1/results/review.json) `$.rows[58]` |
| [5.4.1 · Q44.114](rfc-5.4.1.md#Q44) | wandb · Pod | wandb/weave-trace-worker-6797b7c48b-hbwtl / weave-trace-worker · Secret wandb-otel-connection via env (12 references) · mounted Secrets on workload none | [pods.json](../5.4.1/results/pods.json) `$.items[58]` · [review.json](../5.4.1/results/review.json) `$.rows[58]` |
| [5.4.1 · Q44.115](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/anaconda2-6db9588596 / anaconda2 · Secret wandb-otel-connection via env (3 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[15]` · [review.json](../5.4.1/results/review.json) `$.rows[123]` |
| [5.4.1 · Q44.116](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/api-679dbbc954 / api · Secret wandb-mysql-connection via env (8 references) · mounted Secrets on workload wandb-internal-signer | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[16]` · [review.json](../5.4.1/results/review.json) `$.rows[124]` |
| [5.4.1 · Q44.117](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/api-679dbbc954 / api · Secret wandb-objectstore-connection via env (5 references) · mounted Secrets on workload wandb-internal-signer | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[16]` · [review.json](../5.4.1/results/review.json) `$.rows[124]` |
| [5.4.1 · Q44.118](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/api-679dbbc954 / api · Secret wandb-redis-connection via env (10 references) · mounted Secrets on workload wandb-internal-signer | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[16]` · [review.json](../5.4.1/results/review.json) `$.rows[124]` |
| [5.4.1 · Q44.119](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/api-679dbbc954 / api · Secret wandb-session-key via env (1 references) · mounted Secrets on workload wandb-internal-signer | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[16]` · [review.json](../5.4.1/results/review.json) `$.rows[124]` |
| [5.4.1 · Q44.120](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/api-679dbbc954 / api · Secret wandb-kafka-connection via env (3 references) · mounted Secrets on workload wandb-internal-signer | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[16]` · [review.json](../5.4.1/results/review.json) `$.rows[124]` |
| [5.4.1 · Q44.121](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/api-679dbbc954 / api · Secret wandb-otel-connection via env (10 references) · mounted Secrets on workload wandb-internal-signer | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[16]` · [review.json](../5.4.1/results/review.json) `$.rows[124]` |
| [5.4.1 · Q44.122](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/api-74478f9b86 / api · Secret wandb-mysql-connection via env (8 references) · mounted Secrets on workload wandb-internal-signer | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[17]` · [review.json](../5.4.1/results/review.json) `$.rows[125]` |
| [5.4.1 · Q44.123](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/api-74478f9b86 / api · Secret wandb-objectstore-connection via env (5 references) · mounted Secrets on workload wandb-internal-signer | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[17]` · [review.json](../5.4.1/results/review.json) `$.rows[125]` |
| [5.4.1 · Q44.124](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/api-74478f9b86 / api · Secret wandb-redis-connection via env (10 references) · mounted Secrets on workload wandb-internal-signer | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[17]` · [review.json](../5.4.1/results/review.json) `$.rows[125]` |
| [5.4.1 · Q44.125](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/api-74478f9b86 / api · Secret wandb-session-key via env (1 references) · mounted Secrets on workload wandb-internal-signer | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[17]` · [review.json](../5.4.1/results/review.json) `$.rows[125]` |
| [5.4.1 · Q44.126](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/api-74478f9b86 / api · Secret wandb-kafka-connection via env (3 references) · mounted Secrets on workload wandb-internal-signer | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[17]` · [review.json](../5.4.1/results/review.json) `$.rows[125]` |
| [5.4.1 · Q44.127](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/api-74478f9b86 / api · Secret wandb-otel-connection via env (10 references) · mounted Secrets on workload wandb-internal-signer | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[17]` · [review.json](../5.4.1/results/review.json) `$.rows[125]` |
| [5.4.1 · Q44.128](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/executor-74dcd7c84c / executor · Secret wandb-mysql-connection via env (8 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[18]` · [review.json](../5.4.1/results/review.json) `$.rows[126]` |
| [5.4.1 · Q44.129](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/executor-74dcd7c84c / executor · Secret wandb-objectstore-connection via env (5 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[18]` · [review.json](../5.4.1/results/review.json) `$.rows[126]` |
| [5.4.1 · Q44.130](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/executor-74dcd7c84c / executor · Secret wandb-redis-connection via env (10 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[18]` · [review.json](../5.4.1/results/review.json) `$.rows[126]` |
| [5.4.1 · Q44.131](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/executor-74dcd7c84c / executor · Secret wandb-session-key via env (1 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[18]` · [review.json](../5.4.1/results/review.json) `$.rows[126]` |
| [5.4.1 · Q44.132](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/executor-74dcd7c84c / executor · Secret wandb-otel-connection via env (10 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[18]` · [review.json](../5.4.1/results/review.json) `$.rows[126]` |
| [5.4.1 · Q44.133](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/executor-dfd8f957f / executor · Secret wandb-mysql-connection via env (8 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[19]` · [review.json](../5.4.1/results/review.json) `$.rows[127]` |
| [5.4.1 · Q44.134](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/executor-dfd8f957f / executor · Secret wandb-objectstore-connection via env (5 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[19]` · [review.json](../5.4.1/results/review.json) `$.rows[127]` |
| [5.4.1 · Q44.135](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/executor-dfd8f957f / executor · Secret wandb-redis-connection via env (10 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[19]` · [review.json](../5.4.1/results/review.json) `$.rows[127]` |
| [5.4.1 · Q44.136](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/executor-dfd8f957f / executor · Secret wandb-session-key via env (1 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[19]` · [review.json](../5.4.1/results/review.json) `$.rows[127]` |
| [5.4.1 · Q44.137](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/executor-dfd8f957f / executor · Secret wandb-otel-connection via env (10 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[19]` · [review.json](../5.4.1/results/review.json) `$.rows[127]` |
| [5.4.1 · Q44.138](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/filemeta-6ff46c6d77 / filemeta · Secret wandb-mysql-connection via env (6 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[20]` · [review.json](../5.4.1/results/review.json) `$.rows[128]` |
| [5.4.1 · Q44.139](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/filemeta-6ff46c6d77 / filemeta · Secret wandb-objectstore-connection via env (5 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[20]` · [review.json](../5.4.1/results/review.json) `$.rows[128]` |
| [5.4.1 · Q44.140](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/filemeta-6ff46c6d77 / filemeta · Secret wandb-redis-connection via env (9 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[20]` · [review.json](../5.4.1/results/review.json) `$.rows[128]` |
| [5.4.1 · Q44.141](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/filemeta-6ff46c6d77 / filemeta · Secret wandb-session-key via env (1 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[20]` · [review.json](../5.4.1/results/review.json) `$.rows[128]` |
| [5.4.1 · Q44.142](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/filemeta-6ff46c6d77 / filemeta · Secret wandb-otel-connection via env (10 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[20]` · [review.json](../5.4.1/results/review.json) `$.rows[128]` |
| [5.4.1 · Q44.143](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/filemeta-f9c9b8c9c / filemeta · Secret wandb-mysql-connection via env (6 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[21]` · [review.json](../5.4.1/results/review.json) `$.rows[129]` |
| [5.4.1 · Q44.144](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/filemeta-f9c9b8c9c / filemeta · Secret wandb-objectstore-connection via env (5 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[21]` · [review.json](../5.4.1/results/review.json) `$.rows[129]` |
| [5.4.1 · Q44.145](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/filemeta-f9c9b8c9c / filemeta · Secret wandb-redis-connection via env (9 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[21]` · [review.json](../5.4.1/results/review.json) `$.rows[129]` |
| [5.4.1 · Q44.146](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/filemeta-f9c9b8c9c / filemeta · Secret wandb-session-key via env (1 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[21]` · [review.json](../5.4.1/results/review.json) `$.rows[129]` |
| [5.4.1 · Q44.147](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/filemeta-f9c9b8c9c / filemeta · Secret wandb-otel-connection via env (10 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[21]` · [review.json](../5.4.1/results/review.json) `$.rows[129]` |
| [5.4.1 · Q44.148](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/flat-run-fields-updater-7684df4766 / flat-run-fields-updater · Secret wandb-mysql-connection via env (6 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[22]` · [review.json](../5.4.1/results/review.json) `$.rows[130]` |
| [5.4.1 · Q44.149](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/flat-run-fields-updater-7684df4766 / flat-run-fields-updater · Secret wandb-objectstore-connection via env (5 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[22]` · [review.json](../5.4.1/results/review.json) `$.rows[130]` |
| [5.4.1 · Q44.150](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/flat-run-fields-updater-7684df4766 / flat-run-fields-updater · Secret wandb-redis-connection via env (9 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[22]` · [review.json](../5.4.1/results/review.json) `$.rows[130]` |
| [5.4.1 · Q44.151](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/flat-run-fields-updater-7684df4766 / flat-run-fields-updater · Secret wandb-session-key via env (1 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[22]` · [review.json](../5.4.1/results/review.json) `$.rows[130]` |
| [5.4.1 · Q44.152](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/flat-run-fields-updater-7684df4766 / flat-run-fields-updater · Secret wandb-kafka-connection via env (3 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[22]` · [review.json](../5.4.1/results/review.json) `$.rows[130]` |
| [5.4.1 · Q44.153](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/flat-run-fields-updater-7684df4766 / flat-run-fields-updater · Secret wandb-otel-connection via env (10 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[22]` · [review.json](../5.4.1/results/review.json) `$.rows[130]` |
| [5.4.1 · Q44.154](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/flat-run-fields-updater-fbcdf88f8 / flat-run-fields-updater · Secret wandb-mysql-connection via env (6 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[23]` · [review.json](../5.4.1/results/review.json) `$.rows[131]` |
| [5.4.1 · Q44.155](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/flat-run-fields-updater-fbcdf88f8 / flat-run-fields-updater · Secret wandb-objectstore-connection via env (5 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[23]` · [review.json](../5.4.1/results/review.json) `$.rows[131]` |
| [5.4.1 · Q44.156](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/flat-run-fields-updater-fbcdf88f8 / flat-run-fields-updater · Secret wandb-redis-connection via env (9 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[23]` · [review.json](../5.4.1/results/review.json) `$.rows[131]` |
| [5.4.1 · Q44.157](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/flat-run-fields-updater-fbcdf88f8 / flat-run-fields-updater · Secret wandb-session-key via env (1 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[23]` · [review.json](../5.4.1/results/review.json) `$.rows[131]` |
| [5.4.1 · Q44.158](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/flat-run-fields-updater-fbcdf88f8 / flat-run-fields-updater · Secret wandb-kafka-connection via env (3 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[23]` · [review.json](../5.4.1/results/review.json) `$.rows[131]` |
| [5.4.1 · Q44.159](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/flat-run-fields-updater-fbcdf88f8 / flat-run-fields-updater · Secret wandb-otel-connection via env (10 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[23]` · [review.json](../5.4.1/results/review.json) `$.rows[131]` |
| [5.4.1 · Q44.160](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/glue-57555f6bcf / glue · Secret wandb-mysql-connection via env (8 references) · mounted Secrets on workload wandb-internal-signer | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[25]` · [review.json](../5.4.1/results/review.json) `$.rows[133]` |
| [5.4.1 · Q44.161](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/glue-57555f6bcf / glue · Secret wandb-objectstore-connection via env (5 references) · mounted Secrets on workload wandb-internal-signer | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[25]` · [review.json](../5.4.1/results/review.json) `$.rows[133]` |
| [5.4.1 · Q44.162](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/glue-57555f6bcf / glue · Secret wandb-redis-connection via env (9 references) · mounted Secrets on workload wandb-internal-signer | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[25]` · [review.json](../5.4.1/results/review.json) `$.rows[133]` |
| [5.4.1 · Q44.163](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/glue-57555f6bcf / glue · Secret wandb-session-key via env (1 references) · mounted Secrets on workload wandb-internal-signer | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[25]` · [review.json](../5.4.1/results/review.json) `$.rows[133]` |
| [5.4.1 · Q44.164](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/glue-57555f6bcf / glue · Secret wandb-otel-connection via env (10 references) · mounted Secrets on workload wandb-internal-signer | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[25]` · [review.json](../5.4.1/results/review.json) `$.rows[133]` |
| [5.4.1 · Q44.165](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/glue-857d69d6bc / glue · Secret wandb-mysql-connection via env (8 references) · mounted Secrets on workload wandb-internal-signer | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[26]` · [review.json](../5.4.1/results/review.json) `$.rows[134]` |
| [5.4.1 · Q44.166](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/glue-857d69d6bc / glue · Secret wandb-objectstore-connection via env (5 references) · mounted Secrets on workload wandb-internal-signer | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[26]` · [review.json](../5.4.1/results/review.json) `$.rows[134]` |
| [5.4.1 · Q44.167](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/glue-857d69d6bc / glue · Secret wandb-redis-connection via env (9 references) · mounted Secrets on workload wandb-internal-signer | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[26]` · [review.json](../5.4.1/results/review.json) `$.rows[134]` |
| [5.4.1 · Q44.168](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/glue-857d69d6bc / glue · Secret wandb-session-key via env (1 references) · mounted Secrets on workload wandb-internal-signer | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[26]` · [review.json](../5.4.1/results/review.json) `$.rows[134]` |
| [5.4.1 · Q44.169](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/glue-857d69d6bc / glue · Secret wandb-otel-connection via env (10 references) · mounted Secrets on workload wandb-internal-signer | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[26]` · [review.json](../5.4.1/results/review.json) `$.rows[134]` |
| [5.4.1 · Q44.171](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/metric-observer-56cdbcfd66 / metric-observer · Secret wandb-mysql-connection via env (6 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[28]` · [review.json](../5.4.1/results/review.json) `$.rows[136]` |
| [5.4.1 · Q44.172](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/metric-observer-56cdbcfd66 / metric-observer · Secret wandb-objectstore-connection via env (5 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[28]` · [review.json](../5.4.1/results/review.json) `$.rows[136]` |
| [5.4.1 · Q44.173](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/metric-observer-56cdbcfd66 / metric-observer · Secret wandb-redis-connection via env (9 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[28]` · [review.json](../5.4.1/results/review.json) `$.rows[136]` |
| [5.4.1 · Q44.174](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/metric-observer-56cdbcfd66 / metric-observer · Secret wandb-session-key via env (1 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[28]` · [review.json](../5.4.1/results/review.json) `$.rows[136]` |
| [5.4.1 · Q44.175](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/metric-observer-56cdbcfd66 / metric-observer · Secret wandb-kafka-connection via env (3 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[28]` · [review.json](../5.4.1/results/review.json) `$.rows[136]` |
| [5.4.1 · Q44.176](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/metric-observer-56cdbcfd66 / metric-observer · Secret wandb-otel-connection via env (10 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[28]` · [review.json](../5.4.1/results/review.json) `$.rows[136]` |
| [5.4.1 · Q44.177](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/metric-observer-857667f966 / metric-observer · Secret wandb-mysql-connection via env (6 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[29]` · [review.json](../5.4.1/results/review.json) `$.rows[137]` |
| [5.4.1 · Q44.178](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/metric-observer-857667f966 / metric-observer · Secret wandb-objectstore-connection via env (5 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[29]` · [review.json](../5.4.1/results/review.json) `$.rows[137]` |
| [5.4.1 · Q44.179](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/metric-observer-857667f966 / metric-observer · Secret wandb-redis-connection via env (9 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[29]` · [review.json](../5.4.1/results/review.json) `$.rows[137]` |
| [5.4.1 · Q44.180](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/metric-observer-857667f966 / metric-observer · Secret wandb-session-key via env (1 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[29]` · [review.json](../5.4.1/results/review.json) `$.rows[137]` |
| [5.4.1 · Q44.181](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/metric-observer-857667f966 / metric-observer · Secret wandb-kafka-connection via env (3 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[29]` · [review.json](../5.4.1/results/review.json) `$.rows[137]` |
| [5.4.1 · Q44.182](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/metric-observer-857667f966 / metric-observer · Secret wandb-otel-connection via env (10 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[29]` · [review.json](../5.4.1/results/review.json) `$.rows[137]` |
| [5.4.1 · Q44.183](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/parquet-5c46749fb8 / parquet · Secret wandb-mysql-connection via env (8 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[30]` · [review.json](../5.4.1/results/review.json) `$.rows[138]` |
| [5.4.1 · Q44.184](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/parquet-5c46749fb8 / parquet · Secret wandb-objectstore-connection via env (5 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[30]` · [review.json](../5.4.1/results/review.json) `$.rows[138]` |
| [5.4.1 · Q44.185](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/parquet-5c46749fb8 / parquet · Secret wandb-redis-connection via env (10 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[30]` · [review.json](../5.4.1/results/review.json) `$.rows[138]` |
| [5.4.1 · Q44.186](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/parquet-5c46749fb8 / parquet · Secret wandb-session-key via env (1 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[30]` · [review.json](../5.4.1/results/review.json) `$.rows[138]` |
| [5.4.1 · Q44.187](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/parquet-5c46749fb8 / parquet · Secret wandb-otel-connection via env (10 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[30]` · [review.json](../5.4.1/results/review.json) `$.rows[138]` |
| [5.4.1 · Q44.188](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/parquet-6f68897696 / parquet · Secret wandb-mysql-connection via env (8 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[31]` · [review.json](../5.4.1/results/review.json) `$.rows[139]` |
| [5.4.1 · Q44.189](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/parquet-6f68897696 / parquet · Secret wandb-objectstore-connection via env (5 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[31]` · [review.json](../5.4.1/results/review.json) `$.rows[139]` |
| [5.4.1 · Q44.190](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/parquet-6f68897696 / parquet · Secret wandb-redis-connection via env (10 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[31]` · [review.json](../5.4.1/results/review.json) `$.rows[139]` |
| [5.4.1 · Q44.191](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/parquet-6f68897696 / parquet · Secret wandb-session-key via env (1 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[31]` · [review.json](../5.4.1/results/review.json) `$.rows[139]` |
| [5.4.1 · Q44.192](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/parquet-6f68897696 / parquet · Secret wandb-otel-connection via env (10 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[31]` · [review.json](../5.4.1/results/review.json) `$.rows[139]` |
| [5.4.1 · Q44.195](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/weave-trace-558dd4cd59 / weave-trace · Secret wandb-chi-connection via env (5 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[43]` · [review.json](../5.4.1/results/review.json) `$.rows[151]` |
| [5.4.1 · Q44.196](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/weave-trace-558dd4cd59 / weave-trace · Secret wandb-kafka-connection via env (3 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[43]` · [review.json](../5.4.1/results/review.json) `$.rows[151]` |
| [5.4.1 · Q44.197](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/weave-trace-558dd4cd59 / weave-trace · Secret weave-worker-auth via env (1 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[43]` · [review.json](../5.4.1/results/review.json) `$.rows[151]` |
| [5.4.1 · Q44.198](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/weave-trace-558dd4cd59 / weave-trace · Secret wandb-otel-connection via env (12 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[43]` · [review.json](../5.4.1/results/review.json) `$.rows[151]` |
| [5.4.1 · Q44.199](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/weave-trace-78d5c486cd / weave-trace · Secret wandb-chi-connection via env (5 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[44]` · [review.json](../5.4.1/results/review.json) `$.rows[152]` |
| [5.4.1 · Q44.200](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/weave-trace-78d5c486cd / weave-trace · Secret wandb-kafka-connection via env (3 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[44]` · [review.json](../5.4.1/results/review.json) `$.rows[152]` |
| [5.4.1 · Q44.201](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/weave-trace-78d5c486cd / weave-trace · Secret weave-worker-auth via env (1 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[44]` · [review.json](../5.4.1/results/review.json) `$.rows[152]` |
| [5.4.1 · Q44.202](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/weave-trace-78d5c486cd / weave-trace · Secret wandb-otel-connection via env (12 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[44]` · [review.json](../5.4.1/results/review.json) `$.rows[152]` |
| [5.4.1 · Q44.203](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/weave-trace-evaluate-model-worker-694c6997d8 / weave-trace-evaluate-model-worker · Secret wandb-chi-connection via env (5 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[45]` · [review.json](../5.4.1/results/review.json) `$.rows[153]` |
| [5.4.1 · Q44.204](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/weave-trace-evaluate-model-worker-694c6997d8 / weave-trace-evaluate-model-worker · Secret wandb-kafka-connection via env (3 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[45]` · [review.json](../5.4.1/results/review.json) `$.rows[153]` |
| [5.4.1 · Q44.205](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/weave-trace-evaluate-model-worker-694c6997d8 / weave-trace-evaluate-model-worker · Secret weave-worker-auth via env (1 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[45]` · [review.json](../5.4.1/results/review.json) `$.rows[153]` |
| [5.4.1 · Q44.206](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/weave-trace-evaluate-model-worker-694c6997d8 / weave-trace-evaluate-model-worker · Secret wandb-otel-connection via env (12 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[45]` · [review.json](../5.4.1/results/review.json) `$.rows[153]` |
| [5.4.1 · Q44.207](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/weave-trace-evaluate-model-worker-864bfb77c / weave-trace-evaluate-model-worker · Secret wandb-chi-connection via env (5 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[46]` · [review.json](../5.4.1/results/review.json) `$.rows[154]` |
| [5.4.1 · Q44.208](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/weave-trace-evaluate-model-worker-864bfb77c / weave-trace-evaluate-model-worker · Secret wandb-kafka-connection via env (3 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[46]` · [review.json](../5.4.1/results/review.json) `$.rows[154]` |
| [5.4.1 · Q44.209](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/weave-trace-evaluate-model-worker-864bfb77c / weave-trace-evaluate-model-worker · Secret weave-worker-auth via env (1 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[46]` · [review.json](../5.4.1/results/review.json) `$.rows[154]` |
| [5.4.1 · Q44.210](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/weave-trace-evaluate-model-worker-864bfb77c / weave-trace-evaluate-model-worker · Secret wandb-otel-connection via env (12 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[46]` · [review.json](../5.4.1/results/review.json) `$.rows[154]` |
| [5.4.1 · Q44.211](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/weave-trace-worker-5459569b75 / weave-trace-worker · Secret wandb-chi-connection via env (5 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[47]` · [review.json](../5.4.1/results/review.json) `$.rows[155]` |
| [5.4.1 · Q44.212](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/weave-trace-worker-5459569b75 / weave-trace-worker · Secret wandb-kafka-connection via env (3 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[47]` · [review.json](../5.4.1/results/review.json) `$.rows[155]` |
| [5.4.1 · Q44.213](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/weave-trace-worker-5459569b75 / weave-trace-worker · Secret weave-worker-auth via env (1 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[47]` · [review.json](../5.4.1/results/review.json) `$.rows[155]` |
| [5.4.1 · Q44.214](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/weave-trace-worker-5459569b75 / weave-trace-worker · Secret wandb-otel-connection via env (12 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[47]` · [review.json](../5.4.1/results/review.json) `$.rows[155]` |
| [5.4.1 · Q44.215](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/weave-trace-worker-6797b7c48b / weave-trace-worker · Secret wandb-chi-connection via env (5 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[48]` · [review.json](../5.4.1/results/review.json) `$.rows[156]` |
| [5.4.1 · Q44.216](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/weave-trace-worker-6797b7c48b / weave-trace-worker · Secret wandb-kafka-connection via env (3 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[48]` · [review.json](../5.4.1/results/review.json) `$.rows[156]` |
| [5.4.1 · Q44.217](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/weave-trace-worker-6797b7c48b / weave-trace-worker · Secret weave-worker-auth via env (1 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[48]` · [review.json](../5.4.1/results/review.json) `$.rows[156]` |
| [5.4.1 · Q44.218](rfc-5.4.1.md#Q44) | wandb · ReplicaSet | wandb/weave-trace-worker-6797b7c48b / weave-trace-worker · Secret wandb-otel-connection via env (12 references) · mounted Secrets on workload none | [replicasets.json](../5.4.1/results/replicasets.json) `$.items[48]` · [review.json](../5.4.1/results/review.json) `$.rows[156]` |

## Watchtower management console

<a id="fix-A5"></a>
### A5 · Require non-root Watchtower startup

**Jira task** · [ONPREM-371](https://coreweave.atlassian.net/browse/ONPREM-371)

**CIS 5.2.7, 5.6.3** · Without human follow-up **Yes**

Set runAsNonRoot true on the Watchtower Application Pod template and preserve the numeric image user. Keep RuntimeDefault, dropped capabilities, escalation denial and the existing ServiceAccount.

**Success HIGH** — The captured process reports UID 65532 and the release Dockerfile sets a numeric non-root user.

**Breakage LOW** — The current entrypoint already runs with that UID on port 8080, so the guard should not change its execution identity.

**Verification** — Render the Application and generated Deployment, check all container images for numeric nonzero users and verify UID, readiness, both login flows, status and logs after a controlled restart.

**Source** · [operator/internal/controller/reconciler/watchtower.go](../../../../../../../../../operator/internal/controller/reconciler/watchtower.go) · [operator/Dockerfile](../../../../../../../../../operator/Dockerfile) · [operator/internal/controller/reconciler/pods.go](../../../../../../../../../operator/internal/controller/reconciler/pods.go) · [backend/main.go](https://github.com/wandb/watchtower/blob/473176dc7eb2e63d1a681590507ac9aebdb87252/backend/main.go#L23)

[Watchtower source checks and limits](deployment-analysis-v02.md#watchtower-check)

| CIS and RFC row | Component | Observed configuration or open issue | Capture and JSON path |
|---|---|---|---|
| [5.2.7 · Q33.24](rfc-5.2.7.md#Q33) | wandb · Deployment | wandb/wandb-watchtower / watchtower · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [deployments.json](../5.2.7/results/deployments.json) `$.items[33]` · [observations.json](../5.2.7/results/observations.json) `$.rows[111]` |
| [5.2.7 · Q33.54](rfc-5.2.7.md#Q33) | wandb · ReplicaSet | wandb/wandb-watchtower-6c65687bcc / watchtower · requested UID omitted, runAsNonRoot omitted, hostUsers omitted | [replicasets.json](../5.2.7/results/replicasets.json) `$.items[40]` · [observations.json](../5.2.7/results/observations.json) `$.rows[181]` |
| [5.6.3 · Q55.47](rfc-5.6.3.md#Q55) | wandb | wandb/wandb-watchtower-6c65687bcc-kt27l · Pod {"seccompProfile":{"type":"RuntimeDefault"}} · watchtower {"allowPrivilegeEscalation":false,"capabilities":{"drop":["ALL"]},"seccompProfile":{"type":"RuntimeDefault"}} | [pods.json](../5.6.3/results/pods.json) `$.items[54]` · [review.json](../5.6.3/results/review.json) `$.rows[54]` |

<a id="fix-W1"></a>
### W1 · Remove only unused Secret watches

**Jira task** · [ONPREM-372](https://coreweave.atlassian.net/browse/ONPREM-372)

**CIS 5.1.2** · Without human follow-up **Partially**

Test removing only watch from the dedicated namespace Role’s Secret rule. Preserve get and list, keep write access off and check optional integrations before rollout.

**Success MEDIUM** — The v0.15.0 handlers use get and list directly, so dropping watch narrows one verb but leaves namespace-wide reads.

**Breakage LOW** — No direct Secret watch was found in the backend or pinned WSM package, though indirect library usage remains possible.

**Verification** — Verify the generated Role, Secret picker, named reads, connection checks, restart and upgrade. Stop if a supported client attempts a watch.

**Source** · [operator/internal/controller/reconciler/watchtower.go](../../../../../../../../../operator/internal/controller/reconciler/watchtower.go) · [backend/api/secrets/handler.go](https://github.com/wandb/watchtower/blob/473176dc7eb2e63d1a681590507ac9aebdb87252/backend/api/secrets/handler.go#L42) · [backend/api/secrets/handler.go](https://github.com/wandb/watchtower/blob/473176dc7eb2e63d1a681590507ac9aebdb87252/backend/api/secrets/handler.go#L117) · [backend/wsmutil/cr.go](https://github.com/wandb/watchtower/blob/473176dc7eb2e63d1a681590507ac9aebdb87252/backend/wsmutil/cr.go#L171)

[Watchtower source checks and limits](deployment-analysis-v02.md#watchtower-check)

**WILL CAUSE BREAKAGE** if applied alone — Removing effective Secret list or get access denies the corresponding namespace picker or named Secret lookup. This does not establish a need for watch.

| CIS and RFC row | Component | Observed configuration or open issue | Capture and JSON path |
|---|---|---|---|
| [5.1.2 · Q04.30](rfc-5.1.2.md#Q04) | wandb | ServiceAccount wandb/wandb-watchtower via wandb-watchtower → wandb-watchtower rule 1 · get, list, watch on secrets · API core | [bindings.json](../5.1.2/results/bindings.json) `$.items[26]` · [roles.json](../5.1.2/results/roles.json) `$.items[25].rules[1]` · [matching-grants.json](../5.1.2/results/matching-grants.json) `$.rows[12]` |

<a id="fix-W2"></a>
### W2 · Make the API token projection explicit

**Jira task** · [ONPREM-373](https://coreweave.atlassian.net/browse/ONPREM-373)

**CIS 5.1.6** · Without human follow-up **Yes**

Disable automatic mounting on the dedicated account and Pod only with a simultaneous explicit rotating API token, root CA and namespace projection at the current path. Preserve the API audience, file readability and renewal.

**Success HIGH** — The operator owns both objects and can reproduce the exact observed volume while disabling automatic injection.

**Breakage MEDIUM** — A missing or unreadable token blocks readiness and a wrong audience or CA can break requests even when readiness passes.

**Verification** — Check the rendered account and Pod together. Confirm real status, Pod logs and Secret list after startup, restart and token rotation. Stop if credentials fail or another container receives the mount.

**Source** · [operator/internal/controller/reconciler/watchtower.go](../../../../../../../../../operator/internal/controller/reconciler/watchtower.go) · [backend/server/health.go](https://github.com/wandb/watchtower/blob/473176dc7eb2e63d1a681590507ac9aebdb87252/backend/server/health.go#L21) · [vendor/github.com/wandb/wsm/pkg/kubectl/kubectl.go](https://github.com/wandb/watchtower/blob/473176dc7eb2e63d1a681590507ac9aebdb87252/vendor/github.com/wandb/wsm/pkg/kubectl/kubectl.go#L113) · [backend/api/status/handler.go](https://github.com/wandb/watchtower/blob/473176dc7eb2e63d1a681590507ac9aebdb87252/backend/api/status/handler.go#L110)

[Watchtower source checks and limits](deployment-analysis-v02.md#watchtower-check)

**WILL CAUSE BREAKAGE** if applied alone — Removing the service-account token with no replacement or kubeconfig causes /console/ready to return 503 on fresh startup. The liveness endpoint still returns 200.

| CIS and RFC row | Component | Observed configuration or open issue | Capture and JSON path |
|---|---|---|---|
| [5.1.6 · Q09.78](rfc-5.1.6.md#Q09) | wandb · accounts | wandb/wandb-watchtower · automount true | [accounts.json](../5.1.6/results/accounts.json) `$.items[74]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].accounts[12]` |
| [5.1.6 · Q09.103](rfc-5.1.6.md#Q09) | wandb · pods | wandb/wandb-watchtower-6c65687bcc-kt27l · override omitted, account wandb-watchtower, joined setting true, projections token | [pods.json](../5.1.6/results/pods.json) `$.items[54]` · [review.json](../5.1.6/results/review.json) `$.namespaces[8].pods[31]` |
