package common

import (
	"context"
	"fmt"

	"github.com/wandb/operator/pkg/utils"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func IsDetached(obj client.Object, ownerUID types.UID) bool {
	for _, ref := range obj.GetOwnerReferences() {
		if ref.UID == ownerUID {
			return false
		}
	}
	return true
}

func RemoveOwnerReference(obj client.Object, ownerUID types.UID) {
	newRefs := utils.FilterFunc(obj.GetOwnerReferences(), func(ref metav1.OwnerReference) bool {
		return ref.UID != ownerUID
	})
	obj.SetOwnerReferences(newRefs)
}

const DetachedIdentityLabel = "weightsandbiases.apps.wandb.com/detached-identity"

type DetachTarget struct {
	Key          client.ObjectKey
	Object       client.Object
	Component    string
	AccountNames func() []string
	// Accounts managed by reconcileInfraServiceAccount require a marker for re-adoption.
	MarkAccount bool
}

type liveGetClient struct {
	client.Client
	reader client.Reader
}

func (c liveGetClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	return c.reader.Get(ctx, key, obj, opts...)
}

// WithLiveGets returns a client whose Gets use reader instead of the informer cache.
// Informers for different types advance independently, so a cached workload can
// reference an account that the ServiceAccount cache has not observed yet.
func WithLiveGets(c client.Client, reader client.Reader) client.Client {
	return liveGetClient{Client: c, reader: reader}
}

// DetachResources retries each dependency independently. A previous finalizer
// attempt may have already detached the parent or some of its dependencies.
// Gets on cl must be live; see WithLiveGets.
func DetachResources(ctx context.Context, cl client.Client, owner client.Object, targets ...DetachTarget) error {
	// Several components can share an account.
	seen := map[client.ObjectKey]string{}
	for _, target := range targets {
		obj := target.Object
		if err := cl.Get(ctx, target.Key, obj); err != nil {
			if client.IgnoreNotFound(err) != nil {
				return fmt.Errorf("get %T %s for detach: %w", obj, target.Key, err)
			}
			continue
		}
		if IsDetached(obj, owner.GetUID()) {
			continue
		}
		// An account rename can be pending when the parent is deleted. Follow
		// the live pod templates before detaching the workload.
		if target.AccountNames != nil {
			for _, name := range target.AccountNames() {
				if name == "" {
					continue
				}
				key := client.ObjectKey{Namespace: obj.GetNamespace(), Name: name}
				if seen[key] == target.Component {
					continue
				}
				if err := DetachServiceAccount(ctx, cl, owner, key, target.Component, target.MarkAccount); err != nil {
					return fmt.Errorf("detach ServiceAccount %s: %w", key, err)
				}
				seen[key] = target.Component
			}
		}
		RemoveOwnerReference(obj, owner.GetUID())
		if err := client.IgnoreNotFound(cl.Update(ctx, obj)); err != nil {
			return fmt.Errorf("detach %T %s: %w", obj, target.Key, err)
		}
	}
	return nil
}

// DetachServiceAccount leaves user-supplied and unrelated identities untouched.
func DetachServiceAccount(ctx context.Context, c client.Client, owner client.Object, key client.ObjectKey, component string, mark bool) error {
	sa := &corev1.ServiceAccount{}
	if err := c.Get(ctx, key, sa); err != nil {
		return client.IgnoreNotFound(err)
	}
	if !metav1.IsControlledBy(sa, owner) || sa.Labels[WandbComponentLabel] != component {
		return nil
	}
	RemoveOwnerReference(sa, owner.GetUID())
	if mark {
		sa.Labels[DetachedIdentityLabel] = "true"
	}
	return client.IgnoreNotFound(c.Update(ctx, sa))
}
