package preflight

import (
	"context"
	"fmt"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
)

const (
	HelmApplyModeAuto       = "auto"
	HelmApplyModeClientSide = "csa"
	HelmApplyModeServerSide = "ssa"
)

// RunHelmApplyModeCheck verifies that the caller's Helm upgrade settings are
// compatible with the apply method stored in the installed operator release.
func RunHelmApplyModeCheck(_ context.Context, _ *apiv2.WeightsAndBiasesSpec, env Env) Result {
	config := env.HelmApplyMode
	if config == nil {
		return NewResult(HelmApplyModeCheck, OutcomeSkipped,
			"Helm installer context is not available to the operator reconciler")
	}
	release := helmReleaseIdentity(config)
	if config.ReleaseLookupFailure != "" {
		return NewResult(HelmApplyModeCheck, OutcomeUnknown,
			fmt.Sprintf("read installed Helm release %s: %s", release, config.ReleaseLookupFailure))
	}
	if !config.ReleaseFound {
		return NewResult(HelmApplyModeCheck, OutcomePass,
			fmt.Sprintf("notice: Helm release %s is not installed; this is valid for a fresh install, but upgrade users should verify --operator-namespace", release))
	}

	installed, err := normalizeInstalledHelmApplyMethod(config.ReleaseApplyMethod)
	if err != nil {
		return NewResult(HelmApplyModeCheck, OutcomeUnknown,
			fmt.Sprintf("Helm release %s: %v", release, err))
	}
	effective, err := effectiveHelmUpgradeApplyMethod(config.UpgradeApplyMode, installed)
	if err != nil {
		return NewResult(HelmApplyModeCheck, OutcomeUnknown, err.Error())
	}

	if config.ForceConflicts && effective != HelmApplyModeServerSide {
		return NewResult(HelmApplyModeCheck, OutcomeFail,
			fmt.Sprintf("Helm release %s uses %s; upgrade mode %q resolves to client-side apply, but force-conflicts requires server-side apply; WSM must explicitly enable server-side apply to migrate the release",
				release, describeHelmApplyMethod(installed), config.UpgradeApplyMode))
	}
	if installed == HelmApplyModeServerSide && effective == HelmApplyModeClientSide {
		return NewResult(HelmApplyModeCheck, OutcomeFail,
			fmt.Sprintf("Helm release %s was installed with server-side apply, but the planned upgrade selects client-side apply", release))
	}
	if installed == HelmApplyModeClientSide && effective == HelmApplyModeServerSide {
		return NewResult(HelmApplyModeCheck, OutcomePass,
			fmt.Sprintf("notice: Helm release %s will migrate from client-side to server-side apply during the upgrade", release))
	}

	return NewResult(HelmApplyModeCheck, OutcomePass,
		fmt.Sprintf("Helm release %s and the planned upgrade both use %s", release, describeHelmApplyMethod(effective)))
}

func normalizeInstalledHelmApplyMethod(method string) (string, error) {
	switch strings.TrimSpace(strings.ToLower(method)) {
	case "", HelmApplyModeClientSide:
		// Helm 3 did not persist apply_method. Helm 4 explicitly documents an
		// empty value as client-side apply for upgrade compatibility.
		return HelmApplyModeClientSide, nil
	case HelmApplyModeServerSide:
		return HelmApplyModeServerSide, nil
	default:
		return "", fmt.Errorf("has unknown stored apply method %q", method)
	}
}

func effectiveHelmUpgradeApplyMethod(option, installed string) (string, error) {
	switch strings.TrimSpace(strings.ToLower(option)) {
	case HelmApplyModeAuto:
		return installed, nil
	case "true", HelmApplyModeServerSide:
		return HelmApplyModeServerSide, nil
	case "false", HelmApplyModeClientSide:
		return HelmApplyModeClientSide, nil
	default:
		return "", fmt.Errorf("planned Helm upgrade has unknown server-side apply mode %q", option)
	}
}

func helmReleaseIdentity(config *HelmApplyModeContext) string {
	name := strings.TrimSpace(config.ReleaseName)
	if name == "" {
		name = "wandb-operator"
	}
	namespace := strings.TrimSpace(config.ReleaseNamespace)
	if namespace == "" {
		return name
	}
	return namespace + "/" + name
}

func describeHelmApplyMethod(method string) string {
	if method == HelmApplyModeServerSide {
		return "server-side apply"
	}
	return "client-side apply"
}
