package v2

import (
	"k8s.io/apimachinery/pkg/types"
)

// InstanceRef survives removal of a spec key so cleanup cannot lose its target.
type InstanceRef struct {
	Name       string         `json:"name"`
	Namespace  string         `json:"namespace"`
	UID        types.UID      `json:"uid,omitempty"`
	CreationID string         `json:"creationID,omitempty"`
	OnDelete   OnDeletePolicy `json:"onDelete"`
	Release    OnDeletePolicy `json:"release,omitempty"`
	Purged     bool           `json:"purged,omitempty"`
}

// InstanceInputs identifies the requesting installation and its resolved, non-secret inputs.
type InstanceInputs struct {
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
	WBInfraStatus      `json:",inline"`
	ObservedGeneration int64                `json:"observedGeneration,omitempty"`
	Resources          map[string]types.UID `json:"resources,omitempty"`
	Adopted            bool                 `json:"adopted,omitempty"`
	Released           OnDeletePolicy       `json:"released,omitempty"`
}
