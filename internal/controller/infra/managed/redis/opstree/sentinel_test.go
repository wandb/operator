package opstree

import (
	"context"
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apiv2 "github.com/wandb/operator/api/v2"
	ctrlcommon "github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/pkg/wandb/manifest"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func sentinelAdvertising(master string) sentinelMasterQuery {
	return func(context.Context, string, string) (string, error) { return master, nil }
}

func redisClaim(name, requested, capacity string) *corev1.PersistentVolumeClaim {
	return &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "wandb"},
		Spec: corev1.PersistentVolumeClaimSpec{
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse(requested)},
			},
		},
		Status: corev1.PersistentVolumeClaimStatus{
			Phase:    corev1.ClaimBound,
			Capacity: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse(capacity)},
		},
	}
}

func withClaimTemplates(sts *appsv1.StatefulSet, templates ...string) *appsv1.StatefulSet {
	for _, template := range templates {
		sts.Spec.VolumeClaimTemplates = append(sts.Spec.VolumeClaimTemplates, corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Name: template},
		})
	}
	return sts
}

// haFixture is a settled sentinel deployment: three ready replicas at
// 10.0.0.1-3 and three ready sentinels.
func haFixture(storageSize string) (*apiv2.WeightsAndBiases, types.NamespacedName, []client.Object) {
	GinkgoHelper()
	wandb := redisWandb(true)
	spec := wandb.Spec.Redis[apiv2.DefaultInstanceName].ManagedRedis
	spec.StorageSize = storageSize
	scheme := redisScheme()
	sentinel, err := ToRedisSentinelVendorSpec(context.Background(), wandb, spec, scheme, manifest.Manifest{})
	Expect(err).NotTo(HaveOccurred())
	replication, err := ToRedisReplicationVendorSpec(context.Background(), wandb, spec, scheme, manifest.Manifest{})
	Expect(err).NotTo(HaveOccurred())

	objs := []client.Object{
		sentinel, replication,
		withClaimTemplates(settledRedisStatefulSet(replication.Name, 3), replication.Name),
		settledRedisStatefulSet(sentinel.Name+"-sentinel", 3),
	}
	for i, ip := range []string{"10.0.0.1", "10.0.0.2", "10.0.0.3"} {
		ordinal := string(rune('0' + i))
		replica := readyReplicaPod(replication.Name+"-"+ordinal, "r"+ordinal, ip, "")
		watcher := readyReplicaPod(sentinel.Name+"-sentinel-"+ordinal, "s"+ordinal, "10.1.0."+ordinal, "")
		objs = append(objs, &replica, &watcher)
	}
	return wandb, types.NamespacedName{Namespace: spec.Namespace, Name: spec.Name}, objs
}

func reportedReady(conditions []metav1.Condition) metav1.Condition {
	GinkgoHelper()
	for _, condition := range conditions {
		if condition.Type == RedisReportedReadyType {
			return condition
		}
	}
	Fail("no RedisReportedReady condition")
	return metav1.Condition{}
}

var _ = Describe("Redis Sentinel master verification", func() {
	replicas := func() []corev1.Pod {
		return []corev1.Pod{
			readyReplicaPod("redis-replica-0", "uid-0", "10.0.0.1", "master"),
			readyReplicaPod("redis-replica-1", "uid-1", "10.0.0.2", "slave"),
		}
	}
	sentinels := func() []corev1.Pod {
		return []corev1.Pod{
			readyReplicaPod("redis-sentinel-0", "s0", "10.1.0.1", ""),
			readyReplicaPod("redis-sentinel-1", "s1", "10.1.0.2", ""),
		}
	}

	It("asks every ready sentinel on the sentinel port for the master group", func() {
		var asked []string
		query := func(_ context.Context, addr, group string) (string, error) {
			asked = append(asked, addr+"/"+group)
			return "10.0.0.2", nil
		}
		Expect(sentinelMasterBlocker(context.Background(), query, "gorilla", sentinels(), replicas())).To(BeEmpty())
		Expect(asked).To(Equal([]string{"10.1.0.1:26379/gorilla", "10.1.0.2:26379/gorilla"}))
	})

	It("accepts a master announced by hostname", func() {
		query := sentinelAdvertising("redis-replica-1.redis-replica-headless.wandb.svc")
		Expect(sentinelMasterBlocker(context.Background(), query, "gorilla", sentinels(), replicas())).To(BeEmpty())
	})

	It("blocks on a sentinel still advertising a pod IP that left the fleet", func() {
		query := func(_ context.Context, addr, _ string) (string, error) {
			if addr == "10.1.0.2:26379" {
				return "10.0.9.9", nil
			}
			return "10.0.0.1", nil
		}
		Expect(sentinelMasterBlocker(context.Background(), query, "gorilla", sentinels(), replicas())).To(Equal(
			`sentinel redis-sentinel-1 advertises 10.0.9.9 as the master of "gorilla", which is not a ready replication pod`,
		))
	})

	It("blocks on a master that is not ready", func() {
		fleet := replicas()
		fleet[0].Status.Conditions[0].Status = corev1.ConditionFalse
		Expect(sentinelMasterBlocker(context.Background(), sentinelAdvertising("10.0.0.1"), "gorilla", sentinels(), fleet)).
			To(ContainSubstring("not a ready replication pod"))
	})

	It("blocks when a sentinel cannot be asked", func() {
		query := func(context.Context, string, string) (string, error) { return "", errors.New("i/o timeout") }
		Expect(sentinelMasterBlocker(context.Background(), query, "gorilla", sentinels(), replicas())).To(Equal(
			`sentinel redis-sentinel-0: cannot verify the master of "gorilla": i/o timeout`,
		))
	})

	It("blocks when there is no ready sentinel to ask", func() {
		Expect(sentinelMasterBlocker(context.Background(), sentinelAdvertising("10.0.0.1"), "gorilla", nil, replicas())).
			To(Equal(`no ready sentinel to verify the master of "gorilla"`))
	})

	It("holds Redis at Pending until the sentinels repoint to the rolled master", func() {
		wandb, nsn, objs := haFixture("1Gi")
		cl := fake.NewClientBuilder().WithScheme(redisScheme()).WithObjects(objs...).Build()

		conditions, _ := readState(context.Background(), cl, nsn, wandb, ctrlcommon.OnDeleteRule{}, sentinelAdvertising("10.0.9.9"))
		ready := reportedReady(conditions)
		Expect(ready.Status).To(Equal(metav1.ConditionFalse))
		Expect(ready.Reason).To(Equal(SentinelMasterUnverifiedReason))
		Expect(ready.Message).To(ContainSubstring("advertises 10.0.9.9"))
		Expect(inferState_RedisReportedReadyType(context.Background(), ready)).To(Equal(ctrlcommon.PendingState))

		conditions, _ = readState(context.Background(), cl, nsn, wandb, ctrlcommon.OnDeleteRule{}, sentinelAdvertising("10.0.0.2"))
		Expect(reportedReady(conditions).Status).To(Equal(metav1.ConditionTrue))
	})
})

var _ = Describe("Redis volume capacity", func() {
	claimNames := []string{"redis-replica-redis-replica-0", "redis-replica-redis-replica-1", "redis-replica-redis-replica-2"}

	It("targets the data claims and leaves node-conf alone", func() {
		wandb, _, _ := haFixture("2Gi")
		spec := wandb.Spec.Redis[apiv2.DefaultInstanceName].ManagedRedis
		replication, err := ToRedisReplicationVendorSpec(context.Background(), wandb, spec, redisScheme(), manifest.Manifest{})
		Expect(err).NotTo(HaveOccurred())
		Expect(replication.Name).To(Equal("redis-replica"))

		Expect(claimTargets(replication.Name, replication.Spec.Storage)).To(Equal([]ctrlcommon.StatefulSetClaimTarget{{
			StatefulSet:   "redis-replica",
			Storage:       resource.MustParse("2Gi"),
			SkipTemplates: []string{"node-conf"},
		}}))
		Expect(claimTargets(replication.Name, nil)).To(BeEmpty())
	})

	It("holds Redis at RolloutInProgress until every data volume holds the requested storage", func() {
		wandb, nsn, objs := haFixture("2Gi")
		// redis-operator has resized two of three claims; one of those is still provisioning.
		objs = append(objs,
			redisClaim(claimNames[0], "2Gi", "2Gi"),
			redisClaim(claimNames[1], "2Gi", "1Gi"),
			redisClaim(claimNames[2], "1Gi", "1Gi"),
		)
		cl := fake.NewClientBuilder().WithScheme(redisScheme()).WithObjects(objs...).Build()

		conditions, _ := readState(context.Background(), cl, nsn, wandb, ctrlcommon.OnDeleteRule{}, sentinelAdvertising("10.0.0.1"))
		ready := reportedReady(conditions)
		Expect(ready.Status).To(Equal(metav1.ConditionFalse))
		Expect(ready.Reason).To(Equal(ctrlcommon.RolloutInProgressReason))
		Expect(ready.Message).To(SatisfyAll(
			ContainSubstring(claimNames[1]+" has 1Gi of 2Gi provisioned"),
			ContainSubstring(claimNames[2]+" requests 1Gi of 2Gi"),
		))
		Expect(conditions).To(ContainElement(SatisfyAll(
			HaveField("Type", RedisVolumeCapacityType),
			HaveField("Status", metav1.ConditionFalse),
			HaveField("Reason", ctrlcommon.VolumeExpansionPendingReason),
		)))

		for _, name := range claimNames[1:] {
			claim := &corev1.PersistentVolumeClaim{}
			Expect(cl.Get(context.Background(), types.NamespacedName{Namespace: "wandb", Name: name}, claim)).To(Succeed())
			claim.Spec.Resources.Requests[corev1.ResourceStorage] = resource.MustParse("2Gi")
			Expect(cl.Update(context.Background(), claim)).To(Succeed())
			claim.Status.Capacity[corev1.ResourceStorage] = resource.MustParse("2Gi")
			Expect(cl.Status().Update(context.Background(), claim)).To(Succeed())
		}
		conditions, _ = readState(context.Background(), cl, nsn, wandb, ctrlcommon.OnDeleteRule{}, sentinelAdvertising("10.0.0.1"))
		Expect(reportedReady(conditions).Status).To(Equal(metav1.ConditionTrue))
		Expect(conditions).To(ContainElement(SatisfyAll(
			HaveField("Type", RedisVolumeCapacityType),
			HaveField("Status", metav1.ConditionTrue),
		)))
	})

	It("reports claims their StorageClass cannot expand without holding Redis back", func() {
		wandb, nsn, objs := haFixture("2Gi")
		for _, name := range claimNames {
			objs = append(objs, redisClaim(name, "1Gi", "1Gi"))
		}
		forbidden := interceptor.Funcs{Patch: func(
			_ context.Context, _ client.WithWatch, obj client.Object, _ client.Patch, _ ...client.PatchOption,
		) error {
			return apierrors.NewForbidden(schema.GroupResource{Resource: "persistentvolumeclaims"}, obj.GetName(),
				errors.New("only dynamically provisioned pvc can be resized and the storageclass that provisions the pvc must support resize"))
		}}
		cl := fake.NewClientBuilder().WithScheme(redisScheme()).WithInterceptorFuncs(forbidden).WithObjects(objs...).Build()

		conditions, _ := readState(context.Background(), cl, nsn, wandb, ctrlcommon.OnDeleteRule{}, sentinelAdvertising("10.0.0.1"))
		Expect(reportedReady(conditions).Status).To(Equal(metav1.ConditionTrue))
		Expect(conditions).To(ContainElement(SatisfyAll(
			HaveField("Type", RedisVolumeCapacityType),
			HaveField("Status", metav1.ConditionFalse),
			HaveField("Reason", ctrlcommon.VolumeExpansionUnsupportedReason),
			HaveField("Message", ContainSubstring(claimNames[0]+" cannot grow from 1Gi to 2Gi")),
		)))

		state, events := inferInfraState(context.Background(), true, applyDefaultConditions(conditions))
		Expect(state).NotTo(BeElementOf(ctrlcommon.NotReadyStates))
		Expect(events).To(ContainElement(SatisfyAll(
			HaveField("Type", corev1.EventTypeWarning),
			HaveField("Reason", "RedisVolumeExpansionUnsupported"),
		)))
	})

	It("verifies the standalone data volume", func() {
		wandb := redisWandb(false)
		spec := wandb.Spec.Redis[apiv2.DefaultInstanceName].ManagedRedis
		spec.StorageSize = "2Gi"
		standalone, err := ToRedisStandaloneVendorSpec(context.Background(), wandb, spec, redisScheme(), manifest.Manifest{})
		Expect(err).NotTo(HaveOccurred())
		pod := readyReplicaPod(standalone.Name+"-0", "p0", "10.0.0.1", "")
		claim := redisClaim(standalone.Name+"-"+standalone.Name+"-0", "2Gi", "1Gi")
		cl := fake.NewClientBuilder().WithScheme(redisScheme()).WithObjects(
			standalone, &pod, claim,
			withClaimTemplates(settledRedisStatefulSet(standalone.Name, 1), standalone.Name),
		).Build()
		nsn := types.NamespacedName{Namespace: spec.Namespace, Name: spec.Name}

		conditions, _ := ReadState(context.Background(), cl, nsn, wandb, ctrlcommon.OnDeleteRule{})
		ready := reportedReady(conditions)
		Expect(ready.Reason).To(Equal(ctrlcommon.RolloutInProgressReason))
		Expect(ready.Message).To(ContainSubstring(claim.Name + " has 1Gi of 2Gi provisioned"))

		claim.Status.Capacity[corev1.ResourceStorage] = resource.MustParse("2Gi")
		Expect(cl.Status().Update(context.Background(), claim)).To(Succeed())
		conditions, _ = ReadState(context.Background(), cl, nsn, wandb, ctrlcommon.OnDeleteRule{})
		Expect(reportedReady(conditions).Status).To(Equal(metav1.ConditionTrue))
	})
})
