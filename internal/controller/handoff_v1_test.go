package controller

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v1 "github.com/wandb/operator/api/v1"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/reconciler"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/rand"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var _ = Describe("v1 owner handoff", func() {
	It("resumes after interruption, preserving other owners and the data in private state Secrets", func() {
		name := "legacy-" + rand.String(6)
		w := &v2.WeightsAndBiases{ObjectMeta: metav1.ObjectMeta{
			Namespace: "default", Name: name,
			Finalizers:  []string{"finalizer.app.wandb.com", "example.com/other"},
			Annotations: map[string]string{v1.V1ChartAnnotation: "{}", v1.V1ValuesAnnotation: "{}"},
		}}
		w.Spec.Wandb = v2.WandbAppSpec{Version: "0.79.0", Hostname: "https://legacy.example.test"}
		Expect(k8sClient.Create(ctx, w)).To(Succeed())
		owner := metav1.OwnerReference{APIVersion: v1.GroupVersion.String(), Kind: "WeightsAndBiases", Name: name, UID: w.UID}
		other := owner
		other.UID = "previous-installation"
		helm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
			Namespace: w.Namespace, Name: name, OwnerReferences: []metav1.OwnerReference{owner, other},
		}}
		Expect(k8sClient.Create(ctx, helm)).To(Succeed())
		v2Owner := owner
		v2Owner.APIVersion = v2.GroupVersion.String()
		managed := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
			Namespace: w.Namespace, Name: name + "-v2", OwnerReferences: []metav1.OwnerReference{v2Owner},
		}}
		Expect(k8sClient.Create(ctx, managed)).To(Succeed())
		state := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
			Namespace: w.Namespace, Name: name + "-spec-active",
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(w, v1.GroupVersion.WithKind("WeightsAndBiases"))},
		}, Data: map[string][]byte{"values": []byte("{}")}}
		Expect(k8sClient.Create(ctx, state)).To(Succeed())
		stateUID := state.UID
		changed := w.DeepCopy()
		changed.Annotations["example.com/changed"] = "yes"
		Expect(k8sClient.Update(ctx, changed)).To(Succeed())
		err := reconciler.HandoffV1(ctx, k8sClient, k8sClient, w)
		Expect(apierrors.IsConflict(err)).To(BeTrue(), "expected stale parent conflict, got %v", err)
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(helm), helm)).To(Succeed())
		Expect(helm.OwnerReferences).To(Equal([]metav1.OwnerReference{other}))
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(managed), managed)).To(Succeed())
		Expect(managed.OwnerReferences).To(Equal([]metav1.OwnerReference{v2Owner}))
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(w), w)).To(Succeed())
		Expect(w.Finalizers).To(ContainElement("finalizer.app.wandb.com"))
		Expect(reconciler.CheckInstanceDeletion(ctx, k8sClient, w)).To(MatchError(ContainSubstring("handoff")))

		Expect(reconciler.HandoffV1(ctx, k8sClient, k8sClient, w)).To(Succeed())
		Expect(w.Finalizers).To(ConsistOf(reconciler.CleanupFinalizer, "example.com/other"))
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(state), state)).To(Succeed())
		Expect(state.UID).To(Equal(stateUID))
		Expect(state.Data["values"]).To(Equal([]byte("{}")))
		Expect(metav1.IsControlledBy(state, w)).To(BeTrue())
		Expect(state.OwnerReferences[0].APIVersion).To(Equal(v2.GroupVersion.String()))
		Expect(reconciler.HandoffV1(ctx, nil, nil, w)).To(Succeed())

		// A third-party finalizer can keep the CR visible after v2 finished.
		now := metav1.Now()
		w.DeletionTimestamp = &now
		w.Finalizers = []string{"example.com/other"}
		Expect(reconciler.HandoffV1(ctx, nil, nil, w)).To(Succeed())
		w.Finalizers = append(w.Finalizers, "finalizer.app.wandb.com")
		Expect(reconciler.HandoffV1(ctx, nil, nil, w)).To(MatchError(ContainSubstring("terminating")))
	})
})
