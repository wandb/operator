// Package kindcerts verifies initial kubelet serving requests for local Kind clusters.
package kindcerts

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"log"
	"net"
	"slices"
	"strconv"
	"time"

	cert "k8s.io/api/certificates/v1"
	core "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

// Bootstrap must only be called with the kubeconfig of a newly created Kind cluster.
func Bootstrap(ctx context.Context, data []byte, name string, workers int) error {
	if name == "" || workers < 0 || len(data) == 0 {
		return fmt.Errorf("expected a new Kind cluster name, kubeconfig and non-negative worker count")
	}
	config, err := clientcmd.RESTConfigFromKubeConfig(data)
	if err != nil {
		return err
	}
	client, err := kubernetes.NewForConfig(config)
	if err != nil {
		return err
	}
	pending := sets.New(name + "-control-plane")
	for i := 1; i <= workers; i++ {
		worker := name + "-worker"
		if i > 1 {
			worker += strconv.Itoa(i)
		}
		pending.Insert(worker)
	}
	err = wait.PollUntilContextTimeout(ctx, 2*time.Second, 2*time.Minute, true, func(ctx context.Context) (bool, error) {
		return reconcile(ctx, client, pending)
	})
	if err != nil {
		return fmt.Errorf("waiting for kubelet serving certificates for %v: %w", sets.List(pending), err)
	}
	return nil
}

func reconcile(ctx context.Context, client kubernetes.Interface, pending sets.Set[string]) (bool, error) {
	nodes, err := client.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return false, err
	}
	requests := client.CertificatesV1().CertificateSigningRequests()
	list, err := requests.List(ctx, metav1.ListOptions{})
	if err != nil {
		return false, err
	}
	for _, node := range nodes.Items {
		if !pending.Has(node.Name) {
			continue
		}
		// Kind can restart a kubelet during bootstrap, leaving multiple valid requests.
		issued, waiting := false, false
		for i := range list.Items {
			csr := &list.Items[i]
			if !validRequest(csr.Spec, node) {
				continue
			}
			if len(csr.Status.Certificate) > 0 {
				issued = true
				continue
			}
			if slices.ContainsFunc(csr.Status.Conditions, func(c cert.CertificateSigningRequestCondition) bool {
				return c.Type == cert.CertificateDenied || c.Type == cert.CertificateFailed
			}) {
				continue
			}
			waiting = true
			if len(csr.Status.Conditions) > 0 {
				continue
			}
			csr.Status.Conditions = []cert.CertificateSigningRequestCondition{{
				Type: cert.CertificateApproved, Status: core.ConditionTrue, Reason: "KindBootstrap",
				Message: "Verified initial Kind kubelet serving request", LastUpdateTime: metav1.Now(),
			}}
			// Keep the resource version so a replacement request must pass verification again.
			_, err = requests.UpdateApproval(ctx, csr.Name, csr, metav1.UpdateOptions{})
			if apierrors.IsConflict(err) || apierrors.IsNotFound(err) {
				break
			}
			if err != nil {
				return false, err
			}
			log.Printf("Approved %s for %s", csr.Name, node.Name)
		}
		if issued && !waiting {
			pending.Delete(node.Name)
		}
	}
	return len(pending) == 0, nil
}

func validRequest(spec cert.CertificateSigningRequestSpec, node core.Node) bool {
	identity := "system:node:" + node.Name
	if spec.SignerName != cert.KubeletServingSignerName || spec.Username != identity || !slices.Contains(spec.Groups, "system:nodes") {
		return false
	}
	usages := sets.New(spec.Usages...)
	usages.Delete(cert.UsageKeyEncipherment)
	if !usages.Equal(sets.New(cert.UsageDigitalSignature, cert.UsageServerAuth)) {
		return false
	}
	block, rest := pem.Decode(spec.Request)
	if block == nil || block.Type != "CERTIFICATE REQUEST" || len(rest) != 0 {
		return false
	}
	req, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil || req.CheckSignature() != nil || req.Subject.CommonName != identity ||
		!slices.Equal(req.Subject.Organization, []string{"system:nodes"}) || len(req.Subject.Names) != 2 {
		return false
	}
	if len(req.IPAddresses) == 0 || len(req.EmailAddresses) > 0 || len(req.URIs) > 0 {
		return false
	}
	for _, dns := range req.DNSNames {
		if dns != node.Name {
			return false
		}
	}
	for _, ip := range req.IPAddresses {
		if !slices.ContainsFunc(node.Status.Addresses, func(addr core.NodeAddress) bool {
			return addr.Type == core.NodeInternalIP && ip.Equal(net.ParseIP(addr.Address))
		}) {
			return false
		}
	}
	return true
}
