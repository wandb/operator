package reconciler

import (
	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/infra/managed/redis/opstree"
	"github.com/wandb/operator/pkg/wandb/manifest"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func redisInstance(obj *v2.RedisInstance) Instance {
	return Instance{Object: obj, Kind: "RedisInstance", Inputs: &obj.Spec.InstanceInputs, State: &obj.Status.InstanceStatus, managed: obj.Spec.Managed != nil}
}

func planRedis(w *v2.WeightsAndBiases, key string, m *manifest.Manifest) (Instance, bool) {
	spec, ok := w.Spec.Redis[key]
	if !ok {
		return Instance{}, false
	}
	addr := redisAddress(w, key)
	obj := &v2.RedisInstance{Spec: redisSpec(w, key, m)}
	obj.Name, obj.Namespace = addr.Name, addr.Namespace
	i := redisInstance(obj)
	var infra v2.ManagedInfraSpec
	if spec.ManagedRedis != nil {
		infra = spec.ManagedRedis.ManagedInfraSpec
	}
	i.policy = instancePolicy(w, infra)
	return i, true
}

func redisSpec(w *v2.WeightsAndBiases, key string, m *manifest.Manifest) v2.RedisInstanceSpec {
	s := v2.RedisInstanceSpec{InstanceInputs: v2.InstanceInputs{Installation: w.Name, InstallationNamespace: w.Namespace, InstallationUID: w.UID, Key: key}}
	managed := w.Spec.Redis[key].ManagedRedis
	if managed == nil {
		s.ExternalGeneration = w.Generation
		return s
	}
	s.Managed = managed.DeepCopy()
	s.Managed.Affinity = w.GetAffinity(managed.ManagedInfraSpec)
	s.Managed.Tolerations = w.GetTolerations(managed.ManagedInfraSpec)
	s.ImagePullSecrets = w.Spec.Global.ImagePullSecrets
	if m != nil {
		cfg, _ := infraSizingConfig(m.Redis, key)
		s.Images = opstree.ResolveImages(cfg.Images, w.Spec.Global.ImageRegistry)
	}
	return s
}

func redisAddress(w *v2.WeightsAndBiases, key string) client.ObjectKey {
	if m := w.Spec.Redis[key].ManagedRedis; m != nil {
		return client.ObjectKey{Namespace: m.Namespace, Name: m.Name}
	}
	return client.ObjectKey{Namespace: w.Namespace, Name: opstree.DefaultSpecName(w.Name, key)}
}
