package preflight

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

const (
	crdInstallerFieldManager     = "wandb-crd-installer"
	helmManagedByLabel           = "app.kubernetes.io/managed-by"
	crdHelmReleaseNameAnnotation = "meta.helm.sh/release-name"
	crdHelmReleaseNSAnnotation   = "meta.helm.sh/release-namespace"
)

var customResourceDefinitionListGVK = schema.GroupVersionKind{
	Group: "apiextensions.k8s.io", Version: "v1", Kind: "CustomResourceDefinitionList",
}

type crdOwnershipMode string

const (
	crdOwnershipHelm crdOwnershipMode = "helm"
	crdOwnershipSSA  crdOwnershipMode = "ssa"
)

type bundledCRDGroup struct {
	component string
	apiGroups []string
	enabled   bool
	mode      crdOwnershipMode
}

// RunCRDOwnershipConflictCheck verifies that enabled bundled operators can
// install or update their CRDs without competing with another release or field manager.
func RunCRDOwnershipConflictCheck(
	ctx context.Context,
	_ *apiv2.WeightsAndBiasesSpec,
	env Env,
) Result {
	if env.OptionalComponents == nil {
		return NewResult(CRDOwnershipConflictCheck, OutcomeSkipped,
			"effective bundled-operator Helm settings are not available")
	}

	groups := selectedBundledCRDGroups(*env.OptionalComponents)
	if len(groups) == 0 {
		return NewResult(CRDOwnershipConflictCheck, OutcomePass,
			"all bundled operators are disabled; no bundled CRDs will be installed")
	}
	if env.Reader == nil {
		return NewResult(CRDOwnershipConflictCheck, OutcomeSkipped, "cluster reads are not available")
	}
	crds := &unstructured.UnstructuredList{}
	crds.SetGroupVersionKind(customResourceDefinitionListGVK)
	if err := env.Reader.List(ctx, crds); err != nil {
		return NewResult(CRDOwnershipConflictCheck, OutcomeUnknown,
			fmt.Sprintf("list CustomResourceDefinitions: %v", err))
	}

	groupByAPI := map[string]bundledCRDGroup{}
	for _, group := range groups {
		for _, apiGroup := range group.apiGroups {
			groupByAPI[apiGroup] = group
		}
	}

	checked := 0
	var conflicts []string
	for index := range crds.Items {
		crd := &crds.Items[index]
		apiGroup, found, err := unstructured.NestedString(crd.Object, "spec", "group")
		if err != nil {
			return NewResult(CRDOwnershipConflictCheck, OutcomeUnknown,
				fmt.Sprintf("read spec.group from CustomResourceDefinition %q: %v", crd.GetName(), err))
		}
		group, selected := groupByAPI[apiGroup]
		if !found || !selected {
			continue
		}
		if group.mode == crdOwnershipHelm && !hasHelmReleaseIdentity(env.HelmApplyMode) {
			return NewResult(CRDOwnershipConflictCheck, OutcomeSkipped,
				fmt.Sprintf("operator Helm release name and namespace are required to validate ownership of pre-existing CRD %s",
					crd.GetName()))
		}
		checked++
		if conflict := bundledCRDOwnershipConflict(crd, group, env.HelmApplyMode); conflict != "" {
			conflicts = append(conflicts, conflict)
		}
	}

	sort.Strings(conflicts)
	if len(conflicts) > 0 {
		return NewResult(CRDOwnershipConflictCheck, OutcomeFail, strings.Join(conflicts, "; "))
	}
	if checked == 0 {
		return NewResult(CRDOwnershipConflictCheck, OutcomePass,
			"no pre-existing CRDs were found for the enabled bundled operators")
	}
	return NewResult(CRDOwnershipConflictCheck, OutcomePass,
		fmt.Sprintf("%d pre-existing bundled-operator CRDs have compatible ownership", checked))
}

func selectedBundledCRDGroups(config OptionalComponentConfig) []bundledCRDGroup {
	groups := []bundledCRDGroup{
		{component: "moco", apiGroups: []string{"moco.cybozu.com"}, enabled: config.MOCOEnabled, mode: crdOwnershipHelm},
		{component: "redis-operator", apiGroups: []string{"redis.redis.opstreelabs.in"}, enabled: config.RedisOperatorEnabled, mode: crdOwnershipSSA},
		{component: "seaweedfs-operator", apiGroups: []string{"seaweed.seaweedfs.com"}, enabled: config.SeaweedFSOperatorEnabled, mode: crdOwnershipHelm},
		{component: "altinity-clickhouse-operator", apiGroups: []string{"clickhouse.altinity.com", "clickhouse-keeper.altinity.com"}, enabled: config.AltinityClickHouseOperatorEnabled, mode: crdOwnershipSSA},
	}
	selected := groups[:0]
	for _, group := range groups {
		if group.enabled {
			selected = append(selected, group)
		}
	}
	return selected
}

func hasHelmReleaseIdentity(config *HelmApplyModeContext) bool {
	return config != nil && config.ReleaseName != "" && config.ReleaseNamespace != ""
}

func bundledCRDOwnershipConflict(
	crd *unstructured.Unstructured,
	group bundledCRDGroup,
	release *HelmApplyModeContext,
) string {
	switch group.mode {
	case crdOwnershipHelm:
		if conflict := helmCRDOwnershipConflict(crd, group.component, release); conflict != "" {
			return conflict
		}
	case crdOwnershipSSA:
		if conflict := ssaCRDOwnershipConflict(crd, group.component); conflict != "" {
			return conflict
		}
	}

	allowedManagers := map[string]bool{"cainjector": true, "kube-apiserver": true}
	if group.mode == crdOwnershipHelm {
		allowedManagers["helm"] = true
	} else {
		allowedManagers[crdInstallerFieldManager] = true
	}
	if managers := foreignSpecManagers(crd.GetManagedFields(), allowedManagers); len(managers) > 0 {
		return fmt.Sprintf("CRD %s has competing spec field manager(s) %s; reconcile ownership or disable %s",
			crd.GetName(), strings.Join(managers, ", "), group.component)
	}
	return ""
}

func helmCRDOwnershipConflict(
	crd *unstructured.Unstructured,
	component string,
	release *HelmApplyModeContext,
) string {
	labels := crd.GetLabels()
	annotations := crd.GetAnnotations()
	managedBy := labels[helmManagedByLabel]
	releaseName := annotations[crdHelmReleaseNameAnnotation]
	releaseNamespace := annotations[crdHelmReleaseNSAnnotation]
	if managedBy == "Helm" && releaseName == release.ReleaseName && releaseNamespace == release.ReleaseNamespace {
		return ""
	}
	owner := "unowned"
	if managedBy != "" || releaseName != "" || releaseNamespace != "" {
		owner = fmt.Sprintf("managed-by=%q release=%q namespace=%q", managedBy, releaseName, releaseNamespace)
	}
	return fmt.Sprintf("CRD %s is %s, not owned by Helm release %s/%s; adopt or remove it, or disable %s",
		crd.GetName(), owner, release.ReleaseNamespace, release.ReleaseName, component)
}

func ssaCRDOwnershipConflict(crd *unstructured.Unstructured, component string) string {
	managers := managedFieldManagers(crd.GetManagedFields())
	if managers[crdInstallerFieldManager] {
		return ""
	}
	owner := "no field manager"
	if len(managers) > 0 {
		names := make([]string, 0, len(managers))
		for manager := range managers {
			names = append(names, manager)
		}
		sort.Strings(names)
		owner = "field manager(s) " + strings.Join(names, ", ")
	}
	return fmt.Sprintf("CRD %s is owned by %s, not %s; reconcile ownership or disable %s",
		crd.GetName(), owner, crdInstallerFieldManager, component)
}

func managedFieldManagers(fields []metav1.ManagedFieldsEntry) map[string]bool {
	managers := make(map[string]bool, len(fields))
	for _, field := range fields {
		if field.Manager != "" {
			managers[field.Manager] = true
		}
	}
	return managers
}

func foreignSpecManagers(fields []metav1.ManagedFieldsEntry, allowed map[string]bool) []string {
	managerSet := map[string]bool{}
	for _, field := range fields {
		if field.Manager == "" || allowed[field.Manager] || !managedFieldsOwnSpec(field.FieldsV1) {
			continue
		}
		managerSet[field.Manager] = true
	}
	managers := make([]string, 0, len(managerSet))
	for manager := range managerSet {
		managers = append(managers, manager)
	}
	sort.Strings(managers)
	return managers
}

func managedFieldsOwnSpec(fields *metav1.FieldsV1) bool {
	if fields == nil || len(fields.Raw) == 0 {
		return false
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(fields.Raw, &object); err != nil {
		return true
	}
	_, ownsSpec := object["f:spec"]
	return ownsSpec
}
