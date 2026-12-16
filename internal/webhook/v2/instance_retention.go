package v2

import (
	"context"
	"encoding/json"
	"net/http"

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
		return admission.Denied(reconciler.InstallationAdmissionDenied + ": " + err.Error())
	}
	return admission.Allowed("service ownership verified")
}
