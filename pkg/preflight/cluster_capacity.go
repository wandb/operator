package preflight

import (
	"context"
	"fmt"
	"slices"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/pkg/wandb/manifest"
	"github.com/wandb/operator/pkg/wandb/sizing"
	corev1 "k8s.io/api/core/v1"
)

type capacityTotals struct {
	cpuMilli   int64
	memoryByte int64
	pods       int32
	misfits    []string
}

type clusterCapacitySnapshot struct {
	totalNodes       int
	readyNodes       []corev1.Node
	schedulableNodes []corev1.Node
	usableNodes      []corev1.Node
	readyCPU         int64
	readyMemory      int64
	usableCPU        int64
	usableMemory     int64
}

// RunClusterCapacityCheck compares the manifest's requests for spec.size against the allocatable of the nodes
// the CR can schedule on. It ignores pods already running, so a pass is necessary, not sufficient.
func RunClusterCapacityCheck(ctx context.Context, spec *apiv2.WeightsAndBiasesSpec, env Env) Result {
	if env.Reader == nil {
		return NewResult(ClusterCapacityCheck, OutcomeSkipped, "cluster reads are not available")
	}

	demand, err := loadV2CapacityDemand(ctx, spec, env)
	if err != nil {
		// serverManifestCheck reports why; this check just can't be evaluated.
		return NewResult(ClusterCapacityCheck, OutcomeSkipped,
			"server manifest not loaded; see serverManifestCheck")
	}

	snapshot, err := readClusterCapacitySnapshot(ctx, spec, env)
	if err != nil {
		// Namespace-scoped users get forbidden on Nodes: that's unverified, not missing capacity.
		return NewResult(ClusterCapacityCheck, OutcomeUnknown, fmt.Sprintf("list nodes: %v", err))
	}
	if len(snapshot.usableNodes) == 0 {
		return NewResult(ClusterCapacityCheck, OutcomeFail,
			fmt.Sprintf("none of %d nodes is ready, schedulable and tolerated by spec.tolerations",
				snapshot.totalNodes))
	}

	need := summarizeCapacityDemand(demand, snapshot.usableNodes)

	size := spec.Size
	if size == "" {
		size = "default"
	}
	summary := fmt.Sprintf("size %q needs %.1f CPU / %.1fGi across %d pods; %d nodes allocate %.1f CPU / %.1fGi",
		size, float64(need.cpuMilli)/1000, gib(need.memoryByte), need.pods, len(snapshot.usableNodes),
		float64(snapshot.usableCPU)/1000, gib(snapshot.usableMemory))
	switch {
	case len(need.misfits) > 0:
		return NewResult(ClusterCapacityCheck, OutcomeFail,
			summary+"; no single node fits: "+strings.Join(need.misfits, ", "))
	case need.cpuMilli > snapshot.usableCPU || need.memoryByte > snapshot.usableMemory:
		return NewResult(ClusterCapacityCheck, OutcomeFail,
			summary+"; add nodes or choose a smaller spec.size")
	default:
		return NewResult(ClusterCapacityCheck, OutcomePass, summary)
	}
}

func loadV2CapacityDemand(ctx context.Context, spec *apiv2.WeightsAndBiasesSpec, env Env) ([]sizing.PodDemand, error) {
	mctx, cancel := context.WithTimeout(ctx, serverManifestTimeout)
	defer cancel()
	mfst, err := manifest.GetServerManifest(mctx, effectiveManifestRepository(spec),
		strings.TrimSpace(spec.Wandb.Version), env.RegistryAuth)
	if err != nil {
		return nil, err
	}
	return sizing.EstimateDemand(&apiv2.WeightsAndBiases{Spec: *spec}, mfst), nil
}

func readClusterCapacitySnapshot(
	ctx context.Context,
	spec *apiv2.WeightsAndBiasesSpec,
	env Env,
) (clusterCapacitySnapshot, error) {
	nodes := &corev1.NodeList{}
	if err := env.Reader.List(ctx, nodes); err != nil {
		return clusterCapacitySnapshot{}, err
	}

	var tolerations []corev1.Toleration
	if spec.Tolerations != nil {
		tolerations = *spec.Tolerations
	}
	snapshot := clusterCapacitySnapshot{totalNodes: len(nodes.Items)}
	for _, node := range nodes.Items {
		if nodeReady(node) {
			snapshot.readyNodes = append(snapshot.readyNodes, node)
			snapshot.readyCPU += node.Status.Allocatable.Cpu().MilliValue()
			snapshot.readyMemory += node.Status.Allocatable.Memory().Value()
		}
		if readyAndSchedulable(node) {
			snapshot.schedulableNodes = append(snapshot.schedulableNodes, node)
		}
		if schedulableFor(node, tolerations) {
			snapshot.usableNodes = append(snapshot.usableNodes, node)
			snapshot.usableCPU += node.Status.Allocatable.Cpu().MilliValue()
			snapshot.usableMemory += node.Status.Allocatable.Memory().Value()
		}
	}
	return snapshot, nil
}

func summarizeCapacityDemand(demand []sizing.PodDemand, nodes []corev1.Node) capacityTotals {
	var total capacityTotals
	for _, item := range demand {
		total.cpuMilli += item.CPU.MilliValue() * int64(item.Replicas)
		total.memoryByte += item.Memory.Value() * int64(item.Replicas)
		total.pods += item.Replicas
		if item.Replicas > 0 && !fitsSomeNode(item, nodes) {
			total.misfits = append(total.misfits, fmt.Sprintf("%s (%s CPU, %s)",
				item.Component, item.CPU.String(), item.Memory.String()))
		}
	}
	return total
}

func fitsSomeNode(d sizing.PodDemand, nodes []corev1.Node) bool {
	return slices.ContainsFunc(nodes, func(n corev1.Node) bool {
		return d.CPU.MilliValue() <= n.Status.Allocatable.Cpu().MilliValue() &&
			d.Memory.Value() <= n.Status.Allocatable.Memory().Value()
	})
}

func schedulableFor(n corev1.Node, tolerations []corev1.Toleration) bool {
	if !readyAndSchedulable(n) {
		return false
	}
	for _, t := range n.Spec.Taints {
		if t.Effect == corev1.TaintEffectPreferNoSchedule {
			continue
		}
		if !slices.ContainsFunc(tolerations, func(tol corev1.Toleration) bool {
			return tolerates(tol, t)
		}) {
			return false
		}
	}
	return true
}

func readyAndSchedulable(n corev1.Node) bool {
	return !n.Spec.Unschedulable && nodeReady(n)
}

func nodeReady(n corev1.Node) bool {
	return slices.ContainsFunc(n.Status.Conditions, func(c corev1.NodeCondition) bool {
		return c.Type == corev1.NodeReady && c.Status == corev1.ConditionTrue
	})
}

func tolerates(tol corev1.Toleration, t corev1.Taint) bool {
	if tol.Effect != "" && tol.Effect != t.Effect {
		return false
	}
	if tol.Operator == corev1.TolerationOpExists {
		return tol.Key == "" || tol.Key == t.Key
	}
	return tol.Key == t.Key && tol.Value == t.Value
}
func gib(b int64) float64 { return float64(b) / (1 << 30) }
