package v2

import (
	"encoding/json"
	"testing"

	mocoapi "github.com/cybozu-go/moco/api/v1beta2"
	"github.com/stretchr/testify/require"
	v2 "github.com/wandb/operator/api/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

func redisAdmission(t *testing.T, old any) admission.Request {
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
	previous := redisAdmission(t, w)
	w.Spec.Size = v2.SizeSmall
	w.Spec.Redis["default"].ManagedRedis.Sentinel.Enabled = true
	w.Spec.Redis["added"] = v2.RedisSpec{ManagedRedis: &v2.ManagedRedisSpec{}}
	w.Spec.Redis["external"] = v2.RedisSpec{ExternalRedis: &v2.RedisConnection{}}
	require.NoError(t, d.Default(admission.NewContextWithRequest(t.Context(), previous), w))
	require.False(t, w.Spec.Redis["default"].ManagedRedis.Sentinel.Enabled)
	require.True(t, w.Spec.Redis["added"].ManagedRedis.Sentinel.Enabled)
	require.Nil(t, w.Spec.Redis["external"].ManagedRedis)
	previous = redisAdmission(t, w)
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
	req := redisAdmission(t, w)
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
	require.False(t, allowed(redisAdmission(t, w)))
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
