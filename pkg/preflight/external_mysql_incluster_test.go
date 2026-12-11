package preflight

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestExternalMysqlInClusterCheckTags(t *testing.T) {
	check := Checks[ExternalMysqlInClusterCheck]
	if check.Type != TypeCluster || check.CRField != "spec.mysql.*.externalMysql" ||
		!check.Requires(ReqResourceCreate) {
		t.Fatalf("unexpected tags: type=%q field=%q requirements=%v",
			check.Type, check.CRField, check.ResourceReqs)
	}
	if got, want := check.DependsOn, []string{NamespaceValidationCheck}; !reflect.DeepEqual(got, want) {
		t.Fatalf("DependsOn = %v, want %v", got, want)
	}
	if got, want := check.Covers, []string{ExternalMysqlCheck}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Covers = %v, want %v", got, want)
	}
}

func TestRunExternalMysqlInClusterCheckSkipsWithoutWriteClient(t *testing.T) {
	result := RunExternalMysqlInClusterCheck(context.Background(), &apiv2.MysqlConnection{}, Env{})
	if result.Outcome != OutcomeSkipped || !strings.Contains(result.Message, "not enabled") {
		t.Fatalf("result = %#v, want skipped because resource creation is disabled", result)
	}
}

func TestRunExternalMysqlInClusterCheckRejectsInvalidEndpointBeforeCreatingPod(t *testing.T) {
	probeClient := newExternalMysqlProbeTestClient(t, corev1.PodSucceeded, "")
	result := RunExternalMysqlInClusterCheck(context.Background(), &apiv2.MysqlConnection{
		Host: apiv2.ValueOrSecret{Value: "mysql.internal"},
		Port: apiv2.ValueOrSecret{Value: "not-a-port"},
	}, Env{Client: probeClient, Resolve: literalResolver, Namespace: "wandb"})
	if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "valid port") {
		t.Fatalf("result = %#v, want invalid-port failure", result)
	}
	if probeClient.podCreated {
		t.Fatal("probe Pod was created for an invalid endpoint")
	}
}

func TestRunExternalMysqlInClusterCheckPassesAndKeepsSecretOutOfPod(t *testing.T) {
	probeClient := newExternalMysqlProbeTestClient(t, corev1.PodSucceeded, "")
	secretRef := &corev1.SecretKeySelector{
		LocalObjectReference: corev1.LocalObjectReference{Name: "mysql-connection"},
		Key:                  "host",
	}
	conn := &apiv2.MysqlConnection{
		Host: apiv2.ValueOrSecret{ValueFrom: &apiv2.SecretValueSource{SecretKeyRef: secretRef}},
		Port: apiv2.ValueOrSecret{Value: "3306"},
	}
	resolve := func(_ context.Context, value apiv2.ValueOrSecret) (string, error) {
		if value.SecretKeyRef() != nil {
			return "mysql.internal", nil
		}
		return value.Value, nil
	}

	result := RunExternalMysqlInClusterCheck(context.Background(), conn, Env{
		Client: probeClient, Resolve: resolve, Namespace: "wandb",
	})
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "mysql.internal:3306 reachable") {
		t.Fatalf("result = %#v, want successful in-cluster connection", result)
	}
	if probeClient.createdPod == nil {
		t.Fatal("probe Pod was not captured")
	}
	host := probeClient.createdPod.Spec.Containers[0].Env[0]
	if host.Value != "" || host.ValueFrom == nil || host.ValueFrom.SecretKeyRef == nil ||
		host.ValueFrom.SecretKeyRef.Name != "mysql-connection" || host.ValueFrom.SecretKeyRef.Key != "host" {
		t.Fatalf("HOST env = %#v, want SecretKeyRef without resolved value", host)
	}
	port := probeClient.createdPod.Spec.Containers[0].Env[1]
	if port.Value != "3306" || port.ValueFrom != nil {
		t.Fatalf("PORT env = %#v, want literal 3306", port)
	}
	assertExternalMysqlProbeCleanedUp(t, probeClient)
}

func TestRunExternalMysqlInClusterCheckReportsFailedProbe(t *testing.T) {
	probeClient := newExternalMysqlProbeTestClient(t, corev1.PodFailed, "nc: mysql.internal: Connection refused")
	conn := &apiv2.MysqlConnection{
		Host: apiv2.ValueOrSecret{Value: "mysql.internal"},
		Port: apiv2.ValueOrSecret{Value: "3306"},
	}
	result := RunExternalMysqlInClusterCheck(context.Background(), conn, Env{
		Client: probeClient, Resolve: literalResolver, Namespace: "wandb",
	})
	if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "Connection refused") {
		t.Fatalf("result = %#v, want failed connection detail", result)
	}
	assertExternalMysqlProbeCleanedUp(t, probeClient)
}

type externalMysqlProbeTestClient struct {
	client.Client
	phase      corev1.PodPhase
	message    string
	podCreated bool
	podDeleted bool
	createdPod *corev1.Pod
}

func newExternalMysqlProbeTestClient(
	t *testing.T,
	phase corev1.PodPhase,
	message string,
) *externalMysqlProbeTestClient {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return &externalMysqlProbeTestClient{
		Client:  fake.NewClientBuilder().WithScheme(scheme).Build(),
		phase:   phase,
		message: message,
	}
}

func (c *externalMysqlProbeTestClient) Create(
	ctx context.Context,
	object client.Object,
	opts ...client.CreateOption,
) error {
	if object.GetName() == "" && object.GetGenerateName() != "" {
		object.SetName(fmt.Sprintf("%s1", object.GetGenerateName()))
	}
	if err := c.Client.Create(ctx, object, opts...); err != nil {
		return err
	}
	if pod, ok := object.(*corev1.Pod); ok {
		c.podCreated = true
		c.createdPod = pod.DeepCopy()
	}
	return nil
}

func (c *externalMysqlProbeTestClient) Get(
	ctx context.Context,
	key client.ObjectKey,
	object client.Object,
	opts ...client.GetOption,
) error {
	if err := c.Client.Get(ctx, key, object, opts...); err != nil {
		return err
	}
	if pod, ok := object.(*corev1.Pod); ok {
		pod.Status.Phase = c.phase
		if c.phase == corev1.PodFailed {
			pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
				Name: "probe",
				State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
					ExitCode: 1,
					Message:  c.message,
				}},
			}}
		}
	}
	return nil
}

func (c *externalMysqlProbeTestClient) Delete(
	ctx context.Context,
	object client.Object,
	opts ...client.DeleteOption,
) error {
	if _, ok := object.(*corev1.Pod); ok {
		c.podDeleted = true
	}
	return c.Client.Delete(ctx, object, opts...)
}

func assertExternalMysqlProbeCleanedUp(t *testing.T, probeClient *externalMysqlProbeTestClient) {
	t.Helper()
	if !probeClient.podCreated || !probeClient.podDeleted {
		t.Fatalf("probe lifecycle create=%t delete=%t, want both", probeClient.podCreated, probeClient.podDeleted)
	}
	pod := &corev1.Pod{}
	err := probeClient.Client.Get(context.Background(), client.ObjectKey{
		Namespace: "wandb",
		Name:      probeClient.createdPod.Name,
	}, pod)
	if !apierrors.IsNotFound(err) {
		t.Fatalf("probe Pod still exists after cleanup: %v", err)
	}
}

func TestProbeEnvVarCopiesSecretSelector(t *testing.T) {
	optional := true
	ref := &corev1.SecretKeySelector{
		LocalObjectReference: corev1.LocalObjectReference{Name: "connection"},
		Key:                  "host",
		Optional:             &optional,
	}
	got := probeEnvVar("HOST", apiv2.ValueOrSecret{
		ValueFrom: &apiv2.SecretValueSource{SecretKeyRef: ref},
	}, "resolved.internal")
	if got.ValueFrom == nil || got.ValueFrom.SecretKeyRef == ref ||
		!reflect.DeepEqual(got.ValueFrom.SecretKeyRef, ref) {
		t.Fatalf("probeEnvVar SecretKeyRef = %#v, want an equal deep copy", got.ValueFrom)
	}
	ref.Name = "mutated"
	if got.ValueFrom.SecretKeyRef.Name != "connection" {
		t.Fatal("probeEnvVar retained the caller's SecretKeyRef pointer")
	}
}
