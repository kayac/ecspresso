package registry

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

// An image manifest may describe its platform in config.platform.
// When it matches, the config blob does not have to be fetched.
func TestHasPlatformImageConfigPlatform(t *testing.T) {
	const manifest = `{"config":{"mediaType":"application/vnd.oci.image.config.v1+json",` +
		`"digest":"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","size":2,` +
		`"platform":{"architecture":"amd64","os":"linux"}}}`
	var blobRequests atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/v2/foo/bar/manifests/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", ocispec.MediaTypeImageManifest)
		w.Write([]byte(manifest))
	})
	mux.HandleFunc("/v2/foo/bar/blobs/", func(w http.ResponseWriter, r *http.Request) {
		blobRequests.Add(1)
		w.Write([]byte(`{"architecture":"arm64","os":"linux"}`))
	})
	srv := httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)
	c := New(strings.TrimPrefix(srv.URL, "https://")+"/foo/bar", "", "")
	c.client = srv.Client()

	ok, err := c.HasPlatformImage(t.Context(), "latest", "amd64", "linux")
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Error("amd64/linux in config.platform must match amd64/linux")
	}
	if n := blobRequests.Load(); n != 0 {
		t.Errorf("the config blob was fetched %d times, want 0", n)
	}
}
