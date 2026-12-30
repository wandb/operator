package common

import (
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestWriteInstanceServiceAccountAnnotations(t *testing.T) {
	ctx := t.Context()
	c := newUpdateCountingClient(t)
	desired := &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "default", Name: "broker",
			OwnerReferences: []metav1.OwnerReference{{UID: "instance", Controller: ptr.To(true)}},
			Labels:          map[string]string{"component": "broker"},
			Annotations:     map[string]string{"cloud.example/role": "old", "cloud.example/audience": "api"},
		},
		AutomountServiceAccountToken: ptr.To(true),
	}
	key := client.ObjectKeyFromObject(desired)
	read := func() *corev1.ServiceAccount {
		t.Helper()
		actual := &corev1.ServiceAccount{}
		require.NoError(t, c.Get(ctx, key, actual))
		return actual
	}
	require.NoError(t, WriteInstanceServiceAccount(ctx, c, desired))
	initial := read()
	require.Equal(t, "cloud.example/audience,cloud.example/role", initial.Annotations[managedAnnotationKeys])
	require.NotContains(t, desired.Annotations, managedAnnotationKeys)

	initial.Annotations["platform.example/key"] = "preserve"
	initial.Labels["platform"] = "preserve"
	initial.ImagePullSecrets = []corev1.LocalObjectReference{{Name: "registry"}}
	require.NoError(t, c.Client.Update(ctx, initial))
	desired.Annotations = map[string]string{"cloud.example/role": "new"}
	desired.AutomountServiceAccountToken = ptr.To(false)
	require.NoError(t, WriteInstanceServiceAccount(ctx, c, desired))
	updated := read()
	require.Equal(t, map[string]string{
		"cloud.example/role": "new", "platform.example/key": "preserve", managedAnnotationKeys: "cloud.example/role",
	}, updated.Annotations)
	require.Equal(t, desired.OwnerReferences, updated.OwnerReferences)
	require.Equal(t, desired.AutomountServiceAccountToken, updated.AutomountServiceAccountToken)
	require.Equal(t, initial.Labels, updated.Labels)
	require.Equal(t, initial.ImagePullSecrets, updated.ImagePullSecrets)

	desired.Annotations = nil
	require.NoError(t, WriteInstanceServiceAccount(ctx, c, desired))
	require.Equal(t, map[string]string{"platform.example/key": "preserve"}, read().Annotations)
	require.NoError(t, WriteInstanceServiceAccount(ctx, c, desired))
	require.Equal(t, 2, c.updates)
}

func TestWriteInstanceServiceAccountRejectsForeignOwner(t *testing.T) {
	actual := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{
		Namespace: "default", Name: "supplied",
		OwnerReferences: []metav1.OwnerReference{{UID: "foreign", Controller: ptr.To(true)}},
	}}
	c := newUpdateCountingClient(t, actual)
	require.NoError(t, WriteInstanceServiceAccount(t.Context(), c, nil))
	desired := actual.DeepCopy()
	desired.OwnerReferences[0].UID = "instance"
	require.ErrorContains(t, WriteInstanceServiceAccount(t.Context(), c, desired), "unexpected owner")
	require.Zero(t, c.updates)
}
