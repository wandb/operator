package bufstream

import (
	"context"
	"errors"

	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/controller/infra/objectstore"
	"github.com/wandb/operator/internal/logx"
	"github.com/wandb/operator/pkg/utils"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// MatchesRecordedStorage ties both adoption and recovery to the broker's own
// ConfigMap. A same-name replacement is not evidence of the original location.
func MatchesRecordedStorage(instance *apiv2.BufstreamInstance, current *corev1.ConfigMap, storage objectstore.ConnInfo) bool {
	if current == nil || current.UID == "" || current.UID != instance.Status.Resources["ConfigMap/"+current.Name] ||
		!current.DeletionTimestamp.IsZero() || len(current.OwnerReferences) != 1 || !metav1.IsControlledBy(current, instance) {
		return false
	}
	return matchesStorageLocation(current.Data[ConfigFileName], instance.Name, storage)
}

func WriteInstance(ctx context.Context, cl client.Client, instance *apiv2.BufstreamInstance, connection *corev1.Secret) []metav1.Condition {
	ctx, _ = logx.WithSlog(ctx, logx.Kafka)
	nsnBuilder := CreateNsNameBuilder(client.ObjectKeyFromObject(instance))
	storage, err := objectstore.ResolveSecret(ctx, connection)
	if err != nil {
		return translateError(err)
	}
	// Use the same ConfigMap for region recovery, destination validation and the write.
	implicitRegion := instance.Status.Adopted && storage.NativeS3() && storage.Region == ""
	recorded := instance.Status.Resources["ConfigMap/"+nsnBuilder.ConfigMapName()]
	if implicitRegion && recorded == "" {
		return translateError(errors.New("cannot infer a region without the adopted broker ConfigMap"))
	}
	current := &corev1.ConfigMap{}
	found, err := common.GetResource(ctx, cl, nsnBuilder.ConfigMapNsName(), ConfigMapResourceType, current)
	if err != nil {
		return translateError(err)
	}
	if !found {
		if recorded != "" {
			return translateError(errors.New("cannot verify Bufstream object store without the recorded ConfigMap"))
		}
		current = nil
	}
	// Beta.9 and beta.10 defaulted an empty resolved AWS region, including
	// empty values from Secrets. Never infer a region for a fresh broker.
	if implicitRegion {
		storage.Region = objectstore.DefaultRegion
		if !MatchesRecordedStorage(instance, current, storage) {
			return translateError(errors.New("cannot verify the adopted Bufstream AWS region against the original broker ConfigMap"))
		}
	}

	credsSecret, err := ToCredentialsSecret(instance, nsnBuilder, storage, cl.Scheme())
	if err != nil {
		return translateError(err)
	}
	configMap, err := ToConfigMap(instance, nsnBuilder, storage, cl.Scheme())
	if err != nil {
		return translateError(err)
	}
	if current != nil && current.Data[ConfigFileName] != configMap.Data[ConfigFileName] &&
		!matchesStorageLocation(current.Data[ConfigFileName], nsnBuilder.BufstreamName(), storage) {
		return translateError(errors.New("the Bufstream object store location is immutable and must match the existing broker ConfigMap"))
	}
	serviceAccount, err := ToServiceAccount(instance, nsnBuilder, storage, cl.Scheme())
	if err != nil {
		return translateError(err)
	}
	// On OpenShift, bind the SA to nonroot-v2 so broker runs as its fixed UID.
	var sccRoleBinding *rbacv1.RoleBinding
	if utils.IsOpenShift() {
		sccRoleBinding, err = ToSccRoleBinding(instance, nsnBuilder, cl.Scheme())
		if err != nil {
			return translateError(err)
		}
	}
	etcdApp, err := ToEtcdApplication(instance, nsnBuilder, cl.Scheme())
	if err != nil {
		return translateError(err)
	}
	bufstreamApp, err := ToBufstreamApplication(instance, nsnBuilder, storage, false, cl.Scheme())
	if err != nil {
		return translateError(err)
	}

	// Broker credentials are environment variables. Updating the Secret alone
	// would leave running processes using the old keys. Keep etcd untouched.
	bufstreamApp.Spec.PodTemplate.Annotations = map[string]string{"apps.wandb.com/object-store-version": connection.ResourceVersion}

	results := []metav1.Condition{
		{Type: ObjectStoreReadyType, Status: metav1.ConditionTrue, Reason: common.ResourceExistsReason},
	}
	if failed := writeResource(ctx, cl, common.ReconciledType, SecretResourceType, credsSecret, &corev1.Secret{}); len(failed) > 0 {
		return append(results, failed...)
	}
	if _, err := common.CrudResource(ctx, cl, configMap, current); err != nil {
		return append(results, metav1.Condition{Type: common.ReconciledType, Status: metav1.ConditionFalse, Reason: common.ApiErrorReason})
	}
	if err := common.WriteInstanceServiceAccount(ctx, cl, serviceAccount); err != nil {
		return append(results, metav1.Condition{
			Type: common.ReconciledType, Status: metav1.ConditionFalse, Reason: common.ApiErrorReason, Message: err.Error(),
		})
	}
	if sccRoleBinding != nil {
		if failed := writeResource(ctx, cl, common.ReconciledType, RoleBindingResourceType, sccRoleBinding, &rbacv1.RoleBinding{}); len(failed) > 0 {
			return append(results, failed...)
		}
	}
	results = append(results, writeResource(ctx, cl, EtcdApplicationType, ApplicationResourceType, etcdApp, &apiv2.Application{})...)
	results = append(results, writeResource(ctx, cl, BufstreamApplicationType, ApplicationResourceType, bufstreamApp, &apiv2.Application{})...)

	return results
}

// translateError wraps an error as a failed Reconciled condition.
func translateError(err error) []metav1.Condition {
	return []metav1.Condition{
		{Type: common.ReconciledType, Status: metav1.ConditionFalse, Reason: common.ControllerErrorReason, Message: err.Error()},
	}
}

// writeResource gets the current object, runs the generic CRUD, and maps the
// resulting action onto a status condition of the given type.
func writeResource[T client.Object](
	ctx context.Context,
	cl client.Client,
	conditionType string,
	resourceType string,
	desired T,
	actual T,
) []metav1.Condition {
	found, err := common.GetResource(ctx, cl, client.ObjectKeyFromObject(desired), resourceType, actual)
	if err != nil {
		return []metav1.Condition{
			{Type: common.ReconciledType, Status: metav1.ConditionFalse, Reason: common.ApiErrorReason, Message: err.Error()},
		}
	}
	if !found {
		var zero T
		actual = zero
	}

	action, err := common.CrudResource(ctx, cl, desired, actual)
	if err != nil {
		return []metav1.Condition{
			{Type: common.ReconciledType, Status: metav1.ConditionFalse, Reason: common.ApiErrorReason},
		}
	}

	if conditionType == common.ReconciledType {
		// Supporting resources only report reconcile success/failure.
		return nil
	}

	return []metav1.Condition{actionToCondition(conditionType, action)}
}

// actionToCondition maps a CRUD action onto the status condition it implies.
func actionToCondition(conditionType string, action common.CrudAction) metav1.Condition {
	switch action {
	case common.CreateAction:
		return metav1.Condition{Type: conditionType, Status: metav1.ConditionFalse, Reason: common.PendingCreateReason}
	case common.DeleteAction:
		return metav1.Condition{Type: conditionType, Status: metav1.ConditionFalse, Reason: common.PendingDeleteReason}
	case common.UpdateAction, common.UnchangedAction:
		return metav1.Condition{Type: conditionType, Status: metav1.ConditionTrue, Reason: common.ResourceExistsReason}
	default:
		return metav1.Condition{Type: conditionType, Status: metav1.ConditionFalse, Reason: common.NoResourceReason}
	}
}
