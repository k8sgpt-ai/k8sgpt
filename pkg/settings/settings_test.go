package settings

import (
	"errors"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func useConfigFile(t *testing.T) string {
	t.Helper()
	viper.Reset()
	t.Cleanup(viper.Reset)
	path := filepath.Join(t.TempDir(), "config.yaml")
	viper.SetConfigFile(path)
	return path
}

func TestParallelUse(t *testing.T) {
	path := useConfigFile(t)
	viper.Set("verbose", true)
	viper.Set("kubecontext", "test")

	const workers, rounds = 8, 10
	var want []string
	var wg sync.WaitGroup
	for w := range workers {
		for r := range rounds {
			want = append(want, strconv.Itoa(w*rounds+r))
		}
		wg.Go(func() {
			for r := range rounds {
				value := strconv.Itoa(w*rounds + r)
				assert.NoError(t, UpdateStringSlice("strings", func(current []string) []string {
					return append(current, value)
				}))
				assert.NoError(t, Update("values", func(current []string) ([]string, error) {
					return append(current, value), nil
				}))
				assert.NoError(t, Set("last", value))
			}
		})
		wg.Go(func() {
			for range rounds * 20 {
				var values []string
				assert.NoError(t, UnmarshalKey("values", &values))
				GetStringSlice("strings")
				assert.True(t, GetBool("verbose"))
				assert.Equal(t, "test", GetString("kubecontext"))
			}
		})
	}
	wg.Wait()

	saved := viper.New()
	saved.SetConfigFile(path)
	require.NoError(t, saved.ReadInConfig())
	for _, key := range []string{"strings", "values"} {
		require.ElementsMatch(t, want, GetStringSlice(key))
		require.ElementsMatch(t, want, saved.GetStringSlice(key))
	}
	require.Equal(t, GetString("last"), saved.GetString("last"))
}

func TestEveryFunctionWaitsForTheLock(t *testing.T) {
	useConfigFile(t)
	reads := map[string]func(){
		"GetString":      func() { GetString("key") },
		"GetBool":        func() { GetBool("key") },
		"GetStringSlice": func() { GetStringSlice("key") },
		"UnmarshalKey":   func() { _ = UnmarshalKey("key", new(string)) },
	}
	changes := map[string]func(){
		"Set":               func() { _ = Set("key", "") },
		"Update":            func() { _ = Update("key", func(s string) (string, error) { return s, nil }) },
		"UpdateStringSlice": func() { _ = UpdateStringSlice("key", func(s []string) []string { return s }) },
	}
	requireWaits := func(t *testing.T, call, unlock func()) {
		finished := make(chan struct{})
		go func() {
			call()
			close(finished)
		}()
		select {
		case <-finished:
			t.Error("did not wait for the lock")
			unlock()
		case <-time.After(100 * time.Millisecond):
			unlock()
			<-finished
		}
	}

	for name, call := range reads {
		t.Run(name+" waits for a change", func(t *testing.T) {
			mu.Lock()
			requireWaits(t, call, mu.Unlock)
		})
	}
	for name, call := range changes {
		t.Run(name+" waits for a read", func(t *testing.T) {
			mu.RLock()
			requireWaits(t, call, mu.RUnlock)
		})
	}
}

func TestUpdateChangesNothingOnError(t *testing.T) {
	path := useConfigFile(t)
	viper.Set("list", []string{"a"})

	err := Update("list", func([]string) ([]string, error) { return []string{"b"}, errors.New("rejected") })

	require.EqualError(t, err, "rejected")
	require.Equal(t, []string{"a"}, GetStringSlice("list"))
	require.NoFileExists(t, path)
}

func TestGetStringSliceReturnsCopy(t *testing.T) {
	useConfigFile(t)
	viper.Set("list", []string{"a"})

	GetStringSlice("list")[0] = "b"

	require.Equal(t, []string{"a"}, GetStringSlice("list"))
}

// Reading or changing viper directly bypasses the lock and can crash the server.
func TestOnlySettingsUsesViper(t *testing.T) {
	require.NoError(t, filepath.WalkDir("..", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") || path == filepath.Join("..", "settings", "settings.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, spec := range file.Imports {
			assert.NotEqual(t, `"github.com/spf13/viper"`, spec.Path.Value, "%s must use pkg/settings instead of viper", path)
		}
		return nil
	}))
}
