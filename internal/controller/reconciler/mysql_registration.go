package reconciler

import (
	"slices"

	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/infra/managed/mysql/moco"
	"github.com/wandb/operator/pkg/wandb/manifest"
)

func planMySQL(w *v2.WeightsAndBiases, key string, m *manifest.Manifest) (Instance, bool) {
	sp, ok := w.Spec.MySQL[key]
	if !ok {
		return Instance{}, false
	}
	db := &v2.MySQLInstance{}
	db.Name, db.Namespace = moco.DefaultSpecName(w.Name, key), w.Namespace
	db.Spec.InstanceInputs = v2.InstanceInputs{Installation: w.Name, InstallationNamespace: w.Namespace, InstallationUID: w.UID, Key: key}
	var infra v2.ManagedInfraSpec
	if managed := sp.ManagedMysql; managed != nil {
		db.Name, db.Namespace, infra = managed.Name, managed.Namespace, managed.ManagedInfraSpec
		db.Spec.Managed = managed.DeepCopy()
		cfg, _ := infraSizingConfig(m.Mysql, key)
		db.Spec.Images = map[string]string{"mysql": moco.MocoMySQLImage(cfg.Images["mysql"], w.Spec.Global.ImageRegistry)}
		db.Spec.ImagePullSecrets = slices.Clone(w.Spec.Global.ImagePullSecrets)
	}
	plan := InstanceFor(db)
	plan.policy = instancePolicy(w, infra)
	return plan, true
}
