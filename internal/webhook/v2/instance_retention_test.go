package v2

import (
	"encoding/json"
	"testing"

	mocoapi "github.com/cybozu-go/moco/api/v1beta2"
	"github.com/stretchr/testify/require"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/reconciler"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

func TestReattachmentAdmission(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, v2.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, mocoapi.AddToScheme(scheme))
	w := &v2.WeightsAndBiases{ObjectMeta: metav1.ObjectMeta{Name: "team", Namespace: "default", UID: "new"}}
	w.Spec.Wandb = v2.WandbAppSpec{Hostname: "https://wandb.example.com", Version: testPinnedVersion}
	w.Spec.MySQL = map[string]v2.MySQLSpec{"default": {ManagedMysql: &v2.ManagedMysqlSpec{Name: "db", Namespace: w.Namespace}}}
	db := &v2.MySQLInstance{
		ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: w.Namespace, UID: "db-uid"},
		Spec: v2.MySQLInstanceSpec{
			InstanceInputs: v2.InstanceInputs{
				Installation: w.Name, InstallationNamespace: w.Namespace, InstallationUID: "old",
				Key: "default", Phase: v2.InstanceDetach, BoundUID: "db-uid",
			},
			Managed: w.Spec.MySQL["default"].ManagedMysql.DeepCopy(),
		},
		Status: v2.InstanceStatus{Released: v2.DetachOnDelete},
	}
	v := WeightsAndBiasesCustomValidator{reader: fake.NewClientBuilder().WithScheme(scheme).WithObjects(db).Build(), scheme: scheme}
	request := w.DeepCopy()
	request.Annotations = map[string]string{reconciler.AdoptFromUID: "old"}
	_, err := v.ValidateCreate(t.Context(), request)
	require.NoError(t, err)
	_, err = v.ValidateUpdate(t.Context(), w, request)
	require.NoError(t, err)

	for _, resource := range []string{"MySQLCluster/db", "PersistentVolumeClaim/data-moco-db-0"} {
		invalid := db.DeepCopy()
		invalid.Status.Resources = map[string]types.UID{resource: "missing"}
		guard := WeightsAndBiasesCustomValidator{reader: fake.NewClientBuilder().WithScheme(scheme).WithObjects(invalid).Build(), scheme: scheme}
		_, err = guard.ValidateCreate(t.Context(), request)
		require.ErrorContains(t, err, "not found")
	}

	for name, change := range map[string]func(*v2.WeightsAndBiases){
		"empty source":     func(next *v2.WeightsAndBiases) { next.Annotations[reconciler.AdoptFromUID] = "" },
		"wrong source":     func(next *v2.WeightsAndBiases) { next.Annotations[reconciler.AdoptFromUID] = "someone-else" },
		"wrong name":       func(next *v2.WeightsAndBiases) { next.Name = "different" },
		"wrong namespace":  func(next *v2.WeightsAndBiases) { next.Namespace = "other" },
		"missing instance": func(next *v2.WeightsAndBiases) { next.Spec.MySQL["default"].ManagedMysql.Name = "missing" },
	} {
		t.Run(name, func(t *testing.T) {
			next := request.DeepCopy()
			change(next)
			_, err := v.ValidateCreate(t.Context(), next)
			require.True(t, apierrors.IsInvalid(err))
			require.ErrorContains(t, err, reconciler.AdoptFromUID)
			_, err = v.ValidateUpdate(t.Context(), w, next)
			require.ErrorContains(t, err, reconciler.AdoptFromUID)
		})
	}

	changed := request.DeepCopy()
	changed.Annotations[reconciler.AdoptFromUID] = "someone-else"
	_, err = v.ValidateUpdate(t.Context(), request, changed)
	require.ErrorContains(t, err, reconciler.AdoptFromUID)
}

func TestReattachmentProtectsPinnedConfiguration(t *testing.T) {
	old := &v2.WeightsAndBiases{ObjectMeta: metav1.ObjectMeta{
		Name: "team", Namespace: "default", UID: "new",
		Annotations: map[string]string{reconciler.AdoptFromUID: "old"},
	}}
	old.Spec.Wandb = v2.WandbAppSpec{Hostname: "https://wandb.example.com", Version: testPinnedVersion}
	d := WeightsAndBiasesCustomDefaulter{}
	require.NoError(t, d.Default(t.Context(), old))
	ref := v2.InstanceReference{Name: old.Spec.MySQL["default"].ManagedMysql.Name, Namespace: old.Namespace, UID: "db-uid"}
	old.Status.MySQLStatus = map[string]v2.InstanceSummary{"default": {Ref: ref, State: v2.InstanceReattaching}}
	v := WeightsAndBiasesCustomValidator{}
	next := old.DeepCopy()
	next.Finalizers = []string{reconciler.CleanupFinalizer}
	next.Annotations["example.com/key"] = "value"
	require.NoError(t, d.Default(admission.NewContextWithRequest(t.Context(), wandbAdmission(t, old)), next))
	_, err := v.ValidateUpdate(t.Context(), old, next)
	require.NoError(t, err)

	for name, change := range map[string]func(*v2.WeightsAndBiases){
		"replace source": func(next *v2.WeightsAndBiases) { next.Annotations[reconciler.AdoptFromUID] = "other" },
		"remove source":  func(next *v2.WeightsAndBiases) { delete(next.Annotations, reconciler.AdoptFromUID) },
		"mysql":          func(next *v2.WeightsAndBiases) { next.Spec.MySQL["default"].ManagedMysql.Name = "other" },
		"redis":          func(next *v2.WeightsAndBiases) { delete(next.Spec.Redis, "default") },
		"clickhouse":     func(next *v2.WeightsAndBiases) { next.Spec.ClickHouse["default"].ManagedClickHouse.Name = "other" },
		"store":          func(next *v2.WeightsAndBiases) { next.Spec.ObjectStore["default"].ManagedObjectStore.Name = "other" },
		"bufstream":      func(next *v2.WeightsAndBiases) { next.Spec.Kafka.ManagedKafka.Name = "other" },
		"retention":      func(next *v2.WeightsAndBiases) { next.Spec.RetentionPolicy.OnDelete = v2.PurgeOnDelete },
		"size":           func(next *v2.WeightsAndBiases) { next.Spec.Size = v2.SizeSmall },
	} {
		t.Run(name, func(t *testing.T) {
			next := old.DeepCopy()
			next.Status.MySQLStatus = nil
			change(next)
			_, err := v.ValidateUpdate(t.Context(), old, next)
			require.ErrorContains(t, err, "wait for reattachment")
		})
	}

	old.Status.MySQLStatus["default"] = v2.InstanceSummary{Ref: ref, Ready: true}
	next = old.DeepCopy()
	next.Spec.Size = v2.SizeSmall
	_, err = v.ValidateUpdate(t.Context(), old, next)
	require.NoError(t, err)
	delete(next.Annotations, reconciler.AdoptFromUID)
	_, err = v.ValidateUpdate(t.Context(), old, next)
	require.NoError(t, err)
}

func wandbAdmission(t *testing.T, old *v2.WeightsAndBiases) admission.Request {
	t.Helper()
	req := admission.Request{}
	data, err := json.Marshal(old)
	require.NoError(t, err)
	req.OldObject.Raw = data
	return req
}

func TestRedisTopologyDefaults(t *testing.T) {
	d := &WeightsAndBiasesCustomDefaulter{}
	w := &v2.WeightsAndBiases{ObjectMeta: metav1.ObjectMeta{Name: "test", Namespace: "default"}}
	require.NoError(t, d.Default(t.Context(), w))
	require.Equal(t, v2.SizeDev, w.Spec.Size)
	require.True(t, w.Spec.Redis["default"].ManagedRedis.Sentinel.Enabled)
	w.Spec.Redis["default"].ManagedRedis.Sentinel.Enabled = false
	previous := wandbAdmission(t, w)
	w.Spec.Size = v2.SizeSmall
	w.Spec.Redis["default"].ManagedRedis.Sentinel.Enabled = true
	w.Spec.Redis["added"] = v2.RedisSpec{ManagedRedis: &v2.ManagedRedisSpec{}}
	w.Spec.Redis["external"] = v2.RedisSpec{ExternalRedis: &v2.RedisConnection{}}
	require.NoError(t, d.Default(admission.NewContextWithRequest(t.Context(), previous), w))
	require.False(t, w.Spec.Redis["default"].ManagedRedis.Sentinel.Enabled)
	require.True(t, w.Spec.Redis["added"].ManagedRedis.Sentinel.Enabled)
	require.Nil(t, w.Spec.Redis["external"].ManagedRedis)
	previous = wandbAdmission(t, w)
	w.Spec.Size = v2.SizeDev
	w.Spec.Redis["added"].ManagedRedis.Sentinel.Enabled = false
	require.NoError(t, d.Default(admission.NewContextWithRequest(t.Context(), previous), w))
	require.True(t, w.Spec.Redis["added"].ManagedRedis.Sentinel.Enabled)
}

func TestRedisDeleteGuard(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, v2.AddToScheme(scheme))
	require.NoError(t, mocoapi.AddToScheme(scheme))
	w := &v2.WeightsAndBiases{ObjectMeta: metav1.ObjectMeta{Name: "test", Namespace: "default", UID: "installation", ResourceVersion: "1", Finalizers: []string{"wandb.apps.wandb.com/cleanup"}}}
	w.Spec.Redis = map[string]v2.RedisSpec{"default": {ManagedRedis: &v2.ManagedRedisSpec{Name: "cache", Namespace: w.Namespace}}}
	i := &v2.RedisInstance{ObjectMeta: metav1.ObjectMeta{Name: "cache", Namespace: w.Namespace, UID: "redis"}, Spec: v2.RedisInstanceSpec{InstanceInputs: v2.InstanceInputs{Installation: w.Name, InstallationNamespace: w.Namespace, InstallationUID: w.UID, Key: "default"}, Managed: w.Spec.Redis["default"].ManagedRedis}}
	allowed := func(req admission.Request) bool {
		reader := fake.NewClientBuilder().WithScheme(scheme).WithObjects(w, i).Build()
		return (instanceDeleteGuard{reader: reader}).Handle(t.Context(), req).Allowed
	}
	req := wandbAdmission(t, w)
	require.False(t, allowed(req))
	w.Status.RedisStatus = map[string]v2.InstanceSummary{"default": {Ref: v2.InstanceReference{Name: i.Name, Namespace: i.Namespace, UID: i.UID}}}
	require.False(t, allowed(req))
	i.Spec.Phase, i.Spec.BoundUID = v2.InstanceActive, i.UID
	i.OwnerReferences = []metav1.OwnerReference{*metav1.NewControllerRef(w, v2.GroupVersion.WithKind("WeightsAndBiases"))}
	require.True(t, allowed(req))
	i.OwnerReferences = []metav1.OwnerReference{{UID: w.UID}}
	require.False(t, allowed(req))
	i.OwnerReferences = nil
	i.UID = "other"
	require.False(t, allowed(req))
	i.UID = "redis"
	w.ResourceVersion = "2"
	require.False(t, allowed(req))
	w.Finalizers = nil
	require.False(t, allowed(wandbAdmission(t, w)))
}

func TestRemovalDuringInstanceReservation(t *testing.T) {
	old := &v2.WeightsAndBiases{}
	old.Spec.MySQL = map[string]v2.MySQLSpec{"one": {}}
	old.Spec.Redis = map[string]v2.RedisSpec{"one": {}}
	old.Spec.ClickHouse = map[string]v2.ClickHouseSpec{"one": {}}
	old.Spec.ObjectStore = map[string]v2.ObjectStoreSpec{"one": {}}
	old.Spec.Kafka.ManagedKafka = &v2.ManagedKafkaSpec{}
	pending := v2.InstanceSummary{Ref: v2.InstanceReference{CreationID: "reserved"}}
	entries := map[string]v2.InstanceSummary{"one": pending}
	old.Status.MySQLStatus, old.Status.RedisStatus, old.Status.ClickHouseStatus, old.Status.ObjectStoreStatus = entries, entries, entries, entries
	old.Status.KafkaStatus = &pending
	require.Empty(t, validateReservations(old.DeepCopy(), old))
	next := &v2.WeightsAndBiases{}
	require.Len(t, validateReservations(next, old), 5)
	pending.Ref.UID = "registered"
	entries["one"] = pending
	require.Empty(t, validateReservations(next, old))
}
