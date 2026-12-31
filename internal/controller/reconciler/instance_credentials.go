package reconciler

import (
	"context"
	"fmt"

	v2 "github.com/wandb/operator/api/v2"
	externalch "github.com/wandb/operator/internal/controller/infra/external/clickhouse"
	externalmysql "github.com/wandb/operator/internal/controller/infra/external/mysql"
	externalstore "github.com/wandb/operator/internal/controller/infra/external/objectstore"
	externalredis "github.com/wandb/operator/internal/controller/infra/external/redis"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity"
	"github.com/wandb/operator/internal/controller/infra/managed/kafka/bufstream"
	"github.com/wandb/operator/internal/controller/infra/managed/mysql/moco"
	"github.com/wandb/operator/internal/controller/infra/managed/objectstore/seaweedfs"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

func inputSecretName(obj client.Object) string {
	return obj.GetName() + "-inputs-" + string(obj.GetUID())
}

func externalSelectors(obj client.Object) *map[string]corev1.SecretKeySelector {
	switch x := obj.(type) {
	case *v2.MySQLInstance:
		return &x.Spec.External
	case *v2.ObjectStoreInstance:
		return &x.Spec.External
	case *v2.ClickHouseInstance:
		return &x.Spec.External
	case *v2.RedisInstance:
		return &x.Spec.External
	}
	return nil
}

func usesInstanceInputs(i Instance) bool {
	for _, ref := range *externalSelectors(i.Object) {
		if ref.Name == inputSecretName(i.Object) {
			return true
		}
	}
	return false
}

func configureExternal(ctx context.Context, c client.Client, w *v2.WeightsAndBiases, i, want Instance) error {
	key := i.Inputs.Key
	var fields map[string]v2.ValueOrSecret
	switch i.Object.(type) {
	case *v2.MySQLInstance:
		if src := w.Spec.MySQL[key].ExternalMysql; src != nil {
			fields = externalmysql.Fields(src)
		}
	case *v2.RedisInstance:
		if src := w.Spec.Redis[key].ExternalRedis; src != nil {
			fields = externalredis.Fields(src)
		}
	case *v2.ClickHouseInstance:
		if src := w.Spec.ClickHouse[key].ExternalClickHouse; src != nil {
			fields = externalch.Fields(src)
		}
	case *v2.ObjectStoreInstance:
		if src := w.Spec.ObjectStore[key].ExternalObjectStore; src != nil {
			fields = externalstore.Fields(src)
		}
	}
	if fields == nil {
		return fmt.Errorf("missing external configuration for %s", i.id())
	}
	refs, err := instanceExternalInputs(ctx, c, i, fields)
	if err != nil {
		return err
	}
	*externalSelectors(want.Object) = refs
	return nil
}

// Direct references stay live for rotation. Only W&B literals need a private instance-owned Secret.
func instanceExternalInputs(ctx context.Context, c client.Client, i Instance, fields map[string]v2.ValueOrSecret) (map[string]corev1.SecretKeySelector, error) {
	refs := map[string]corev1.SecretKeySelector{}
	data := map[string][]byte{}
	key := client.ObjectKey{Name: inputSecretName(i.Object), Namespace: i.GetNamespace()}
	for field, value := range fields {
		if value.Value != "" {
			data[field] = []byte(value.Value)
			refs[field] = corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: key.Name}, Key: field}
		} else if ref := value.SecretKeyRef(); ref != nil {
			refs[field] = *ref.DeepCopy()
		}
	}
	if len(data) == 0 && !usesInstanceInputs(i) {
		return refs, nil
	}
	secret := &corev1.Secret{}
	err := c.Get(ctx, key, secret)
	uid := i.State.Resources["Secret/"+key.Name]
	if uid != "" && (apierrors.IsNotFound(err) || (err == nil && uid != secret.UID)) {
		return nil, fmt.Errorf("recorded instance input Secret %s disappeared or was replaced", key)
	}
	switch {
	case apierrors.IsNotFound(err):
		if len(data) == 0 {
			return refs, nil
		}
		secret.Namespace, secret.Name, secret.Data = key.Namespace, key.Name, data
		if err = controllerutil.SetControllerReference(i.Object, secret, c.Scheme()); err != nil {
			return nil, err
		}
		return refs, c.Create(ctx, secret)
	case err != nil:
		return nil, err
	case !soleOwner(secret, i.GetUID()) || !metav1.IsControlledBy(secret, i.Object) || !secret.DeletionTimestamp.IsZero():
		return nil, fmt.Errorf("cannot modify unverified instance input Secret %s", key)
	case equality.Semantic.DeepEqual(data, secret.Data):
		return refs, nil
	default:
		// Clear unused literals but keep the recorded UID when switching back to selectors.
		secret.Data = data
		return refs, c.Update(ctx, secret)
	}
}

func connectionName(obj client.Object) string {
	key := client.ObjectKeyFromObject(obj)
	switch x := obj.(type) {
	case *v2.MySQLInstance:
		return moco.CreateNsNameBuilder(key).ConnectionName()
	case *v2.RedisInstance:
		return redisConnectionName(x)
	case *v2.ClickHouseInstance:
		return altinity.CreateNsNameBuilder(key).ConnectionName()
	case *v2.BufstreamInstance:
		return bufstream.CreateNsNameBuilder(key).ConnectionName()
	case *v2.ObjectStoreInstance:
		if x.Spec.Managed == nil {
			return externalstore.ConnectionSecretNameFor(x.Spec.Key)
		}
		return seaweedfs.CreateNsNameBuilder(key).ConnectionName()
	}
	return ""
}

func verifiedConnection(ctx context.Context, c client.Reader, obj client.Object, state *v2.InstanceStatus) (*corev1.Secret, error) {
	name := connectionName(obj)
	if name == "" || state.ConnectionSecretRef == nil || state.ConnectionSecretRef.Name != name {
		return nil, fmt.Errorf("invalid connection reference for %s", obj.GetName())
	}
	source := &corev1.Secret{}
	if err := c.Get(ctx, client.ObjectKey{Namespace: obj.GetNamespace(), Name: name}, source); err != nil {
		return nil, err
	}
	if !source.DeletionTimestamp.IsZero() || !soleOwner(source, obj.GetUID()) || source.UID == "" || state.Resources["Secret/"+name] != source.UID {
		return nil, fmt.Errorf("cannot project unverified connection %s", name)
	}
	return source, nil
}

// Consumers can only reference credentials in their own namespace. Ensure the
// instance retains its own copy if a different namespace owns the store.
func storeInputName(obj client.Object) string {
	return obj.GetName() + "-store-" + string(obj.GetUID())
}
func localStoreConnection(ctx context.Context, c *serviceClient, store *v2.ObjectStoreInstance) (*corev1.Secret, error) {
	source, err := verifiedConnection(ctx, c.Client, store, &store.Status.InstanceStatus)
	if err != nil {
		return nil, err
	}
	if ch, ok := c.owner.(*v2.ClickHouseInstance); ok {
		if err := altinity.CheckObjectStorage(ctx, c, ch, source); err != nil {
			return nil, err
		}
		// Altinity references credentials by name. Isolate external credentials
		// so a Secret redirect cannot change them behind the disk check.
		if store.Spec.Managed == nil {
			return copyConnection(ctx, c, ch, storeInputName(ch), source)
		}
	}
	if store.Namespace == c.owner.GetNamespace() {
		return source, nil
	}
	return copyConnection(ctx, c, c.owner, storeInputName(c.owner), source)
}

// The W&B copy is disposable. The service retains its original on detach.
func projectConnection(ctx context.Context, c client.Client, w *v2.WeightsAndBiases, i Instance) error {
	source, err := verifiedConnection(ctx, c, i.Object, i.State)
	if err != nil {
		return err
	}
	_, err = copyConnection(ctx, c, w, source.Name, source)
	return err
}
func copyConnection(ctx context.Context, c client.Client, owner client.Object, name string, source *corev1.Secret) (*corev1.Secret, error) {
	local := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: owner.GetNamespace()}}
	_, err := controllerutil.CreateOrUpdate(ctx, c, local, func() error {
		if local.UID != "" && (!soleOwner(local, owner.GetUID()) || !metav1.IsControlledBy(local, owner) || !local.DeletionTimestamp.IsZero()) {
			return fmt.Errorf("cannot overwrite existing connection Secret %s", name)
		}
		local.Data = source.Data
		return controllerutil.SetControllerReference(owner, local, c.Scheme())
	})
	return local, err
}
