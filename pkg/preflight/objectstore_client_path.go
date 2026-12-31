package preflight

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
	osconn "github.com/wandb/operator/internal/controller/infra/objectstore"
)

// RunObjectStoreClientPathCheck performs the CR-only portion of the client-path check. It intentionally does not
// make CORS, Range, DNS, or SDK requests: those belong to the later probe portion and may run from a different
// network vantage point.
func RunObjectStoreClientPathCheck(_ context.Context, spec *apiv2.WeightsAndBiasesSpec, _ Env) Result {
	names := make([]string, 0, len(spec.ObjectStore))
	for name, store := range spec.ObjectStore {
		if store.ManagedObjectStore != nil || store.ExternalObjectStore != nil {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return Result{Check: ObjectStoreClientPathCheck, Outcome: OutcomeSkipped, Message: "no object store is configured"}
	}
	sort.Strings(names)

	if spec.Wandb.BucketProxy {
		return Result{
			Check:   ObjectStoreClientPathCheck,
			Outcome: OutcomePass,
			Message: fmt.Sprintf("bucketProxy routes client traffic through W&B for %d object-store instance(s); direct endpoint CORS and client DNS are not required", len(names)),
		}
	}

	originScheme := httpScheme(spec.Wandb.Hostname)
	var warnings []string
	for _, name := range names {
		store := spec.ObjectStore[name]
		if store.ManagedObjectStore != nil {
			warnings = append(warnings, fmt.Sprintf("objectStore %q is managed and uses an in-cluster endpoint that external SDK and browser clients cannot resolve; enable spec.wandb.bucketProxy", name))
		}
		if store.ExternalObjectStore != nil {
			warnings = append(warnings, inspectExternalObjectStoreClientPath(name, store.ExternalObjectStore, originScheme)...)
		}
	}

	message := fmt.Sprintf("checked the local client-path configuration for %d object-store instance(s)", len(names))
	if len(warnings) > 0 {
		message += "; warning: " + strings.Join(warnings, "; ")
	}
	message += "; browser CORS, Range support, and client-side DNS reachability require an active network probe"
	return Result{Check: ObjectStoreClientPathCheck, Outcome: OutcomePass, Message: message}
}

func inspectExternalObjectStoreClientPath(name string, conn *apiv2.ObjectStoreConnection, originScheme string) []string {
	provider, providerKnown := literalObjectStoreValue(conn.Provider)
	if !providerKnown {
		return []string{fmt.Sprintf("objectStore %q provider comes from a Secret, so its client path cannot be evaluated locally", name)}
	}
	provider = strings.ToLower(strings.TrimSpace(provider))
	if provider == "" {
		provider = string(apiv2.ObjectStoreProviderS3)
	}
	switch apiv2.ObjectStoreProvider(provider) {
	case apiv2.ObjectStoreProviderGCS, apiv2.ObjectStoreProviderAzure:
		// GCS and Azure use their public HTTPS client endpoints. Provider-specific credentials and access are covered
		// by their connection checks; only the active probe can prove a particular client's DNS and CORS behavior.
		return nil
	case apiv2.ObjectStoreProviderS3:
		// Continue with the configurable S3-compatible endpoint below.
	default:
		return []string{fmt.Sprintf("objectStore %q provider %q is unsupported, so its client path cannot be evaluated", name, provider)}
	}

	endpoint, endpointKnown := literalObjectStoreValue(conn.Endpoint)
	if !endpointKnown {
		return []string{fmt.Sprintf("objectStore %q endpoint comes from a Secret, so its scheme and client reachability cannot be evaluated locally", name)}
	}
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return nil // Native AWS S3 uses its public HTTPS endpoint.
	}

	tlsRaw, tlsKnown := literalObjectStoreValue(conn.TlsEnabled)
	tlsEnabled := false
	if tlsKnown && strings.TrimSpace(tlsRaw) != "" {
		parsed, err := strconv.ParseBool(strings.TrimSpace(tlsRaw))
		if err != nil {
			return []string{fmt.Sprintf("objectStore %q tlsEnabled is not true or false, so its client scheme cannot be determined", name)}
		}
		tlsEnabled = parsed
	}

	scheme, rest := osconn.SplitScheme(endpoint)
	scheme = strings.ToLower(scheme)
	var warnings []string
	if scheme == "" {
		if !tlsKnown {
			return []string{fmt.Sprintf("objectStore %q endpoint and tlsEnabled come from different configuration sources, so its client scheme cannot be determined locally", name)}
		}
		scheme = osconn.SchemeForTLS(tlsEnabled)
		rest = endpoint
	} else {
		if scheme != "http" && scheme != "https" {
			return []string{fmt.Sprintf("objectStore %q endpoint scheme %q is not usable by browser or SDK clients", name, scheme)}
		}
		if tlsKnown && (scheme == "https") != tlsEnabled {
			warnings = append(warnings, fmt.Sprintf("objectStore %q endpoint scheme %s conflicts with tlsEnabled=%t", name, scheme, tlsEnabled))
		}
	}

	endpointURL, err := url.Parse(scheme + "://" + rest)
	if err != nil || endpointURL.Hostname() == "" {
		return append(warnings, fmt.Sprintf("objectStore %q endpoint is not a valid client URL", name))
	}
	if endpointURL.User != nil {
		warnings = append(warnings, fmt.Sprintf("objectStore %q endpoint embeds credentials; use accessKey/secretKey Secret references instead", name))
	}
	if isPrivateClientHost(endpointURL.Hostname()) {
		warnings = append(warnings, fmt.Sprintf("objectStore %q endpoint host %q appears cluster-local or private; external SDK and browser clients may require spec.wandb.bucketProxy", name, endpointURL.Hostname()))
	}
	if originScheme == "https" && scheme == "http" {
		warnings = append(warnings, fmt.Sprintf("objectStore %q uses HTTP while the W&B origin uses HTTPS; browsers will block the direct mixed-content path unless bucketProxy is enabled", name))
	}
	return warnings
}

func literalObjectStoreValue(value apiv2.ValueOrSecret) (string, bool) {
	if value.SecretKeyRef() != nil {
		return "", false
	}
	return value.Value, true
}

func httpScheme(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme == "http" || scheme == "https" {
		return scheme
	}
	return ""
}

func isPrivateClientHost(raw string) bool {
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".svc") ||
		strings.HasSuffix(host, ".svc.cluster.local") {
		return true
	}
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
		return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified()
	}
	// A single-label DNS name is normally a Kubernetes Service or another private search-domain name.
	return host != "" && !strings.Contains(host, ".")
}
