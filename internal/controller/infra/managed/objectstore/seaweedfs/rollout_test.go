package seaweedfs

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	seaweedv1 "github.com/wandb/operator/pkg/vendored/seaweedfs-operator/seaweed.seaweedfs.com/v1"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

type rolloutFixture struct {
	cr                    *seaweedv1.Seaweed
	master, volume, filer *appsv1.StatefulSet
	s3                    *appsv1.Deployment
}

func healthyRollout() rolloutFixture {
	cr := &seaweedv1.Seaweed{
		ObjectMeta: metav1.ObjectMeta{Name: "store", Namespace: "data", UID: "store-uid", Generation: 2},
		Spec: seaweedv1.SeaweedSpec{
			Master: &seaweedv1.MasterSpec{Replicas: 1},
			Volume: &seaweedv1.VolumeSpec{Replicas: 2},
			Filer:  &seaweedv1.FilerSpec{Replicas: 1},
			S3:     &seaweedv1.S3GatewaySpec{Replicas: 1},
		},
		Status: seaweedv1.SeaweedStatus{ObservedGeneration: 2},
	}
	meta := func(suffix string) metav1.ObjectMeta {
		return metav1.ObjectMeta{
			Name: cr.Name + suffix, Namespace: cr.Namespace, Generation: 3,
			OwnerReferences: []metav1.OwnerReference{{UID: cr.UID, Controller: ptr.To(true)}},
		}
	}
	statefulSet := func(suffix string, n int32) *appsv1.StatefulSet {
		return &appsv1.StatefulSet{
			ObjectMeta: meta(suffix),
			Spec:       appsv1.StatefulSetSpec{Replicas: &n},
			Status: appsv1.StatefulSetStatus{
				ObservedGeneration: 3, CurrentRevision: "new", UpdateRevision: "new",
				Replicas: n, UpdatedReplicas: n, ReadyReplicas: n,
			},
		}
	}
	master, volume, filer := statefulSet("-master", 1), statefulSet("-volume", 2), statefulSet("-filer", 1)
	s3 := &appsv1.Deployment{
		ObjectMeta: meta("-s3"),
		Spec:       appsv1.DeploymentSpec{Replicas: ptr.To(int32(1))},
		Status: appsv1.DeploymentStatus{
			ObservedGeneration: 3, Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1,
		},
	}
	return rolloutFixture{cr, master, volume, filer, s3}
}

func (f rolloutFixture) reader() *fake.ClientBuilder {
	return fake.NewClientBuilder().WithObjects(f.master, f.volume, f.filer, f.s3)
}

func TestRolloutReady(t *testing.T) {
	healthy := healthyRollout()
	ready, err := rolloutReady(t.Context(), healthy.reader().Build(), healthy.cr)
	require.NoError(t, err)
	require.True(t, ready)

	for name, change := range map[string]func(rolloutFixture){
		"provider has not observed update":  func(f rolloutFixture) { f.cr.Generation++ },
		"master has not observed update":    func(f rolloutFixture) { f.master.Generation++ },
		"master still at old revision":      func(f rolloutFixture) { f.master.Status.CurrentRevision = "old" },
		"volume pods ready but not updated": func(f rolloutFixture) { f.volume.Status.UpdatedReplicas = 0 },
		"volume still scaling":              func(f rolloutFixture) { f.cr.Spec.Volume.Replicas++ },
		"volume has foreign owner":          func(f rolloutFixture) { f.volume.OwnerReferences[0].UID = "other" },
		"filer not ready":                   func(f rolloutFixture) { f.filer.Status.ReadyReplicas = 0 },
		"filer missing":                     func(f rolloutFixture) { f.filer.Name = "unrelated" },
		"gateway has not observed update":   func(f rolloutFixture) { f.s3.Generation++ },
		"old gateway still serving":         func(f rolloutFixture) { f.s3.Status.Replicas++ },
		"gateway not updated":               func(f rolloutFixture) { f.s3.Status.UpdatedReplicas = 0 },
		"gateway unavailable":               func(f rolloutFixture) { f.s3.Status.AvailableReplicas = 0 },
		"gateway has no owner":              func(f rolloutFixture) { f.s3.OwnerReferences = nil },
		"gateway terminating": func(f rolloutFixture) {
			f.s3.DeletionTimestamp = ptr.To(metav1.Now())
			f.s3.Finalizers = []string{"example.com/cleanup"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := healthyRollout()
			change(f)
			ready, err := rolloutReady(t.Context(), f.reader().Build(), f.cr)
			require.NoError(t, err)
			require.False(t, ready)
		})
	}

	unavailable := errors.New("API unavailable")
	broken := healthy.reader().WithInterceptorFuncs(interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return unavailable
		},
	}).Build()
	ready, err = rolloutReady(t.Context(), broken, healthy.cr)
	require.ErrorIs(t, err, unavailable)
	require.False(t, ready)
}
