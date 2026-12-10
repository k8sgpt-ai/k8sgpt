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
	"fmt"
	"sort"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/util"

	"github.com/kyverno/policy-reporter-kyverno-plugin/pkg/crd/api/policyreport/v1alpha2"
)

type KyvernoAnalyzer struct {
	policyReportAnalysis  bool
	clusterReportAnalysis bool
}

// report holds the parts of a PolicyReport or ClusterPolicyReport the
// analyzer reads, so both kinds go through the same code.
type report struct {
	meta    metav1.ObjectMeta
	scope   *corev1.ObjectReference
	results []v1alpha2.PolicyReportResult
}

func (KyvernoAnalyzer) analyzePolicyReports(a common.Analyzer) ([]common.Result, error) {
	list := &v1alpha2.PolicyReportList{}
	if err := a.Client.CtrlClient.List(a.Context, list, &ctrl.ListOptions{Namespace: a.Namespace}); err != nil {
		return nil, err
	}

	reports := make([]report, 0, len(list.Items))
	for _, r := range list.Items {
		reports = append(reports, report{meta: r.ObjectMeta, scope: r.Scope, results: r.Results})
	}
	return reportResults(a, "PolicyReport", reports), nil
}

func (KyvernoAnalyzer) analyzeClusterPolicyReports(a common.Analyzer) ([]common.Result, error) {
	list := &v1alpha2.ClusterPolicyReportList{}
	if err := a.Client.CtrlClient.List(a.Context, list, &ctrl.ListOptions{}); err != nil {
		return nil, err
	}

	reports := make([]report, 0, len(list.Items))
	for _, r := range list.Items {
		reports = append(reports, report{meta: r.ObjectMeta, scope: r.Scope, results: r.Results})
	}
	return reportResults(a, "ClusterPolicyReport", reports), nil
}

// reportResults returns one result per resource with at least one fail or
// error result, in a stable order.
func reportResults(a common.Analyzer, kind string, reports []report) []common.Result {
	byName := map[string]*common.Result{}
	for _, r := range reports {
		failures := reportFailures(r.results)
		if len(failures) == 0 {
			continue
		}

		name := reportName(r)
		if existing, ok := byName[name]; ok {
			existing.Error = append(existing.Error, failures...)
			continue
		}

		parent, _ := util.GetParent(a.Client, r.meta)
		if parent == "" && r.scope != nil && r.scope.Kind != "" {
			parent = r.scope.Kind + "/" + r.scope.Name
		}
		byName[name] = &common.Result{
			Kind:         kind,
			Name:         name,
			Error:        failures,
			ParentObject: parent,
		}
	}

	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	sort.Strings(names)

	results := make([]common.Result, 0, len(a.Results)+len(names))
	results = append(results, a.Results...)
	for _, name := range names {
		results = append(results, *byName[name])
	}
	return results
}

// reportFailures turns fail and error results into failures. An error result
// means the policy could not be evaluated, so the resource was never checked.
// warn, skip and pass results are not reported.
func reportFailures(results []v1alpha2.PolicyReportResult) []common.Failure {
	var failures []common.Failure
	for _, res := range results {
		switch res.Result {
		case v1alpha2.StatusFail:
			failures = append(failures, common.Failure{
				Text:      fmt.Sprintf("policy failure: %s (message: %s)", res.Policy, res.Message),
				Sensitive: []common.Sensitive{},
			})
		case v1alpha2.StatusError:
			policy := res.Policy
			if res.Rule != "" {
				policy += "/" + res.Rule
			}
			failures = append(failures, common.Failure{
				Text:      fmt.Sprintf("policy error: %s (message: %s)", policy, res.Message),
				Sensitive: []common.Sensitive{},
			})
		}
	}
	return failures
}

// reportName names the resource a report is about. Kyverno names reports by
// the resource's UID and records the resource itself in scope.
func reportName(r report) string {
	namespace, name := r.meta.Namespace, r.meta.Name
	if r.scope != nil && r.scope.Name != "" {
		namespace, name = r.scope.Namespace, r.scope.Name
	}
	if namespace == "" {
		return name
	}
	return namespace + "/" + name
}

func (t KyvernoAnalyzer) Analyze(a common.Analyzer) ([]common.Result, error) {
	if t.policyReportAnalysis {
		return t.analyzePolicyReports(a)
	}
	if t.clusterReportAnalysis {
		return t.analyzeClusterPolicyReports(a)
	}
	return make([]common.Result, 0), nil
}
