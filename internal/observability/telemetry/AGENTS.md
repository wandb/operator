# AGENTS.md

Scope: `internal/observability/telemetry`. The repo-root `AGENTS.md` covers the
repo-wide build, lint, commit, and style rules. This file only adds what is
specific to this package. User-facing docs are in `docs/monitoring.md`. This file
covers the design and the code.

## Commands

```bash
# from the repo root
go test ./internal/observability/telemetry/...
go test ./internal/observability/telemetry/ -run TestTelemetryChartFullModeRendersCoreStack -v

# render the stack the way the chart tests do
helm template wandb-operator ./deploy/operator --include-crds -f ./deploy/operator/profiles/telemetry-full.yaml
helm template ./deploy/telemetry --set mode=full --set namespace=<ns>
```

- Tests use plain `testing` with the controller-runtime fake client, not Ginkgo
  or envtest, so they run without `make test` setup.
- `telemetry_chart_test.go` shells out to `helm template` against
  `deploy/operator` and `deploy/telemetry`. **If `helm` isn't on PATH, those tests
  are skipped, not failed.** Make sure helm is installed before trusting a green run.
- Locally, set `"observabilityMode": "full"` in `tilt-settings.star` to get the
  whole stack, including Grafana, in Tilt.

## The big picture

Telemetry has two halves, and **this package is the smaller one**.

| Half | Owns | Where |
|------|------|-------|
| **Helm** | Deploying the stack: VMSingle/VMAgent/VLSingle/VTSingle, the `victoria-otlp-gateway` OTel collector, the node log agent, scrapes, alerting, and Grafana with the dashboards (full mode only). | `deploy/telemetry/` (standalone chart), which is also pulled into `deploy/operator/` as the `telemetry` subchart. |
| **Operator (this package)** | Reading the Helm-written config, working out the in-cluster addresses, reporting whether the stack is healthy, and wiring W&B pods to send their data to it. | `internal/observability/telemetry/` |

The operator **never creates or deletes stack resources**. It only finds them
and points workloads at them.

**Modes** (`telemetry.mode` in Helm):

| Mode | Stack installed | Grafana | Data leaves the cluster |
|------|-----------------|---------|-------------------------|
| `off` | no | no | no. No ConfigMap is rendered, and the operator wires nothing. |
| `forward` | yes | no | yes. The gateway also sends a copy to the customer's OTLP endpoint (`forwarding.otlp`). |
| `full` | yes | yes | no |

**How data moves at runtime:**

```
W&B pods ── OTLP :4318 ──────────┐
gorilla  ── DogStatsD UDP :8125 ─┤
weave/anaconda2 ── DD traces :8126 ─┤──► victoria-otlp-gateway ──► VMSingle (metrics)
node log agent (filelog) ────────┘        │  spanmetrics            VLSingle (logs)
                                          │  (traces → RED metrics) VTSingle (traces)
                                          └──► customer OTLP endpoint (forward mode only)
```

The gateway is the **only** place W&B workloads send data. It accepts three
protocols because gorilla speaks DogStatsD, the weave and anaconda2 apps speak the Datadog
trace protocol, and everything else speaks OTLP. The gateway converts it all to
OTLP. The Datadog-style addresses point at this gateway, **not** at Datadog SaaS.

## How the operator side works

1. **Config in** (`configmap.go`). Helm renders `wandb-operator-telemetry-config`
   in the operator's namespace (`deploy/operator/templates/telemetry-config.yaml`).
   The manager can override the name and namespace with `--telemetry-config-name` /
   `--telemetry-config-namespace`. `weightsandbiases_controller.go` reloads it
   **on every reconcile** and watches it, so any change re-queues every
   `WeightsAndBiases` CR.
2. **Normalize** (`config.go`). Modes are `off | forward | full`. Legacy
   ConfigMaps have no `TELEMETRY_MODE`, so the mode comes from
   `TELEMETRY_ENABLED` (`true` → `forward`). When telemetry is enabled,
   `TELEMETRY_OTEL_SECRET_NAME` is required.
3. **Endpoints** (`config.go`, `ResolveEndpoints`). This builds URLs from
   **hardcoded** Service names and ports. Write side: gateway OTLP 4318,
   DogStatsD 8125, Datadog trace 8126. Read side: VMSingle 8428, VLSingle 9428,
   VTSingle 10428. If no namespace is set, it uses bare Service names, which only
   resolve from the same namespace.
4. **Status** (`status.go`). `SummarizeTelemetryInfraStatus` runs at the start of
   every v2 reconcile (`reconcile_v2.go`). It fills `Status.TelemetryStatus`
   with the mode, the resolved connection info, and a readiness state:
   `Disabled`, `Pending` (something missing), `NotReady`, `Ready`, or `Unknown`
   (API error). It gets the Victoria CRs, the gateway Deployment, and, in full mode,
   Grafana as **unstructured** objects and reads their conditions or stage fields.
5. **Connection Secret** (`secret.go`). Later in the same reconcile,
   `ReconcileTelemetryConnectionSecret` copies the connection status into a
   Secret in the W&B namespace. Its keys are the env var names (`OTEL_EXPORTER_OTLP_*`,
   `GORILLA_*`, `DD_*`) plus the three read endpoints.
6. **Workload env** (`workload.go` + `reconciler/pods.go`). There are two paths into a pod:
   - The **server manifest** declares env vars with `sources: [{type: telemetry, field: ...}]`.
   - `ManagedWorkloadEnvVars` **adds** the same kind of env vars for apps on
     hardcoded allowlists (OTel, StatsD, and Datadog groups).

   `pods.go` (`case "telemetry"`) turns each source into a `secretKeyRef` on the
   connection Secret, using `SecretKeyForField`. If the field is unknown but starts
   with `OTEL_`, it is used as the key as-is. `appendMissingEnvVars` in
   `reconcile_v2.go` means **env the manifest or user already set always wins**.
   Then `ApplyWorkloadTelemetryDefaults` fills `OTEL_SERVICE_NAME` with the app
   name when the pod has any OTel var, and `DD_SERVICE` when it has any Datadog
   var. It only does this when the var is missing or empty.

## Each signal path in detail

The env var values below come from `summarizeTelemetryConnectionStatus`
(`status.go`) and `ResolveEndpoints` (`config.go`). The gateway side is in
`deploy/telemetry/templates/telemetry-otlp-gateway.yaml`.

### OTLP (OpenTelemetry SDKs and gorilla's tracer)

Who gets it: `otelWorkloads` (gorilla apps plus the `weave-trace*` apps).

| Env var | Value | Notes |
|---------|-------|-------|
| `OTEL_EXPORTER_OTLP_PROTOCOL` | `telemetry.otel.protocol` (default `http/protobuf`) | |
| `OTEL_EXPORTER_OTLP_{METRICS,LOGS,TRACES}_ENDPOINT` | `http://victoria-otlp-gateway[.<ns>.svc]:4318/v1/{metrics,logs,traces}` | Per-signal URLs with the full path. They are **always** port 4318 HTTP. |
| `OTEL_{METRICS,LOGS,TRACES}_EXPORTER` | `otlp` (hardcoded) | Set explicitly so that an app's own default can't turn an exporter off. |
| `OTEL_SERVICE_NAME` | `telemetry.otel.serviceName`. `ApplyWorkloadTelemetryDefaults` sets it to the app name only when it is missing or empty. | It becomes `service.name`, which dashboards and spanmetrics group by. |
| `OTEL_RESOURCE_ATTRIBUTES` | `telemetry.otel.resourceAttributes` | For example `deployment.environment=prod`. |
| `GORILLA_TRACER` | `otlp+http://<gateway-host>:4318` (built by `resolveGorillaTracerConnection`) | Gorilla's own tracer URL format: `<type>://host:port` with no path. The type is `otlp+grpc` if the protocol contains `grpc`, `otlp+https` for an https endpoint, and `noop://` if there is no traces endpoint. |

On the gateway, the `otlp` receiver listens on gRPC 4317 and HTTP 4318.
The exporters are `otlphttp/vm` → `vmsingle-victoria-instance:8428/opentelemetry/v1/metrics`,
`otlphttp/vl` → `vlsingle-victoria-logs:9428/insert/opentelemetry/v1/logs`, and
`otlphttp/vt` → `vtsingle-victoria-traces:10428/insert/opentelemetry/v1/traces`.

> ⚠️ **`telemetry.otel.protocol: grpc` is not wired end to end.** The operator
> passes `grpc` through as the protocol, but the endpoints stay on `:4318` with
> `/v1/...` paths, and `GORILLA_TRACER` becomes `otlp+grpc://<gateway>:4318`.
> The gateway's gRPC port is **4317**. The supported value is `http/protobuf`.
> If you add gRPC support, `ResolveEndpoints` has to switch the port (and drop the
> paths) based on the protocol.

### DogStatsD (gorilla metrics)

Who gets it: `statsdWorkloads` (gorilla apps only).

- `GORILLA_STATSD_ADDRESS` = `udp://<gateway-host>:8125`. This full URL is the
  contract, and gorilla honors it. Don't split it into host and port vars.
- `POD_NAME`, `POD_NAMESPACE`, and `DD_ENTITY_ID` (pod UID) come from the
  downward API (`podIdentityEnvVars`). Gorilla adds them as tags on **every**
  metric. If one is empty, the otelcol `statsd` receiver **drops the whole line
  silently**. Commit #466 fixed exactly this.
- Gateway: the `statsd/dogstatsd` receiver on UDP 8125 aggregates every 15s.
  `timer_histogram_mapping` turns `timing`, `histogram`, and `distribution` into real
  histograms (max 100 buckets). Without it they become summaries, which only have
  count and sum, so p50/p95/p99 for gorilla's `operation.duration`, `dist_*`, and
  `*_dist_duration` families are lost. The result goes into the **metrics** pipeline
  → VMSingle.

### Datadog traces (Datadog tracing libraries)

Who gets it: `datadogWorkloads` (`anaconda2` and the `weave-trace*` apps). The
weave apps get **both** OTLP and Datadog vars.

- `DD_TRACE_AGENT_URL` = `http://<gateway-host>:8126`, plus `DD_AGENT_HOST` and
  `DD_TRACE_AGENT_PORT`. All three are set, so it works whichever one the
  library reads.
- `DD_SERVICE` = the app name. It is set directly by `ManagedWorkloadEnvVars`
  and filled in by `ApplyWorkloadTelemetryDefaults`.
- Gateway: the `datadog` receiver on 8126 imitates the Datadog agent's trace
  API and turns spans into OTLP in the **traces** pipeline → VTSingle (and spanmetrics).
- **No Datadog account or SaaS is involved.** The "agent" is our gateway.

### Derived metrics: spanmetrics

The `spanmetrics` connector reads **every** trace, whether it arrived over OTLP or
Datadog. It writes `traces_spanmetrics_*` call counts and a duration histogram
(5ms–10s buckets) back into the metrics pipeline every 15s, with exemplars that link
to example traces. Its labels are `service.name`, `span.name`, `http.route`,
`graphql.service`, and `graphql.operationName`. The last one has many possible
values, so watch the ~50k-series budget before adding more labels.

### Logs

Apps don't push logs. The `logAgent` DaemonSet (on by default) tails
`/var/log/pods/<ns>_*` for the telemetry namespace, the operator namespace, and
`logAgent.extraNamespaces`. It ships the logs over OTLP to the gateway → VLSingle. It
pulls `dd.service` out of JSON log lines as `service`, so Grafana can link a span to
its logs. `include_file_path: true` is required. Without it, the container parser
drops every line.

### Forwarding (forward mode only)

When `mode: forward` **and** `forwarding.otlp.endpoint` is set, each pipeline
(metrics, logs, traces) also exports to the customer endpoint. That includes
DogStatsD-derived, Datadog-derived, and spanmetrics data, all as OTLP. The
exporter is `otlp/external` (gRPC) when `forwarding.otlp.protocol: grpc`, and
`otlphttp/external` otherwise. `headers` carries auth.
`forwarding.otlp.tls.insecure` is only applied to the gRPC exporter.

## Versions and pins

Each version is pinned in one place, and several of them must move **together**.

| Thing | Version | Pinned in | Moves with |
|-------|---------|-----------|------------|
| `victoria-metrics-operator` chart | 0.66.3 (operator image `v0.73.1`) | `deploy/operator/Chart.yaml` | the config-reloader tag, vmalert, and the embedded VM CRDs |
| VMSingle / VMAgent / VMAlert | `v1.147.0` | `deploy/telemetry/templates/telemetry-victoria-core.yaml`, `telemetry-alerting.yaml` | the VM operator chart |
| VLSingle | `v1.51.0` | `telemetry-victoria-core.yaml` | |
| VTSingle | `v0.12.1` | `telemetry-victoria-core.yaml` | |
| config-reloader | `config-reloader-v0.73.1` | `telemetry.configReloaderImage` in `deploy/telemetry/templates/_helpers.tpl` | **must** match the VM operator version |
| `grafana-operator` chart | 5.26.0 | `deploy/operator/Chart.yaml` | the Grafana image and the embedded Grafana CRDs |
| Grafana | `13.2.8` | `grafana.version` in `deploy/telemetry/values.yaml` | the grafana-operator chart and offline data-source plugins |
| OTel collector (gateway + log agent) | `otel/opentelemetry-collector-contrib:0.102.1` | `telemetry.otelImage` in `_helpers.tpl` | nothing. Check that the gateway config (datadog receiver, spanmetrics exemplars, statsd histogram mapping) still parses before bumping it. |
| VictoriaLogs Grafana plugin | `0.35.0` + sha256 | `GRAFANA_VICTORIALOGS_DATASOURCE_VERSION` / `GRAFANA_VICTORIALOGS_DATASOURCE_SHA256` in `Makefile` | Grafana |
| Metrics Drilldown | `3.0.0` + sha256 | `GRAFANA_METRICS_DRILLDOWN_VERSION` / `GRAFANA_METRICS_DRILLDOWN_SHA256` in `Makefile` | Grafana and its Prometheus data source |
| Traces Drilldown | `3.2.1` + sha256 | `GRAFANA_TRACES_DRILLDOWN_VERSION` / `GRAFANA_TRACES_DRILLDOWN_SHA256` in `Makefile` | Grafana and the VictoriaTraces Tempo API |
| `telemetry` subchart | 0.1.0 | `deploy/telemetry/Chart.yaml` | the operator chart pulls it in via `file://../telemetry` |

**Bumping a subchart:**
1. Update `deploy/operator/Chart.yaml`, then refresh `deploy/operator/charts/*.tgz`.
2. Run `make generate-vendored`. It re-extracts the VM and Grafana CRDs into
   `internal/crdinstaller/crds/{victoriametrics,grafana}`, which the crd-installer embeds.
3. Bump the images tied to that chart in the same PR (see the table).
4. Update the "Update with the … chart" comments in the templates, which say what belongs together.

## Air-gapped / private-registry installs

The goal: **every telemetry image is written out in our chart**, so
`helm template` lists it, a mirroring tool can find it, and it can be pointed at a
private registry. **Nothing is downloaded at runtime.** This landed in #421.

**How each piece gets its image:**

| Piece | How it's redirected | Value(s) |
|-------|---------------------|----------|
| OTel gateway and log agent | `telemetry.registryPrefix` + a pinned image | `global.image.registry` |
| VMSingle/VMAgent/VLSingle/VTSingle/VMAlert + config-reloader | we set `spec.image` explicitly, so the VM operator doesn't choose it | `global.image.registry` |
| VM operator itself, its CRD-upgrade hook (`busybox`, `kubectl`) | the subchart reads the shared `global` block | `global.image.registry` |
| Grafana | `spec.version` is the configured Grafana tag for the public registry, or the full `<registry>/grafana/grafana:<tag>` image reference for a mirror. | `global.image.registry` |
| Grafana operator | its own key. It does **not** read `global.image.registry`. | `grafana-operator.global.imageRegistry` |
| Grafana plugins | **bundled in the W&B operator image** at `/opt/wandb/grafana-plugins` (by `make download-grafana-plugins` + the `Dockerfile`). An init container copies them into Grafana. `plugins.preinstall_disabled: true` stops Grafana from contacting grafana.com. | the plugin image defaults to the operator image. Override it with `telemetry.grafana.pluginImage`. |
| Pull secrets | added to the VM CRs, Grafana's deployment, the gateway, the log agent, and VMAlert | `global.imagePullSecrets` (must be `{name: ...}` objects, enforced by `telemetry-validation.yaml`), plus `grafana-operator.imagePullSecrets` |
| Dashboards | embedded in the chart with `.Files.Get`. Nothing is fetched from grafana.com. | — |
| Telemetry CRDs | embedded in the crd-installer (in the operator image). They are only installed when `telemetry.crds.victoriaMetrics` / `.grafana` is set (`TestCrdInstallerTelemetryGroupsAreOptIn`). | — |

`TestTelemetryChartUsesPrivateRegistry` renders the full profile with a mirror
and checks every telemetry image. **If you add an image to the chart, use
`telemetry.registryPrefix` and `telemetry.imagePullSecrets`, and add it to that test.**
Never let an upstream operator choose an image silently, because mirroring tools
can't see images chosen that way.

**Known gaps and quirks (not fixed here):**
- The VM CRD-upgrade hook still pulls `busybox:latest`, which is prefixed but not pinned.
- The prefix keeps the original host for non-Docker-Hub images. For example,
  `registry.k8s.io/kubectl` becomes `<mirror>/registry.k8s.io/kubectl`. The mirror's
  layout has to match.
- The W&B operator image (and so the Grafana plugins) is redirected through
  `wandb-operator.image.repository`, not through `global.image.registry`.
- Pull secrets have to exist in the **telemetry** namespace, which can differ
  from the release namespace.
- `docs/monitoring.md` has no air-gap section yet. Which values `wsm` sets, and
  whether it renders the chart with telemetry on when it builds its mirror list,
  is decided in the `wsm` repo, not here.
- Forward mode needs the customer's OTLP endpoint to be reachable from inside the
  air gap.

## Design decisions (and why)

- **Helm deploys the stack, and the operator only wires it up.** The stack depends on
  third-party operators and CRDs (VictoriaMetrics operator, Grafana operator) that
  are installed as chart dependencies. Leaving their lifecycle in Helm keeps the
  operator out of upgrading other operators. The cost is that the two sides
  agree on Service names and ports by convention (see invariants).
- **Config is a watched ConfigMap, not operator flags or env vars.** Turning
  telemetry on or off, or switching modes, is a `helm upgrade` that changes the
  ConfigMap. The operator picks it up without a restart.
  `TestTelemetryChartRendersRuntimeConfigWithoutOperatorEnvPassthrough` guards this.
- **A missing ConfigMap means off. A bad ConfigMap is an error.** If the ConfigMap
  is missing, telemetry is disabled, which is safe. If it is present but broken
  (an unparseable `TELEMETRY_ENABLED`, a missing secret name while enabled), the
  load fails and **the whole `WeightsAndBiases` reconcile returns an error**, for
  every CR, not just the telemetry steps.
- **Pods read their settings from one Secret through `secretKeyRef`.** All of the
  connection info lives in one Secret, and the server manifest can refer to its fields
  by name (`type: telemetry`). The operator's own allowlists add the same
  env for apps whose manifest doesn't declare it. Because the manifest and user
  always win, a manifest can override any value the operator would inject.
- **Read endpoints are not for apps.** The Victoria read URLs are in status and
  in the Secret for operator-side consumers (the support bundle). They are never
  pod env. `TestReadEndpointsAreNotApplicationEnvVars` enforces this.
- **Readiness is checked without importing Victoria or Grafana Go types.**
  Their status shapes differ (`Available`/`Ready`/`Reconciled` conditions,
  `status.stage`, `stageStatus`, `updateStatus: operational`), so
  `telemetryObjectReady` uses a set of heuristics instead of adding their Go types as
  dependencies.
- **Telemetry never blocks W&B.** No part of the install waits on
  `TelemetryStatus.Ready`. Its only consumer is the support bundle, which skips
  its Victoria collectors until the stack is Ready.
- **One Secret name per release.** The Secret name comes from Helm
  (`telemetry.otel.secretName`). Every CR in a namespace shares it, and each CR
  adds itself as an owner (`SetOwnerReference`, not a controller reference). This
  works because the contents depend only on the cluster-wide config.

## Invariants that are easy to break

- **Service names and ports in `config.go` must match the Helm charts.**
  `TestTelemetryReadEndpointsMatchChartServices` checks the read endpoints. The
  gateway and StatsD values are only checked by string assertions in the chart
  tests. If you change one side, change the other. Note that VMSingle's
  *Service* is on 8428 but the pod listens on 8429, so a port-forward straight to
  the pod needs 8429.
- **Adding a telemetry env var touches several places:**
  1. the const in `env.go`
  2. the `SecretKeyForField` mapping
  3. the `desiredData` map in `secret.go`
  4. the matching field on `apiv2.TelemetryConnectionStatus` and in
     `summarizeTelemetryConnectionStatus`. This is an API change, so run
     `make manifests generate sync-crd-embed`.
  5. the field lists in `workload.go`

  Miss one, and the var silently resolves to nothing. `pods.go` skips sources
  whose field it can't map.
- **StatsD:** keep the pod identity vars, keep `GORILLA_STATSD_ADDRESS` as one URL,
  and keep the histogram mapping. See "DogStatsD" above. Breaking any of the three
  loses metrics **silently**.
- **Protocol:** only `http/protobuf` works end to end. See the gRPC warning above.
- **The allowlists are keyed by server-manifest app names.** A new gorilla or weave
  app sends no operator-injected telemetry until it is added to `otelWorkloads`,
  `statsdWorkloads`, or `datadogWorkloads`. The exception is a manifest that
  declares the sources itself.
- **Status readiness covers a fixed list of objects** (`telemetryResourceRefs`,
  with names like `victoria-instance` and `victoria-agent`). If the chart renames
  or adds a core component, update the list, or the status will show `Pending`
  forever, or report Ready while the new component is missing.
- **Gateway pipeline changes live in the chart, not here.** Receivers,
  `spanmetrics` dimensions (watch the series count, since `graphql.operationName`
  is high-cardinality), and the forwarding exporter are all in
  `deploy/telemetry/templates/telemetry-otlp-gateway.yaml`.
- **Other packages depend on this one.** `internal/observability/supportbundle`
  uses `TelemetryRuntimeConfig`, `ResolveEndpoints`, and `Status.TelemetryStatus.Ready`
  to decide what to collect and which namespaces to grant. If you change exported
  names or readiness rules, check it too.

Further reading: `docs/monitoring.md` (modes, Helm values, profiles in
`deploy/operator/profiles/`, and the upgrade path from `off`, which needs a CRD-only
upgrade first). The dashboards are in `deploy/telemetry/dashboards/`.
