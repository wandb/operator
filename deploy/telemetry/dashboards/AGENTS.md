# AGENTS.md

Scope: the Grafana dashboards shipped by the `deploy/telemetry` Helm chart, and
everything needed to change them or add new ones. For how telemetry reaches W&B
pods (modes, endpoints, env vars, version pins, air-gap) read
`internal/observability/telemetry/AGENTS.md`.

## How it works end to end

```
W&B pods ──OTLP / DogStatsD / Datadog traces──▶ OTLP gateway ──▶ VMSingle (metrics)
infra exporters, kubelet, KSM, operator ──scraped by VMAgent──▶ VMSingle
                                                               VLSingle (logs), VTSingle (traces)
                                                                        │
deploy/telemetry/dashboards/*.json ──.Files.Get──▶ GrafanaDashboard CRs ─┤
deploy/telemetry/templates/telemetry-ui.yaml ──▶ GrafanaDatasource CRs ──┤
                                                                        ▼
                     grafana-operator ──pushes into──▶ Grafana (one per W&B install)
```

- **Helm creates everything.** The operator doesn't create Grafana, its
  datasources or its dashboards. It only wires telemetry env vars into pods and
  reports readiness.
- **Only `mode: full` has Grafana.** `telemetry.uiEnabled` gates the whole of
  `telemetry-ui.yaml`, so forward/off installs have no dashboards.
- **The `Grafana` CR** comes from `telemetry.grafana` in `templates/_helpers.tpl`:
  - Rendered by `deploy/operator/templates/telemetry-grafana.yaml` when the
    telemetry chart is a subchart, or by `telemetry-ui.yaml` when it is
    installed standalone.
  - Labelled `dashboards: grafana`. Every datasource and dashboard CR selects
    it with `instanceSelector.matchLabels: {dashboards: grafana}`.
  - Grafana 12.3.0, served under the sub-path `/console/grafana/`.
  - Anonymous **Viewer** access, no login form.
  - Home dashboard is `wandb-telemetry-overview`.
  - Plugins are copied from the operator image by an init container, never
    downloaded.
- **Grafana is disposable. No change survives unless it is in Git.**
  - Grafana has no persistent volume.
  - The grafana-operator re-applies the CR JSON, overwriting UI edits.
  - Anonymous users are Viewers and can't save.
  - Edit in the UI freely, then export the JSON back into this folder.
- **One Grafana per W&B install, and it only sees that install's data.**
  Fleet or cross-customer dashboards would be empty here by construction.

## The dashboards

| File | uid | Answers | `$namespace`? |
|------|-----|---------|---------------|
| `wandb-telemetry-overview.json` | `wandb-telemetry-overview` | Is the install and its infra (MySQL, Redis, Kafka/Bufstream, ClickHouse, SeaweedFS, k8s) healthy? The home page. | yes |
| `wandb-application.json` | `wandb-application` | Is the W&B app slow or erroring for users? Covers API, GraphQL, FileStream, run keys, node/PV capacity. | yes |
| `wandb-field-investigation.json` | `wandb-field-investigation` | Triage entry point for support. Links to the deep-dives. | yes |
| `wandb-managed-install-performance.json` | `wandb-managed-install-performance` | Performance of operator-managed infra. | yes |
| `wandb-operator-health.json` | `wandb-operator-health` | Is the operator itself reconciling healthily? | no (operator-scoped) |

All of them land in the Grafana folder `W&B`. Recent history:
`git log --oneline -- deploy/telemetry/dashboards`. For example, #469/#470/#473
added panels and #286 moved Kafka to Bufstream metrics.

## Before you build: decide if it is a new board or new panels

Prefer adding a section to an existing board. Use this to pick one:

- User-facing slowness or errors → `wandb-application`
- An infra component → `wandb-telemetry-overview` or
  `wandb-managed-install-performance`
- Operator behaviour → `wandb-operator-health`
- Triage starting points → `wandb-field-investigation`

A new board is justified when it answers a distinct question for a distinct
reader, such as a deep-dive on one component. If you add one, link to it from
the relevant existing board, as field-investigation does.

To port a DataDog dashboard, use the `convert-datadog-dashboard` skill
(`.agents/skills/convert-datadog-dashboard/`).

## Getting the data

Most empty panels come from a metric that is never collected, not from a PromQL
bug. Find the series first and write the panel second.

**Local stack:** set `"observabilityMode": "full"` in `tilt-settings.star`.
Tilt then port-forwards these:

| Tilt link | URL | Use it for |
|-----------|-----|------------|
| Grafana | `http://localhost:3000/console/grafana/` | Explore, prototyping panels, viewing boards |
| VictoriaMetrics UI | `http://localhost:8428/vmui/` (pod port 8429) | Find metric names and labels, test MetricsQL |
| VictoriaLogs UI | `http://localhost:9428/select/vmui/` | LogsQL |
| VictoriaTraces UI | `http://localhost:10428/select/vmui/` | Traces |

These calls show what exists:

```bash
curl -s localhost:8428/api/v1/label/__name__/values | jq -r '.data[]' | grep -i <thing>   # metric names
curl -s 'localhost:8428/api/v1/series?match[]=<metric>' | jq '.data[0]'                  # its labels
curl -s 'localhost:8428/api/v1/query?query=<promql>' | jq '.data.result | length'        # does the query return data?
```

The W&B app only emits metrics when there is traffic. Log in, create a run, and
use the UI before you decide a panel is broken.

**Where each metric family comes from:**

| Prefix | Source | To add a new source |
|--------|--------|---------------------|
| `http_server_*`, `db_client_*`, `db_sql_*`, `gorilla_*` | W&B apps → OTLP or DogStatsD → OTLP gateway → VM. Filter by `service_name` (e.g. `"gorilla"`). | Instrument the app (gorilla lives in `wandb/core`). The gateway is in `templates/telemetry-otlp-gateway.yaml`. |
| `traces_spanmetrics_*` | Gateway spanmetrics connector, built from traces. Gives per-operation rate, errors and latency without app metrics, and carries trace-ID exemplars. | The connector config is in the gateway template. |
| `mysql_global_*`, `bufstream_*`, `SeaweedFS_*`, redis, clickhouse | `VMPodScrape`/`VMServiceScrape` in `templates/telemetry-scrapes.yaml` | Add a scrape there (a chart change, not a dashboard change). |
| `container_*`, `kubelet_volume_stats_*` | Kubelet cAdvisor and volume-stats `VMNodeScrape`s | — |
| `kube_*` | kube-state-metrics | Not every KSM metric exists in the Tilt stack (e.g. `kube_pod_container_info`). |
| `controller_runtime_*`, `workqueue_*`, `rest_client_*`, `wandb_*` | Operator `/metrics` (`wandb-operator` VMServiceScrape). `wandb_*` are custom gauges such as `wandb_application_info`, `wandb_weightsandbiases_ready` and `wandb_infra_state`. | Register a new gauge in the operator. |

**Known traps:**
- **Kafka is Bufstream.** JMX `kafka_server_*` doesn't exist; use `bufstream_*`
  (#286).
  - `bufstream_status` 0 means healthy.
  - Lag is `bufstream_kafka_consumer_group_offset_lag`.
  - Latency is `bufstream_kafka_request_latency_seconds_bucket`.
- **Operator metrics share names with every other controller-runtime process**
  in the stack: grafana-operator, the VM operator and the ClickHouse operator.
  - Scope them with `job=~"(.*/)?wandb-operator"`. All of operator-health does.
  - `wandb_*` is unique and needs no filter.
- **DogStatsD names are mapped by the gateway.** Check the real name in vmui
  rather than guessing from the app code. Timers become histograms (#466).
- **Log panels:** none ship yet, but the `${DS_VICTORIALOGS}` datasource exists.
  LogsQL is not PromQL; prototype in the VictoriaLogs UI first.
- **Alerts are not dashboards.** Default alert rules live as a `VMRule` in
  `templates/telemetry-alerting.yaml`. Grafana has no alerting configured.

## Building it

1. **Prototype in Grafana.** Use Explore, or a scratch dashboard you never
   intend to save there. Copy the final query and panel JSON into the file.
2. **Edit the JSON in this folder.** It is the source of truth; there is no
   generator, jsonnet or transform. Keep two-space indentation.
   - New board: copy an existing file and replace the panels. Then set a new
     `uid` (`wandb-<topic>`), `title` (`W&B <Topic>`) and `tags`.
   - JSON exported from Grafana: remove `id`, `iteration` and `version` churn.
     Swap every resolved datasource uid back to the `${DS_…}` placeholder. Keep
     `__inputs`.
   - Panel `id`s must be unique within a board. `gridPos` must not overlap or
     exceed `x + w = 24`.
3. **New boards only:** wire the file in `templates/telemetry-ui.yaml`.
   - There is no auto-discovery. Copy an existing `GrafanaDashboard` block.
   - Set `metadata.name` = `spec.uid` = the JSON `uid` = the filename stem.
   - Keep `folder: W&B`.
   - List every `${DS_…}` the JSON uses under `datasources:`.
4. **Render the chart.** Rendering checks only that the template parses:
   ```bash
   helm template t deploy/telemetry --set mode=full --set grafana.pluginImage=x \
     | grep -A3 'kind: GrafanaDashboard'
   jq empty deploy/telemetry/dashboards/*.json      # JSON is valid
   go test ./internal/observability/telemetry/ -run TestTelemetryChart   # skips if helm is missing
   ```
   No test parses panels or PromQL, so a broken query only shows up live.
5. **Verify live.**
   - Either wait for the grafana-operator to sync after the operator
     redeploys, or load the file into the running Grafana with
     `POST /console/grafana/api/dashboards/import`. The import resolves the
     `${DS_…}` inputs and needs no rebuild.
   - The import needs an admin, not the anonymous Viewer. The grafana-operator
     keeps the admin credentials in a Secret named
     `grafana-admin-credentials` in the telemetry namespace.
   - Every panel should show data, or its note should explain when it is
     legitimately empty.
   - Look at the board with real traffic, then check it with the namespace
     dropdown on another install, if you have one.

## Datasources

The chart creates three datasources with **fixed uids**. Dashboards refer to
them only through `__inputs` placeholders, never by uid:

| Placeholder | Datasource / uid | Grafana type | Notes |
|-------------|------------------|--------------|-------|
| `${DS_VICTORIAMETRICS}` | VictoriaMetrics / `victoriametrics` | `prometheus` | Must stay `prometheus`: Metrics Drilldown rejects the VM plugin type (#382). Default datasource. Exemplars link to traces. Accepts PromQL and MetricsQL extensions. |
| `${DS_VICTORIATRACES}` | VictoriaTraces / `victoriatraces` | `tempo` | VTSingle's Tempo-compatible API (#368). Traces link to logs by `service.name`. |
| `${DS_VICTORIALOGS}` | VictoriaLogs / `victorialogs` | `victoriametrics-logs-datasource` | Plugin bundled in the operator image. |

- A placeholder must be in the JSON's `__inputs` **and** in that dashboard's
  `datasources:` mapping in `telemetry-ui.yaml`. Otherwise it stays literal
  and panels error. Mapping one the JSON doesn't use is harmless.
- Today every panel queries `${DS_VICTORIAMETRICS}`. Traces are reached through
  the **"Open Traces in Explore"** dashboard link (copy its URL from an existing
  board) and through `traces_spanmetrics_*`.
- New plugins or panel types outside core Grafana would also need adding to
  `make download-grafana-plugins` and the operator image, because Grafana can't
  download anything. Avoid them.

## House conventions (reviewers enforce these)

- **Skeleton:**
  - `schemaVersion: 39`, `refresh: "30s"`, `graphTooltip: 1` (shared crosshair).
  - `time.from` is `now-3h` or `now-6h`; `timezone: browser`; `editable: true`.
  - `tags` start with `"wandb"`.
  - Cross-board `links` use `/d/<uid>`.
- **`namespace` variable:** every board except operator-health has exactly one
  variable.
  - It is `label_values(wandb_application_info, namespace)`, labelled
    "W&B Namespace", with a regex that hides system namespaces.
  - Copy the block exactly from an existing board.
  - Install-scoped queries filter `namespace="$namespace"`. Operator-scoped
    queries filter by `job` instead.
  - No other variables.
- **Explanations are mandatory.** Boards without them were rejected.
  - Each board opens with a full-width (w=24) markdown `text` header. It covers
    which question the board answers, who it is for, how to read the sections,
    the namespace dropdown, and where to go next.
  - Graphs are usually w=16, with an 8-wide `text` note beside them titled
    `About: <panel title>`.
  - The note body is `**What it shows** — … **What bad looks like** — …`.
- **Rows:** a `row` panel (`collapsed: false`, w=24, h=1) per section.
- **Timeseries:**
  - `fieldConfig.defaults` sets a `unit` and `min: 0`.
  - `options.legend` is `{displayMode: table, placement: bottom, calcs: [mean, max]}`.
  - `options.tooltip.mode` is `multi`.
  - Rates use `[$__rate_interval]`. Latency is `histogram_quantile` over
    `sum by (le, …)`.
- **Stat:** `reduceOptions.calcs: ["lastNotNull"]`, `colorMode: value`,
  `graphMode: none`, and absolute thresholds (red → yellow → green for "higher
  is better").
- **Panel types:** only `row`, `stat`, `timeseries`, `table`, `bargauge` and
  `text`. For label-based instant views (versions, states) use a `table` with
  an organize transform, as in "Service Image Versions" in
  `wandb-field-investigation.json`.
- **Content:** no customer names, namespaces, hostnames or links to internal
  tools. These boards ship to every customer.
