package reconciler

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity"
	"github.com/wandb/operator/pkg/wandb/manifest"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ValidateInfraServiceAccounts also reserves supplied identities, since other
// reconcilers can grant permissions without creating the account.
func ValidateInfraServiceAccounts(w *v2.WeightsAndBiases, m *manifest.Manifest) error {
	reserved := map[client.ObjectKey]string{}
	var conflict error
	reserve := func(namespace, name, workload string) {
		if name == "" || conflict != nil {
			return
		}
		key := client.ObjectKey{Namespace: cmp.Or(namespace, w.Namespace), Name: name}
		if other, ok := reserved[key]; ok {
			conflict = fmt.Errorf("service account %s is shared by %s and %s", key, other, workload)
		}
		reserved[key] = workload
	}
	reserveManaged := func(namespace string, account v2.ManagedServiceAccountSpec, fallback, workload string) {
		name := cmp.Or(account.ServiceAccountName, fallback)
		ns := cmp.Or(namespace, w.Namespace)
		if !ptr.Deref(account.Create, true) && ns != w.Namespace && conflict == nil {
			key := client.ObjectKey{Namespace: ns, Name: name}
			conflict = fmt.Errorf("supplied service account %s for %s must be in installation namespace %q", key, workload, w.Namespace)
		}
		reserve(ns, name, workload)
	}
	for key, db := range w.Spec.MySQL {
		if s := db.ManagedMysql; s != nil {
			job := mysqlInitJobKey(w, s)
			reserve(job.Namespace, job.Name, "MySQL init/"+key)
		}
	}
	for key, r := range w.Spec.Redis {
		if s := r.ManagedRedis; s != nil {
			reserveManaged(s.Namespace, s.ServiceAccount, s.Name, "redis/"+key)
		}
	}
	for key, o := range w.Spec.ObjectStore {
		if s := o.ManagedObjectStore; s != nil {
			reserveManaged(s.Namespace, s.ServiceAccount, s.Name, "objectStore/"+key)
		}
	}
	for key, ch := range w.Spec.ClickHouse {
		if s := ch.ManagedClickHouse; s != nil {
			reserveManaged(s.Namespace, s.Keeper.ServiceAccount, altinity.KeeperNsName(s).Name, "keeper/"+key)
			reserve(s.Namespace, cmp.Or(s.ServiceAccount.ServiceAccountName, s.Name), "clickhouse/"+key)
		}
	}
	if s := w.Spec.Kafka.ManagedKafka; s != nil {
		reserve(s.Namespace, cmp.Or(s.ServiceAccount.ServiceAccountName, s.Name), "bufstream")
	}
	reserve(w.Namespace, w.Spec.Wandb.ServiceAccount.ServiceAccountName, "W&B applications")
	reserve(w.Namespace, watchtowerServiceAccountName(w), "Watchtower")
	if m != nil {
		for name, task := range m.Migrations {
			if task.ServiceAccount != nil {
				reserve(w.Namespace, migrationServiceAccountName(w, name, task.ServiceAccount), "migration/"+name)
			}
		}
	}
	return conflict
}

func (inv *serviceInventory) addInfraAccount(account v2.ManagedServiceAccountSpec, fallback string) {
	if ptr.Deref(account.Create, true) {
		inv.add(&corev1.ServiceAccount{}, cmp.Or(account.ServiceAccountName, fallback)).instanceOnly = true
	}
}

func (c *serviceClient) reconcileInfraAccount(ctx context.Context, account v2.ManagedServiceAccountSpec, fallback string) error {
	name := cmp.Or(account.ServiceAccountName, fallback)
	if !ptr.Deref(account.Create, true) {
		installationNS := InstanceFor(c.owner).Inputs.InstallationNamespace
		if installationNS == "" || c.owner.GetNamespace() != installationNS {
			key := client.ObjectKey{Namespace: c.owner.GetNamespace(), Name: name}
			return fmt.Errorf("supplied service account %s must be in installation namespace %q", key, installationNS)
		}
		if c.state.Resources["ServiceAccount/"+name] != "" {
			return fmt.Errorf("service account %q is instance-owned, choose a different supplied account", name)
		}
		return nil
	}
	sa := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: c.owner.GetNamespace()}}
	_, err := ctrl.CreateOrUpdate(ctx, c, sa, func() error {
		reconcileInfraAnnotations(sa, account.Annotations)
		sa.AutomountServiceAccountToken = ptr.To(false)
		return ctrl.SetControllerReference(c.owner, sa, c.Scheme())
	})
	return err
}

// Remember which keys we own so removing an identity annotation also revokes
// it on the account without disturbing annotations injected by the platform.
func reconcileInfraAnnotations(sa *corev1.ServiceAccount, desired map[string]string) {
	const managedKeys = "weightsandbiases.apps.wandb.com/managed-annotation-keys"
	for _, key := range strings.Split(sa.Annotations[managedKeys], ",") {
		delete(sa.Annotations, key)
	}
	delete(sa.Annotations, managedKeys)
	if len(desired) == 0 {
		return
	}
	if sa.Annotations == nil {
		sa.Annotations = make(map[string]string)
	}
	maps.Copy(sa.Annotations, desired)
	sa.Annotations[managedKeys] = strings.Join(slices.Sorted(maps.Keys(desired)), ",")
}

// A rename can reach the instance before the provider rolls its pods. Keep
// previous UIDs in status until both the templates and live pods have moved.
func (c *serviceClient) retireInfraAccounts(ctx context.Context) error {
	for id, uid := range c.state.Resources {
		name, ok := strings.CutPrefix(id, "ServiceAccount/")
		if !ok {
			continue
		}
		if _, current := c.targets[id]; current {
			continue
		}
		if ch, ok := c.owner.(*v2.ClickHouseInstance); ok && name == cmp.Or(ch.Spec.Managed.ServiceAccount.ServiceAccountName, ch.Name) {
			continue
		}
		sa := &corev1.ServiceAccount{}
		key := client.ObjectKey{Namespace: c.owner.GetNamespace(), Name: name}
		if err := c.Client.Get(ctx, key, sa); err != nil {
			if apierrors.IsNotFound(err) {
				delete(c.state.Resources, id)
				continue
			}
			return err
		}
		if uid == "" || sa.UID != uid || !soleOwner(sa, c.owner.GetUID()) {
			return fmt.Errorf("unverified retired account %s", key)
		}
		used, err := accountInUse(ctx, c.Client, key)
		if err != nil {
			return err
		}
		if used || !sa.DeletionTimestamp.IsZero() {
			continue
		}
		if err := c.Delete(ctx, sa, client.Preconditions{UID: &uid, ResourceVersion: &sa.ResourceVersion}); err != nil {
			return err
		}
		delete(c.state.Resources, id)
	}
	return nil
}

func accountInUse(ctx context.Context, reader client.Reader, key client.ObjectKey) (bool, error) {
	ns := client.InNamespace(key.Namespace)
	sets := &appsv1.StatefulSetList{}
	if err := reader.List(ctx, sets, ns); err != nil {
		return false, err
	}
	for j := range sets.Items {
		if sets.Items[j].Spec.Template.Spec.ServiceAccountName == key.Name {
			return true, nil
		}
	}
	deployments := &appsv1.DeploymentList{}
	if err := reader.List(ctx, deployments, ns); err != nil {
		return false, err
	}
	for j := range deployments.Items {
		if deployments.Items[j].Spec.Template.Spec.ServiceAccountName == key.Name {
			return true, nil
		}
	}
	pods := &corev1.PodList{}
	if err := reader.List(ctx, pods, ns); err != nil {
		return false, err
	}
	for j := range pods.Items {
		if pods.Items[j].Spec.ServiceAccountName == key.Name {
			return true, nil
		}
	}
	return false, nil
}

func (inv *serviceInventory) includeRecordedAccounts(state *v2.InstanceStatus) {
	for id := range state.Resources {
		name, ok := strings.CutPrefix(id, "ServiceAccount/")
		if !ok {
			continue
		}
		if !slices.ContainsFunc(inv.targets, func(t serviceTarget) bool {
			_, isAccount := t.obj.(*corev1.ServiceAccount)
			return isAccount && t.obj.GetName() == name
		}) {
			inv.add(&corev1.ServiceAccount{}, name).instanceOnly = true
		}
	}
}
