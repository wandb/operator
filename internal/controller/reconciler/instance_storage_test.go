package reconciler

import (
	"testing"

	"github.com/stretchr/testify/require"
	v2 "github.com/wandb/operator/api/v2"
)

func TestBufstreamStoreRegion(t *testing.T) {
	aws := v2.ObjectStoreConnection{Bucket: v2.LiteralValue("files"), Region: v2.LiteralValue("us-east-1")}
	explicit := aws
	explicit.Provider = v2.LiteralValue("s3")
	require.True(t, SameStoreLocation("BufstreamInstance", aws, explicit))
	explicit.Region = v2.ValueOrSecret{}
	require.False(t, SameStoreLocation("BufstreamInstance", aws, explicit))
	explicit.Region = v2.LiteralValue("us-gov-west-1")
	require.False(t, SameStoreLocation("BufstreamInstance", aws, explicit))
	explicit.Region = v2.ValueFromSecret("store", "region", false)
	require.False(t, SameStoreLocation("BufstreamInstance", aws, explicit))
	require.True(t, SameStoreLocation("BufstreamInstance", explicit, explicit))

	for _, tc := range []struct {
		name string
		conn v2.ObjectStoreConnection
		same bool
	}{
		{"custom endpoint", v2.ObjectStoreConnection{Endpoint: v2.LiteralValue("store.example")}, true},
		{"endpoint selector", v2.ObjectStoreConnection{Endpoint: v2.ValueFromSecret("store", "endpoint", false)}, false},
		{"provider selector", v2.ObjectStoreConnection{Provider: v2.ValueFromSecret("store", "provider", false)}, false},
		{"GCS", v2.ObjectStoreConnection{Provider: v2.LiteralValue("gcs")}, true},
		{"Azure", v2.ObjectStoreConnection{Provider: v2.LiteralValue("azure")}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			next := tc.conn
			next.Region = v2.LiteralValue("us-west-2")
			require.Equal(t, tc.same, SameStoreLocation("BufstreamInstance", tc.conn, next))
		})
	}
}
