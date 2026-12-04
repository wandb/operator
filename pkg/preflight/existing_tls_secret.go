package preflight

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/url"
	"strings"
	"time"

	apiv2 "github.com/wandb/operator/api/v2"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
)

// RunExistingTLSSecretCheck verifies the certificate material selected by spec.networking.tls.secretName.
func RunExistingTLSSecretCheck(ctx context.Context, spec *apiv2.WeightsAndBiasesSpec, env Env) Result {
	if env.Reader == nil {
		return NewResult(ExistingTLSSecretCheck, OutcomeSkipped, "cluster reads are not available")
	}
	if spec == nil || spec.Networking.TLS == nil {
		return NewResult(ExistingTLSSecretCheck, OutcomeSkipped, "existing TLS Secret is not selected")
	}
	if env.Namespace == "" {
		return NewResult(ExistingTLSSecretCheck, OutcomeFail,
			"spec.networking.tls.secretName is configured but the CR has no namespace")
	}

	secretName := spec.Networking.TLS.SecretName
	if strings.TrimSpace(secretName) != secretName {
		return NewResult(ExistingTLSSecretCheck, OutcomeFail,
			"spec.networking.tls.secretName must not contain leading or trailing whitespace")
	}
	if secretName == "" {
		return NewResult(ExistingTLSSecretCheck, OutcomeFail,
			"the existing TLS Secret variant requires spec.networking.tls.secretName")
	}

	key := types.NamespacedName{Namespace: env.Namespace, Name: secretName}
	secret := &corev1.Secret{}
	if err := env.Reader.Get(ctx, key, secret); err != nil {
		if apierrors.IsNotFound(err) {
			return NewResult(ExistingTLSSecretCheck, OutcomeFail,
				fmt.Sprintf("spec.networking.tls.secretName references missing Secret %s", key.String()))
		}
		return NewResult(ExistingTLSSecretCheck, OutcomeUnknown,
			fmt.Sprintf("read TLS Secret %s: %v", key.String(), err))
	}

	problems := validateExistingTLSSecret(secret, spec)
	if len(problems) > 0 {
		return NewResult(ExistingTLSSecretCheck, OutcomeFail,
			fmt.Sprintf("invalid TLS Secret %s: %s", key.String(), strings.Join(problems, "; ")))
	}
	return NewResult(ExistingTLSSecretCheck, OutcomePass,
		fmt.Sprintf("TLS Secret %s contains a currently valid certificate covering %s",
			key.String(), strings.Join(networkingTLSHostnames(spec), ", ")))
}

func validateExistingTLSSecret(secret *corev1.Secret, spec *apiv2.WeightsAndBiasesSpec) []string {
	var problems []string
	if secret.Type != corev1.SecretTypeTLS {
		problems = append(problems, fmt.Sprintf("type is %q, want %q", secret.Type, corev1.SecretTypeTLS))
	}

	certificatePEM, hasCertificate := secret.Data[corev1.TLSCertKey]
	if !hasCertificate || len(certificatePEM) == 0 {
		problems = append(problems, fmt.Sprintf("missing non-empty %q key", corev1.TLSCertKey))
	}
	privateKeyPEM, hasPrivateKey := secret.Data[corev1.TLSPrivateKeyKey]
	if !hasPrivateKey || len(privateKeyPEM) == 0 {
		problems = append(problems, fmt.Sprintf("missing non-empty %q key", corev1.TLSPrivateKeyKey))
	}
	if !hasCertificate || len(certificatePEM) == 0 || !hasPrivateKey || len(privateKeyPEM) == 0 {
		return uniqueSorted(problems)
	}

	pair, err := tls.X509KeyPair(certificatePEM, privateKeyPEM)
	if err != nil {
		// Do not copy parser errors into results: PEM block labels are user-controlled
		// Secret data and must not be reflected into status or CLI output.
		problems = append(problems, "certificate and private key do not form a valid matching TLS key pair")
		return uniqueSorted(problems)
	}
	if len(pair.Certificate) == 0 {
		problems = append(problems, "certificate chain contains no certificates")
		return uniqueSorted(problems)
	}

	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		problems = append(problems, "leaf certificate does not parse: "+err.Error())
		return uniqueSorted(problems)
	}

	now := time.Now()
	switch {
	case now.Before(leaf.NotBefore):
		problems = append(problems, fmt.Sprintf("certificate is not valid until %s", leaf.NotBefore.Format(time.RFC3339)))
	case now.After(leaf.NotAfter):
		problems = append(problems, fmt.Sprintf("certificate expired at %s", leaf.NotAfter.Format(time.RFC3339)))
	}

	hostnames := networkingTLSHostnames(spec)
	if len(hostnames) == 0 {
		problems = append(problems, "spec.wandb.hostname is empty, so certificate coverage cannot be verified")
	}
	for _, hostname := range hostnames {
		if err := leaf.VerifyHostname(hostname); err != nil {
			problems = append(problems, fmt.Sprintf("certificate does not cover hostname %q: %v", hostname, err))
		}
	}
	return uniqueSorted(problems)
}

func networkingTLSHostnames(spec *apiv2.WeightsAndBiasesSpec) []string {
	if spec == nil {
		return nil
	}
	rawHostnames := make([]string, 0, 1+len(spec.Wandb.AdditionalHostnames))
	rawHostnames = append(rawHostnames, spec.Wandb.Hostname)
	rawHostnames = append(rawHostnames, spec.Wandb.AdditionalHostnames...)

	hostnames := make([]string, 0, len(rawHostnames))
	seen := make(map[string]bool, len(rawHostnames))
	for _, raw := range rawHostnames {
		hostname := networkingTLSHostname(raw)
		if hostname == "" || seen[hostname] {
			continue
		}
		seen[hostname] = true
		hostnames = append(hostnames, hostname)
	}
	return hostnames
}

func networkingTLSHostname(raw string) string {
	parsed, err := url.Parse(raw)
	if err == nil && parsed.Hostname() != "" {
		return parsed.Hostname()
	}
	return raw
}
