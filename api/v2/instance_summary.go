package v2

import corev1 "k8s.io/api/core/v1"

const (
	InstanceRetired     = "Retired"
	InstanceReattaching = "Reattaching"
)

// ConnectionKey resolves one key in the operator-generated Secret without
// exposing the customer's input or persisting a selector per field.
func (s *InstanceSummary) ConnectionKey(key string, optional bool) *corev1.SecretKeySelector {
	if s == nil || s.ConnectionSecretRef == nil || s.ConnectionSecretRef.Name == "" {
		return nil
	}
	return &corev1.SecretKeySelector{LocalObjectReference: *s.ConnectionSecretRef, Key: key, Optional: &optional}
}

// ResolveSummary skips retained entries when choosing a named service's fallback.
func ResolveSummary(status map[string]InstanceSummary, key string) (InstanceSummary, bool) {
	if key != "" {
		if s, ok := status[key]; ok && s.State != InstanceRetired {
			return s, true
		}
	}
	if s, ok := status[DefaultInstanceName]; ok && s.State != InstanceRetired {
		return s, true
	}
	return InstanceSummary{}, false
}
