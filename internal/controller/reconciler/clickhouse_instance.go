package reconciler

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	externalch "github.com/wandb/operator/internal/controller/infra/external/clickhouse"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity/keeper"
	chk "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse-keeper.altinity.com/v1"
	chi "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse.altinity.com/v1"
	altinitytypes "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/common/types"
	"github.com/wandb/operator/pkg/wandb/manifest"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func ReconcileClickHouse(ctx context.Context, c client.Client, obj *v2.ClickHouseInstance, storage client.Reader, recorder record.EventRecorder) (time.Duration, error) {
	if !obj.DeletionTimestamp.IsZero() || obj.Status.Released != "" || obj.Spec.Phase == "" || obj.Spec.Phase == v2.InstanceRetired {
		return 0, nil
	}
	if !validInstanceBinding(obj) {
		return 0, fmt.Errorf("invalid ClickHouse binding for %s", client.ObjectKeyFromObject(obj))
	}
	before := obj.Status.DeepCopy()
	if obj.Status.Resources == nil {
		obj.Status.Resources = map[string]types.UID{}
	}
	resources := &serviceClient{Client: c, owner: obj, state: &obj.Status}
	var delay time.Duration
	var err error
	switch obj.Spec.Phase {
	case v2.InstanceAdoptBeta:
		if !obj.Status.Adopted {
			err = adoptInstance(ctx, resources, obj, clickHouseInventory(obj))
		}
	case v2.InstanceDetach:
		err = detachInstance(ctx, c, obj, &obj.Status)
	case v2.InstancePurge:
		delay, err = purgeInstance(ctx, resources, obj, clickHouseInventory(obj))
	case v2.InstanceActive:
		if obj.Spec.Configured {
			delay, err = syncClickHouse(ctx, resources, obj, storage, recorder)
		}
	default:
		return 0, fmt.Errorf("unknown ClickHouse phase %q", obj.Spec.Phase)
	}
	return finishInstance(ctx, c, obj, &obj.Status, before, delay, err)
}

func planClickHouse(w *v2.WeightsAndBiases, key string, m *manifest.Manifest) (Instance, bool) {
	sp, ok := w.Spec.ClickHouse[key]
	if !ok {
		return Instance{}, false
	}

	managed := sp.ManagedClickHouse.DeepCopy()
	obj := &v2.ClickHouseInstance{Spec: v2.ClickHouseInstanceSpec{Managed: managed}}
	if managed == nil {
		return plannedInstance(w, InstanceFor(obj), key, altinity.DefaultSpecName(w.Name, key), w.Namespace, v2.ManagedInfraSpec{}, ""), true
	}

	plan := plannedInstance(w, InstanceFor(obj), key, managed.Name, managed.Namespace, managed.ManagedInfraSpec, clickHouseObjectStoreInstance)
	managed.Affinity = w.GetAffinity(managed.ManagedInfraSpec).DeepCopy()
	if tolerations := w.GetTolerations(managed.ManagedInfraSpec); tolerations != nil {
		resolved := slices.Clone(*tolerations)
		managed.Tolerations = &resolved
	}
	obj.Spec.ImagePullSecrets = slices.Clone(w.Spec.Global.ImagePullSecrets)
	server, _ := infraSizingConfig(m.Clickhouse, key)
	coord, _ := infraSizingConfig(m.ClickhouseKeeper, key)
	obj.Spec.Images = map[string]string{
		"server": altinity.ClickHouseImage(server.Images["server"], w.Spec.Global.ImageRegistry),
		"keeper": keeper.KeeperImage(coord.Images["keeper"], w.Spec.Global.ImageRegistry),
	}
	return plan, true
}

func clickHouseInventory(obj *v2.ClickHouseInstance) serviceInventory {
	var inv serviceInventory
	if obj.Spec.Managed == nil {
		inv.add(&corev1.Secret{}, externalch.ConnectionSecretNameFor(obj.Spec.Key))
		inv.add(&corev1.Secret{}, inputSecretName(obj))
		return inv
	}
	inv.root(&chi.ClickHouseInstallation{}, obj.Name)
	k := &chk.ClickHouseKeeperInstallation{}
	inv.root(k, altinity.KeeperNsName(obj.Spec.Managed).Name).beforeDelete = func(ctx context.Context, c client.Client) (bool, error) {
		return stopKeeper(ctx, c, obj, k)
	}
	inv.addInfraAccount(obj.Spec.Managed.Keeper.ServiceAccount, altinity.KeeperNsName(obj.Spec.Managed).Name)
	sa := obj.Spec.Managed.ServiceAccount
	if sa.Create == nil || *sa.Create {
		inv.add(&corev1.ServiceAccount{}, cmp.Or(sa.ServiceAccountName, obj.Name))
	}
	inv.add(&corev1.Secret{}, storeInputName(obj))
	inv.add(&corev1.Secret{}, altinity.CreateNsNameBuilder(client.ObjectKeyFromObject(obj)).ConnectionName())
	return inv
}

func syncClickHouse(ctx context.Context, c *serviceClient, obj *v2.ClickHouseInstance, storage client.Reader, recorder record.EventRecorder) (time.Duration, error) {
	if err := c.allow(clickHouseInventory(obj)); err != nil {
		return 0, err
	}
	obj.Status.ConnectionSecretRef = nil
	if obj.Spec.Managed == nil {
		if len(obj.Spec.External) == 0 {
			return 0, fmt.Errorf("missing external ClickHouse settings for %s", obj.Spec.Key)
		}
		cond := externalch.WriteState(ctx, c, obj)
		cond, output := externalch.ReadState(ctx, c, obj, cond)
		if output != nil && !meta.IsStatusConditionFalse(cond, common.ReconciledType) {
			obj.Status.ConnectionSecretRef = connectionSecretRef(output.URL)
		}
		externalStatus(&obj.Status, obj.Generation, cond, obj.Status.ConnectionSecretRef != nil)
	} else {
		store, err := instanceObjectStore(ctx, c, obj.Spec.InstanceInputs)
		if err != nil {
			return 0, err
		}
		if store == nil {
			obj.Status.State, obj.Status.Ready = common.PendingState, false
			return 5 * time.Second, nil
		}
		connection, err := localStoreConnection(ctx, c, store)
		if err != nil {
			return 0, err
		}
		if err := c.reconcileInfraAccount(ctx, obj.Spec.Managed.Keeper.ServiceAccount, altinity.KeeperNsName(obj.Spec.Managed).Name); err != nil {
			return 0, err
		}
		cond := managedClickHouseWriteState(ctx, c, obj, connection, store.Spec.Managed != nil)
		if meta.IsStatusConditionFalse(cond, common.ReconciledType) {
			// Invalid names fail before observation. Old readiness would produce a spurious connection warning.
			_, events, _ := altinity.ComputeStatus(ctx, true, nil, cond, obj.Generation)
			recordInstanceEvents(recorder, obj, events)
			obj.Status.Conditions = common.ComputeConditionUpdates(obj.Status.Conditions, cond, obj.Generation, common.DefaultConditionExpiry)
			obj.Status.State, obj.Status.Ready = common.ErrorState, false
			return 5 * time.Second, nil
		}
		observed, conn := altinity.ReadState(ctx, c, obj)
		cond = append(cond, observed...)
		cond = append(cond, keeper.ReadState(ctx, c, altinity.KeeperNsName(obj.Spec.Managed))...)
		status, events, _ := altinity.ComputeStatus(ctx, true, obj.Status.Conditions, cond, obj.Generation)
		recordInstanceEvents(recorder, obj, events)
		obj.Status.WBInfraStatus = status
		if conn != nil {
			obj.Status.ConnectionSecretRef = connectionSecretRef(conn.URL)
		}
		obj.Status.Ready = status.Ready && obj.Status.ConnectionSecretRef != nil
		if err := c.observeStorage(ctx, storage, obj.Spec.InstanceInputs); err != nil {
			return 0, err
		}
	}
	if !obj.Status.Ready {
		return 5 * time.Second, nil
	}
	return time.Minute, c.retireInfraAccounts(ctx)
}

// Keeper can finish an in-flight reconcile after its CR is gone, briefly
// recreating the StatefulSet and allocating a new, untracked claim. Wait for
// the provider to acknowledge a stopped generation before deleting the root.
func stopKeeper(ctx context.Context, c client.Client, obj *v2.ClickHouseInstance, k *chk.ClickHouseKeeperInstallation) (bool, error) {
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
	for id, uid := range obj.Status.Resources {
		name, ok := strings.CutPrefix(id, "StatefulSet/")
		if !ok {
			continue
		}
		sts := &appsv1.StatefulSet{}
		err := c.Get(ctx, client.ObjectKey{Namespace: obj.Namespace, Name: name}, sts)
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
