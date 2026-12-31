package reconciler

import (
	"context"
	"fmt"
	"strings"

	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity"
	"github.com/wandb/operator/internal/controller/infra/managed/kafka/bufstream"
	"github.com/wandb/operator/internal/controller/infra/objectstore"
	chi "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse.altinity.com/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	BufstreamObjectStoreKey  = "bufstream"
	ClickHouseObjectStoreKey = "clickhouse"
)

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
	if kind == "ClickHouseInstance" {
		// ClickHouse uses its own prefix. On AWS the region determines the disk URL.
		location.Endpoint, location.Port = c.Endpoint, c.Port
		if c.Endpoint.Value == "" {
			location.Region = c.Region
		}
		return location
	}
	location.Path = c.Path
	location.Path.Value = strings.Trim(c.Path.Value, "/")
	switch v2.ObjectStoreProvider(c.Provider.Value) {
	case v2.ObjectStoreProviderAzure:
		// The Azure account is part of the container URI.
		location.AccessKey = c.AccessKey
	case v2.ObjectStoreProviderGCS:
	default:
		location.Endpoint, location.Port = c.Endpoint, c.Port
		// A native S3 region selects the AWS partition. The broker checks
		// the resolved destination when provider or endpoint comes from a Secret.
		if c.Provider.Value == string(v2.ObjectStoreProviderS3) && c.Endpoint.IsZero() {
			location.Region = c.Region
			if location.Region.IsZero() {
				location.Region = v2.LiteralValue(objectstore.DefaultRegion)
			}
		}
	}
	return location
}

// CheckStorageUnprovisioned is only used to repair missing S3 settings.
// Status can lag creation, and a retired or adopted instance can still own data.
func CheckStorageUnprovisioned(ctx context.Context, reader client.Reader, w *v2.WeightsAndBiases, kind string) error {
	if reader == nil {
		return fmt.Errorf("cannot verify existing storage for %s", kind)
	}
	summaries := InstanceSummaries(w, kind)
	targets := map[string]client.ObjectKey{}
	for key, s := range summaries {
		if s.Ref.Name != "" || s.Ref.UID != "" {
			targets[key] = client.ObjectKey{Namespace: s.Ref.Namespace, Name: s.Ref.Name}
		}
	}
	for _, i := range instancePlan(w, nil) {
		if i.Kind != kind || !i.managed {
			continue
		}
		addr := client.ObjectKeyFromObject(i.Object)
		if prev, ok := targets[i.Inputs.Key]; ok && prev != addr {
			return fmt.Errorf("cannot verify original address of %s", i.id())
		}
		targets[i.Inputs.Key] = addr
	}
	for key, addr := range targets {
		if addr.Name == "" || addr.Namespace == "" {
			return fmt.Errorf("cannot verify original address of %s/%s", kind, key)
		}
		s := summaries[key]
		obj := NewInstance(kind)
		err := reader.Get(ctx, addr, obj)
		if client.IgnoreNotFound(err) != nil || obj.GetUID() != s.Ref.UID {
			return fmt.Errorf("cannot verify original %s at %s", kind, addr)
		}
		live := InstanceFor(obj)
		if err == nil && !live.managed {
			if kind == "ClickHouseInstance" && w.Spec.ClickHouse[key].ManagedClickHouse == nil {
				continue
			}
			return fmt.Errorf("cannot verify managed %s at %s", kind, addr)
		}
		if s.Ready || live.State.Ready || live.State.Adopted || live.Inputs.Phase == v2.InstanceAdoptBeta {
			return fmt.Errorf("cannot change storage for an existing or adopted %s at %s", kind, addr)
		}
		absent := func(resource string, name client.ObjectKey, target client.Object) bool {
			return live.State.Resources[resource+"/"+name.Name] == "" && apierrors.IsNotFound(reader.Get(ctx, name, target))
		}
		switch kind {
		case "ClickHouseInstance":
			if !absent(altinity.ResourceTypeName, addr, &chi.ClickHouseInstallation{}) {
				return fmt.Errorf("cannot confirm absence of the ClickHouse disk at %s", addr)
			}
		case "BufstreamInstance":
			n := bufstream.CreateNsNameBuilder(addr)
			if !absent("ConfigMap", n.ConfigMapNsName(), &corev1.ConfigMap{}) ||
				!absent("Application", n.BufstreamNsName(), &v2.Application{}) ||
				!absent("Application", n.EtcdNsName(), &v2.Application{}) {
				return fmt.Errorf("cannot change storage for an existing Bufstream broker at %s", addr)
			}
		}
	}
	return nil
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
