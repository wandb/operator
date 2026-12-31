package preflight

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestCertManagerControllerCheckTags(t *testing.T) {
	check := Checks[CertManagerControllerCheck]
	if check.Type != TypeCluster {
		t.Errorf("Type = %q, want %q", check.Type, TypeCluster)
	}
	if check.CRField != "spec.networking" {
		t.Errorf("CRField = %q, want spec.networking", check.CRField)
	}
	if !reflect.DeepEqual(check.ResourceReqs, []ResourceReq{ReqReadOnly}) {
		t.Errorf("ResourceReqs = %v, want [%s]", check.ResourceReqs, ReqReadOnly)
	}
	if len(check.DependsOn) != 0 {
		t.Errorf("DependsOn = %v, want no dependencies", check.DependsOn)
	}
}

func TestRunCertManagerControllerCheckPassesAvailableDeployment(t *testing.T) {
	controller := certManagerControllerDeployment(true)
	reader := newNetworkingReadinessReader(t, controller)
	for _, spec := range []*apiv2.NetworkingSpec{
		certManagerControllerSpec("production", ""),
		certManagerControllerSpec("", "production"),
	} {
		result := RunCertManagerControllerCheck(context.Background(), spec, Env{Reader: reader})
		if result.Outcome != OutcomePass || !strings.Contains(result.Message, "Deployment cert-manager/cert-manager") {
			t.Fatalf("result = %+v, want available controller Deployment pass", result)
		}
	}
}

func TestRunCertManagerControllerCheckUsesReadyPod(t *testing.T) {
	controller := certManagerControllerDeployment(false)
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "cert-manager-abc", Namespace: "cert-manager"},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{
			Name: "cert-manager-controller", Image: "quay.io/jetstack/cert-manager-controller:v1.19.0",
		}}},
		Status: corev1.PodStatus{
			Phase:      corev1.PodRunning,
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
		},
	}
	reader := newNetworkingReadinessReader(t, controller, pod)
	result := RunCertManagerControllerCheck(context.Background(),
		certManagerControllerSpec("production", ""), Env{Reader: reader})
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "Pod cert-manager/cert-manager-abc") {
		t.Fatalf("result = %+v, want ready controller Pod pass", result)
	}
}

func TestRunCertManagerControllerCheckRejectsMissingOrUnreadyController(t *testing.T) {
	webhook := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "cert-manager-webhook", Namespace: "cert-manager"},
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "cert-manager-webhook", Image: "quay.io/jetstack/cert-manager-webhook:v1.19.0"}},
		}}},
		Status: appsv1.DeploymentStatus{AvailableReplicas: 1},
	}
	cainjector := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "cert-manager-cainjector", Namespace: "cert-manager"},
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "cert-manager-cainjector", Image: "quay.io/jetstack/cert-manager-cainjector:v1.19.0"}},
		}}},
		Status: appsv1.DeploymentStatus{AvailableReplicas: 1},
	}
	tests := []struct {
		name        string
		objects     []client.Object
		wantMessage string
	}{
		{name: "not installed", wantMessage: "controller was not found"},
		{name: "only webhook and CA injector", objects: []client.Object{webhook, cainjector},
			wantMessage: "controller was not found"},
		{name: "controller unavailable", objects: []client.Object{certManagerControllerDeployment(false)},
			wantMessage: "no ready workload"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := newNetworkingReadinessReader(t, tt.objects...)
			result := RunCertManagerControllerCheck(context.Background(),
				certManagerControllerSpec("production", ""), Env{Reader: reader})
			if result.Outcome != OutcomeFail || !strings.Contains(result.Message, tt.wantMessage) {
				t.Fatalf("result = %+v, want failure containing %q", result, tt.wantMessage)
			}
		})
	}
}

func TestRunCertManagerControllerCheckSkipsWhenNotApplicable(t *testing.T) {
	tests := []struct {
		name string
		spec *apiv2.NetworkingSpec
	}{
		{name: "networking missing"},
		{name: "TLS disabled", spec: &apiv2.NetworkingSpec{}},
		{name: "existing Secret", spec: &apiv2.NetworkingSpec{TLS: &apiv2.TLSConfig{SecretName: "wandb-tls"}}},
		{name: "cert-manager reference missing", spec: certManagerControllerSpec("", "")},
		{name: "ambiguous references", spec: certManagerControllerSpec("issuer", "cluster-issuer")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := RunCertManagerControllerCheck(context.Background(), tt.spec,
				Env{Reader: newNetworkingReadinessReader(t)})
			if result.Outcome != OutcomeSkipped {
				t.Fatalf("result = %+v, want skipped", result)
			}
		})
	}
}

func TestRunCertManagerControllerCheckWithoutReaderSkips(t *testing.T) {
	result := RunCertManagerControllerCheck(context.Background(),
		certManagerControllerSpec("production", ""), Env{})
	if result.Outcome != OutcomeSkipped || !strings.Contains(result.Message, "cluster reads") {
		t.Fatalf("result = %+v, want skipped without cluster reader", result)
	}
}

func TestRunCertManagerControllerCheckReportsListError(t *testing.T) {
	reader := certManagerControllerErrorReader{
		Reader: newNetworkingReadinessReader(t), err: errors.New("forbidden"),
	}
	result := RunCertManagerControllerCheck(context.Background(),
		certManagerControllerSpec("production", ""), Env{Reader: reader})
	if result.Outcome != OutcomeUnknown || !strings.Contains(result.Message, "forbidden") {
		t.Fatalf("result = %+v, want unknown list failure", result)
	}
}

func certManagerControllerSpec(issuer, clusterIssuer string) *apiv2.NetworkingSpec {
	return &apiv2.NetworkingSpec{TLS: &apiv2.TLSConfig{
		SecretName: "generated",
		CertManager: &apiv2.CertManagerConfig{
			Issuer: issuer, ClusterIssuer: clusterIssuer,
		},
	}}
}

func certManagerControllerDeployment(ready bool) *appsv1.Deployment {
	available := int32(0)
	if ready {
		available = 1
	}
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "cert-manager", Namespace: "cert-manager"},
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{
				Name: "cert-manager-controller", Image: "quay.io/jetstack/cert-manager-controller:v1.19.0",
			}},
		}}},
		Status: appsv1.DeploymentStatus{AvailableReplicas: available},
	}
}

type certManagerControllerErrorReader struct {
	client.Reader
	err error
}

func (reader certManagerControllerErrorReader) List(
	context.Context,
	client.ObjectList,
	...client.ListOption,
) error {
	return reader.err
}
