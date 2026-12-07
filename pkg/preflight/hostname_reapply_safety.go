package preflight

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
)

// RunHostnameAndReapplySafetyCheck rejects invalid public hostnames and candidate
// CRs that would erase an existing deployment's active networking configuration.
func RunHostnameAndReapplySafetyCheck(
	ctx context.Context,
	spec *apiv2.WeightsAndBiasesSpec,
	env Env,
) Result {
	if problems := hostnameAndNetworkingProblems(spec); len(problems) > 0 {
		return NewResult(HostnameAndReapplySafetyCheck, OutcomeFail, strings.Join(problems, "; "))
	}
	if env.Reader == nil {
		return NewResult(HostnameAndReapplySafetyCheck, OutcomeSkipped, "cluster reads are not available")
	}
	if env.CRName == "" || env.Namespace == "" {
		return NewResult(HostnameAndReapplySafetyCheck, OutcomeFail,
			"metadata.name and metadata.namespace are required to compare the candidate CR with the live CR")
	}

	live := &unstructured.Unstructured{}
	live.SetGroupVersionKind(apiv2.GroupVersion.WithKind("WeightsAndBiases"))
	key := types.NamespacedName{Namespace: env.Namespace, Name: env.CRName}
	if err := env.Reader.Get(ctx, key, live); err != nil {
		if apierrors.IsNotFound(err) {
			return NewResult(HostnameAndReapplySafetyCheck, OutcomePass,
				fmt.Sprintf("candidate hostname and networking are valid; no live CR exists at %s", key.String()))
		}
		return NewResult(HostnameAndReapplySafetyCheck, OutcomeUnknown,
			fmt.Sprintf("read live WeightsAndBiases CR %s: %v", key.String(), err))
	}
	if live.GetDeletionTimestamp() != nil {
		return NewResult(HostnameAndReapplySafetyCheck, OutcomeFail,
			fmt.Sprintf("live WeightsAndBiases CR %s is terminating; wait for deletion to finish before applying the candidate", key.String()))
	}

	liveSpecMap, found, err := unstructured.NestedMap(live.Object, "spec")
	if err != nil {
		return NewResult(HostnameAndReapplySafetyCheck, OutcomeUnknown,
			fmt.Sprintf("read spec from live WeightsAndBiases CR %s: %v", key.String(), err))
	}
	if !found {
		return NewResult(HostnameAndReapplySafetyCheck, OutcomeUnknown,
			fmt.Sprintf("live WeightsAndBiases CR %s has no spec", key.String()))
	}
	var liveSpec apiv2.WeightsAndBiasesSpec
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(liveSpecMap, &liveSpec); err != nil {
		return NewResult(HostnameAndReapplySafetyCheck, OutcomeUnknown,
			fmt.Sprintf("decode live WeightsAndBiases CR %s: %v", key.String(), err))
	}

	cleared := clearedReapplyFields(spec, &liveSpec)
	if len(cleared) > 0 {
		return NewResult(HostnameAndReapplySafetyCheck, OutcomeFail, fmt.Sprintf(
			"applying the candidate CR would clear existing configuration: %s; preserve these fields or explicitly skip %s after reviewing the change",
			strings.Join(cleared, ", "), HostnameAndReapplySafetyCheck))
	}

	return NewResult(HostnameAndReapplySafetyCheck, OutcomePass,
		fmt.Sprintf("candidate CR does not clear the live hostname or networking configuration at %s", key.String()))
}

func hostnameAndNetworkingProblems(spec *apiv2.WeightsAndBiasesSpec) []string {
	if spec == nil {
		return []string{"spec is required"}
	}
	var problems []string
	if problem := productionHostnameProblem(spec.Wandb.Hostname); problem != "" {
		problems = append(problems, problem)
	}
	if problem := reapplyNetworkingProblem(spec.Networking); problem != "" {
		problems = append(problems, problem)
	}
	return problems
}

func productionHostnameProblem(raw string) string {
	hostname := strings.TrimSpace(raw)
	if hostname == "" {
		return "spec.wandb.hostname is required"
	}
	if hostname != raw {
		return "spec.wandb.hostname must not contain leading or trailing whitespace"
	}

	candidate := hostname
	if !strings.Contains(candidate, "://") {
		candidate = "https://" + candidate
	}
	parsed, err := url.Parse(candidate)
	if err != nil || parsed.Hostname() == "" {
		return "spec.wandb.hostname must be a valid hostname or URL"
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "spec.wandb.hostname URL scheme must be http or https"
	}

	host := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
	if host == "localhost" {
		return "spec.wandb.hostname must not use localhost"
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return "spec.wandb.hostname must not use a loopback address"
	}
	return ""
}

func reapplyNetworkingProblem(networking apiv2.NetworkingSpec) string {
	switch networking.Mode {
	case apiv2.NetworkingModeNone:
		return ""
	case apiv2.NetworkingModeIngress:
		if networking.GatewayAPI != nil {
			return "spec.networking.gatewayAPI must not be set when mode is ingress"
		}
		if networking.Ingress == nil {
			return "spec.networking.ingress is required when mode is ingress"
		}
		if networking.Ingress.IngressClassName == nil || strings.TrimSpace(*networking.Ingress.IngressClassName) == "" {
			return "spec.networking.ingress.ingressClassName is required when mode is ingress"
		}
	case apiv2.NetworkingModeGatewayAPI:
		if networking.Ingress != nil {
			return "spec.networking.ingress must not be set when mode is gateway"
		}
		if networking.GatewayAPI == nil {
			return "spec.networking.gatewayAPI is required when mode is gateway"
		}
		gateway := networking.GatewayAPI.Gateway
		if gateway.Managed {
			if gateway.GatewayClassName == nil || strings.TrimSpace(*gateway.GatewayClassName) == "" {
				return "spec.networking.gatewayAPI.gateway.gatewayClassName is required for a managed Gateway"
			}
			if gateway.GatewayRef != nil {
				return "spec.networking.gatewayAPI.gateway.gatewayRef must not be set for a managed Gateway"
			}
		} else {
			if gateway.GatewayRef == nil || strings.TrimSpace(gateway.GatewayRef.Name) == "" {
				return "spec.networking.gatewayAPI.gateway.gatewayRef.name is required for an existing Gateway"
			}
		}
	default:
		return fmt.Sprintf("spec.networking.mode %q must be none, ingress, or gateway", networking.Mode)
	}
	return ""
}

func clearedReapplyFields(candidate, live *apiv2.WeightsAndBiasesSpec) []string {
	var cleared []string
	if strings.TrimSpace(live.Wandb.Hostname) != "" && strings.TrimSpace(candidate.Wandb.Hostname) == "" {
		cleared = append(cleared, "spec.wandb.hostname")
	}

	liveMode := live.Networking.Mode
	candidateMode := candidate.Networking.Mode
	if liveMode != apiv2.NetworkingModeNone && candidateMode == apiv2.NetworkingModeNone {
		cleared = append(cleared, fmt.Sprintf("spec.networking.mode (live %q, candidate none)", liveMode))
	}
	if liveMode != apiv2.NetworkingModeNone && candidateMode != apiv2.NetworkingModeNone {
		if live.Networking.TLS != nil && candidate.Networking.TLS == nil {
			cleared = append(cleared, "spec.networking.tls")
		}
		if len(live.Networking.Annotations) > 0 && len(candidate.Networking.Annotations) == 0 {
			cleared = append(cleared, "spec.networking.annotations")
		}
	}
	if liveMode == candidateMode {
		switch liveMode {
		case apiv2.NetworkingModeIngress:
			if live.Networking.Ingress != nil && candidate.Networking.Ingress == nil {
				cleared = append(cleared, "spec.networking.ingress")
			}
		case apiv2.NetworkingModeGatewayAPI:
			if live.Networking.GatewayAPI != nil && candidate.Networking.GatewayAPI == nil {
				cleared = append(cleared, "spec.networking.gatewayAPI")
			}
		}
	}

	sort.Strings(cleared)
	return cleared
}
