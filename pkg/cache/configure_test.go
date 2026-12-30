package cache

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// The MCP and gRPC servers configure caches from client input, so a bad
// configuration must come back as an error instead of ending the process.
func TestConfigureReturnsErrorOnInvalidConfiguration(t *testing.T) {
	tests := []struct {
		name    string
		cache   ICache
		info    CacheProvider
		wantErr string
	}{
		{
			name:    "azure without a container",
			cache:   &AzureCache{},
			info:    CacheProvider{Azure: AzureCacheConfiguration{StorageAccount: "account"}},
			wantErr: "azure container name not configured",
		},
		{
			name:    "azure without a storage account",
			cache:   &AzureCache{},
			info:    CacheProvider{Azure: AzureCacheConfiguration{ContainerName: "container"}},
			wantErr: "azure storage account not configured",
		},
		{
			name:    "gcs without a bucket",
			cache:   &GCSCache{},
			info:    CacheProvider{GCS: GCSCacheConfiguration{Region: "EU", ProjectId: "project"}},
			wantErr: "bucket name not configured",
		},
		{
			name:    "gcs without a region",
			cache:   &GCSCache{},
			info:    CacheProvider{GCS: GCSCacheConfiguration{BucketName: "bucket", ProjectId: "project"}},
			wantErr: "region not configured",
		},
		{
			name:    "gcs without a project",
			cache:   &GCSCache{},
			info:    CacheProvider{GCS: GCSCacheConfiguration{BucketName: "bucket", Region: "EU"}},
			wantErr: "project ID not configured",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.EqualError(t, tt.cache.Configure(tt.info), tt.wantErr)
		})
	}
}

func TestConfigureReturnsErrorOnUnreadableCredentials(t *testing.T) {
	t.Run("gcs", func(t *testing.T) {
		t.Setenv("STORAGE_EMULATOR_HOST", "") // the client skips credentials when this is set
		t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", filepath.Join(t.TempDir(), "missing.json"))
		info := CacheProvider{GCS: GCSCacheConfiguration{BucketName: "bucket", Region: "EU", ProjectId: "project"}}
		require.ErrorContains(t, (&GCSCache{}).Configure(info), "missing.json")
	})

	t.Run("azure", func(t *testing.T) {
		t.Setenv("AZURE_TOKEN_CREDENTIALS", "not-a-credential")
		info := CacheProvider{Azure: AzureCacheConfiguration{StorageAccount: "account", ContainerName: "container"}}
		require.ErrorContains(t, (&AzureCache{}).Configure(info), "AZURE_TOKEN_CREDENTIALS")
	})
}
