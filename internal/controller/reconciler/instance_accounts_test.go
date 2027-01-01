package reconciler

import (
	"testing"

	"github.com/stretchr/testify/require"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/observability/supportbundle"
	"github.com/wandb/operator/internal/observability/telemetry"
	"github.com/wandb/operator/pkg/wandb/manifest"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestBetaSupportBundleAccountCannotBeAdopted(t *testing.T) {
	ctx := t.Context()
	c, w := serviceFixture(t)
	w.Spec.SupportBundle.Enabled = ptr.To(true)
	w.Spec.Kafka.ManagedKafka.ServiceAccount.ServiceAccountName = supportbundle.Name(w)
	require.NoError(t, c.Update(ctx, w))
	sa := supportbundle.ServiceAccount(w)
	require.NoError(t, ctrl.SetControllerReference(w, sa, c.Scheme()))
	require.NoError(t, c.Create(ctx, sa))
	require.ErrorContains(t, reconcileInstances(ctx, c, w, nil), "support bundle")
	require.Empty(t, registeredInstances(w))

	// Opting out doesn't immediately remove an existing collector account.
	w.Spec.SupportBundle.Enabled = ptr.To(false)
	require.NoError(t, c.Update(ctx, w))
	require.ErrorContains(t, reconcileInstances(ctx, c, w, nil), "cannot verify existing")
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(sa), sa))
	require.True(t, metav1.IsControlledBy(sa, w))
	_, err := Reconcile(ctx, c, w, telemetry.DefaultTelemetryRuntimeConfig())
	require.ErrorContains(t, err, "cannot verify existing")
	require.True(t, apierrors.IsNotFound(c.Get(ctx, client.ObjectKeyFromObject(sa), sa)))
	require.NoError(t, reconcileInstances(ctx, c, w, nil))
}

func TestSupportBundleLeavesBetaInfrastructureAccountAlone(t *testing.T) {
	ctx := t.Context()
	c, w := serviceFixture(t)
	sa := supportbundle.ServiceAccount(w)
	sa.Labels = nil
	require.NoError(t, ctrl.SetControllerReference(w, sa, c.Scheme()))
	require.NoError(t, c.Create(ctx, sa))
	require.False(t, managedBySupportBundle(w, sa, true))
	_, err := deleteSupportBundle(ctx, c, w, true)
	require.NoError(t, err)
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(sa), sa))
	require.True(t, legacyInstallationOwner(sa, w))
}

func TestRetiredClickHouseKeepsServiceAccount(t *testing.T) {
	ctx := t.Context()
	c, w := serviceFixture(t)
	ch := v2.ClickHouseSpec{ManagedClickHouse: &v2.ManagedClickHouseSpec{Name: "analytics", Namespace: w.Namespace}}
	w.Spec.ClickHouse["analytics"] = ch
	require.NoError(t, c.Update(ctx, w))
	require.NoError(t, reconcileInstances(ctx, c, w, &manifest.Manifest{}))
	delete(w.Spec.ClickHouse, "analytics")
	require.NoError(t, c.Update(ctx, w))
	require.NoError(t, reconcileInstances(ctx, c, w, &manifest.Manifest{}))
	ch.ManagedClickHouse.ServiceAccount.ServiceAccountName = "other"
	w.Spec.ClickHouse["analytics"] = ch
	require.NoError(t, c.Update(ctx, w))
	require.ErrorContains(t, reconcileInstances(ctx, c, w, &manifest.Manifest{}), "cannot change serviceAccountName")
	live := &v2.ClickHouseInstance{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: w.Namespace, Name: "analytics"}, live))
	require.Equal(t, v2.InstanceRetired, live.Spec.Phase)
	require.Empty(t, live.Spec.Managed.ServiceAccount.ServiceAccountName)
}

func TestReattachChecksServiceAccountsBeforeTransfer(t *testing.T) {
	ctx := t.Context()
	c, w := serviceFixture(t)
	require.NoError(t, reconcileInstances(ctx, c, w, &manifest.Manifest{}))
	require.NoError(t, CheckInstanceDeletion(ctx, c, w))
	require.NoError(t, c.Delete(ctx, w))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(w), w))
	_, err := releaseInstances(ctx, c, w)
	require.NoError(t, err)
	for id := range registeredInstances(w) {
		_, err = runService(t, c, w, id)
		require.NoError(t, err)
	}
	done, err := releaseInstances(ctx, c, w)
	require.NoError(t, err)
	require.True(t, done)
	next := recreateInstallation(t, c, w)
	for _, sa := range []*v2.ManagedServiceAccountSpec{
		&next.Spec.ClickHouse["default"].ManagedClickHouse.ServiceAccount,
		&next.Spec.Kafka.ManagedKafka.ServiceAccount,
	} {
		sa.ServiceAccountName = "other"
		require.ErrorContains(t, CheckReattachment(ctx, c, c.Scheme(), next), "cannot change serviceAccountName")
		sa.ServiceAccountName = ""
		sa.Create = ptr.To(false)
		require.ErrorContains(t, reconcileInstances(ctx, c, next, nil), "cannot change serviceAccountName or create")
		require.Empty(t, registeredInstances(next))
		sa.Create = ptr.To(true)
		sa.Annotations = map[string]string{"example.com/role": "new"}
		require.NoError(t, CheckReattachment(ctx, c, c.Scheme(), next))
	}
}
