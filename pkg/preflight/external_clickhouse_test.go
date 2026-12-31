package preflight

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
	corev1 "k8s.io/api/core/v1"
)

// The app gets url verbatim, so a ClickHouse behind a proxy path with settings in the query must be probed there.
func TestRunExternalClickHouseCheck_URLWithProxyPath(t *testing.T) {
	var gotUser, gotKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/clickhouse" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.URL.Query().Get("database") != "wandb" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, "Code: 81. DB::Exception: Database default is not the one expected. (UNKNOWN_DATABASE)")
			return
		}
		gotUser, gotKey = r.Header.Get("X-ClickHouse-User"), r.Header.Get("X-ClickHouse-Key")
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), "version()") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, "25.8.1\n")
	}))
	defer srv.Close()

	u := strings.Replace(srv.URL, "http://", "http://wandb:pw@", 1) + "/clickhouse?database=wandb"
	conn := &apiv2.ClickHouseConnection{URL: apiv2.ValueOrSecret{Value: u}}

	got := RunExternalClickHouseCheck(context.Background(), conn, Env{Resolve: literalResolver})
	if got.Outcome != OutcomePass {
		t.Fatalf("got %s %q, want pass", got.Outcome, got.Message)
	}
	if gotUser != "wandb" || gotKey != "pw" {
		t.Errorf("credentials from the url = (%q, %q), want (wandb, pw) sent as headers", gotUser, gotKey)
	}
}

func TestClickHouseError(t *testing.T) {
	body := "Code: 516. DB::Exception: wandb: Authentication failed: password is incorrect. (AUTHENTICATION_FAILED) (version 25.8.1.1)"
	if got := clickHouseError(http.StatusUnauthorized, body).Error(); got != "HTTP 401: code 516 (AUTHENTICATION_FAILED)" {
		t.Errorf("ClickHouse body = %q", got)
	}
	// Anything that isn't a ClickHouse error, e.g. an internal service reached through a user-set url, stays out of status.
	if got := clickHouseError(http.StatusOK, `{"token":"secret"}`).Error(); got != "HTTP 200" {
		t.Errorf("foreign body = %q, want only the status", got)
	}
}

func TestRunExternalClickHouseCheckRedactsResolvedSecretFields(t *testing.T) {
	tests := []struct {
		name     string
		conn     apiv2.ClickHouseConnection
		resolved map[string]string
	}{
		{
			name: "host",
			conn: apiv2.ClickHouseConnection{
				URL:        apiv2.ValueOrSecret{Value: "https://public.example:8443"},
				Host:       apiv2.ValueFromSecret("clickhouse", "host", false),
				HTTPPort:   apiv2.ValueOrSecret{Value: "8443"},
				HTTPScheme: apiv2.ValueOrSecret{Value: "https"},
			},
			resolved: map[string]string{"host": "  Secret-Host.Internal  "},
		},
		{
			name: "HTTP port",
			conn: apiv2.ClickHouseConnection{
				Host:     apiv2.ValueOrSecret{Value: "public.example"},
				HTTPPort: apiv2.ValueFromSecret("clickhouse", "http-port", false),
			},
			resolved: map[string]string{"http-port": "  Secret-Port  "},
		},
		{
			name: "HTTP scheme",
			conn: apiv2.ClickHouseConnection{
				Host:       apiv2.ValueOrSecret{Value: "public.example"},
				HTTPPort:   apiv2.ValueOrSecret{Value: "8443"},
				HTTPScheme: apiv2.ValueFromSecret("clickhouse", "http-scheme", false),
			},
			resolved: map[string]string{"http-scheme": "  Secret-Scheme  "},
		},
		{
			name: "replicated",
			conn: apiv2.ClickHouseConnection{
				Replicated: apiv2.ValueFromSecret("clickhouse", "replicated", false),
			},
			resolved: map[string]string{"replicated": "  Not-A-Bool  "},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resolve := func(_ context.Context, value apiv2.ValueOrSecret) (string, error) {
				if ref := value.SecretKeyRef(); ref != nil {
					return tt.resolved[ref.Key], nil
				}
				return value.Value, nil
			}
			got := RunExternalClickHouseCheck(context.Background(), &tt.conn, Env{Resolve: resolve})
			if got.Outcome != OutcomeFail {
				t.Fatalf("outcome = %q (%s), want fail", got.Outcome, got.Message)
			}
			for _, secret := range tt.resolved {
				for _, exposed := range []string{secret, strings.TrimSpace(secret), strings.ToLower(strings.TrimSpace(secret))} {
					if strings.Contains(got.Message, exposed) {
						t.Errorf("message %q disclosed resolved Secret value %q", got.Message, exposed)
					}
				}
			}
			if !strings.Contains(got.Message, "***") {
				t.Errorf("message %q does not show redaction", got.Message)
			}
		})
	}
}

func TestRunExternalClickHouseCheckFullyRedactsOverlappingSecretHostname(t *testing.T) {
	conn := &apiv2.ClickHouseConnection{
		Host:       apiv2.ValueFromSecret("clickhouse", "host", false),
		HTTPPort:   apiv2.ValueOrSecret{Value: "8443"},
		HTTPScheme: apiv2.ValueFromSecret("clickhouse", "http-scheme", false),
	}
	resolve := func(_ context.Context, value apiv2.ValueOrSecret) (string, error) {
		if ref := value.SecretKeyRef(); ref != nil {
			switch ref.Key {
			case "host":
				return "clickhouse-http.internal", nil
			case "http-scheme":
				return "HTTP", nil
			}
		}
		return value.Value, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got := RunExternalClickHouseCheck(ctx, conn, Env{Resolve: resolve})
	if got.Outcome != OutcomeFail {
		t.Fatalf("outcome = %q (%s), want fail", got.Outcome, got.Message)
	}
	if !strings.Contains(got.Message, "***") {
		t.Fatalf("message %q does not show redaction", got.Message)
	}
	for _, exposed := range []string{"clickhouse-http.internal", "clickhouse-", ".internal"} {
		if strings.Contains(got.Message, exposed) {
			t.Errorf("message %q disclosed private hostname fragment %q", got.Message, exposed)
		}
	}
}

func TestClickHouseResolvedSecretValuesIncludesURLComponents(t *testing.T) {
	fields := map[string]apiv2.ValueOrSecret{
		"url": apiv2.ValueFromSecret("clickhouse", "url", false),
	}
	resolved := map[string]string{
		"url": "clickhouse://secret-user:secret-password@secret-host.internal:19440/wandb?protocol=secret-protocol&tls=true",
	}
	got := clickHouseResolvedSecretValues(fields, resolved)
	for _, want := range []string{
		resolved["url"], "clickhouse", "secret-user", "secret-password", "secret-host.internal", "19440", "secret-protocol", "true",
	} {
		if !containsClickHouseString(got, want) {
			t.Errorf("redactions = %q, want %q", got, want)
		}
	}
}

func containsClickHouseString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func TestExternalClickHouseVariantsResolveReplicatedBeforeSelecting(t *testing.T) {
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		body, _ := io.ReadAll(r.Body)
		switch query := string(body); {
		case strings.Contains(query, "version()"):
			_, _ = io.WriteString(w, "26.2.1.3\n")
		case strings.Contains(query, "system.clusters"):
			_, _ = io.WriteString(w, "1\n")
		case strings.Contains(query, "system.zookeeper"):
			_, _ = io.WriteString(w, "1\n")
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	conn := &apiv2.ClickHouseConnection{
		URL:         apiv2.ValueOrSecret{Value: srv.URL},
		Replicated:  apiv2.ValueFromSecret("clickhouse", "replicated", false),
		ClusterName: apiv2.ValueOrSecret{Value: "wandb"},
	}
	resolve := func(_ context.Context, value apiv2.ValueOrSecret) (string, error) {
		if ref := value.SecretKeyRef(); ref != nil && ref.Key == "replicated" {
			return "true", nil
		}
		return value.Value, nil
	}
	env := Env{Resolve: resolve, Wandb: &apiv2.WandbAppSpec{Version: "0.86.0"}}

	nonReplicated := RunExternalClickHouseNonReplicatedCheck(context.Background(), conn, env)
	if nonReplicated.Outcome != OutcomeSkipped {
		t.Fatalf("non-replicated Outcome = %q (%s), want skipped", nonReplicated.Outcome, nonReplicated.Message)
	}
	if requests != 0 {
		t.Fatalf("unselected variant made %d requests, want none", requests)
	}

	replicated := RunExternalClickHouseReplicatedCheck(context.Background(), conn, env)
	if replicated.Outcome != OutcomePass {
		t.Fatalf("replicated Outcome = %q (%s), want pass", replicated.Outcome, replicated.Message)
	}
	if requests != 3 {
		t.Fatalf("selected replicated variant made %d requests, want 3", requests)
	}
}

func TestClickHouseEndpointsValidateConnectorSettings(t *testing.T) {
	tests := []struct {
		name       string
		values     map[string]string
		wantScheme string
		wantProto  string
		wantTLS    bool
		wantError  string
	}{
		{
			name: "native TLS with independently configured HTTPS listener",
			values: map[string]string{
				"url": "clickhouse://db.example:9440/wandb?protocol=native&tls=true", "host": "db.example",
				"httpPort": "443", "httpScheme": "https", "tcpPort": "9440",
			},
			wantScheme: "https", wantProto: clickHouseProtocolNative, wantTLS: true,
		},
		{
			name: "URL-less connection honors configured HTTPS listener",
			values: map[string]string{
				"host": "db.example", "httpPort": "8443", "httpScheme": "https", "tcpPort": "9440",
			},
			wantScheme: "https", wantProto: clickHouseProtocolNative, wantTLS: false,
		},
		{
			name: "URL-less connection retains HTTP default",
			values: map[string]string{
				"host": "db.example", "httpPort": "8123", "tcpPort": "9000",
			},
			wantScheme: "http", wantProto: clickHouseProtocolNative, wantTLS: false,
		},
		{
			name: "URL-less connection rejects invalid HTTP scheme",
			values: map[string]string{
				"host": "db.example", "httpPort": "8443", "httpScheme": "tcp", "tcpPort": "9440",
			},
			wantError: "must be http or https",
		},
		{
			name: "native TLS supports nondefault HTTPS listener",
			values: map[string]string{
				"url": "clickhouse://db.example:9440/wandb?protocol=native&tls=true", "host": "db.example",
				"httpPort": "10443", "httpScheme": "https", "tcpPort": "9440",
			},
			wantScheme: "https", wantProto: clickHouseProtocolNative, wantTLS: true,
		},
		{
			name: "native TLS URL agrees with decomposed ports",
			values: map[string]string{
				"url": "clickhouse://db.example:9440/wandb?protocol=native&tls=true", "host": "db.example",
				"httpPort": "8443", "tcpPort": "9440",
			},
			wantScheme: "https", wantProto: clickHouseProtocolNative, wantTLS: true,
		},
		{
			name: "invalid HTTP scheme is rejected",
			values: map[string]string{
				"url": "clickhouse://db.example:9440/wandb?protocol=native&tls=true", "host": "db.example",
				"httpPort": "443", "httpScheme": "tcp", "tcpPort": "9440",
			},
			wantError: "must be http or https",
		},
		{
			name: "native TLS does not force TLS on a plain HTTP listener",
			values: map[string]string{
				"url": "clickhouse://db.example:9440/wandb?protocol=native&tls=true", "host": "db.example",
				"httpPort": "8123", "tcpPort": "9440",
			},
			wantScheme: "http", wantProto: clickHouseProtocolNative, wantTLS: true,
		},
		{
			name: "HTTP connector selects the HTTP port",
			values: map[string]string{
				"url": "clickhouse://db.example:8443/wandb?protocol=http&tls=true", "host": "db.example",
				"httpPort": "8443", "tcpPort": "9000",
			},
			wantScheme: "https", wantProto: clickHouseProtocolHTTP, wantTLS: true,
		},
		{
			name: "native URL rejects mismatched tcpPort",
			values: map[string]string{
				"url": "clickhouse://db.example:9440/wandb?protocol=native&tls=true", "host": "db.example",
				"httpPort": "8443", "tcpPort": "9000",
			},
			wantError: "does not match tcpPort",
		},
		{
			name: "HTTP URL rejects mismatched httpPort",
			values: map[string]string{
				"url": "https://db.example:8443/query", "host": "db.example", "httpPort": "8123",
			},
			wantError: "does not match httpPort",
		},
		{
			name: "unknown protocol is rejected",
			values: map[string]string{
				"url": "clickhouse://db.example:9000/wandb?protocol=mysql&tls=false", "host": "db.example",
				"httpPort": "8123", "tcpPort": "9000",
			},
			wantError: "must be native or http",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := clickHouseEndpoints(tt.values)
			if tt.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantError) {
					t.Fatalf("error = %v, want it to contain %q", err, tt.wantError)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.httpBase.Scheme != tt.wantScheme || got.protocol != tt.wantProto || got.tls != tt.wantTLS {
				t.Errorf("endpoint = scheme %q, protocol %q, TLS %t; want %q, %q, %t",
					got.httpBase.Scheme, got.protocol, got.tls, tt.wantScheme, tt.wantProto, tt.wantTLS)
			}
		})
	}
}

func TestEvaluateClickHouseCompatibility(t *testing.T) {
	olap := &apiv2.WandbAppSpec{Version: "0.86.2", Features: map[string]bool{"runsOlap": true}}
	withoutOLAP := &apiv2.WandbAppSpec{Version: "0.86.2"}

	tests := []struct {
		name        string
		version     string
		wandb       *apiv2.WandbAppSpec
		wantOutcome Outcome
		wantMessage string
	}{
		{name: "new ClickHouse supports OLAP", version: "26.2.1.4", wandb: olap, wantOutcome: OutcomePass, wantMessage: "compatible with target server manifest 0.86.2"},
		{name: "old ClickHouse blocks enabled OLAP", version: "25.8.16.10002", wandb: olap, wantOutcome: OutcomeFail, wantMessage: "required for OLAP"},
		{name: "old ClickHouse is advisory without OLAP", version: "25.8.16.10002", wandb: withoutOLAP, wantOutcome: OutcomePass, wantMessage: "warning:"},
		{name: "older server manifest has no OLAP minimum", version: "25.8.1", wandb: &apiv2.WandbAppSpec{Version: "0.80.9"}, wantOutcome: OutcomePass, wantMessage: "compatible"},
		{name: "four-part ClickHouse version parses", version: "26.2.1.4", wandb: withoutOLAP, wantOutcome: OutcomePass, wantMessage: "clickhouse 26.2.1"},
		{name: "malformed ClickHouse version is unknown", version: "unknown", wandb: withoutOLAP, wantOutcome: OutcomeUnknown, wantMessage: "cannot parse ClickHouse version"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := evaluateClickHouseCompatibility(ExternalClickHouseNonReplicatedCheck, tt.version, tt.wandb)
			if got.Outcome != tt.wantOutcome || !strings.Contains(got.Message, tt.wantMessage) {
				t.Fatalf("result = %q %q, want %q containing %q", got.Outcome, got.Message, tt.wantOutcome, tt.wantMessage)
			}
		})
	}
}

func TestClickHouseOLAPEnabledFromLegacyOverrides(t *testing.T) {
	app := &apiv2.WandbAppSpec{LegacyOverrides: map[string]apiv2.LegacyOverrides{
		"global": {Env: []corev1.EnvVar{{Name: "GORILLA_OLAP_ENABLED", Value: "true"}}},
	}}
	if !clickHouseOLAPEnabled(app) {
		t.Fatal("clickHouseOLAPEnabled = false, want true for a converted OLAP env flag")
	}
	app.LegacyOverrides["global"] = apiv2.LegacyOverrides{Env: []corev1.EnvVar{{Name: "GORILLA_OLAP_ENABLED", Value: "false"}}}
	if clickHouseOLAPEnabled(app) {
		t.Fatal("clickHouseOLAPEnabled = true, want false for a disabled OLAP env flag")
	}
}

func TestExternalClickHouseRegistryVariants(t *testing.T) {
	tests := []struct {
		name    string
		variant VariantName
	}{
		{ExternalClickHouseNonReplicatedCheck, VariantClickHouseExternalNonReplicated},
		{ExternalClickHouseReplicatedCheck, VariantClickHouseExternalReplicated},
	}
	for _, tt := range tests {
		check := Checks[tt.name]
		if check.Variant == nil || check.Variant.Group != VariantGroupClickHouseBackend || check.Variant.Name != tt.variant {
			t.Errorf("%s variant = %#v, want %s/%s", tt.name, check.Variant, VariantGroupClickHouseBackend, tt.variant)
		}
	}
}
