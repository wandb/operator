package preflight

import (
	"context"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
)

func RunFeatureAvailabilityNoticeCheck(_ context.Context, spec *apiv2.WeightsAndBiasesSpec, _ Env) Result {
	var notices []string
	if spec.AdminConsoleEnabled == nil || !*spec.AdminConsoleEnabled {
		notices = append(notices, "System Console is disabled and its link will return 404")
	}
	if hasExternalMySQL(spec) {
		notices = append(notices, "external MySQL has no managed-infrastructure dashboard scrape target")
	}
	if hasExternalRedis(spec) {
		notices = append(notices, "external Redis has no managed-infrastructure dashboard scrape target")
	}
	if hasExternalObjectStore(spec) {
		notices = append(notices, "external object storage has no managed-infrastructure dashboard scrape target")
	}

	if len(notices) == 0 {
		return Result{
			Check:   FeatureAvailabilityNoticeCheck,
			Outcome: OutcomePass,
			Message: "no feature availability notices",
		}
	}
	return Result{
		Check:   FeatureAvailabilityNoticeCheck,
		Outcome: OutcomePass,
		Message: "notice: " + strings.Join(notices, "; "),
	}
}

func hasExternalMySQL(spec *apiv2.WeightsAndBiasesSpec) bool {
	for _, instance := range spec.MySQL {
		if instance.ExternalMysql != nil {
			return true
		}
	}
	return false
}

func hasExternalRedis(spec *apiv2.WeightsAndBiasesSpec) bool {
	for _, instance := range spec.Redis {
		if instance.ExternalRedis != nil {
			return true
		}
	}
	return false
}

func hasExternalObjectStore(spec *apiv2.WeightsAndBiasesSpec) bool {
	for _, instance := range spec.ObjectStore {
		if instance.ExternalObjectStore != nil {
			return true
		}
	}
	return false
}
