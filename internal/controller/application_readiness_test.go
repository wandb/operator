package controller

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apiv2 "github.com/wandb/operator/api/v2"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

var _ = Describe("Application Deployment readiness", func() {
	deployment := func(replicas int32, status appsv1.DeploymentStatus) *appsv1.Deployment {
		return &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Generation: 2},
			Spec:       appsv1.DeploymentSpec{Replicas: &replicas},
			Status:     status,
		}
	}

	DescribeTable("requires the current spec on every replica",
		func(replicas int32, status appsv1.DeploymentStatus, want bool) {
			Expect(deploymentRolledOut(deployment(replicas, status))).To(Equal(want))
		},
		Entry("settled", int32(3),
			appsv1.DeploymentStatus{ObservedGeneration: 2, Replicas: 3, UpdatedReplicas: 3, ReadyReplicas: 3}, true),
		Entry("spec not yet observed, old pods all ready", int32(3),
			appsv1.DeploymentStatus{ObservedGeneration: 1, Replicas: 3, UpdatedReplicas: 3, ReadyReplicas: 3}, false),
		Entry("scale-up observed before the new broker exists", int32(3),
			appsv1.DeploymentStatus{ObservedGeneration: 2, Replicas: 2, UpdatedReplicas: 2, ReadyReplicas: 2}, false),
		Entry("old revision still serving", int32(3),
			appsv1.DeploymentStatus{ObservedGeneration: 2, Replicas: 3, UpdatedReplicas: 1, ReadyReplicas: 3}, false),
		Entry("surge pod alongside old pods", int32(3),
			appsv1.DeploymentStatus{ObservedGeneration: 2, Replicas: 4, UpdatedReplicas: 3, ReadyReplicas: 4}, false),
		Entry("updated but not ready", int32(3),
			appsv1.DeploymentStatus{ObservedGeneration: 2, Replicas: 3, UpdatedReplicas: 3, ReadyReplicas: 2}, false),
		Entry("scaled to zero", int32(0),
			appsv1.DeploymentStatus{ObservedGeneration: 2}, false),
	)

	It("defaults to one replica when the spec leaves it unset", func() {
		d := deployment(0, appsv1.DeploymentStatus{ObservedGeneration: 2, Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1})
		d.Spec.Replicas = nil
		Expect(deploymentRolledOut(d)).To(BeTrue())
	})

	It("drops Ready when the spec changes and restores it once the Deployment rolls out", func() {
		ctx := context.Background()
		key := types.NamespacedName{Name: "test-readiness", Namespace: "default"}
		replicas := int32(2)
		app := &apiv2.Application{
			ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace},
			Spec: apiv2.ApplicationSpec{
				Kind:     "Deployment",
				Replicas: &replicas,
				PodTemplate: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
					Containers: []corev1.Container{{Name: "broker", Image: "nginx"}},
				}},
			},
		}
		Expect(k8sClient.Create(ctx, app)).To(Succeed())
		DeferCleanup(func() {
			live := &apiv2.Application{}
			if err := k8sClient.Get(ctx, key, live); err == nil {
				live.Finalizers = nil
				Expect(k8sClient.Update(ctx, live)).To(Succeed())
				Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, live))).To(Succeed())
			}
			_ = k8sClient.Delete(ctx, &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace}})
		})

		reconciler := &ApplicationReconciler{
			Client: client.WithFieldOwner(k8sClient, ApplicationFieldManager),
			Scheme: k8sClient.Scheme(),
		}
		reconcileApp := func() *apiv2.Application {
			GinkgoHelper()
			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			Expect(err).NotTo(HaveOccurred())
			live := &apiv2.Application{}
			Expect(k8sClient.Get(ctx, key, live)).To(Succeed())
			return live
		}
		// envtest runs no Deployment controller; report its rollout by hand.
		rollOut := func(replicas int32) {
			GinkgoHelper()
			live := &appsv1.Deployment{}
			Expect(k8sClient.Get(ctx, key, live)).To(Succeed())
			live.Status = appsv1.DeploymentStatus{
				ObservedGeneration: live.Generation, Replicas: replicas, UpdatedReplicas: replicas, ReadyReplicas: replicas,
			}
			Expect(k8sClient.Status().Update(ctx, live)).To(Succeed())
		}

		reconcileApp() // adds the finalizer
		live := reconcileApp()
		Expect(live.Status.Ready).To(BeFalse())
		Expect(live.Status.ObservedGeneration).To(Equal(live.Generation))

		rollOut(2)
		live = reconcileApp()
		Expect(live.Status.Ready).To(BeTrue())

		By("resizing from two brokers to three")
		replicas = 3
		live.Spec.Replicas = &replicas
		Expect(k8sClient.Update(ctx, live)).To(Succeed())
		resized := &apiv2.Application{}
		Expect(k8sClient.Get(ctx, key, resized)).To(Succeed())
		Expect(resized.Status.Ready).To(BeTrue(), "Ready is stale until the controller reconciles the new spec")
		Expect(resized.Status.ObservedGeneration).To(BeNumerically("<", resized.Generation))

		live = reconcileApp()
		Expect(live.Status.ObservedGeneration).To(Equal(live.Generation))
		Expect(live.Status.Ready).To(BeFalse(), "two ready brokers of the old size must not satisfy the new spec")

		rollOut(3)
		Expect(reconcileApp().Status.Ready).To(BeTrue())
	})
})
