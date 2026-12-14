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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const ConnectionSecretName = "wandb-objectstore-connection"

// connectionSecretName builds the connection secret name for an object-store
// instance key, using the shared default name for the primary instance.
func connectionSecretName(key string) string {
	if key == "" || key == apiv2.DefaultInstanceName {
		return ConnectionSecretName
	}
	return fmt.Sprintf("%s-%s", ConnectionSecretName, key)
}

// WriteState resolves the external object-store fields into a connection secret
// and returns the reconcile conditions plus the resulting ObjectStoreConnection
// selectors (nil on error).
func WriteState(
	ctx context.Context,
	c client.Client,
	wandb *apiv2.WeightsAndBiases,
	key string,
	spec *apiv2.ObjectStoreConnection,
) ([]metav1.Condition, *apiv2.ObjectStoreConnection) {
	logger := ctrl.LoggerFrom(ctx)

	fields := map[string]apiv2.ValueOrSecret{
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

	data, err := external.ResolveValueFields(ctx, c, wandb.Namespace, fields)
	if err != nil {
		logger.Error(err, "failed to resolve external object store fields")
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

	nsName := types.NamespacedName{Namespace: wandb.Namespace, Name: connectionSecretName(key)}
	if conditions := external.WriteConnectionSecret(ctx, c, wandb, nsName, connInfo.ToSecretData()); conditions != nil {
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

// ReadState is a no-op for external object stores; it passes through the
// conditions produced by WriteState since there is no additional state to read.
func ReadState(
	_ context.Context,
	_ client.Client,
	_ *apiv2.WeightsAndBiases,
	_ string,
	newConditions []metav1.Condition,
) []metav1.Condition {
	return newConditions
}

// DeleteConnectionSecret removes the connection secret written for the given
// object-store instance key.
func DeleteConnectionSecret(ctx context.Context, c client.Client, wandb *apiv2.WeightsAndBiases, key string) error {
	return external.DeleteConnectionSecret(ctx, c, types.NamespacedName{
		Namespace: wandb.Namespace,
		Name:      connectionSecretName(key),
	})
}
