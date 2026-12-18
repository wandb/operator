package preflight

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestHostnameAndReapplySafetyCheckTags(t *testing.T) {
	check := Checks[HostnameAndReapplySafetyCheck]
	if check.Type != TypeCluster {
		t.Errorf("Type = %q, want %q", check.Type, TypeCluster)
	}
	if check.CRField != "spec" {
		t.Errorf("CRField = %q, want spec", check.CRField)
	}
	if !reflect.DeepEqual(check.ResourceReqs, []ResourceReq{ReqReadOnly}) {
		t.Errorf("ResourceReqs = %v, want [%s]", check.ResourceReqs, ReqReadOnly)
	}
	if check.Variant != nil || len(check.Covers) != 0 ||
		!reflect.DeepEqual(check.DependsOn, []string{NamespaceValidationCheck, CRNameValidationCheck}) {
		t.Errorf("unexpected relationships: variant=%#v covers=%v dependsOn=%v", check.Variant, check.Covers, check.DependsOn)
	}
}

func TestRunHostnameAndReapplySafetyCheckValidatesCandidate(t *testing.T) {
	tests := []struct {
		name     string
		spec     *apiv2.WeightsAndBiasesSpec
		want     Outcome
		contains string
	}{
		{name: "missing spec", want: OutcomeFail, contains: "spec is required"},
		{
			name: "unknown networking mode",
			spec: hostnameSafetySpecWithNetworking(apiv2.NetworkingSpec{Mode: "load-balancer"}),
			want: OutcomeFail, contains: "must be none, ingress, or gateway",
		},
		{
			name: "ingress requires configuration",
			spec: hostnameSafetySpecWithNetworking(apiv2.NetworkingSpec{Mode: apiv2.NetworkingModeIngress}),
			want: OutcomeFail, contains: "ingress is required",
		},
		{
			name: "gateway requires configuration",
			spec: hostnameSafetySpecWithNetworking(apiv2.NetworkingSpec{Mode: apiv2.NetworkingModeGatewayAPI}),
			want: OutcomeFail, contains: "gatewayAPI is required",
		},
		{name: "valid candidate without reader", spec: hostnameSafetySpec("https://wandb.example.com"), want: OutcomeSkipped, contains: "cluster reads"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := RunHostnameAndReapplySafetyCheck(context.Background(), tt.spec, hostnameSafetyEnv(nil))
			if result.Outcome != tt.want || !strings.Contains(result.Message, tt.contains) {
				t.Fatalf("result = %s %q, want %s containing %q", result.Outcome, result.Message, tt.want, tt.contains)
			}
		})
	}
}

func TestRunHostnameAndReapplySafetyCheckAllowsLocalhostOnFreshInstall(t *testing.T) {
	result := RunHostnameAndReapplySafetyCheck(
		context.Background(),
		hostnameSafetySpec("http://localhost:8080"),
		hostnameSafetyEnv(hostnameSafetyReader(t, nil)),
	)
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "no live CR exists") {
		t.Fatalf("result = %s %q, want fresh-install pass for hostname policy opt-out", result.Outcome, result.Message)
	}
}

func TestRunHostnameAndReapplySafetyCheckComparesLiveCR(t *testing.T) {
	valid := hostnameSafetySpec("https://wandb.example.com")
	liveGateway := hostnameSafetySpecWithNetworking(hostnameSafetyGatewayNetworking())
	liveGateway.Networking.TLS = &apiv2.TLSConfig{SecretName: "wandb-tls"}
	liveGateway.Networking.Annotations = map[string]string{"example.com/setting": "enabled"}

	tests := []struct {
		name      string
		candidate *apiv2.WeightsAndBiasesSpec
		live      *apiv2.WeightsAndBiasesSpec
		want      Outcome
		contains  string
	}{
		{name: "fresh install", candidate: valid, want: OutcomePass, contains: "no live CR exists"},
		{name: "unchanged existing CR", candidate: liveGateway.DeepCopy(), live: liveGateway, want: OutcomePass, contains: "does not clear"},
		{
			name: "non-empty hostname change",
			candidate: func() *apiv2.WeightsAndBiasesSpec {
				spec := liveGateway.DeepCopy()
				spec.Wandb.Hostname = "https://new.wandb.example.com"
				return spec
			}(),
			live: liveGateway, want: OutcomePass, contains: "does not clear",
		},
		{name: "active networking cleared", candidate: valid, live: liveGateway, want: OutcomeFail, contains: "spec.networking.mode"},
		{
			name:      "TLS cleared",
			candidate: hostnameSafetySpecWithNetworking(hostnameSafetyGatewayNetworking()),
			live:      liveGateway, want: OutcomeFail, contains: "spec.networking.tls",
		},
		{
			name: "annotations cleared",
			candidate: func() *apiv2.WeightsAndBiasesSpec {
				spec := liveGateway.DeepCopy()
				spec.Networking.Annotations = nil
				return spec
			}(),
			live: liveGateway, want: OutcomeFail, contains: "spec.networking.annotations",
		},
		{
			name:      "complete active mode transition",
			candidate: hostnameSafetySpecWithNetworking(hostnameSafetyIngressNetworking()),
			live:      hostnameSafetySpecWithNetworking(hostnameSafetyGatewayNetworking()),
			want:      OutcomePass, contains: "does not clear",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := hostnameSafetyReader(t, tt.live)
			result := RunHostnameAndReapplySafetyCheck(context.Background(), tt.candidate, hostnameSafetyEnv(reader))
			if result.Outcome != tt.want || !strings.Contains(result.Message, tt.contains) {
				t.Fatalf("result = %s %q, want %s containing %q", result.Outcome, result.Message, tt.want, tt.contains)
			}
		})
	}
}

func TestRunHostnameAndReapplySafetyCheckRejectsTerminatingLiveCR(t *testing.T) {
	live := hostnameSafetyLiveCR(t, hostnameSafetySpec("https://wandb.example.com"))
	now := metav1.Now()
	live.SetDeletionTimestamp(&now)
	live.SetFinalizers([]string{"test.example.com/finalizer"})
	result := RunHostnameAndReapplySafetyCheck(context.Background(), hostnameSafetySpec("https://wandb.example.com"),
		hostnameSafetyEnv(hostnameSafetyReaderWithObjects(t, live)))
	if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "terminating") {
		t.Fatalf("result = %s %q, want terminating failure", result.Outcome, result.Message)
	}
}

func TestRunHostnameAndReapplySafetyCheckReadErrorIsUnknown(t *testing.T) {
	result := RunHostnameAndReapplySafetyCheck(context.Background(), hostnameSafetySpec("https://wandb.example.com"),
		hostnameSafetyEnv(hostnameSafetyErrorReader{err: errors.New("forbidden")}))
	if result.Outcome != OutcomeUnknown || !strings.Contains(result.Message, "forbidden") {
		t.Fatalf("result = %s %q, want unknown read error", result.Outcome, result.Message)
	}
}

func TestRunHostnameAndReapplySafetyCheckPassesWhenV2APIIsNotServed(t *testing.T) {
	noMatch := &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: apiv2.GroupVersion.Group, Kind: "WeightsAndBiases"}}
	result := RunHostnameAndReapplySafetyCheck(context.Background(), hostnameSafetySpec("https://wandb.example.com"),
		hostnameSafetyEnv(hostnameSafetyErrorReader{err: noMatch}))
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "no live CR exists") {
		t.Fatalf("result = %s %q, want pass for a cluster without the v2 API", result.Outcome, result.Message)
	}
}

func hostnameSafetySpec(hostname string) *apiv2.WeightsAndBiasesSpec {
	return &apiv2.WeightsAndBiasesSpec{Wandb: apiv2.WandbAppSpec{Hostname: hostname}}
}

func hostnameSafetySpecWithNetworking(networking apiv2.NetworkingSpec) *apiv2.WeightsAndBiasesSpec {
	spec := hostnameSafetySpec("https://wandb.example.com")
	spec.Networking = networking
	return spec
}

func hostnameSafetyIngressNetworking() apiv2.NetworkingSpec {
	className := "nginx"
	return apiv2.NetworkingSpec{
		Mode:    apiv2.NetworkingModeIngress,
		Ingress: &apiv2.IngressConfig{IngressClassName: &className},
	}
}

func hostnameSafetyGatewayNetworking() apiv2.NetworkingSpec {
	return apiv2.NetworkingSpec{
		Mode: apiv2.NetworkingModeGatewayAPI,
		GatewayAPI: &apiv2.GatewayAPIConfig{Gateway: apiv2.GatewayConfig{
			GatewayRef: &apiv2.GatewayReference{Name: "shared-gateway"},
		}},
	}
}

func hostnameSafetyEnv(reader client.Reader) Env {
	return Env{Reader: reader, CRName: "wandb", CRUID: types.UID("wandb-uid"), Namespace: "wandb"}
}

func hostnameSafetyLiveCR(t *testing.T, spec *apiv2.WeightsAndBiasesSpec) *unstructured.Unstructured {
	t.Helper()
	object, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&apiv2.WeightsAndBiases{
		TypeMeta:   metav1.TypeMeta{APIVersion: apiv2.GroupVersion.String(), Kind: "WeightsAndBiases"},
		ObjectMeta: metav1.ObjectMeta{Name: "wandb", Namespace: "wandb", UID: types.UID("wandb-uid")},
		Spec:       *spec,
	})
	if err != nil {
		t.Fatalf("convert live CR: %v", err)
	}
	live := &unstructured.Unstructured{Object: object}
	live.SetGroupVersionKind(apiv2.GroupVersion.WithKind("WeightsAndBiases"))
	return live
}

func hostnameSafetyReader(t *testing.T, spec *apiv2.WeightsAndBiasesSpec) client.Reader {
	t.Helper()
	if spec == nil {
		return hostnameSafetyReaderWithObjects(t)
	}
	return hostnameSafetyReaderWithObjects(t, hostnameSafetyLiveCR(t, spec))
}

func hostnameSafetyReaderWithObjects(t *testing.T, objects ...client.Object) client.Reader {
	t.Helper()
	scheme := runtime.NewScheme()
	scheme.AddKnownTypeWithName(apiv2.GroupVersion.WithKind("WeightsAndBiases"), &unstructured.Unstructured{})
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
}

type hostnameSafetyErrorReader struct {
	client.Reader
	err error
}

func (r hostnameSafetyErrorReader) Get(context.Context, types.NamespacedName, client.Object, ...client.GetOption) error {
	return r.err
}
