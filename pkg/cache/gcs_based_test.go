package cache

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGCSCacheConfigureCreatesMissingBucket(t *testing.T) {
	created := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			created = true
			_, _ = fmt.Fprint(w, `{"name":"bucket"}`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprint(w, `{"error":{"code":404,"message":"The specified bucket does not exist."}}`)
	}))
	defer server.Close()
	t.Setenv("STORAGE_EMULATOR_HOST", server.URL)

	err := (&GCSCache{}).Configure(CacheProvider{GCS: GCSCacheConfiguration{BucketName: "bucket", Region: "EU", ProjectId: "project"}})

	require.NoError(t, err)
	require.True(t, created, "the missing bucket was not created")
}
