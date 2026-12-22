package common

import (
	"context"
	"errors"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func claimStatefulSet(name string, replicas int32, templates ...string) *appsv1.StatefulSet {
	sts := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "wandb"},
		Spec:       appsv1.StatefulSetSpec{Replicas: ptr.To(replicas)},
	}
	for _, template := range templates {
		sts.Spec.VolumeClaimTemplates = append(sts.Spec.VolumeClaimTemplates,
			corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: template}})
	}
	return sts
}

func boundClaim(name, requested, capacity string) *corev1.PersistentVolumeClaim {
	return &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "wandb"},
		Spec: corev1.PersistentVolumeClaimSpec{Resources: corev1.VolumeResourceRequirements{
			Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse(requested)},
		}},
		Status: corev1.PersistentVolumeClaimStatus{
			Phase:    corev1.ClaimBound,
			Capacity: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse(capacity)},
		},
	}
}

// claimClient is a fake client whose apiserver refuses to resize the named
// claims, the way the PersistentVolumeClaimResize admission plugin does for a
// StorageClass without allowVolumeExpansion.
func claimClient(t *testing.T, fixed []string, objects ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := appsv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).WithInterceptorFuncs(interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			for _, name := range fixed {
				if obj.GetName() == name {
					return apierrors.NewForbidden(
						schema.GroupResource{Resource: "persistentvolumeclaims"}, name,
						errStorageClassFixed,
					)
				}
			}
			return c.Patch(ctx, obj, patch, opts...)
		},
	}).Build()
}

var errStorageClassFixed = errors.New(
	"only dynamically provisioned pvc can be resized and the storageclass that provisions the pvc must support resize",
)

func storageRequest(t *testing.T, cl client.Client, name string) string {
	t.Helper()
	claim := &corev1.PersistentVolumeClaim{}
	if err := cl.Get(context.Background(), types.NamespacedName{Namespace: "wandb", Name: name}, claim); err != nil {
		t.Fatalf("get claim %s: %v", name, err)
	}
	requested := claim.Spec.Resources.Requests[corev1.ResourceStorage]
	return requested.String()
}

func TestGrowStatefulSetClaims(t *testing.T) {
	t.Parallel()

	unbound := boundClaim("data-store-2", "10Gi", "10Gi")
	unbound.Status = corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending}
	cl := claimClient(t, []string{"data-store-1"},
		claimStatefulSet("store", 3, "data", "conf"),
		boundClaim("data-store-0", "10Gi", "10Gi"),
		boundClaim("data-store-1", "10Gi", "10Gi"),
		unbound,
		boundClaim("conf-store-0", "1Gi", "1Gi"),
		// Left behind by a scale-down; no replica mounts it any more.
		boundClaim("data-store-3", "10Gi", "10Gi"),
		boundClaim("data-other-0", "10Gi", "10Gi"),
	)

	target := StatefulSetClaimTarget{StatefulSet: "store", Storage: resource.MustParse("20Gi"), SkipTemplates: []string{"conf"}}
	missing := StatefulSetClaimTarget{StatefulSet: "not-created-yet", Storage: resource.MustParse("20Gi")}
	if err := GrowStatefulSetClaims(context.Background(), cl, "wandb", target, missing); err != nil {
		t.Fatalf("grow: %v", err)
	}

	for name, want := range map[string]string{
		"data-store-0": "20Gi",
		"data-store-1": "10Gi", // refused by the apiserver
		"data-store-2": "10Gi", // not bound yet
		"data-store-3": "10Gi",
		"conf-store-0": "1Gi",
		"data-other-0": "10Gi",
	} {
		if got := storageRequest(t, cl, name); got != want {
			t.Errorf("%s requests %s, want %s", name, got, want)
		}
	}
}

func TestGrowStatefulSetClaimsNeverShrinks(t *testing.T) {
	t.Parallel()

	cl := claimClient(t, nil, claimStatefulSet("store", 1, "data"), boundClaim("data-store-0", "50Gi", "50Gi"))
	target := StatefulSetClaimTarget{StatefulSet: "store", Storage: resource.MustParse("20Gi")}
	if err := GrowStatefulSetClaims(context.Background(), cl, "wandb", target); err != nil {
		t.Fatalf("grow: %v", err)
	}
	if got := storageRequest(t, cl, "data-store-0"); got != "50Gi" {
		t.Fatalf("claim requests %s, want it left at 50Gi", got)
	}

	expansion, err := StatefulSetClaimExpansion(context.Background(), cl, "wandb", target)
	if err != nil {
		t.Fatalf("expansion: %v", err)
	}
	if len(expansion.Pending)+len(expansion.Unsupported) != 0 {
		t.Fatalf("a claim above its target must not be reported, got %+v", expansion)
	}
}

func TestStatefulSetClaimExpansion(t *testing.T) {
	t.Parallel()

	cl := claimClient(t, []string{"data-store-2"},
		claimStatefulSet("store", 4, "data"),
		boundClaim("data-store-0", "20Gi", "20Gi"),
		boundClaim("data-store-1", "20Gi", "10Gi"),
		boundClaim("data-store-2", "10Gi", "10Gi"),
		boundClaim("data-store-3", "10Gi", "10Gi"),
	)
	target := StatefulSetClaimTarget{StatefulSet: "store", Storage: resource.MustParse("20Gi")}

	expansion, err := StatefulSetClaimExpansion(context.Background(), cl, "wandb", target)
	if err != nil {
		t.Fatalf("expansion: %v", err)
	}

	wantPending := []string{
		"data-store-1 has 10Gi of 20Gi provisioned",
		"data-store-3 requests 10Gi of 20Gi",
	}
	if strings.Join(expansion.Pending, "|") != strings.Join(wantPending, "|") {
		t.Errorf("pending = %q, want %q", expansion.Pending, wantPending)
	}
	if len(expansion.Unsupported) != 1 ||
		!strings.HasPrefix(expansion.Unsupported[0], "data-store-2 cannot grow from 10Gi to 20Gi: ") ||
		!strings.Contains(expansion.Unsupported[0], "storageclass") {
		t.Errorf("unsupported = %q", expansion.Unsupported)
	}
	if got := storageRequest(t, cl, "data-store-3"); got != "10Gi" {
		t.Errorf("checking must not resize a claim, data-store-3 now requests %s", got)
	}

	if blocker := expansion.Blocker(); !strings.Contains(blocker, "data-store-1") || strings.Contains(blocker, "data-store-2") {
		t.Errorf("only pending claims hold readiness back, got blocker %q", blocker)
	}
	condition := expansion.Condition("VolumeCapacity")
	if condition.Status != metav1.ConditionFalse || condition.Reason != VolumeExpansionUnsupportedReason {
		t.Errorf("unsupported claims should lead the condition, got %+v", condition)
	}
	events := UnsupportedVolumeExpansionEvents([]metav1.Condition{condition}, "VolumeCapacity", "StoreVolumeExpansionUnsupported")
	if len(events) != 1 || events[0].Type != corev1.EventTypeWarning || !strings.Contains(events[0].Message, "data-store-2") {
		t.Errorf("events = %+v", events)
	}
}

func TestClaimExpansionCondition(t *testing.T) {
	t.Parallel()

	settled := ClaimExpansion{}.Condition("VolumeCapacity")
	if settled.Status != metav1.ConditionTrue || settled.Reason != ResourceExistsReason {
		t.Errorf("settled = %+v", settled)
	}
	if blocker := (ClaimExpansion{}).Blocker(); blocker != "" {
		t.Errorf("settled blocker = %q", blocker)
	}

	pending := ClaimExpansion{Pending: []string{"a", "b"}}.Condition("VolumeCapacity")
	if pending.Status != metav1.ConditionFalse || pending.Reason != VolumeExpansionPendingReason || pending.Message != "a; b" {
		t.Errorf("pending = %+v", pending)
	}
	if events := UnsupportedVolumeExpansionEvents([]metav1.Condition{settled, pending}, "VolumeCapacity", "X"); events != nil {
		t.Errorf("only unsupported claims raise an event, got %+v", events)
	}
}
