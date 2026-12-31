package preflight

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestClickHouseIntentCheckTags(t *testing.T) {
	check := Checks[ClickHouseIntentCheck]
	if check.Type != TypeCluster {
		t.Errorf("Type = %q, want %q", check.Type, TypeCluster)
	}
	if check.CRField != "spec" {
		t.Errorf("CRField = %q, want spec", check.CRField)
	}
	if !reflect.DeepEqual(check.ResourceReqs, []ResourceReq{ReqReadOnly}) {
		t.Errorf("ResourceReqs = %v, want [%s]", check.ResourceReqs, ReqReadOnly)
	}
	if check.Variant != nil {
		t.Errorf("Variant = %#v, want nil", check.Variant)
	}
}

func TestRunClickHouseIntentCheckBackendSelection(t *testing.T) {
	tests := []struct {
		name     string
		click    map[string]apiv2.ClickHouseSpec
		contains string
	}{
		{
			name: "both backends",
			click: map[string]apiv2.ClickHouseSpec{"default": {
				ManagedClickHouse: &apiv2.ManagedClickHouseSpec{}, ExternalClickHouse: &apiv2.ClickHouseConnection{},
			}},
			contains: "both managedClickhouse and externalClickhouse are set",
		},
		{
			name: "duplicate managed target",
			click: map[string]apiv2.ClickHouseSpec{
				"default":   {ManagedClickHouse: &apiv2.ManagedClickHouseSpec{Name: "shared"}},
				"analytics": {ManagedClickHouse: &apiv2.ManagedClickHouseSpec{Name: "shared"}},
			},
			contains: "select the same ClickHouseInstallation",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := RunClickHouseIntentCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{ClickHouse: tt.click}, clickHouseIntentEnv(nil))
			if result.Outcome != OutcomeFail || !strings.Contains(result.Message, tt.contains) {
				t.Fatalf("result = %s %q, want failure containing %q", result.Outcome, result.Message, tt.contains)
			}
		})
	}
}

func TestRunClickHouseIntentCheckUsesEffectiveManagedDefaults(t *testing.T) {
	tests := []struct {
		name  string
		spec  *apiv2.WeightsAndBiasesSpec
		items []client.Object
		want  Outcome
	}{
		{name: "nil spec", want: OutcomePass},
		{name: "missing map", spec: &apiv2.WeightsAndBiasesSpec{}, want: OutcomePass},
		{name: "empty map", spec: &apiv2.WeightsAndBiasesSpec{ClickHouse: map[string]apiv2.ClickHouseSpec{}}, want: OutcomePass},
		{name: "empty instance", spec: &apiv2.WeightsAndBiasesSpec{ClickHouse: map[string]apiv2.ClickHouseSpec{
			apiv2.DefaultInstanceName: {},
		}}, want: OutcomePass},
		{
			name: "default managed installation conflict",
			spec: &apiv2.WeightsAndBiasesSpec{},
			items: []client.Object{
				clickHouseInstallation("wandb", "wandb-chi", false),
			},
			want: OutcomeFail,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := RunClickHouseIntentCheck(context.Background(), tt.spec,
				clickHouseIntentEnv(clickHouseIntentReader(t, tt.items...)))
			if result.Outcome != tt.want {
				t.Fatalf("result = %s %q, want %s", result.Outcome, result.Message, tt.want)
			}
		})
	}
}

func TestRunClickHouseIntentCheckExistingResources(t *testing.T) {
	managedDefault := map[string]apiv2.ClickHouseSpec{"default": {ManagedClickHouse: &apiv2.ManagedClickHouseSpec{}}}
	externalDefault := map[string]apiv2.ClickHouseSpec{"default": {ExternalClickHouse: &apiv2.ClickHouseConnection{}}}
	expected := clickHouseInstallation("wandb", "wandb-chi", true)
	unassociated := clickHouseInstallation("wandb", "wandb-chi", false)
	stale := clickHouseInstallation("wandb", "wandb-old-chi", true)

	tests := []struct {
		name      string
		click     map[string]apiv2.ClickHouseSpec
		resources []client.Object
		want      Outcome
		contains  string
	}{
		{name: "managed fresh install", click: managedDefault, want: OutcomePass, contains: "no conflicting"},
		{name: "managed matches existing", click: managedDefault, resources: []client.Object{expected}, want: OutcomePass, contains: "wandb/wandb-chi"},
		{name: "managed name collision", click: managedDefault, resources: []client.Object{unassociated}, want: OutcomeFail, contains: "not associated with this CR"},
		{name: "external without managed resource", click: externalDefault, want: OutcomePass, contains: "internally consistent"},
		{name: "external conflicts with managed resource", click: externalDefault, resources: []client.Object{expected}, want: OutcomeFail, contains: "no managed ClickHouse instance selects it"},
		{name: "stale managed resource", click: managedDefault, resources: []client.Object{expected, stale}, want: OutcomeFail, contains: "wandb/wandb-old-chi"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := RunClickHouseIntentCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{ClickHouse: tt.click},
				clickHouseIntentEnv(clickHouseIntentReader(t, tt.resources...)))
			if result.Outcome != tt.want || !strings.Contains(result.Message, tt.contains) {
				t.Fatalf("result = %s %q, want %s containing %q", result.Outcome, result.Message, tt.want, tt.contains)
			}
		})
	}
}

func TestRunClickHouseIntentCheckSupportsMixedInstances(t *testing.T) {
	spec := &apiv2.WeightsAndBiasesSpec{ClickHouse: map[string]apiv2.ClickHouseSpec{
		"default":   {ManagedClickHouse: &apiv2.ManagedClickHouseSpec{}},
		"analytics": {ExternalClickHouse: &apiv2.ClickHouseConnection{}},
	}}
	result := RunClickHouseIntentCheck(context.Background(), spec,
		clickHouseIntentEnv(clickHouseIntentReader(t, clickHouseInstallation("wandb", "wandb-chi", true))))
	if result.Outcome != OutcomePass {
		t.Fatalf("result = %s %q, want pass", result.Outcome, result.Message)
	}
}

func TestRunClickHouseIntentCheckUsesCustomManagedIdentity(t *testing.T) {
	spec := &apiv2.WeightsAndBiasesSpec{ClickHouse: map[string]apiv2.ClickHouseSpec{
		"analytics": {ManagedClickHouse: &apiv2.ManagedClickHouseSpec{Name: "custom-chi", Namespace: "data"}},
	}}
	result := RunClickHouseIntentCheck(context.Background(), spec,
		clickHouseIntentEnv(clickHouseIntentReader(t, clickHouseInstallation("data", "custom-chi", true))))
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "data/custom-chi") {
		t.Fatalf("result = %s %q, want custom identity pass", result.Outcome, result.Message)
	}
}

func TestRunClickHouseIntentCheckListErrorIsUnknown(t *testing.T) {
	reader := clickHouseIntentErrorReader{err: errors.New("forbidden")}
	spec := &apiv2.WeightsAndBiasesSpec{ClickHouse: map[string]apiv2.ClickHouseSpec{
		"default": {ExternalClickHouse: &apiv2.ClickHouseConnection{}},
	}}
	result := RunClickHouseIntentCheck(context.Background(), spec, clickHouseIntentEnv(reader))
	if result.Outcome != OutcomeUnknown || !strings.Contains(result.Message, "forbidden") {
		t.Fatalf("result = %s %q, want unknown list failure", result.Outcome, result.Message)
	}
}

func TestRunClickHouseIntentCheckMissingAPIIsNotAConflict(t *testing.T) {
	reader := clickHouseIntentErrorReader{err: &meta.NoResourceMatchError{PartialResource: schema.GroupVersionResource{
		Group: altinityInstallationGVK.Group, Version: altinityInstallationGVK.Version,
		Resource: "clickhouseinstallations",
	}}}
	spec := &apiv2.WeightsAndBiasesSpec{ClickHouse: map[string]apiv2.ClickHouseSpec{
		"default": {ManagedClickHouse: &apiv2.ManagedClickHouseSpec{}},
	}}
	result := RunClickHouseIntentCheck(context.Background(), spec, clickHouseIntentEnv(reader))
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "API is not served") {
		t.Fatalf("result = %s %q, want pass notice for missing API", result.Outcome, result.Message)
	}
}

func clickHouseIntentEnv(reader client.Reader) Env {
	return Env{Reader: reader, CRName: "wandb", CRUID: types.UID("wandb-uid"), Namespace: "wandb"}
}

func clickHouseInstallation(namespace, name string, associated bool) *unstructured.Unstructured {
	resource := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": altinityInstallationGVK.GroupVersion().String(),
		"kind":       altinityInstallationGVK.Kind,
		"metadata": map[string]any{
			"namespace": namespace,
			"name":      name,
		},
	}}
	resource.SetGroupVersionKind(altinityInstallationGVK)
	if associated {
		resource.SetLabels(map[string]string{
			common.WandbNameLabel: "wandb", common.WandbNamespaceLabel: "wandb",
			common.WandbComponentLabel: altinity.ClickhouseModuleName,
		})
	}
	return resource
}

func clickHouseIntentReader(t *testing.T, objects ...client.Object) client.Reader {
	t.Helper()
	scheme := runtime.NewScheme()
	scheme.AddKnownTypeWithName(altinityInstallationGVK, &unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(schema.GroupVersionKind{
		Group: altinityInstallationGVK.Group, Version: altinityInstallationGVK.Version,
		Kind: altinityInstallationGVK.Kind + "List",
	}, &unstructured.UnstructuredList{})
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
}

type clickHouseIntentErrorReader struct {
	client.Reader
	err error
}

func (r clickHouseIntentErrorReader) List(context.Context, client.ObjectList, ...client.ListOption) error {
	return r.err
}
