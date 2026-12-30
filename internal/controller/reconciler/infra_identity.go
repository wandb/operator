package reconciler

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity"
	"github.com/wandb/operator/internal/observability/supportbundle"
	"github.com/wandb/operator/pkg/wandb/manifest"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Check before any writer can grant an infrastructure account another workload's permissions.
func validateInfraServiceAccounts(w *apiv2.WeightsAndBiases, mfst manifest.Manifest) error {
	var identities []string
	for _, r := range w.Spec.Redis {
		if m := r.ManagedRedis; m != nil {
			identities = append(identities, cmp.Or(m.ServiceAccount.ServiceAccountName, m.Name))
		}
	}
	for _, o := range w.Spec.ObjectStore {
		if m := o.ManagedObjectStore; m != nil {
			identities = append(identities, cmp.Or(m.ServiceAccount.ServiceAccountName, m.Name))
		}
	}
	// Reserved even when disabled, because cleanup deletes these accounts by name.
	names := []string{
		w.Spec.Wandb.ServiceAccount.ServiceAccountName,
		watchtowerServiceAccountName(w),
		supportbundle.Name(w),
	}
	for _, ch := range w.Spec.ClickHouse {
		if m := ch.ManagedClickHouse; m != nil {
			identities = append(identities, cmp.Or(m.Keeper.ServiceAccount.ServiceAccountName, altinity.KeeperNsName(m).Name))
			names = append(names, cmp.Or(m.ServiceAccount.ServiceAccountName, m.Name))
		}
	}
	reserved := map[string]bool{}
	for _, name := range identities {
		if reserved[name] {
			return fmt.Errorf("multiple managed infrastructure workloads use service account %q", name)
		}
		reserved[name] = true
	}
	if k := w.Spec.Kafka.ManagedKafka; k != nil {
		names = append(names, cmp.Or(k.ServiceAccount.ServiceAccountName, k.Name))
	}
	for migration, task := range mfst.Migrations {
		if task.ServiceAccount != nil {
			names = append(names, migrationServiceAccountName(w, migration, task.ServiceAccount))
		}
	}
	for _, name := range names {
		if reserved[name] {
			return fmt.Errorf("service account %q is reserved for managed infrastructure", name)
		}
	}
	return nil
}

func reconcileInfraServiceAccount(ctx context.Context, c client.Client, wandb *apiv2.WeightsAndBiases, component, defaultName string, account apiv2.ManagedServiceAccountSpec) []metav1.Condition {
	if !ptr.Deref(account.Create, true) {
		return nil
	}
	name := cmp.Or(account.ServiceAccountName, defaultName)
	sa := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: wandb.Namespace}}
	_, err := ctrl.CreateOrUpdate(ctx, c, sa, func() error {
		desired := common.BuildWandbLabels(wandb, component)
		// Only reclaim accounts explicitly detached by this installation's predecessor.
		detached := len(sa.OwnerReferences) == 0 && sa.Labels[common.DetachedIdentityLabel] == "true"
		owned := metav1.IsControlledBy(sa, wandb) || detached
		matches := labels.SelectorFromSet(desired).Matches(labels.Set(sa.Labels))
		if sa.ResourceVersion != "" && (!owned || !matches) {
			return fmt.Errorf("refusing to adopt unrelated ServiceAccount %s", name)
		}
		if !sa.DeletionTimestamp.IsZero() {
			return fmt.Errorf("ServiceAccount %s is being deleted", name)
		}
		if sa.Labels == nil {
			sa.Labels = map[string]string{}
		}
		maps.Copy(sa.Labels, desired)
		delete(sa.Labels, common.DetachedIdentityLabel)
		reconcileInfraAnnotations(sa, account.Annotations)
		sa.AutomountServiceAccountToken = ptr.To(false)
		return ctrl.SetControllerReference(wandb, sa, c.Scheme())
	})
	if err != nil {
		ctrl.LoggerFrom(ctx).Error(err, "failed to reconcile infrastructure ServiceAccount", "name", name)
		return []metav1.Condition{{Type: common.ReconciledType, Status: metav1.ConditionFalse, Reason: common.ApiErrorReason, Message: err.Error()}}
	}
	return nil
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
