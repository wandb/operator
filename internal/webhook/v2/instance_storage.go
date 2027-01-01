package v2

import (
	"cmp"
	"context"

	v1 "github.com/wandb/operator/api/v1"
	v2 "github.com/wandb/operator/api/v2"
	externalstore "github.com/wandb/operator/internal/controller/infra/external/objectstore"
	"github.com/wandb/operator/internal/controller/infra/managed/objectstore/seaweedfs"
	"github.com/wandb/operator/internal/controller/reconciler"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

func (v *WeightsAndBiasesCustomValidator) validateStoreRegion(ctx context.Context, next, old *v2.WeightsAndBiases, key string, path *field.Path) field.ErrorList {
	c := next.Spec.ObjectStore[key].ExternalObjectStore
	broker, disk := reconciler.ManagedStoreConsumers(next, key)
	if !broker && !disk || c.Bucket.IsZero() && c.Region.IsZero() {
		return nil
	}
	inputs := func(c *v2.ObjectStoreConnection) v2.ObjectStoreConnection {
		return v2.ObjectStoreConnection{Provider: c.Provider, Endpoint: c.Endpoint, Region: c.Region}
	}
	// Existing installs must be able to update finalizers even when a Secret
	// disappears. Check newly selected stores and the first v1 bucket write.
	if old != nil {
		previous := old.Spec.ObjectStore[key].ExternalObjectStore
		hadBroker, hadDisk := reconciler.ManagedStoreConsumers(old, key)
		if previous != nil && !previous.Bucket.IsZero() && (!broker || hadBroker) && (!disk || hadDisk) &&
			equality.Semantic.DeepEqual(inputs(previous), inputs(c)) {
			return nil
		}
	}
	location, err := externalstore.ResolveLocation(ctx, v.reader, next.Namespace, inputs(c))
	if err != nil {
		return field.ErrorList{field.Forbidden(path, "cannot verify object store location: "+err.Error())}
	}
	if location.NativeS3() && location.Region == "" {
		return field.ErrorList{field.Required(path.Child("region"), "managed ClickHouse and Bufstream require a region for AWS S3")}
	}
	return nil
}

// An update cannot migrate the objects referenced by ClickHouse metadata or
// Bufstream's etcd. Each managed consumer must keep its original destination.
func (v *WeightsAndBiasesCustomValidator) validateStoreChanges(ctx context.Context, next, old *v2.WeightsAndBiases) field.ErrorList {
	var errs field.ErrorList
	if old.Spec.Kafka.ManagedKafka != nil || old.Annotations[v1.BucketPendingAnnotation] != "" ||
		(old.Status.KafkaStatus != nil && old.Status.KafkaStatus.Ref.UID != "") {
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
		if pending := old.Annotations[v1.BucketPendingAnnotation]; key == v2.DefaultInstanceName && pending != "" && a.ExternalObjectStore.Bucket.IsZero() {
			before, after := *a.ExternalObjectStore, *b.ExternalObjectStore
			if next.Annotations[v1.BucketPendingAnnotation] == pending && after.Bucket.IsZero() && before.Region.IsZero() && !after.Region.IsZero() {
				if !reconciler.MissingLegacyRegion(pending) {
					return field.ErrorList{field.Forbidden(path.Key(key).Child("externalObjectStore", "region"), "cannot override the v1 bucket region")}
				}
				before.Region = after.Region
				if reconciler.SameStoreLocation(consumer+"Instance", before, after) {
					return nil
				}
			}
			ref := after.Bucket.SecretKeyRef()
			if next.Annotations[v1.BucketPendingAnnotation] == "" && ref != nil && ref.Name == old.Name+"-bucket-converted" && ref.Key == "bucket" &&
				(before.Region.IsZero() || equality.Semantic.DeepEqual(before.Region, after.Region)) {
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
