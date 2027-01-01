package v2

import (
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/types"
)

// InstanceReference binds a logical key to one object. CreationID protects
// retries until the apiserver has assigned a UID.
type InstanceReference struct {
	Name       string    `json:"name,omitempty"`
	Namespace  string    `json:"namespace,omitempty"`
	UID        types.UID `json:"uid,omitempty"`
	CreationID string    `json:"creationID,omitempty"`
}

// InstanceSummary persists through removal of a spec key. Older installations
// have health fields but no reference until the first successful registration.
type InstanceSummary struct {
	Ref                 InstanceReference            `json:"ref,omitempty"`
	Ready               bool                         `json:"ready"`
	State               string                       `json:"state,omitempty"`
	ConnectionSecretRef *corev1.LocalObjectReference `json:"connectionSecretRef,omitempty"`
	// The CRD upgrades before the beta.9/10 writer stops. Pruning its connection
	// can make it overwrite live broker settings. Registration replaces the summary.
	// +kubebuilder:validation:Type=object
	// +kubebuilder:pruning:PreserveUnknownFields
	LegacyConnection *apiextensionsv1.JSON `json:"connection,omitempty"`
	OnDelete         OnDeletePolicy        `json:"onDelete,omitempty"`
	// Release is the requested action. The instance acknowledges it in status.released.
	Release OnDeletePolicy `json:"release,omitempty"`
	// Purged checkpoints the acknowledgement before the instance itself is deleted.
	Purged bool `json:"purged,omitempty"`
}

const (
	InstanceAdoptBeta = "AdoptBeta"
	InstanceActive    = "Active"
	InstanceDetach    = "Detach"
	InstancePurge     = "Purge"
)

// InstanceInputs identifies the requesting installation and its resolved, non-secret inputs.
type InstanceInputs struct {
	// The parent activates this exact UID only after persisting its registration.
	BoundUID types.UID `json:"boundUID,omitempty"`
	// +kubebuilder:validation:Enum=AdoptBeta;Active;Retired;Detach;Purge
	Phase                 string            `json:"phase,omitempty"`
	ObjectStoreName       string            `json:"objectStoreName,omitempty"`
	ObjectStoreNamespace  string            `json:"objectStoreNamespace,omitempty"`
	Installation          string            `json:"installation"`
	InstallationNamespace string            `json:"installationNamespace"`
	InstallationUID       types.UID         `json:"installationUID"`
	Key                   string            `json:"key"`
	Configured            bool              `json:"configured,omitempty"`
	Images                map[string]string `json:"images,omitempty"`
	ExternalGeneration    int64             `json:"externalGeneration,omitempty"`
	ObjectStoreKey        string            `json:"objectStoreKey,omitempty"`
	ObjectStoreUID        types.UID         `json:"objectStoreUID,omitempty"`
}

type InstanceStatus struct {
	WBInfraStatus       `json:",inline"`
	ConnectionSecretRef *corev1.LocalObjectReference `json:"connectionSecretRef,omitempty"`
	ObservedGeneration  int64                        `json:"observedGeneration,omitempty"`
	Resources           map[string]types.UID         `json:"resources,omitempty"`
	Adopted             bool                         `json:"adopted,omitempty"`
	Released            OnDeletePolicy               `json:"released,omitempty"`
}
