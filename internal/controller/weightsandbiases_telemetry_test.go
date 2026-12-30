package controller

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/observability/telemetry"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/controller-runtime/pkg/event"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/yaml"
)

// These go through YAML rather than the typed client on purpose. A Go struct always
// serialises `telemetry.enabled: false`, which hides the CRD default we are asserting.
var _ = Describe("Managed telemetry defaulting through admission", func() {
	const namespace = "default"

	var ctx context.Context

	BeforeEach(func() {
		ctx = context.Background()
	})

	applyYAML := func(name, infra string) *apiv2.WeightsAndBiases {
		doc := fmt.Sprintf(`
apiVersion: apps.wandb.com/v2
kind: WeightsAndBiases
metadata:
  name: %s
  namespace: %s
spec:
  wandb:
    hostname: http://localhost
    manifestRepository: %s
    version: 0.83.0-clickhouse-keeper.2
%s`, name, namespace, manifestsRepository, infra)

		obj := &unstructured.Unstructured{}
		Expect(yaml.Unmarshal([]byte(doc), &obj.Object)).To(Succeed())
		Expect(k8sClient.Create(ctx, obj)).Should(Succeed())
		DeferCleanup(func() {
			Expect(k8sClient.Delete(ctx, obj)).Should(Succeed())
		})

		admitted := &apiv2.WeightsAndBiases{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name, Namespace: namespace}, admitted)).Should(Succeed())
		return admitted
	}

	expectAllManaged := func(admitted *apiv2.WeightsAndBiases, enabled bool) {
		Expect(admitted.Spec.MySQL[apiv2.DefaultInstanceName].ManagedMysql.Telemetry.Enabled).To(Equal(enabled))
		Expect(admitted.Spec.Redis[apiv2.DefaultInstanceName].ManagedRedis.Telemetry.Enabled).To(Equal(enabled))
		Expect(admitted.Spec.Kafka.ManagedKafka.Telemetry.Enabled).To(Equal(enabled))
		Expect(admitted.Spec.ObjectStore[apiv2.DefaultInstanceName].ManagedObjectStore.Telemetry.Enabled).To(Equal(enabled))
		Expect(admitted.Spec.ClickHouse[apiv2.DefaultInstanceName].ManagedClickHouse.Telemetry.Enabled).To(Equal(enabled))
	}

	It("enables telemetry when no infra components are declared", func() {
		expectAllManaged(applyYAML("telemetry-absent-blocks", ""), true)
	})

	// The regression: a declared managed block with no telemetry key used to land as false.
	It("enables telemetry when a managed block omits the telemetry key", func() {
		admitted := applyYAML("telemetry-absent-key", `  clickhouse:
    default:
      managedClickhouse:
        storageSize: 10Gi
`)
		expectAllManaged(admitted, true)
	})

	It("keeps telemetry disabled when the user sets it to false", func() {
		admitted := applyYAML("telemetry-explicit-false", `  clickhouse:
    default:
      managedClickhouse:
        telemetry:
          enabled: false
`)
		Expect(admitted.Spec.ClickHouse[apiv2.DefaultInstanceName].ManagedClickHouse.Telemetry.Enabled).To(BeFalse())
		Expect(admitted.Spec.MySQL[apiv2.DefaultInstanceName].ManagedMysql.Telemetry.Enabled).To(BeTrue())
	})

	It("does not create a managed block for external infra", func() {
		admitted := applyYAML("telemetry-external", `  clickhouse:
    default:
      externalClickhouse:
        host:
          value: clickhouse.example.com
`)
		Expect(admitted.Spec.ClickHouse[apiv2.DefaultInstanceName].ManagedClickHouse).To(BeNil())
	})
})

func TestTelemetryReadinessFollowsDependencyWatches(t *testing.T) {
	const (
		namespace    = "default"
		telemetryNS  = "telemetry-original"
		nextNS       = "telemetry-new"
		interval     = 100 * time.Millisecond
		timeout      = 30 * time.Second
		eventTimeout = 5 * time.Second
	)
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	require.NoError(t, apiv2.AddToScheme(scheme))
	// Leave admission webhooks out so the fixture needs no managed backing services.
	env := &envtest.Environment{
		Scheme:                scheme,
		BinaryAssetsDirectory: getFirstFoundEnvTestBinaryDir(),
		ErrorIfCRDPathMissing: true,
		CRDDirectoryPaths:     []string{"../../config/crd/bases"},
	}
	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, env.Stop()) })
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)
	for _, ns := range []string{telemetryNS, nextNS} {
		require.NoError(t, c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}))
	}
	operatorConfig := telemetryWatchTestOperator(t, ctx, env, c)
	traffic := &telemetryWatchTestTraffic{requests: make(map[string]telemetryWatchTestRequests)}
	operatorConfig.Wrap(func(transport http.RoundTripper) http.RoundTripper {
		return telemetryWatchTestTransport{RoundTripper: transport, traffic: traffic}
	})

	manifestDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(manifestDir, "test.yaml"), []byte(`
features:
  proxy: false
applications:
  gorilla:
    name: gorilla
    image:
      repository: example.invalid/gorilla
      tag: test
`), 0600))
	wandb := &apiv2.WeightsAndBiases{
		ObjectMeta: metav1.ObjectMeta{Name: "wandb", Namespace: namespace},
		Spec: apiv2.WeightsAndBiasesSpec{
			Tolerations:   ptr.To([]corev1.Toleration{}),
			SupportBundle: apiv2.SupportBundleSpec{Enabled: ptr.To(false)},
			Wandb: apiv2.WandbAppSpec{
				Hostname:           "https://wandb.example.com",
				Features:           map[string]bool{"proxy": false},
				ManifestRepository: "file://" + manifestDir,
				Version:            "test",
				ServiceAccount:     apiv2.ServiceAccountSpec{ServiceAccountName: "wandb"},
			},
		},
	}
	require.NoError(t, c.Create(ctx, wandb))
	wandb.Status.KafkaStatus.Ready = true
	require.NoError(t, c.Status().Update(ctx, wandb))

	api := createTelemetryTestDeployment(t, c, namespace, "gorilla")
	api.Status = appsv1.DeploymentStatus{ObservedGeneration: api.Generation, Replicas: 1, ReadyReplicas: 1}
	require.NoError(t, c.Status().Update(ctx, api))

	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "wandb-operator-telemetry-config", Namespace: namespace},
		Data: map[string]string{
			"TELEMETRY_MODE":              "forward",
			"TELEMETRY_MANAGED_NAMESPACE": telemetryNS,
			"TELEMETRY_OTEL_SECRET_NAME":  "wandb-otel-connection",
		},
	}
	stopManager := startTelemetryWatchTestManager(t, ctx, operatorConfig, scheme, client.ObjectKeyFromObject(cm))

	wandbKey := client.ObjectKeyFromObject(wandb)
	assertStatus := func(mode, state string, ready bool, wait time.Duration) {
		t.Helper()
		require.EventuallyWithT(t, func(collect *assert.CollectT) {
			current := &apiv2.WeightsAndBiases{}
			if !assert.NoError(collect, c.Get(ctx, wandbKey, current)) {
				return
			}
			assert.Equal(collect, wandb.UID, current.UID)
			assert.Equal(collect, wandb.Generation, current.Generation)
			assert.True(collect, current.Status.Ready, "W&B should stay ready during the telemetry transition")
			assert.Equal(collect, mode, current.Status.TelemetryStatus.Mode)
			assert.Equal(collect, state, current.Status.TelemetryStatus.State)
			assert.Equal(collect, ready, current.Status.TelemetryStatus.Ready)
		}, wait, interval)
	}
	assertWatch := func(ns, resource, name string) {
		t.Helper()
		require.EventuallyWithT(t, func(collect *assert.CollectT) {
			watch := traffic.get(ns, resource)
			assert.Positive(collect, watch.active)
			assert.Equal(collect, "metadata.name="+name, watch.selector)
		}, timeout, interval)
	}
	assertStopped := func(ns, resource string) {
		t.Helper()
		require.Eventually(t, func() bool {
			return traffic.get(ns, resource).active == 0
		}, timeout, interval, "the old watch request should close")
		before := traffic.get(ns, resource).attempts
		require.Never(t, func() bool {
			return traffic.get(ns, resource).attempts > before
		}, time.Second, interval, "the stopped watch should not reconnect")
	}

	t.Log("Start with telemetry off and no telemetry CRDs")
	assertStatus("off", "Disabled", false, timeout)

	t.Log("Enable forwarding before the telemetry APIs and permissions arrive")
	require.NoError(t, c.Create(ctx, cm))
	assertStatus("forward", "Unknown", false, timeout)
	_, err = envtest.InstallCRDs(cfg, envtest.CRDInstallOptions{ErrorIfPathMissing: true, Paths: []string{
		"../crdinstaller/crds/victoriametrics/vm_crds.yaml",
		"../crdinstaller/crds/grafana/grafana.integreatly.org_grafanas.yaml",
	}})
	require.NoError(t, err)
	gateway := createTelemetryTestDeployment(t, c, telemetryNS, "victoria-otlp-gateway")
	setTelemetryTestGatewayReady(t, ctx, c, gateway, corev1.ConditionFalse)
	require.Eventually(t, func() bool {
		return traffic.get(telemetryNS, "vmagents").forbidden > 0
	}, timeout, interval, "the watch should start after the Victoria CRDs appear")

	vmAccess := grantTelemetryWatchTestRole(t, ctx, c, "victoria", []string{"operator.victoriametrics.com"}, []string{"get", "list", "watch"})
	assertStatus("forward", "Pending", false, timeout)
	createOperationalVictoriaResources(t, ctx, c, telemetryNS)
	assertStatus("forward", "NotReady", false, timeout)

	t.Log("Follow the gateway readiness in both directions")
	assertWatch(telemetryNS, "deployments", "victoria-otlp-gateway")
	assertWatch(telemetryNS, "vmagents", "victoria-agent")
	setTelemetryTestGatewayReady(t, ctx, c, gateway, corev1.ConditionTrue)
	assertStatus("forward", "Ready", true, eventTimeout)
	setTelemetryTestGatewayReady(t, ctx, c, gateway, corev1.ConditionFalse)
	assertStatus("forward", "NotReady", false, eventTimeout)
	setTelemetryTestGatewayReady(t, ctx, c, gateway, corev1.ConditionTrue)
	assertStatus("forward", "Ready", true, eventTimeout)

	t.Log("Watch Grafana in full mode and close its watch on downgrade")
	grafanaAccess := grantTelemetryWatchTestRole(t, ctx, c, "grafana", []string{"grafana.integreatly.org"}, []string{"get", "list", "watch"})
	cm.Data["TELEMETRY_MODE"] = "full"
	require.NoError(t, c.Update(ctx, cm))
	assertStatus("full", "Pending", false, timeout)
	assertWatch(telemetryNS, "grafanas", "grafana")
	createReadyTelemetryTestGrafana(t, ctx, c, telemetryNS)
	assertStatus("full", "Ready", true, eventTimeout)

	cm.Data["TELEMETRY_MODE"] = "forward"
	require.NoError(t, c.Update(ctx, cm))
	require.NoError(t, c.Delete(ctx, grafanaAccess))
	assertStatus("forward", "Ready", true, timeout)
	assertStopped(telemetryNS, "grafanas")

	t.Log("Move the stack outside the old telemetry namespace")
	createOperationalVictoriaResources(t, ctx, c, nextNS)
	nextGateway := createTelemetryTestDeployment(t, c, nextNS, "victoria-otlp-gateway")
	setTelemetryTestGatewayReady(t, ctx, c, nextGateway, corev1.ConditionFalse)
	cm.Data["TELEMETRY_MANAGED_NAMESPACE"] = nextNS
	require.NoError(t, c.Update(ctx, cm))
	assertStatus("forward", "NotReady", false, timeout)
	assertWatch(nextNS, "deployments", "victoria-otlp-gateway")
	assertStopped(telemetryNS, "deployments")
	assertStopped(telemetryNS, "vmagents")
	setTelemetryTestGatewayReady(t, ctx, c, nextGateway, corev1.ConditionTrue)
	assertStatus("forward", "Ready", true, eventTimeout)
	assertWatch(nextNS, "vmagents", "victoria-agent")

	t.Log("Disable forwarding, then re-enable it in the same namespace")
	require.NoError(t, c.Delete(ctx, cm))
	require.NoError(t, c.Delete(ctx, vmAccess))
	assertStatus("off", "Disabled", false, timeout)
	assertStopped(nextNS, "deployments")
	assertStopped(nextNS, "vmagents")
	grantTelemetryWatchTestRole(t, ctx, c, "victoria", []string{"operator.victoriametrics.com"}, []string{"get", "list", "watch"})
	cm = &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: cm.Name, Namespace: cm.Namespace}, Data: cm.Data}
	require.NoError(t, c.Create(ctx, cm))
	assertStatus("forward", "Ready", true, timeout)
	assertWatch(nextNS, "vmagents", "victoria-agent")

	t.Log("Close the watches when the ConfigMap is removed after the last W&B CR")
	require.NoError(t, c.Delete(ctx, wandb))
	require.Eventually(t, func() bool {
		return apierrors.IsNotFound(c.Get(ctx, wandbKey, &apiv2.WeightsAndBiases{}))
	}, timeout, interval)
	require.NoError(t, c.Delete(ctx, cm))
	assertStopped(nextNS, "vmagents")

	t.Log("Start from an existing ConfigMap with no W&B CR to reconcile")
	stopManager()
	cm = &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: cm.Name, Namespace: cm.Namespace}, Data: cm.Data}
	require.NoError(t, c.Create(ctx, cm))
	startTelemetryWatchTestManager(t, ctx, operatorConfig, scheme, client.ObjectKeyFromObject(cm))
	assertWatch(nextNS, "vmagents", "victoria-agent")
}

func startTelemetryWatchTestManager(t *testing.T, ctx context.Context, operatorConfig *rest.Config, scheme *runtime.Scheme, configRef client.ObjectKey) func() {
	t.Helper()
	mgr, err := ctrl.NewManager(operatorConfig, ctrl.Options{
		Scheme:  scheme,
		Cache:   cache.Options{SyncPeriod: ptr.To(time.Hour), DefaultNamespaces: map[string]cache.Config{configRef.Namespace: {}}},
		Metrics: metricsserver.Options{BindAddress: "0"},
		// Repeated test runs reuse the controller name after the previous manager stops.
		Controller: config.Controller{SkipNameValidation: ptr.To(true)},
	})
	require.NoError(t, err)
	reconciler := &WeightsAndBiasesReconciler{
		Client:             mgr.GetClient(),
		APIReader:          mgr.GetAPIReader(),
		Scheme:             scheme,
		Recorder:           mgr.GetEventRecorderFor("weightsandbiases"),
		TelemetryConfigRef: configRef,
	}
	require.NoError(t, reconciler.SetupWithManager(mgr))
	managerCtx, cancel := context.WithCancel(ctx)
	managerDone := make(chan error, 1)
	go func() { managerDone <- mgr.Start(managerCtx) }()
	stop := sync.OnceFunc(func() {
		cancel()
		select {
		case err := <-managerDone:
			assert.NoError(t, err)
		case <-time.After(30 * time.Second):
			t.Error("controller manager did not stop")
		}
	})
	t.Cleanup(stop)
	return stop
}

func TestTelemetryWatchPredicate(t *testing.T) {
	ref := telemetry.ResourceRef{
		Name: "victoria-agent", Namespace: "telemetry",
		GVK: schema.GroupVersionKind{Group: "operator.victoriametrics.com", Version: "v1beta1", Kind: "VMAgent"},
	}
	ready := &unstructured.Unstructured{}
	ready.SetGroupVersionKind(ref.GVK)
	ready.SetName(ref.Name)
	ready.SetNamespace(ref.Namespace)
	require.NoError(t, unstructured.SetNestedField(ready.Object, "operational", "status", "updateStatus"))
	unready := ready.DeepCopy()
	unstructured.RemoveNestedField(unready.Object, "status", "updateStatus")
	metadataChanged := ready.DeepCopy()
	metadataChanged.SetResourceVersion("12")
	wrongName := ready.DeepCopy()
	wrongName.SetName("another-agent")
	wrongNamespace := ready.DeepCopy()
	wrongNamespace.SetNamespace("elsewhere")
	wrongKind := ready.DeepCopy()
	wrongKind.SetKind("VMSingle")

	predicate := telemetryWatchPredicate(ref)
	require.True(t, predicate.Create(event.TypedCreateEvent[*unstructured.Unstructured]{Object: unready}))
	require.True(t, predicate.Delete(event.TypedDeleteEvent[*unstructured.Unstructured]{Object: unready}))
	require.True(t, predicate.Update(event.TypedUpdateEvent[*unstructured.Unstructured]{ObjectOld: unready, ObjectNew: ready}))
	require.True(t, predicate.Update(event.TypedUpdateEvent[*unstructured.Unstructured]{ObjectOld: ready, ObjectNew: unready}))
	require.False(t, predicate.Update(event.TypedUpdateEvent[*unstructured.Unstructured]{ObjectOld: ready, ObjectNew: metadataChanged}))
	for _, obj := range []*unstructured.Unstructured{wrongName, wrongNamespace, wrongKind} {
		require.False(t, predicate.Create(event.TypedCreateEvent[*unstructured.Unstructured]{Object: obj}))
		require.False(t, predicate.Delete(event.TypedDeleteEvent[*unstructured.Unstructured]{Object: obj}))
		require.False(t, predicate.Update(event.TypedUpdateEvent[*unstructured.Unstructured]{ObjectOld: unready, ObjectNew: obj}))
	}
}

const telemetryWatchTestUser = "telemetry-test-operator"

func telemetryWatchTestOperator(t *testing.T, ctx context.Context, env *envtest.Environment, c client.Client) *rest.Config {
	t.Helper()
	user, err := env.AddUser(envtest.User{Name: telemetryWatchTestUser, Groups: []string{"system:authenticated"}}, nil)
	require.NoError(t, err)
	grantTelemetryWatchTestRole(t, ctx, c, "base", []string{
		"", "apps", "apps.wandb.com", "batch", "networking.k8s.io", "rbac.authorization.k8s.io", "admissionregistration.k8s.io",
	}, []string{"*"})
	operatorConfig := user.Config()
	operatorConfig.QPS = -1 // Match ctrl.GetConfigOrDie in the operator manager.
	return operatorConfig
}

func grantTelemetryWatchTestRole(t *testing.T, ctx context.Context, c client.Client, suffix string, groups, verbs []string) *rbacv1.ClusterRoleBinding {
	t.Helper()
	name := telemetryWatchTestUser + "-" + suffix
	role := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Rules:      []rbacv1.PolicyRule{{APIGroups: groups, Resources: []string{"*"}, Verbs: verbs}},
	}
	require.NoError(t, client.IgnoreAlreadyExists(c.Create(ctx, role)))
	binding := &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: name},
		Subjects:   []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: "User", Name: telemetryWatchTestUser}},
	}
	require.NoError(t, c.Create(ctx, binding))
	return binding
}

type telemetryWatchTestRequests struct {
	attempts  int
	forbidden int
	active    int
	selector  string
}

type telemetryWatchTestTraffic struct {
	mu       sync.Mutex
	requests map[string]telemetryWatchTestRequests
}

func (t *telemetryWatchTestTraffic) get(namespace, resource string) telemetryWatchTestRequests {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.requests[namespace+"/"+resource]
}

type telemetryWatchTestTransport struct {
	http.RoundTripper
	traffic *telemetryWatchTestTraffic
}

func (t telemetryWatchTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	parts := strings.Split(strings.TrimPrefix(req.URL.Path, "/"), "/")
	if req.Method != http.MethodGet || len(parts) != 6 || parts[0] != "apis" || parts[3] != "namespaces" {
		return t.RoundTripper.RoundTrip(req)
	}
	key := parts[4] + "/" + parts[5]
	t.traffic.update(key, func(state *telemetryWatchTestRequests) { state.attempts++ })
	response, err := t.RoundTripper.RoundTrip(req)
	if err != nil {
		return response, err
	}
	if response.StatusCode == http.StatusForbidden {
		t.traffic.update(key, func(state *telemetryWatchTestRequests) { state.forbidden++ })
	}
	if response.StatusCode == http.StatusOK && req.URL.Query().Get("watch") == "true" {
		t.traffic.update(key, func(state *telemetryWatchTestRequests) {
			state.active++
			state.selector = req.URL.Query().Get("fieldSelector")
		})
		response.Body = telemetryWatchTestBody{
			ReadCloser: response.Body,
			closed: sync.OnceFunc(func() {
				t.traffic.update(key, func(state *telemetryWatchTestRequests) { state.active-- })
			}),
		}
	}
	return response, nil
}

func (t *telemetryWatchTestTraffic) update(key string, update func(*telemetryWatchTestRequests)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	current := t.requests[key]
	update(&current)
	t.requests[key] = current
}

type telemetryWatchTestBody struct {
	io.ReadCloser
	closed func()
}

func (b telemetryWatchTestBody) Close() error {
	err := b.ReadCloser.Close()
	b.closed()
	return err
}

func setTelemetryTestGatewayReady(t *testing.T, ctx context.Context, c client.Client, gateway *appsv1.Deployment, ready corev1.ConditionStatus) {
	t.Helper()
	gateway.Status.Conditions = []appsv1.DeploymentCondition{{Type: appsv1.DeploymentAvailable, Status: ready}}
	require.NoError(t, c.Status().Update(ctx, gateway))
}

func createReadyTelemetryTestGrafana(t *testing.T, ctx context.Context, c client.Client, namespace string) {
	t.Helper()
	obj := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{}}}
	obj.SetAPIVersion("grafana.integreatly.org/v1beta1")
	obj.SetKind("Grafana")
	obj.SetName("grafana")
	obj.SetNamespace(namespace)
	require.NoError(t, c.Create(ctx, obj))
	require.NoError(t, unstructured.SetNestedField(obj.Object, "complete", "status", "stage"))
	require.NoError(t, c.Status().Update(ctx, obj))
}

func createTelemetryTestDeployment(t *testing.T, c client.Client, namespace, name string) *appsv1.Deployment {
	t.Helper()
	labels := map[string]string{"app": name}
	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: name, Image: "example.invalid/fixture:test"}}},
			},
		},
	}
	require.NoError(t, c.Create(context.Background(), deployment))
	return deployment
}

func createOperationalVictoriaResources(t *testing.T, ctx context.Context, c client.Client, namespace string) {
	t.Helper()
	for _, resource := range []struct{ kind, name, version string }{
		{"VMSingle", "victoria-instance", "v1beta1"},
		{"VMAgent", "victoria-agent", "v1beta1"},
		{"VLSingle", "victoria-logs", "v1"},
		{"VTSingle", "victoria-traces", "v1"},
	} {
		obj := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{}}}
		obj.SetAPIVersion("operator.victoriametrics.com/" + resource.version)
		obj.SetKind(resource.kind)
		obj.SetName(resource.name)
		obj.SetNamespace(namespace)
		if resource.kind == "VMAgent" {
			obj.Object["spec"] = map[string]any{"remoteWrite": []any{map[string]any{"url": "https://example.invalid/write"}}}
		}
		require.NoError(t, c.Create(ctx, obj))
		require.NoError(t, unstructured.SetNestedField(obj.Object, "operational", "status", "updateStatus"))
		require.NoError(t, c.Status().Update(ctx, obj))
	}
}
