package v2

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/reconciler"
	admissionv1 "k8s.io/api/admission/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

type instanceAdmissionGuard struct {
	reader   client.Reader
	operator string
}

// +kubebuilder:webhook:path=/validate-instance,mutating=false,failurePolicy=fail,sideEffects=None,groups=apps.wandb.com,resources=mysqlinstances;mysqlinstances/status;redisinstances;redisinstances/status;objectstoreinstances;objectstoreinstances/status;clickhouseinstances;clickhouseinstances/status;bufstreaminstances;bufstreaminstances/status,verbs=create;update;delete,versions=v2,name=instance.apps.wandb.com,admissionReviewVersions=v1

func SetupInstanceWebhookWithManager(mgr ctrl.Manager, namespace, serviceAccount string) error {
	if namespace == "" || serviceAccount == "" {
		return fmt.Errorf("instance admission requires the operator pod namespace and service account")
	}
	guard := instanceAdmissionGuard{
		reader:   mgr.GetAPIReader(),
		operator: "system:serviceaccount:" + namespace + ":" + serviceAccount,
	}
	mgr.GetWebhookServer().Register("/validate-instance", &admission.Webhook{Handler: guard})
	return nil
}

func (g instanceAdmissionGuard) Handle(ctx context.Context, req admission.Request) admission.Response {
	operator := g.operator != "" && req.UserInfo.Username == g.operator
	switch req.Operation {
	case admissionv1.Create, admissionv1.Update:
		if operator {
			return admission.Allowed("operator write")
		}
		if req.Operation == admissionv1.Update && req.SubResource == "" && g.gcUpdate(ctx, req) {
			return admission.Allowed("Kubernetes garbage collection")
		}
	case admissionv1.Delete:
		if operator {
			return g.delete(ctx, req)
		}
	}
	return admission.Denied("only the operator may manage infrastructure instances")
}

// A queued GC DELETE can arrive even after detach removed the owner reference.
// Require positive authorization for this exact object on every DELETE.
func (g instanceAdmissionGuard) delete(ctx context.Context, req admission.Request) admission.Response {
	obj := reconciler.NewInstance(req.Kind.Kind)
	var opts metav1.DeleteOptions
	if obj == nil || json.Unmarshal(req.OldObject.Raw, obj) != nil || json.Unmarshal(req.Options.Raw, &opts) != nil {
		return admission.Denied("missing instance or DELETE options")
	}
	i := reconciler.InstanceFor(obj)
	p := opts.Preconditions
	if p == nil || p.UID == nil || *p.UID != i.GetUID() || p.ResourceVersion == nil || *p.ResourceVersion != i.GetResourceVersion() {
		return admission.Denied(reconciler.InstanceAdmissionDenied)
	}
	if i.GetUID() == "" || i.Inputs.BoundUID != i.GetUID() || i.Inputs.Phase != v2.InstancePurge || i.State.Released != v2.PurgeOnDelete {
		return admission.Denied("instance has not confirmed purge")
	}
	w := g.terminatingParent(ctx, i)
	if w == nil || !slices.Contains(w.Finalizers, reconciler.CleanupFinalizer) {
		return admission.Denied("no matching terminating installation")
	}
	s := reconciler.InstanceSummaries(w, i.Kind)[i.Inputs.Key]
	if s.Ref.UID != i.GetUID() || s.Ref.Name != i.GetName() || s.Ref.Namespace != i.GetNamespace() || s.Release != v2.PurgeOnDelete || !s.Purged {
		return admission.Denied("installation has not confirmed purge of this instance")
	}
	return admission.Allowed("confirmed instance purge")
}

func (g instanceAdmissionGuard) terminatingParent(ctx context.Context, i reconciler.Instance) *v2.WeightsAndBiases {
	w := &v2.WeightsAndBiases{}
	key := client.ObjectKey{Namespace: i.Inputs.InstallationNamespace, Name: i.Inputs.Installation}
	if err := g.reader.Get(ctx, key, w); err != nil || w.UID != i.Inputs.InstallationUID || w.DeletionTimestamp.IsZero() {
		return nil
	}
	if len(i.GetOwnerReferences()) > 0 {
		owner := metav1.GetControllerOf(i.Object)
		if len(i.GetOwnerReferences()) != 1 || owner == nil || owner.Kind != "WeightsAndBiases" || owner.APIVersion != v2.GroupVersion.String() || owner.UID != w.UID || owner.Name != w.Name || i.GetNamespace() != w.Namespace {
			return nil
		}
	}
	return w
}

// GC must be able to unlink an orphan or finish an already admitted foreground
// deletion. Permit only that exact change, without relying on a GC username.
func (g instanceAdmissionGuard) gcUpdate(ctx context.Context, req admission.Request) bool {
	old, next := reconciler.NewInstance(req.Kind.Kind), reconciler.NewInstance(req.Kind.Kind)
	if old == nil || json.Unmarshal(req.OldObject.Raw, old) != nil || json.Unmarshal(req.Object.Raw, next) != nil {
		return false
	}
	old.SetManagedFields(nil)
	next.SetManagedFields(nil)
	switch {
	case len(old.GetOwnerReferences()) == 1 && len(next.GetOwnerReferences()) == 0:
		w := g.terminatingParent(ctx, reconciler.InstanceFor(old))
		if w == nil || !slices.Contains(w.Finalizers, metav1.FinalizerOrphanDependents) {
			return false
		}
		old.SetOwnerReferences(nil)
	case !old.GetDeletionTimestamp().IsZero() && controllerutil.RemoveFinalizer(old, metav1.FinalizerDeleteDependents):
	default:
		return false
	}
	return equality.Semantic.DeepEqual(old, next)
}
