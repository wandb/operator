package reconciler

import (
	"cmp"
	"context"
	"fmt"

	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity"
	"github.com/wandb/operator/pkg/wandb/manifest"
	corev1 "k8s.io/api/core/v1"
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
			return fmt.Errorf("service account %q is instance-owned and cannot become a supplied account", name)
		}
		return nil
	}
	sa := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: c.owner.GetNamespace()}}
	sa.Annotations = account.Annotations
	sa.AutomountServiceAccountToken = ptr.To(false)
	if err := ctrl.SetControllerReference(c.owner, sa, c.Scheme()); err != nil {
		return err
	}
	return common.WriteInstanceServiceAccount(ctx, c, sa)
}
