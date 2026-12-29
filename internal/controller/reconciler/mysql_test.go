package reconciler

import (
	"context"
	"testing"

	mococonstants "github.com/cybozu-go/moco/pkg/constants"
	"github.com/stretchr/testify/require"
	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/pkg/utils"
	"github.com/wandb/operator/pkg/wandb/manifest"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestRunMysqlInitJobInstanceFSGroupByPlatform(t *testing.T) {
	previousMode := utils.IsOpenShift()
	t.Cleanup(func() {
		utils.SetOpenShiftMode(previousMode)
	})

	scheme := runtime.NewScheme()
	if err := apiv2.AddToScheme(scheme); err != nil {
		t.Fatalf("add apiv2 to scheme: %v", err)
	}
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("add corev1 to scheme: %v", err)
	}
	if err := batchv1.AddToScheme(scheme); err != nil {
		t.Fatalf("add batchv1 to scheme: %v", err)
	}

	tests := []struct {
		name        string
		openshift   bool
		wantFSGroup *int64
	}{
		{
			name:        "standard kubernetes sets fixed fsGroup",
			openshift:   false,
			wantFSGroup: new(int64(mococonstants.ContainerGID)),
		},
		{
			name:        "openshift omits fixed fsGroup",
			openshift:   true,
			wantFSGroup: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			utils.SetOpenShiftMode(tc.openshift)

			spec := &apiv2.ManagedMysqlSpec{
				Name:      "wandb-mysql",
				Namespace: "default",
			}
			wandb := &apiv2.WeightsAndBiases{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "wandb",
					Namespace: "default",
					UID:       types.UID("wandb-uid"),
				},
				Status: apiv2.WeightsAndBiasesStatus{
					Wandb: apiv2.WandbStatus{
						MySQLInit: map[string]apiv2.MigrationJobStatus{},
					},
				},
			}
			c := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(wandb).
				WithStatusSubresource(wandb).
				Build()

			mfst := manifest.Manifest{
				Mysql: map[string]manifest.InfraConfig{
					apiv2.DefaultInstanceName: {
						Images: map[string]manifest.ImageRef{
							"mysql": {Repository: "ghcr.io/cybozu-go/moco/mysql", Tag: "8.4.5"},
						},
					},
				},
			}

			if _, err := runMysqlInitJobInstance(context.Background(), c, wandb, apiv2.DefaultInstanceName, spec, mfst); err != nil {
				t.Fatalf("runMysqlInitJobInstance: %v", err)
			}

			job := &batchv1.Job{}
			if err := c.Get(context.Background(), types.NamespacedName{Name: "wandb-mysql-moco-init", Namespace: "default"}, job); err != nil {
				t.Fatalf("get init job: %v", err)
			}

			sa := &corev1.ServiceAccount{}
			require.NoError(t, c.Get(t.Context(), types.NamespacedName{Namespace: job.Namespace, Name: job.Spec.Template.Spec.ServiceAccountName}, sa))
			require.False(t, common.IsDetached(job, wandb.UID))
			require.True(t, metav1.IsControlledBy(sa, wandb))
			sc := job.Spec.Template.Spec.SecurityContext
			if sc == nil {
				t.Fatal("expected pod SecurityContext to be set")
			}
			if sc.RunAsNonRoot == nil || !*sc.RunAsNonRoot {
				t.Fatalf("expected RunAsNonRoot=true, got %v", sc.RunAsNonRoot)
			}
			if sc.SeccompProfile == nil || sc.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
				t.Fatalf("expected RuntimeDefault seccomp profile, got %#v", sc.SeccompProfile)
			}
			if tc.wantFSGroup == nil {
				if sc.FSGroup != nil {
					t.Fatalf("expected nil FSGroup on OpenShift, got %d", *sc.FSGroup)
				}
			} else {
				if sc.FSGroup == nil || *sc.FSGroup != *tc.wantFSGroup {
					t.Fatalf("expected FSGroup=%d, got %v", *tc.wantFSGroup, sc.FSGroup)
				}
			}
			if len(job.Spec.Template.Spec.Volumes) != 1 || job.Spec.Template.Spec.Volumes[0].Secret == nil {
				t.Fatalf("expected single secret volume, got %#v", job.Spec.Template.Spec.Volumes)
			}
			mode := job.Spec.Template.Spec.Volumes[0].Secret.DefaultMode
			if mode == nil || *mode != int32(0440) {
				t.Fatalf("expected secret volume DefaultMode=0440, got %v", mode)
			}
		})
	}
}
