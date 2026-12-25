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

package kyverno

import (
	"testing"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	"github.com/kyverno/policy-reporter-kyverno-plugin/pkg/crd/api/policyreport/v1alpha2"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestAnalyzerReportFilters(t *testing.T) {
	for _, tc := range []struct {
		kind, namespace, openKind, scopeKind string
		analyzer                             KyvernoAnalyzer
	}{
		{"PolicyReport", "shop", "Report", "Pod", KyvernoAnalyzer{policyReportAnalysis: true}},
		{"ClusterPolicyReport", "", "ClusterReport", "Namespace", KyvernoAnalyzer{clusterReportAnalysis: true}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			// Select reports by their own metadata. Findings use the names of
			// the resources in scope, which differ from the report names.
			meta := metav1.ObjectMeta{
				Name:      "report-a",
				Namespace: tc.namespace,
				Labels:    map[string]string{"team": "payments"},
			}
			scope := &corev1.ObjectReference{Kind: tc.scopeKind, Namespace: tc.namespace, Name: "checkout"}
			failures := []v1alpha2.PolicyReportResult{
				{Policy: "check", Result: v1alpha2.StatusFail, Message: "failed"},
			}
			var legacy client.Object
			if tc.namespace == "" {
				legacy = &v1alpha2.ClusterPolicyReport{ObjectMeta: meta, Scope: scope, Results: failures}
			} else {
				legacy = &v1alpha2.PolicyReport{ObjectMeta: meta, Scope: scope, Results: failures}
			}
			open := newOpenReport(tc.openKind, tc.namespace, "report-b",
				map[string]interface{}{"kind": tc.scopeKind, "namespace": tc.namespace, "name": "catalog"},
				map[string]interface{}{"policy": "check", "result": "fail", "message": "failed"},
			)
			open.SetLabels(map[string]string{"team": "inventory"})
			c := openReportsClient(t, legacy, open)
			// The fake client requires an index for metadata.name field selectors.
			for _, obj := range []client.Object{legacy, open} {
				require.NoError(t, fake.AddIndex(c, obj, "metadata.name", func(o client.Object) []string {
					return []string{o.GetName()}
				}))
			}

			t.Run("invalid_selector", func(t *testing.T) {
				_, err := tc.analyzer.Analyze(common.Analyzer{
					Client:        &kubernetes.Client{CtrlClient: c},
					Context:       t.Context(),
					Namespace:     tc.namespace,
					LabelSelector: "team in (",
				})
				require.Error(t, err)
			})

			prefix := ""
			if tc.namespace != "" {
				prefix = tc.namespace + "/"
			}
			for _, test := range []struct {
				name, selector, resource string
				want                     []string
			}{
				{"unfiltered", "", "", []string{prefix + "catalog", prefix + "checkout"}},
				{"selector_legacy", "team=payments", "", []string{prefix + "checkout"}},
				{"selector_openreports", "team=inventory", "", []string{prefix + "catalog"}},
				{"resource_legacy", "", "report-a", []string{prefix + "checkout"}},
				{"resource_openreports", "", "report-b", []string{prefix + "catalog"}},
				{"selector_and_resource_match", "team=payments", "report-a", []string{prefix + "checkout"}},
				{"selector_and_resource_conflict", "team=payments", "report-b", []string{}},
			} {
				t.Run(test.name, func(t *testing.T) {
					results, err := tc.analyzer.Analyze(common.Analyzer{
						Client:        &kubernetes.Client{CtrlClient: c},
						Context:       t.Context(),
						Namespace:     tc.namespace,
						LabelSelector: test.selector,
						ResourceName:  test.resource,
					})
					require.NoError(t, err)
					got := make([]string, 0, len(results))
					for _, result := range results {
						got = append(got, result.Name)
					}
					require.ElementsMatch(t, test.want, got)
				})
			}
		})
	}
}
