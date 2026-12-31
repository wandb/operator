package preflight

import (
	"context"
	"fmt"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

type probePodLifecycleTestClient struct {
	client.Client
	phase       corev1.PodPhase
	message     string
	podCreated  bool
	podDeleted  bool
	createdPod  *corev1.Pod
	podsCreated int
	podsDeleted int
	createdPods []*corev1.Pod
}

func newProbePodLifecycleTestClient(
	t *testing.T,
	phase corev1.PodPhase,
	message string,
) *probePodLifecycleTestClient {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return &probePodLifecycleTestClient{
		Client:  fake.NewClientBuilder().WithScheme(scheme).Build(),
		phase:   phase,
		message: message,
	}
}

func (c *probePodLifecycleTestClient) Create(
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
		c.podsCreated++
		c.createdPods = append(c.createdPods, pod.DeepCopy())
	}
	return nil
}

func (c *probePodLifecycleTestClient) Get(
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

func (c *probePodLifecycleTestClient) Delete(
	ctx context.Context,
	object client.Object,
	opts ...client.DeleteOption,
) error {
	if _, ok := object.(*corev1.Pod); ok {
		c.podDeleted = true
		c.podsDeleted++
	}
	return c.Client.Delete(ctx, object, opts...)
}

func assertProbePodCleanedUp(t *testing.T, probeClient *probePodLifecycleTestClient) {
	t.Helper()
	if !probeClient.podCreated || !probeClient.podDeleted || probeClient.podsCreated != probeClient.podsDeleted {
		t.Fatalf("probe lifecycle created=%d deleted=%d, want every Pod deleted",
			probeClient.podsCreated, probeClient.podsDeleted)
	}
	for _, created := range probeClient.createdPods {
		pod := &corev1.Pod{}
		err := probeClient.Client.Get(context.Background(), client.ObjectKey{
			Namespace: created.Namespace,
			Name:      created.Name,
		}, pod)
		if !apierrors.IsNotFound(err) {
			t.Fatalf("probe Pod %s/%s still exists after cleanup: %v", created.Namespace, created.Name, err)
		}
	}
}
