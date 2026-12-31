package reconciler

import (
	"testing"

	"github.com/stretchr/testify/require"
	v2 "github.com/wandb/operator/api/v2"
)

func TestBufstreamStoreRegion(t *testing.T) {
	aws := v2.ObjectStoreConnection{Bucket: v2.LiteralValue("files")}
	explicit := aws
	explicit.Provider = v2.LiteralValue("s3")
	explicit.Region = v2.LiteralValue("us-east-1")
	require.True(t, SameStoreLocation("BufstreamInstance", aws, explicit))
	explicit.Region = v2.LiteralValue("us-gov-west-1")
	require.False(t, SameStoreLocation("BufstreamInstance", aws, explicit))
	explicit.Region = v2.ValueFromSecret("store", "region", false)
	require.False(t, SameStoreLocation("BufstreamInstance", aws, explicit))
	require.True(t, SameStoreLocation("BufstreamInstance", explicit, explicit))

	for _, tc := range []struct {
		name string
		conn v2.ObjectStoreConnection
	}{
		{"custom endpoint", v2.ObjectStoreConnection{Endpoint: v2.LiteralValue("store.example")}},
		{"endpoint selector", v2.ObjectStoreConnection{Endpoint: v2.ValueFromSecret("store", "endpoint", false)}},
		{"provider selector", v2.ObjectStoreConnection{Provider: v2.ValueFromSecret("store", "provider", false)}},
		{"GCS", v2.ObjectStoreConnection{Provider: v2.LiteralValue("gcs")}},
		{"Azure", v2.ObjectStoreConnection{Provider: v2.LiteralValue("azure")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			next := tc.conn
			next.Region = v2.LiteralValue("us-west-2")
			require.True(t, SameStoreLocation("BufstreamInstance", tc.conn, next))
		})
	}
}
