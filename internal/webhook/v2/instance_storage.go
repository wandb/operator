package v2

import (
	"cmp"
	"context"
	"strings"

	v1 "github.com/wandb/operator/api/v1"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/infra/managed/objectstore/seaweedfs"
	"github.com/wandb/operator/internal/controller/reconciler"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

// Only the external AWS stores selected by managed consumers need a region.
// A Secret-backed provider or endpoint is checked after resolution.
func missingAWSRegion(w *v2.WeightsAndBiases, key string) bool {
	if w == nil {
		return false
	}
	c := w.Spec.ObjectStore[key].ExternalObjectStore
	if c == nil || !c.Endpoint.IsZero() || (!c.Provider.IsZero() && c.Provider.Value != string(v2.ObjectStoreProviderS3)) {
		return false
	}
	if c.Region.SecretKeyRef() != nil || strings.TrimSpace(c.Region.Value) != "" {
		return false
	}
	selected := func(dedicated string) bool {
		_, ok := w.Spec.ObjectStore[dedicated]
		return key == dedicated || (!ok && key == v2.DefaultInstanceName)
	}
	if w.Spec.Kafka.ManagedKafka != nil && selected(reconciler.BufstreamObjectStoreKey) {
		return true
	}
	if selected(reconciler.ClickHouseObjectStoreKey) {
		for _, ch := range w.Spec.ClickHouse {
			if ch.ManagedClickHouse != nil {
				return true
			}
		}
	}
	return false
}

// An update cannot migrate the objects referenced by ClickHouse metadata or
// Bufstream's etcd. Each managed consumer must keep its original destination.
func (v *WeightsAndBiasesCustomValidator) validateStoreChanges(ctx context.Context, next, old *v2.WeightsAndBiases) field.ErrorList {
	var errs field.ErrorList
	if old.Spec.Kafka.ManagedKafka != nil || (old.Status.KafkaStatus != nil && old.Status.KafkaStatus.Ref.UID != "") {
		errs = append(errs, validateStoreChange(next, old, reconciler.BufstreamObjectStoreKey, "Bufstream")...)
	}
	problems := validateStoreChange(next, old, reconciler.ClickHouseObjectStoreKey, "ClickHouse")
	if len(problems) == 0 {
		return errs
	}
	for _, ch := range old.Spec.ClickHouse {
		if ch.ManagedClickHouse != nil {
			return append(errs, problems...)
		}
	}
	bound, err := reconciler.HasBoundClickHouse(ctx, v.reader, old)
	if err != nil {
		return append(errs, field.Forbidden(field.NewPath("spec", "objectStore"), err.Error()))
	}
	if bound {
		return append(errs, problems...)
	}
	return errs
}

func validateStoreChange(next, old *v2.WeightsAndBiases, key, consumer string) field.ErrorList {
	reason := consumer + "'s object store is immutable because data migration is not supported"
	path := field.NewPath("spec", "objectStore")
	_, wasDedicated := old.Spec.ObjectStore[key]
	if _, dedicated := next.Spec.ObjectStore[key]; wasDedicated != dedicated {
		return field.ErrorList{field.Forbidden(path.Key(key), reason)}
	}
	if !wasDedicated {
		key = v2.DefaultInstanceName
	}
	a, b := old.Spec.ObjectStore[key], next.Spec.ObjectStore[key]
	switch {
	case (a.ExternalObjectStore == nil) != (b.ExternalObjectStore == nil):
		return field.ErrorList{field.Forbidden(path.Key(key), reason)}
	case a.ExternalObjectStore != nil:
		// v1 conversion reserves a still-empty external bucket before the
		// operator materializes the legacy settings in a Secret.
		if key == v2.DefaultInstanceName && old.Annotations[v1.BucketPendingAnnotation] != "" &&
			next.Annotations[v1.BucketPendingAnnotation] == "" && a.ExternalObjectStore.Bucket.IsZero() {
			ref := b.ExternalObjectStore.Bucket.SecretKeyRef()
			if ref != nil && ref.Name == old.Name+"-bucket-converted" && ref.Key == "bucket" {
				return nil
			}
		}
		if !reconciler.SameStoreLocation(consumer+"Instance", *a.ExternalObjectStore, *b.ExternalObjectStore) {
			return field.ErrorList{field.Forbidden(path.Key(key).Child("externalObjectStore"), reason)}
		}
	default:
		address := func(store *v2.ManagedObjectStoreSpec) (string, string) {
			if store == nil {
				store = &v2.ManagedObjectStoreSpec{}
			}
			return cmp.Or(store.Name, seaweedfs.DefaultSpecName(old.Name, key)), cmp.Or(store.Namespace, old.Namespace)
		}
		name, ns := address(a.ManagedObjectStore)
		if newName, newNS := address(b.ManagedObjectStore); name != newName || ns != newNS {
			return field.ErrorList{field.Forbidden(path.Key(key).Child("managedObjectStore"), reason)}
		}
	}
	return nil
}
