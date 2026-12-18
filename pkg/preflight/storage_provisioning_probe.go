package preflight

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	apiv2 "github.com/wandb/operator/api/v2"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	storageProvisioningProbeDefaultAnnotation     = "storageclass.kubernetes.io/is-default-class"
	storageProvisioningProbeBetaDefaultAnnotation = "storageclass.beta.kubernetes.io/is-default-class"
)

var (
	storageProvisioningProbeTimeout      = 3 * time.Minute
	storageProvisioningProbePollInterval = 2 * time.Second
)

// RunStorageProvisioningProbeCheck proves that the cluster's default StorageClass can bind a PVC in the W&B
// namespace. WaitForFirstConsumer classes additionally get a temporary consumer Pod so the scheduler can choose
// topology before the provisioner creates the volume.
func RunStorageProvisioningProbeCheck(
	ctx context.Context,
	spec *apiv2.WeightsAndBiasesSpec,
	env Env,
) Result {
	if env.Client == nil {
		return NewResult(StorageProvisioningProbeCheck, OutcomeSkipped,
			"creating storage probe resources is not enabled")
	}
	if !usesManagedStorage(spec) {
		return NewResult(StorageProvisioningProbeCheck, OutcomeSkipped,
			"no managed storage backend is selected")
	}

	storageClasses := &storagev1.StorageClassList{}
	if err := env.Client.List(ctx, storageClasses); err != nil {
		return NewResult(StorageProvisioningProbeCheck, OutcomeUnknown,
			fmt.Sprintf("list StorageClasses: %v", err))
	}
	defaults := storageProvisioningProbeDefaultClasses(storageClasses.Items)
	switch len(defaults) {
	case 0:
		return NewResult(StorageProvisioningProbeCheck, OutcomeFail,
			"no default StorageClass exists; configure one before installing managed storage")
	case 1:
		// Continue below.
	default:
		names := make([]string, 0, len(defaults))
		for _, storageClass := range defaults {
			names = append(names, storageClass.Name)
		}
		sort.Strings(names)
		return NewResult(StorageProvisioningProbeCheck, OutcomeFail,
			fmt.Sprintf("multiple default StorageClasses exist (%s); leave exactly one default before installing managed storage",
				strings.Join(names, ", ")))
	}

	storageClass := defaults[0]
	bindingMode := storagev1.VolumeBindingImmediate
	if storageClass.VolumeBindingMode != nil {
		bindingMode = *storageClass.VolumeBindingMode
	}
	if bindingMode != storagev1.VolumeBindingImmediate && bindingMode != storagev1.VolumeBindingWaitForFirstConsumer {
		return NewResult(StorageProvisioningProbeCheck, OutcomeFail,
			fmt.Sprintf("StorageClass %q has unsupported volumeBindingMode %q", storageClass.Name, bindingMode))
	}

	probeStorageClass := storageProvisioningProbeClass(storageClass)
	if err := env.Client.Create(ctx, probeStorageClass); err != nil {
		if apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err) {
			return NewResult(StorageProvisioningProbeCheck, OutcomeSkipped,
				fmt.Sprintf("cannot safely isolate the provisioning probe for StorageClass %q: permission to create a temporary StorageClass is required",
					storageClass.Name))
		}
		return NewResult(StorageProvisioningProbeCheck, OutcomeUnknown,
			fmt.Sprintf("create isolated probe StorageClass for %q: %v", storageClass.Name, err))
	}
	defer deleteStorageProvisioningProbeObject(env.Client, probeStorageClass)

	pvc := storageProvisioningProbePVC(env.Namespace, probeStorageClass.Name)
	if err := env.Client.Create(ctx, pvc); err != nil {
		return NewResult(StorageProvisioningProbeCheck, OutcomeUnknown,
			fmt.Sprintf("create probe PVC in namespace %q: %v", env.Namespace, err))
	}
	defer deleteStorageProvisioningProbeObject(env.Client, pvc)

	consumerCreated := false
	if bindingMode == storagev1.VolumeBindingWaitForFirstConsumer {
		consumer := storageProvisioningProbeConsumer(env.Namespace, pvc.Name)
		if err := env.Client.Create(ctx, consumer); err != nil {
			return NewResult(StorageProvisioningProbeCheck, OutcomeUnknown,
				fmt.Sprintf("create consumer Pod for WaitForFirstConsumer PVC %s/%s: %v",
					env.Namespace, pvc.Name, err))
		}
		consumerCreated = true
		// Registered after the PVC cleanup so defers delete the consumer first.
		defer deleteStorageProvisioningProbeObject(env.Client, consumer)
	}

	probeCtx, cancel := context.WithTimeout(ctx, storageProvisioningProbeTimeout)
	defer cancel()
	key := client.ObjectKeyFromObject(pvc)
	err := wait.PollUntilContextCancel(probeCtx, storageProvisioningProbePollInterval, true,
		func(ctx context.Context) (bool, error) {
			current := &corev1.PersistentVolumeClaim{}
			if err := env.Client.Get(ctx, key, current); err != nil {
				return false, err
			}
			pvc.Status = current.Status
			pvc.Spec.VolumeName = current.Spec.VolumeName
			return current.Status.Phase == corev1.ClaimBound && current.Spec.VolumeName != "" ||
				current.Status.Phase == corev1.ClaimLost, nil
		})

	if pvc.Status.Phase == corev1.ClaimLost {
		return NewResult(StorageProvisioningProbeCheck, OutcomeFail,
			fmt.Sprintf("probe PVC %s/%s entered Lost phase using StorageClass %q",
				env.Namespace, pvc.Name, storageClass.Name))
	}
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			consumerDetail := ""
			if consumerCreated {
				consumerDetail = "; a consumer Pod was created for WaitForFirstConsumer scheduling"
			}
			return NewResult(StorageProvisioningProbeCheck, OutcomeFail,
				fmt.Sprintf("probe PVC %s/%s did not bind within %s using StorageClass %q%s; verify the CSI provisioner and available storage capacity",
					env.Namespace, pvc.Name, storageProvisioningProbeTimeout, storageClass.Name, consumerDetail))
		}
		return NewResult(StorageProvisioningProbeCheck, OutcomeUnknown,
			fmt.Sprintf("observe probe PVC %s/%s: %v", env.Namespace, pvc.Name, err))
	}

	modeDetail := ""
	if consumerCreated {
		modeDetail = " with a temporary consumer Pod"
	}
	return NewResult(StorageProvisioningProbeCheck, OutcomePass,
		fmt.Sprintf("StorageClass %q provisioned volume %q for PVC %s/%s%s",
			storageClass.Name, pvc.Spec.VolumeName, env.Namespace, pvc.Name, modeDetail))
}

func storageProvisioningProbeClass(source storagev1.StorageClass) *storagev1.StorageClass {
	return &storagev1.StorageClass{
		ObjectMeta: metav1.ObjectMeta{
			GenerateName: "wandb-preflight-storage-",
			Labels: map[string]string{
				"app.kubernetes.io/managed-by": probeManagedByLabel,
				"preflight.wandb.com/check":    StorageProvisioningProbeCheck,
			},
		},
		Provisioner:          source.Provisioner,
		Parameters:           source.Parameters,
		ReclaimPolicy:        ptr.To(corev1.PersistentVolumeReclaimDelete),
		MountOptions:         source.MountOptions,
		AllowVolumeExpansion: source.AllowVolumeExpansion,
		VolumeBindingMode:    source.VolumeBindingMode,
		AllowedTopologies:    source.AllowedTopologies,
	}
}

func storageProvisioningProbeDefaultClasses(classes []storagev1.StorageClass) []storagev1.StorageClass {
	defaults := make([]storagev1.StorageClass, 0, 1)
	for _, storageClass := range classes {
		if storageClass.Annotations[storageProvisioningProbeDefaultAnnotation] == "true" ||
			storageClass.Annotations[storageProvisioningProbeBetaDefaultAnnotation] == "true" {
			defaults = append(defaults, storageClass)
		}
	}
	return defaults
}

func storageProvisioningProbePVC(namespace, storageClass string) *corev1.PersistentVolumeClaim {
	return &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			GenerateName: "wandb-preflight-storage-",
			Namespace:    namespace,
			Labels: map[string]string{
				"app.kubernetes.io/managed-by": probeManagedByLabel,
				"preflight.wandb.com/check":    StorageProvisioningProbeCheck,
			},
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			StorageClassName: ptr.To(storageClass),
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Mi")},
			},
		},
	}
}

func storageProvisioningProbeConsumer(namespace, claimName string) *corev1.Pod {
	pod := newProbePod(namespace, StorageProvisioningProbeCheck, []string{"sh", "-c", "sleep 300"}, nil)
	pod.Spec.ActiveDeadlineSeconds = ptr.To(int64(storageProvisioningProbeTimeout / time.Second))
	pod.Spec.Volumes = []corev1.Volume{{
		Name: "probe-storage",
		VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
			ClaimName: claimName,
		}},
	}}
	pod.Spec.Containers[0].VolumeMounts = []corev1.VolumeMount{{Name: "probe-storage", MountPath: "/data"}}
	return pod
}

func deleteStorageProvisioningProbeObject(c client.Client, object client.Object) {
	deleteCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.Delete(deleteCtx, object, client.GracePeriodSeconds(0)); err != nil && !apierrors.IsNotFound(err) {
		// Cleanup is best-effort. Objects are labeled so an interrupted run can be cleaned up explicitly.
		return
	}
}
