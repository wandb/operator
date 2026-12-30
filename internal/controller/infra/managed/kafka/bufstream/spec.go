package bufstream

import (
	"fmt"

	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/controller/infra/objectstore"
	"github.com/wandb/operator/pkg/utils"
	"github.com/wandb/operator/pkg/wandb/manifest"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
)

const defaultEtcdStorageSize = "10Gi"

const (
	kafkaRunAsUser  int64 = 65532
	kafkaRunAsGroup int64 = 65532
	kafkaFSGroup    int64 = 65532

	kafkaCapabilityAll corev1.Capability = "ALL"
)

const (
	// Keys for the manifest's kafka.images map. Every image the managed Bufstream
	// deployment pulls is sourced from this map, keyed by component.
	imageKeyBufstream    = "bufstream"
	imageKeyEtcd         = "etcd"
	imageKeyBucketEnsure = "bucketEnsure"

	bucketEnsureMaxAttempts  = 150
	bucketEnsureDelaySeconds = 2
)

// BufstreamImage resolves the Bufstream broker image from the manifest, falling
// back to the hardcoded default when the manifest does not supply one.
func BufstreamImage(img manifest.ImageRef, globalImageRegistry string) string {
	return resolveImage(img, globalImageRegistry, defaultBufstreamImage)
}

// EtcdImage resolves the etcd metadata-store image from the manifest, falling
// back to the hardcoded default when the manifest does not supply one.
func EtcdImage(img manifest.ImageRef, globalImageRegistry string) string {
	return resolveImage(img, globalImageRegistry, defaultEtcdImage)
}

// BucketEnsureImage resolves the bucket-ensure init-container image from the
// manifest, falling back to the hardcoded default when the manifest does not
// supply one.
func BucketEnsureImage(img manifest.ImageRef, globalImageRegistry string) string {
	return resolveImage(img, globalImageRegistry, defaultBucketEnsureImage)
}

// resolveImage returns the manifest-supplied image, falling back to the given
// default for older manifests that omit it.
func resolveImage(img manifest.ImageRef, globalImageRegistry, fallback string) string {
	if out := img.GetImage(globalImageRegistry); out != "" {
		return out
	}
	// Fallback for older manifests that don't supply the image.
	return fallback
}

// ResolveImages fixes the manifest fallback and registry before the child is activated.
func ResolveImages(images map[string]manifest.ImageRef, registry string) map[string]string {
	return map[string]string{
		imageKeyBufstream:    BufstreamImage(images[imageKeyBufstream], registry),
		imageKeyEtcd:         EtcdImage(images[imageKeyEtcd], registry),
		imageKeyBucketEnsure: BucketEnsureImage(images[imageKeyBucketEnsure], registry),
	}
}

// kafkaPodSecurityContext: etcd omits fixed IDs on OpenShift, pins them else.
func kafkaPodSecurityContext() *corev1.PodSecurityContext {
	if utils.IsOpenShift() {
		return &corev1.PodSecurityContext{
			RunAsNonRoot:   ptr.To(true),
			SeccompProfile: kafkaRuntimeDefaultSeccompProfile(),
		}
	}
	return bufstreamPodSecurityContext()
}

// kafkaContainerSecurityContext returns the container security context, dropping
// the fixed UID/GID on OpenShift where the platform assigns them.
func kafkaContainerSecurityContext() *corev1.SecurityContext {
	if utils.IsOpenShift() {
		return &corev1.SecurityContext{
			RunAsNonRoot:             ptr.To(true),
			AllowPrivilegeEscalation: ptr.To(false),
			Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{kafkaCapabilityAll}},
			SeccompProfile:           kafkaRuntimeDefaultSeccompProfile(),
		}
	}
	return bufstreamContainerSecurityContext()
}

// bufstreamPodSecurityContext pins UID/GID 65532 (its 0700 binary needs it).
func bufstreamPodSecurityContext() *corev1.PodSecurityContext {
	return &corev1.PodSecurityContext{
		RunAsUser:           ptr.To(kafkaRunAsUser),
		RunAsGroup:          ptr.To(kafkaRunAsGroup),
		RunAsNonRoot:        ptr.To(true),
		FSGroup:             ptr.To(kafkaFSGroup),
		FSGroupChangePolicy: ptr.To(corev1.FSGroupChangeOnRootMismatch),
		SeccompProfile:      kafkaRuntimeDefaultSeccompProfile(),
	}
}

// bufstreamContainerSecurityContext pins UID/GID 65532, which the broker's 0700
// binary requires, and drops all capabilities.
func bufstreamContainerSecurityContext() *corev1.SecurityContext {
	return &corev1.SecurityContext{
		RunAsUser:                ptr.To(kafkaRunAsUser),
		RunAsGroup:               ptr.To(kafkaRunAsGroup),
		RunAsNonRoot:             ptr.To(true),
		AllowPrivilegeEscalation: ptr.To(false),
		Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{kafkaCapabilityAll}},
		SeccompProfile:           kafkaRuntimeDefaultSeccompProfile(),
	}
}

// kafkaRuntimeDefaultSeccompProfile returns the RuntimeDefault seccomp profile.
func kafkaRuntimeDefaultSeccompProfile() *corev1.SeccompProfile {
	return &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}
}

// intstrFromInt converts a port number to an IntOrString for service/probe specs.
func intstrFromInt(port int) intstr.IntOrString {
	return intstr.FromInt32(int32(port))
}

// ToCredentialsSecret builds the secret that holds the object-store credentials
// referenced by the broker config's env_var data sources.
func ToCredentialsSecret(
	instance *apiv2.BufstreamInstance,
	nsnBuilder *NsNameBuilder,
	storage objectstore.ConnInfo,
	scheme *runtime.Scheme,
) (*corev1.Secret, error) {
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      nsnBuilder.CredentialsName(),
			Namespace: nsnBuilder.Namespace(),
			Labels:    common.InstanceLabels(instance.Spec.InstanceInputs, KafkaModuleName),
		},
		Type: corev1.SecretTypeOpaque,
		StringData: map[string]string{
			EnvStorageAccessKeyID:     storage.AccessKey,
			EnvStorageSecretAccessKey: storage.SecretKey,
		},
	}
	if err := ctrl.SetControllerReference(instance, secret, scheme); err != nil {
		return nil, err
	}
	return secret, nil
}

// ToConfigMap renders the bufstream.yaml into a ConfigMap.
func ToConfigMap(
	instance *apiv2.BufstreamInstance,
	nsnBuilder *NsNameBuilder,
	storage objectstore.ConnInfo,
	scheme *runtime.Scheme,
) (*corev1.ConfigMap, error) {
	rendered, err := renderBufstreamConfig(
		nsnBuilder.BufstreamName(),
		nsnBuilder.BufstreamHost(),
		nsnBuilder.EtcdClientEndpoints(EtcdReplicas, EtcdClientPort),
		storage,
	)
	if err != nil {
		return nil, err
	}

	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      nsnBuilder.ConfigMapName(),
			Namespace: nsnBuilder.Namespace(),
			Labels:    common.InstanceLabels(instance.Spec.InstanceInputs, KafkaModuleName),
		},
		Data: map[string]string{ConfigFileName: rendered},
	}
	if err := ctrl.SetControllerReference(instance, cm, scheme); err != nil {
		return nil, err
	}
	return cm, nil
}

// ToServiceAccount builds the dedicated etcd/Bufstream SA for the SCC grant.
func ToServiceAccount(
	instance *apiv2.BufstreamInstance,
	nsnBuilder *NsNameBuilder,
	storage objectstore.ConnInfo,
	scheme *runtime.Scheme,
) (*corev1.ServiceAccount, error) {
	spec := instance.Spec.Managed
	if spec.ServiceAccount.Create != nil && !*spec.ServiceAccount.Create {
		return nil, nil
	}

	sa := &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{
			Name:        kafkaServiceAccountName(spec),
			Namespace:   nsnBuilder.Namespace(),
			Labels:      common.InstanceLabels(instance.Spec.InstanceInputs, KafkaModuleName),
			Annotations: spec.ServiceAccount.Annotations,
		},
		AutomountServiceAccountToken: ptr.To(!storage.HasStaticCredentials()),
	}
	if err := ctrl.SetControllerReference(instance, sa, scheme); err != nil {
		return nil, err
	}
	return sa, nil
}

// ToSccRoleBinding binds the Kafka SA to nonroot-v2 for UID 65532 (OpenShift).
func ToSccRoleBinding(
	instance *apiv2.BufstreamInstance,
	nsnBuilder *NsNameBuilder,
	scheme *runtime.Scheme,
) (*rbacv1.RoleBinding, error) {
	rb := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:      nsnBuilder.SccRoleBindingName(),
			Namespace: nsnBuilder.Namespace(),
			Labels:    common.InstanceLabels(instance.Spec.InstanceInputs, KafkaModuleName),
		},
		RoleRef: rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "ClusterRole",
			Name:     nonRootV2SCCClusterRole,
		},
		Subjects: []rbacv1.Subject{
			{
				Kind:      "ServiceAccount",
				Name:      kafkaServiceAccountName(instance.Spec.Managed),
				Namespace: nsnBuilder.Namespace(),
			},
		},
	}
	if err := ctrl.SetControllerReference(instance, rb, scheme); err != nil {
		return nil, err
	}
	return rb, nil
}

// ToEtcdApplication builds the Application CR that deploys etcd as a highly
// available StatefulSet: an odd-sized cluster (EtcdReplicas) fronted by a
// headless Service that gives each member a stable peer DNS identity.
func ToEtcdApplication(
	instance *apiv2.BufstreamInstance,
	nsnBuilder *NsNameBuilder,
	scheme *runtime.Scheme,
) (*apiv2.Application, error) {
	infraSpec := instance.Spec.Managed
	labels := common.InstanceLabels(instance.Spec.InstanceInputs, KafkaModuleName)

	storageSize := infraSpec.StorageSize
	if storageSize == "" {
		storageSize = defaultEtcdStorageSize
	}
	quantity, err := resource.ParseQuantity(storageSize)
	if err != nil {
		return nil, fmt.Errorf("invalid etcd storage size %q: %w", storageSize, err)
	}

	// Each pod derives its own member identity from its stable StatefulSet name
	// via the downward API. Kubernetes expands $(POD_NAME) in later env values,
	// so peer/client advertise URLs resolve to the per-pod headless DNS record.
	// The static ETCD_INITIAL_CLUSTER lists every member up front so the cluster
	// bootstraps without external discovery.
	etcdEnv := []corev1.EnvVar{
		{Name: "POD_NAME", ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.name"}}},
		{Name: "ETCD_NAME", Value: "$(POD_NAME)"},
		{Name: "ETCD_DATA_DIR", Value: EtcdDataDir},
		{Name: "ETCD_LISTEN_CLIENT_URLS", Value: fmt.Sprintf("http://0.0.0.0:%d", EtcdClientPort)},
		{Name: "ETCD_ADVERTISE_CLIENT_URLS", Value: fmt.Sprintf("http://$(POD_NAME).%s:%d", nsnBuilder.EtcdHost(), EtcdClientPort)},
		{Name: "ETCD_LISTEN_PEER_URLS", Value: fmt.Sprintf("http://0.0.0.0:%d", EtcdPeerPort)},
		{Name: "ETCD_INITIAL_ADVERTISE_PEER_URLS", Value: fmt.Sprintf("http://$(POD_NAME).%s:%d", nsnBuilder.EtcdHost(), EtcdPeerPort)},
		{Name: "ETCD_INITIAL_CLUSTER", Value: nsnBuilder.EtcdInitialCluster(EtcdReplicas, EtcdPeerPort)},
		{Name: "ETCD_INITIAL_CLUSTER_STATE", Value: "new"},
		{Name: "ETCD_INITIAL_CLUSTER_TOKEN", Value: fmt.Sprintf("%s-%s", EtcdClusterToken, nsnBuilder.SpecName())},
		{Name: "ETCD_AUTO_COMPACTION_MODE", Value: "periodic"},
		{Name: "ETCD_AUTO_COMPACTION_RETENTION", Value: "30s"},
	}

	app := &apiv2.Application{
		ObjectMeta: metav1.ObjectMeta{
			Name:      nsnBuilder.EtcdName(),
			Namespace: nsnBuilder.Namespace(),
			Labels:    labels,
		},
		Spec: apiv2.ApplicationSpec{
			Kind:        "StatefulSet",
			Replicas:    ptr.To(int32(EtcdReplicas)),
			ServiceName: nsnBuilder.EtcdName(),
			MetaTemplate: metav1.ObjectMeta{
				Labels: labels,
			},
			PodTemplate: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					ImagePullSecrets:             instance.Spec.ImagePullSecrets,
					ServiceAccountName:           kafkaServiceAccountName(infraSpec),
					AutomountServiceAccountToken: ptr.To(false),
					SecurityContext:              kafkaPodSecurityContext(),
					Affinity:                     spreadAffinity(infraSpec.Affinity, labels),
					Tolerations:                  ptr.Deref(infraSpec.Tolerations, nil),
					Containers: []corev1.Container{
						{
							Name:            "etcd",
							Image:           instance.Spec.Images[imageKeyEtcd],
							Env:             etcdEnv,
							SecurityContext: kafkaContainerSecurityContext(),
							Ports: []corev1.ContainerPort{
								{Name: "client", ContainerPort: EtcdClientPort},
								{Name: "peer", ContainerPort: EtcdPeerPort},
							},
							VolumeMounts: []corev1.VolumeMount{
								{Name: EtcdDataVolumeName, MountPath: EtcdDataDir},
							},
							ReadinessProbe: etcdProbe(),
							LivenessProbe:  etcdProbe(),
						},
					},
				},
			},
			VolumeClaimTemplates: []corev1.PersistentVolumeClaim{
				{
					ObjectMeta: metav1.ObjectMeta{Name: EtcdDataVolumeName},
					Spec: corev1.PersistentVolumeClaimSpec{
						AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
						Resources: corev1.VolumeResourceRequirements{
							Requests: corev1.ResourceList{corev1.ResourceStorage: quantity},
						},
					},
				},
			},
			// Headless Service (ClusterIP None) backs the StatefulSet's per-pod
			// DNS. PublishNotReadyAddresses lets members resolve each other
			// during bootstrap, before quorum makes them Ready.
			ServiceTemplate: &corev1.ServiceSpec{
				Type:                     corev1.ServiceTypeClusterIP,
				ClusterIP:                corev1.ClusterIPNone,
				PublishNotReadyAddresses: true,
				Selector:                 map[string]string{},
				Ports: []corev1.ServicePort{
					{Name: "client", Port: EtcdClientPort, TargetPort: intstrFromInt(EtcdClientPort)},
					{Name: "peer", Port: EtcdPeerPort, TargetPort: intstrFromInt(EtcdPeerPort)},
				},
			},
		},
	}

	if err := ctrl.SetControllerReference(instance, app, scheme); err != nil {
		return nil, err
	}
	return app, nil
}

// etcdProbe checks the client port. A member only accepts client connections
// once it has joined the cluster, so this doubles as a readiness and liveness
// signal without requiring etcdctl in the image.
func etcdProbe() *corev1.Probe {
	return &corev1.Probe{
		ProbeHandler: corev1.ProbeHandler{
			TCPSocket: &corev1.TCPSocketAction{Port: intstrFromInt(EtcdClientPort)},
		},
		InitialDelaySeconds: 10,
		PeriodSeconds:       10,
		TimeoutSeconds:      5,
		FailureThreshold:    6,
	}
}

// bufstreamProbe checks an HTTP endpoint on the broker's debug listener,
// matching the probes in Bufstream's Helm chart. `/health` succeeds once the
// process is up; `/ready` succeeds only once the broker is serving Kafka
// clients and its metadata-store and object-storage checks pass, so a rollout
// waits for each new broker before stopping an old one.
func bufstreamProbe(path string, initialDelaySeconds, periodSeconds int32) *corev1.Probe {
	return &corev1.Probe{
		ProbeHandler: corev1.ProbeHandler{
			HTTPGet: &corev1.HTTPGetAction{
				Path:   path,
				Port:   intstrFromInt(DebugPort),
				Scheme: corev1.URISchemeHTTP,
			},
		},
		InitialDelaySeconds: initialDelaySeconds,
		PeriodSeconds:       periodSeconds,
		TimeoutSeconds:      5,
		FailureThreshold:    3,
	}
}

// spreadAffinity preserves any operator/CR-provided affinity, otherwise it
// spreads the component's pods across nodes so a single node failure cannot take
// down quorum (etcd) or all brokers (Bufstream). GetAffinity may return a
// non-nil but empty Affinity (from the CR's global affinity field), so an empty
// value is treated the same as unset and gets the default spread.
func spreadAffinity(a *corev1.Affinity, labels map[string]string) *corev1.Affinity {
	if a != nil && (a.NodeAffinity != nil || a.PodAffinity != nil || a.PodAntiAffinity != nil) {
		return a
	}
	return &corev1.Affinity{
		PodAntiAffinity: &corev1.PodAntiAffinity{
			PreferredDuringSchedulingIgnoredDuringExecution: []corev1.WeightedPodAffinityTerm{
				{
					Weight: 100,
					PodAffinityTerm: corev1.PodAffinityTerm{
						TopologyKey:   "kubernetes.io/hostname",
						LabelSelector: &metav1.LabelSelector{MatchLabels: labels},
					},
				},
			},
		},
	}
}

// bucketEnsureContainer returns an init container that idempotently creates the
// object-store bucket Bufstream reads from on startup. Bufstream itself never
// creates the bucket, and it can come up before the W&B applications that would
// otherwise create it, so it must be ensured here.
func bucketEnsureContainer(nsnBuilder *NsNameBuilder, storage objectstore.ConnInfo, image string) corev1.Container {
	region := storage.Region
	if region == "" {
		region = objectstore.DefaultRegion
	}
	credsName := nsnBuilder.CredentialsName()
	// Retry in this process so transient DNS and API startup failures do not
	// become init-container restarts subject to kubelet exponential backoff.
	script := fmt.Sprintf(`attempt=1
while [ "$attempt" -le %d ]; do
  if { aws --endpoint-url "$1" s3api head-bucket --bucket "$2" || aws --endpoint-url "$1" s3api create-bucket --bucket "$2"; } >/dev/null 2>&1; then
    exit 0
  fi
  attempt=$((attempt + 1))
  if [ "$attempt" -le %d ]; then sleep %d; fi
done
echo 'object-store bucket did not become ready before timeout' >&2
exit 1`, bucketEnsureMaxAttempts, bucketEnsureMaxAttempts, bucketEnsureDelaySeconds)
	return corev1.Container{
		Name:            "ensure-bucket",
		Image:           image,
		Command:         []string{"/bin/sh", "-c"},
		Args:            []string{script, "ensure-bucket", storage.EndpointURL(), storage.Bucket},
		SecurityContext: kafkaContainerSecurityContext(),
		Env: []corev1.EnvVar{
			{Name: "AWS_REGION", Value: region},
			{
				Name: "AWS_ACCESS_KEY_ID",
				ValueFrom: &corev1.EnvVarSource{
					SecretKeyRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: credsName},
						Key:                  EnvStorageAccessKeyID,
					},
				},
			},
			{
				Name: "AWS_SECRET_ACCESS_KEY",
				ValueFrom: &corev1.EnvVarSource{
					SecretKeyRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: credsName},
						Key:                  EnvStorageSecretAccessKey,
					},
				},
			},
		},
	}
}

// storageCredentialEnv injects the object-store credentials into the broker when
// static keys exist. Providers that authenticate via ambient identity (AWS IAM
// roles, GCS workload identity) get no env vars and no secret reference.
func storageCredentialEnv(nsnBuilder *NsNameBuilder, storage objectstore.ConnInfo) []corev1.EnvVar {
	if !storage.HasStaticCredentials() {
		return nil
	}
	credsName := nsnBuilder.CredentialsName()
	return []corev1.EnvVar{
		{
			Name: EnvStorageAccessKeyID,
			ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: credsName},
					Key:                  EnvStorageAccessKeyID,
				},
			},
		},
		{
			Name: EnvStorageSecretAccessKey,
			ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: credsName},
					Key:                  EnvStorageSecretAccessKey,
				},
			},
		},
	}
}

// needsBucketEnsure reports whether a connection supports the managed
// S3 bucket initializer. The caller separately verifies that the selected
// object store is operator-managed so BYOB endpoints are never mutated.
func needsBucketEnsure(storage objectstore.ConnInfo) bool {
	return storage.Provider == apiv2.ObjectStoreProviderS3 && storage.Endpoint != ""
}

// effectiveBufstreamReplicas applies the HA floor to a requested broker count.
// BufstreamReplicas is an HA floor, not just a zero-value default: manifest infra
// sizing (ApplyInfraSizing) may set Replicas to 1 for small/dev sizes, but
// Bufstream brokers are stateless and must stay HA, so never run fewer than the
// floor. Larger sizes that request more brokers are still honored. This is the
// single source of truth for the desired broker count, so detach re-adoption
// (CheckDetached) compares against the same value the Deployment is built with.
func effectiveBufstreamReplicas(requested int32) int32 {
	if requested < BufstreamReplicas {
		return BufstreamReplicas
	}
	return requested
}

// ToBufstreamApplication builds the Application CR that deploys the stateless
// Bufstream brokers as a Deployment.
func ToBufstreamApplication(
	instance *apiv2.BufstreamInstance,
	nsnBuilder *NsNameBuilder,
	storage objectstore.ConnInfo,
	ensureBucket bool,
	scheme *runtime.Scheme,
) (*apiv2.Application, error) {
	infraSpec := instance.Spec.Managed
	labels := common.InstanceLabels(instance.Spec.InstanceInputs, KafkaModuleName)

	replicas := effectiveBufstreamReplicas(infraSpec.Replicas)

	container := corev1.Container{
		Name:            "bufstream",
		Image:           instance.Spec.Images[imageKeyBufstream],
		Args:            []string{"serve", "--config", fmt.Sprintf("%s/%s", ConfigMountPath, ConfigFileName)},
		SecurityContext: bufstreamContainerSecurityContext(),
		Ports: []corev1.ContainerPort{
			{Name: "kafka", ContainerPort: KafkaListenerPort},
			{Name: "connect", ContainerPort: ConnectPort},
			{Name: "metrics", ContainerPort: DebugPort},
			{Name: "admin", ContainerPort: AdminPort},
		},
		// Peers must reach this broker directly. Bufstream otherwise binds its
		// internal RPC listener to localhost on a random port.
		Env: append(storageCredentialEnv(nsnBuilder, storage),
			corev1.EnvVar{Name: "BUFSTREAM_CONNECT_HOST", Value: "0.0.0.0"},
			corev1.EnvVar{Name: "BUFSTREAM_CONNECT_PORT", Value: fmt.Sprint(ConnectPort)},
			corev1.EnvVar{
				Name: "BUFSTREAM_CONNECT_PUBLIC_HOST",
				ValueFrom: &corev1.EnvVarSource{
					FieldRef: &corev1.ObjectFieldSelector{FieldPath: "status.podIP"},
				},
			},
			corev1.EnvVar{Name: "BUFSTREAM_CONNECT_PUBLIC_PORT", Value: fmt.Sprint(ConnectPort)},
		),
		VolumeMounts: []corev1.VolumeMount{
			{Name: "config", MountPath: ConfigMountPath, ReadOnly: true},
		},
		StartupProbe:   bufstreamProbe("/health", 1, 5),
		LivenessProbe:  bufstreamProbe("/health", 0, 3),
		ReadinessProbe: bufstreamProbe("/ready", 0, 3),
	}
	if len(infraSpec.Config.Resources.Requests) > 0 || len(infraSpec.Config.Resources.Limits) > 0 {
		container.Resources = infraSpec.Config.Resources
	}

	var initContainers []corev1.Container
	if ensureBucket && needsBucketEnsure(storage) {
		initContainers = append(initContainers, bucketEnsureContainer(nsnBuilder, storage, instance.Spec.Images[imageKeyBucketEnsure]))
	}

	app := &apiv2.Application{
		ObjectMeta: metav1.ObjectMeta{
			Name:      nsnBuilder.BufstreamName(),
			Namespace: nsnBuilder.Namespace(),
			Labels:    labels,
		},
		Spec: apiv2.ApplicationSpec{
			Kind:     "Deployment",
			Replicas: ptr.To(replicas),
			MetaTemplate: metav1.ObjectMeta{
				Labels: labels,
			},
			PodTemplate: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					ImagePullSecrets:              instance.Spec.ImagePullSecrets,
					ServiceAccountName:            kafkaServiceAccountName(infraSpec),
					AutomountServiceAccountToken:  ptr.To(!storage.HasStaticCredentials()),
					SecurityContext:               bufstreamPodSecurityContext(),
					Affinity:                      spreadAffinity(infraSpec.Affinity, labels),
					Tolerations:                   ptr.Deref(infraSpec.Tolerations, nil),
					InitContainers:                initContainers,
					Containers:                    []corev1.Container{container},
					TerminationGracePeriodSeconds: ptr.To(BufstreamTerminationGracePeriodSeconds),
					Volumes: []corev1.Volume{
						{
							Name: "config",
							VolumeSource: corev1.VolumeSource{
								ConfigMap: &corev1.ConfigMapVolumeSource{
									LocalObjectReference: corev1.LocalObjectReference{Name: nsnBuilder.ConfigMapName()},
								},
							},
						},
					},
				},
			},
			ServiceTemplate: &corev1.ServiceSpec{
				Type:     corev1.ServiceTypeClusterIP,
				Selector: map[string]string{},
				Ports: []corev1.ServicePort{
					{Name: "kafka", Port: KafkaListenerPort, TargetPort: intstrFromInt(KafkaListenerPort)},
					{Name: "metrics", Port: DebugPort, TargetPort: intstrFromInt(DebugPort)},
				},
			},
		},
	}

	if err := ctrl.SetControllerReference(instance, app, scheme); err != nil {
		return nil, err
	}
	return app, nil
}

// kafkaServiceAccountName returns the configured ServiceAccount name, defaulting
// to the spec name when unset.
func kafkaServiceAccountName(spec *apiv2.ManagedKafkaSpec) string {
	if spec.ServiceAccount.ServiceAccountName != "" {
		return spec.ServiceAccount.ServiceAccountName
	}
	return spec.Name
}
