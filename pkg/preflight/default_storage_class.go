package preflight

import (
	"context"
	"fmt"
	"sort"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/pkg/wandb/sizing"
	storagev1 "k8s.io/api/storage/v1"
)

const (
	defaultStorageClassAnnotation     = "storageclass.kubernetes.io/is-default-class"
	betaDefaultStorageClassAnnotation = "storageclass.beta.kubernetes.io/is-default-class"
)

// RunDefaultStorageClassCheck verifies that PVC-backed managed infrastructure has an unambiguous cluster default.
func RunDefaultStorageClassCheck(ctx context.Context, spec *apiv2.WeightsAndBiasesSpec, env Env) Result {
	if !usesManagedStorage(spec) {
		return NewResult(DefaultStorageClassCheck, OutcomeSkipped,
			"no managed infrastructure requires the cluster default StorageClass")
	}
	if env.Reader == nil {
		return NewResult(DefaultStorageClassCheck, OutcomeSkipped, "cluster reads are not available")
	}

	classes := &storagev1.StorageClassList{}
	if err := env.Reader.List(ctx, classes); err != nil {
		return NewResult(DefaultStorageClassCheck, OutcomeUnknown, fmt.Sprintf("list StorageClasses: %v", err))
	}

	defaults := make([]storagev1.StorageClass, 0, len(classes.Items))
	for _, class := range classes.Items {
		if isDefaultStorageClass(class) {
			defaults = append(defaults, class)
		}
	}
	sort.Slice(defaults, func(i, j int) bool { return defaults[i].Name < defaults[j].Name })

	switch len(defaults) {
	case 0:
		return NewResult(DefaultStorageClassCheck, OutcomeFail,
			"managed infrastructure requires a default StorageClass; annotate one with "+
				defaultStorageClassAnnotation+`="true"`)
	case 1:
		return NewResult(DefaultStorageClassCheck, OutcomePass, storageClassSummary(defaults[0]))
	default:
		names := make([]string, len(defaults))
		waitForConsumer := false
		for i := range defaults {
			names[i] = defaults[i].Name
			waitForConsumer = waitForConsumer || storageClassBindingMode(defaults[i]) == storagev1.VolumeBindingWaitForFirstConsumer
		}
		message := fmt.Sprintf("warning: multiple default StorageClasses found (%s); PVC class selection is ambiguous; remove the default annotation from all but one class",
			strings.Join(names, ", "))
		if waitForConsumer {
			message += "; at least one class uses WaitForFirstConsumer, so volume binding waits for a consumer Pod"
		}
		return NewResult(DefaultStorageClassCheck, OutcomePass, message)
	}
}

func usesManagedStorage(spec *apiv2.WeightsAndBiasesSpec) bool {
	if spec == nil {
		return false
	}
	effective := &apiv2.WeightsAndBiases{Spec: *spec.DeepCopy()}
	sizing.ApplyManagedBackendDefaults(effective)
	spec = &effective.Spec
	if len(spec.MySQL) == 0 || len(spec.Redis) == 0 || len(spec.ObjectStore) == 0 || len(spec.ClickHouse) == 0 {
		return true
	}
	for _, instance := range spec.MySQL {
		if instance.ExternalMysql == nil {
			return true
		}
	}
	for _, instance := range spec.Redis {
		if instance.ExternalRedis == nil {
			return true
		}
	}
	for _, instance := range spec.ObjectStore {
		if instance.ExternalObjectStore == nil {
			return true
		}
	}
	for _, instance := range spec.ClickHouse {
		if instance.ExternalClickHouse == nil {
			return true
		}
	}
	return spec.Kafka.ManagedKafka != nil
}

func isDefaultStorageClass(class storagev1.StorageClass) bool {
	return class.Annotations[defaultStorageClassAnnotation] == "true" ||
		class.Annotations[betaDefaultStorageClassAnnotation] == "true"
}

func storageClassSummary(class storagev1.StorageClass) string {
	mode := storageClassBindingMode(class)
	if mode == storagev1.VolumeBindingWaitForFirstConsumer {
		return fmt.Sprintf("default StorageClass %q uses provisioner %q and WaitForFirstConsumer; volume binding waits for a consumer Pod",
			class.Name, class.Provisioner)
	}
	return fmt.Sprintf("default StorageClass %q uses provisioner %q and %s volume binding",
		class.Name, class.Provisioner, mode)
}

func storageClassBindingMode(class storagev1.StorageClass) storagev1.VolumeBindingMode {
	if class.VolumeBindingMode == nil {
		return storagev1.VolumeBindingImmediate
	}
	return *class.VolumeBindingMode
}
