package reconciler

import (
	"context"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"

	apiv1 "github.com/wandb/operator/api/v1"
	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/controller/infra/external"
	"github.com/wandb/operator/pkg/preflight"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func preflightSkipped(wandb *apiv2.WeightsAndBiases, name string) bool {
	skip := preflight.ParseSkipList(wandb.GetAnnotations()[preflight.SkipPreflightsAnnotation])
	if skip[name] {
		return true
	}
	// Preserve retired combined check names as aliases while users move skip annotations to explicit variants.
	clickHouseAlias := skip[preflight.ExternalClickHouseCheck] &&
		(name == preflight.ExternalClickHouseNonReplicatedCheck || name == preflight.ExternalClickHouseReplicatedCheck)
	objectStoreAlias := skip[preflight.ExternalObjectStoreCheck] &&
		(name == preflight.ExternalObjectStoreS3Check || name == preflight.ExternalObjectStoreGCSCheck ||
			name == preflight.ExternalObjectStoreAzureCheck)
	return clickHouseAlias || objectStoreAlias
}

// preflightRetryInterval is the fallback re-run interval for a non-passing check whose inputs haven't changed,
// so a transiently unreachable dependency recovers without stalling every reconcile on the check's timeout.
const preflightRetryInterval = 5 * time.Minute

// runPreflightOnce reports whether the check is skipped or passes. Results are cached per generation and
// Secret inputs; a pass is reused until those change, other outcomes until preflightRetryInterval elapses.
func runPreflightOnce(
	ctx context.Context,
	c client.Client,
	wandb *apiv2.WeightsAndBiases,
	check preflight.Check,
	fieldPath string,
	spec any,
	inputVersion string,
) (bool, string, error) {
	if preflightSkipped(wandb, check.Name) {
		return true, "", nil
	}

	key := check.Name + "/" + fieldPath
	if prev, ok := wandb.Status.PreflightStatus[key]; ok &&
		prev.ObservedGeneration == wandb.Generation &&
		prev.InputVersion == inputVersion {
		if preflightPassed(preflight.Outcome(prev.Outcome)) {
			return true, "", nil
		}
		if time.Since(prev.LastRunTime.Time) < preflightRetryInterval {
			return false, prev.Message, nil
		}
	}

	statusBefore := wandb.DeepCopy().Status
	logger := ctrl.LoggerFrom(ctx).WithValues("check", check.Name, "field", fieldPath)
	logger.Info("Running preflight check")
	resolve := func(ctx context.Context, v apiv2.ValueOrSecret) (string, error) {
		return external.ResolveValue(ctx, c, wandb.Namespace, v)
	}
	var result preflight.Result
	if usesWorkloadNamespaceDNS(ctx, resolve, spec) {
		result = preflight.NewResult(check.Name, preflight.OutcomeSkipped,
			"the unqualified in-cluster service endpoint cannot be verified from the operator namespace; run the corresponding in-cluster connectivity check from the W&B namespace")
	} else {
		result = check.Run(ctx, spec, preflight.Env{
			Resolve:            resolve,
			Mapper:             c.RESTMapper(),
			Reader:             c,
			CRName:             wandb.Name,
			CRUID:              wandb.UID,
			ConvertedFromV1:    convertedFromV1(wandb),
			LegacyV1ValuesJSON: wandb.Annotations[apiv1.V1ValuesAnnotation],
			Namespace:          wandb.Namespace,
			FieldPath:          fieldPath,
			Wandb:              &wandb.Spec.Wandb,
		})
	}
	logger.Info("Preflight check finished", "outcome", result.Outcome, "message", result.Message)
	if wandb.Status.PreflightStatus == nil {
		wandb.Status.PreflightStatus = map[string]apiv2.PreflightStatus{}
	}
	wandb.Status.PreflightStatus[key] = apiv2.PreflightStatus{
		Outcome:            string(result.Outcome),
		Message:            result.Message,
		ObservedGeneration: wandb.Generation,
		InputVersion:       inputVersion,
		LastRunTime:        metav1.Now(),
	}

	if err := updateWandbStatusIfChanged(ctx, c, wandb, statusBefore); err != nil {
		return false, "", err
	}
	return preflightPassed(result.Outcome), result.Message, nil
}

func usesWorkloadNamespaceDNS(ctx context.Context, resolve preflight.ValueResolver, spec any) bool {
	var endpoint apiv2.ValueOrSecret
	switch connection := spec.(type) {
	case *apiv2.MysqlConnection:
		endpoint = connection.Host
	case *apiv2.RedisConnection:
		endpoint = connection.Host
	case *apiv2.ClickHouseConnection:
		endpoint = connection.URL
		if endpoint.IsZero() {
			endpoint = connection.Host
		}
	case *apiv2.ObjectStoreConnection:
		endpoint = connection.Endpoint
	default:
		return false
	}

	raw, err := resolve(ctx, endpoint)
	if err != nil {
		return false
	}
	host := endpointHostname(raw)
	return host != "" && !strings.EqualFold(host, "localhost") && net.ParseIP(host) == nil &&
		!strings.Contains(host, ".")
}

func endpointHostname(raw string) string {
	raw = strings.TrimSpace(raw)
	if parsed, err := url.Parse(raw); err == nil && parsed.Hostname() != "" {
		return parsed.Hostname()
	}
	if host, _, err := net.SplitHostPort(raw); err == nil {
		return strings.Trim(host, "[]")
	}
	return strings.Trim(raw, "[]")
}

// secretInputVersion fingerprints referenced Secrets so a rotation invalidates a cached pass without
// storing credential values in status.
func secretInputVersion(ctx context.Context, c client.Client, namespace string, fields ...apiv2.ValueOrSecret) (string, error) {
	var parts []string
	seen := map[string]bool{}
	for _, f := range fields {
		ref := f.SecretKeyRef()
		if ref == nil || ref.Name == "" || seen[ref.Name] {
			continue
		}
		seen[ref.Name] = true
		s := &corev1.Secret{}
		if err := c.Get(ctx, types.NamespacedName{Namespace: namespace, Name: ref.Name}, s); err != nil {
			return "", err
		}
		parts = append(parts, ref.Name+"@"+s.ResourceVersion)
	}
	return strings.Join(parts, ","), nil
}

// preflightPassed lets a check that skipped itself (e.g. ambient credentials it can't verify) through.
func preflightPassed(o preflight.Outcome) bool {
	return o == preflight.OutcomePass || o == preflight.OutcomeSkipped
}

// gatePreflight runs a registered check for one CR field and returns the conditions that block reconciling
// that instance, or nil to continue. secretFields are fingerprinted so a Secret rotation reruns the check.
func gatePreflight(
	ctx context.Context,
	c client.Client,
	wandb *apiv2.WeightsAndBiases,
	checkName, fieldPath string,
	spec any,
	secretFields ...apiv2.ValueOrSecret,
) []metav1.Condition {
	if preflightSkipped(wandb, checkName) {
		return nil
	}
	inputVersion, err := secretInputVersion(ctx, c, wandb.Namespace, secretFields...)
	if err != nil {
		return []metav1.Condition{{Type: common.ReconciledType, Status: metav1.ConditionFalse, Reason: common.ApiErrorReason,
			Message: err.Error()}}
	}
	passed, msg, err := runPreflightOnce(ctx, c, wandb, preflight.Checks[checkName], fieldPath, spec, inputVersion)
	if err != nil {
		return []metav1.Condition{{Type: common.ReconciledType, Status: metav1.ConditionFalse, Reason: common.ApiErrorReason}}
	}
	if !passed {
		return []metav1.Condition{{Type: common.ReconciledType, Status: metav1.ConditionFalse, Reason: common.PreflightFailedReason, Message: msg}}
	}
	return nil
}

// preflightBlocked reports a failed gate, which managed status inference doesn't otherwise look at.
func preflightBlocked(conds []metav1.Condition) bool {
	return slices.ContainsFunc(conds, func(c metav1.Condition) bool {
		return c.Type == common.ReconciledType && c.Status == metav1.ConditionFalse && c.Reason == common.PreflightFailedReason
	})
}
