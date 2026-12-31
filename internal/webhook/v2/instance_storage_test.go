package v2

import (
	"testing"

	"github.com/stretchr/testify/require"
	v1 "github.com/wandb/operator/api/v1"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/infra/managed/kafka/bufstream"
	chi "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse.altinity.com/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestBufstreamStoreAdmission(t *testing.T) {
	ctx := t.Context()
	d, v := WeightsAndBiasesCustomDefaulter{}, WeightsAndBiasesCustomValidator{}
	base := &v2.WeightsAndBiases{ObjectMeta: metav1.ObjectMeta{Name: "example", Namespace: "default"}}
	base.Spec.Wandb = v2.WandbAppSpec{Hostname: "https://wandb.example.com", Version: testPinnedVersion}
	base.Spec.ClickHouse = map[string]v2.ClickHouseSpec{"default": {ExternalClickHouse: &v2.ClickHouseConnection{Host: v2.LiteralValue("external")}}}
	require.NoError(t, d.Default(ctx, base))
	dedicated := base.DeepCopy()
	dedicated.Spec.ObjectStore["bufstream"] = v2.ObjectStoreSpec{}
	require.NoError(t, d.Default(ctx, dedicated))
	external := base.DeepCopy()
	external.Spec.ObjectStore["default"] = v2.ObjectStoreSpec{ExternalObjectStore: &v2.ObjectStoreConnection{
		Bucket: v2.LiteralValue("files"), Path: v2.LiteralValue("prefix"),
	}}
	for _, w := range []*v2.WeightsAndBiases{base, dedicated, external} {
		_, err := v.ValidateCreate(ctx, w)
		require.NoError(t, err)
	}
	for _, tc := range []struct {
		old, next *v2.WeightsAndBiases
		key       string
	}{
		{base, dedicated, "bufstream"},
		{dedicated, base, "bufstream"},
		{base, external, "default"},
		{external, base, "default"},
	} {
		_, err := v.ValidateUpdate(ctx, tc.old, tc.next)
		require.ErrorContains(t, err, "spec.objectStore["+tc.key+"]")
		require.ErrorContains(t, err, "Bufstream's object store is immutable")
	}
	for _, mutate := range []func(*v2.ManagedObjectStoreSpec){
		func(s *v2.ManagedObjectStoreSpec) { s.Name = "replacement" },
		func(s *v2.ManagedObjectStoreSpec) { s.Namespace = "other" },
	} {
		next := dedicated.DeepCopy()
		mutate(next.Spec.ObjectStore["bufstream"].ManagedObjectStore)
		_, err := v.ValidateUpdate(ctx, dedicated, next)
		require.ErrorContains(t, err, "spec.objectStore[bufstream].managedObjectStore")
	}
	for _, mutate := range []func(*v2.ObjectStoreConnection){
		func(s *v2.ObjectStoreConnection) { s.Provider = v2.LiteralValue("gcs") },
		func(s *v2.ObjectStoreConnection) { s.Region = v2.LiteralValue("us-gov-west-1") },
		func(s *v2.ObjectStoreConnection) { s.Bucket = v2.LiteralValue("different") },
		func(s *v2.ObjectStoreConnection) { s.Path = v2.LiteralValue("different") },
		func(s *v2.ObjectStoreConnection) { s.Endpoint = v2.LiteralValue("s3.example.com") },
		func(s *v2.ObjectStoreConnection) { s.Bucket = v2.ValueFromSecret("other", "bucket", false) },
	} {
		next := external.DeepCopy()
		mutate(next.Spec.ObjectStore["default"].ExternalObjectStore)
		_, err := v.ValidateUpdate(ctx, external, next)
		require.ErrorContains(t, err, "spec.objectStore[default].externalObjectStore")
	}

	next := dedicated.DeepCopy()
	next.Spec.ObjectStore["bufstream"].ManagedObjectStore.StorageSize = "200Gi"
	next.Spec.ObjectStore["bufstream"].ManagedObjectStore.RetentionPolicy = &v2.RetentionPolicy{OnDelete: v2.PurgeOnDelete}
	next.Spec.ObjectStore["clickhouse"] = v2.ObjectStoreSpec{}
	next.Spec.ObjectStore["default"] = external.Spec.ObjectStore["default"]
	require.NoError(t, d.Default(ctx, next))
	_, err := v.ValidateUpdate(ctx, dedicated, next)
	require.NoError(t, err)

	next = external.DeepCopy()
	location := next.Spec.ObjectStore["default"].ExternalObjectStore
	location.Provider = v2.LiteralValue("s3")
	location.Region = v2.LiteralValue("us-east-1")
	location.Path = v2.LiteralValue("/prefix/")
	location.AccessKey = v2.ValueFromSecret("rotated", "access", false)
	location.SecretKey = v2.ValueFromSecret("rotated", "secret", false)
	_, err = v.ValidateUpdate(ctx, external, next)
	require.NoError(t, err)
}

func TestClickHouseStoreAdmission(t *testing.T) {
	ctx := t.Context()
	d, v := WeightsAndBiasesCustomDefaulter{}, WeightsAndBiasesCustomValidator{}
	base := &v2.WeightsAndBiases{ObjectMeta: metav1.ObjectMeta{Name: "example", Namespace: "default"}}
	base.Spec.Wandb = v2.WandbAppSpec{Hostname: "https://wandb.example.com", Version: testPinnedVersion}
	base.Spec.ObjectStore = map[string]v2.ObjectStoreSpec{"default": {}, "bufstream": {}}
	base.Spec.ClickHouse = map[string]v2.ClickHouseSpec{
		"default":   {ExternalClickHouse: &v2.ClickHouseConnection{Host: v2.LiteralValue("external")}},
		"analytics": {},
	}
	require.NoError(t, d.Default(ctx, base))
	dedicated := base.DeepCopy()
	dedicated.Spec.ObjectStore["clickhouse"] = v2.ObjectStoreSpec{ExternalObjectStore: &v2.ObjectStoreConnection{
		Bucket: v2.LiteralValue("original"), Region: v2.LiteralValue("us-east-1"),
	}}
	for _, cr := range []*v2.WeightsAndBiases{base, dedicated} {
		_, err := v.ValidateCreate(ctx, cr)
		require.NoError(t, err)
	}
	for _, pair := range [][2]*v2.WeightsAndBiases{{base, dedicated}, {dedicated, base}} {
		_, err := v.ValidateUpdate(ctx, pair[0], pair[1])
		require.ErrorContains(t, err, "spec.objectStore[clickhouse]")
		require.ErrorContains(t, err, "ClickHouse's object store is immutable")
	}
	next := base.DeepCopy()
	next.Spec.ObjectStore["default"].ManagedObjectStore.Namespace = "other"
	_, err := v.ValidateUpdate(ctx, base, next)
	require.ErrorContains(t, err, "spec.objectStore[default].managedObjectStore")
	for _, mutate := range []func(*v2.ObjectStoreConnection){
		func(s *v2.ObjectStoreConnection) { s.Bucket = v2.LiteralValue("other") },
		func(s *v2.ObjectStoreConnection) { s.Region = v2.LiteralValue("us-west-2") },
		func(s *v2.ObjectStoreConnection) { s.Endpoint = v2.LiteralValue("s3.example.com") },
	} {
		next := dedicated.DeepCopy()
		mutate(next.Spec.ObjectStore["clickhouse"].ExternalObjectStore)
		_, err := v.ValidateUpdate(ctx, dedicated, next)
		require.ErrorContains(t, err, "spec.objectStore[clickhouse].externalObjectStore")
	}

	next = dedicated.DeepCopy()
	ch := next.Spec.ClickHouse["analytics"].ManagedClickHouse
	ch.ObjectStorage.Prefix = "redirect"
	_, err = v.ValidateUpdate(ctx, dedicated, next)
	require.ErrorContains(t, err, "spec.clickhouse[analytics].managedClickhouse.objectStorage.prefix")
	ch.ObjectStorage.Prefix = "/clickhouse/"
	ch.StorageSize = "100Gi"
	next.Spec.ObjectStore["clickhouse"].ExternalObjectStore.SecretKey = v2.ValueFromSecret("rotated", "key", false)
	next.Spec.ObjectStore["default"] = v2.ObjectStoreSpec{ExternalObjectStore: &v2.ObjectStoreConnection{Bucket: v2.LiteralValue("other")}}
	_, err = v.ValidateUpdate(ctx, dedicated, next)
	require.NoError(t, err)
}

func TestStoreAdmissionAllowsInitialV1Bucket(t *testing.T) {
	ctx := t.Context()
	d, v := WeightsAndBiasesCustomDefaulter{}, WeightsAndBiasesCustomValidator{}
	old := &v2.WeightsAndBiases{ObjectMeta: metav1.ObjectMeta{Name: "example", Namespace: "default",
		Annotations: map[string]string{v1.BucketPendingAnnotation: `{"name":"legacy"}`}}}
	old.Spec.Wandb = v2.WandbAppSpec{Hostname: "https://wandb.example.com", Version: testPinnedVersion}
	old.Spec.ObjectStore = map[string]v2.ObjectStoreSpec{"default": {ExternalObjectStore: &v2.ObjectStoreConnection{}}}
	require.NoError(t, d.Default(ctx, old))
	next := old.DeepCopy()
	delete(next.Annotations, v1.BucketPendingAnnotation)
	next.Spec.ObjectStore["default"].ExternalObjectStore.Bucket = v2.ValueFromSecret("example-bucket-converted", "bucket", false)
	_, err := v.ValidateUpdate(ctx, old, next)
	require.NoError(t, err)
	next.Spec.ObjectStore["default"].ExternalObjectStore.Bucket = v2.LiteralValue("other")
	_, err = v.ValidateUpdate(ctx, old, next)
	require.ErrorContains(t, err, "object store is immutable")
}

func missingRegionFixture(t *testing.T, key string) *v2.WeightsAndBiases {
	t.Helper()
	w := &v2.WeightsAndBiases{ObjectMeta: metav1.ObjectMeta{Name: "example", Namespace: "default"}}
	w.Spec.Wandb = v2.WandbAppSpec{Hostname: "https://wandb.example.com", Version: testPinnedVersion}
	w.Spec.ObjectStore = map[string]v2.ObjectStoreSpec{"default": {}}
	w.Spec.ObjectStore[key] = v2.ObjectStoreSpec{ExternalObjectStore: &v2.ObjectStoreConnection{Bucket: v2.LiteralValue("files")}}
	require.NoError(t, (&WeightsAndBiasesCustomDefaulter{}).Default(t.Context(), w))
	return w
}

func storageValidator(t *testing.T, objects ...client.Object) *WeightsAndBiasesCustomValidator {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, v2.AddToScheme(scheme))
	require.NoError(t, chi.AddToScheme(scheme))
	return &WeightsAndBiasesCustomValidator{reader: fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()}
}

func TestClickHouseRequiresS3Location(t *testing.T) {
	ctx := t.Context()
	v := storageValidator(t)
	for _, key := range []string{"default", "clickhouse"} {
		t.Run(key, func(t *testing.T) {
			old := missingRegionFixture(t, key)
			path := "spec.objectStore[" + key + "].externalObjectStore.region"
			_, err := v.ValidateCreate(ctx, old)
			require.ErrorContains(t, err, path)
			explicit := old.DeepCopy()
			explicit.Spec.ObjectStore[key].ExternalObjectStore.Provider = v2.LiteralValue("s3")
			_, err = v.ValidateCreate(ctx, explicit)
			require.ErrorContains(t, err, path)
			metaUpdate := old.DeepCopy()
			metaUpdate.Finalizers = []string{"test.example.com/cleanup"}
			_, err = v.ValidateUpdate(ctx, old, metaUpdate)
			require.NoError(t, err)

			external := old.DeepCopy()
			external.Spec.ClickHouse["default"] = v2.ClickHouseSpec{ExternalClickHouse: &v2.ClickHouseConnection{Host: v2.LiteralValue("external")}}
			_, err = v.ValidateCreate(ctx, external)
			require.NoError(t, err)
			_, err = v.ValidateUpdate(ctx, external, old)
			require.ErrorContains(t, err, path)

			for _, fill := range []func(*v2.ObjectStoreConnection){
				func(c *v2.ObjectStoreConnection) { c.Region = v2.LiteralValue("us-west-2") },
				func(c *v2.ObjectStoreConnection) { c.Region = v2.ValueFromSecret("s3", "region", false) },
				func(c *v2.ObjectStoreConnection) {
					c.Endpoint = v2.LiteralValue("s3.example.com")
					c.Port = v2.LiteralValue("8443")
				},
				func(c *v2.ObjectStoreConnection) { c.Endpoint = v2.ValueFromSecret("s3", "host", false) },
			} {
				next := old.DeepCopy()
				fill(next.Spec.ObjectStore[key].ExternalObjectStore)
				_, err = v.ValidateCreate(ctx, next)
				require.NoError(t, err)
				_, err = v.ValidateUpdate(ctx, old, next)
				require.NoError(t, err)
				_, err = v.ValidateUpdate(ctx, next, old)
				require.ErrorContains(t, err, path)
				next.Spec.ObjectStore[key].ExternalObjectStore.Bucket = v2.LiteralValue("other")
				_, err = v.ValidateUpdate(ctx, old, next)
				require.ErrorContains(t, err, "object store is immutable")
			}
		})
	}
}

func TestClickHouseRegionRepairWithProviderSecret(t *testing.T) {
	ctx := t.Context()
	v := storageValidator(t)
	old := missingRegionFixture(t, "clickhouse")
	old.Spec.ObjectStore["clickhouse"].ExternalObjectStore.Provider = v2.ValueFromSecret("store", "provider", false)
	_, err := v.ValidateCreate(ctx, old)
	require.NoError(t, err)
	next := old.DeepCopy()
	next.Spec.ObjectStore["clickhouse"].ExternalObjectStore.Region = v2.ValueFromSecret("store", "region", false)
	_, err = v.ValidateUpdate(ctx, old, next)
	require.NoError(t, err)
	next.Spec.ObjectStore["clickhouse"].ExternalObjectStore.Provider = v2.ValueFromSecret("other", "provider", false)
	_, err = v.ValidateUpdate(ctx, old, next)
	require.ErrorContains(t, err, "object store is immutable")
}

func TestClickHouseRegionRepairRequiresNoDisk(t *testing.T) {
	ctx := t.Context()
	old := missingRegionFixture(t, "clickhouse")
	spec := old.Spec.ClickHouse["default"].ManagedClickHouse
	instance := &v2.ClickHouseInstance{ObjectMeta: metav1.ObjectMeta{Name: spec.Name, Namespace: spec.Namespace, UID: "first"}}
	instance.Spec.Managed = spec.DeepCopy()
	next := old.DeepCopy()
	next.Spec.ObjectStore["clickhouse"].ExternalObjectStore.Region = v2.LiteralValue("us-west-2")
	// A beta installation can already own a live disk before registration.
	disk := &chi.ClickHouseInstallation{ObjectMeta: metav1.ObjectMeta{Name: spec.Name, Namespace: spec.Namespace}}
	_, err := storageValidator(t, disk).ValidateUpdate(ctx, old, next)
	require.ErrorContains(t, err, "ClickHouse disk")

	ref := v2.InstanceReference{Namespace: spec.Namespace, Name: spec.Name, UID: instance.UID}
	old.Status.ClickHouseStatus = map[string]v2.InstanceSummary{"default": {Ref: ref}}
	_, err = storageValidator(t, instance).ValidateUpdate(ctx, old, next)
	require.NoError(t, err)
	_, err = storageValidator(t).ValidateUpdate(ctx, old, next)
	require.ErrorContains(t, err, "cannot verify")
	for _, mutate := range []func(*v2.ClickHouseInstance){
		func(ch *v2.ClickHouseInstance) {
			ch.Status.Resources = map[string]types.UID{"ClickHouseInstallation/" + spec.Name: "recorded"}
		},
		func(ch *v2.ClickHouseInstance) { ch.Status.Adopted = true },
		func(ch *v2.ClickHouseInstance) { ch.Spec.Phase = v2.InstanceAdoptBeta },
		func(ch *v2.ClickHouseInstance) { ch.UID = "replaced" },
	} {
		live := instance.DeepCopy()
		mutate(live)
		_, err = storageValidator(t, live).ValidateUpdate(ctx, old, next)
		require.ErrorContains(t, err, "spec.objectStore[clickhouse].externalObjectStore")
	}

	retired := instance.DeepCopy()
	retired.Name, retired.UID = "previous", "previous-uid"
	retired.Status.Resources = map[string]types.UID{"ClickHouseInstallation/previous": "old-disk"}
	old.Status.ClickHouseStatus["previous"] = v2.InstanceSummary{
		Ref:   v2.InstanceReference{Namespace: retired.Namespace, Name: retired.Name, UID: retired.UID},
		State: v2.InstanceRetired,
	}
	_, err = storageValidator(t, instance, retired).ValidateUpdate(ctx, old, next)
	require.ErrorContains(t, err, "ClickHouse disk")
}

func TestClickHouseRegionRepairProtectsSharedBroker(t *testing.T) {
	ctx := t.Context()
	old := missingRegionFixture(t, "default")
	k := old.Spec.Kafka.ManagedKafka
	n := bufstream.CreateNsNameBuilder(client.ObjectKey{Namespace: k.Namespace, Name: k.Name})
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: k.Namespace, Name: n.ConfigMapName()}}
	v := storageValidator(t, cm)
	next := old.DeepCopy()
	store := next.Spec.ObjectStore["default"].ExternalObjectStore
	store.Region = v2.LiteralValue("us-west-2")
	_, err := v.ValidateUpdate(ctx, old, next)
	require.ErrorContains(t, err, "Bufstream")
	store.Region = v2.LiteralValue("us-east-1")
	_, err = v.ValidateUpdate(ctx, old, next)
	require.NoError(t, err)
}

func TestNativeS3BufstreamRegionAdmission(t *testing.T) {
	ctx := t.Context()
	v := storageValidator(t)
	old := missingRegionFixture(t, "bufstream")
	_, err := v.ValidateCreate(ctx, old)
	require.NoError(t, err)
	next := old.DeepCopy()
	store := next.Spec.ObjectStore["bufstream"].ExternalObjectStore
	store.Region = v2.LiteralValue("us-east-1")
	_, err = v.ValidateUpdate(ctx, old, next)
	require.NoError(t, err)
	store.Region = v2.LiteralValue("us-gov-west-1")
	_, err = v.ValidateUpdate(ctx, old, next)
	require.ErrorContains(t, err, "Bufstream's object store is immutable")
}
