package manifest

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content/oci"
	"oras.land/oras-go/v2/errdef"
)

// seedCachedTag tags an (empty) artifact as version in the on-disk cache DownloadServerManifest reads for repository.
func seedCachedTag(t *testing.T, repository, version string) {
	t.Helper()
	dir := filepath.Join("/tmp/server-manifest", repositoryCacheKey(repository))
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	store, err := oci.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	desc, err := oras.PackManifest(ctx, store, oras.PackManifestVersion1_1, "application/vnd.wandb.test", oras.PackManifestOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Tag(ctx, desc, version); err != nil {
		t.Fatal(err)
	}
}

// A registry that no longer has the tag. Counts requests so the test can tell whether the cache was trusted.
func emptyRegistry(t *testing.T) (host string, requests *atomic.Int32) {
	t.Helper()
	requests = &atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte(`{"errors":[{"code":"MANIFEST_UNKNOWN","message":"manifest unknown"}]}`))
		}
	}))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://"), requests
}

func TestDownloadServerManifestRevalidateRejectsDeletedTag(t *testing.T) {
	host, requests := emptyRegistry(t)
	repository := fmt.Sprintf("%s/%s/server-manifest", host, strings.ToLower(t.Name()))
	seedCachedTag(t, repository, "0.86.0")

	_, err := DownloadServerManifest(context.Background(), repository, "0.86.0", &RegistryAuth{PlainHTTP: true, Revalidate: true})
	if !errors.Is(err, errdef.ErrNotFound) {
		t.Fatalf("err = %v, want the registry's not-found: a cached tag must not vouch for a deleted version", err)
	}
	if requests.Load() == 0 {
		t.Error("Revalidate did not contact the registry")
	}
}

func TestDownloadServerManifestUsesCacheWithoutRevalidate(t *testing.T) {
	host, requests := emptyRegistry(t)
	repository := fmt.Sprintf("%s/%s/server-manifest", host, strings.ToLower(t.Name()))
	seedCachedTag(t, repository, "0.86.0")

	// The seeded artifact isn't a real server manifest, so processing it fails; only the registry traffic matters.
	_, _ = DownloadServerManifest(context.Background(), repository, "0.86.0", &RegistryAuth{PlainHTTP: true})
	if n := requests.Load(); n != 0 {
		t.Errorf("registry contacted %d times for a cached tag without Revalidate", n)
	}
}
