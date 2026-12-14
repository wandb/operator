package reconciler

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"time"

	v2 "github.com/wandb/operator/api/v2"
	externalch "github.com/wandb/operator/internal/controller/infra/external/clickhouse"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity/keeper"
	"github.com/wandb/operator/pkg/utils"
	chk "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse-keeper.altinity.com/v1"
	chi "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse.altinity.com/v1"
	altinitytypes "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/common/types"
	"github.com/wandb/operator/pkg/wandb/manifest"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type clickHouseService struct{ *v2.ClickHouseInstance }

func ReconcileClickHouse(ctx context.Context, c client.Client, obj *v2.ClickHouseInstance) (time.Duration, error) {
	return reconcileService(ctx, c, clickHouseService{obj}, planClickHouse)
}

func planClickHouse(w *v2.WeightsAndBiases, key string, m *manifest.Manifest) (Instance, bool) {
	sp, ok := w.Spec.ClickHouse[key]
	if !ok {
		return Instance{}, false
	}

	managed := sp.ManagedClickHouse
	name, ns, infra := altinity.DefaultSpecName(w.Name, key), w.Namespace, v2.ManagedInfraSpec{}
	if managed != nil {
		name, ns, infra = managed.Name, managed.Namespace, managed.ManagedInfraSpec
	}
	cfg, _ := infraSizingConfig(m.Clickhouse, key)
	keeper, _ := infraSizingConfig(m.ClickhouseKeeper, key)
	images := map[string]manifest.ImageRef{"server": cfg.Images["server"], "keeper": keeper.Images["keeper"]}
	obj := &v2.ClickHouseInstance{Spec: v2.ClickHouseInstanceSpec{Managed: managed.DeepCopy()}}
	return plannedInstance(w, clickHouseService{obj}.instance(), key, name, ns, infra, images, clickHouseObjectStoreInstance), true
}

func (s clickHouseService) instance() Instance {
	return Instance{
		Object:     s.ClickHouseInstance,
		Kind:       "ClickHouseInstance",
		Inputs:     &s.Spec.InstanceInputs,
		State:      &s.Status.InstanceStatus,
		Connection: s.Status.Connection,
		managed:    s.Spec.Managed != nil,
	}
}

func (s clickHouseService) validAddress() bool {
	spec := s.Spec.Managed
	if spec == nil {
		return s.Namespace == s.Spec.InstallationNamespace
	}
	return spec.Name == s.Name && spec.Namespace == s.Namespace
}

func (s clickHouseService) inventory(_ *v2.WeightsAndBiases) serviceInventory {
	obj := s.ClickHouseInstance
	var inv serviceInventory
	if obj.Spec.Managed == nil {
		inv.add(&corev1.Secret{}, externalch.ConnectionSecretNameFor(obj.Spec.Key))
		return inv
	}
	inv.root(&chi.ClickHouseInstallation{}, obj.Name)
	k := &chk.ClickHouseKeeperInstallation{}
	inv.root(k, altinity.KeeperNsName(obj.Spec.Managed).Name).beforeDelete = func(ctx context.Context, c client.Client) (bool, error) {
		return s.stopKeeper(ctx, c, k)
	}
	sa := obj.Spec.Managed.ServiceAccount
	if sa.Create == nil || *sa.Create {
		inv.add(&corev1.ServiceAccount{}, cmp.Or(sa.ServiceAccountName, obj.Name))
	}
	inv.add(&corev1.Secret{}, altinity.CreateNsNameBuilder(client.ObjectKeyFromObject(obj)).ConnectionName())
	return inv
}

func (s clickHouseService) provision(ctx context.Context, c client.Client, w *v2.WeightsAndBiases) error {
	obj := s.ClickHouseInstance
	key := obj.Spec.Key
	nn := client.ObjectKeyFromObject(obj)
	old := obj.Status.Conditions
	gen := obj.Generation

	if obj.Spec.Managed == nil {
		conn := w.Spec.ClickHouse[key].ExternalClickHouse
		if conn == nil {
			return fmt.Errorf("missing external ClickHouse configuration for %s", key)
		}
		cond := externalch.WriteState(ctx, c, obj, key, conn)
		cond, output := externalch.ReadState(ctx, c, w, key, cond)
		if output != nil {
			obj.Status.Connection = *output
		}
		externalStatus(&obj.Status.InstanceStatus, obj.Generation, cond, output != nil)
		return nil
	}
	cfg := instanceConfig(obj.Spec.Images)
	m := manifest.Manifest{Clickhouse: cfg, ClickhouseKeeper: cfg}
	cond := managedClickHouseWriteState(ctx, c, obj, w, obj.Spec.Managed, m)
	observed, conn := altinity.ReadState(ctx, c, nn, obj)
	cond = append(cond, observed...)
	cond = append(cond, keeper.ReadState(ctx, c, altinity.KeeperNsName(obj.Spec.Managed))...)
	status, _, _ := altinity.ComputeStatus(ctx, true, old, cond, utils.Coalesce(conn, &obj.Status.Connection), gen)
	obj.Status.WBInfraStatus = status.WBInfraStatus
	obj.Status.Connection = status.Connection
	obj.Status.Ready = obj.Status.Ready && conn != nil
	return nil
}

// Keeper can finish an in-flight reconcile after its CR is gone, briefly
// recreating the StatefulSet and allocating a new, untracked claim. Wait for
// the provider to acknowledge a stopped generation before deleting the root.
func (s clickHouseService) stopKeeper(ctx context.Context, c client.Client, k *chk.ClickHouseKeeperInstallation) (bool, error) {
	if !k.Spec.Stop.IsTrue() {
		before := k.DeepCopy()
		k.Spec.Stop = altinitytypes.NewStringBool(true)
		return false, c.Patch(ctx, k, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
	}
	if k.Status == nil || k.Status.Status != chk.StatusCompleted {
		return false, nil
	}
	applied := k.Status.NormalizedCRCompleted
	if applied == nil || applied.Generation != k.Generation || !applied.Spec.Stop.IsTrue() {
		return false, nil
	}
	for id, uid := range s.Status.Resources {
		name, ok := strings.CutPrefix(id, "StatefulSet/")
		if !ok {
			continue
		}
		sts := &appsv1.StatefulSet{}
		err := c.Get(ctx, client.ObjectKey{Namespace: s.Namespace, Name: name}, sts)
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return false, err
		}
		if !soleOwner(sts, k.UID) {
			continue
		}
		if sts.UID != uid || sts.Spec.Replicas == nil || *sts.Spec.Replicas != 0 || sts.Status.Replicas != 0 {
			return false, nil
		}
	}
	return true, nil
}
