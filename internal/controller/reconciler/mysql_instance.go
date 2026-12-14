package reconciler

import (
	"context"
	"fmt"
	"time"

	mocoapi "github.com/cybozu-go/moco/api/v1beta2"
	v2 "github.com/wandb/operator/api/v2"
	externalmysql "github.com/wandb/operator/internal/controller/infra/external/mysql"
	"github.com/wandb/operator/internal/controller/infra/managed/mysql/moco"
	"github.com/wandb/operator/pkg/utils"
	"github.com/wandb/operator/pkg/wandb/manifest"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type mysqlService struct{ *v2.MySQLInstance }

func ReconcileMySQL(ctx context.Context, c client.Client, obj *v2.MySQLInstance) (time.Duration, error) {
	return reconcileService(ctx, c, mysqlService{obj}, planMySQL)
}

func planMySQL(w *v2.WeightsAndBiases, key string, m *manifest.Manifest) (Instance, bool) {
	sp, ok := w.Spec.MySQL[key]
	if !ok {
		return Instance{}, false
	}

	managed := sp.ManagedMysql
	name, ns, infra := moco.DefaultSpecName(w.Name, key), w.Namespace, v2.ManagedInfraSpec{}
	if managed != nil {
		name, ns, infra = managed.Name, managed.Namespace, managed.ManagedInfraSpec
	}
	cfg, _ := infraSizingConfig(m.Mysql, key)
	obj := &v2.MySQLInstance{Spec: v2.MySQLInstanceSpec{Managed: managed.DeepCopy()}}
	return plannedInstance(w, mysqlService{obj}.instance(), key, name, ns, infra, cfg.Images, ""), true
}

func (s mysqlService) instance() Instance {
	return Instance{
		Object:     s.MySQLInstance,
		Kind:       "MySQLInstance",
		Inputs:     &s.Spec.InstanceInputs,
		State:      &s.Status.InstanceStatus,
		Connection: s.Status.Connection,
		managed:    s.Spec.Managed != nil,
	}
}

func (s mysqlService) validAddress() bool {
	spec := s.Spec.Managed
	if spec == nil {
		return s.Namespace == s.Spec.InstallationNamespace
	}
	return spec.Name == s.Name && spec.Namespace == s.Namespace
}

func (s mysqlService) inventory(w *v2.WeightsAndBiases) serviceInventory {
	obj := s.MySQLInstance
	var inv serviceInventory
	if obj.Spec.Managed == nil {
		inv.add(&corev1.Secret{}, externalmysql.ConnectionSecretNameFor(obj.Spec.Key))
		return inv
	}
	inv.root(&mocoapi.MySQLCluster{}, obj.Name)
	inv.add(&corev1.ConfigMap{}, moco.MyCnfConfigMapName(obj.Name))
	inv.claimLabels = moco.BuildWandbMysqlLabels(w)
	// Beta installations can have an ownerless password Secret. Require a verified cluster and both keys.
	pw := &corev1.Secret{}
	inv.add(pw, obj.Name+"-db-password").verifyOrphan = func() error {
		required := labels.SelectorFromSet(inv.claimLabels)
		if obj.Status.Resources["MySQLCluster/"+obj.Name] == "" || !required.Matches(labels.Set(pw.Labels)) || len(pw.Data["password"]) == 0 || len(pw.Data["rootPassword"]) == 0 {
			return fmt.Errorf("cannot verify beta MySQL password Secret %s", pw.Name)
		}
		return nil
	}
	inv.add(&corev1.Secret{}, moco.CreateNsNameBuilder(client.ObjectKeyFromObject(obj)).ConnectionName())
	return inv
}

func (s mysqlService) provision(ctx context.Context, c client.Client, w *v2.WeightsAndBiases) error {
	obj := s.MySQLInstance
	key := obj.Spec.Key
	nn := client.ObjectKeyFromObject(obj)
	old := obj.Status.Conditions
	gen := obj.Generation

	if obj.Spec.Managed == nil {
		conn := w.Spec.MySQL[key].ExternalMysql
		if conn == nil {
			return fmt.Errorf("missing external MySQL configuration for %s", key)
		}
		cond := externalmysql.WriteState(ctx, c, obj, key, conn)
		cond, output := externalmysql.ReadState(ctx, c, w, key, cond)
		if output != nil {
			obj.Status.Connection = *output
		}
		externalStatus(&obj.Status.InstanceStatus, obj.Generation, cond, output != nil)
		return nil
	}
	m := manifest.Manifest{Mysql: instanceConfig(obj.Spec.Images)}
	cond := managedMysqlWriteState(ctx, c, obj, w, obj.Spec.Managed, m)
	observed, conn := moco.ReadState(ctx, c, nn, obj)
	status, _, _ := moco.ComputeStatus(ctx, true, old, append(cond, observed...), utils.Coalesce(conn, &obj.Status.Connection), gen)
	obj.Status.WBInfraStatus = status.WBInfraStatus
	obj.Status.Connection = status.Connection
	obj.Status.Ready = obj.Status.Ready && conn != nil
	return nil
}
