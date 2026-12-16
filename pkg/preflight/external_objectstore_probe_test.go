package preflight

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
)

func TestExternalObjectStoreVariantsResolveProviderBeforeSelecting(t *testing.T) {
	conn := &apiv2.ObjectStoreConnection{
		Provider: apiv2.ValueFromSecret("object-store", "provider", false),
	}
	resolve := func(_ context.Context, value apiv2.ValueOrSecret) (string, error) {
		if ref := value.SecretKeyRef(); ref != nil && ref.Key == "provider" {
			return string(apiv2.ObjectStoreProviderGCS), nil
		}
		return value.Value, nil
	}
	env := Env{Resolve: resolve}

	if got := RunExternalObjectStoreS3Check(context.Background(), conn, env); got.Outcome != OutcomeSkipped {
		t.Errorf("S3 result = %s %q, want skipped", got.Outcome, got.Message)
	}
	if got := RunExternalObjectStoreAzureCheck(context.Background(), conn, env); got.Outcome != OutcomeSkipped {
		t.Errorf("Azure result = %s %q, want skipped", got.Outcome, got.Message)
	}
	if got := RunExternalObjectStoreGCSCheck(context.Background(), conn, env); got.Outcome != OutcomeFail || got.Message != "bucket is required" {
		t.Errorf("GCS result = %s %q, want selected bucket-required failure", got.Outcome, got.Message)
	}
}

func TestExternalObjectStoreVariantProviderDefaultsAndValidation(t *testing.T) {
	empty := &apiv2.ObjectStoreConnection{}
	env := Env{Resolve: literalResolver}
	if got := RunExternalObjectStoreS3Check(context.Background(), empty, env); got.Outcome != OutcomeFail || got.Message != "bucket is required" {
		t.Errorf("default provider result = %s %q, want selected S3 bucket-required failure", got.Outcome, got.Message)
	}
	if got := RunExternalObjectStoreGCSCheck(context.Background(), empty, env); got.Outcome != OutcomeSkipped {
		t.Errorf("default provider GCS result = %s %q, want skipped", got.Outcome, got.Message)
	}

	unknown := &apiv2.ObjectStoreConnection{Provider: apiv2.ValueOrSecret{Value: "swift"}}
	if got := RunExternalObjectStoreS3Check(context.Background(), unknown, env); got.Outcome != OutcomeFail ||
		!strings.Contains(got.Message, "unsupported provider") {
		t.Errorf("unknown provider result = %s %q, want one deterministic failure", got.Outcome, got.Message)
	}
	if got := RunExternalObjectStoreAzureCheck(context.Background(), unknown, env); got.Outcome != OutcomeSkipped {
		t.Errorf("unknown provider Azure result = %s %q, want skipped", got.Outcome, got.Message)
	}
}

func TestExternalObjectStoreRegistryVariants(t *testing.T) {
	tests := []struct {
		name    string
		variant VariantName
	}{
		{ExternalObjectStoreS3Check, VariantObjectStoreExternalS3},
		{ExternalObjectStoreGCSCheck, VariantObjectStoreExternalGCS},
		{ExternalObjectStoreAzureCheck, VariantObjectStoreExternalAzure},
	}
	for _, tt := range tests {
		check := Checks[tt.name]
		if check.Variant == nil || check.Variant.Group != VariantGroupObjectStoreBackend || check.Variant.Name != tt.variant {
			t.Errorf("%s variant = %#v, want %s/%s", tt.name, check.Variant, VariantGroupObjectStoreBackend, tt.variant)
		}
		if !check.Requires(ReqReadWrite) {
			t.Errorf("%s requirements = %v, want %s", tt.name, check.ResourceReqs, ReqReadWrite)
		}
	}
}

func TestExternalObjectStoreS3WriteReadDeleteProbe(t *testing.T) {
	objects := map[string][]byte{}
	var methods []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method)
		if r.Header.Get("Authorization") == "" || r.Header.Get("X-Amz-Content-Sha256") == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodHead && r.URL.Path == "/wandb":
			w.Header().Set("X-Amz-Bucket-Region", "us-east-1")
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/wandb/runs/.wandb-preflight/"):
			objects[r.URL.Path], _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet:
			body, ok := objects[r.URL.Path]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write(body)
		case r.Method == http.MethodDelete:
			if got := r.URL.Query().Get("versionId"); got != "" {
				t.Errorf("unversioned delete included versionId %q", got)
			}
			delete(objects, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	conn := s3ProbeConnection(srv.URL)
	result := RunExternalObjectStoreS3Check(context.Background(), conn, Env{
		Resolve: literalResolver, ObjectStoreWriteProbe: true,
	})
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "write/read/delete probe succeeded") {
		t.Fatalf("result = %s %q, want probe pass", result.Outcome, result.Message)
	}
	if got, want := strings.Join(methods, ","), "HEAD,PUT,GET,DELETE"; got != want {
		t.Errorf("methods = %s, want %s", got, want)
	}
	if len(objects) != 0 {
		t.Errorf("probe left objects behind: %v", objects)
	}
}

func TestExternalObjectStoreS3WriteProbeDeletesCreatedVersion(t *testing.T) {
	const versionID = "preflight-version-1"
	objects := map[string][]byte{}
	deletedVersion := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" || r.Header.Get("X-Amz-Content-Sha256") == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodHead && r.URL.Path == "/wandb":
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/wandb/runs/.wandb-preflight/"):
			objects[r.URL.Path], _ = io.ReadAll(r.Body)
			w.Header().Set("X-Amz-Version-Id", versionID)
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet:
			body, ok := objects[r.URL.Path]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write(body)
		case r.Method == http.MethodDelete:
			deletedVersion = r.URL.Query().Get("versionId")
			if deletedVersion != versionID {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			delete(objects, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	result := RunExternalObjectStoreS3Check(context.Background(), s3ProbeConnection(srv.URL), Env{
		Resolve: literalResolver, ObjectStoreWriteProbe: true,
	})
	if result.Outcome != OutcomePass {
		t.Fatalf("result = %s %q, want probe pass", result.Outcome, result.Message)
	}
	if deletedVersion != versionID {
		t.Errorf("deleted version = %q, want %q", deletedVersion, versionID)
	}
	if len(objects) != 0 {
		t.Errorf("probe left objects behind: %v", objects)
	}
}

func TestExternalObjectStoreProbeIsDisabledByDefault(t *testing.T) {
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Method != http.MethodHead {
			t.Errorf("unexpected method %s with probe disabled", r.Method)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	result := RunExternalObjectStoreS3Check(context.Background(), s3ProbeConnection(srv.URL), Env{Resolve: literalResolver})
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "probe disabled") {
		t.Fatalf("result = %s %q, want read-only pass", result.Outcome, result.Message)
	}
	if requests != 1 {
		t.Fatalf("requests = %d, want only HeadBucket", requests)
	}
}

func TestExternalObjectStoreS3UsesPathStyleForDottedAWSBucket(t *testing.T) {
	originalClient := preflightHTTPClient
	var requestedURL *url.URL
	preflightHTTPClient = &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		requestedURL = request.URL
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader("")),
		}, nil
	})}
	t.Cleanup(func() { preflightHTTPClient = originalClient })

	conn := &apiv2.ObjectStoreConnection{
		Provider:       apiv2.LiteralValue(string(apiv2.ObjectStoreProviderS3)),
		AccessKey:      apiv2.LiteralValue("access"),
		SecretKey:      apiv2.LiteralValue("secret"),
		Bucket:         apiv2.LiteralValue("wandb.artifacts"),
		Region:         apiv2.LiteralValue("us-east-1"),
		ForcePathStyle: apiv2.LiteralValue("false"),
	}
	result := RunExternalObjectStoreS3Check(context.Background(), conn, Env{Resolve: literalResolver})
	if result.Outcome != OutcomePass {
		t.Fatalf("result = %#v, want dotted AWS bucket probe to pass", result)
	}
	if requestedURL == nil || requestedURL.Host != "s3.us-east-1.amazonaws.com" ||
		requestedURL.Path != "/wandb.artifacts" {
		t.Fatalf("requested URL = %v, want path-style AWS URL", requestedURL)
	}
}

func s3ProbeConnection(endpoint string) *apiv2.ObjectStoreConnection {
	return &apiv2.ObjectStoreConnection{
		Provider:       apiv2.ValueOrSecret{Value: string(apiv2.ObjectStoreProviderS3)},
		Endpoint:       apiv2.ValueOrSecret{Value: endpoint},
		AccessKey:      apiv2.ValueOrSecret{Value: "access"},
		SecretKey:      apiv2.ValueOrSecret{Value: "secret"},
		Bucket:         apiv2.ValueOrSecret{Value: "wandb"},
		Path:           apiv2.ValueOrSecret{Value: "runs"},
		Region:         apiv2.ValueOrSecret{Value: "us-east-1"},
		ForcePathStyle: apiv2.ValueOrSecret{Value: "true"},
	}
}

func TestExternalObjectStoreGCSWriteReadDeleteProbe(t *testing.T) {
	keyPEM := testRSAKeyPEM(t)
	objects := map[string][]byte{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"access_token":"tok","token_type":"Bearer","expires_in":3600}`)
		case r.Header.Get("Authorization") != "Bearer tok":
			w.WriteHeader(http.StatusUnauthorized)
		case r.Method == http.MethodGet && r.URL.Path == "/storage/v1/b/wandb/o" && r.URL.Query().Get("alt") == "":
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && r.URL.Path == "/upload/storage/v1/b/wandb/o":
			name := r.URL.Query().Get("name")
			objects[name], _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusOK)
		case strings.HasPrefix(r.URL.Path, "/storage/v1/b/wandb/o/"):
			name, _ := url.PathUnescape(strings.TrimPrefix(r.URL.EscapedPath(), "/storage/v1/b/wandb/o/"))
			switch r.Method {
			case http.MethodGet:
				body, ok := objects[name]
				if !ok {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				_, _ = w.Write(body)
			case http.MethodDelete:
				delete(objects, name)
				w.WriteHeader(http.StatusNoContent)
			}
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	origToken, origStorage := gcsTokenURL, gcsStorageURL
	gcsTokenURL, gcsStorageURL = srv.URL+"/token", srv.URL
	defer func() { gcsTokenURL, gcsStorageURL = origToken, origStorage }()

	conn := &apiv2.ObjectStoreConnection{
		Provider:  apiv2.ValueOrSecret{Value: string(apiv2.ObjectStoreProviderGCS)},
		AccessKey: apiv2.ValueOrSecret{Value: "wandb@project.iam.gserviceaccount.com"},
		SecretKey: apiv2.ValueOrSecret{Value: keyPEM},
		Bucket:    apiv2.ValueOrSecret{Value: "wandb/base"},
		Path:      apiv2.ValueOrSecret{Value: "runs"},
	}
	result := RunExternalObjectStoreGCSCheck(context.Background(), conn, Env{
		Resolve: literalResolver, ObjectStoreWriteProbe: true,
	})
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "write/read/delete probe succeeded") {
		t.Fatalf("result = %s %q, want probe pass", result.Outcome, result.Message)
	}
	if len(objects) != 0 {
		t.Errorf("probe left objects behind: %v", objects)
	}
}

func TestExternalObjectStoreAzureWriteReadDeleteProbe(t *testing.T) {
	accountKey := []byte("0123456789abcdef0123456789abcdef")
	objects := map[string][]byte{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mac := hmac.New(sha256.New, accountKey)
		_, _ = mac.Write([]byte(azureStringToSign(r, "acct")))
		wantAuth := "SharedKey acct:" + base64.StdEncoding.EncodeToString(mac.Sum(nil))
		if r.Header.Get("Authorization") != wantAuth {
			w.Header().Set("X-Ms-Error-Code", "AuthenticationFailed")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch {
		case r.Method == http.MethodHead && r.URL.Path == "/wandb" && r.URL.Query().Get("restype") == "container":
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/wandb/base/runs/.wandb-preflight/"):
			objects[r.URL.Path], _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodGet:
			body, ok := objects[r.URL.Path]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write(body)
		case r.Method == http.MethodDelete:
			delete(objects, r.URL.Path)
			w.WriteHeader(http.StatusAccepted)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	orig := azureBlobURL
	azureBlobURL = func(_, container, prefix string) string {
		base := srv.URL + "/" + container
		if prefix != "" {
			base += "/" + prefix
		}
		return base
	}
	defer func() { azureBlobURL = orig }()

	conn := &apiv2.ObjectStoreConnection{
		Provider:  apiv2.ValueOrSecret{Value: string(apiv2.ObjectStoreProviderAzure)},
		AccessKey: apiv2.ValueOrSecret{Value: "acct"},
		SecretKey: apiv2.ValueOrSecret{Value: base64.StdEncoding.EncodeToString(accountKey)},
		Bucket:    apiv2.ValueOrSecret{Value: "wandb/base"},
		Path:      apiv2.ValueOrSecret{Value: "runs"},
	}
	result := RunExternalObjectStoreAzureCheck(context.Background(), conn, Env{
		Resolve: literalResolver, ObjectStoreWriteProbe: true,
	})
	if result.Outcome != OutcomePass || !strings.Contains(result.Message, "write/read/delete probe succeeded") {
		t.Fatalf("result = %s %q, want probe pass", result.Outcome, result.Message)
	}
	if len(objects) != 0 {
		t.Errorf("probe left objects behind: %v", objects)
	}
}

func TestObjectStoreProbeReportsCleanupFailure(t *testing.T) {
	result := objectStoreProbeResult(ExternalObjectStoreS3Check, "prefix/probe", "", "delete returned HTTP 403")
	if result.Outcome != OutcomeFail || !strings.Contains(result.Message, "may remain") ||
		!strings.Contains(result.Message, "prefix/probe") {
		t.Fatalf("result = %s %q, want cleanup failure with recoverable object key", result.Outcome, result.Message)
	}
}
