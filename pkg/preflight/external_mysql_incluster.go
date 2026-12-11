package preflight

import (
	"context"

	apiv2 "github.com/wandb/operator/api/v2"
)

// RunExternalMysqlInClusterCheck dials the MySQL host from a pod in the CR's namespace.  externalMysqlCheck runs
// from wsm's machine, which can't prove the app's network path (cluster DNS, VPC-only hosts, egress policies).
func RunExternalMysqlInClusterCheck(ctx context.Context, conn *apiv2.MysqlConnection, env Env) Result {
	return runTCPProbe(ctx, ExternalMysqlInClusterCheck, conn.Host, conn.Port, env)
}
