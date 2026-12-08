package preflight

import (
	"context"
	"errors"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/pkg/wandb/manifest"
	"oras.land/oras-go/v2/errdef"
	orasauth "oras.land/oras-go/v2/registry/remote/auth"
)

func TestRunReleaseCompatibilityCheck(t *testing.T) {
	originalResolver := resolveOperatorChartVersion
	t.Cleanup(func() { resolveOperatorChartVersion = originalResolver })

	tests := []struct {
		name        string
		server      string
		env         Env
		resolveErr  error
		want        Outcome
		contains    string
		wantResolve bool
		wantVersion string
	}{
		{name: "missing operator metadata skips", server: "0.86.0", want: OutcomeSkipped, contains: "no operator chart"},
		{name: "old server fails", server: "0.79.9", want: OutcomeFail, contains: "below the supported minimum"},
		{name: "unparseable server fails", server: "stable", want: OutcomeFail, contains: "not semver"},
		{name: "operator version supplies chart version", server: "0.86.0", env: Env{OperatorVersion: "v2.0.0-beta.11"}, want: OutcomePass, contains: "Watchtower is bundled", wantResolve: true, wantVersion: "2.0.0-beta.11"},
		{name: "all local versions are compatible", server: "v0.86.0", env: Env{OperatorVersion: "2.0.0-beta.11", OperatorChartVersion: "v2.0.0-beta.11", WSMVersion: "v2.1.0"}, want: OutcomePass, contains: "wsm 2.1.0", wantResolve: true, wantVersion: "2.0.0-beta.11"},
		{name: "old wsm fails", server: "0.86.0", env: Env{OperatorChartVersion: "2.0.0-beta.11", WSMVersion: "1.1.7"}, want: OutcomeFail, contains: "major versions must match"},
		{name: "operator and chart mismatch fails", server: "0.86.0", env: Env{OperatorVersion: "2.0.0-beta.10", OperatorChartVersion: "2.0.0-beta.11"}, want: OutcomeFail, contains: "does not match"},
		{name: "unsupported chart major fails", server: "0.86.0", env: Env{OperatorChartVersion: "1.22.0"}, want: OutcomeFail, contains: "requires an operator 2.x chart"},
		{name: "missing chart fails", server: "0.86.0", env: Env{OperatorChartVersion: "2.0.0-beta.11"}, resolveErr: errdef.ErrNotFound, want: OutcomeFail, contains: "not published", wantResolve: true, wantVersion: "2.0.0-beta.11"},
		{name: "registry error is unknown", server: "0.86.0", env: Env{OperatorChartVersion: "2.0.0-beta.11"}, resolveErr: errors.New("registry unavailable"), want: OutcomeUnknown, contains: "registry unavailable", wantResolve: true, wantVersion: "2.0.0-beta.11"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			called := false
			resolveOperatorChartVersion = func(_ context.Context, repository, version string, _ *manifest.RegistryAuth) error {
				called = true
				if repository != defaultOperatorChartRepository {
					t.Errorf("repository = %q, want %q", repository, defaultOperatorChartRepository)
				}
				if version != tt.wantVersion {
					t.Errorf("version = %q, want %q", version, tt.wantVersion)
				}
				return tt.resolveErr
			}

			spec := &apiv2.WeightsAndBiasesSpec{Wandb: apiv2.WandbAppSpec{Version: tt.server}}
			got := RunReleaseCompatibilityCheck(context.Background(), spec, tt.env)
			if got.Outcome != tt.want || !strings.Contains(got.Message, tt.contains) {
				t.Errorf("got %s %q, want %s containing %q", got.Outcome, got.Message, tt.want, tt.contains)
			}
			if called != tt.wantResolve {
				t.Errorf("chart resolver called = %v, want %v", called, tt.wantResolve)
			}
		})
	}
}

func TestReleaseCompatibilityRegistryTags(t *testing.T) {
	release := Checks[ReleaseCompatibilityCheck]
	if release.Type != TypeConnection || release.CRField != "spec" || !release.Requires(ReqReadOnly) {
		t.Fatalf("releaseCompatibilityCheck registry entry = %+v", release)
	}
	clientPath := Checks[ObjectStoreClientPathCheck]
	if clientPath.Type != TypeStatic || clientPath.CRField != "spec" || !clientPath.Requires(ReqReadOnly) {
		t.Fatalf("objectStoreClientPathCheck registry entry = %+v", clientPath)
	}
}

func TestEffectiveOperatorChartRepository(t *testing.T) {
	spec := &apiv2.WeightsAndBiasesSpec{}
	if got := effectiveOperatorChartRepository(spec, Env{}); got != defaultOperatorChartRepository {
		t.Errorf("default repository = %q, want %q", got, defaultOperatorChartRepository)
	}
	spec.Global.ImageRegistry = "registry.example.com/tenant/"
	if got := effectiveOperatorChartRepository(spec, Env{}); got != "oci://registry.example.com/tenant/wandb/charts/operator" {
		t.Errorf("mirror repository = %q", got)
	}
	if got := effectiveOperatorChartRepository(spec, Env{OperatorChartRepository: "oci://charts.example.com/operator"}); got != "oci://charts.example.com/operator" {
		t.Errorf("explicit repository = %q", got)
	}
}

func TestRunReleaseCompatibilityCheckUsesChartPlainHTTP(t *testing.T) {
	originalResolver := resolveOperatorChartVersion
	t.Cleanup(func() { resolveOperatorChartVersion = originalResolver })

	manifestAuth := &manifest.RegistryAuth{PlainHTTP: false}
	var chartAuth *manifest.RegistryAuth
	resolveOperatorChartVersion = func(_ context.Context, _, _ string, auth *manifest.RegistryAuth) error {
		chartAuth = auth
		return nil
	}

	spec := &apiv2.WeightsAndBiasesSpec{Wandb: apiv2.WandbAppSpec{Version: "0.86.0"}}
	result := RunReleaseCompatibilityCheck(context.Background(), spec, Env{
		OperatorChartVersion:   "2.0.0-beta.11",
		OperatorChartPlainHTTP: true,
		RegistryAuth:           manifestAuth,
	})
	if result.Outcome != OutcomePass {
		t.Fatalf("result = %s %q, want pass", result.Outcome, result.Message)
	}
	if chartAuth == nil || !chartAuth.PlainHTTP {
		t.Fatalf("chart auth = %#v, want plain HTTP enabled", chartAuth)
	}
	if manifestAuth.PlainHTTP {
		t.Error("manifest registry transport was mutated")
	}
}

func TestOperatorChartRegistryAuthUsesIndependentTransport(t *testing.T) {
	credentialCalls := 0
	manifestAuth := &manifest.RegistryAuth{
		PlainHTTP: true,
		Credential: func(context.Context, string) (orasauth.Credential, error) {
			credentialCalls++
			return orasauth.Credential{Username: "user", Password: "password"}, nil
		},
	}

	chartAuth := operatorChartRegistryAuth(Env{RegistryAuth: manifestAuth})
	if chartAuth == manifestAuth {
		t.Fatal("operatorChartRegistryAuth returned the manifest auth pointer; want an independent copy")
	}
	if chartAuth.PlainHTTP {
		t.Error("chart PlainHTTP = true, want false when only the manifest registry enables plain HTTP")
	}
	if !manifestAuth.PlainHTTP {
		t.Error("manifest auth was mutated")
	}
	if _, err := chartAuth.Credential(context.Background(), "registry.example.com"); err != nil {
		t.Fatalf("chart credential lookup failed: %v", err)
	}
	if credentialCalls != 1 {
		t.Errorf("credential calls = %d, want 1", credentialCalls)
	}

	manifestAuth.PlainHTTP = false
	chartAuth = operatorChartRegistryAuth(Env{
		RegistryAuth:           manifestAuth,
		OperatorChartPlainHTTP: true,
	})
	if !chartAuth.PlainHTTP {
		t.Error("chart PlainHTTP = false, want true when explicitly enabled")
	}
	if manifestAuth.PlainHTTP {
		t.Error("enabling chart plain HTTP mutated the manifest registry transport")
	}

	chartAuth = operatorChartRegistryAuth(Env{OperatorChartPlainHTTP: true})
	if chartAuth == nil || !chartAuth.PlainHTTP {
		t.Fatalf("chart auth = %#v, want plain HTTP auth without manifest credentials", chartAuth)
	}
	if chartAuth.Credential != nil {
		t.Error("chart credential unexpectedly configured")
	}
}
