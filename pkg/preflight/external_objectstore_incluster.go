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

type objectStoreProbeEndpoint struct {
	name string
	url  string
}

func objectStoreInClusterVariantCheck(
	name, coveredCheck string,
	variantName VariantName,
	run func(context.Context, *apiv2.ObjectStoreConnection, Env) Result,
) Check {
	check := typedCheck(name, "spec.objectStore.*.externalObjectStore",
		TypeCluster, []ResourceReq{ReqResourceCreate}, run)
	check.Variant = &CheckVariant{Group: VariantGroupObjectStoreBackend, Name: variantName}
	return withNamespaceDependency(withCovers(check, coveredCheck))
}

func RunExternalObjectStoreS3InClusterCheck(
	ctx context.Context,
	conn *apiv2.ObjectStoreConnection,
	env Env,
) Result {
	return runExternalObjectStoreInClusterVariant(ctx, conn, env,
		ExternalObjectStoreS3InClusterCheck, apiv2.ObjectStoreProviderS3)
}

func RunExternalObjectStoreGCSInClusterCheck(
	ctx context.Context,
	conn *apiv2.ObjectStoreConnection,
	env Env,
) Result {
	return runExternalObjectStoreInClusterVariant(ctx, conn, env,
		ExternalObjectStoreGCSInClusterCheck, apiv2.ObjectStoreProviderGCS)
}

func RunExternalObjectStoreAzureInClusterCheck(
	ctx context.Context,
	conn *apiv2.ObjectStoreConnection,
	env Env,
) Result {
	return runExternalObjectStoreInClusterVariant(ctx, conn, env,
		ExternalObjectStoreAzureInClusterCheck, apiv2.ObjectStoreProviderAzure)
}

func runExternalObjectStoreInClusterVariant(
	ctx context.Context,
	conn *apiv2.ObjectStoreConnection,
	env Env,
	checkName string,
	expected apiv2.ObjectStoreProvider,
) Result {
	provider, err := env.Resolve(ctx, conn.Provider)
	if err != nil {
		return resolveFailure(checkName, err)
	}
	actual := normalizedObjectStoreProvider(provider)
	if !supportedObjectStoreProvider(actual) {
		if expected == apiv2.ObjectStoreProviderS3 {
			return NewResult(checkName, OutcomeFail,
				fmt.Sprintf("unsupported provider %q; expected s3, gcs, or azure", provider))
		}
		return objectStoreVariantSkipped(checkName, expected)
	}
	if actual != expected {
		return objectStoreVariantSkipped(checkName, expected)
	}
	if env.Client == nil {
		return NewResult(checkName, OutcomeSkipped, "creating probe pods is not enabled")
	}

	switch expected {
	case apiv2.ObjectStoreProviderS3:
		return runS3InClusterProbe(ctx, conn, env, checkName)
	case apiv2.ObjectStoreProviderGCS:
		return runGCSInClusterProbe(ctx, conn, env, checkName)
	case apiv2.ObjectStoreProviderAzure:
		return runAzureInClusterProbe(ctx, conn, env, checkName)
	default:
		return NewResult(checkName, OutcomeUnknown, "object-store variant is not configured")
	}
}

func runS3InClusterProbe(
	ctx context.Context,
	conn *apiv2.ObjectStoreConnection,
	env Env,
	checkName string,
) Result {
	values, err := resolveFields(ctx, env.Resolve, map[string]apiv2.ValueOrSecret{
		"endpoint":       conn.Endpoint,
		"port":           conn.Port,
		"bucket":         conn.Bucket,
		"region":         conn.Region,
		"tlsEnabled":     conn.TlsEnabled,
		"forcePathStyle": conn.ForcePathStyle,
	})
	if err != nil {
		return resolveFailure(checkName, err)
	}
	if strings.TrimSpace(values["bucket"]) == "" {
		return NewResult(checkName, OutcomeFail, "bucket is required")
	}

	region := strings.TrimSpace(values["region"])
	if region == "" {
		region = osconn.DefaultRegion
	}
	info := osconn.ConnInfo{Endpoint: strings.TrimSpace(values["endpoint"]), Port: strings.TrimSpace(values["port"])}
	if raw := strings.TrimSpace(values["tlsEnabled"]); raw != "" {
		if info.TlsEnabled, err = strconv.ParseBool(raw); err != nil {
			return NewResult(checkName, OutcomeFail,
				fmt.Sprintf("tlsEnabled %q must be true or false", raw))
		}
	}
	pathStyle := osconn.RequiresPathStyle(info.Endpoint)
	if raw := strings.TrimSpace(values["forcePathStyle"]); raw != "" {
		if pathStyle, err = strconv.ParseBool(raw); err != nil {
			return NewResult(checkName, OutcomeFail,
				fmt.Sprintf("forcePathStyle %q must be true or false", raw))
		}
	}
	pathStyle = effectiveS3PathStyle(info.Endpoint, strings.TrimSpace(values["bucket"]), pathStyle)
	target, err := s3BucketURL(info.EndpointURL(), strings.TrimSpace(values["bucket"]), region, pathStyle)
	if err != nil {
		return NewResult(checkName, OutcomeFail, err.Error())
	}
	return runObjectStoreEndpointProbes(ctx, checkName, env,
		[]objectStoreProbeEndpoint{{name: "S3 endpoint", url: target}})
}

func runGCSInClusterProbe(
	ctx context.Context,
	conn *apiv2.ObjectStoreConnection,
	env Env,
	checkName string,
) Result {
	endpoints := []objectStoreProbeEndpoint{{name: "GCS Storage API", url: gcsStorageURL}}
	// A configured private key uses the service-account JWT flow and must also reach Google's token endpoint.
	// Workload identity obtains credentials through the cluster environment instead.
	if !conn.SecretKey.IsZero() {
		endpoints = append([]objectStoreProbeEndpoint{{name: "GCS OAuth token endpoint", url: gcsTokenURL}}, endpoints...)
	}
	return runObjectStoreEndpointProbes(ctx, checkName, env, endpoints)
}

func runAzureInClusterProbe(
	ctx context.Context,
	conn *apiv2.ObjectStoreConnection,
	env Env,
	checkName string,
) Result {
	values, err := resolveFields(ctx, env.Resolve, map[string]apiv2.ValueOrSecret{
		"account": conn.AccessKey,
		"bucket":  conn.Bucket,
	})
	if err != nil {
		return resolveFailure(checkName, err)
	}
	account := strings.TrimSpace(values["account"])
	container, _ := osconn.SplitBucketPath(values["bucket"])
	if account == "" {
		return NewResult(checkName, OutcomeFail, "accessKey (storage account name) is required")
	}
	if container == "" {
		return NewResult(checkName, OutcomeFail, "bucket (container name) is required")
	}
	return runObjectStoreEndpointProbes(ctx, checkName, env, []objectStoreProbeEndpoint{{
		name: "Azure Blob endpoint",
		url:  azureBlobURL(account, container, ""),
	}})
}

func runObjectStoreEndpointProbes(
	ctx context.Context,
	checkName string,
	env Env,
	endpoints []objectStoreProbeEndpoint,
) Result {
	seen := map[string]bool{}
	addresses := make([]string, 0, len(endpoints))
	for _, endpoint := range endpoints {
		u, err := url.Parse(strings.TrimSpace(endpoint.url))
		if err != nil || u.Hostname() == "" {
			return NewResult(checkName, OutcomeFail,
				fmt.Sprintf("%s is not a valid absolute URL", endpoint.name))
		}
		port := u.Port()
		if port == "" {
			switch strings.ToLower(u.Scheme) {
			case "http":
				port = "80"
			case "https":
				port = "443"
			default:
				return NewResult(checkName, OutcomeFail,
					fmt.Sprintf("%s uses unsupported URL scheme %q", endpoint.name, u.Scheme))
			}
		}
		address := net.JoinHostPort(u.Hostname(), port)
		if seen[address] {
			continue
		}
		seen[address] = true
		result := runTCPProbe(ctx, checkName,
			apiv2.ValueOrSecret{Value: u.Hostname()}, apiv2.ValueOrSecret{Value: port}, env)
		if result.Outcome != OutcomePass {
			result.Message = endpoint.name + ": " + result.Message
			return result
		}
		addresses = append(addresses, endpoint.name+" "+address)
	}
	sort.Strings(addresses)
	return NewResult(checkName, OutcomePass,
		fmt.Sprintf("object-store network endpoints are reachable from namespace %q: %s",
			env.Namespace, strings.Join(addresses, ", ")))
}
