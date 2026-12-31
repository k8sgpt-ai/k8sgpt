/*
Copyright 2026 The K8sGPT Authors.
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

package keda

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	kedav1 "github.com/kedacore/keda/v2/apis/keda/v1alpha1"
	"github.com/kedacore/keda/v2/pkg/generated/clientset/versioned/fake"
	helmclient "github.com/mittwald/go-helm-client"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage/driver"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

func TestDeleteKedaResourcesListErrors(t *testing.T) {
	for _, resource := range []string{"scaledobjects", "scaledjobs", "triggerauthentications", "clustertriggerauthentications"} {
		t.Run(resource, func(t *testing.T) {
			client := fake.NewSimpleClientset(&kedav1.ScaledObject{ObjectMeta: metav1.ObjectMeta{Name: "keep", Namespace: "test"}})
			want := errors.New("listing denied")
			client.PrependReactor("list", resource, func(ktesting.Action) (bool, runtime.Object, error) {
				return true, nil, want
			})
			var err error
			require.NotPanics(t, func() { err = deleteKedaResources(client.KedaV1alpha1()) })
			require.ErrorIs(t, err, want)
			require.Contains(t, err.Error(), resource)
			for _, action := range client.Actions() {
				require.Equal(t, "list", action.GetVerb(), "listing failures must prevent deletions")
			}
		})
	}
}

func TestDeleteKedaResourcesSuccess(t *testing.T) {
	client := fake.NewSimpleClientset(
		&kedav1.ScaledObject{ObjectMeta: metav1.ObjectMeta{Name: "object", Namespace: "test"}},
		&kedav1.ScaledJob{ObjectMeta: metav1.ObjectMeta{Name: "job", Namespace: "test"}},
		&kedav1.TriggerAuthentication{ObjectMeta: metav1.ObjectMeta{Name: "auth", Namespace: "test"}},
		&kedav1.ClusterTriggerAuthentication{ObjectMeta: metav1.ObjectMeta{Name: "cluster-auth"}},
	)
	require.NoError(t, deleteKedaResources(client.KedaV1alpha1()))
	actions := client.Actions()
	require.Len(t, actions, 8)
	for i, action := range actions {
		if i < 4 {
			require.Equal(t, "list", action.GetVerb())
		} else {
			require.Equal(t, "delete", action.GetVerb())
		}
	}
}

// useServer makes K8sGPT use a cluster that answers with the given handler.
func useServer(t *testing.T, handler http.HandlerFunc) {
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	kubeconfig := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.WriteFile(kubeconfig, []byte(`{current-context: t, clusters: [{name: t, cluster: {server: "`+server.URL+`"}}], contexts: [{name: t, context: {cluster: t}}]}`), 0o600))
	viper.Set("kubeconfig", kubeconfig)
	t.Cleanup(func() { viper.Set("kubeconfig", "") })
}

func TestUnDeployRemovesOnlyKedaOfK8sGPT(t *testing.T) {
	forbidden := errors.New("secrets is forbidden")
	for _, tt := range []struct {
		name    string
		release string // in namespace keda
		listErr error
		want    []string
	}{
		{name: "installed by K8sGPT", release: ReleaseName, want: []string{"DELETE /apis/keda.sh/v1alpha1/namespaces/shop/scaledobjects/web", "uninstall"}},
		{name: "installed by somebody else", release: "keda"},
		{name: "the releases can't be listed", listErr: forbidden},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var mu sync.Mutex
			var calls []string
			record := func(call string) {
				mu.Lock()
				defer mu.Unlock()
				calls = append(calls, call)
			}
			useServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				body := "{}" // the version and the empty lists
				if r.Method == http.MethodDelete {
					record("DELETE " + r.URL.Path)
				} else if r.URL.Path == "/apis/keda.sh/v1alpha1/scaledobjects" {
					body = `{"items":[{"metadata":{"name":"web","namespace":"shop"}}]}`
				}
				_, _ = fmt.Fprint(w, body)
			})
			k, _ := recordingHelm(map[string]*mockHelmClient{"keda": {
				uninstallReleaseFunc: func(*helmclient.ChartSpec) error { record("uninstall"); return nil },
			}})
			k.listReleases = func() ([]*release.Release, error) {
				return []*release.Release{{Name: tt.release, Namespace: "keda"}}, tt.listErr
			}

			require.ErrorIs(t, k.UnDeploy("default"), tt.listErr)
			require.Equal(t, tt.want, calls)
		})
	}
}

// A failed installation has to be cleaned up too. After "helm uninstall
// --keep-history" only the record is left, and KEDA may be somebody else's.
func TestKeda_GetNamespace_ReleaseStates(t *testing.T) {
	for state, want := range map[release.Status]codes.Code{
		release.StatusDeployed:    codes.OK,
		release.StatusFailed:      codes.OK,
		release.StatusUninstalled: codes.NotFound,
	} {
		t.Run(state.String(), func(t *testing.T) {
			secrets := k8sfake.NewClientset().CoreV1().Secrets("keda")
			storage := driver.NewSecrets(secrets)
			storage.Log = t.Logf
			require.NoError(t, storage.Create("v1", &release.Release{Name: ReleaseName, Namespace: "keda", Version: 1, Info: &release.Info{Status: state}}))
			list, err := secrets.List(context.Background(), metav1.ListOptions{})
			require.NoError(t, err)
			useServer(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(list)
			})

			_, err = NewKeda().GetNamespace()
			require.Equal(t, want, status.Code(err))
		})
	}
}
