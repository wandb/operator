package reconciler

import (
	"strings"

	v2 "github.com/wandb/operator/api/v2"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	trackingID     = "argocd.argoproj.io/tracking-id"
	installationID = "argocd.argoproj.io/installation-id"
	syncOptions    = "argocd.argoproj.io/sync-options"
)

// A non-self-referencing tracking annotation displays the independent instance alongside W&B.
func trackInstance(i client.Object, w *v2.WeightsAndBiases) {
	annotations := i.GetAnnotations()
	if annotations == nil {
		annotations = map[string]string{}
	}
	var options []string
	for _, option := range strings.Split(annotations[syncOptions], ",") {
		option = strings.TrimSpace(option)
		if option != "" && option != "Prune=false" && option != "Delete=false" {
			options = append(options, option)
		}
	}
	delete(annotations, trackingID)
	delete(annotations, installationID)
	delete(annotations, syncOptions)
	if w != nil && w.Annotations[trackingID] != "" {
		annotations[trackingID] = w.Annotations[trackingID]
		if id := w.Annotations[installationID]; id != "" {
			annotations[installationID] = id
		}
		options = append(options, "Prune=false", "Delete=false")
	}
	if len(options) > 0 {
		annotations[syncOptions] = strings.Join(options, ",")
	}
	i.SetAnnotations(annotations)
}
