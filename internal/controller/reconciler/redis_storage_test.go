package reconciler

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestRedisClaimInstances(t *testing.T) {
	require.ElementsMatch(t, []string{"my-cache", "my-cache-replica"},
		RedisClaimInstances(testRedisPVC("custom-data-my-cache-replica-2", "my-cache-replica")))
	orphan := testRedisPVC("legacy-data-my-cache-0", "my-cache")
	orphan.Labels = nil
	require.Contains(t, RedisClaimInstances(orphan), "my-cache")
	require.NotContains(t, RedisClaimInstances(testRedisPVC("data-other-my-cache-1", "other-my-cache")), "my-cache")
	require.Empty(t, RedisClaimInstances(testRedisPVC("legacy-data-my-cache-01", "my-cache")))
}

func TestRedisClaimInventory(t *testing.T) {
	for _, tc := range []struct {
		name, topology, root, workload, setup, template string
	}{
		{"standalone", redisStandalone, "Redis/cache", "cache", "standalone", "cache"},
		{"legacy template", redisStandalone, "Redis/cache", "cache", "standalone", "redis-data"},
		{"replication", redisSentinel, "RedisReplication/cache-replica", "cache-replica", "replication", "cache-replica"},
		{"custom template", redisSentinel, "RedisReplication/cache-replica", "cache-replica", "replication", "custom-data"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			parent := &v2.WeightsAndBiases{ObjectMeta: metav1.ObjectMeta{Name: "pilot", Namespace: "default"}}
			i := &v2.RedisInstance{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "cache"}}
			i.Spec.Installation = parent.Name
			i.Spec.InstallationNamespace = parent.Namespace
			i.Spec.Phase = v2.InstanceActive
			i.Status.Resources = map[string]types.UID{tc.root: "provider"}
			sts := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: tc.workload, Namespace: i.Namespace, UID: "workload", OwnerReferences: []metav1.OwnerReference{{UID: "provider"}}}}
			sts.Spec.VolumeClaimTemplates = []corev1.PersistentVolumeClaim{{ObjectMeta: metav1.ObjectMeta{Name: tc.template}}}
			claim := func(ord string) *corev1.PersistentVolumeClaim {
				pvc := testRedisPVC(tc.template+"-"+tc.workload+"-"+ord, tc.workload)
				pvc.Labels["redis_setup_type"] = tc.setup
				pvc.Labels["existing"] = "keep"
				pvc.UID = types.UID("claim-" + ord)
				return pvc
			}
			active, scaledDown := claim("0"), claim("4")
			otherNamespace := claim("0")
			otherNamespace.Namespace = "other"
			peers := []*corev1.PersistentVolumeClaim{claim("01"), claim("-1"), claim("other-0"), otherNamespace}
			objects := []client.Object{sts, active, scaledDown}
			for _, p := range peers {
				objects = append(objects, p)
			}
			c := fake.NewClientBuilder().WithObjects(objects...).Build()
			s := redisService{Client: c, instance: i}
			require.NoError(t, s.claims(ctx, tc.topology, nil))
			for _, p := range []*corev1.PersistentVolumeClaim{active, scaledDown} {
				require.Equal(t, p.UID, i.Status.Resources["PersistentVolumeClaim/"+p.Name])
				require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(p), p))
				require.Equal(t, "keep", p.Labels["existing"])
				require.Equal(t, parent.Name, p.Labels[common.WandbNameLabel])
			}
			require.NoError(t, c.Delete(ctx, sts))
			i.Spec.Phase = v2.InstancePurge
			require.NoError(t, s.claims(ctx, tc.topology, nil))
			_, err := s.deleteResources(ctx)
			require.NoError(t, err)
			for _, p := range []*corev1.PersistentVolumeClaim{active, scaledDown} {
				require.True(t, apierrors.IsNotFound(c.Get(ctx, client.ObjectKeyFromObject(p), p)))
			}
			for _, p := range peers {
				require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(p), p))
				require.NotContains(t, p.Labels, common.WandbNameLabel)
			}
		})
	}
}

func TestRedisClaimConflicts(t *testing.T) {
	ctx := t.Context()
	i := &v2.RedisInstance{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "cache"}}
	pvc := testRedisPVC("cache-cache-0", "cache")
	pvc.UID = "new"
	i.Status.Resources = map[string]types.UID{"Redis/cache": "provider", "PersistentVolumeClaim/" + pvc.Name: "original"}
	parent := &v2.WeightsAndBiases{ObjectMeta: metav1.ObjectMeta{Name: "pilot", Namespace: "default"}}
	i.Spec.Installation = parent.Name
	i.Spec.InstallationNamespace = parent.Namespace
	i.Spec.Phase = v2.InstancePurge
	s := redisService{instance: i}
	check := func(msg string) {
		s.Client = fake.NewClientBuilder().WithObjects(pvc).Build()
		require.ErrorContains(t, s.claims(ctx, redisStandalone, nil), msg)
		require.NoError(t, s.Get(ctx, client.ObjectKeyFromObject(pvc), pvc))
		require.Nil(t, pvc.DeletionTimestamp)
	}
	check("replaced")
	delete(i.Status.Resources, "PersistentVolumeClaim/"+pvc.Name)
	check("unverified")
	pvc.Labels[common.WandbNameLabel] = "foreign"
	check("foreign")
	pvc.OwnerReferences = []metav1.OwnerReference{{UID: "another-controller"}}
	check("shared")
	unavailable := errors.New("discovery unavailable")
	s.Client = fake.NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return unavailable
		},
	}).Build()
	require.ErrorIs(t, s.claims(ctx, redisStandalone, nil), unavailable)
}
