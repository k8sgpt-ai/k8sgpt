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

package kyverno

import (
	"context"
	"testing"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	"github.com/kyverno/policy-reporter-kyverno-plugin/pkg/crd/api/policyreport/v1alpha2"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func buildFakeClient(t *testing.T) client.Client {
	objects := []client.Object{
		&v1alpha2.PolicyReport{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "policy-1",
				Namespace: "test-ns",
			},
			Results: []v1alpha2.PolicyReportResult{
				{
					Category: "Other",
					Message:  "validation failure: Images built more than 6 months ago are prohibited.",
					Policy:   "block-stale-images",
					Result:   "fail",
				},
			},
		},
		&v1alpha2.PolicyReport{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "policy-2",
				Namespace: "other-ns",
			},
			Results: []v1alpha2.PolicyReportResult{
				{
					Category: "Other",
					Message:  "validation failure: Images built more than 6 months ago are prohibited.",
					Policy:   "block-stale-images",
					Result:   "fail",
				},
			},
		},
	}

	scheme := runtime.NewScheme()
	err := v1alpha2.AddToScheme(scheme)
	if err != nil {
		t.Error(err)
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
}

func TestAnalyzerNamespaceFiltering(t *testing.T) {

	config := common.Analyzer{
		Client: &kubernetes.Client{
			CtrlClient: buildFakeClient(t),
		},
		Context:   context.Background(),
		Namespace: "test-ns",
	}

	// Create and run analyzer
	analyzer := KyvernoAnalyzer{
		policyReportAnalysis: true,
	}
	results, err := analyzer.Analyze(config)
	if err != nil {
		t.Error(err)
	}

	// Verify results
	assert.Equal(t, len(results), 1)
	assert.Equal(t, results[0].Kind, "PolicyReport")
	assert.Equal(t, results[0].Name, "test-ns/policy-1")
}

func TestAnalyzerClusterPolicyReportFailures(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := v1alpha2.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	ctrlClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&v1alpha2.ClusterPolicyReport{
			ObjectMeta: metav1.ObjectMeta{
				Name: "cpol-require-labels",
			},
			Results: []v1alpha2.PolicyReportResult{
				{
					Message:  "validation error: label 'team' is required.",
					Policy:   "require-labels",
					Result:   "fail",
					Severity: v1alpha2.SeverityMedium,
				},
				{
					Message:  "validation rule 'check-team' passed.",
					Policy:   "require-labels",
					Result:   "pass",
					Severity: v1alpha2.SeverityCritical,
				},
			},
		},
	).Build()

	config := common.Analyzer{
		Client: &kubernetes.Client{
			CtrlClient: ctrlClient,
		},
		Context: context.Background(),
	}

	analyzer := KyvernoAnalyzer{
		clusterReportAnalysis: true,
	}
	results, err := analyzer.Analyze(config)
	if err != nil {
		t.Fatal(err)
	}

	require.Len(t, results, 1)
	assert.Equal(t, "ClusterPolicyReport", results[0].Kind)
	require.Len(t, results[0].Error, 1)
	assert.Equal(t, "policy failure: require-labels (message: validation error: label 'team' is required.)", results[0].Error[0].Text)
}

func TestAnalyzerAllNamespace(t *testing.T) {

	config := common.Analyzer{
		Client: &kubernetes.Client{
			CtrlClient: buildFakeClient(t),
		},
		Context: context.Background(),
	}

	// Create and run analyzer
	analyzer := KyvernoAnalyzer{
		policyReportAnalysis: true,
	}
	results, err := analyzer.Analyze(config)
	if err != nil {
		t.Error(err)
	}

	// Verify results
	assert.Equal(t, len(results), 2)

}

func analyzeReports(t *testing.T, analyzer KyvernoAnalyzer, namespace string, objects ...client.Object) []common.Result {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, v1alpha2.AddToScheme(scheme))
	config := common.Analyzer{
		Client: &kubernetes.Client{
			CtrlClient: fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build(),
		},
		Context:   context.Background(),
		Namespace: namespace,
	}
	results, err := analyzer.Analyze(config)
	require.NoError(t, err)
	return results
}

func TestAnalyzerReportsErrorResults(t *testing.T) {
	results := analyzeReports(t, KyvernoAnalyzer{policyReportAnalysis: true}, "kyv-test",
		&v1alpha2.PolicyReport{
			ObjectMeta: metav1.ObjectMeta{Name: "b9aa6858-9132-49ec-82b4-9ee5fa4e428b", Namespace: "kyv-test"},
			Results: []v1alpha2.PolicyReportResult{
				{Policy: "require-team-label", Rule: "validation", Result: v1alpha2.StatusFail, Message: "Pods must have a team label."},
				{Policy: "team-is-platform", Rule: "validation", Result: v1alpha2.StatusError, Message: "error: no such key: team"},
				{Policy: "unscored", Rule: "check", Result: v1alpha2.StatusWarn, Message: "warn only"},
				{Policy: "excepted", Rule: "check", Result: v1alpha2.StatusSkip, Message: "skipped"},
				{Policy: "ok", Rule: "check", Result: v1alpha2.StatusPass, Message: "success"},
			},
		},
	)

	require.Len(t, results, 1)
	require.Len(t, results[0].Error, 2)
	assert.Equal(t, "policy failure: require-team-label (message: Pods must have a team label.)", results[0].Error[0].Text)
	assert.Equal(t, "policy error: team-is-platform/validation (message: error: no such key: team)", results[0].Error[1].Text)
}

func TestAnalyzerErrorResultWithoutRule(t *testing.T) {
	results := analyzeReports(t, KyvernoAnalyzer{clusterReportAnalysis: true}, "",
		&v1alpha2.ClusterPolicyReport{
			ObjectMeta: metav1.ObjectMeta{Name: "cpol-check"},
			Results: []v1alpha2.PolicyReportResult{
				{Policy: "check", Result: v1alpha2.StatusError, Message: "failed to load context"},
			},
		},
	)

	require.Len(t, results, 1)
	require.Len(t, results[0].Error, 1)
	assert.Equal(t, "policy error: check (message: failed to load context)", results[0].Error[0].Text)
}

func TestAnalyzerNamesResourceFromScope(t *testing.T) {
	results := analyzeReports(t, KyvernoAnalyzer{policyReportAnalysis: true}, "kyv-test",
		&v1alpha2.PolicyReport{
			ObjectMeta: metav1.ObjectMeta{Name: "b9aa6858-9132-49ec-82b4-9ee5fa4e428b", Namespace: "kyv-test"},
			Scope:      &corev1.ObjectReference{APIVersion: "v1", Kind: "Pod", Namespace: "kyv-test", Name: "no-label"},
			Results: []v1alpha2.PolicyReportResult{
				{Policy: "require-team-label", Result: v1alpha2.StatusFail, Message: "Pods must have a team label."},
			},
		},
	)

	require.Len(t, results, 1)
	assert.Equal(t, "PolicyReport", results[0].Kind)
	assert.Equal(t, "kyv-test/no-label", results[0].Name)
	assert.Equal(t, "Pod/no-label", results[0].ParentObject)
}

func TestAnalyzerClusterReportNames(t *testing.T) {
	results := analyzeReports(t, KyvernoAnalyzer{clusterReportAnalysis: true}, "",
		&v1alpha2.ClusterPolicyReport{
			ObjectMeta: metav1.ObjectMeta{Name: "2a533bd1-2281-410d-a059-ac9998cdbdae"},
			Scope:      &corev1.ObjectReference{APIVersion: "v1", Kind: "Namespace", Name: "kyv-test"},
			Results: []v1alpha2.PolicyReportResult{
				{Policy: "require-team-label-ns", Result: v1alpha2.StatusFail, Message: "Namespaces must have a team label."},
			},
		},
		&v1alpha2.ClusterPolicyReport{
			ObjectMeta: metav1.ObjectMeta{Name: "cpol-require-labels"},
			Results: []v1alpha2.PolicyReportResult{
				{Policy: "require-labels", Result: v1alpha2.StatusFail, Message: "label 'team' is required."},
			},
		},
	)

	require.Len(t, results, 2)
	// Sorted by name; no leading "/" for cluster-scoped reports.
	assert.Equal(t, "cpol-require-labels", results[0].Name)
	assert.Equal(t, "", results[0].ParentObject)
	assert.Equal(t, "kyv-test", results[1].Name)
	assert.Equal(t, "Namespace/kyv-test", results[1].ParentObject)
}

func TestAnalyzerMergesReportsForTheSameResource(t *testing.T) {
	scope := &corev1.ObjectReference{Kind: "Pod", Namespace: "kyv-test", Name: "no-label"}
	results := analyzeReports(t, KyvernoAnalyzer{policyReportAnalysis: true}, "kyv-test",
		&v1alpha2.PolicyReport{
			ObjectMeta: metav1.ObjectMeta{Name: "report-a", Namespace: "kyv-test"},
			Scope:      scope,
			Results:    []v1alpha2.PolicyReportResult{{Policy: "a", Result: v1alpha2.StatusFail, Message: "a failed"}},
		},
		&v1alpha2.PolicyReport{
			ObjectMeta: metav1.ObjectMeta{Name: "report-b", Namespace: "kyv-test"},
			Scope:      scope,
			Results:    []v1alpha2.PolicyReportResult{{Policy: "b", Result: v1alpha2.StatusError, Message: "b errored"}},
		},
	)

	require.Len(t, results, 1)
	assert.Equal(t, "kyv-test/no-label", results[0].Name)
	assert.Len(t, results[0].Error, 2)
}

func TestAnalyzerIgnoresReportsWithoutFailOrError(t *testing.T) {
	results := analyzeReports(t, KyvernoAnalyzer{policyReportAnalysis: true}, "kyv-test",
		&v1alpha2.PolicyReport{
			ObjectMeta: metav1.ObjectMeta{Name: "with-label", Namespace: "kyv-test"},
			Scope:      &corev1.ObjectReference{Kind: "Pod", Namespace: "kyv-test", Name: "with-label"},
			Results: []v1alpha2.PolicyReportResult{
				{Policy: "require-team-label", Result: v1alpha2.StatusPass},
				{Policy: "unscored", Result: v1alpha2.StatusWarn},
			},
		},
	)

	assert.NotNil(t, results)
	assert.Empty(t, results)
}

func TestAnalyzerKeepsResourcesOfDifferentKindsWithTheSameName(t *testing.T) {
	results := analyzeReports(t, KyvernoAnalyzer{policyReportAnalysis: true}, "shop",
		&v1alpha2.PolicyReport{
			ObjectMeta: metav1.ObjectMeta{Name: "uid-deploy", Namespace: "shop"},
			Scope:      &corev1.ObjectReference{APIVersion: "apps/v1", Kind: "Deployment", Namespace: "shop", Name: "web"},
			Results:    []v1alpha2.PolicyReportResult{{Policy: "require-limits", Result: v1alpha2.StatusFail, Message: "limits are required"}},
		},
		&v1alpha2.PolicyReport{
			ObjectMeta: metav1.ObjectMeta{Name: "uid-svc", Namespace: "shop"},
			Scope:      &corev1.ObjectReference{APIVersion: "v1", Kind: "Service", Namespace: "shop", Name: "web"},
			Results:    []v1alpha2.PolicyReportResult{{Policy: "no-nodeport", Result: v1alpha2.StatusFail, Message: "NodePort is not allowed"}},
		},
	)

	require.Len(t, results, 2)
	// Same name, sorted by kind.
	assert.Equal(t, "shop/web", results[0].Name)
	assert.Equal(t, "Deployment/web", results[0].ParentObject)
	require.Len(t, results[0].Error, 1)
	assert.Equal(t, "policy failure: require-limits (message: limits are required)", results[0].Error[0].Text)

	assert.Equal(t, "shop/web", results[1].Name)
	assert.Equal(t, "Service/web", results[1].ParentObject)
	require.Len(t, results[1].Error, 1)
	assert.Equal(t, "policy failure: no-nodeport (message: NodePort is not allowed)", results[1].Error[0].Text)
}
