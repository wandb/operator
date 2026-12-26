package preflight

import (
	"context"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
)

func TestRunHostnameConfigurationCheck(t *testing.T) {
	tests := []struct {
		name        string
		hostname    string
		want        Outcome
		wantMessage string
	}{
		{name: "missing", want: OutcomeFail, wantMessage: "required"},
		{name: "whitespace only", hostname: "   ", want: OutcomeFail, wantMessage: "required"},
		{name: "padded", hostname: " https://wandb.example.com ", want: OutcomeFail, wantMessage: "whitespace"},
		{name: "localhost", hostname: "http://localhost:8080", want: OutcomeFail, wantMessage: "localhost"},
		{name: "loopback IPv4", hostname: "http://127.0.0.1:8080", want: OutcomeFail, wantMessage: "loopback"},
		{name: "loopback IPv6", hostname: "http://[::1]:8080", want: OutcomeFail, wantMessage: "loopback"},
		{name: "unsupported scheme", hostname: "ftp://wandb.example.com", want: OutcomeFail, wantMessage: "scheme"},
		{name: "missing host", hostname: "https://", want: OutcomeFail, wantMessage: "valid hostname"},
		{name: "bare hostname", hostname: "wandb.example.com", want: OutcomePass, wantMessage: "valid"},
		{name: "hostname with port", hostname: "wandb.example.com:8443", want: OutcomePass, wantMessage: "valid"},
		{name: "HTTPS URL", hostname: "https://wandb.example.com", want: OutcomePass, wantMessage: "valid"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := apiv2.WeightsAndBiasesSpec{Wandb: apiv2.WandbAppSpec{Hostname: tt.hostname}}
			got := RunHostnameConfigurationCheck(context.Background(), &spec, Env{})
			assertStaticCheckResult(t, got, HostnameConfigurationCheck, tt.want, tt.wantMessage)
		})
	}
}

func assertStaticCheckResult(t *testing.T, got Result, check string, outcome Outcome, message string) {
	t.Helper()
	if got.Check != check {
		t.Errorf("Check = %q, want %q", got.Check, check)
	}
	if got.Outcome != outcome {
		t.Errorf("Outcome = %q (%s), want %q", got.Outcome, got.Message, outcome)
	}
	if !strings.Contains(got.Message, message) {
		t.Errorf("Message = %q, want it to contain %q", got.Message, message)
	}
}
