package v2

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type ClickHouseInstanceSpec struct {
	InstanceInputs   `json:",inline"`
	Managed          *ManagedClickHouseSpec              `json:"managed,omitempty"`
	ImagePullSecrets []corev1.LocalObjectReference       `json:"imagePullSecrets,omitempty"`
	External         map[string]corev1.SecretKeySelector `json:"external,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:path=clickhouseinstances,scope=Namespaced
// +kubebuilder:printcolumn:name="Ready",type=boolean,JSONPath=`.status.ready`
// +kubebuilder:printcolumn:name="State",type=string,JSONPath=`.status.state`

// ClickHouseInstance owns ClickHouse and Keeper and can outlive its requesting application on detach.
type ClickHouseInstance struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              ClickHouseInstanceSpec `json:"spec"`
	Status            InstanceStatus         `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

type ClickHouseInstanceList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ClickHouseInstance `json:"items"`
}

func init() {
	SchemeBuilder.Register(&ClickHouseInstance{}, &ClickHouseInstanceList{})
}
