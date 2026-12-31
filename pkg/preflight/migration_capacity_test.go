package preflight

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestMigrationCapacityCheckTags(t *testing.T) {
	check := Checks[MigrationCapacityCheck]
	if check.Type != TypeCluster {
		t.Errorf("Type = %q, want %q", check.Type, TypeCluster)
	}
	if check.CRField != "spec" {
		t.Errorf("CRField = %q, want spec", check.CRField)
	}
	if !reflect.DeepEqual(check.ResourceReqs, []ResourceReq{ReqReadOnly}) {
		t.Errorf("ResourceReqs = %v, want [%s]", check.ResourceReqs, ReqReadOnly)
	}
	if len(check.DependsOn) != 0 {
		t.Errorf("DependsOn = %v, want no dependencies", check.DependsOn)
	}
}

func TestRunMigrationCapacityCheckSkipsFreshInstall(t *testing.T) {
	result := RunMigrationCapacityCheck(context.Background(), &apiv2.WeightsAndBiasesSpec{}, Env{
		Reader:    migrationCapacityReader(t),
		CRName:    "wandb",
		Namespace: "wandb",
	})
	if result.Outcome != OutcomeSkipped || !strings.Contains(result.Message, "no legacy v1") {
		t.Fatalf("result = %+v, want fresh-install skip", result)
	}
}

func TestRunMigrationCapacityCheckPassesWhenOverlapFits(t *testing.T) {
	spec := migrationCapacitySpec(t)
	reader := migrationCapacityReader(t,
		migrationCapacityNode("node-1", "4", "4Gi"),
		legacyCapacityDeployment("wandb-app-bc", "wandb", 1, "1", "1Gi"),
	)
	result := RunMigrationCapacityCheck(context.Background(), spec, Env{
		Reader: reader, CRName: "wandb", Namespace: "wandb",
	})
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "v2: 2.0 CPU / 2.0Gi") ||
		!strings.Contains(result.Message, "v1: 1.0 CPU / 1.0Gi") {
		t.Fatalf("result = %+v, want passing combined capacity", result)
	}
}

func TestRunMigrationCapacityCheckAddsLegacyFootprint(t *testing.T) {
	spec := migrationCapacitySpec(t)
	reader := migrationCapacityReader(t,
		migrationCapacityNode("node-1", "4", "4Gi"),
		legacyCapacityDeployment("wandb-app-bc", "wandb", 1, "3", "3Gi"),
	)
	env := Env{Reader: reader, CRName: "wandb", Namespace: "wandb"}

	base := RunClusterCapacityCheck(context.Background(), spec, env)
	if base.Outcome != OutcomePass {
		t.Fatalf("clusterCapacityCheck = %+v, want v2-only pass", base)
	}
	migration := RunMigrationCapacityCheck(context.Background(), spec, env)
	if migration.Outcome != OutcomeFail || !strings.Contains(migration.Message, "v1: 3.0 CPU / 3.0Gi") ||
		!strings.Contains(migration.Message, "cannot support the v1/v2 overlap") {
		t.Fatalf("migrationCapacityCheck = %+v, want overlap failure", migration)
	}
}

func TestRunMigrationCapacityCheckUsesActivePodResourcesAndDesiredGap(t *testing.T) {
	spec := migrationCapacitySpec(t)
	deployment := legacyCapacityDeployment("wandb-app-bc", "wandb", 2, "1", "1Gi")
	deployment.Status.Replicas = 2
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "legacy-app-1", Namespace: "wandb", Labels: map[string]string{"app": "wandb-app-bc"}},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{
			Name: "legacy", Resources: capacityResources("1500m", "1536Mi"),
		}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	reader := migrationCapacityReader(t,
		migrationCapacityNode("node-1", "5", "5Gi"), deployment, pod,
	)
	result := RunMigrationCapacityCheck(context.Background(), spec, Env{
		Reader: reader, CRName: "wandb", Namespace: "wandb",
	})
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "v1: 2.5 CPU / 2.5Gi across 2") {
		t.Fatalf("result = %+v, want live pod plus one desired template replica", result)
	}
}

func TestRunMigrationCapacityCheckRejectsFragmentedCapacityAroundBoundLegacyPods(t *testing.T) {
	spec := migrationCapacitySpec(t)
	deployment := legacyCapacityDeployment("wandb-app-bc", "wandb", 2, "3", "1Gi")
	deployment.Status.Replicas = 2
	podOne := legacyCapacityPod("legacy-app-1", "wandb-app-bc", "node-1", "3", "1Gi")
	podTwo := legacyCapacityPod("legacy-app-2", "wandb-app-bc", "node-2", "3", "1Gi")
	reader := migrationCapacityReader(t,
		migrationCapacityNode("node-1", "4", "4Gi"),
		migrationCapacityNode("node-2", "4", "4Gi"),
		deployment,
		podOne,
		podTwo,
	)

	result := RunMigrationCapacityCheck(context.Background(), spec, Env{
		Reader: reader, CRName: "wandb", Namespace: "wandb",
	})
	if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "after accounting for bound v1 pods") {
		t.Fatalf("result = %+v, want per-node remaining-capacity failure", result)
	}
}

func TestRunMigrationCapacityCheckRejectsSharedEligiblePoolShortfall(t *testing.T) {
	spec := migrationCapacitySpec(t)
	deployment := legacyCapacityDeployment("wandb-app-bc", "wandb", 2, "2", "1Gi")
	deployment.Status.Replicas = 2
	bound := legacyCapacityPod("legacy-app-bound", "wandb-app-bc", "node-general", "2", "1Gi")
	pending := legacyCapacityPod("legacy-app-pending", "wandb-app-bc", "", "2", "1Gi")
	pending.Status.Phase = corev1.PodPending
	dedicated := migrationCapacityNode("node-dedicated", "4", "4Gi")
	dedicated.Spec.Taints = []corev1.Taint{{
		Key: "dedicated", Value: "true", Effect: corev1.TaintEffectNoSchedule,
	}}
	reader := migrationCapacityReader(t,
		migrationCapacityNode("node-general", "4", "4Gi"),
		dedicated,
		deployment,
		bound,
		pending,
	)

	result := RunMigrationCapacityCheck(context.Background(), spec, Env{
		Reader: reader, CRName: "wandb", Namespace: "wandb",
	})
	if result.Outcome != OutcomeFail ||
		!strings.Contains(result.Message, "sharing the same eligible nodes") {
		t.Fatalf("result = %+v, want shared eligible-node capacity failure", result)
	}
}

func TestRunMigrationCapacityCheckReturnsUnknownForPartiallyOverlappingPools(t *testing.T) {
	spec := migrationCapacitySpec(t)
	deployment := legacyCapacityDeployment("wandb-app-bc", "wandb", 1, "2", "1Gi")
	deployment.Status.Replicas = 1
	pending := legacyCapacityPod("legacy-app-pending", "wandb-app-bc", "", "2", "1Gi")
	pending.Status.Phase = corev1.PodPending
	pending.Spec.Tolerations = []corev1.Toleration{{
		Key: "dedicated", Operator: corev1.TolerationOpEqual, Value: "true", Effect: corev1.TaintEffectNoSchedule,
	}}
	dedicated := migrationCapacityNode("node-dedicated", "2", "2Gi")
	dedicated.Spec.Taints = []corev1.Taint{{
		Key: "dedicated", Value: "true", Effect: corev1.TaintEffectNoSchedule,
	}}
	reader := migrationCapacityReader(t,
		migrationCapacityNode("node-general", "2", "2Gi"),
		dedicated,
		deployment,
		pending,
	)

	result := RunMigrationCapacityCheck(context.Background(), spec, Env{
		Reader: reader, CRName: "wandb", Namespace: "wandb",
	})
	if result.Outcome != OutcomeUnknown || !strings.Contains(result.Message, "partially overlapping") {
		t.Fatalf("result = %+v, want partially overlapping pools to be unknown", result)
	}
}

func TestRunMigrationCapacityCheckEvaluatesDisjointPoolsIndependently(t *testing.T) {
	spec := migrationCapacitySpec(t)
	spec.Tolerations = &[]corev1.Toleration{{
		Key: "pool", Operator: corev1.TolerationOpEqual, Value: "v2", Effect: corev1.TaintEffectNoSchedule,
	}}
	deployment := legacyCapacityDeployment("wandb-app-bc", "wandb", 1, "2", "1Gi")
	deployment.Spec.Template.Spec.Tolerations = []corev1.Toleration{{
		Key: "pool", Operator: corev1.TolerationOpEqual, Value: "v1", Effect: corev1.TaintEffectNoSchedule,
	}}
	v1Node := migrationCapacityNode("node-v1", "2", "2Gi")
	v1Node.Spec.Taints = []corev1.Taint{{Key: "pool", Value: "v1", Effect: corev1.TaintEffectNoSchedule}}
	v2Node := migrationCapacityNode("node-v2", "2", "2Gi")
	v2Node.Spec.Taints = []corev1.Taint{{Key: "pool", Value: "v2", Effect: corev1.TaintEffectNoSchedule}}
	reader := migrationCapacityReader(t, v1Node, v2Node, deployment)

	result := RunMigrationCapacityCheck(context.Background(), spec, Env{
		Reader: reader, CRName: "wandb", Namespace: "wandb",
	})
	if result.Outcome != OutcomePass {
		t.Fatalf("result = %+v, want disjoint eligible node pools to pass independently", result)
	}
}

func TestRunMigrationCapacityCheckDoesNotDoubleCountBoundLegacyPods(t *testing.T) {
	spec := migrationCapacitySpec(t)
	deployment := legacyCapacityDeployment("wandb-app-bc", "wandb", 1, "1", "1Gi")
	deployment.Status.Replicas = 1
	pod := legacyCapacityPod("legacy-app-1", "wandb-app-bc", "node-1", "1", "1Gi")
	reader := migrationCapacityReader(t,
		migrationCapacityNode("node-1", "3", "3Gi"),
		deployment,
		pod,
	)

	result := RunMigrationCapacityCheck(context.Background(), spec, Env{
		Reader: reader, CRName: "wandb", Namespace: "wandb",
	})
	if result.Outcome != OutcomePass {
		t.Fatalf("result = %+v, want bound legacy demand subtracted once", result)
	}
}

func TestRunMigrationCapacityCheckKeepsBoundLegacyPodsOnCordonedNodes(t *testing.T) {
	spec := migrationCapacitySpec(t)
	deployment := legacyCapacityDeployment("wandb-app-bc", "wandb", 1, "3", "1Gi")
	deployment.Status.Replicas = 1
	pod := legacyCapacityPod("legacy-app-1", "wandb-app-bc", "node-cordoned", "3", "1Gi")
	cordoned := migrationCapacityNode("node-cordoned", "4", "4Gi")
	cordoned.Spec.Unschedulable = true
	reader := migrationCapacityReader(t,
		cordoned,
		migrationCapacityNode("node-schedulable", "2", "2Gi"),
		deployment,
		pod,
	)

	result := RunMigrationCapacityCheck(context.Background(), spec, Env{
		Reader: reader, CRName: "wandb", Namespace: "wandb",
	})
	if result.Outcome != OutcomePass {
		t.Fatalf("result = %+v, want bound legacy pod to remain on the ready cordoned node", result)
	}
}

func TestRunMigrationCapacityCheckReportsClusterAutoscalerLimit(t *testing.T) {
	spec := migrationCapacitySpec(t)
	reader := migrationCapacityReader(t,
		migrationCapacityNode("node-1", "4", "4Gi"),
		legacyCapacityDeployment("wandb-app-bc", "wandb", 1, "3", "3Gi"),
		&appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: "cluster-autoscaler", Namespace: "kube-system"},
			Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				Containers: []corev1.Container{{Name: "cluster-autoscaler", Image: "registry.k8s.io/autoscaling/cluster-autoscaler:v1.30.0", Args: []string{"--max-nodes-total=1"}}},
			}}},
		},
	)
	result := RunMigrationCapacityCheck(context.Background(), spec, Env{
		Reader: reader, CRName: "wandb", Namespace: "wandb",
	})
	if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "already at --max-nodes-total=1") {
		t.Fatalf("result = %+v, want autoscaler maximum failure detail", result)
	}
}

func TestPodSpecCapacityDemandUsesSchedulerRequestRules(t *testing.T) {
	spec := corev1.PodSpec{
		Containers: []corev1.Container{
			{Name: "one", Resources: capacityResources("500m", "512Mi")},
			{Name: "two", Resources: capacityResources("500m", "512Mi")},
		},
		InitContainers: []corev1.Container{{Name: "init", Resources: capacityResources("2", "512Mi")}},
		Overhead: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("250m"),
			corev1.ResourceMemory: resource.MustParse("256Mi"),
		},
	}
	demand := podSpecCapacityDemand("test", spec, 1)
	if got, want := demand.CPU.MilliValue(), int64(2250); got != want {
		t.Errorf("CPU = %dm, want %dm", got, want)
	}
	wantMemory := resource.MustParse("1280Mi")
	if got, want := demand.Memory.Value(), wantMemory.Value(); got != want {
		t.Errorf("memory = %d, want %d", got, want)
	}
}

func migrationCapacitySpec(t *testing.T) *apiv2.WeightsAndBiasesSpec {
	t.Helper()
	directory := t.TempDir()
	manifest := `requiredOperatorVersion: ^2.0.0
applications:
  api:
    name: api
    sizing:
      default:
        resources:
          requests:
            cpu: "2"
            memory: 2Gi
`
	if err := os.WriteFile(filepath.Join(directory, "test.yaml"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	return &apiv2.WeightsAndBiasesSpec{
		Wandb: apiv2.WandbAppSpec{Version: "test", ManifestRepository: "file://" + filepath.ToSlash(directory)},
	}
}

func migrationCapacityNode(name, cpu, memory string) *corev1.Node {
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Status: corev1.NodeStatus{
			Allocatable: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse(cpu),
				corev1.ResourceMemory: resource.MustParse(memory),
			},
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
		},
	}
}

func legacyCapacityDeployment(name, namespace string, replicas int32, cpu, memory string) *appsv1.Deployment {
	labels := map[string]string{"app": name}
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Spec: appsv1.DeploymentSpec{
			Replicas: ptr.To(replicas),
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{Containers: []corev1.Container{{
					Name: "legacy", Resources: capacityResources(cpu, memory),
				}}},
			},
		},
	}
}

func legacyCapacityPod(name, deployment, nodeName, cpu, memory string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: "wandb", Labels: map[string]string{"app": deployment},
		},
		Spec: corev1.PodSpec{
			NodeName: nodeName,
			Containers: []corev1.Container{{
				Name: "legacy", Resources: capacityResources(cpu, memory),
			}},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
}

func capacityResources(cpu, memory string) corev1.ResourceRequirements {
	return corev1.ResourceRequirements{Requests: corev1.ResourceList{
		corev1.ResourceCPU:    resource.MustParse(cpu),
		corev1.ResourceMemory: resource.MustParse(memory),
	}}
}

func migrationCapacityReader(t *testing.T, objects ...client.Object) client.Reader {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := appsv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
}
