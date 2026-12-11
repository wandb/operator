package preflight

import (
	"context"
	"errors"
	"net"
	"reflect"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
	corev1 "k8s.io/api/core/v1"
)

func TestExternalClickHouseInClusterCheckTags(t *testing.T) {
	tests := []struct {
		name    string
		variant VariantName
		covered string
	}{
		{
			name:    ExternalClickHouseNonReplicatedInClusterCheck,
			variant: VariantClickHouseExternalNonReplicated,
			covered: ExternalClickHouseNonReplicatedCheck,
		},
		{
			name:    ExternalClickHouseReplicatedInClusterCheck,
			variant: VariantClickHouseExternalReplicated,
			covered: ExternalClickHouseReplicatedCheck,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			check := Checks[tt.name]
			if check.Type != TypeCluster || check.CRField != "spec.clickhouse.*.externalClickhouse" ||
				!check.Requires(ReqResourceCreate) {
				t.Fatalf("unexpected tags: type=%q field=%q requirements=%v",
					check.Type, check.CRField, check.ResourceReqs)
			}
			if check.Variant == nil || check.Variant.Group != VariantGroupClickHouseBackend ||
				check.Variant.Name != tt.variant {
				t.Fatalf("variant = %#v, want %s/%s", check.Variant, VariantGroupClickHouseBackend, tt.variant)
			}
			if got, want := check.DependsOn, []string{NamespaceValidationCheck}; !reflect.DeepEqual(got, want) {
				t.Fatalf("DependsOn = %v, want %v", got, want)
			}
			if got, want := check.Covers, []string{tt.covered}; !reflect.DeepEqual(got, want) {
				t.Fatalf("Covers = %v, want %v", got, want)
			}
		})
	}
}

func TestRunExternalClickHouseNonReplicatedInClusterCheckProbesHTTPAndNative(t *testing.T) {
	probeClient := newProbePodLifecycleTestClient(t, corev1.PodSucceeded, "")
	conn := &apiv2.ClickHouseConnection{
		Host:     apiv2.ValueOrSecret{Value: "clickhouse.internal"},
		HTTPPort: apiv2.ValueOrSecret{Value: "8123"},
		TCPPort:  apiv2.ValueOrSecret{Value: "9000"},
	}
	result := RunExternalClickHouseNonReplicatedInClusterCheck(context.Background(), conn, Env{
		Client: probeClient, Resolve: literalResolver, Namespace: "wandb",
	})
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "HTTP endpoint") ||
		!strings.Contains(result.Message, "native endpoint") {
		t.Fatalf("result = %#v, want both ClickHouse endpoints to pass", result)
	}
	if probeClient.podsCreated != 2 {
		t.Fatalf("created %d probe Pods, want HTTP and native probes", probeClient.podsCreated)
	}
	for _, pod := range probeClient.createdPods {
		if pod.Labels["preflight.wandb.com/check"] != ExternalClickHouseNonReplicatedInClusterCheck {
			t.Errorf("probe label = %q, want %q", pod.Labels["preflight.wandb.com/check"],
				ExternalClickHouseNonReplicatedInClusterCheck)
		}
	}
	assertProbePodCleanedUp(t, probeClient)
}

func TestExternalClickHouseInClusterVariantsResolveSelectionAndDoNotExposeURLCredentials(t *testing.T) {
	probeClient := newProbePodLifecycleTestClient(t, corev1.PodSucceeded, "")
	conn := &apiv2.ClickHouseConnection{
		URL:        apiv2.ValueOrSecret{Value: "https://wandb:super-secret@clickhouse.internal:8443/query"},
		Replicated: apiv2.ValueFromSecret("clickhouse", "replicated", false),
	}
	resolve := func(_ context.Context, value apiv2.ValueOrSecret) (string, error) {
		if ref := value.SecretKeyRef(); ref != nil && ref.Key == "replicated" {
			return "true", nil
		}
		return value.Value, nil
	}
	env := Env{Client: probeClient, Resolve: resolve, Namespace: "wandb"}

	nonReplicated := RunExternalClickHouseNonReplicatedInClusterCheck(context.Background(), conn, env)
	if nonReplicated.Outcome != OutcomeSkipped || probeClient.podsCreated != 0 {
		t.Fatalf("non-replicated result = %#v, Pods=%d; want unselected without a probe",
			nonReplicated, probeClient.podsCreated)
	}
	replicated := RunExternalClickHouseReplicatedInClusterCheck(context.Background(), conn, env)
	if replicated.Outcome != OutcomePass || probeClient.podsCreated != 1 {
		t.Fatalf("replicated result = %#v, Pods=%d; want one HTTP probe", replicated, probeClient.podsCreated)
	}
	pod := probeClient.createdPods[0]
	for _, envVar := range pod.Spec.Containers[0].Env {
		if strings.Contains(envVar.Value, "super-secret") || strings.Contains(envVar.Value, "wandb:") {
			t.Fatalf("URL credentials appeared in probe Pod env: %#v", envVar)
		}
	}
	if got := pod.Spec.Containers[0].Env[0].Value; got != "clickhouse.internal" {
		t.Errorf("probe host = %q, want URL-derived host", got)
	}
	if got := pod.Spec.Containers[0].Env[1].Value; got != "8443" {
		t.Errorf("probe port = %q, want URL-derived port", got)
	}
	assertProbePodCleanedUp(t, probeClient)
}

func TestRunExternalClickHouseInClusterCheckRejectsInvalidReplicationMode(t *testing.T) {
	probeClient := newProbePodLifecycleTestClient(t, corev1.PodSucceeded, "")
	conn := &apiv2.ClickHouseConnection{Replicated: apiv2.ValueOrSecret{Value: "sometimes"}}
	result := RunExternalClickHouseReplicatedInClusterCheck(context.Background(), conn, Env{
		Client: probeClient, Resolve: literalResolver, Namespace: "wandb",
	})
	if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "must be true or false") {
		t.Fatalf("result = %#v, want invalid replication failure", result)
	}
	if probeClient.podsCreated != 0 {
		t.Fatalf("created %d Pods for invalid replication mode", probeClient.podsCreated)
	}
}

func TestClickHouseConnectionFailureKind(t *testing.T) {
	dialError := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	if got := clickHouseConnectionFailureKind(dialError); got != FailureUnreachable {
		t.Errorf("dial failure kind = %q, want %q", got, FailureUnreachable)
	}
	if got := clickHouseConnectionFailureKind(clickHouseError(401, "")); got != FailureRejected {
		t.Errorf("HTTP response failure kind = %q, want %q", got, FailureRejected)
	}
	if got := clickHouseConnectionFailureKind(errors.New("TLS handshake failed")); got != FailureHandshake {
		t.Errorf("TLS failure kind = %q, want %q", got, FailureHandshake)
	}
}
