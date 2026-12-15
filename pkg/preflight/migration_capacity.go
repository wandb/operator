package preflight

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/pkg/wandb/sizing"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var legacyV1CapacityDeploymentSuffixes = []string{
	"app-bc",
	"console-bc",
	"executor-bc",
	"parquet-bc",
	"weave-bc",
}

type legacyCapacityDemand struct {
	total   []sizing.PodDemand
	pending []sizing.PodDemand
	bound   map[string][]sizing.PodDemand
}

// RunMigrationCapacityCheck extends clusterCapacityCheck with the resources
// retained by v1 application Deployments while v2 workloads start alongside them.
func RunMigrationCapacityCheck(ctx context.Context, spec *apiv2.WeightsAndBiasesSpec, env Env) Result {
	if env.Reader == nil {
		return NewResult(MigrationCapacityCheck, OutcomeSkipped, "cluster reads are not available")
	}
	if env.CRName == "" || env.Namespace == "" {
		return NewResult(MigrationCapacityCheck, OutcomeSkipped,
			"CR name and namespace are unavailable; cannot identify legacy v1 workloads")
	}

	legacyDemand, deploymentCount, err := legacyV1CapacityDemand(ctx, env)
	if err != nil {
		return NewResult(MigrationCapacityCheck, OutcomeUnknown, err.Error())
	}
	if deploymentCount == 0 {
		return NewResult(MigrationCapacityCheck, OutcomeSkipped,
			"no legacy v1 application Deployments were found")
	}

	v2Demand, err := loadV2CapacityDemand(ctx, spec, env)
	if err != nil {
		return NewResult(MigrationCapacityCheck, OutcomeSkipped,
			"server manifest not loaded; see serverManifestCheck")
	}
	snapshot, err := readClusterCapacitySnapshot(ctx, spec, env)
	if err != nil {
		return NewResult(MigrationCapacityCheck, OutcomeUnknown, fmt.Sprintf("list nodes: %v", err))
	}
	if len(snapshot.usableNodes) == 0 {
		return NewResult(MigrationCapacityCheck, OutcomeFail,
			fmt.Sprintf("none of %d nodes is ready, schedulable and tolerated by spec.tolerations",
				snapshot.totalNodes))
	}

	remainingSchedulableNodes, unmatchedBoundDemand := subtractBoundLegacyDemand(
		snapshot.schedulableNodes, snapshot.readyNodes, legacyDemand.bound)
	remainingUsableNodes := filterCapacityNodes(remainingSchedulableNodes, spec)
	pendingLegacyDemand := append(append([]sizing.PodDemand{}, legacyDemand.pending...), unmatchedBoundDemand...)

	v2 := summarizeCapacityDemand(v2Demand, remainingUsableNodes)
	legacy := summarizeCapacityDemand(legacyDemand.total, snapshot.readyNodes)
	pendingLegacy := summarizeCapacityDemand(pendingLegacyDemand, remainingSchedulableNodes)
	remainingSchedulableCPU, remainingSchedulableMemory := nodeCapacityTotals(remainingSchedulableNodes)
	remainingUsableCPU, remainingUsableMemory := nodeCapacityTotals(remainingUsableNodes)
	totalCPU := v2.cpuMilli + legacy.cpuMilli
	totalMemory := v2.memoryByte + legacy.memoryByte
	totalPods := v2.pods + legacy.pods
	summary := fmt.Sprintf(
		"migration overlap needs %.1f CPU / %.1fGi across %d pods (v2: %.1f CPU / %.1fGi across %d; v1: %.1f CPU / %.1fGi across %d from %d Deployments); %d ready nodes allocate %.1f CPU / %.1fGi",
		float64(totalCPU)/1000, gib(totalMemory), totalPods,
		float64(v2.cpuMilli)/1000, gib(v2.memoryByte), v2.pods,
		float64(legacy.cpuMilli)/1000, gib(legacy.memoryByte), legacy.pods, deploymentCount,
		len(snapshot.readyNodes), float64(snapshot.readyCPU)/1000, gib(snapshot.readyMemory),
	)

	switch {
	case len(v2.misfits) > 0:
		return NewResult(MigrationCapacityCheck, OutcomeFail,
			summary+"; no single v2-eligible node has enough capacity after accounting for bound v1 pods: "+
				strings.Join(v2.misfits, ", "))
	case v2.cpuMilli > remainingUsableCPU || v2.memoryByte > remainingUsableMemory:
		return NewResult(MigrationCapacityCheck, OutcomeFail,
			summary+"; the v2 profile exceeds remaining capacity on nodes eligible under spec.tolerations")
	case len(pendingLegacy.misfits) > 0:
		return NewResult(MigrationCapacityCheck, OutcomeFail,
			summary+"; no single ready node fits unbound legacy workload demand after accounting for bound v1 pods: "+
				strings.Join(pendingLegacy.misfits, ", "))
	case v2.cpuMilli+pendingLegacy.cpuMilli > remainingSchedulableCPU ||
		v2.memoryByte+pendingLegacy.memoryByte > remainingSchedulableMemory:
		message := summary + "; current capacity cannot support the v1/v2 overlap; add nodes or raise the autoscaler maximum before installing v2"
		if maxNodes, found := clusterAutoscalerMaxNodes(ctx, env.Reader); found {
			if snapshot.totalNodes >= maxNodes {
				message += fmt.Sprintf("; Cluster Autoscaler is already at --max-nodes-total=%d", maxNodes)
			} else {
				message += fmt.Sprintf("; Cluster Autoscaler --max-nodes-total=%d permits at most %d additional nodes, so verify node-group maxima can cover the deficit",
					maxNodes, maxNodes-snapshot.totalNodes)
			}
		}
		return NewResult(MigrationCapacityCheck, OutcomeFail, message)
	default:
		return NewResult(MigrationCapacityCheck, OutcomePass, summary)
	}
}

func legacyV1CapacityDemand(ctx context.Context, env Env) (legacyCapacityDemand, int, error) {
	deployments := make([]appsv1.Deployment, 0, len(legacyV1CapacityDeploymentSuffixes))
	for _, suffix := range legacyV1CapacityDeploymentSuffixes {
		name := env.CRName + "-" + suffix
		deployment := &appsv1.Deployment{}
		if err := env.Reader.Get(ctx, types.NamespacedName{Namespace: env.Namespace, Name: name}, deployment); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return legacyCapacityDemand{}, 0,
				fmt.Errorf("read legacy v1 Deployment %s/%s: %w", env.Namespace, name, err)
		}
		deployments = append(deployments, *deployment)
	}
	if len(deployments) == 0 {
		return legacyCapacityDemand{}, 0, nil
	}
	sort.Slice(deployments, func(i, j int) bool { return deployments[i].Name < deployments[j].Name })

	pods := &corev1.PodList{}
	if err := env.Reader.List(ctx, pods, client.InNamespace(env.Namespace)); err != nil {
		return legacyCapacityDemand{}, 0,
			fmt.Errorf("list Pods for legacy v1 Deployments in namespace %s: %w", env.Namespace, err)
	}

	countedPods := map[types.UID]bool{}
	countedPodNames := map[string]bool{}
	demand := legacyCapacityDemand{bound: map[string][]sizing.PodDemand{}}
	for i := range deployments {
		deployment := &deployments[i]
		if deployment.Spec.Selector == nil {
			return legacyCapacityDemand{}, 0,
				fmt.Errorf("legacy v1 Deployment %s/%s has no selector", deployment.Namespace, deployment.Name)
		}
		selector, err := metav1.LabelSelectorAsSelector(deployment.Spec.Selector)
		if err != nil {
			return legacyCapacityDemand{}, 0, fmt.Errorf("read selector for legacy v1 Deployment %s/%s: %w",
				deployment.Namespace, deployment.Name, err)
		}
		if selector.Empty() {
			return legacyCapacityDemand{}, 0, fmt.Errorf("legacy v1 Deployment %s/%s has an empty selector",
				deployment.Namespace, deployment.Name)
		}

		var active int32
		for podIndex := range pods.Items {
			pod := &pods.Items[podIndex]
			if pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed ||
				!selector.Matches(labels.Set(pod.Labels)) || podAlreadyCounted(pod, countedPods, countedPodNames) {
				continue
			}
			markPodCounted(pod, countedPods, countedPodNames)
			active++
			podDemand := podSpecCapacityDemand("v1/"+deployment.Name+"/"+pod.Name, pod.Spec, 1)
			demand.total = append(demand.total, podDemand)
			if pod.Spec.NodeName == "" {
				demand.pending = append(demand.pending, podDemand)
			} else {
				demand.bound[pod.Spec.NodeName] = append(demand.bound[pod.Spec.NodeName], podDemand)
			}
		}

		targetReplicas := int32(1)
		if deployment.Spec.Replicas != nil {
			targetReplicas = *deployment.Spec.Replicas
		}
		targetReplicas = max(targetReplicas, deployment.Status.Replicas)
		if missing := targetReplicas - active; missing > 0 {
			missingDemand := podSpecCapacityDemand(
				"v1/"+deployment.Name+"/desired", deployment.Spec.Template.Spec, missing)
			demand.total = append(demand.total, missingDemand)
			demand.pending = append(demand.pending, missingDemand)
		}
	}
	sort.Slice(demand.total, func(i, j int) bool { return demand.total[i].Component < demand.total[j].Component })
	sort.Slice(demand.pending, func(i, j int) bool { return demand.pending[i].Component < demand.pending[j].Component })
	return demand, len(deployments), nil
}

func subtractBoundLegacyDemand(
	schedulableNodes []corev1.Node,
	readyNodes []corev1.Node,
	bound map[string][]sizing.PodDemand,
) ([]corev1.Node, []sizing.PodDemand) {
	remaining := make([]corev1.Node, 0, len(schedulableNodes))
	matchedSchedulableNodes := make(map[string]bool, len(schedulableNodes))
	for index := range schedulableNodes {
		node := schedulableNodes[index].DeepCopy()
		matchedSchedulableNodes[node.Name] = true
		cpuMilli := node.Status.Allocatable.Cpu().MilliValue()
		memoryByte := node.Status.Allocatable.Memory().Value()
		for _, demand := range bound[node.Name] {
			cpuMilli -= demand.CPU.MilliValue() * int64(demand.Replicas)
			memoryByte -= demand.Memory.Value() * int64(demand.Replicas)
		}
		node.Status.Allocatable[corev1.ResourceCPU] = *resource.NewMilliQuantity(max(cpuMilli, 0), resource.DecimalSI)
		node.Status.Allocatable[corev1.ResourceMemory] = *resource.NewQuantity(max(memoryByte, 0), resource.BinarySI)
		remaining = append(remaining, *node)
	}

	readyNodeNames := make(map[string]bool, len(readyNodes))
	for index := range readyNodes {
		readyNodeNames[readyNodes[index].Name] = true
	}

	var unmatched []sizing.PodDemand
	for nodeName, demand := range bound {
		if !matchedSchedulableNodes[nodeName] && !readyNodeNames[nodeName] {
			unmatched = append(unmatched, demand...)
		}
	}
	sort.Slice(unmatched, func(i, j int) bool { return unmatched[i].Component < unmatched[j].Component })
	return remaining, unmatched
}

func filterCapacityNodes(nodes []corev1.Node, spec *apiv2.WeightsAndBiasesSpec) []corev1.Node {
	var tolerations []corev1.Toleration
	if spec.Tolerations != nil {
		tolerations = *spec.Tolerations
	}
	filtered := make([]corev1.Node, 0, len(nodes))
	for _, node := range nodes {
		if schedulableFor(node, tolerations) {
			filtered = append(filtered, node)
		}
	}
	return filtered
}

func nodeCapacityTotals(nodes []corev1.Node) (int64, int64) {
	var cpuMilli, memoryByte int64
	for _, node := range nodes {
		cpuMilli += node.Status.Allocatable.Cpu().MilliValue()
		memoryByte += node.Status.Allocatable.Memory().Value()
	}
	return cpuMilli, memoryByte
}

func podAlreadyCounted(pod *corev1.Pod, uids map[types.UID]bool, names map[string]bool) bool {
	if pod.UID != "" {
		return uids[pod.UID]
	}
	return names[pod.Namespace+"/"+pod.Name]
}

func markPodCounted(pod *corev1.Pod, uids map[types.UID]bool, names map[string]bool) {
	if pod.UID != "" {
		uids[pod.UID] = true
		return
	}
	names[pod.Namespace+"/"+pod.Name] = true
}

func podSpecCapacityDemand(component string, spec corev1.PodSpec, replicas int32) sizing.PodDemand {
	regularCPU, regularMemory := int64(0), int64(0)
	for _, container := range spec.Containers {
		cpu := requestedResource(container.Resources, corev1.ResourceCPU)
		memory := requestedResource(container.Resources, corev1.ResourceMemory)
		regularCPU += cpu.MilliValue()
		regularMemory += memory.Value()
	}
	initCPU, initMemory := int64(0), int64(0)
	for _, container := range spec.InitContainers {
		cpu := requestedResource(container.Resources, corev1.ResourceCPU)
		memory := requestedResource(container.Resources, corev1.ResourceMemory)
		initCPU = max(initCPU, cpu.MilliValue())
		initMemory = max(initMemory, memory.Value())
	}
	cpuMilli := max(regularCPU, initCPU)
	memoryByte := max(regularMemory, initMemory)
	if spec.Overhead != nil {
		cpuMilli += spec.Overhead.Cpu().MilliValue()
		memoryByte += spec.Overhead.Memory().Value()
	}
	return sizing.PodDemand{
		Component: component,
		CPU:       *resource.NewMilliQuantity(cpuMilli, resource.DecimalSI),
		Memory:    *resource.NewQuantity(memoryByte, resource.BinarySI),
		Replicas:  replicas,
	}
}

func requestedResource(resources corev1.ResourceRequirements, name corev1.ResourceName) resource.Quantity {
	if quantity, ok := resources.Requests[name]; ok {
		return quantity
	}
	return resources.Limits[name]
}

func clusterAutoscalerMaxNodes(ctx context.Context, reader client.Reader) (int, bool) {
	deployments := &appsv1.DeploymentList{}
	if err := reader.List(ctx, deployments, client.InNamespace("kube-system")); err != nil {
		return 0, false
	}
	for _, deployment := range deployments.Items {
		for _, container := range deployment.Spec.Template.Spec.Containers {
			if !strings.Contains(container.Name, "cluster-autoscaler") &&
				!strings.Contains(container.Image, "cluster-autoscaler") {
				continue
			}
			arguments := append(append([]string{}, container.Command...), container.Args...)
			for index, argument := range arguments {
				value := ""
				switch {
				case strings.HasPrefix(argument, "--max-nodes-total="):
					value = strings.TrimPrefix(argument, "--max-nodes-total=")
				case argument == "--max-nodes-total" && index+1 < len(arguments):
					value = arguments[index+1]
				}
				if parsed, err := strconv.Atoi(value); err == nil && parsed > 0 {
					return parsed, true
				}
			}
		}
	}
	return 0, false
}
