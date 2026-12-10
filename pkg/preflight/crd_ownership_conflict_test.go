package preflight

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestCRDOwnershipConflictCheckTags(t *testing.T) {
	check := Checks[CRDOwnershipConflictCheck]
	if check.Type != TypeCluster {
		t.Errorf("Type = %q, want %q", check.Type, TypeCluster)
	}
	if check.CRField != "spec" {
		t.Errorf("CRField = %q, want spec", check.CRField)
	}
	if !reflect.DeepEqual(check.ResourceReqs, []ResourceReq{ReqReadOnly}) {
		t.Errorf("ResourceReqs = %v, want [%s]", check.ResourceReqs, ReqReadOnly)
	}
	if len(check.DependsOn) != 0 {
		t.Errorf("DependsOn = %v, want no dependencies", check.DependsOn)
	}
}

func TestRunCRDOwnershipConflictCheckRequiresEffectiveSettings(t *testing.T) {
	result := RunCRDOwnershipConflictCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, Env{})
	if result.Outcome != OutcomeSkipped || !strings.Contains(result.Message, "Helm settings") {
		t.Fatalf("result = %+v, want skipped without effective Helm settings", result)
	}
}

func TestRunCRDOwnershipConflictCheckPassesWhenAllBundledOperatorsDisabled(t *testing.T) {
	result := RunCRDOwnershipConflictCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, Env{
		OptionalComponents: &OptionalComponentConfig{},
	})
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "all bundled operators are disabled") {
		t.Fatalf("result = %+v, want pass without cluster access", result)
	}
}

func TestRunCRDOwnershipConflictCheckRequiresReleaseIdentityForHelmCRDs(t *testing.T) {
	config := allBundledOperatorsEnabled()
	result := RunCRDOwnershipConflictCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, Env{
		OptionalComponents: &config,
		Reader: &crdOwnershipReader{items: []unstructured.Unstructured{
			helmOwnedCRD("mysqlclusters.moco.cybozu.com", "moco.cybozu.com", "existing", "existing"),
		}},
	})
	if result.Outcome != OutcomeSkipped || !strings.Contains(result.Message, "release name and namespace") {
		t.Fatalf("result = %+v, want skipped without release identity", result)
	}
}

func TestRunCRDOwnershipConflictCheckPassesWithoutPreexistingCRDs(t *testing.T) {
	config := allBundledOperatorsEnabled()
	result := RunCRDOwnershipConflictCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, Env{
		OptionalComponents: &config,
		Reader:             &crdOwnershipReader{},
	})
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "no pre-existing CRDs") {
		t.Fatalf("result = %+v, want fresh-cluster pass", result)
	}
}

func TestRunCRDOwnershipConflictCheckAcceptsCompatibleOwnership(t *testing.T) {
	config := allBundledOperatorsEnabled()
	reader := &crdOwnershipReader{items: []unstructured.Unstructured{
		helmOwnedCRD("mysqlclusters.moco.cybozu.com", "moco.cybozu.com", "wandb-operator", "operators",
			managedFields("helm", true)),
		ssaOwnedCRD("redis.redis.redis.opstreelabs.in", "redis.redis.opstreelabs.in",
			managedFields(crdInstallerFieldManager, true)),
		ssaOwnedCRD("clickhouseinstallations.clickhouse.altinity.com", "clickhouse.altinity.com",
			managedFields(crdInstallerFieldManager, true), managedFields("cainjector", true)),
		helmOwnedCRD("seaweeds.seaweed.seaweedfs.com", "seaweed.seaweedfs.com", "wandb-operator", "operators",
			managedFields("helm", true), managedFields("kubectl-label", false)),
	}}
	result := RunCRDOwnershipConflictCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, Env{
		OptionalComponents: &config,
		Reader:             reader,
		HelmApplyMode:      operatorReleaseIdentity(),
	})
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "4 pre-existing") {
		t.Fatalf("result = %+v, want compatible ownership pass", result)
	}
}

func TestRunCRDOwnershipConflictCheckRejectsAnotherHelmRelease(t *testing.T) {
	config := OptionalComponentConfig{MOCOEnabled: true}
	reader := &crdOwnershipReader{items: []unstructured.Unstructured{
		helmOwnedCRD("mysqlclusters.moco.cybozu.com", "moco.cybozu.com", "other-release", "other-namespace",
			managedFields("helm", true)),
	}}
	result := RunCRDOwnershipConflictCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, Env{
		OptionalComponents: &config,
		Reader:             reader,
		HelmApplyMode:      operatorReleaseIdentity(),
	})
	if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "other-release") ||
		!strings.Contains(result.Message, "adopt or remove") {
		t.Fatalf("result = %+v, want conflicting Helm owner failure", result)
	}
}

func TestRunCRDOwnershipConflictCheckRejectsForeignSSAManager(t *testing.T) {
	config := OptionalComponentConfig{AltinityClickHouseOperatorEnabled: true}
	tests := []struct {
		name   string
		fields []metav1.ManagedFieldsEntry
		want   string
	}{
		{name: "not adopted", fields: []metav1.ManagedFieldsEntry{managedFields("kubectl-client-side-apply", true)}, want: "not wandb-crd-installer"},
		{name: "competing manager", fields: []metav1.ManagedFieldsEntry{
			managedFields(crdInstallerFieldManager, true), managedFields("argocd-controller", true),
		}, want: "competing spec field manager"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := &crdOwnershipReader{items: []unstructured.Unstructured{
				ssaOwnedCRD("clickhouseinstallations.clickhouse.altinity.com", "clickhouse.altinity.com", tt.fields...),
			}}
			result := RunCRDOwnershipConflictCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, Env{
				OptionalComponents: &config,
				Reader:             reader,
			})
			if result.Outcome != OutcomeFail || !strings.Contains(result.Message, tt.want) {
				t.Fatalf("result = %+v, want failure containing %q", result, tt.want)
			}
		})
	}
}

func TestRunCRDOwnershipConflictCheckIgnoresDisabledGroup(t *testing.T) {
	config := OptionalComponentConfig{RedisOperatorEnabled: true}
	reader := &crdOwnershipReader{items: []unstructured.Unstructured{
		ssaOwnedCRD("clickhouseinstallations.clickhouse.altinity.com", "clickhouse.altinity.com",
			managedFields("kubectl-client-side-apply", true)),
	}}
	result := RunCRDOwnershipConflictCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, Env{
		OptionalComponents: &config,
		Reader:             reader,
	})
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "no pre-existing CRDs") {
		t.Fatalf("result = %+v, want disabled Altinity group ignored", result)
	}
}

func TestRunCRDOwnershipConflictCheckReportsListErrors(t *testing.T) {
	config := OptionalComponentConfig{RedisOperatorEnabled: true}
	result := RunCRDOwnershipConflictCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, Env{
		OptionalComponents: &config,
		Reader:             &crdOwnershipReader{err: errors.New("forbidden")},
	})
	if result.Outcome != OutcomeUnknown || !strings.Contains(result.Message, "list CustomResourceDefinitions") {
		t.Fatalf("result = %+v, want unknown list error", result)
	}
}

type crdOwnershipReader struct {
	items []unstructured.Unstructured
	err   error
}

func (*crdOwnershipReader) Get(context.Context, client.ObjectKey, client.Object, ...client.GetOption) error {
	return errors.New("not implemented")
}

func (reader *crdOwnershipReader) List(
	_ context.Context,
	list client.ObjectList,
	_ ...client.ListOption,
) error {
	if reader.err != nil {
		return reader.err
	}
	target, ok := list.(*unstructured.UnstructuredList)
	if !ok {
		return errors.New("unexpected list type")
	}
	target.Items = make([]unstructured.Unstructured, len(reader.items))
	for index := range reader.items {
		target.Items[index] = *reader.items[index].DeepCopy()
	}
	return nil
}

func allBundledOperatorsEnabled() OptionalComponentConfig {
	return OptionalComponentConfig{
		MOCOEnabled:                       true,
		RedisOperatorEnabled:              true,
		SeaweedFSOperatorEnabled:          true,
		AltinityClickHouseOperatorEnabled: true,
	}
}

func operatorReleaseIdentity() *HelmApplyModeContext {
	return &HelmApplyModeContext{ReleaseName: "wandb-operator", ReleaseNamespace: "operators"}
}

func helmOwnedCRD(
	name, group, releaseName, releaseNamespace string,
	fields ...metav1.ManagedFieldsEntry,
) unstructured.Unstructured {
	crd := crdOwnershipObject(name, group, fields...)
	crd.SetLabels(map[string]string{helmManagedByLabel: "Helm"})
	crd.SetAnnotations(map[string]string{
		crdHelmReleaseNameAnnotation: releaseName,
		crdHelmReleaseNSAnnotation:   releaseNamespace,
	})
	return crd
}

func ssaOwnedCRD(name, group string, fields ...metav1.ManagedFieldsEntry) unstructured.Unstructured {
	return crdOwnershipObject(name, group, fields...)
}

func crdOwnershipObject(name, group string, fields ...metav1.ManagedFieldsEntry) unstructured.Unstructured {
	crd := unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apiextensions.k8s.io/v1",
		"kind":       "CustomResourceDefinition",
		"metadata":   map[string]any{"name": name},
		"spec":       map[string]any{"group": group},
	}}
	crd.SetManagedFields(fields)
	return crd
}

func managedFields(manager string, ownsSpec bool) metav1.ManagedFieldsEntry {
	raw := []byte(`{"f:metadata":{}}`)
	if ownsSpec {
		raw = []byte(`{"f:spec":{}}`)
	}
	return metav1.ManagedFieldsEntry{
		Manager:    manager,
		Operation:  metav1.ManagedFieldsOperationApply,
		APIVersion: "apiextensions.k8s.io/v1",
		FieldsType: "FieldsV1",
		FieldsV1:   &metav1.FieldsV1{Raw: raw},
	}
}
