package preflight

import (
	"context"
	"fmt"
	"sort"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

const (
	awsLoadBalancerControllerName = "ingress.k8s.aws/alb"
	ingressNginxControllerName    = "k8s.io/ingress-nginx"
	awsTargetTypeAnnotation       = "alb.ingress.kubernetes.io/target-type"
	awsHealthCheckPathAnnotation  = "alb.ingress.kubernetes.io/healthcheck-path"
)

var gatewayClassGVK = schema.GroupVersionKind{
	Group: gatewayv1.GroupVersion.Group, Version: gatewayv1.GroupVersion.Version, Kind: "GatewayClass",
}

// RunNetworkingControllerReadinessCheck verifies that the controller selected by the
// configured IngressClass or GatewayClass has reported or exposed a running workload.
func RunNetworkingControllerReadinessCheck(
	ctx context.Context,
	spec *apiv2.WeightsAndBiasesSpec,
	env Env,
) Result {
	if spec == nil || spec.Networking.Mode == apiv2.NetworkingModeNone {
		return NewResult(NetworkingControllerReadinessCheck, OutcomeSkipped, "networking mode is none")
	}
	if env.Reader == nil {
		return NewResult(NetworkingControllerReadinessCheck, OutcomeSkipped, "cluster reads are not available")
	}

	switch spec.Networking.Mode {
	case apiv2.NetworkingModeIngress:
		return runIngressControllerReadinessCheck(ctx, spec, env)
	case apiv2.NetworkingModeGatewayAPI:
		return runGatewayControllerReadinessCheck(ctx, spec, env)
	default:
		return NewResult(NetworkingControllerReadinessCheck, OutcomeFail,
			fmt.Sprintf("spec.networking.mode %q must be none, ingress, or gateway", spec.Networking.Mode))
	}
}

func runIngressControllerReadinessCheck(
	ctx context.Context,
	spec *apiv2.WeightsAndBiasesSpec,
	env Env,
) Result {
	config := spec.Networking.Ingress
	if config == nil || config.IngressClassName == nil || strings.TrimSpace(*config.IngressClassName) == "" {
		return NewResult(NetworkingControllerReadinessCheck, OutcomeFail,
			"spec.networking.ingress.ingressClassName is required")
	}
	className := strings.TrimSpace(*config.IngressClassName)
	ingressClass := &networkingv1.IngressClass{}
	if err := env.Reader.Get(ctx, types.NamespacedName{Name: className}, ingressClass); err != nil {
		if apierrors.IsNotFound(err) {
			return NewResult(NetworkingControllerReadinessCheck, OutcomeFail,
				fmt.Sprintf("IngressClass %q does not exist, so its controller cannot be verified", className))
		}
		return NewResult(NetworkingControllerReadinessCheck, OutcomeUnknown,
			fmt.Sprintf("read IngressClass %q: %v", className, err))
	}
	controllerName := strings.TrimSpace(string(ingressClass.Spec.Controller))
	if controllerName == "" {
		return NewResult(NetworkingControllerReadinessCheck, OutcomeFail,
			fmt.Sprintf("IngressClass %q has no spec.controller", className))
	}

	ready, warning, err := ingressControllerWorkloadReady(ctx, env.Reader, controllerName)
	if err != nil {
		return NewResult(NetworkingControllerReadinessCheck, OutcomeUnknown, err.Error())
	}
	if !ready {
		return NewResult(NetworkingControllerReadinessCheck, OutcomeFail, warning)
	}

	warnings := make([]string, 0)
	if warning != "" {
		warnings = append(warnings, warning)
	}
	if controllerName == awsLoadBalancerControllerName {
		albWarnings, err := awsLoadBalancerConfigurationWarnings(ctx, spec, env)
		if err != nil {
			return NewResult(NetworkingControllerReadinessCheck, OutcomeUnknown, err.Error())
		}
		warnings = append(warnings, albWarnings...)
	}
	if len(warnings) > 0 {
		return NewResult(NetworkingControllerReadinessCheck, OutcomePass,
			"warning: "+strings.Join(warnings, "; "))
	}
	return NewResult(NetworkingControllerReadinessCheck, OutcomePass,
		fmt.Sprintf("IngressClass %q controller %q has a ready workload", className, controllerName))
}

func runGatewayControllerReadinessCheck(
	ctx context.Context,
	spec *apiv2.WeightsAndBiasesSpec,
	env Env,
) Result {
	className, result := selectedGatewayClassName(ctx, &spec.Networking, env, NetworkingControllerReadinessCheck)
	if result != nil {
		return *result
	}
	resource := &unstructured.Unstructured{}
	resource.SetGroupVersionKind(gatewayClassGVK)
	if err := env.Reader.Get(ctx, types.NamespacedName{Name: className}, resource); err != nil {
		switch {
		case apierrors.IsNotFound(err):
			return NewResult(NetworkingControllerReadinessCheck, OutcomeFail,
				fmt.Sprintf("GatewayClass %q does not exist, so its controller cannot be verified", className))
		case meta.IsNoMatchError(err):
			return NewResult(NetworkingControllerReadinessCheck, OutcomeFail,
				gatewayAPIGroupVersion+" GatewayClass API is not served")
		default:
			return NewResult(NetworkingControllerReadinessCheck, OutcomeUnknown,
				fmt.Sprintf("read GatewayClass %q: %v", className, err))
		}
	}

	gatewayClass := &gatewayv1.GatewayClass{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(resource.Object, gatewayClass); err != nil {
		return NewResult(NetworkingControllerReadinessCheck, OutcomeUnknown,
			fmt.Sprintf("decode GatewayClass %q: %v", className, err))
	}
	controllerName := strings.TrimSpace(string(gatewayClass.Spec.ControllerName))
	if controllerName == "" {
		return NewResult(NetworkingControllerReadinessCheck, OutcomeFail,
			fmt.Sprintf("GatewayClass %q has no spec.controllerName", className))
	}
	accepted := meta.FindStatusCondition(gatewayClass.Status.Conditions,
		string(gatewayv1.GatewayClassConditionStatusAccepted))
	if accepted == nil {
		return NewResult(NetworkingControllerReadinessCheck, OutcomeFail,
			fmt.Sprintf("GatewayClass %q has not reported Accepted=True; controller %q may not be running",
				className, controllerName))
	}
	if accepted.Status != metav1.ConditionTrue {
		detail := strings.TrimSpace(strings.Join([]string{accepted.Reason, accepted.Message}, ": "))
		if detail == ":" || detail == "" {
			detail = string(accepted.Status)
		}
		return NewResult(NetworkingControllerReadinessCheck, OutcomeFail,
			fmt.Sprintf("GatewayClass %q is not Accepted by controller %q (%s)",
				className, controllerName, detail))
	}
	return NewResult(NetworkingControllerReadinessCheck, OutcomePass,
		fmt.Sprintf("GatewayClass %q is Accepted by controller %q", className, controllerName))
}

func selectedGatewayClassName(
	ctx context.Context,
	networking *apiv2.NetworkingSpec,
	env Env,
	checkName string,
) (string, *Result) {
	if networking == nil || networking.GatewayAPI == nil {
		result := NewResult(checkName, OutcomeFail,
			"spec.networking.gatewayAPI is required when mode is gateway")
		return "", &result
	}
	config := networking.GatewayAPI.Gateway
	if config.Managed {
		if config.GatewayClassName == nil || strings.TrimSpace(*config.GatewayClassName) == "" {
			result := NewResult(checkName, OutcomeFail,
				"spec.networking.gatewayAPI.gateway.gatewayClassName is required for a managed Gateway")
			return "", &result
		}
		if strings.TrimSpace(*config.GatewayClassName) != *config.GatewayClassName {
			result := NewResult(checkName, OutcomeFail,
				"spec.networking.gatewayAPI.gateway.gatewayClassName must not contain leading or trailing whitespace")
			return "", &result
		}
		return *config.GatewayClassName, nil
	}
	if config.GatewayRef == nil || strings.TrimSpace(config.GatewayRef.Name) == "" {
		result := NewResult(checkName, OutcomeFail,
			"spec.networking.gatewayAPI.gateway.gatewayRef is required for an existing Gateway")
		return "", &result
	}
	namespace := strings.TrimSpace(config.GatewayRef.Namespace)
	if namespace == "" {
		namespace = env.Namespace
	}
	if namespace == "" {
		result := NewResult(checkName, OutcomeSkipped,
			"the target namespace is required to resolve the existing Gateway")
		return "", &result
	}
	key := types.NamespacedName{Namespace: namespace, Name: strings.TrimSpace(config.GatewayRef.Name)}
	resource := &unstructured.Unstructured{}
	resource.SetGroupVersionKind(existingGatewayGVK)
	if err := env.Reader.Get(ctx, key, resource); err != nil {
		switch {
		case apierrors.IsNotFound(err):
			result := NewResult(checkName, OutcomeFail,
				fmt.Sprintf("existing Gateway %s does not exist, so its GatewayClass cannot be resolved", key.String()))
			return "", &result
		case meta.IsNoMatchError(err):
			result := NewResult(checkName, OutcomeFail,
				gatewayAPIGroupVersion+" Gateway API is not served")
			return "", &result
		default:
			result := NewResult(checkName, OutcomeUnknown,
				fmt.Sprintf("read existing Gateway %s: %v", key.String(), err))
			return "", &result
		}
	}
	className, found, err := unstructured.NestedString(resource.Object, "spec", "gatewayClassName")
	if err != nil {
		result := NewResult(checkName, OutcomeUnknown,
			fmt.Sprintf("read spec.gatewayClassName from existing Gateway %s: %v", key.String(), err))
		return "", &result
	}
	if !found || strings.TrimSpace(className) == "" {
		result := NewResult(checkName, OutcomeFail,
			fmt.Sprintf("existing Gateway %s has no spec.gatewayClassName", key.String()))
		return "", &result
	}
	return strings.TrimSpace(className), nil
}

func ingressControllerWorkloadReady(
	ctx context.Context,
	reader client.Reader,
	controllerName string,
) (bool, string, error) {
	identifiers, known := controllerWorkloadIdentifiers(controllerName)
	status, err := findControllerWorkload(ctx, reader, controllerName, identifiers, "ingress-controller")
	if err != nil {
		return false, "", err
	}
	if status.readyWorkload != "" {
		return true, "", nil
	}
	if len(status.candidates) > 0 {
		return false, fmt.Sprintf("controller %q has no ready workload; found %s",
			controllerName, strings.Join(status.candidates, ", ")), nil
	}
	if known {
		return false, fmt.Sprintf("no Deployment or Pod was found for ingress controller %q", controllerName), nil
	}
	return true, fmt.Sprintf("controller workload discovery is not defined for %q; verify that the Ingress controller is running",
		controllerName), nil
}

type controllerWorkloadStatus struct {
	readyWorkload string
	candidates    []string
}

func findControllerWorkload(
	ctx context.Context,
	reader client.Reader,
	controllerName string,
	identifiers []string,
	description string,
) (controllerWorkloadStatus, error) {
	status := controllerWorkloadStatus{}
	deployments := &appsv1.DeploymentList{}
	if err := reader.List(ctx, deployments); err != nil {
		return status, fmt.Errorf("list %s Deployments: %w", description, err)
	}
	for index := range deployments.Items {
		deployment := &deployments.Items[index]
		if !controllerWorkloadMatches(deployment.Name, deployment.Labels,
			deployment.Spec.Template.Spec.Containers, controllerName, identifiers) {
			continue
		}
		name := "Deployment " + deployment.Namespace + "/" + deployment.Name
		status.candidates = append(status.candidates, name)
		if deploymentAvailable(deployment) {
			status.readyWorkload = name
			return status, nil
		}
	}

	pods := &corev1.PodList{}
	if err := reader.List(ctx, pods); err != nil {
		return status, fmt.Errorf("list %s Pods: %w", description, err)
	}
	for index := range pods.Items {
		pod := &pods.Items[index]
		if !controllerWorkloadMatches(pod.Name, pod.Labels, pod.Spec.Containers, controllerName, identifiers) {
			continue
		}
		name := "Pod " + pod.Namespace + "/" + pod.Name
		status.candidates = append(status.candidates, name)
		if podReady(pod) {
			status.readyWorkload = name
			return status, nil
		}
	}

	sort.Strings(status.candidates)
	return status, nil
}

func controllerWorkloadIdentifiers(controllerName string) ([]string, bool) {
	known := map[string][]string{
		awsLoadBalancerControllerName:          {"aws-load-balancer-controller"},
		ingressNginxControllerName:             {"ingress-nginx/controller"},
		"nginx.org/ingress-controller":         {"nginx-ingress-controller"},
		"traefik.io/ingress-controller":        {"traefik"},
		"haproxy.org/ingress-controller":       {"haproxy-ingress"},
		"konghq.com/ingress-controller":        {"kong-ingress-controller"},
		"projectcontour.io/ingress-controller": {"contour"},
	}
	identifiers, ok := known[controllerName]
	return identifiers, ok
}

func controllerWorkloadMatches(
	name string,
	labels map[string]string,
	containers []corev1.Container,
	controllerName string,
	identifiers []string,
) bool {
	parts := []string{name}
	resolvedControllerClass := false
	unresolvedControllerClass := false
	for key, value := range labels {
		parts = append(parts, key, value)
	}
	for _, container := range containers {
		parts = append(parts, container.Name, container.Image)
		arguments := append(append([]string{}, container.Command...), container.Args...)
		parts = append(parts, arguments...)
		if className, found := controllerClassArgument(arguments); found {
			className, resolved := resolveControllerClassValue(className, container.Env)
			if !resolved {
				unresolvedControllerClass = true
				continue
			}
			resolvedControllerClass = true
			if className == controllerName {
				return true
			}
		}
	}
	if resolvedControllerClass && !unresolvedControllerClass {
		return false
	}
	if controllerName == ingressNginxControllerName &&
		ingressNginxControllerWorkloadMatches(name, labels, containers) {
		return true
	}
	for _, container := range containers {
		arguments := append(append([]string{}, container.Command...), container.Args...)
		for _, argument := range arguments {
			if argument == controllerName || strings.HasSuffix(argument, "="+controllerName) {
				return true
			}
		}
	}
	haystack := strings.ToLower(strings.Join(parts, " "))
	for _, identifier := range identifiers {
		if strings.Contains(haystack, strings.ToLower(identifier)) {
			return true
		}
	}
	return false
}

func ingressNginxControllerWorkloadMatches(
	workloadName string,
	labels map[string]string,
	containers []corev1.Container,
) bool {
	component := labels["app.kubernetes.io/component"]
	if component == "" {
		component = labels["component"]
	}
	name := labels["app.kubernetes.io/name"]
	if name == "" {
		name = labels["app"]
	}
	if strings.EqualFold(component, "controller") && strings.EqualFold(name, "ingress-nginx") {
		return true
	}

	workloadName = strings.ToLower(workloadName)
	controllerShapedName := workloadName == "ingress-nginx-controller" ||
		strings.HasSuffix(workloadName, "-ingress-nginx-controller") ||
		strings.Contains(workloadName, "-ingress-nginx-controller-") ||
		strings.HasPrefix(workloadName, "ingress-nginx-controller-")
	if !controllerShapedName {
		return false
	}
	for _, container := range containers {
		if strings.EqualFold(container.Name, "controller") {
			return true
		}
	}
	return false
}

func controllerClassArgument(arguments []string) (string, bool) {
	for index, argument := range arguments {
		switch {
		case strings.HasPrefix(argument, "--controller-class="):
			return strings.TrimPrefix(argument, "--controller-class="), true
		case argument == "--controller-class":
			if index+1 < len(arguments) {
				return arguments[index+1], true
			}
			return "", true
		}
	}
	return "", false
}

func resolveControllerClassValue(value string, env []corev1.EnvVar) (string, bool) {
	literalValues := make(map[string]string, len(env))
	for _, variable := range env {
		if variable.ValueFrom != nil {
			delete(literalValues, variable.Name)
			continue
		}
		expanded, resolved := expandControllerClassValue(variable.Value, literalValues)
		if !resolved {
			delete(literalValues, variable.Name)
			continue
		}
		literalValues[variable.Name] = expanded
	}
	return expandControllerClassValue(value, literalValues)
}

func expandControllerClassValue(value string, literalValues map[string]string) (string, bool) {
	var expanded strings.Builder
	for cursor := 0; cursor < len(value); {
		relativeDollar := strings.IndexByte(value[cursor:], '$')
		if relativeDollar < 0 {
			expanded.WriteString(value[cursor:])
			break
		}
		dollar := cursor + relativeDollar
		expanded.WriteString(value[cursor:dollar])
		if dollar+1 >= len(value) {
			expanded.WriteByte('$')
			break
		}

		switch value[dollar+1] {
		case '$':
			expanded.WriteByte('$')
			cursor = dollar + 2
		case '(':
			relativeClose := strings.IndexByte(value[dollar+2:], ')')
			if relativeClose < 0 {
				return "", false
			}
			closeIndex := dollar + 2 + relativeClose
			name := value[dollar+2 : closeIndex]
			replacement, found := literalValues[name]
			if name == "" || !found {
				return "", false
			}
			expanded.WriteString(replacement)
			cursor = closeIndex + 1
		default:
			expanded.WriteByte('$')
			cursor = dollar + 1
		}
	}
	return expanded.String(), true
}

func deploymentAvailable(deployment *appsv1.Deployment) bool {
	return deployment.Status.AvailableReplicas > 0
}

func podReady(pod *corev1.Pod) bool {
	if pod.Status.Phase != corev1.PodRunning {
		return false
	}
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReady {
			return condition.Status == corev1.ConditionTrue
		}
	}
	return false
}

func awsLoadBalancerConfigurationWarnings(
	ctx context.Context,
	spec *apiv2.WeightsAndBiasesSpec,
	env Env,
) ([]string, error) {
	config := spec.Networking.Ingress
	managed := config == nil || config.Managed == nil || *config.Managed
	warnings := make([]string, 0)
	if managed && !annotationEquals(spec.Networking.Annotations, awsTargetTypeAnnotation, "ip") {
		warnings = append(warnings, fmt.Sprintf(
			"spec.networking.annotations must set %s to %q for AWS Load Balancer Controller",
			awsTargetTypeAnnotation, "ip"))
	}
	if env.Namespace == "" || config == nil {
		return warnings, nil
	}

	ingresses, err := selectedALBIngresses(ctx, spec, env)
	if err != nil {
		return nil, err
	}
	if !managed {
		for index := range ingresses {
			ingress := &ingresses[index]
			if !annotationEquals(ingress.Annotations, awsTargetTypeAnnotation, "ip") {
				warnings = append(warnings, fmt.Sprintf("Ingress %s/%s must set %s to %q",
					ingress.Namespace, ingress.Name, awsTargetTypeAnnotation, "ip"))
			}
		}
	}

	backendServices := ingressBackendServiceNames(ingresses)
	if len(backendServices) == 0 {
		return warnings, nil
	}
	services := &corev1.ServiceList{}
	if err := env.Reader.List(ctx, services, client.InNamespace(env.Namespace)); err != nil {
		return nil, fmt.Errorf("list Services used by ALB Ingress resources in namespace %s: %w", env.Namespace, err)
	}
	serviceByName := make(map[string]*corev1.Service, len(services.Items))
	for index := range services.Items {
		serviceByName[services.Items[index].Name] = &services.Items[index]
	}
	for _, name := range backendServices {
		service := serviceByName[name]
		switch {
		case service == nil:
			warnings = append(warnings, fmt.Sprintf("ALB backend Service %s/%s does not exist", env.Namespace, name))
		case strings.TrimSpace(service.Annotations[awsHealthCheckPathAnnotation]) == "":
			warnings = append(warnings, fmt.Sprintf(
				"ALB backend Service %s/%s must set %s to its readiness path",
				env.Namespace, name, awsHealthCheckPathAnnotation))
		}
	}
	return warnings, nil
}

func selectedALBIngresses(
	ctx context.Context,
	spec *apiv2.WeightsAndBiasesSpec,
	env Env,
) ([]networkingv1.Ingress, error) {
	config := spec.Networking.Ingress
	managed := config.Managed == nil || *config.Managed
	if managed || config.Name != "" {
		name := config.Name
		if name == "" {
			name = env.CRName
		}
		if name == "" {
			return nil, nil
		}
		ingress := &networkingv1.Ingress{}
		key := types.NamespacedName{Namespace: env.Namespace, Name: name}
		if err := env.Reader.Get(ctx, key, ingress); err != nil {
			if apierrors.IsNotFound(err) {
				return nil, nil
			}
			return nil, fmt.Errorf("read ALB Ingress %s: %w", key.String(), err)
		}
		return []networkingv1.Ingress{*ingress}, nil
	}

	all := &networkingv1.IngressList{}
	if err := env.Reader.List(ctx, all, client.InNamespace(env.Namespace)); err != nil {
		return nil, fmt.Errorf("list ALB Ingress resources in namespace %s: %w", env.Namespace, err)
	}
	hostnames, err := expectedIngressHostnames(spec)
	if err != nil || len(hostnames) == 0 {
		return nil, nil
	}
	selected := make([]networkingv1.Ingress, 0)
	for index := range all.Items {
		ingress := &all.Items[index]
		if effectiveIngressClass(ingress) != strings.TrimSpace(*config.IngressClassName) {
			continue
		}
		if ingressRoutesAnyHostname(ingress, hostnames) {
			selected = append(selected, *ingress.DeepCopy())
		}
	}
	return selected, nil
}

func ingressRoutesAnyHostname(ingress *networkingv1.Ingress, hostnames []string) bool {
	for _, hostname := range hostnames {
		if ingressRoutesHostname(ingress, hostname) {
			return true
		}
	}
	return false
}

func ingressBackendServiceNames(ingresses []networkingv1.Ingress) []string {
	names := map[string]bool{}
	for index := range ingresses {
		ingress := &ingresses[index]
		if ingress.Spec.DefaultBackend != nil && ingress.Spec.DefaultBackend.Service != nil {
			names[ingress.Spec.DefaultBackend.Service.Name] = true
		}
		for _, rule := range ingress.Spec.Rules {
			if rule.HTTP == nil {
				continue
			}
			for _, path := range rule.HTTP.Paths {
				if path.Backend.Service != nil {
					names[path.Backend.Service.Name] = true
				}
			}
		}
	}
	result := make([]string, 0, len(names))
	for name := range names {
		if name != "" {
			result = append(result, name)
		}
	}
	sort.Strings(result)
	return result
}

func annotationEquals(annotations map[string]string, key, expected string) bool {
	return strings.EqualFold(strings.TrimSpace(annotations[key]), expected)
}
