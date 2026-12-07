package preflight

import (
	"context"
	"fmt"
	"sort"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

const (
	gatewayAPIGroupVersion = "gateway.networking.k8s.io/v1"
	namespaceNameLabel     = "kubernetes.io/metadata.name"
)

var existingGatewayGVK = schema.GroupVersionKind{
	Group: gatewayv1.GroupVersion.Group, Version: gatewayv1.GroupVersion.Version, Kind: "Gateway",
}

type namespaceAdmission int

const (
	namespaceDenied namespaceAdmission = iota
	namespaceAllowed
	namespaceUnknown
)

// RunExistingGatewayResourceCheck verifies that an external Gateway has a usable listener for W&B HTTPRoutes.
func RunExistingGatewayResourceCheck(ctx context.Context, spec *apiv2.WeightsAndBiasesSpec, env Env) Result {
	if env.Reader == nil {
		return NewResult(ExistingGatewayResourceCheck, OutcomeSkipped, "cluster reads are not available")
	}
	config, result := validatedExistingGatewayConfiguration(spec, env)
	if result != nil {
		return *result
	}

	ref := config.Gateway.GatewayRef
	gatewayNamespace := ref.Namespace
	if gatewayNamespace == "" {
		gatewayNamespace = env.Namespace
	}
	key := types.NamespacedName{Namespace: gatewayNamespace, Name: ref.Name}
	resource := &unstructured.Unstructured{}
	resource.SetGroupVersionKind(existingGatewayGVK)
	if err := env.Reader.Get(ctx, key, resource); err != nil {
		switch {
		case apierrors.IsNotFound(err):
			return NewResult(ExistingGatewayResourceCheck, OutcomeFail,
				fmt.Sprintf("spec.networking.gatewayAPI.gateway.gatewayRef references missing Gateway %s", key.String()))
		case meta.IsNoMatchError(err):
			return NewResult(ExistingGatewayResourceCheck, OutcomeFail,
				gatewayAPIGroupVersion+" Gateway API is not served; install or repair the Gateway API CRDs")
		default:
			return NewResult(ExistingGatewayResourceCheck, OutcomeUnknown,
				fmt.Sprintf("read existing Gateway %s: %v", key.String(), err))
		}
	}

	gateway := &gatewayv1.Gateway{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(resource.Object, gateway); err != nil {
		return NewResult(ExistingGatewayResourceCheck, OutcomeUnknown,
			fmt.Sprintf("decode existing Gateway %s: %v", key.String(), err))
	}
	if gateway.DeletionTimestamp != nil {
		return NewResult(ExistingGatewayResourceCheck, OutcomeFail,
			fmt.Sprintf("existing Gateway %s is terminating", key.String()))
	}

	listeners, result := selectedGatewayListeners(gateway.Spec.Listeners, config.ListenerName, key)
	if result != nil {
		return *result
	}

	var admitted, rejected, inconclusive []string
	for _, listener := range listeners {
		name := string(listener.Name)
		if reason := httpRouteKindRejection(listener); reason != "" {
			rejected = append(rejected, name+": "+reason)
			continue
		}
		admission, reason := listenerNamespaceAdmission(listener, gatewayNamespace, env.Namespace)
		switch admission {
		case namespaceAllowed:
			admitted = append(admitted, name)
		case namespaceUnknown:
			inconclusive = append(inconclusive, name+": "+reason)
		default:
			rejected = append(rejected, name+": "+reason)
		}
	}

	if len(admitted) > 0 {
		sort.Strings(admitted)
		return NewResult(ExistingGatewayResourceCheck, OutcomePass,
			fmt.Sprintf("existing Gateway %s listener(s) %s admit HTTPRoutes from namespace %s",
				key.String(), strings.Join(admitted, ", "), env.Namespace))
	}
	if len(inconclusive) > 0 {
		sort.Strings(inconclusive)
		return NewResult(ExistingGatewayResourceCheck, OutcomeUnknown,
			fmt.Sprintf("cannot verify namespace admission for existing Gateway %s: %s",
				key.String(), strings.Join(inconclusive, "; ")))
	}
	sort.Strings(rejected)
	return NewResult(ExistingGatewayResourceCheck, OutcomeFail,
		fmt.Sprintf("existing Gateway %s has no selected listener that admits W&B HTTPRoutes: %s",
			key.String(), strings.Join(rejected, "; ")))
}

func validatedExistingGatewayConfiguration(
	spec *apiv2.WeightsAndBiasesSpec,
	env Env,
) (*apiv2.GatewayAPIConfig, *Result) {
	if spec == nil || spec.Networking.GatewayAPI == nil {
		result := NewResult(ExistingGatewayResourceCheck, OutcomeFail,
			"spec.networking.gatewayAPI is required when mode is gateway")
		return nil, &result
	}
	if env.Namespace == "" {
		result := NewResult(ExistingGatewayResourceCheck, OutcomeFail,
			"existing Gateway mode is configured but the CR has no namespace")
		return nil, &result
	}
	config := spec.Networking.GatewayAPI
	if config.Gateway.Managed {
		result := NewResult(ExistingGatewayResourceCheck, OutcomeSkipped, "managed Gateway is selected")
		return nil, &result
	}
	ref := config.Gateway.GatewayRef
	if ref == nil {
		result := NewResult(ExistingGatewayResourceCheck, OutcomeFail,
			"the existing Gateway variant requires spec.networking.gatewayAPI.gateway.gatewayRef")
		return nil, &result
	}
	if strings.TrimSpace(ref.Name) == "" {
		result := NewResult(ExistingGatewayResourceCheck, OutcomeFail,
			"spec.networking.gatewayAPI.gateway.gatewayRef.name is required")
		return nil, &result
	}
	if strings.TrimSpace(ref.Name) != ref.Name || strings.TrimSpace(ref.Namespace) != ref.Namespace {
		result := NewResult(ExistingGatewayResourceCheck, OutcomeFail,
			"Gateway reference name and namespace must not contain leading or trailing whitespace")
		return nil, &result
	}
	if config.ListenerName != nil {
		if strings.TrimSpace(*config.ListenerName) == "" {
			result := NewResult(ExistingGatewayResourceCheck, OutcomeFail,
				"spec.networking.gatewayAPI.listenerName must not be empty")
			return nil, &result
		}
		if strings.TrimSpace(*config.ListenerName) != *config.ListenerName {
			result := NewResult(ExistingGatewayResourceCheck, OutcomeFail,
				"spec.networking.gatewayAPI.listenerName must not contain leading or trailing whitespace")
			return nil, &result
		}
	}
	return config, nil
}

func selectedGatewayListeners(
	listeners []gatewayv1.Listener,
	listenerName *string,
	key types.NamespacedName,
) ([]gatewayv1.Listener, *Result) {
	if listenerName == nil {
		if len(listeners) == 0 {
			result := NewResult(ExistingGatewayResourceCheck, OutcomeFail,
				fmt.Sprintf("existing Gateway %s has no listeners", key.String()))
			return nil, &result
		}
		return listeners, nil
	}
	for _, listener := range listeners {
		if string(listener.Name) == *listenerName {
			return []gatewayv1.Listener{listener}, nil
		}
	}
	result := NewResult(ExistingGatewayResourceCheck, OutcomeFail,
		fmt.Sprintf("existing Gateway %s has no listener named %q", key.String(), *listenerName))
	return nil, &result
}

func httpRouteKindRejection(listener gatewayv1.Listener) string {
	if listener.Protocol != gatewayv1.HTTPProtocolType && listener.Protocol != gatewayv1.HTTPSProtocolType {
		return fmt.Sprintf("protocol %q does not support HTTPRoute", listener.Protocol)
	}
	if listener.AllowedRoutes == nil || len(listener.AllowedRoutes.Kinds) == 0 {
		return ""
	}
	for _, kind := range listener.AllowedRoutes.Kinds {
		group := gatewayv1.GroupVersion.Group
		if kind.Group != nil && *kind.Group != "" {
			group = string(*kind.Group)
		}
		if group == gatewayv1.GroupVersion.Group && kind.Kind == gatewayv1.Kind("HTTPRoute") {
			return ""
		}
	}
	return "allowedRoutes.kinds does not include gateway.networking.k8s.io/HTTPRoute"
}

func listenerNamespaceAdmission(
	listener gatewayv1.Listener,
	gatewayNamespace string,
	routeNamespace string,
) (namespaceAdmission, string) {
	from := gatewayv1.NamespacesFromSame
	var selector *metav1.LabelSelector
	if listener.AllowedRoutes != nil && listener.AllowedRoutes.Namespaces != nil {
		namespaces := listener.AllowedRoutes.Namespaces
		if namespaces.From != nil {
			from = *namespaces.From
		}
		selector = namespaces.Selector
	}

	switch from {
	case gatewayv1.NamespacesFromAll:
		return namespaceAllowed, ""
	case gatewayv1.NamespacesFromSame:
		if gatewayNamespace == routeNamespace {
			return namespaceAllowed, ""
		}
		return namespaceDenied, fmt.Sprintf("allowedRoutes.namespaces permits only Same, but W&B routes are in namespace %s", routeNamespace)
	case gatewayv1.NamespacesFromSelector:
		if selector == nil {
			return namespaceDenied, "allowedRoutes.namespaces.from is Selector but selector is missing"
		}
		if !selectorUsesOnlyNamespaceName(selector) {
			return namespaceUnknown,
				"namespace selector uses labels other than kubernetes.io/metadata.name; validating it requires cluster-scoped Namespace access"
		}
		compiled, err := metav1.LabelSelectorAsSelector(selector)
		if err != nil {
			return namespaceDenied, "allowedRoutes namespace selector is invalid: " + err.Error()
		}
		if compiled.Matches(labels.Set{namespaceNameLabel: routeNamespace}) {
			return namespaceAllowed, ""
		}
		return namespaceDenied, fmt.Sprintf("allowedRoutes namespace selector does not select namespace %s", routeNamespace)
	default:
		return namespaceDenied, fmt.Sprintf("allowedRoutes.namespaces.from has unsupported value %q", from)
	}
}

func selectorUsesOnlyNamespaceName(selector *metav1.LabelSelector) bool {
	for key := range selector.MatchLabels {
		if key != namespaceNameLabel {
			return false
		}
	}
	for _, expression := range selector.MatchExpressions {
		if expression.Key != namespaceNameLabel {
			return false
		}
	}
	return true
}
