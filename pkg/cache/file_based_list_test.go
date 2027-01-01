package cache

import (
	"testing"

	"github.com/adrg/xdg"
	"github.com/stretchr/testify/require"
)

func TestFileBasedCacheListBeforeFirstStore(t *testing.T) {
	// xdg reads the environment at start, so reload it after the change.
	t.Cleanup(xdg.Reload)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	xdg.Reload()

	items, err := (&FileBasedCache{}).List()
	require.NoError(t, err)
	require.Empty(t, items)
}
