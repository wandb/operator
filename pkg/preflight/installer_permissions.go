package preflight

import (
	"context"
	"fmt"
	"sort"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity"
	"github.com/wandb/operator/internal/controller/infra/managed/kafka/bufstream"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// OpenAPIProbe verifies that the Kubernetes OpenAPI endpoint responds.
type OpenAPIProbe func() error

// SelfSubjectAccessReviewer is the Kubernetes authorization surface used by
// installerPermissionsCheck. The generated client-go interface satisfies it.
type SelfSubjectAccessReviewer interface {
	Create(context.Context, *authorizationv1.SelfSubjectAccessReview, metav1.CreateOptions) (
		*authorizationv1.SelfSubjectAccessReview, error)
}

// InstallerPermissionsContext contains installer-only inputs. The operator
// reconciler intentionally leaves this nil because SSAR evaluates its own
// service account, not the identity that installed the chart.
type InstallerPermissionsContext struct {
	OperatorNamespace    string
	ClusterAccessFailure string
}

type installerPermission struct {
	verb      string
	group     string
	resource  string
	namespace string
	name      string
}

type permissionReview struct {
	permission installerPermission
	allowed    bool
	reason     string
	err        error
}

var installerManagedVerbs = []string{"get", "create", "update", "patch", "delete"}

// RunInstallerPermissionsCheck verifies the current installer identity without
// creating any of the target resources. SelfSubjectAccessReview objects are
// evaluation requests and are not persisted by the API server.
func RunInstallerPermissionsCheck(
	ctx context.Context,
	spec *apiv2.WeightsAndBiasesSpec,
	env Env,
) Result {
	config := env.InstallerPermissions
	if config == nil {
		return NewResult(InstallerPermissionsCheck, OutcomeSkipped,
			"installer authorization context is not available")
	}
	if config.ClusterAccessFailure != "" {
		return NewResult(InstallerPermissionsCheck, OutcomeUnknown,
			"resolve Kubernetes context: "+config.ClusterAccessFailure)
	}
	if strings.TrimSpace(config.OperatorNamespace) == "" {
		return NewResult(InstallerPermissionsCheck, OutcomeFail,
			"operator namespace is required to evaluate installer permissions")
	}
	if strings.TrimSpace(env.Namespace) == "" {
		return NewResult(InstallerPermissionsCheck, OutcomeFail,
			"target W&B namespace is required to evaluate installer permissions")
	}
	if env.Discovery == nil {
		return NewResult(InstallerPermissionsCheck, OutcomeUnknown,
			"Kubernetes discovery client is not available")
	}
	if _, err := env.Discovery.ServerVersion(); err != nil {
		return NewResult(InstallerPermissionsCheck, OutcomeUnknown,
			fmt.Sprintf("contact Kubernetes API server: %v", err))
	}
	if env.OpenAPIProbe == nil {
		return NewResult(InstallerPermissionsCheck, OutcomeUnknown,
			"Kubernetes OpenAPI probe is not available")
	}
	if err := env.OpenAPIProbe(); err != nil {
		return NewResult(InstallerPermissionsCheck, OutcomeUnknown,
			fmt.Sprintf("read Kubernetes OpenAPI schema: %v", err))
	}
	if env.AuthorizationReviews == nil {
		return NewResult(InstallerPermissionsCheck, OutcomeUnknown,
			"Kubernetes SelfSubjectAccessReview client is not available")
	}
	if env.Reader == nil {
		return NewResult(InstallerPermissionsCheck, OutcomeUnknown,
			"Kubernetes resource reader is not available")
	}

	namespaces := uniqueSorted([]string{config.OperatorNamespace, env.Namespace})
	var denied, inconclusive, unavailableRBACOverrides []string
	missingNamespaces := make([]string, 0, len(namespaces))
	for _, namespace := range namespaces {
		permission := installerPermission{verb: "get", resource: "namespaces", name: namespace}
		review := reviewInstallerPermission(ctx, env.AuthorizationReviews, permission)
		switch {
		case review.err != nil:
			inconclusive = append(inconclusive, formatInstallerReviewError(review))
			continue
		case !review.allowed:
			denied = append(denied, formatDeniedInstallerPermission(review))
			continue
		}

		namespaceObject := &corev1.Namespace{}
		err := env.Reader.Get(ctx, types.NamespacedName{Name: namespace}, namespaceObject)
		switch {
		case err == nil:
		case apierrors.IsNotFound(err):
			missingNamespaces = append(missingNamespaces, namespace)
		default:
			inconclusive = append(inconclusive,
				fmt.Sprintf("inspect namespace %q: %v", namespace, err))
		}
	}

	requirements := installerChartPermissions(config.OperatorNamespace, env.Namespace)
	for _, namespace := range missingNamespaces {
		requirements = append(requirements,
			installerPermission{verb: "create", resource: "namespaces", name: namespace})
	}
	requirements = append(requirements, existingServiceAccountReadPermissions(spec, env)...)
	requirements = uniqueInstallerPermissions(requirements)
	for _, permission := range requirements {
		review := reviewInstallerPermission(ctx, env.AuthorizationReviews, permission)
		switch {
		case review.err != nil:
			inconclusive = append(inconclusive, formatInstallerReviewError(review))
		case !review.allowed:
			denied = append(denied, formatDeniedInstallerPermission(review))
		}
	}
	for _, permission := range installerRBACOverridePermissions(config.OperatorNamespace) {
		review := reviewInstallerPermission(ctx, env.AuthorizationReviews, permission)
		if review.err != nil || !review.allowed {
			unavailableRBACOverrides = append(unavailableRBACOverrides, formatInstallerPermission(permission))
		}
	}

	denied = uniqueSorted(denied)
	inconclusive = uniqueSorted(inconclusive)
	unavailableRBACOverrides = uniqueSorted(unavailableRBACOverrides)
	if len(denied) > 0 {
		message := "installer identity is not authorized for: " + strings.Join(denied, "; ")
		if len(inconclusive) > 0 {
			message += "; could not evaluate: " + strings.Join(inconclusive, "; ")
		}
		return NewResult(InstallerPermissionsCheck, OutcomeFail, message)
	}
	if len(inconclusive) > 0 {
		return NewResult(InstallerPermissionsCheck, OutcomeUnknown,
			"could not evaluate installer permissions: "+strings.Join(inconclusive, "; "))
	}
	if len(unavailableRBACOverrides) > 0 {
		return NewResult(InstallerPermissionsCheck, OutcomeUnknown,
			"required resource actions are authorized, but RBAC override permissions are unavailable ("+
				strings.Join(unavailableRBACOverrides, "; ")+
				"); Kubernetes will allow the role and binding operations only if the installer already holds every permission granted by the chart")
	}

	return NewResult(InstallerPermissionsCheck, OutcomePass,
		fmt.Sprintf("API server and OpenAPI responded; installer identity is authorized for %d required actions",
			len(requirements)+len(namespaces)))
}

func installerChartPermissions(operatorNamespace, wandbNamespace string) []installerPermission {
	var permissions []installerPermission
	permissions = appendPermissionVerbs(permissions, "apiextensions.k8s.io", "customresourcedefinitions", "",
		"get", "list", "create", "update", "patch")
	permissions = appendPermissionVerbs(permissions, "rbac.authorization.k8s.io", "clusterroles", "",
		"get", "create", "update", "patch", "delete")
	permissions = appendPermissionVerbs(permissions, "rbac.authorization.k8s.io", "clusterrolebindings", "",
		installerManagedVerbs...)
	for _, resource := range []string{
		"mutatingwebhookconfigurations",
		"validatingwebhookconfigurations",
		"validatingadmissionpolicies",
		"validatingadmissionpolicybindings",
	} {
		permissions = appendPermissionVerbs(permissions, "admissionregistration.k8s.io", resource, "",
			installerManagedVerbs...)
	}

	for _, resource := range []string{"serviceaccounts", "configmaps", "secrets", "services"} {
		permissions = appendPermissionVerbs(permissions, "", resource, operatorNamespace,
			installerManagedVerbs...)
	}
	for _, resource := range []string{"roles", "rolebindings"} {
		permissions = appendPermissionVerbs(permissions, "rbac.authorization.k8s.io", resource,
			operatorNamespace, installerManagedVerbs...)
	}
	permissions = appendPermissionVerbs(permissions, "apps", "deployments", operatorNamespace,
		installerManagedVerbs...)
	permissions = appendPermissionVerbs(permissions, "batch", "jobs", operatorNamespace,
		installerManagedVerbs...)
	permissions = appendPermissionVerbs(permissions, "policy", "poddisruptionbudgets", operatorNamespace,
		installerManagedVerbs...)
	permissions = appendPermissionVerbs(permissions, "cert-manager.io", "certificates", operatorNamespace,
		installerManagedVerbs...)
	permissions = appendPermissionVerbs(permissions, "cert-manager.io", "issuers", operatorNamespace,
		installerManagedVerbs...)

	permissions = appendPermissionVerbs(permissions, "", "secrets", operatorNamespace, "list")
	permissions = appendPermissionVerbs(permissions, "", "pods", operatorNamespace, "get", "list", "watch")
	permissions = appendPermissionVerbs(permissions, "apps", "deployments", operatorNamespace, "list", "watch")
	permissions = appendPermissionVerbs(permissions, "batch", "jobs", operatorNamespace, "list", "watch")
	permissions = appendPermissionVerbs(permissions, "apps.wandb.com", "weightsandbiases", wandbNamespace,
		"get", "create", "update", "patch")
	return permissions
}

func installerRBACOverridePermissions(operatorNamespace string) []installerPermission {
	var permissions []installerPermission
	permissions = appendPermissionVerbs(permissions, "rbac.authorization.k8s.io", "clusterroles", "",
		"escalate", "bind")
	permissions = appendPermissionVerbs(permissions, "rbac.authorization.k8s.io", "roles", operatorNamespace,
		"escalate", "bind")
	return permissions
}

func appendPermissionVerbs(
	permissions []installerPermission,
	group, resource, namespace string,
	verbs ...string,
) []installerPermission {
	for _, verb := range verbs {
		permissions = append(permissions, installerPermission{
			verb: verb, group: group, resource: resource, namespace: namespace,
		})
	}
	return permissions
}

func existingServiceAccountReadPermissions(
	spec *apiv2.WeightsAndBiasesSpec,
	env Env,
) []installerPermission {
	if spec == nil {
		return nil
	}
	var permissions []installerPermission
	if usesExistingServiceAccount(spec.Wandb.ServiceAccount.Create) {
		name := spec.Wandb.ServiceAccount.ServiceAccountName
		if name == "" {
			name = defaultWandbServiceAccountName
		}
		permissions = append(permissions, serviceAccountReadPermission(env.Namespace, name))
	}
	for instance, clickHouse := range spec.ClickHouse {
		managed := clickHouse.ManagedClickHouse
		if managed == nil || !usesExistingServiceAccount(managed.ServiceAccount.Create) {
			continue
		}
		namespace := managed.Namespace
		if namespace == "" {
			namespace = env.Namespace
		}
		name := managed.ServiceAccount.ServiceAccountName
		if name == "" {
			name = managed.Name
		}
		if name == "" && env.CRName != "" {
			name = altinity.DefaultSpecName(env.CRName, instance)
		}
		permissions = append(permissions, serviceAccountReadPermission(namespace, name))
	}
	if managed := spec.Kafka.ManagedKafka; managed != nil && usesExistingServiceAccount(managed.ServiceAccount.Create) {
		namespace := managed.Namespace
		if namespace == "" {
			namespace = env.Namespace
		}
		name := managed.ServiceAccount.ServiceAccountName
		if name == "" {
			name = managed.Name
		}
		if name == "" && env.CRName != "" {
			name = bufstream.DefaultSpecName(env.CRName, apiv2.DefaultInstanceName)
		}
		permissions = append(permissions, serviceAccountReadPermission(namespace, name))
	}
	return permissions
}

func serviceAccountReadPermission(namespace, name string) installerPermission {
	return installerPermission{verb: "get", resource: "serviceaccounts", namespace: namespace, name: name}
}

func reviewInstallerPermission(
	ctx context.Context,
	reviewer SelfSubjectAccessReviewer,
	permission installerPermission,
) permissionReview {
	review, err := reviewer.Create(ctx, &authorizationv1.SelfSubjectAccessReview{
		Spec: authorizationv1.SelfSubjectAccessReviewSpec{
			ResourceAttributes: &authorizationv1.ResourceAttributes{
				Verb: permission.verb, Group: permission.group, Resource: permission.resource,
				Namespace: permission.namespace, Name: permission.name,
			},
		},
	}, metav1.CreateOptions{})
	if err != nil {
		return permissionReview{permission: permission, err: err}
	}
	if review == nil {
		return permissionReview{permission: permission, err: fmt.Errorf("empty SelfSubjectAccessReview response")}
	}
	if review.Status.Allowed {
		return permissionReview{permission: permission, allowed: true, reason: review.Status.Reason}
	}
	if review.Status.EvaluationError != "" && !review.Status.Denied {
		return permissionReview{permission: permission,
			err: fmt.Errorf("authorization evaluation: %s", review.Status.EvaluationError)}
	}
	return permissionReview{permission: permission, reason: review.Status.Reason}
}

func uniqueInstallerPermissions(permissions []installerPermission) []installerPermission {
	seen := map[string]installerPermission{}
	for _, permission := range permissions {
		if permission.resource == "" || permission.verb == "" ||
			(permission.resource == "serviceaccounts" && permission.name == "") {
			continue
		}
		seen[installerPermissionKey(permission)] = permission
	}
	result := make([]installerPermission, 0, len(seen))
	for _, permission := range seen {
		result = append(result, permission)
	}
	sort.Slice(result, func(i, j int) bool {
		return installerPermissionKey(result[i]) < installerPermissionKey(result[j])
	})
	return result
}

func installerPermissionKey(permission installerPermission) string {
	return strings.Join([]string{
		permission.group, permission.resource, permission.namespace, permission.name, permission.verb,
	}, "\x00")
}

func formatDeniedInstallerPermission(review permissionReview) string {
	message := formatInstallerPermission(review.permission)
	if review.reason != "" {
		message += " (" + review.reason + ")"
	}
	return message
}

func formatInstallerReviewError(review permissionReview) string {
	return fmt.Sprintf("%s: %v", formatInstallerPermission(review.permission), review.err)
}

func formatInstallerPermission(permission installerPermission) string {
	resource := permission.resource
	if permission.group != "" {
		resource += "." + permission.group
	}
	if permission.name != "" {
		resource += " " + fmt.Sprintf("%q", permission.name)
	}
	if permission.namespace != "" {
		return fmt.Sprintf("%s %s in namespace %q", permission.verb, resource, permission.namespace)
	}
	return permission.verb + " " + resource
}
