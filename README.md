# W&B Operator

A Kubernetes operator for deploying and managing self-hosted [Weights & Biases](https://wandb.ai)
on your own cluster.

This branch contains Operator v2. Maintenance and release history for the
legacy Operator v1 line are available on the [`v1` branch](https://github.com/wandb/operator/tree/v1).

## Description

The operator turns a single `WeightsAndBiases` custom resource into a fully running
W&B platform. You declare the desired state — version, scale, networking, and which
backing services to use — and the operator reconciles the application together with
its dependencies (database, cache, message queue, object storage, and analytics
store) to match.

It supports two modes for backing infrastructure:

- **Managed**: the operator provisions and operates dependencies in-cluster through
  bundled component operators:
  1. MySQL via [Moco](https://github.com/cybozu-go/moco)
  2. Redis
  3. Kafka via [Strimzi](https://strimzi.io/)
  4. Object Storage via
    [SeaweedFS](https://github.com/seaweedfs/seaweedfs)
  5. [ClickHouse](https://github.com/Altinity/clickhouse-operator)
- **External**: you point the resource at infrastructure you already run (for
  example a managed cloud database or object store) and the operator connects to it
  instead of provisioning its own.

An optional telemetry stack ([VictoriaMetrics](https://victoriametrics.com/) and
[Grafana](https://grafana.com/)) can be enabled to collect metrics and ship
pre-built dashboards for the deployment.

### Custom Resources

| Kind | Group/Version | Purpose |
| --- | --- | --- |
| `WeightsAndBiases` | `apps.wandb.com/v2` | Top-level desired state for a W&B deployment and its backing services. |
| `Application` | `apps.wandb.com/v2` | Lower-level building block the operator uses to render a workload (Deployment, Service, Ingress/HTTPRoute, autoscaling, jobs) for a component. |

`v1` of `WeightsAndBiases` is still served; a conversion webhook converts between
`v1` and `v2`.

## Installation

The operator and its component dependencies are distributed as a Helm chart
([`deploy/operator`](deploy/operator)), published as an OCI artifact.

The bundled MOCO chart is enabled by default and requires Kubernetes 1.30 or newer.
For upgrades from MOCO 0.26 to 0.29 with Helm 4, leave `helmHooks.enabled` on.
The pre-upgrade hook removes the obsolete MySQLCluster conversion webhook and
its injected CA together when the release owns the CRD and only `v1beta2` is
in use. This prevents an invalid partial webhook during server-side apply.

```bash
helm install wandb-operator \
  oci://us-docker.pkg.dev/wandb-production/public/wandb/charts/operator \
  --version <operator-version> \
  --namespace wandb-operators --create-namespace
```

Operator v2 is published through this OCI path. The `wandb/operator` chart in
the legacy `charts.wandb.ai` Helm repository is Operator v1; do not use that
repository to install or upgrade Operator v2.

Then apply a `WeightsAndBiases` resource describing your deployment:

```yaml
apiVersion: apps.wandb.com/v2
kind: WeightsAndBiases
metadata:
  name: wandb
  namespace: wandb
spec:
  size: small
  retentionPolicy:
    onDelete: detach
  wandb:
    version: <wandb-version>
  networking:
    mode: ingress
    ingress:
      ingressClassName: nginx
```

```bash
kubectl apply -f wandb.yaml
```

The operator reconciles the resource, brings up the requested backing services,
and rolls out the W&B application. See [networking configuration](docs/networking.md)
for managed and external Ingress behavior, and
[`deploy/operator/values.yaml`](deploy/operator/values.yaml) for the available
chart options and which component operators are enabled.

### Gateway API TLS options

Implementation-specific Gateway TLS settings can be passed through an explicit
listener's `tls.options` map. For example, a Google-managed Compute SSL
certificate can be attached to a global GKE Gateway as follows:

```yaml
spec:
  wandb:
    hostname: https://wandb.example.com
  networking:
    mode: gateway
    gatewayAPI:
      listenerName: https
      gateway:
        managed: true
        gatewayClassName: gke-l7-global-external-managed
        listeners:
          - name: https
            hostname: wandb.example.com
            port: 443
            protocol: HTTPS
            tls:
              mode: Terminate
              options:
                networking.gke.io/pre-shared-certs: wandb-cert
```

For a regional GKE Gateway backed by Certificate Manager, use
`networking.gke.io/cert-manager-certs` instead. Global Certificate Manager
certificate maps remain Gateway metadata annotations and should be configured
under `spec.networking.annotations` with the key `networking.gke.io/certmap`.

### Custom CA certificates (air-gapped / private registry)

When the operator must reach a private OCI registry served with a self-signed or
corporate CA — for example to pull the server manifest in an air-gapped install —
provide the CA at install time via `wandb-operator.caCerts`. The certs are mounted
into the operator pod and added to `SSL_CERT_DIR` additively, so the system trust
bundle (and any public roots) is preserved.

Provide the CA one of three ways:

```yaml
# values.yaml — pick ONE source
wandb-operator:
  caCerts:
    # 1. inline PEM blocks (synthesized into a Secret by the chart)
    certs:
      - |
        -----BEGIN CERTIFICATE-----
        ...
        -----END CERTIFICATE-----
    # 2. or an existing Secret whose keys are PEM certs
    existingSecret: my-registry-ca
    # 3. or an existing ConfigMap whose keys are PEM certs
    existingConfigMap: my-registry-ca
```

```bash
# e.g. mount a CA file straight from disk
helm install wandb-operator oci://.../charts/operator \
  --namespace wandb-operators --create-namespace \
  --set-file 'wandb-operator.caCerts.certs[0]=./registry-ca.crt'
```

This trusts the CA for the operator's own egress (the server-manifest pull). To
trust a CA on the W&B **application** workloads instead, use
`spec.global.customCACerts` / `spec.global.caCertsConfigMap` on the
`WeightsAndBiases` resource.

## Documentation

- [Configuration API](docs/config-api.md)
- [Infrastructure Connection Settings](docs/infra-connection-settings.md)
- [Migrating from Operator v1 to v2](docs/migrating-v1-to-v2.md)
- [Monitoring and Telemetry Guide](docs/monitoring.md)
- [Deploying on OpenShift](docs/openshift.md)
- [Setting Up Console v2](docs/console-v2-setup.md)
- [Deploying Watchtower](docs/watchtower-deployment.md)

## Development

### Prerequisites

- A Kubernetes cluster (e.g. [kind](https://kind.sigs.k8s.io/))
- [Tilt](https://tilt.dev/)
- [Kubebuilder](https://book.kubebuilder.io/quick-start.html)
- [Kustomize](https://kustomize.io/)
- [jq](https://stedolan.github.io/jq/) for some helper scripts
- [helm](https://github.com/helm/helm)

### Install Chart Testing

In order to lint and test your helm chart for creating a release, please install helm's `ct` command:

```bash
brew install chart-testing
```

If any new chart has been updated, or installed, you can run the following command to ensure everything is good!

```bash
ct lint --config deploy/ct.yaml
```

#### Install Kind

A kubernetes cluster is required to run the operator. [kind](https://kind.sigs.k8s.io/) is recommended for local development. Install `kind` and
create a cluster:

```bash
brew install kind
```

#### Create a Cluster

```bash
kind create cluster
```

This will create a new kind cluster with the name `kind`. The kubernetes context will be called `kind-kind`.

Alternatively, you can use the provided scripts to manage the kind cluster.

```bash
# Create cluster
./hack/scripts/setup_kind.sh

# Create a cluster with a specific Kubernetes version and two worker nodes
./hack/scripts/setup_kind.sh 2 --kubernetes-version 1.35

# Select an exact patch version
./hack/scripts/setup_kind.sh --kubernetes-version v1.35.2

# Delete cluster
./hack/scripts/teardown_kind.sh
```

The optional version selects a `kindest/node` image; `1.35` selects `v1.35.0`.
Use an image supported by your installed [kind release](https://github.com/kubernetes-sigs/kind/releases).
Without a version, kind uses its default image. An existing cluster is reused only
if its nodes match the requested minor or exact patch version; the script does
not recreate mismatched clusters automatically.

#### Install Tilt

[Tilt](https://tilt.dev/) is a tool for local development of Kubernetes applications. Install `tilt`:

```bash
brew install tilt
```

#### Install Kubebuilder

[kubebuilder](https://book.kubebuilder.io/quick-start.html) is a tool for building Kubernetes operators. Install `kubebuilder`:

```bash
brew install kubebuilder
```

#### Install Kustomize

[kustomize](https://kustomize.io/) is used to build Kubernetes manifests. Install `kustomize`:

```bash
brew install kustomize
```

### Configuring and Running Tilt

#### Tilt Settings

Tilt reads local settings from `tilt-settings.star`. The file is not checked
into source control; start from `tilt-settings.sample.star` and keep local
overrides there.

The default Tilt setup follows the normal operator install path:

- installs one `wandb-operator` Helm release in `wandb-operators`
- builds the local controller image as `controller:latest`
- creates a `WeightsAndBiases` CR in `wandb`
- uses `networkMode="gateway"` with `http://localhost:8080`
- rewrites non-loopback W&B hostnames through cluster CoreDNS so workloads can
  call the same URL through the local gateway or ingress
- uses the published server manifest repository by default
- keeps telemetry off by default. Set `"observability": {"mode": "full"}` in
  `tilt-settings.star` to enable the [local telemetry stack](docs/monitoring.md#tilt-usage)

Common W&B CR settings are scalar values such as `wandbHostname`,
`wandbVersion`, `size`, `retentionPolicy`, `licenseFile`, `manifestSource`,
and `networkMode`.
Set `networkMode="ingress"` to use the local ingress-nginx path instead of
Gateway API; if `wandbHostname` is not set explicitly, ingress mode uses
`http://wandb.localhost:8080`.

`enableCoreDNSRewrite=True` makes the hostname from `wandbHostname` resolve to
the local Gateway or ingress-nginx Service from inside the cluster. This is
enabled by default for non-loopback hostnames such as `wandb.localhost`. Tilt
updates its marked CoreDNS rules without replacing other CoreDNS configuration.
The rules remain in the development cluster after Tilt stops. Set the option to
`False` when cluster DNS is managed outside this local development setup.
OpenShift is excluded because its DNS Operator owns cluster DNS configuration.

Gateway mode defaults to the loopback-only `http://localhost:8080`. To use the
same external-style URL from the host and from workloads, override it locally:

```python
SETTINGS = {
    "wandbHostname": "http://wandb.localhost:8080",
}
```

Tilt defaults `manifestSource="published"`, which leaves
`spec.wandb.manifestRepository` empty so the W&B CR webhook applies the same
published OCI repository default as production installs. To test repo-local server manifest
definitions, set `manifestSource="local"` and keep
`localManifestPath="hack/testing-manifests/server-manifest"`. The default local
manifest path currently contains `0.79.0`, so also set `wandbVersion="0.79.0"`
when using that local source.

Use `crFile` for custom CR shapes; Tilt treats it as a base CR and still
applies the scalar settings above.

When `useExternalObjectStore=True`, Tilt exposes the test SeaweedFS S3 API at
`http://s3.localhost:8333` by default. The connection Secret uses that same
hostname for direct presigned URLs, Tilt forwards the port for host access, and
CoreDNS resolves it to the SeaweedFS Service for cluster workloads. Override
`externalObjectStoreHostname` or `externalObjectStorePort` if the defaults
conflict with another local service. Keep `enableCoreDNSRewrite=True` unless
the configured hostname already resolves to the SeaweedFS Service in the
cluster. This automatic DNS setup is not supported on OpenShift.

By default, Tilt is configured to only allow connections to the following Kubernetes contexts:

- `docker-desktop`
- `kind-kind`
- `kind-wandb-operator`
- `minikube`
- `orbstack`
- `crc-admin`

Please add any additional contexts to the `allowedContexts` list in your `tilt-settings.star` file.

For CRC/OpenShift Local, run `./hack/scripts/setup_crc.sh` and use the
`crc-admin` context. Tilt auto-enables `openshiftSCC` for CRC, pushes the dev
image through CRC's internal registry, and applies the OpenShift Helm profile.
For other OpenShift clusters, set `openshiftSCC=True` explicitly.

#### Running Tilt

```bash
tilt up
```

#### Cleaning Up Tilt

`tilt down` removes Tilt-managed workloads and Helm releases, but it intentionally does not
fully reset the cluster. The following are expected to survive a normal `tilt down`:

- `cert-manager` and its namespace
- `kube-state-metrics` and its namespace
- operator CRDs, including the W&B CRDs and operator dependency CRDs
- `wandb-operators` and dependency namespaces
- dev PVC-backed data unless the backing operator deletes it

For a true dev reset, use the helper script instead:

```bash
./hack/scripts/tilt-down-dev-clean.sh
```

This performs a safer teardown sequence for local development:

1. Deletes the `WeightsAndBiases` CR
2. Waits for finalizer-driven cleanup while the operators are still running
3. Uninstalls the Tilt-managed Helm releases
4. Deletes dev PVCs and generated secrets for the app
5. Runs `tilt down`

If you are already in the Tilt UI, you can trigger the manual `Dev-Clean` resource first,
then run `tilt down`.

## Testing

### Locally testing external infra

1. Install the WandB CR with Tilt using the default `retentionPolicy="detach"` in `tilt-settings.star`.
2. Delete the WandB CR — infra should be detached but remain in place.
3. Run `./hack/scripts/managed-connections-to-external.sh` to convert the managed connection secrets into external ones.
4. Install the WandB CR with Tilt using a custom `crFile` that points at a CR
   with the external infra connection specs.
5. WandB should now run with externally managed infra.

### Counterfeiter

```bash
go generate ./...
```
