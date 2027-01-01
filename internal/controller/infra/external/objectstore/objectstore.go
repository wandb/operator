package objectstore

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/infra/external"
	osconn "github.com/wandb/operator/internal/controller/infra/objectstore"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const ConnectionSecretName = "wandb-objectstore-connection"

// ConnectionSecretNameFor builds the connection secret name for an object-store
// instance key, using the shared default name for the primary instance.
func ConnectionSecretNameFor(key string) string {
	if key == "" || key == apiv2.DefaultInstanceName {
		return ConnectionSecretName
	}
	return fmt.Sprintf("%s-%s", ConnectionSecretName, key)
}

func Fields(spec *apiv2.ObjectStoreConnection) map[string]apiv2.ValueOrSecret {
	return map[string]apiv2.ValueOrSecret{
		"Host":           spec.Endpoint,
		"Port":           spec.Port,
		"AccessKey":      spec.AccessKey,
		"SecretKey":      spec.SecretKey,
		"Bucket":         spec.Bucket,
		"Path":           spec.Path,
		"Region":         spec.Region,
		"Provider":       spec.Provider,
		"TlsEnabled":     spec.TlsEnabled,
		"ForcePathStyle": spec.ForcePathStyle,
	}
}

// ResolveLocation uses the same optional-key and per-Secret snapshot rules as
// WriteState. Admission never needs to look up the storage credentials.
func ResolveLocation(ctx context.Context, reader client.Reader, namespace string, spec apiv2.ObjectStoreConnection) (osconn.ConnInfo, error) {
	refs := map[string]corev1.SecretKeySelector{}
	for key, field := range map[string]apiv2.ValueOrSecret{
		"Provider": spec.Provider, "Host": spec.Endpoint, "Region": spec.Region,
		"Bucket": spec.Bucket, "Path": spec.Path, "Port": spec.Port,
	} {
		if ref := field.SecretKeyRef(); ref != nil {
			refs[key] = *ref
		}
	}
	data, err := external.ResolveFields(ctx, reader, namespace, refs)
	if err != nil {
		return osconn.ConnInfo{}, err
	}
	value := func(key string, field apiv2.ValueOrSecret) string {
		if field.Value != "" {
			return strings.TrimSpace(field.Value)
		}
		return strings.TrimSpace(data[key])
	}
	provider := apiv2.ObjectStoreProvider(value("Provider", spec.Provider))
	if provider == "" {
		provider = apiv2.ObjectStoreProviderS3
	}
	location := osconn.ConnInfo{
		Provider: provider, Endpoint: value("Host", spec.Endpoint), Region: value("Region", spec.Region),
		Bucket: value("Bucket", spec.Bucket), Path: strings.Trim(value("Path", spec.Path), "/"), Port: value("Port", spec.Port),
	}
	if provider == apiv2.ObjectStoreProviderAzure {
		// The account name is part of the Azure container URI.
		account, err := external.ResolveValue(ctx, reader, namespace, spec.AccessKey)
		if err != nil {
			return osconn.ConnInfo{}, err
		}
		location.AccessKey = strings.TrimSpace(account)
	}
	return location, nil
}

func WriteState(ctx context.Context, c client.Client, store *apiv2.ObjectStoreInstance) ([]metav1.Condition, *apiv2.ObjectStoreConnection) {
	data, err := external.ResolveFields(ctx, c, store.Namespace, store.Spec.External)
	if err != nil {
		ctrl.LoggerFrom(ctx).Error(err, "failed to resolve external object store fields")
		return []metav1.Condition{{
			Type:   "Reconciled",
			Status: metav1.ConditionFalse,
			Reason: "ApiError",
		}}, nil
	}

	// Normalize the prefix once so every consumer joins it without stray slashes.
	if trimmed := strings.Trim(data["Path"], "/"); trimmed != "" {
		data["Path"] = trimmed
	} else {
		delete(data, "Path")
	}

	provider := apiv2.ObjectStoreProvider(data["Provider"])
	if provider == "" {
		provider = apiv2.ObjectStoreProviderS3
	}

	connInfo := osconn.ConnInfo{
		Provider:  provider,
		Endpoint:  data["Host"],
		Port:      data["Port"],
		AccessKey: data["AccessKey"],
		SecretKey: data["SecretKey"],
		Bucket:    data["Bucket"],
		Path:      data["Path"],
		Region:    data["Region"],
	}
	query := url.Values{}
	if tls, err := strconv.ParseBool(data["TlsEnabled"]); err == nil {
		connInfo.TlsEnabled = tls
		query.Set("tls", strconv.FormatBool(tls))
	}

	switch provider {
	case apiv2.ObjectStoreProviderGCS:
		connInfo.URL = buildGCSURL(data)
	case apiv2.ObjectStoreProviderAzure:
		connInfo.URL = buildAzureURL(data)
	default:
		// Consumers (Bufstream) render this verbatim, so derive it when the CR doesn't say.
		var pathStyleErr error
		if fps, ok := data["ForcePathStyle"]; ok {
			connInfo.ForcePathStyle, pathStyleErr = strconv.ParseBool(fps)
		} else {
			connInfo.ForcePathStyle = osconn.RequiresPathStyle(data["Host"])
		}
		if pathStyleErr == nil && (data["Host"] != "" || data["ForcePathStyle"] != "") {
			query.Set("forcePathStyle", strconv.FormatBool(connInfo.ForcePathStyle))
		}
		connInfo.URL = buildS3URL(data, query)
	}

	nsName := types.NamespacedName{Namespace: store.Namespace, Name: ConnectionSecretNameFor(store.Spec.Key)}
	if conditions := external.WriteConnectionSecret(ctx, c, store, nsName, connInfo.ToSecretData()); conditions != nil {
		return conditions, nil
	}

	// ToSecretData only writes non-empty values, so any field that is
	// legitimately absent for some deployment (Host for plain AWS S3,
	// AccessKey/SecretKey for IAM-role / workload-identity auth, Region for
	// MinIO) stays optional; url/Provider/Bucket are always required.
	return nil, connInfo.ToObjectStoreConnection(nsName.Name, false)
}

// buildS3URL assembles s3://[accessKey:secretKey@][host[:port]]/bucket[/path][?query]; host and creds are omitted for native AWS S3 / IAM-role auth.
func buildS3URL(data map[string]string, query url.Values) string {
	bucketURL := url.URL{
		Scheme:   "s3",
		Path:     joinBucketPrefix(data["Bucket"], data["Path"]),
		RawQuery: query.Encode(),
	}
	if _, ok := data["Host"]; ok {
		if _, ok := data["Port"]; ok {
			bucketURL.Host = fmt.Sprintf("%s:%s", data["Host"], data["Port"])
		} else {
			bucketURL.Host = data["Host"]
		}
	}
	if _, ok := data["AccessKey"]; ok {
		bucketURL.User = url.UserPassword(data["AccessKey"], data["SecretKey"])
	}
	return bucketURL.String()
}

// buildGCSURL assembles gs://<bucket>[/path]; creds default to workload identity, or accessKey (SA email) + secretKey (PEM key) as userinfo.
func buildGCSURL(data map[string]string) string {
	bucket, path := osconn.SplitBucketPath(data["Bucket"])
	path = joinBucketPrefix(path, data["Path"])
	bucketURL := url.URL{Scheme: "gs", Host: bucket}
	if path != "" {
		bucketURL.Path = "/" + path
	}
	if ak := data["AccessKey"]; ak != "" {
		bucketURL.User = url.UserPassword(ak, data["SecretKey"])
	}
	return bucketURL.String()
}

// buildAzureURL assembles az://<account>/<container>[/path] from accessKey (account), bucket (container), and secretKey (account key, when set).
func buildAzureURL(data map[string]string) string {
	account := data["AccessKey"]
	container, path := osconn.SplitBucketPath(data["Bucket"])
	path = joinBucketPrefix(path, data["Path"])
	bucketURL := url.URL{Scheme: "az", Host: account, Path: "/" + container}
	if path != "" {
		bucketURL.Path += "/" + path
	}
	if key := data["SecretKey"]; key != "" {
		bucketURL.User = url.UserPassword("", key)
	}
	return bucketURL.String()
}

// joinBucketPrefix appends a normalized key prefix to base (a bucket or an existing prefix).
func joinBucketPrefix(base, prefix string) string {
	prefix = strings.Trim(prefix, "/")
	switch {
	case prefix == "":
		return base
	case base == "":
		return prefix
	default:
		return base + "/" + prefix
	}
}
