package seaweedfs

import (
	"context"
	"net/http"
	"net/http/httptest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	seaweedv1 "github.com/wandb/operator/pkg/vendored/seaweedfs-operator/seaweed.seaweedfs.com/v1"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

var _ = Describe("SeaweedFS writable storage probe", func() {
	It("reports writable storage after an allocation succeeds", func() {
		server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
			Expect(request.URL.Path).To(Equal("/dir/assign"))
			_, err := response.Write([]byte(`{"fid":"3,01637037d6","url":"volume:8444","count":1}`))
			Expect(err).NotTo(HaveOccurred())
		}))
		DeferCleanup(server.Close)

		condition := probeSeaweedAllocation(context.Background(), server.Client(), server.URL+"/dir/assign")

		Expect(condition.Type).To(Equal(SeaweedWritableType))
		Expect(condition.Status).To(Equal(metav1.ConditionTrue))
		Expect(condition.Reason).To(Equal("AllocationSucceeded"))
	})

	It("reports allocation errors as not writable", func() {
		server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
			response.WriteHeader(http.StatusInternalServerError)
			_, err := response.Write([]byte(`{"error":"No writable volumes and no free volumes left"}`))
			Expect(err).NotTo(HaveOccurred())
		}))
		DeferCleanup(server.Close)

		condition := probeSeaweedAllocation(context.Background(), server.Client(), server.URL)

		Expect(condition.Status).To(Equal(metav1.ConditionFalse))
		Expect(condition.Reason).To(Equal("AllocationFailed"))
		Expect(condition.Message).To(ContainSubstring("No writable volumes"))
	})

	It("rejects successful responses without an allocation", func() {
		server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
			_, err := response.Write([]byte(`{"count":0}`))
			Expect(err).NotTo(HaveOccurred())
		}))
		DeferCleanup(server.Close)

		condition := probeSeaweedAllocation(context.Background(), server.Client(), server.URL)

		Expect(condition.Status).To(Equal(metav1.ConditionFalse))
		Expect(condition.Message).To(ContainSubstring("file ID"))
	})

	It("reports an unauthenticated S3 API response as reachable", func() {
		server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
			response.WriteHeader(http.StatusForbidden)
		}))
		DeferCleanup(server.Close)

		condition := probeSeaweedS3(context.Background(), server.Client(), server.URL)

		Expect(condition.Type).To(Equal(SeaweedS3ReachableType))
		Expect(condition.Status).To(Equal(metav1.ConditionTrue))
		Expect(condition.Reason).To(Equal("EndpointReachable"))
	})

	It("rejects an unavailable S3 API", func() {
		server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
			response.WriteHeader(http.StatusServiceUnavailable)
		}))
		DeferCleanup(server.Close)

		condition := probeSeaweedS3(context.Background(), server.Client(), server.URL)

		Expect(condition.Status).To(Equal(metav1.ConditionFalse))
		Expect(condition.Reason).To(Equal("EndpointUnavailable"))
	})
})

var _ = Describe("SeaweedFS rollout detection", func() {
	seaweed := func(generation, observed int64) *seaweedv1.Seaweed {
		return &seaweedv1.Seaweed{
			ObjectMeta: metav1.ObjectMeta{Name: "seaweedfs", Namespace: "wandb", Generation: generation},
			Status:     seaweedv1.SeaweedStatus{ObservedGeneration: observed},
		}
	}
	component := func(name string, rolling bool) *appsv1.StatefulSet {
		sts := &appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "wandb", Generation: 1},
			Spec:       appsv1.StatefulSetSpec{Replicas: ptr.To[int32](1)},
			Status: appsv1.StatefulSetStatus{
				ObservedGeneration: 1, Replicas: 1, ReadyReplicas: 1, UpdatedReplicas: 1,
				CurrentRevision: "a", UpdateRevision: "a",
			},
		}
		if rolling {
			sts.Status.UpdateRevision = "b"
		}
		return sts
	}
	newClient := func(objs ...client.Object) client.Client {
		scheme := runtime.NewScheme()
		Expect(appsv1.AddToScheme(scheme)).To(Succeed())
		return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
	}
	settled := func() []client.Object {
		return []client.Object{
			component("seaweedfs-master", false), component("seaweedfs-volume", false), component("seaweedfs-filer", false),
		}
	}

	It("is settled once the operator has reconciled the generation and every StatefulSet has rolled", func() {
		blocker, err := rolloutBlocker(context.Background(), newClient(settled()...), seaweed(3, 3))
		Expect(err).NotTo(HaveOccurred())
		Expect(blocker).To(BeEmpty())
	})

	It("waits for the operator to reconcile a new generation, even with settled StatefulSets", func() {
		blocker, err := rolloutBlocker(context.Background(), newClient(settled()...), seaweed(3, 2))
		Expect(err).NotTo(HaveOccurred())
		Expect(blocker).To(ContainSubstring("has not reconciled generation 3"))
	})

	It("does not wait on an operator that never reports an observed generation", func() {
		blocker, err := rolloutBlocker(context.Background(), newClient(settled()...), seaweed(3, 0))
		Expect(err).NotTo(HaveOccurred())
		Expect(blocker).To(BeEmpty())
	})

	It("names the component StatefulSet that is still rolling", func() {
		cl := newClient(component("seaweedfs-master", false), component("seaweedfs-volume", true), component("seaweedfs-filer", false))
		blocker, err := rolloutBlocker(context.Background(), cl, seaweed(3, 3))
		Expect(err).NotTo(HaveOccurred())
		Expect(blocker).To(HavePrefix("seaweedfs-volume:"))
	})
})
