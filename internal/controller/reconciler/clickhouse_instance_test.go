package reconciler

import (
	"testing"

	"github.com/stretchr/testify/require"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity"
	chk "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse-keeper.altinity.com/v1"
	chi "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/clickhouse.altinity.com/v1"
	altinitytypes "github.com/wandb/operator/pkg/vendored/altinity-clickhouse/common/types"
	"github.com/wandb/operator/pkg/wandb/manifest"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

func TestClickHouseInstanceWaitsForStoppedKeeper(t *testing.T) {
	ctx := t.Context()
	c, w := serviceFixture(t)
	keeper := &chk.ClickHouseKeeperInstallation{ObjectMeta: metav1.ObjectMeta{Name: "keeper", Namespace: w.Namespace, Generation: 4}}
	keeper.Spec.Stop = altinitytypes.NewStringBool(true)
	require.NoError(t, c.Create(ctx, keeper))
	applied := keeper.DeepCopy()
	applied.Generation--
	keeper.Status = &chk.Status{Status: chk.StatusCompleted, NormalizedCRCompleted: applied}
	sts := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "keeper-0", Namespace: w.Namespace}}
	zero := int32(0)
	sts.Spec.Replicas = &zero
	require.NoError(t, controllerutil.SetControllerReference(keeper, sts, c.Scheme()))
	require.NoError(t, c.Create(ctx, sts))
	svc := &v2.ClickHouseInstance{ObjectMeta: metav1.ObjectMeta{Namespace: w.Namespace}}
	svc.Status.Resources = map[string]types.UID{"StatefulSet/" + sts.Name: sts.UID}
	check := func(want bool) {
		t.Helper()
		stopped, err := stopKeeper(ctx, c, svc, keeper)
		require.NoError(t, err)
		require.Equal(t, want, stopped)
	}
	check(false)
	applied.Generation = keeper.Generation
	sts.Status.Replicas = 1
	require.NoError(t, c.Status().Update(ctx, sts))
	check(false)
	sts.Status.Replicas = 0
	require.NoError(t, c.Status().Update(ctx, sts))
	check(true)
}

func TestClickHouseProvisionAndDetach(t *testing.T) {
	ctx := t.Context()
	c, w := serviceFixture(t)
	w.Spec.Global.ImageRegistry = "images.local"
	w.Spec.Global.ImagePullSecrets = []corev1.LocalObjectReference{{Name: "regcred"}}
	w.Spec.Tolerations = &[]corev1.Toleration{{Key: "analytics", Operator: corev1.TolerationOpExists}}
	spec := w.Spec.ClickHouse["default"].ManagedClickHouse
	spec.StorageSize, spec.Keeper.StorageSize = "10Gi", "1Gi"
	spec.Replicas, spec.Keeper.Replicas = 1, 1
	require.NoError(t, c.Update(ctx, w))
	m := &manifest.Manifest{
		Clickhouse:       map[string]manifest.InfraConfig{"default": {Images: map[string]manifest.ImageRef{"server": {Repository: "server", Tag: "1"}}}},
		ClickhouseKeeper: map[string]manifest.InfraConfig{"default": {Images: map[string]manifest.ImageRef{"keeper": {Repository: "keeper", Tag: "2"}}}},
	}
	require.NoError(t, reconcileInstances(ctx, c, w, m))
	obj := &v2.ClickHouseInstance{}
	key := client.ObjectKey{Namespace: spec.Namespace, Name: spec.Name}
	require.NoError(t, c.Get(ctx, key, obj))
	require.True(t, metav1.IsControlledBy(obj, w))
	require.False(t, obj.Status.Adopted)
	require.Equal(t, v2.InstanceActive, obj.Spec.Phase)
	require.Equal(t, w.Status.ObjectStoreStatus["default"].Ref.UID, obj.Spec.ObjectStoreUID)
	require.Equal(t, w.Spec.Tolerations, obj.Spec.Managed.Tolerations)
	require.Nil(t, spec.Tolerations)

	trace := instanceReadTrace{Client: c, t: t}
	_, err := ReconcileClickHouse(ctx, trace, obj, nil, nil)
	require.NoError(t, err)
	require.Equal(t, common.PendingState, obj.Status.State)
	require.True(t, apierrors.IsNotFound(c.Get(ctx, key, &chi.ClickHouseInstallation{})))

	store := &v2.ObjectStoreInstance{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: obj.Spec.ObjectStoreNamespace, Name: obj.Spec.ObjectStoreName}, store))
	output := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: store.Namespace, Name: store.Name + "-objectstore-connection"},
		Data:       map[string][]byte{"Bucket": []byte("bucket"), "Host": []byte("s3.local"), "AccessKey": []byte("access"), "SecretKey": []byte("secret")},
	}
	require.NoError(t, controllerutil.SetControllerReference(store, output, c.Scheme()))
	require.NoError(t, c.Create(ctx, output))
	store.Status.Ready = true
	_, store.Status.ObservedSeaweedSpecHash, err = desiredSeaweed(ctx, c, store)
	require.NoError(t, err)
	store.Status.ObservedGeneration = store.Generation
	store.Status.Resources = map[string]types.UID{"Secret/" + output.Name: output.UID}
	store.Status.ConnectionSecretRef = &corev1.LocalObjectReference{Name: output.Name}
	require.NoError(t, c.Status().Update(ctx, store))

	_, err = ReconcileClickHouse(ctx, trace, obj, nil, nil)
	require.NoError(t, err)
	server := &chi.ClickHouseInstallation{}
	keeper := &chk.ClickHouseKeeperInstallation{}
	require.NoError(t, c.Get(ctx, key, server))
	require.NoError(t, c.Get(ctx, altinity.KeeperNsName(spec), keeper))
	require.True(t, metav1.IsControlledBy(server, obj))
	require.True(t, metav1.IsControlledBy(keeper, obj))
	serverPod := server.Spec.Templates.PodTemplates[0].Spec
	require.Equal(t, "images.local/server:1", serverPod.Containers[0].Image)
	require.Equal(t, "images.local/keeper:2", keeper.Spec.Templates.PodTemplates[0].Spec.Containers[0].Image)
	require.Equal(t, w.Spec.Global.ImagePullSecrets, serverPod.ImagePullSecrets)
	require.Equal(t, *w.Spec.Tolerations, serverPod.Tolerations)
	require.Equal(t, output.Name, server.Spec.Configuration.Settings.Get("storage_configuration/disks/s3_disk/access_key_id").GetSecretKeyRef().Name)

	require.NoError(t, c.Delete(ctx, w))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(w), w))
	done, err := releaseInstances(ctx, c, w)
	require.NoError(t, err)
	require.False(t, done)
	require.NoError(t, c.Get(ctx, key, obj))
	require.Equal(t, v2.InstanceDetach, obj.Spec.Phase)
	trace.detaching = true
	_, err = ReconcileClickHouse(ctx, trace, obj, nil, nil)
	require.NoError(t, err)
	require.Equal(t, v2.DetachOnDelete, obj.Status.Released)
	require.Empty(t, obj.OwnerReferences)
	require.False(t, obj.Status.Ready)
	for _, target := range []client.Object{server, keeper, output} {
		version := target.GetResourceVersion()
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(target), target))
		require.Equal(t, version, target.GetResourceVersion())
	}
}

func TestClickHouseProtectsExternalDiskBeforeCredentialRotation(t *testing.T) {
	ctx := t.Context()
	c, w := serviceFixture(t)
	spec := w.Spec.ClickHouse["default"].ManagedClickHouse
	spec.StorageSize, spec.Keeper.StorageSize = "10Gi", "1Gi"
	spec.Replicas, spec.Keeper.Replicas = 1, 1
	w.Spec.ObjectStore["clickhouse"] = v2.ObjectStoreSpec{ExternalObjectStore: &v2.ObjectStoreConnection{
		Bucket: v2.ValueFromSecret("input", "bucket", false),
	}}
	require.NoError(t, c.Update(ctx, w))
	require.NoError(t, reconcileInstances(ctx, c, w, &manifest.Manifest{}))
	ref := w.Status.ObjectStoreStatus["clickhouse"].Ref
	store := &v2.ObjectStoreInstance{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: ref.Namespace, Name: ref.Name}, store))
	source := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: store.Namespace, Name: connectionName(store)},
		Data: map[string][]byte{"Bucket": []byte("original"), "Region": []byte("us-east-1"),
			"AccessKey": []byte("access"), "SecretKey": []byte("initial")},
	}
	require.NoError(t, controllerutil.SetControllerReference(store, source, c.Scheme()))
	require.NoError(t, c.Create(ctx, source))
	store.Status.Ready = true
	store.Status.ObservedGeneration = store.Generation
	store.Status.Resources = map[string]types.UID{"Secret/" + source.Name: source.UID}
	store.Status.ConnectionSecretRef = &corev1.LocalObjectReference{Name: source.Name}
	require.NoError(t, c.Status().Update(ctx, store))
	live, err := runService(t, c, w, "ClickHouseInstance/default")
	require.NoError(t, err)
	server := &chi.ClickHouseInstallation{}
	key := client.ObjectKeyFromObject(live.Object)
	require.NoError(t, c.Get(ctx, key, server))
	version := server.ResourceVersion
	credentials := server.Spec.Configuration.Settings.Get("storage_configuration/disks/s3_disk/access_key_id").GetSecretKeyRef()
	require.NotNil(t, credentials)
	require.Equal(t, storeInputName(live.Object), credentials.Name)

	source.Data["Bucket"], source.Data["SecretKey"] = []byte("other"), []byte("rotated")
	require.NoError(t, c.Update(ctx, source))
	_, err = runService(t, c, w, "ClickHouseInstance/default")
	require.ErrorContains(t, err, "object store location is immutable")
	require.NoError(t, c.Get(ctx, key, server))
	require.Equal(t, version, server.ResourceVersion)
	local := &corev1.Secret{}
	localKey := client.ObjectKey{Namespace: server.Namespace, Name: credentials.Name}
	require.NoError(t, c.Get(ctx, localKey, local))
	require.Equal(t, "initial", string(local.Data["SecretKey"]))

	source.Data["Bucket"] = []byte("original")
	require.NoError(t, c.Update(ctx, source))
	_, err = runService(t, c, w, "ClickHouseInstance/default")
	require.NoError(t, err)
	require.NoError(t, c.Get(ctx, localKey, local))
	require.Equal(t, "rotated", string(local.Data["SecretKey"]))
}

func TestClickHouseExternalRotation(t *testing.T) {
	ctx := t.Context()
	c, w := serviceFixture(t)
	source := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "external", Namespace: w.Namespace},
		Data:       map[string][]byte{"password": []byte("first")},
	}
	require.NoError(t, c.Create(ctx, source))
	w.Spec.ClickHouse["default"] = v2.ClickHouseSpec{ExternalClickHouse: &v2.ClickHouseConnection{
		Host:       v2.LiteralValue("db.local"),
		Password:   v2.ValueFromSecret(source.Name, "password", false),
		Replicated: v2.LiteralValue("false"),
	}}
	require.NoError(t, c.Update(ctx, w))
	require.NoError(t, reconcileInstances(ctx, c, w, &manifest.Manifest{}))
	summary := w.Status.ClickHouseStatus["default"]
	obj := &v2.ClickHouseInstance{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: summary.Ref.Name, Namespace: summary.Ref.Namespace}, obj))
	require.Equal(t, inputSecretName(obj), obj.Spec.External["Host"].Name)
	require.Equal(t, source.Name, obj.Spec.External["Password"].Name)
	trace := instanceReadTrace{Client: c, t: t}
	for _, password := range []string{"first", "rotated"} {
		source.Data["password"] = []byte(password)
		require.NoError(t, c.Update(ctx, source))
		_, err := ReconcileClickHouse(ctx, trace, obj, nil, nil)
		require.NoError(t, err)
		require.True(t, obj.Status.Ready)
		require.NotNil(t, obj.Status.ConnectionSecretRef)
		output := &corev1.Secret{}
		require.NoError(t, c.Get(ctx, client.ObjectKey{Name: obj.Status.ConnectionSecretRef.Name, Namespace: obj.Namespace}, output))
		require.True(t, metav1.IsControlledBy(output, obj))
		require.Equal(t, "db.local", output.StringData["Host"])
		require.Equal(t, password, output.StringData["Password"])
		require.Equal(t, "false", output.StringData["Replicated"])
	}
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(source), source))
	require.Empty(t, source.OwnerReferences)
	require.NoError(t, c.Delete(ctx, source))
	_, err := ReconcileClickHouse(ctx, trace, obj, nil, nil)
	require.NoError(t, err)
	require.False(t, obj.Status.Ready)
	require.Nil(t, obj.Status.ConnectionSecretRef)
}

func TestClickHouseResumeBetaTransfer(t *testing.T) {
	ctx := t.Context()
	c, w := serviceFixture(t)
	spec := w.Spec.ClickHouse["default"].ManagedClickHouse
	conn := &corev1.Secret{Data: map[string][]byte{"Password": []byte("preserved")}}
	roots := []client.Object{
		&chi.ClickHouseInstallation{ObjectMeta: metav1.ObjectMeta{Name: spec.Name}},
		&chk.ClickHouseKeeperInstallation{ObjectMeta: metav1.ObjectMeta{Name: altinity.KeeperNsName(spec).Name}},
		&corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: spec.Name}},
	}
	for _, root := range roots {
		root.SetNamespace(spec.Namespace)
		require.NoError(t, controllerutil.SetControllerReference(w, root, c.Scheme()))
		require.NoError(t, c.Create(ctx, root))
	}
	// Both beta versions wrote a plain owner reference on the connection Secret.
	conn.Name = altinity.CreateNsNameBuilder(client.ObjectKeyFromObject(roots[0])).ConnectionName()
	conn.Namespace = spec.Namespace
	require.NoError(t, controllerutil.SetOwnerReference(w, conn, c.Scheme()))
	require.NoError(t, c.Create(ctx, conn))
	require.NoError(t, reconcileInstances(ctx, c, w, nil))
	obj := &v2.ClickHouseInstance{}
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(roots[0]), obj))
	require.Equal(t, v2.InstanceAdoptBeta, obj.Spec.Phase)
	require.False(t, obj.Spec.Configured)
	require.Error(t, CheckInstanceDeletion(ctx, c, w))

	// Simulate a crash after transferring CHI but before persisting its UID.
	require.NoError(t, common.SetInstanceController(obj, c.Scheme(), roots[0]))
	require.NoError(t, c.Update(ctx, roots[0]))
	_, err := ReconcileClickHouse(ctx, c, obj, nil, nil)
	require.NoError(t, err)
	require.True(t, obj.Status.Adopted)
	for _, target := range append(roots, conn) {
		uid := target.GetUID()
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(target), target))
		require.True(t, metav1.IsControlledBy(target, obj))
		require.Equal(t, uid, target.GetUID())
	}
	require.Equal(t, []byte("preserved"), conn.Data["Password"])
	require.NoError(t, CheckInstanceDeletion(ctx, c, w))
}
