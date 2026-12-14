# Local operator development.
#
# Tilt keeps the fast local controller loop while installing the operator
# through the same Helm chart path as a normal install.

GENERATED_DIR = "hack/testing-manifests/wandb/.generated"
GENERATED_WANDB_CR = GENERATED_DIR + "/tilt-wandb-cr.yaml"
GENERATED_OPERATOR_VALUES = GENERATED_DIR + "/tilt-operator-values.yaml"
GENERATED_CUSTOM_CA_CONFIGMAP = GENERATED_DIR + "/tilt-custom-ca-configmap.yaml"
GENERATED_LAUNCH_VALUES = GENERATED_DIR + "/tilt-launch-values.yaml"
LAUNCH_PROFILE = "hack/testing-manifests/launch-agent/values.yaml"
LAUNCH_CHART = "https://github.com/wandb/helm-charts/releases/download/launch-agent-0.13.12/launch-agent-0.13.12.tgz"

GATEWAY_API_CRDS_URL = "https://github.com/kubernetes-sigs/gateway-api/releases/download/v1.4.0/standard-install.yaml"
IMG = "controller:latest"

GROUP_DEPENDENCIES = "Dependencies"
GROUP_WANDB_APP = "Wandb-App"
GROUP_TELEMETRY = "Telemetry"
GROUP_WANDB_OPERATOR = "Wandb-Operator"

settings = {
    "allowedContexts": [
        "docker-desktop",
        "minikube",
        "kind-kind",
        "kind-wandb-operator",
        "orbstack",
        "crc-admin",
    ],

    # Operator install settings.
    "operatorNamespace": "wandb-operators",
    "openshiftSCC": False,

    # W&B CR settings.
    "includeCR": True,
    "crFile": "",
    "wandbName": "wandb",
    "wandbNamespace": "wandb",
    "wandbHostname": "http://localhost:8080",
    "wandbVersion": "0.83.0-clickhouse-keeper.2",
    "size": "dev",
    "retentionPolicy": "detach",
    "licenseFile": "",
    "adminConsoleEnabled": False,
    "supportBundleEnabled": True,
    "manifestSource": "published",  # published or local
    "localManifestPath": "hack/testing-manifests/server-manifest",
    "networkMode": "gateway",  # gateway or ingress
    "gatewayClass": "nginx",
    "ingressClass": "nginx",
    "enableCoreDNSRewrite": True,
    "createCA": True,
    "issuerName": "",

    # off, full, forward.
    "observabilityMode": "off",

    "logFormat": "pretty",  # pretty, text, json

    "useExternalMysql": False,
    "useExternalRedis": False,
    "useExternalObjectStore": False,
    "externalObjectStoreHostname": "s3.localhost",
    "externalObjectStorePort": 8333,
    "useCustomCA": False,

    "bootstrapUserEnabled": False,
    "bootstrapUsername": "wandb-dev",
    "bootstrapEmail": "wandb-dev@example.test",
    "bootstrapCAFile": "",
    "bootstrapShowCredentials": True,
    "launchAgentEnabled": False,
    "launchNamespace": "wandb-launch-test",
    "launchRelease": "wandb-launch-test",
    "launchQueue": "operator-test",
    "launchProject": "launch-test",
}

if os.path.exists("tilt-settings.json"):
    fail("tilt-settings.json is no longer supported. Migrate to tilt-settings.star (see tilt-settings.sample.star).")

if not os.path.exists("tilt-settings.star"):
    local("cp tilt-settings.sample.star tilt-settings.star")

load("./tilt-settings.star", "SETTINGS")
settings.update(SETTINGS)


def warn(message):
    print("WARNING: " + message)


def as_bool(value):
    if value == True:
        return True
    if value == False or value == None:
        return False
    return str(value).lower() in ["true", "yes", "1", "on"]


def bool_string(value):
    if value:
        return "true"
    return "false"


def normalize_observability_mode():
    mode = str(settings.get("observabilityMode", "off")).lower()
    if mode in ["off", "full", "forward"]:
        return mode

    fail("observabilityMode must be one of: off, full, forward")


def normalize_network_mode():
    mode = str(settings.get("networkMode", "gateway")).lower()
    if mode in ["gateway", "ingress"]:
        return mode

    fail("networkMode must be one of: gateway, ingress")


def normalize_manifest_source():
    source = str(settings.get("manifestSource", "published")).lower()
    if source in ["published", "local"]:
        return source

    fail("manifestSource must be one of: published, local")


def shell_quote(value):
    return "'" + str(value).replace("'", "'\"'\"'") + "'"


def write_file_cmd(path, contents):
    return "cat > %s <<'EOF'\n%s\nEOF" % (path, contents)


def k8s_yaml_object(obj):
    k8s_yaml(encode_yaml(obj))


def repo_path(path):
    path = str(path)
    if path.startswith("./"):
        return path
    return "./" + path


def validate_local_manifest_path(path):
    path = str(path)
    if path.startswith("/") or path.startswith("../") or "/../" in path or path == "..":
        fail("localManifestPath must be a repo-relative Docker build-context path.")
    if " " in path:
        fail("localManifestPath cannot contain spaces because it is used in a Dockerfile ADD instruction.")
    if not os.path.exists(path):
        fail("manifestSource='local' requires localManifestPath to exist: %s" % path)
    return path


def write_generated_yaml(path, obj):
    local("mkdir -p " + GENERATED_DIR)
    local(write_file_cmd(path, encode_yaml(obj)))
    return path


def helm_supports_take_ownership():
    return str(local("helm upgrade --help | grep -q -- '--take-ownership' && echo true || echo false")).strip() == "true"


def url_host(url):
    rest = str(url)
    if "://" in rest:
        rest = rest.split("://", 1)[1]
    host_port = rest.split("/", 1)[0]
    if "@" in host_port:
        host_port = host_port.split("@", 1)[1]
    parts = host_port.split(":")
    return parts[0]


def url_port(url):
    rest = str(url)
    if "://" in rest:
        rest = rest.split("://", 1)[1]
    host_port = rest.split("/", 1)[0]
    parts = host_port.split(":")
    if len(parts) > 1:
        return int(parts[len(parts) - 1])
    if str(url).startswith("https://"):
        return 443
    return 80


def url_origin(url):
    value = str(url)
    if "://" not in value:
        fail("wandbHostname must include http:// or https://")
    scheme, rest = value.split("://", 1)
    if scheme not in ["http", "https"]:
        fail("wandbHostname must use http:// or https://")
    authority = rest.split("/", 1)[0]
    if authority == "":
        fail("wandbHostname must include a hostname")
    return scheme + "://" + authority


def validate_hostname(name, value):
    value = str(value)
    if value == "" or "://" in value or "/" in value or ":" in value or " " in value:
        fail("%s must be a hostname without a scheme, path, or port" % name)
    return value


def validate_port(name, value):
    port = int(value)
    if port < 1 or port > 65535:
        fail("%s must be between 1 and 65535" % name)
    return port


settings["networkMode"] = normalize_network_mode()
settings["observabilityMode"] = normalize_observability_mode()
settings["manifestSource"] = normalize_manifest_source()
settings["openshiftSCC"] = as_bool(settings.get("openshiftSCC"))
if settings["manifestSource"] == "local":
    settings["localManifestPath"] = validate_local_manifest_path(settings.get("localManifestPath"))

USE_EXTERNAL_MYSQL = as_bool(settings.get("useExternalMysql"))
USE_EXTERNAL_REDIS = as_bool(settings.get("useExternalRedis"))
USE_EXTERNAL_OBJECT_STORE = as_bool(settings.get("useExternalObjectStore"))
USE_CUSTOM_CA = as_bool(settings.get("useCustomCA"))
ADMIN_CONSOLE_ENABLED = as_bool(settings.get("adminConsoleEnabled"))
SUPPORT_BUNDLE_ENABLED = as_bool(settings.get("supportBundleEnabled"))
GRAFANA_PLUGINS_ENABLED = settings.get("observabilityMode") == "full"
USE_EXTERNAL_INFRA = USE_EXTERNAL_MYSQL or USE_EXTERNAL_REDIS or USE_EXTERNAL_OBJECT_STORE
USE_TEST_INFRA_TLS = USE_CUSTOM_CA and (USE_EXTERNAL_MYSQL or USE_EXTERNAL_REDIS)
EXTERNAL_OBJECT_STORE_HOSTNAME = str(settings.get("externalObjectStoreHostname"))
EXTERNAL_OBJECT_STORE_PORT = settings.get("externalObjectStorePort")
if USE_EXTERNAL_OBJECT_STORE:
    EXTERNAL_OBJECT_STORE_HOSTNAME = validate_hostname("externalObjectStoreHostname", EXTERNAL_OBJECT_STORE_HOSTNAME)
    EXTERNAL_OBJECT_STORE_PORT = validate_port("externalObjectStorePort", EXTERNAL_OBJECT_STORE_PORT)

if (USE_EXTERNAL_INFRA or USE_CUSTOM_CA) and not as_bool(settings.get("includeCR")):
    fail("useExternalMysql/useExternalRedis/useExternalObjectStore/useCustomCA require includeCR=True")
if (USE_EXTERNAL_INFRA or USE_CUSTOM_CA) and settings.get("wandbCR", "") != "":
    fail("useExternalMysql/useExternalRedis/useExternalObjectStore/useCustomCA patch generated CRs; use crFile instead of wandbCR")
if ADMIN_CONSOLE_ENABLED and settings.get("wandbCR", "") != "":
    fail("adminConsoleEnabled patches generated CRs; use crFile instead of wandbCR")

watch_settings(ignore=["**/.git", "**/*.out", GENERATED_DIR + "/**"])
update_settings(k8s_upsert_timeout_secs=300)

currentContext = k8s_context()
if currentContext in settings.get("allowedContexts"):
    print("Context is allowed")
else:
    fail("Selected context is not in allow list")

allow_k8s_contexts(settings.get("allowedContexts"))

IS_CRC = "crc" in currentContext or "api-crc-testing" in currentContext
if IS_CRC:
    settings["openshiftSCC"] = True
    default_registry(
        "default-route-openshift-image-registry.apps-crc.testing/%s" % settings.get("operatorNamespace"),
        host_from_cluster="image-registry.openshift-image-registry.svc:5000/%s" % settings.get("operatorNamespace"),
    )

os.putenv("PATH", "./bin:" + os.getenv("PATH"))

load("ext://helm_resource", "helm_repo", "helm_resource")

def operator_dockerfile():
    lines = []
    if ADMIN_CONSOLE_ENABLED:
        # BuildKit reuses the release download stage and skips the production image.
        lines.append(str(read_file("Dockerfile")))
    lines.extend([
        "FROM registry.access.redhat.com/ubi9/ubi",
        "",
        "ADD tilt_bin/manager /manager",
        "ADD tilt_bin/crd-installer /crd-installer",
    ])

    if ADMIN_CONSOLE_ENABLED:
        lines.append("COPY --from=watchtower /release/watchtower /watchtower")

    if GRAFANA_PLUGINS_ENABLED:
        lines.append("COPY tilt_bin/grafana-plugins /opt/wandb/grafana-plugins")

    if settings.get("manifestSource") == "local":
        lines.append("ADD %s /server-manifest" % settings.get("localManifestPath"))

    lines.extend([
        "",
        "RUN mkdir -p /helm/.cache/helm /helm/.config/helm /helm/.local/share/helm && chown -R 65532:65532 /helm",
        "USER 65532:65532",
        "ENV HELM_CACHE_HOME=/helm/.cache/helm",
        "ENV HELM_CONFIG_HOME=/helm/.config/helm",
        "ENV HELM_DATA_HOME=/helm/.local/share/helm",
        "",
    ])

    return "\n".join(lines)


def binary():
    return "CGO_ENABLED=0 GOOS=linux GO111MODULE=on go build -o tilt_bin/manager ./cmd/manager && CGO_ENABLED=0 GOOS=linux GO111MODULE=on go build -o tilt_bin/crd-installer ./cmd/crd-installer"


def managed_endpoint_resource(name, anchor_object, deps, local_port, remote_port, link_name, pod_selector, labels, local_host="localhost", link_path="", links=[]):
    k8s_resource(
        new_name=name,
        objects=[anchor_object],
        discovery_strategy="selectors-only",
        extra_pod_selectors=[pod_selector],
        resource_deps=deps,
        port_forwards=[
            port_forward(local_port, remote_port, name=link_name, link_path=link_path, host=local_host),
        ],
        links=links,
        labels=labels,
    )


def endpoint_anchor(name):
    return {
        "apiVersion": "v1",
        "kind": "ConfigMap",
        "metadata": {
            "name": name,
            "namespace": "default",
        },
        "data": {
            "managed-by": "tilt",
        },
    }


def build_endpoint_anchors(names):
    for name in names:
        k8s_yaml_object(endpoint_anchor(name))


def build_wandb_namespace(namespace):
    k8s_yaml_object({
        "apiVersion": "v1",
        "kind": "Namespace",
        "metadata": {
            "name": namespace,
            "labels": {
                "app.kubernetes.io/managed-by": "tilt",
            },
        },
    })


def build_operator_values(telemetry_namespace):
    telemetry_enabled = settings.get("observabilityMode") != "off"
    grafana_enabled = settings.get("observabilityMode") == "full"

    values = {
        "wandb": {
            "install": False,
        },
        "wandb-operator": {
            "image": {
                "pullPolicy": "IfNotPresent",
            },
            "containers": {
                "operator": {
                    "command": [],
                },
            },
        },
        "victoria-metrics-operator": {
            "enabled": telemetry_enabled,
            "crds": {
                "plain": True,
            },
            "admissionWebhooks": {
                "enabled": False,
            },
        },
        "grafana-operator": {
            "enabled": grafana_enabled,
        },
        "telemetry": {
            "mode": settings.get("observabilityMode"),
            "crds": {
                "victoriaMetrics": telemetry_enabled,
                "grafana": grafana_enabled,
            },
            "namespace": telemetry_namespace,
        },
    }

    manager_entrypoint = ["/manager", "--log-format=" + settings.get("logFormat")]

    values["wandb-operator"]["containers"]["operator"]["command"] = manager_entrypoint

    if settings.get("openshiftSCC"):
        values["wandb-operator"]["podSecurityContext"] = {
            "runAsUser": None,
            "runAsGroup": None,
            "fsGroup": None,
            "fsGroupChangePolicy": None,
        }
        values["wandb-operator"]["containers"]["operator"]["env"] = {
            "OPENSHIFT": {
                "value": "true",
            },
        }
        values["altinity-clickhouse-operator"] = {
            "crdHook": {
                "enabled": False,
            },
        }

    return write_generated_yaml(GENERATED_OPERATOR_VALUES, values)


def helper_flag(name, value):
    if value == None or value == "":
        return ""
    return " --%s %s" % (name, shell_quote(value))


def helper_bool_flag(name, value):
    return " --%s=%s" % (name, bool_string(as_bool(value)))


def configure_bootstrap_admin(cr):
    spec = cr.setdefault("spec", {})
    if cr.get("apiVersion") == "apps.wandb.com/v1":
        spec.setdefault("values", {}).setdefault("global", {})["enableGlobalAdminAPIKey"] = True
    else:
        spec.setdefault("wandb", {})["enableGlobalAdminAPIKey"] = True


def build_wandb_cr():
    if settings.get("wandbCR"):
      return settings.get("wandbCR")
    else:
      cmd = "go run ./hack/tilt/wandbcr"
      cmd += helper_flag("out", GENERATED_WANDB_CR)
      cmd += helper_flag("cr-file", settings.get("crFile", ""))
      cmd += helper_flag("name", settings.get("wandbName"))
      cmd += helper_flag("namespace", settings.get("wandbNamespace"))
      cmd += helper_flag("hostname", settings.get("wandbHostname"))
      cmd += helper_flag("version", settings.get("wandbVersion"))
      cmd += helper_flag("size", settings.get("size"))
      cmd += helper_flag("retention-policy", settings.get("retentionPolicy"))
      cmd += helper_flag("license-file", settings.get("licenseFile", ""))
      cmd += helper_bool_flag("admin-console-enabled", ADMIN_CONSOLE_ENABLED)
      cmd += helper_bool_flag("support-bundle-enabled", SUPPORT_BUNDLE_ENABLED)
      cmd += helper_flag("manifest-source", settings.get("manifestSource"))
      cmd += helper_flag("observability-mode", settings.get("observabilityMode"))
      cmd += helper_flag("network-mode", settings.get("networkMode"))
      cmd += helper_flag("gateway-class", settings.get("gatewayClass"))
      cmd += helper_flag("ingress-class", settings.get("ingressClass"))
      cmd += helper_bool_flag("create-ca", settings.get("createCA"))
      cmd += helper_flag("issuer-name", settings.get("issuerName", ""))
      cmd += helper_bool_flag("external-mysql", USE_EXTERNAL_MYSQL)
      cmd += helper_bool_flag("external-redis", USE_EXTERNAL_REDIS)
      cmd += helper_bool_flag("external-objectstore", USE_EXTERNAL_OBJECT_STORE)
      cmd += helper_bool_flag("custom-ca", USE_CUSTOM_CA)
      if USE_CUSTOM_CA:
          cmd += helper_flag("custom-ca-configmap-out", GENERATED_CUSTOM_CA_CONFIGMAP)
      local(cmd)

      return GENERATED_WANDB_CR


def build_wandb_ca(name, namespace):
    root_cert_name = name + "-root-cert"
    selfsigned_issuer_name = name + "-selfsigned-issuer"
    ca_issuer_name = name + "-ca-issuer"

    k8s_yaml_object({
        "apiVersion": "cert-manager.io/v1",
        "kind": "Issuer",
        "metadata": {
            "name": selfsigned_issuer_name,
            "namespace": namespace,
        },
        "spec": {
            "selfSigned": {},
        },
    })
    k8s_yaml_object({
        "apiVersion": "cert-manager.io/v1",
        "kind": "Certificate",
        "metadata": {
            "name": root_cert_name,
            "namespace": namespace,
        },
        "spec": {
            "secretName": root_cert_name,
            "isCA": True,
            "commonName": "wandb-ca",
            "duration": "210240h",
            "issuerRef": {
                "name": selfsigned_issuer_name,
                "kind": "Issuer",
                "group": "cert-manager.io",
            },
        },
    })
    k8s_yaml_object({
        "apiVersion": "cert-manager.io/v1",
        "kind": "Issuer",
        "metadata": {
            "name": ca_issuer_name,
            "namespace": namespace,
        },
        "spec": {
            "ca": {
                "secretName": root_cert_name,
            },
        },
    })
    k8s_resource(
        new_name="WandB-CA",
        objects=[
            "%s:issuer:%s" % (selfsigned_issuer_name, namespace),
            "%s:certificate:%s" % (root_cert_name, namespace),
            "%s:issuer:%s" % (ca_issuer_name, namespace),
        ],
        resource_deps=["cert-manager"],
        labels=[GROUP_WANDB_APP],
    )


WANDB_CR = build_wandb_cr() if as_bool(settings.get("includeCR")) else ""
WANDB_CR_CONTENT = read_yaml(WANDB_CR) if as_bool(settings.get("includeCR")) else {}
WANDB_NAME = WANDB_CR_CONTENT.get("metadata", {}).get("name", settings.get("wandbName"))
WANDB_NAMESPACE = WANDB_CR_CONTENT.get("metadata", {}).get("namespace", settings.get("wandbNamespace"))
OPERATOR_VALUES = build_operator_values(WANDB_NAMESPACE)
CREATE_WANDB_NAMESPACE = as_bool(settings.get("includeCR")) or settings.get("observabilityMode") != "off"

if WANDB_CR_CONTENT.get("apiVersion") == "apps.wandb.com/v1":
  WANDB_HOSTNAME = WANDB_CR_CONTENT.get("spec", {}).get("values", {}).get("global", {}).get("host", settings.get("wandbHostname"))
  ingress_create = WANDB_CR_CONTENT.get("spec", {}).get("values", {}).get("ingress", {}).get("create", True)
  ingress_install = WANDB_CR_CONTENT.get("spec", {}).get("values", {}).get("ingress", {}).get("install", True)
  LOCAL_NETWORKING_MODE = "ingress" if ingress_install and ingress_create else settings.get("networkMode")
else:
  WANDB_HOSTNAME = WANDB_CR_CONTENT.get("spec", {}).get("wandb", {}).get("hostname", settings.get("wandbHostname"))
  LOCAL_NETWORKING_MODE = WANDB_CR_CONTENT.get("spec", {}).get("networking", {}).get("mode", settings.get("networkMode"))

WANDB_ENDPOINT_PORT = url_port(WANDB_HOSTNAME)
WANDB_ENDPOINT_HOST = url_host(WANDB_HOSTNAME)
LAUNCH_ENABLED = as_bool(settings.get("launchAgentEnabled"))
BOOTSTRAP_ENABLED = as_bool(settings.get("bootstrapUserEnabled")) or LAUNCH_ENABLED
if BOOTSTRAP_ENABLED and not as_bool(settings.get("includeCR")):
    fail("User bootstrap and Launch require includeCR=True")
if BOOTSTRAP_ENABLED:
    configure_bootstrap_admin(WANDB_CR_CONTENT)
if LAUNCH_ENABLED and WANDB_ENDPOINT_HOST in ["localhost", "127.0.0.1", "::1"]:
    fail("Launch requires a pod-reachable wandbHostname, for example http://wandb.localhost:8080 with enableCoreDNSRewrite=True")
if LAUNCH_ENABLED and settings.get("openshiftSCC"):
    fail("The test Launch chart pins UID 1000; this integration currently supports Kind/Kubernetes, not OpenShift SCCs")
if USE_EXTERNAL_OBJECT_STORE:
    if EXTERNAL_OBJECT_STORE_HOSTNAME == WANDB_ENDPOINT_HOST:
        fail("externalObjectStoreHostname must differ from the W&B endpoint hostname")
    if EXTERNAL_OBJECT_STORE_PORT == WANDB_ENDPOINT_PORT:
        fail("externalObjectStorePort must differ from the W&B endpoint port")

COREDNS_REWRITE_RESOURCE = ""
COREDNS_REWRITES = []
COREDNS_REWRITE_DEPS = []
WANDB_COREDNS_REWRITE_TARGET = ""
WANDB_COREDNS_REWRITE_ENABLED = (
    as_bool(settings.get("includeCR")) and
    as_bool(settings.get("enableCoreDNSRewrite")) and
    WANDB_ENDPOINT_HOST not in ["localhost", "127.0.0.1", "::1"]
)

if WANDB_COREDNS_REWRITE_ENABLED:
    if IS_CRC:
        warn("enableCoreDNSRewrite is not supported on OpenShift; configure the OpenShift DNS Operator instead.")
    elif LOCAL_NETWORKING_MODE == "gateway":
        gateway = WANDB_CR_CONTENT.get("spec", {}).get("networking", {}).get("gatewayAPI", {}).get("gateway", {})
        if gateway.get("managed", False):
            gateway_class = gateway.get("gatewayClassName", settings.get("gatewayClass"))
            gateway_service = "%s-gateway-%s" % (WANDB_NAME, gateway_class)
            if len(gateway_service) > 63:
                fail("CoreDNS rewrite does not support generated NGINX Gateway service names longer than 63 characters: %s" % gateway_service)
            WANDB_COREDNS_REWRITE_TARGET = "%s.%s.svc.cluster.local" % (gateway_service, WANDB_NAMESPACE)
            COREDNS_REWRITE_DEPS.append("nginx-gateway-fabric")
        else:
            warn("enableCoreDNSRewrite requires an operator-managed Gateway; skipping the rewrite for the external Gateway reference.")
    elif LOCAL_NETWORKING_MODE == "ingress":
        WANDB_COREDNS_REWRITE_TARGET = "ingress-nginx-controller.ingress-nginx.svc.cluster.local"
        COREDNS_REWRITE_DEPS.append("ingress-nginx-controller")

if WANDB_COREDNS_REWRITE_TARGET:
    COREDNS_REWRITES.append([WANDB_ENDPOINT_HOST, WANDB_COREDNS_REWRITE_TARGET])

if USE_EXTERNAL_OBJECT_STORE:
    if as_bool(settings.get("enableCoreDNSRewrite")):
        if IS_CRC:
            fail("Tilt cannot configure the OpenShift DNS Operator for the external object store. Set a cluster-resolvable externalObjectStoreHostname and enableCoreDNSRewrite=False.")
        COREDNS_REWRITES.append([
            EXTERNAL_OBJECT_STORE_HOSTNAME,
            "seaweedfs.%s.svc.cluster.local" % WANDB_NAMESPACE,
        ])
        COREDNS_REWRITE_DEPS.append("Test-Infra")
    else:
        warn("The external object-store hostname must resolve to seaweedfs.%s.svc.cluster.local from inside the cluster." % WANDB_NAMESPACE)

endpoint_anchors = []
if as_bool(settings.get("includeCR")):
    if LOCAL_NETWORKING_MODE in ["gateway", "ingress"]:
        endpoint_anchors.append("wandb-endpoint-anchor")
    if USE_EXTERNAL_OBJECT_STORE:
        endpoint_anchors.append("s3-endpoint-anchor")

if settings.get("observabilityMode") == "full":
    endpoint_anchors += [
        "telemetry-grafana-endpoint-anchor",
        "telemetry-victoria-metrics-endpoint-anchor",
        "telemetry-victoria-logs-endpoint-anchor",
        "telemetry-victoria-traces-endpoint-anchor",
    ]

if endpoint_anchors:
    build_endpoint_anchors(endpoint_anchors)

if CREATE_WANDB_NAMESPACE:
    build_wandb_namespace(WANDB_NAMESPACE)
    k8s_resource(
        new_name="WandB-Namespace",
        objects=["%s:namespace" % WANDB_NAMESPACE],
        labels=[GROUP_DEPENDENCIES],
    )

if USE_CUSTOM_CA:
    k8s_yaml(GENERATED_CUSTOM_CA_CONFIGMAP)
    k8s_resource(
        new_name="Custom-CA-ConfigMap",
        objects=["wandb-user-ca-certs:configmap:%s" % WANDB_NAMESPACE],
        resource_deps=["WandB-Namespace"],
        labels=[GROUP_WANDB_APP],
    )

local_resource(
    "Operator-Codegen",
    "make manifests generate",
    labels=[GROUP_WANDB_OPERATOR],
)

local_resource(
    "Operator-Build",
    binary(),
    deps=["internal", "pkg", "api", "cmd"],
    resource_deps=["Operator-Codegen"],
    ignore=["*/*/zz_generated.deepcopy.go"],
    labels=[GROUP_WANDB_OPERATOR],
)

if GRAFANA_PLUGINS_ENABLED:
    local_resource(
        "Grafana-Plugins-Download",
        cmd="make download-grafana-plugins GRAFANA_PLUGINS_DIR=tilt_bin/grafana-plugins",
        deps=["Makefile", "hack/scripts/download-grafana-plugins.sh"],
        labels=[GROUP_WANDB_OPERATOR],
    )

local_resource(
    "Operator-Chart-Deps",
    "helm dependency build ./deploy/operator --skip-refresh",
    deps=[
        "deploy/operator/Chart.yaml",
        "deploy/operator/Chart.lock",
        "deploy/telemetry/Chart.yaml",
        "deploy/telemetry/values.yaml",
        "deploy/telemetry/templates",
        "deploy/telemetry/dashboards",
    ],
    labels=[GROUP_DEPENDENCIES],
)

# local_resource(
#     "WandB-CRDs-Apply",
#     "kubectl apply --server-side=true --force-conflicts --field-manager=helm " +
#     "-f config/crd/bases/apps.wandb.com_applications.yaml " +
#     "-f config/crd/bases/apps.wandb.com_weightsandbiases.yaml",
#     resource_deps=["Operator-Codegen"],
#     labels=[GROUP_DEPENDENCIES],
# )
#
# local_resource(
#     "WandB-CRDs-Ready",
#     "kubectl wait --for=condition=established --timeout=120s " +
#     "crd/applications.apps.wandb.com " +
#     "crd/weightsandbiases.apps.wandb.com",
#     resource_deps=["WandB-CRDs-Apply"],
#     labels=[GROUP_DEPENDENCIES],
# )

cert_manager_flags = [
        "--create-namespace",
        "--version=v1.20.2",
        "--set=crds.enabled=true",
        "--set=startupapicheck.enabled=false",
]
cert_manager_deps = []

if LOCAL_NETWORKING_MODE == "gateway":
    if settings.get("openshiftSCC"):
        # OpenShift Ingress Operator owns Gateway API CRDs via a
        # ValidatingAdmissionPolicy and blocks kubectl apply. Just assert
        # the CRDs the wandb chart actually uses are present.
        gateway_crd_check = (
            "kubectl get crd "
            + "gatewayclasses.gateway.networking.k8s.io "
            + "gateways.gateway.networking.k8s.io "
            + "httproutes.gateway.networking.k8s.io "
            + "referencegrants.gateway.networking.k8s.io "
            + "grpcroutes.gateway.networking.k8s.io"
        )
        local_resource(
            "gateway-api-crds",
            gateway_crd_check,
            labels=[GROUP_DEPENDENCIES],
        )
    else:
        local_resource(
            "gateway-api-crds",
            "kubectl apply -f " + GATEWAY_API_CRDS_URL,
            labels=[GROUP_DEPENDENCIES],
        )
    cert_manager_flags.append("--set=config.enableGatewayAPI=true")
    cert_manager_deps.append("gateway-api-crds")

helm_resource(
    "cert-manager",
    chart="oci://quay.io/jetstack/charts/cert-manager",
    namespace="cert-manager",
    flags=cert_manager_flags,
    resource_deps=cert_manager_deps,
    labels=[GROUP_DEPENDENCIES],
)

if USE_EXTERNAL_INFRA:
    test_infra_deps = ["WandB-Namespace"]
    if USE_TEST_INFRA_TLS:
        test_infra_deps.append("cert-manager")

    test_infra_flags = [
        "--create-namespace",
        "--wait",
        "--timeout=10m",
        "--set=mysql.enabled=%s" % bool_string(USE_EXTERNAL_MYSQL),
        "--set=redis.enabled=%s" % bool_string(USE_EXTERNAL_REDIS),
        "--set=seaweedfs.enabled=%s" % bool_string(USE_EXTERNAL_OBJECT_STORE),
        "--set=tls.enabled=%s" % bool_string(USE_TEST_INFRA_TLS),
        "--set=mysql.tls.enabled=%s" % bool_string(USE_CUSTOM_CA and USE_EXTERNAL_MYSQL),
        "--set=redis.tls.enabled=%s" % bool_string(USE_CUSTOM_CA and USE_EXTERNAL_REDIS),
    ]
    if USE_EXTERNAL_OBJECT_STORE:
        test_infra_flags += [
            "--set-string=seaweedfs.connection.host=%s" % EXTERNAL_OBJECT_STORE_HOSTNAME,
            "--set=seaweedfs.service.apiPort=%d" % EXTERNAL_OBJECT_STORE_PORT,
            "--set-string=seaweedfs.cors.allowedOrigins=%s" % url_origin(WANDB_HOSTNAME),
        ]

    helm_resource(
        "Test-Infra",
        chart="./hack/testing-manifests/test-infra",
        release_name="test-infra",
        namespace=WANDB_NAMESPACE,
        flags=test_infra_flags,
        deps=["hack/testing-manifests/test-infra/"],
        resource_deps=test_infra_deps,
        labels=[GROUP_WANDB_APP],
    )

if LOCAL_NETWORKING_MODE == "gateway":
    nginx_gateway_flags = [
        "--create-namespace",
        "--version=2.5.1",
    ]
    if currentContext.startswith("kind-"):
        nginx_gateway_flags += [
            "--set=nginx.service.type=NodePort",
            "--set=nginx.service.nodePorts[0].port=31437",
            "--set=nginx.service.nodePorts[0].listenerPort=8080",
            "--set=nginx.service.nodePorts[1].port=30478",
            "--set=nginx.service.nodePorts[1].listenerPort=8443",
        ]

    helm_resource(
        "nginx-gateway-fabric",
        chart="oci://ghcr.io/nginx/charts/nginx-gateway-fabric",
        namespace="nginx-gateway",
        flags=nginx_gateway_flags,
        resource_deps=["gateway-api-crds"],
        labels=[GROUP_DEPENDENCIES],
    )

if LOCAL_NETWORKING_MODE == "ingress":
    helm_repo(
        "ingress-nginx",
        "https://kubernetes.github.io/ingress-nginx",
        resource_name="ingress-nginx-repo",
        labels=[GROUP_DEPENDENCIES],
    )
    ingress_nginx_flags = [
        "--create-namespace",
        "--version=4.14.1",
        "--set-string=controller.ingressClass=%s" % settings.get("ingressClass"),
        "--set-string=controller.ingressClassResource.name=%s" % settings.get("ingressClass"),
        "--set-string=controller.service.type=ClusterIP",
    ]
    if WANDB_COREDNS_REWRITE_TARGET:
        if str(WANDB_HOSTNAME).startswith("https://"):
            ingress_nginx_flags.append("--set=controller.service.ports.https=%d" % WANDB_ENDPOINT_PORT)
        else:
            ingress_nginx_flags.append("--set=controller.service.ports.http=%d" % WANDB_ENDPOINT_PORT)

    helm_resource(
        "ingress-nginx-controller",
        chart="ingress-nginx/ingress-nginx",
        release_name="ingress-nginx",
        namespace="ingress-nginx",
        flags=ingress_nginx_flags,
        resource_deps=["ingress-nginx-repo"],
        labels=[GROUP_DEPENDENCIES],
    )

if COREDNS_REWRITES:
    coredns_script = "./hack/scripts/coredns-host-rewrite.sh"
    coredns_args = []
    for rewrite in COREDNS_REWRITES:
        coredns_args.append(shell_quote(rewrite[0]))
        coredns_args.append(shell_quote(rewrite[1]))
    local_resource(
        "CoreDNS-Host-Rewrites",
        cmd="%s %s" % (coredns_script, " ".join(coredns_args)),
        deps=[coredns_script],
        resource_deps=COREDNS_REWRITE_DEPS,
        labels=[GROUP_DEPENDENCIES],
    )
    COREDNS_REWRITE_RESOURCE = "CoreDNS-Host-Rewrites"

if USE_EXTERNAL_OBJECT_STORE:
    s3_endpoint_deps = ["Test-Infra"]
    if COREDNS_REWRITE_RESOURCE:
        s3_endpoint_deps.append(COREDNS_REWRITE_RESOURCE)
    managed_endpoint_resource(
        name="S3-Endpoint",
        anchor_object="s3-endpoint-anchor:configmap:default",
        deps=s3_endpoint_deps,
        local_port=EXTERNAL_OBJECT_STORE_PORT,
        remote_port=8333,
        link_name="S3 object store",
        local_host=EXTERNAL_OBJECT_STORE_HOSTNAME,
        pod_selector={
            "app.kubernetes.io/instance": "test-infra",
            "app.kubernetes.io/name": "seaweedfs",
        },
        labels=[GROUP_WANDB_APP],
    )

kube_state_metrics_flags = [
    "--create-namespace",
    "--version=5.27.0",
]
if settings.get("openshiftSCC"):
    # Null the chart's hardcoded 65534 IDs so restricted-v2 assigns valid ones.
    kube_state_metrics_flags += [
        "--set=securityContext.runAsUser=null",
        "--set=securityContext.runAsGroup=null",
        "--set=securityContext.fsGroup=null",
    ]

helm_resource(
    "kube-state-metrics",
    chart="oci://ghcr.io/prometheus-community/charts/kube-state-metrics",
    namespace="kube-state-metrics",
    flags=kube_state_metrics_flags,
    labels=[GROUP_DEPENDENCIES],
)

operator_deps = ["Operator-Chart-Deps", "Operator-Build"]
if GRAFANA_PLUGINS_ENABLED:
    operator_deps.append("Grafana-Plugins-Download")
operator_deps.append("cert-manager")
operator_deps.append("kube-state-metrics")
if LOCAL_NETWORKING_MODE == "gateway":
    operator_deps.append("nginx-gateway-fabric")
if settings.get("observabilityMode") != "off":
    operator_deps.append("WandB-Namespace")
    local_resource(
        "Telemetry-CRDs-Prepare",
        "./hack/scripts/telemetry-crd-manager.sh --namespace %s --release-name wandb-operator --mode %s --values %s" % (
            shell_quote(settings.get("operatorNamespace")),
            shell_quote(settings.get("observabilityMode")),
            shell_quote(OPERATOR_VALUES),
        ),
        deps=["hack/scripts/telemetry-crd-manager.sh"],
        resource_deps=["Operator-Chart-Deps", "Operator-Build"],
        labels=[GROUP_TELEMETRY],
    )
    operator_deps.append("Telemetry-CRDs-Prepare")

operator_flags = ["--create-namespace"]
if helm_supports_take_ownership():
    operator_flags.append("--take-ownership")
else:
    warn("helm does not support --take-ownership; legacy CRD ownership may require Dev-Clean before the operator release can install.")

operator_flags += [
    "-f",
    OPERATOR_VALUES,
]
operator_deps_files = [
    OPERATOR_VALUES,
    "deploy/operator/",
]

if settings.get("openshiftSCC"):
    operator_flags += [
        "--values=./deploy/operator/profiles/openshift.yaml",
    ]
    operator_deps_files.append("deploy/operator/profiles/openshift.yaml")

helm_resource(
    "wandb-operator",
    chart="./deploy/operator",
    release_name="wandb-operator",
    namespace=settings.get("operatorNamespace"),
    flags=operator_flags,
    image_deps=[IMG],
    image_keys=[("wandb-operator.image.repository", "wandb-operator.image.tag")],
    deps=operator_deps_files,
    resource_deps=operator_deps,
    labels=[GROUP_WANDB_OPERATOR],
)

local_resource(
    "Operator-Webhook-Ready",
    cmd="kubectl wait --for=condition=available --timeout=300s -n %s deploy/wandb-operator && " % settings.get("operatorNamespace") +
    "until kubectl get mutatingwebhookconfiguration wandb-operator-mutating-webhook-configuration " +
    "-o jsonpath='{.webhooks[0].clientConfig.caBundle}' | grep -q .; " +
    "do echo 'Waiting for webhook CA bundle to be injected...'; sleep 2; done && echo 'Webhook is ready!'",
    resource_deps=["wandb-operator"],
    labels=[GROUP_WANDB_OPERATOR],
)

local_resource(
    "Dev-Clean",
    "./hack/scripts/tilt-dev-clean.sh" + helper_flag("context", currentContext),
    auto_init=False,
    labels=[GROUP_WANDB_APP],
)

if as_bool(settings.get("includeCR")):
    wandb_deps = ["Operator-Webhook-Ready", "WandB-Namespace"]
    if LOCAL_NETWORKING_MODE == "gateway":
        wandb_deps.append("nginx-gateway-fabric")
    if LOCAL_NETWORKING_MODE == "ingress":
        wandb_deps.append("ingress-nginx-controller")
    if COREDNS_REWRITE_RESOURCE:
        wandb_deps.append(COREDNS_REWRITE_RESOURCE)
    if USE_EXTERNAL_INFRA:
        wandb_deps.append("Test-Infra")
    if USE_EXTERNAL_OBJECT_STORE:
        wandb_deps.append("S3-Endpoint")
    if USE_CUSTOM_CA:
        wandb_deps.append("Custom-CA-ConfigMap")

    if str(WANDB_HOSTNAME).startswith("https://") and as_bool(settings.get("createCA")):
        build_wandb_ca(WANDB_NAME, WANDB_NAMESPACE)
        wandb_deps.append("WandB-CA")

    k8s_yaml_object(WANDB_CR_CONTENT)

    k8s_resource(
        new_name="Wandb",
        objects=["%s:weightsandbiases:%s" % (WANDB_NAME, WANDB_NAMESPACE)],
        resource_deps=wandb_deps,
        labels=[GROUP_WANDB_APP],
    )

    if settings.get("openshiftSCC"):
        # Dev-only frontend-nginx SCC; not shipped (prod uses its own ingress).
        # It needs its fixed image UID: restricted-v2 assigns an arbitrary UID
        # and nonroot-v2 rejects named user, so clone restricted-v2 + RunAsAny.
        frontend_scc_name = "wandb-frontend-anyuid-v2"
        k8s_yaml_object({
            "apiVersion": "security.openshift.io/v1",
            "kind": "SecurityContextConstraints",
            "metadata": {
                "name": frontend_scc_name,
                "labels": {
                    "app.kubernetes.io/managed-by": "tilt",
                },
            },
            "allowHostDirVolumePlugin": False,
            "allowHostIPC": False,
            "allowHostNetwork": False,
            "allowHostPID": False,
            "allowHostPorts": False,
            "allowPrivilegeEscalation": False,
            "allowPrivilegedContainer": False,
            "allowedCapabilities": ["NET_BIND_SERVICE"],
            "readOnlyRootFilesystem": False,
            "requiredDropCapabilities": ["ALL"],
            "runAsUser": {"type": "RunAsAny"},
            "seLinuxContext": {"type": "MustRunAs"},
            "seccompProfiles": ["runtime/default"],
            "fsGroup": {"type": "MustRunAs"},
            "supplementalGroups": {"type": "RunAsAny"},
            "volumes": [
                "configMap",
                "csi",
                "downwardAPI",
                "emptyDir",
                "ephemeral",
                "image",
                "persistentVolumeClaim",
                "projected",
                "secret",
            ],
            "users": [
                "system:serviceaccount:%s:wandb-app" % WANDB_NAMESPACE,
            ],
        })
        k8s_resource(
            new_name="OpenShift-Frontend-SCC",
            objects=["%s:securitycontextconstraints" % frontend_scc_name],
            resource_deps=["WandB-Namespace"],
            labels=[GROUP_WANDB_APP],
        )
        # Stamp required-scc on frontend Deployment; reconcile merge keeps it.
        local_resource(
            "OpenShift-Frontend-SCC-Bind",
            cmd=(
                "until kubectl -n %s get deploy/frontend >/dev/null 2>&1; do " % WANDB_NAMESPACE +
                "echo 'waiting for frontend deployment...'; sleep 3; done && " +
                "kubectl -n %s patch deploy/frontend --type=merge -p " % WANDB_NAMESPACE +
                shell_quote('{"spec":{"template":{"metadata":{"annotations":{"openshift.io/required-scc":"%s"}}}}}' % frontend_scc_name)
            ),
            resource_deps=["Wandb", "OpenShift-Frontend-SCC"],
            labels=[GROUP_WANDB_APP],
        )

    wandb_endpoint_links = []
    if ADMIN_CONSOLE_ENABLED:
        wandb_endpoint_links.append(link(url_origin(WANDB_HOSTNAME) + "/console/", "Console"))
        local_resource(
            "Console-Password",
            ("pw=$(kubectl get secret -n %s -l %s -o jsonpath='{.items[*].data.password}') || exit 1; " +
             "[ -n \"$pw\" ] || { echo 'Console password Secret not found yet; retry once the operator has reconciled.' >&2; exit 1; }; " +
             "printf '%%s' \"$pw\" | base64 -d && echo") % (
                shell_quote(WANDB_NAMESPACE),
                shell_quote("weightsandbiases.apps.wandb.com/name=%s,weightsandbiases.apps.wandb.com/component=watchtower" % WANDB_NAME),
            ),
            auto_init=False,
            labels=[GROUP_WANDB_APP],
        )

    if LOCAL_NETWORKING_MODE == "gateway":
        managed_endpoint_resource(
            name="Wandb-Endpoint",
            anchor_object="wandb-endpoint-anchor:configmap:default",
            deps=["Wandb", "nginx-gateway-fabric"],
            local_port=WANDB_ENDPOINT_PORT,
            remote_port=WANDB_ENDPOINT_PORT,
            link_name="W&B gateway",
            local_host=WANDB_ENDPOINT_HOST,
            links=wandb_endpoint_links,
            pod_selector={
                "app.kubernetes.io/instance": "nginx-gateway-fabric",
                "app.kubernetes.io/managed-by": "nginx-gateway-fabric-nginx",
                "gateway.networking.k8s.io/gateway-name": "wandb-gateway",
            },
            labels=[GROUP_WANDB_APP],
        )
    elif LOCAL_NETWORKING_MODE == "ingress":
        managed_endpoint_resource(
            name="Wandb-Endpoint",
            anchor_object="wandb-endpoint-anchor:configmap:default",
            deps=["Wandb", "ingress-nginx-controller"],
            local_port=WANDB_ENDPOINT_PORT,
            remote_port=80,
            link_name="W&B ingress",
            local_host=WANDB_ENDPOINT_HOST,
            links=wandb_endpoint_links,
            pod_selector={
                "app.kubernetes.io/component": "controller",
                "app.kubernetes.io/instance": "ingress-nginx",
                "app.kubernetes.io/name": "ingress-nginx",
            },
            labels=[GROUP_WANDB_APP],
        )

if BOOTSTRAP_ENABLED:
    bootstrap_common = helper_flag("context", currentContext)
    bootstrap_common += helper_flag("namespace", WANDB_NAMESPACE)
    bootstrap_common += helper_flag("name", WANDB_NAME)
    bootstrap_cmd = "python3 hack/scripts/wandb_dev.py bootstrap" + bootstrap_common
    bootstrap_cmd += helper_flag("base-url", WANDB_HOSTNAME)
    bootstrap_cmd += helper_flag("username", settings.get("bootstrapUsername"))
    bootstrap_cmd += helper_flag("email", settings.get("bootstrapEmail"))
    if settings.get("bootstrapCAFile"):
        bootstrap_cmd += helper_flag("ca-file", settings.get("bootstrapCAFile"))
    elif str(WANDB_HOSTNAME).startswith("https://") and as_bool(settings.get("createCA")):
        bootstrap_cmd += helper_flag("ca-secret", WANDB_NAME + "-root-cert")
    if as_bool(settings.get("bootstrapShowCredentials")):
        bootstrap_cmd += " --show-credentials"

    # Tilt's endpoint readiness does not include the custom resource's status.
    local_resource(
        "WandB-User-Bootstrap",
        cmd=bootstrap_cmd,
        deps=["hack/scripts/wandb_dev.py"],
        resource_deps=["Wandb", "Wandb-Endpoint"],
        labels=[GROUP_WANDB_APP],
    )
    local_resource(
        "WandB-Show-Credentials",
        cmd="python3 hack/scripts/wandb_dev.py show-credentials" + bootstrap_common,
        auto_init=False,
        trigger_mode=TRIGGER_MODE_MANUAL,
        resource_deps=["WandB-User-Bootstrap"],
        labels=[GROUP_WANDB_APP],
    )

if LAUNCH_ENABLED:
    launch_common = bootstrap_common
    launch_common += helper_flag("launch-namespace", settings.get("launchNamespace"))
    launch_common += helper_flag("release", settings.get("launchRelease"))
    launch_common += helper_flag("queue", settings.get("launchQueue"))
    launch_common += helper_flag("project", settings.get("launchProject"))
    launch_deps = ["WandB-User-Bootstrap"]
    if COREDNS_REWRITE_RESOURCE:
        launch_deps.append(COREDNS_REWRITE_RESOURCE)
    if USE_EXTERNAL_OBJECT_STORE:
        launch_deps.append("S3-Endpoint")
    local_resource(
        "Launch-Prepare",
        cmd="uv run hack/scripts/wandb_launch.py prepare" + launch_common + helper_flag("values-output", GENERATED_LAUNCH_VALUES),
        deps=["hack/scripts/wandb_dev.py", "hack/scripts/wandb_launch.py", LAUNCH_PROFILE],
        resource_deps=launch_deps,
        labels=[GROUP_WANDB_APP],
    )
    helm_resource(
        "Launch-Agent",
        chart=LAUNCH_CHART,
        release_name=settings.get("launchRelease"),
        namespace=settings.get("launchNamespace"),
        flags=["--wait", "--timeout=10m", "-f", GENERATED_LAUNCH_VALUES],
        deps=[GENERATED_LAUNCH_VALUES, LAUNCH_PROFILE],
        resource_deps=["Launch-Prepare"],
        labels=[GROUP_WANDB_APP],
    )
    local_resource(
        "Launch-Smoke-Test",
        cmd="uv run hack/scripts/wandb_launch.py smoke" + launch_common,
        auto_init=False,
        trigger_mode=TRIGGER_MODE_MANUAL,
        resource_deps=["Launch-Agent"],
        labels=[GROUP_WANDB_APP],
    )

if settings.get("observabilityMode") == "full":
    managed_endpoint_resource(
        name="Telemetry-Endpoint-Grafana",
        anchor_object="telemetry-grafana-endpoint-anchor:configmap:default",
        deps=["wandb-operator"],
        local_port=3000,
        remote_port=3000,
        link_name="Grafana",
        link_path="/console/grafana/",
        pod_selector={"app": "grafana"},
        labels=[GROUP_TELEMETRY],
    )
    managed_endpoint_resource(
        name="Telemetry-Endpoint-VictoriaMetrics",
        anchor_object="telemetry-victoria-metrics-endpoint-anchor:configmap:default",
        deps=["wandb-operator"],
        local_port=8428,
        remote_port=8429,
        link_name="VictoriaMetrics UI",
        link_path="/vmui/",
        pod_selector={
            "app.kubernetes.io/name": "vmsingle",
            "app.kubernetes.io/instance": "victoria-instance",
        },
        labels=[GROUP_TELEMETRY],
    )
    managed_endpoint_resource(
        name="Telemetry-Endpoint-VictoriaLogs",
        anchor_object="telemetry-victoria-logs-endpoint-anchor:configmap:default",
        deps=["wandb-operator"],
        local_port=9428,
        remote_port=9428,
        link_name="VictoriaLogs UI",
        link_path="/select/vmui/",
        pod_selector={
            "app.kubernetes.io/name": "vlsingle",
            "app.kubernetes.io/instance": "victoria-logs",
        },
        labels=[GROUP_TELEMETRY],
    )
    managed_endpoint_resource(
        name="Telemetry-Endpoint-VictoriaTraces",
        anchor_object="telemetry-victoria-traces-endpoint-anchor:configmap:default",
        deps=["wandb-operator"],
        local_port=10428,
        remote_port=10428,
        link_name="VictoriaTraces UI",
        link_path="/select/vmui/",
        pod_selector={
            "app.kubernetes.io/name": "vtsingle",
            "app.kubernetes.io/instance": "victoria-traces",
        },
        labels=[GROUP_TELEMETRY],
    )

if as_bool(settings.get("includeCR")) and ((WANDB_CR_CONTENT.get("spec") or {}).get("supportBundle") or {}).get("enabled", True) != False:
    support_bundle_kubectl = "command -v kubectl >/dev/null || { echo 'kubectl is required' >&2; exit 1; }; kubectl() { command kubectl --context %s --request-timeout=30s \"$@\"; }; " % shell_quote(currentContext)
    support_bundle_cr = "-n %s weightsandbiases.apps.wandb.com/%s" % (shell_quote(WANDB_NAMESPACE), shell_quote(WANDB_NAME))
    # Victoria runs in both forward and full mode, but only full mode has the Telemetry-Endpoint-* resources
    support_bundle_victoria_wait = ""
    if settings.get("observabilityMode") != "off":
        support_bundle_victoria_wait = (
            "n=0; until [ \"$(kubectl -n %s get pods -l 'app.kubernetes.io/name in (vmsingle,vlsingle,vtsingle)' " % shell_quote(WANDB_NAMESPACE) +
            "-o jsonpath='{range .items[*]}{.status.conditions[?(@.type==\"Ready\")].status}{\"\\n\"}{end}' | grep -c True)\" -ge 3 ]; " +
            "do [ $((n+=1)) -le 360 ] || { echo 'timed out waiting for Victoria' >&2; exit 1; }; echo 'waiting for VictoriaMetrics, VictoriaLogs and VictoriaTraces...'; sleep 5; done; "
        )
    # status.supportBundle.ready only means the CronJob exists; a run also needs the bucket to upload to
    local_resource(
        "Support-Bundle-Ready",
        cmd=(
            support_bundle_kubectl + support_bundle_victoria_wait +
            "n=0; until [ \"$(kubectl get %s -o jsonpath='{.status.supportBundle.ready}/{.status.objectStoreStatus.default.ready}')\" = true/true ]; " % support_bundle_cr +
            "do [ $((n+=1)) -le 360 ] || { echo 'timed out waiting for the support-bundle CronJob and object store' >&2; exit 1; }; echo 'waiting for the support-bundle CronJob and object store...'; sleep 5; done; " +
            "kubectl get %s -o jsonpath='{.status.supportBundle}' && echo; " % support_bundle_cr +
            "blocked=$(kubectl get %s -o jsonpath='{.status.supportBundle.blockedReason}'); " % support_bundle_cr +
            "[ -z \"$blocked\" ] || { echo \"blocked: $blocked\" >&2; exit 1; }"
        ),
        resource_deps=["Wandb"],
        allow_parallel=True,
        labels=[GROUP_WANDB_APP],
    )
    local_resource(
        "Support-Bundle-Run",
        cmd=(
            support_bundle_kubectl +
            "cronjob=$(kubectl get %s -o jsonpath='{.status.supportBundle.cronJob}') && " % support_bundle_cr +
            "job=support-bundle-tilt-$(date +%s) && " +
            "kubectl -n %s create job --from=cronjob/$cronjob $job && { " % shell_quote(WANDB_NAMESPACE) +
            "n=0; until [ -n \"$(kubectl -n %s get job $job -o jsonpath='{.status.succeeded}{.status.failed}')\" ]; " % shell_quote(WANDB_NAMESPACE) +
            "do [ $((n+=1)) -le 780 ] || { echo 'timed out waiting for the Job' >&2; exit 1; }; sleep 5; done; } && " +
            "kubectl -n %s logs job/$job --tail=40; " % shell_quote(WANDB_NAMESPACE) +
            "[ \"$(kubectl -n %s get job $job -o jsonpath='{.status.succeeded}')\" = 1 ]" % shell_quote(WANDB_NAMESPACE)
        ),
        auto_init=False,
        trigger_mode=TRIGGER_MODE_MANUAL,
        resource_deps=["Support-Bundle-Ready"],
        allow_parallel=True,
        labels=[GROUP_WANDB_APP],
    )

docker_only = ["./tilt_bin/manager", "./tilt_bin/crd-installer"]
if GRAFANA_PLUGINS_ENABLED:
    docker_only.append("./tilt_bin/grafana-plugins")

if settings.get("manifestSource") == "local":
  path = repo_path(settings.get("localManifestPath"))
  if not path.endswith(".yaml"):
    paths = listdir(path, True)
    for path in paths:
      docker_only.append(path)
  else:
    docker_only.append(path)

docker_build(
    IMG,
    ".",
    dockerfile_contents=operator_dockerfile(),
    only=docker_only,
)
