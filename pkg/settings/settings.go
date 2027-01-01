// Package settings guards the global viper configuration.
//
// Viper is not safe for concurrent use, and `k8sgpt serve` handles MCP and gRPC
// requests in parallel: a request that changes a setting while another one reads
// it ends the process with "concurrent map read and map write". Code that can
// run in the server must therefore use this package instead of viper.
package settings

import (
	"slices"
	"sync"

	"github.com/spf13/viper"
)

var mu sync.RWMutex

// GetString returns the value of key as a string.
func GetString(key string) string {
	mu.RLock()
	defer mu.RUnlock()
	return viper.GetString(key)
}

// GetBool returns the value of key as a bool.
func GetBool(key string) bool {
	mu.RLock()
	defer mu.RUnlock()
	return viper.GetBool(key)
}

// GetStringSlice returns a copy of the value of key as a slice of strings.
func GetStringSlice(key string) []string {
	mu.RLock()
	defer mu.RUnlock()
	return slices.Clone(viper.GetStringSlice(key))
}

// UnmarshalKey decodes the value of key into rawVal.
func UnmarshalKey(key string, rawVal any) error {
	mu.RLock()
	defer mu.RUnlock()
	return viper.UnmarshalKey(key, rawVal)
}

// Set changes the value of key and saves the configuration file.
func Set(key string, value any) error {
	mu.Lock()
	defer mu.Unlock()
	return save(key, value)
}

// Update passes the current value of key to change, then sets key to the result
// and saves the configuration file. If change returns an error, nothing is
// changed. The lock is held throughout, so that parallel updates don't overwrite
// each other: change must be quick and must not call this package.
func Update[T any](key string, change func(current T) (T, error)) error {
	mu.Lock()
	defer mu.Unlock()
	var current T
	if err := viper.UnmarshalKey(key, &current); err != nil {
		return err
	}
	value, err := change(current)
	if err != nil {
		return err
	}
	return save(key, value)
}

// UpdateStringSlice is Update for a value read with GetStringSlice.
func UpdateStringSlice(key string, change func(current []string) []string) error {
	mu.Lock()
	defer mu.Unlock()
	return save(key, change(slices.Clone(viper.GetStringSlice(key))))
}

func save(key string, value any) error {
	viper.Set(key, value)
	return viper.WriteConfig()
}
