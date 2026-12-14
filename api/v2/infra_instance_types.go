package v2

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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

type ClickHouseInstanceSpec struct {
	InstanceInputs `json:",inline"`
	Managed        *ManagedClickHouseSpec `json:"managed,omitempty"`
}

type ClickHouseInstanceStatus struct {
	InstanceStatus `json:",inline"`
	Connection     ClickHouseConnection `json:"connection,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:path=clickhouseinstances,scope=Namespaced
// +kubebuilder:printcolumn:name="Ready",type=boolean,JSONPath=`.status.ready`
// +kubebuilder:printcolumn:name="State",type=string,JSONPath=`.status.state`

// ClickHouseInstance owns one ClickHouse service independently of its requesting application.
type ClickHouseInstance struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              ClickHouseInstanceSpec   `json:"spec"`
	Status            ClickHouseInstanceStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

type ClickHouseInstanceList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ClickHouseInstance `json:"items"`
}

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
	SchemeBuilder.Register(&MySQLInstance{}, &MySQLInstanceList{})
	SchemeBuilder.Register(&ObjectStoreInstance{}, &ObjectStoreInstanceList{})
	SchemeBuilder.Register(&ClickHouseInstance{}, &ClickHouseInstanceList{})
	SchemeBuilder.Register(&BufstreamInstance{}, &BufstreamInstanceList{})
}
