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

package analyzer

import (
	"context"
	"testing"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	"github.com/stretchr/testify/require"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

func TestValidatingWebhookAnalyzer(t *testing.T) {
	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: fake.NewSimpleClientset(
				&v1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "Pod1",
						Namespace: "default",
						Labels: map[string]string{
							"pod": "Pod1",
						},
					},
				},
				&v1.Service{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "test-service1",
						Namespace: "default",
					},
					Spec: v1.ServiceSpec{
						Selector: map[string]string{
							"pod": "Pod1",
						},
					},
				},
				&v1.Service{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "test-service2",
						Namespace: "test",
					},
					Spec: v1.ServiceSpec{
						// No such pod exists in the test namespace
						Selector: map[string]string{
							"pod": "Pod2",
						},
					},
				},
				&v1.Service{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "test-service3",
						Namespace: "test",
					},
					Spec: v1.ServiceSpec{
						// len(service.Spec.Selector) == 0
						Selector: map[string]string{},
					},
				},
				&admissionregistrationv1.ValidatingWebhookConfiguration{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "test-validating-webhook-config",
						Namespace: "test",
					},
					Webhooks: []admissionregistrationv1.ValidatingWebhook{
						{
							// Failure: Pointing to an inactive receiver pod
							Name: "webhook1",
							ClientConfig: admissionregistrationv1.WebhookClientConfig{
								Service: &admissionregistrationv1.ServiceReference{
									Name:      "test-service1",
									Namespace: "default",
								},
							},
						},
						{
							// Failure: No active pods found in the test namespace
							Name: "webhook2",
							ClientConfig: admissionregistrationv1.WebhookClientConfig{
								Service: &admissionregistrationv1.ServiceReference{
									Name:      "test-service2",
									Namespace: "test",
								},
							},
						},
						{
							Name: "webhook3",
							ClientConfig: admissionregistrationv1.WebhookClientConfig{
								Service: &admissionregistrationv1.ServiceReference{
									Name:      "test-service3",
									Namespace: "test",
								},
							},
						},
						{
							// Failure: Service doesn't exist.
							Name: "webhook4",
							ClientConfig: admissionregistrationv1.WebhookClientConfig{
								Service: &admissionregistrationv1.ServiceReference{
									Name:      "test-service4-doesn't-exist",
									Namespace: "test",
								},
							},
						},
						{
							// Service is nil.
							Name:         "webhook5",
							ClientConfig: admissionregistrationv1.WebhookClientConfig{},
						},
					},
				},
			),
		},
		Context:   context.Background(),
		Namespace: "default",
	}

	vwAnalyzer := ValidatingWebhookAnalyzer{}
	results, err := vwAnalyzer.Analyze(config)
	require.NoError(t, err)

	// The results should contain: webhook1, webhook2, and webhook4
	resultsLen := 3
	require.Equal(t, resultsLen, len(results))
}

func TestValidatingWebhookAnalyzerLabelSelectorFiltering(t *testing.T) {
	clientSet := fake.NewSimpleClientset(
		&admissionregistrationv1.ValidatingWebhookConfiguration{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-validating-webhook-config1",
				Namespace: "default",
				Labels: map[string]string{
					"app":     "validating-webhook",
					"part-of": "test",
				},
			},
			Webhooks: []admissionregistrationv1.ValidatingWebhook{
				{
					// Failure: Pointing to an inactive receiver pod
					Name: "webhook1",
					ClientConfig: admissionregistrationv1.WebhookClientConfig{
						Service: &admissionregistrationv1.ServiceReference{
							Name:      "test-service1",
							Namespace: "default",
						},
					},
				},
			},
		},
		&admissionregistrationv1.ValidatingWebhookConfiguration{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-validating-webhook-config2",
				Namespace: "default",
			},
			Webhooks: []admissionregistrationv1.ValidatingWebhook{
				{
					// Failure: Pointing to an inactive receiver pod
					Name: "webhook1",
					ClientConfig: admissionregistrationv1.WebhookClientConfig{
						Service: &admissionregistrationv1.ServiceReference{
							Name:      "test-service1",
							Namespace: "default",
						},
					},
				},
			},
		},
	)

	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: clientSet,
		},
		Context:       context.Background(),
		Namespace:     "default",
		LabelSelector: "app=validating-webhook",
	}

	vwAnalyzer := ValidatingWebhookAnalyzer{}
	results, err := vwAnalyzer.Analyze(config)
	if err != nil {
		t.Error(err)
	}
	require.Equal(t, 1, len(results))

	config = common.Analyzer{
		Client: &kubernetes.Client{
			Client: clientSet,
		},
		Context:       context.Background(),
		Namespace:     "default",
		LabelSelector: "app=validating-webhook,part-of=test",
	}

	vwAnalyzer = ValidatingWebhookAnalyzer{}
	results, err = vwAnalyzer.Analyze(config)
	if err != nil {
		t.Error(err)
	}
	require.Equal(t, 1, len(results))
}

func TestValidatingWebhookAnalyzerPopulatesKubernetesDoc(t *testing.T) {
	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: fake.NewSimpleClientset(
				&admissionregistrationv1.ValidatingWebhookConfiguration{
					ObjectMeta: metav1.ObjectMeta{Name: "vwc"},
					Webhooks: []admissionregistrationv1.ValidatingWebhook{
						{
							Name: "vw",
							ClientConfig: admissionregistrationv1.WebhookClientConfig{
								Service: &admissionregistrationv1.ServiceReference{
									Name:      "missing-svc",
									Namespace: "default",
								},
							},
						},
					},
				},
			),
		},
		Context:       context.Background(),
		OpenapiSchema: webhookOpenapiSchema("Validating"),
	}

	results, err := ValidatingWebhookAnalyzer{}.Analyze(config)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Len(t, results[0].Error, 1)
	require.NotEmpty(t, results[0].Error[0].KubernetesDoc, "KubernetesDoc should be populated when --with-doc is used")
}

func TestValidatingWebhookAnalyzerDistinctNames(t *testing.T) {
	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: fake.NewSimpleClientset(
				&admissionregistrationv1.ValidatingWebhookConfiguration{
					ObjectMeta: metav1.ObjectMeta{Name: "config-a"},
					Webhooks: []admissionregistrationv1.ValidatingWebhook{{
						Name: "hook",
						ClientConfig: admissionregistrationv1.WebhookClientConfig{
							Service: &admissionregistrationv1.ServiceReference{Name: "missing", Namespace: "default"},
						},
					}},
				},
				&admissionregistrationv1.ValidatingWebhookConfiguration{
					ObjectMeta: metav1.ObjectMeta{Name: "config-b"},
					Webhooks: []admissionregistrationv1.ValidatingWebhook{{
						Name: "hook",
						ClientConfig: admissionregistrationv1.WebhookClientConfig{
							Service: &admissionregistrationv1.ServiceReference{Name: "missing", Namespace: "default"},
						},
					}},
				},
			),
		},
		Context: context.Background(),
	}

	results, err := ValidatingWebhookAnalyzer{}.Analyze(config)
	require.NoError(t, err)

	names := map[string]bool{}
	for _, result := range results {
		names[result.Name] = true
	}
	require.Equal(t, map[string]bool{"config-a/hook": true, "config-b/hook": true}, names)
}

// Only a NotFound means the webhook's Service is missing. When the Service
// can't be read, for example without RBAC to get Services, it must not be
// reported as missing.
func TestValidatingWebhookAnalyzerServiceGetErrorNotReportedAsMissing(t *testing.T) {
	clientset := fake.NewSimpleClientset(
		&admissionregistrationv1.ValidatingWebhookConfiguration{
			ObjectMeta: metav1.ObjectMeta{Name: "config"},
			Webhooks: []admissionregistrationv1.ValidatingWebhook{{
				Name: "hook",
				ClientConfig: admissionregistrationv1.WebhookClientConfig{
					Service: &admissionregistrationv1.ServiceReference{Name: "webhook-svc", Namespace: "default"},
				},
			}},
		},
	)
	clientset.PrependReactor("get", "services", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "services"}, "webhook-svc", nil)
	})

	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: clientset,
		},
		Context: context.Background(),
	}

	results, err := ValidatingWebhookAnalyzer{}.Analyze(config)
	require.NoError(t, err)
	require.Empty(t, results)
}

// A pod that has run to completion, such as a finished Job pod that shares
// the Service selector, is never a Service endpoint, so it must not be
// reported as an inactive webhook receiver.
func TestValidatingWebhookAnalyzerPodPhases(t *testing.T) {
	tests := []struct {
		name         string
		pods         []*v1.Pod
		wantFailures []string
	}{
		{
			name: "running pod",
			pods: []*v1.Pod{webhookBackendPod("server", v1.PodRunning)},
		},
		{
			name: "running pod alongside a succeeded pod",
			pods: []*v1.Pod{
				webhookBackendPod("server", v1.PodRunning),
				webhookBackendPod("migration-job", v1.PodSucceeded),
			},
		},
		{
			name: "only a succeeded pod",
			pods: []*v1.Pod{webhookBackendPod("migration-job", v1.PodSucceeded)},
			wantFailures: []string{
				"No active pods found within service webhook-svc as mapped to by Validating Webhook hook",
			},
		},
		{
			name: "running pod alongside a failed pod",
			pods: []*v1.Pod{
				webhookBackendPod("server", v1.PodRunning),
				webhookBackendPod("evicted", v1.PodFailed),
			},
			wantFailures: []string{
				"Validating Webhook (hook) is pointing to an inactive receiver pod (evicted)",
			},
		},
		{
			name: "pending pod",
			pods: []*v1.Pod{webhookBackendPod("server", v1.PodPending)},
			wantFailures: []string{
				"Validating Webhook (hook) is pointing to an inactive receiver pod (server)",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			objects := []runtime.Object{
				&v1.Service{
					ObjectMeta: metav1.ObjectMeta{Name: "webhook-svc", Namespace: "default"},
					Spec: v1.ServiceSpec{
						Selector: map[string]string{"app": "webhook"},
					},
				},
				&admissionregistrationv1.ValidatingWebhookConfiguration{
					ObjectMeta: metav1.ObjectMeta{Name: "config"},
					Webhooks: []admissionregistrationv1.ValidatingWebhook{{
						Name: "hook",
						ClientConfig: admissionregistrationv1.WebhookClientConfig{
							Service: &admissionregistrationv1.ServiceReference{Name: "webhook-svc", Namespace: "default"},
						},
					}},
				},
			}
			for _, pod := range tt.pods {
				objects = append(objects, pod)
			}

			config := common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(objects...),
				},
				Context: context.Background(),
			}

			results, err := ValidatingWebhookAnalyzer{}.Analyze(config)
			require.NoError(t, err)

			if len(tt.wantFailures) == 0 {
				require.Empty(t, results)
				return
			}
			require.Len(t, results, 1)
			require.Equal(t, "config/hook", results[0].Name)
			var got []string
			for _, failure := range results[0].Error {
				got = append(got, failure.Text)
			}
			require.Equal(t, tt.wantFailures, got)
		})
	}
}
