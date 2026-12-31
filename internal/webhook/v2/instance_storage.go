package v2

import (
	"cmp"
	"context"

	v1 "github.com/wandb/operator/api/v1"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/infra/managed/objectstore/seaweedfs"
	"github.com/wandb/operator/internal/controller/reconciler"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

// ClickHouse constructs the disk URL from the endpoint or the AWS region.
// Only its selected store needs this check. Other consumers have their own defaults.
func incompleteClickHouseStore(w *v2.WeightsAndBiases) string {
	if w == nil {
		return ""
	}
	key := reconciler.ClickHouseObjectStoreKey
	if _, ok := w.Spec.ObjectStore[key]; !ok {
		key = v2.DefaultInstanceName
	}
	c := w.Spec.ObjectStore[key].ExternalObjectStore
	if c == nil || !c.Endpoint.IsZero() || !c.Region.IsZero() ||
		(c.Provider.Value != "" && c.Provider.Value != string(v2.ObjectStoreProviderS3)) {
		return ""
	}
	for _, ch := range w.Spec.ClickHouse {
		if ch.ManagedClickHouse != nil {
			return key
		}
	}
	return ""
}

func validateClickHouseStoreSetup(next, old *v2.WeightsAndBiases) field.ErrorList {
	key := incompleteClickHouseStore(next)
	// Existing installations must still be able to update metadata and finalizers.
	if key == "" || key == incompleteClickHouseStore(old) {
		return nil
	}
	c := next.Spec.ObjectStore[key].ExternalObjectStore
	// Only reject known AWS locations. A provider Secret may resolve to
	// another backend, and v1 conversion can still be populating the bucket.
	if c.Provider.SecretKeyRef() != nil || c.Bucket.IsZero() {
		return nil
	}
	path := field.NewPath("spec", "objectStore").Key(key).Child("externalObjectStore", "region")
	return field.ErrorList{field.Required(path, "managed ClickHouse requires an S3 region when no endpoint is configured")}
}

// An update cannot migrate the objects referenced by ClickHouse metadata or
// Bufstream's etcd. Each managed consumer must keep its original destination.
func (v *WeightsAndBiasesCustomValidator) validateStoreChanges(ctx context.Context, next, old *v2.WeightsAndBiases) field.ErrorList {
	var errs field.ErrorList
	if old.Spec.Kafka.ManagedKafka != nil || (old.Status.KafkaStatus != nil && old.Status.KafkaStatus.Ref.UID != "") {
		errs = append(errs, v.validateStoreChange(ctx, next, old, reconciler.BufstreamObjectStoreKey, "Bufstream")...)
	}
	problems := v.validateStoreChange(ctx, next, old, reconciler.ClickHouseObjectStoreKey, "ClickHouse")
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

func (v *WeightsAndBiasesCustomValidator) validateStoreChange(ctx context.Context, next, old *v2.WeightsAndBiases, key, consumer string) field.ErrorList {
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
		kind := consumer + "Instance"
		previous, requested := *a.ExternalObjectStore, *b.ExternalObjectStore
		if reconciler.SameStoreLocation(kind, previous, requested) {
			return nil
		}
		location := path.Key(key).Child("externalObjectStore")
		// Only fill missing addressing fields. A shared broker may already
		// have a destination even though ClickHouse never created its disk.
		if key != incompleteClickHouseStore(old) || (requested.Region.IsZero() && requested.Endpoint.IsZero()) {
			return field.ErrorList{field.Forbidden(location, reason)}
		}
		previous.Region, previous.Endpoint = requested.Region, requested.Endpoint
		if previous.Port.IsZero() && !requested.Endpoint.IsZero() {
			previous.Port = requested.Port
		}
		if !reconciler.SameStoreLocation(kind, previous, requested) {
			return field.ErrorList{field.Forbidden(location, reason)}
		}
		if err := reconciler.CheckStorageUnprovisioned(ctx, v.reader, old, kind); err != nil {
			return field.ErrorList{field.Forbidden(location, err.Error())}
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
