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
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	kedaSchema "github.com/kedacore/keda/v2/apis/keda/v1alpha1"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
)

// newFilteringKedaServer serves two broken ScaledObjects and two broken
// ScaledJobs and applies labelSelector and fieldSelector like the API server.
func newFilteringKedaServer(t *testing.T) *httptest.Server {
	t.Helper()
	metas := []metav1.ObjectMeta{
		{Name: "orders", Namespace: "default", Labels: map[string]string{"team": "a"}},
		{Name: "billing", Namespace: "default", Labels: map[string]string{"team": "b"}},
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		labelSel, err := labels.Parse(r.URL.Query().Get("labelSelector"))
		if err != nil {
			t.Errorf("labelSelector: %v", err)
		}
		fieldSel, err := fields.ParseSelector(r.URL.Query().Get("fieldSelector"))
		if err != nil {
			t.Errorf("fieldSelector: %v", err)
		}
		sos := kedaSchema.ScaledObjectList{TypeMeta: metav1.TypeMeta{Kind: "ScaledObjectList", APIVersion: "keda.sh/v1alpha1"}}
		sjs := kedaSchema.ScaledJobList{TypeMeta: metav1.TypeMeta{Kind: "ScaledJobList", APIVersion: "keda.sh/v1alpha1"}}
		for _, m := range metas {
			if !labelSel.Matches(labels.Set(m.Labels)) || !fieldSel.Matches(fields.Set{"metadata.name": m.Name}) {
				continue
			}
			// The target Deployment does not exist, so the ScaledObject is reported.
			sos.Items = append(sos.Items, kedaSchema.ScaledObject{ObjectMeta: m, Spec: kedaSchema.ScaledObjectSpec{
				ScaleTargetRef: &kedaSchema.ScaleTarget{Name: m.Name},
			}})
			// No jobTargetRef, so the ScaledJob is reported.
			sjs.Items = append(sjs.Items, kedaSchema.ScaledJob{ObjectMeta: m})
		}
		var list any = sos
		if strings.HasSuffix(r.URL.Path, "/scaledjobs") {
			list = sjs
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(list); err != nil {
			t.Errorf("encoding list: %v", err)
		}
	}))
}

func TestKedaAnalyzersHonorFilters(t *testing.T) {
	srv := newFilteringKedaServer(t)
	defer srv.Close()

	analyzers := map[string]common.IAnalyzer{
		"ScaledObject": &ScaledObjectAnalyzer{},
		"ScaledJob":    &ScaledJobAnalyzer{},
	}
	filters := []struct {
		name          string
		labelSelector string
		resourceName  string
		want          []string
	}{
		{name: "no filter", want: []string{"default/orders", "default/billing"}},
		{name: "selector", labelSelector: "team=a", want: []string{"default/orders"}},
		{name: "resource", resourceName: "orders", want: []string{"default/orders"}},
	}
	for kind, analyzer := range analyzers {
		for _, f := range filters {
			t.Run(kind+"/"+f.name, func(t *testing.T) {
				results, err := analyzer.Analyze(common.Analyzer{
					Client:        &kubernetes.Client{Client: fake.NewSimpleClientset(), Config: &rest.Config{Host: srv.URL}},
					Context:       context.Background(),
					Namespace:     "default",
					LabelSelector: f.labelSelector,
					ResourceName:  f.resourceName,
				})
				require.NoError(t, err)
				var got []string
				for _, r := range results {
					got = append(got, r.Name)
				}
				require.ElementsMatch(t, f.want, got)
			})
		}
	}
}
