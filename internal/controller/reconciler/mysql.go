package reconciler

import (
	"context"
	"fmt"

	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/controller/infra/managed/mysql/moco"
	"github.com/wandb/operator/pkg/utils"
	"github.com/wandb/operator/pkg/wandb/manifest"
	v1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

func managedMysqlWriteState(ctx context.Context, c client.Client, db *apiv2.MySQLInstance) []metav1.Condition {
	desired, confMap, err := moco.ToMocoMySQLClusterSpec(db, c.Scheme())
	if err != nil {
		return instanceError(err)
	}

	pw := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: db.Name + "-db-password", Namespace: db.Namespace}}
	err = c.Get(ctx, client.ObjectKeyFromObject(pw), pw)
	if err != nil && !errors.IsNotFound(err) {
		ctrl.LoggerFrom(ctx).Error(err, "failed to retrieve db password secret")
		return []metav1.Condition{{Type: common.ReconciledType, Status: metav1.ConditionFalse, Reason: common.ApiErrorReason}}
	}
	if errors.IsNotFound(err) {
		userPassword, err := utils.GenerateRandomPassword(32)
		if err != nil {
			return instanceError(err)
		}
		rootPassword, err := utils.GenerateRandomPassword(32)
		if err != nil {
			return instanceError(err)
		}
		pw.Labels = moco.InstanceLabels(db)
		pw.Data = map[string][]byte{
			"rootUser":     []byte("root"),
			"rootPassword": []byte(rootPassword),
			"rootHost":     []byte("%"),
			"password":     []byte(userPassword),
		}
		if err := common.SetInstanceController(db, c.Scheme(), pw); err != nil {
			return instanceError(err)
		}
		if err := c.Create(ctx, pw); err != nil {
			ctrl.LoggerFrom(ctx).Error(err, "failed to create db password secret")
			return []metav1.Condition{{Type: common.ReconciledType, Status: metav1.ConditionFalse, Reason: common.ApiErrorReason}}
		}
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

		// moco-writable has DDL/DML privileges on all non-system databases,
		// so CREATE DATABASE works. The Oracle-era CREATE USER + GRANT steps
		// are unnecessary — wandb connects directly as the secret's Username.
		mysqlCmd := `mysql -h "$MYSQL_HOST" -P "$MYSQL_PORT" -u "$MYSQL_USER" -p"$MYSQL_PWD" ` +
			`-e "CREATE DATABASE IF NOT EXISTS $MYSQL_DB;"`

		envFromConn := func(name, key string) corev1.EnvVar {
			return corev1.EnvVar{
				Name: name,
				ValueFrom: &corev1.EnvVarSource{
					SecretKeyRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: connSecretName},
						Key:                  key,
					},
				},
			}
		}

		job = &v1.Job{
			ObjectMeta: metav1.ObjectMeta{
				Name:      jobName,
				Namespace: wandb.Namespace,
				Labels: map[string]string{
					"app.kubernetes.io/managed-by": "wandb-operator",
					"app.kubernetes.io/instance":   wandb.Name,
					"app.kubernetes.io/component":  "moco-init",
				},
			},
			Spec: v1.JobSpec{
				Template: corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						// mysql-init runs before the W&B ServiceAccount exists, so set
						// pull secrets on the pod directly rather than via the SA.
						ImagePullSecrets: wandb.Spec.Global.ImagePullSecrets,
						RestartPolicy:    corev1.RestartPolicyOnFailure,
						Containers: []corev1.Container{
							{
								Name:    "moco-init",
								Image:   moco.MocoMySQLImage(mysqlManifestConfig(mfst, key).Images["mysql"], wandb.Spec.Global.ImageRegistry),
								Command: []string{"/bin/sh", "-c", mysqlCmd},
								Env: []corev1.EnvVar{
									envFromConn("MYSQL_HOST", "Host"),
									envFromConn("MYSQL_PORT", "Port"),
									envFromConn("MYSQL_USER", "Username"),
									envFromConn("MYSQL_PWD", "Password"),
									envFromConn("MYSQL_DB", "Database"),
								},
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
