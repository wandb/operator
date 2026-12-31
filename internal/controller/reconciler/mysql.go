package reconciler

import (
	"context"
	"fmt"

	mocov1beta2 "github.com/cybozu-go/moco/api/v1beta2"
	mococonstants "github.com/cybozu-go/moco/pkg/constants"
	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/controller/infra/external"
	externalmysql "github.com/wandb/operator/internal/controller/infra/external/mysql"
	"github.com/wandb/operator/internal/controller/infra/managed/mysql/moco"
	"github.com/wandb/operator/pkg/preflight"
	"github.com/wandb/operator/pkg/utils"
	"github.com/wandb/operator/pkg/wandb/manifest"
	"github.com/wandb/operator/pkg/wandb/sizing"
	"k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

func mysqlWriteState(
	ctx context.Context,
	client client.Client,
	wandb *apiv2.WeightsAndBiases,
	mfst manifest.Manifest,
) map[string][]metav1.Condition {
	out := map[string][]metav1.Condition{}
	for key, spec := range wandb.Spec.MySQL {
		switch {
		case spec.ManagedMysql != nil:
			if conds := gatePreflight(ctx, client, wandb, preflight.ManagedMysqlAPIsCheck,
				fmt.Sprintf("spec.mysql.%s.managedMysql", key), spec.ManagedMysql); conds != nil {
				out[key] = conds
				continue
			}
			out[key] = managedMysqlWriteState(ctx, client, wandb, spec.ManagedMysql, mfst)
		case spec.ExternalMysql != nil:
			m := spec.ExternalMysql
			if conds := gatePreflight(ctx, client, wandb, preflight.ExternalMysqlCheck,
				fmt.Sprintf("spec.mysql.%s.externalMysql", key), m,
				m.Host, m.Port, m.Database, m.Username, m.Password, m.Tls, m.SslCa, m.SslCert, m.SslKey); conds != nil {
				out[key] = conds
				continue
			}
			out[key] = externalmysql.WriteState(ctx, client, wandb, key, spec.ExternalMysql)
		}
	}
	return out
}

func mysqlReadState(
	ctx context.Context,
	client client.Client,
	wandb *apiv2.WeightsAndBiases,
	conditions map[string][]metav1.Condition,
) (map[string][]metav1.Condition, map[string]*apiv2.MysqlConnection) {
	outConds := map[string][]metav1.Condition{}
	outConns := map[string]*apiv2.MysqlConnection{}
	for key, spec := range wandb.Spec.MySQL {
		switch {
		case spec.ManagedMysql != nil:
			outConds[key], outConns[key] = managedMysqlReadState(ctx, client, wandb, spec.ManagedMysql, conditions[key])
		case spec.ExternalMysql != nil:
			outConds[key], outConns[key] = externalmysql.ReadState(ctx, client, wandb, key, conditions[key])
		default:
			outConds[key] = conditions[key]
		}
	}
	return outConds, outConns
}

func mysqlInferStatus(
	ctx context.Context,
	client client.Client,
	recorder record.EventRecorder,
	wandb *apiv2.WeightsAndBiases,
	conditions map[string][]metav1.Condition,
	infraConns map[string]*apiv2.MysqlConnection,
) (ctrl.Result, error) {
	if wandb.Status.MySQLStatus == nil {
		wandb.Status.MySQLStatus = map[string]apiv2.MysqlInfraStatus{}
	}
	var results []ctrl.Result
	var firstErr error
	for key, spec := range wandb.Spec.MySQL {
		var res ctrl.Result
		var err error
		switch {
		case spec.ManagedMysql != nil:
			res, err = managedMysqlInferStatus(ctx, client, recorder, wandb, key, conditions[key], infraConns[key])
		case spec.ExternalMysql != nil:
			res, err = externalMysqlInferStatus(ctx, client, wandb, key, conditions[key], infraConns[key])
		}
		results = append(results, res)
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return consolidateResults(results), firstErr
}

// runMysqlRetentionFinalizer applies the configured retention policy for a
// single MySQL instance during deletion.
func runMysqlRetentionFinalizer(ctx context.Context, c client.Client, wandb *apiv2.WeightsAndBiases, key string, spec apiv2.MySQLSpec) error {
	switch wandb.GetRetentionPolicy(mysqlInstanceInfraSpec(spec)).OnDelete {
	case apiv2.PurgeOnDelete:
		return mysqlPurgeFinalizer(ctx, c, wandb, key, spec)
	case apiv2.DetachOnDelete:
		return mysqlDetachFinalizer(ctx, c, wandb, key, spec)
	}
	return nil
}

func mysqlInstanceInfraSpec(spec apiv2.MySQLSpec) apiv2.ManagedInfraSpec {
	if spec.ManagedMysql != nil {
		return spec.ManagedMysql.ManagedInfraSpec
	}
	return apiv2.ManagedInfraSpec{}
}

func mysqlPurgeFinalizer(
	ctx context.Context,
	client client.Client,
	wandb *apiv2.WeightsAndBiases,
	key string,
	spec apiv2.MySQLSpec,
) error {
	if managed := spec.ManagedMysql; managed != nil {
		specNamespacedName := managedMysqlSpecNamespacedName(managed)
		onDeleteRule := moco.ToMysqlOnDeleteRule(wandb, wandb.GetRetentionPolicy(managed.ManagedInfraSpec))
		return moco.PurgeFinalizer(ctx, client, specNamespacedName, onDeleteRule)
	}
	if spec.ExternalMysql != nil {
		return externalmysql.DeleteConnectionSecret(ctx, client, wandb, key)
	}
	return nil
}

func mysqlDetachFinalizer(
	ctx context.Context,
	client client.Client,
	wandb *apiv2.WeightsAndBiases,
	_ string,
	spec apiv2.MySQLSpec,
) error {
	managed := spec.ManagedMysql
	if managed == nil {
		return nil
	}
	specNamespacedName := managedMysqlSpecNamespacedName(managed)
	return moco.DetachFinalizer(ctx, client, specNamespacedName, wandb)
}

// managed

func managedMysqlWriteState(
	ctx context.Context,
	client client.Client,
	wandb *apiv2.WeightsAndBiases,
	spec *apiv2.ManagedMysqlSpec,
	mfst manifest.Manifest,
) []metav1.Condition {
	var specNamespacedName = managedMysqlSpecNamespacedName(spec)
	logger := ctrl.LoggerFrom(ctx)

	dbPasswordSecret := &corev1.Secret{}
	err := client.Get(ctx, types.NamespacedName{Name: fmt.Sprintf("%s-%s", specNamespacedName.Name, "db-password"), Namespace: specNamespacedName.Namespace}, dbPasswordSecret)
	if err != nil {
		if errors.IsNotFound(err) {
			dbPasswordSecret.Name = fmt.Sprintf("%s-%s", specNamespacedName.Name, "db-password")
			dbPasswordSecret.Namespace = specNamespacedName.Namespace
			userPassword, err := utils.GenerateRandomPassword(32)
			if err != nil {
				logger.Error(err, "failed to generate random password")
				return []metav1.Condition{
					{
						Type:   common.ReconciledType,
						Status: metav1.ConditionFalse,
						Reason: common.ControllerErrorReason,
					},
				}
			}
			rootPassword, err := utils.GenerateRandomPassword(32)
			if err != nil {
				logger.Error(err, "failed to generate random password")
				return []metav1.Condition{
					{
						Type:   common.ReconciledType,
						Status: metav1.ConditionFalse,
						Reason: common.ControllerErrorReason,
					},
				}
			}

			dbPasswordSecret.Labels = moco.BuildWandbMysqlLabels(wandb)
			dbPasswordSecret.Data = map[string][]byte{
				"rootUser":     []byte("root"),
				"rootPassword": []byte(rootPassword),
				"rootHost":     []byte("%"),
				"password":     []byte(userPassword),
			}
			if err = client.Create(ctx, dbPasswordSecret); err != nil {
				logger.Error(err, "failed to create db password secret")
				return []metav1.Condition{
					{
						Type:   common.ReconciledType,
						Status: metav1.ConditionFalse,
						Reason: common.ApiErrorReason,
					},
				}
			}
		} else {
			logger.Error(err, "failed to retrieve db password secret")
			return []metav1.Condition{
				{
					Type:   common.ReconciledType,
					Status: metav1.ConditionFalse,
					Reason: common.ApiErrorReason,
				},
			}
		}
	}

	if conditions := moco.CheckDetached(ctx, client, specNamespacedName, wandb.GetUID(), spec.Replicas); conditions != nil {
		return conditions
	}

	var desired *mocov1beta2.MySQLCluster
	var confMap *corev1.ConfigMap
	desired, confMap, err = moco.ToMocoMySQLClusterSpec(ctx, *spec, wandb, client.Scheme(), mfst)
	if err != nil {
		logger.Error(err, "failed to translate moco spec")
		return []metav1.Condition{
			{
				Type:   common.ReconciledType,
				Status: metav1.ConditionFalse,
				Reason: common.ControllerErrorReason,
			},
		}
	}
	return moco.WriteState(ctx, client, specNamespacedName, desired, confMap, moco.BuildWandbMysqlLabels(wandb))
}

func managedMysqlReadState(
	ctx context.Context,
	client client.Client,
	wandb *apiv2.WeightsAndBiases,
	spec *apiv2.ManagedMysqlSpec,
	newConditions []metav1.Condition,
) ([]metav1.Condition, *apiv2.MysqlConnection) {
	specNamespacedName := managedMysqlSpecNamespacedName(spec)

	readConditions, newInfraConn := moco.ReadState(ctx, client, specNamespacedName, wandb, moco.ToMysqlOnDeleteRule(wandb, wandb.GetRetentionPolicy(spec.ManagedInfraSpec)))
	newConditions = append(newConditions, readConditions...)
	return newConditions, newInfraConn
}

func managedMysqlInferStatus(
	ctx context.Context,
	client client.Client,
	recorder record.EventRecorder,
	wandb *apiv2.WeightsAndBiases,
	key string,
	newConditions []metav1.Condition,
	newInfraConn *apiv2.MysqlConnection,
) (ctrl.Result, error) {
	statusBefore := wandb.DeepCopy().Status
	enabled := true
	oldStatus := wandb.Status.MySQLStatus[key]
	oldConditions := oldStatus.Conditions
	oldInfraConn := oldStatus.Connection

	updatedStatus, events, ctrlResult := moco.ComputeStatus(
		ctx,
		enabled,
		oldConditions,
		newConditions,
		utils.Coalesce(newInfraConn, &oldInfraConn),
		wandb.Generation,
	)

	for _, e := range events {
		recorder.Event(wandb, e.Type, e.Reason, e.Message)
	}
	// ComputeStatus only reads component conditions, so a blocked gate would otherwise leave a stale ready status.
	if preflightBlocked(newConditions) {
		updatedStatus.Ready = false
		updatedStatus.State = common.ErrorState
	}
	wandb.Status.MySQLStatus[key] = updatedStatus
	err := updateWandbStatusIfChanged(ctx, client, wandb, statusBefore)

	return ctrlResult, err
}

// external

func externalMysqlInferStatus(ctx context.Context, c client.Client, wandb *apiv2.WeightsAndBiases, key string, newConditions []metav1.Condition, newInfraConn *apiv2.MysqlConnection) (ctrl.Result, error) {
	statusBefore := wandb.DeepCopy().Status
	oldStatus := wandb.Status.MySQLStatus[key]
	oldInfraConn := oldStatus.Connection
	state, ready, updatedConditions := external.InferExternalStatus(oldStatus.Conditions, newConditions, wandb.Generation, newInfraConn != nil)
	conn := utils.Coalesce(newInfraConn, &oldInfraConn)

	wandb.Status.MySQLStatus[key] = apiv2.MysqlInfraStatus{
		WBInfraStatus: apiv2.WBInfraStatus{Ready: ready, State: state, Conditions: updatedConditions},
		Connection:    *conn,
	}
	return ctrl.Result{}, updateWandbStatusIfChanged(ctx, c, wandb, statusBefore)
}

// helpers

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
	cfg, _ := sizing.InfraSizingConfig(mfst.Mysql, key)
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

func externalMysqlPreflight(ctx context.Context, c client.Client, wandb *apiv2.WeightsAndBiases, key string, spec *apiv2.MysqlConnection) []metav1.Condition {
	if preflightSkipped(wandb, preflight.ExternalMysqlCheck) {
		return nil
	}
	inputVersion, err := secretInputVersion(ctx, c, wandb.Namespace,
		spec.Host, spec.Port, spec.Database, spec.Username, spec.Password, spec.Tls, spec.SslCa, spec.SslCert, spec.SslKey)
	if err != nil {
		return []metav1.Condition{{Type: common.ReconciledType, Status: metav1.ConditionFalse, Reason: common.ApiErrorReason}}
	}

	fieldPath := fmt.Sprintf("spec.mysql.%s.externalMysql", key)
	passed, msg, err := runPreflightOnce(ctx, c, wandb, preflight.Checks[preflight.ExternalMysqlCheck], fieldPath, spec, inputVersion)
	if err != nil {
		return []metav1.Condition{{Type: common.ReconciledType, Status: metav1.ConditionFalse, Reason: common.ApiErrorReason}}
	}
	if !passed {
		return []metav1.Condition{{Type: common.ReconciledType, Status: metav1.ConditionFalse, Reason: common.PreflightFailedReason, Message: msg}}
	}
	return nil
}
