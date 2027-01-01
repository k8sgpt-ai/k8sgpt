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

package analysis

import (
	"context"
	"fmt"
	"testing"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	prometheus_client "github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

// analyzerDurationSampleCount returns the number of observations recorded in
// the analyzer_duration_seconds histogram for the given analyzer name.
func analyzerDurationSampleCount(t *testing.T, analyzerName string) (uint64, bool) {
	t.Helper()

	families, err := prometheus_client.DefaultGatherer.Gather()
	require.NoError(t, err)

	for _, family := range families {
		if family.GetName() != "analyzer_duration_seconds" {
			continue
		}
		for _, metric := range family.GetMetric() {
			for _, label := range metric.GetLabel() {
				if label.GetName() == "analyzer_name" && label.GetValue() == analyzerName {
					require.NotNil(t, metric.GetHistogram(), "analyzer_duration_seconds must be a histogram")
					return metric.GetHistogram().GetSampleCount(), true
				}
			}
		}
	}
	return 0, false
}

// TestRunAnalysisObservesAnalyzerDuration verifies that the
// analyzer_duration_seconds histogram records every analyzer run, even when
// --with-stat is not requested, and that timing stats stay gated behind
// WithStats.
func TestRunAnalysisObservesAnalyzerDuration(t *testing.T) {
	const analyzerName = "Node"

	before, _ := analyzerDurationSampleCount(t, analyzerName)

	clientset := fake.NewSimpleClientset()
	analysis := Analysis{
		Context:        context.Background(),
		Results:        []common.Result{},
		Errors:         []string{},
		MaxConcurrency: 1,
		Client: &kubernetes.Client{
			Client: clientset,
		},
		Filters: []string{analyzerName},
	}
	analysis.RunAnalysis()

	after, found := analyzerDurationSampleCount(t, analyzerName)
	require.True(t, found, "analyzer_duration_seconds should expose an analyzer_name=%q series", analyzerName)
	require.Equal(t, before+1, after, "analyzer_duration_seconds should record exactly one observation per analyzer run")
	require.Empty(t, analysis.Stats, "Stats must stay gated behind WithStats")
}

// TestRunAnalysisObservesDurationForFailingAnalyzer verifies that an analyzer
// that returns an error is still timed and observed in the histogram.
func TestRunAnalysisObservesDurationForFailingAnalyzer(t *testing.T) {
	const analyzerName = "Node"

	before, _ := analyzerDurationSampleCount(t, analyzerName)

	clientset := fake.NewSimpleClientset()
	clientset.PrependReactor("list", "nodes", func(action k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(
			schema.GroupResource{Resource: "nodes"}, "", fmt.Errorf("user cannot list nodes"))
	})

	analysis := Analysis{
		Context:        context.Background(),
		Results:        []common.Result{},
		Errors:         []string{},
		MaxConcurrency: 1,
		Client: &kubernetes.Client{
			Client: clientset,
		},
		Filters: []string{analyzerName},
	}
	analysis.RunAnalysis()

	require.Len(t, analysis.Errors, 1)
	after, found := analyzerDurationSampleCount(t, analyzerName)
	require.True(t, found, "analyzer_duration_seconds should expose an analyzer_name=%q series", analyzerName)
	require.Equal(t, before+1, after, "a failing analyzer run should still be observed")
}

// TestRunAnalysisKeepsStatsWhenRequested verifies that WithStats still
// populates Analysis.Stats with the measured duration.
func TestRunAnalysisKeepsStatsWhenRequested(t *testing.T) {
	clientset := fake.NewSimpleClientset()
	analysis := Analysis{
		Context:        context.Background(),
		Results:        []common.Result{},
		Errors:         []string{},
		MaxConcurrency: 1,
		WithStats:      true,
		Client: &kubernetes.Client{
			Client: clientset,
		},
		Filters: []string{"Node"},
	}
	analysis.RunAnalysis()

	require.Len(t, analysis.Stats, 1)
	require.Equal(t, "Node", analysis.Stats[0].Analyzer)
}
