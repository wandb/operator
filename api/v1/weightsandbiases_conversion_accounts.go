package v1

import (
	"encoding/json"
	"fmt"

	appsv2 "github.com/wandb/operator/api/v2"
)

// The v1 values map has no per-instance managed identities. Keep them out of
// Helm overrides and carry only the identity fields through the spoke.
const infraAccountsAnnotation = "legacy.operator.wandb.com/v2-infra-accounts"

type instanceAccounts struct {
	Name      string                            `json:"name,omitempty"`
	Namespace string                            `json:"namespace,omitempty"`
	Account   appsv2.ManagedServiceAccountSpec  `json:"serviceAccount"`
	Keeper    *appsv2.ManagedServiceAccountSpec `json:"keeper,omitempty"`
}

type infraAccounts struct {
	Redis       map[string]instanceAccounts `json:"redis,omitempty"`
	ObjectStore map[string]instanceAccounts `json:"objectStore,omitempty"`
	ClickHouse  map[string]instanceAccounts `json:"clickhouse,omitempty"`
}

func stashInfraAccounts(src *appsv2.WeightsAndBiases, dst *WeightsAndBiases) error {
	accounts := infraAccounts{Redis: map[string]instanceAccounts{}, ObjectStore: map[string]instanceAccounts{}, ClickHouse: map[string]instanceAccounts{}}
	for key, r := range src.Spec.Redis {
		if m := r.ManagedRedis; m != nil {
			accounts.Redis[key] = instanceAccounts{Name: m.Name, Namespace: m.Namespace, Account: m.ServiceAccount}
		}
	}
	for key, o := range src.Spec.ObjectStore {
		if m := o.ManagedObjectStore; m != nil {
			accounts.ObjectStore[key] = instanceAccounts{Name: m.Name, Namespace: m.Namespace, Account: m.ServiceAccount}
		}
	}
	for key, ch := range src.Spec.ClickHouse {
		if m := ch.ManagedClickHouse; m != nil {
			accounts.ClickHouse[key] = instanceAccounts{Name: m.Name, Namespace: m.Namespace, Account: m.ServiceAccount, Keeper: &m.Keeper.ServiceAccount}
		}
	}
	if len(accounts.Redis)+len(accounts.ObjectStore)+len(accounts.ClickHouse) == 0 {
		return nil
	}
	// A native v2 CR has no legacy chart. An empty values map would make
	// ConvertTo require a v1 image tag before it can restore the accounts.
	if _, ok := src.Annotations[V1ValuesAnnotation]; !ok {
		dst.Spec.Values.Object = nil
	}
	raw, err := json.Marshal(accounts)
	if err != nil {
		return fmt.Errorf("marshal %s: %w", infraAccountsAnnotation, err)
	}
	if dst.Annotations == nil {
		dst.Annotations = map[string]string{}
	}
	dst.Annotations[infraAccountsAnnotation] = string(raw)
	return nil
}

func restoreInfraAccounts(dst *appsv2.WeightsAndBiases) error {
	raw, ok := dst.Annotations[infraAccountsAnnotation]
	if !ok {
		return nil
	}
	var accounts infraAccounts
	if err := json.Unmarshal([]byte(raw), &accounts); err != nil {
		return fmt.Errorf("unmarshal %s: %w", infraAccountsAnnotation, err)
	}
	delete(dst.Annotations, infraAccountsAnnotation)
	// A connection explicitly mapped from v1 takes precedence over a stale managed identity.
	for key, a := range accounts.Redis {
		if dst.Spec.Redis == nil {
			dst.Spec.Redis = map[string]appsv2.RedisSpec{}
		}
		if dst.Spec.Redis[key].ExternalRedis == nil {
			dst.Spec.Redis[key] = appsv2.RedisSpec{ManagedRedis: &appsv2.ManagedRedisSpec{Name: a.Name, Namespace: a.Namespace, ServiceAccount: a.Account}}
		}
	}
	for key, a := range accounts.ObjectStore {
		if dst.Spec.ObjectStore == nil {
			dst.Spec.ObjectStore = map[string]appsv2.ObjectStoreSpec{}
		}
		if dst.Spec.ObjectStore[key].ExternalObjectStore == nil {
			dst.Spec.ObjectStore[key] = appsv2.ObjectStoreSpec{ManagedObjectStore: &appsv2.ManagedObjectStoreSpec{Name: a.Name, Namespace: a.Namespace, ServiceAccount: a.Account}}
		}
	}
	for key, a := range accounts.ClickHouse {
		if dst.Spec.ClickHouse == nil {
			dst.Spec.ClickHouse = map[string]appsv2.ClickHouseSpec{}
		}
		if dst.Spec.ClickHouse[key].ExternalClickHouse == nil && a.Keeper != nil {
			dst.Spec.ClickHouse[key] = appsv2.ClickHouseSpec{ManagedClickHouse: &appsv2.ManagedClickHouseSpec{Name: a.Name, Namespace: a.Namespace, ServiceAccount: a.Account, Keeper: appsv2.ClickHouseKeeperSpec{ServiceAccount: *a.Keeper}}}
		}
	}
	return nil
}
