package v2

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/reconciler"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

var _ = Describe("Infrastructure instance admission", func() {
	for _, kind := range []string{"MySQLInstance", "RedisInstance", "ObjectStoreInstance", "ClickHouseInstance", "BufstreamInstance"} {
		Context(kind, func() {
			var (
				operator client.Client
				w        *v2.WeightsAndBiases
				obj      client.Object
				i        reconciler.Instance
				summary  v2.InstanceSummary
			)

			saveSummary := func() {
				entries := map[string]v2.InstanceSummary{"default": summary}
				switch kind {
				case "MySQLInstance":
					w.Status.MySQLStatus = entries
				case "RedisInstance":
					w.Status.RedisStatus = entries
				case "ClickHouseInstance":
					w.Status.ClickHouseStatus = entries
				case "ObjectStoreInstance":
					w.Status.ObjectStoreStatus = entries
				case "BufstreamInstance":
					w.Status.KafkaStatus = &summary
				}
				Expect(k8sClient.Status().Update(ctx, w)).To(Succeed())
			}
			deleteParent := func(policy metav1.DeletionPropagation) {
				Expect(k8sClient.Delete(ctx, w, client.PropagationPolicy(policy))).To(Succeed())
				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(w), w)).To(Succeed())
				Expect(w.DeletionTimestamp).NotTo(BeNil())
			}
			preconditions := func() client.Preconditions {
				uid, rv := obj.GetUID(), obj.GetResourceVersion()
				return client.Preconditions{UID: &uid, ResourceVersion: &rv}
			}
			denied := func(c client.Client, opts ...client.DeleteOption) {
				err := c.Delete(ctx, obj, opts...)
				Expect(apierrors.IsForbidden(err)).To(BeTrue(), "expected webhook denial, got %v", err)
				live := reconciler.NewInstance(kind)
				Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(obj), live)).To(Succeed())
				Expect(live.GetUID()).To(Equal(obj.GetUID()))
				Expect(live.GetDeletionTimestamp()).To(BeNil())
			}

			BeforeEach(func() {
				// Both users have admin privileges so an RBAC denial cannot mask an admission bug.
				conf := rest.CopyConfig(cfg)
				conf.Impersonate = rest.ImpersonationConfig{UserName: "system:serviceaccount:operators:controller", Groups: []string{"system:masters"}}
				var err error
				operator, err = client.New(conf, client.Options{Scheme: k8sClient.Scheme()})
				Expect(err).NotTo(HaveOccurred())

				w = &v2.WeightsAndBiases{ObjectMeta: metav1.ObjectMeta{GenerateName: "instance-admission-", Namespace: "default", Finalizers: []string{reconciler.CleanupFinalizer}}}
				w.Spec.Wandb.Hostname = "https://example.test"
				w.Spec.Wandb.Version = testPinnedVersion
				w.Spec.Wandb.Features = map[string]bool{}
				Expect(k8sClient.Create(ctx, w)).To(Succeed())
				obj = reconciler.NewInstance(kind)
				obj.SetName(w.Name)
				obj.SetNamespace(w.Namespace)
				i = reconciler.InstanceFor(obj)
				*i.Inputs = v2.InstanceInputs{Installation: w.Name, InstallationUID: w.UID, InstallationNamespace: w.Namespace, Key: "default"}
				// Admission registration propagates asynchronously. Never run the probe as a real DELETE.
				Eventually(func() error {
					return k8sClient.Create(ctx, obj.DeepCopyObject().(client.Object), client.DryRunAll)
				}, 10*time.Second).Should(MatchError(ContainSubstring("only the operator")))
				Expect(operator.Create(ctx, obj)).To(Succeed())
				Expect(operator.Delete(ctx, obj, client.DryRunAll)).To(MatchError(ContainSubstring(reconciler.InstanceAdmissionDenied)))
				summary = v2.InstanceSummary{Ref: v2.InstanceReference{Name: obj.GetName(), Namespace: obj.GetNamespace(), UID: obj.GetUID()}}
				saveSummary()
				Expect(controllerutil.SetControllerReference(w, obj, operator.Scheme())).To(Succeed())
				Expect(k8sClient.Update(ctx, obj)).To(MatchError(ContainSubstring("only the operator")))
				i.Inputs.BoundUID, i.Inputs.Phase = obj.GetUID(), v2.InstanceActive
				Expect(operator.Update(ctx, obj)).To(Succeed())
			})

			It("blocks forged commands and permits only the exact orphan unlink", func() {
				forged := obj.DeepCopyObject().(client.Object)
				reconciler.InstanceFor(forged).Inputs.Phase = v2.InstancePurge
				Expect(k8sClient.Update(ctx, forged)).To(MatchError(ContainSubstring("only the operator")))
				reconciler.InstanceFor(forged).State.Released = v2.PurgeOnDelete
				Expect(k8sClient.Status().Update(ctx, forged)).To(MatchError(ContainSubstring("only the operator")))
				obj.SetOwnerReferences(nil)
				Expect(k8sClient.Update(ctx, obj)).To(MatchError(ContainSubstring("only the operator")))

				deleteParent(metav1.DeletePropagationOrphan)
				forged.SetOwnerReferences(nil)
				Expect(k8sClient.Update(ctx, forged)).To(MatchError(ContainSubstring("only the operator")))
				Expect(k8sClient.Update(ctx, obj)).To(Succeed())
				denied(operator, preconditions())
				i.Inputs.Phase = v2.InstanceDetach
				Expect(operator.Update(ctx, obj)).To(Succeed())
				i.State.Released = v2.DetachOnDelete
				Expect(operator.Status().Update(ctx, obj)).To(Succeed())
				denied(k8sClient, preconditions())
				denied(operator, preconditions())
			})

			It("requires both purge confirmations, the terminating parent and operator UID/RV preconditions", func() {
				denied(k8sClient)
				i.Inputs.Phase = v2.InstancePurge
				Expect(operator.Update(ctx, obj)).To(Succeed())
				summary.Release, summary.Purged = v2.PurgeOnDelete, true
				saveSummary()
				i.State.Released = v2.PurgeOnDelete
				Expect(operator.Status().Update(ctx, obj)).To(Succeed())
				denied(operator, preconditions())
				deleteParent(metav1.DeletePropagationForeground)
				i.State.Released = ""
				Expect(operator.Status().Update(ctx, obj)).To(Succeed())
				denied(operator, preconditions())
				i.State.Released = v2.PurgeOnDelete
				Expect(operator.Status().Update(ctx, obj)).To(Succeed())
				summary.Purged = false
				saveSummary()
				denied(operator, preconditions())
				summary.Purged, summary.Release = true, v2.DetachOnDelete
				saveSummary()
				denied(operator, preconditions())
				summary.Release, summary.Ref.UID = v2.PurgeOnDelete, "replaced-child"
				saveSummary()
				denied(operator, preconditions())
				summary.Ref.UID = obj.GetUID()
				saveSummary()
				denied(k8sClient, preconditions())
				denied(operator, client.Preconditions{UID: preconditions().UID})
				denied(operator, client.Preconditions{ResourceVersion: preconditions().ResourceVersion})
				Expect(operator.Delete(ctx, obj, preconditions(), client.PropagationPolicy(metav1.DeletePropagationForeground))).To(Succeed())

				// envtest has no GC. Simulate its final update after foreground cleanup.
				key := client.ObjectKeyFromObject(obj)
				Expect(operator.Get(ctx, key, obj)).To(Succeed())
				Expect(controllerutil.RemoveFinalizer(obj, metav1.FinalizerDeleteDependents)).To(BeTrue())
				Expect(k8sClient.Update(ctx, obj)).To(Succeed())
				Expect(apierrors.IsNotFound(operator.Get(ctx, key, obj))).To(BeTrue())
			})
		})
	}
})
