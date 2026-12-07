package preflight

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strings"

	apiv1 "github.com/wandb/operator/api/v1"
	apiv2 "github.com/wandb/operator/api/v2"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	ingressClassAnnotation         = "kubernetes.io/ingress.class"
	helmReleaseNameAnnotation      = "meta.helm.sh/release-name"
	helmReleaseNamespaceAnnotation = "meta.helm.sh/release-namespace"
)

// RunManagedIngressResourceCheck verifies that the operator's desired Ingress name is safe to create or reconcile.
func RunManagedIngressResourceCheck(ctx context.Context, spec *apiv2.WeightsAndBiasesSpec, env Env) Result {
	if env.Reader == nil {
		return NewResult(ManagedIngressResourceCheck, OutcomeSkipped, "cluster reads are not available")
	}
	config, result := validatedIngressConfiguration(ManagedIngressResourceCheck, spec, env)
	if result != nil {
		return *result
	}

	name := config.Name
	if name == "" {
		name = env.CRName
	}
	if name == "" {
		return NewResult(ManagedIngressResourceCheck, OutcomeFail,
			"cannot determine the default managed Ingress name because the CR has no metadata.name")
	}

	key := types.NamespacedName{Namespace: env.Namespace, Name: name}
	ingress := &networkingv1.Ingress{}
	if err := env.Reader.Get(ctx, key, ingress); err != nil {
		if apierrors.IsNotFound(err) {
			return NewResult(ManagedIngressResourceCheck, OutcomePass,
				fmt.Sprintf("managed Ingress name %s is available", key.String()))
		}
		return NewResult(ManagedIngressResourceCheck, OutcomeUnknown,
			fmt.Sprintf("read managed Ingress target %s: %v", key.String(), err))
	}
	if ingress.DeletionTimestamp != nil {
		return NewResult(ManagedIngressResourceCheck, OutcomeFail,
			fmt.Sprintf("managed Ingress target %s is terminating", key.String()))
	}
	if ingressOwnedByCR(ingress, env) {
		return NewResult(ManagedIngressResourceCheck, OutcomePass,
			fmt.Sprintf("managed Ingress %s is already owned by this CR", key.String()))
	}
	if legacyIngressAdoptable(ingress, env) {
		return NewResult(ManagedIngressResourceCheck, OutcomePass,
			fmt.Sprintf("managed Ingress %s is an adoptable v1 Helm resource", key.String()))
	}
	return NewResult(ManagedIngressResourceCheck, OutcomeFail,
		fmt.Sprintf("Ingress %s already exists and is not owned by this CR", key.String()))
}

// RunExistingIngressResourceCheck verifies external Ingress resources without requiring the operator to own them.
func RunExistingIngressResourceCheck(ctx context.Context, spec *apiv2.WeightsAndBiasesSpec, env Env) Result {
	if env.Reader == nil {
		return NewResult(ExistingIngressResourceCheck, OutcomeSkipped, "cluster reads are not available")
	}
	config, result := validatedIngressConfiguration(ExistingIngressResourceCheck, spec, env)
	if result != nil {
		return *result
	}

	hostnames, err := expectedIngressHostnames(spec)
	if err != nil {
		return NewResult(ExistingIngressResourceCheck, OutcomeFail, err.Error())
	}
	className := *config.IngressClassName

	if config.Name != "" {
		key := types.NamespacedName{Namespace: env.Namespace, Name: config.Name}
		ingress := &networkingv1.Ingress{}
		if err := env.Reader.Get(ctx, key, ingress); err != nil {
			if apierrors.IsNotFound(err) {
				return NewResult(ExistingIngressResourceCheck, OutcomeFail,
					fmt.Sprintf("spec.networking.ingress.name references missing Ingress %s", key.String()))
			}
			return NewResult(ExistingIngressResourceCheck, OutcomeUnknown,
				fmt.Sprintf("read existing Ingress %s: %v", key.String(), err))
		}
		if problems := validateExistingIngress(ingress, className, hostnames); len(problems) > 0 {
			return NewResult(ExistingIngressResourceCheck, OutcomeFail,
				fmt.Sprintf("existing Ingress %s is incompatible: %s", key.String(), strings.Join(problems, "; ")))
		}
		return NewResult(ExistingIngressResourceCheck, OutcomePass,
			fmt.Sprintf("existing Ingress %s uses class %q and routes all configured hostnames", key.String(), className))
	}

	list := &networkingv1.IngressList{}
	if err := env.Reader.List(ctx, list, client.InNamespace(env.Namespace)); err != nil {
		return NewResult(ExistingIngressResourceCheck, OutcomeUnknown,
			fmt.Sprintf("list existing Ingress resources in namespace %s: %v", env.Namespace, err))
	}

	covered := make(map[string]bool, len(hostnames))
	matchedNames := make([]string, 0)
	for i := range list.Items {
		ingress := &list.Items[i]
		if ingress.DeletionTimestamp != nil || effectiveIngressClass(ingress) != className {
			continue
		}
		matched := false
		for _, hostname := range hostnames {
			if ingressRoutesHostname(ingress, hostname) {
				covered[hostname] = true
				matched = true
			}
		}
		if matched {
			matchedNames = append(matchedNames, ingress.Name)
		}
	}

	var missing []string
	for _, hostname := range hostnames {
		if !covered[hostname] {
			missing = append(missing, hostname)
		}
	}
	if len(missing) > 0 {
		return NewResult(ExistingIngressResourceCheck, OutcomeFail,
			fmt.Sprintf("no existing Ingress using class %q in namespace %s routes configured hostname(s): %s",
				className, env.Namespace, strings.Join(missing, ", ")))
	}
	sort.Strings(matchedNames)
	return NewResult(ExistingIngressResourceCheck, OutcomePass,
		fmt.Sprintf("existing Ingress resource(s) %s use class %q and route all configured hostnames",
			strings.Join(matchedNames, ", "), className))
}

func validatedIngressConfiguration(
	check string,
	spec *apiv2.WeightsAndBiasesSpec,
	env Env,
) (*apiv2.IngressConfig, *Result) {
	if spec == nil || spec.Networking.Ingress == nil {
		result := NewResult(check, OutcomeFail, "spec.networking.ingress is required when mode is ingress")
		return nil, &result
	}
	if env.Namespace == "" {
		result := NewResult(check, OutcomeFail, "ingress mode is configured but the CR has no namespace")
		return nil, &result
	}
	config := spec.Networking.Ingress
	if config.IngressClassName == nil || strings.TrimSpace(*config.IngressClassName) == "" {
		result := NewResult(check, OutcomeFail, "spec.networking.ingress.ingressClassName is required")
		return nil, &result
	}
	if strings.TrimSpace(*config.IngressClassName) != *config.IngressClassName {
		result := NewResult(check, OutcomeFail,
			"spec.networking.ingress.ingressClassName must not contain leading or trailing whitespace")
		return nil, &result
	}
	if strings.TrimSpace(config.Name) != config.Name {
		result := NewResult(check, OutcomeFail,
			"spec.networking.ingress.name must not contain leading or trailing whitespace")
		return nil, &result
	}
	return config, nil
}

func ingressOwnedByCR(ingress *networkingv1.Ingress, env Env) bool {
	for _, owner := range ingress.OwnerReferences {
		if (owner.APIVersion == apiv1.GroupVersion.String() || owner.APIVersion == apiv2.GroupVersion.String()) &&
			owner.Kind == "WeightsAndBiases" &&
			owner.Name == env.CRName &&
			(owner.UID == "" || env.CRUID == "" || owner.UID == env.CRUID) {
			return true
		}
	}
	return false
}

func legacyIngressAdoptable(ingress *networkingv1.Ingress, env Env) bool {
	if len(ingress.OwnerReferences) != 0 ||
		!env.ConvertedFromV1 {
		return false
	}
	return ingress.Annotations[helmReleaseNameAnnotation] == env.CRName &&
		ingress.Annotations[helmReleaseNamespaceAnnotation] == env.Namespace
}

func validateExistingIngress(ingress *networkingv1.Ingress, className string, hostnames []string) []string {
	var problems []string
	if ingress.DeletionTimestamp != nil {
		problems = append(problems, "resource is terminating")
	}
	if actual := effectiveIngressClass(ingress); actual != className {
		problems = append(problems, fmt.Sprintf("class is %q, want %q", actual, className))
	}
	for _, hostname := range hostnames {
		if !ingressRoutesHostname(ingress, hostname) {
			problems = append(problems, fmt.Sprintf("does not route hostname %q", hostname))
		}
	}
	return problems
}

func effectiveIngressClass(ingress *networkingv1.Ingress) string {
	if ingress.Spec.IngressClassName != nil && *ingress.Spec.IngressClassName != "" {
		return *ingress.Spec.IngressClassName
	}
	return ingress.Annotations[ingressClassAnnotation]
}

func expectedIngressHostnames(spec *apiv2.WeightsAndBiasesSpec) ([]string, error) {
	primary, err := ingressHostname(spec.Wandb.Hostname)
	if err != nil {
		return nil, fmt.Errorf("spec.wandb.hostname: %w", err)
	}
	hostnames := []string{primary}
	seen := map[string]bool{primary: true}
	for i, raw := range spec.Wandb.AdditionalHostnames {
		hostname := normalizeIngressHostname(raw)
		if hostname == "" {
			return nil, fmt.Errorf("spec.wandb.additionalHostnames[%d] is empty", i)
		}
		if !seen[hostname] {
			seen[hostname] = true
			hostnames = append(hostnames, hostname)
		}
	}
	return hostnames, nil
}

func ingressHostname(raw string) (string, error) {
	candidate := raw
	if !strings.Contains(candidate, "://") {
		candidate = "https://" + candidate
	}
	parsed, err := url.Parse(candidate)
	if err != nil || parsed.Hostname() == "" {
		return "", fmt.Errorf("must be a valid hostname or URL")
	}
	return normalizeIngressHostname(parsed.Hostname()), nil
}

func normalizeIngressHostname(hostname string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(hostname)), ".")
}

func ingressRoutesHostname(ingress *networkingv1.Ingress, hostname string) bool {
	if ingress.Spec.DefaultBackend != nil {
		return true
	}
	for _, rule := range ingress.Spec.Rules {
		if rule.HTTP == nil || len(rule.HTTP.Paths) == 0 {
			continue
		}
		if rule.Host == "" || ingressHostMatches(rule.Host, hostname) {
			return true
		}
	}
	return false
}

func ingressHostMatches(pattern, hostname string) bool {
	pattern = normalizeIngressHostname(pattern)
	hostname = normalizeIngressHostname(hostname)
	if pattern == hostname {
		return true
	}
	if !strings.HasPrefix(pattern, "*.") {
		return false
	}
	suffix := strings.TrimPrefix(pattern, "*.")
	return strings.HasSuffix(hostname, "."+suffix) &&
		!strings.Contains(strings.TrimSuffix(hostname, "."+suffix), ".")
}
