package reconciler

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/observability/telemetry"
	servermanifest "github.com/wandb/operator/pkg/wandb/manifest"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestReconcilePersistsTelemetryStatus(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	require.NoError(t, apiv2.AddToScheme(scheme))
	manifestDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(manifestDir, "test.yaml"), []byte("{}"), 0600))

	for _, tc := range []struct {
		name       string
		mode       string
		version    string
		kafkaReady bool
		wantState  string
		wantDelay  time.Duration
		wantError  string
		readError  error
	}{
		{name: "forward on an existing installation", mode: "forward", version: "test", kafkaReady: true, wantState: "Pending"},
		{name: "full on an existing installation", mode: "full", version: "test", kafkaReady: true, wantState: "Pending"},
		{name: "off on an existing installation", mode: "off", version: "test", kafkaReady: true, wantState: "Disabled"},
		{name: "forward with infrastructure pending", mode: "forward", version: "test", wantState: "Pending", wantDelay: time.Minute},
		{name: "manifest error", mode: "forward", version: "missing", wantState: "Pending", wantError: "failed to locate manifest"},
		{
			name: "telemetry read error", mode: "forward", version: "test", kafkaReady: true, wantState: "Unknown",
			readError: apierrors.NewServiceUnavailable("telemetry API unavailable"), wantError: "telemetry API unavailable",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wandb := &apiv2.WeightsAndBiases{
				ObjectMeta: metav1.ObjectMeta{Name: "wandb", Namespace: "default", Finalizers: []string{CleanupFinalizer}},
				Spec: apiv2.WeightsAndBiasesSpec{Wandb: apiv2.WandbAppSpec{
					ManifestRepository: "file://" + manifestDir,
					Version:            tc.version,
					ServiceAccount:     apiv2.ServiceAccountSpec{ServiceAccountName: "wandb"},
				}},
			}
			wandb.Status.KafkaStatus.Ready = tc.kafkaReady
			c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(wandb).WithObjects(wandb).
				WithInterceptorFuncs(interceptor.Funcs{
					Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
						if tc.readError != nil && key.Name == "victoria-instance" {
							return tc.readError
						}
						return c.Get(ctx, key, obj, opts...)
					},
				}).Build()
			cfg := telemetry.DefaultTelemetryRuntimeConfig()
			cfg.Mode, cfg.Namespace, cfg.OTel.SecretName = tc.mode, wandb.Namespace, "wandb-otel-connection"
			cfg.Normalize()

			result, err := Reconcile(ctx, c, c, record.NewFakeRecorder(10), wandb, cfg)
			if tc.wantError == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.wantError)
			}
			require.Equal(t, tc.wantDelay, result.RequeueAfter)
			persisted := &apiv2.WeightsAndBiases{}
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(wandb), persisted))
			require.Equal(t, tc.mode, persisted.Status.TelemetryStatus.Mode)
			require.Equal(t, tc.wantState, persisted.Status.TelemetryStatus.State)
			require.False(t, persisted.Status.TelemetryStatus.Ready)
		})
	}
}

func TestInferStateBlocksOnExternalInfrastructure(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := apiv2.AddToScheme(scheme); err != nil {
		t.Fatalf("add W&B API to scheme: %v", err)
	}
	wandb := &apiv2.WeightsAndBiases{
		ObjectMeta: metav1.ObjectMeta{Name: "wandb", Namespace: "default", Generation: 2},
		Spec: apiv2.WeightsAndBiasesSpec{
			Redis: map[string]apiv2.RedisSpec{
				apiv2.DefaultInstanceName: {ExternalRedis: &apiv2.RedisConnection{}},
			},
		},
		Status: apiv2.WeightsAndBiasesStatus{
			Ready:              true,
			ObservedGeneration: 2,
			RedisStatus: map[string]apiv2.RedisInfraStatus{
				apiv2.DefaultInstanceName: {},
			},
		},
	}
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&apiv2.WeightsAndBiases{}).
		WithObjects(wandb).
		Build()

	if err := inferState(context.Background(), c, wandb); err != nil {
		t.Fatalf("infer state: %v", err)
	}

	actual := &apiv2.WeightsAndBiases{}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(wandb), actual); err != nil {
		t.Fatalf("get updated W&B resource: %v", err)
	}
	if actual.Status.Ready {
		t.Fatal("external Redis must block overall readiness")
	}
	condition := apimeta.FindStatusCondition(actual.Status.Conditions, readyConditionType)
	if condition == nil {
		t.Fatal("Ready condition was not written")
	}
	if condition.Status != metav1.ConditionFalse || condition.Reason != "DependenciesNotReady" {
		t.Fatalf("unexpected Ready condition: %#v", condition)
	}
	if condition.ObservedGeneration != 2 {
		t.Fatalf("observed generation = %d, want 2", condition.ObservedGeneration)
	}
}

func TestSetReadyStatusKeepsBooleanAndConditionConsistent(t *testing.T) {
	wandb := &apiv2.WeightsAndBiases{
		ObjectMeta: metav1.ObjectMeta{Generation: 4},
	}

	setReadyStatus(wandb, true, "ReconciliationSucceeded", "ready")

	if !wandb.Status.Ready {
		t.Fatal("status.ready was not set")
	}
	condition := apimeta.FindStatusCondition(wandb.Status.Conditions, readyConditionType)
	if condition == nil || condition.Status != metav1.ConditionTrue {
		t.Fatalf("unexpected Ready condition: %#v", condition)
	}
	if condition.ObservedGeneration != 4 {
		t.Fatalf("observed generation = %d, want 4", condition.ObservedGeneration)
	}
}

func TestRunMigrationsSurfacesFailedJobPhaseAndReason(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := apiv2.AddToScheme(scheme); err != nil {
		t.Fatalf("add W&B API to scheme: %v", err)
	}
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatalf("add Kubernetes APIs to scheme: %v", err)
	}
	wandb := &apiv2.WeightsAndBiases{
		ObjectMeta: metav1.ObjectMeta{Name: "wandb", Namespace: "default"},
		Spec: apiv2.WeightsAndBiasesSpec{
			Wandb: apiv2.WandbAppSpec{Version: "0.82.2"},
		},
		Status: apiv2.WeightsAndBiasesStatus{
			Wandb: apiv2.WandbStatus{
				Migration: apiv2.WandbMigrationStatus{
					Version: "0.82.2",
					Jobs:    map[string]apiv2.MigrationJobStatus{},
				},
			},
		},
	}
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "wandb-weave-trace", Namespace: "default"},
		Status: batchv1.JobStatus{
			Conditions: []batchv1.JobCondition{{
				Type:    batchv1.JobFailed,
				Status:  corev1.ConditionTrue,
				Reason:  "BackoffLimitExceeded",
				Message: "migration exited after detecting a partial version",
			}},
		},
	}
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&apiv2.WeightsAndBiases{}).
		WithObjects(wandb, job).
		Build()
	manifest := servermanifest.Manifest{
		Migrations: map[string]servermanifest.MigrationJob{
			"weave-trace": {},
		},
	}

	result, err := runMigrations(context.Background(), c, wandb, manifest)
	if err != nil {
		t.Fatalf("run migrations: %v", err)
	}
	if result.RequeueAfter == 0 {
		t.Fatal("failed migration should requeue")
	}
	if wandb.Status.Wandb.Migration.Phase != migrationPhaseFailed {
		t.Fatalf("migration phase = %q, want %q", wandb.Status.Wandb.Migration.Phase, migrationPhaseFailed)
	}
	jobStatus := wandb.Status.Wandb.Migration.Jobs["weave-trace"]
	if jobStatus.Phase != migrationPhaseFailed || jobStatus.Reason != "BackoffLimitExceeded" {
		t.Fatalf("unexpected migration job status: %#v", jobStatus)
	}
	if jobStatus.Message == "" {
		t.Fatal("migration failure message was not surfaced")
	}

	reason, message := migrationReadiness(wandb)
	if reason != "MigrationFailed" {
		t.Fatalf("readiness reason = %q, want MigrationFailed", reason)
	}
	if message == "" {
		t.Fatal("readiness message should identify the failed migration")
	}
}

func TestRunMigrationsSecurityProfileOverrides(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name             string
		profile          apiv2.WorkloadSecurityProfile
		shared, override apiv2.WorkloadSecurityProfile
		wantProfiled     bool
		wantRunAsNonRoot *bool
		wantReadOnlyRoot *bool
	}{
		{name: "unset profile"},
		{
			name: "enabled profile",
			profile: apiv2.WorkloadSecurityProfile{
				RunAsNonRoot:           new(true),
				ReadOnlyRootFilesystem: new(true),
			},
			wantProfiled:     true,
			wantRunAsNonRoot: new(true),
			wantReadOnlyRoot: new(true),
		},
		{
			name: "explicit false profile",
			profile: apiv2.WorkloadSecurityProfile{
				RunAsNonRoot:           new(false),
				ReadOnlyRootFilesystem: new(false),
			},
			wantProfiled:     true,
			wantRunAsNonRoot: new(false),
			wantReadOnlyRoot: new(false),
		},
		{
			name: "pod setting only",
			profile: apiv2.WorkloadSecurityProfile{
				RunAsNonRoot: new(true),
			},
			wantProfiled:     true,
			wantRunAsNonRoot: new(true),
		},
		{
			name: "container setting only",
			profile: apiv2.WorkloadSecurityProfile{
				ReadOnlyRootFilesystem: new(true),
			},
			wantProfiled:     true,
			wantReadOnlyRoot: new(true),
		},

		{
			name:         "shared CR without manifest",
			shared:       apiv2.WorkloadSecurityProfile{RunAsNonRoot: new(true)},
			wantProfiled: true, wantRunAsNonRoot: new(true),
		},
		{
			name:         "shared CR false beats manifest",
			profile:      apiv2.WorkloadSecurityProfile{RunAsNonRoot: new(true), ReadOnlyRootFilesystem: new(true)},
			shared:       apiv2.WorkloadSecurityProfile{RunAsNonRoot: new(false)},
			wantProfiled: true, wantRunAsNonRoot: new(false), wantReadOnlyRoot: new(true),
		},
		{
			name:         "migration CR beats shared",
			shared:       apiv2.WorkloadSecurityProfile{RunAsNonRoot: new(true), ReadOnlyRootFilesystem: new(true)},
			override:     apiv2.WorkloadSecurityProfile{ReadOnlyRootFilesystem: new(false)},
			wantProfiled: true, wantRunAsNonRoot: new(true), wantReadOnlyRoot: new(false),
		},
		{
			name:         "migration CR alone",
			override:     apiv2.WorkloadSecurityProfile{RunAsNonRoot: new(true)},
			wantProfiled: true, wantRunAsNonRoot: new(true),
		},
	}

	for _, version := range []string{"0.84.9", "0.85.0", "0.85.0-rc.1", "1.0.0", "custom-build"} {
		for _, test := range tests {
			test := test
			t.Run(version+"/"+test.name, func(t *testing.T) {
				t.Parallel()

				scheme := runtime.NewScheme()
				if err := apiv2.AddToScheme(scheme); err != nil {
					t.Fatalf("add W&B API to scheme: %v", err)
				}
				if err := clientgoscheme.AddToScheme(scheme); err != nil {
					t.Fatalf("add Kubernetes APIs to scheme: %v", err)
				}

				wandb := &apiv2.WeightsAndBiases{
					ObjectMeta: metav1.ObjectMeta{Name: "wandb", Namespace: "default"},
					Spec: apiv2.WeightsAndBiasesSpec{
						Wandb: apiv2.WandbAppSpec{
							Version:         version,
							SecurityProfile: test.shared,
							Migrations: map[string]apiv2.WandbMigrationOverride{
								"gorilla": {SecurityProfile: test.override},
								"unknown": {SecurityProfile: apiv2.WorkloadSecurityProfile{ReadOnlyRootFilesystem: new(true)}},
							},
						},
					},
					Status: apiv2.WeightsAndBiasesStatus{
						Wandb: apiv2.WandbStatus{
							Migration: apiv2.WandbMigrationStatus{
								Version: version,
								Jobs:    map[string]apiv2.MigrationJobStatus{},
							},
						},
					},
				}
				c := fake.NewClientBuilder().
					WithScheme(scheme).
					WithStatusSubresource(&apiv2.WeightsAndBiases{}).
					WithObjects(wandb).
					Build()
				manifest := servermanifest.Manifest{
					Migrations: map[string]servermanifest.MigrationJob{
						"gorilla": {
							Image:           servermanifest.ImageRef{Repository: "example/migrate", Tag: "test"},
							SecurityProfile: test.profile,
						},
					},
				}

				if _, err := runMigrations(context.Background(), c, wandb, manifest); err != nil {
					t.Fatalf("run migrations: %v", err)
				}
				job := &batchv1.Job{}
				if err := c.Get(context.Background(), client.ObjectKey{Name: "wandb-gorilla", Namespace: "default"}, job); err != nil {
					t.Fatalf("get rendered migration job: %v", err)
				}
				if len(job.Spec.Template.Spec.Containers) != 1 {
					t.Fatalf("migration containers = %d, want 1", len(job.Spec.Template.Spec.Containers))
				}
				containerSecurityContext := job.Spec.Template.Spec.Containers[0].SecurityContext
				if !test.wantProfiled {
					if job.Spec.Template.Spec.SecurityContext != nil || containerSecurityContext != nil {
						t.Fatalf("unconfigured migration gained security contexts: pod=%#v container=%#v", job.Spec.Template.Spec.SecurityContext, containerSecurityContext)
					}
					return
				}

				assertPodSecurityBaseline(t, job.Spec.Template.Spec.SecurityContext)
				assertContainerSecurityBaseline(t, containerSecurityContext)
				assertOptionalBool(t, "migration runAsNonRoot", job.Spec.Template.Spec.SecurityContext.RunAsNonRoot, test.wantRunAsNonRoot)
				assertOptionalBool(t, "migration readOnlyRootFilesystem", containerSecurityContext.ReadOnlyRootFilesystem, test.wantReadOnlyRoot)
			})
		}
	}
}

func TestSecurityProfileDoesNotRestartCompletedMigrations(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := apiv2.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	const version = "0.85.0"
	wandb := &apiv2.WeightsAndBiases{
		ObjectMeta: metav1.ObjectMeta{Name: "wandb", Namespace: "default"},
		Spec:       apiv2.WeightsAndBiasesSpec{Wandb: apiv2.WandbAppSpec{Version: version}},
		Status: apiv2.WeightsAndBiasesStatus{Wandb: apiv2.WandbStatus{
			Migration: apiv2.WandbMigrationStatus{Version: version, Ready: true, Jobs: map[string]apiv2.MigrationJobStatus{
				"gorilla": {Succeeded: true},
			}},
		}},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&apiv2.WeightsAndBiases{}).WithObjects(wandb).Build()
	for _, profile := range []apiv2.WorkloadSecurityProfile{
		{RunAsNonRoot: new(true), ReadOnlyRootFilesystem: new(true)},
		{RunAsNonRoot: new(false)}, {},
	} {
		wandb.Spec.Wandb.SecurityProfile = profile
		wandb.Spec.Wandb.Migrations = map[string]apiv2.WandbMigrationOverride{"gorilla": {SecurityProfile: profile}}
		manifest := servermanifest.Manifest{Migrations: map[string]servermanifest.MigrationJob{
			"gorilla": {Image: servermanifest.ImageRef{Repository: "example/migrate", Tag: "test"}, SecurityProfile: profile},
		}}
		result, err := runMigrations(context.Background(), c, wandb, manifest)
		if err != nil {
			t.Fatal(err)
		}
		if result.RequeueAfter != 0 || !wandb.Status.Wandb.Migration.Ready || !wandb.Status.Wandb.Migration.Jobs["gorilla"].Succeeded {
			t.Fatalf("completed migration restarted: result=%#v status=%#v", result, wandb.Status.Wandb.Migration)
		}
		jobs := &batchv1.JobList{}
		if err := c.List(context.Background(), jobs); err != nil {
			t.Fatal(err)
		}
		if len(jobs.Items) != 0 {
			t.Fatal("profile change recreated a completed migration Job")
		}
	}
}
