package v2

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// RedisInstanceSpec contains resolved inputs. External credentials are referenced by Secret selectors.
type RedisInstanceSpec struct {
	InstanceInputs   `json:",inline"`
	Managed          *ManagedRedisSpec                   `json:"managed,omitempty"`
	ImagePullSecrets []corev1.LocalObjectReference       `json:"imagePullSecrets,omitempty"`
	External         map[string]corev1.SecretKeySelector `json:"external,omitempty"`
}

type RedisInstanceStatus struct {
	InstanceStatus `json:",inline"`
	// The first verified topology survives resizing and temporary loss of a provider object.
	// +kubebuilder:validation:Enum=Standalone;Sentinel;External
	Topology string `json:"topology,omitempty"`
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
