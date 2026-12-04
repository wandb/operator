package preflight

import (
	"context"
	"strings"
	"testing"
)

type variantTestSpec struct {
	Mode string
}

func TestTypedVariantCheck(t *testing.T) {
	variant := CheckVariant{Group: VariantGroupNetworking, Name: VariantNetworkingManagedIngress}
	runs := 0
	check := typedVariantCheck(
		"managedIngressCheck",
		"spec.networking",
		TypeCluster,
		[]ResourceReq{ReqReadOnly},
		variant,
		func(spec *variantTestSpec) bool { return spec.Mode == "managedIngress" },
		func(context.Context, *variantTestSpec, Env) Result {
			runs++
			return Result{Check: "managedIngressCheck", Outcome: OutcomePass}
		},
	)

	if check.Variant == nil || *check.Variant != variant {
		t.Fatalf("Variant = %#v, want %#v", check.Variant, variant)
	}

	selected := check.Run(context.Background(), &variantTestSpec{Mode: "managedIngress"}, Env{})
	if selected.Outcome != OutcomePass {
		t.Fatalf("selected Outcome = %q (%s), want %q", selected.Outcome, selected.Message, OutcomePass)
	}
	if runs != 1 {
		t.Fatalf("selected run count = %d, want 1", runs)
	}

	notSelected := check.Run(context.Background(), &variantTestSpec{Mode: "existingGateway"}, Env{})
	if notSelected.Outcome != OutcomeSkipped {
		t.Fatalf("unselected Outcome = %q (%s), want %q", notSelected.Outcome, notSelected.Message, OutcomeSkipped)
	}
	if !strings.Contains(notSelected.Message, string(variant.Group)) ||
		!strings.Contains(notSelected.Message, string(variant.Name)) {
		t.Errorf("unselected Message = %q, want group and variant", notSelected.Message)
	}
	if runs != 1 {
		t.Fatalf("unselected check called run; run count = %d, want 1", runs)
	}
}

func TestTypedVariantCheckRejectsWrongSpecType(t *testing.T) {
	check := typedVariantCheck(
		"managedIngressCheck",
		"spec.networking",
		TypeCluster,
		[]ResourceReq{ReqReadOnly},
		CheckVariant{Group: VariantGroupNetworking, Name: VariantNetworkingManagedIngress},
		func(*variantTestSpec) bool { return true },
		func(context.Context, *variantTestSpec, Env) Result {
			return Result{Check: "managedIngressCheck", Outcome: OutcomePass}
		},
	)

	result := check.Run(context.Background(), &struct{}{}, Env{})
	if result.Outcome != OutcomeUnknown {
		t.Fatalf("Outcome = %q, want %q", result.Outcome, OutcomeUnknown)
	}
}

func TestTypedVariantCheckWithoutSelector(t *testing.T) {
	check := typedVariantCheck(
		"managedIngressCheck",
		"spec.networking",
		TypeCluster,
		[]ResourceReq{ReqReadOnly},
		CheckVariant{Group: VariantGroupNetworking, Name: VariantNetworkingManagedIngress},
		nil,
		func(context.Context, *variantTestSpec, Env) Result {
			return Result{Check: "managedIngressCheck", Outcome: OutcomePass}
		},
	)

	result := check.Run(context.Background(), &variantTestSpec{}, Env{})
	if result.Outcome != OutcomeUnknown || !strings.Contains(result.Message, "selector") {
		t.Fatalf("result = %#v, want UNKNOWN selector error", result)
	}
}
