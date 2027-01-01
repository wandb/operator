package v2

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	appsv2 "github.com/wandb/operator/api/v2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/yaml"
)

func TestOLMInstanceVisibility(t *testing.T) {
	raw, err := os.ReadFile("../../../config/manifests/bases/operator.clusterserviceversion.yaml")
	require.NoError(t, err)
	var csv struct {
		Metadata metav1.ObjectMeta
		Spec     struct {
			CustomResourceDefinitions struct {
				Owned []struct{ Name, Version string }
			}
		}
	}
	require.NoError(t, yaml.Unmarshal(raw, &csv))
	var internal []string
	require.NoError(t, json.Unmarshal([]byte(csv.Metadata.Annotations["operators.operatorframework.io/internal-objects"]), &internal))
	require.ElementsMatch(t, []string{
		"bufstreaminstances.apps.wandb.com", "clickhouseinstances.apps.wandb.com",
		"mysqlinstances.apps.wandb.com", "objectstoreinstances.apps.wandb.com", "redisinstances.apps.wandb.com",
	}, internal)

	var owned []string
	for _, crd := range csv.Spec.CustomResourceDefinitions.Owned {
		require.Equal(t, "v2", crd.Version, crd.Name)
		owned = append(owned, crd.Name)
	}
	require.ElementsMatch(t, append(internal, "applications.apps.wandb.com", "actionruns.apps.wandb.com", "weightsandbiases.apps.wandb.com"), owned)
}

// The OperatorHub console offers each OLM sample as the starting point for
// its kind, so a sample the API server rejects unchanged is a broken first
// run. CRD schema checks are not covered here.
func TestOLMSamplesAreAdmitted(t *testing.T) {
	const dir = "../../../config/olm/samples"
	raw, err := os.ReadFile(filepath.Join(dir, "kustomization.yaml"))
	require.NoError(t, err)
	var samples struct{ Resources []string }
	require.NoError(t, yaml.Unmarshal(raw, &samples))
	require.ElementsMatch(t, []string{"apps_v2_weightsandbiases.yaml", "apps_v2_application.yaml", "apps_v2_actionrun.yaml"}, samples.Resources)

	ctx := context.Background()
	for _, sample := range samples.Resources {
		t.Run(sample, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(dir, sample))
			require.NoError(t, err)
			var meta metav1.TypeMeta
			require.NoError(t, yaml.Unmarshal(raw, &meta))

			switch meta.APIVersion + " " + meta.Kind {
			case "apps.wandb.com/v2 WeightsAndBiases":
				var wandb appsv2.WeightsAndBiases
				require.NoError(t, yaml.UnmarshalStrict(raw, &wandb))
				wandb.Namespace = "default"
				require.NoError(t, (&WeightsAndBiasesCustomDefaulter{}).Default(ctx, &wandb))
				store := &corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Name: "wandb-object-store", Namespace: wandb.Namespace},
					Data:       map[string][]byte{"bucket": []byte("files"), "region": []byte("eu-west-1")},
				}
				v := WeightsAndBiasesCustomValidator{reader: fake.NewClientBuilder().WithObjects(store).Build()}
				_, err := v.ValidateCreate(ctx, &wandb)
				require.NoError(t, err)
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
