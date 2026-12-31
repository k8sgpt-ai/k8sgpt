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
	"fmt"
	"testing"

	openapi_v2 "github.com/google/gnostic/openapiv2"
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

func TestMutatingWebhookAnalyzer(t *testing.T) {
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
				&admissionregistrationv1.MutatingWebhookConfiguration{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "test-mutating-webhook-config",
						Namespace: "test",
					},
					Webhooks: []admissionregistrationv1.MutatingWebhook{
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

	mwAnalyzer := MutatingWebhookAnalyzer{}
	results, err := mwAnalyzer.Analyze(config)
	require.NoError(t, err)

	// The results should contain: webhook1, webhook2, and webhook4
	resultsLen := 3
	require.Equal(t, resultsLen, len(results))
}

func TestMutatingWebhookAnalyzerLabelSelectorFiltering(t *testing.T) {
	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: fake.NewSimpleClientset(
				&v1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "Pod1",
						Namespace: "default",
						Labels: map[string]string{
							"app": "mutating-webhook",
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
							"app": "mutating-webhook",
						},
					},
				},
				&admissionregistrationv1.MutatingWebhookConfiguration{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "test-mutating-webhook-config",
						Namespace: "default",
						Labels: map[string]string{
							"app": "mutating-webhook",
						},
					},
					Webhooks: []admissionregistrationv1.MutatingWebhook{
						{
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
				&admissionregistrationv1.MutatingWebhookConfiguration{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "test-mutating-webhook-config2",
						Namespace: "default",
					},
					Webhooks: []admissionregistrationv1.MutatingWebhook{
						{
							Name: "webhook2",
							ClientConfig: admissionregistrationv1.WebhookClientConfig{
								Service: &admissionregistrationv1.ServiceReference{
									Name:      "test-service1",
									Namespace: "default",
								},
							},
						},
					},
				},
			),
		},
		Context:       context.Background(),
		Namespace:     "default",
		LabelSelector: "app=mutating-webhook",
	}

	mwAnalyzer := MutatingWebhookAnalyzer{}
	results, err := mwAnalyzer.Analyze(config)
	require.NoError(t, err)
	require.Equal(t, 1, len(results))
	require.Equal(t, "test-mutating-webhook-config/webhook1", results[0].Name)
}

// webhookOpenapiSchema mirrors the shape the API server returns for
// MutatingWebhookConfiguration: no spec, a webhooks list, and the service
// reference nested under clientConfig.
func webhookOpenapiSchema(kind string) *openapi_v2.Document {
	strSchema := func(desc string) *openapi_v2.Schema {
		return &openapi_v2.Schema{
			Description: desc,
			Type:        &openapi_v2.TypeItem{Value: []string{"string"}},
		}
	}
	ref := func(name string) *openapi_v2.Schema {
		return &openapi_v2.Schema{XRef: "#/definitions/" + name}
	}

	return &openapi_v2.Document{
		Definitions: &openapi_v2.Definitions{
			AdditionalProperties: []*openapi_v2.NamedSchema{
				{
					Name: "io.k8s.api.admissionregistration.v1." + kind + "WebhookConfiguration",
					Value: &openapi_v2.Schema{
						Properties: &openapi_v2.Properties{
							AdditionalProperties: []*openapi_v2.NamedSchema{
								{
									Name: "webhooks",
									Value: &openapi_v2.Schema{
										Items: &openapi_v2.ItemsItem{
											Schema: []*openapi_v2.Schema{
												ref("io.k8s.api.admissionregistration.v1." + kind + "Webhook"),
											},
										},
									},
								},
							},
						},
					},
				},
				{
					Name: "io.k8s.api.admissionregistration.v1." + kind + "Webhook",
					Value: &openapi_v2.Schema{
						Properties: &openapi_v2.Properties{
							AdditionalProperties: []*openapi_v2.NamedSchema{
								{
									Name:  "clientConfig",
									Value: ref("io.k8s.api.admissionregistration.v1.WebhookClientConfig"),
								},
							},
						},
					},
				},
				{
					Name: "io.k8s.api.admissionregistration.v1.WebhookClientConfig",
					Value: &openapi_v2.Schema{
						Properties: &openapi_v2.Properties{
							AdditionalProperties: []*openapi_v2.NamedSchema{
								{
									Name:  "service",
									Value: strSchema("`service` is a reference to the service for this webhook."),
								},
							},
						},
					},
				},
			},
		},
	}
}

func TestMutatingWebhookAnalyzerPopulatesKubernetesDoc(t *testing.T) {
	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: fake.NewSimpleClientset(
				&admissionregistrationv1.MutatingWebhookConfiguration{
					ObjectMeta: metav1.ObjectMeta{Name: "mwc"},
					Webhooks: []admissionregistrationv1.MutatingWebhook{
						{
							Name: "mw",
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
		OpenapiSchema: webhookOpenapiSchema("Mutating"),
	}

	results, err := MutatingWebhookAnalyzer{}.Analyze(config)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Len(t, results[0].Error, 1)
	require.NotEmpty(t, results[0].Error[0].KubernetesDoc, "KubernetesDoc should be populated when --with-doc is used")
}

func TestMutatingWebhookAnalyzerDistinctNames(t *testing.T) {
	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: fake.NewSimpleClientset(
				&admissionregistrationv1.MutatingWebhookConfiguration{
					ObjectMeta: metav1.ObjectMeta{Name: "config-a"},
					Webhooks: []admissionregistrationv1.MutatingWebhook{{
						Name: "hook",
						ClientConfig: admissionregistrationv1.WebhookClientConfig{
							Service: &admissionregistrationv1.ServiceReference{Name: "missing", Namespace: "default"},
						},
					}},
				},
				&admissionregistrationv1.MutatingWebhookConfiguration{
					ObjectMeta: metav1.ObjectMeta{Name: "config-b"},
					Webhooks: []admissionregistrationv1.MutatingWebhook{{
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

	results, err := MutatingWebhookAnalyzer{}.Analyze(config)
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
func TestMutatingWebhookAnalyzerServiceGetErrorNotReportedAsMissing(t *testing.T) {
	clientset := fake.NewSimpleClientset(
		&admissionregistrationv1.MutatingWebhookConfiguration{
			ObjectMeta: metav1.ObjectMeta{Name: "config"},
			Webhooks: []admissionregistrationv1.MutatingWebhook{{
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

	results, err := MutatingWebhookAnalyzer{}.Analyze(config)
	require.NoError(t, err)
	require.Empty(t, results)
}

// webhookBackendPod returns a pod in the default namespace that matches the
// app=webhook selector used by the pod phase tests.
func webhookBackendPod(name string, phase v1.PodPhase) *v1.Pod {
	return &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: "default",
			Labels:    map[string]string{"app": "webhook"},
		},
		Status: v1.PodStatus{Phase: phase},
	}
}

// A pod that has run to completion, such as a finished Job pod that shares
// the Service selector, is never a Service endpoint, so it must not be
// reported as an inactive webhook receiver.
func TestMutatingWebhookAnalyzerPodPhases(t *testing.T) {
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
				"No active pods found within service webhook-svc as mapped to by Mutating Webhook hook",
			},
		},
		{
			name: "running pod alongside a failed pod",
			pods: []*v1.Pod{
				webhookBackendPod("server", v1.PodRunning),
				webhookBackendPod("evicted", v1.PodFailed),
			},
			wantFailures: []string{
				"Mutating Webhook (hook) is pointing to an inactive receiver pod (evicted)",
			},
		},
		{
			name: "pending pod",
			pods: []*v1.Pod{webhookBackendPod("server", v1.PodPending)},
			wantFailures: []string{
				"Mutating Webhook (hook) is pointing to an inactive receiver pod (server)",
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
				&admissionregistrationv1.MutatingWebhookConfiguration{
					ObjectMeta: metav1.ObjectMeta{Name: "config"},
					Webhooks: []admissionregistrationv1.MutatingWebhook{{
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

			results, err := MutatingWebhookAnalyzer{}.Analyze(config)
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

func TestWebhookAnalyzersServicePort(t *testing.T) {
	port := func(n int32) *int32 { return &n }
	https := v1.ServiceSpec{
		Selector: map[string]string{"app": "webhook"},
		Ports:    []v1.ServicePort{{Name: "https", Port: 8443}, {Port: 9090}},
	}
	noSelector := https
	noSelector.Selector = nil
	headless := v1.ServiceSpec{Selector: https.Selector, ClusterIP: v1.ClusterIPNone}
	external := v1.ServiceSpec{Type: v1.ServiceTypeExternalName, ExternalName: "example.com", Ports: https.Ports}
	running := webhookBackendPod("server", v1.PodRunning)

	tests := []struct {
		name string
		spec v1.ServiceSpec
		port *int32 // of the webhook
		pods []runtime.Object
		want []string // failure texts after "Validating Webhook" or "Mutating Webhook"
	}{
		{name: "port of the service", spec: https, port: port(8443), pods: []runtime.Object{running}},
		{
			name: "port that the service does not have",
			spec: https,
			port: port(8444),
			pods: []runtime.Object{running},
			want: []string{"%s hook calls port 8444 of the service default/webhook-svc, but the service only has 8443 (https), 9090"},
		},
		{
			name: "no port, so 443",
			spec: https,
			pods: []runtime.Object{running},
			want: []string{"%s hook calls port 443 of the service default/webhook-svc, but the service only has 8443 (https), 9090"},
		},
		{
			name: "service without a selector",
			spec: noSelector,
			want: []string{"%s hook calls port 443 of the service default/webhook-svc, but the service only has 8443 (https), 9090"},
		},
		{
			name: "findings about pods are kept",
			spec: https,
			want: []string{
				"%s hook calls port 443 of the service default/webhook-svc, but the service only has 8443 (https), 9090",
				"No active pods found within service webhook-svc as mapped to by %s hook",
			},
		},
		{name: "ExternalName service", spec: external},
		{name: "headless service without ports", spec: headless, pods: []runtime.Object{running}},
	}
	for _, tt := range tests {
		clientConfig := admissionregistrationv1.WebhookClientConfig{
			Service: &admissionregistrationv1.ServiceReference{Name: "webhook-svc", Namespace: "default", Port: tt.port},
		}
		meta := metav1.ObjectMeta{Name: "config"}
		for kind, webhook := range map[string]struct {
			analyzer common.IAnalyzer
			config   runtime.Object
		}{
			"Validating Webhook": {ValidatingWebhookAnalyzer{}, &admissionregistrationv1.ValidatingWebhookConfiguration{
				ObjectMeta: meta,
				Webhooks:   []admissionregistrationv1.ValidatingWebhook{{Name: "hook", ClientConfig: clientConfig}},
			}},
			"Mutating Webhook": {MutatingWebhookAnalyzer{}, &admissionregistrationv1.MutatingWebhookConfiguration{
				ObjectMeta: meta,
				Webhooks:   []admissionregistrationv1.MutatingWebhook{{Name: "hook", ClientConfig: clientConfig}},
			}},
		} {
			t.Run(tt.name+" for a "+kind, func(t *testing.T) {
				service := &v1.Service{ObjectMeta: metav1.ObjectMeta{Name: "webhook-svc", Namespace: "default"}, Spec: tt.spec}
				objects := append([]runtime.Object{service, webhook.config}, tt.pods...)
				results, err := webhook.analyzer.Analyze(common.Analyzer{
					Client:  &kubernetes.Client{Client: fake.NewSimpleClientset(objects...)},
					Context: context.Background(),
				})
				require.NoError(t, err)

				var want, got []string
				for _, text := range tt.want {
					want = append(want, fmt.Sprintf(text, kind))
				}
				for _, result := range results {
					require.Equal(t, "config/hook", result.Name)
					for _, failure := range result.Error {
						got = append(got, failure.Text)
					}
				}
				require.Equal(t, want, got)
			})
		}
	}
}
