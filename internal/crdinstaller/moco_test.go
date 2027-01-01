package crdinstaller

import (
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apiextensionsclient "k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/yaml"
)

const mysqlClusterCRD = `apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: mysqlclusters.moco.cybozu.com
  annotations:
    meta.helm.sh/release-name: test
    meta.helm.sh/release-namespace: wandb
  labels:
    app.kubernetes.io/managed-by: Helm
spec:
  group: moco.cybozu.com
  scope: Namespaced
  names:
    plural: mysqlclusters
    kind: MySQLCluster
  versions:
  - name: v1beta2
    served: true
    storage: true
    schema:
      openAPIV3Schema:
        type: object
`

// MOCO 0.26 served a single version but configured a conversion webhook.
const legacyMySQLCluster = mysqlClusterCRD + `  conversion:
    strategy: Webhook
    webhook:
      clientConfig:
        service:
          name: moco-webhook-service
          namespace: wandb
          path: /convert
      conversionReviewVersions: [v1]
`

func TestMOCOUpgradeWithInjectedCA(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("run make test to provide envtest binaries")
	}
	env := &envtest.Environment{UseExistingCluster: ptr.To(false)}
	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, env.Stop()) })
	client, err := apiextensionsclient.NewForConfig(cfg)
	require.NoError(t, err)
	crds := client.ApiextensionsV1().CustomResourceDefinitions()
	ctx := t.Context()
	opts := validOpts
	opts.MOCOReleaseName = "test"
	helm := metav1.PatchOptions{FieldManager: "helm", Force: ptr.To(true)}
	const name = "mysqlclusters.moco.cybozu.com"
	old, err := crds.Patch(ctx, name, types.ApplyPatchType, []byte(legacyMySQLCluster), helm)
	require.NoError(t, err)

	// A separate field manager owns only the CA. Removing the webhook by
	// omission leaves that field behind, even when Helm forces conflicts.
	require.NotEmpty(t, cfg.CAData)
	ca := fmt.Sprintf(`{"spec":{"conversion":{"webhook":{"clientConfig":{"caBundle":%q}}}}}`, base64.StdEncoding.EncodeToString(cfg.CAData))
	_, err = crds.Patch(ctx, name, types.MergePatchType, []byte(ca), metav1.PatchOptions{FieldManager: "cert-manager-cainjector"})
	require.NoError(t, err)
	_, err = crds.Patch(ctx, name, types.ApplyPatchType, []byte(mysqlClusterCRD), helm)
	require.True(t, apierrors.IsInvalid(err), "expected validation failure, got %v", err)
	require.ErrorContains(t, err, "spec.conversion.strategy")

	require.NoError(t, Apply(ctx, opts, client, nil))
	upgraded, err := crds.Patch(ctx, name, types.ApplyPatchType, []byte(mysqlClusterCRD), helm)
	require.NoError(t, err)
	require.Equal(t, old.UID, upgraded.UID)
	require.Equal(t, apiextensionsv1.NoneConverter, upgraded.Spec.Conversion.Strategy)
	require.Nil(t, upgraded.Spec.Conversion.Webhook)
	require.NoError(t, Apply(ctx, opts, client, nil))
}

func TestMOCOConversionScope(t *testing.T) {
	opts := validOpts
	opts.MOCOReleaseName = "test"
	var old apiextensionsv1.CustomResourceDefinition
	require.NoError(t, yaml.Unmarshal([]byte(legacyMySQLCluster), &old))
	old.Status.StoredVersions = []string{"v1beta2"}
	require.True(t, legacyMOCOConversion(&old, opts))
	for name, mutate := range map[string]func(*apiextensionsv1.CustomResourceDefinition){
		"not Helm-managed": func(c *apiextensionsv1.CustomResourceDefinition) { c.Labels = nil },
		"different release": func(c *apiextensionsv1.CustomResourceDefinition) {
			c.Annotations["meta.helm.sh/release-name"] = "other"
		},
		"different namespace": func(c *apiextensionsv1.CustomResourceDefinition) {
			c.Annotations["meta.helm.sh/release-namespace"] = "other"
		},
		"another stored version": func(c *apiextensionsv1.CustomResourceDefinition) {
			c.Status.StoredVersions = append(c.Status.StoredVersions, "v1beta1")
		},
		"another served version": func(c *apiextensionsv1.CustomResourceDefinition) {
			c.Spec.Versions = append(c.Spec.Versions, apiextensionsv1.CustomResourceDefinitionVersion{Name: "v1"})
		},
		"custom webhook": func(c *apiextensionsv1.CustomResourceDefinition) {
			c.Spec.Conversion.Webhook.ClientConfig.Service.Name = "custom"
		},
		"no conversion": func(c *apiextensionsv1.CustomResourceDefinition) { c.Spec.Conversion = nil },
	} {
		t.Run(name, func(t *testing.T) {
			crd := old.DeepCopy()
			mutate(crd)
			require.False(t, legacyMOCOConversion(crd, opts))
		})
	}
}

func TestMOCOUpgradeHook(t *testing.T) {
	if _, err := exec.LookPath("helm"); err != nil {
		t.Skip("helm not installed")
	}
	for _, tc := range []struct {
		name string
		args []string
		want bool
	}{
		{"install", nil, false},
		{"upgrade", []string{"--is-upgrade"}, true},
		{"disabled", []string{"--is-upgrade", "--set", "moco.enabled=false"}, false},
		{"external CRDs", []string{"--is-upgrade", "--set", "moco.crds.enabled=false"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"template", "test", "../../deploy/operator", "-n", "wandb", "--show-only", "templates/hooks/crd-installer-job.yaml"}
			out, err := exec.CommandContext(t.Context(), "helm", append(args, tc.args...)...).CombinedOutput()
			require.NoError(t, err, "%s", out)
			if tc.want {
				require.Contains(t, string(out), "--moco-release-name=test")
			} else {
				require.NotContains(t, string(out), "--moco-release-name")
			}
		})
	}
}
