package preflight

import (
	"context"
	"errors"
	"net"
	"net/http"
	"reflect"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
	corev1 "k8s.io/api/core/v1"
)

func TestExternalObjectStoreInClusterCheckTags(t *testing.T) {
	tests := []struct {
		name    string
		variant VariantName
		covered string
	}{
		{ExternalObjectStoreS3InClusterCheck, VariantObjectStoreExternalS3, ExternalObjectStoreS3Check},
		{ExternalObjectStoreGCSInClusterCheck, VariantObjectStoreExternalGCS, ExternalObjectStoreGCSCheck},
		{ExternalObjectStoreAzureInClusterCheck, VariantObjectStoreExternalAzure, ExternalObjectStoreAzureCheck},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			check := Checks[tt.name]
			if check.Type != TypeCluster || check.CRField != "spec.objectStore.*.externalObjectStore" ||
				!check.Requires(ReqResourceCreate) {
				t.Fatalf("unexpected tags: type=%q field=%q requirements=%v",
					check.Type, check.CRField, check.ResourceReqs)
			}
			if check.Variant == nil || check.Variant.Group != VariantGroupObjectStoreBackend ||
				check.Variant.Name != tt.variant {
				t.Fatalf("variant = %#v, want %s/%s", check.Variant, VariantGroupObjectStoreBackend, tt.variant)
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

func TestRunExternalObjectStoreS3InClusterCheckUsesEffectiveEndpoint(t *testing.T) {
	probeClient := newProbePodLifecycleTestClient(t, corev1.PodSucceeded, "")
	conn := &apiv2.ObjectStoreConnection{
		Provider:       apiv2.ValueOrSecret{Value: string(apiv2.ObjectStoreProviderS3)},
		Endpoint:       apiv2.ValueOrSecret{Value: "http://minio.internal"},
		Port:           apiv2.ValueOrSecret{Value: "9000"},
		Bucket:         apiv2.ValueOrSecret{Value: "wandb"},
		ForcePathStyle: apiv2.ValueOrSecret{Value: "true"},
		AccessKey:      apiv2.ValueOrSecret{Value: "must-not-be-used"},
		SecretKey:      apiv2.ValueOrSecret{Value: "super-secret"},
	}
	result := RunExternalObjectStoreS3InClusterCheck(context.Background(), conn, Env{
		Client: probeClient, Resolve: literalResolver, Namespace: "wandb",
	})
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "minio.internal:9000") {
		t.Fatalf("result = %#v, want successful S3-compatible endpoint probe", result)
	}
	if probeClient.podsCreated != 1 {
		t.Fatalf("created %d Pods, want one S3 endpoint probe", probeClient.podsCreated)
	}
	assertObjectStoreProbeHasOnlyEndpoint(t, probeClient.createdPods[0], "minio.internal", "9000")
	assertProbePodCleanedUp(t, probeClient)
}

func TestRunExternalObjectStoreS3InClusterCheckDefaultsToAWS(t *testing.T) {
	probeClient := newProbePodLifecycleTestClient(t, corev1.PodSucceeded, "")
	conn := &apiv2.ObjectStoreConnection{Bucket: apiv2.ValueOrSecret{Value: "wandb-artifacts"}}
	result := RunExternalObjectStoreS3InClusterCheck(context.Background(), conn, Env{
		Client: probeClient, Resolve: literalResolver, Namespace: "wandb",
	})
	if result.Outcome != OutcomePass {
		t.Fatalf("result = %#v, want default AWS S3 endpoint to pass", result)
	}
	assertObjectStoreProbeHasOnlyEndpoint(t, probeClient.createdPods[0],
		"wandb-artifacts.s3.us-east-1.amazonaws.com", "443")
	assertProbePodCleanedUp(t, probeClient)
}

func TestRunExternalObjectStoreS3InClusterCheckUsesPathStyleForDottedAWSBucket(t *testing.T) {
	probeClient := newProbePodLifecycleTestClient(t, corev1.PodSucceeded, "")
	conn := &apiv2.ObjectStoreConnection{
		Bucket:         apiv2.LiteralValue("wandb.artifacts"),
		ForcePathStyle: apiv2.LiteralValue("false"),
	}
	result := RunExternalObjectStoreS3InClusterCheck(context.Background(), conn, Env{
		Client: probeClient, Resolve: literalResolver, Namespace: "wandb",
	})
	if result.Outcome != OutcomePass {
		t.Fatalf("result = %#v, want dotted AWS S3 endpoint to pass", result)
	}
	assertObjectStoreProbeHasOnlyEndpoint(t, probeClient.createdPods[0],
		"s3.us-east-1.amazonaws.com", "443")
	assertProbePodCleanedUp(t, probeClient)
}

func TestRunExternalObjectStoreGCSInClusterCheckProbesRequiredGoogleEndpoints(t *testing.T) {
	tests := []struct {
		name      string
		secretKey apiv2.ValueOrSecret
		wantPods  int
	}{
		{name: "workload identity", wantPods: 1},
		{name: "service account key", secretKey: apiv2.ValueOrSecret{Value: "private-key"}, wantPods: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			probeClient := newProbePodLifecycleTestClient(t, corev1.PodSucceeded, "")
			conn := &apiv2.ObjectStoreConnection{
				Provider:  apiv2.ValueOrSecret{Value: string(apiv2.ObjectStoreProviderGCS)},
				SecretKey: tt.secretKey,
			}
			result := RunExternalObjectStoreGCSInClusterCheck(context.Background(), conn, Env{
				Client: probeClient, Resolve: literalResolver, Namespace: "wandb",
			})
			if result.Outcome != OutcomePass || probeClient.podsCreated != tt.wantPods {
				t.Fatalf("result = %#v, Pods=%d; want pass with %d endpoint probes",
					result, probeClient.podsCreated, tt.wantPods)
			}
			for _, pod := range probeClient.createdPods {
				for _, envVar := range pod.Spec.Containers[0].Env {
					if strings.Contains(envVar.Value, "private-key") {
						t.Fatalf("GCS private key appeared in probe Pod: %#v", envVar)
					}
				}
			}
			assertProbePodCleanedUp(t, probeClient)
		})
	}
}

func TestRunExternalObjectStoreAzureInClusterCheckDerivesAccountEndpoint(t *testing.T) {
	probeClient := newProbePodLifecycleTestClient(t, corev1.PodSucceeded, "")
	account := apiv2.ValueFromSecret("azure-storage", "account", false)
	conn := &apiv2.ObjectStoreConnection{
		Provider:  apiv2.ValueOrSecret{Value: string(apiv2.ObjectStoreProviderAzure)},
		AccessKey: account,
		SecretKey: apiv2.ValueOrSecret{Value: "super-secret-account-key"},
		Bucket:    apiv2.ValueOrSecret{Value: "wandb/prefix"},
	}
	resolve := func(_ context.Context, value apiv2.ValueOrSecret) (string, error) {
		if ref := value.SecretKeyRef(); ref != nil && ref.Key == "account" {
			return "wandbacct", nil
		}
		return value.Value, nil
	}
	result := RunExternalObjectStoreAzureInClusterCheck(context.Background(), conn, Env{
		Client: probeClient, Resolve: resolve, Namespace: "wandb",
	})
	if result.Outcome != OutcomePass {
		t.Fatalf("result = %#v, want successful Azure endpoint probe", result)
	}
	assertObjectStoreProbeHasOnlyEndpoint(t, probeClient.createdPods[0],
		"wandbacct.blob.core.windows.net", "443")
	assertProbePodCleanedUp(t, probeClient)
}

func TestExternalObjectStoreInClusterChecksSelectOneProvider(t *testing.T) {
	probeClient := newProbePodLifecycleTestClient(t, corev1.PodSucceeded, "")
	conn := &apiv2.ObjectStoreConnection{
		Provider: apiv2.ValueOrSecret{Value: string(apiv2.ObjectStoreProviderGCS)},
	}
	env := Env{Client: probeClient, Resolve: literalResolver, Namespace: "wandb"}
	if result := RunExternalObjectStoreS3InClusterCheck(context.Background(), conn, env); result.Outcome != OutcomeSkipped {
		t.Fatalf("S3 result = %#v, want unselected variant", result)
	}
	if result := RunExternalObjectStoreAzureInClusterCheck(context.Background(), conn, env); result.Outcome != OutcomeSkipped {
		t.Fatalf("Azure result = %#v, want unselected variant", result)
	}
	if probeClient.podsCreated != 0 {
		t.Fatalf("unselected variants created %d Pods", probeClient.podsCreated)
	}
}

func TestExternalObjectStoreS3CheckClassifiesUnreachableFailure(t *testing.T) {
	originalClient := preflightHTTPClient
	preflightHTTPClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	})}
	t.Cleanup(func() { preflightHTTPClient = originalClient })

	conn := &apiv2.ObjectStoreConnection{
		Provider:  apiv2.ValueOrSecret{Value: string(apiv2.ObjectStoreProviderS3)},
		Endpoint:  apiv2.ValueOrSecret{Value: "https://s3.internal"},
		Bucket:    apiv2.ValueOrSecret{Value: "wandb"},
		AccessKey: apiv2.ValueOrSecret{Value: "access"},
		SecretKey: apiv2.ValueOrSecret{Value: "secret"},
	}
	result := RunExternalObjectStoreS3Check(context.Background(), conn, Env{Resolve: literalResolver})
	if result.Outcome != OutcomeFail || result.Failure != FailureUnreachable {
		t.Fatalf("result = %#v, want unreachable failure for Covers handling", result)
	}
}

func assertObjectStoreProbeHasOnlyEndpoint(t *testing.T, pod *corev1.Pod, host, port string) {
	t.Helper()
	env := pod.Spec.Containers[0].Env
	if len(env) != 2 || env[0].Name != "HOST" || env[0].Value != host ||
		env[1].Name != "PORT" || env[1].Value != port {
		t.Fatalf("probe env = %#v, want only HOST=%s and PORT=%s", env, host, port)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}
