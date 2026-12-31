package preflight

import (
	"context"
	"fmt"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
	"k8s.io/apimachinery/pkg/util/validation"
)

// RunNamespaceValidationCheck validates the effective target namespace supplied by the caller.
func RunNamespaceValidationCheck(
	_ context.Context,
	_ *apiv2.WeightsAndBiasesSpec,
	env Env,
) Result {
	namespace := strings.TrimSpace(env.Namespace)
	if namespace == "" {
		return NewResult(NamespaceValidationCheck, OutcomeFail,
			"the target W&B namespace is required; set metadata.namespace in the CR or pass --wandb-namespace to wsm preflight")
	}
	if namespace != env.Namespace {
		return NewResult(NamespaceValidationCheck, OutcomeFail,
			"the target W&B namespace must not contain leading or trailing whitespace")
	}
	if problems := validation.IsDNS1123Label(namespace); len(problems) > 0 {
		return NewResult(NamespaceValidationCheck, OutcomeFail,
			fmt.Sprintf("the target W&B namespace %q is invalid: %s", namespace, strings.Join(problems, "; ")))
	}
	return NewResult(NamespaceValidationCheck, OutcomePass,
		fmt.Sprintf("target W&B namespace is %s", namespace))
}

// RunCRNameValidationCheck validates the CR name used to derive and discover related resources.
func RunCRNameValidationCheck(
	_ context.Context,
	_ *apiv2.WeightsAndBiasesSpec,
	env Env,
) Result {
	name := strings.TrimSpace(env.CRName)
	if name == "" {
		return NewResult(CRNameValidationCheck, OutcomeFail, "metadata.name is required for the W&B CR")
	}
	if name != env.CRName {
		return NewResult(CRNameValidationCheck, OutcomeFail,
			"metadata.name must not contain leading or trailing whitespace")
	}
	if problems := validation.IsDNS1123Subdomain(name); len(problems) > 0 {
		return NewResult(CRNameValidationCheck, OutcomeFail,
			fmt.Sprintf("metadata.name %q is invalid: %s", name, strings.Join(problems, "; ")))
	}
	return NewResult(CRNameValidationCheck, OutcomePass, fmt.Sprintf("W&B CR name is %s", name))
}
