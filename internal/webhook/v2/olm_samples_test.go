package v2

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "github.com/wandb/operator/api/v1"
	appsv2 "github.com/wandb/operator/api/v2"
	serverManifest "github.com/wandb/operator/pkg/wandb/manifest"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"
)

// The OperatorHub console offers each OLM sample as the starting point for
// its kind, so a sample the API server rejects unchanged is a broken first
// run. CRD schema checks are not covered here.
func TestOLMSamplesAreAdmitted(t *testing.T) {
	appsv1.SetConversionManifestGetter(func(context.Context, string, string, *serverManifest.RegistryAuth) (serverManifest.Manifest, error) {
		return serverManifest.Manifest{}, nil
	})
	t.Cleanup(func() { appsv1.SetConversionManifestGetter(nil) })

	samples, err := filepath.Glob(filepath.Join("..", "..", "..", "config", "olm", "samples", "apps_*.yaml"))
	require.NoError(t, err)
	require.NotEmpty(t, samples)

	ctx := context.Background()
	admitWandb := func(t *testing.T, wandb *appsv2.WeightsAndBiases) {
		require.NoError(t, (&WeightsAndBiasesCustomDefaulter{}).Default(ctx, wandb))
		_, err := (&WeightsAndBiasesCustomValidator{}).ValidateCreate(ctx, wandb)
		require.NoError(t, err)
	}

	for _, sample := range samples {
		t.Run(filepath.Base(sample), func(t *testing.T) {
			raw, err := os.ReadFile(sample)
			require.NoError(t, err)
			var meta metav1.TypeMeta
			require.NoError(t, yaml.Unmarshal(raw, &meta))

			switch meta.APIVersion + " " + meta.Kind {
			case "apps.wandb.com/v1 WeightsAndBiases":
				var legacy appsv1.WeightsAndBiases
				require.NoError(t, yaml.UnmarshalStrict(raw, &legacy))
				var wandb appsv2.WeightsAndBiases
				require.NoError(t, legacy.ConvertTo(&wandb))
				admitWandb(t, &wandb)
			case "apps.wandb.com/v2 WeightsAndBiases":
				var wandb appsv2.WeightsAndBiases
				require.NoError(t, yaml.UnmarshalStrict(raw, &wandb))
				admitWandb(t, &wandb)
			case "apps.wandb.com/v2 Application":
				var app appsv2.Application
				require.NoError(t, yaml.UnmarshalStrict(raw, &app))
				require.NoError(t, (&ApplicationCustomDefaulter{}).Default(ctx, &app))
				_, err := (&ApplicationCustomValidator{}).ValidateCreate(ctx, &app)
				require.NoError(t, err)
			case "apps.wandb.com/v2 ActionRun":
				// No admission webhook; only the shape can be checked.
				var run appsv2.ActionRun
				require.NoError(t, yaml.UnmarshalStrict(raw, &run))
			default:
				t.Fatalf("no admission check for %s %s", meta.APIVersion, meta.Kind)
			}
		})
	}
}
