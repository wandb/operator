package reconciler

import (
	"cmp"
	"fmt"

	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity"
	"github.com/wandb/operator/internal/observability/supportbundle"
	"k8s.io/utils/ptr"
)

type accountIdentity struct {
	name   string
	create bool
}

// Compare effective values because beta installations can predate admission defaults.
func effectiveAccount(sa v2.ManagedServiceAccountSpec, fallback string) accountIdentity {
	return accountIdentity{cmp.Or(sa.ServiceAccountName, fallback), ptr.Deref(sa.Create, true)}
}

func instanceAccounts(i Instance) (primary, keeper accountIdentity) {
	if !i.managed {
		return
	}
	switch obj := i.Object.(type) {
	case *v2.RedisInstance:
		primary = effectiveAccount(obj.Spec.Managed.ServiceAccount, i.GetName())
	case *v2.ObjectStoreInstance:
		primary = effectiveAccount(obj.Spec.Managed.ServiceAccount, i.GetName())
	case *v2.ClickHouseInstance:
		m := obj.Spec.Managed
		primary = effectiveAccount(m.ServiceAccount, i.GetName())
		keeper = effectiveAccount(m.Keeper.ServiceAccount, altinity.KeeperNsName(m).Name)
	case *v2.BufstreamInstance:
		primary = effectiveAccount(obj.Spec.Managed.ServiceAccount, i.GetName())
	}
	return
}

// Retired keys and replacement installations have no previous W&B spec to compare.
func checkInstanceAccount(live, want Instance) error {
	primary, keeper := instanceAccounts(live)
	nextPrimary, nextKeeper := instanceAccounts(want)
	if primary != nextPrimary {
		return fmt.Errorf("cannot change serviceAccountName or create for %s", live.id())
	}
	if keeper != nextKeeper {
		return fmt.Errorf("cannot change serviceAccountName or create for %s Keeper", live.id())
	}
	return nil
}

// CheckSupportBundleAccount also runs before beta adoption, which bypasses create admission.
func CheckSupportBundleAccount(w *v2.WeightsAndBiases) error {
	if !ptr.Deref(w.Spec.SupportBundle.Enabled, true) {
		return nil
	}
	reserved := supportbundle.Name(w)
	conflicts := func(ns, name string, sa v2.ManagedServiceAccountSpec) bool {
		return cmp.Or(ns, w.Namespace) == w.Namespace && cmp.Or(sa.ServiceAccountName, name) == reserved
	}
	for key, redis := range w.Spec.Redis {
		if m := redis.ManagedRedis; m != nil && conflicts(m.Namespace, m.Name, m.ServiceAccount) {
			return fmt.Errorf("cannot use the support bundle ServiceAccount %s/%s for Redis %q", w.Namespace, reserved, key)
		}
	}
	for key, store := range w.Spec.ObjectStore {
		if m := store.ManagedObjectStore; m != nil && conflicts(m.Namespace, m.Name, m.ServiceAccount) {
			return fmt.Errorf("cannot use the support bundle ServiceAccount %s/%s for SeaweedFS %q", w.Namespace, reserved, key)
		}
	}
	for key, ch := range w.Spec.ClickHouse {
		if m := ch.ManagedClickHouse; m != nil && conflicts(m.Namespace, altinity.KeeperNsName(m).Name, m.Keeper.ServiceAccount) {
			return fmt.Errorf("cannot use the support bundle ServiceAccount %s/%s for Keeper %q", w.Namespace, reserved, key)
		}
		if m := ch.ManagedClickHouse; m != nil && conflicts(m.Namespace, m.Name, m.ServiceAccount) {
			return fmt.Errorf("cannot use the support bundle ServiceAccount %s/%s for ClickHouse %q", w.Namespace, reserved, key)
		}
	}
	if m := w.Spec.Kafka.ManagedKafka; m != nil && conflicts(m.Namespace, m.Name, m.ServiceAccount) {
		return fmt.Errorf("cannot use the support bundle ServiceAccount %s/%s for Bufstream", w.Namespace, reserved)
	}
	return nil
}
