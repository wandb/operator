package kindcerts

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"net"
	"testing"

	cert "k8s.io/api/certificates/v1"
	core "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/client-go/kubernetes/fake"
)

func fixture(t *testing.T, change func(*x509.CertificateRequest)) (*core.Node, *cert.CertificateSigningRequest) {
	t.Helper()
	node := &core.Node{ObjectMeta: metav1.ObjectMeta{Name: "test-worker"}}
	node.Status.Addresses = []core.NodeAddress{{Type: core.NodeInternalIP, Address: "10.0.0.2"}}
	identity := "system:node:" + node.Name
	req := &x509.CertificateRequest{
		Subject:  pkix.Name{CommonName: identity, Organization: []string{"system:nodes"}},
		DNSNames: []string{node.Name}, IPAddresses: []net.IP{net.ParseIP("10.0.0.2")},
	}
	if change != nil {
		change(req)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, req, key)
	if err != nil {
		t.Fatal(err)
	}
	return node, &cert.CertificateSigningRequest{
		ObjectMeta: metav1.ObjectMeta{Name: "first"},
		Spec: cert.CertificateSigningRequestSpec{
			Username: identity, Groups: []string{"system:nodes", "system:authenticated"},
			SignerName: cert.KubeletServingSignerName,
			Usages:     []cert.KeyUsage{cert.UsageDigitalSignature, cert.UsageServerAuth},
			Request:    pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}),
		},
	}
}

func TestRejectInvalidRequest(t *testing.T) {
	for name, change := range map[string]func(*x509.CertificateRequest){
		"subject":      func(r *x509.CertificateRequest) { r.Subject.CommonName = "system:node:other" },
		"organization": func(r *x509.CertificateRequest) { r.Subject.Organization = []string{"system:masters"} },
		"extra DNS":    func(r *x509.CertificateRequest) { r.DNSNames = append(r.DNSNames, "other") },
		"extra IP":     func(r *x509.CertificateRequest) { r.IPAddresses = append(r.IPAddresses, net.ParseIP("10.0.0.3")) },
		"no IP":        func(r *x509.CertificateRequest) { r.IPAddresses = nil },
		"email":        func(r *x509.CertificateRequest) { r.EmailAddresses = []string{"a@example.org"} },
	} {
		node, csr := fixture(t, change)
		if validRequest(csr.Spec, *node) {
			t.Errorf("accepted invalid %s", name)
		}
	}
	node, csr := fixture(t, nil)
	for name, change := range map[string]func(*cert.CertificateSigningRequestSpec){
		"signer":    func(s *cert.CertificateSigningRequestSpec) { s.SignerName = cert.KubeAPIServerClientSignerName },
		"requester": func(s *cert.CertificateSigningRequestSpec) { s.Username = "system:node:other" },
		"group":     func(s *cert.CertificateSigningRequestSpec) { s.Groups = nil },
		"usage":     func(s *cert.CertificateSigningRequestSpec) { s.Usages = append(s.Usages, cert.UsageClientAuth) },
		"malformed": func(s *cert.CertificateSigningRequestSpec) { s.Request = nil },
		"signature": func(s *cert.CertificateSigningRequestSpec) {
			block, _ := pem.Decode(s.Request)
			block.Bytes[len(block.Bytes)-1] ^= 1
			s.Request = pem.EncodeToMemory(block)
		},
	} {
		spec := csr.Spec.DeepCopy()
		change(spec)
		if validRequest(*spec, *node) {
			t.Errorf("accepted invalid %s", name)
		}
	}
}

func TestBootstrap(t *testing.T) {
	node, first := fixture(t, nil)
	second := first.DeepCopy()
	second.Name = "second"
	denied := first.DeepCopy()
	denied.Name = "denied"
	denied.Status.Conditions = []cert.CertificateSigningRequestCondition{{Type: cert.CertificateDenied}}
	client := fake.NewClientset(node, first, second, denied)
	pending := sets.New(node.Name)
	ctx := t.Context()
	requests := client.CertificatesV1().CertificateSigningRequests()
	for _, name := range []string{"first", "second"} {
		if done, err := reconcile(ctx, client, pending); err != nil || done {
			t.Fatalf("expected to wait for issuance: done=%v err=%v", done, err)
		}
		csr, err := requests.Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if len(csr.Status.Conditions) != 1 || csr.Status.Conditions[0].Type != cert.CertificateApproved {
			t.Fatalf("%s missing approval", name)
		}
		csr.Status.Certificate = []byte("issued")
		if _, err := requests.UpdateStatus(ctx, csr, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if done, err := reconcile(ctx, client, pending); err != nil || !done {
		t.Fatalf("expected complete: done=%v err=%v", done, err)
	}
	approvals := 0
	for _, a := range client.Actions() {
		if a.GetSubresource() == "approval" {
			approvals++
		}
	}
	if approvals != 2 {
		t.Fatalf("got %d approvals, want 2", approvals)
	}
}
