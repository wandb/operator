package v2

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

type ObjectStoreInstanceSpec struct {
	InstanceInputs `json:",inline"`
	Managed        *ManagedObjectStoreSpec `json:"managed,omitempty"`
}

type ObjectStoreInstanceStatus struct {
	InstanceStatus `json:",inline"`
	Connection     ObjectStoreConnection `json:"connection,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:path=objectstoreinstances,scope=Namespaced
// +kubebuilder:printcolumn:name="Ready",type=boolean,JSONPath=`.status.ready`
// +kubebuilder:printcolumn:name="State",type=string,JSONPath=`.status.state`

// ObjectStoreInstance owns one ObjectStore service independently of its requesting application.
type ObjectStoreInstance struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              ObjectStoreInstanceSpec   `json:"spec"`
	Status            ObjectStoreInstanceStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

type ObjectStoreInstanceList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ObjectStoreInstance `json:"items"`
}

func init() {
	SchemeBuilder.Register(&ObjectStoreInstance{}, &ObjectStoreInstanceList{})
}
