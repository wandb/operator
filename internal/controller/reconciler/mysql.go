package reconciler

import (
	"context"
	"fmt"
	"slices"

	mococonstants "github.com/cybozu-go/moco/pkg/constants"
	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/infra/managed/mysql/moco"
	"github.com/wandb/operator/pkg/utils"
	"github.com/wandb/operator/pkg/wandb/manifest"
	v1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

func planMySQL(w *apiv2.WeightsAndBiases, key string, m *manifest.Manifest) (Instance, bool) {
	spec, ok := w.Spec.MySQL[key]
	if !ok {
		return Instance{}, false
	}
	managed := spec.ManagedMysql
	db := &apiv2.MySQLInstance{Spec: apiv2.MySQLInstanceSpec{Managed: managed.DeepCopy()}}
	if managed == nil {
		return plannedInstance(w, InstanceFor(db), key, moco.DefaultSpecName(w.Name, key), w.Namespace, apiv2.ManagedInfraSpec{}, ""), true
	}
	plan := plannedInstance(w, InstanceFor(db), key, managed.Name, managed.Namespace, managed.ManagedInfraSpec, "")
	cfg, _ := infraSizingConfig(m.Mysql, key)
	db.Spec.Images = map[string]string{"mysql": moco.MocoMySQLImage(cfg.Images["mysql"], w.Spec.Global.ImageRegistry)}
	db.Spec.ImagePullSecrets = slices.Clone(w.Spec.Global.ImagePullSecrets)
	return plan, true
}

func managedMysqlWriteState(ctx context.Context, c client.Client, db *apiv2.MySQLInstance) []metav1.Condition {
	desired, confMap, err := moco.ToMocoMySQLClusterSpec(db, c.Scheme())
	if err != nil {
		return instanceError(err)
	}

	return moco.WriteState(ctx, c, db, desired, confMap)
}

func managedMysqlSpecNamespacedName(spec *apiv2.ManagedMysqlSpec) types.NamespacedName {
	return types.NamespacedName{
		Namespace: spec.Namespace,
		Name:      spec.Name,
	}
}

// allMysqlInitSucceeded reports whether every managed MySQL instance has a
// successful database-initialization job.
func allMysqlInitSucceeded(wandb *apiv2.WeightsAndBiases) bool {
	for key, spec := range wandb.Spec.MySQL {
		if spec.ManagedMysql == nil {
			continue
		}
		if !wandb.Status.Wandb.MySQLInit[key].Succeeded {
			return false
		}
	}
	return true
}

// mysqlManifestConfig returns the manifest infra config for the instance key,
// falling back to the manifest "default" entry.
func mysqlManifestConfig(mfst manifest.Manifest, key string) manifest.InfraConfig {
	cfg, _ := infraSizingConfig(mfst.Mysql, key)
	return cfg
}

func runMysqlInitJob(ctx context.Context, client client.Client, wandb *apiv2.WeightsAndBiases, mfst manifest.Manifest) (ctrl.Result, error) {
	if wandb.Status.Wandb.MySQLInit == nil {
		wandb.Status.Wandb.MySQLInit = map[string]apiv2.MigrationJobStatus{}
	}

	var results []ctrl.Result
	for key, spec := range wandb.Spec.MySQL {
		if spec.ManagedMysql == nil {
			continue
		}
		res, err := runMysqlInitJobInstance(ctx, client, wandb, key, spec.ManagedMysql, mfst)
		if err != nil {
			return ctrl.Result{}, err
		}
		results = append(results, res)
	}
	return consolidateResults(results), nil
}

// Keep credentials out of the environment and process arguments. MOCO supplies
// single-line values; quote option-file metacharacters and reject extra directives.
const mysqlCmd = `set -eu
umask 077
client=$(mktemp)
trap 'rm -f "$client"' EXIT
cd /etc/mysql-connection
option() {
    value=$(sed 's/[\\"]/\\&/g' "$2")
    case "$value" in *'
'*) exit 1 ;; esac
    printf '%s="%s"\n' "$1" "$value"
}
{
    echo '[client]'
    option host Host
    option port Port
    option user Username
    option password Password
} > "$client"
database=$(cat Database)
case "$database" in ''|*[!a-zA-Z0-9_]*) exit 1 ;; esac
printf 'CREATE DATABASE IF NOT EXISTS %s;\n' "$database" | mysql --defaults-file="$client"
`

func mysqlInitVolume(secret string) corev1.Volume {
	source := &corev1.SecretVolumeSource{SecretName: secret, DefaultMode: ptr.To(int32(0440))}
	for _, key := range []string{"Host", "Port", "Username", "Password", "Database"} {
		source.Items = append(source.Items, corev1.KeyToPath{Key: key, Path: key})
	}
	return corev1.Volume{Name: "connection", VolumeSource: corev1.VolumeSource{Secret: source}}
}

func runMysqlInitJobInstance(ctx context.Context, client client.Client, wandb *apiv2.WeightsAndBiases, key string, spec *apiv2.ManagedMysqlSpec, mfst manifest.Manifest) (ctrl.Result, error) {
	if wandb.Status.Wandb.MySQLInit[key].Succeeded {
		return ctrl.Result{}, nil
	}
	statusBefore := wandb.DeepCopy().Status

	logger := ctrl.LoggerFrom(ctx).WithName("mysqlInit").WithValues("instance", key)

	specNamespacedName := managedMysqlSpecNamespacedName(spec)
	jobName := fmt.Sprintf("%s-moco-init", specNamespacedName.Name)
	logger.Info("Checking for MySQL init job", "job", jobName)
	job := &v1.Job{}
	err := client.Get(ctx, types.NamespacedName{Name: jobName, Namespace: wandb.Namespace}, job)

	if err != nil && !errors.IsNotFound(err) {
		return ctrl.Result{}, err
	}

	if errors.IsNotFound(err) {
		logger.Info("Creating MySQL init job")

		connSecretName := fmt.Sprintf("%s-connection", specNamespacedName.Name)

		labels := map[string]string{
			"app.kubernetes.io/managed-by": "wandb-operator",
			"app.kubernetes.io/instance":   wandb.Name,
			"app.kubernetes.io/component":  "moco-init",
		}
		sa := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: jobName, Namespace: wandb.Namespace}}
		if _, err := ctrl.CreateOrUpdate(ctx, client, sa, func() error {
			sa.Labels = utils.MergeMapsStringString(sa.Labels, labels)
			sa.AutomountServiceAccountToken = ptr.To(false)
			return controllerutil.SetControllerReference(wandb, sa, client.Scheme())
		}); err != nil {
			return ctrl.Result{}, fmt.Errorf("reconcile MySQL init service account: %w", err)
		}

		security := nonRootPodSecurityContext()
		if !utils.IsOpenShift() {
			security.FSGroup = ptr.To(int64(mococonstants.ContainerGID))
		}
		job = &v1.Job{
			ObjectMeta: metav1.ObjectMeta{Name: jobName, Namespace: wandb.Namespace, Labels: labels},
			Spec: v1.JobSpec{
				Template: corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						ServiceAccountName:           sa.Name,
						AutomountServiceAccountToken: ptr.To(false),
						SecurityContext:              security,
						Volumes:                      []corev1.Volume{mysqlInitVolume(connSecretName)},
						ImagePullSecrets:             wandb.Spec.Global.ImagePullSecrets,
						RestartPolicy:                corev1.RestartPolicyOnFailure,
						Containers: []corev1.Container{
							{
								Name:            "moco-init",
								Image:           moco.MocoMySQLImage(mysqlManifestConfig(mfst, key).Images["mysql"], wandb.Spec.Global.ImageRegistry),
								Command:         []string{"/bin/sh", "-c", mysqlCmd},
								SecurityContext: resolveContainerSecurityContext(apiv2.WorkloadSecurityProfile{}),
								VolumeMounts: []corev1.VolumeMount{{
									Name: "connection", MountPath: "/etc/mysql-connection", ReadOnly: true,
								}},
							},
						},
					},
				},
			},
		}

		if err := controllerutil.SetOwnerReference(wandb, job, client.Scheme()); err != nil {
			return ctrl.Result{}, err
		}

		if err := client.Create(ctx, job); err != nil {
			return ctrl.Result{}, err
		}

		wandb.Status.Wandb.MySQLInit[key] = apiv2.MigrationJobStatus{
			Name:   jobName,
			Phase:  migrationPhaseRunning,
			Reason: "JobCreated",
		}
		if err := updateWandbStatusIfChanged(ctx, client, wandb, statusBefore); err != nil {
			return ctrl.Result{}, err
		}

		return ctrl.Result{RequeueAfter: defaultRequeueDuration}, nil
	}

	if job.Status.Succeeded > 0 {
		logger.Info("MySQL init job succeeded")
		wandb.Status.Wandb.MySQLInit[key] = apiv2.MigrationJobStatus{
			Name:      jobName,
			Succeeded: true,
			Phase:     migrationPhaseSucceeded,
			Reason:    "JobSucceeded",
		}
		if err := updateWandbStatusIfChanged(ctx, client, wandb, statusBefore); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}

	if job.Status.Failed > 0 {
		logger.Info("MySQL init job failed")
		wandb.Status.Wandb.MySQLInit[key] = apiv2.MigrationJobStatus{
			Name:   jobName,
			Failed: true,
			Phase:  migrationPhaseFailed,
			Reason: "JobFailed",
		}
		if err := updateWandbStatusIfChanged(ctx, client, wandb, statusBefore); err != nil {
			return ctrl.Result{}, err
		}
		// We might want to return an error or just requeue
		return ctrl.Result{RequeueAfter: defaultRequeueDuration}, nil
	}

	logger.Info("MySQL init job still running")
	return ctrl.Result{RequeueAfter: defaultRequeueDuration}, nil
}
