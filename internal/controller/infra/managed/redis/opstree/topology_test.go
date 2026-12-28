package opstree

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apiv2 "github.com/wandb/operator/api/v2"
	ctrlcommon "github.com/wandb/operator/internal/controller/common"
	redissentinelv1beta2 "github.com/wandb/operator/pkg/vendored/redis-operator/redissentinel/v1beta2"
	"github.com/wandb/operator/pkg/wandb/manifest"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func readyReplicaPod(name, uid, ip, role string) corev1.Pod {
	return corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: "wandb", UID: types.UID(uid),
			Labels: map[string]string{"redis-role": role},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			PodIP: ip,
			Conditions: []corev1.PodCondition{{
				Type: corev1.PodReady, Status: corev1.ConditionTrue,
			}},
		},
	}
}

func settledRedisStatefulSet(name string, replicas int32) *appsv1.StatefulSet {
	return &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "wandb", Generation: 1},
		Spec:       appsv1.StatefulSetSpec{Replicas: ptr.To(replicas)},
		Status: appsv1.StatefulSetStatus{
			ObservedGeneration: 1, Replicas: replicas, ReadyReplicas: replicas, UpdatedReplicas: replicas,
			CurrentRevision: "rev-1", UpdateRevision: "rev-1",
		},
	}
}

var _ = Describe("Redis replication topology", func() {
	fleet := func() []corev1.Pod {
		return []corev1.Pod{
			readyReplicaPod("redis-replica-0", "uid-0", "10.0.0.1", "master"),
			readyReplicaPod("redis-replica-1", "uid-1", "10.0.0.2", "slave"),
			readyReplicaPod("redis-replica-2", "uid-2", "10.0.0.3", "slave"),
		}
	}

	It("fingerprints a settled fleet independently of pod order", func() {
		a, ok := replicationTopologyFingerprint(fleet(), 3)
		Expect(ok).To(BeTrue())
		reversed := fleet()
		reversed[0], reversed[2] = reversed[2], reversed[0]
		b, ok := replicationTopologyFingerprint(reversed, 3)
		Expect(ok).To(BeTrue())
		Expect(a).To(Equal(b))
	})

	It("changes when a pod is replaced under the same name", func() {
		before, _ := replicationTopologyFingerprint(fleet(), 3)
		rolled := fleet()
		rolled[0].UID = "uid-0-new"
		rolled[0].Status.PodIP = "10.0.9.9"
		after, ok := replicationTopologyFingerprint(rolled, 3)
		Expect(ok).To(BeTrue())
		Expect(after).NotTo(Equal(before))
	})

	It("is unchanged by a failover between pods that stay put", func() {
		before, _ := replicationTopologyFingerprint(fleet(), 3)
		failedOver := fleet()
		failedOver[0].Labels["redis-role"] = "slave"
		failedOver[1].Labels["redis-role"] = "master"
		after, ok := replicationTopologyFingerprint(failedOver, 3)
		Expect(ok).To(BeTrue())
		Expect(after).To(Equal(before))
	})

	It("withholds the fingerprint while the fleet is incomplete or not ready", func() {
		_, ok := replicationTopologyFingerprint(fleet()[:2], 3)
		Expect(ok).To(BeFalse())

		notReady := fleet()
		notReady[1].Status.Conditions[0].Status = corev1.ConditionFalse
		_, ok = replicationTopologyFingerprint(notReady, 3)
		Expect(ok).To(BeFalse())

		noIP := fleet()
		noIP[2].Status.PodIP = ""
		_, ok = replicationTopologyFingerprint(noIP, 3)
		Expect(ok).To(BeFalse())
	})

	It("stamps the RedisSentinel CR with a metadata-only update once the fleet settles", func() {
		wandb := redisWandb(true)
		spec := wandb.Spec.Redis[apiv2.DefaultInstanceName].ManagedRedis
		scheme := redisScheme()
		sentinelDesired, err := ToRedisSentinelVendorSpec(context.Background(), wandb, spec, scheme, manifest.Manifest{})
		Expect(err).NotTo(HaveOccurred())
		Expect(sentinelDesired.Spec.KubernetesConfig.IgnoreAnnotations).To(ContainElement(ReplicationTopologyAnnotation))
		replicationDesired, err := ToRedisReplicationVendorSpec(context.Background(), wandb, spec, scheme, manifest.Manifest{})
		Expect(err).NotTo(HaveOccurred())

		existing := sentinelDesired.DeepCopy()
		// The fake client does not assign generations; a live CR always has one.
		existing.Generation = 1
		pods := fleet()
		objs := []client.Object{existing, replicationDesired.DeepCopy()}
		for i := range pods {
			objs = append(objs, &pods[i])
		}
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
		nsn := types.NamespacedName{Namespace: spec.Namespace, Name: spec.Name}

		conditions := writeSentinelState(context.Background(), cl, createNsNameBuilder(nsn), sentinelDesired.DeepCopy(), replicationDesired)
		Expect(conditions).To(ContainElement(SatisfyAll(
			HaveField("Type", RedisSentinelCustomResourceType),
			HaveField("Status", metav1.ConditionTrue),
			HaveField("Reason", ctrlcommon.ResourceExistsReason),
		)))

		live := &redissentinelv1beta2.RedisSentinel{}
		Expect(cl.Get(context.Background(), client.ObjectKeyFromObject(existing), live)).To(Succeed())
		want, _ := replicationTopologyFingerprint(pods, 3)
		Expect(live.Annotations).To(HaveKeyWithValue(ReplicationTopologyAnnotation, want))

		// Mid-roll: a replica is gone; the stamp is left alone rather than cleared.
		Expect(cl.Delete(context.Background(), &pods[1])).To(Succeed())
		conditions = writeSentinelState(context.Background(), cl, createNsNameBuilder(nsn), sentinelDesired.DeepCopy(), replicationDesired)
		Expect(conditions).To(ContainElement(HaveField("Reason", ctrlcommon.ResourceExistsReason)))
		Expect(cl.Get(context.Background(), client.ObjectKeyFromObject(existing), live)).To(Succeed())
		Expect(live.Annotations).To(HaveKeyWithValue(ReplicationTopologyAnnotation, want))
	})

	It("holds Redis at RolloutInProgress while a store StatefulSet is rolling", func() {
		wandb := redisWandb(true)
		spec := wandb.Spec.Redis[apiv2.DefaultInstanceName].ManagedRedis
		scheme := redisScheme()
		sentinel, err := ToRedisSentinelVendorSpec(context.Background(), wandb, spec, scheme, manifest.Manifest{})
		Expect(err).NotTo(HaveOccurred())
		replication, err := ToRedisReplicationVendorSpec(context.Background(), wandb, spec, scheme, manifest.Manifest{})
		Expect(err).NotTo(HaveOccurred())

		objs := []client.Object{sentinel, replication}
		for _, pod := range fleet() {
			p := pod
			objs = append(objs, &p)
		}
		for i := 0; i < 3; i++ {
			p := readyReplicaPod(sentinel.Name+"-sentinel-"+string(rune('0'+i)), "s", "10.1.0.1", "")
			objs = append(objs, &p)
		}
		rolling := settledRedisStatefulSet(replication.Name, 3)
		rolling.Status.UpdateRevision = "rev-2"
		objs = append(objs, rolling, settledRedisStatefulSet(sentinel.Name+"-sentinel", 3))
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
		nsn := types.NamespacedName{Namespace: spec.Namespace, Name: spec.Name}

		conditions, _ := readState(context.Background(), cl, nsn, wandb, ctrlcommon.OnDeleteRule{}, sentinelAdvertising("10.0.0.1"))
		Expect(conditions).To(ContainElement(SatisfyAll(
			HaveField("Type", RedisReportedReadyType),
			HaveField("Status", metav1.ConditionFalse),
			HaveField("Reason", ctrlcommon.RolloutInProgressReason),
		)))

		rolling.Status.UpdateRevision = "rev-1"
		Expect(cl.Status().Update(context.Background(), rolling)).To(Succeed())
		conditions, _ = readState(context.Background(), cl, nsn, wandb, ctrlcommon.OnDeleteRule{}, sentinelAdvertising("10.0.0.1"))
		Expect(conditions).To(ContainElement(SatisfyAll(
			HaveField("Type", RedisReportedReadyType),
			HaveField("Status", metav1.ConditionTrue),
		)))
	})

	It("holds Redis at RolloutInProgress until redis-operator applies the CR to its StatefulSet", func() {
		wandb := redisWandb(true)
		spec := wandb.Spec.Redis[apiv2.DefaultInstanceName].ManagedRedis
		spec.Config.Resources.Requests = corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("2Gi")}
		scheme := redisScheme()
		sentinel, err := ToRedisSentinelVendorSpec(context.Background(), wandb, spec, scheme, manifest.Manifest{})
		Expect(err).NotTo(HaveOccurred())
		replication, err := ToRedisReplicationVendorSpec(context.Background(), wandb, spec, scheme, manifest.Manifest{})
		Expect(err).NotTo(HaveOccurred())

		objs := []client.Object{sentinel, replication}
		for _, pod := range fleet() {
			p := pod
			objs = append(objs, &p)
		}
		for i := 0; i < 3; i++ {
			p := readyReplicaPod(sentinel.Name+"-sentinel-"+string(rune('0'+i)), "s", "10.1.0.1", "")
			objs = append(objs, &p)
		}
		// Fully rolled out, but still on the resources of the previous size.
		stale := settledRedisStatefulSet(replication.Name, 3)
		stale.Spec.Template.Spec.Containers = []corev1.Container{{
			Name: replication.Name,
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("1Gi")},
			},
		}}
		objs = append(objs, stale, settledRedisStatefulSet(sentinel.Name+"-sentinel", 3))
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
		nsn := types.NamespacedName{Namespace: spec.Namespace, Name: spec.Name}

		conditions, _ := readState(context.Background(), cl, nsn, wandb, ctrlcommon.OnDeleteRule{}, sentinelAdvertising("10.0.0.1"))
		Expect(conditions).To(ContainElement(SatisfyAll(
			HaveField("Type", RedisReportedReadyType),
			HaveField("Status", metav1.ConditionFalse),
			HaveField("Reason", ctrlcommon.RolloutInProgressReason),
			HaveField("Message", Equal(replication.Name+": memory request 2Gi not yet applied")),
		)))

		stale.Spec.Template.Spec.Containers[0].Resources.Requests[corev1.ResourceMemory] = resource.MustParse("2Gi")
		Expect(cl.Update(context.Background(), stale)).To(Succeed())
		conditions, _ = readState(context.Background(), cl, nsn, wandb, ctrlcommon.OnDeleteRule{}, sentinelAdvertising("10.0.0.1"))
		Expect(conditions).To(ContainElement(SatisfyAll(
			HaveField("Type", RedisReportedReadyType),
			HaveField("Status", metav1.ConditionTrue),
		)))
	})
})

var _ = Describe("Redis StatefulSet spec propagation", func() {
	statefulSet := func(replicas int32, resources corev1.ResourceRequirements) *appsv1.StatefulSet {
		return &appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{Name: "redis-replica", Namespace: "wandb"},
			Spec: appsv1.StatefulSetSpec{
				Replicas: ptr.To(replicas),
				Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{
					{Name: "redis-exporter"},
					{Name: "redis-replica", Resources: resources},
				}}},
			},
		}
	}
	memory := func(quantity string) corev1.ResourceList {
		return corev1.ResourceList{corev1.ResourceMemory: resource.MustParse(quantity)}
	}

	DescribeTable("reports what the StatefulSet has yet to pick up",
		func(target statefulSetTarget, sts *appsv1.StatefulSet, want string) {
			Expect(target.unappliedSpec(sts)).To(Equal(want))
		},
		Entry("nothing asked",
			statefulSetTarget{}, statefulSet(3, corev1.ResourceRequirements{}), ""),
		Entry("replicas and resources applied",
			statefulSetTarget{replicas: ptr.To[int32](3), resources: &corev1.ResourceRequirements{Requests: memory("2Gi"), Limits: memory("4Gi")}},
			statefulSet(3, corev1.ResourceRequirements{Requests: memory("2048Mi"), Limits: memory("4Gi")}), ""),
		Entry("replica count pending",
			statefulSetTarget{replicas: ptr.To[int32](5)},
			statefulSet(3, corev1.ResourceRequirements{}), "replicas 5 not yet applied (currently 3)"),
		Entry("request pending",
			statefulSetTarget{resources: &corev1.ResourceRequirements{Requests: memory("2Gi")}},
			statefulSet(3, corev1.ResourceRequirements{Requests: memory("1Gi")}), "memory request 2Gi not yet applied"),
		Entry("limit missing",
			statefulSetTarget{resources: &corev1.ResourceRequirements{Limits: memory("4Gi")}},
			statefulSet(3, corev1.ResourceRequirements{}), "memory limit 4Gi not yet applied"),
		Entry("extra values on the StatefulSet do not block",
			statefulSetTarget{resources: &corev1.ResourceRequirements{Requests: memory("2Gi")}},
			statefulSet(3, corev1.ResourceRequirements{Requests: memory("2Gi"), Limits: memory("8Gi")}), ""),
	)

	It("does not block on a StatefulSet without the Redis container", func() {
		sts := statefulSet(3, corev1.ResourceRequirements{})
		sts.Spec.Template.Spec.Containers = sts.Spec.Template.Spec.Containers[:1]
		target := statefulSetTarget{resources: &corev1.ResourceRequirements{Requests: memory("2Gi")}}
		Expect(target.unappliedSpec(sts)).To(BeEmpty())
	})
})
