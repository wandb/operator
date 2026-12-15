package preflight

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/pkg/wandb/manifest"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// SkipPreflightsAnnotation holds a comma-separated list of check names to skip; empty runs all checks.
const SkipPreflightsAnnotation = "skipPreflights"

type Outcome string

const (
	OutcomePass    Outcome = "pass"
	OutcomeFail    Outcome = "fail"
	OutcomeUnknown Outcome = "unknown"
	OutcomeSkipped Outcome = "skipped"
)

// CheckType is the cost class of a check, so callers can choose which classes to run (e.g. offline in wsm).
type CheckType string

const (
	// TypeStatic checks only inspect local configuration such as the CR and caller-provided chart values.
	TypeStatic CheckType = "static"
	// TypeCluster checks query the Kubernetes API.
	TypeCluster CheckType = "cluster"
	// TypeConnection checks dial a service outside the cluster API, such as an external database.
	TypeConnection CheckType = "connection"
)

// ResourceReq declares what a check does to the resources it touches, so wsm can confirm with users before running it.
type ResourceReq string

const (
	ReqReadOnly            ResourceReq = "readOnly"
	ReqReadWrite           ResourceReq = "readWrite"
	ReqAuthorizationReview ResourceReq = "authorizationReview"
	ReqResourceCreate      ResourceReq = "resourceCreate"
)

// FailureKind says whether a FAIL depends on where the check ran.
type FailureKind string

const (
	FailureUnreachable FailureKind = "unreachable" // DNS or dial failed: depends on the vantage point; a TCP probe can vouch for it
	FailureRejected    FailureKind = "rejected"    // reached the service and it refused: wrong wherever it runs
	// FailureHandshake: the port answered but TLS or protocol setup failed (untrusted cert, wrong CA, a
	// TLS-intercepting proxy). It may depend on the vantage point, but a TCP-only probe can't vouch for it.
	FailureHandshake FailureKind = "handshake"
)

// connectFailureKind classifies a connection error that isn't the service's own error reply. Only a failure to
// reach the port (DNS, dial) is FailureUnreachable; anything after the dial succeeded is FailureHandshake.
func connectFailureKind(err error) FailureKind {
	var dnsErr *net.DNSError
	var opErr *net.OpError
	if errors.As(err, &dnsErr) || (errors.As(err, &opErr) && opErr.Op == "dial") {
		return FailureUnreachable
	}
	return FailureHandshake
}

type Result struct {
	Check     string
	Outcome   Outcome
	Message   string
	Failure   FailureKind // only set when outcome is Fail
	CoveredBy string
}

type Env struct {
	Resolve ValueResolver
	Mapper  meta.RESTMapper
	// Discovery reads the Kubernetes server version and served API resources.
	// Nil makes checks that require discovery report unknown.
	Discovery KubernetesDiscovery
	// OpenAPIProbe verifies that the API server's OpenAPI endpoint responds.
	// Installer-side callers provide it; the operator reconciler leaves it nil.
	OpenAPIProbe OpenAPIProbe
	// AuthorizationReviews evaluates the current caller's Kubernetes permissions.
	// It creates SelfSubjectAccessReview requests, which do not persist cluster resources.
	AuthorizationReviews SelfSubjectAccessReviewer
	// InstallerPermissions identifies an installer-side run. Nil makes installer-only
	// checks skip when invoked by the operator reconciler.
	InstallerPermissions *InstallerPermissionsContext
	// Wandb is the application configuration shared by field-level checks that need to compare a service with the
	// target server release or feature flags. Nil means the caller only supplied the matched CR field.
	Wandb *apiv2.WandbAppSpec
	// ObjectStoreWriteProbe enables the optional write/read/delete object probe. It is false by default so operator
	// reconciliation and callers that have not explicitly opted in remain read-only.
	ObjectStoreWriteProbe bool
	// OptionalComponents contains effective local Helm values for optional bundled operators. Nil means the
	// caller did not provide chart configuration, so checks that compare the CR with those values must skip.
	OptionalComponents *OptionalComponentConfig
	// OperatorVersion is the operator release the CR will run under; empty skips the manifest's
	// requiredOperatorVersion comparison.
	OperatorVersion string
	// OperatorChartVersion is the Helm chart release selected for the install. When empty,
	// releaseCompatibilityCheck uses OperatorVersion because released charts and images share a tag.
	OperatorChartVersion string
	// OperatorChartRepository is the OCI repository containing the operator chart. Empty uses the
	// public W&B repository.
	OperatorChartRepository string
	// OperatorChartPlainHTTP permits plain HTTP only for the operator-chart registry lookup.
	// Server-manifest registry transport remains controlled independently by RegistryAuth.
	OperatorChartPlainHTTP bool
	// WSMVersion is the wsm release executing the install. Empty leaves the wsm/chart portion of
	// releaseCompatibilityCheck unevaluated (useful to non-wsm callers of this package).
	WSMVersion string
	// RegistryAuth pulls the server manifest from a private registry; nil pulls anonymously.
	RegistryAuth *manifest.RegistryAuth
	// Reader reads cluster objects; nil (e.g. wsm offline) makes checks that need it report skipped.
	Reader client.Reader
	// IsolationNamespaces mirrors the operator's --isolation-namespaces setting.
	// Empty means the operator cache watches every namespace; a non-empty list
	// restricts the cache to exactly those namespaces.
	IsolationNamespaces []string
	// Client creates probe pods
	Client client.Client
	// CR metadata identifies the resource being checked. CRUID prevents a same-name
	// resource owned by another CR incarnation from being accepted. ConvertedFromV1
	// permits only the legacy Helm adoption path, without exposing stashed v1 values.
	CRName          string
	CRUID           types.UID
	ConvertedFromV1 bool
	// LegacyV1ValuesJSON is the raw v1 Helm values annotation. Checks must not
	// include its values in results because it may contain credentials.
	LegacyV1ValuesJSON string
	Namespace          string
	// LegacyCRTakeoverAcknowledged is supplied by installer-side callers after
	// the user explicitly accepts immediate conversion and takeover of a v1 CR.
	// The operator reconciler leaves it false because it does not own install
	// confirmation.
	LegacyCRTakeoverAcknowledged bool
	// HelmApplyMode is supplied by installer-side callers such as wsm. The
	// operator reconciler leaves it nil because it does not own Helm upgrades.
	HelmApplyMode *HelmApplyModeContext
	// FieldPath is the concrete CR field matched for this run. It includes an
	// instance key where the registry CRField contains a wildcard.
	FieldPath string
}

// HelmApplyModeContext describes the installed Helm release and the settings
// the caller will use for its next upgrade.
type HelmApplyModeContext struct {
	ReleaseName          string
	ReleaseNamespace     string
	ReleaseFound         bool
	ReleaseApplyMethod   string
	UpgradeApplyMode     string
	ForceConflicts       bool
	ReleaseLookupFailure string
}

// ValueResolver turns a ValueOrSecret into its value; callers supply Secret access so checks stay client-agnostic.
type ValueResolver func(ctx context.Context, v apiv2.ValueOrSecret) (string, error)

// ErrSecretUnavailable is returned (wrapped) by a ValueResolver that can't read Secrets at all, e.g. wsm offline.
// Checks report skipped rather than unknown, since nothing about the value is known to be wrong.
var ErrSecretUnavailable = errors.New("secret values are not available")

// resolveFailure turns a ValueResolver error into the check's result.
func resolveFailure(check string, err error) Result {
	if errors.Is(err, ErrSecretUnavailable) {
		return NewResult(check, OutcomeSkipped, err.Error())
	}
	return NewResult(check, OutcomeUnknown, fmt.Sprintf("resolve connection: %v", err))
}

// CheckFunc receives the CR struct found at the check's CRField, as returned by Check.NewSpec.
type CheckFunc func(ctx context.Context, spec any, env Env) Result

type Check struct {
	Name string
	// CRField is the CR field path that requires this check; "*" matches any instance key.
	CRField      string
	Type         CheckType
	ResourceReqs []ResourceReq
	// Variant identifies one mutually exclusive configuration path. Checks in the same group inspect the same
	// CRField. Every check is still registered, but typedVariantCheck reports SKIPPED when its variant is not
	// selected. Covers and DependsOn keep their existing meanings; they do not select variants.
	Variant *CheckVariant
	// NewSpec returns an empty value of the CRField's type, so callers can decode the matched field into it.
	NewSpec   func() any
	Run       CheckFunc
	DependsOn []string
	Covers    []string
}

func (c Check) Requires(req ResourceReq) bool {
	return slices.Contains(c.ResourceReqs, req)
}

// typedCheck adapts a check written against its concrete spec type to the untyped registry signature.
func typedCheck[T any](
	name, crField string,
	checkType CheckType,
	reqs []ResourceReq,
	run func(context.Context, *T, Env) Result,
) Check {
	return Check{
		Name:         name,
		CRField:      crField,
		Type:         checkType,
		ResourceReqs: reqs,
		NewSpec:      func() any { return new(T) },
		Run: func(ctx context.Context, spec any, env Env) Result {
			typed, ok := spec.(*T)
			if !ok || typed == nil {
				return NewResult(name, OutcomeUnknown, fmt.Sprintf("expected %T, got %T", typed, spec))
			}
			return run(ctx, typed, env)
		},
	}
}

func ParseSkipList(annotation string) map[string]bool {
	skip := map[string]bool{}
	for _, name := range strings.Split(annotation, ",") {
		if name = strings.TrimSpace(name); name != "" {
			skip[name] = true
		}
	}
	// Preserve the retired combined ClickHouse name as an alias for both local and in-cluster variants. Keeping
	// this in the shared parser means WSM automatically skips new variants when it upgrades the operator module.
	if skip[ExternalClickHouseCheck] {
		skip[ExternalClickHouseNonReplicatedCheck] = true
		skip[ExternalClickHouseReplicatedCheck] = true
		skip[ExternalClickHouseNonReplicatedInClusterCheck] = true
		skip[ExternalClickHouseReplicatedInClusterCheck] = true
	}
	if skip[ExternalObjectStoreCheck] {
		skip[ExternalObjectStoreS3Check] = true
		skip[ExternalObjectStoreGCSCheck] = true
		skip[ExternalObjectStoreAzureCheck] = true
		skip[ExternalObjectStoreS3InClusterCheck] = true
		skip[ExternalObjectStoreGCSInClusterCheck] = true
		skip[ExternalObjectStoreAzureInClusterCheck] = true
	}
	return skip
}

func resolveFields(ctx context.Context, resolve ValueResolver, fields map[string]apiv2.ValueOrSecret) (map[string]string, error) {
	out := make(map[string]string, len(fields))
	for name, v := range fields {
		val, err := resolve(ctx, v)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		out[name] = val
	}
	return out, nil
}

func parsePEMPool(pemData string) (*x509.CertPool, bool) {
	pool := x509.NewCertPool()
	return pool, pool.AppendCertsFromPEM([]byte(pemData))
}

func validPort(port string) bool {
	p, err := strconv.Atoi(strings.TrimSpace(port))
	return err == nil && p >= 1 && p <= 65535
}

// preflightDialer refuses link-local targets such as cloud metadata endpoints; no W&B dependency lives there.
var preflightDialer = &net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
	host, _, _ := net.SplitHostPort(address)
	if ip := net.ParseIP(host); ip != nil && (ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast()) {
		return fmt.Errorf("refusing link-local address %s", host)
	}
	return nil
}}

// preflightHTTPClient doesn't follow redirects, so a probe can't be bounced to another host.
var preflightHTTPClient = &http.Client{
	Transport:     &http.Transport{DialContext: preflightDialer.DialContext, Proxy: http.ProxyFromEnvironment},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}
