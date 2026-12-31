package preflight

import (
	"context"
	"reflect"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
	corev1 "k8s.io/api/core/v1"
)

func TestExternalRedisInClusterCheckTags(t *testing.T) {
	check := Checks[ExternalRedisInClusterCheck]
	if check.Type != TypeCluster || check.CRField != "spec.redis.*.externalRedis" ||
		!check.Requires(ReqResourceCreate) {
		t.Fatalf("unexpected tags: type=%q field=%q requirements=%v",
			check.Type, check.CRField, check.ResourceReqs)
	}
	if got, want := check.DependsOn, []string{NamespaceValidationCheck}; !reflect.DeepEqual(got, want) {
		t.Fatalf("DependsOn = %v, want %v", got, want)
	}
	if got, want := check.Covers, []string{ExternalRedisCheck}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Covers = %v, want %v", got, want)
	}
}

func TestRunExternalRedisInClusterCheckPasses(t *testing.T) {
	probeClient := newProbePodLifecycleTestClient(t, corev1.PodSucceeded, "")
	conn := &apiv2.RedisConnection{
		Host: apiv2.ValueOrSecret{Value: "redis.internal"},
		Port: apiv2.ValueOrSecret{Value: "6379"},
	}
	result := RunExternalRedisInClusterCheck(context.Background(), conn, Env{
		Client: probeClient, Resolve: literalResolver, Namespace: "wandb",
	})
	if result.Check != ExternalRedisInClusterCheck || result.Outcome != OutcomePass ||
		!strings.Contains(result.Message, "redis.internal:6379 reachable") {
		t.Fatalf("result = %#v, want successful Redis in-cluster connection", result)
	}
	assertProbePodCleanedUp(t, probeClient)
}

func TestRunExternalRedisInClusterCheckReportsFailedProbe(t *testing.T) {
	probeClient := newProbePodLifecycleTestClient(t, corev1.PodFailed, "nc: redis.internal: Connection refused")
	conn := &apiv2.RedisConnection{
		Host: apiv2.ValueOrSecret{Value: "redis.internal"},
		Port: apiv2.ValueOrSecret{Value: "6379"},
	}
	result := RunExternalRedisInClusterCheck(context.Background(), conn, Env{
		Client: probeClient, Resolve: literalResolver, Namespace: "wandb",
	})
	if result.Check != ExternalRedisInClusterCheck || result.Outcome != OutcomeFail ||
		!strings.Contains(result.Message, "Connection refused") {
		t.Fatalf("result = %#v, want failed Redis probe detail", result)
	}
	assertProbePodCleanedUp(t, probeClient)
}
