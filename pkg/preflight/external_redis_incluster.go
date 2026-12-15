package preflight

import (
	"context"

	apiv2 "github.com/wandb/operator/api/v2"
)

// RunExternalRedisInClusterCheck dials the Redis host from a Pod in the CR's namespace. The local
// externalRedisCheck remains responsible for authentication, TLS negotiation, and minimum-version validation.
func RunExternalRedisInClusterCheck(ctx context.Context, conn *apiv2.RedisConnection, env Env) Result {
	return runTCPProbe(ctx, ExternalRedisInClusterCheck, conn.Host, conn.Port, env)
}
