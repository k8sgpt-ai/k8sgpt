/*
Copyright 2023 The K8sGPT Authors.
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
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	rpc "buf.build/gen/go/k8sgpt-ai/k8sgpt/grpc/go/schema/v1/schemav1grpc"
	schemav1 "buf.build/gen/go/k8sgpt-ai/k8sgpt/protocolbuffers/go/schema/v1"
	"google.golang.org/grpc"

	"github.com/agiledragon/gomonkey/v2"
	"github.com/k8sgpt-ai/k8sgpt/pkg/ai"
	"github.com/k8sgpt-ai/k8sgpt/pkg/analyzer"
	"github.com/k8sgpt-ai/k8sgpt/pkg/cache"
	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	"github.com/k8sgpt-ai/k8sgpt/pkg/util"
	"github.com/magiconair/properties/assert"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"
)

// helper function: get type name of an analyzer
func getTypeName(i interface{}) string {
	return reflect.TypeOf(i).Name()
}

// helper function: run analysis with filter
func analysis_RunAnalysisFilterTester(t *testing.T, filterFlag string) []common.Result {
	clientset := fake.NewSimpleClientset(
		&v1.Namespace{
			ObjectMeta: metav1.ObjectMeta{
				Name: "default",
			},
		},
		&v1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "example",
				Namespace: "default",
			},
			Status: v1.PodStatus{
				Phase: v1.PodPending,
				Conditions: []v1.PodCondition{
					{
						Type:    v1.PodScheduled,
						Reason:  "Unschedulable",
						Message: "0/1 nodes are available: 1 node(s) had taint {node-role.kubernetes.io/master: }, that the pod didn't tolerate.",
					},
				},
			},
		},
		&v1.Endpoints{
			ObjectMeta: metav1.ObjectMeta{
				Name:        "example",
				Namespace:   "default",
				Annotations: map[string]string{},
			},
		},
		&v1.Service{
			ObjectMeta: metav1.ObjectMeta{
				Name:        "example",
				Namespace:   "default",
				Annotations: map[string]string{},
			},
			Spec: v1.ServiceSpec{
				Selector: map[string]string{
					"app": "example",
				},
			},
		},
		&networkingv1.Ingress{
			ObjectMeta: metav1.ObjectMeta{
				Name:        "example",
				Namespace:   "default",
				Annotations: map[string]string{},
			},
		},
	)

	analysis := Analysis{
		Context:        context.Background(),
		Results:        []common.Result{},
		Namespace:      "default",
		MaxConcurrency: 1,
		Client: &kubernetes.Client{
			Client: clientset,
		},
		WithDoc: true,
	}
	if len(filterFlag) > 0 {
		// `--filter` is explicitly given
		analysis.Filters = strings.Split(filterFlag, ",")
	}
	analysis.RunAnalysis()
	return analysis.Results

}

// Test: Filter logic with running different Analyzers
func TestAnalysis_RunAnalysisWithFilter(t *testing.T) {
	var results []common.Result
	var filterFlag string

	//1. Neither --filter flag Nor active filter is specified, only the "core analyzers"
	results = analysis_RunAnalysisFilterTester(t, "")
	assert.Equal(t, len(results), 3) // all built-in resource will be analyzed

	//2. When the --filter flag is specified

	filterFlag = "Pod" // --filter=Pod
	results = analysis_RunAnalysisFilterTester(t, filterFlag)
	assert.Equal(t, len(results), 1)
	assert.Equal(t, results[0].Kind, filterFlag)

	filterFlag = "Ingress,Pod" // --filter=Ingress,Pod
	results = analysis_RunAnalysisFilterTester(t, filterFlag)
	assert.Equal(t, len(results), 2)
}

// Test:  Filter logic with Active Filter
func TestAnalysis_RunAnalysisActiveFilter(t *testing.T) {

	//When the --filter flag is not specified but has actived filter in config
	var results []common.Result

	viper.SetDefault("active_filters", "Ingress")
	results = analysis_RunAnalysisFilterTester(t, "")
	assert.Equal(t, len(results), 1)

	viper.SetDefault("active_filters", []string{"Ingress", "Service"})
	results = analysis_RunAnalysisFilterTester(t, "")
	assert.Equal(t, len(results), 2)

	viper.SetDefault("active_filters", []string{"Ingress", "Service", "Pod"})
	results = analysis_RunAnalysisFilterTester(t, "")
	assert.Equal(t, len(results), 3)

	// Invalid filter
	results = analysis_RunAnalysisFilterTester(t, "invalid")
	assert.Equal(t, len(results), 0)
}

// Test: a nonexistent (e.g. typo'd) --namespace aborts the analysis with an
// error instead of silently reporting a clean cluster.
func TestAnalysis_RunAnalysisNamespaceNotFound(t *testing.T) {
	clientset := fake.NewSimpleClientset(
		&v1.Namespace{
			ObjectMeta: metav1.ObjectMeta{
				Name: "default",
			},
		},
		&v1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "example",
				Namespace: "default",
			},
			Status: v1.PodStatus{
				Phase: v1.PodPending,
			},
		},
	)

	analysis := Analysis{
		Context:        context.Background(),
		Results:        []common.Result{},
		Namespace:      "typo-namespace",
		MaxConcurrency: 1,
		Client: &kubernetes.Client{
			Client: clientset,
		},
	}
	analysis.RunAnalysis()

	require.Empty(t, analysis.Results, "no analyzers should have run against a nonexistent namespace")
	require.Len(t, analysis.Errors, 1)
	require.Contains(t, analysis.Errors[0], `namespace "typo-namespace" not found`)
}

// Test: a Forbidden error when checking whether the namespace exists (e.g. a
// service account scoped to a single namespace, which typically cannot Get
// the Namespace object itself) must not block an analysis that would
// otherwise succeed.
func TestAnalysis_RunAnalysisNamespaceForbidden(t *testing.T) {
	clientset := fake.NewSimpleClientset(
		&v1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "example",
				Namespace: "default",
			},
			Status: v1.PodStatus{
				Phase: v1.PodPending,
				Conditions: []v1.PodCondition{
					{
						Type:    v1.PodScheduled,
						Reason:  "Unschedulable",
						Message: "0/1 nodes are available: 1 node(s) had taint {node-role.kubernetes.io/master: }, that the pod didn't tolerate.",
					},
				},
			},
		},
	)
	clientset.PrependReactor("get", "namespaces", func(action k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(
			schema.GroupResource{Resource: "namespaces"}, "default", fmt.Errorf("user cannot get namespaces"))
	})

	analysis := Analysis{
		Context:        context.Background(),
		Results:        []common.Result{},
		Namespace:      "default",
		MaxConcurrency: 1,
		Client: &kubernetes.Client{
			Client: clientset,
		},
		Filters: []string{"Pod"},
	}
	analysis.RunAnalysis()

	require.Empty(t, analysis.Errors, "a Forbidden namespace check must not abort the analysis")
	require.Len(t, analysis.Results, 1)
}

// Test: a nonexistent (e.g. typo'd) --namespace aborts custom analysis with
// an error, the same way it aborts RunAnalysis.
func TestRunCustomAnalysisNamespaceNotFound(t *testing.T) {
	host, port := serveFakeAnalyzer(t, &schemav1.RunResponse{
		Result: &schemav1.Result{
			Name:  "CustomAnalyzer",
			Error: []*schemav1.ErrorDetail{{Text: "something is wrong"}},
		},
	})
	viper.Set("custom_analyzers", []map[string]interface{}{
		{"name": "CustomAnalyzer", "connection": map[string]interface{}{"url": host, "port": port}},
	})
	t.Cleanup(func() { viper.Set("custom_analyzers", []interface{}{}) })

	a := &Analysis{
		Context:        context.Background(),
		Namespace:      "typo-namespace",
		MaxConcurrency: 1,
		Client: &kubernetes.Client{
			Client: fake.NewSimpleClientset(),
		},
	}
	a.RunCustomAnalysis()

	require.Empty(t, a.Results, "no custom analyzer should have run against a nonexistent namespace")
	require.Len(t, a.Errors, 1)
	require.Contains(t, a.Errors[0], `namespace "typo-namespace" not found`)
}

// Test: a Forbidden error when checking whether the namespace exists must not
// block custom analysis, the same way it does not block RunAnalysis.
func TestRunCustomAnalysisNamespaceForbidden(t *testing.T) {
	host, port := serveFakeAnalyzer(t, &schemav1.RunResponse{
		Result: &schemav1.Result{
			Name:  "CustomAnalyzer",
			Error: []*schemav1.ErrorDetail{{Text: "something is wrong"}},
		},
	})
	viper.Set("custom_analyzers", []map[string]interface{}{
		{"name": "CustomAnalyzer", "connection": map[string]interface{}{"url": host, "port": port}},
	})
	t.Cleanup(func() { viper.Set("custom_analyzers", []interface{}{}) })

	clientset := fake.NewSimpleClientset()
	clientset.PrependReactor("get", "namespaces", func(action k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(
			schema.GroupResource{Resource: "namespaces"}, "default", fmt.Errorf("user cannot get namespaces"))
	})

	a := &Analysis{
		Context:        context.Background(),
		Namespace:      "default",
		MaxConcurrency: 1,
		Client: &kubernetes.Client{
			Client: clientset,
		},
	}
	a.RunCustomAnalysis()

	require.Empty(t, a.Errors, "a Forbidden namespace check must not abort custom analysis")
	require.Len(t, a.Results, 1)
}

// Test: an analyzer that fails (here a service account that cannot list
// nodes) is reported through the Errors of the analysis, and nothing is
// written to stdout, which carries only the report of `analyze -o json`.
func TestAnalysis_AnalyzerErrorKeepsStdoutClean(t *testing.T) {
	viper.Set("verbose", true)
	t.Cleanup(func() { viper.Set("verbose", false) })

	clientset := fake.NewSimpleClientset()
	clientset.PrependReactor("list", "nodes", func(action k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(
			schema.GroupResource{Resource: "nodes"}, "", fmt.Errorf("user cannot list nodes"))
	})

	analysis := Analysis{
		Context:        context.Background(),
		Results:        []common.Result{},
		MaxConcurrency: 1,
		Client: &kubernetes.Client{
			Client: clientset,
		},
		Filters: []string{"Node"},
	}
	stderr := captureStderr(t, func() {
		analysis.RunAnalysis()
	})

	require.Contains(t, stderr, "user cannot list nodes")
	require.Contains(t, stderr, "Debug: NodeAnalyzer completed with errors.")
	require.Len(t, analysis.Errors, 1)
	require.Contains(t, analysis.Errors[0], "[Node]")

	jsonOutput, err := analysis.PrintOutput("json")
	require.NoError(t, err)
	require.True(t, json.Valid(jsonOutput))
}

func TestAnalysis_NoProblemJsonOutput(t *testing.T) {

	analysis := Analysis{
		Results:   []common.Result{},
		Namespace: "default",
	}

	expected := JsonOutput{
		Status:   StateOK,
		Problems: 0,
		Results:  []common.Result{},
	}

	gotJson, err := analysis.PrintOutput("json")
	if err != nil {
		t.Error(err)
	}

	got := JsonOutput{}
	err = json.Unmarshal(gotJson, &got)
	if err != nil {
		t.Error(err)
	}

	fmt.Println(got)
	fmt.Println(expected)

	require.Equal(t, got, expected)

}

func TestAnalysis_ProblemJsonOutput(t *testing.T) {
	analysis := Analysis{
		Results: []common.Result{
			{
				Kind: "Deployment",
				Name: "test-deployment",
				Error: []common.Failure{
					{
						Text:      "test-problem",
						Sensitive: []common.Sensitive{},
					},
				},
				Details:      "test-solution",
				ParentObject: "parent-resource"},
		},
		Namespace: "default",
	}

	expected := JsonOutput{
		Status:   StateProblemDetected,
		Problems: 1,
		Results: []common.Result{
			{
				Kind: "Deployment",
				Name: "test-deployment",
				Error: []common.Failure{
					{
						Text:      "test-problem",
						Sensitive: []common.Sensitive{},
						Hash:      FindingHash("Deployment", "test-deployment", "test-problem"),
					},
				},
				Details:      "test-solution",
				ParentObject: "parent-resource"},
		},
	}

	gotJson, err := analysis.PrintOutput("json")
	if err != nil {
		t.Error(err)
	}

	got := JsonOutput{}
	err = json.Unmarshal(gotJson, &got)
	if err != nil {
		t.Error(err)
	}

	fmt.Println(got)
	fmt.Println(expected)

	require.Equal(t, got, expected)
}

func TestAnalysis_MultipleProblemJsonOutput(t *testing.T) {
	analysis := Analysis{
		Results: []common.Result{
			{
				Kind: "Deployment",
				Name: "test-deployment",
				Error: []common.Failure{
					{
						Text:      "test-problem",
						Sensitive: []common.Sensitive{},
					},
					{
						Text:      "another-test-problem",
						Sensitive: []common.Sensitive{},
					},
				},
				Details:      "test-solution",
				ParentObject: "parent-resource"},
		},
		Namespace: "default",
	}

	expected := JsonOutput{
		Status:   StateProblemDetected,
		Problems: 2,
		Results: []common.Result{
			{
				Kind: "Deployment",
				Name: "test-deployment",
				Error: []common.Failure{
					{
						Text:      "test-problem",
						Sensitive: []common.Sensitive{},
						Hash:      FindingHash("Deployment", "test-deployment", "test-problem"),
					},
					{
						Text:      "another-test-problem",
						Sensitive: []common.Sensitive{},
						Hash:      FindingHash("Deployment", "test-deployment", "another-test-problem"),
					},
				},
				Details:      "test-solution",
				ParentObject: "parent-resource"},
		},
	}

	gotJson, err := analysis.PrintOutput("json")
	if err != nil {
		t.Error(err)
	}

	got := JsonOutput{}
	err = json.Unmarshal(gotJson, &got)
	if err != nil {
		t.Error(err)
	}

	fmt.Println(got)
	fmt.Println(expected)

	require.Equal(t, got, expected)
}

func TestNewAnalysis(t *testing.T) {
	disabledCache := cache.New("disabled-cache")
	disabledCache.DisableCache()
	aiClient := &ai.NoOpAIClient{}
	results := []common.Result{
		{
			Kind: "VulnerabilityReport",
			Error: []common.Failure{
				{
					Text:          "This is a custom failure",
					KubernetesDoc: "test-kubernetes-doc",
					Sensitive: []common.Sensitive{
						{
							Masked:   "masked-error",
							Unmasked: "unmasked-error",
						},
					},
				},
			},
		},
	}

	tests := []struct {
		name        string
		a           Analysis
		output      string
		anonymize   bool
		expectedErr string
	}{
		{
			name: "Empty results",
			a:    Analysis{},
		},
		{
			name: "cache disabled",
			a: Analysis{
				AIClient: aiClient,
				Cache:    disabledCache,
				Results:  results,
			},
		},
		{
			name: "output and anonymize both set",
			a: Analysis{
				AIClient: aiClient,
				Cache:    cache.New("test-cache"),
				Results:  results,
			},
			output:    "test-output",
			anonymize: true,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			err := tt.a.GetAIResults(tt.output, tt.anonymize)
			if tt.expectedErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tt.expectedErr)
			}
		})
	}
}

func TestGetAIResultForSanitizedFailures(t *testing.T) {
	enabledCache := cache.New("enabled-cache")
	disabledCache := cache.New("disabled-cache")
	disabledCache.DisableCache()
	aiClient := &ai.NoOpAIClient{}

	tests := []struct {
		name           string
		a              Analysis
		texts          []string
		promptTmpl     string
		expectedOutput string
		expectedErr    string
	}{
		{
			name: "Cache enabled",
			a: Analysis{
				AIClient: aiClient,
				Cache:    enabledCache,
			},
			texts:          []string{"some-data"},
			expectedOutput: "I am a noop response to the prompt %!(EXTRA string=, string=some-data)",
		},
		{
			name: "cache disabled",
			a: Analysis{
				AIClient: aiClient,
				Cache:    disabledCache,
				Language: "English",
			},
			texts:          []string{"test input"},
			promptTmpl:     "Response in %s: %s",
			expectedOutput: "I am a noop response to the prompt Response in English: test input",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			output, err := tt.a.getAIResultForSanitizedFailures(tt.texts, tt.promptTmpl)
			if tt.expectedErr == "" {
				require.NoError(t, err)
				require.Equal(t, tt.expectedOutput, output)
			} else {
				require.ErrorContains(t, err, tt.expectedErr)
				require.Empty(t, output)
			}
		})
	}
}

// captureStderr returns what f writes to os.Stderr. Debug output must leave
// stdout free for the report of `analyze -o json`, so a write to stdout fails
// the test.
func captureStderr(t *testing.T, f func()) string {
	t.Helper()
	old := os.Stderr
	r, w, err := os.Pipe()
	require.NoError(t, err)
	os.Stderr = w
	defer func() { os.Stderr = old }()

	stdout := util.CaptureOutput(f)
	require.NoError(t, w.Close())
	var buf bytes.Buffer
	_, err = buf.ReadFrom(r)
	require.NoError(t, err)
	require.Empty(t, stdout, "nothing but the report may be written to stdout")
	return buf.String()
}

// Test: Verbose output in NewAnalysis with explain=false
func TestVerbose_NewAnalysisWithoutExplain(t *testing.T) {
	// Set viper config.
	viper.Set("verbose", true)
	viper.Set("kubecontext", "dummy")
	viper.Set("kubeconfig", "dummy")

	// Patch kubernetes.NewClient to return a dummy client.
	patches := gomonkey.ApplyFunc(kubernetes.NewClient, func(kubecontext, kubeconfig string) (*kubernetes.Client, error) {
		return &kubernetes.Client{
			Config: &rest.Config{Host: "fake-server"},
		}, nil
	})
	defer patches.Reset()

	output := captureStderr(t, func() {
		a, err := NewAnalysis(
			"", "english", []string{"Pod"}, "default", "", true,
			false, // explain
			10, false, false, []string{}, false,
			0, 0, // client-go default QPS and burst
		)
		require.NoError(t, err)
		a.Close()
	})

	expectedOutputs := []string{
		"Debug: Checking kubernetes client initialization.",
		"Debug: Kubernetes client initialized, server=fake-server.",
		"Debug: Checking cache configuration.",
		"Debug: Cache configuration loaded, type=file.",
		"Debug: Cache disabled.",
		"Debug: Analysis configuration loaded, filters=[Pod], language=english, namespace=default, labelSelector=none, explain=false, maxConcurrency=10, withDoc=false, withStats=false.",
	}
	for _, expected := range expectedOutputs {
		if !util.Contains(output, expected) {
			t.Errorf("Expected output to contain: '%s', but got output: '%s'", expected, output)
		}
	}
}

// Test: Verbose output in NewAnalysis with explain=true
func TestVerbose_NewAnalysisWithExplain(t *testing.T) {
	// Set viper config.
	viper.Set("verbose", true)
	viper.Set("kubecontext", "dummy")
	viper.Set("kubeconfig", "dummy")
	// Set a dummy AI configuration.
	dummyAIConfig := map[string]interface{}{
		"defaultProvider": "dummy",
		"providers": []map[string]interface{}{
			{
				"name":          "dummy",
				"baseUrl":       "http://dummy",
				"model":         "dummy-model",
				"customHeaders": map[string]string{},
			},
		},
	}
	viper.Set("ai", dummyAIConfig)

	// Patch kubernetes.NewClient to return a dummy client.
	patches := gomonkey.ApplyFunc(kubernetes.NewClient, func(kubecontext, kubeconfig string) (*kubernetes.Client, error) {
		return &kubernetes.Client{
			Config: &rest.Config{Host: "fake-server"},
		}, nil
	})
	defer patches.Reset()

	// Patch ai.NewClient to return a NoOp client.
	patches2 := gomonkey.ApplyFunc(ai.NewClient, func(name string) ai.IAI {
		return &ai.NoOpAIClient{}
	})
	defer patches2.Reset()

	output := captureStderr(t, func() {
		a, err := NewAnalysis(
			"", "english", []string{"Pod"}, "default", "", true,
			true, // explain
			10, false, false, []string{}, false,
			0, 0, // client-go default QPS and burst
		)
		require.NoError(t, err)
		a.Close()
	})

	expectedOutputs := []string{
		"Debug: Checking AI configuration.",
		"Debug: Using default AI provider dummy.",
		"Debug: AI configuration loaded, provider=dummy, baseUrl=http://dummy, model=dummy-model.",
		"Debug: Checking AI client initialization.",
		"Debug: AI client initialized.",
	}
	for _, expected := range expectedOutputs {
		if !util.Contains(output, expected) {
			t.Errorf("Expected output to contain: '%s', but got output: '%s'", expected, output)
		}
	}
}

// Test: Verbose output in RunAnalysis with filter flag
func TestVerbose_RunAnalysisWithFilter(t *testing.T) {
	viper.Set("verbose", true)
	// Run analysis with a filter flag ("Pod") to trigger debug output.
	output := captureStderr(t, func() {
		_ = analysis_RunAnalysisFilterTester(t, "Pod")
	})

	expectedOutputs := []string{
		"Debug: Filter flags [Pod] specified, run selected core analyzers.",
		"Debug: PodAnalyzer launched.",
		"Debug: PodAnalyzer completed without errors.",
	}

	for _, expected := range expectedOutputs {
		if !util.Contains(output, expected) {
			t.Errorf("Expected output to contain: '%s', but got output: '%s'", expected, output)
		}
	}
}

// Test: Verbose output in RunAnalysis with active filter
func TestVerbose_RunAnalysisWithActiveFilter(t *testing.T) {
	viper.Set("verbose", true)
	viper.SetDefault("active_filters", "Ingress")
	output := captureStderr(t, func() {
		_ = analysis_RunAnalysisFilterTester(t, "")
	})

	expectedOutputs := []string{
		"Debug: Found active filters [Ingress], run selected core analyzers.",
		"Debug: IngressAnalyzer launched.",
		"Debug: IngressAnalyzer completed without errors.",
	}

	for _, expected := range expectedOutputs {
		if !util.Contains(output, expected) {
			t.Errorf("Expected output to contain: '%s', but got output: '%s'", expected, output)
		}
	}
}

// Test: Verbose output in RunAnalysis without any filter (run all core analyzers)
func TestVerbose_RunAnalysisWithoutFilter(t *testing.T) {
	viper.Set("verbose", true)
	// Clear filter flag and active_filters to run all core analyzers.
	viper.SetDefault("active_filters", []string{})
	output := captureStderr(t, func() {
		_ = analysis_RunAnalysisFilterTester(t, "")
	})

	// Check for debug message indicating no filters.
	expectedNoFilter := "Debug: No filters selected and no active filters found, run all core analyzers."
	if !util.Contains(output, expectedNoFilter) {
		t.Errorf("Expected output to contain: '%s', but got output: '%s'", expectedNoFilter, output)
	}

	// Get all core analyzers from analyzer.GetAnalyzerMap()
	coreAnalyzerMap, _ := analyzer.GetAnalyzerMap()
	for _, analyzerInstance := range coreAnalyzerMap {
		analyzerType := getTypeName(analyzerInstance)
		expectedLaunched := fmt.Sprintf("Debug: %s launched.", analyzerType)
		expectedCompleted := fmt.Sprintf("Debug: %s completed without errors.", analyzerType)
		if !util.Contains(output, expectedLaunched) {
			t.Errorf("Expected output to contain: '%s', but got output: '%s'", expectedLaunched, output)
		}
		if !util.Contains(output, expectedCompleted) {
			t.Errorf("Expected output to contain: '%s', but got output: '%s'", expectedCompleted, output)
		}
	}
}

// Test: Verbose output in RunCustomAnalysis without custom analyzer
func TestVerbose_RunCustomAnalysisWithoutCustomAnalyzer(t *testing.T) {
	viper.Set("verbose", true)
	// Set custom_analyzers to empty array to trigger "No custom analyzers" debug message.
	viper.Set("custom_analyzers", []interface{}{})
	analysisObj := &Analysis{
		MaxConcurrency: 1,
	}
	output := captureStderr(t, func() {
		analysisObj.RunCustomAnalysis()
	})
	expected := "Debug: No custom analyzers found."
	if !util.Contains(output, "Debug: No custom analyzers found.") {
		t.Errorf("Expected output to contain: '%s', but got output: '%s'", expected, output)
	}
}

// Test: Verbose output in RunCustomAnalysis with custom analyzer
func TestVerbose_RunCustomAnalysisWithCustomAnalyzer(t *testing.T) {
	viper.Set("verbose", true)
	// Set custom_analyzers with one custom analyzer using "fake" connection.
	viper.Set("custom_analyzers", []map[string]interface{}{
		{
			"name":       "TestCustomAnalyzer",
			"connection": map[string]interface{}{"url": "127.0.0.1", "port": "2333"},
		},
	})

	analysisObj := &Analysis{
		MaxConcurrency: 1,
	}
	output := captureStderr(t, func() {
		analysisObj.RunCustomAnalysis()
	})
	assert.Equal(t, 1, len(analysisObj.Errors)) // connection error

	expectedOutputs := []string{
		"Debug: Found custom analyzers [TestCustomAnalyzer].",
		"Debug: TestCustomAnalyzer launched.",
		"Debug: TestCustomAnalyzer completed with errors.",
	}

	for _, expected := range expectedOutputs {
		if !util.Contains(output, expected) {
			t.Errorf("Expected output to contain: '%s', but got output: '%s'", expected, output)
		}
	}
}

// Test: RunCustomAnalysis must not deadlock when MaxConcurrency is 0.
// A non-positive value previously produced an unbuffered semaphore whose only
// receiver is launched after the blocking send, hanging the command forever.
func TestRunCustomAnalysisZeroConcurrency(t *testing.T) {
	viper.Set("custom_analyzers", []map[string]interface{}{
		{
			"name":       "TestCustomAnalyzer",
			"connection": map[string]interface{}{"url": "127.0.0.1", "port": "2333"},
		},
	})

	analysisObj := &Analysis{
		MaxConcurrency: 0,
	}

	done := make(chan struct{})
	go func() {
		analysisObj.RunCustomAnalysis()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("RunCustomAnalysis deadlocked with MaxConcurrency=0")
	}
}

// Test: RunCustomAnalysis must not panic when MaxConcurrency is negative.
// make(chan struct{}, negative) previously panicked with "makechan: size out of range".
func TestRunCustomAnalysisNegativeConcurrency(t *testing.T) {
	viper.Set("custom_analyzers", []interface{}{})

	analysisObj := &Analysis{
		MaxConcurrency: -1,
	}

	require.NotPanics(t, func() {
		analysisObj.RunCustomAnalysis()
	})
}

// Test: Verbose output in GetAIResults
func TestVerbose_GetAIResults(t *testing.T) {
	viper.Set("verbose", true)
	disabledCache := cache.New("disabled-cache")
	disabledCache.DisableCache()
	aiClient := &ai.NoOpAIClient{}
	analysisObj := Analysis{
		AIClient: aiClient,
		Cache:    disabledCache,
		Results: []common.Result{
			{
				Kind:         "Deployment",
				Name:         "test-deployment",
				Error:        []common.Failure{{Text: "test-problem", Sensitive: []common.Sensitive{}}},
				Details:      "test-solution",
				ParentObject: "parent-resource",
			},
		},
		Namespace: "default",
	}
	output := captureStderr(t, func() {
		_ = analysisObj.GetAIResults("json", false)
	})

	expected := "Debug: Generating AI analysis."
	if !util.Contains(output, expected) {
		t.Errorf("Expected output to contain: '%s', but got output: '%s'", expected, output)
	}
}

// fakeCustomAnalyzer serves the custom-analyzer gRPC API and returns whatever it is given.
type fakeCustomAnalyzer struct {
	rpc.UnimplementedCustomAnalyzerServiceServer
	resp *schemav1.RunResponse
}

func (f *fakeCustomAnalyzer) Run(context.Context, *schemav1.RunRequest) (*schemav1.RunResponse, error) {
	return f.resp, nil
}

// serveFakeAnalyzer starts one on a free port and returns its host and port.
func serveFakeAnalyzer(t *testing.T, resp *schemav1.RunResponse) (string, string) {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := grpc.NewServer()
	rpc.RegisterCustomAnalyzerServiceServer(srv, &fakeCustomAnalyzer{resp: resp})
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	host, port, err := net.SplitHostPort(lis.Addr().String())
	if err != nil {
		t.Fatalf("split host/port: %v", err)
	}
	return host, port
}

// A custom analyzer that returns RunResponse.Result == nil means "I ran and found nothing". It must
// contribute NO result — appending the zero value yields a result with an empty Name that no
// consumer can use, and k8sgpt-operator turns it into a Result CR whose metadata.name is "", failing
// CRD validation and aborting the reconcile before the remaining analyzers' results are written.
func TestRunCustomAnalysisNilResultProducesNoResult(t *testing.T) {
	host, port := serveFakeAnalyzer(t, &schemav1.RunResponse{})
	viper.Set("verbose", true)
	viper.Set("custom_analyzers", []map[string]interface{}{
		{"name": "EmptyAnalyzer", "connection": map[string]interface{}{"url": host, "port": port}},
	})
	t.Cleanup(func() { viper.Set("custom_analyzers", []interface{}{}) })

	a := &Analysis{MaxConcurrency: 1}
	stderr := captureStderr(t, func() { a.RunCustomAnalysis() })

	require.Contains(t, stderr, "Debug: EmptyAnalyzer completed with no findings.")
	require.Empty(t, a.Errors, "an analyzer with no findings is not an error")
	require.Empty(t, a.Results, "a nil Result must not be recorded as a result")
}

// The normal path must be untouched: a populated Result is still recorded, and Kind still defaults
// to the analyzer's configured name when the analyzer leaves it blank.
func TestRunCustomAnalysisPopulatedResultIsRecorded(t *testing.T) {
	host, port := serveFakeAnalyzer(t, &schemav1.RunResponse{
		Result: &schemav1.Result{
			Name:  "EmptyAnalyzer",
			Error: []*schemav1.ErrorDetail{{Text: "something is wrong"}},
		},
	})
	viper.Set("verbose", true)
	viper.Set("custom_analyzers", []map[string]interface{}{
		{"name": "EmptyAnalyzer", "connection": map[string]interface{}{"url": host, "port": port}},
	})
	t.Cleanup(func() { viper.Set("custom_analyzers", []interface{}{}) })

	a := &Analysis{MaxConcurrency: 1}
	stderr := captureStderr(t, func() { a.RunCustomAnalysis() })

	require.Contains(t, stderr, "Debug: EmptyAnalyzer completed without errors.")
	require.Empty(t, a.Errors)
	require.Len(t, a.Results, 1)
	require.Equal(t, "EmptyAnalyzer", a.Results[0].Name)
	require.Equal(t, "EmptyAnalyzer", a.Results[0].Kind, "Kind should default to the analyzer name")
	require.Len(t, a.Results[0].Error, 1)
}

func TestRunCustomAnalysisFiltersByAnalyzerName(t *testing.T) {
	firstHost, firstPort := serveFakeAnalyzer(t, &schemav1.RunResponse{
		Result: &schemav1.Result{Name: "first", Error: []*schemav1.ErrorDetail{{Text: "first finding"}}},
	})
	secondHost, secondPort := serveFakeAnalyzer(t, &schemav1.RunResponse{
		Result: &schemav1.Result{Name: "second", Error: []*schemav1.ErrorDetail{{Text: "second finding"}}},
	})
	viper.Set("custom_analyzers", []map[string]interface{}{
		{"name": "first", "connection": map[string]interface{}{"url": firstHost, "port": firstPort}},
		{"name": "second", "connection": map[string]interface{}{"url": secondHost, "port": secondPort}},
	})
	t.Cleanup(func() { viper.Set("custom_analyzers", []interface{}{}) })

	a := &Analysis{MaxConcurrency: 1, Filters: []string{"second"}}
	matched := a.RunCustomAnalysis()

	require.Equal(t, []string{"second"}, matched)
	require.Empty(t, a.Errors)
	require.Len(t, a.Results, 1)
	require.Equal(t, "second", a.Results[0].Name)
}

func TestCoreFiltersAfterCustomAllCustomSkipsCore(t *testing.T) {
	filters := []string{"second"}
	matched := []string{"second"}

	require.Empty(t, CoreFiltersAfterCustom(filters, matched))
}

func TestCoreFiltersAfterCustomKeepsCoreFilters(t *testing.T) {
	filters := []string{"Pod", "second"}
	matched := []string{"second"}

	require.Equal(t, []string{"Pod"}, CoreFiltersAfterCustom(filters, matched))
}

func TestRunCustomAnalysisCoreOnlyFilterStillRunsAllCustomAnalyzers(t *testing.T) {
	firstHost, firstPort := serveFakeAnalyzer(t, &schemav1.RunResponse{
		Result: &schemav1.Result{Name: "first", Error: []*schemav1.ErrorDetail{{Text: "first finding"}}},
	})
	secondHost, secondPort := serveFakeAnalyzer(t, &schemav1.RunResponse{
		Result: &schemav1.Result{Name: "second", Error: []*schemav1.ErrorDetail{{Text: "second finding"}}},
	})
	viper.Set("custom_analyzers", []map[string]interface{}{
		{"name": "first", "connection": map[string]interface{}{"url": firstHost, "port": firstPort}},
		{"name": "second", "connection": map[string]interface{}{"url": secondHost, "port": secondPort}},
	})
	t.Cleanup(func() { viper.Set("custom_analyzers", []interface{}{}) })

	a := &Analysis{MaxConcurrency: 1, Filters: []string{"Pod"}}
	matched := a.RunCustomAnalysis()

	require.Empty(t, matched)
	require.Empty(t, a.Errors)
	require.Len(t, a.Results, 2)
}

func TestNewAnalysis_CustomHeaders(t *testing.T) {
	patches := gomonkey.ApplyFunc(kubernetes.NewClient, func(kubecontext, kubeconfig string) (*kubernetes.Client, error) {
		return &kubernetes.Client{
			Config: &rest.Config{Host: "fake-server"},
		}, nil
	})
	defer patches.Reset()

	var capturedHeaders []http.Header
	patches2 := gomonkey.ApplyMethod(reflect.TypeOf(&ai.NoOpAIClient{}), "Configure", func(_ *ai.NoOpAIClient, config ai.IAIConfig) error {
		capturedHeaders = config.GetCustomHeaders()
		return nil
	})
	defer patches2.Reset()

	viper.Set("ai", map[string]interface{}{
		"defaultProvider": "noopai",
		"providers": []map[string]interface{}{
			{
				"name":    "noopai",
				"baseUrl": "http://test",
				"model":   "test-model",
				"customHeaders": []map[string][]string{
					{"X-Config-Header-1": {"config-val-1"}, "X-Config-Header-2": {"config-val-2"}},
					{"Same-Header-Key": {"overridden"}, "Different-Header-Key": {"not-overridden"}},
					{"authorization": {"auth-config"}},
				},
			},
		},
	})

	cliHeaders := []string{"X-CLI-Header:cli-val", "Same-Header-Key:priority", "Authorization:auth-cli"}
	a, err := NewAnalysis("noopai", "english", []string{"Pod"}, "default", "", true, true, 10, false, false, cliHeaders, false, 0, 0)
	require.NoError(t, err)
	defer a.Close()

	require.Len(t, capturedHeaders, 5)

	// CLI headers are built from map iteration in util.NewHeaders, so their
	// order is not deterministic. Merge everything and assert per key.
	merged := make(http.Header)
	for _, h := range capturedHeaders {
		for k, vs := range h {
			for _, v := range vs {
				merged.Add(k, v)
			}
		}
	}
	require.Len(t, merged, 6)
	require.Equal(t, []string{"cli-val"}, merged.Values("X-CLI-Header"))
	require.Equal(t, []string{"priority"}, merged.Values("Same-Header-Key"))
	require.Equal(t, []string{"auth-cli"}, merged.Values("Authorization"))
	require.Equal(t, []string{"config-val-1"}, merged.Values("X-Config-Header-1"))
	require.Equal(t, []string{"config-val-2"}, merged.Values("X-Config-Header-2"))
	require.Equal(t, []string{"not-overridden"}, merged.Values("Different-Header-Key"))
}

func TestRunCustomAnalysisClientErrorReleasesSemaphore(t *testing.T) {
	// "%zz" is an invalid URL escape, so creating the gRPC client fails.
	invalid := map[string]interface{}{"url": "%zz", "port": "2333"}
	viper.Set("custom_analyzers", []map[string]interface{}{
		{"name": "first", "connection": invalid},
		{"name": "second", "connection": invalid},
	})
	t.Cleanup(func() { viper.Set("custom_analyzers", nil) })

	analysisObj := &Analysis{
		MaxConcurrency: 1,
	}

	done := make(chan struct{})
	go func() {
		analysisObj.RunCustomAnalysis()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("RunCustomAnalysis deadlocked after a client creation error")
	}

	require.ElementsMatch(t, []string{
		"Client creation error for first analyzer",
		"Client creation error for second analyzer",
	}, analysisObj.Errors)
}

// blankSecondAnswer is an AI client whose second answer is blank.
type blankSecondAnswer struct {
	ai.NoOpAIClient
	calls int
}

func (c *blankSecondAnswer) GetCompletion(context.Context, string) (string, error) {
	c.calls++
	if c.calls == 2 {
		return "", fmt.Errorf("%w (finish reason: length)", ai.ErrEmptyCompletion)
	}
	return fmt.Sprintf("answer %d", c.calls), nil
}

func TestGetAIResultsKeepsFindingsAfterABlankAnswer(t *testing.T) {
	disabledCache := cache.New("disabled-cache")
	disabledCache.DisableCache()
	a := &Analysis{
		Context:  context.Background(),
		AIClient: &blankSecondAnswer{},
		Cache:    disabledCache,
		Results: []common.Result{
			{Kind: "Service", Name: "shop/api", Error: []common.Failure{{Text: "first"}}},
			{Kind: "Service", Name: "shop/db", Error: []common.Failure{{Text: "second"}}},
			{Kind: "Service", Name: "shop/web", Error: []common.Failure{{Text: "third"}}},
		},
	}

	require.NoError(t, a.GetAIResults("json", false))

	require.Equal(t, "answer 1", a.Results[0].Details)
	require.Empty(t, a.Results[1].Details)
	require.Equal(t, "answer 3", a.Results[2].Details)
	require.Len(t, a.Errors, 1)
	require.Contains(t, a.Errors[0], "[Service shop/db] received an empty completion")
}
