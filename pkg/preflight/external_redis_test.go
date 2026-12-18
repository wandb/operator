package preflight

import (
	"context"
	"crypto/tls"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
	corev1 "k8s.io/api/core/v1"
)

// The check sets its own Dialer, which replaces the one go-redis applies TLSConfig in, so TLS must still happen.
func TestRunExternalRedisCheck_UsesTLSThroughCustomDialer(t *testing.T) {
	certSrv := httptest.NewTLSServer(http.NotFoundHandler())
	serverTLS := certSrv.TLS
	caPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certSrv.Certificate().Raw}))
	certSrv.Close()

	ln, err := tls.Listen("tcp", "127.0.0.1:0", serverTLS)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	handshake := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			handshake <- err
			return
		}
		defer func() { _ = conn.Close() }()
		handshake <- conn.(*tls.Conn).Handshake()
	}()

	conn := &apiv2.RedisConnection{
		Host:  apiv2.ValueOrSecret{Value: "127.0.0.1"},
		Port:  apiv2.ValueOrSecret{Value: strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)},
		Tls:   apiv2.ValueOrSecret{Value: "true"},
		SslCa: apiv2.ValueOrSecret{Value: caPEM},
	}
	// The listener doesn't speak RESP, so the check itself fails; only the handshake matters here.
	_ = RunExternalRedisCheck(context.Background(), conn, Env{Resolve: literalResolver})

	if err := <-handshake; err != nil {
		t.Fatalf("TLS handshake = %v, want a completed handshake", err)
	}
}

func TestRunExternalRedisCheck_RedactsSecretBackedEndpoint(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().(*net.TCPAddr)
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}

	conn := &apiv2.RedisConnection{
		Host: apiv2.ValueFromSelector(corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: "redis"}, Key: "host",
		}),
		Port: apiv2.ValueFromSelector(corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: "redis"}, Key: "port",
		}),
	}
	resolver := func(_ context.Context, value apiv2.ValueOrSecret) (string, error) {
		ref := value.SecretKeyRef()
		if ref == nil {
			return value.Value, nil
		}
		switch ref.Key {
		case "host":
			return addr.IP.String(), nil
		case "port":
			return strconv.Itoa(addr.Port), nil
		default:
			return "", nil
		}
	}

	result := RunExternalRedisCheck(context.Background(), conn, Env{Resolve: resolver})
	if result.Outcome != OutcomeFail {
		t.Fatalf("Outcome = %s, want %s", result.Outcome, OutcomeFail)
	}
	for _, secretValue := range []string{addr.IP.String(), net.JoinHostPort(addr.IP.String(), strconv.Itoa(addr.Port))} {
		if strings.Contains(result.Message, secretValue) {
			t.Fatalf("Message %q contains resolved Secret value %q", result.Message, secretValue)
		}
	}
	if !strings.Contains(result.Message, "configured Redis endpoint") {
		t.Fatalf("Message = %q, want sanitized endpoint description", result.Message)
	}
}
