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
	"strings"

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
// error result, in a stable order. Reports are merged per resource, keyed on
// the scope's API group and kind as well as its name, so a Deployment and a
// Service with the same name keep separate findings.
func reportResults(a common.Analyzer, kind string, reports []report) []common.Result {
	type resourceKey struct {
		name, group, kind string
	}
	byResource := map[resourceKey]*common.Result{}
	for _, r := range reports {
		failures := reportFailures(r.results)
		if len(failures) == 0 {
			continue
		}

		key := resourceKey{name: reportName(r)}
		if r.scope != nil {
			key.group, key.kind = scopeGroup(r.scope.APIVersion), r.scope.Kind
		}
		if existing, ok := byResource[key]; ok {
			existing.Error = append(existing.Error, failures...)
			continue
		}

		parent, _ := util.GetParent(a.Client, r.meta)
		if parent == "" && r.scope != nil && r.scope.Kind != "" {
			parent = r.scope.Kind + "/" + r.scope.Name
		}
		byResource[key] = &common.Result{
			Kind:         kind,
			Name:         key.name,
			Error:        failures,
			ParentObject: parent,
		}
	}

	keys := make([]resourceKey, 0, len(byResource))
	for key := range byResource {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].name != keys[j].name {
			return keys[i].name < keys[j].name
		}
		if keys[i].kind != keys[j].kind {
			return keys[i].kind < keys[j].kind
		}
		return keys[i].group < keys[j].group
	})

	results := make([]common.Result, 0, len(a.Results)+len(keys))
	results = append(results, a.Results...)
	for _, key := range keys {
		results = append(results, *byResource[key])
	}
	return results
}

// scopeGroup returns the API group of a scope's apiVersion ("" for the core
// group).
func scopeGroup(apiVersion string) string {
	if group, _, found := strings.Cut(apiVersion, "/"); found {
		return group
	}
	return ""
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
