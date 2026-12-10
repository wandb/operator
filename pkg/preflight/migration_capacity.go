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

	v2 := summarizeCapacityDemand(v2Demand, snapshot.usableNodes)
	legacy := summarizeCapacityDemand(legacyDemand, snapshot.readyNodes)
	totalCPU := v2.cpuMilli + legacy.cpuMilli
	totalMemory := v2.memoryByte + legacy.memoryByte
	totalPods := v2.pods + legacy.pods
	summary := fmt.Sprintf(
		"migration overlap needs %.1f CPU / %.1fGi across %d pods (v2: %.1f CPU / %.1fGi across %d; v1: %.1f CPU / %.1fGi across %d from %d Deployments); %d ready schedulable nodes allocate %.1f CPU / %.1fGi",
		float64(totalCPU)/1000, gib(totalMemory), totalPods,
		float64(v2.cpuMilli)/1000, gib(v2.memoryByte), v2.pods,
		float64(legacy.cpuMilli)/1000, gib(legacy.memoryByte), legacy.pods, deploymentCount,
		len(snapshot.readyNodes), float64(snapshot.readyCPU)/1000, gib(snapshot.readyMemory),
	)

	switch {
	case len(v2.misfits) > 0:
		return NewResult(MigrationCapacityCheck, OutcomeFail,
			summary+"; no single v2-eligible node fits: "+strings.Join(v2.misfits, ", "))
	case v2.cpuMilli > snapshot.usableCPU || v2.memoryByte > snapshot.usableMemory:
		return NewResult(MigrationCapacityCheck, OutcomeFail,
			summary+"; the v2 profile alone exceeds capacity on nodes eligible under spec.tolerations")
	case len(legacy.misfits) > 0:
		return NewResult(MigrationCapacityCheck, OutcomeFail,
			summary+"; no single ready node fits legacy workload demand: "+strings.Join(legacy.misfits, ", "))
	case totalCPU > snapshot.readyCPU || totalMemory > snapshot.readyMemory:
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

func legacyV1CapacityDemand(ctx context.Context, env Env) ([]sizing.PodDemand, int, error) {
	deployments := make([]appsv1.Deployment, 0, len(legacyV1CapacityDeploymentSuffixes))
	for _, suffix := range legacyV1CapacityDeploymentSuffixes {
		name := env.CRName + "-" + suffix
		deployment := &appsv1.Deployment{}
		if err := env.Reader.Get(ctx, types.NamespacedName{Namespace: env.Namespace, Name: name}, deployment); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return nil, 0, fmt.Errorf("read legacy v1 Deployment %s/%s: %w", env.Namespace, name, err)
		}
		deployments = append(deployments, *deployment)
	}
	if len(deployments) == 0 {
		return nil, 0, nil
	}
	sort.Slice(deployments, func(i, j int) bool { return deployments[i].Name < deployments[j].Name })

	pods := &corev1.PodList{}
	if err := env.Reader.List(ctx, pods, client.InNamespace(env.Namespace)); err != nil {
		return nil, 0, fmt.Errorf("list Pods for legacy v1 Deployments in namespace %s: %w", env.Namespace, err)
	}

	countedPods := map[types.UID]bool{}
	countedPodNames := map[string]bool{}
	var demand []sizing.PodDemand
	for i := range deployments {
		deployment := &deployments[i]
		if deployment.Spec.Selector == nil {
			return nil, 0, fmt.Errorf("legacy v1 Deployment %s/%s has no selector", deployment.Namespace, deployment.Name)
		}
		selector, err := metav1.LabelSelectorAsSelector(deployment.Spec.Selector)
		if err != nil {
			return nil, 0, fmt.Errorf("read selector for legacy v1 Deployment %s/%s: %w",
				deployment.Namespace, deployment.Name, err)
		}
		if selector.Empty() {
			return nil, 0, fmt.Errorf("legacy v1 Deployment %s/%s has an empty selector",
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
			demand = append(demand, podSpecCapacityDemand("v1/"+deployment.Name+"/"+pod.Name, pod.Spec, 1))
		}

		targetReplicas := int32(1)
		if deployment.Spec.Replicas != nil {
			targetReplicas = *deployment.Spec.Replicas
		}
		targetReplicas = max(targetReplicas, deployment.Status.Replicas)
		if missing := targetReplicas - active; missing > 0 {
			demand = append(demand, podSpecCapacityDemand(
				"v1/"+deployment.Name+"/desired", deployment.Spec.Template.Spec, missing))
		}
	}
	sort.Slice(demand, func(i, j int) bool { return demand[i].Component < demand[j].Component })
	return demand, len(deployments), nil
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
