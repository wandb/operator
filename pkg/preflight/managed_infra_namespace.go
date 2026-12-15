package preflight

import (
	"context"
	"fmt"
	"sort"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
)

// RunManagedInfraNamespaceCheck verifies that explicitly separated managed
// infrastructure namespaces exist and are visible to an isolated operator cache.
func RunManagedInfraNamespaceCheck(ctx context.Context, spec *apiv2.WeightsAndBiasesSpec, env Env) Result {
	references := managedInfraNamespaceReferences(spec, env.Namespace)
	if len(references) == 0 {
		return NewResult(ManagedInfraNamespaceCheck, OutcomeSkipped,
			"no managed infrastructure uses a namespace outside the W&B CR namespace")
	}
	if env.Reader == nil {
		return NewResult(ManagedInfraNamespaceCheck, OutcomeSkipped, "cluster reads are not available")
	}

	namespaces := make([]string, 0, len(references))
	for namespace := range references {
		namespaces = append(namespaces, namespace)
	}
	sort.Strings(namespaces)

	missing := make([]string, 0)
	for _, namespace := range namespaces {
		if err := env.Reader.Get(ctx, types.NamespacedName{Name: namespace}, &corev1.Namespace{}); err != nil {
			if apierrors.IsNotFound(err) {
				missing = append(missing, namespaceReferenceSummary(namespace, references[namespace]))
				continue
			}
			return NewResult(ManagedInfraNamespaceCheck, OutcomeUnknown,
				fmt.Sprintf("read namespace %q: %v", namespace, err))
		}
	}

	unwatched := namespacesOutsideIsolationScope(namespaces, env.IsolationNamespaces)
	if len(missing) > 0 || len(unwatched) > 0 {
		problems := make([]string, 0, 2)
		if len(missing) > 0 {
			problems = append(problems, "create the missing managed-infrastructure namespace(s): "+strings.Join(missing, "; "))
		}
		if len(unwatched) > 0 {
			problems = append(problems, "--isolation-namespaces must include: "+strings.Join(unwatched, ", "))
		}
		return NewResult(ManagedInfraNamespaceCheck, OutcomeFail, strings.Join(problems, "; "))
	}

	message := "custom managed-infrastructure namespaces exist: " + strings.Join(namespaces, ", ")
	if len(env.IsolationNamespaces) > 0 {
		message += "; all are included in --isolation-namespaces"
	} else {
		message += "; the operator namespace watch is unrestricted"
	}
	return NewResult(ManagedInfraNamespaceCheck, OutcomePass, message)
}

func managedInfraNamespaceReferences(spec *apiv2.WeightsAndBiasesSpec, crNamespace string) map[string][]string {
	references := map[string][]string{}
	if spec == nil {
		return references
	}

	for name, instance := range spec.MySQL {
		if managed := instance.ManagedMysql; managed != nil {
			addManagedInfraNamespaceReference(references, managed.Namespace, crNamespace,
				fmt.Sprintf("spec.mysql.%s.managedMysql.namespace", name))
		}
	}
	for name, instance := range spec.Redis {
		if managed := instance.ManagedRedis; managed != nil {
			addManagedInfraNamespaceReference(references, managed.Namespace, crNamespace,
				fmt.Sprintf("spec.redis.%s.managedRedis.namespace", name))
		}
	}
	for name, instance := range spec.ObjectStore {
		if managed := instance.ManagedObjectStore; managed != nil {
			addManagedInfraNamespaceReference(references, managed.Namespace, crNamespace,
				fmt.Sprintf("spec.objectStore.%s.managedObjectStore.namespace", name))
		}
	}
	for name, instance := range spec.ClickHouse {
		if managed := instance.ManagedClickHouse; managed != nil {
			addManagedInfraNamespaceReference(references, managed.Namespace, crNamespace,
				fmt.Sprintf("spec.clickhouse.%s.managedClickhouse.namespace", name))
		}
	}
	if managed := spec.Kafka.ManagedKafka; managed != nil {
		addManagedInfraNamespaceReference(references, managed.Namespace, crNamespace,
			"spec.kafka.managedKafka.namespace")
	}

	for namespace := range references {
		sort.Strings(references[namespace])
	}
	return references
}

func addManagedInfraNamespaceReference(references map[string][]string, namespace, crNamespace, fieldPath string) {
	if namespace == "" || namespace == crNamespace {
		return
	}
	references[namespace] = append(references[namespace], fieldPath)
}

func namespacesOutsideIsolationScope(namespaces, isolationNamespaces []string) []string {
	if len(isolationNamespaces) == 0 {
		return nil
	}
	watched := make(map[string]struct{}, len(isolationNamespaces))
	for _, namespace := range isolationNamespaces {
		watched[namespace] = struct{}{}
	}

	unwatched := make([]string, 0)
	for _, namespace := range namespaces {
		if _, ok := watched[namespace]; !ok {
			unwatched = append(unwatched, namespace)
		}
	}
	return unwatched
}

func namespaceReferenceSummary(namespace string, fieldPaths []string) string {
	return fmt.Sprintf("%s (referenced by %s)", namespace, strings.Join(fieldPaths, ", "))
}
