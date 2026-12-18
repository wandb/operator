package preflight

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	apiv2 "github.com/wandb/operator/api/v2"
	osconn "github.com/wandb/operator/internal/controller/infra/objectstore"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/jwt"
)

const (
	externalObjectStoreTimeout      = 10 * time.Second
	externalObjectStoreProbeTimeout = 30 * time.Second
	// SHA-256 of an empty body, which SigV4 signs for a HEAD request.
	emptyPayloadSHA256  = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	azureStorageVersion = "2021-08-06"
)

var (
	gcsTokenURL   = "https://oauth2.googleapis.com/token"
	gcsStorageURL = "https://storage.googleapis.com"
	azureBlobURL  = osconn.AzureBlobURI
)

func objectStoreVariantCheck(
	name string,
	variantName VariantName,
	run func(context.Context, *apiv2.ObjectStoreConnection, Env) Result,
) Check {
	check := typedCheck(name, "spec.objectStore.*.externalObjectStore",
		TypeConnection, []ResourceReq{ReqReadWrite}, run)
	check.Variant = &CheckVariant{Group: VariantGroupObjectStoreBackend, Name: variantName}
	return check
}

func RunExternalObjectStoreS3Check(ctx context.Context, conn *apiv2.ObjectStoreConnection, env Env) Result {
	return runExternalObjectStoreVariant(ctx, conn, env, ExternalObjectStoreS3Check, apiv2.ObjectStoreProviderS3)
}

func RunExternalObjectStoreGCSCheck(ctx context.Context, conn *apiv2.ObjectStoreConnection, env Env) Result {
	return runExternalObjectStoreVariant(ctx, conn, env, ExternalObjectStoreGCSCheck, apiv2.ObjectStoreProviderGCS)
}

func RunExternalObjectStoreAzureCheck(ctx context.Context, conn *apiv2.ObjectStoreConnection, env Env) Result {
	return runExternalObjectStoreVariant(ctx, conn, env, ExternalObjectStoreAzureCheck, apiv2.ObjectStoreProviderAzure)
}

// RunExternalObjectStoreCheck retains the original dispatching API for callers outside the registry.
func RunExternalObjectStoreCheck(ctx context.Context, conn *apiv2.ObjectStoreConnection, env Env) Result {
	provider, err := env.Resolve(ctx, conn.Provider)
	if err != nil {
		return resolveFailure(ExternalObjectStoreCheck, err)
	}
	provider = strings.TrimSpace(provider)
	switch normalizedObjectStoreProvider(provider) {
	case apiv2.ObjectStoreProviderS3: // AWS S3, SeaweedFS, MinIO: any S3-compatible endpoint
		return checkS3Bucket(ctx, conn, env, ExternalObjectStoreCheck)
	case apiv2.ObjectStoreProviderGCS:
		return checkGCSBucket(ctx, conn, env, ExternalObjectStoreCheck)
	case apiv2.ObjectStoreProviderAzure:
		return checkAzureContainer(ctx, conn, env, ExternalObjectStoreCheck)
	default:
		return NewResult(ExternalObjectStoreCheck, OutcomeUnknown,
			fmt.Sprintf("unsupported provider %q", provider))
	}
}

func runExternalObjectStoreVariant(
	ctx context.Context,
	conn *apiv2.ObjectStoreConnection,
	env Env,
	checkName string,
	expected apiv2.ObjectStoreProvider,
) Result {
	provider, err := env.Resolve(ctx, conn.Provider)
	if err != nil {
		return resolveFailure(checkName, err)
	}
	actual := normalizedObjectStoreProvider(provider)
	if !supportedObjectStoreProvider(actual) {
		// Give an unsupported provider one deterministic failure instead of three. The other variants skip.
		if expected == apiv2.ObjectStoreProviderS3 {
			return NewResult(checkName, OutcomeFail,
				fmt.Sprintf("unsupported provider %q; expected s3, gcs, or azure", provider))
		}
		return objectStoreVariantSkipped(checkName, expected)
	}
	if actual != expected {
		return objectStoreVariantSkipped(checkName, expected)
	}

	switch expected {
	case apiv2.ObjectStoreProviderS3:
		return checkS3Bucket(ctx, conn, env, checkName)
	case apiv2.ObjectStoreProviderGCS:
		return checkGCSBucket(ctx, conn, env, checkName)
	case apiv2.ObjectStoreProviderAzure:
		return checkAzureContainer(ctx, conn, env, checkName)
	default:
		return NewResult(checkName, OutcomeUnknown, "object-store variant is not configured")
	}
}

func normalizedObjectStoreProvider(raw string) apiv2.ObjectStoreProvider {
	provider := apiv2.ObjectStoreProvider(strings.TrimSpace(raw))
	if provider == "" {
		return apiv2.ObjectStoreProviderS3
	}
	return provider
}

func supportedObjectStoreProvider(provider apiv2.ObjectStoreProvider) bool {
	return provider == apiv2.ObjectStoreProviderS3 || provider == apiv2.ObjectStoreProviderGCS ||
		provider == apiv2.ObjectStoreProviderAzure
}

func objectStoreVariantSkipped(checkName string, provider apiv2.ObjectStoreProvider) Result {
	variant := map[apiv2.ObjectStoreProvider]VariantName{
		apiv2.ObjectStoreProviderS3:    VariantObjectStoreExternalS3,
		apiv2.ObjectStoreProviderGCS:   VariantObjectStoreExternalGCS,
		apiv2.ObjectStoreProviderAzure: VariantObjectStoreExternalAzure,
	}[provider]
	return NewResult(checkName, OutcomeSkipped,
		fmt.Sprintf("variant %q is not selected for group %q", variant, VariantGroupObjectStoreBackend))
}

func s3BucketURL(endpoint, bucket, region string, pathStyle bool) (string, error) {
	if endpoint == "" {
		endpoint = fmt.Sprintf("https://s3.%s.amazonaws.com", region)
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("endpoint %q is not a valid URL", endpoint)
	}
	if pathStyle {
		u.Path = "/" + bucket
	} else {
		u.Host = bucket + "." + u.Host
		u.Path = "/"
	}
	return u.String(), nil
}

func checkS3Bucket(ctx context.Context, conn *apiv2.ObjectStoreConnection, env Env, checkName string) Result {
	v, err := resolveFields(ctx, env.Resolve, map[string]apiv2.ValueOrSecret{
		"endpoint":       conn.Endpoint,
		"port":           conn.Port,
		"accessKey":      conn.AccessKey,
		"secretKey":      conn.SecretKey,
		"bucket":         conn.Bucket,
		"path":           conn.Path,
		"region":         conn.Region,
		"tlsEnabled":     conn.TlsEnabled,
		"forcePathStyle": conn.ForcePathStyle,
	})
	if err != nil {
		return resolveFailure(checkName, err)
	}
	if v["bucket"] == "" {
		return NewResult(checkName, OutcomeFail, "bucket is required")
	}
	if v["accessKey"] == "" || v["secretKey"] == "" {
		// IAM role / workload identity belongs to the W&B pods, not to whoever runs the check.
		return NewResult(checkName, OutcomeSkipped,
			"no accessKey/secretKey; ambient credentials can only be verified from W&B pods")
	}

	region := v["region"]
	if region == "" {
		region = osconn.DefaultRegion
	}
	// Same addressing and endpoint rules as external/objectstore.WriteState.
	info := osconn.ConnInfo{Endpoint: v["endpoint"], Port: v["port"]}
	if raw := strings.TrimSpace(v["tlsEnabled"]); raw != "" {
		if info.TlsEnabled, err = strconv.ParseBool(raw); err != nil {
			return NewResult(checkName, OutcomeFail,
				fmt.Sprintf("tlsEnabled %q must be true or false", raw))
		}
	}
	pathStyle := osconn.RequiresPathStyle(v["endpoint"])
	if raw := strings.TrimSpace(v["forcePathStyle"]); raw != "" {
		if pathStyle, err = strconv.ParseBool(raw); err != nil {
			return NewResult(checkName, OutcomeFail,
				fmt.Sprintf("forcePathStyle %q must be true or false", raw))
		}
	}
	pathStyle = effectiveS3PathStyle(v["endpoint"], v["bucket"], pathStyle)
	target, err := s3BucketURL(info.EndpointURL(), v["bucket"], region, pathStyle)
	if err != nil {
		return NewResult(checkName, OutcomeFail, err.Error())
	}

	ctx, cancel := context.WithTimeout(ctx, objectStoreCheckTimeout(env))
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, target, nil)
	if err != nil {
		return NewResult(checkName, OutcomeFail, err.Error())
	}
	req.Header.Set("X-Amz-Content-Sha256", emptyPayloadSHA256)
	creds := aws.Credentials{AccessKeyID: v["accessKey"], SecretAccessKey: v["secretKey"]}
	if err := v4.NewSigner().SignHTTP(ctx, creds, req, emptyPayloadSHA256, "s3", region, time.Now()); err != nil {
		return NewResult(checkName, OutcomeUnknown, fmt.Sprintf("sign request: %v", err))
	}

	// preflightHTTPClient doesn't follow redirects: one means the bucket lives elsewhere, and following it would
	// drop the signature.
	resp, err := preflightHTTPClient.Do(req)
	if err != nil {
		var unknownCA x509.UnknownAuthorityError
		if errors.As(err, &unknownCA) {
			// W&B pods may trust this CA even though the operator doesn't, so don't block on it.
			return NewResult(checkName, OutcomeSkipped,
				"endpoint certificate is not trusted here; CAs from spec.global are not applied to this check")
		}
		return NewResult(checkName, OutcomeFail, fmt.Sprintf("cannot reach %s: %v", req.URL.Host, err),
			WithFailureKind(connectFailureKind(err)))
	}
	_ = resp.Body.Close()

	if got := resp.Header.Get("X-Amz-Bucket-Region"); got != "" && got != region {
		return NewResult(checkName, OutcomeFail,
			fmt.Sprintf("bucket %q is in region %q, but region is set to %q", v["bucket"], got, region),
			WithFailureKind(FailureRejected))
	}
	switch resp.StatusCode {
	case http.StatusOK:
		return finishS3ObjectStoreCheck(ctx, env, checkName, v, target, region, creds)
	case http.StatusForbidden:
		return NewResult(checkName, OutcomeFail,
			fmt.Sprintf("access denied to bucket %q; check accessKey/secretKey and the bucket policy", v["bucket"]),
			WithFailureKind(FailureRejected))
	case http.StatusNotFound:
		return NewResult(checkName, OutcomeFail, fmt.Sprintf("bucket %q does not exist", v["bucket"]),
			WithFailureKind(FailureRejected))
	default:
		return NewResult(checkName, OutcomeUnknown,
			fmt.Sprintf("HeadBucket returned HTTP %d", resp.StatusCode))
	}
}

func effectiveS3PathStyle(endpoint, bucket string, configured bool) bool {
	return configured || strings.TrimSpace(endpoint) == "" && strings.Contains(bucket, ".")
}

func checkGCSBucket(ctx context.Context, conn *apiv2.ObjectStoreConnection, env Env, checkName string) Result {
	v, err := resolveFields(ctx, env.Resolve, map[string]apiv2.ValueOrSecret{
		"accessKey": conn.AccessKey,
		"secretKey": conn.SecretKey,
		"bucket":    conn.Bucket,
		"path":      conn.Path,
	})
	if err != nil {
		return resolveFailure(checkName, err)
	}
	// Same split as external/objectstore.buildGCSURL: bucket may carry a prefix.
	bucket, prefix := osconn.SplitBucketPath(v["bucket"])
	prefix = joinKeyPrefix(prefix, v["path"])
	if bucket == "" {
		return NewResult(checkName, OutcomeFail, "bucket is required")
	}
	if v["secretKey"] == "" {
		return NewResult(checkName, OutcomeSkipped,
			"no secretKey; workload identity can only be verified from W&B pods")
	}
	if v["accessKey"] == "" {
		return NewResult(checkName, OutcomeFail,
			"accessKey (service account email) is required with secretKey")
	}

	ctx, cancel := context.WithTimeout(ctx, objectStoreCheckTimeout(env))
	defer cancel()
	// accessKey is the service account email and secretKey its PEM private key, as the app reads them.
	cfg := &jwt.Config{
		Email:      v["accessKey"],
		PrivateKey: []byte(v["secretKey"]),
		Scopes:     []string{gcsStorageScope(env.ObjectStoreWriteProbe)},
		TokenURL:   gcsTokenURL,
	}
	target := fmt.Sprintf("%s/storage/v1/b/%s/o?maxResults=1&prefix=%s", gcsStorageURL, url.PathEscape(bucket),
		url.QueryEscape(prefix))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return NewResult(checkName, OutcomeFail, err.Error())
	}
	client := cfg.Client(context.WithValue(ctx, oauth2.HTTPClient, preflightHTTPClient))
	resp, err := client.Do(req)
	if err != nil {
		var tokenErr *oauth2.RetrieveError
		if errors.As(err, &tokenErr) {
			return NewResult(checkName, OutcomeFail,
				fmt.Sprintf("service account %q cannot get a token: %s", v["accessKey"], gcsTokenError(tokenErr)),
				WithFailureKind(FailureRejected))
		}
		// Also covers a secretKey that isn't a parseable private key; the key never appears in the error.
		return NewResult(checkName, OutcomeFail, fmt.Sprintf("cannot list bucket %q: %v", bucket, err),
			WithFailureKind(connectFailureKind(err)))
	}
	_ = resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
		return finishGCSObjectStoreCheck(ctx, env, checkName, client, bucket, prefix)
	case http.StatusUnauthorized, http.StatusForbidden:
		return NewResult(checkName, OutcomeFail,
			fmt.Sprintf("service account %q cannot list objects in bucket %q; grant it storage.objects.list",
				v["accessKey"], bucket), WithFailureKind(FailureRejected))
	case http.StatusNotFound:
		return NewResult(checkName, OutcomeFail, fmt.Sprintf("bucket %q does not exist", bucket),
			WithFailureKind(FailureRejected))
	default:
		return NewResult(checkName, OutcomeUnknown,
			fmt.Sprintf("list objects returned HTTP %d", resp.StatusCode))
	}
}

func gcsTokenError(err *oauth2.RetrieveError) string {
	var body struct {
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	if json.Unmarshal(err.Body, &body) != nil || body.Error == "" {
		if err.Response == nil {
			return "token request failed"
		}
		return fmt.Sprintf("token endpoint returned HTTP %d", err.Response.StatusCode)
	}
	if body.Description != "" {
		return body.Error + ": " + body.Description
	}
	return body.Error
}

func checkAzureContainer(ctx context.Context, conn *apiv2.ObjectStoreConnection, env Env, checkName string) Result {
	v, err := resolveFields(ctx, env.Resolve, map[string]apiv2.ValueOrSecret{
		"accessKey": conn.AccessKey,
		"secretKey": conn.SecretKey,
		"bucket":    conn.Bucket,
		"path":      conn.Path,
	})
	if err != nil {
		return resolveFailure(checkName, err)
	}
	account := v["accessKey"]
	container, prefix := osconn.SplitBucketPath(v["bucket"])
	prefix = joinKeyPrefix(prefix, v["path"])
	if account == "" {
		return NewResult(checkName, OutcomeFail, "accessKey (storage account name) is required")
	}
	if container == "" {
		return NewResult(checkName, OutcomeFail, "bucket (container name) is required")
	}
	if v["secretKey"] == "" {
		return NewResult(checkName, OutcomeSkipped,
			"no secretKey; workload identity can only be verified from W&B pods")
	}
	key, err := base64.StdEncoding.DecodeString(v["secretKey"])
	if err != nil {
		return NewResult(checkName, OutcomeFail, "secretKey is not a base64 storage account key")
	}

	target, err := url.Parse(azureBlobURL(account, container, ""))
	if err != nil {
		return NewResult(checkName, OutcomeFail,
			fmt.Sprintf("storage account %q does not form a valid URL", account))
	}
	target.RawQuery = url.Values{"restype": {"container"}}.Encode()

	ctx, cancel := context.WithTimeout(ctx, objectStoreCheckTimeout(env))
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, target.String(), nil)
	if err != nil {
		return NewResult(checkName, OutcomeFail, err.Error())
	}
	req.Header.Set("x-ms-date", time.Now().UTC().Format(http.TimeFormat))
	req.Header.Set("x-ms-version", azureStorageVersion)
	signAzureRequest(req, account, key)

	resp, err := preflightHTTPClient.Do(req)
	if err != nil {
		return NewResult(checkName, OutcomeFail,
			fmt.Sprintf("cannot reach storage account %q: %v", account, err),
			WithFailureKind(connectFailureKind(err)))
	}
	_ = resp.Body.Close()

	// HEAD responses carry no body, so Azure reports the reason in this header.
	code := resp.Header.Get("X-Ms-Error-Code")
	switch resp.StatusCode {
	case http.StatusOK:
		return finishAzureObjectStoreCheck(ctx, env, checkName, account, container, prefix, key)
	case http.StatusForbidden:
		return NewResult(checkName, OutcomeFail,
			fmt.Sprintf("storage account %q rejected the account key (%s)", account, code),
			WithFailureKind(FailureRejected))
	case http.StatusNotFound:
		return NewResult(checkName, OutcomeFail,
			fmt.Sprintf("container %q does not exist in storage account %q", container, account),
			WithFailureKind(FailureRejected))
	default:
		return NewResult(checkName, OutcomeUnknown,
			fmt.Sprintf("get container properties returned HTTP %d %s", resp.StatusCode, code))
	}
}

func objectStoreCheckTimeout(env Env) time.Duration {
	if env.ObjectStoreWriteProbe {
		return externalObjectStoreProbeTimeout
	}
	return externalObjectStoreTimeout
}

func objectStoreProbeData(prefix string) (key string, body []byte, err error) {
	random := make([]byte, 12)
	if _, err := rand.Read(random); err != nil {
		return "", nil, fmt.Errorf("generate probe object name: %w", err)
	}
	id := hex.EncodeToString(random)
	return joinKeyPrefix(prefix, ".wandb-preflight/"+id), []byte("wandb-object-store-preflight:" + id), nil
}

func objectStoreProbeDisabled(checkName, provider string) Result {
	return Result{
		Check:   checkName,
		Outcome: OutcomePass,
		Message: provider + " access verified; optional write/read/delete probe disabled",
	}
}

func objectStoreProbePassed(checkName, provider string) Result {
	return Result{Check: checkName, Outcome: OutcomePass, Message: provider + " write/read/delete probe succeeded"}
}

func objectStoreCleanupContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), externalObjectStoreTimeout)
}

func finishS3ObjectStoreCheck(
	ctx context.Context,
	env Env,
	checkName string,
	v map[string]string,
	bucketTarget, region string,
	creds aws.Credentials,
) Result {
	if !env.ObjectStoreWriteProbe {
		return objectStoreProbeDisabled(checkName, "S3 bucket")
	}
	key, body, err := objectStoreProbeData(v["path"])
	if err != nil {
		return Result{Check: checkName, Outcome: OutcomeUnknown, Message: err.Error()}
	}
	target, err := appendObjectKey(bucketTarget, key)
	if err != nil {
		return Result{Check: checkName, Outcome: OutcomeFail, Message: err.Error()}
	}

	resp, err := doS3Request(ctx, http.MethodPut, target, body, creds, region)
	if err != nil {
		return Result{Check: checkName, Outcome: OutcomeFail, Message: fmt.Sprintf("write probe object: %v", err)}
	}
	status := resp.StatusCode
	versionID := strings.TrimSpace(resp.Header.Get("X-Amz-Version-Id"))
	_ = resp.Body.Close()
	if status != http.StatusOK && status != http.StatusCreated && status != http.StatusNoContent {
		return Result{Check: checkName, Outcome: OutcomeFail, Message: fmt.Sprintf("write probe object returned HTTP %d", status)}
	}

	readFailure := ""
	resp, err = doS3Request(ctx, http.MethodGet, target, nil, creds, region)
	if err != nil {
		readFailure = fmt.Sprintf("read probe object: %v", err)
	} else {
		got, readErr := io.ReadAll(io.LimitReader(resp.Body, int64(len(body)+1)))
		_ = resp.Body.Close()
		switch {
		case resp.StatusCode != http.StatusOK:
			readFailure = fmt.Sprintf("read probe object returned HTTP %d", resp.StatusCode)
		case readErr != nil:
			readFailure = fmt.Sprintf("read probe object: %v", readErr)
		case !bytes.Equal(got, body):
			readFailure = "read probe object returned different content"
		}
	}

	cleanupCtx, cancel := objectStoreCleanupContext(ctx)
	defer cancel()
	deleteFailure := ""
	deleteTarget, err := appendS3VersionID(target, versionID)
	if err != nil {
		deleteFailure = fmt.Sprintf("delete probe object: %v", err)
	} else if resp, err = doS3Request(cleanupCtx, http.MethodDelete, deleteTarget, nil, creds, region); err != nil {
		deleteFailure = fmt.Sprintf("delete probe object: %v", err)
	} else {
		status = resp.StatusCode
		_ = resp.Body.Close()
		if status != http.StatusOK && status != http.StatusNoContent {
			deleteFailure = fmt.Sprintf("delete probe object returned HTTP %d", status)
		}
	}
	return objectStoreProbeResult(checkName, key, readFailure, deleteFailure)
}

func appendS3VersionID(target, versionID string) (string, error) {
	if versionID == "" {
		return target, nil
	}
	u, err := url.Parse(target)
	if err != nil || u.Host == "" {
		return "", errors.New("object-store endpoint is not a valid URL")
	}
	query := u.Query()
	query.Set("versionId", versionID)
	u.RawQuery = query.Encode()
	return u.String(), nil
}

func appendObjectKey(base, key string) (string, error) {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return "", errors.New("object-store endpoint is not a valid URL")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/" + strings.TrimLeft(key, "/")
	u.RawPath = ""
	return u.String(), nil
}

func doS3Request(
	ctx context.Context,
	method, target string,
	body []byte,
	creds aws.Credentials,
	region string,
) (*http.Response, error) {
	var reader io.Reader
	payloadHash := emptyPayloadSHA256
	if body != nil {
		reader = bytes.NewReader(body)
		sum := sha256.Sum256(body)
		payloadHash = hex.EncodeToString(sum[:])
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	if body != nil {
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	if err := v4.NewSigner().SignHTTP(ctx, creds, req, payloadHash, "s3", region, time.Now()); err != nil {
		return nil, fmt.Errorf("sign request: %w", err)
	}
	return preflightHTTPClient.Do(req)
}

func gcsStorageScope(writeProbe bool) string {
	if writeProbe {
		return "https://www.googleapis.com/auth/devstorage.read_write"
	}
	return "https://www.googleapis.com/auth/devstorage.read_only"
}

func finishGCSObjectStoreCheck(
	ctx context.Context,
	env Env,
	checkName string,
	client *http.Client,
	bucket, prefix string,
) Result {
	if !env.ObjectStoreWriteProbe {
		return objectStoreProbeDisabled(checkName, "GCS bucket")
	}
	key, body, err := objectStoreProbeData(prefix)
	if err != nil {
		return Result{Check: checkName, Outcome: OutcomeUnknown, Message: err.Error()}
	}
	upload := fmt.Sprintf("%s/upload/storage/v1/b/%s/o?uploadType=media&name=%s",
		gcsStorageURL, url.PathEscape(bucket), url.QueryEscape(key))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, upload, bytes.NewReader(body))
	if err != nil {
		return Result{Check: checkName, Outcome: OutcomeFail, Message: fmt.Sprintf("write probe object: %v", err)}
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := client.Do(req)
	if err != nil {
		return Result{Check: checkName, Outcome: OutcomeFail, Message: fmt.Sprintf("write probe object: %v", err)}
	}
	status := resp.StatusCode
	_ = resp.Body.Close()
	if status != http.StatusOK && status != http.StatusCreated {
		return Result{Check: checkName, Outcome: OutcomeFail, Message: fmt.Sprintf("write probe object returned HTTP %d", status)}
	}

	objectURL := fmt.Sprintf("%s/storage/v1/b/%s/o/%s", gcsStorageURL, url.PathEscape(bucket), url.PathEscape(key))
	readFailure := ""
	req, err = http.NewRequestWithContext(ctx, http.MethodGet, objectURL+"?alt=media", nil)
	if err != nil {
		readFailure = fmt.Sprintf("read probe object: %v", err)
	} else if resp, err = client.Do(req); err != nil {
		readFailure = fmt.Sprintf("read probe object: %v", err)
	} else {
		got, readErr := io.ReadAll(io.LimitReader(resp.Body, int64(len(body)+1)))
		_ = resp.Body.Close()
		switch {
		case resp.StatusCode != http.StatusOK:
			readFailure = fmt.Sprintf("read probe object returned HTTP %d", resp.StatusCode)
		case readErr != nil:
			readFailure = fmt.Sprintf("read probe object: %v", readErr)
		case !bytes.Equal(got, body):
			readFailure = "read probe object returned different content"
		}
	}

	cleanupCtx, cancel := objectStoreCleanupContext(ctx)
	defer cancel()
	deleteFailure := ""
	req, err = http.NewRequestWithContext(cleanupCtx, http.MethodDelete, objectURL, nil)
	if err != nil {
		deleteFailure = fmt.Sprintf("delete probe object: %v", err)
	} else if resp, err = client.Do(req); err != nil {
		deleteFailure = fmt.Sprintf("delete probe object: %v", err)
	} else {
		status = resp.StatusCode
		_ = resp.Body.Close()
		if status != http.StatusOK && status != http.StatusNoContent {
			deleteFailure = fmt.Sprintf("delete probe object returned HTTP %d", status)
		}
	}
	return objectStoreProbeResult(checkName, key, readFailure, deleteFailure)
}

func finishAzureObjectStoreCheck(
	ctx context.Context,
	env Env,
	checkName, account, container, prefix string,
	key []byte,
) Result {
	if !env.ObjectStoreWriteProbe {
		return objectStoreProbeDisabled(checkName, "Azure container")
	}
	objectKey, body, err := objectStoreProbeData(prefix)
	if err != nil {
		return Result{Check: checkName, Outcome: OutcomeUnknown, Message: err.Error()}
	}
	target := azureBlobURL(account, container, objectKey)

	resp, err := doAzureBlobRequest(ctx, http.MethodPut, target, body, account, key)
	if err != nil {
		return Result{Check: checkName, Outcome: OutcomeFail, Message: fmt.Sprintf("write probe object: %v", err)}
	}
	status := resp.StatusCode
	_ = resp.Body.Close()
	if status != http.StatusCreated && status != http.StatusOK {
		return Result{Check: checkName, Outcome: OutcomeFail, Message: fmt.Sprintf("write probe object returned HTTP %d %s", status, resp.Header.Get("X-Ms-Error-Code"))}
	}

	readFailure := ""
	resp, err = doAzureBlobRequest(ctx, http.MethodGet, target, nil, account, key)
	if err != nil {
		readFailure = fmt.Sprintf("read probe object: %v", err)
	} else {
		got, readErr := io.ReadAll(io.LimitReader(resp.Body, int64(len(body)+1)))
		_ = resp.Body.Close()
		switch {
		case resp.StatusCode != http.StatusOK:
			readFailure = fmt.Sprintf("read probe object returned HTTP %d %s", resp.StatusCode, resp.Header.Get("X-Ms-Error-Code"))
		case readErr != nil:
			readFailure = fmt.Sprintf("read probe object: %v", readErr)
		case !bytes.Equal(got, body):
			readFailure = "read probe object returned different content"
		}
	}

	cleanupCtx, cancel := objectStoreCleanupContext(ctx)
	defer cancel()
	deleteFailure := ""
	resp, err = doAzureBlobRequest(cleanupCtx, http.MethodDelete, target, nil, account, key)
	if err != nil {
		deleteFailure = fmt.Sprintf("delete probe object: %v", err)
	} else {
		status = resp.StatusCode
		_ = resp.Body.Close()
		if status != http.StatusAccepted && status != http.StatusOK && status != http.StatusNoContent {
			deleteFailure = fmt.Sprintf("delete probe object returned HTTP %d %s", status, resp.Header.Get("X-Ms-Error-Code"))
		}
	}
	return objectStoreProbeResult(checkName, objectKey, readFailure, deleteFailure)
}

func doAzureBlobRequest(
	ctx context.Context,
	method, target string,
	body []byte,
	account string,
	key []byte,
) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("x-ms-date", time.Now().UTC().Format(http.TimeFormat))
	req.Header.Set("x-ms-version", azureStorageVersion)
	if method == http.MethodPut {
		req.Header.Set("x-ms-blob-type", "BlockBlob")
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	signAzureRequest(req, account, key)
	return preflightHTTPClient.Do(req)
}

func signAzureRequest(req *http.Request, account string, key []byte) {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(azureStringToSign(req, account)))
	req.Header.Set("Authorization", "SharedKey "+account+":"+base64.StdEncoding.EncodeToString(mac.Sum(nil)))
}

func objectStoreProbeResult(checkName, key, readFailure, deleteFailure string) Result {
	switch {
	case readFailure == "" && deleteFailure == "":
		return objectStoreProbePassed(checkName, "object-store")
	case readFailure != "" && deleteFailure != "":
		return Result{Check: checkName, Outcome: OutcomeFail,
			Message: fmt.Sprintf("%s; %s; probe object %q may remain", readFailure, deleteFailure, key)}
	case readFailure != "":
		return Result{Check: checkName, Outcome: OutcomeFail, Message: readFailure}
	default:
		return Result{Check: checkName, Outcome: OutcomeFail,
			Message: fmt.Sprintf("%s; probe object %q may remain", deleteFailure, key)}
	}
}

func azureStringToSign(req *http.Request, account string) string {
	var msHeaders []string
	for name := range req.Header {
		if lower := strings.ToLower(name); strings.HasPrefix(lower, "x-ms-") {
			msHeaders = append(msHeaders, lower)
		}
	}
	sort.Strings(msHeaders)

	var b strings.Builder
	b.WriteString(req.Method + "\n")
	contentLength := ""
	if req.ContentLength > 0 {
		contentLength = strconv.FormatInt(req.ContentLength, 10)
	}
	// Azure Shared Key canonical standard headers, in the order required by the Blob service.
	for _, value := range []string{
		req.Header.Get("Content-Encoding"),
		req.Header.Get("Content-Language"),
		contentLength,
		req.Header.Get("Content-MD5"),
		req.Header.Get("Content-Type"),
		req.Header.Get("Date"),
		req.Header.Get("If-Modified-Since"),
		req.Header.Get("If-Match"),
		req.Header.Get("If-None-Match"),
		req.Header.Get("If-Unmodified-Since"),
		req.Header.Get("Range"),
	} {
		b.WriteString(value + "\n")
	}
	for _, h := range msHeaders {
		b.WriteString(h + ":" + strings.TrimSpace(req.Header.Get(h)) + "\n")
	}
	b.WriteString("/" + account + req.URL.EscapedPath())
	query := req.URL.Query()
	params := make([]string, 0, len(query))
	for name := range query {
		params = append(params, name)
	}
	sort.Strings(params)
	for _, name := range params {
		vals := append([]string(nil), query[name]...)
		sort.Strings(vals)
		b.WriteString("\n" + strings.ToLower(name) + ":" + strings.Join(vals, ","))
	}
	return b.String()
}

// joinKeyPrefix joins two object key prefixes without stray slashes, like external/objectstore.joinBucketPrefix.
func joinKeyPrefix(base, prefix string) string {
	base, prefix = strings.Trim(base, "/"), strings.Trim(prefix, "/")
	switch {
	case prefix == "":
		return base
	case base == "":
		return prefix
	default:
		return base + "/" + prefix
	}
}
