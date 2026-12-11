package preflight

import (
	"context"
	"fmt"
	"net"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
	corev1 "k8s.io/api/core/v1"
)

// RunExternalMysqlInClusterCheck dials the MySQL host from a pod in the CR's namespace.  externalMysqlCheck runs
// from wsm's machine, which can't prove the app's network path (cluster DNS, VPC-only hosts, egress policies).
func RunExternalMysqlInClusterCheck(ctx context.Context, conn *apiv2.MysqlConnection, env Env) Result {
	if env.Client == nil {
		return NewResult(ExternalMysqlInClusterCheck, OutcomeSkipped, "creating probe pods is not enabled")
	}
	// Only host and port: the pod spec is readable by anyone with pod get, so no credentials go in it.
	v, err := resolveFields(ctx, env.Resolve, map[string]apiv2.ValueOrSecret{"host": conn.Host, "port": conn.Port})
	if err != nil {
		return resolveFailure(ExternalMysqlInClusterCheck, err)
	}
	if v["host"] == "" || !validPort(v["port"]) {
		return NewResult(ExternalMysqlInClusterCheck, OutcomeFail, "host and a valid port are required")
	}

	// Values go through env vars, never into the shell string, so a crafted host can't inject commands.
	pod := newProbePod(env.Namespace, ExternalMysqlInClusterCheck, []string{"sh", "-c", `nc -z -w 5 "$HOST" "$PORT"`},
		[]corev1.EnvVar{probeEnvVar("HOST", conn.Host, v["host"]), probeEnvVar("PORT", conn.Port, v["port"])})
	phase, msg, err := runProbePod(ctx, env.Client, pod)
	target := net.JoinHostPort(v["host"], v["port"])
	switch {
	case err != nil:
		return NewResult(ExternalMysqlInClusterCheck, OutcomeUnknown,
			fmt.Sprintf("probe pod in namespace %q: %v", env.Namespace, err))
	case phase == corev1.PodSucceeded:
		return NewResult(ExternalMysqlInClusterCheck, OutcomePass,
			fmt.Sprintf("%s reachable from a pod in namespace %q", target, env.Namespace))
	default:
		detail := strings.TrimSpace(msg)
		if detail == "" {
			detail = "probe exited unsuccessfully"
		}
		return NewResult(ExternalMysqlInClusterCheck, OutcomeFail,
			fmt.Sprintf("%s not reachable from a pod in namespace %q: %s", target, env.Namespace, detail))
	}
}

// probeEnvVar keeps a Secret-backed value out of the pod spec, which anyone with pod get can read: the pod runs in
// the CR's namespace, so it references the same Secret key instead. A literal value is copied as-is.
func probeEnvVar(name string, v apiv2.ValueOrSecret, resolved string) corev1.EnvVar {
	if ref := v.SecretKeyRef(); v.Value == "" && ref != nil {
		return corev1.EnvVar{Name: name, ValueFrom: &corev1.EnvVarSource{SecretKeyRef: ref.DeepCopy()}}
	}
	return corev1.EnvVar{Name: name, Value: resolved}
}
