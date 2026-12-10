package preflight

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	apiv2 "github.com/wandb/operator/api/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
)

func TestNetworkingClassValidationCheckTags(t *testing.T) {
	for _, name := range []string{IngressClassValidationCheck, GatewayClassValidationCheck} {
		t.Run(name, func(t *testing.T) {
			check := Checks[name]
			if check.Type != TypeCluster {
				t.Errorf("Type = %q, want %q", check.Type, TypeCluster)
			}
			if check.CRField != "spec.networking" {
				t.Errorf("CRField = %q, want spec.networking", check.CRField)
			}
			if !reflect.DeepEqual(check.ResourceReqs, []ResourceReq{ReqReadOnly}) {
				t.Errorf("ResourceReqs = %v, want [%s]", check.ResourceReqs, ReqReadOnly)
			}
			if len(check.DependsOn) != 0 {
				t.Errorf("DependsOn = %v, want no dependencies", check.DependsOn)
			}
		})
	}
}

func TestRunIngressClassValidationCheckNamedClass(t *testing.T) {
	valid := ingressClass("nginx", "k8s.io/ingress-nginx")
	terminating := ingressClass("terminating", "k8s.io/ingress-nginx")
	deletedAt := metav1.NewTime(time.Now())
	terminating.DeletionTimestamp = &deletedAt
	terminating.Finalizers = []string{"test"}
	withoutController := ingressClass("empty", "")

	tests := []struct {
		name        string
		className   string
		objects     []client.Object
		wantOutcome Outcome
		wantMessage string
	}{
		{name: "exists", className: "nginx", objects: []client.Object{valid},
			wantOutcome: OutcomePass, wantMessage: "k8s.io/ingress-nginx"},
		{name: "missing", className: "missing", wantOutcome: OutcomeFail, wantMessage: "missing IngressClass"},
		{name: "terminating", className: "terminating", objects: []client.Object{terminating},
			wantOutcome: OutcomeFail, wantMessage: "terminating"},
		{name: "controller missing", className: "empty", objects: []client.Object{withoutController},
			wantOutcome: OutcomeFail, wantMessage: "no spec.controller"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := newNetworkingReadinessReader(t, tt.objects...)
			spec := ingressReadinessSpec(tt.className, true)
			result := RunIngressClassValidationCheck(context.Background(), &spec.Networking, Env{Reader: reader})
			if result.Outcome != tt.wantOutcome || !strings.Contains(result.Message, tt.wantMessage) {
				t.Fatalf("result = %+v, want %s containing %q", result, tt.wantOutcome, tt.wantMessage)
			}
		})
	}
}

func TestRunIngressClassValidationCheckDefaultClass(t *testing.T) {
	defaultClass := ingressClass("default", "k8s.io/ingress-nginx")
	defaultClass.Annotations = map[string]string{defaultIngressClassAnnotation: "true"}
	legacyDefault := ingressClass("legacy", "example.com/legacy")
	legacyDefault.Annotations = map[string]string{legacyDefaultIngressClassAnnotation: "TRUE"}
	ordinary := ingressClass("ordinary", "example.com/ordinary")

	tests := []struct {
		name        string
		classes     []client.Object
		wantOutcome Outcome
		wantMessage string
	}{
		{name: "one default", classes: []client.Object{defaultClass, ordinary},
			wantOutcome: OutcomePass, wantMessage: "default"},
		{name: "legacy default annotation", classes: []client.Object{legacyDefault},
			wantOutcome: OutcomePass, wantMessage: "legacy"},
		{name: "no default", classes: []client.Object{ordinary},
			wantOutcome: OutcomeFail, wantMessage: "no default IngressClass"},
		{name: "multiple defaults", classes: []client.Object{defaultClass, legacyDefault},
			wantOutcome: OutcomeFail, wantMessage: "multiple default IngressClasses"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := newNetworkingReadinessReader(t, tt.classes...)
			spec := ingressReadinessSpec("", true)
			result := RunIngressClassValidationCheck(context.Background(), &spec.Networking, Env{Reader: reader})
			if result.Outcome != tt.wantOutcome || !strings.Contains(result.Message, tt.wantMessage) {
				t.Fatalf("result = %+v, want %s containing %q", result, tt.wantOutcome, tt.wantMessage)
			}
		})
	}
}

func TestRunIngressClassValidationCheckApplicability(t *testing.T) {
	result := RunIngressClassValidationCheck(context.Background(), &apiv2.NetworkingSpec{}, Env{})
	if result.Outcome != OutcomeSkipped {
		t.Fatalf("result = %+v, want skipped when Ingress networking is not selected", result)
	}
	spec := ingressReadinessSpec("nginx", true)
	result = RunIngressClassValidationCheck(context.Background(), &spec.Networking, Env{})
	if result.Outcome != OutcomeSkipped || !strings.Contains(result.Message, "cluster reads") {
		t.Fatalf("result = %+v, want skipped without cluster reader", result)
	}
}

func TestRunGatewayClassValidationCheck(t *testing.T) {
	accepted := &metav1.Condition{
		Type: string(gatewayv1.GatewayClassConditionStatusAccepted), Status: metav1.ConditionTrue,
	}
	rejected := &metav1.Condition{
		Type: string(gatewayv1.GatewayClassConditionStatusAccepted), Status: metav1.ConditionFalse,
		Reason: "InvalidParameters", Message: "parameters are invalid",
	}
	tests := []struct {
		name        string
		class       *metav1.Condition
		addClass    bool
		wantOutcome Outcome
		wantMessage string
	}{
		{name: "accepted", class: accepted, addClass: true, wantOutcome: OutcomePass, wantMessage: "Accepted"},
		{name: "rejected", class: rejected, addClass: true, wantOutcome: OutcomeFail, wantMessage: "InvalidParameters"},
		{name: "condition missing", addClass: true, wantOutcome: OutcomeFail, wantMessage: "has not reported"},
		{name: "class missing", wantOutcome: OutcomeFail, wantMessage: "does not exist"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := newNetworkingReadinessReader(t)
			if tt.addClass {
				reader.gatewayClasses["shared"] = gatewayClassObject(t, "shared", "example.net/gateway", tt.class)
			}
			spec := managedGatewayReadinessSpec("shared")
			result := RunGatewayClassValidationCheck(context.Background(), &spec.Networking, Env{Reader: reader})
			if result.Outcome != tt.wantOutcome || !strings.Contains(result.Message, tt.wantMessage) {
				t.Fatalf("result = %+v, want %s containing %q", result, tt.wantOutcome, tt.wantMessage)
			}
		})
	}
}

func TestRunGatewayClassValidationCheckRejectsTerminatingClass(t *testing.T) {
	accepted := &metav1.Condition{
		Type: string(gatewayv1.GatewayClassConditionStatusAccepted), Status: metav1.ConditionTrue,
	}
	reader := newNetworkingReadinessReader(t)
	class := gatewayClassObject(t, "shared", "example.net/gateway", accepted)
	deletedAt := metav1.NewTime(time.Now())
	class.SetDeletionTimestamp(&deletedAt)
	class.SetFinalizers([]string{"test"})
	reader.gatewayClasses["shared"] = class
	spec := managedGatewayReadinessSpec("shared")
	result := RunGatewayClassValidationCheck(context.Background(), &spec.Networking, Env{Reader: reader})
	if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "terminating") {
		t.Fatalf("result = %+v, want terminating failure", result)
	}
}

func TestRunGatewayClassValidationCheckResolvesExistingGateway(t *testing.T) {
	accepted := &metav1.Condition{
		Type: string(gatewayv1.GatewayClassConditionStatusAccepted), Status: metav1.ConditionTrue,
	}
	reader := newNetworkingReadinessReader(t)
	reader.gateways[types.NamespacedName{Namespace: "gateway-system", Name: "shared"}] =
		gatewayObject("shared", "gateway-system", "shared-class")
	reader.gatewayClasses["shared-class"] = gatewayClassObject(t, "shared-class", "example.net/gateway", accepted)
	spec := existingGatewayReadinessSpec("shared", "gateway-system")
	result := RunGatewayClassValidationCheck(context.Background(), &spec.Networking, Env{Reader: reader})
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "shared-class") {
		t.Fatalf("result = %+v, want existing Gateway class pass", result)
	}
}

func TestRunGatewayClassValidationCheckRequiresNginxPolicyAPI(t *testing.T) {
	accepted := &metav1.Condition{
		Type: string(gatewayv1.GatewayClassConditionStatusAccepted), Status: metav1.ConditionTrue,
	}
	tests := []struct {
		name        string
		env         Env
		wantOutcome Outcome
		wantMessage string
	}{
		{name: "discovery unavailable", wantOutcome: OutcomeUnknown, wantMessage: "no cluster API discovery"},
		{name: "API missing", env: Env{Mapper: mapperWith()}, wantOutcome: OutcomeFail,
			wantMessage: "ClientSettingsPolicy"},
		{name: "API served", env: Env{Mapper: mapperWith(nginxClientSettingsPolicyGVK)},
			wantOutcome: OutcomePass, wantMessage: "Accepted"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := newNetworkingReadinessReader(t)
			reader.gatewayClasses["nginx"] = gatewayClassObject(t, "nginx", "gateway.nginx.org/nginx-gateway-controller", accepted)
			tt.env.Reader = reader
			spec := managedGatewayReadinessSpec("nginx")
			result := RunGatewayClassValidationCheck(context.Background(), &spec.Networking, tt.env)
			if result.Outcome != tt.wantOutcome || !strings.Contains(result.Message, tt.wantMessage) {
				t.Fatalf("result = %+v, want %s containing %q", result, tt.wantOutcome, tt.wantMessage)
			}
		})
	}
}

func TestRunGatewayClassValidationCheckApplicability(t *testing.T) {
	result := RunGatewayClassValidationCheck(context.Background(), &apiv2.NetworkingSpec{}, Env{})
	if result.Outcome != OutcomeSkipped {
		t.Fatalf("result = %+v, want skipped when Gateway networking is not selected", result)
	}
	spec := managedGatewayReadinessSpec("shared")
	result = RunGatewayClassValidationCheck(context.Background(), &spec.Networking, Env{})
	if result.Outcome != OutcomeSkipped || !strings.Contains(result.Message, "cluster reads") {
		t.Fatalf("result = %+v, want skipped without cluster reader", result)
	}
}
