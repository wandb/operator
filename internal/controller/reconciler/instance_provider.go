package reconciler

import (
	"context"
	"fmt"

	v2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/common"
	"github.com/wandb/operator/internal/controller/infra/external"
	externalch "github.com/wandb/operator/internal/controller/infra/external/clickhouse"
	externalmysql "github.com/wandb/operator/internal/controller/infra/external/mysql"
	externalstore "github.com/wandb/operator/internal/controller/infra/external/objectstore"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity/keeper"
	"github.com/wandb/operator/internal/controller/infra/managed/kafka/bufstream"
	"github.com/wandb/operator/internal/controller/infra/managed/mysql/moco"
	"github.com/wandb/operator/internal/controller/infra/managed/objectstore/seaweedfs"
	"github.com/wandb/operator/pkg/utils"
	"github.com/wandb/operator/pkg/wandb/manifest"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func instanceError(err error) []metav1.Condition {
	return []metav1.Condition{{Type: common.ReconciledType, Status: metav1.ConditionFalse, Reason: common.ControllerErrorReason, Message: err.Error()}}
}

func (i Instance) externalStatus(conditions []metav1.Condition, connected bool) {
	i.State.State, i.State.Ready, i.State.Conditions = external.InferExternalStatus(i.State.Conditions, conditions, i.GetGeneration(), connected)
}

func (i Instance) provision(ctx context.Context, c client.Client, w *v2.WeightsAndBiases) error {
	key := i.Inputs.Key
	nn := client.ObjectKeyFromObject(i.Object)
	images := make(map[string]manifest.ImageRef, len(i.Inputs.Images))
	for name, image := range i.Inputs.Images {
		images[name] = manifest.ImageRef{Repository: image}
	}
	cfg := map[string]manifest.InfraConfig{v2.DefaultInstanceName: {Images: images}}
	m := manifest.Manifest{Mysql: cfg, Bucket: cfg, Clickhouse: cfg, ClickhouseKeeper: cfg, Kafka: manifest.KafkaConfig{Images: images}}
	old := i.State.Conditions
	gen := i.GetGeneration()
	if w.Spec.Tolerations == nil {
		empty := []corev1.Toleration{}
		w.Spec.Tolerations = &empty
	}
	switch obj := i.Object.(type) {
	case *v2.MySQLInstance:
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
			i.externalStatus(cond, output != nil)
			break
		}
		cond := managedMysqlWriteState(ctx, c, obj, w, obj.Spec.Managed, m)
		observed, conn := moco.ReadState(ctx, c, nn, obj)
		status, _, _ := moco.ComputeStatus(ctx, true, old, append(cond, observed...), utils.Coalesce(conn, &obj.Status.Connection), gen)
		i.State.WBInfraStatus = status.WBInfraStatus
		obj.Status.Connection = status.Connection
		i.State.Ready = i.State.Ready && conn != nil
	case *v2.ObjectStoreInstance:
		if obj.Spec.Managed == nil {
			conn := w.Spec.ObjectStore[key].ExternalObjectStore
			if conn == nil {
				return fmt.Errorf("missing external object store configuration for %s", key)
			}
			cond, output := externalstore.WriteState(ctx, c, obj, key, conn)
			if output != nil {
				obj.Status.Connection = *output
			}
			i.externalStatus(cond, output != nil)
			break
		}
		cond, conn := managedObjectStoreWriteState(ctx, c, obj, w, obj.Spec.Managed, m)
		cond = append(cond, seaweedfs.ReadState(ctx, c, nn)...)
		status, _, _ := seaweedfs.ComputeStatus(ctx, true, old, cond, utils.Coalesce(conn, &obj.Status.Connection), gen)
		i.State.WBInfraStatus = status.WBInfraStatus
		obj.Status.Connection = status.Connection
		i.State.Ready = i.State.Ready && conn != nil
	case *v2.ClickHouseInstance:
		if obj.Spec.Managed == nil {
			conn := w.Spec.ClickHouse[key].ExternalClickHouse
			if conn == nil {
				return fmt.Errorf("missing external ClickHouse configuration for %s", key)
			}
			cond := externalch.WriteState(ctx, c, obj, key, conn)
			cond, output := externalch.ReadState(ctx, c, w, key, cond)
			if output != nil {
				obj.Status.Connection = *output
			}
			i.externalStatus(cond, output != nil)
			break
		}
		cond := managedClickHouseWriteState(ctx, c, obj, w, obj.Spec.Managed, m)
		observed, conn := altinity.ReadState(ctx, c, nn, obj)
		cond = append(cond, observed...)
		cond = append(cond, keeper.ReadState(ctx, c, altinity.KeeperNsName(obj.Spec.Managed))...)
		status, _, _ := altinity.ComputeStatus(ctx, true, old, cond, utils.Coalesce(conn, &obj.Status.Connection), gen)
		i.State.WBInfraStatus = status.WBInfraStatus
		obj.Status.Connection = status.Connection
		i.State.Ready = i.State.Ready && conn != nil
	case *v2.BufstreamInstance:
		w.Spec.Kafka.ManagedKafka = obj.Spec.Managed
		cond := bufstream.WriteInstance(ctx, c, obj, w, m)
		observed, conn := bufstream.ReadState(ctx, c, nn, obj)
		status, _, _ := bufstream.ComputeStatus(ctx, true, old, append(cond, observed...), utils.Coalesce(conn, &obj.Status.Connection), gen)
		i.State.WBInfraStatus = status.WBInfraStatus
		obj.Status.Connection = status.Connection
		i.State.Ready = i.State.Ready && conn != nil
	}
	return nil
}

// Verify the exact store selected by the planner before consuming its output.
func (i Instance) loadStorage(ctx context.Context, c client.Client, w *v2.WeightsAndBiases) (bool, error) {
	key := i.Inputs.ObjectStoreKey
	if key == "" {
		return true, nil
	}
	id := "ObjectStoreInstance/" + key
	ref := w.Status.InfraInstances[id]
	if ref.UID == "" || i.Inputs.ObjectStoreUID == "" {
		return false, nil
	}
	if i.Inputs.ObjectStoreUID != ref.UID {
		return false, fmt.Errorf("object store identity changed for %s", i.id())
	}
	store := &v2.ObjectStoreInstance{}
	if err := c.Get(ctx, client.ObjectKey{Namespace: ref.Namespace, Name: ref.Name}, store); err != nil {
		return false, err
	}
	dep := InstanceFor(store)
	if !dep.Matches(w, id) || !store.DeletionTimestamp.IsZero() || dep.State.Released != "" {
		return false, fmt.Errorf("unverified object store %s", key)
	}
	if !dep.State.Ready || dep.State.ObservedGeneration != store.Generation {
		return false, nil
	}
	// ResolveInstance prefers a named key over the fallback. A retired
	// key in the parent summary must not override this verified binding.
	w.Status.ObjectStoreStatus = nil
	projectInstance(w, dep)
	return true, nil
}
