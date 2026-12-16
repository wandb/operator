package reconciler

import (
	"context"
	"fmt"
	"time"

	mocoapi "github.com/cybozu-go/moco/api/v1beta2"
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	externalmysql "github.com/wandb/operator/internal/controller/infra/external/mysql"
	"github.com/wandb/operator/internal/controller/infra/managed/mysql/moco"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const MySQLStorageIndex = "mysqlInstanceName"

func ReconcileMySQL(ctx context.Context, c client.Client, db *v2.MySQLInstance, storage client.Reader, recorder record.EventRecorder) (time.Duration, error) {
	if !db.DeletionTimestamp.IsZero() || db.Status.Released != "" || db.Spec.Phase == "" || db.Spec.Phase == v2.InstanceRetired {
		return 0, nil
	}
	if !validInstanceBinding(db) {
		return 0, fmt.Errorf("invalid MySQL binding for %s", client.ObjectKeyFromObject(db))
	}
	before := db.Status.DeepCopy()
	if db.Status.Resources == nil {
		db.Status.Resources = map[string]types.UID{}
	}
	resources := &serviceClient{Client: c, owner: db, state: &db.Status}
	var delay time.Duration
	var err error
	switch db.Spec.Phase {
	case v2.InstanceAdoptBeta:
		if !db.Status.Adopted {
			err = adoptMySQL(ctx, resources, db)
		}
	case v2.InstanceDetach:
		err = detachInstance(ctx, c, db, &db.Status)
	case v2.InstancePurge:
		delay, err = purgeInstance(ctx, resources, db, mysqlInventory(db))
	case v2.InstanceActive:
		if db.Spec.Configured {
			delay, err = syncMySQL(ctx, resources, db, storage, recorder)
		}
	default:
		return 0, fmt.Errorf("unknown MySQL phase %q", db.Spec.Phase)
	}
	return finishInstance(ctx, c, db, &db.Status, before, delay, err)
}

func mysqlInventory(db *v2.MySQLInstance) serviceInventory {
	var inv serviceInventory
	if db.Spec.Managed == nil {
		inv.add(&corev1.Secret{}, externalmysql.ConnectionSecretNameFor(db.Spec.Key))
		inv.add(&corev1.Secret{}, inputSecretName(db))
		return inv
	}
	inv.root(&mocoapi.MySQLCluster{}, db.Name)
	inv.add(&corev1.ConfigMap{}, moco.MyCnfConfigMapName(db.Name))
	// Never claim a customer Secret just because it has the old Oracle name.
	if name := db.Name + "-db-password"; db.Spec.Phase == v2.InstancePurge && db.Status.Resources["Secret/"+name] != "" {
		inv.add(&corev1.Secret{}, name)
	}
	inv.add(&corev1.Secret{}, moco.CreateNsNameBuilder(client.ObjectKeyFromObject(db)).ConnectionName())
	inv.claimLabels = moco.InstanceLabels(db)
	return inv
}

func syncMySQL(ctx context.Context, c *serviceClient, db *v2.MySQLInstance, storage client.Reader, recorder record.EventRecorder) (time.Duration, error) {
	inv := mysqlInventory(db)
	if err := c.allow(inv); err != nil {
		return 0, err
	}
	db.Status.ConnectionSecretRef = nil
	if db.Spec.Managed == nil {
		if len(db.Spec.External) == 0 {
			return 0, fmt.Errorf("missing external MySQL settings for %s", db.Spec.Key)
		}
		cond := externalmysql.WriteState(ctx, c, db)
		cond, ref := externalmysql.ReadState(ctx, c, db.Namespace, db.Spec.Key, cond)
		if !meta.IsStatusConditionFalse(cond, common.ReconciledType) {
			db.Status.ConnectionSecretRef = ref
		}
		externalStatus(&db.Status, db.Generation, cond, db.Status.ConnectionSecretRef != nil)
	} else {
		cond := managedMysqlWriteState(ctx, c, db)
		if meta.IsStatusConditionFalse(cond, common.ReconciledType) {
			// Existing healthy pods cannot establish readiness for a rejected change.
			db.Status.Conditions = common.ComputeConditionUpdates(db.Status.Conditions, cond, db.Generation, common.DefaultConditionExpiry)
			db.Status.State, db.Status.Ready = common.ErrorState, false
			return 5 * time.Second, nil
		}
		observed, ref := moco.ReadState(ctx, c, db)
		status, events, _ := moco.ComputeStatus(ctx, true, db.Status.Conditions, append(cond, observed...), db.Generation)
		recordInstanceEvents(recorder, db, events)
		db.Status.WBInfraStatus = status
		db.Status.ConnectionSecretRef = ref
		db.Status.Ready = status.Ready && db.Status.ConnectionSecretRef != nil
		// Watches and the periodic repair pass use only this cluster's indexed cache entries.
		if storage != nil {
			parent := client.ObjectKey{Name: db.Spec.Installation, Namespace: db.Spec.InstallationNamespace}
			if err := c.discoverStorage(ctx, storage, parent, inv.claimLabels, false, client.MatchingFields{MySQLStorageIndex: db.Name}); err != nil {
				return 0, err
			}
		}
	}
	if !db.Status.Ready {
		return 5 * time.Second, nil
	}
	return time.Minute, nil
}

func adoptMySQL(ctx context.Context, c *serviceClient, db *v2.MySQLInstance) error {
	inv := mysqlInventory(db)
	// The betas still generated an ownerless Oracle Secret after switching to MOCO.
	if db.Spec.Managed != nil {
		pw := &corev1.Secret{}
		inv.add(pw, db.Name+"-db-password").verifyOrphan = func() error {
			if db.Status.Resources["MySQLCluster/"+db.Name] == "" || !labels.SelectorFromSet(inv.claimLabels).Matches(labels.Set(pw.Labels)) ||
				len(pw.Data["password"]) == 0 || len(pw.Data["rootPassword"]) == 0 {
				return fmt.Errorf("cannot verify beta MySQL password Secret %s", pw.Name)
			}
			return nil
		}
	}
	return adoptInstance(ctx, c, db, inv)
}
