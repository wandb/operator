package reconciler

import (
	"context"
	"fmt"
	"strings"

	v2 "github.com/wandb/operator/api/v2"
	"k8s.io/apimachinery/pkg/api/equality"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	BufstreamObjectStoreKey  = "bufstream"
	ClickHouseObjectStoreKey = "clickhouse"
)

func storeKey(w *v2.WeightsAndBiases, dedicated string) string {
	if _, ok := w.Spec.ObjectStore[dedicated]; ok {
		return dedicated
	}
	return v2.DefaultInstanceName
}

// ManagedStoreConsumers reports which managed services will persist data in this store.
func ManagedStoreConsumers(w *v2.WeightsAndBiases, key string) (broker, disk bool) {
	broker = w.Spec.Kafka.ManagedKafka != nil && storeKey(w, BufstreamObjectStoreKey) == key
	if storeKey(w, ClickHouseObjectStoreKey) == key {
		for _, ch := range w.Spec.ClickHouse {
			if ch.ManagedClickHouse != nil {
				return broker, true
			}
		}
	}
	return broker, false
}

// SameStoreLocation compares the inputs that determine each consumer's actual
// storage destination. Credentials and transport can rotate independently.
func SameStoreLocation(kind string, a, b v2.ObjectStoreConnection) bool {
	return equality.Semantic.DeepEqual(storeLocation(kind, a), storeLocation(kind, b))
}

func storeLocation(kind string, c v2.ObjectStoreConnection) v2.ObjectStoreConnection {
	c.Normalize()
	if c.Provider.IsZero() {
		c.Provider = v2.LiteralValue(string(v2.ObjectStoreProviderS3))
	}
	location := v2.ObjectStoreConnection{Provider: c.Provider, Bucket: c.Bucket}
	if kind == "BufstreamInstance" {
		location.Path = c.Path
		location.Path.Value = strings.Trim(c.Path.Value, "/")
		switch v2.ObjectStoreProvider(c.Provider.Value) {
		case v2.ObjectStoreProviderAzure:
			// The Azure account is part of the container URI.
			location.AccessKey = c.AccessKey
			return location
		case v2.ObjectStoreProviderGCS:
			return location
		}
	}
	location.Endpoint, location.Port = c.Endpoint, c.Port
	// A Secret-backed endpoint can resolve to native S3.
	if c.Endpoint.Value == "" {
		location.Region = c.Region
	}
	return location
}

// HasBoundClickHouse checks live instances only on a potential store change.
// Retired keys still own data and external ClickHouse has no managed disk.
func HasBoundClickHouse(ctx context.Context, reader client.Reader, w *v2.WeightsAndBiases) (bool, error) {
	for key, summary := range w.Status.ClickHouseStatus {
		ref := summary.Ref
		if ref.UID == "" {
			continue
		}
		if w.Spec.ClickHouse[key].ManagedClickHouse != nil {
			return true, nil
		}
		live := &v2.ClickHouseInstance{}
		address := client.ObjectKey{Namespace: ref.Namespace, Name: ref.Name}
		if reader == nil || reader.Get(ctx, address, live) != nil || live.UID != ref.UID {
			return false, fmt.Errorf("cannot verify the original ClickHouse instance %s", address)
		}
		if live.Spec.Managed != nil {
			return true, nil
		}
	}
	return false, nil
}

// Reject a switch before retiring or provisioning a store, including the pass
// without a manifest. Stores are registered before their consumers.
func checkStoreSelection(ctx context.Context, c client.Reader, w *v2.WeightsAndBiases) error {
	changed := func(key string) bool {
		store := w.Status.ObjectStoreStatus[key]
		dedicated := store.Ref.UID != "" && store.State != v2.InstanceRetired
		_, requested := w.Spec.ObjectStore[key]
		return dedicated != requested
	}
	if broker := w.Status.KafkaStatus; broker != nil && broker.Ref.UID != "" && changed(BufstreamObjectStoreKey) {
		return fmt.Errorf("cannot switch the Bufstream object store between default and dedicated storage")
	}
	if changed(ClickHouseObjectStoreKey) {
		bound, err := HasBoundClickHouse(ctx, c, w)
		if err != nil {
			return err
		}
		if bound {
			return fmt.Errorf("cannot switch the ClickHouse object store between default and dedicated storage")
		}
	}
	return nil
}

func matchesStoreBinding(inputs *v2.InstanceInputs, ref v2.InstanceReference) bool {
	return ref.UID != "" && inputs.ObjectStoreUID == ref.UID &&
		inputs.ObjectStoreName == ref.Name && inputs.ObjectStoreNamespace == ref.Namespace
}
