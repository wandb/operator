package preflight

import (
	"context"
	"fmt"
	"sort"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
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
	defaultIngressClassAnnotation       = "ingressclass.kubernetes.io/is-default-class"
	legacyDefaultIngressClassAnnotation = "ingressclass.beta.kubernetes.io/is-default-class"
)

var nginxClientSettingsPolicyGVK = schema.GroupVersionKind{
	Group: "gateway.nginx.org", Version: "v1alpha1", Kind: "ClientSettingsPolicy",
}

// RunIngressClassValidationCheck verifies that ingress networking resolves to
// exactly one usable IngressClass.
func RunIngressClassValidationCheck(
	ctx context.Context,
	spec *apiv2.NetworkingSpec,
	env Env,
) Result {
	if spec == nil || spec.Mode != apiv2.NetworkingModeIngress {
		return NewResult(IngressClassValidationCheck, OutcomeSkipped, "Ingress networking is not selected")
	}
	if env.Reader == nil {
		return NewResult(IngressClassValidationCheck, OutcomeSkipped, "cluster reads are not available")
	}

	className := ""
	if spec.Ingress != nil && spec.Ingress.IngressClassName != nil {
		className = strings.TrimSpace(*spec.Ingress.IngressClassName)
	}
	if className != "" {
		ingressClass := &networkingv1.IngressClass{}
		if err := env.Reader.Get(ctx, types.NamespacedName{Name: className}, ingressClass); err != nil {
			if apierrors.IsNotFound(err) {
				return NewResult(IngressClassValidationCheck, OutcomeFail,
					fmt.Sprintf("spec.networking.ingress.ingressClassName references missing IngressClass %q", className))
			}
			return NewResult(IngressClassValidationCheck, OutcomeUnknown,
				fmt.Sprintf("read IngressClass %q: %v", className, err))
		}
		return validateIngressClass(ingressClass)
	}

	classes := &networkingv1.IngressClassList{}
	if err := env.Reader.List(ctx, classes); err != nil {
		return NewResult(IngressClassValidationCheck, OutcomeUnknown,
			fmt.Sprintf("list default IngressClasses: %v", err))
	}
	defaults := make([]string, 0)
	for index := range classes.Items {
		if ingressClassIsDefault(&classes.Items[index]) {
			defaults = append(defaults, classes.Items[index].Name)
		}
	}
	sort.Strings(defaults)
	switch len(defaults) {
	case 0:
		return NewResult(IngressClassValidationCheck, OutcomeFail,
			"spec.networking.ingress.ingressClassName is unset and the cluster has no default IngressClass")
	case 1:
		for index := range classes.Items {
			if classes.Items[index].Name == defaults[0] {
				return validateIngressClass(&classes.Items[index])
			}
		}
	default:
		return NewResult(IngressClassValidationCheck, OutcomeFail,
			fmt.Sprintf("spec.networking.ingress.ingressClassName is unset and multiple default IngressClasses exist: %s; select one explicitly",
				strings.Join(defaults, ", ")))
	}
	return NewResult(IngressClassValidationCheck, OutcomeUnknown, "default IngressClass could not be resolved")
}

func validateIngressClass(ingressClass *networkingv1.IngressClass) Result {
	if ingressClass.DeletionTimestamp != nil {
		return NewResult(IngressClassValidationCheck, OutcomeFail,
			fmt.Sprintf("IngressClass %q is terminating", ingressClass.Name))
	}
	controller := strings.TrimSpace(ingressClass.Spec.Controller)
	if controller == "" {
		return NewResult(IngressClassValidationCheck, OutcomeFail,
			fmt.Sprintf("IngressClass %q has no spec.controller", ingressClass.Name))
	}
	return NewResult(IngressClassValidationCheck, OutcomePass,
		fmt.Sprintf("IngressClass %q uses controller %q", ingressClass.Name, controller))
}

func ingressClassIsDefault(ingressClass *networkingv1.IngressClass) bool {
	annotations := ingressClass.GetAnnotations()
	return strings.EqualFold(strings.TrimSpace(annotations[defaultIngressClassAnnotation]), "true") ||
		strings.EqualFold(strings.TrimSpace(annotations[legacyDefaultIngressClassAnnotation]), "true")
}

// RunGatewayClassValidationCheck verifies that the selected managed or existing
// Gateway resolves to an accepted, non-terminating GatewayClass.
func RunGatewayClassValidationCheck(
	ctx context.Context,
	spec *apiv2.NetworkingSpec,
	env Env,
) Result {
	if spec == nil || spec.Mode != apiv2.NetworkingModeGatewayAPI {
		return NewResult(GatewayClassValidationCheck, OutcomeSkipped, "Gateway networking is not selected")
	}
	if env.Reader == nil {
		return NewResult(GatewayClassValidationCheck, OutcomeSkipped, "cluster reads are not available")
	}

	className, result := selectedGatewayClassName(ctx, spec, env, GatewayClassValidationCheck)
	if result != nil {
		return *result
	}
	gatewayClass, result := readGatewayClass(ctx, env.Reader, className)
	if result != nil {
		return *result
	}
	if gatewayClass.DeletionTimestamp != nil {
		return NewResult(GatewayClassValidationCheck, OutcomeFail,
			fmt.Sprintf("GatewayClass %q is terminating", className))
	}
	controller := strings.TrimSpace(string(gatewayClass.Spec.ControllerName))
	if controller == "" {
		return NewResult(GatewayClassValidationCheck, OutcomeFail,
			fmt.Sprintf("GatewayClass %q has no spec.controllerName", className))
	}
	accepted := meta.FindStatusCondition(gatewayClass.Status.Conditions,
		string(gatewayv1.GatewayClassConditionStatusAccepted))
	if accepted == nil {
		return NewResult(GatewayClassValidationCheck, OutcomeFail,
			fmt.Sprintf("GatewayClass %q has not reported Accepted=True", className))
	}
	if accepted.Status != metav1.ConditionTrue {
		return NewResult(GatewayClassValidationCheck, OutcomeFail,
			fmt.Sprintf("GatewayClass %q is not Accepted: %s", className, conditionDetail(accepted)))
	}

	managed := spec.GatewayAPI != nil && spec.GatewayAPI.Gateway.Managed
	if managed && className == "nginx" {
		if env.Mapper == nil {
			return NewResult(GatewayClassValidationCheck, OutcomeUnknown,
				"no cluster API discovery available to verify NGINX ClientSettingsPolicy")
		}
		if _, err := env.Mapper.RESTMapping(nginxClientSettingsPolicyGVK.GroupKind(), nginxClientSettingsPolicyGVK.Version); err != nil {
			if meta.IsNoMatchError(err) {
				return NewResult(GatewayClassValidationCheck, OutcomeFail,
					"GatewayClass \"nginx\" requires gateway.nginx.org/v1alpha1 ClientSettingsPolicy; install or repair the NGINX Gateway Fabric CRDs")
			}
			return NewResult(GatewayClassValidationCheck, OutcomeUnknown,
				fmt.Sprintf("discover NGINX ClientSettingsPolicy API: %v", err))
		}
	}

	return NewResult(GatewayClassValidationCheck, OutcomePass,
		fmt.Sprintf("GatewayClass %q is Accepted by controller %q", className, controller))
}

func readGatewayClass(
	ctx context.Context,
	reader client.Reader,
	className string,
) (*gatewayv1.GatewayClass, *Result) {
	resource := &unstructured.Unstructured{}
	resource.SetGroupVersionKind(gatewayClassGVK)
	if err := reader.Get(ctx, types.NamespacedName{Name: className}, resource); err != nil {
		switch {
		case apierrors.IsNotFound(err):
			result := NewResult(GatewayClassValidationCheck, OutcomeFail,
				fmt.Sprintf("selected GatewayClass %q does not exist", className))
			return nil, &result
		case meta.IsNoMatchError(err):
			result := NewResult(GatewayClassValidationCheck, OutcomeFail,
				gatewayAPIGroupVersion+" GatewayClass API is not served")
			return nil, &result
		default:
			result := NewResult(GatewayClassValidationCheck, OutcomeUnknown,
				fmt.Sprintf("read GatewayClass %q: %v", className, err))
			return nil, &result
		}
	}
	gatewayClass := &gatewayv1.GatewayClass{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(resource.Object, gatewayClass); err != nil {
		result := NewResult(GatewayClassValidationCheck, OutcomeUnknown,
			fmt.Sprintf("decode GatewayClass %q: %v", className, err))
		return nil, &result
	}
	return gatewayClass, nil
}

func conditionDetail(condition *metav1.Condition) string {
	parts := make([]string, 0, 2)
	if strings.TrimSpace(condition.Reason) != "" {
		parts = append(parts, condition.Reason)
	}
	if strings.TrimSpace(condition.Message) != "" {
		parts = append(parts, condition.Message)
	}
	if len(parts) == 0 {
		return string(condition.Status)
	}
	return strings.Join(parts, ": ")
}
