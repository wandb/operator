// Package kubeletverify checks direct kubelet scraping in the operator telemetry stack.
package kubeletverify

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"slices"
	"time"

	auth "k8s.io/api/authorization/v1"
	core "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

const (
	cadvisor  = "kubelet-cadvisor"
	volumes   = "kubelet-volume-stats"
	cpu       = "container_cpu_usage_seconds_total"
	memory    = "container_memory_working_set_bytes"
	available = "kubelet_volume_stats_available_bytes"
	proxyRole = "wandb-operator-vmagent-nodes-proxy"
)

// Verify checks direct HTTPS scrapes, VMagent permissions and metric ingestion.
// Set requireVolumeStats only when mounted volumes report usage to the kubelet.
func Verify(ctx context.Context, client kubernetes.Interface, ns string, requireVolumeStats bool) error {
	if ns == "" {
		return fmt.Errorf("telemetry namespace is required")
	}
	nodes, err := client.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return err
	}
	if len(nodes.Items) == 0 {
		return fmt.Errorf("no nodes found")
	}
	pods, err := client.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: "app.kubernetes.io/name=vmagent,app.kubernetes.io/instance=victoria-agent"})
	if err != nil {
		return err
	}
	if len(pods.Items) != 1 {
		return fmt.Errorf("expected one VMagent pod, found %d", len(pods.Items))
	}
	if err := checkAccess(ctx, client, ns, pods.Items[0].Spec.ServiceAccountName, nodes.Items); err != nil {
		return err
	}

	rest := client.CoreV1().RESTClient()
	for _, job := range []string{cadvisor, volumes} {
		raw, err := rest.Get().AbsPath("/apis/operator.victoriametrics.com/v1beta1/namespaces", ns, "vmnodescrapes", job).DoRaw(ctx)
		if err != nil {
			return err
		}
		var scrape struct {
			Spec struct {
				TLSConfig struct {
					CAFile             string
					InsecureSkipVerify bool
				}
			}
		}
		if err := json.Unmarshal(raw, &scrape); err != nil {
			return err
		}
		tls := scrape.Spec.TLSConfig
		if tls.CAFile != "/var/run/secrets/kubernetes.io/serviceaccount/ca.crt" || tls.InsecureSkipVerify {
			return fmt.Errorf("%s must verify TLS with the service account CA", job)
		}
	}
	// Use the API service proxy so standalone checks don't depend on local port forwards.
	raw, err := rest.Get().Namespace(ns).Resource("services").Name("vmagent-victoria-agent:8429").SubResource("proxy").Suffix("api/v1/targets").DoRaw(ctx)
	if err != nil {
		return fmt.Errorf("VMagent targets: %w", err)
	}
	var targets struct {
		Data struct{ ActiveTargets []target }
	}
	if err := json.Unmarshal(raw, &targets); err != nil {
		return err
	}
	if err := checkTargets(nodes.Items, ns, targets.Data.ActiveTargets, time.Now()); err != nil {
		return err
	}

	query := fmt.Sprintf(`count by (node,job,__name__) ({job=~"%s/(%s|%s)",__name__=~"%s|%s|%s"})`, ns, cadvisor, volumes, cpu, memory, available)
	raw, err = rest.Get().Namespace(ns).Resource("services").Name("vmsingle-victoria-instance:8428").SubResource("proxy").Suffix("api/v1/query").Param("query", query).DoRaw(ctx)
	if err != nil {
		return fmt.Errorf("VictoriaMetrics query: %w", err)
	}
	var response struct {
		Status string
		Error  string
		Data   struct{ Result []series }
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return err
	}
	if response.Status != "success" {
		return fmt.Errorf("VictoriaMetrics query failed: %s", response.Error)
	}
	return checkSeries(nodes.Items, ns, response.Data.Result, requireVolumeStats)
}

func checkAccess(ctx context.Context, client kubernetes.Interface, ns, sa string, nodes []core.Node) error {
	rbac := client.RbacV1()
	_, err := rbac.ClusterRoles().Get(ctx, proxyRole, metav1.GetOptions{})
	if err == nil {
		return fmt.Errorf("unexpected ClusterRole %s", proxyRole)
	}
	if !apierrors.IsNotFound(err) {
		return err
	}
	_, err = rbac.ClusterRoleBindings().Get(ctx, proxyRole, metav1.GetOptions{})
	if err == nil {
		return fmt.Errorf("unexpected ClusterRoleBinding %s", proxyRole)
	}
	if !apierrors.IsNotFound(err) {
		return err
	}
	user := "system:serviceaccount:" + ns + ":" + sa
	for _, node := range nodes {
		for _, check := range []struct {
			verb, sub string
			allowed   bool
		}{{"get", "metrics", true}, {"get", "proxy", false}, {"create", "proxy", false}} {
			review, err := client.AuthorizationV1().SubjectAccessReviews().Create(ctx, &auth.SubjectAccessReview{Spec: auth.SubjectAccessReviewSpec{
				User: user, Groups: []string{"system:authenticated", "system:serviceaccounts", "system:serviceaccounts:" + ns},
				ResourceAttributes: &auth.ResourceAttributes{Verb: check.verb, Resource: "nodes", Name: node.Name, Subresource: check.sub},
			}}, metav1.CreateOptions{})
			if err != nil {
				return err
			}
			if review.Status.EvaluationError != "" {
				return fmt.Errorf("access review: %s", review.Status.EvaluationError)
			}
			if review.Status.Allowed != check.allowed {
				return fmt.Errorf("%s on %s: %s nodes/%s allowed=%t", user, node.Name, check.verb, check.sub, review.Status.Allowed)
			}
		}
	}
	log.Printf("%s: get nodes/metrics allowed, get/create nodes/proxy denied", user)
	return nil
}

type target struct {
	Labels           map[string]string
	DiscoveredLabels map[string]string
	ScrapeURL        string
	Health           string
	LastError        string
	LastScrape       time.Time
}

func checkTargets(nodes []core.Node, ns string, targets []target, now time.Time) error {
	paths := map[string]string{ns + "/" + cadvisor: "/metrics/cadvisor", ns + "/" + volumes: "/metrics"}
	expected := make(map[string][]string)
	for _, node := range nodes {
		for job, path := range paths {
			key := node.Name + " " + job
			expected[key] = nil
			for _, addr := range node.Status.Addresses {
				if addr.Type == core.NodeInternalIP {
					expected[key] = append(expected[key], "https://"+net.JoinHostPort(addr.Address, "10250")+path)
				}
			}
		}
	}
	for _, t := range targets {
		job := t.Labels["job"]
		if _, ok := paths[job]; !ok {
			continue
		}
		key := t.Labels["node"] + " " + job
		if !slices.Contains(expected[key], t.ScrapeURL) {
			return fmt.Errorf("%s: unexpected or duplicate endpoint %s", key, t.ScrapeURL)
		}
		if t.Health != "up" || t.LastError != "" {
			return fmt.Errorf("%s: health=%s %s", key, t.Health, t.LastError)
		}
		interval, err := time.ParseDuration(t.DiscoveredLabels["__scrape_interval__"])
		if err != nil || interval <= 0 || now.Sub(t.LastScrape) > 2*interval {
			return fmt.Errorf("%s: last scrape %s, interval %s", key, t.LastScrape, interval)
		}
		log.Printf("%s UP %s", key, t.ScrapeURL)
		delete(expected, key)
	}
	for key := range expected {
		return fmt.Errorf("missing target %s", key)
	}
	return nil
}

type series struct{ Metric map[string]string }

func checkSeries(nodes []core.Node, ns string, results []series, strict bool) error {
	present := map[string]bool{}
	for _, s := range results {
		m := s.Metric
		present[m["job"]+"/"+m["node"]+"/"+m["__name__"]] = true
	}
	volumeStats := false
	for _, node := range nodes {
		for _, metric := range []string{cpu, memory} {
			if !present[ns+"/"+cadvisor+"/"+node.Name+"/"+metric] {
				return fmt.Errorf("%s: missing %s", node.Name, metric)
			}
		}
		if present[ns+"/"+volumes+"/"+node.Name+"/"+available] {
			volumeStats = true
		}
	}
	log.Printf("VictoriaMetrics: CPU and memory present for %d node(s)", len(nodes))
	if !volumeStats {
		if strict {
			return fmt.Errorf("missing %s", available)
		}
		log.Printf("WARNING: no %s series (expected on Kind hostPath storage)", available)
	}
	return nil
}
