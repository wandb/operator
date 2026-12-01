package controller

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apiv2 "github.com/wandb/operator/api/v2"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/event"
)

var _ = Describe("Managed store StatefulSet watch", func() {
	wandb := func() *apiv2.WeightsAndBiases {
		return &apiv2.WeightsAndBiases{
			ObjectMeta: metav1.ObjectMeta{Name: "wandb", Namespace: "wandb"},
			Spec: apiv2.WeightsAndBiasesSpec{
				Redis: map[string]apiv2.RedisSpec{
					apiv2.DefaultInstanceName: {ManagedRedis: &apiv2.ManagedRedisSpec{Name: "wandb-redis", Namespace: "wandb"}},
				},
				MySQL: map[string]apiv2.MySQLSpec{
					apiv2.DefaultInstanceName: {ManagedMysql: &apiv2.ManagedMysqlSpec{Name: "wandb-mysql", Namespace: "infra"}},
				},
				ClickHouse: map[string]apiv2.ClickHouseSpec{
					apiv2.DefaultInstanceName: {ManagedClickHouse: &apiv2.ManagedClickHouseSpec{Name: "wandb-clickhouse-chi", Namespace: "wandb"}},
				},
				ObjectStore: map[string]apiv2.ObjectStoreSpec{
					apiv2.DefaultInstanceName: {ManagedObjectStore: &apiv2.ManagedObjectStoreSpec{Name: "wandb-seaweedfs", Namespace: "wandb"}},
				},
			},
		}
	}

	DescribeTable("matches vendor-derived StatefulSet names",
		func(namespace, name string, want bool) {
			Expect(managedStoreOwnsStatefulSet(wandb(), types.NamespacedName{Namespace: namespace, Name: name})).To(Equal(want))
		},
		Entry("redis replication", "wandb", "wandb-redis-replica", true),
		Entry("redis sentinel", "wandb", "wandb-redis-sentinel", true),
		Entry("redis standalone", "wandb", "wandb-redis", true),
		Entry("moco cluster in its own namespace", "infra", "moco-wandb-mysql", true),
		Entry("moco cluster in the wrong namespace", "wandb", "moco-wandb-mysql", false),
		Entry("clickhouse host", "wandb", "chi-wandb-clickhouse-chi-default-0-1", true),
		Entry("clickhouse keeper host", "wandb", "chk-wandb-clickhouse-chk-default-0-0", true),
		Entry("seaweed filer", "wandb", "wandb-seaweedfs-filer", true),
		Entry("unrelated", "wandb", "some-other-app", false),
		Entry("prefix collision", "wandb", "wandb-redis-replica-extra", false),
	)

	It("ignores external-only CRs", func() {
		cr := wandb()
		cr.Spec.Redis = map[string]apiv2.RedisSpec{apiv2.DefaultInstanceName: {ExternalRedis: &apiv2.RedisConnection{}}}
		cr.Spec.MySQL, cr.Spec.ClickHouse, cr.Spec.ObjectStore = nil, nil, nil
		Expect(managedStoreOwnsStatefulSet(cr, types.NamespacedName{Namespace: "wandb", Name: "wandb-redis-replica"})).To(BeFalse())
	})

	It("only admits updates that move rollout state", func() {
		pred := statefulSetRolloutChanged()
		base := &appsv1.StatefulSet{Status: appsv1.StatefulSetStatus{
			Replicas: 3, ReadyReplicas: 3, UpdatedReplicas: 3, CurrentRevision: "a", UpdateRevision: "a", ObservedGeneration: 1,
		}}

		same := base.DeepCopy()
		same.Labels = map[string]string{"noise": "yes"}
		Expect(pred.Update(event.UpdateEvent{ObjectOld: base, ObjectNew: same})).To(BeFalse())

		rolling := base.DeepCopy()
		rolling.Status.UpdateRevision = "b"
		Expect(pred.Update(event.UpdateEvent{ObjectOld: base, ObjectNew: rolling})).To(BeTrue())

		ready := base.DeepCopy()
		ready.Status.ReadyReplicas = 2
		Expect(pred.Update(event.UpdateEvent{ObjectOld: base, ObjectNew: ready})).To(BeTrue())
	})
})

var _ = Describe("Application StatefulSet readiness", func() {
	settled := func() *appsv1.StatefulSetStatus {
		return &appsv1.StatefulSetStatus{
			Replicas: 3, ReadyReplicas: 3, UpdatedReplicas: 3, CurrentRevision: "a", UpdateRevision: "a",
		}
	}

	It("is ready once every replica runs the update revision", func() {
		Expect(statefulSetStatusReady(settled())).To(BeTrue())
	})

	It("is not ready while the revision is still rolling, even with all replicas ready", func() {
		s := settled()
		s.UpdateRevision = "b"
		s.UpdatedReplicas = 1
		Expect(statefulSetStatusReady(s)).To(BeFalse())

		s = settled()
		s.UpdateRevision = "b"
		Expect(statefulSetStatusReady(s)).To(BeFalse())
	})

	It("is not ready with zero replicas", func() {
		Expect(statefulSetStatusReady(&appsv1.StatefulSetStatus{})).To(BeFalse())
	})
})
