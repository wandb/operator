package preflight

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestIngressResourceCheckTags(t *testing.T) {
	tests := []struct {
		name    string
		variant VariantName
	}{
		{name: ManagedIngressResourceCheck, variant: VariantNetworkingManagedIngress},
		{name: ExistingIngressResourceCheck, variant: VariantNetworkingExistingIngress},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			check := Checks[tt.name]
			if check.Type != TypeCluster {
				t.Errorf("Type = %q, want %q", check.Type, TypeCluster)
			}
			if check.CRField != "spec" {
				t.Errorf("CRField = %q, want spec", check.CRField)
			}
			if !reflect.DeepEqual(check.ResourceReqs, []ResourceReq{ReqReadOnly}) {
				t.Errorf("ResourceReqs = %v, want [%s]", check.ResourceReqs, ReqReadOnly)
			}
			wantVariant := CheckVariant{Group: VariantGroupNetworking, Name: tt.variant}
			if check.Variant == nil || *check.Variant != wantVariant {
				t.Errorf("Variant = %#v, want %#v", check.Variant, wantVariant)
			}
		})
	}
}

func TestRunManagedIngressResourceCheck(t *testing.T) {
	owned := ingressResource("wandb", "wandb", "nginx", "wandb.example.com")
	owned.OwnerReferences = []metav1.OwnerReference{{
		APIVersion: apiv2.GroupVersion.String(), Kind: "WeightsAndBiases", Name: "wandb", UID: "wandb-uid",
	}}
	wrongUID := owned.DeepCopy()
	wrongUID.OwnerReferences[0].UID = "other-uid"
	unowned := ingressResource("wandb", "wandb", "nginx", "wandb.example.com")
	legacy := ingressResource("wandb", "wandb", "nginx", "wandb.example.com")
	legacy.Annotations[helmReleaseNameAnnotation] = "wandb"
	legacy.Annotations[helmReleaseNamespaceAnnotation] = "wandb"

	tests := []struct {
		name     string
		objects  []client.Object
		env      Env
		want     Outcome
		contains string
	}{
		{name: "name is available", env: ingressEnv(false), want: OutcomePass, contains: "is available"},
		{name: "owned resource", objects: []client.Object{owned}, env: ingressEnv(false), want: OutcomePass, contains: "already owned"},
		{name: "same owner name with wrong UID conflicts", objects: []client.Object{wrongUID}, env: ingressEnv(false), want: OutcomeFail, contains: "not owned"},
		{name: "unowned collision", objects: []client.Object{unowned}, env: ingressEnv(false), want: OutcomeFail, contains: "not owned"},
		{name: "legacy converted resource is adoptable", objects: []client.Object{legacy}, env: ingressEnv(true), want: OutcomePass, contains: "adoptable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.env.Reader = ingressTestReader(t, tt.objects...)
			result := Checks[ManagedIngressResourceCheck].Run(context.Background(), managedIngressSpec(""), tt.env)
			if result.Outcome != tt.want || !strings.Contains(result.Message, tt.contains) {
				t.Fatalf("result = %s %q, want %s containing %q", result.Outcome, result.Message, tt.want, tt.contains)
			}
		})
	}
}

func TestRunManagedIngressResourceCheckUsesConfiguredName(t *testing.T) {
	spec := managedIngressSpec("custom-ingress")
	result := Checks[ManagedIngressResourceCheck].Run(context.Background(), spec,
		Env{Reader: ingressTestReader(t), CRName: "wandb", Namespace: "wandb"})
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "wandb/custom-ingress") {
		t.Fatalf("result = %s %q, want configured name pass", result.Outcome, result.Message)
	}
}

func TestRunExistingIngressResourceCheckNamedIngress(t *testing.T) {
	valid := ingressResource("wandb", "external", "nginx", "wandb.example.com", "alternate.example.com")
	invalid := ingressResource("wandb", "invalid", "alb", "other.example.com")
	tests := []struct {
		name       string
		resource   *networkingv1.Ingress
		configured string
		want       Outcome
		contains   []string
	}{
		{name: "valid", resource: valid, configured: "external", want: OutcomePass, contains: []string{"wandb/external", "routes all configured hostnames"}},
		{name: "missing", configured: "missing", want: OutcomeFail, contains: []string{"missing Ingress wandb/missing"}},
		{name: "wrong class and hostname", resource: invalid, configured: "invalid", want: OutcomeFail, contains: []string{"class is \"alb\", want \"nginx\"", "does not route hostname \"wandb.example.com\""}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var objects []client.Object
			if tt.resource != nil {
				objects = append(objects, tt.resource)
			}
			spec := existingIngressSpec(tt.configured)
			spec.Wandb.AdditionalHostnames = []string{"alternate.example.com"}
			result := Checks[ExistingIngressResourceCheck].Run(context.Background(), spec,
				Env{Reader: ingressTestReader(t, objects...), CRName: "wandb", Namespace: "wandb"})
			if result.Outcome != tt.want {
				t.Fatalf("result = %s %q, want %s", result.Outcome, result.Message, tt.want)
			}
			for _, want := range tt.contains {
				if !strings.Contains(result.Message, want) {
					t.Errorf("message %q does not contain %q", result.Message, want)
				}
			}
		})
	}
}

func TestRunExistingIngressResourceCheckDiscoversMultipleIngresses(t *testing.T) {
	primary := ingressResource("wandb", "primary", "nginx", "wandb.example.com")
	alternate := ingressResource("wandb", "alternate", "nginx", "alternate.example.com")
	unrelated := ingressResource("wandb", "unrelated", "alb", "wandb.example.com")
	spec := existingIngressSpec("")
	spec.Wandb.AdditionalHostnames = []string{"alternate.example.com"}

	result := Checks[ExistingIngressResourceCheck].Run(context.Background(), spec, Env{
		Reader: ingressTestReader(t, primary, alternate, unrelated), CRName: "wandb", Namespace: "wandb",
	})
	if result.Outcome != OutcomePass {
		t.Fatalf("result = %s %q, want pass", result.Outcome, result.Message)
	}
	for _, want := range []string{"alternate, primary", "class \"nginx\""} {
		if !strings.Contains(result.Message, want) {
			t.Errorf("message %q does not contain %q", result.Message, want)
		}
	}
}

func TestRunExistingIngressResourceCheckFailsWithoutMatchingRoute(t *testing.T) {
	resource := ingressResource("wandb", "unrelated", "nginx", "other.example.com")
	result := Checks[ExistingIngressResourceCheck].Run(context.Background(), existingIngressSpec(""), Env{
		Reader: ingressTestReader(t, resource), CRName: "wandb", Namespace: "wandb",
	})
	if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "wandb.example.com") {
		t.Fatalf("result = %s %q, want missing route failure", result.Outcome, result.Message)
	}
}

func TestIngressResourceChecksSelectOneVariant(t *testing.T) {
	reader := ingressTestReader(t)
	managed := managedIngressSpec("")
	existing := existingIngressSpec("")

	if result := Checks[ExistingIngressResourceCheck].Run(context.Background(), managed,
		Env{Reader: reader, CRName: "wandb", Namespace: "wandb"}); result.Outcome != OutcomeSkipped {
		t.Fatalf("existing check for managed config = %s %q, want skipped", result.Outcome, result.Message)
	}
	if result := Checks[ManagedIngressResourceCheck].Run(context.Background(), existing,
		Env{Reader: reader, CRName: "wandb", Namespace: "wandb"}); result.Outcome != OutcomeSkipped {
		t.Fatalf("managed check for existing config = %s %q, want skipped", result.Outcome, result.Message)
	}
}

func TestIngressResourceCheckReadErrorsAreUnknown(t *testing.T) {
	errorReader := ingressErrorReader{err: errors.New("forbidden")}
	managed := Checks[ManagedIngressResourceCheck].Run(context.Background(), managedIngressSpec(""),
		Env{Reader: errorReader, CRName: "wandb", Namespace: "wandb"})
	if managed.Outcome != OutcomeUnknown || !strings.Contains(managed.Message, "forbidden") {
		t.Fatalf("managed result = %s %q, want unknown", managed.Outcome, managed.Message)
	}
	existing := Checks[ExistingIngressResourceCheck].Run(context.Background(), existingIngressSpec(""),
		Env{Reader: errorReader, CRName: "wandb", Namespace: "wandb"})
	if existing.Outcome != OutcomeUnknown || !strings.Contains(existing.Message, "forbidden") {
		t.Fatalf("existing result = %s %q, want unknown", existing.Outcome, existing.Message)
	}
}

func managedIngressSpec(name string) *apiv2.WeightsAndBiasesSpec {
	return ingressResourceSpec(name, nil)
}

func existingIngressSpec(name string) *apiv2.WeightsAndBiasesSpec {
	return ingressResourceSpec(name, ptr.To(false))
}

func ingressResourceSpec(name string, managed *bool) *apiv2.WeightsAndBiasesSpec {
	className := "nginx"
	return &apiv2.WeightsAndBiasesSpec{
		Wandb: apiv2.WandbAppSpec{Hostname: "https://wandb.example.com"},
		Networking: apiv2.NetworkingSpec{
			Mode: apiv2.NetworkingModeIngress,
			Ingress: &apiv2.IngressConfig{
				Managed: managed, IngressClassName: &className, Name: name,
			},
		},
	}
}

func ingressResource(namespace, name, className string, hostnames ...string) *networkingv1.Ingress {
	pathType := networkingv1.PathTypePrefix
	rules := make([]networkingv1.IngressRule, 0, len(hostnames))
	for _, hostname := range hostnames {
		rules = append(rules, networkingv1.IngressRule{
			Host: hostname,
			IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{
				Paths: []networkingv1.HTTPIngressPath{{
					Path: "/", PathType: &pathType,
					Backend: networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{
						Name: "wandb", Port: networkingv1.ServiceBackendPort{Number: 8080},
					}},
				}},
			}},
		})
	}
	return &networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, Annotations: map[string]string{}},
		Spec:       networkingv1.IngressSpec{IngressClassName: &className, Rules: rules},
	}
}

func ingressEnv(convertedFromV1 bool) Env {
	return Env{
		CRName: "wandb", CRUID: types.UID("wandb-uid"), ConvertedFromV1: convertedFromV1, Namespace: "wandb",
	}
}

func ingressTestReader(t *testing.T, objects ...client.Object) client.Reader {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := networkingv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
}

type ingressErrorReader struct {
	client.Reader
	err error
}

func (r ingressErrorReader) Get(context.Context, client.ObjectKey, client.Object, ...client.GetOption) error {
	return r.err
}

func (r ingressErrorReader) List(context.Context, client.ObjectList, ...client.ListOption) error {
	return r.err
}
