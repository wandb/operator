package preflight

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	apiv2 "github.com/wandb/operator/api/v2"
	corev1 "k8s.io/api/core/v1"
)

func TestConnectFailureKind(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want FailureKind
	}{
		{name: "dns", err: fmt.Errorf("wrapped: %w", &net.DNSError{Err: "no such host", Name: "db.invalid"}), want: FailureUnreachable},
		{name: "dial", err: &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}, want: FailureUnreachable},
		{name: "read after dial", err: &net.OpError{Op: "read", Net: "tcp", Err: io.ErrUnexpectedEOF}, want: FailureHandshake},
		{name: "untrusted cert", err: &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}, want: FailureHandshake},
		{name: "protocol", err: mysql.ErrMalformPkt, want: FailureHandshake},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := connectFailureKind(tt.err); got != tt.want {
				t.Errorf("connectFailureKind(%v) = %q, want %q", tt.err, got, tt.want)
			}
		})
	}
}

// The in-cluster MySQL probe only opens a TCP connection, so a certificate the client rejects must not be classified
// as unreachable (which the probe may cover): the server presents a cert signed by CA A, the CR supplies CA B.
func TestRunExternalMysqlCheck_UntrustedCertIsHandshakeFailure(t *testing.T) {
	serverCert := httptest.NewUnstartedServer(nil)
	serverCert.StartTLS()
	tlsCfg := &tls.Config{Certificates: serverCert.TLS.Certificates}
	serverCert.Close()

	port := serve(t, func(conn net.Conn) {
		if _, err := conn.Write(mysqlHandshakePacket()); err != nil {
			return
		}
		// The client answers with an SSLRequest packet, then starts TLS on the same connection.
		r := bufio.NewReader(conn)
		header := make([]byte, 4)
		if _, err := io.ReadFull(r, header); err != nil {
			return
		}
		n := int(header[0]) | int(header[1])<<8 | int(header[2])<<16
		if _, err := io.ReadFull(r, make([]byte, n)); err != nil {
			return
		}
		_ = tls.Server(conn, tlsCfg).Handshake()
	})

	conn := &apiv2.MysqlConnection{
		Host:     apiv2.ValueOrSecret{Value: "127.0.0.1"},
		Port:     apiv2.ValueOrSecret{Value: port},
		Database: apiv2.ValueOrSecret{Value: "wandb"},
		Username: apiv2.ValueOrSecret{Value: "wandb"},
		Password: apiv2.ValueOrSecret{Value: "secret"},
		Tls:      apiv2.ValueOrSecret{Value: "true"},
		SslCa:    apiv2.ValueOrSecret{Value: unrelatedCAPEM(t)},
	}
	result := RunExternalMysqlCheck(context.Background(), conn, Env{Resolve: literalResolver})
	if result.Outcome != OutcomeFail {
		t.Fatalf("Outcome = %q (%s), want %q", result.Outcome, result.Message, OutcomeFail)
	}
	if result.Failure != FailureHandshake {
		t.Errorf("Failure = %q, want %q (message: %s)", result.Failure, FailureHandshake, result.Message)
	}
}

func TestRunExternalRedisCheck_UntrustedCertIsHandshakeFailure(t *testing.T) {
	srv := httptest.NewTLSServer(nil)
	t.Cleanup(srv.Close)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())

	conn := redisConn(port, "secret")
	conn.Tls = apiv2.ValueOrSecret{Value: "true"}
	conn.SslCa = apiv2.ValueOrSecret{Value: unrelatedCAPEM(t)}
	result := RunExternalRedisCheck(context.Background(), conn, Env{Resolve: literalResolver})
	if result.Outcome != OutcomeFail {
		t.Fatalf("Outcome = %q (%s), want %q", result.Outcome, result.Message, OutcomeFail)
	}
	if result.Failure != FailureHandshake {
		t.Errorf("Failure = %q, want %q (message: %s)", result.Failure, FailureHandshake, result.Message)
	}
}

func TestProbeEnvVarKeepsSecretsOutOfPodSpec(t *testing.T) {
	ref := &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "mysql"}, Key: "host"}
	fromSecret := probeEnvVar("HOST", apiv2.ValueOrSecret{ValueFrom: &apiv2.SecretValueSource{SecretKeyRef: ref}}, "db.internal")
	if fromSecret.Value != "" {
		t.Errorf("Secret-backed value copied into the pod spec: %q", fromSecret.Value)
	}
	if fromSecret.ValueFrom == nil || fromSecret.ValueFrom.SecretKeyRef == nil ||
		fromSecret.ValueFrom.SecretKeyRef.Name != "mysql" || fromSecret.ValueFrom.SecretKeyRef.Key != "host" {
		t.Errorf("ValueFrom = %+v, want a reference to secret mysql key host", fromSecret.ValueFrom)
	}

	literal := probeEnvVar("PORT", apiv2.ValueOrSecret{Value: "3306"}, "3306")
	if literal.Value != "3306" || literal.ValueFrom != nil {
		t.Errorf("literal env var = %+v, want Value 3306", literal)
	}
}

// mysqlHandshakePacket is a protocol v10 greeting advertising SSL, enough for the driver to start TLS.
func mysqlHandshakePacket() []byte {
	const (
		clientProtocol41   = 0x00000200
		clientSSL          = 0x00000800
		clientSecureConn   = 0x00008000
		clientPluginAuth   = 0x00080000
		capabilities       = clientProtocol41 | clientSSL | clientSecureConn | clientPluginAuth
		authPluginDataPart = "abcdefgh"
	)
	p := []byte{10}
	p = append(p, "8.0.36\x00"...)
	p = binary.LittleEndian.AppendUint32(p, 1)
	p = append(p, authPluginDataPart...)
	p = append(p, 0)
	p = binary.LittleEndian.AppendUint16(p, uint16(capabilities&0xffff))
	p = append(p, 33)                          // utf8_general_ci
	p = binary.LittleEndian.AppendUint16(p, 2) // SERVER_STATUS_AUTOCOMMIT
	p = binary.LittleEndian.AppendUint16(p, uint16(capabilities>>16))
	p = append(p, 21)
	p = append(p, make([]byte, 10)...)
	p = append(p, "ijklmnopqrst\x00"...)
	p = append(p, "mysql_native_password\x00"...)
	header := []byte{byte(len(p)), byte(len(p) >> 8), byte(len(p) >> 16), 0}
	return append(header, p...)
}

// unrelatedCAPEM returns a freshly generated self-signed CA that signed nothing the test servers present.
func unrelatedCAPEM(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "unrelated test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}
