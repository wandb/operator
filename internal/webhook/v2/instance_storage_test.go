package v2

import (
	"testing"

	"github.com/stretchr/testify/require"
	v1 "github.com/wandb/operator/api/v1"
	v2 "github.com/wandb/operator/api/v2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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
		Bucket: v2.LiteralValue("files"), Path: v2.LiteralValue("prefix"), Region: v2.LiteralValue("us-east-1"),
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
	require.ErrorContains(t, err, "externalObjectStore.region")

	v = regionValidator()
	next.Spec.ObjectStore["default"].ExternalObjectStore.Region = v2.ValueFromSecret("s3", "region", false)
	_, err = v.ValidateUpdate(ctx, old, next)
	require.NoError(t, err)
	next.Spec.ObjectStore["default"].ExternalObjectStore.Bucket = v2.LiteralValue("other")
	_, err = v.ValidateUpdate(ctx, old, next)
	require.ErrorContains(t, err, "object store is immutable")
}

func TestV1BucketRegionInitialization(t *testing.T) {
	ctx := t.Context()
	v := regionValidator()
	old := missingRegionFixture(t, "default")
	old.Spec.ObjectStore["default"].ExternalObjectStore.Bucket = v2.ValueOrSecret{}
	old.Annotations = map[string]string{v1.BucketPendingAnnotation: `{"name":"files"}`}
	_, err := v.ValidateCreate(ctx, old)
	require.Error(t, err)
	next := old.DeepCopy()
	next.Spec.ObjectStore["default"].ExternalObjectStore.Region = v2.ValueFromSecret("s3", "region", false)
	_, err = v.ValidateUpdate(ctx, old, next)
	require.NoError(t, err)
	changed := next.DeepCopy()
	changed.Spec.ObjectStore["default"].ExternalObjectStore.Region = v2.LiteralValue("us-west-2")
	_, err = v.ValidateUpdate(ctx, next, changed)
	require.ErrorContains(t, err, "immutable")

	old.Spec.Kafka.ManagedKafka = nil
	for _, raw := range []string{`{"name":"files","region":"eu-west-1"}`, `{"name":"files?region=eu-west-1"}`} {
		old.Annotations[v1.BucketPendingAnnotation] = raw
		next.Annotations[v1.BucketPendingAnnotation] = raw
		_, err = v.ValidateUpdate(ctx, old, next)
		require.ErrorContains(t, err, "region")
	}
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

func regionValidator() WeightsAndBiasesCustomValidator {
	store := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "s3", Namespace: "default"},
		Data: map[string][]byte{
			"provider": []byte("s3"), "gcs": []byte("gcs"), "azure": []byte("azure"),
			"region": []byte("us-east-1"), "host": []byte("s3.example.com"),
			"empty": {}, "blank": []byte("  "),
		},
	}
	return WeightsAndBiasesCustomValidator{reader: fake.NewClientBuilder().WithObjects(store).Build()}
}

func TestNativeS3RegionRequiredAndImmutable(t *testing.T) {
	v := regionValidator()
	for _, key := range []string{"default", "clickhouse", "bufstream"} {
		t.Run(key, func(t *testing.T) {
			ctx := t.Context()
			missing := missingRegionFixture(t, key)
			path := "spec.objectStore[" + key + "].externalObjectStore.region"
			_, err := v.ValidateCreate(ctx, missing)
			require.ErrorContains(t, err, path)
			missing.Spec.ObjectStore[key].ExternalObjectStore.Provider = v2.LiteralValue("s3")
			_, err = v.ValidateCreate(ctx, missing)
			require.ErrorContains(t, err, path)
			blank := missing.DeepCopy()
			blank.Spec.ObjectStore[key].ExternalObjectStore.Region = v2.LiteralValue("  ")
			_, err = v.ValidateCreate(ctx, blank)
			require.ErrorContains(t, err, path)

			// Older installs must be able to complete deletion.
			metaUpdate := missing.DeepCopy()
			metaUpdate.Finalizers = []string{"test.example.com/cleanup"}
			_, err = v.ValidateUpdate(ctx, missing, metaUpdate)
			require.NoError(t, err)

			valid := missing.DeepCopy()
			valid.Spec.ObjectStore[key].ExternalObjectStore.Region = v2.LiteralValue("us-east-1")
			_, err = v.ValidateCreate(ctx, valid)
			require.NoError(t, err)
			_, err = v.ValidateUpdate(ctx, missing, valid)
			require.ErrorContains(t, err, "object store is immutable")
			_, err = v.ValidateUpdate(ctx, valid, missing)
			require.ErrorContains(t, err, path)

			for _, configure := range []func(*v2.ObjectStoreConnection){
				func(c *v2.ObjectStoreConnection) { c.Region = v2.LiteralValue("us-west-2") },
				func(c *v2.ObjectStoreConnection) { c.Region = v2.ValueFromSecret("s3", "region", false) },
				func(c *v2.ObjectStoreConnection) { c.Endpoint = v2.LiteralValue("s3.example.com") },
				func(c *v2.ObjectStoreConnection) { c.Endpoint = v2.ValueFromSecret("s3", "host", false) },
			} {
				alternative := missing.DeepCopy()
				configure(alternative.Spec.ObjectStore[key].ExternalObjectStore)
				_, err = v.ValidateCreate(ctx, alternative)
				require.NoError(t, err)
				_, err = v.ValidateUpdate(ctx, valid, alternative)
				require.ErrorContains(t, err, "object store is immutable")
			}
		})
	}
}

func TestSecretBackedRegionAdmission(t *testing.T) {
	v := regionValidator()
	ref := func(key string) v2.ValueOrSecret { return v2.ValueFromSecret("s3", key, false) }
	optional := v2.ValueFromSecret("s3", "missing", true)
	for _, key := range []string{"default", "clickhouse", "bufstream"} {
		base := missingRegionFixture(t, key)
		for _, tc := range []struct {
			name                       string
			provider, endpoint, region v2.ValueOrSecret
			requireRegion              bool
		}{
			{name: "native S3", provider: ref("provider"), requireRegion: true},
			{name: "empty provider defaults to S3", provider: ref("empty"), requireRegion: true},
			{name: "optional provider defaults to S3", provider: optional, requireRegion: true},
			{name: "empty endpoint", endpoint: ref("empty"), requireRegion: true},
			{name: "optional endpoint", endpoint: optional, requireRegion: true},
			{name: "empty region", region: ref("empty"), requireRegion: true},
			{name: "blank region", region: ref("blank"), requireRegion: true},
			{name: "optional region", region: optional, requireRegion: true},
			{name: "resolved region", provider: ref("provider"), endpoint: ref("empty"), region: ref("region")},
			{name: "literal region", provider: ref("provider"), region: v2.LiteralValue("us-west-2")},
			{name: "custom endpoint", provider: ref("provider"), endpoint: ref("host")},
			{name: "GCS", provider: ref("gcs")},
			{name: "Azure", provider: ref("azure")},
		} {
			t.Run(key+"/"+tc.name, func(t *testing.T) {
				w := base.DeepCopy()
				store := w.Spec.ObjectStore[key].ExternalObjectStore
				store.Provider, store.Endpoint, store.Region = tc.provider, tc.endpoint, tc.region
				_, err := v.ValidateCreate(t.Context(), w)
				if tc.requireRegion {
					require.ErrorContains(t, err, "spec.objectStore["+key+"].externalObjectStore.region")
				} else {
					require.NoError(t, err)
				}
			})
		}
	}
}

func TestUnresolvedProviderAdmission(t *testing.T) {
	w := missingRegionFixture(t, "bufstream")
	w.Spec.ObjectStore["bufstream"].ExternalObjectStore.Provider = v2.ValueFromSecret("missing", "provider", false)
	for _, v := range []WeightsAndBiasesCustomValidator{{}, regionValidator()} {
		_, err := v.ValidateCreate(t.Context(), w)
		require.ErrorContains(t, err, "spec.objectStore[bufstream].externalObjectStore")

		// A missing Secret must not prevent finalizer updates on existing installs.
		next := w.DeepCopy()
		next.Finalizers = []string{"test.example.com/cleanup"}
		_, err = v.ValidateUpdate(t.Context(), w, next)
		require.NoError(t, err)
	}
}

func TestRegionOnlyRequiredForSelectedAWSStores(t *testing.T) {
	ctx := t.Context()
	v := WeightsAndBiasesCustomValidator{}
	w := missingRegionFixture(t, "clickhouse")
	external := w.DeepCopy()
	external.Spec.ClickHouse["default"] = v2.ClickHouseSpec{ExternalClickHouse: &v2.ClickHouseConnection{Host: v2.LiteralValue("external")}}
	_, err := v.ValidateCreate(ctx, external)
	require.NoError(t, err)
	_, err = v.ValidateUpdate(ctx, external, w)
	require.ErrorContains(t, err, "spec.objectStore[clickhouse].externalObjectStore.region")

	w = missingRegionFixture(t, "bufstream")
	for _, provider := range []v2.ValueOrSecret{v2.LiteralValue("gcs"), v2.LiteralValue("azure")} {
		w.Spec.ObjectStore["bufstream"].ExternalObjectStore.Provider = provider
		_, err = v.ValidateCreate(ctx, w)
		require.NoError(t, err)
	}
}
