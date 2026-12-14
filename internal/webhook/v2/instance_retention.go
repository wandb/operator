package v2

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"

	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/reconciler"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

// Use a separate route so a beta webhook cannot approve deletion during the rolling upgrade.
type instanceDeleteGuard struct{ reader client.Reader }

func (g instanceDeleteGuard) Handle(ctx context.Context, req admission.Request) admission.Response {
	var old metav1.PartialObjectMetadata
	if err := json.Unmarshal(req.OldObject.Raw, &old); err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	if !old.DeletionTimestamp.IsZero() {
		return admission.Allowed("already terminating")
	}
	w := &v2.WeightsAndBiases{}
	if err := g.reader.Get(ctx, client.ObjectKeyFromObject(&old), w); err != nil {
		return admission.Errored(http.StatusInternalServerError, err)
	}
	if old.UID != w.UID || old.ResourceVersion != w.ResourceVersion {
		return admission.Denied("installation changed, retry deletion")
	}
	if err := reconciler.CheckInstanceDeletion(ctx, g.reader, w); err != nil {
		return admission.Denied(err.Error())
	}
	if len(w.Spec.Redis) == 0 && len(w.Status.RedisInstances) == 0 && len(w.Status.InfraInstances) == 0 {
		return admission.Allowed("no service instances")
	}
	if !slices.Contains(w.Finalizers, reconciler.CleanupFinalizer) {
		return admission.Denied("waiting for the W&B cleanup finalizer")
	}
	for key := range w.Spec.Redis {
		if w.Status.RedisInstances[key].UID == "" {
			return admission.Denied(fmt.Sprintf("waiting for Redis %q to be registered", key))
		}
	}
	for key, ref := range w.Status.RedisInstances {
		i := &v2.RedisInstance{}
		if err := g.reader.Get(ctx, client.ObjectKey{Namespace: ref.Namespace, Name: ref.Name}, i); err != nil {
			return admission.Errored(http.StatusConflict, err)
		}
		if ref.UID == "" || ref.UID != i.UID || i.Spec.InstallationUID != w.UID || i.Spec.Key != key ||
			i.Spec.Installation != w.Name || i.Spec.InstallationNamespace != w.Namespace || !i.Status.Adopted ||
			len(i.OwnerReferences) > 0 || !i.DeletionTimestamp.IsZero() || i.Status.Released != "" {
			return admission.Denied(fmt.Sprintf("Redis %q ownership transfer is incomplete, retry deletion after adoption", key))
		}
	}
	return admission.Allowed("service instances are independent")
}
