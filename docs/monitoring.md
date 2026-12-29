# Monitoring and Telemetry Guide

This repo now ships a configurable telemetry stack for W&B.

## Behavior

- `telemetry.mode: off`  
  No telemetry stack resources are rendered and the operator does not wire OTEL endpoints.

- `telemetry.mode: forward`  
  The Victoria stack is installed, workloads send OTEL data to the in-cluster gateway, and that gateway forwards OTLP data to a customer-managed endpoint.

- `telemetry.mode: full`  
  The Victoria stack is installed and exposed through in-cluster Grafana dashboards and datasources.

Installed resources in `forward` and `full` modes:
- `VMSingle`, `VMAgent`, `VLSingle`, `VTSingle`
- OTLP gateway collector (`victoria-otlp-gateway`)
- Scrapes (`VMNodeScrape`, `VMPodScrape`, `VMServiceScrape`) when `telemetry.scrape.enabled=true`
- Alerting (`VMRule`, `VMAlert`) when `telemetry.alerting.enabled=true`

Installed resources only in `full` mode:
- Grafana + Victoria datasources

Not installed:
- Perses
- vmui

## Helm Values

For the operator chart, set these under top-level `telemetry`:

```yaml
telemetry:
  mode: forward
  namespace: wandb
  otel:
    secretName: wandb-otel-connection
    protocol: http/protobuf
    serviceName: wandb-service
    resourceAttributes: deployment.environment=prod
  forwarding:
    otlp:
      endpoint: https://otel.example.com
      protocol: http/protobuf
      headers:
        Authorization: Bearer <token>
```

Notes:
- Retention defaults to `1d`.
- `telemetry.mode=forward/full` requires `telemetry.otel.secretName`.
- `telemetry.mode=forward` requires `telemetry.forwarding.otlp.endpoint`.
- The telemetry mode controls the stack behavior, but Helm still needs dependency booleans for the VictoriaMetrics and Grafana operator subcharts.
- When telemetry is enabled, Helm renders `wandb-operator-telemetry-config` in the operator release namespace. The operator reads that ConfigMap through the Kubernetes API and re-reconciles W&B instances when it changes.
- An empty `telemetry.namespace` uses the release namespace. For a hand-written telemetry ConfigMap with an empty or omitted `TELEMETRY_MANAGED_NAMESPACE`, the operator uses the ConfigMap's namespace. Connection Secret endpoints use fully qualified service names in that namespace.
- When telemetry is off, that ConfigMap is not rendered and the operator treats telemetry as disabled.
- Use the preset files in `deploy/operator/profiles/` to avoid remembering those extra flags and to switch modes cleanly on an existing release.
- `helm upgrade --install wandb-operator ./deploy/operator --reset-values -f ./deploy/operator/profiles/telemetry-full.yaml` installs the operator plus the full local telemetry stack.
- `helm upgrade --install wandb-operator ./deploy/operator --reset-values -f ./deploy/operator/profiles/telemetry-off.yaml` disables the telemetry stack and its dependent operators.
- When enabling telemetry on a release installed with `off`, first run an upgrade with `--reuse-values --set telemetry.crds.victoriaMetrics=true` and, for `full`, `--set telemetry.crds.grafana=true`. After it succeeds, run the upgrade with the `telemetry-full.yaml` or `telemetry-forward.yaml` profile.
- `helm install telemetry ./deploy/telemetry --set mode=full --set namespace=<ns>` installs just the telemetry resources and expects the VictoriaMetrics/Grafana operators and CRDs to already exist.
- When rendering YAML manually, use `helm template <release> ./deploy/operator --include-crds ...` so the VictoriaMetrics and Grafana CRDs are present before apply.
- Use `helm rollback` to restore gateway configuration because Helm removes superseded gateway ConfigMaps during upgrades.

## Scraping kubelets without node proxy access

Set `telemetry.scrape.kubeletDirect=true` in the operator chart or
`scrape.kubeletDirect=true` in the standalone telemetry chart. VMagent then
uses its service account token and the existing `nodes/metrics` permission
to scrape each node's HTTPS endpoint. The chart omits the extra
`nodes/proxy` ClusterRole and binding. The default remains the API server
proxy for clusters where VMagent cannot contact or verify kubelets directly.

Before enabling direct access, check that VMagent can reach every node's
kubelet port (usually 10250), that kubelets accept service account tokens
and use webhook authorization, and that their serving certificates cover
the discovered node addresses and chain to the CA mounted with the service
account. Stock Kind's self-signed kubelet certificates do not meet this last
requirement.

On a test cluster, check both targets in VMagent's `/targets` view. Compare
`container_cpu_usage_seconds_total` and `container_memory_working_set_bytes`
by node, namespace, pod and container before and after the change. On nodes
with mounted PVCs that report volume stats, also compare
`kubelet_volume_stats_available_bytes`, `kubelet_volume_stats_capacity_bytes`
and `kubelet_volume_stats_used_bytes` by namespace and claim. If a target
fails or series disappear, restore `kubeletDirect=false` while investigating.

## Private registry pull secrets

The OTLP gateway, log agent and MySQL init job run under their own service
accounts, not the namespace's `default` account. They no longer inherit image
pull secrets attached to `default`. Configure pull secrets explicitly: the
telemetry pods render them through the chart's `telemetry.imagePullSecrets`
helper, and the MySQL init job uses `spec.global.imagePullSecrets` from the
W&B resource. If your registry credentials exist only on the `default`
service account, add them to this configuration before upgrading.

## Upgrading Grafana in full mode

Upgrade the W&B Helm chart and its matching W&B operator image together. The
pre-upgrade installer reads the Grafana resource definitions from that image.
The full profile installs Grafana Operator 5.26.0 and requests Grafana Server
13.2.8 for both new and existing installations.

Before upgrading, record the running server image for recovery. Substitute
your telemetry namespace for `wandb` if needed.

```sh
kubectl -n wandb get deployment grafana-deployment \
  -o jsonpath='{.spec.template.spec.containers[?(@.name=="grafana")].image}{"\n"}'
```

To retain a custom tag, set `telemetry.grafana.version`
in the values passed to Helm (`grafana.version` in the standalone chart).
For a private registry, mirror `grafana/grafana:<tag>` under
`global.image.registry`. The Grafana Operator image uses the separate
`grafana-operator.global.imageRegistry` setting. Reconcile any custom
repository or digest overrides before upgrading. If you manage custom Grafana
resources, check that dashboard, library-panel, and external Grafana URLs start
with `http://` or `https://`. Review HTTP routes that use `cookieConfig`,
`idleTimeout`, or `sessionName` under `sessionPersistence` against the new schema.

The default deployment recreates dashboards and data sources from their
Kubernetes resources. Export any UI-only changes you need to keep. If you
configured persistent Grafana storage, take a consistent database backup
before upgrading. Grafana 13 migrates dashboard and folder storage on startup.
For a rollback with persistent storage, stop Grafana writes and keep the server
stopped until the pre-upgrade database has been restored and the old server
image has been selected. Helm leaves the updated Kubernetes resource definitions
in place. After rolling back the chart, check the Grafana resource's
`spec.version`. The old chart omits that field on standard installs, so a
controller can write a different default during rollback. Set the recorded
version explicitly and verify the running image. These commands restore the
standard 12.3.0 installation.

```sh
kubectl -n wandb patch grafana grafana --type=merge -p '{"spec":{"version":"12.3.0"}}'
kubectl -n wandb wait deployment/grafana-deployment --timeout=3m \
  --for='jsonpath={.spec.template.spec.containers[?(@.name=="grafana")].image}=docker.io/grafana/grafana:12.3.0'
kubectl -n wandb rollout status deployment/grafana-deployment
```

For a mirrored installation, use the previously recorded full image reference.

After upgrading, allow Grafana Operator to recreate the data sources and
dashboards. They can take a reconciliation cycle to appear after Grafana starts.
Open `/console/grafana/`, check the telemetry overview, and
query a known metric, log line, and trace through the three Grafana data
sources. See the [Grafana 13 upgrade guide](https://grafana.com/docs/grafana/latest/upgrade-guide/upgrade-v13/upgrade-v13.0/).

### Using Drilldown

In full mode, the W&B operator image includes the Grafana apps and the
VictoriaLogs data source plugin. Mirror the matching W&B operator image for
an air-gapped install. A custom `telemetry.grafana.pluginImage` must contain
the same bundle. If you override the Grafana server version, check the app
requirements. Metrics Drilldown 3.0.0 requires Grafana 13.1 or newer and
Traces Drilldown 3.2.1 requires Grafana 13.2 or newer.

- In **Drilldown → Metrics**, select **VictoriaMetrics**, choose a metric such
  as `up`, and filter by job.
- In **Drilldown → Traces**, select **VictoriaTraces**, filter by service, and
  open a trace. Grafana reads the VictoriaTraces backend through its Tempo API.
- In **Explore**, select **VictoriaLogs**, switch the query editor to **Code**,
  and click **Drilldown**. The drawer starts with all logs in the selected time
  range, even when the editor already has a query. Choose a field value or
  message pattern to narrow the results. The separate Grafana Logs Drilldown
  app requires Loki.

## Operator Runtime Values

Set OTEL secret defaults under `telemetry.otel`:

```yaml
telemetry:
  otel:
    secretName: wandb-otel-connection
    protocol: http/protobuf
    serviceName: wandb-service
    resourceAttributes: deployment.environment=prod
```

## Tilt Usage

Telemetry is off by default in Tilt. Set `"observabilityMode": "full"` in
`tilt-settings.star` for the local full stack.

Tilt renders the operator chart with `telemetry.mode=full`, enables the
VictoriaMetrics and Grafana operator dependencies, and lets the controller read
the chart-rendered telemetry ConfigMap.

Tilt exposes endpoints for:
- Grafana
- VictoriaMetrics
- VictoriaLogs
- VictoriaTraces

### Direct kubelet scraping on Kind

For a fresh test cluster, add these entries to the `SETTINGS` dictionary in
`tilt-settings.star`, replacing existing keys where necessary.

```python
"kindClusterName": "kubelet-direct",
"allowedContexts": ["kind-kubelet-direct"],
"observabilityMode": "full",
"kubeletDirect": True,
```

The [direct scraping prerequisites](#scraping-kubelets-without-node-proxy-access)
also apply in `forward` mode, which additionally requires a Helm value for
`telemetry.forwarding.otlp.endpoint`. Use `full` for the local test below.

When creating a cluster, `setup_kind.sh` enables
[kubelet serving certificate bootstrap](https://kubernetes.io/docs/tasks/administer-cluster/kubeadm/kubeadm-certs/#kubelet-serving-certs).
It verifies the requester, signature, subject, usages and addresses of
serving requests for the expected Kind nodes. It waits up to two minutes
for issuance and leaves unrelated requests untouched. Setup switches your
kubectl context.

```sh
./hack/scripts/setup_kind.sh
kubectl get csr
tilt up
```

Reusing a cluster skips certificate setup. Choose a new cluster name if
your existing kubelets use self-signed certificates. If bootstrap times
out, compare pending requests with `kubectl get nodes -o wide` and inspect
each request with `kubectl describe csr <name>`. Later certificate rotations
also require separate review.

### Recurring checks in Tilt

With telemetry enabled and `kubeletDirect` set to `True`, Tilt runs
**Telemetry-Verify-Kubelet** every 60 seconds. Open its
[VMagent targets link](http://localhost:8429/targets) to inspect individual
scrapes. The resource waits for its first successful check. After that,
three consecutive failures mark it unready. A successful check restores
readiness.

The verifier expects Tilt's single VMagent pod. For every node it checks
both targets against the node's internal IP on HTTPS port 10250, requires
a successful scrape within two scrape intervals and checks CPU and memory
series in VictoriaMetrics. It also checks the VMNodeScrape CA settings,
the absence of the chart's proxy role and binding, and the VMagent service
account's effective permissions. It requires `get` on `nodes/metrics` and
rejects `get` or `create` on `nodes/proxy`.

To inspect the probe logs or run the check once, use the following commands.
The standalone check uses Kubernetes service proxies and needs permission
to create SubjectAccessReviews. It does not require a local port forward.

```sh
tilt logs Telemetry-Verify-Kubelet
go run ./hack/tilt/verifykubelet --context kind-kubelet-direct --namespace wandb
```

Kind's default hostPath volumes may have no volume statistics. The verifier
warns when `kubelet_volume_stats_available_bytes` is absent. Add
`--require-volume-stats` to the standalone command to require at least one
series when testing a storage driver that reports volume usage.

## Manifest `source.type=telemetry`

The resolved operator-managed telemetry status is published on
`WeightsAndBiases.status.telemetryStatus`, including `ready`, `state`, `mode`,
and nested `connection` details such as the effective protocol, endpoints,
Secret name, gorilla tracer connection, DogStatsD address, and local
Datadog-agent compatibility endpoint. These Datadog-compatible values point at
the in-cluster telemetry gateway; they do not add a Datadog SaaS exporter.

With telemetry enabled, the operator watches the configured telemetry resources
and refreshes readiness when they appear, disappear, or change readiness. Full
mode also watches Grafana.

```bash
kubectl get weightsandbiases <name> -n <namespace> -o jsonpath='{.status.telemetryStatus}'
```

```bash
kubectl get weightsandbiases <name> -n <namespace> -o jsonpath='{.status.telemetryStatus.connection.connectionSecret}'
```

You can source env vars from the operator-managed telemetry secret:

```yaml
env:
  - name: GORILLA_TRACER
    sources:
      - type: telemetry
        field: gorillaTracer
  - name: GORILLA_STATSD_ADDRESS
    sources:
      - type: telemetry
        field: statsdAddress
  - name: DD_TRACE_AGENT_URL
    sources:
      - type: telemetry
        field: datadogTraceAgentURL
  - name: DD_AGENT_HOST
    sources:
      - type: telemetry
        field: datadogTraceAgentHost
  - name: DD_TRACE_AGENT_PORT
    sources:
      - type: telemetry
        field: datadogTraceAgentPort
  - name: OTEL_EXPORTER_OTLP_METRICS_ENDPOINT
    sources:
      - type: telemetry
        field: metricsEndpoint
  - name: OTEL_EXPORTER_OTLP_LOGS_ENDPOINT
    sources:
      - type: telemetry
        field: logsEndpoint
  - name: OTEL_EXPORTER_OTLP_TRACES_ENDPOINT
    sources:
      - type: telemetry
        field: tracesEndpoint
```

## Validation Checklist

1. Render stack:
   - `helm template wandb-operator ./deploy/operator --include-crds -f ./deploy/operator/profiles/telemetry-full.yaml`
   - or `helm template ./deploy/telemetry --set mode=full --set namespace=<telemetry-namespace>`
2. Verify Grafana resources:
   - `kubectl get grafana,grafanadatasource -n <telemetry-namespace>`
3. Verify telemetry secret:
   - `kubectl get secret <configured-secret-name> -n <wandb-namespace> -o yaml`
4. Verify pod env:
   - `kubectl exec -n <wandb-namespace> deploy/<app> -- env | grep OTEL_`
