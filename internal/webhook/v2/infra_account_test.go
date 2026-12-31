package v2

import (
	"testing"

	"github.com/stretchr/testify/require"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/observability/supportbundle"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestInfraServiceAccountAdmission(t *testing.T) {
	d := WeightsAndBiasesCustomDefaulter{}
	v := WeightsAndBiasesCustomValidator{}
	base := &v2.WeightsAndBiases{ObjectMeta: metav1.ObjectMeta{Name: "example", Namespace: "default"}}
	base.Spec.Wandb = v2.WandbAppSpec{Hostname: "https://wandb.example.com", Version: testPinnedVersion}
	base.Spec.SupportBundle.Enabled = ptr.To(true)
	base.Spec.ClickHouse = map[string]v2.ClickHouseSpec{"default": {}, "analytics": {}}
	require.NoError(t, d.Default(t.Context(), base))

	for path, account := range map[string]func(*v2.WeightsAndBiases) *v2.ManagedServiceAccountSpec{
		"spec.clickhouse[analytics].managedClickhouse.serviceAccount": func(w *v2.WeightsAndBiases) *v2.ManagedServiceAccountSpec {
			return &w.Spec.ClickHouse["analytics"].ManagedClickHouse.ServiceAccount
		},
		"spec.kafka.managedKafka.serviceAccount": func(w *v2.WeightsAndBiases) *v2.ManagedServiceAccountSpec {
			return &w.Spec.Kafka.ManagedKafka.ServiceAccount
		},
	} {
		t.Run(path, func(t *testing.T) {
			ctx := t.Context()
			// Stored beta objects can omit both fields even though the update is defaulted.
			legacy := base.DeepCopy()
			*account(legacy) = v2.ManagedServiceAccountSpec{}
			_, err := v.ValidateUpdate(ctx, legacy, base)
			require.NoError(t, err)
			changed := base.DeepCopy()
			account(changed).ServiceAccountName = "renamed"
			_, err = v.ValidateUpdate(ctx, legacy, changed)
			require.ErrorContains(t, err, path+".serviceAccountName")
			changed = base.DeepCopy()
			account(changed).Create = ptr.To(false)
			_, err = v.ValidateUpdate(ctx, legacy, changed)
			require.ErrorContains(t, err, path+".create")

			for mode, create := range map[string]bool{"operator": true, "supplied": false} {
				t.Run(mode, func(t *testing.T) {
					old := base.DeepCopy()
					*account(old) = v2.ManagedServiceAccountSpec{Create: ptr.To(create), ServiceAccountName: "custom"}
					_, err := v.ValidateCreate(ctx, old)
					require.NoError(t, err)

					next := old.DeepCopy()
					account(next).ServiceAccountName = "renamed"
					_, err = v.ValidateUpdate(ctx, old, next)
					require.ErrorContains(t, err, path+".serviceAccountName")

					next = old.DeepCopy()
					account(next).Create = ptr.To(!create)
					_, err = v.ValidateUpdate(ctx, old, next)
					require.ErrorContains(t, err, path+".create")

					next = old.DeepCopy()
					account(next).Annotations = map[string]string{"example.com/role": "new"}
					_, err = v.ValidateUpdate(ctx, old, next)
					require.NoError(t, err)

					reserved := supportbundle.Name(old)
					account(old).ServiceAccountName = reserved
					_, err = v.ValidateCreate(ctx, old)
					require.ErrorContains(t, err, reserved)
					finalizing := old.DeepCopy()
					finalizing.Finalizers = []string{"apps.wandb.com/cleanup"}
					_, err = v.ValidateUpdate(ctx, old, finalizing)
					require.NoError(t, err)

					disabled := old.DeepCopy()
					disabled.Spec.SupportBundle.Enabled = ptr.To(false)
					_, err = v.ValidateCreate(ctx, disabled)
					require.NoError(t, err)
					_, err = v.ValidateUpdate(ctx, disabled, old)
					require.ErrorContains(t, err, reserved)
				})
			}

			other := base.DeepCopy()
			account(other).ServiceAccountName = supportbundle.Name(other)
			other.Spec.ClickHouse["analytics"].ManagedClickHouse.Namespace = "data"
			other.Spec.Kafka.ManagedKafka.Namespace = "data"
			_, err = v.ValidateCreate(ctx, other)
			require.NoError(t, err)
		})
	}
}

func TestServiceAccountAdmissionForReactivatedClickHouse(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, v2.AddToScheme(scheme))
	live := &v2.ClickHouseInstance{ObjectMeta: metav1.ObjectMeta{Name: "analytics", Namespace: "data", UID: "original"}}
	live.Spec.Managed = &v2.ManagedClickHouseSpec{
		Name: live.Name, Namespace: live.Namespace,
		ServiceAccount: v2.ManagedServiceAccountSpec{Create: ptr.To(false), ServiceAccountName: "supplied"},
	}
	v := WeightsAndBiasesCustomValidator{reader: fake.NewClientBuilder().WithScheme(scheme).WithObjects(live).Build()}
	old := &v2.WeightsAndBiases{}
	ref := v2.InstanceReference{Name: live.Name, Namespace: live.Namespace, UID: live.UID}
	old.Status.ClickHouseStatus = map[string]v2.InstanceSummary{"analytics": {Ref: ref}}
	next := old.DeepCopy()
	m := live.Spec.Managed.DeepCopy()
	next.Spec.ClickHouse = map[string]v2.ClickHouseSpec{"analytics": {ManagedClickHouse: m}}
	m.ServiceAccount.Annotations = map[string]string{"example.com/role": "new"}
	require.Empty(t, v.validateInstanceSettings(t.Context(), next, old))
	m.ObjectStorage.Prefix = "other"
	require.ErrorContains(t, v.validateInstanceSettings(t.Context(), next, old).ToAggregate(), "objectStorage.prefix")
	m.ObjectStorage.Prefix = "/clickhouse/"
	next.Spec.ObjectStore = map[string]v2.ObjectStoreSpec{"clickhouse": {}}
	require.ErrorContains(t, v.validateStoreChanges(t.Context(), next, old).ToAggregate(), "ClickHouse's object store is immutable")
	m.ServiceAccount.Create = ptr.To(true)
	require.ErrorContains(t, v.validateInstanceSettings(t.Context(), next, old).ToAggregate(), "serviceAccount.create")
	ref.UID = "replaced"
	old.Status.ClickHouseStatus["analytics"] = v2.InstanceSummary{Ref: ref}
	require.ErrorContains(t, v.validateInstanceSettings(t.Context(), next, old).ToAggregate(), "cannot verify")
}
