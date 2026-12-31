package preflight

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestMigrationJobHealthCheckTags(t *testing.T) {
	check := Checks[MigrationJobHealthCheck]
	if check.Type != TypeCluster {
		t.Errorf("Type = %q, want %q", check.Type, TypeCluster)
	}
	if check.CRField != "spec" {
		t.Errorf("CRField = %q, want spec", check.CRField)
	}
	if !reflect.DeepEqual(check.ResourceReqs, []ResourceReq{ReqReadOnly}) {
		t.Errorf("ResourceReqs = %v, want [%s]", check.ResourceReqs, ReqReadOnly)
	}
	if check.Variant != nil || len(check.Covers) != 0 ||
		!reflect.DeepEqual(check.DependsOn, []string{NamespaceValidationCheck, CRNameValidationCheck}) {
		t.Errorf("unexpected relationships: variant=%#v covers=%v dependsOn=%v", check.Variant, check.Covers, check.DependsOn)
	}
}

func TestRunMigrationJobHealthCheckFreshInstall(t *testing.T) {
	result := RunMigrationJobHealthCheck(context.Background(), migrationHealthSpec("0.86.0"),
		migrationHealthEnv(migrationHealthReader(t)))
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "no live CR") {
		t.Fatalf("result = %s %q, want fresh-install pass", result.Outcome, result.Message)
	}
}

func TestRunMigrationJobHealthCheckWarnsForCurrentFailedMigration(t *testing.T) {
	live := migrationHealthLiveCR(t, "0.86.0", apiv2.WandbMigrationStatus{
		Version: "0.86.0", Phase: "Failed", Reason: "Failed",
		Jobs: map[string]apiv2.MigrationJobStatus{
			"gorilla": {Name: "wandb-gorilla", Failed: true, Phase: "Failed", Reason: "BackoffLimitExceeded"},
		},
	})
	job := migrationHealthJob("wandb-gorilla", "wandb", true)
	result := RunMigrationJobHealthCheck(context.Background(), migrationHealthSpec("0.86.0"),
		migrationHealthEnv(migrationHealthReader(t, live, job)))

	if result.Outcome != OutcomePass || !strings.HasPrefix(result.Message, "warning:") {
		t.Fatalf("result = %s %q, want advisory warning", result.Outcome, result.Message)
	}
	for _, expected := range []string{"migration status is Failed", "wandb-gorilla", "Delete failed migration Jobs", "before changing spec.wandb.version"} {
		if !strings.Contains(result.Message, expected) {
			t.Errorf("message %q does not contain %q", result.Message, expected)
		}
	}
}

func TestRunMigrationJobHealthCheckBlocksVersionChangeWithExistingJob(t *testing.T) {
	live := migrationHealthLiveCR(t, "0.86.0", apiv2.WandbMigrationStatus{
		Version: "0.86.0", Phase: "Running", Reason: "Running",
		Jobs: map[string]apiv2.MigrationJobStatus{"gorilla": {Name: "wandb-gorilla", Phase: "Running"}},
	})
	job := migrationHealthJob("wandb-gorilla", "wandb", false)
	result := RunMigrationJobHealthCheck(context.Background(), migrationHealthSpec("0.87.0"),
		migrationHealthEnv(migrationHealthReader(t, live, job)))

	if result.Outcome != OutcomeFail {
		t.Fatalf("result = %s %q, want version-change failure", result.Outcome, result.Message)
	}
	for _, expected := range []string{"from \"0.86.0\" to \"0.87.0\"", "immutable", "stale", "wait for migration success"} {
		if !strings.Contains(result.Message, expected) {
			t.Errorf("message %q does not contain %q", result.Message, expected)
		}
	}
}

func TestRunMigrationJobHealthCheckBlocksVersionChangeWithFailedStatusOnly(t *testing.T) {
	live := migrationHealthLiveCR(t, "0.86.0", apiv2.WandbMigrationStatus{
		Version: "0.86.0", Phase: "Failed", Reason: "Failed",
	})
	result := RunMigrationJobHealthCheck(context.Background(), migrationHealthSpec("0.87.0"),
		migrationHealthEnv(migrationHealthReader(t, live)))
	if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "migration status is Failed") {
		t.Fatalf("result = %s %q, want failed-status version block", result.Outcome, result.Message)
	}
}

func TestRunMigrationJobHealthCheckIgnoresOtherCRJobs(t *testing.T) {
	live := migrationHealthLiveCR(t, "0.86.0", apiv2.WandbMigrationStatus{
		Version: "0.86.0", Phase: "Succeeded", Reason: "Complete", Ready: true,
	})
	other := migrationHealthJob("other-gorilla", "other", true)
	result := RunMigrationJobHealthCheck(context.Background(), migrationHealthSpec("0.87.0"),
		migrationHealthEnv(migrationHealthReader(t, live, other)))
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "no failed or stale") {
		t.Fatalf("result = %s %q, want unrelated-job pass", result.Outcome, result.Message)
	}
}

func TestRunMigrationJobHealthCheckUnavailableInputs(t *testing.T) {
	tests := []struct {
		name     string
		spec     *apiv2.WeightsAndBiasesSpec
		env      Env
		want     Outcome
		contains string
	}{
		{name: "missing spec", env: migrationHealthEnv(nil), want: OutcomeUnknown, contains: "candidate spec"},
		{name: "no reader", spec: migrationHealthSpec("0.86.0"), env: migrationHealthEnv(nil), want: OutcomeSkipped, contains: "cluster reads"},
		{
			name: "forbidden live CR read", spec: migrationHealthSpec("0.86.0"),
			env:  migrationHealthEnv(migrationHealthErrorReader{getErr: errors.New("forbidden")}),
			want: OutcomeUnknown, contains: "forbidden",
		},
		{
			name: "v2 API not served", spec: migrationHealthSpec("0.86.0"),
			env: migrationHealthEnv(migrationHealthErrorReader{getErr: &meta.NoKindMatchError{
				GroupKind: schema.GroupKind{Group: apiv2.GroupVersion.Group, Kind: "WeightsAndBiases"},
			}}),
			want: OutcomePass, contains: "no live CR exists",
		},
		{
			name: "forbidden Job list", spec: migrationHealthSpec("0.86.0"),
			env: migrationHealthEnv(migrationHealthErrorReader{
				live: migrationHealthLiveCR(t, "0.86.0", apiv2.WandbMigrationStatus{}), listErr: errors.New("jobs forbidden"),
			}),
			want: OutcomeUnknown, contains: "jobs forbidden",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := RunMigrationJobHealthCheck(context.Background(), tt.spec, tt.env)
			if result.Outcome != tt.want || !strings.Contains(result.Message, tt.contains) {
				t.Fatalf("result = %s %q, want %s containing %q", result.Outcome, result.Message, tt.want, tt.contains)
			}
		})
	}
}

func migrationHealthSpec(version string) *apiv2.WeightsAndBiasesSpec {
	return &apiv2.WeightsAndBiasesSpec{Wandb: apiv2.WandbAppSpec{Version: version}}
}

func migrationHealthEnv(reader client.Reader) Env {
	return Env{Reader: reader, CRName: "wandb", CRUID: types.UID("wandb-uid"), Namespace: "wandb"}
}

func migrationHealthLiveCR(t *testing.T, version string, status apiv2.WandbMigrationStatus) *unstructured.Unstructured {
	t.Helper()
	object, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&apiv2.WeightsAndBiases{
		TypeMeta:   metav1.TypeMeta{APIVersion: apiv2.GroupVersion.String(), Kind: "WeightsAndBiases"},
		ObjectMeta: metav1.ObjectMeta{Name: "wandb", Namespace: "wandb", UID: types.UID("wandb-uid")},
		Spec:       *migrationHealthSpec(version),
		Status: apiv2.WeightsAndBiasesStatus{Wandb: apiv2.WandbStatus{
			Migration: status,
		}},
	})
	if err != nil {
		t.Fatalf("convert live CR: %v", err)
	}
	live := &unstructured.Unstructured{Object: object}
	live.SetGroupVersionKind(apiv2.GroupVersion.WithKind("WeightsAndBiases"))
	return live
}

func migrationHealthJob(name, instance string, failed bool) *batchv1.Job {
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{
		Name: name, Namespace: "wandb",
		Labels: map[string]string{
			migrationManagedByLabel: migrationManagedByValue,
			migrationInstanceLabel:  instance,
			migrationComponentLabel: migrationComponentValue,
		},
	}}
	if failed {
		job.Status.Conditions = []batchv1.JobCondition{{
			Type: batchv1.JobFailed, Status: corev1.ConditionTrue,
			Reason: "BackoffLimitExceeded", Message: "migration container exited with status 1",
		}}
	} else {
		job.Status.Active = 1
	}
	return job
}

func migrationHealthReader(t *testing.T, objects ...client.Object) client.Reader {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatalf("add Kubernetes types to scheme: %v", err)
	}
	scheme.AddKnownTypeWithName(apiv2.GroupVersion.WithKind("WeightsAndBiases"), &unstructured.Unstructured{})
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
}

type migrationHealthErrorReader struct {
	client.Reader
	live    *unstructured.Unstructured
	getErr  error
	listErr error
}

func (r migrationHealthErrorReader) Get(_ context.Context, _ types.NamespacedName, object client.Object, _ ...client.GetOption) error {
	if r.getErr != nil {
		return r.getErr
	}
	if r.live == nil {
		return apierrors.NewNotFound(apiv2.GroupVersion.WithResource("weightsandbiases").GroupResource(), "wandb")
	}
	target := object.(*unstructured.Unstructured)
	target.Object = runtime.DeepCopyJSON(r.live.Object)
	target.SetGroupVersionKind(r.live.GroupVersionKind())
	return nil
}

func (r migrationHealthErrorReader) List(context.Context, client.ObjectList, ...client.ListOption) error {
	return r.listErr
}
