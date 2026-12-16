package reconciler

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/pkg/preflight"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const testPreflightField = "spec.mysql.default.externalMysql"

func countingCheck(outcome preflight.Outcome, runs *int) preflight.Check {
	return countingCheckResult(preflight.NewResult("testCheck", outcome, "result"), runs)
}

func countingCheckResult(result preflight.Result, runs *int) preflight.Check {
	return preflight.Check{
		Name:    "testCheck",
		CRField: "spec.mysql.*.externalMysql",
		NewSpec: func() any { return &apiv2.MysqlConnection{} },
		Run: func(context.Context, any, preflight.Env) preflight.Result {
			*runs++
			return result
		},
	}
}

func newPreflightFixture(t *testing.T, annotations map[string]string) (client.Client, *apiv2.WeightsAndBiases) {
	t.Helper()
	wandb := &apiv2.WeightsAndBiases{ObjectMeta: metav1.ObjectMeta{
		Name: "wandb", Namespace: "wandb", Generation: 1, Annotations: annotations,
	}}
	c := fake.NewClientBuilder().
		WithScheme(newCleanupFixtureScheme(t)).
		WithObjects(wandb).
		WithStatusSubresource(wandb).
		Build()
	return c, wandb
}

func TestRunPreflightOnce_CachesFailureUntilRetryInterval(t *testing.T) {
	ctx := context.Background()
	c, wandb := newPreflightFixture(t, nil)
	runs := 0
	check := countingCheck(preflight.OutcomeFail, &runs)

	passed, msg, err := runPreflightOnce(ctx, c, wandb, check, testPreflightField, &apiv2.MysqlConnection{}, "v1")
	require.NoError(t, err)
	require.False(t, passed)
	require.Equal(t, "result", msg)

	passed, msg, err = runPreflightOnce(ctx, c, wandb, check, testPreflightField, &apiv2.MysqlConnection{}, "v1")
	require.NoError(t, err)
	require.False(t, passed)
	require.Equal(t, "result", msg, "cached failure keeps its message for the condition")
	require.Equal(t, 1, runs, "a failure must not re-run on the next reconcile")

	key := "testCheck/" + testPreflightField
	prev := wandb.Status.PreflightStatus[key]
	prev.LastRunTime = metav1.NewTime(time.Now().Add(-preflightRetryInterval - time.Second))
	wandb.Status.PreflightStatus[key] = prev

	_, _, err = runPreflightOnce(ctx, c, wandb, check, testPreflightField, &apiv2.MysqlConnection{}, "v1")
	require.NoError(t, err)
	require.Equal(t, 2, runs, "a failure re-runs once the retry interval has elapsed")
}

func TestRunPreflightOnce_InputChangesRerun(t *testing.T) {
	ctx := context.Background()
	c, wandb := newPreflightFixture(t, nil)
	runs := 0
	check := countingCheck(preflight.OutcomeFail, &runs)

	_, _, err := runPreflightOnce(ctx, c, wandb, check, testPreflightField, &apiv2.MysqlConnection{}, "v1")
	require.NoError(t, err)

	_, _, err = runPreflightOnce(ctx, c, wandb, check, testPreflightField, &apiv2.MysqlConnection{}, "v2")
	require.NoError(t, err)
	require.Equal(t, 2, runs, "a rotated Secret re-runs the check")

	wandb.Generation++
	_, _, err = runPreflightOnce(ctx, c, wandb, check, testPreflightField, &apiv2.MysqlConnection{}, "v2")
	require.NoError(t, err)
	require.Equal(t, 3, runs, "a spec change re-runs the check")
}

func TestRunPreflightOnce_CachesPass(t *testing.T) {
	ctx := context.Background()
	c, wandb := newPreflightFixture(t, nil)
	runs := 0
	check := countingCheck(preflight.OutcomePass, &runs)

	for range 3 {
		passed, _, err := runPreflightOnce(ctx, c, wandb, check, testPreflightField, &apiv2.MysqlConnection{}, "v1")
		require.NoError(t, err)
		require.True(t, passed)
	}
	require.Equal(t, 1, runs)
}

func TestRunPreflightOnce_Skipped(t *testing.T) {
	c, wandb := newPreflightFixture(t, map[string]string{preflight.SkipPreflightsAnnotation: "other, testCheck"})
	runs := 0

	passed, _, err := runPreflightOnce(context.Background(), c, wandb, countingCheck(preflight.OutcomeFail, &runs), testPreflightField, &apiv2.MysqlConnection{}, "v1")
	require.NoError(t, err)
	require.True(t, passed)
	require.Zero(t, runs)
}

// A check that abstains (e.g. ambient credentials it can't verify) must not block reconcile.
func TestRunPreflightOnce_SkippedOutcomePasses(t *testing.T) {
	ctx := context.Background()
	c, wandb := newPreflightFixture(t, nil)
	runs := 0
	check := countingCheck(preflight.OutcomeSkipped, &runs)

	for range 3 {
		passed, _, err := runPreflightOnce(ctx, c, wandb, check, testPreflightField, &apiv2.MysqlConnection{}, "v1")
		require.NoError(t, err)
		require.True(t, passed)
	}
	require.Equal(t, 1, runs, "a skipped outcome is cached like a pass")
}

func TestRunPreflightOnce_DoesNotBlockUnqualifiedWorkloadService(t *testing.T) {
	ctx := context.Background()
	c, wandb := newPreflightFixture(t, nil)
	runs := 0
	check := countingCheckResult(preflight.NewResult("testCheck", preflight.OutcomeFail, "dial failed",
		preflight.WithFailureKind(preflight.FailureUnreachable)), &runs)

	passed, message, err := runPreflightOnce(ctx, c, wandb, check, testPreflightField,
		&apiv2.MysqlConnection{Host: apiv2.LiteralValue("mysql")}, "v1")
	require.NoError(t, err)
	require.True(t, passed)
	require.Contains(t, message, "operator namespace")
	require.Zero(t, runs, "the manager must not probe an endpoint in the workload DNS context")
	require.Equal(t, string(preflight.OutcomeSkipped),
		wandb.Status.PreflightStatus["testCheck/"+testPreflightField].Outcome)
}

func TestRunPreflightOnce_BlocksUnreachableQualifiedEndpoint(t *testing.T) {
	ctx := context.Background()
	c, wandb := newPreflightFixture(t, nil)
	runs := 0
	check := countingCheckResult(preflight.NewResult("testCheck", preflight.OutcomeFail, "dial failed",
		preflight.WithFailureKind(preflight.FailureUnreachable)), &runs)

	passed, message, err := runPreflightOnce(ctx, c, wandb, check, testPreflightField,
		&apiv2.MysqlConnection{Host: apiv2.LiteralValue("mysql.wandb.svc")}, "v1")
	require.NoError(t, err)
	require.False(t, passed)
	require.Equal(t, "dial failed", message)
}

func TestEndpointHostname(t *testing.T) {
	for raw, want := range map[string]string{
		"redis":                                "redis",
		"redis:6379":                           "redis",
		"clickhouse://clickhouse:9440/default": "clickhouse",
		"http://seaweedfs:8333":                "seaweedfs",
		"[2001:db8::1]:9000":                   "2001:db8::1",
	} {
		require.Equal(t, want, endpointHostname(raw), raw)
	}
}

func TestRunPreflightOnce_FreshFailureOverridesEarlierPass(t *testing.T) {
	ctx := context.Background()
	c, wandb := newPreflightFixture(t, nil)
	runs := 0

	passed, _, err := runPreflightOnce(ctx, c, wandb, countingCheck(preflight.OutcomePass, &runs), testPreflightField, &apiv2.MysqlConnection{}, "v1")
	require.NoError(t, err)
	require.True(t, passed)

	wandb.Generation++
	passed, msg, err := runPreflightOnce(ctx, c, wandb, countingCheck(preflight.OutcomeFail, &runs), testPreflightField, &apiv2.MysqlConnection{}, "v1")
	require.NoError(t, err)
	require.False(t, passed, "the new result decides, not the previous generation's pass")
	require.Equal(t, "result", msg)
}

func TestPreflightBlocked(t *testing.T) {
	failed := metav1.Condition{Type: common.ReconciledType, Status: metav1.ConditionFalse, Reason: common.PreflightFailedReason}
	apiErr := metav1.Condition{Type: common.ReconciledType, Status: metav1.ConditionFalse, Reason: common.ApiErrorReason}
	reconciled := metav1.Condition{Type: common.ReconciledType, Status: metav1.ConditionTrue, Reason: common.ResourceExistsReason}

	require.True(t, preflightBlocked([]metav1.Condition{reconciled, failed}))
	require.False(t, preflightBlocked([]metav1.Condition{reconciled}))
	require.False(t, preflightBlocked([]metav1.Condition{apiErr}), "only a failed preflight gate counts")
	require.False(t, preflightBlocked(nil))
}
