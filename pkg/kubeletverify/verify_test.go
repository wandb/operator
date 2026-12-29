package kubeletverify

import (
	"strings"
	"testing"
	"time"

	auth "k8s.io/api/authorization/v1"
	core "k8s.io/api/core/v1"
	rbac "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

func testNode(name string) core.Node {
	return core.Node{ObjectMeta: metav1.ObjectMeta{Name: name}, Status: core.NodeStatus{Addresses: []core.NodeAddress{{Type: core.NodeInternalIP, Address: "10.0.0.1"}}}}
}

func TestTargets(t *testing.T) {
	now := time.Now()
	makeTarget := func(job, path string) target {
		return target{
			Labels:           map[string]string{"node": "worker", "job": "test/" + job},
			DiscoveredLabels: map[string]string{"__scrape_interval__": "30s"},
			ScrapeURL:        "https://10.0.0.1:10250" + path, LastScrape: now, Health: "up",
		}
	}
	nodes := []core.Node{testNode("worker")}
	c := makeTarget(cadvisor, "/metrics/cadvisor")
	v := makeTarget(volumes, "/metrics")
	if err := checkTargets(nodes, "test", []target{c, v}, now); err != nil {
		t.Fatal(err)
	}
	if err := checkTargets(append(nodes, testNode("other")), "test", []target{c, v}, now); err == nil {
		t.Error("missed absent node")
	}
	for name, change := range map[string]func(*target){
		"proxy":            func(x *target) { x.ScrapeURL = "https://kubernetes.default.svc:443/api/v1/nodes/worker/proxy/metrics" },
		"wrong node":       func(x *target) { x.ScrapeURL = "https://10.0.0.2:10250/metrics" },
		"wrong path":       func(x *target) { x.ScrapeURL = c.ScrapeURL },
		"down":             func(x *target) { x.Health = "down" },
		"error":            func(x *target) { x.LastError = "x509 failure" },
		"stale":            func(x *target) { x.LastScrape = now.Add(-61 * time.Second) },
		"missing interval": func(x *target) { x.DiscoveredLabels = nil },
	} {
		bad := v
		change(&bad)
		if err := checkTargets(nodes, "test", []target{c, bad}, now); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestSeries(t *testing.T) {
	nodes := []core.Node{testNode("worker")}
	metric := func(job, name string) series {
		return series{Metric: map[string]string{"node": "worker", "job": "test/" + job, "__name__": name}}
	}
	data := []series{metric(cadvisor, cpu), metric(cadvisor, memory)}
	if err := checkSeries(nodes, "test", data, false); err != nil {
		t.Fatal(err)
	}
	if err := checkSeries(nodes, "test", data, true); err == nil {
		t.Error("strict mode accepted missing volumes")
	}
	if err := checkSeries(nodes, "test", data[:1], false); err == nil {
		t.Error("accepted missing memory")
	}
	if err := checkSeries(nodes, "test", append(data, metric(volumes, available)), true); err != nil {
		t.Fatal(err)
	}
}

func TestAccess(t *testing.T) {
	for _, tc := range []struct {
		allowProxy, denyMetrics bool
		object                  runtime.Object
		want                    string
	}{
		{},
		{allowProxy: true, want: "nodes/proxy"},
		{denyMetrics: true, want: "nodes/metrics"},
		{object: &rbac.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: proxyRole}}, want: "unexpected ClusterRole"},
		{object: &rbac.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: proxyRole}}, want: "unexpected ClusterRoleBinding"},
	} {
		client := fake.NewClientset()
		if tc.object != nil {
			if err := client.Tracker().Add(tc.object); err != nil {
				t.Fatal(err)
			}
		}
		client.PrependReactor("create", "subjectaccessreviews", func(action ktesting.Action) (bool, runtime.Object, error) {
			r := action.(ktesting.CreateAction).GetObject().(*auth.SubjectAccessReview)
			if r.Spec.User != "system:serviceaccount:test:agent" || r.Spec.ResourceAttributes.Name != "worker" {
				t.Fatal("wrong identity or node")
			}
			r.Status.Allowed = tc.allowProxy || (r.Spec.ResourceAttributes.Subresource == "metrics" && !tc.denyMetrics)
			return true, r, nil
		})
		err := checkAccess(t.Context(), client, "test", "agent", []core.Node{testNode("worker")})
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("want %q, got %v", tc.want, err)
		}
	}
}
