package reconciler

import (
	"slices"

	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/infra/managed/redis/opstree"
	"github.com/wandb/operator/pkg/wandb/manifest"
)

func planRedis(w *v2.WeightsAndBiases, key string, m *manifest.Manifest) (Instance, bool) {
	spec, ok := w.Spec.Redis[key]
	if !ok {
		return Instance{}, false
	}
	managed := spec.ManagedRedis
	obj := &v2.RedisInstance{Spec: v2.RedisInstanceSpec{Managed: managed.DeepCopy()}}
	if managed == nil {
		return plannedInstance(w, InstanceFor(obj), key, opstree.DefaultSpecName(w.Name, key), w.Namespace, v2.ManagedInfraSpec{}, ""), true
	}
	plan := plannedInstance(w, InstanceFor(obj), key, managed.Name, managed.Namespace, managed.ManagedInfraSpec, "")
	obj.Spec.Managed.Affinity = w.GetAffinity(managed.ManagedInfraSpec)
	obj.Spec.Managed.Tolerations = w.GetTolerations(managed.ManagedInfraSpec)
	obj.Spec.ImagePullSecrets = slices.Clone(w.Spec.Global.ImagePullSecrets)
	cfg, _ := infraSizingConfig(m.Redis, key)
	obj.Spec.Images = opstree.ResolveImages(cfg.Images, w.Spec.Global.ImageRegistry)
	return plan, true
}
