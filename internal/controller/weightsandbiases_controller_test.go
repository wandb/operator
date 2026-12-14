package controller

import (
	"context"
	"encoding/json"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	wandbcomv1 "github.com/wandb/operator/api/v1"
	"github.com/wandb/operator/pkg/wandb/spec"
	"github.com/wandb/operator/pkg/wandb/spec/channel/deployer/deployerfakes"
	"github.com/wandb/operator/pkg/wandb/spec/charts"
	"github.com/wandb/operator/pkg/wandb/spec/state"
	"github.com/wandb/operator/pkg/wandb/spec/state/secrets"
	"github.com/wandb/operator/pkg/wandb/status"

	appsv1 "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var deployerSpec = spec.Spec{
	Metadata: &spec.Metadata{
		"channelId":        "b56e1972-3c78-4de0-af90-e3597bb0785a",
		"channelName":      "Stable",
		"releaseId":        "74a7f750-de86-43fe-a945-5350646cf415",
		"releaseName":      "v202407-2.11",
		"releaseCreatedAt": "2024-07-02T18:35:42.479Z",
	},
	Chart: &charts.RepoRelease{
		URL:     "https://charts.wandb.ai",
		Name:    "operator-wandb",
		Version: "0.14.3",
		Debug:   false,
	},
	Values: spec.Values{
		"app": map[string]interface{}{
			"image": map[string]interface{}{
				"tag":        "0.56.0",
				"repository": "wandb/local",
			},
		},
		"weave": map[string]interface{}{
			"image": map[string]interface{}{
				"tag":        "0.56.0",
				"repository": "wandb/local",
			},
		},
		"console": map[string]interface{}{
			"image": map[string]interface{}{
				"tag":        "2.6.0",
				"repository": "wandb/console",
			},
		},
		"parquet": map[string]interface{}{
			"image": map[string]interface{}{
				"tag":        "0.56.0",
				"repository": "wandb/local",
			},
		},
	},
}

var recorder *record.FakeRecorder
var reconciler *WeightsAndBiasesReconciler

var _ = Describe("WeightsandbiasesController", func() {
	Describe("DryRun Reconcile", func() {
		BeforeEach(func() {
			ctx := context.Background()
			recorder = record.NewFakeRecorder(10)
			deployerClient := &deployerfakes.FakeDeployerInterface{}
			deployerClient.GetSpecReturns(&deployerSpec, nil)
			reconciler = &WeightsAndBiasesReconciler{
				Client:                 k8sClient,
				IsAirgapped:            false,
				DeployerClient:         deployerClient,
				Scheme:                 scheme.Scheme,
				Recorder:               recorder,
				DryRun:                 true,
				UserSpecEnabled:        true,
				DeployerChannelEnabled: true,
			}
			wandb := wandbcomv1.WeightsAndBiases{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test",
					Namespace: "default",
				},
				Spec: wandbcomv1.WeightsAndBiasesSpec{
					Chart: wandbcomv1.Object{Object: map[string]interface{}{}},
					Values: wandbcomv1.Object{Object: map[string]interface{}{
						"global": map[string]interface{}{
							"host": "https://qa-google.wandb.io",
						},
						"ingress": map[string]interface{}{
							"annotations": map[string]interface{}{
								"ingress.gcp.kubernetes.io/pre-shared-cert":   "wandb-qa-local-cert-content-hawk",
								"kubernetes.io/ingress.class":                 "gce",
								"kubernetes.io/ingress.global-static-ip-name": "wandb-qa-local-operator-address",
							},
							"nameOverride": "wandb-qa-local",
						},
					}},
				},
			}
			err := k8sClient.Create(ctx, &wandb)
			Expect(err).ToNot(HaveOccurred())
			res, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: wandb.Name, Namespace: wandb.Namespace}})
			Expect(err).ToNot(HaveOccurred())
			Expect(res).To(Equal(ctrl.Result{RequeueAfter: time.Duration(1 * time.Hour)}))
		})
		AfterEach(func() {
			ctx := context.Background()
			wandb := wandbcomv1.WeightsAndBiases{}
			err := k8sClient.Get(ctx, types.NamespacedName{Name: "test", Namespace: "default"}, &wandb)
			Expect(err).ToNot(HaveOccurred())
			err = k8sClient.Delete(ctx, &wandb)
			Expect(err).ToNot(HaveOccurred())
			err = k8sClient.Delete(ctx, &v1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "test-spec-active", Namespace: "default"}})
			Expect(err).ToNot(HaveOccurred())
			_, err = reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: wandb.Name, Namespace: wandb.Namespace}})
			Expect(err).ToNot(HaveOccurred())
			err = k8sClient.Get(ctx, types.NamespacedName{Name: "test", Namespace: "default"}, &wandb)
			Expect(err).To(HaveOccurred())
		})
		Context("When a WeightsAndBiases instance is created", func() {
			It("Should add the finalizer to the instance", func() {
				ctx := context.Background()
				wandb := wandbcomv1.WeightsAndBiases{}
				err := k8sClient.Get(ctx, types.NamespacedName{Name: "test", Namespace: "default"}, &wandb)
				Expect(err).ToNot(HaveOccurred())
				Expect(wandb.ObjectMeta.Finalizers).To(ContainElement(resFinalizer))
			})
			It("Should record a sequence of events", func() {
				Expect(recorder.Events).To(HaveLen(3))
				event := <-recorder.Events
				Expect(event).To(ContainSubstring("Normal Reconciling Reconciling"))
				event = <-recorder.Events
				Expect(event).To(ContainSubstring("Normal LoadingConfig Loading desired configuration"))
				event = <-recorder.Events
				Expect(event).To(ContainSubstring("Completed reconcile successfully"))
			})
			It("Should create an empty User Spec", func() {
				ctx := context.Background()
				wandb := wandbcomv1.WeightsAndBiases{}
				err := k8sClient.Get(ctx, types.NamespacedName{Name: "test", Namespace: "default"}, &wandb)
				Expect(err).ToNot(HaveOccurred())
				specManager := state.New(ctx, k8sClient, &wandb, scheme.Scheme, secrets.New(ctx, k8sClient, &wandb, scheme.Scheme))
				userSpec, err := specManager.GetUserInput()
				Expect(err).ToNot(HaveOccurred())
				Expect(userSpec.Values).To(BeEmpty())
				Expect(userSpec.Chart).To(BeNil())
				Expect(userSpec.Metadata).To(BeNil())
			})
		})
	})
	Describe("Reconcile with _releaseId set", func() {
		BeforeEach(func() {
			ctx := context.Background()
			recorder = record.NewFakeRecorder(10)
			deployerClient := &deployerfakes.FakeDeployerInterface{}
			deployerClient.GetSpecReturns(&deployerSpec, nil)
			reconciler = &WeightsAndBiasesReconciler{
				Client:                 k8sClient,
				IsAirgapped:            false,
				DeployerClient:         deployerClient,
				Scheme:                 scheme.Scheme,
				Recorder:               recorder,
				DryRun:                 true,
				UserSpecEnabled:        true,
				DeployerChannelEnabled: true,
			}
			wandb := wandbcomv1.WeightsAndBiases{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-release-id",
					Namespace: "default",
				},
				Spec: wandbcomv1.WeightsAndBiasesSpec{
					Chart: wandbcomv1.Object{Object: map[string]interface{}{}},
					Values: wandbcomv1.Object{Object: map[string]interface{}{
						"global": map[string]interface{}{
							"host": "https://qa-google.wandb.io",
						},
					}},
				},
			}
			err := k8sClient.Create(ctx, &wandb)
			Expect(err).ToNot(HaveOccurred())

			// Create UserSpec with _releaseId
			userSpec := &spec.Spec{
				Values: map[string]interface{}{
					"_releaseId": "0b901113-8135-48ae-bdaf-6fa82b4b2d28",
				},
			}
			err = state.New(ctx, k8sClient, &wandb, scheme.Scheme, secrets.New(ctx, k8sClient, &wandb, scheme.Scheme)).SetUserInput(userSpec)
			Expect(err).ToNot(HaveOccurred())

			res, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: wandb.Name, Namespace: wandb.Namespace}})
			Expect(err).ToNot(HaveOccurred())
			Expect(res).To(Equal(ctrl.Result{RequeueAfter: time.Duration(1 * time.Hour)}))
		})

		AfterEach(func() {
			ctx := context.Background()
			wandb := wandbcomv1.WeightsAndBiases{}
			err := k8sClient.Get(ctx, types.NamespacedName{Name: "test-release-id", Namespace: "default"}, &wandb)
			Expect(err).ToNot(HaveOccurred())
			err = k8sClient.Delete(ctx, &wandb)
			Expect(err).ToNot(HaveOccurred())
			err = k8sClient.Delete(ctx, &v1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "test-release-id-spec-active", Namespace: "default"}})
			Expect(err).ToNot(HaveOccurred())
			_, err = reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: wandb.Name, Namespace: wandb.Namespace}})
			Expect(err).ToNot(HaveOccurred())
			err = k8sClient.Get(ctx, types.NamespacedName{Name: "test-release-id", Namespace: "default"}, &wandb)
			Expect(err).To(HaveOccurred())
		})

		It("Should use the specified _releaseId from UserSpec in the final spec", func() {
			ctx := context.Background()
			wandb := wandbcomv1.WeightsAndBiases{}
			err := k8sClient.Get(ctx, types.NamespacedName{Name: "test-release-id", Namespace: "default"}, &wandb)
			Expect(err).ToNot(HaveOccurred())

			specManager := state.New(ctx, k8sClient, &wandb, scheme.Scheme, secrets.New(ctx, k8sClient, &wandb, scheme.Scheme))
			activeSpec, err := specManager.GetActive()
			Expect(err).ToNot(HaveOccurred())
			Expect(activeSpec.Values["_releaseId"]).To(Equal("0b901113-8135-48ae-bdaf-6fa82b4b2d28"))
		})
	})
	//TODO(dpanzella): Uncomment after fixing the helm kubernetes client to not be the default
	//Describe("Reconcile and Apply", func() {
	//	BeforeEach(func() {
	//		ctx := context.Background()
	//		recorder = record.NewFakeRecorder(10)
	//		deployerClient := &deployerfakes.FakeDeployerInterface{}
	//		deployerClient.GetSpecReturns(&deployerSpec, nil)
	//		reconciler = &WeightsAndBiasesReconciler{
	//			Client:         k8sClient,
	//			IsAirgapped:    false,
	//			DeployerClient: deployerClient,
	//			Scheme:         scheme.Scheme,
	//			Recorder:       recorder,
	//			DryRun:         false,
	//		}
	//		wandb := wandbcomv1.WeightsAndBiases{
	//			ObjectMeta: metav1.ObjectMeta{
	//				Name:      "test",
	//				Namespace: "default",
	//			},
	//			Spec: wandbcomv1.WeightsAndBiasesSpec{
	//				Chart: wandbcomv1.Object{Object: map[string]interface{}{}},
	//				Values: wandbcomv1.Object{Object: map[string]interface{}{
	//					"global": map[string]interface{}{
	//						"host": "https://qa-google.wandb.io",
	//					},
	//					"ingress": map[string]interface{}{
	//						"annotations": map[string]interface{}{
	//							"ingress.gcp.kubernetes.io/pre-shared-cert":   "wandb-qa-local-cert-content-hawk",
	//							"kubernetes.io/ingress.class":                 "gce",
	//							"kubernetes.io/ingress.global-static-ip-name": "wandb-qa-local-operator-address",
	//						},
	//						"nameOverride": "wandb-qa-local",
	//					},
	//				}},
	//			},
	//		}
	//		err := k8sClient.Create(ctx, &wandb)
	//		Expect(err).ToNot(HaveOccurred())
	//		res, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: wandb.Name, Namespace: wandb.Namespace}})
	//		Expect(err).ToNot(HaveOccurred())
	//		Expect(res).To(Equal(ctrl.Result{RequeueAfter: time.Duration(1 * time.Hour)}))
	//	})
	//	AfterEach(func() {
	//		ctx := context.Background()
	//		wandb := wandbcomv1.WeightsAndBiases{}
	//		err := k8sClient.Get(ctx, types.NamespacedName{Name: "test", Namespace: "default"}, &wandb)
	//		Expect(err).ToNot(HaveOccurred())
	//		err = k8sClient.Delete(ctx, &wandb)
	//		Expect(err).ToNot(HaveOccurred())
	//		err = k8sClient.Delete(ctx, &v1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "test-spec-active", Namespace: "default"}})
	//		Expect(err).ToNot(HaveOccurred())
	//		err = k8sClient.Get(ctx, types.NamespacedName{Name: "test", Namespace: "default"}, &wandb)
	//		Expect(err).ToNot(HaveOccurred())
	//		controllerutil.RemoveFinalizer(&wandb, resFinalizer)
	//		err = k8sClient.Update(ctx, &wandb)
	//		Expect(err).ToNot(HaveOccurred())
	//		err = k8sClient.Get(ctx, types.NamespacedName{Name: "test", Namespace: "default"}, &wandb)
	//		Expect(err).To(HaveOccurred())
	//	})
	//	Context("When a WeightsAndBiases instance is created", func() {
	//		It("Should add the finalizer to the instance", func() {
	//			ctx := context.Background()
	//			wandb := wandbcomv1.WeightsAndBiases{}
	//			err := k8sClient.Get(ctx, types.NamespacedName{Name: "test", Namespace: "default"}, &wandb)
	//			Expect(err).ToNot(HaveOccurred())
	//			Expect(wandb.ObjectMeta.Finalizers).To(ContainElement(resFinalizer))
	//		})
	//		It("Should record a sequence of events", func() {
	//			Expect(recorder.Events).To(HaveLen(3))
	//			event := <-recorder.Events
	//			Expect(event).To(ContainSubstring("Normal Reconciling Reconciling"))
	//			event = <-recorder.Events
	//			Expect(event).To(ContainSubstring("Normal LoadingConfig Loading desired configuration"))
	//			event = <-recorder.Events
	//			Expect(event).To(ContainSubstring("Completed reconcile successfully"))
	//		})
	//		It("Should add ownerrefs to the resources", func() {
	//			ctx := context.Background()
	//			labels := client.MatchingLabels{
	//				"app.kubernetes.io/managed-by": "Helm",
	//				"app.kubernetes.io/instance":   "test",
	//			}
	//			deploymentList := appsv1.DeploymentList{}
	//			err := k8sClient.List(ctx, &deploymentList, labels)
	//			Expect(err).ToNot(HaveOccurred())
	//			for _, deployment := range deploymentList.Items {
	//				ownerRefs := deployment.GetOwnerReferences()
	//				Expect(ownerRefs).To(HaveLen(1))
	//				Expect(ownerRefs[0].Name).To(Equal("test"))
	//			}
	//		})
	//	})
	//})
	Describe("Managed spec fallback", Label("managed spec fallback"), func() {
		const name = "test-managed-fallback"
		var deployerClient *deployerfakes.FakeDeployerInterface

		BeforeEach(func() {
			ctx := context.Background()
			recorder = record.NewFakeRecorder(10)
			deployerClient = &deployerfakes.FakeDeployerInterface{}
			deployerValuesJSON, err := json.Marshal(deployerSpec.Values)
			Expect(err).NotTo(HaveOccurred())
			var deployerValues spec.Values
			Expect(json.Unmarshal(deployerValuesJSON, &deployerValues)).To(Succeed())
			deployerValues["global"] = map[string]interface{}{
				"extraEnv": map[string]interface{}{"TAG_CLOUD": "GCP"},
			}
			deployerBaseSpec := deployerSpec
			deployerBaseSpec.Values = deployerValues
			deployerClient.GetSpecReturns(&deployerBaseSpec, nil)
			reconciler = &WeightsAndBiasesReconciler{
				Client:                 k8sClient,
				IsAirgapped:            false,
				DeployerClient:         deployerClient,
				Scheme:                 scheme.Scheme,
				Recorder:               recorder,
				DryRun:                 true,
				ManagedSpecEnabled:     true,
				UserSpecEnabled:        true,
				DeployerChannelEnabled: true,
			}

			wandb := &wandbcomv1.WeightsAndBiases{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
				Spec: wandbcomv1.WeightsAndBiasesSpec{
					Chart:  wandbcomv1.Object{Object: map[string]interface{}{}},
					Values: wandbcomv1.Object{Object: map[string]interface{}{}},
				},
			}
			Expect(k8sClient.Create(ctx, wandb)).To(Succeed())

			chartJSON, err := json.Marshal(deployerBaseSpec.Chart)
			Expect(err).NotTo(HaveOccurred())
			managedValuesJSON, err := json.Marshal(deployerValues)
			Expect(err).NotTo(HaveOccurred())
			var managedValues spec.Values
			Expect(json.Unmarshal(managedValuesJSON, &managedValues)).To(Succeed())
			managedGlobal := managedValues["global"].(map[string]interface{})
			managedGlobal["cloudProvider"] = "gcp"
			managedGlobal["extraEnv"].(map[string]interface{})["TAG_CUSTOMER_NS"] = "wandb-test"
			valuesJSON, err := json.Marshal(managedValues)
			Expect(err).NotTo(HaveOccurred())
			managedSpec := &v1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{Name: managedSpecConfigMapName, Namespace: "default"},
				Data: map[string]string{
					"chart":  string(chartJSON),
					"values": string(valuesJSON),
				},
			}
			Expect(k8sClient.Create(ctx, managedSpec)).To(Succeed())
		})

		AfterEach(func() {
			ctx := context.Background()
			wandb := &wandbcomv1.WeightsAndBiases{}
			key := types.NamespacedName{Name: name, Namespace: "default"}
			if err := k8sClient.Get(ctx, key, wandb); err == nil {
				Expect(k8sClient.Delete(ctx, wandb)).To(Succeed())
				_, err = reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
				Expect(err).NotTo(HaveOccurred())
			}

			objects := []client.Object{
				&v1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: managedSpecConfigMapName, Namespace: "default"}},
				&v1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name + "-spec-user", Namespace: "default"}},
				&v1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name + "-spec-active", Namespace: "default"}},
				&v1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name + "-latest-cached-release", Namespace: "default"}},
			}
			for _, object := range objects {
				Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, object))).To(Succeed())
			}
		})

		It("keeps fetching and caching Deployer while managed spec is selected", func() {
			ctx := context.Background()
			request := ctrl.Request{NamespacedName: types.NamespacedName{Name: name, Namespace: "default"}}
			for i := 1; i <= 2; i++ {
				_, err := reconciler.Reconcile(ctx, request)
				Expect(err).NotTo(HaveOccurred())
				Expect(deployerClient.GetSpecCallCount()).To(Equal(i))
			}
			cached := &v1.Secret{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name + "-latest-cached-release", Namespace: "default"}, cached)).To(Succeed())
			var cachedValues spec.Values
			Expect(json.Unmarshal(cached.Data["values"], &cachedValues)).To(Succeed())
			Expect(cachedValues["global"].(map[string]interface{})).NotTo(HaveKey("cloudProvider"))

			active := &v1.Secret{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name + "-spec-active", Namespace: "default"}, active)).To(Succeed())
			var activeValues spec.Values
			Expect(json.Unmarshal(active.Data["values"], &activeValues)).To(Succeed())
			Expect(activeValues["global"].(map[string]interface{})).To(HaveKeyWithValue("cloudProvider", "gcp"))
			oldState := &v1.ConfigMap{}
			Expect(apierrors.IsNotFound(k8sClient.Get(ctx, types.NamespacedName{Name: "wandb-managed-spec-state", Namespace: "default"}, oldState))).To(BeTrue())
		})

		It("installs from managed spec when airgapped without calling Deployer", func() {
			ctx := context.Background()
			key := types.NamespacedName{Name: name, Namespace: "default"}
			reconciler.IsAirgapped = true

			_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
			Expect(err).NotTo(HaveOccurred())
			Expect(deployerClient.GetSpecCallCount()).To(Equal(0))

			active := &v1.Secret{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name + "-spec-active", Namespace: "default"}, active)).To(Succeed())
			var activeValues spec.Values
			Expect(json.Unmarshal(active.Data["values"], &activeValues)).To(Succeed())
			Expect(activeValues["global"].(map[string]interface{})).To(HaveKeyWithValue("cloudProvider", "gcp"))
		})

		It("waits for managed spec when airgapped instead of applying a CR-pinned chart", func() {
			ctx := context.Background()
			key := types.NamespacedName{Name: name, Namespace: "default"}
			request := ctrl.Request{NamespacedName: key}
			reconciler.IsAirgapped = true

			wandb := &wandbcomv1.WeightsAndBiases{}
			Expect(k8sClient.Get(ctx, key, wandb)).To(Succeed())
			wandb.Spec.Chart = wandbcomv1.Object{Object: map[string]interface{}{
				"url": "https://charts.wandb.ai", "name": "operator-wandb", "version": "0.43.5",
			}}
			Expect(k8sClient.Update(ctx, wandb)).To(Succeed())
			Expect(k8sClient.Delete(ctx, &v1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
				Name: managedSpecConfigMapName, Namespace: "default",
			}})).To(Succeed())

			result, err := reconciler.Reconcile(ctx, request)
			Expect(err).NotTo(HaveOccurred())
			Expect(result.RequeueAfter).To(BeNumerically(">", 0))
			Expect(deployerClient.GetSpecCallCount()).To(Equal(0))

			Expect(k8sClient.Get(ctx, key, wandb)).To(Succeed())
			Expect(wandb.Status.Phase).To(Equal(string(status.WaitingForManagedSpec)))
			Expect(wandb.Finalizers).NotTo(ContainElement(resFinalizer))
			Expect(apierrors.IsNotFound(k8sClient.Get(ctx, types.NamespacedName{
				Name: name + "-spec-active", Namespace: "default",
			}, &v1.Secret{}))).To(BeTrue())
		})

		It("waits for managed spec without calling Deployer when the Deployer channel is disabled", func() {
			ctx := context.Background()
			key := types.NamespacedName{Name: name, Namespace: "default"}
			reconciler.DeployerChannelEnabled = false

			wandb := &wandbcomv1.WeightsAndBiases{}
			Expect(k8sClient.Get(ctx, key, wandb)).To(Succeed())
			wandb.Spec.Chart = wandbcomv1.Object{Object: map[string]interface{}{
				"url": "https://charts.wandb.ai", "name": "operator-wandb", "version": "0.43.5",
			}}
			Expect(k8sClient.Update(ctx, wandb)).To(Succeed())
			Expect(k8sClient.Delete(ctx, &v1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
				Name: managedSpecConfigMapName, Namespace: "default",
			}})).To(Succeed())

			result, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
			Expect(err).NotTo(HaveOccurred())
			Expect(result.RequeueAfter).To(BeNumerically(">", 0))
			Expect(deployerClient.GetSpecCallCount()).To(Equal(0))
			Expect(k8sClient.Get(ctx, key, wandb)).To(Succeed())
			Expect(wandb.Status.Phase).To(Equal(string(status.WaitingForManagedSpec)))
			Expect(apierrors.IsNotFound(k8sClient.Get(ctx, types.NamespacedName{
				Name: name + "-spec-active", Namespace: "default",
			}, &v1.Secret{}))).To(BeTrue())
		})

		It("keeps a running install's active spec while managed spec is invalid, then recovers", func() {
			ctx := context.Background()
			key := types.NamespacedName{Name: name, Namespace: "default"}
			request := ctrl.Request{NamespacedName: key}
			activeKey := types.NamespacedName{Name: name + "-spec-active", Namespace: "default"}
			reconciler.DeployerChannelEnabled = false

			_, err := reconciler.Reconcile(ctx, request)
			Expect(err).NotTo(HaveOccurred())
			active := &v1.Secret{}
			Expect(k8sClient.Get(ctx, activeKey, active)).To(Succeed())
			appliedValues := active.Data["values"]

			managedSpec := &v1.ConfigMap{}
			cmKey := types.NamespacedName{Name: managedSpecConfigMapName, Namespace: "default"}
			Expect(k8sClient.Get(ctx, cmKey, managedSpec)).To(Succeed())
			validValues := managedSpec.Data["values"]
			managedSpec.Data["values"] = "{"
			Expect(k8sClient.Update(ctx, managedSpec)).To(Succeed())

			result, err := reconciler.Reconcile(ctx, request)
			Expect(err).NotTo(HaveOccurred())
			Expect(result.RequeueAfter).To(Equal(managedSpecRetryInterval))
			wandb := &wandbcomv1.WeightsAndBiases{}
			Expect(k8sClient.Get(ctx, key, wandb)).To(Succeed())
			Expect(wandb.Status.Phase).To(Equal(string(status.WaitingForManagedSpec)))
			Expect(k8sClient.Get(ctx, activeKey, active)).To(Succeed())
			Expect(active.Data["values"]).To(Equal(appliedValues))

			Expect(k8sClient.Get(ctx, cmKey, managedSpec)).To(Succeed())
			managedSpec.Data["values"] = validValues
			Expect(k8sClient.Update(ctx, managedSpec)).To(Succeed())

			_, err = reconciler.Reconcile(ctx, request)
			Expect(err).NotTo(HaveOccurred())
			Expect(k8sClient.Get(ctx, key, wandb)).To(Succeed())
			Expect(wandb.Status.Phase).To(Equal(string(status.Completed)))
			Expect(deployerClient.GetSpecCallCount()).To(Equal(0))
		})

		It("installs from managed spec without calling Deployer when the Deployer channel is disabled", func() {
			ctx := context.Background()
			key := types.NamespacedName{Name: name, Namespace: "default"}
			reconciler.DeployerChannelEnabled = false

			_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key})
			Expect(err).NotTo(HaveOccurred())
			Expect(deployerClient.GetSpecCallCount()).To(Equal(0))
			active := &v1.Secret{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name + "-spec-active", Namespace: "default"}, active)).To(Succeed())
			var activeValues spec.Values
			Expect(json.Unmarshal(active.Data["values"], &activeValues)).To(Succeed())
			Expect(activeValues["global"].(map[string]interface{})).To(HaveKeyWithValue("cloudProvider", "gcp"))
		})

		It("does not let a missing managed spec block deletion when airgapped", func() {
			ctx := context.Background()
			key := types.NamespacedName{Name: name, Namespace: "default"}
			request := ctrl.Request{NamespacedName: key}
			reconciler.IsAirgapped = true

			_, err := reconciler.Reconcile(ctx, request)
			Expect(err).NotTo(HaveOccurred())
			Expect(k8sClient.Delete(ctx, &v1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
				Name: managedSpecConfigMapName, Namespace: "default",
			}})).To(Succeed())

			wandb := &wandbcomv1.WeightsAndBiases{}
			Expect(k8sClient.Get(ctx, key, wandb)).To(Succeed())
			Expect(wandb.Finalizers).To(ContainElement(resFinalizer))
			Expect(k8sClient.Delete(ctx, wandb)).To(Succeed())

			_, err = reconciler.Reconcile(ctx, request)
			Expect(err).NotTo(HaveOccurred())
			Expect(apierrors.IsNotFound(k8sClient.Get(ctx, key, &wandbcomv1.WeightsAndBiases{}))).To(BeTrue())
		})

		It("does not let a missing managed spec block deletion", func() {
			ctx := context.Background()
			key := types.NamespacedName{Name: name, Namespace: "default"}
			request := ctrl.Request{NamespacedName: key}

			_, err := reconciler.Reconcile(ctx, request)
			Expect(err).NotTo(HaveOccurred())

			managedSpec := &v1.ConfigMap{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{
				Name: managedSpecConfigMapName, Namespace: "default",
			}, managedSpec)).To(Succeed())
			Expect(k8sClient.Delete(ctx, managedSpec)).To(Succeed())

			wandb := &wandbcomv1.WeightsAndBiases{}
			Expect(k8sClient.Get(ctx, key, wandb)).To(Succeed())
			Expect(k8sClient.Delete(ctx, wandb)).To(Succeed())

			_, err = reconciler.Reconcile(ctx, request)
			Expect(err).NotTo(HaveOccurred())
			Expect(apierrors.IsNotFound(k8sClient.Get(ctx, key, &wandbcomv1.WeightsAndBiases{}))).To(BeTrue())
		})
	})
})

var _ = Describe("Reconcile disabled (handoff)", func() {
	var deployerClient *deployerfakes.FakeDeployerInterface
	var name string

	BeforeEach(func() {
		name = "handoff"
		recorder = record.NewFakeRecorder(10)
		deployerClient = &deployerfakes.FakeDeployerInterface{}
		reconciler = &WeightsAndBiasesReconciler{
			Client:            k8sClient,
			DeployerClient:    deployerClient,
			Scheme:            scheme.Scheme,
			Recorder:          recorder,
			UserSpecEnabled:   true,
			ReconcileDisabled: true,
		}
	})

	AfterEach(func() {
		ctx := context.Background()
		key := types.NamespacedName{Name: name, Namespace: "default"}
		wandb := &wandbcomv1.WeightsAndBiases{}
		if err := k8sClient.Get(ctx, key, wandb); err == nil {
			wandb.Finalizers = nil
			Expect(k8sClient.Update(ctx, wandb)).To(Succeed())
			Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, wandb))).To(Succeed())
		}

		objects := []client.Object{
			&v1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: name + "-helm-config", Namespace: "default"}},
			&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: name + "-helm-deployment", Namespace: "default"}},
			&v1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name + "-non-helm-secret", Namespace: "default"}},
			&v1.Secret{ObjectMeta: metav1.ObjectMeta{Name: state.UserSpecName(name), Namespace: "default"}},
		}
		for _, object := range objects {
			Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, object))).To(Succeed())
		}
	})

	It("releases Helm ownership but retains unrelated and non-Helm ownership", func() {
		ctx := context.Background()
		name = "handoff-ownership"
		wandb := &wandbcomv1.WeightsAndBiases{
			ObjectMeta: metav1.ObjectMeta{
				Name:       name,
				Namespace:  "default",
				Finalizers: []string{resFinalizer},
			},
		}
		Expect(k8sClient.Create(ctx, wandb)).To(Succeed())

		wandbOwner := metav1.OwnerReference{
			APIVersion: wandbcomv1.GroupVersion.String(),
			Kind:       "WeightsAndBiases",
			Name:       wandb.Name,
			UID:        wandb.UID,
		}
		unrelatedOwner := metav1.OwnerReference{
			APIVersion: "v1",
			Kind:       "ConfigMap",
			Name:       "unrelated",
			UID:        types.UID("unrelated"),
		}
		helmLabels := map[string]string{
			"app.kubernetes.io/managed-by": "Helm",
			"app.kubernetes.io/instance":   name,
		}
		configMap := &v1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name:            name + "-helm-config",
				Namespace:       wandb.Namespace,
				Labels:          helmLabels,
				OwnerReferences: []metav1.OwnerReference{wandbOwner, unrelatedOwner},
			},
		}
		Expect(k8sClient.Create(ctx, configMap)).To(Succeed())

		deployment := &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{
				Name:            name + "-helm-deployment",
				Namespace:       wandb.Namespace,
				Labels:          helmLabels,
				OwnerReferences: []metav1.OwnerReference{wandbOwner, unrelatedOwner},
			},
			Spec: appsv1.DeploymentSpec{
				Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": name}},
				Template: v1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": name}},
					Spec:       v1.PodSpec{Containers: []v1.Container{{Name: "app", Image: "example.invalid/app"}}},
				},
			},
		}
		Expect(k8sClient.Create(ctx, deployment)).To(Succeed())

		secret := &v1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:            name + "-non-helm-secret",
				Namespace:       wandb.Namespace,
				Labels:          map[string]string{"app": "handoff"},
				OwnerReferences: []metav1.OwnerReference{wandbOwner},
			},
		}
		Expect(k8sClient.Create(ctx, secret)).To(Succeed())

		_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: name, Namespace: wandb.Namespace}})
		Expect(err).NotTo(HaveOccurred())

		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(configMap), configMap)).To(Succeed())
		Expect(configMap.OwnerReferences).To(ConsistOf(unrelatedOwner))
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(deployment), deployment)).To(Succeed())
		Expect(deployment.OwnerReferences).To(ConsistOf(unrelatedOwner))
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(secret), secret)).To(Succeed())
		Expect(secret.OwnerReferences).To(Equal([]metav1.OwnerReference{wandbOwner}))

		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name, Namespace: wandb.Namespace}, wandb)).To(Succeed())
		Expect(wandb.Finalizers).NotTo(ContainElement(resFinalizer))
		Expect(wandb.Status.Phase).To(Equal(string(status.HandedOff)))
		Expect(deployerClient.GetSpecCallCount()).To(Equal(0))
		userSpecSecret := &v1.Secret{}
		Expect(apierrors.IsNotFound(k8sClient.Get(ctx, types.NamespacedName{
			Name: state.UserSpecName(name), Namespace: wandb.Namespace,
		}, userSpecSecret))).To(BeTrue())
		Expect(len(recorder.Events)).To(Equal(1))
		Expect(<-recorder.Events).To(ContainSubstring("Normal HandedOff"))
	})

	It("removes the finalizer on deletion without pruning Helm resources", func() {
		ctx := context.Background()
		name = "handoff-deleting"
		wandb := &wandbcomv1.WeightsAndBiases{
			ObjectMeta: metav1.ObjectMeta{
				Name:       name,
				Namespace:  "default",
				Finalizers: []string{resFinalizer},
			},
		}
		Expect(k8sClient.Create(ctx, wandb)).To(Succeed())

		configMap := &v1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name:      name + "-helm-config",
				Namespace: wandb.Namespace,
				Labels: map[string]string{
					"app.kubernetes.io/managed-by": "Helm",
					"app.kubernetes.io/instance":   name,
				},
				OwnerReferences: []metav1.OwnerReference{{
					APIVersion: wandbcomv1.GroupVersion.String(),
					Kind:       "WeightsAndBiases",
					Name:       wandb.Name,
					UID:        wandb.UID,
				}},
			},
		}
		Expect(k8sClient.Create(ctx, configMap)).To(Succeed())
		Expect(k8sClient.Delete(ctx, wandb)).To(Succeed())
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name, Namespace: wandb.Namespace}, wandb)).To(Succeed())
		Expect(wandb.DeletionTimestamp.IsZero()).To(BeFalse())

		_, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: name, Namespace: wandb.Namespace}})
		Expect(err).NotTo(HaveOccurred())
		Expect(deployerClient.GetSpecCallCount()).To(Equal(0))
		Expect(len(recorder.Events)).To(Equal(0))
		Expect(apierrors.IsNotFound(k8sClient.Get(ctx, types.NamespacedName{Name: name, Namespace: wandb.Namespace}, wandb))).To(BeTrue())
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(configMap), configMap)).To(Succeed())
	})

	It("does not patch resources on a second handoff reconcile", func() {
		ctx := context.Background()
		name = "handoff-idempotent"
		wandb := &wandbcomv1.WeightsAndBiases{
			ObjectMeta: metav1.ObjectMeta{
				Name:       name,
				Namespace:  "default",
				Finalizers: []string{resFinalizer},
			},
		}
		Expect(k8sClient.Create(ctx, wandb)).To(Succeed())

		configMap := &v1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name:      name + "-helm-config",
				Namespace: wandb.Namespace,
				Labels: map[string]string{
					"app.kubernetes.io/managed-by": "Helm",
					"app.kubernetes.io/instance":   name,
				},
				OwnerReferences: []metav1.OwnerReference{{
					APIVersion: wandbcomv1.GroupVersion.String(),
					Kind:       "WeightsAndBiases",
					Name:       wandb.Name,
					UID:        wandb.UID,
				}},
			},
		}
		Expect(k8sClient.Create(ctx, configMap)).To(Succeed())

		request := ctrl.Request{NamespacedName: types.NamespacedName{Name: name, Namespace: wandb.Namespace}}
		_, err := reconciler.Reconcile(ctx, request)
		Expect(err).NotTo(HaveOccurred())
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(configMap), configMap)).To(Succeed())
		resourceVersion := configMap.ResourceVersion

		_, err = reconciler.Reconcile(ctx, request)
		Expect(err).NotTo(HaveOccurred())
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(configMap), configMap)).To(Succeed())
		Expect(configMap.ResourceVersion).To(Equal(resourceVersion))
		Expect(deployerClient.GetSpecCallCount()).To(Equal(0))
	})
})
