package reconciler_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	v1 "github.com/wandb/operator/api/v1"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/reconciler"
	webhook "github.com/wandb/operator/internal/webhook/v2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestV1BucketRegionThroughFirstBroker(t *testing.T) {
	ctx := t.Context()
	c, w := reconciler.ServiceFixture(t)
	src := &v1.WeightsAndBiases{
		ObjectMeta: metav1.ObjectMeta{Name: w.Name, Namespace: w.Namespace},
		Spec: v1.WeightsAndBiasesSpec{Values: v1.Object{Object: map[string]any{
			"global": map[string]any{
				"host":       "https://wandb.example.com",
				"bucket":     map[string]any{"name": "files", "provider": "s3"},
				"redis":      map[string]any{"host": "redis.external", "port": int64(6379)},
				"clickhouse": map[string]any{"host": "external", "port": int64(8123), "database": "weave", "user": "weave"},
			},
			"app":     map[string]any{"image": map[string]any{"tag": "0.83.1"}},
			"ingress": map[string]any{"class": "nginx"},
		}}},
	}
	converted := &v2.WeightsAndBiases{}
	require.NoError(t, src.ConvertTo(converted))
	w.Spec, w.Annotations = converted.Spec, converted.Annotations
	w.Finalizers = []string{"finalizer.app.wandb.com"}
	require.NoError(t, c.Update(ctx, w))
	require.Nil(t, w.Spec.Kafka.ManagedKafka)
	err := reconciler.HandoffV1(ctx, c, c, w)
	require.ErrorContains(t, err, "spec.objectStore.default.externalObjectStore.region")
	require.Equal(t, []string{"finalizer.app.wandb.com"}, w.Finalizers)

	d, v := webhook.WeightsAndBiasesCustomDefaulter{}, webhook.WeightsAndBiasesCustomValidator{}
	before := w.DeepCopy()
	w.Spec.ObjectStore["default"].ExternalObjectStore.Region = v2.LiteralValue("eu-west-1")
	require.NoError(t, d.Default(ctx, w))
	_, err = v.ValidateUpdate(ctx, before, w)
	require.NoError(t, err)
	require.NotNil(t, w.Spec.Kafka.ManagedKafka)
	require.NoError(t, c.Update(ctx, w))
	before = w.DeepCopy()
	require.NoError(t, reconciler.HandoffV1(ctx, c, c, w))
	require.Equal(t, []string{reconciler.CleanupFinalizer}, w.Finalizers)
	_, err = v.ValidateUpdate(ctx, before, w)
	require.NoError(t, err)
	before = w.DeepCopy()
	_, err = reconciler.MigrateLegacyAnnotations(ctx, c, w)
	require.NoError(t, err)
	require.NoError(t, d.Default(ctx, w))
	_, err = v.ValidateUpdate(ctx, before, w)
	require.NoError(t, err)
	require.NotContains(t, w.Annotations, v1.BucketPendingAnnotation)
	changed := w.DeepCopy()
	changed.Spec.ObjectStore["default"].ExternalObjectStore.Region = v2.LiteralValue("us-east-1")
	_, err = v.ValidateUpdate(ctx, w, changed)
	require.ErrorContains(t, err, "object store is immutable")

	broker := reconciler.ReconcileStoreAndBroker(t, c, w)
	require.NotNil(t, broker.State.ConnectionSecretRef, "%v", broker.State.Conditions)
	config := &corev1.ConfigMap{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: w.Namespace, Name: broker.GetName() + "-config"}, config))
	require.Contains(t, config.Data["bufstream.yaml"], "region: eu-west-1")
}
