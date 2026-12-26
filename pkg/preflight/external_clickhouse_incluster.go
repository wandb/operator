package preflight

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
)

func externalClickHouseInClusterVariantCheck(
	name, coveredCheck string,
	variantName VariantName,
	run func(context.Context, *apiv2.ClickHouseConnection, Env) Result,
) Check {
	check := typedCheck(name, "spec.clickhouse.*.externalClickhouse",
		TypeCluster, []ResourceReq{ReqResourceCreate}, run)
	check.Variant = &CheckVariant{Group: VariantGroupClickHouseBackend, Name: variantName}
	return withNamespaceDependency(withCovers(check, coveredCheck))
}

func RunExternalClickHouseNonReplicatedInClusterCheck(
	ctx context.Context,
	conn *apiv2.ClickHouseConnection,
	env Env,
) Result {
	return runExternalClickHouseInClusterCheck(ctx, conn, env,
		ExternalClickHouseNonReplicatedInClusterCheck, false)
}

func RunExternalClickHouseReplicatedInClusterCheck(
	ctx context.Context,
	conn *apiv2.ClickHouseConnection,
	env Env,
) Result {
	return runExternalClickHouseInClusterCheck(ctx, conn, env,
		ExternalClickHouseReplicatedInClusterCheck, true)
}

// runExternalClickHouseInClusterCheck proves the network path used by ClickHouse clients. The local ClickHouse
// checks remain responsible for authentication, TLS, database, replication topology, Keeper, and version checks.
func runExternalClickHouseInClusterCheck(
	ctx context.Context,
	conn *apiv2.ClickHouseConnection,
	env Env,
	checkName string,
	expectedReplicated bool,
) Result {
	replication, err := resolveFields(ctx, env.Resolve, map[string]apiv2.ValueOrSecret{
		"replicated": conn.Replicated,
	})
	if err != nil {
		return resolveFailure(checkName, err)
	}
	replicated := false
	if raw := strings.TrimSpace(replication["replicated"]); raw != "" {
		if replicated, err = strconv.ParseBool(raw); err != nil {
			return NewResult(checkName, OutcomeFail,
				fmt.Sprintf("replicated %q must be true or false", raw))
		}
	}
	if replicated != expectedReplicated {
		variant := VariantClickHouseExternalNonReplicated
		if expectedReplicated {
			variant = VariantClickHouseExternalReplicated
		}
		return NewResult(checkName, OutcomeSkipped,
			fmt.Sprintf("variant %q is not selected for group %q", variant, VariantGroupClickHouseBackend))
	}
	if env.Client == nil {
		return NewResult(checkName, OutcomeSkipped, "creating probe pods is not enabled")
	}

	values, err := resolveFields(ctx, env.Resolve, map[string]apiv2.ValueOrSecret{
		"url":        conn.URL,
		"host":       conn.Host,
		"httpPort":   conn.HTTPPort,
		"httpScheme": conn.HTTPScheme,
		"tcpPort":    conn.TCPPort,
	})
	if err != nil {
		return resolveFailure(checkName, err)
	}
	endpoint, err := clickHouseEndpoints(values)
	if err != nil {
		return NewResult(checkName, OutcomeFail, err.Error())
	}

	httpHost := endpoint.httpBase.Hostname()
	httpPort := endpoint.httpBase.Port()
	if httpPort == "" {
		if strings.EqualFold(endpoint.httpBase.Scheme, "https") {
			httpPort = "443"
		} else {
			httpPort = "80"
		}
	}
	httpResult := runTCPProbe(ctx, checkName,
		clickHouseProbeValue(conn.Host, values["host"], httpHost),
		clickHouseProbeValue(conn.HTTPPort, values["httpPort"], httpPort),
		env)
	if httpResult.Outcome != OutcomePass {
		httpResult.Message = "ClickHouse HTTP endpoint: " + httpResult.Message
		return httpResult
	}

	httpAddress := net.JoinHostPort(httpHost, httpPort)
	if !endpoint.probeNative {
		return NewResult(checkName, OutcomePass,
			fmt.Sprintf("ClickHouse HTTP endpoint %s is reachable from namespace %q", httpAddress, env.Namespace))
	}

	nativeResult := runTCPProbe(ctx, checkName,
		clickHouseProbeValue(conn.Host, values["host"], endpoint.nativeHost),
		clickHouseProbeValue(conn.TCPPort, values["tcpPort"], endpoint.nativePort),
		env)
	if nativeResult.Outcome != OutcomePass {
		nativeResult.Message = "ClickHouse native endpoint: " + nativeResult.Message
		return nativeResult
	}
	return NewResult(checkName, OutcomePass,
		fmt.Sprintf("ClickHouse HTTP endpoint %s and native endpoint %s are reachable from namespace %q",
			httpAddress, net.JoinHostPort(endpoint.nativeHost, endpoint.nativePort), env.Namespace))
}

// clickHouseProbeValue preserves a direct SecretKeyRef when it resolves to the effective endpoint. URL-derived
// endpoints become safe host/port literals; the raw URL, which may contain credentials, is never placed in a Pod.
func clickHouseProbeValue(original apiv2.ValueOrSecret, resolved, effective string) apiv2.ValueOrSecret {
	if !original.IsZero() && strings.Trim(strings.TrimSpace(resolved), "[]") == strings.Trim(effective, "[]") {
		return original
	}
	return apiv2.ValueOrSecret{Value: effective}
}
