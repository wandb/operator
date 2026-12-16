package v2

import (
	"context"
	"encoding/json"
	"net/http"

	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/reconciler"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

func (v *WeightsAndBiasesCustomValidator) validateReattachment(ctx context.Context, next, old *v2.WeightsAndBiases) field.ErrorList {
	uid, requested := next.Annotations[reconciler.AdoptFromUID]
	path := field.NewPath("metadata", "annotations").Key(reconciler.AdoptFromUID)
	if old != nil {
		previous, present := old.Annotations[reconciler.AdoptFromUID]
		if !present && !requested {
			return nil
		}
		changed := present != requested || previous != uid
		if reconciler.Reattaching(old) {
			if changed {
				return field.ErrorList{field.Forbidden(path, "wait for reattachment to finish before changing the source UID")}
			}
			return validateReattachingInstances(&next.Spec, &old.Spec)
		}
		// Rechecking after the first transfer would reject the operator's own updates.
		if !changed {
			return nil
		}
	}
	if !requested {
		return nil
	}
	if uid == "" {
		return field.ErrorList{field.Required(path, "specify the UID of the original installation")}
	}
	if v.reader == nil || v.scheme == nil {
		return field.ErrorList{field.Forbidden(path, "cannot verify detached infrastructure")}
	}
	if err := reconciler.CheckReattachment(ctx, v.reader, v.scheme, next); err != nil {
		return field.ErrorList{field.Invalid(path, uid, err.Error())}
	}
	return nil
}

func validateReattachingInstances(next, old *v2.WeightsAndBiasesSpec) field.ErrorList {
	var errs field.ErrorList
	for _, input := range []struct {
		name      string
		next, old any
	}{
		{"mysql", next.MySQL, old.MySQL},
		{"redis", next.Redis, old.Redis},
		{"clickhouse", next.ClickHouse, old.ClickHouse},
		{"objectStore", next.ObjectStore, old.ObjectStore},
		{"kafka", next.Kafka, old.Kafka},
		{"retentionPolicy", next.RetentionPolicy, old.RetentionPolicy},
		{"size", next.Size, old.Size},
	} {
		if !equality.Semantic.DeepEqual(input.next, input.old) {
			errs = append(errs, field.Forbidden(field.NewPath("spec", input.name), "wait for reattachment to finish before changing instance settings"))
		}
	}
	return errs
}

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
		return admission.Denied(reconciler.InstallationAdmissionDenied + ": " + err.Error())
	}
	return admission.Allowed("service ownership verified")
}
