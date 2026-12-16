package preflight

import (
	"context"
	"errors"
	"net"
	"reflect"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
)

func literalResolver(_ context.Context, v apiv2.ValueOrSecret) (string, error) {
	return v.Value, nil
}

func TestParseSkipList(t *testing.T) {
	tests := []struct {
		name       string
		annotation string
		want       map[string]bool
	}{
		{name: "empty runs everything", annotation: "", want: map[string]bool{}},
		{name: "single check", annotation: ExternalMysqlCheck, want: map[string]bool{ExternalMysqlCheck: true}},
		{name: "trims whitespace and drops empty entries", annotation: " externalMysqlCheck , other ,,", want: map[string]bool{ExternalMysqlCheck: true, "other": true}},
		{
			name:       "retired ClickHouse name skips every replacement variant",
			annotation: ExternalClickHouseCheck,
			want: map[string]bool{
				ExternalClickHouseCheck:                       true,
				ExternalClickHouseNonReplicatedCheck:          true,
				ExternalClickHouseReplicatedCheck:             true,
				ExternalClickHouseNonReplicatedInClusterCheck: true,
				ExternalClickHouseReplicatedInClusterCheck:    true,
			},
		},
		{
			name:       "retired object-store name skips every replacement variant",
			annotation: ExternalObjectStoreCheck,
			want: map[string]bool{
				ExternalObjectStoreCheck:               true,
				ExternalObjectStoreS3Check:             true,
				ExternalObjectStoreGCSCheck:            true,
				ExternalObjectStoreAzureCheck:          true,
				ExternalObjectStoreS3InClusterCheck:    true,
				ExternalObjectStoreGCSInClusterCheck:   true,
				ExternalObjectStoreAzureInClusterCheck: true,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ParseSkipList(tt.annotation); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("ParseSkipList(%q) = %v, want %v", tt.annotation, got, tt.want)
			}
		})
	}
}

func TestRegistryConsistency(t *testing.T) {
	for name, check := range Checks {
		if check.Name != name {
			t.Errorf("Checks[%q].Name = %q", name, check.Name)
		}
		if check.CRField == "" {
			t.Errorf("Checks[%q].CRField is empty", name)
		}
		if check.NewSpec == nil || check.Run == nil {
			t.Errorf("Checks[%q] is missing NewSpec or Run", name)
		}
		if check.Variant != nil {
			if check.Variant.Group == "" {
				t.Errorf("Checks[%q].Variant.Group is empty", name)
			}
			if check.Variant.Name == "" {
				t.Errorf("Checks[%q].Variant.Name is empty", name)
			}
		}
		switch check.Type {
		case TypeStatic, TypeCluster, TypeConnection:
		default:
			t.Errorf("Checks[%q].Type = %q, want a known CheckType", name, check.Type)
		}
		if len(check.ResourceReqs) == 0 {
			t.Errorf("Checks[%q].ResourceReqs is empty", name)
		}
		for _, req := range check.ResourceReqs {
			switch req {
			case ReqReadOnly, ReqReadWrite, ReqAuthorizationReview, ReqResourceCreate:
			default:
				t.Errorf("Checks[%q] has unknown ResourceReq %q", name, req)
			}
		}
		if check.Requires(ReqReadOnly) && (check.Requires(ReqReadWrite) ||
			check.Requires(ReqAuthorizationReview) || check.Requires(ReqResourceCreate)) {
			t.Errorf("Checks[%q] is readOnly but also declares %v", name, check.ResourceReqs)
		}
	}
}

func TestExternalMysqlCheckTags(t *testing.T) {
	check := Checks[ExternalMysqlCheck]
	if check.Type != TypeConnection {
		t.Errorf("Type = %q, want %q", check.Type, TypeConnection)
	}
	if !reflect.DeepEqual(check.ResourceReqs, []ResourceReq{ReqReadOnly}) {
		t.Errorf("ResourceReqs = %v, want [%s]", check.ResourceReqs, ReqReadOnly)
	}
}

func TestCheckRejectsWrongSpecType(t *testing.T) {
	result := Checks[ExternalMysqlCheck].Run(context.Background(), &apiv2.RedisConnection{}, Env{Resolve: literalResolver})
	if result.Outcome != OutcomeUnknown {
		t.Fatalf("Outcome = %q, want %q", result.Outcome, OutcomeUnknown)
	}
}

func TestRunExternalMysqlCheck_MissingHost(t *testing.T) {
	result := RunExternalMysqlCheck(context.Background(), &apiv2.MysqlConnection{}, Env{Resolve: literalResolver})
	if result.Outcome != OutcomeFail {
		t.Fatalf("Outcome = %q, want %q", result.Outcome, OutcomeFail)
	}
}

func TestRunExternalMysqlCheck_MissingPort(t *testing.T) {
	conn := &apiv2.MysqlConnection{Host: apiv2.ValueOrSecret{Value: "db.example.com"}}
	result := RunExternalMysqlCheck(context.Background(), conn, Env{Resolve: literalResolver})
	if result.Outcome != OutcomeFail {
		t.Fatalf("Outcome = %q, want %q", result.Outcome, OutcomeFail)
	}
}

func TestRunExternalMysqlCheck_MissingDatabase(t *testing.T) {
	conn := &apiv2.MysqlConnection{
		Host: apiv2.ValueOrSecret{Value: "db.example.com"},
		Port: apiv2.ValueOrSecret{Value: "3306"},
	}
	result := RunExternalMysqlCheck(context.Background(), conn, Env{Resolve: literalResolver})
	if result.Outcome != OutcomeFail || result.Message != "database is required" {
		t.Fatalf("Result = %+v, want database-required failure", result)
	}
}

func TestRunExternalMysqlCheck_ResolveError(t *testing.T) {
	failing := func(context.Context, apiv2.ValueOrSecret) (string, error) {
		return "", errors.New("secret not found")
	}
	result := RunExternalMysqlCheck(context.Background(), &apiv2.MysqlConnection{}, Env{Resolve: failing})
	if result.Outcome != OutcomeUnknown {
		t.Fatalf("Outcome = %q, want %q", result.Outcome, OutcomeUnknown)
	}
}

func TestRunExternalMysqlCheck_Unreachable(t *testing.T) {
	// Grab a free port then release it so the dial is refused immediately.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(l.Addr().String())
	_ = l.Close()

	conn := &apiv2.MysqlConnection{
		Host:     apiv2.ValueOrSecret{Value: "127.0.0.1"},
		Port:     apiv2.ValueOrSecret{Value: port},
		Database: apiv2.ValueOrSecret{Value: "wandb"},
		Username: apiv2.ValueOrSecret{Value: "wandb"},
		Password: apiv2.ValueOrSecret{Value: "secret"},
	}
	result := Checks[ExternalMysqlCheck].Run(context.Background(), conn, Env{Resolve: literalResolver})
	if result.Outcome != OutcomeFail {
		t.Fatalf("Outcome = %q, want %q", result.Outcome, OutcomeFail)
	}
	if result.Check != ExternalMysqlCheck {
		t.Errorf("Check = %q, want %q", result.Check, ExternalMysqlCheck)
	}
}

func TestMysqlTLSConfig(t *testing.T) {
	tests := []struct {
		name                string
		mode, ca, cert, key string
		wantNil, wantErr    bool
	}{
		{name: "no certificate material leaves tls to the driver", mode: "true", wantNil: true},
		{name: "tls disabled ignores certificate material", mode: "false", ca: "not-pem", wantNil: true},
		{name: "invalid CA", ca: "not-pem", wantErr: true},
		{name: "invalid client key pair", cert: "not-pem", key: "not-pem", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := mysqlTLSConfig("db.example.com", tt.mode, tt.ca, tt.cert, tt.key)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && (cfg == nil) != tt.wantNil {
				t.Fatalf("cfg = %v, wantNil %v", cfg, tt.wantNil)
			}
		})
	}
}

func TestRunExternalMysqlCheck_InvalidCA(t *testing.T) {
	conn := &apiv2.MysqlConnection{
		Host:     apiv2.ValueOrSecret{Value: "db.example.com"},
		Port:     apiv2.ValueOrSecret{Value: "3306"},
		Database: apiv2.ValueOrSecret{Value: "wandb"},
		SslCa:    apiv2.ValueOrSecret{Value: "not-pem"},
	}
	result := RunExternalMysqlCheck(context.Background(), conn, Env{Resolve: literalResolver})
	if result.Outcome != OutcomeFail {
		t.Fatalf("Outcome = %q, want %q", result.Outcome, OutcomeFail)
	}
}

func TestRedact(t *testing.T) {
	if got := redact("auth failed for hunter2", "hunter2"); got != "auth failed for ***" {
		t.Errorf("redact = %q", got)
	}
	if got := redact("auth failed", ""); got != "auth failed" {
		t.Errorf("redact with empty secret = %q", got)
	}
	if got := redact(
		"query clickhouse-http.internal over http",
		"http",
		"clickhouse-http.internal",
	); got != "query *** over ***" {
		t.Errorf("redact with overlapping secrets = %q", got)
	}
}
