package v2

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// RedisInstanceSpec contains resolved inputs. External credentials stay in the original installation.
type RedisInstanceSpec struct {
	Installation          string                        `json:"installation"`
	InstallationNamespace string                        `json:"installationNamespace"`
	InstallationUID       types.UID                     `json:"installationUID"`
	Key                   string                        `json:"key"`
	Managed               *ManagedRedisSpec             `json:"managed,omitempty"`
	Images                map[string]string             `json:"images,omitempty"`
	ImagePullSecrets      []corev1.LocalObjectReference `json:"imagePullSecrets,omitempty"`
	ExternalGeneration    int64                         `json:"externalGeneration,omitempty"`
}

type RedisInstanceStatus struct {
	WBInfraStatus      `json:",inline"`
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// The first verified topology survives resizing and temporary loss of a provider object.
	// +kubebuilder:validation:Enum=Standalone;Sentinel;External
	Topology string `json:"topology,omitempty"`
	// UIDs are keyed by kind/name in the instance namespace.
	Resources        map[string]types.UID `json:"resources,omitempty"`
	ConnectionSecret string               `json:"connectionSecret,omitempty"`
	Adopted          bool                 `json:"adopted,omitempty"`
	Released         OnDeletePolicy       `json:"released,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:path=redisinstances,scope=Namespaced
// +kubebuilder:printcolumn:name="Topology",type=string,JSONPath=`.status.topology`
// +kubebuilder:printcolumn:name="Ready",type=boolean,JSONPath=`.status.ready`
// +kubebuilder:printcolumn:name="State",type=string,JSONPath=`.status.state`

// RedisInstance owns a Redis service independently of the application that requested it.
type RedisInstance struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              RedisInstanceSpec   `json:"spec"`
	Status            RedisInstanceStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

type RedisInstanceList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []RedisInstance `json:"items"`
}

func init() {
	SchemeBuilder.Register(&RedisInstance{}, &RedisInstanceList{})
}
