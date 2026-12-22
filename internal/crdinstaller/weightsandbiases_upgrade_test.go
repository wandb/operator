package crdinstaller

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"net/http/httptest"
	"os"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	v1 "github.com/wandb/operator/api/v1"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/pkg/wandb/manifest"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/controller-runtime/pkg/webhook/conversion"
)

func TestUpgradeStoredV1WithEndpointDisabled(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("run make test to configure envtest")
	}
	crds, err := compose(validOpts)
	require.NoError(t, err)
	index := slices.IndexFunc(crds, func(c *apiextensionsv1.CustomResourceDefinition) bool {
		return c.Name == "weightsandbiases.apps.wandb.com"
	})
	require.NotEqual(t, -1, index)
	target := crds[index]
	require.NotNil(t, target.Spec.Conversion)
	require.NotNil(t, target.Spec.Conversion.Webhook)

	// Writing through a v1 endpoint on a v2 storage CRD would not exercise migration.
	old := target.DeepCopy()
	old.Spec.Conversion = nil
	old.Spec.Versions = slices.DeleteFunc(old.Spec.Versions, func(v apiextensionsv1.CustomResourceDefinitionVersion) bool {
		return v.Name != "v1"
	})
	require.Len(t, old.Spec.Versions, 1)
	old.Spec.Versions[0].Served = true
	old.Spec.Versions[0].Storage = true
	env := &envtest.Environment{UseExistingCluster: ptr.To(false), CRDs: []*apiextensionsv1.CustomResourceDefinition{old}}
	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, env.Stop()) })

	scheme := runtime.NewScheme()
	require.NoError(t, v1.AddToScheme(scheme))
	require.NoError(t, v2.AddToScheme(scheme))
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)
	ctx := t.Context()
	legacy := &v1.WeightsAndBiases{ObjectMeta: metav1.ObjectMeta{Name: "wandb", Namespace: "default"}}
	legacy.Spec.Chart.Object = map[string]any{"name": "operator-wandb"}
	legacy.Spec.Values.Object = map[string]any{
		"app":     map[string]any{"image": map[string]any{"tag": "0.79.0"}},
		"global":  map[string]any{"host": "https://wb.example.test"},
		"ingress": map[string]any{"class": "nginx"},
	}
	values, err := json.Marshal(legacy.Spec.Values.Object)
	require.NoError(t, err)
	require.NoError(t, c.Create(ctx, legacy))
	key := client.ObjectKeyFromObject(legacy)

	v1.SetConversionManifestGetter(func(context.Context, string, string, *manifest.RegistryAuth) (manifest.Manifest, error) {
		return manifest.Manifest{}, nil
	})
	t.Cleanup(func() { v1.SetConversionManifestGetter(nil) })
	server := httptest.NewTLSServer(conversion.NewWebhookHandler(scheme))
	defer server.Close()
	target.Spec.Conversion.Webhook.ClientConfig = &apiextensionsv1.WebhookClientConfig{
		URL:      &server.URL,
		CABundle: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}),
	}
	_, err = envtest.InstallCRDs(cfg, envtest.CRDInstallOptions{CRDs: []*apiextensionsv1.CustomResourceDefinition{target}})
	require.NoError(t, err)

	require.True(t, apierrors.IsNotFound(c.Get(ctx, key, &v1.WeightsAndBiases{})))
	require.True(t, apierrors.IsNotFound(c.List(ctx, &v1.WeightsAndBiasesList{})))
	require.True(t, apierrors.IsNotFound(c.Delete(ctx, legacy, client.DryRunAll)))
	current := &v2.WeightsAndBiases{}
	require.NoError(t, c.Get(ctx, key, current))
	require.Equal(t, legacy.UID, current.UID)
	require.Equal(t, "0.79.0", current.Spec.Wandb.Version)
	require.JSONEq(t, string(values), current.Annotations[v1.V1ValuesAnnotation])

	patch := client.MergeFrom(current.DeepCopy())
	current.Spec.Wandb.Features = map[string]bool{"migrated": true}
	require.NoError(t, c.Patch(ctx, current, patch))

	// The write must have persisted v2, so subsequent reads need no conversion.
	server.Close()
	var objects v2.WeightsAndBiasesList
	require.NoError(t, c.List(ctx, &objects))
	require.Len(t, objects.Items, 1)
	got := objects.Items[0]
	require.Equal(t, legacy.UID, got.UID)
	require.True(t, got.Spec.Wandb.Features["migrated"])
	require.JSONEq(t, `{"name":"operator-wandb"}`, got.Annotations[v1.V1ChartAnnotation])
	require.JSONEq(t, string(values), got.Annotations[v1.V1ValuesAnnotation])
}
