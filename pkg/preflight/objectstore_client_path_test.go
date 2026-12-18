package preflight

import (
	"context"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
)

func TestRunObjectStoreClientPathCheck(t *testing.T) {
	literal := func(value string) apiv2.ValueOrSecret { return apiv2.LiteralValue(value) }
	external := func(provider, endpoint, tls string) apiv2.ObjectStoreSpec {
		return apiv2.ObjectStoreSpec{ExternalObjectStore: &apiv2.ObjectStoreConnection{
			Provider: literal(provider), Endpoint: literal(endpoint), TlsEnabled: literal(tls),
		}}
	}

	tests := []struct {
		name     string
		spec     apiv2.WeightsAndBiasesSpec
		want     Outcome
		contains []string
		excludes []string
	}{
		{name: "no object store", want: OutcomeSkipped, contains: []string{"no object store"}},
		{
			name: "bucket proxy makes managed client path usable",
			spec: apiv2.WeightsAndBiasesSpec{
				Wandb:       apiv2.WandbAppSpec{BucketProxy: true},
				ObjectStore: map[string]apiv2.ObjectStoreSpec{"default": {ManagedObjectStore: &apiv2.ManagedObjectStoreSpec{}}},
			},
			want: OutcomePass, contains: []string{"bucketProxy routes client traffic"}, excludes: []string{"warning:"},
		},
		{
			name: "managed direct endpoint warns",
			spec: apiv2.WeightsAndBiasesSpec{ObjectStore: map[string]apiv2.ObjectStoreSpec{
				"default": {ManagedObjectStore: &apiv2.ManagedObjectStoreSpec{}},
			}},
			want: OutcomePass, contains: []string{"managed", "in-cluster endpoint", "enable spec.wandb.bucketProxy", "active network probe"},
		},
		{
			name: "native S3 is locally consistent",
			spec: apiv2.WeightsAndBiasesSpec{Wandb: apiv2.WandbAppSpec{Hostname: "https://wandb.example.com"}, ObjectStore: map[string]apiv2.ObjectStoreSpec{
				"default": external("s3", "", ""),
			}},
			want: OutcomePass, contains: []string{"checked the local client-path", "active network probe"}, excludes: []string{"warning:"},
		},
		{
			name: "cluster-local HTTP S3 endpoint warns",
			spec: apiv2.WeightsAndBiasesSpec{Wandb: apiv2.WandbAppSpec{Hostname: "https://wandb.example.com"}, ObjectStore: map[string]apiv2.ObjectStoreSpec{
				"default": external("s3", "minio.storage.svc:9000", "false"),
			}},
			want: OutcomePass, contains: []string{"cluster-local or private", "mixed-content", "bucketProxy"},
		},
		{
			name: "scheme and TLS mismatch warns",
			spec: apiv2.WeightsAndBiasesSpec{ObjectStore: map[string]apiv2.ObjectStoreSpec{
				"default": external("s3", "https://minio.example.com", "false"),
			}},
			want: OutcomePass, contains: []string{"conflicts with tlsEnabled=false"},
		},
		{
			name: "secret endpoint cannot be evaluated locally",
			spec: apiv2.WeightsAndBiasesSpec{ObjectStore: map[string]apiv2.ObjectStoreSpec{
				"default": {ExternalObjectStore: &apiv2.ObjectStoreConnection{
					Provider: literal("s3"), Endpoint: *secretRef("object-store", "endpoint"),
				}},
			}},
			want: OutcomePass, contains: []string{"endpoint comes from a Secret"},
		},
		{
			name: "GCS uses its public HTTPS client endpoint",
			spec: apiv2.WeightsAndBiasesSpec{ObjectStore: map[string]apiv2.ObjectStoreSpec{
				"default": external("gcs", "", ""),
			}},
			want: OutcomePass, excludes: []string{"warning:"}, contains: []string{"active network probe"},
		},
		{
			name: "unsupported provider warns",
			spec: apiv2.WeightsAndBiasesSpec{ObjectStore: map[string]apiv2.ObjectStoreSpec{
				"default": external("swift", "objects.example.com", "true"),
			}},
			want: OutcomePass, contains: []string{"provider \"swift\" is unsupported"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := RunObjectStoreClientPathCheck(context.Background(), &tt.spec, Env{})
			if got.Outcome != tt.want {
				t.Fatalf("outcome = %s, want %s; message: %s", got.Outcome, tt.want, got.Message)
			}
			for _, expected := range tt.contains {
				if !strings.Contains(got.Message, expected) {
					t.Errorf("message %q does not contain %q", got.Message, expected)
				}
			}
			for _, excluded := range tt.excludes {
				if strings.Contains(got.Message, excluded) {
					t.Errorf("message %q unexpectedly contains %q", got.Message, excluded)
				}
			}
		})
	}
}

func TestIsPrivateClientHost(t *testing.T) {
	for _, host := range []string{"minio", "minio.storage.svc", "minio.storage.svc.cluster.local", "localhost", "127.0.0.1", "10.0.0.5", "fd00::1"} {
		if !isPrivateClientHost(host) {
			t.Errorf("isPrivateClientHost(%q) = false, want true", host)
		}
	}
	for _, host := range []string{"s3.us-east-1.amazonaws.com", "storage.googleapis.com", "minio.example.com"} {
		if isPrivateClientHost(host) {
			t.Errorf("isPrivateClientHost(%q) = true, want false", host)
		}
	}
}
