package reconciler

import (
	"context"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"time"

	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/controller/infra/managed/mysql/moco"
	"github.com/wandb/operator/internal/observability/supportbundle"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Entries are ordered for shutdown. Provider-owned children stay under their
// native owner, even after the installation goes away.
type serviceTarget struct {
	obj          client.Object
	id           string
	parent       string
	root         bool
	instanceOnly bool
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

// Constrain renderer writes to the declared targets and their recorded identities.
type serviceClient struct {
	client.Client
	owner   client.Object
	state   *v2.InstanceStatus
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
	if err != nil || key.Namespace != c.owner.GetNamespace() {
		return err
	}
	id, err := c.identity(obj)
	if err != nil {
		return err
	}
	t, known := c.targets[id]
	if !known {
		return nil
	}
	if !obj.GetDeletionTimestamp().IsZero() || !c.owned(t, obj) {
		return fmt.Errorf("unexpected owner or terminating %s", id)
	}
	// A successful Create may outlive a failed status write. Recover only the exact controller's target.
	if c.state.Resources[id] == "" {
		ref := metav1.GetControllerOf(obj)
		gvk, err := c.GroupVersionKindFor(c.owner)
		if err != nil {
			return err
		}
		if t.parent != "" || (ref != nil && ref.Name == c.owner.GetName() && ref.Kind == gvk.Kind && ref.APIVersion == gvk.GroupVersion().String()) {
			c.state.Resources[id] = obj.GetUID()
		}
	}
	if c.state.Resources[id] != obj.GetUID() {
		return fmt.Errorf("unexpected identity for %s", id)
	}
	return nil
}

func (c *serviceClient) owned(target serviceTarget, obj client.Object) bool {
	if target.parent != "" {
		return soleOwner(obj, c.state.Resources[target.parent])
	}
	return soleOwner(obj, c.owner.GetUID())
}

func (c *serviceClient) Update(ctx context.Context, obj client.Object, opts ...client.UpdateOption) error {
	id, err := c.identity(obj)
	if err != nil {
		return err
	}
	t, ok := c.targets[id]
	if !ok || c.owner.GetNamespace() != obj.GetNamespace() || c.state.Resources[id] != obj.GetUID() || obj.GetResourceVersion() == "" || !c.owned(t, obj) {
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
	if !ok || c.state.Resources[id] != "" || c.owner.GetNamespace() != obj.GetNamespace() {
		return fmt.Errorf("unplanned creation of %s", id)
	}
	if !c.owned(target, obj) {
		return fmt.Errorf("incorrect owner for %s", id)
	}
	if err = c.Client.Create(ctx, obj, opts...); err != nil {
		return err
	}
	c.state.Resources[id] = obj.GetUID()
	return nil
}

func soleOwner(obj client.Object, uid types.UID) bool {
	refs := obj.GetOwnerReferences()
	return uid != "" && len(refs) == 1 && refs[0].UID == uid
}

func (c *serviceClient) allow(inventory serviceInventory) error {
	c.targets = make(map[string]serviceTarget, len(inventory.targets))
	for j := range inventory.targets {
		t := &inventory.targets[j]
		t.obj.SetNamespace(c.owner.GetNamespace())
		id, err := c.identity(t.obj)
		if err != nil {
			return err
		}
		t.id = id
		c.targets[id] = *t
	}
	return nil
}

func (c *serviceClient) discover(ctx context.Context, w *v2.WeightsAndBiases, inventory serviceInventory, purging bool) ([]serviceTarget, error) {
	if purging {
		inventory.includeRecordedAccounts(c.state)
	}
	if err := c.allow(inventory); err != nil {
		return nil, err
	}
	var transfer []client.Object
	var live []serviceTarget
	var managed bool
	for _, t := range inventory.targets {
		managed = managed || t.root
		obj, id := t.obj, t.id
		old := c.state.Resources[id]
		err := c.Client.Get(ctx, client.ObjectKeyFromObject(obj), obj)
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
			if !soleOwner(obj, c.state.Resources[t.parent]) {
				return nil, fmt.Errorf("unverified provider object %s", id)
			}
		case soleOwner(obj, c.owner.GetUID()):
		case !t.instanceOnly && !purging && !c.state.Adopted && legacyInstallationOwner(obj, w):
			transfer = append(transfer, obj)
		case !purging && !c.state.Adopted && t.verifyOrphan != nil && len(obj.GetOwnerReferences()) == 0:
			if err := t.verifyOrphan(); err != nil {
				return nil, err
			}
			transfer = append(transfer, obj)
		default:
			return nil, fmt.Errorf("refusing to adopt foreign %s", id)
		}
		c.state.Resources[id] = obj.GetUID()
		live = append(live, t)
	}
	if managed {
		if err := c.discoverStorage(ctx, c.Client, client.ObjectKeyFromObject(w), inventory.claimLabels, purging); err != nil {
			return nil, err
		}
	}
	for _, obj := range transfer {
		before := obj.DeepCopyObject().(client.Object)
		if err := common.SetInstanceController(c.owner, c.Scheme(), obj); err != nil {
			return nil, err
		}
		if err := c.Patch(ctx, obj, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
			return nil, err
		}
	}
	return live, nil
}

func legacyInstallationOwner(obj client.Object, w *v2.WeightsAndBiases) bool {
	// A disabled support bundle may still be waiting for cleanup during an upgrade.
	if obj.GetLabels()[common.WandbComponentLabel] == supportbundle.Component {
		return false
	}
	if obj.GetNamespace() != w.Namespace || !soleOwner(obj, w.UID) {
		return false
	}
	ref := obj.GetOwnerReferences()[0]
	return ref.Kind == "WeightsAndBiases" && ref.Name == w.Name
}

func (c *serviceClient) discoverStorage(ctx context.Context, reader client.Reader, w client.ObjectKey, claimLabels map[string]string, purge bool, opts ...client.ListOption) error {
	opts = append(opts, client.InNamespace(c.owner.GetNamespace()))
	workloads := &appsv1.StatefulSetList{}
	if err := reader.List(ctx, workloads, opts...); err != nil {
		return err
	}
	claims := &corev1.PersistentVolumeClaimList{}
	if err := reader.List(ctx, claims, opts...); err != nil {
		return err
	}
	return c.recordStorage(ctx, w, claimLabels, purge, workloads, claims)
}

func claimParts(name, workload string) (template string, ordinal int, ok bool) {
	last := strings.LastIndexByte(name, '-')
	if last < 0 {
		return "", 0, false
	}
	template, ok = strings.CutSuffix(name[:last], "-"+workload)
	if !ok {
		return "", 0, false
	}
	suffix := name[last+1:]
	ordinal, err := strconv.Atoi(suffix)
	return template, ordinal, err == nil && ordinal >= 0 && strconv.Itoa(ordinal) == suffix
}

func hasClaimTemplate(sts *appsv1.StatefulSet, name string) bool {
	for i := range sts.Spec.VolumeClaimTemplates {
		if sts.Spec.VolumeClaimTemplates[i].Name == name {
			return true
		}
	}
	return false
}

// An ownerless claim needs both an allocated ordinal and a matching selector.
// A name alone could also be a collision with a future scale-out.
func (c *serviceClient) matchesClaimTemplate(sts *appsv1.StatefulSet, pvc *corev1.PersistentVolumeClaim) (bool, error) {
	template, ordinal, ok := claimParts(pvc.Name, sts.Name)
	if !ok || ordinal >= int(ptr.Deref(sts.Spec.Replicas, 1)) || !hasClaimTemplate(sts, template) {
		return false, nil
	}
	selector, err := metav1.LabelSelectorAsSelector(sts.Spec.Selector)
	if err != nil || selector.Empty() || !selector.Matches(labels.Set(pvc.Labels)) {
		return false, fmt.Errorf("cannot verify claim %s against StatefulSet %s", pvc.Name, sts.Name)
	}
	if db, ok := c.owner.(*v2.MySQLInstance); ok && !moco.IsClusterSelector(sts.Spec.Selector, db.Name) {
		return false, fmt.Errorf("cannot verify MySQL claim %s against StatefulSet %s", pvc.Name, sts.Name)
	}
	return true, nil
}

func (c *serviceClient) recordStorage(ctx context.Context, w client.ObjectKey, claimLabels map[string]string, purge bool, workloads *appsv1.StatefulSetList, claims *corev1.PersistentVolumeClaimList) error {
	roots := map[types.UID]bool{}
	for id, t := range c.targets {
		if uid := c.state.Resources[id]; t.root && uid != "" {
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
		c.state.Resources[id] = sts.UID
		seen[id] = true
		sets = append(sets, sts)
	}
	for id := range c.state.Resources {
		if strings.HasPrefix(id, "StatefulSet/") && !seen[id] && purge {
			delete(c.state.Resources, id)
		}
	}
	for j := range claims.Items {
		pvc := &claims.Items[j]
		id := "PersistentVolumeClaim/" + pvc.Name
		uid := c.state.Resources[id]
		if uid != "" && uid != pvc.UID {
			return fmt.Errorf("recorded %s was replaced", id)
		}
		verified := uid != ""
		// A provider may own a claim even before its StatefulSet is visible.
		for _, owner := range pvc.OwnerReferences {
			if roots[owner.UID] || (owner.Kind == "StatefulSet" && owner.UID != "" && owner.UID == c.state.Resources["StatefulSet/"+owner.Name]) {
				verified = true
			}
		}
		for _, sts := range sets {
			if verified {
				break
			}
			match, err := c.matchesClaimTemplate(sts, pvc)
			if err != nil {
				return err
			}
			verified = match
		}
		if !verified {
			continue
		}
		for _, owner := range pvc.OwnerReferences {
			if !roots[owner.UID] && (owner.Kind != "StatefulSet" || c.state.Resources["StatefulSet/"+owner.Name] != owner.UID) {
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
		c.state.Resources[id] = pvc.UID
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
	for id := range c.state.Resources {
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

func (sc *serviceClient) purgeResources(ctx context.Context, live []serviceTarget) (time.Duration, error) {
	c := sc.Client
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
	for id := range sc.state.Resources {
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
	for id, uid := range sc.state.Resources {
		name, ok := strings.CutPrefix(id, "PersistentVolumeClaim/")
		if !ok {
			continue
		}
		claim := &corev1.PersistentVolumeClaim{}
		err := c.Get(ctx, client.ObjectKey{Namespace: sc.owner.GetNamespace(), Name: name}, claim)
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
	sc.state.Released = v2.PurgeOnDelete
	sc.state.Ready = false
	return 0, nil
}

// The active path looks up only a provider's descendants in the manager cache.
// Adoption and purge still use a live inventory while lineage is visible.
func (c *serviceClient) observeStorage(ctx context.Context, storage client.Reader, inputs v2.InstanceInputs) error {
	if storage == nil {
		return nil
	}
	ns := client.InNamespace(c.owner.GetNamespace())
	workloads := &appsv1.StatefulSetList{}
	keys := map[string]bool{}
	for id, t := range c.targets {
		uid := c.state.Resources[id]
		if !t.root || uid == "" {
			continue
		}
		list := &appsv1.StatefulSetList{}
		keys[string(uid)] = true
		if err := storage.List(ctx, list, ns, client.MatchingFields{StorageIndex: string(uid)}); err != nil {
			return err
		}
		workloads.Items = append(workloads.Items, list.Items...)
		for j := range list.Items {
			sts := &list.Items[j]
			keys[string(sts.UID)] = true
			for _, template := range sts.Spec.VolumeClaimTemplates {
				keys["claim/"+template.Name+"-"+sts.Name] = true
			}
		}
	}
	for id := range c.state.Resources {
		if strings.HasPrefix(id, "PersistentVolumeClaim/") {
			keys[id] = true
		}
	}
	claims := &corev1.PersistentVolumeClaimList{}
	seen := map[types.UID]bool{}
	for key := range keys {
		list := &corev1.PersistentVolumeClaimList{}
		if err := storage.List(ctx, list, ns, client.MatchingFields{StorageIndex: key}); err != nil {
			return err
		}
		for j := range list.Items {
			claim := &list.Items[j]
			if !seen[claim.UID] {
				claims.Items = append(claims.Items, *claim)
				seen[claim.UID] = true
			}
		}
	}
	return c.recordStorage(ctx, client.ObjectKey{Name: inputs.Installation, Namespace: inputs.InstallationNamespace}, nil, false, workloads, claims)
}

const StorageIndex = "instanceStorage"
