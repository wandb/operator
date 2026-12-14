package v2

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

type BufstreamInstanceSpec struct {
	InstanceInputs `json:",inline"`
	Managed        *ManagedKafkaSpec `json:"managed,omitempty"`
}

type BufstreamInstanceStatus struct {
	InstanceStatus `json:",inline"`
	Connection     KafkaConnection `json:"connection,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:path=bufstreaminstances,scope=Namespaced
// +kubebuilder:printcolumn:name="Ready",type=boolean,JSONPath=`.status.ready`
// +kubebuilder:printcolumn:name="State",type=string,JSONPath=`.status.state`

// BufstreamInstance owns one Bufstream service independently of its requesting application.
type BufstreamInstance struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              BufstreamInstanceSpec   `json:"spec"`
	Status            BufstreamInstanceStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

type BufstreamInstanceList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []BufstreamInstance `json:"items"`
}

func init() {
	SchemeBuilder.Register(&BufstreamInstance{}, &BufstreamInstanceList{})
}
