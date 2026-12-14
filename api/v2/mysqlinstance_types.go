package v2

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

type MySQLInstanceSpec struct {
	InstanceInputs `json:",inline"`
	Managed        *ManagedMysqlSpec `json:"managed,omitempty"`
}

type MySQLInstanceStatus struct {
	InstanceStatus `json:",inline"`
	Connection     MysqlConnection `json:"connection,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:path=mysqlinstances,scope=Namespaced
// +kubebuilder:printcolumn:name="Ready",type=boolean,JSONPath=`.status.ready`
// +kubebuilder:printcolumn:name="State",type=string,JSONPath=`.status.state`

// MySQLInstance owns one MySQL service independently of its requesting application.
type MySQLInstance struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              MySQLInstanceSpec   `json:"spec"`
	Status            MySQLInstanceStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

type MySQLInstanceList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []MySQLInstance `json:"items"`
}

func init() {
	SchemeBuilder.Register(&MySQLInstance{}, &MySQLInstanceList{})
}
