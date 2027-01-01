package reconciler

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/pkg/wandb/manifest"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestInstanceSummaryBetaRegistrationAndRecovery(t *testing.T) {
	ctx := t.Context()
	c, w := serviceFixture(t)
	require.NoError(t, json.Unmarshal([]byte(`{
 "mysqlStatus":{"default":{"ready":true,"state":"Healthy","connection":{"url":{"name":"legacy","key":"url"}}}},
 "objectStoreStatus":{"default":{"ready":true,"connection":{"bucket":{"valueFrom":{"secretKeyRef":{"name":"store","key":"Bucket"}}}}}},
 "kafkaStatus":{"ready":true,"state":"Healthy"}
 }`), &w.Status))
	require.NoError(t, c.Status().Update(ctx, w))
	require.NotNil(t, w.Status.MySQLStatus["default"].LegacyConnection)
	require.NotNil(t, w.Status.ObjectStoreStatus["default"].LegacyConnection)
	require.ErrorContains(t, CheckInstanceDeletion(ctx, c, w), "registration")
	require.NoError(t, reconcileInstances(ctx, c, w, nil))
	require.Len(t, registeredInstances(w), 4)
	for _, s := range registeredInstances(w) {
		require.NotEmpty(t, s.Ref.UID)
		require.False(t, s.Ready)
		require.Nil(t, s.ConnectionSecretRef)
		require.Nil(t, s.LegacyConnection)
	}
	const id = "MySQLInstance/default"
	obj, err := runService(t, c, w, id)
	require.NoError(t, err)
	// Simulate a restart between creating the child and persisting its UID.
	s := summaryFor(w, id)
	s.Ref.UID = ""
	s.Ref.CreationID = "foreign"
	setSummary(w, id, s)
	require.NoError(t, c.Status().Update(ctx, w))
	require.ErrorContains(t, reconcileInstances(ctx, c, w, nil), "cannot take over")
	s.Ref.CreationID = obj.GetAnnotations()[creationID]
	setSummary(w, id, s)
	require.NoError(t, c.Status().Update(ctx, w))
	require.NoError(t, reconcileInstances(ctx, c, w, nil))
	s = summaryFor(w, id)
	require.Equal(t, obj.GetUID(), s.Ref.UID)
	require.Empty(t, s.Ref.CreationID)

	s.Release = v2.PurgeOnDelete
	s.Purged = true
	setSummary(w, id, s)
	obj.Inputs.Configured = true
	obj.State.Ready = true
	obj.State.State = "Healthy"
	obj.State.ConnectionSecretRef = &corev1.LocalObjectReference{Name: "db-connection"}
	require.NoError(t, projectInstance(ctx, c, w, obj))
	got := summaryFor(w, id)
	require.True(t, got.Ready)
	require.Equal(t, s.Ref, got.Ref)
	require.Equal(t, s.Release, got.Release)
	require.Equal(t, s.OnDelete, got.OnDelete)
	require.True(t, got.Purged)
	require.Equal(t, "db-connection", got.ConnectionSecretRef.Name)
	b, err := json.Marshal(w.Status)
	require.NoError(t, err)
	for _, field := range []string{"redisInstances", "infraInstances"} {
		require.NotContains(t, string(b), `"`+field+`":`)
	}
	b, err = json.Marshal(got)
	require.NoError(t, err)
	for _, field := range []string{"connection", "resources", "conditions"} {
		require.NotContains(t, string(b), `"`+field+`":`)
	}
	obj.SetGeneration(obj.GetGeneration() + 1)
	require.NoError(t, projectInstance(ctx, c, w, obj))
	got = summaryFor(w, id)
	require.False(t, got.Ready)
	require.Nil(t, got.ConnectionSecretRef)
	require.Equal(t, s.Ref, got.Ref)
	require.Equal(t, s.Release, got.Release)
	require.True(t, got.Purged)
}

func TestInstanceSummaryRetiredKey(t *testing.T) {
	ctx := t.Context()
	c, w := serviceFixture(t)
	w.Spec.ClickHouse = nil
	w.Spec.ObjectStore = nil
	w.Spec.Kafka.ManagedKafka = nil
	w.Spec.MySQL["analytics"] = v2.MySQLSpec{ManagedMysql: &v2.ManagedMysqlSpec{Name: "analytics", Namespace: w.Namespace, ManagedInfraSpec: v2.ManagedInfraSpec{RetentionPolicy: &v2.RetentionPolicy{OnDelete: v2.PurgeOnDelete}}}}
	require.NoError(t, c.Update(ctx, w))
	require.NoError(t, reconcileInstances(ctx, c, w, &manifest.Manifest{}))
	for id := range registeredInstances(w) {
		_, err := runService(t, c, w, id)
		require.NoError(t, err)
	}
	old := w.Status.MySQLStatus["analytics"]
	old.Ready = true
	old.ConnectionSecretRef = &corev1.LocalObjectReference{Name: "analytics-connection"}
	w.Status.MySQLStatus["analytics"] = old
	require.NoError(t, c.Status().Update(ctx, w))
	delete(w.Spec.MySQL, "analytics")
	require.NoError(t, c.Update(ctx, w))
	require.NoError(t, reconcileInstances(ctx, c, w, nil))
	retired := w.Status.MySQLStatus["analytics"]
	require.Equal(t, old.Ref, retired.Ref)
	require.False(t, retired.Ready)
	require.Nil(t, retired.ConnectionSecretRef)
	require.Equal(t, v2.PurgeOnDelete, retired.OnDelete)
	resolved, ok := v2.ResolveSummary(w.Status.MySQLStatus, "analytics")
	require.True(t, ok)
	require.Equal(t, w.Status.MySQLStatus["default"], resolved)
	_, ok = v2.ResolveSummary(map[string]v2.InstanceSummary{"default": retired}, "")
	require.False(t, ok)
	require.NoError(t, CheckInstanceDeletion(ctx, c, w))
	require.NoError(t, c.Delete(ctx, w))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(w), w))
	_, err := releaseInstances(ctx, c, w)
	require.NoError(t, err)
	require.Equal(t, v2.PurgeOnDelete, w.Status.MySQLStatus["analytics"].Release)
	require.Equal(t, v2.DetachOnDelete, w.Status.MySQLStatus["default"].Release)
}
