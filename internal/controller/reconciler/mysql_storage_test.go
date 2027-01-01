package reconciler

import (
	"context"
	"maps"
	"testing"

	mocoapi "github.com/cybozu-go/moco/api/v1beta2"
	mococonstants "github.com/cybozu-go/moco/pkg/constants"
	"github.com/stretchr/testify/require"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/controller/infra/managed/mysql/moco"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type mysqlClaimReads struct {
	client.Client
	names []string
}

func (c *mysqlClaimReads) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if _, ok := obj.(*corev1.PersistentVolumeClaim); ok {
		c.names = append(c.names, key.Name)
	}
	return c.Client.Get(ctx, key, obj, opts...)
}

func TestMySQLClaimPreflight(t *testing.T) {
	const first, second, third = "mysql-data-moco-db-0", "mysql-data-moco-db-1", "mysql-data-moco-db-2"
	for _, tc := range []struct {
		name             string
		current, desired int32
		claim            string
		recorded         bool
		blocked          bool
		reads            []string
	}{
		{"create", 0, 1, "", false, false, []string{first}},
		{"pre-existing", 0, 1, first, false, true, []string{first}},
		{"steady", 1, 1, first, false, false, nil},
		{"scale out", 1, 3, first, false, false, []string{second, third}},
		{"scale collision", 1, 3, third, false, true, []string{second, third}},
		{"recorded claim", 1, 3, third, true, false, []string{second, third}},
		{"lost claim", 1, 3, "", true, true, []string{second, third}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			c, w := serviceFixture(t)
			db := &v2.MySQLInstance{ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: w.Namespace, UID: "db-id"}}
			db.Spec.Managed = &v2.ManagedMysqlSpec{Replicas: tc.desired, StorageSize: "1Gi"}
			db.Spec.Images = map[string]string{"mysql": "mysql:8.4"}
			desired, cm, err := moco.ToMocoMySQLClusterSpec(db, c.Scheme())
			require.NoError(t, err)
			if tc.current > 0 {
				actual := desired.DeepCopy()
				actual.Spec.Replicas = tc.current
				require.NoError(t, c.Create(ctx, actual))
			}
			claim := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: tc.claim, Namespace: db.Namespace}}
			if tc.claim != "" {
				require.NoError(t, c.Create(ctx, claim))
			}
			if tc.recorded {
				uid := claim.UID
				if uid == "" {
					uid = "lost"
				}
				db.Status.Resources = map[string]types.UID{"PersistentVolumeClaim/" + third: uid}
			}
			reader := &mysqlClaimReads{Client: c}
			conditions := moco.WriteState(ctx, reader, db, desired, cm)
			require.Equal(t, tc.reads, reader.names)
			actual := &mocoapi.MySQLCluster{}
			err = c.Get(ctx, client.ObjectKeyFromObject(db), actual)
			if tc.blocked {
				require.Len(t, conditions, 1)
				require.Equal(t, "ClaimPreflightFailed", conditions[0].Reason)
				require.Contains(t, conditions[0].Message, tc.reads[len(tc.reads)-1])
				if tc.current == 0 {
					require.True(t, apierrors.IsNotFound(err))
					return
				}
				require.NoError(t, err)
				require.Equal(t, tc.current, actual.Spec.Replicas)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.desired, actual.Spec.Replicas)
		})
	}
}

func TestMySQLClaimProvenance(t *testing.T) {
	selector := map[string]string{
		mococonstants.LabelAppName:      mococonstants.AppNameMySQL,
		mococonstants.LabelAppInstance:  "db",
		mococonstants.LabelAppCreatedBy: mococonstants.AppCreator,
	}
	for _, tc := range []struct {
		name, ordinal                     string
		selector                          map[string]string
		labeled, recorded, want, conflict bool
	}{
		{name: "matching template and selector", ordinal: "0", selector: selector, labeled: true, want: true},
		{name: "name alone", ordinal: "0", selector: selector, conflict: true},
		{name: "matching generic selector", ordinal: "0", selector: map[string]string{"app": "db"}, labeled: true, conflict: true},
		{name: "unallocated ordinal", ordinal: "999", selector: selector, labeled: true},
		{name: "noncanonical ordinal", ordinal: "00", selector: selector, labeled: true},
		{name: "known retained claim", ordinal: "2", selector: selector, recorded: true, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			c, w := serviceFixture(t)
			db := &v2.MySQLInstance{ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: w.Namespace}}
			db.Spec.Managed = w.Spec.MySQL["default"].ManagedMysql
			db.Spec.Installation, db.Spec.InstallationNamespace = w.Name, w.Namespace
			db.Status.Resources = map[string]types.UID{"MySQLCluster/db": "cluster-id"}
			sts := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "moco-db", Namespace: db.Namespace,
				OwnerReferences: []metav1.OwnerReference{{Kind: "MySQLCluster", Name: "db", UID: "cluster-id"}}}}
			sts.Spec.Replicas = ptr.To(int32(1))
			sts.Spec.Selector = &metav1.LabelSelector{MatchLabels: tc.selector}
			sts.Spec.VolumeClaimTemplates = []corev1.PersistentVolumeClaim{{ObjectMeta: metav1.ObjectMeta{Name: "mysql-data"}}}
			require.NoError(t, c.Create(ctx, sts))
			pvc := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "mysql-data-moco-db-" + tc.ordinal, Namespace: db.Namespace}}
			if tc.labeled {
				pvc.Labels = maps.Clone(tc.selector)
			}
			require.NoError(t, c.Create(ctx, pvc))
			id := "PersistentVolumeClaim/" + pvc.Name
			if tc.recorded {
				db.Status.Resources[id] = pvc.UID
			}
			sc := &serviceClient{Client: c, owner: db, state: &db.Status}
			inv := mysqlInventory(db)
			require.NoError(t, sc.allow(inv))
			for _, purge := range []bool{false, true} {
				err := sc.discoverStorage(ctx, c, client.ObjectKeyFromObject(w), inv.claimLabels, purge)
				if tc.conflict {
					require.ErrorContains(t, err, pvc.Name)
				} else {
					require.NoError(t, err)
				}
				require.Equal(t, tc.want, db.Status.Resources[id] == pvc.UID)
				require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(pvc), pvc))
				require.Equal(t, tc.want, pvc.Labels[common.WandbNameLabel] == w.Name)
			}
		})
	}
}
