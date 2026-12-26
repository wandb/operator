package preflight

import (
	"context"
	"net"
	"net/url"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
)

func RunHostnameConfigurationCheck(_ context.Context, spec *apiv2.WeightsAndBiasesSpec, _ Env) Result {
	raw := spec.Wandb.Hostname
	hostname := strings.TrimSpace(raw)
	if hostname == "" {
		return hostnameConfigurationFailure("spec.wandb.hostname is required")
	}
	if hostname != raw {
		return hostnameConfigurationFailure("spec.wandb.hostname must not contain leading or trailing whitespace")
	}

	candidate := hostname
	if !strings.Contains(candidate, "://") {
		candidate = "https://" + candidate
	}
	parsed, err := url.Parse(candidate)
	if err != nil || parsed.Hostname() == "" {
		return hostnameConfigurationFailure("spec.wandb.hostname must be a valid hostname or URL")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return hostnameConfigurationFailure("spec.wandb.hostname URL scheme must be http or https")
	}

	host := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
	if host == "localhost" {
		return hostnameConfigurationFailure("spec.wandb.hostname must not use localhost")
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return hostnameConfigurationFailure("spec.wandb.hostname must not use a loopback address")
	}

	return Result{
		Check:   HostnameConfigurationCheck,
		Outcome: OutcomePass,
		Message: "hostname configuration is valid",
	}
}

func hostnameConfigurationFailure(message string) Result {
	return Result{Check: HostnameConfigurationCheck, Outcome: OutcomeFail, Message: message}
}
