package preflight

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/pkg/wandb/manifest"
	"oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry/remote"
	orasauth "oras.land/oras-go/v2/registry/remote/auth"
	"oras.land/oras-go/v2/registry/remote/errcode"
	"oras.land/oras-go/v2/registry/remote/retry"
)

const (
	defaultOperatorChartRepository = "oci://us-docker.pkg.dev/wandb-production/public/wandb/charts/operator"
	operatorChartRepositorySuffix  = "wandb/charts/operator"
	minimumSupportedServerVersion  = "0.80.0"
	releaseCompatibilityTimeout    = 60 * time.Second
	supportedOperatorMajor         = uint64(2)
)

var resolveOperatorChartVersion = operatorChartVersionExists

// RunReleaseCompatibilityCheck validates the parts of the release combination that are knowable before install.
// The server manifest remains authoritative for the server/operator constraint; this check only validates local
// version inputs and verifies that the selected operator chart tag exists.
func RunReleaseCompatibilityCheck(ctx context.Context, spec *apiv2.WeightsAndBiasesSpec, env Env) Result {
	server, normalizedServer, err := strictReleaseVersion("server", spec.Wandb.Version)
	if err != nil {
		return NewResult(ReleaseCompatibilityCheck, OutcomeFail, err.Error())
	}
	minimum := semver.MustParse(minimumSupportedServerVersion)
	if server.LessThan(minimum) {
		return NewResult(ReleaseCompatibilityCheck, OutcomeFail,
			fmt.Sprintf("server version %s is below the supported minimum %s", normalizedServer, minimumSupportedServerVersion))
	}

	chartInput := strings.TrimSpace(env.OperatorChartVersion)
	if chartInput == "" {
		chartInput = strings.TrimSpace(env.OperatorVersion)
	}
	if chartInput == "" {
		return NewResult(ReleaseCompatibilityCheck, OutcomeSkipped,
			fmt.Sprintf("server version %s is valid, but no operator chart or operator version was supplied", normalizedServer))
	}

	chart, normalizedChart, err := strictReleaseVersion("operator chart", chartInput)
	if err != nil {
		return NewResult(ReleaseCompatibilityCheck, OutcomeFail, err.Error())
	}
	if chart.Major() != supportedOperatorMajor {
		return NewResult(ReleaseCompatibilityCheck, OutcomeFail,
			fmt.Sprintf("operator chart %s is unsupported; this CR requires an operator 2.x chart", normalizedChart))
	}

	operatorInput := strings.TrimSpace(env.OperatorVersion)
	normalizedOperator := normalizedChart
	if operatorInput != "" {
		operator, normalized, parseErr := strictReleaseVersion("operator", operatorInput)
		if parseErr != nil {
			return NewResult(ReleaseCompatibilityCheck, OutcomeFail, parseErr.Error())
		}
		normalizedOperator = normalized
		if !operator.Equal(chart) {
			return NewResult(ReleaseCompatibilityCheck, OutcomeFail,
				fmt.Sprintf("operator version %s does not match operator chart %s", normalizedOperator, normalizedChart))
		}
	}

	var warnings []string
	normalizedWSM := ""
	if wsmInput := strings.TrimSpace(env.WSMVersion); wsmInput == "" {
		warnings = append(warnings, "wsm version was not supplied, so wsm/chart compatibility was not evaluated")
	} else if strings.EqualFold(wsmInput, "dev") {
		warnings = append(warnings, "wsm is a development build, so wsm/chart compatibility was not evaluated")
	} else {
		wsm, normalized, parseErr := strictReleaseVersion("wsm", wsmInput)
		if parseErr != nil {
			return NewResult(ReleaseCompatibilityCheck, OutcomeFail, parseErr.Error())
		}
		normalizedWSM = normalized
		if wsm.Major() != chart.Major() {
			return NewResult(ReleaseCompatibilityCheck, OutcomeFail,
				fmt.Sprintf("wsm %s is incompatible with operator chart %s; their major versions must match", normalizedWSM, normalizedChart))
		}
	}

	repository := effectiveOperatorChartRepository(spec, env)
	shown := redactRepository(repository)
	checkCtx, cancel := context.WithTimeout(ctx, releaseCompatibilityTimeout)
	defer cancel()
	if err := resolveOperatorChartVersion(checkCtx, repository, normalizedChart, operatorChartRegistryAuth(env)); err != nil {
		return operatorChartFailure(repository, shown, normalizedChart, err)
	}

	versions := fmt.Sprintf("server %s, operator chart %s, and operator %s are compatible", normalizedServer, normalizedChart, normalizedOperator)
	if normalizedWSM != "" {
		versions = fmt.Sprintf("wsm %s, %s", normalizedWSM, versions)
	}
	message := fmt.Sprintf("%s; chart exists in %s; Watchtower is bundled with the operator image", versions, shown)
	if len(warnings) > 0 {
		message += "; warning: " + strings.Join(warnings, "; ")
	}
	return NewResult(ReleaseCompatibilityCheck, OutcomePass, message)
}

func operatorChartRegistryAuth(env Env) *manifest.RegistryAuth {
	if env.RegistryAuth == nil {
		if !env.OperatorChartPlainHTTP {
			return nil
		}
		return &manifest.RegistryAuth{PlainHTTP: true}
	}
	auth := *env.RegistryAuth
	auth.PlainHTTP = env.OperatorChartPlainHTTP
	return &auth
}

func effectiveOperatorChartRepository(spec *apiv2.WeightsAndBiasesSpec, env Env) string {
	if configured := strings.TrimSpace(env.OperatorChartRepository); configured != "" {
		return configured
	}
	if registry := strings.TrimSuffix(strings.TrimSpace(spec.Global.ImageRegistry), "/"); registry != "" {
		return "oci://" + registry + "/" + operatorChartRepositorySuffix
	}
	return defaultOperatorChartRepository
}

func strictReleaseVersion(component, raw string) (*semver.Version, string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(raw, "latest") {
		return nil, "", fmt.Errorf("%s version must be pinned", component)
	}
	normalized := strings.TrimPrefix(raw, "v")
	version, err := semver.StrictNewVersion(normalized)
	if err != nil {
		return nil, "", fmt.Errorf("%s version %q is not semver", component, raw)
	}
	return version, normalized, nil
}

func operatorChartVersionExists(
	ctx context.Context,
	repository, version string,
	auth *manifest.RegistryAuth,
) error {
	if !strings.HasPrefix(repository, "oci://") {
		return fmt.Errorf("operator chart repository %q must use oci://", redactRepository(repository))
	}
	repo, err := remote.NewRepository(strings.TrimPrefix(repository, "oci://"))
	if err != nil {
		return err
	}
	if auth != nil {
		repo.PlainHTTP = auth.PlainHTTP
		if auth.Credential != nil {
			repo.Client = &orasauth.Client{
				Client:     retry.DefaultClient,
				Header:     http.Header{"User-Agent": []string{"wandb-operator-preflight"}},
				Cache:      orasauth.NewCache(),
				Credential: auth.Credential,
			}
		}
	}
	_, err = repo.Resolve(ctx, version)
	return err
}

func operatorChartFailure(repository, shown, version string, err error) Result {
	var registryError *errcode.ErrorResponse
	isRegistryError := errors.As(err, &registryError)
	switch {
	case errors.Is(err, errdef.ErrNotFound) || isRegistryError && registryError.StatusCode == http.StatusNotFound:
		return NewResult(ReleaseCompatibilityCheck, OutcomeFail,
			fmt.Sprintf("operator chart version %s is not published in %s", version, shown))
	case isRegistryError && (registryError.StatusCode == http.StatusUnauthorized || registryError.StatusCode == http.StatusForbidden):
		return NewResult(ReleaseCompatibilityCheck, OutcomeUnknown,
			fmt.Sprintf("%s requires registry credentials this check doesn't have", shown))
	default:
		return NewResult(ReleaseCompatibilityCheck, OutcomeUnknown,
			fmt.Sprintf("resolve operator chart %s in %s: %s", version, shown,
				redactRepositoryError(err, repository, shown)))
	}
}
