package moco

import (
	"errors"

	mocov1beta2 "github.com/cybozu-go/moco/api/v1beta2"
	mococonstants "github.com/cybozu-go/moco/pkg/constants"
	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/pkg/utils"
	"github.com/wandb/operator/pkg/wandb/manifest"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	"k8s.io/utils/ptr"
)

const (
	MysqlModuleName = "moco"

	// Moco names the resulting PVCs "<dataVolumeName>-<cluster.PrefixedName()>-<ordinal>"
	// (= "<dataVolumeName>-moco-<cluster>-<n>"). Claim checks and purge rely on this.
	dataVolumeName = mococonstants.MySQLDataVolumeName

	// TODO: remove this hardcoded default once all supported manifest versions
	// supply mysql.<instance>.images.mysql.
	defaultMocoMySQLImage = "ghcr.io/cybozu-go/moco/mysql:8.4.8"
)

func MocoMySQLImage(img manifest.ImageRef, globalImageRegistry string) string {
	if img.Repository == "" {
		img = manifest.ImageRef{Repository: defaultMocoMySQLImage}
	}
	return img.GetImage(globalImageRegistry)
}

const (
	mocoMySQLRunAsUser  int64 = mococonstants.ContainerUID
	mocoMySQLRunAsGroup int64 = mococonstants.ContainerGID
	mocoMySQLFSGroup    int64 = mococonstants.ContainerGID

	mocoMySQLCapabilityAll corev1.Capability = "ALL"
)

func ToMocoMySQLClusterSpec(
	db *apiv2.MySQLInstance,
	scheme *runtime.Scheme,
) (*mocov1beta2.MySQLCluster, *corev1.ConfigMap, error) {
	spec := db.Spec.Managed
	if spec == nil || db.Spec.Images["mysql"] == "" {
		return nil, nil, errors.New("managed MySQL requires a resolved spec and image")
	}

	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      MyCnfConfigMapName(db.Name),
			Namespace: db.Namespace,
			Labels:    InstanceLabels(db),
		},
		Data: map[string]string{
			"sync_binlog":                    "1",
			"innodb_flush_log_at_trx_commit": "1",
			"local_infile":                   "ON",
		},
	}
	cluster := &mocov1beta2.MySQLCluster{
		ObjectMeta: metav1.ObjectMeta{
			Name:      db.Name,
			Namespace: db.Namespace,
			Labels:    InstanceLabels(db),
		},
		Spec: mocov1beta2.MySQLClusterSpec{
			Replicas:           spec.Replicas,
			MySQLConfigMapName: ptr.To(cm.Name),
			PodTemplate: mocov1beta2.PodTemplateSpec{
				Spec:                buildMocoPodSpec(spec.Config.Resources, db.Spec.Images["mysql"], db.Spec.ImagePullSecrets),
				OverwriteContainers: mocoOverwriteContainers(),
			},
			VolumeClaimTemplates: []mocov1beta2.PersistentVolumeClaim{
				{
					ObjectMeta: mocov1beta2.ObjectMeta{Name: dataVolumeName},
					Spec:       buildPVCSpec(spec.StorageSize),
				},
			},
		},
	}

	// A non-empty Collectors list makes MOCO inject the mysqld_exporter sidecar.
	if spec.Telemetry.Enabled {
		cluster.Spec.Collectors = []string{"engine_innodb_status", "info_schema.innodb_metrics"}
	}

	if err := common.SetInstanceController(db, scheme, cluster, cm); err != nil {
		return nil, nil, err
	}
	return cluster, cm, nil
}

func buildMocoPodSpec(resources corev1.ResourceRequirements, image string, pullSecrets []corev1.LocalObjectReference) mocov1beta2.PodSpecApplyConfiguration {
	container := corev1ac.Container().
		WithName("mysqld").
		WithImage(image).
		WithSecurityContext(mocoContainerSecurityContext())

	if resources.Requests != nil || resources.Limits != nil {
		container = container.WithResources(
			corev1ac.ResourceRequirements().
				WithRequests(resources.Requests).
				WithLimits(resources.Limits),
		)
	}

	podSpec := corev1ac.PodSpec().
		WithSecurityContext(mocoPodSecurityContext()).
		WithContainers(container)
	for _, s := range pullSecrets {
		podSpec = podSpec.WithImagePullSecrets(corev1ac.LocalObjectReference().WithName(s.Name))
	}
	return mocov1beta2.PodSpecApplyConfiguration(*podSpec)
}

func mocoPodSecurityContext() *corev1ac.PodSecurityContextApplyConfiguration {
	securityContext := corev1ac.PodSecurityContext().
		WithRunAsNonRoot(true).
		WithSeccompProfile(corev1ac.SeccompProfile().
			WithType(corev1.SeccompProfileTypeRuntimeDefault))
	if !utils.IsOpenShift() {
		securityContext = securityContext.
			WithRunAsUser(mocoMySQLRunAsUser).
			WithRunAsGroup(mocoMySQLRunAsGroup).
			WithFSGroup(mocoMySQLFSGroup).
			WithFSGroupChangePolicy(corev1.FSGroupChangeOnRootMismatch)
	}
	return securityContext
}

func mocoContainerSecurityContext() *corev1ac.SecurityContextApplyConfiguration {
	securityContext := corev1ac.SecurityContext().
		WithRunAsNonRoot(true).
		WithAllowPrivilegeEscalation(false).
		WithReadOnlyRootFilesystem(true).
		WithCapabilities(corev1ac.Capabilities().WithDrop(mocoMySQLCapabilityAll)).
		WithSeccompProfile(corev1ac.SeccompProfile().
			WithType(corev1.SeccompProfileTypeRuntimeDefault))
	if !utils.IsOpenShift() {
		securityContext = securityContext.
			WithRunAsUser(mocoMySQLRunAsUser).
			WithRunAsGroup(mocoMySQLRunAsGroup)
	}
	return securityContext
}

// The pinned MOCO chart 0.26.0/controller 0.36.0 supports the copy init
// container override. Our Go API dependency predates its named constant.
const mocoCopyInitContainerName mocov1beta2.OverwriteableContainerName = mococonstants.CopyInitContainerName

func mocoOverwriteContainers() []mocov1beta2.OverwriteContainer {
	securityContext := (*mocov1beta2.SecurityContextApplyConfiguration)(mocoContainerSecurityContext())
	return []mocov1beta2.OverwriteContainer{
		{
			Name:            mocoCopyInitContainerName,
			SecurityContext: securityContext.DeepCopy(),
		},
		{
			Name:            mocov1beta2.AgentContainerName,
			SecurityContext: securityContext.DeepCopy(),
		},
		{
			Name:            mocov1beta2.InitContainerName,
			SecurityContext: securityContext.DeepCopy(),
		},
		{
			Name:            mocov1beta2.SlowQueryLogAgentContainerName,
			SecurityContext: securityContext.DeepCopy(),
		},
		{
			Name:            mocov1beta2.ExporterContainerName,
			SecurityContext: securityContext.DeepCopy(),
		},
	}
}

func buildPVCSpec(storageSize string) mocov1beta2.PersistentVolumeClaimSpecApplyConfiguration {
	quantity, _ := resource.ParseQuantity(storageSize)
	pvcSpec := corev1ac.PersistentVolumeClaimSpec().
		WithAccessModes(corev1.ReadWriteOnce).
		WithResources(
			corev1ac.VolumeResourceRequirements().
				WithRequests(corev1.ResourceList{
					corev1.ResourceStorage: quantity,
				}),
		)
	return mocov1beta2.PersistentVolumeClaimSpecApplyConfiguration(*pvcSpec)
}

func InstanceLabels(db *apiv2.MySQLInstance) map[string]string {
	return common.InstanceLabels(db.Spec.InstanceInputs, MysqlModuleName)
}

// A generic selector can match an unrelated volume with a MOCO-style name.
func IsClusterSelector(selector *metav1.LabelSelector, name string) bool {
	return selector != nil &&
		selector.MatchLabels[mococonstants.LabelAppName] == mococonstants.AppNameMySQL &&
		selector.MatchLabels[mococonstants.LabelAppInstance] == name &&
		selector.MatchLabels[mococonstants.LabelAppCreatedBy] == mococonstants.AppCreator
}
