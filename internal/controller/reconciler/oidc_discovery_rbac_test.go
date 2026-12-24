package reconciler

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	rbacv1 "k8s.io/api/rbac/v1"
	apiErrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	apiv2 "github.com/wandb/operator/api/v2"
)

func wandbWithInternalServiceAuth(enabled *bool, issuer string) *apiv2.WeightsAndBiases {
	wandb := &apiv2.WeightsAndBiases{ObjectMeta: metav1.ObjectMeta{Name: "wandb", Namespace: "wandb"}}
	wandb.Spec.Wandb.InternalServiceAuth = apiv2.InternalServiceAuth{Enabled: enabled, OIDCIssuer: issuer}
	return wandb
}

func TestInternalServiceAuthNeedsAnonymousDiscovery(t *testing.T) {
	tests := []struct {
		name    string
		enabled *bool
		issuer  string
		want    bool
	}{
		{"disabled", ptr.To(false), "https://kubernetes.default.svc.cluster.local", false},
		{"unset", nil, "", false},
		{"default in-cluster issuer", ptr.To(true), "https://kubernetes.default.svc.cluster.local", true},
		{"short in-cluster issuer", ptr.To(true), "https://kubernetes.default.svc", true},
		{"empty issuer", ptr.To(true), "", true},
		{"EKS issuer", ptr.To(true), "https://oidc.eks.eu-west-1.amazonaws.com/id/EXAMPLE", false},
		{"GKE issuer", ptr.To(true), "https://container.googleapis.com/v1/projects/p/locations/l/clusters/c", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, internalServiceAuthNeedsAnonymousDiscovery(wandbWithInternalServiceAuth(tt.enabled, tt.issuer)))
		})
	}
}

func oidcDiscoveryBinding(labels map[string]string) *rbacv1.ClusterRoleBinding {
	return &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "wandb-oidc-discovery", Labels: labels}}
}

func TestDeleteOIDCDiscoveryClusterRoleBinding(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, rbacv1.AddToScheme(scheme))
	ctx := context.Background()
	wandb := wandbWithInternalServiceAuth(ptr.To(true), "https://oidc.eks.eu-west-1.amazonaws.com/id/EXAMPLE")
	key := types.NamespacedName{Name: "wandb-oidc-discovery"}

	t.Run("deletes the operator-managed binding", func(t *testing.T) {
		c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(oidcDiscoveryBinding(map[string]string{
			"app.kubernetes.io/managed-by": "wandb-operator",
			"app.kubernetes.io/instance":   "wandb",
		})).Build()
		require.NoError(t, deleteOIDCDiscoveryClusterRoleBinding(ctx, c, wandb))
		err := c.Get(ctx, key, &rbacv1.ClusterRoleBinding{})
		require.True(t, apiErrors.IsNotFound(err))
	})

	t.Run("keeps a binding the operator did not create", func(t *testing.T) {
		c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(oidcDiscoveryBinding(nil)).Build()
		require.NoError(t, deleteOIDCDiscoveryClusterRoleBinding(ctx, c, wandb))
		require.NoError(t, c.Get(ctx, key, &rbacv1.ClusterRoleBinding{}))
	})

	t.Run("ignores a missing binding", func(t *testing.T) {
		c := fake.NewClientBuilder().WithScheme(scheme).Build()
		require.NoError(t, deleteOIDCDiscoveryClusterRoleBinding(ctx, c, wandb))
	})
}
