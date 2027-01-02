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

package analysis

import (
	"context"
	"testing"

	"github.com/k8sgpt-ai/k8sgpt/pkg/analyzer"
	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// The Security analyzer puts the privileged container's name in its finding
// text, but that name is not part of the result's namespace/name identity, so
// under --anonymize it has to be declared in Failure.Sensitive or it reaches the
// AI provider in cleartext. This checks the prompt the provider would actually
// receive, for app and ephemeral containers.
func TestGetAIResultsAnonymizesPrivilegedContainerName(t *testing.T) {
	privileged := func(b bool) *bool { return &b }

	tests := []struct {
		name string
		pod  *corev1.Pod
	}{
		{
			name: "app container",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "checkout-7d9f", Namespace: "prod"},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{
						{Name: "topsecret-sidecar", SecurityContext: &corev1.SecurityContext{Privileged: privileged(true)}},
					},
				},
			},
		},
		{
			name: "ephemeral container",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "checkout-7d9f", Namespace: "prod"},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{{Name: "app"}},
					EphemeralContainers: []corev1.EphemeralContainer{
						{EphemeralContainerCommon: corev1.EphemeralContainerCommon{
							Name:            "topsecret-sidecar",
							SecurityContext: &corev1.SecurityContext{Privileged: privileged(true)},
						}},
					},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			results, err := analyzer.SecurityAnalyzer{}.Analyze(common.Analyzer{
				Client:    &kubernetes.Client{Client: fake.NewSimpleClientset(tt.pod)},
				Context:   context.Background(),
				Namespace: "prod",
			})
			require.NoError(t, err)

			var podResult *common.Result
			for i := range results {
				if results[i].Kind == "Security/Pod" {
					podResult = &results[i]
				}
			}
			require.NotNil(t, podResult, "expected a Security/Pod finding for the privileged container")
			require.Contains(t, podResult.Error[0].Text, "topsecret-sidecar",
				"precondition: the finding names the container")

			client := &recordingAIClient{}
			a := Analysis{
				AIClient: client,
				Cache:    newDisabledCache(),
				Results:  []common.Result{*podResult},
			}
			require.NoError(t, a.GetAIResults("json", true))

			require.NotContains(t, client.prompt, "topsecret-sidecar",
				"privileged container name was sent to the AI provider despite --anonymize")
			// Masking is reversed on the way back, so the user still reads the real name.
			require.Contains(t, a.Results[0].Details, "topsecret-sidecar")
		})
	}
}
