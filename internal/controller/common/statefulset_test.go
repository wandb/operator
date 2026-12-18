package common

import (
	"context"
	"reflect"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

func settledStatefulSet(name string, replicas int32) *appsv1.StatefulSet {
	return &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "wandb", Generation: 2},
		Spec:       appsv1.StatefulSetSpec{Replicas: ptr.To(replicas)},
		Status: appsv1.StatefulSetStatus{
			ObservedGeneration: 2,
			Replicas:           replicas,
			ReadyReplicas:      replicas,
			UpdatedReplicas:    replicas,
			CurrentRevision:    "rev-2",
			UpdateRevision:     "rev-2",
		},
	}
}

func TestStatefulSetRolledOut(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		mutate func(*appsv1.StatefulSet)
		want   bool
	}{
		{"settled", func(*appsv1.StatefulSet) {}, true},
		{"nil replicas defaults to one", func(s *appsv1.StatefulSet) {
			s.Spec.Replicas = nil
			s.Status.ReadyReplicas, s.Status.UpdatedReplicas = 1, 1
		}, true},
		{"generation not observed", func(s *appsv1.StatefulSet) { s.Generation = 3 }, false},
		{"revision rolling", func(s *appsv1.StatefulSet) { s.Status.UpdateRevision = "rev-3" }, false},
		{"replica not yet updated", func(s *appsv1.StatefulSet) { s.Status.UpdatedReplicas = 2 }, false},
		{"replica not ready", func(s *appsv1.StatefulSet) { s.Status.ReadyReplicas = 2 }, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sts := settledStatefulSet("redis-replica", 3)
			tc.mutate(sts)
			got, reason := StatefulSetRolledOut(sts)
			if got != tc.want {
				t.Fatalf("rolled out = %v (%q), want %v", got, reason, tc.want)
			}
			if !got && reason == "" {
				t.Fatal("expected a reason when not rolled out")
			}
		})
	}

	if ok, _ := StatefulSetRolledOut(nil); ok {
		t.Fatal("nil StatefulSet must not count as rolled out")
	}
}

func TestStatefulSetRolloutBlockerSkipsMissingAndReportsFirstBlocker(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	if err := appsv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	rolling := settledStatefulSet("redis-sentinel", 3)
	rolling.Status.UpdateRevision = "rev-3"
	cl := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(settledStatefulSet("redis-replica", 3), rolling).Build()

	blocker, err := StatefulSetRolloutBlocker(context.Background(), cl, "wandb", "redis-replica", "not-created-yet")
	if err != nil || blocker != "" {
		t.Fatalf("settled + missing: blocker=%q err=%v", blocker, err)
	}

	blocker, err = StatefulSetRolloutBlocker(context.Background(), cl, "wandb", "redis-replica", "redis-sentinel")
	if err != nil {
		t.Fatalf("rolling: err=%v", err)
	}
	if !strings.HasPrefix(blocker, "redis-sentinel: ") {
		t.Fatalf("blocker should name the rolling StatefulSet, got %q", blocker)
	}
}

func TestStatefulSetNamesForPods(t *testing.T) {
	t.Parallel()

	got := StatefulSetNamesForPods([]string{
		"chi-wandb-clickhouse-default-0-0-0",
		"chi-wandb-clickhouse-default-0-1-0",
		"chi-wandb-clickhouse-default-0-0-0",
		"no-ordinal",
		"trailing-",
	})
	want := []string{"chi-wandb-clickhouse-default-0-0", "chi-wandb-clickhouse-default-0-1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestCrudResourceTreatsMetadataOnlyUpdateAsNormalized(t *testing.T) {
	t.Parallel()

	actual := testConfigMap("value")
	actual.Generation = 4
	c := newUpdateCountingClient(t, actual)
	desired := testConfigMap("value")
	desired.Annotations = map[string]string{"wandb.apps.wandb.com/nudge": "1"}

	action, err := CrudResource(context.Background(), c, desired, actual.DeepCopy())
	if err != nil {
		t.Fatalf("reconcile resource: %v", err)
	}
	if action != NormalizedUpdateAction {
		t.Fatalf("action = %q, want %q", action, NormalizedUpdateAction)
	}
	if c.updates != 1 {
		t.Fatalf("updates = %d, want 1", c.updates)
	}
	if cond := CrudActionCondition("X", UpdateAction); cond.Status != metav1.ConditionFalse || cond.Reason != PendingUpdateReason {
		t.Fatalf("content update should report PendingUpdate, got %+v", cond)
	}
}

// generationClient stands in for the apiserver's generation handling, which the
// fake client lacks: a defaulted CR that we re-render identically keeps its
// generation, a real spec change bumps it.
func generationClient(t *testing.T, bump bool, objects ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("add core API to scheme: %v", err)
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).WithInterceptorFuncs(interceptor.Funcs{
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if bump {
				obj.SetGeneration(obj.GetGeneration() + 1)
			}
			return c.Update(ctx, obj, opts...)
		},
	}).Build()
}

func TestCrudResourceTreatsNoGenerationBumpAsNormalized(t *testing.T) {
	t.Parallel()

	actual := testConfigMap("stored")
	actual.Generation = 4
	desired := testConfigMap("rendered")

	action, err := CrudResource(context.Background(), generationClient(t, false, actual), desired, actual.DeepCopy())
	if err != nil {
		t.Fatalf("reconcile resource: %v", err)
	}
	if action != NormalizedUpdateAction {
		t.Fatalf("action = %q, want %q", action, NormalizedUpdateAction)
	}
	if cond := CrudActionCondition("X", action); cond.Status != metav1.ConditionTrue || cond.Reason != ResourceExistsReason {
		t.Fatalf("normalized update should report ResourceExists, got %+v", cond)
	}

	desired = testConfigMap("rendered")
	action, err = CrudResource(context.Background(), generationClient(t, true, actual), desired, actual.DeepCopy())
	if err != nil {
		t.Fatalf("reconcile resource: %v", err)
	}
	if action != UpdateAction {
		t.Fatalf("generation bump should stay a content update, got %q", action)
	}

	// Kinds without generation tracking (and the plain fake client) report 0 and
	// must keep the conservative content-update reading.
	ungenerated := testConfigMap("stored")
	desired = testConfigMap("rendered")
	action, err = CrudResource(context.Background(), generationClient(t, false, ungenerated), desired, ungenerated.DeepCopy())
	if err != nil {
		t.Fatalf("reconcile resource: %v", err)
	}
	if action != UpdateAction {
		t.Fatalf("generation 0 should stay a content update, got %q", action)
	}
}

func TestWriteOwnedFieldsTreatsNoGenerationBumpAsNoop(t *testing.T) {
	t.Parallel()

	stored := testConfigMap("stored")
	stored.Generation = 2
	apply := func(cm *corev1.ConfigMap) { cm.Data = map[string]string{"key": "rendered"} }
	equal := func(a, b *corev1.ConfigMap) bool { return reflect.DeepEqual(a.Data, b.Data) }

	op, err := WriteOwnedFields(context.Background(), generationClient(t, false, stored),
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: stored.Name, Namespace: stored.Namespace}}, apply, equal)
	if err != nil {
		t.Fatalf("write owned fields: %v", err)
	}
	if op != controllerutil.OperationResultNone {
		t.Fatalf("op = %q, want %q", op, controllerutil.OperationResultNone)
	}

	op, err = WriteOwnedFields(context.Background(), generationClient(t, true, stored),
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: stored.Name, Namespace: stored.Namespace}}, apply, equal)
	if err != nil {
		t.Fatalf("write owned fields: %v", err)
	}
	if op != controllerutil.OperationResultUpdated {
		t.Fatalf("op = %q, want %q", op, controllerutil.OperationResultUpdated)
	}
}
