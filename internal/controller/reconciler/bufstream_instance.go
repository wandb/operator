package reconciler

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/controller/infra/managed/kafka/bufstream"
	"github.com/wandb/operator/internal/controller/infra/objectstore"
	"github.com/wandb/operator/pkg/utils"
	"github.com/wandb/operator/pkg/wandb/manifest"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func ReconcileBufstream(ctx context.Context, c client.Client, obj *v2.BufstreamInstance, storage client.Reader, recorder record.EventRecorder) (time.Duration, error) {
	if !obj.DeletionTimestamp.IsZero() || obj.Status.Released != "" || obj.Spec.Phase == "" || obj.Spec.Phase == v2.InstanceRetired {
		return 0, nil
	}
	if !validInstanceBinding(obj) {
		return 0, fmt.Errorf("invalid Bufstream binding for %s", client.ObjectKeyFromObject(obj))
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
			err = adoptInstance(ctx, resources, obj, bufstreamInventory(obj))
		}
	case v2.InstanceDetach:
		err = detachInstance(ctx, c, obj, &obj.Status)
	case v2.InstancePurge:
		delay, err = purgeInstance(ctx, resources, obj, bufstreamInventory(obj))
	case v2.InstanceActive:
		if obj.Spec.Configured {
			delay, err = syncBufstream(ctx, resources, obj, storage, recorder)
		}
	default:
		return 0, fmt.Errorf("unknown Bufstream phase %q", obj.Spec.Phase)
	}
	return finishInstance(ctx, c, obj, &obj.Status, before, delay, err)
}

func planBufstream(w *v2.WeightsAndBiases, key string, m *manifest.Manifest) (Instance, bool) {
	k := w.Spec.Kafka.ManagedKafka
	if k == nil || key != v2.DefaultInstanceName {
		return Instance{}, false
	}
	obj := &v2.BufstreamInstance{Spec: v2.BufstreamInstanceSpec{Managed: k.DeepCopy()}}
	plan := plannedInstance(w, InstanceFor(obj), key, k.Name, k.Namespace, k.ManagedInfraSpec, BufstreamObjectStoreKey)
	obj.Spec.Managed.Affinity = w.GetAffinity(k.ManagedInfraSpec).DeepCopy()
	if ts := w.GetTolerations(k.ManagedInfraSpec); ts != nil {
		tolerations := slices.Clone(*ts)
		obj.Spec.Managed.Tolerations = &tolerations
	}
	obj.Spec.ImagePullSecrets = slices.Clone(w.Spec.Global.ImagePullSecrets)
	obj.Spec.Images = bufstream.ResolveImages(m.Kafka.Images, w.Spec.Global.ImageRegistry)
	return plan, true
}

func bufstreamInventory(obj *v2.BufstreamInstance) serviceInventory {
	var inv serviceInventory
	n := bufstream.CreateNsNameBuilder(client.ObjectKeyFromObject(obj))
	inv.root(&v2.Application{}, n.BufstreamName())
	inv.root(&v2.Application{}, n.EtcdName())
	// The Application finalizer deletes its workload. Check the edge before
	// initiating purge and wait for each workload to disappear.
	inv.add(&appsv1.Deployment{}, n.BufstreamName()).parent = "Application/" + n.BufstreamName()
	inv.add(&appsv1.StatefulSet{}, n.EtcdName()).parent = "Application/" + n.EtcdName()
	inv.add(&corev1.Secret{}, n.CredentialsName())
	inv.add(&corev1.ConfigMap{}, n.ConfigMapName())
	if utils.IsOpenShift() {
		inv.add(&rbacv1.RoleBinding{}, n.SccRoleBindingName())
	}
	sa := obj.Spec.Managed.ServiceAccount
	if sa.Create == nil || *sa.Create {
		inv.add(&corev1.ServiceAccount{}, cmp.Or(sa.ServiceAccountName, obj.Name))
	}
	inv.add(&corev1.Secret{}, n.ConnectionName())
	inv.add(&corev1.Secret{}, storeInputName(obj))
	return inv
}

func syncBufstream(ctx context.Context, c *serviceClient, obj *v2.BufstreamInstance, storage client.Reader, recorder record.EventRecorder) (time.Duration, error) {
	if err := c.allow(bufstreamInventory(obj)); err != nil {
		return 0, err
	}
	obj.Status.ConnectionSecretRef = nil
	store, err := instanceObjectStore(ctx, c, obj.Spec.InstanceInputs)
	if err != nil {
		return 0, err
	}
	if store == nil {
		obj.Status.State, obj.Status.Ready = common.PendingState, false
		return 5 * time.Second, nil
	}
	if err := checkNewBufstreamWorkloads(ctx, c, obj); err != nil {
		return 0, err
	}
	connection, err := localStoreConnection(ctx, c, store)
	if err != nil {
		return 0, err
	}
	// Beta brokers used us-east-1 when the spec omitted the region. Never
	// mask an empty value from an explicitly configured Secret.
	if _, configured := store.Spec.External["Region"]; obj.Status.Adopted && !configured &&
		string(connection.Data["Provider"]) == string(v2.ObjectStoreProviderS3) && len(connection.Data["Host"]) == 0 && len(connection.Data["Region"]) == 0 {
		connection = connection.DeepCopy()
		connection.Data["Region"] = []byte(objectstore.DefaultRegion)
	}
	cond := bufstream.WriteInstance(ctx, c, obj, connection)
	if meta.IsStatusConditionFalse(cond, common.ReconciledType) {
		obj.Status.Conditions = common.ComputeConditionUpdates(obj.Status.Conditions, cond, obj.Generation, common.DefaultConditionExpiry)
		obj.Status.State, obj.Status.Ready = common.ErrorState, false
		return 5 * time.Second, nil
	}
	observed, conn := bufstream.ReadState(ctx, c, obj)
	status, events, _ := bufstream.ComputeStatus(ctx, true, obj.Status.Conditions, append(cond, observed...), obj.Generation)
	recordInstanceEvents(recorder, obj, events)
	obj.Status.WBInfraStatus = status
	if conn != nil {
		obj.Status.ConnectionSecretRef = connectionSecretRef(conn.URL)
	}
	obj.Status.Ready = status.Ready && obj.Status.ConnectionSecretRef != nil
	if err := c.observeStorage(ctx, storage, obj.Spec.InstanceInputs); err != nil {
		return 0, err
	}
	if !obj.Status.Ready {
		return 5 * time.Second, nil
	}
	return time.Minute, nil
}

// A new Application can adopt an existing workload, and a new StatefulSet
// can reuse unrelated volumes by name. Reject collisions before creating either.
func checkNewBufstreamWorkloads(ctx context.Context, c *serviceClient, obj *v2.BufstreamInstance) error {
	n := bufstream.CreateNsNameBuilder(client.ObjectKeyFromObject(obj))
	for _, key := range []client.ObjectKey{n.BufstreamNsName(), n.EtcdNsName()} {
		if obj.Status.Resources["Application/"+key.Name] != "" {
			continue
		}
		// Recover an owned Application if its create succeeded but status was lost.
		if err := c.Get(ctx, key, &v2.Application{}); err == nil {
			continue
		} else if !apierrors.IsNotFound(err) {
			return err
		}
		if key == n.BufstreamNsName() {
			if err := requireVacant(ctx, c.Client, key, &appsv1.Deployment{}); err != nil {
				return err
			}
			continue
		}
		if err := requireVacant(ctx, c.Client, key, &appsv1.StatefulSet{}); err != nil {
			return err
		}
		for ordinal := range bufstream.EtcdReplicas {
			claim := client.ObjectKey{Namespace: key.Namespace, Name: bufstream.EtcdDataVolumeName + "-" + n.EtcdPodName(ordinal)}
			if err := requireVacant(ctx, c.Client, claim, &corev1.PersistentVolumeClaim{}); err != nil {
				return err
			}
		}
	}
	return nil
}

func requireVacant(ctx context.Context, c client.Reader, key client.ObjectKey, obj client.Object) error {
	if err := c.Get(ctx, key, obj); err != nil {
		return client.IgnoreNotFound(err)
	}
	return fmt.Errorf("cannot reuse existing %T %s for Bufstream", obj, key)
}
