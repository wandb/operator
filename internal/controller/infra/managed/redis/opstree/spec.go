package opstree

import (
	"cmp"
	"context"
	"fmt"

	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/logx"
	"github.com/wandb/operator/pkg/utils"
	rediscommon "github.com/wandb/operator/pkg/vendored/redis-operator/common/v1beta2"
	redisv1beta2 "github.com/wandb/operator/pkg/vendored/redis-operator/redis/v1beta2"
	redisreplicationv1beta2 "github.com/wandb/operator/pkg/vendored/redis-operator/redisreplication/v1beta2"
	redissentinelv1beta2 "github.com/wandb/operator/pkg/vendored/redis-operator/redissentinel/v1beta2"
	"github.com/wandb/operator/pkg/wandb/manifest"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
)

const (
	RedisModuleName = "redis"
	sentinelCount   = 3
	replicaCount    = 3
)

const (
	DefaultSentinelGroup     = "gorilla"
	DefaultRedisExporterPort = 9121

	defaultRedisStandaloneImage  = "quay.io/opstree/redis:v7.0.15"
	defaultRedisReplicationImage = "quay.io/opstree/redis:v7.0.15"
	defaultRedisSentinelImage    = "quay.io/opstree/redis-sentinel:v7.0.12"
	defaultRedisExporterImage    = "quay.io/opstree/redis-exporter:v1.44.0"
)

func RedisStandaloneImage(img manifest.ImageRef, globalImageRegistry string) string {
	if out := img.GetImage(globalImageRegistry); out != "" {
		return out
	}
	return defaultRedisStandaloneImage
}

func RedisReplicationImage(img manifest.ImageRef, globalImageRegistry string) string {
	if out := img.GetImage(globalImageRegistry); out != "" {
		return out
	}
	return defaultRedisReplicationImage
}

func RedisSentinelImage(img manifest.ImageRef, globalImageRegistry string) string {
	if out := img.GetImage(globalImageRegistry); out != "" {
		return out
	}
	return defaultRedisSentinelImage
}

func DefaultRedisExporterImage(img manifest.ImageRef, globalImageRegistry string) string {
	if out := img.GetImage(globalImageRegistry); out != "" {
		return out
	}
	return defaultRedisExporterImage
}

const (
	redisRunAsUser  int64 = 1000
	redisRunAsGroup int64 = 1000
	redisFSGroup    int64 = 1000

	redisWritableTmpVolumeName = "redis-tmp"
	redisWritableTmpMountPath  = "/tmp"
	redisSentinelRunVolumeName = "redis-sentinel-run"
	redisSentinelRunMountPath  = "/var/run"

	redisCapabilityAll corev1.Capability = "ALL"
)

func ResolveImages(images map[string]manifest.ImageRef, registry string) map[string]string {
	return map[string]string{
		"standalone":  RedisStandaloneImage(images["standalone"], registry),
		"replication": RedisReplicationImage(images["replication"], registry),
		"sentinel":    RedisSentinelImage(images["sentinel"], registry),
		"exporter":    DefaultRedisExporterImage(images["exporter"], registry),
	}
}

func pullSecretsPtr(instance *apiv2.RedisInstance) *[]corev1.LocalObjectReference {
	if len(instance.Spec.ImagePullSecrets) == 0 {
		return nil
	}
	return &instance.Spec.ImagePullSecrets
}

func ClaimRetention() *appsv1.StatefulSetPersistentVolumeClaimRetentionPolicy {
	return &appsv1.StatefulSetPersistentVolumeClaimRetentionPolicy{
		WhenDeleted: appsv1.RetainPersistentVolumeClaimRetentionPolicyType,
		WhenScaled:  appsv1.RetainPersistentVolumeClaimRetentionPolicyType,
	}
}

func redisPodSecurityContext() *corev1.PodSecurityContext {
	if utils.IsOpenShift() {
		return &corev1.PodSecurityContext{
			RunAsNonRoot:   ptr.To(true),
			SeccompProfile: redisRuntimeDefaultSeccompProfile(),
		}
	}

	return &corev1.PodSecurityContext{
		RunAsUser:      ptr.To(redisRunAsUser),
		RunAsGroup:     ptr.To(redisRunAsGroup),
		RunAsNonRoot:   ptr.To(true),
		FSGroup:        ptr.To(redisFSGroup),
		SeccompProfile: redisRuntimeDefaultSeccompProfile(),
	}
}

func redisContainerSecurityContext() *corev1.SecurityContext {
	securityContext := &corev1.SecurityContext{
		RunAsNonRoot:             ptr.To(true),
		AllowPrivilegeEscalation: ptr.To(false),
		ReadOnlyRootFilesystem:   ptr.To(true),
		Capabilities: &corev1.Capabilities{
			Drop: []corev1.Capability{redisCapabilityAll},
		},
		SeccompProfile: redisRuntimeDefaultSeccompProfile(),
	}
	if !utils.IsOpenShift() {
		securityContext.RunAsUser = ptr.To(redisRunAsUser)
		securityContext.RunAsGroup = ptr.To(redisRunAsGroup)
	}
	return securityContext
}

// The pinned Redis operator's GenerateConfigInInitContainer feature uses this
// context for its generated init-config container. Keep the separate custom
// init container disabled; Image satisfies the vendor API's required field.
func redisConfigInitContainer(image string) *rediscommon.InitContainer {
	return &rediscommon.InitContainer{
		Enabled:         ptr.To(false),
		Image:           image,
		SecurityContext: redisContainerSecurityContext(),
	}
}

func redisWritableVolumeMount() rediscommon.AdditionalVolume {
	return rediscommon.AdditionalVolume{
		Volume: []corev1.Volume{
			{
				Name: redisWritableTmpVolumeName,
				VolumeSource: corev1.VolumeSource{
					EmptyDir: &corev1.EmptyDirVolumeSource{},
				},
			},
		},
		MountPath: []corev1.VolumeMount{
			{Name: redisWritableTmpVolumeName, MountPath: redisWritableTmpMountPath},
		},
	}
}

func redisAdditionalVolumePtr() *rediscommon.AdditionalVolume {
	volumeMount := redisWritableVolumeMount()
	// The pinned upstream Sentinel config writes /var/run/redis-sentinel.pid.
	// Keep that ephemeral runtime path writable while the root stays read-only.
	volumeMount.Volume = append(volumeMount.Volume, corev1.Volume{
		Name: redisSentinelRunVolumeName,
		VolumeSource: corev1.VolumeSource{
			EmptyDir: &corev1.EmptyDirVolumeSource{},
		},
	})
	volumeMount.MountPath = append(volumeMount.MountPath, corev1.VolumeMount{
		Name: redisSentinelRunVolumeName, MountPath: redisSentinelRunMountPath,
	})
	return &volumeMount
}

func redisRuntimeDefaultSeccompProfile() *corev1.SeccompProfile {
	return &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}
}

// createRedisExporterConfig creates a RedisExporter configuration if telemetry is enabled.
// Returns nil if telemetry is disabled.
func createRedisExporterConfig(telemetry apiv2.Telemetry, image string) *rediscommon.RedisExporter {
	if !telemetry.Enabled {
		return nil
	}

	port := DefaultRedisExporterPort
	return &rediscommon.RedisExporter{
		Enabled:         true,
		Port:            &port,
		Image:           image,
		ImagePullPolicy: corev1.PullIfNotPresent,
		SecurityContext: redisContainerSecurityContext(),
	}
}

func ToRedisStandaloneVendorSpec(
	ctx context.Context,
	instance *apiv2.RedisInstance,
	scheme *runtime.Scheme,
) (*redisv1beta2.Redis, error) {
	_, log := logx.WithSlog(ctx, logx.Redis)
	spec := instance.Spec.Managed
	if spec == nil {
		return nil, nil
	}

	if spec.Sentinel.Enabled {
		return nil, nil
	}

	nsnBuilder := CreateNsNameBuilder(types.NamespacedName{
		Namespace: spec.Namespace, Name: spec.Name,
	})

	storageQuantity, err := resource.ParseQuantity(spec.StorageSize)
	if err != nil {
		return nil, fmt.Errorf("invalid storage size %q: %w", spec.StorageSize, err)
	}

	redis := &redisv1beta2.Redis{
		ObjectMeta: metav1.ObjectMeta{
			Name:      nsnBuilder.StandaloneName(),
			Namespace: nsnBuilder.StandaloneNamespace(),
		},
		Spec: redisv1beta2.RedisSpec{
			ServiceAccountName: ptr.To(cmp.Or(spec.ServiceAccount.ServiceAccountName, spec.Name)),
			KubernetesConfig: rediscommon.KubernetesConfig{
				Image:                                instance.Spec.Images["standalone"],
				PersistentVolumeClaimRetentionPolicy: ClaimRetention(),
				ImagePullPolicy:                      corev1.PullIfNotPresent,
				ImagePullSecrets:                     pullSecretsPtr(instance),
				Resources:                            &corev1.ResourceRequirements{},
			},
			Affinity:           spec.Affinity,
			PodSecurityContext: redisPodSecurityContext(),
			SecurityContext:    redisContainerSecurityContext(),
			InitContainer:      redisConfigInitContainer(instance.Spec.Images["standalone"]),
			Tolerations:        spec.Tolerations,
			Storage: &rediscommon.Storage{
				// The instance controller checks claim UIDs before an explicit purge.
				KeepAfterDelete: true,
				VolumeClaimTemplate: corev1.PersistentVolumeClaim{

					Spec: corev1.PersistentVolumeClaimSpec{
						AccessModes: []corev1.PersistentVolumeAccessMode{
							corev1.ReadWriteOnce,
						},
						Resources: corev1.VolumeResourceRequirements{
							Requests: corev1.ResourceList{
								corev1.ResourceStorage: storageQuantity,
							},
						},
					},
				},
				VolumeMount: redisWritableVolumeMount(),
			},
		},
	}

	if len(spec.Config.Resources.Requests) > 0 || len(spec.Config.Resources.Limits) > 0 {
		redis.Spec.KubernetesConfig.Resources = &corev1.ResourceRequirements{
			Requests: spec.Config.Resources.Requests,
			Limits:   spec.Config.Resources.Limits,
		}
	}

	if err := ctrl.SetControllerReference(instance, redis, scheme); err != nil {
		log.Error("failed to set owner reference on Redis CR", logx.ErrAttr(err))
		return nil, fmt.Errorf("failed to set owner reference: %w", err)
	}

	redis.Spec.RedisExporter = createRedisExporterConfig(spec.Telemetry, instance.Spec.Images["exporter"])

	return redis, nil
}

func ToRedisSentinelVendorSpec(
	ctx context.Context,
	instance *apiv2.RedisInstance,
	scheme *runtime.Scheme,
) (*redissentinelv1beta2.RedisSentinel, error) {
	_, log := logx.WithSlog(ctx, logx.Redis)
	spec := instance.Spec.Managed
	if spec == nil {
		return nil, nil
	}

	if !spec.Sentinel.Enabled {
		return nil, nil
	}

	nsnBuilder := CreateNsNameBuilder(types.NamespacedName{
		Namespace: spec.Namespace, Name: spec.Name,
	})

	// Get master name from config or use default
	masterName := DefaultSentinelGroup
	if spec.Sentinel.Config.MasterName != "" {
		masterName = spec.Sentinel.Config.MasterName
	}

	sentinel := &redissentinelv1beta2.RedisSentinel{
		ObjectMeta: metav1.ObjectMeta{
			Name:      nsnBuilder.SentinelName(),
			Namespace: nsnBuilder.Namespace(),
		},
		Spec: redissentinelv1beta2.RedisSentinelSpec{
			ServiceAccountName: ptr.To(cmp.Or(spec.ServiceAccount.ServiceAccountName, spec.Name)),
			Size:               ptr.To(int32(sentinelCount)),
			KubernetesConfig: rediscommon.KubernetesConfig{
				Image:            instance.Spec.Images["sentinel"],
				ImagePullPolicy:  corev1.PullIfNotPresent,
				ImagePullSecrets: pullSecretsPtr(instance),
				Resources:        &corev1.ResourceRequirements{},
			},
			PodSecurityContext: redisPodSecurityContext(),
			SecurityContext:    redisContainerSecurityContext(),
			InitContainer:      redisConfigInitContainer(instance.Spec.Images["sentinel"]),
			Affinity:           spec.Affinity,
			Tolerations:        spec.Tolerations,
			VolumeMount:        redisAdditionalVolumePtr(),
			RedisSentinelConfig: &redissentinelv1beta2.RedisSentinelConfig{
				RedisSentinelConfig: rediscommon.RedisSentinelConfig{
					RedisReplicationName: nsnBuilder.ReplicationName(),
					MasterGroupName:      masterName,
					// Match the pinned CRD defaults so every watch event does not trigger a rewrite.
					RedisPort: "6379", Quorum: "2", ParallelSyncs: "1",
					FailoverTimeout: "180000", DownAfterMilliseconds: "30000",
					// Monitor the stable pod DNS name across StatefulSet rollouts.
					ResolveHostnames: "yes", AnnounceHostnames: "no",
				},
			},
		},
	}

	// Add resources if specified
	if len(spec.Sentinel.Config.Resources.Requests) > 0 || len(spec.Sentinel.Config.Resources.Limits) > 0 {
		sentinel.Spec.KubernetesConfig.Resources = &corev1.ResourceRequirements{
			Requests: spec.Sentinel.Config.Resources.Requests,
			Limits:   spec.Sentinel.Config.Resources.Limits,
		}
	}

	// Set owner reference
	if err := ctrl.SetControllerReference(instance, sentinel, scheme); err != nil {
		log.Error("failed to set owner reference on RedisSentinel CR", logx.ErrAttr(err))
		return nil, fmt.Errorf("failed to set owner reference: %w", err)
	}

	// Add RedisExporter if telemetry is enabled
	sentinel.Spec.RedisExporter = createRedisExporterConfig(spec.Telemetry, instance.Spec.Images["exporter"])

	return sentinel, nil
}

func ToRedisReplicationVendorSpec(
	ctx context.Context,
	instance *apiv2.RedisInstance,
	scheme *runtime.Scheme,
) (*redisreplicationv1beta2.RedisReplication, error) {
	_, log := logx.WithSlog(ctx, logx.Redis)
	spec := instance.Spec.Managed
	if spec == nil {
		return nil, nil
	}

	if !spec.Sentinel.Enabled {
		return nil, nil
	}

	nsnBuilder := CreateNsNameBuilder(types.NamespacedName{
		Namespace: spec.Namespace, Name: spec.Name,
	})

	// Parse storage quantity
	storageQuantity, err := resource.ParseQuantity(spec.StorageSize)
	if err != nil {
		log.Error("Failed to parse storage size", "storageSize", spec.StorageSize, "error", err)
		return nil, fmt.Errorf("invalid storage size %q: %w", spec.StorageSize, err)
	}

	replication := &redisreplicationv1beta2.RedisReplication{
		ObjectMeta: metav1.ObjectMeta{
			Name:      nsnBuilder.ReplicationName(),
			Namespace: nsnBuilder.Namespace(),
		},
		Spec: redisreplicationv1beta2.RedisReplicationSpec{
			ServiceAccountName: ptr.To(cmp.Or(spec.ServiceAccount.ServiceAccountName, spec.Name)),
			Size:               ptr.To(int32(replicaCount)),
			KubernetesConfig: rediscommon.KubernetesConfig{
				Image:                                instance.Spec.Images["replication"],
				PersistentVolumeClaimRetentionPolicy: ClaimRetention(),
				ImagePullPolicy:                      corev1.PullIfNotPresent,
				ImagePullSecrets:                     pullSecretsPtr(instance),
				Resources:                            &corev1.ResourceRequirements{},
			},
			PodSecurityContext: redisPodSecurityContext(),
			SecurityContext:    redisContainerSecurityContext(),
			InitContainer:      redisConfigInitContainer(instance.Spec.Images["replication"]),
			Affinity:           spec.Affinity,
			Tolerations:        spec.Tolerations,
			Storage: &rediscommon.Storage{
				// The instance controller checks claim UIDs before an explicit purge.
				KeepAfterDelete: true,
				VolumeClaimTemplate: corev1.PersistentVolumeClaim{

					Spec: corev1.PersistentVolumeClaimSpec{
						AccessModes: []corev1.PersistentVolumeAccessMode{
							corev1.ReadWriteOnce,
						},
						Resources: corev1.VolumeResourceRequirements{
							Requests: corev1.ResourceList{
								corev1.ResourceStorage: storageQuantity,
							},
						},
					},
				},
				VolumeMount: redisWritableVolumeMount(),
			},
		},
	}

	// Add resources if specified
	if len(spec.Config.Resources.Requests) > 0 || len(spec.Config.Resources.Limits) > 0 {
		replication.Spec.KubernetesConfig.Resources = &corev1.ResourceRequirements{
			Requests: spec.Config.Resources.Requests,
			Limits:   spec.Config.Resources.Limits,
		}
	}

	// Set owner reference
	if err := ctrl.SetControllerReference(instance, replication, scheme); err != nil {
		log.Error("failed to set owner reference on RedisReplication CR", logx.ErrAttr(err))
		return nil, fmt.Errorf("failed to set owner reference: %w", err)
	}

	// Add RedisExporter if telemetry is enabled
	replication.Spec.RedisExporter = createRedisExporterConfig(spec.Telemetry, instance.Spec.Images["exporter"])

	return replication, nil
}
