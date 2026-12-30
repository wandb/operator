/*
Copyright 2025.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package v2

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/Masterminds/semver/v3"
	v1 "github.com/wandb/operator/api/v1"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity"
	"github.com/wandb/operator/internal/controller/infra/managed/kafka/bufstream"
	"github.com/wandb/operator/internal/controller/infra/managed/mysql/moco"
	"github.com/wandb/operator/internal/controller/infra/managed/objectstore/seaweedfs"
	"github.com/wandb/operator/internal/controller/infra/managed/redis/opstree"
	"github.com/wandb/operator/internal/controller/reconciler"
	"github.com/wandb/operator/internal/logx"
	"github.com/wandb/operator/pkg/observability/supportbundle"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	appsv2 "github.com/wandb/operator/api/v2"
)

// SetupWeightsAndBiasesWebhookWithManager registers the webhook for WeightsAndBiases in the manager.
func SetupWeightsAndBiasesWebhookWithManager(mgr ctrl.Manager) error {
	reader := mgr.GetAPIReader()
	mgr.GetWebhookServer().Register("/validate-instance-retention", &admission.Webhook{Handler: instanceDeleteGuard{reader: reader}})
	return ctrl.NewWebhookManagedBy(mgr).For(&appsv2.WeightsAndBiases{}).
		WithValidator(&WeightsAndBiasesCustomValidator{reader: reader, scheme: mgr.GetScheme()}).
		WithDefaulter(&WeightsAndBiasesCustomDefaulter{}).
		Complete()
}

// TODO(user): EDIT THIS FILE!  THIS IS SCAFFOLDING FOR YOU TO OWN!

// +kubebuilder:webhook:path=/mutate-apps-wandb-com-v2-weightsandbiases,mutating=true,failurePolicy=fail,sideEffects=None,groups=apps.wandb.com,resources=weightsandbiases,verbs=create;update,versions=v2,name=mweightsandbiases-v2.kb.io,admissionReviewVersions=v1

// WeightsAndBiasesCustomDefaulter struct is responsible for setting default values on the custom resource of the
// Kind WeightsAndBiases when those are created or updated.
//
// NOTE: The +kubebuilder:object:generate=false marker prevents controller-gen from generating DeepCopy methods,
// as it is used only for temporary operations and does not need to be deeply copied.
type WeightsAndBiasesCustomDefaulter struct {
	// TODO(user): Add more fields as needed for defaulting
}

var _ webhook.CustomDefaulter = &WeightsAndBiasesCustomDefaulter{}

// Default implements webhook.CustomDefaulter so a webhook will be registered for the Kind WeightsAndBiases.
func (d *WeightsAndBiasesCustomDefaulter) Default(ctx context.Context, obj runtime.Object) error {
	_, log := logx.WithSlog(ctx, logx.DefaultingWebhook)
	wandb, ok := obj.(*appsv2.WeightsAndBiases)

	if !ok {
		return fmt.Errorf("expected an WeightsAndBiases object but got %T", obj)
	}
	log.Info("Defaulting for WeightsAndBiases", "name", wandb.GetName())

	if wandb.Spec.Size == "" {
		wandb.Spec.Size = appsv2.SizeDev
	}
	wandb.Spec.Size = wandb.Spec.Size.Canonical()

	if wandb.Spec.RetentionPolicy.OnDelete == "" {
		wandb.Spec.RetentionPolicy.OnDelete = appsv2.DetachOnDelete
	}

	if wandb.Spec.Affinity == nil {
		wandb.Spec.Affinity = &corev1.Affinity{}
	}

	if wandb.Spec.Tolerations == nil {
		wandb.Spec.Tolerations = &[]corev1.Toleration{}
	}

	if wandb.Spec.Networking.Mode == appsv2.NetworkingModeIngress &&
		wandb.Spec.Networking.Ingress != nil &&
		wandb.Spec.Networking.Ingress.Managed == nil {
		wandb.Spec.Networking.Ingress.Managed = ptr.To(true)
	}

	if wandb.Spec.Wandb.Features == nil {
		wandb.Spec.Wandb.Features = make(map[string]bool)
	}

	if wandb.Spec.Wandb.ManifestRepository == "" {
		// Default the manifest location to where wsm mirrors it, next to the
		// images: <spec.global.imageRegistry>/wandb/server-manifest.
		wandb.Spec.Wandb.ManifestRepository = appsv2.ManifestRepositoryFor(wandb.Spec.Global.ImageRegistry)
	}

	if !strings.Contains(wandb.Spec.Wandb.ManifestRepository, "://") {
		// Prepend a default scheme (e.g., oci://) to ensure proper parsing of the host.
		wandb.Spec.Wandb.ManifestRepository = "oci://" + wandb.Spec.Wandb.ManifestRepository
	}

	if wandb.Spec.Wandb.InternalServiceAuth.Enabled == nil {
		wandb.Spec.Wandb.InternalServiceAuth.Enabled = ptr.To(true)
	}

	if wandb.Spec.Wandb.InternalServiceAuth.OIDCIssuer == "" && wandb.Spec.Wandb.InternalServiceAuth.Enabled != nil && *wandb.Spec.Wandb.InternalServiceAuth.Enabled {
		wandb.Spec.Wandb.InternalServiceAuth.OIDCIssuer = "https://kubernetes.default.svc.cluster.local"
	}

	if wandb.Spec.Wandb.ServiceAccount.Create == nil {
		wandb.Spec.Wandb.ServiceAccount.Create = ptr.To(true)
	}

	if wandb.Spec.Wandb.ServiceAccount.ServiceAccountName == "" {
		wandb.Spec.Wandb.ServiceAccount.ServiceAccountName = "wandb-app"
	}

	if wandb.Status.Wandb.Applications == nil {
		wandb.Status.Wandb.Applications = make(map[string]appsv2.ApplicationStatus)
	}

	applyMySQLDefaults(wandb)
	var previous appsv2.WeightsAndBiases
	if req, err := admission.RequestFromContext(ctx); err == nil && len(req.OldObject.Raw) > 0 {
		if err := json.Unmarshal(req.OldObject.Raw, &previous); err != nil {
			return fmt.Errorf("decode previous Redis settings: %w", err)
		}
	}
	applyRedisDefaults(wandb, previous.Spec.Redis)
	applyKafkaDefaults(wandb)
	applyObjectStoreDefaults(wandb)
	applyClickHouseDefaults(wandb)
	applyProbeDefaults(wandb)

	normalizeConnections(wandb)

	if defaultStore, ok := wandb.Spec.ObjectStore["default"]; ok && defaultStore.ManagedObjectStore != nil {
		wandb.Spec.Wandb.BucketProxy = true
	}

	return nil
}

// TODO(user): change verbs to "verbs=create;update;delete" if you want to enable deletion validation.
// NOTE: If you want to customise the 'path', use the flags '--defaulting-path' or '--validation-path'.
// +kubebuilder:webhook:path=/validate-apps-wandb-com-v2-weightsandbiases,mutating=false,failurePolicy=fail,sideEffects=None,groups=apps.wandb.com,resources=weightsandbiases,verbs=create;update,versions=v2,name=vweightsandbiases-v2.kb.io,admissionReviewVersions=v1

// WeightsAndBiasesCustomValidator struct is responsible for validating the WeightsAndBiases resource
// when it is created, updated, or deleted.
//
// NOTE: The +kubebuilder:object:generate=false marker prevents controller-gen from generating DeepCopy methods,
// as this struct is used only for temporary operations and does not need to be deeply copied.
type WeightsAndBiasesCustomValidator struct {
	reader client.Reader
	scheme *runtime.Scheme
}

var _ webhook.CustomValidator = &WeightsAndBiasesCustomValidator{}

// ValidateCreate implements webhook.CustomValidator so a webhook will be registered for the type WeightsAndBiases.
func (v *WeightsAndBiasesCustomValidator) ValidateCreate(ctx context.Context, obj runtime.Object) (admission.Warnings, error) {
	ctx, log := logx.WithSlog(ctx, logx.ValidatingWebhook)
	wandb, ok := obj.(*appsv2.WeightsAndBiases)
	if !ok {
		return nil, fmt.Errorf("expected a WeightsAndBiases object but got %T", obj)
	}
	log.Info("Validation for WeightsAndBiases upon creation", "name", wandb.GetName())

	return v.validateSpec(ctx, wandb, nil)
}

// ValidateUpdate implements webhook.CustomValidator so a webhook will be registered for the type WeightsAndBiases.
func (v *WeightsAndBiasesCustomValidator) ValidateUpdate(ctx context.Context, oldObj, newObj runtime.Object) (admission.Warnings, error) {
	ctx, log := logx.WithSlog(ctx, logx.ValidatingWebhook)
	newWandb, ok := newObj.(*appsv2.WeightsAndBiases)
	if !ok {
		return nil, fmt.Errorf("expected a WeightsAndBiases object for the newObj but got %T", newObj)
	}
	oldWandb, ok := oldObj.(*appsv2.WeightsAndBiases)
	if !ok {
		return nil, fmt.Errorf("expected a WeightsAndBiases object for the oldObj but got %T", oldObj)
	}
	log.Info("Validation for WeightsAndBiases upon update", "name", newWandb.GetName())

	var specWarnings, changeWarnings admission.Warnings
	var err error

	log.Info("validate V2 update", "name", newWandb.Name)

	if specWarnings, err = v.validateSpec(ctx, newWandb, oldWandb); err != nil {
		return specWarnings, err
	}
	changeWarnings, err = v.validateChanges(ctx, newWandb, oldWandb)
	return append(specWarnings, changeWarnings...), err
}

// ValidateDelete implements webhook.CustomValidator so a webhook will be registered for the type WeightsAndBiases.
func (v *WeightsAndBiasesCustomValidator) ValidateDelete(ctx context.Context, obj runtime.Object) (admission.Warnings, error) {
	_, log := logx.WithSlog(ctx, logx.ValidatingWebhook)
	weightsandbiases, ok := obj.(*appsv2.WeightsAndBiases)
	if !ok {
		return nil, fmt.Errorf("expected a WeightsAndBiases object but got %T", obj)
	}
	log.Info("Validation for WeightsAndBiases upon deletion", "name", weightsandbiases.GetName())

	// TODO(user): fill in your validation logic upon object deletion.

	return nil, nil
}

func applyMySQLDefaults(wandb *appsv2.WeightsAndBiases) {
	if wandb.Spec.MySQL == nil {
		wandb.Spec.MySQL = map[string]appsv2.MySQLSpec{}
	}
	if len(wandb.Spec.MySQL) == 0 {
		wandb.Spec.MySQL[appsv2.DefaultInstanceName] = appsv2.MySQLSpec{ManagedMysql: &appsv2.ManagedMysqlSpec{Telemetry: appsv2.Telemetry{Enabled: true}}}
	}

	for key, spec := range wandb.Spec.MySQL {
		if spec.ExternalMysql != nil {
			continue
		}
		if spec.ManagedMysql == nil {
			spec.ManagedMysql = &appsv2.ManagedMysqlSpec{Telemetry: appsv2.Telemetry{Enabled: true}}
		}
		if spec.ManagedMysql.Name == "" {
			spec.ManagedMysql.Name = moco.DefaultSpecName(wandb.Name, key)
		}
		if spec.ManagedMysql.Namespace == "" {
			spec.ManagedMysql.Namespace = wandb.Namespace
		}
		wandb.Spec.MySQL[key] = spec
	}
}

func applyRedisDefaults(wandb *appsv2.WeightsAndBiases, previous map[string]appsv2.RedisSpec) {
	if wandb.Spec.Redis == nil {
		wandb.Spec.Redis = map[string]appsv2.RedisSpec{}
	}
	if len(wandb.Spec.Redis) == 0 {
		wandb.Spec.Redis[appsv2.DefaultInstanceName] = appsv2.RedisSpec{ManagedRedis: &appsv2.ManagedRedisSpec{Telemetry: appsv2.Telemetry{Enabled: true}}}
	}

	for key, spec := range wandb.Spec.Redis {
		if spec.ExternalRedis != nil {
			continue
		}
		if spec.ManagedRedis == nil {
			spec.ManagedRedis = &appsv2.ManagedRedisSpec{Telemetry: appsv2.Telemetry{Enabled: true}}
		}
		if spec.ManagedRedis.Name == "" {
			spec.ManagedRedis.Name = opstree.DefaultSpecName(wandb.Name, key)
		}
		if spec.ManagedRedis.Namespace == "" {
			spec.ManagedRedis.Namespace = wandb.Namespace
		}
		// Size changes must never switch a running beta standalone onto empty storage.
		if old := previous[key].ManagedRedis; old != nil {
			spec.ManagedRedis.Sentinel.Enabled = old.Sentinel.Enabled
		} else {
			spec.ManagedRedis.Sentinel.Enabled = true
		}
		applyManagedServiceAccountDefaults(&spec.ManagedRedis.ServiceAccount, spec.ManagedRedis.Name)
		wandb.Spec.Redis[key] = spec
	}
}

func applyKafkaDefaults(wandb *appsv2.WeightsAndBiases) {
	if wandb.Spec.Kafka.ManagedKafka == nil {
		wandb.Spec.Kafka.ManagedKafka = &appsv2.ManagedKafkaSpec{Telemetry: appsv2.Telemetry{Enabled: true}}
	}

	spec := wandb.Spec.Kafka.ManagedKafka

	if spec.Name == "" {
		spec.Name = bufstream.DefaultSpecName(wandb.Name, appsv2.DefaultInstanceName)
	}

	if spec.Namespace == "" {
		spec.Namespace = wandb.Namespace
	}

	applyManagedServiceAccountDefaults(&spec.ServiceAccount, spec.Name)
}

func applyObjectStoreDefaults(wandb *appsv2.WeightsAndBiases) {
	if wandb.Spec.ObjectStore == nil {
		wandb.Spec.ObjectStore = map[string]appsv2.ObjectStoreSpec{}
	}
	if len(wandb.Spec.ObjectStore) == 0 {
		wandb.Spec.ObjectStore[appsv2.DefaultInstanceName] = appsv2.ObjectStoreSpec{ManagedObjectStore: &appsv2.ManagedObjectStoreSpec{Telemetry: appsv2.Telemetry{Enabled: true}}}
	}

	for key, spec := range wandb.Spec.ObjectStore {
		if spec.ExternalObjectStore != nil {
			continue
		}
		if spec.ManagedObjectStore == nil {
			spec.ManagedObjectStore = &appsv2.ManagedObjectStoreSpec{Telemetry: appsv2.Telemetry{Enabled: true}}
		}
		managed := spec.ManagedObjectStore
		if managed.Name == "" {
			managed.Name = seaweedfs.DefaultSpecName(wandb.Name, key)
		}
		if managed.Namespace == "" {
			managed.Namespace = wandb.Namespace
		}
		if managed.Config.AccessKey == "" && managed.Config.RootUser != "" { //nolint:staticcheck
			managed.Config.AccessKey = managed.Config.RootUser //nolint:staticcheck
		}
		if managed.Config.AccessKey == "" {
			managed.Config.AccessKey = "admin"
		}
		applyManagedServiceAccountDefaults(&managed.ServiceAccount, managed.Name)
		wandb.Spec.ObjectStore[key] = spec
	}
}

func applyClickHouseDefaults(wandb *appsv2.WeightsAndBiases) {
	if wandb.Spec.ClickHouse == nil {
		wandb.Spec.ClickHouse = map[string]appsv2.ClickHouseSpec{}
	}
	if len(wandb.Spec.ClickHouse) == 0 {
		wandb.Spec.ClickHouse[appsv2.DefaultInstanceName] = appsv2.ClickHouseSpec{ManagedClickHouse: &appsv2.ManagedClickHouseSpec{Telemetry: appsv2.Telemetry{Enabled: true}}}
	}

	for key, spec := range wandb.Spec.ClickHouse {
		if spec.ExternalClickHouse != nil {
			continue
		}
		if spec.ManagedClickHouse == nil {
			spec.ManagedClickHouse = &appsv2.ManagedClickHouseSpec{Telemetry: appsv2.Telemetry{Enabled: true}}
		}
		if spec.ManagedClickHouse.Name == "" {
			spec.ManagedClickHouse.Name = altinity.DefaultSpecName(wandb.Name, key)
		}
		if spec.ManagedClickHouse.Namespace == "" {
			spec.ManagedClickHouse.Namespace = wandb.Namespace
		}
		applyManagedServiceAccountDefaults(&spec.ManagedClickHouse.ServiceAccount, spec.ManagedClickHouse.Name)
		applyManagedServiceAccountDefaults(&spec.ManagedClickHouse.Keeper.ServiceAccount, altinity.KeeperNsName(spec.ManagedClickHouse).Name)
		wandb.Spec.ClickHouse[key] = spec
	}
}

func applyManagedServiceAccountDefaults(serviceAccount *appsv2.ManagedServiceAccountSpec, defaultName string) {
	if serviceAccount.Create == nil {
		serviceAccount.Create = ptr.To(true)
	}
	if serviceAccount.ServiceAccountName == "" {
		serviceAccount.ServiceAccountName = defaultName
	}
}

// validateSpec validates the (already defaulted) spec. oldWandb is nil on
// create; update rules use it to skip values unchanged from the stored object.
func (v *WeightsAndBiasesCustomValidator) validateSpec(ctx context.Context, newWandb, oldWandb *appsv2.WeightsAndBiases) (admission.Warnings, error) {
	var allErrors field.ErrorList
	var warnings admission.Warnings

	if err := reconciler.ValidateInfraServiceAccounts(newWandb, nil); err != nil {
		allErrors = append(allErrors, field.Forbidden(field.NewPath("spec"), err.Error()))
	}
	allErrors = append(allErrors, validateWandbSpec(newWandb)...)
	allErrors = append(allErrors, validateMySQLSpec(newWandb)...)
	allErrors = append(allErrors, validateRedisSpec(newWandb)...)
	allErrors = append(allErrors, validateObjectStoreSpec(newWandb)...)
	allErrors = append(allErrors, validateClickHouseSpec(newWandb)...)
	allErrors = append(allErrors, validateOIDCSpec(newWandb)...)
	allErrors = append(allErrors, validateNotificationSpec(newWandb)...)
	allErrors = append(allErrors, validateInfraNames(newWandb, oldWandb)...)
	networkingErrors, networkingWarnings := validateNetworkingSpec(newWandb)
	allErrors = append(allErrors, networkingErrors...)
	warnings = append(warnings, networkingWarnings...)
	allErrors = append(allErrors, validateProxySpec(newWandb)...)
	supportBundleErrors, supportBundleWarnings := validateSupportBundleSpec(newWandb, oldWandb)
	allErrors = append(allErrors, supportBundleErrors...)
	warnings = append(warnings, supportBundleWarnings...)

	if len(allErrors) == 0 {
		allErrors = v.validateReattachment(ctx, newWandb, oldWandb)
	}
	if len(allErrors) == 0 {
		return warnings, nil
	}

	return warnings, apierrors.NewInvalid(
		schema.GroupKind{Group: "apps.wandb.com", Kind: "WeightsAndBiases"},
		newWandb.Name,
		allErrors,
	)
}

// validateSupportBundleSpec catches selector typos at apply time instead of in a failed collector Job
func validateSupportBundleSpec(wandb, oldWandb *appsv2.WeightsAndBiases) (field.ErrorList, admission.Warnings) {
	var errors field.ErrorList
	var warnings admission.Warnings
	// A collision on a beta install must not block finalizer updates.
	if err := reconciler.CheckSupportBundleAccount(wandb); err != nil &&
		(oldWandb == nil || !equality.Semantic.DeepEqual(oldWandb.Spec, wandb.Spec)) {
		errors = append(errors, field.Forbidden(field.NewPath("spec"), err.Error()))
	}
	if version := wandb.Spec.SupportBundle.Version; version != "" && ptr.Deref(wandb.Spec.SupportBundle.Enabled, false) && (oldWandb == nil ||
		oldWandb.Spec.SupportBundle.Version != version || !ptr.Deref(oldWandb.Spec.SupportBundle.Enabled, false)) {
		versionPath := field.NewPath("spec", "supportBundle", "version")
		parsed, err := semver.NewVersion(version)
		switch {
		case err != nil:
			warnings = append(warnings, fmt.Sprintf("%s: can't check whether %q meets the minimum supported Lumen version %s",
				versionPath, version, supportbundle.MinSupportBundleVersion))
		case parsed.LessThan(semver.MustParse(supportbundle.MinSupportBundleVersion)):
			errors = append(errors, field.Invalid(versionPath, version,
				fmt.Sprintf("must be at least %s", supportbundle.MinSupportBundleVersion)))
		}
	}
	path := field.NewPath("spec", "supportBundle", "selectedResources", "selectors")
	for i, selector := range wandb.Spec.SupportBundle.SelectedResources.Selectors {
		if selector.Kind != "CustomResourceDefinition" && strings.EqualFold(selector.Kind, "CustomResourceDefinition") {
			errors = append(errors, field.Invalid(path.Index(i).Child("kind"), selector.Kind, "must be spelled CustomResourceDefinition"))
		}
		if selector.Namespace != "" && selector.Namespace != wandb.Namespace &&
			selector.Namespace != wandb.Status.TelemetryStatus.Connection.ManagedNamespace {
			warnings = append(warnings, fmt.Sprintf("%s: the in-cluster collector can only read the install namespace %q and the telemetry namespace",
				path.Index(i).Child("namespace"), wandb.Namespace))
		}
		if _, err := labels.Parse(selector.LabelSelector); err != nil {
			errors = append(errors, field.Invalid(path.Index(i).Child("labelSelector"), selector.LabelSelector, err.Error()))
		}
		if _, err := fields.ParseSelector(selector.FieldSelector); err != nil {
			errors = append(errors, field.Invalid(path.Index(i).Child("fieldSelector"), selector.FieldSelector, err.Error()))
		}
	}
	return errors, warnings
}

func validateNotificationSpec(wandb *appsv2.WeightsAndBiases) field.ErrorList {
	var errors field.ErrorList
	notifications := wandb.Spec.Wandb.Notifications
	if notifications == nil {
		return errors
	}
	base := field.NewPath("spec").Child("wandb").Child("notifications")

	if slack := notifications.Slack; slack != nil {
		slackPath := base.Child("slack")
		errors = append(errors, validateRequiredValueOrSecret(slack.ClientID, slackPath.Child("clientId"))...)
		errors = append(errors, validateValueOrSecret(slack.ClientID, slackPath.Child("clientId"))...)
		errors = append(errors, validateRequiredValueOrSecret(slack.ClientSecret, slackPath.Child("clientSecret"))...)
		errors = append(errors, validateValueOrSecret(slack.ClientSecret, slackPath.Child("clientSecret"))...)
	}

	email := notifications.Email
	if email == nil {
		return errors
	}
	emailPath := base.Child("email")
	if email.Sink == nil && email.SMTP == nil {
		errors = append(errors, field.Invalid(emailPath, "", "configure exactly one of sink or smtp"))
		return errors
	}
	if email.Sink != nil && email.SMTP != nil {
		errors = append(errors, field.Invalid(emailPath, "", "configure exactly one of sink or smtp"))
		return errors
	}
	if email.Sink != nil {
		sinkPath := emailPath.Child("sink")
		errors = append(errors, validateRequiredValueOrSecret(*email.Sink, sinkPath)...)
		errors = append(errors, validateValueOrSecret(*email.Sink, sinkPath)...)
		return errors
	}

	smtpPath := emailPath.Child("smtp")
	for _, f := range []struct {
		name string
		val  appsv2.ValueOrSecret
	}{
		{"host", email.SMTP.Host}, {"port", email.SMTP.Port},
		{"username", email.SMTP.Username}, {"password", email.SMTP.Password},
	} {
		errors = append(errors, validateRequiredValueOrSecret(f.val, smtpPath.Child(f.name))...)
		errors = append(errors, validateValueOrSecret(f.val, smtpPath.Child(f.name))...)
	}
	return errors
}

// Until the UID has been registered the spec is the only durable record of
// the intended service mode. Keep it through recovery of an interrupted create.
func validateReservations(next, old *appsv2.WeightsAndBiases) field.ErrorList {
	var errs field.ErrorList
	check := func(ref appsv2.InstanceReference, present bool, path *field.Path) {
		if !present && ref.CreationID != "" && ref.UID == "" {
			errs = append(errs, field.Forbidden(path, "wait for instance registration before removing this key"))
		}
	}
	spec := field.NewPath("spec")
	for key := range old.Spec.MySQL {
		_, ok := next.Spec.MySQL[key]
		check(old.Status.MySQLStatus[key].Ref, ok, spec.Child("mysql").Key(key))
	}
	for key := range old.Spec.Redis {
		_, ok := next.Spec.Redis[key]
		check(old.Status.RedisStatus[key].Ref, ok, spec.Child("redis").Key(key))
	}
	for key := range old.Spec.ObjectStore {
		_, ok := next.Spec.ObjectStore[key]
		check(old.Status.ObjectStoreStatus[key].Ref, ok, spec.Child("objectStore").Key(key))
	}
	for key := range old.Spec.ClickHouse {
		_, ok := next.Spec.ClickHouse[key]
		check(old.Status.ClickHouseStatus[key].Ref, ok, spec.Child("clickhouse").Key(key))
	}
	if old.Spec.Kafka.ManagedKafka != nil && old.Status.KafkaStatus != nil {
		check(old.Status.KafkaStatus.Ref, next.Spec.Kafka.ManagedKafka != nil, spec.Child("kafka").Child("managedKafka"))
	}
	return errs
}

func (v *WeightsAndBiasesCustomValidator) validateChanges(ctx context.Context, newWandb *appsv2.WeightsAndBiases, oldWandb *appsv2.WeightsAndBiases) (admission.Warnings, error) {
	var allErrors field.ErrorList
	var warnings admission.Warnings

	allErrors = append(allErrors, validateReservations(newWandb, oldWandb)...)
	allErrors = append(allErrors, validateRedisChanges(newWandb, oldWandb)...)
	allErrors = append(allErrors, validateMySQLChanges(newWandb, oldWandb)...)
	allErrors = append(allErrors, v.validateServiceAccountChanges(ctx, newWandb, oldWandb)...)

	if len(allErrors) == 0 {
		return warnings, nil
	}

	return warnings, apierrors.NewInvalid(
		schema.GroupKind{Group: "apps.wandb.com", Kind: "WeightsAndBiases"},
		newWandb.Name,
		allErrors,
	)
}

func (v *WeightsAndBiasesCustomValidator) validateServiceAccountChanges(ctx context.Context, next, old *appsv2.WeightsAndBiases) field.ErrorList {
	var errs field.ErrorList
	check := func(path *field.Path, current, previous appsv2.ManagedServiceAccountSpec, name, oldName string) {
		// Compare copies so omitted beta defaults and explicit defaults are equivalent.
		applyManagedServiceAccountDefaults(&current, name)
		applyManagedServiceAccountDefaults(&previous, oldName)
		if current.ServiceAccountName != previous.ServiceAccountName {
			errs = append(errs, field.Forbidden(path.Child("serviceAccountName"), "field is immutable"))
		}
		if *current.Create != *previous.Create {
			errs = append(errs, field.Forbidden(path.Child("create"), "field is immutable"))
		}
	}
	// A removed key keeps its original instance until the installation is deleted.
	original := func(ref appsv2.InstanceReference, live client.Object, path *field.Path) bool {
		address := client.ObjectKey{Namespace: ref.Namespace, Name: ref.Name}
		if v.reader == nil || v.reader.Get(ctx, address, live) != nil || live.GetUID() != ref.UID {
			errs = append(errs, field.Forbidden(path, "cannot verify the original infrastructure instance"))
			return false
		}
		return true
	}
	for key, redis := range next.Spec.Redis {
		m, prev := redis.ManagedRedis, old.Spec.Redis[key].ManagedRedis
		if m == nil {
			continue
		}
		path := field.NewPath("spec", "redis").Key(key).Child("managedRedis", "serviceAccount")
		if ref := old.Status.RedisStatus[key].Ref; prev == nil && ref.UID != "" {
			live := &appsv2.RedisInstance{}
			if !original(ref, live, path) {
				continue
			}
			prev = live.Spec.Managed
		}
		if prev != nil {
			check(path, m.ServiceAccount, prev.ServiceAccount, m.Name, prev.Name)
		}
	}
	for key, store := range next.Spec.ObjectStore {
		m, prev := store.ManagedObjectStore, old.Spec.ObjectStore[key].ManagedObjectStore
		if m == nil {
			continue
		}
		path := field.NewPath("spec", "objectStore").Key(key).Child("managedObjectStore", "serviceAccount")
		if ref := old.Status.ObjectStoreStatus[key].Ref; prev == nil && ref.UID != "" {
			live := &appsv2.ObjectStoreInstance{}
			if !original(ref, live, path) {
				continue
			}
			prev = live.Spec.Managed
		}
		if prev != nil {
			check(path, m.ServiceAccount, prev.ServiceAccount, m.Name, prev.Name)
		}
	}
	for key, ch := range next.Spec.ClickHouse {
		m, prev := ch.ManagedClickHouse, old.Spec.ClickHouse[key].ManagedClickHouse
		if m == nil {
			continue
		}
		path := field.NewPath("spec", "clickhouse").Key(key).Child("managedClickhouse")
		if ref := old.Status.ClickHouseStatus[key].Ref; prev == nil && ref.UID != "" {
			live := &appsv2.ClickHouseInstance{}
			if !original(ref, live, path) {
				continue
			}
			prev = live.Spec.Managed
		}
		if prev != nil {
			check(path.Child("serviceAccount"), m.ServiceAccount, prev.ServiceAccount, m.Name, prev.Name)
			check(path.Child("keeper", "serviceAccount"), m.Keeper.ServiceAccount, prev.Keeper.ServiceAccount, altinity.KeeperNsName(m).Name, altinity.KeeperNsName(prev).Name)
		}
	}
	if m, prev := next.Spec.Kafka.ManagedKafka, old.Spec.Kafka.ManagedKafka; m != nil && prev != nil {
		path := field.NewPath("spec", "kafka", "managedKafka", "serviceAccount")
		check(path, m.ServiceAccount, prev.ServiceAccount, m.Name, prev.Name)
	}
	return errs
}

// validateHasDefaultInstance reports an error when a multi-instance infra type
// defines at least one instance but is missing the reserved default key, which
// the env-var fallback relies on.
func validateHasDefaultInstance[T any](m map[string]T, path *field.Path) field.ErrorList {
	if len(m) == 0 {
		return nil
	}
	if _, ok := m[appsv2.DefaultInstanceName]; ok {
		return nil
	}
	return field.ErrorList{field.Required(
		path.Key(appsv2.DefaultInstanceName),
		fmt.Sprintf("a %q instance is required when other instances are defined", appsv2.DefaultInstanceName),
	)}
}

// validateMySQLChanges rejects an update that lowers an explicitly-set replica
// count. Moco does not support in-place replica reduction, so catch it at
// admission for immediate feedback. A size-driven change leaves replicas unset
// here (it is resolved from the manifest at reconcile), so this only covers a
// directly-edited count.
func validateMySQLChanges(newWandb, oldWandb *appsv2.WeightsAndBiases) field.ErrorList {
	var errors field.ErrorList
	mysqlPath := field.NewPath("spec").Child("mysql")

	for key, newInstance := range newWandb.Spec.MySQL {
		oldInstance, ok := oldWandb.Spec.MySQL[key]
		if !ok {
			continue
		}
		newSpec := newInstance.ManagedMysql
		oldSpec := oldInstance.ManagedMysql
		if newSpec == nil || oldSpec == nil {
			continue
		}

		if oldSpec.Replicas != 0 && newSpec.Replicas != 0 && newSpec.Replicas < oldSpec.Replicas {
			errors = append(errors, field.Invalid(
				mysqlPath.Key(key).Child("managedMysql").Child("replicas"),
				newSpec.Replicas,
				"replicas cannot be decreased; Moco does not support in-place replica reduction (use its manual stop-clustering procedure)",
			))
		}
	}

	return errors
}

func validateWandbSpec(wandb *appsv2.WeightsAndBiases) field.ErrorList {
	var errors field.ErrorList

	if strings.TrimSpace(wandb.Spec.Wandb.Hostname) == "" {
		errors = append(errors, field.Required(
			field.NewPath("spec").Child("wandb").Child("hostname"),
			"hostname is required",
		))
	}

	// The version selects the server manifest that drives the whole reconcile, so
	// it has to resolve to a published artifact. v1 commonly left it to the
	// deployer channel and converted CRs inherit nothing, hence "required" rather
	// than a default: guessing a version would reconcile the wrong release.
	versionPath := field.NewPath("spec").Child("wandb").Child("version")
	version := strings.TrimSpace(wandb.Spec.Wandb.Version)
	switch {
	case version == "":
		errors = append(errors, field.Required(
			versionPath,
			"version is required; pin it to a published server version",
		))
	case version == "latest":
		errors = append(errors, field.Invalid(
			versionPath,
			wandb.Spec.Wandb.Version,
			"must be pinned to a published server version; no server-manifest is published for the \"latest\" tag",
		))
	case version != wandb.Spec.Wandb.Version:
		errors = append(errors, field.Invalid(
			versionPath,
			wandb.Spec.Wandb.Version,
			"must not contain leading or trailing whitespace",
		))
	}

	return errors
}

func validateMySQLSpec(wandb *appsv2.WeightsAndBiases) field.ErrorList {
	var errors field.ErrorList
	mysqlPath := field.NewPath("spec").Child("mysql")

	errors = append(errors, validateHasDefaultInstance(wandb.Spec.MySQL, mysqlPath)...)

	for key, spec := range wandb.Spec.MySQL {
		instancePath := mysqlPath.Key(key)
		if spec.ManagedMysql != nil && spec.ExternalMysql != nil {
			errors = append(errors, field.Invalid(
				instancePath,
				"",
				"managedMysql and externalMysql are mutually exclusive",
			))
		}
		errors = append(errors, validateMysqlConnection(spec.ExternalMysql, instancePath.Child("externalMysql"))...)
		if managed := spec.ManagedMysql; managed != nil {
			if managed.Replicas != 0 && !appsv2.ValidMysqlReplicaCount(managed.Replicas) {
				errors = append(errors, field.Invalid(
					instancePath.Child("managedMysql").Child("replicas"),
					managed.Replicas,
					"replicas must be an odd number (Moco enforces quorum-based replication)",
				))
			}
		}
	}

	return errors
}

func validateRedisSpec(wandb *appsv2.WeightsAndBiases) field.ErrorList {
	var errors field.ErrorList
	redisPath := field.NewPath("spec").Child("redis")
	_, hasPendingLegacyRedis := wandb.Annotations[v1.RedisPendingAnnotation]

	errors = append(errors, validateHasDefaultInstance(wandb.Spec.Redis, redisPath)...)

	for key, spec := range wandb.Spec.Redis {
		instancePath := redisPath.Key(key)
		if spec.ManagedRedis != nil && spec.ExternalRedis != nil {
			errors = append(errors, field.Invalid(
				instancePath,
				"",
				"managedRedis and externalRedis are mutually exclusive",
			))
		}

		if externalRedis := spec.ExternalRedis; externalRedis != nil {
			externalPath := instancePath.Child("externalRedis")
			errors = append(errors, validateRedisConnection(externalRedis, externalPath)...)
			if !hasPendingLegacyRedis {
				errors = append(errors, validateRequiredValueOrSecret(externalRedis.Host, externalPath.Child("host"))...)
				errors = append(errors, validateRequiredValueOrSecret(externalRedis.Port, externalPath.Child("port"))...)
			}
		}

		if spec.ManagedRedis == nil {
			continue
		}

		if spec.ManagedRedis.StorageSize != "" {
			if _, err := resource.ParseQuantity(spec.ManagedRedis.StorageSize); err != nil {
				errors = append(errors, field.Invalid(
					instancePath.Child("managedRedis").Child("storageSize"),
					spec.ManagedRedis.StorageSize,
					"must be a valid resource quantity (e.g., '10Gi')",
				))
			}
		}
	}

	return errors
}

// validateRequiredValueOrSecret errors when the value is unset. Exclusivity is
// validated separately by the per-connection validators.
func validateRequiredValueOrSecret(v appsv2.ValueOrSecret, path *field.Path) field.ErrorList {
	if v.IsZero() {
		return field.ErrorList{field.Required(path, "a value or secret reference is required")}
	}
	return nil
}

// validateValueOrSecret enforces that a ValueOrSecret sets at most one of a
// literal value or a secret reference, and that a ValueFrom carries a
// secretKeyRef. It does not require a value; callers enforce requiredness. The
// legacy name/key shape counts as the secret arm. The rejected value is redacted
// so a secret literal is never echoed into the admission response.
func validateValueOrSecret(v appsv2.ValueOrSecret, path *field.Path) field.ErrorList {
	var errors field.ErrorList
	hasValue := v.Value != ""
	hasSecret := v.SecretKeyRef() != nil
	if hasValue && hasSecret {
		errors = append(errors, field.Invalid(path, "[redacted]", "set exactly one of value or valueFrom, not both"))
		return errors
	}
	if v.ValueFrom != nil && v.ValueFrom.SecretKeyRef == nil {
		errors = append(errors, field.Required(path.Child("valueFrom").Child("secretKeyRef"), "valueFrom requires secretKeyRef"))
	}
	return errors
}

// validateMysqlConnection checks value-or-secret exclusivity on each external
// MySQL field. Field order is fixed for deterministic errors.
func validateMysqlConnection(ext *appsv2.MysqlConnection, path *field.Path) field.ErrorList {
	if ext == nil {
		return nil
	}
	var errors field.ErrorList
	for _, f := range []struct {
		name string
		val  appsv2.ValueOrSecret
	}{
		{"host", ext.Host}, {"port", ext.Port}, {"database", ext.Database},
		{"username", ext.Username}, {"password", ext.Password}, {"tls", ext.Tls},
		{"sslCa", ext.SslCa}, {"sslCert", ext.SslCert}, {"sslKey", ext.SslKey},
	} {
		errors = append(errors, validateValueOrSecret(f.val, path.Child(f.name))...)
	}
	return errors
}

// validateRedisConnection checks value-or-secret exclusivity on each external
// Redis field.
func validateRedisConnection(ext *appsv2.RedisConnection, path *field.Path) field.ErrorList {
	if ext == nil {
		return nil
	}
	var errors field.ErrorList
	for _, f := range []struct {
		name string
		val  appsv2.ValueOrSecret
	}{
		{"host", ext.Host}, {"port", ext.Port}, {"password", ext.Password},
		{"tls", ext.Tls}, {"sslCa", ext.SslCa},
	} {
		errors = append(errors, validateValueOrSecret(f.val, path.Child(f.name))...)
	}
	return errors
}

// validateClickHouseConnection checks value-or-secret exclusivity on each
// external ClickHouse field.
func validateClickHouseConnection(ext *appsv2.ClickHouseConnection, path *field.Path) field.ErrorList {
	if ext == nil {
		return nil
	}
	var errors field.ErrorList
	for _, f := range []struct {
		name string
		val  appsv2.ValueOrSecret
	}{
		{"host", ext.Host}, {"tcpPort", ext.TCPPort}, {"httpPort", ext.HTTPPort},
		{"database", ext.Database}, {"username", ext.Username}, {"password", ext.Password},
		{"replicated", ext.Replicated}, {"clusterName", ext.ClusterName},
	} {
		errors = append(errors, validateValueOrSecret(f.val, path.Child(f.name))...)
	}
	return errors
}

// validateOIDCSpec enforces value-or-secret exclusivity on each OIDC field.
// OIDC is optional, so no field is required here; this only rejects a field
// that sets both value and valueFrom.
func validateOIDCSpec(wandb *appsv2.WeightsAndBiases) field.ErrorList {
	oidc := wandb.Spec.Wandb.OIDC
	base := field.NewPath("spec").Child("wandb").Child("oidc")
	var errors field.ErrorList
	for _, f := range []struct {
		name string
		val  appsv2.ValueOrSecret
	}{
		{"clientId", oidc.ClientId}, {"clientSecret", oidc.ClientSecret},
		{"issuerUrl", oidc.IssuerUrl}, {"authMethod", oidc.AuthMethod},
	} {
		errors = append(errors, validateValueOrSecret(f.val, base.Child(f.name))...)
	}
	return errors
}

// normalizeConnections rewrites the deprecated legacy {name, key} shape into the
// ValueFrom envelope on every external connection field and OIDC field, so
// stored objects converge on the envelope and existing CRs keep working without
// user action. Each Normalize() is nil-safe.
func normalizeConnections(wandb *appsv2.WeightsAndBiases) {
	for _, spec := range wandb.Spec.MySQL {
		spec.ExternalMysql.Normalize()
	}
	for _, spec := range wandb.Spec.Redis {
		spec.ExternalRedis.Normalize()
	}
	for _, spec := range wandb.Spec.ClickHouse {
		spec.ExternalClickHouse.Normalize()
	}
	for _, spec := range wandb.Spec.ObjectStore {
		spec.ExternalObjectStore.Normalize()
	}
	wandb.Spec.Wandb.OIDC.Normalize()
	wandb.Spec.Wandb.Notifications.Normalize()
	if p := wandb.Spec.Global.Proxy; p != nil {
		// Proxy fields share ValueOrSecret, so the legacy {name,key} shape is
		// accepted and normalized here too, consistent with every other field.
		p.HTTPProxy.Normalize()
		p.HTTPSProxy.Normalize()
	}
}

// validateObjectStoreConnection checks value-or-secret exclusivity on each
// external object-store field. Field order is fixed for deterministic errors.
func validateObjectStoreConnection(ext *appsv2.ObjectStoreConnection, path *field.Path) field.ErrorList {
	if ext == nil {
		return nil
	}
	var errors field.ErrorList
	for _, f := range []struct {
		name string
		val  appsv2.ValueOrSecret
	}{
		{"provider", ext.Provider}, {"endpoint", ext.Endpoint}, {"port", ext.Port},
		{"accessKey", ext.AccessKey}, {"secretKey", ext.SecretKey}, {"bucket", ext.Bucket},
		{"path", ext.Path}, {"region", ext.Region}, {"tlsEnabled", ext.TlsEnabled},
		{"forcePathStyle", ext.ForcePathStyle},
	} {
		errors = append(errors, validateValueOrSecret(f.val, path.Child(f.name))...)
	}
	return errors
}

func validateObjectStoreSpec(wandb *appsv2.WeightsAndBiases) field.ErrorList {
	var errors field.ErrorList
	objectStorePath := field.NewPath("spec").Child("objectStore")

	errors = append(errors, validateHasDefaultInstance(wandb.Spec.ObjectStore, objectStorePath)...)

	for key, spec := range wandb.Spec.ObjectStore {
		if spec.ManagedObjectStore != nil && spec.ExternalObjectStore != nil {
			errors = append(errors, field.Invalid(
				objectStorePath.Key(key),
				"",
				"managedObjectStore and externalObjectStore are mutually exclusive",
			))
		}

		if mgd := spec.ManagedObjectStore; mgd != nil && mgd.StorageSize != "" {
			// Reject non-positive too: "0"/"-5Gi" parse fine but only fail later at PVC creation.
			if q, err := resource.ParseQuantity(mgd.StorageSize); err != nil || q.Sign() <= 0 {
				errors = append(errors, field.Invalid(
					objectStorePath.Key(key).Child("managedObjectStore").Child("storageSize"),
					mgd.StorageSize,
					"must be a positive resource quantity (e.g., '10Gi')",
				))
			}
		}

		if mgd := spec.ManagedObjectStore; mgd != nil && mgd.SeaweedObjectStoreSpec.FilerStorageSize != "" {
			if q, err := resource.ParseQuantity(mgd.SeaweedObjectStoreSpec.FilerStorageSize); err != nil || q.Sign() <= 0 {
				errors = append(errors, field.Invalid(
					objectStorePath.Key(key).Child("managedObjectStore").Child("SeaweedObjectStoreSpec").Child("filerStorageSize"),
					mgd.SeaweedObjectStoreSpec.FilerStorageSize,
					"must be a positive resource quantity (e.g., '10Gi')",
				))
			}
		}

		if mgd := spec.ManagedObjectStore; mgd != nil {
			// Only check the copies/replicas relationship when the user pinned replicas;
			// otherwise the manifest supplies it at reconcile and seaweedReplication clamps it.
			if mgd.Copies < 0 || (mgd.Replicas > 0 && mgd.Copies > mgd.Replicas-1) {
				errors = append(errors, field.Invalid(
					objectStorePath.Key(key).Child("managedObjectStore").Child("copies"),
					mgd.Copies,
					"copies cannot be negative or exceed replicas-1 (one copy per other data node)",
				))
			}
		}

		if ext := spec.ExternalObjectStore; ext != nil {
			extPath := objectStorePath.Key(key).Child("externalObjectStore")
			// provider is resolved and defaulted at reconcile time, not here.
			if _, ok := wandb.GetAnnotations()[v1.BucketPendingAnnotation]; !ok && ext.Bucket.IsZero() {
				errors = append(errors, field.Required(
					extPath.Child("bucket"),
					"externalObjectStore requires a bucket value or secret reference",
				))
			}
			errors = append(errors, validateObjectStoreConnection(ext, extPath)...)
		}
	}

	return errors
}

func validateClickHouseSpec(wandb *appsv2.WeightsAndBiases) field.ErrorList {
	var errors field.ErrorList
	chPath := field.NewPath("spec").Child("clickhouse")

	errors = append(errors, validateHasDefaultInstance(wandb.Spec.ClickHouse, chPath)...)

	for key, spec := range wandb.Spec.ClickHouse {
		instancePath := chPath.Key(key)
		if spec.ManagedClickHouse != nil && spec.ExternalClickHouse != nil {
			errors = append(errors, field.Invalid(
				instancePath,
				"",
				"managedClickhouse and externalClickhouse are mutually exclusive",
			))
		}
		errors = append(errors, validateClickHouseConnection(spec.ExternalClickHouse, instancePath.Child("externalClickhouse"))...)

		managed := spec.ManagedClickHouse
		if managed == nil {
			continue
		}

		// Managed ClickHouse stores table data in the object store, so one must be configured.
		if len(wandb.Spec.ObjectStore) == 0 {
			errors = append(errors, field.Invalid(
				instancePath.Child("managedClickhouse"),
				"",
				"managed ClickHouse stores data in the object store; configure spec.objectStore (managed or external)",
			))
		}

		// Keeper requires an odd number of replicas to form a quorum.
		if managed.Keeper.Replicas != 0 && managed.Keeper.Replicas%2 == 0 {
			errors = append(errors, field.Invalid(
				instancePath.Child("managedClickhouse").Child("keeper").Child("replicas"),
				managed.Keeper.Replicas,
				"replicas must be an odd number so the Keeper ensemble can form a quorum",
			))
		}

		for _, sz := range []struct {
			value string
			path  *field.Path
		}{
			{managed.StorageSize, instancePath.Child("managedClickhouse").Child("storageSize")},
			{managed.Keeper.StorageSize, instancePath.Child("managedClickhouse").Child("keeper").Child("storageSize")},
		} {
			if sz.value == "" {
				continue
			}
			if _, err := resource.ParseQuantity(sz.value); err != nil {
				errors = append(errors, field.Invalid(sz.path, sz.value, "must be a valid resource quantity (e.g., '10Gi')"))
			}
		}
	}

	return errors
}

// validateInfraNames rejects managed infra names whose derived object names
// cannot be deployed (vendor operators wedge silently past DNS-1123 limits).
// Empty names are the defaulter's to fill; on update only changed names are
// checked (per instance key), so pre-existing CRs stay updatable and deletable.
func validateInfraNames(newWandb, oldWandb *appsv2.WeightsAndBiases) field.ErrorList {
	var errors field.ErrorList

	changed := func(oldName, name string) bool {
		if name == "" {
			return false
		}
		return oldWandb == nil || oldName != name
	}

	for key, spec := range newWandb.Spec.ClickHouse {
		managed := spec.ManagedClickHouse
		if managed == nil {
			continue
		}
		oldName := ""
		if oldWandb != nil {
			if old, ok := oldWandb.Spec.ClickHouse[key]; ok && old.ManagedClickHouse != nil {
				oldName = old.ManagedClickHouse.Name
			}
		}
		if changed(oldName, managed.Name) {
			if err := altinity.ValidateDerivedNames(managed); err != nil {
				errors = append(errors, field.Invalid(
					field.NewPath("spec").Child("clickhouse").Key(key).Child("managedClickhouse").Child("name"),
					managed.Name, err.Error(),
				))
			}
		}
	}

	for key, spec := range newWandb.Spec.MySQL {
		managed := spec.ManagedMysql
		if managed == nil {
			continue
		}
		oldName := ""
		if oldWandb != nil {
			if old, ok := oldWandb.Spec.MySQL[key]; ok && old.ManagedMysql != nil {
				oldName = old.ManagedMysql.Name
			}
		}
		if changed(oldName, managed.Name) {
			errors = append(errors, validateInfraName(
				field.NewPath("spec").Child("mysql").Key(key).Child("managedMysql").Child("name"),
				managed.Name, moco.MaxClusterNameLength,
				"Moco rejects MySQLCluster names longer than 40 characters",
			)...)
		}
	}

	for key, spec := range newWandb.Spec.Redis {
		managed := spec.ManagedRedis
		if managed == nil {
			continue
		}
		oldName := ""
		if oldWandb != nil {
			if old, ok := oldWandb.Spec.Redis[key]; ok && old.ManagedRedis != nil {
				oldName = old.ManagedRedis.Name
			}
		}
		if changed(oldName, managed.Name) {
			errors = append(errors, validateInfraName(
				field.NewPath("spec").Child("redis").Key(key).Child("managedRedis").Child("name"),
				managed.Name, opstree.MaxSpecNameLength,
				"derived Redis workload and Service names must fit 63-character DNS-1123 labels",
			)...)
		}
	}

	if spec := newWandb.Spec.Kafka.ManagedKafka; spec != nil {
		oldName := ""
		if oldWandb != nil && oldWandb.Spec.Kafka.ManagedKafka != nil {
			oldName = oldWandb.Spec.Kafka.ManagedKafka.Name
		}
		if changed(oldName, spec.Name) {
			errors = append(errors, validateInfraName(
				field.NewPath("spec").Child("kafka").Child("managedKafka").Child("name"),
				spec.Name, bufstream.MaxSpecNameLength(),
				"derived Kafka/etcd pod names must fit 63-character DNS-1123 labels",
			)...)
		}
	}

	for key, spec := range newWandb.Spec.ObjectStore {
		managed := spec.ManagedObjectStore
		if managed == nil {
			continue
		}
		oldName := ""
		if oldWandb != nil {
			if old, ok := oldWandb.Spec.ObjectStore[key]; ok && old.ManagedObjectStore != nil {
				oldName = old.ManagedObjectStore.Name
			}
		}
		if changed(oldName, managed.Name) {
			errors = append(errors, validateInfraName(
				field.NewPath("spec").Child("objectStore").Key(key).Child("managedObjectStore").Child("name"),
				managed.Name, seaweedfs.MaxSpecNameLength,
				"derived SeaweedFS workload and Service names must fit 63-character DNS-1123 labels",
			)...)
		}
	}

	return errors
}

func validateInfraName(path *field.Path, name string, budget int, why string) field.ErrorList {
	var errors field.ErrorList
	if labelErrs := validation.IsDNS1123Label(name); len(labelErrs) > 0 {
		errors = append(errors, field.Invalid(
			path, name,
			fmt.Sprintf("must be a valid DNS-1123 label: %s", strings.Join(labelErrs, "; ")),
		))
	} else if len(name) > budget {
		errors = append(errors, field.Invalid(
			path, name,
			fmt.Sprintf("must be at most %d characters: %s", budget, why),
		))
	}
	return errors
}

func validateRedisChanges(newWandb, oldWandb *appsv2.WeightsAndBiases) field.ErrorList {
	var errors field.ErrorList
	redisPath := field.NewPath("spec").Child("redis")

	for key, newInstance := range newWandb.Spec.Redis {
		newSpec := newInstance.ManagedRedis
		if newSpec == nil {
			continue
		}
		oldInstance, ok := oldWandb.Spec.Redis[key]
		if !ok || oldInstance.ManagedRedis == nil {
			continue
		}
		oldSpec := oldInstance.ManagedRedis
		instancePath := redisPath.Key(key).Child("managedRedis")

		if oldSpec.StorageSize != "" &&
			oldSpec.StorageSize != newSpec.StorageSize {
			errors = append(errors, field.Invalid(
				instancePath.Child("storageSize"),
				newSpec.StorageSize,
				"storageSize may not be changed",
			))
		}

		if oldSpec.Namespace != newSpec.Namespace {
			errors = append(errors, field.Invalid(
				instancePath.Child("namespace"),
				newSpec.Namespace,
				"namespace may not be changed",
			))
		}

		if oldSpec.Sentinel.Enabled != newSpec.Sentinel.Enabled {
			errors = append(errors, field.Invalid(
				instancePath.Child("sentinel").Child("enabled"),
				newSpec.Sentinel.Enabled,
				"Redis Sentinel cannot be toggled between enabled and disabled (yet)",
			))
		}
	}

	return errors
}

// validateProxySpec validates spec.global.proxy: each proxy value sets exactly
// one of value|valueFrom, a literal value parses as an http(s) URL with no
// userinfo (credentials must use valueFrom so they never land in the CR), and
// noProxy entries are non-empty and comma-free (the operator owns the join).
func validateProxySpec(wandb *appsv2.WeightsAndBiases) field.ErrorList {
	var errors field.ErrorList
	if wandb.Spec.Global.Proxy == nil {
		return errors
	}
	proxy := wandb.Spec.Global.Proxy
	base := field.NewPath("spec").Child("global").Child("proxy")

	validateValue := func(pv *appsv2.ValueOrSecret, child string) {
		if pv == nil {
			return
		}
		p := base.Child(child)
		hasValue := pv.Value != ""
		hasValueFrom := pv.ValueFrom != nil
		switch {
		case hasValue && hasValueFrom:
			errors = append(errors, field.Invalid(p, pv, "set exactly one of value or valueFrom, not both"))
			return
		case !hasValue && !hasValueFrom:
			errors = append(errors, field.Required(p, "one of value or valueFrom is required"))
			return
		}
		if hasValueFrom && pv.ValueFrom.SecretKeyRef == nil {
			errors = append(errors, field.Required(p.Child("valueFrom").Child("secretKeyRef"),
				"valueFrom requires secretKeyRef"))
		}
		if hasValue {
			parsed, err := url.Parse(pv.Value)
			if err != nil {
				errors = append(errors, field.Invalid(p.Child("value"), pv.Value, "must be a valid URL"))
				return
			}
			if parsed.Scheme != "http" && parsed.Scheme != "https" {
				errors = append(errors, field.Invalid(p.Child("value"), pv.Value, "scheme must be http or https"))
			}
			if parsed.User != nil {
				errors = append(errors, field.Invalid(p.Child("value"), "[redacted]",
					"must not contain credentials (userinfo); use valueFrom with a Secret for authenticated proxies"))
			}
		}
	}
	validateValue(proxy.HTTPProxy, "httpProxy")
	validateValue(proxy.HTTPSProxy, "httpsProxy")

	for i, entry := range proxy.NoProxy {
		p := base.Child("noProxy").Index(i)
		if strings.TrimSpace(entry) == "" {
			errors = append(errors, field.Invalid(p, entry, "must not be empty"))
		}
		if strings.Contains(entry, ",") {
			errors = append(errors, field.Invalid(p, entry, "must not contain commas; use separate list entries"))
		}
	}
	return errors
}

func validateNetworkingSpec(wandb *appsv2.WeightsAndBiases) (field.ErrorList, admission.Warnings) {
	var errors field.ErrorList
	var warnings admission.Warnings
	netPath := field.NewPath("spec").Child("networking")
	spec := wandb.Spec.Networking

	if spec.Mode == appsv2.NetworkingModeNone {
		return errors, warnings
	}

	if spec.Mode == appsv2.NetworkingModeIngress && spec.GatewayAPI != nil {
		errors = append(errors, field.Invalid(
			netPath.Child("gatewayAPI"),
			spec.GatewayAPI,
			"gatewayAPI must not be set when mode is Ingress",
		))
	}

	if spec.Mode == appsv2.NetworkingModeIngress {
		if spec.Ingress == nil {
			errors = append(errors, field.Required(
				netPath.Child("ingress"),
				"ingress is required when mode is ingress",
			))
		} else if spec.Ingress.IngressClassName == nil || strings.TrimSpace(*spec.Ingress.IngressClassName) == "" {
			errors = append(errors, field.Required(
				netPath.Child("ingress").Child("ingressClassName"),
				"ingressClassName is required when mode is ingress",
			))
		}
	}

	if spec.Mode == appsv2.NetworkingModeGatewayAPI && spec.Ingress != nil {
		errors = append(errors, field.Invalid(
			netPath.Child("ingress"),
			spec.Ingress,
			"ingress must not be set when mode is GatewayAPI",
		))
	}

	if spec.Mode == appsv2.NetworkingModeGatewayAPI {
		if spec.GatewayAPI == nil {
			errors = append(errors, field.Required(
				netPath.Child("gatewayAPI"),
				"gatewayAPI is required when mode is GatewayAPI",
			))
		} else {
			gwPath := netPath.Child("gatewayAPI").Child("gateway")
			gw := spec.GatewayAPI.Gateway

			if gw.Managed {
				if gw.GatewayClassName == nil || *gw.GatewayClassName == "" {
					errors = append(errors, field.Required(
						gwPath.Child("gatewayClassName"),
						"gatewayClassName is required when gateway.managed is true",
					))
				}
				if gw.GatewayRef != nil {
					errors = append(errors, field.Invalid(
						gwPath.Child("gatewayRef"),
						gw.GatewayRef,
						"gatewayRef must not be set when gateway.managed is true",
					))
				}
			} else {
				if gw.GatewayRef == nil {
					errors = append(errors, field.Required(
						gwPath.Child("gatewayRef"),
						"gatewayRef is required when gateway.managed is false",
					))
				} else if gw.GatewayRef.Name == "" {
					errors = append(errors, field.Required(
						gwPath.Child("gatewayRef").Child("name"),
						"gatewayRef.name is required",
					))
				}
			}
		}
	}

	if spec.TLS != nil && spec.TLS.CertManager != nil && spec.Mode == "" {
		warnings = append(warnings, "networking.tls.certManager annotations are only applied when using Ingress or GatewayAPI")
	}

	return errors, warnings
}
