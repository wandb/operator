package preflight

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sversion "k8s.io/apimachinery/pkg/version"
)

func TestInstallerPermissionsCheckTags(t *testing.T) {
	check := Checks[InstallerPermissionsCheck]
	if check.Type != TypeCluster || check.CRField != "spec" {
		t.Fatalf("check = %+v, want spec cluster check", check)
	}
	if !reflect.DeepEqual(check.ResourceReqs, []ResourceReq{ReqAuthorizationReview}) {
		t.Errorf("ResourceReqs = %v, want [%s]", check.ResourceReqs, ReqAuthorizationReview)
	}
	if len(check.DependsOn) != 0 || len(check.Covers) != 0 {
		t.Errorf("relationships = DependsOn %v Covers %v, want none", check.DependsOn, check.Covers)
	}
}

func TestRunInstallerPermissionsCheckSkipsOutsideInstaller(t *testing.T) {
	result := RunInstallerPermissionsCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, Env{})
	if result.Outcome != OutcomeSkipped {
		t.Fatalf("result = %+v, want skipped", result)
	}
}

func TestRunInstallerPermissionsCheckPassesAndOnlyCreatesMissingNamespaceReview(t *testing.T) {
	reviewer := &fakeSelfSubjectAccessReviewer{}
	reader := secretTestReader(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "operators"}})
	result := RunInstallerPermissionsCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, Env{
		Discovery:            installerDiscovery(),
		OpenAPIProbe:         func() error { return nil },
		AuthorizationReviews: reviewer,
		InstallerPermissions: &InstallerPermissionsContext{OperatorNamespace: "operators"},
		Reader:               reader,
		Namespace:            "wandb",
		CRName:               "wandb",
	})
	if result.Outcome != OutcomePass {
		t.Fatalf("result = %+v, want pass", result)
	}
	if !reviewer.requested(installerPermission{verb: "create", resource: "namespaces", name: "wandb"}) {
		t.Fatal("missing target namespace did not request create namespaces")
	}
	if reviewer.requested(installerPermission{verb: "create", resource: "namespaces", name: "operators"}) {
		t.Fatal("existing operator namespace unexpectedly requested create namespaces")
	}
	for _, permission := range []installerPermission{
		{verb: "patch", group: "apiextensions.k8s.io", resource: "customresourcedefinitions"},
		{verb: "escalate", group: "rbac.authorization.k8s.io", resource: "clusterroles"},
		{verb: "bind", group: "rbac.authorization.k8s.io", resource: "clusterroles"},
		{verb: "create", group: "apps", resource: "deployments", namespace: "operators"},
		{verb: "create", group: "apps.wandb.com", resource: "weightsandbiases", namespace: "wandb"},
	} {
		if !reviewer.requested(permission) {
			t.Errorf("permission was not reviewed: %+v", permission)
		}
	}
}

func TestRunInstallerPermissionsCheckAggregatesDeniedPermissions(t *testing.T) {
	reviewer := &fakeSelfSubjectAccessReviewer{deny: map[string]string{
		installerPermissionKey(installerPermission{verb: "create", group: "rbac.authorization.k8s.io", resource: "clusterroles"}):        "RBAC denied",
		installerPermissionKey(installerPermission{verb: "patch", group: "apiextensions.k8s.io", resource: "customresourcedefinitions"}): "CRDs denied",
	}}
	reader := secretTestReader(t,
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "operators"}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "wandb"}},
	)
	result := RunInstallerPermissionsCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, Env{
		Discovery: installerDiscovery(), OpenAPIProbe: func() error { return nil },
		AuthorizationReviews: reviewer, InstallerPermissions: &InstallerPermissionsContext{OperatorNamespace: "operators"},
		Reader: reader, Namespace: "wandb",
	})
	if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "clusterroles") ||
		!strings.Contains(result.Message, "customresourcedefinitions") {
		t.Fatalf("result = %+v, want aggregated denial", result)
	}
}

func TestRunInstallerPermissionsCheckDoesNotFailWithoutRBACOverrides(t *testing.T) {
	reviewer := &fakeSelfSubjectAccessReviewer{deny: map[string]string{}}
	for _, permission := range installerRBACOverridePermissions("operators") {
		reviewer.deny[installerPermissionKey(permission)] = "override denied"
	}
	reader := secretTestReader(t,
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "operators"}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "wandb"}},
	)
	result := RunInstallerPermissionsCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, Env{
		Discovery: installerDiscovery(), OpenAPIProbe: func() error { return nil },
		AuthorizationReviews: reviewer, InstallerPermissions: &InstallerPermissionsContext{OperatorNamespace: "operators"},
		Reader: reader, Namespace: "wandb",
	})
	if result.Outcome != OutcomeUnknown || strings.Contains(result.Message, "not authorized for") ||
		!strings.Contains(result.Message, "already holds every permission") {
		t.Fatalf("result = %+v, want an inconclusive advisory instead of a false denial", result)
	}
}

func TestRunInstallerPermissionsCheckReviewsExistingServiceAccounts(t *testing.T) {
	create := false
	spec := &apiv2.WeightsAndBiasesSpec{
		Wandb: apiv2.WandbAppSpec{ServiceAccount: apiv2.ServiceAccountSpec{
			Create: &create, ServiceAccountName: "wandb-existing",
		}},
		ClickHouse: map[string]apiv2.ClickHouseSpec{"analytics": {ManagedClickHouse: &apiv2.ManagedClickHouseSpec{
			Namespace: "data", ServiceAccount: apiv2.ManagedServiceAccountSpec{
				Create: &create, ServiceAccountName: "clickhouse-existing",
			},
		}}},
		Kafka: apiv2.KafkaSpec{ManagedKafka: &apiv2.ManagedKafkaSpec{
			Namespace: "streaming", ServiceAccount: apiv2.ManagedServiceAccountSpec{
				Create: &create, ServiceAccountName: "kafka-existing",
			},
		}},
	}
	reviewer := &fakeSelfSubjectAccessReviewer{}
	reader := secretTestReader(t,
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "operators"}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "wandb"}},
	)
	result := RunInstallerPermissionsCheck(context.Background(), spec, Env{
		Discovery: installerDiscovery(), OpenAPIProbe: func() error { return nil },
		AuthorizationReviews: reviewer, InstallerPermissions: &InstallerPermissionsContext{OperatorNamespace: "operators"},
		Reader: reader, Namespace: "wandb", CRName: "wandb",
	})
	if result.Outcome != OutcomePass {
		t.Fatalf("result = %+v, want pass", result)
	}
	for _, permission := range []installerPermission{
		{verb: "get", resource: "serviceaccounts", namespace: "wandb", name: "wandb-existing"},
		{verb: "get", resource: "serviceaccounts", namespace: "data", name: "clickhouse-existing"},
		{verb: "get", resource: "serviceaccounts", namespace: "streaming", name: "kafka-existing"},
	} {
		if !reviewer.requested(permission) {
			t.Errorf("existing ServiceAccount permission was not reviewed: %+v", permission)
		}
	}
}

func TestRunInstallerPermissionsCheckReportsSetupAndOpenAPIFailures(t *testing.T) {
	tests := []struct {
		name string
		env  Env
		want string
	}{
		{name: "context", env: Env{InstallerPermissions: &InstallerPermissionsContext{
			OperatorNamespace: "operators", ClusterAccessFailure: "unknown context",
		}}, want: "unknown context"},
		{name: "OpenAPI", env: Env{InstallerPermissions: &InstallerPermissionsContext{OperatorNamespace: "operators"},
			Discovery: installerDiscovery(), OpenAPIProbe: func() error { return errors.New("forbidden") },
		}, want: "OpenAPI"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.env.Namespace = "wandb"
			result := RunInstallerPermissionsCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, tt.env)
			if result.Outcome != OutcomeUnknown || !strings.Contains(result.Message, tt.want) {
				t.Fatalf("result = %+v, want unknown containing %q", result, tt.want)
			}
		})
	}
}

func installerDiscovery() KubernetesDiscovery {
	return &fakeKubernetesDiscovery{version: &k8sversion.Info{GitVersion: "v1.32.0"}}
}

type fakeSelfSubjectAccessReviewer struct {
	deny     map[string]string
	errors   map[string]error
	requests []installerPermission
}

func (f *fakeSelfSubjectAccessReviewer) Create(
	_ context.Context,
	review *authorizationv1.SelfSubjectAccessReview,
	_ metav1.CreateOptions,
) (*authorizationv1.SelfSubjectAccessReview, error) {
	attributes := review.Spec.ResourceAttributes
	permission := installerPermission{
		verb: attributes.Verb, group: attributes.Group, resource: attributes.Resource,
		namespace: attributes.Namespace, name: attributes.Name,
	}
	f.requests = append(f.requests, permission)
	key := installerPermissionKey(permission)
	if err := f.errors[key]; err != nil {
		return nil, err
	}
	response := review.DeepCopy()
	if reason, denied := f.deny[key]; denied {
		response.Status.Denied = true
		response.Status.Reason = reason
		return response, nil
	}
	response.Status.Allowed = true
	return response, nil
}

func (f *fakeSelfSubjectAccessReviewer) requested(want installerPermission) bool {
	for _, got := range f.requests {
		if got == want {
			return true
		}
	}
	return false
}
