/*
Copyright 2024 The K8sGPT Authors.
Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at
    http://www.apache.org/licenses/LICENSE-2.0
Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package integration

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

func TestAnalyzerByIntegration(t *testing.T) {
	integration := NewIntegration()
	_, err := integration.Get("invalid-name")
	require.ErrorContains(t, err, "integration not found")

	tests := []struct {
		name         string
		expectedName string
		expectedErr  string
	}{
		{
			name:        "random",
			expectedErr: "analyzerbyintegration: no matches found",
		},
		{
			name:         "PrometheusConfigValidate",
			expectedName: "prometheus",
		},
		{
			name:         "PrometheusConfigRelabelReport",
			expectedName: "prometheus",
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			name, err := integration.AnalyzerByIntegration(tt.name)
			if tt.expectedErr == "" {
				require.NoError(t, err)
				require.Equal(t, tt.expectedName, name)
			} else {
				require.ErrorContains(t, err, tt.expectedErr)
				require.Empty(t, name)
			}
		})
	}
}

func TestActivate(t *testing.T) {
	integration := NewIntegration()
	err := integration.Activate("prometheus", "", []string{}, true)
	require.ErrorContains(t, err, "error writing config file:")

	err = integration.Deactivate("prometheus", "")
	require.ErrorContains(t, err, "error writing config file:")

	configFileName := "config.json"
	_, err = os.CreateTemp("", configFileName)
	require.NoError(t, err)
	defer os.Remove(configFileName)

	// Set the configuration file in viper
	viper.SetConfigType("json")
	viper.SetConfigFile(configFileName)

	inteNotFoundErr := "integration not found"
	tests := []struct {
		name                    string
		namespace               string
		activeFilters           []string
		skipInstall             bool
		expectedIsActivate      bool
		expectedActivationErr   string
		expectedIsActivateError string
		expectedDeactivationErr string
	}{
		{
			name:                    "invalid integration",
			expectedActivationErr:   inteNotFoundErr,
			expectedIsActivateError: inteNotFoundErr,
			expectedDeactivationErr: inteNotFoundErr,
		},
		{
			name:               "prometheus",
			skipInstall:        true,
			expectedIsActivate: true,
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			err := integration.Activate(tt.name, tt.namespace, tt.activeFilters, tt.skipInstall)
			if tt.expectedActivationErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tt.expectedActivationErr)
			}

			ok, err := integration.IsActivate(tt.name)
			if tt.expectedIsActivateError == "" {
				require.NoError(t, err)
				require.Equal(t, tt.expectedIsActivate, ok)
			} else {
				require.ErrorContains(t, err, tt.expectedIsActivateError)
			}

			err = integration.Deactivate(tt.name, tt.namespace)
			if tt.expectedDeactivationErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tt.expectedDeactivationErr)
			}
		})
	}
}

// The cluster has a ScaledObject, but no Helm release of K8sGPT.
func TestDeactivateKedaOfSomebodyElse(t *testing.T) {
	var deletes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodDelete:
			deletes.Add(1)
			_, _ = fmt.Fprint(w, "{}")
		case r.URL.Path == "/apis/keda.sh/v1alpha1/scaledobjects":
			_, _ = fmt.Fprint(w, `{"items":[{"metadata":{"name":"web","namespace":"shop"}}]}`)
		case strings.HasSuffix(r.URL.Path, "/secrets"): // where Helm keeps its releases
			_, _ = fmt.Fprint(w, `{"kind":"SecretList","apiVersion":"v1","items":[]}`)
		default:
			_, _ = fmt.Fprint(w, "{}")
		}
	}))
	defer server.Close()

	dir := t.TempDir()
	kubeconfig := filepath.Join(dir, "kubeconfig")
	require.NoError(t, os.WriteFile(kubeconfig, []byte(`{current-context: t, clusters: [{name: t, cluster: {server: "`+server.URL+`"}}], contexts: [{name: t, context: {cluster: t}}]}`), 0o600))
	t.Cleanup(viper.Reset)
	viper.SetConfigFile(filepath.Join(dir, "k8sgpt.yaml"))
	viper.Set("kubeconfig", kubeconfig)
	viper.Set("active_filters", []string{"Pod", "ScaledObject", "ScaledJob"})

	require.NoError(t, NewIntegration().Deactivate("keda", "default"))
	require.Zero(t, deletes.Load())
	require.Equal(t, []string{"Pod"}, viper.GetStringSlice("active_filters"))
}
