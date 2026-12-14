package reconciler

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"time"

	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Entries are ordered for shutdown. Provider-owned children stay under their
// native owner, even after the installation goes away.
type serviceTarget struct {
	obj          client.Object
	id           string
	parent       string
	root         bool
	verifyOrphan func() error
	beforeDelete func(context.Context, client.Client) (bool, error)
}

type serviceInventory struct {
	targets     []serviceTarget
	claimLabels map[string]string
}

func (v *serviceInventory) add(obj client.Object, name string) *serviceTarget {
	obj.SetName(name)
	v.targets = append(v.targets, serviceTarget{obj: obj})
	return &v.targets[len(v.targets)-1]
}

func (v *serviceInventory) root(obj client.Object, name string) *serviceTarget {
	t := v.add(obj, name)
	t.root = true
	return t
}

// Restrict existing renderers to the exact inventory discovered on this pass.
// An object appearing between discovery and a read must never be overwritten.
type serviceClient struct {
	client.Client
	i       Instance
	targets map[string]serviceTarget
}

func (c *serviceClient) identity(obj client.Object) (string, error) {
	gvk, err := c.GroupVersionKindFor(obj)
	if err != nil {
		return "", err
	}
	return gvk.Kind + "/" + obj.GetName(), nil
}

func (c *serviceClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	err := c.Client.Get(ctx, key, obj, opts...)
	if err != nil || key.Namespace != c.i.GetNamespace() {
		return err
	}
	id, err := c.identity(obj)
	if err != nil {
		return err
	}
	if t, known := c.targets[id]; known && (c.i.State.Resources[id] != obj.GetUID() || !c.owned(t, obj)) {
		return fmt.Errorf("unexpected identity for %s", id)
	}
	return nil
}

func (c *serviceClient) owned(target serviceTarget, obj client.Object) bool {
	if target.parent != "" {
		return soleOwner(obj, c.i.State.Resources[target.parent])
	}
	return soleOwner(obj, c.i.GetUID())
}

func (c *serviceClient) Update(ctx context.Context, obj client.Object, opts ...client.UpdateOption) error {
	id, err := c.identity(obj)
	if err != nil {
		return err
	}
	t, ok := c.targets[id]
	if !ok || c.i.GetNamespace() != obj.GetNamespace() || c.i.State.Resources[id] != obj.GetUID() || obj.GetResourceVersion() == "" || !c.owned(t, obj) {
		return fmt.Errorf("unverified update of %s", id)
	}
	return c.Client.Update(ctx, obj, opts...)
}

func (c *serviceClient) Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error {
	id, err := c.identity(obj)
	if err != nil {
		return err
	}
	target, ok := c.targets[id]
	if !ok || c.i.State.Resources[id] != "" || c.i.GetNamespace() != obj.GetNamespace() {
		return fmt.Errorf("unplanned creation of %s", id)
	}
	if !c.owned(target, obj) {
		return fmt.Errorf("incorrect owner for %s", id)
	}
	if err = c.Client.Create(ctx, obj, opts...); err != nil {
		return err
	}
	c.i.State.Resources[id] = obj.GetUID()
	return nil
}

func soleOwner(obj client.Object, uid types.UID) bool {
	refs := obj.GetOwnerReferences()
	return uid != "" && len(refs) == 1 && refs[0].UID == uid
}

func (c *serviceClient) discover(ctx context.Context, w *v2.WeightsAndBiases, inventory serviceInventory, purging bool) ([]serviceTarget, error) {
	i := c.i
	var transfer []client.Object
	var live []serviceTarget
	for _, t := range inventory.targets {
		obj := t.obj
		obj.SetNamespace(i.GetNamespace())
		id, err := c.identity(obj)
		if err != nil {
			return nil, err
		}
		t.id = id
		c.targets[id] = t
		old := i.State.Resources[id]
		err = c.Client.Get(ctx, client.ObjectKeyFromObject(obj), obj)
		if apierrors.IsNotFound(err) {
			if old != "" && !purging {
				return nil, fmt.Errorf("recorded %s disappeared", id)
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		if old != "" && old != obj.GetUID() {
			return nil, fmt.Errorf("recorded %s was replaced", id)
		}
		if !obj.GetDeletionTimestamp().IsZero() && !purging {
			return nil, fmt.Errorf("%s is terminating", id)
		}
		switch {
		case t.parent != "":
			if !soleOwner(obj, i.State.Resources[t.parent]) {
				return nil, fmt.Errorf("unverified provider Secret %s", id)
			}
		case soleOwner(obj, i.GetUID()):
		case !i.State.Adopted && obj.GetNamespace() == w.Namespace && soleOwner(obj, w.UID) && obj.GetOwnerReferences()[0].Kind == "WeightsAndBiases":
			transfer = append(transfer, obj)
		case !i.State.Adopted && t.verifyOrphan != nil && len(obj.GetOwnerReferences()) == 0:
			if err := t.verifyOrphan(); err != nil {
				return nil, err
			}
			transfer = append(transfer, obj)
		default:
			return nil, fmt.Errorf("refusing to adopt foreign %s", id)
		}
		i.State.Resources[id] = obj.GetUID()
		live = append(live, t)
	}
	if i.managed {
		if err := c.discoverStorage(ctx, w, inventory.claimLabels, purging); err != nil {
			return nil, err
		}
	}
	for _, obj := range transfer {
		before := obj.DeepCopyObject().(client.Object)
		if err := common.SetInstanceController(i.Object, c.Scheme(), obj); err != nil {
			return nil, err
		}
		if err := c.Patch(ctx, obj, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
			return nil, err
		}
	}
	return live, nil
}

func (c *serviceClient) discoverStorage(ctx context.Context, w *v2.WeightsAndBiases, claimLabels map[string]string, purge bool) error {
	i := c.i
	ns := client.InNamespace(i.GetNamespace())
	workloads := &appsv1.StatefulSetList{}
	if err := c.List(ctx, workloads, ns); err != nil {
		return err
	}
	roots := map[types.UID]bool{}
	for id, t := range c.targets {
		if uid := i.State.Resources[id]; t.root && uid != "" {
			roots[uid] = true
		}
	}
	seen := map[string]bool{}
	var sets []*appsv1.StatefulSet
	for j := range workloads.Items {
		sts := &workloads.Items[j]
		refs := sts.OwnerReferences
		if len(refs) != 1 || !roots[refs[0].UID] {
			continue
		}
		id := "StatefulSet/" + sts.Name
		i.State.Resources[id] = sts.UID
		seen[id] = true
		sets = append(sets, sts)
	}
	for id := range i.State.Resources {
		if strings.HasPrefix(id, "StatefulSet/") && !seen[id] && purge {
			delete(i.State.Resources, id)
		}
	}
	claims := &corev1.PersistentVolumeClaimList{}
	if err := c.List(ctx, claims, ns); err != nil {
		return err
	}
	for j := range claims.Items {
		pvc := &claims.Items[j]
		id := "PersistentVolumeClaim/" + pvc.Name
		uid := i.State.Resources[id]
		if uid != "" && uid != pvc.UID {
			return fmt.Errorf("recorded %s was replaced", id)
		}
		verified := uid != ""
		for _, sts := range sets {
			// A mounted pre-existing claim can belong to the user. Only a
			// provider owner or a controller-created claim template proves provenance.
			for _, owner := range pvc.OwnerReferences {
				if roots[owner.UID] || owner.UID == sts.UID {
					verified = true
				}
			}
			for _, template := range sts.Spec.VolumeClaimTemplates {
				if claimFor(pvc.Name, sts.Name) && pvc.Name[:strings.LastIndexByte(pvc.Name, '-')] == template.Name+"-"+sts.Name {
					verified = true
				}
			}
		}
		if !verified {
			continue
		}
		for _, owner := range pvc.OwnerReferences {
			if !roots[owner.UID] && (owner.Kind != "StatefulSet" || i.State.Resources["StatefulSet/"+owner.Name] != owner.UID) {
				return fmt.Errorf("shared claim %s", pvc.Name)
			}
		}
		if app := pvc.Labels[common.WandbNameLabel]; app != "" && app != w.Name {
			return fmt.Errorf("foreign claim %s", pvc.Name)
		}
		if ns := pvc.Labels[common.WandbNamespaceLabel]; ns != "" && ns != w.Namespace {
			return fmt.Errorf("foreign claim namespace for %s", pvc.Name)
		}
		seen[id] = true
		i.State.Resources[id] = pvc.UID
		if !purge && len(claimLabels) > 0 && !common.HasAllLabelKeys(pvc.Labels, claimLabels) {
			before := pvc.DeepCopy()
			if pvc.Labels == nil {
				pvc.Labels = map[string]string{}
			}
			maps.Copy(pvc.Labels, claimLabels)
			if err := c.Patch(ctx, pvc, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
				return err
			}
		}
	}
	for id := range i.State.Resources {
		if !purge && strings.HasPrefix(id, "PersistentVolumeClaim/") && !seen[id] {
			return fmt.Errorf("recorded %s disappeared", id)
		}
	}
	return nil
}

func deleteInstanceObject(ctx context.Context, c client.Client, obj client.Object) error {
	uid, rv := obj.GetUID(), obj.GetResourceVersion()
	if !obj.GetDeletionTimestamp().IsZero() {
		return nil
	}
	return client.IgnoreNotFound(c.Delete(ctx, obj, client.Preconditions{UID: &uid, ResourceVersion: &rv}, client.PropagationPolicy(metav1.DeletePropagationForeground)))
}

func (i Instance) purge(ctx context.Context, c client.Client, live []serviceTarget) (time.Duration, error) {
	const retry = 2 * time.Second
	for _, t := range live {
		if t.root {
			if t.beforeDelete != nil && t.obj.GetDeletionTimestamp().IsZero() {
				if stopped, err := t.beforeDelete(ctx, c); err != nil || !stopped {
					return retry, err
				}
			}
			return retry, deleteInstanceObject(ctx, c, t.obj)
		}
	}
	for id := range i.State.Resources {
		if strings.HasPrefix(id, "StatefulSet/") {
			return retry, nil
		}
	}
	for _, t := range live {
		if t.parent != "" {
			return retry, nil
		}
		if err := deleteInstanceObject(ctx, c, t.obj); err != nil {
			return 0, err
		}
	}
	if len(live) > 0 {
		return retry, nil
	}
	for id, uid := range i.State.Resources {
		name, ok := strings.CutPrefix(id, "PersistentVolumeClaim/")
		if !ok {
			continue
		}
		claim := &corev1.PersistentVolumeClaim{}
		err := c.Get(ctx, client.ObjectKey{Namespace: i.GetNamespace(), Name: name}, claim)
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return 0, err
		}
		if uid != claim.UID {
			return 0, fmt.Errorf("recorded %s was replaced", id)
		}
		return retry, deleteInstanceObject(ctx, c, claim)
	}
	i.State.Released = v2.PurgeOnDelete
	i.State.Ready = false
	return 0, nil
}
