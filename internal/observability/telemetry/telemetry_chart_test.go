package telemetry

import (
	"crypto/sha256"
	"encoding/hex"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	yamlv3 "gopkg.in/yaml.v3"
	"helm.sh/helm/v3/pkg/chartutil"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/yaml"
)

func TestTelemetryChartFullModeRendersCoreStack(t *testing.T) {
	output := runHelmTemplate(t,
		"--set", "wandb-operator.enabled=false",
		"--set", "telemetry.mode=full",
		"--set", "telemetry.grafana.pluginImage=wandb/operator:test",
		"--set", "victoria-metrics-operator.enabled=true",
		"--set", "grafana-operator.enabled=true",
	)

	values, err := chartutil.ReadValuesFile(filepath.Join(operatorChartPath, "..", "telemetry", "values.yaml"))
	require.NoError(t, err)
	defaultVersion, err := values.PathValue("grafana.version")
	require.NoError(t, err)
	require.Equal(t, defaultVersion, renderedGrafanaVersion(t, output))

	mustContain(t, output, "kind: VMSingle")
	mustContain(t, output, "kind: VMAgent")
	mustContain(t, output, "kind: VLSingle")
	mustContain(t, output, "kind: VTSingle")
	mustContain(t, output, "name: victoria-otlp-gateway-config")
	mustContain(t, output, "name: victoria-otlp-gateway")
	mustContain(t, output, "statsd/dogstatsd:")
	mustContain(t, output, "endpoint: 0.0.0.0:8125")
	mustContain(t, output, "datadog:")
	mustContain(t, output, "endpoint: 0.0.0.0:8126")
	mustContain(t, output, "receivers: [otlp, statsd/dogstatsd, spanmetrics]")
	mustContain(t, output, "receivers: [otlp, datadog]")
	mustContain(t, output, "name: statsd")
	mustContain(t, output, "port: 8125")
	mustContain(t, output, "protocol: UDP")
	mustContain(t, output, "name: datadog-trace")
	mustContain(t, output, "port: 8126")
	mustContain(t, output, "kind: Grafana")
	mustContain(t, output, "kind: GrafanaDatasource")
	mustContain(t, output, "name: grafana-plugins")
	mustContain(t, output, `image: "wandb/operator:test"`)
	mustContain(t, output, `command: ["cp", "-R", "/opt/wandb/grafana-plugins/.", "/plugins/"]`)
	mustNotContain(t, output, "GF_INSTALL_PLUGINS")
	mustContain(t, output, "url: \"http://vmsingle-victoria-instance:8428\"")
	mustContain(t, output, "url: \"http://vlsingle-victoria-logs:9428\"")
	mustContain(t, output, "url: \"http://vtsingle-victoria-traces:10428/select/tempo\"")
	mustContain(t, output, "type: tempo")
	mustNotContain(t, output, "type: jaeger")
	mustContain(t, output, "inputName: DS_VICTORIATRACES")
	mustContain(t, output, "datasourceName: VictoriaTraces")
	mustContain(t, output, "\"title\": \"Open Traces in Explore\"")
	mustContain(t, output, "\"title\": \"Trace Coverage\"")
	mustContain(t, output, "\"title\": \"Metadata Operation Call Rate\"")
	mustContain(t, output, "\"title\": \"Redis Pool Usage by Service\"")
	mustContain(t, output, "gorilla-executor")
	mustContain(t, output, "\"title\": \"MySQL Exporter Up\"")
	mustNotContain(t, output, "name: vmui")
	mustNotContain(t, output, "name: perses")
	mustContain(t, output, "retentionPeriod: \"1d\"")
	mustContain(t, output, "name: victoria-log-agent")
	mustContain(t, output, "filelog:")
	mustContain(t, output, "storage: file_storage")
	mustContain(t, output, "type: regex_parser")
}

func TestTelemetryChartForwardModeSkipsGrafanaButAddsForwarding(t *testing.T) {
	output := runHelmTemplate(t,
		"--set", "wandb-operator.enabled=false",
		"--set", "telemetry.mode=forward",
		"--set", "telemetry.forwarding.otlp.endpoint=https://otel.example.com",
		"--set", "victoria-metrics-operator.enabled=true",
	)

	mustContain(t, output, "kind: VMSingle")
	mustContain(t, output, "kind: VMAgent")
	mustContain(t, output, "kind: VLSingle")
	mustContain(t, output, "kind: VTSingle")
	mustContain(t, output, "name: victoria-otlp-gateway-config")
	mustContain(t, output, "name: victoria-otlp-gateway")
	mustContain(t, output, "endpoint: \"https://otel.example.com\"")
	mustContain(t, output, "receivers: [otlp, statsd/dogstatsd, spanmetrics]")
	mustContain(t, output, "exporters: [otlphttp/vm, otlphttp/external]")
	mustContain(t, output, "exporters: [otlphttp/vl, otlphttp/external]")
	mustContain(t, output, "receivers: [otlp, datadog]")
	mustContain(t, output, "exporters: [otlphttp/vt, spanmetrics, otlphttp/external]")
	mustNotContain(t, output, "kind: Grafana")
}

func TestTelemetryServiceSecurity(t *testing.T) {
	output := runHelmTemplate(t, "--values", filepath.Join(operatorChartPath, "profiles", "telemetry-full.yaml"),
		"--show-only", "templates/telemetry-grafana.yaml",
		"--show-only", "charts/telemetry/templates/telemetry-victoria-core.yaml")
	var kinds []string
	for _, doc := range strings.Split(output, "\n---\n") {
		var resource struct {
			Kind string
			Spec struct {
				UseStrictSecurity                   bool
				DisableAutomountServiceAccountToken bool
				Deployment                          struct{ Spec appsv1.DeploymentSpec }
			}
		}
		require.NoError(t, yaml.Unmarshal([]byte(doc), &resource))
		switch resource.Kind {
		case "Grafana":
			require.Equal(t, ptr.To(false), resource.Spec.Deployment.Spec.Template.Spec.AutomountServiceAccountToken)
		case "VMSingle", "VLSingle", "VTSingle", "VMAgent":
			require.True(t, resource.Spec.UseStrictSecurity, resource.Kind)
			require.Equal(t, resource.Kind != "VMAgent", resource.Spec.DisableAutomountServiceAccountToken, resource.Kind)
		default:
			continue
		}
		kinds = append(kinds, resource.Kind)
	}
	require.ElementsMatch(t, []string{"Grafana", "VMSingle", "VLSingle", "VTSingle", "VMAgent"}, kinds)
}

func TestTelemetryChartGatewayConfigRollout(t *testing.T) {
	const external = "otlphttp/external"
	const configMapPrefix = "victoria-otlp-gateway-config-"
	type gatewayRender struct {
		configMapName string
		logAgent      corev1.PodTemplateSpec
		config        struct {
			Service struct {
				Pipelines map[string]struct{ Exporters []string }
			}
		}
	}
	render := func(mode, token string) gatewayRender {
		t.Helper()
		output := runHelmTemplateForChart(t, filepath.Join("..", "..", "..", "deploy", "telemetry"),
			"--show-only", "templates/telemetry-otlp-gateway.yaml",
			"--set", "mode="+mode, "--set", "grafana.pluginImage=wandb/operator:test",
			"--set", "forwarding.otlp.endpoint=https://otel.example.com",
			"--set-string", "forwarding.otlp.headers.Authorization="+token)
		var deployment appsv1.Deployment
		var configMap corev1.ConfigMap
		var logAgent appsv1.DaemonSet
		accounts := map[string]*corev1.ServiceAccount{}
		for _, doc := range strings.Split(output, "\n---\n") {
			var metadata metav1.PartialObjectMetadata
			if err := yaml.Unmarshal([]byte(doc), &metadata); err != nil {
				t.Fatal(err)
			}
			var resource any
			switch {
			case metadata.Kind == "ServiceAccount":
				accounts[metadata.Name] = &corev1.ServiceAccount{}
				resource = accounts[metadata.Name]
			case metadata.Kind == "Deployment" && metadata.Name == "victoria-otlp-gateway":
				resource = &deployment
			case metadata.Kind == "ConfigMap" && strings.HasPrefix(metadata.Name, configMapPrefix):
				resource = &configMap
			case metadata.Kind == "DaemonSet" && metadata.Name == "victoria-log-agent":
				resource = &logAgent
			default:
				continue
			}
			if err := yaml.Unmarshal([]byte(doc), resource); err != nil {
				t.Fatal(err)
			}
		}
		if deployment.Name == "" || configMap.Name == "" || logAgent.Name == "" {
			t.Fatal("expected the gateway Deployment, gateway ConfigMap, and log-agent DaemonSet")
		}
		for name, spec := range map[string]corev1.PodSpec{
			deployment.Name: deployment.Spec.Template.Spec,
			logAgent.Name:   logAgent.Spec.Template.Spec,
		} {
			require.Equal(t, name, spec.ServiceAccountName)
			require.NotNil(t, accounts[name])
			require.Equal(t, ptr.To(false), accounts[name].AutomountServiceAccountToken)
			require.Equal(t, ptr.To(false), spec.AutomountServiceAccountToken)
			require.Equal(t, corev1.SeccompProfileTypeRuntimeDefault, spec.SecurityContext.SeccompProfile.Type)
		}
		require.Equal(t, ptr.To(int64(0)), logAgent.Spec.Template.Spec.Containers[0].SecurityContext.RunAsUser)
		pod := deployment.Spec.Template
		const configKey = "collector.yaml"
		collectorConfig := configMap.Data[configKey]
		if !slices.ContainsFunc(pod.Spec.Volumes, func(volume corev1.Volume) bool {
			return volume.ConfigMap != nil && volume.ConfigMap.Name == configMap.Name &&
				slices.Contains(volume.ConfigMap.Items, corev1.KeyToPath{Key: configKey, Path: configKey})
		}) || collectorConfig == "" {
			t.Fatal("expected the gateway pod to use collector.yaml from the gateway ConfigMap")
		}
		if configMap.Immutable == nil || !*configMap.Immutable {
			t.Fatal("expected an immutable gateway ConfigMap")
		}
		digest := sha256.Sum256([]byte(collectorConfig))
		if want := configMapPrefix + hex.EncodeToString(digest[:])[:10]; configMap.Name != want {
			t.Fatalf("gateway ConfigMap name = %q, want %q", configMap.Name, want)
		}
		if _, found := pod.Annotations["checksum/collector-config"]; found {
			t.Fatal("gateway pod still has a collector config checksum annotation")
		}
		for _, value := range pod.Annotations {
			if strings.Contains(value, token) {
				t.Fatal("gateway pod annotation contains the forwarding credential")
			}
		}
		result := gatewayRender{configMapName: configMap.Name, logAgent: logAgent.Spec.Template}
		if err := yaml.Unmarshal([]byte(collectorConfig), &result.config); err != nil {
			t.Fatal(err)
		}
		return result
	}

	const originalToken, rotatedToken = "Bearer test-original", "Bearer test-rotated"
	full := render("full", originalToken)
	forward := render("forward", originalToken)
	if full.configMapName == forward.configMapName {
		t.Fatal("switching from full to forward did not change the mounted gateway ConfigMap")
	}
	for _, signal := range []string{"metrics", "logs", "traces"} {
		if slices.Contains(full.config.Service.Pipelines[signal].Exporters, external) ||
			!slices.Contains(forward.config.Service.Pipelines[signal].Exporters, external) {
			t.Errorf("expected the %s pipeline to add the external exporter in forward mode", signal)
		}
	}
	if forward.configMapName != render("forward", originalToken).configMapName {
		t.Error("identical configuration changed the mounted gateway ConfigMap")
	}
	rotated := render("forward", rotatedToken)
	if forward.configMapName == rotated.configMapName {
		t.Error("rotating the forwarding credential did not change the mounted gateway ConfigMap")
	}
	if !reflect.DeepEqual(full.logAgent, forward.logAgent) || !reflect.DeepEqual(forward.logAgent, rotated.logAgent) {
		t.Error("gateway config changes modified the log-agent pod template")
	}
}

func TestTelemetryChartOffModeSkipsManagedStack(t *testing.T) {
	output := runHelmTemplate(t,
		"--set", "wandb-operator.enabled=false",
		"--set", "telemetry.mode=off",
	)

	mustNotContain(t, output, "kind: VMSingle")
	mustNotContain(t, output, "kind: VMAgent")
	mustNotContain(t, output, "kind: VLSingle")
	mustNotContain(t, output, "kind: VTSingle")
	mustNotContain(t, output, "name: victoria-otlp-gateway-config")
	mustNotContain(t, output, "name: victoria-otlp-gateway")
	mustNotContain(t, output, "name: victoria-log-agent")
	mustNotContain(t, output, "kind: Grafana")
	mustNotContain(t, output, "name: wandb-operator-telemetry-config")
}

func TestTelemetryChartRendersRuntimeConfigWithoutOperatorEnvPassthrough(t *testing.T) {
	output := runHelmTemplate(t,
		"--set", "wandb.install=false",
		"--set", "telemetry.mode=full",
		"--set", "victoria-metrics-operator.enabled=true",
		"--set", "grafana-operator.enabled=true",
	)

	mustContain(t, output, "name: wandb-operator-telemetry-config")
	mustContain(t, output, "TELEMETRY_MODE: \"full\"")
	mustContain(t, output, "TELEMETRY_OTEL_SECRET_NAME: \"wandb-otel-connection\"")
	mustNotContain(t, output, "key: TELEMETRY_ENABLED")
	mustNotContain(t, output, "key: TELEMETRY_MANAGED_NAMESPACE")
	mustNotContain(t, output, "key: TELEMETRY_OTEL_SECRET_NAME")
	mustNotContain(t, output, "key: TELEMETRY_OTEL_PROTOCOL")
	mustNotContain(t, output, "key: TELEMETRY_OTEL_SERVICE_NAME")
	mustNotContain(t, output, "key: TELEMETRY_OTEL_RESOURCE_ATTRIBUTES")
}

func TestTelemetryChartUsesPrivateRegistry(t *testing.T) {
	const tag = "mirror-test"
	output := runHelmTemplate(t,
		"--values", filepath.Join(operatorChartPath, "profiles", "telemetry-full.yaml"),
		"--set", "global.image.registry=mirror.example:5000",
		"--set-string", "telemetry.grafana.version="+tag,
		"--set", "global.imagePullSecrets[0].name=mirror-pull",
		"--set", "grafana-operator.global.imageRegistry=mirror.example:5000",
		"--set", "grafana-operator.imagePullSecrets[0].name=mirror-pull",
		"--set", "wandb-operator.image.repository=mirror.example:5000/wandb/operator",
		"--set-string", "wandb-operator.image.tag=test",
	)

	require.Equal(t, "mirror.example:5000/grafana/grafana:"+tag, renderedGrafanaVersion(t, output))
	for _, value := range []string{
		`image: "mirror.example:5000/otel/opentelemetry-collector-contrib:`,
		"repository: mirror.example:5000/victoriametrics/victoria-metrics",
		`configReloaderImage: "mirror.example:5000/victoriametrics/operator:`,
		"mirror.example:5000/victoriametrics/operator:",
		"mirror.example:5000/grafana/grafana-operator:",
		`image: "mirror.example:5000/wandb/operator:test"`,
		"- name: mirror-pull",
	} {
		mustContain(t, output, value)
	}
}

func TestGrafanaPluginImageDefaultsToOperatorImage(t *testing.T) {
	full := []string{
		"--values", filepath.Join(operatorChartPath, "profiles", "telemetry-full.yaml"),
		"--set", "wandb-operator.image.repository=registry.example/wandb/operator",
		"--set-string", "wandb-operator.image.tag=test",
	}
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"operator image": {want: "registry.example/wandb/operator:test"},
		"override":       {args: []string{"--set", "telemetry.grafana.pluginImage=registry.example/wandb/operator:override"}, want: "registry.example/wandb/operator:override"},
	} {
		t.Run(name, func(t *testing.T) {
			output := runHelmTemplate(t, append(full, tc.args...)...)
			if count := strings.Count(output, "\nkind: Grafana\n"); count != 1 {
				t.Fatalf("rendered %d Grafana resources, want 1", count)
			}
			mustContain(t, output, "- name: grafana-plugins\n              image: \""+tc.want+"\"")
		})
	}
}

func TestTelemetryChartRejectsStringPullSecrets(t *testing.T) {
	output, err := runHelmTemplateWithError(t, operatorChartPath,
		"--set", "telemetry.mode=forward",
		"--set", "telemetry.forwarding.otlp.endpoint=https://otel.example.com",
		"--set", "victoria-metrics-operator.enabled=true",
		"--set", "global.imagePullSecrets[0]=mirror-pull",
	)
	if err == nil {
		t.Fatalf("expected helm template to fail")
	}
	mustContain(t, output, "global.imagePullSecrets entry to be a {name: <secret>} object")
}

func TestVictoriaMetricsWebhookIgnoresFailures(t *testing.T) {
	output := runHelmTemplate(t, "--values", filepath.Join(operatorChartPath, "profiles", "telemetry-full.yaml"))

	var webhook string
	for _, doc := range strings.Split(output, "\n---\n") {
		if strings.Contains(doc, "kind: ValidatingWebhookConfiguration") && strings.Contains(doc, "victoria-metrics-operator-admission") {
			webhook = doc
		}
	}
	if webhook == "" {
		t.Fatalf("VictoriaMetrics ValidatingWebhookConfiguration not rendered")
	}
	policies := strings.Count(webhook, "failurePolicy:")
	if policies == 0 || strings.Count(webhook, "failurePolicy: Ignore") != policies {
		t.Fatalf("want every VictoriaMetrics webhook failurePolicy to be Ignore:\n%s", webhook)
	}
}

func TestStandaloneTelemetryChartFullModeRendersCoreStack(t *testing.T) {
	const tag = "standalone-test"
	output := runHelmTemplateForChart(t, filepath.Join("..", "..", "..", "deploy", "telemetry"),
		"--set", "mode=full",
		"--set", "namespace=wandb",
		"--set-string", "grafana.version="+tag,
		"--set", "grafana.pluginImage=wandb/operator:test",
	)

	mustContain(t, output, "kind: VMSingle")
	mustContain(t, output, "kind: VMAgent")
	mustContain(t, output, "kind: Grafana")
	require.Equal(t, tag, renderedGrafanaVersion(t, output))
	mustContain(t, output, "url: \"http://vmsingle-victoria-instance:8428\"")
	mustContain(t, output, "statsd/dogstatsd:")
	mustContain(t, output, "datadog:")
}

func TestTelemetryReadEndpointsMatchChartServices(t *testing.T) {
	output := runHelmTemplateForChart(t, filepath.Join("..", "..", "..", "deploy", "telemetry"),
		"--set", "mode=full",
		"--set", "grafana.pluginImage=wandb/operator:test",
	)

	cfg := DefaultTelemetryRuntimeConfig()
	cfg.Mode = telemetryModeFull
	cfg.Normalize()
	resolved := cfg.ResolveEndpoints()

	for _, endpoint := range []string{
		resolved.MetricsReadEndpoint,
		resolved.LogsReadEndpoint,
		resolved.TracesReadEndpoint,
	} {
		mustContain(t, output, endpoint)
	}
}

func TestCrdInstallerTelemetryGroupsAreOptIn(t *testing.T) {
	baseArgs := []string{"--set", "helmHooks.enabled=true", "--set", "wandb.install=false"}

	offGroups := crdInstallerGroups(t, runHelmTemplate(t, baseArgs...))
	for _, group := range []string{"victoriametrics", "grafana"} {
		if hasGroup(offGroups, group) {
			t.Errorf("crd-installer --groups=%q unexpectedly includes %q", offGroups, group)
		}
	}

	forwardArgs := append(baseArgs, "--set", "telemetry.crds.victoriaMetrics=true")
	forwardGroups := crdInstallerGroups(t, runHelmTemplate(t, forwardArgs...))
	if !hasGroup(forwardGroups, "victoriametrics") {
		t.Errorf("crd-installer --groups=%q missing %q", forwardGroups, "victoriametrics")
	}
	if hasGroup(forwardGroups, "grafana") {
		t.Errorf("crd-installer --groups=%q unexpectedly includes %q", forwardGroups, "grafana")
	}

	fullArgs := append(baseArgs,
		"--set", "telemetry.crds.victoriaMetrics=true",
		"--set", "telemetry.crds.grafana=true",
	)
	fullGroups := crdInstallerGroups(t, runHelmTemplate(t, fullArgs...))
	for _, group := range []string{"victoriametrics", "grafana"} {
		if !hasGroup(fullGroups, group) {
			t.Errorf("crd-installer --groups=%q missing %q", fullGroups, group)
		}
	}
}

func crdInstallerGroups(t *testing.T, output string) string {
	t.Helper()
	const marker = "--groups="
	for _, line := range strings.Split(output, "\n") {
		if i := strings.Index(line, marker); i >= 0 {
			return strings.TrimSpace(line[i+len(marker):])
		}
	}
	t.Fatalf("crd-installer --groups= flag not found in rendered output")
	return ""
}

func hasGroup(groups, target string) bool {
	for _, group := range strings.Split(groups, ",") {
		if strings.TrimSpace(group) == target {
			return true
		}
	}
	return false
}

var operatorChartPath = filepath.Join("..", "..", "..", "deploy", "operator")

func runHelmTemplate(t *testing.T, extraArgs ...string) string {
	t.Helper()
	output, err := runHelmTemplateWithError(t, operatorChartPath, extraArgs...)
	if err != nil {
		t.Fatalf("helm template failed: %v\noutput:\n%s", err, output)
	}
	return output
}

func runHelmTemplateForChart(t *testing.T, chartPath string, extraArgs ...string) string {
	t.Helper()
	output, err := runHelmTemplateWithError(t, chartPath, extraArgs...)
	if err != nil {
		t.Fatalf("helm template failed: %v\noutput:\n%s", err, output)
	}
	return output
}

func runHelmTemplateWithError(t *testing.T, chartPath string, extraArgs ...string) (string, error) {
	t.Helper()
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skipf("helm binary not found: %v", err)
		return "", nil
	}

	args := []string{"template", "telemetry-test", chartPath, "-n", "wandb-operator", "--set", "helmHooks.enabled=false"}
	args = append(args, extraArgs...)

	cmd := exec.Command("helm", args...)
	output, err := cmd.CombinedOutput()
	return string(output), err
}

func renderedGrafanaVersion(t *testing.T, output string) string {
	t.Helper()
	decoder := yamlv3.NewDecoder(strings.NewReader(output))
	for {
		var resource struct {
			Kind string
			Spec struct{ Version string }
		}
		err := decoder.Decode(&resource)
		require.NoError(t, err, "reading rendered manifests to find the Grafana resource")
		if resource.Kind == "Grafana" {
			require.NotEmpty(t, resource.Spec.Version, "Grafana spec.version")
			return resource.Spec.Version
		}
	}
}

func mustContain(t *testing.T, output, value string) {
	t.Helper()
	if !strings.Contains(output, value) {
		t.Fatalf("expected output to contain %q", value)
	}
}

func mustNotContain(t *testing.T, output, value string) {
	t.Helper()
	if strings.Contains(output, value) {
		t.Fatalf("expected output not to contain %q", value)
	}
}

func TestTelemetryChartScrapesKubeletVolumeStats(t *testing.T) {
	output := runHelmTemplate(t,
		"--set", "wandb-operator.enabled=false",
		"--set", "telemetry.mode=full",
		"--set", "telemetry.grafana.pluginImage=wandb/operator:test",
		"--set", "victoria-metrics-operator.enabled=true",
		"--set", "grafana-operator.enabled=true",
	)

	mustContain(t, output, "name: kubelet-volume-stats")
	mustContain(t, output, "replacement: /api/v1/nodes/$1/proxy/metrics\n")
	mustContain(t, output, "regex: kubelet_volume_stats_(available|capacity|used)_bytes")
	mustContain(t, output, "action: keep")
	mustContain(t, output, `"title": "Node CPU and Memory Utilization"`)
	mustContain(t, output, `"title": "Persistent Volume Free"`)
}

func TestTelemetryChartKeepsNodesProxyRBACWithOnlyVolumeStats(t *testing.T) {
	output := runHelmTemplate(t,
		"--set", "wandb-operator.enabled=false",
		"--set", "telemetry.mode=full",
		"--set", "telemetry.grafana.pluginImage=wandb/operator:test",
		"--set", "telemetry.scrape.kubeletCadvisor=false",
	)

	mustNotContain(t, output, "name: kubelet-cadvisor")
	mustContain(t, output, "name: kubelet-volume-stats")
	mustContain(t, output, "vmagent-nodes-proxy")
	mustContain(t, output, "- nodes/proxy")
}

func TestTelemetryChartSkipsNodesProxyRBACWhenKubeletScrapesOff(t *testing.T) {
	output := runHelmTemplate(t,
		"--set", "wandb-operator.enabled=false",
		"--set", "telemetry.mode=full",
		"--set", "telemetry.grafana.pluginImage=wandb/operator:test",
		"--set", "telemetry.scrape.kubeletCadvisor=false",
		"--set", "telemetry.scrape.kubeletVolumeStats=false",
	)

	mustNotContain(t, output, "name: kubelet-volume-stats")
	mustNotContain(t, output, "vmagent-nodes-proxy")
}

func TestTelemetryChartKubeletInsecureSkipVerify(t *testing.T) {
	for _, direct := range []string{"false", "true"} {
		t.Run("direct="+direct, func(t *testing.T) {
			output := runHelmTemplate(t,
				"--values", filepath.Join(operatorChartPath, "profiles", "telemetry-full.yaml"),
				"--show-only", "charts/telemetry/templates/telemetry-scrapes.yaml",
				"--set", "telemetry.scrape.kubeletDirect="+direct,
				"--set", "telemetry.scrape.kubeletInsecureSkipVerify=true",
			)
			var names []string
			for _, doc := range strings.Split(output, "\n---\n") {
				if !strings.Contains(doc, "kind: VMNodeScrape") {
					continue
				}
				var scrape struct {
					Metadata struct{ Name string }
					Spec     struct {
						Scheme          string
						BearerTokenFile string `yaml:"bearerTokenFile"`
						TLSConfig       struct {
							InsecureSkipVerify bool   `yaml:"insecureSkipVerify"`
							CAFile             string `yaml:"caFile"`
						} `yaml:"tlsConfig"`
					}
				}
				require.NoError(t, yamlv3.Unmarshal([]byte(doc), &scrape))
				names = append(names, scrape.Metadata.Name)
				require.Equal(t, "https", scrape.Spec.Scheme)
				require.Equal(t, "/var/run/secrets/kubernetes.io/serviceaccount/token", scrape.Spec.BearerTokenFile)
				require.Equal(t, direct == "true", scrape.Spec.TLSConfig.InsecureSkipVerify)
				if direct == "true" {
					require.Empty(t, scrape.Spec.TLSConfig.CAFile)
				} else {
					require.Equal(t, "/var/run/secrets/kubernetes.io/serviceaccount/ca.crt", scrape.Spec.TLSConfig.CAFile)
				}
			}
			require.ElementsMatch(t, []string{"kubelet-cadvisor", "kubelet-volume-stats"}, names)
		})
	}
}

func TestTelemetryChartDirectKubeletScrapes(t *testing.T) {
	output := runHelmTemplate(t,
		"--values", filepath.Join(operatorChartPath, "profiles", "telemetry-full.yaml"),
		"--show-only", "charts/telemetry/templates/telemetry-scrapes.yaml",
		"--set", "telemetry.scrape.kubeletDirect=true",
	)
	mustNotContain(t, output, "nodes/proxy")
	mustNotContain(t, output, "vmagent-nodes-proxy")
	mustNotContain(t, output, "/proxy/metrics")
	mustNotContain(t, output, "kubernetes.default.svc:443")
	mustContain(t, output, "regex: kubelet_volume_stats_(available|capacity|used)_bytes")
	var paths []string
	for _, doc := range strings.Split(output, "\n---\n") {
		if !strings.Contains(doc, "kind: VMNodeScrape") {
			continue
		}
		mustContain(t, doc, "scheme: https")
		mustContain(t, doc, "caFile: /var/run/secrets/kubernetes.io/serviceaccount/ca.crt")
		mustContain(t, doc, "bearerTokenFile: /var/run/secrets/kubernetes.io/serviceaccount/token")
		mustNotContain(t, doc, "insecureSkipVerify: true")
		mustNotContain(t, doc, "targetLabel: __address__")
		mustContain(t, doc, "regex: __meta_kubernetes_node_label_(.+)")
		for _, line := range strings.Split(doc, "\n") {
			if path, ok := strings.CutPrefix(strings.TrimSpace(line), "replacement: "); ok {
				paths = append(paths, path)
			}
		}
	}
	require.ElementsMatch(t, []string{"/metrics", "/metrics/cadvisor"}, paths)
}
