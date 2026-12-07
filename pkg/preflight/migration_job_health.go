package preflight

import (
	"context"
	"fmt"
	"sort"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	migrationManagedByLabel = "app.kubernetes.io/managed-by"
	migrationInstanceLabel  = "app.kubernetes.io/instance"
	migrationComponentLabel = "app.kubernetes.io/component"
	migrationManagedByValue = "wandb-operator"
	migrationComponentValue = "migration"
)

// RunMigrationJobHealthCheck reports failed migration work and prevents a
// server-version change from reusing an immutable Job created for an old version.
func RunMigrationJobHealthCheck(
	ctx context.Context,
	spec *apiv2.WeightsAndBiasesSpec,
	env Env,
) Result {
	if spec == nil {
		return NewResult(MigrationJobHealthCheck, OutcomeUnknown, "candidate spec is not available")
	}
	if env.Reader == nil {
		return NewResult(MigrationJobHealthCheck, OutcomeSkipped, "cluster reads are not available")
	}
	if env.CRName == "" || env.Namespace == "" {
		return NewResult(MigrationJobHealthCheck, OutcomeFail,
			"metadata.name and metadata.namespace are required to inspect migration health")
	}

	key := types.NamespacedName{Namespace: env.Namespace, Name: env.CRName}
	liveResource := &unstructured.Unstructured{}
	liveResource.SetGroupVersionKind(apiv2.GroupVersion.WithKind("WeightsAndBiases"))
	if err := env.Reader.Get(ctx, key, liveResource); err != nil {
		if apierrors.IsNotFound(err) {
			return NewResult(MigrationJobHealthCheck, OutcomePass,
				fmt.Sprintf("no live CR exists at %s, so there is no existing migration to inspect", key.String()))
		}
		return NewResult(MigrationJobHealthCheck, OutcomeUnknown,
			fmt.Sprintf("read live WeightsAndBiases CR %s: %v", key.String(), err))
	}

	var live apiv2.WeightsAndBiases
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(liveResource.Object, &live); err != nil {
		return NewResult(MigrationJobHealthCheck, OutcomeUnknown,
			fmt.Sprintf("decode live WeightsAndBiases CR %s: %v", key.String(), err))
	}

	jobs := &batchv1.JobList{}
	if err := env.Reader.List(ctx, jobs, client.InNamespace(env.Namespace)); err != nil {
		return NewResult(MigrationJobHealthCheck, OutcomeUnknown,
			fmt.Sprintf("list migration Jobs in namespace %s: %v", env.Namespace, err))
	}

	status := live.Status.Wandb.Migration
	statusJobNames := migrationStatusJobNames(status, env.CRName)
	var migrationJobs []batchv1.Job
	for i := range jobs.Items {
		job := &jobs.Items[i]
		if migrationJobForCR(job, env.CRName, statusJobNames) {
			migrationJobs = append(migrationJobs, *job)
		}
	}
	sort.Slice(migrationJobs, func(i, j int) bool { return migrationJobs[i].Name < migrationJobs[j].Name })

	failedDetails := migrationFailureDetails(status, migrationJobs, env.CRName)
	liveVersion := strings.TrimSpace(live.Spec.Wandb.Version)
	candidateVersion := strings.TrimSpace(spec.Wandb.Version)
	versionChange := candidateVersion != liveVersion
	statusFailed := strings.EqualFold(status.Phase, "Failed") || strings.EqualFold(status.Reason, "Failed")

	if versionChange && (statusFailed || len(migrationJobs) > 0 || len(failedDetails) > 0) {
		problems := migrationHealthProblems(statusFailed, migrationJobs, failedDetails)
		return NewResult(MigrationJobHealthCheck, OutcomeFail, fmt.Sprintf(
			"cannot change spec.wandb.version from %q to %q while %s; migration Jobs are immutable and reused by name. Resolve the current migration, delete failed Jobs so the operator can recreate them, and wait for migration success before retrying the version change",
			liveVersion, candidateVersion, strings.Join(problems, "; ")))
	}

	if statusFailed || len(failedDetails) > 0 {
		problems := migrationHealthProblems(statusFailed, nil, failedDetails)
		return NewResult(MigrationJobHealthCheck, OutcomePass,
			"warning: "+strings.Join(problems, "; ")+". Delete failed migration Jobs so the operator can recreate them, then wait for the migration to succeed before changing spec.wandb.version")
	}

	if versionChange {
		return NewResult(MigrationJobHealthCheck, OutcomePass, fmt.Sprintf(
			"no failed or stale migration Jobs block the version change from %q to %q", liveVersion, candidateVersion))
	}
	return NewResult(MigrationJobHealthCheck, OutcomePass,
		fmt.Sprintf("no failed migration status or Jobs were found for live CR %s", key.String()))
}

func migrationStatusJobNames(status apiv2.WandbMigrationStatus, crName string) map[string]bool {
	names := make(map[string]bool, len(status.Jobs))
	for logicalName, job := range status.Jobs {
		if job.Name != "" {
			names[job.Name] = true
			continue
		}
		if logicalName != "" {
			names[crName+"-"+logicalName] = true
		}
	}
	return names
}

func migrationJobForCR(job *batchv1.Job, crName string, statusJobNames map[string]bool) bool {
	labels := job.GetLabels()
	if labels[migrationManagedByLabel] == migrationManagedByValue &&
		labels[migrationInstanceLabel] == crName &&
		labels[migrationComponentLabel] == migrationComponentValue {
		return true
	}
	if statusJobNames[job.Name] {
		return true
	}
	return job.Name == crName+"-gorilla"
}

func migrationFailureDetails(status apiv2.WandbMigrationStatus, jobs []batchv1.Job, crName string) []string {
	details := map[string]string{}
	for logicalName, job := range status.Jobs {
		if !job.Failed && !strings.EqualFold(job.Phase, "Failed") {
			continue
		}
		name := job.Name
		if name == "" {
			name = logicalName
			if logicalName != "" {
				name = crName + "-" + logicalName
			}
		}
		details[name] = migrationFailureDetail(name, job.Reason, job.Message)
	}
	for i := range jobs {
		job := &jobs[i]
		failed, reason, message := failedMigrationJob(job)
		if failed {
			details[job.Name] = migrationFailureDetail(job.Name, reason, message)
		}
	}

	result := make([]string, 0, len(details))
	for _, detail := range details {
		result = append(result, detail)
	}
	sort.Strings(result)
	return result
}

func failedMigrationJob(job *batchv1.Job) (bool, string, string) {
	for _, condition := range job.Status.Conditions {
		if condition.Type == batchv1.JobFailed && condition.Status == corev1.ConditionTrue {
			return true, condition.Reason, condition.Message
		}
	}
	return false, "", ""
}

func migrationFailureDetail(name, reason, message string) string {
	detail := "migration Job " + name + " failed"
	switch {
	case message != "" && reason != "":
		return fmt.Sprintf("%s (%s: %s)", detail, reason, message)
	case message != "":
		return fmt.Sprintf("%s (%s)", detail, message)
	case reason != "":
		return fmt.Sprintf("%s (%s)", detail, reason)
	default:
		return detail
	}
}

func migrationHealthProblems(statusFailed bool, jobs []batchv1.Job, failedDetails []string) []string {
	var problems []string
	if statusFailed {
		problems = append(problems, "the live CR migration status is Failed")
	}
	if len(jobs) > 0 {
		names := make([]string, len(jobs))
		for i := range jobs {
			names[i] = jobs[i].Namespace + "/" + jobs[i].Name
		}
		problems = append(problems, "existing migration Jobs would be stale for the requested version: "+strings.Join(names, ", "))
	}
	problems = append(problems, failedDetails...)
	return problems
}
