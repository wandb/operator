package reconciler

import (
	"cmp"
	"fmt"

	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/observability/supportbundle"
	"k8s.io/utils/ptr"
)

// Compare effective values because beta installations can predate admission defaults.
func instanceAccount(i Instance) (string, bool) {
	if !i.managed {
		return "", false
	}
	var sa v2.ManagedServiceAccountSpec
	switch obj := i.Object.(type) {
	case *v2.ClickHouseInstance:
		sa = obj.Spec.Managed.ServiceAccount
	case *v2.BufstreamInstance:
		sa = obj.Spec.Managed.ServiceAccount
	default:
		return "", false
	}
	return cmp.Or(sa.ServiceAccountName, i.GetName()), ptr.Deref(sa.Create, true)
}

// Retired keys and replacement installations have no previous W&B spec to compare.
func checkInstanceAccount(live, want Instance) error {
	name, create := instanceAccount(live)
	nextName, nextCreate := instanceAccount(want)
	if name != nextName || create != nextCreate {
		return fmt.Errorf("cannot change serviceAccountName or create for %s", live.id())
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
	for key, ch := range w.Spec.ClickHouse {
		if m := ch.ManagedClickHouse; m != nil && conflicts(m.Namespace, m.Name, m.ServiceAccount) {
			return fmt.Errorf("cannot use the support bundle ServiceAccount %s/%s for ClickHouse %q", w.Namespace, reserved, key)
		}
	}
	if m := w.Spec.Kafka.ManagedKafka; m != nil && conflicts(m.Namespace, m.Name, m.ServiceAccount) {
		return fmt.Errorf("cannot use the support bundle ServiceAccount %s/%s for Bufstream", w.Namespace, reserved)
	}
	return nil
}
