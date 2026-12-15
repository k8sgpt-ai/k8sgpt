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
	"errors"
	"fmt"
	"testing"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	helmclient "github.com/mittwald/go-helm-client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/repo"
	"helm.sh/helm/v3/pkg/storage/driver"
)

type mockHelmClient struct {
	helmclient.Client
	addOrUpdateChartRepoFunc  func(entry repo.Entry) error
	installOrUpgradeChartFunc func(ctx context.Context, spec *helmclient.ChartSpec, opts *helmclient.GenericHelmOptions) (*release.Release, error)
	listDeployedReleasesFunc  func() ([]*release.Release, error)
	uninstallReleaseFunc      func(spec *helmclient.ChartSpec) error
}

func (m *mockHelmClient) AddOrUpdateChartRepo(entry repo.Entry) error {
	if m.addOrUpdateChartRepoFunc != nil {
		return m.addOrUpdateChartRepoFunc(entry)
	}
	return nil
}

func (m *mockHelmClient) InstallOrUpgradeChart(ctx context.Context, spec *helmclient.ChartSpec, opts *helmclient.GenericHelmOptions) (*release.Release, error) {
	if m.installOrUpgradeChartFunc != nil {
		return m.installOrUpgradeChartFunc(ctx, spec, opts)
	}
	return nil, nil
}

func (m *mockHelmClient) ListDeployedReleases() ([]*release.Release, error) {
	if m.listDeployedReleasesFunc != nil {
		return m.listDeployedReleasesFunc()
	}
	return nil, nil
}

func (m *mockHelmClient) UninstallRelease(spec *helmclient.ChartSpec) error {
	if m.uninstallReleaseFunc != nil {
		return m.uninstallReleaseFunc(spec)
	}
	return nil
}

func TestNewKeda(t *testing.T) {
	k := NewKeda()
	require.NotNil(t, k)
}

func TestKeda_Deploy_ChartRepoErrorReturnsErrorWithoutPanic(t *testing.T) {
	mockErr := errors.New("network unreachable: failed to fetch chart repo")
	mock := &mockHelmClient{
		addOrUpdateChartRepoFunc: func(entry repo.Entry) error {
			assert.Equal(t, RepoShortName, entry.Name)
			assert.Equal(t, Repo, entry.URL)
			return mockErr
		},
	}

	k := (&Keda{}).WithHelmClient(mock)
	err := k.Deploy("keda-test")
	require.Error(t, err)
	assert.ErrorIs(t, err, mockErr)
}

func TestKeda_Deploy_InstallChartErrorReturnsError(t *testing.T) {
	mockErr := errors.New("failed to install helm chart")
	mock := &mockHelmClient{
		addOrUpdateChartRepoFunc: func(entry repo.Entry) error {
			return nil
		},
		installOrUpgradeChartFunc: func(ctx context.Context, spec *helmclient.ChartSpec, opts *helmclient.GenericHelmOptions) (*release.Release, error) {
			assert.Equal(t, "keda-test", spec.Namespace)
			assert.Equal(t, ReleaseName, spec.ReleaseName)
			return nil, mockErr
		},
	}

	k := (&Keda{}).WithHelmClient(mock)
	err := k.Deploy("keda-test")
	require.Error(t, err)
	assert.ErrorIs(t, err, mockErr)
}

func TestKeda_Deploy_Success(t *testing.T) {
	chartRepoCalled := false
	installCalled := false

	mock := &mockHelmClient{
		addOrUpdateChartRepoFunc: func(entry repo.Entry) error {
			chartRepoCalled = true
			return nil
		},
		installOrUpgradeChartFunc: func(ctx context.Context, spec *helmclient.ChartSpec, opts *helmclient.GenericHelmOptions) (*release.Release, error) {
			installCalled = true
			return &release.Release{Name: ReleaseName, Namespace: spec.Namespace}, nil
		},
	}

	k := (&Keda{}).WithHelmClient(mock)
	err := k.Deploy("keda-ns")
	require.NoError(t, err)
	assert.True(t, chartRepoCalled)
	assert.True(t, installCalled)
}

func TestKeda_GetNamespace_Success(t *testing.T) {
	mock := &mockHelmClient{
		listDeployedReleasesFunc: func() ([]*release.Release, error) {
			return []*release.Release{
				{Name: "other-release", Namespace: "default"},
				{Name: ReleaseName, Namespace: "custom-keda-ns"},
			}, nil
		},
	}

	k := (&Keda{}).WithHelmClient(mock)
	ns, err := k.GetNamespace()
	require.NoError(t, err)
	assert.Equal(t, "custom-keda-ns", ns)
}

func TestKeda_GetNamespace_NotFound(t *testing.T) {
	mock := &mockHelmClient{
		listDeployedReleasesFunc: func() ([]*release.Release, error) {
			return []*release.Release{
				{Name: "other-release", Namespace: "default"},
			}, nil
		},
	}

	k := (&Keda{}).WithHelmClient(mock)
	ns, err := k.GetNamespace()
	require.Error(t, err)
	assert.Empty(t, ns)
	st, ok := status.FromError(err)
	require.True(t, ok)
	assert.Equal(t, codes.NotFound, st.Code())
}

func TestKeda_GetNamespace_NoReleases(t *testing.T) {
	k := &Keda{listReleases: func() ([]*release.Release, error) { return nil, nil }}
	ns, err := k.GetNamespace()
	require.Error(t, err)
	assert.Empty(t, ns)
	st, ok := status.FromError(err)
	require.True(t, ok)
	assert.Equal(t, codes.NotFound, st.Code())
}

func TestKeda_GetAnalyzerName(t *testing.T) {
	k := &Keda{}
	names := k.GetAnalyzerName()
	assert.Equal(t, []string{"ScaledObject", "ScaledJob"}, names)
}

func TestKeda_OwnsAnalyzer(t *testing.T) {
	k := &Keda{}
	assert.True(t, k.OwnsAnalyzer("ScaledObject"))
	assert.True(t, k.OwnsAnalyzer("ScaledJob"))
	assert.False(t, k.OwnsAnalyzer("Pod"))
}

func TestKeda_AddAnalyzer(t *testing.T) {
	k := &Keda{}
	mergedMap := make(map[string]common.IAnalyzer)
	k.AddAnalyzer(&mergedMap)
	assert.Contains(t, mergedMap, "ScaledObject")
	assert.Contains(t, mergedMap, "ScaledJob")
}

func TestKeda_HelmClient_UsesInjectedClientForEveryNamespace(t *testing.T) {
	mock := &mockHelmClient{}
	k := (&Keda{}).WithHelmClient(mock)
	for _, namespace := range []string{"keda", "default", ""} {
		helm, err := k.helmClient(namespace)
		require.NoError(t, err)
		assert.Same(t, mock, helm)
	}
}

// recordingHelm returns a Keda whose Helm clients come from clients, keyed by
// namespace, and records the namespaces it asked for.
func recordingHelm(clients map[string]*mockHelmClient) (*Keda, *[]string) {
	var asked []string
	k := &Keda{newHelm: func(namespace string) (helmclient.Client, error) {
		asked = append(asked, namespace)
		if c, ok := clients[namespace]; ok {
			return c, nil
		}
		return &mockHelmClient{uninstallReleaseFunc: func(*helmclient.ChartSpec) error {
			return fmt.Errorf("uninstall: Release not loaded: %s: %w", ReleaseName, driver.ErrReleaseNotFound)
		}}, nil
	}}
	return k, &asked
}

func TestKeda_Deploy_StoresReleaseInInstallNamespace(t *testing.T) {
	var installedInto string
	k, asked := recordingHelm(map[string]*mockHelmClient{
		"keda": {
			installOrUpgradeChartFunc: func(ctx context.Context, spec *helmclient.ChartSpec, opts *helmclient.GenericHelmOptions) (*release.Release, error) {
				installedInto = spec.Namespace
				return &release.Release{Name: ReleaseName, Namespace: spec.Namespace}, nil
			},
		},
	})

	require.NoError(t, k.Deploy("keda"))
	assert.Equal(t, []string{"keda"}, *asked, "the Helm client is created for the install namespace")
	assert.Equal(t, "keda", installedInto)
}

func TestKeda_UninstallRelease_FromInstallNamespace(t *testing.T) {
	uninstalled := false
	k, asked := recordingHelm(map[string]*mockHelmClient{
		"keda": {uninstallReleaseFunc: func(spec *helmclient.ChartSpec) error {
			uninstalled = spec.ReleaseName == ReleaseName
			return nil
		}},
	})

	require.NoError(t, k.uninstallRelease("keda", "keda", ""))
	assert.True(t, uninstalled)
	assert.Equal(t, []string{"keda", ""}, *asked, "each namespace is checked once")
}

func TestKeda_UninstallRelease_RemovesRecordsInEveryNamespace(t *testing.T) {
	var removedFrom []string
	remove := func(namespace string) *mockHelmClient {
		return &mockHelmClient{uninstallReleaseFunc: func(*helmclient.ChartSpec) error {
			removedFrom = append(removedFrom, namespace)
			return nil
		}}
	}
	k, _ := recordingHelm(map[string]*mockHelmClient{"keda": remove("keda"), "": remove("")})

	require.NoError(t, k.uninstallRelease("keda", "keda", ""))
	assert.Equal(t, []string{"keda", ""}, removedFrom, "a cluster upgraded from an older version holds a record in both")
}

func TestKeda_UninstallRelease_FallsBackToLegacyNamespace(t *testing.T) {
	uninstalled := false
	k, asked := recordingHelm(map[string]*mockHelmClient{
		"": {uninstallReleaseFunc: func(*helmclient.ChartSpec) error {
			uninstalled = true
			return nil
		}},
	})

	require.NoError(t, k.uninstallRelease("default", "keda", ""))
	assert.True(t, uninstalled, "a release stored by an older K8sGPT version is still removed")
	assert.Equal(t, []string{"default", "keda", ""}, *asked)
}

func TestKeda_UninstallRelease_NotFoundAnywhere(t *testing.T) {
	k, asked := recordingHelm(nil)

	err := k.uninstallRelease("keda", "keda", "")
	require.Error(t, err)
	assert.ErrorIs(t, err, driver.ErrReleaseNotFound)
	assert.Equal(t, []string{"keda", ""}, *asked, "each namespace is tried once")
}

func TestKeda_UninstallRelease_StopsOnOtherErrors(t *testing.T) {
	mockErr := errors.New("connection refused")
	k, asked := recordingHelm(map[string]*mockHelmClient{
		"keda": {uninstallReleaseFunc: func(*helmclient.ChartSpec) error { return mockErr }},
	})

	err := k.uninstallRelease("keda", "", "")
	require.ErrorIs(t, err, mockErr)
	assert.Equal(t, []string{"keda"}, *asked)
}

func TestKeda_GetNamespace_FindsReleaseInAnyNamespace(t *testing.T) {
	k := &Keda{listReleases: func() ([]*release.Release, error) {
		return []*release.Release{
			{Name: "other-release", Namespace: "default"},
			{Name: ReleaseName, Namespace: "keda"},
		}, nil
	}}

	ns, err := k.GetNamespace()
	require.NoError(t, err)
	assert.Equal(t, "keda", ns)
}

func TestKeda_GetNamespace_ListReleasesError(t *testing.T) {
	mockErr := errors.New("list releases error")
	mock := &mockHelmClient{
		listDeployedReleasesFunc: func() ([]*release.Release, error) {
			return nil, mockErr
		},
	}
	k := (&Keda{}).WithHelmClient(mock)
	_, err := k.GetNamespace()
	require.Error(t, err)
	assert.ErrorIs(t, err, mockErr)
}

