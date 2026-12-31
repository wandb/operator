package preflight

import (
	"context"
	"reflect"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

func TestNetworkingControllerReadinessCheckTags(t *testing.T) {
	check := Checks[NetworkingControllerReadinessCheck]
	if check.Type != TypeCluster {
		t.Errorf("Type = %q, want %q", check.Type, TypeCluster)
	}
	if check.CRField != "spec" {
		t.Errorf("CRField = %q, want spec", check.CRField)
	}
	if !reflect.DeepEqual(check.ResourceReqs, []ResourceReq{ReqReadOnly}) {
		t.Errorf("ResourceReqs = %v, want [%s]", check.ResourceReqs, ReqReadOnly)
	}
	if len(check.DependsOn) != 0 {
		t.Errorf("DependsOn = %v, want no dependencies", check.DependsOn)
	}
}

func TestRunNetworkingControllerReadinessCheckSkipsWithoutNetworkingOrCluster(t *testing.T) {
	tests := []struct {
		name string
		spec apiv2.WeightsAndBiasesSpec
		env  Env
	}{
		{name: "networking disabled"},
		{name: "cluster reads unavailable", spec: ingressReadinessSpec("nginx", true)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := RunNetworkingControllerReadinessCheck(context.Background(), &tt.spec, tt.env)
			if result.Outcome != OutcomeSkipped {
				t.Fatalf("result = %+v, want skipped", result)
			}
		})
	}
}

func TestRunNetworkingControllerReadinessCheckIngressController(t *testing.T) {
	class := ingressClass("nginx", "k8s.io/ingress-nginx")
	ready := controllerDeployment("ingress-nginx", "ingress-nginx-controller", true)
	unready := controllerDeployment("ingress-nginx", "ingress-nginx-controller", false)
	tests := []struct {
		name        string
		objects     []client.Object
		wantOutcome Outcome
		wantMessage string
	}{
		{name: "ready", objects: []client.Object{class, ready}, wantOutcome: OutcomePass, wantMessage: "ready workload"},
		{name: "unready", objects: []client.Object{class, unready}, wantOutcome: OutcomeFail, wantMessage: "no ready workload"},
		{name: "missing workload", objects: []client.Object{class}, wantOutcome: OutcomeFail, wantMessage: "no Deployment or Pod"},
		{name: "missing class", wantOutcome: OutcomeFail, wantMessage: "does not exist"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := newNetworkingReadinessReader(t, tt.objects...)
			result := RunNetworkingControllerReadinessCheck(context.Background(),
				pointerToSpec(ingressReadinessSpec("nginx", true)), Env{Reader: reader})
			if result.Outcome != tt.wantOutcome || !strings.Contains(result.Message, tt.wantMessage) {
				t.Fatalf("result = %+v, want %s containing %q", result, tt.wantOutcome, tt.wantMessage)
			}
		})
	}
}

func TestRunNetworkingControllerReadinessCheckRejectsReadyControllerForDifferentClass(t *testing.T) {
	class := ingressClass("nginx", "k8s.io/ingress-nginx")
	tests := []struct {
		name string
		args []string
	}{
		{name: "equals form", args: []string{"--controller-class=example.com/private"}},
		{name: "separate form", args: []string{"--controller-class", "example.com/private"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			selected := controllerDeployment("ingress-nginx", "ingress-nginx-controller", false)
			selected.Spec.Template.Spec.Containers[0].Args = []string{"--controller-class=k8s.io/ingress-nginx"}
			other := controllerDeployment("ingress-nginx", "private-ingress-nginx-controller", true)
			other.Spec.Template.Spec.Containers[0].Image = selected.Spec.Template.Spec.Containers[0].Image
			other.Spec.Template.Spec.Containers[0].Args = tt.args

			reader := newNetworkingReadinessReader(t, class, selected, other)
			result := RunNetworkingControllerReadinessCheck(context.Background(),
				pointerToSpec(ingressReadinessSpec("nginx", true)), Env{Reader: reader})
			if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "no ready workload") {
				t.Fatalf("result = %+v, want the differently-classed ready controller to be ignored", result)
			}
		})
	}
}

func TestRunNetworkingControllerReadinessCheckRejectsReadyIngressDefaultBackend(t *testing.T) {
	class := ingressClass("nginx", ingressNginxControllerName)
	controller := controllerDeployment("ingress-nginx", "ingress-nginx-controller", false)
	defaultBackend := controllerDeployment("ingress-nginx", "ingress-nginx-defaultbackend", true)
	defaultBackend.Labels["app.kubernetes.io/component"] = "default-backend"
	defaultBackend.Spec.Template.Spec.Containers[0].Name = "default-backend"
	defaultBackend.Spec.Template.Spec.Containers[0].Image = "registry.k8s.io/defaultbackend-amd64:1.5"

	reader := newNetworkingReadinessReader(t, class, controller, defaultBackend)
	result := RunNetworkingControllerReadinessCheck(context.Background(),
		pointerToSpec(ingressReadinessSpec("nginx", true)), Env{Reader: reader})
	if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "no ready workload") {
		t.Fatalf("result = %+v, want ready default backend to be ignored", result)
	}
}

func TestRunNetworkingControllerReadinessCheckAcceptsRenamedIngressControllerImage(t *testing.T) {
	class := ingressClass("nginx", ingressNginxControllerName)
	controller := controllerDeployment("ingress-nginx", "ingress-nginx-controller", true)
	controller.Labels = nil
	controller.Spec.Template.Spec.Containers[0].Image = "registry.example.com/platform/renamed-controller:v1"

	reader := newNetworkingReadinessReader(t, class, controller)
	result := RunNetworkingControllerReadinessCheck(context.Background(),
		pointerToSpec(ingressReadinessSpec("nginx", true)), Env{Reader: reader})
	if result.Outcome != OutcomePass {
		t.Fatalf("result = %+v, want controller-specific name and container to identify the ready workload", result)
	}
}

func TestRunNetworkingControllerReadinessCheckResolvesEnvironmentBackedControllerClass(t *testing.T) {
	class := ingressClass("nginx", "k8s.io/ingress-nginx")
	tests := []struct {
		name     string
		args     []string
		envValue string
	}{
		{name: "equals form", args: []string{"--controller-class=$(CONTROLLER_CLASS)"}, envValue: "k8s.io/ingress-nginx"},
		{name: "separate form", args: []string{"--controller-class", "$(CONTROLLER_CLASS)"}, envValue: "k8s.io/ingress-nginx"},
		{name: "mixed literal and environment value", args: []string{"--controller-class=k8s.io/$(CONTROLLER_CLASS)"}, envValue: "ingress-nginx"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			controller := controllerDeployment("ingress-nginx", "ingress-nginx-controller", true)
			controller.Spec.Template.Spec.Containers[0].Args = tt.args
			controller.Spec.Template.Spec.Containers[0].Env = []corev1.EnvVar{{
				Name: "CONTROLLER_CLASS", Value: tt.envValue,
			}}

			reader := newNetworkingReadinessReader(t, class, controller)
			result := RunNetworkingControllerReadinessCheck(context.Background(),
				pointerToSpec(ingressReadinessSpec("nginx", true)), Env{Reader: reader})
			if result.Outcome != OutcomePass {
				t.Fatalf("result = %+v, want the literal environment value to select the controller", result)
			}
		})
	}
}

func TestRunNetworkingControllerReadinessCheckRejectsDifferentEnvironmentBackedControllerClass(t *testing.T) {
	class := ingressClass("nginx", "k8s.io/ingress-nginx")
	tests := []struct {
		name     string
		args     []string
		envValue string
	}{
		{name: "environment value", args: []string{"--controller-class=$(CONTROLLER_CLASS)"}, envValue: "example.com/private"},
		{name: "mixed literal and environment value", args: []string{"--controller-class=example.com/$(CONTROLLER_CLASS)"}, envValue: "private"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			selected := controllerDeployment("ingress-nginx", "ingress-nginx-controller", false)
			selected.Spec.Template.Spec.Containers[0].Args = []string{"--controller-class=k8s.io/ingress-nginx"}
			other := controllerDeployment("ingress-nginx", "private-ingress-nginx-controller", true)
			other.Spec.Template.Spec.Containers[0].Image = selected.Spec.Template.Spec.Containers[0].Image
			other.Spec.Template.Spec.Containers[0].Args = tt.args
			other.Spec.Template.Spec.Containers[0].Env = []corev1.EnvVar{{
				Name: "CONTROLLER_CLASS", Value: tt.envValue,
			}}

			reader := newNetworkingReadinessReader(t, class, selected, other)
			result := RunNetworkingControllerReadinessCheck(context.Background(),
				pointerToSpec(ingressReadinessSpec("nginx", true)), Env{Reader: reader})
			if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "no ready workload") {
				t.Fatalf("result = %+v, want the differently-classed ready controller to be ignored", result)
			}
		})
	}
}

func TestRunNetworkingControllerReadinessCheckDoesNotRejectUnresolvedEnvironmentControllerClass(t *testing.T) {
	class := ingressClass("nginx", "k8s.io/ingress-nginx")
	controller := controllerDeployment("ingress-nginx", "ingress-nginx-controller", true)
	controller.Spec.Template.Spec.Containers[0].Args = []string{"--controller-class=$(CONTROLLER_CLASS)"}
	controller.Spec.Template.Spec.Containers[0].Env = []corev1.EnvVar{{
		Name: "CONTROLLER_CLASS",
		ValueFrom: &corev1.EnvVarSource{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: "ingress-nginx-controller"},
			Key:                  "controller-class",
		}},
	}}

	reader := newNetworkingReadinessReader(t, class, controller)
	result := RunNetworkingControllerReadinessCheck(context.Background(),
		pointerToSpec(ingressReadinessSpec("nginx", true)), Env{Reader: reader})
	if result.Outcome != OutcomePass {
		t.Fatalf("result = %+v, want unresolved environment value to fall back to workload identifiers", result)
	}
}

func TestRunNetworkingControllerReadinessCheckUsesReadyControllerPod(t *testing.T) {
	class := ingressClass("nginx", "k8s.io/ingress-nginx")
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "ingress-nginx-controller", Namespace: "ingress-nginx"},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{
			Name: "controller", Image: "registry.k8s.io/ingress-nginx/controller:v1",
		}}},
		Status: corev1.PodStatus{
			Phase:      corev1.PodRunning,
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
		},
	}
	reader := newNetworkingReadinessReader(t, class, pod)
	result := RunNetworkingControllerReadinessCheck(context.Background(),
		pointerToSpec(ingressReadinessSpec("nginx", true)), Env{Reader: reader})
	if result.Outcome != OutcomePass {
		t.Fatalf("result = %+v, want pass from ready Pod", result)
	}
}

func TestRunNetworkingControllerReadinessCheckWarnsForUnknownIngressController(t *testing.T) {
	class := ingressClass("custom", "example.com/custom-ingress")
	reader := newNetworkingReadinessReader(t, class)
	result := RunNetworkingControllerReadinessCheck(context.Background(),
		pointerToSpec(ingressReadinessSpec("custom", true)), Env{Reader: reader})
	if result.Outcome != OutcomePass || !strings.HasPrefix(result.Message, "warning:") ||
		!strings.Contains(result.Message, "verify that the Ingress controller is running") {
		t.Fatalf("result = %+v, want actionable warning for unknown controller", result)
	}
}

func TestRunNetworkingControllerReadinessCheckWarnsForALBConfiguration(t *testing.T) {
	class := ingressClass("alb", awsLoadBalancerControllerName)
	controller := controllerDeployment("kube-system", "aws-load-balancer-controller", true)
	ingress := &networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{Name: "wandb", Namespace: "wandb"},
		Spec: networkingv1.IngressSpec{Rules: []networkingv1.IngressRule{{
			IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{
				Paths: []networkingv1.HTTPIngressPath{{Backend: networkingv1.IngressBackend{
					Service: &networkingv1.IngressServiceBackend{Name: "api"},
				}}},
			}},
		}}},
	}
	service := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "wandb"}}
	reader := newNetworkingReadinessReader(t, class, controller, ingress, service)
	result := RunNetworkingControllerReadinessCheck(context.Background(),
		pointerToSpec(ingressReadinessSpec("alb", true)), Env{
			Reader: reader, Namespace: "wandb", CRName: "wandb",
		})
	if result.Outcome != OutcomePass || !strings.HasPrefix(result.Message, "warning:") ||
		!strings.Contains(result.Message, awsTargetTypeAnnotation) ||
		!strings.Contains(result.Message, awsHealthCheckPathAnnotation) {
		t.Fatalf("result = %+v, want ALB target-type and Service health-check warnings", result)
	}
}

func TestRunNetworkingControllerReadinessCheckPassesSafeALBConfiguration(t *testing.T) {
	class := ingressClass("alb", awsLoadBalancerControllerName)
	controller := controllerDeployment("kube-system", "aws-load-balancer-controller", true)
	spec := ingressReadinessSpec("alb", true)
	spec.Networking.Annotations = map[string]string{awsTargetTypeAnnotation: "ip"}
	reader := newNetworkingReadinessReader(t, class, controller)
	result := RunNetworkingControllerReadinessCheck(context.Background(), &spec, Env{Reader: reader})
	if result.Outcome != OutcomePass || strings.Contains(result.Message, "warning:") {
		t.Fatalf("result = %+v, want clean ALB pass", result)
	}
}

func TestRunNetworkingControllerReadinessCheckGatewayClass(t *testing.T) {
	tests := []struct {
		name        string
		condition   *metav1.Condition
		wantOutcome Outcome
		wantMessage string
	}{
		{name: "accepted", condition: &metav1.Condition{
			Type: string(gatewayv1.GatewayClassConditionStatusAccepted), Status: metav1.ConditionTrue,
		}, wantOutcome: OutcomePass, wantMessage: "Accepted"},
		{name: "rejected", condition: &metav1.Condition{
			Type: string(gatewayv1.GatewayClassConditionStatusAccepted), Status: metav1.ConditionFalse,
			Reason: "InvalidParameters",
		}, wantOutcome: OutcomeFail, wantMessage: "InvalidParameters"},
		{name: "not reported", wantOutcome: OutcomeFail, wantMessage: "has not reported Accepted=True"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := newNetworkingReadinessReader(t)
			reader.gatewayClasses["shared"] = gatewayClassObject(t, "shared", "example.net/gateway", tt.condition)
			spec := managedGatewayReadinessSpec("shared")
			result := RunNetworkingControllerReadinessCheck(context.Background(), &spec, Env{Reader: reader})
			if result.Outcome != tt.wantOutcome || !strings.Contains(result.Message, tt.wantMessage) {
				t.Fatalf("result = %+v, want %s containing %q", result, tt.wantOutcome, tt.wantMessage)
			}
		})
	}
}

func TestRunNetworkingControllerReadinessCheckRejectsPaddedManagedGatewayClass(t *testing.T) {
	spec := managedGatewayReadinessSpec(" shared ")
	result := RunNetworkingControllerReadinessCheck(context.Background(), &spec, Env{
		Reader: newNetworkingReadinessReader(t),
	})
	if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "must not contain leading or trailing whitespace") {
		t.Fatalf("result = %+v, want gateway class whitespace failure", result)
	}
}

func TestRunNetworkingControllerReadinessCheckResolvesExistingGatewayClass(t *testing.T) {
	reader := newNetworkingReadinessReader(t)
	reader.gateways[types.NamespacedName{Namespace: "gateway-system", Name: "shared"}] =
		gatewayObject("shared", "gateway-system", "shared-class")
	reader.gatewayClasses["shared-class"] = gatewayClassObject(t, "shared-class", "example.net/gateway",
		&metav1.Condition{Type: string(gatewayv1.GatewayClassConditionStatusAccepted), Status: metav1.ConditionTrue})
	spec := existingGatewayReadinessSpec("shared", "gateway-system")
	result := RunNetworkingControllerReadinessCheck(context.Background(), &spec, Env{Reader: reader})
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "shared-class") {
		t.Fatalf("result = %+v, want existing Gateway class pass", result)
	}
}

func ingressReadinessSpec(className string, managed bool) apiv2.WeightsAndBiasesSpec {
	return apiv2.WeightsAndBiasesSpec{Networking: apiv2.NetworkingSpec{
		Mode: apiv2.NetworkingModeIngress,
		Ingress: &apiv2.IngressConfig{
			Managed: &managed, IngressClassName: &className,
		},
	}}
}

func managedGatewayReadinessSpec(className string) apiv2.WeightsAndBiasesSpec {
	return apiv2.WeightsAndBiasesSpec{Networking: apiv2.NetworkingSpec{
		Mode: apiv2.NetworkingModeGatewayAPI,
		GatewayAPI: &apiv2.GatewayAPIConfig{Gateway: apiv2.GatewayConfig{
			Managed: true, GatewayClassName: &className,
		}},
	}}
}

func existingGatewayReadinessSpec(name, namespace string) apiv2.WeightsAndBiasesSpec {
	return apiv2.WeightsAndBiasesSpec{Networking: apiv2.NetworkingSpec{
		Mode: apiv2.NetworkingModeGatewayAPI,
		GatewayAPI: &apiv2.GatewayAPIConfig{Gateway: apiv2.GatewayConfig{
			GatewayRef: &apiv2.GatewayReference{Name: name, Namespace: namespace},
		}},
	}}
}

func pointerToSpec(spec apiv2.WeightsAndBiasesSpec) *apiv2.WeightsAndBiasesSpec {
	return &spec
}

func ingressClass(name, controller string) *networkingv1.IngressClass {
	return &networkingv1.IngressClass{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:       networkingv1.IngressClassSpec{Controller: controller},
	}
}

func controllerDeployment(namespace, name string, ready bool) *appsv1.Deployment {
	status := corev1.ConditionFalse
	availableReplicas := int32(0)
	if ready {
		status = corev1.ConditionTrue
		availableReplicas = 1
	}
	image := name + ":latest"
	labels := map[string]string{}
	if namespace == "ingress-nginx" {
		image = "registry.k8s.io/ingress-nginx/controller:v1"
		labels["app.kubernetes.io/name"] = "ingress-nginx"
		labels["app.kubernetes.io/component"] = "controller"
	}
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: labels},
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "controller", Image: image}},
		}}},
		Status: appsv1.DeploymentStatus{
			AvailableReplicas: availableReplicas,
			Conditions: []appsv1.DeploymentCondition{{
				Type: appsv1.DeploymentAvailable, Status: status,
			}},
		},
	}
}

func gatewayObject(name, namespace, className string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": gatewayv1.GroupVersion.String(),
		"kind":       "Gateway",
		"metadata":   map[string]any{"name": name, "namespace": namespace},
		"spec":       map[string]any{"gatewayClassName": className},
	}}
}

func gatewayClassObject(
	t *testing.T,
	name string,
	controller gatewayv1.GatewayController,
	condition *metav1.Condition,
) *unstructured.Unstructured {
	t.Helper()
	class := &gatewayv1.GatewayClass{
		TypeMeta:   metav1.TypeMeta{APIVersion: gatewayv1.GroupVersion.String(), Kind: "GatewayClass"},
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:       gatewayv1.GatewayClassSpec{ControllerName: controller},
	}
	if condition != nil {
		class.Status.Conditions = []metav1.Condition{*condition}
	}
	object, err := runtime.DefaultUnstructuredConverter.ToUnstructured(class)
	if err != nil {
		t.Fatalf("convert GatewayClass: %v", err)
	}
	return &unstructured.Unstructured{Object: object}
}

type networkingReadinessReader struct {
	client.Reader
	gateways       map[types.NamespacedName]*unstructured.Unstructured
	gatewayClasses map[string]*unstructured.Unstructured
}

func newNetworkingReadinessReader(t *testing.T, objects ...client.Object) *networkingReadinessReader {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatalf("add client-go scheme: %v", err)
	}
	return &networkingReadinessReader{
		Reader:         fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build(),
		gateways:       map[types.NamespacedName]*unstructured.Unstructured{},
		gatewayClasses: map[string]*unstructured.Unstructured{},
	}
}

func (reader *networkingReadinessReader) Get(
	ctx context.Context,
	key client.ObjectKey,
	object client.Object,
	options ...client.GetOption,
) error {
	resource, ok := object.(*unstructured.Unstructured)
	if !ok {
		return reader.Reader.Get(ctx, key, object, options...)
	}
	var source *unstructured.Unstructured
	switch resource.GroupVersionKind().Kind {
	case "Gateway":
		source = reader.gateways[key]
	case "GatewayClass":
		source = reader.gatewayClasses[key.Name]
	}
	if source == nil {
		gvk := resource.GroupVersionKind()
		return apierrors.NewNotFound(schema.GroupResource{Group: gvk.Group, Resource: strings.ToLower(gvk.Kind)}, key.Name)
	}
	resource.Object = runtime.DeepCopyJSON(source.Object)
	return nil
}
