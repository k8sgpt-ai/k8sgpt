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

package analyzer

import (
	"fmt"
	"slices"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	"github.com/k8sgpt-ai/k8sgpt/pkg/util"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	v1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

type MutatingWebhookAnalyzer struct{}

func (MutatingWebhookAnalyzer) Analyze(a common.Analyzer) ([]common.Result, error) {

	kind := "MutatingWebhookConfiguration"
	apiDoc := kubernetes.K8sApiReference{
		Kind: kind,
		ApiVersion: schema.GroupVersion{
			Group:   "admissionregistration.k8s.io",
			Version: "v1",
		},
		OpenapiSchema: a.OpenapiSchema,
	}

	AnalyzerErrorsMetric.DeletePartialMatch(map[string]string{
		"analyzer_name": kind,
	})

	mutatingWebhooks, err := a.Client.GetClient().AdmissionregistrationV1().MutatingWebhookConfigurations().List(a.Context, a.ListOptions())
	if err != nil {
		return nil, err
	}

	var preAnalysis = map[string]common.PreAnalysis{}

	for _, webhookConfig := range mutatingWebhooks.Items {
		for _, webhook := range webhookConfig.Webhooks {
			var failures []common.Failure

			if webhook.ClientConfig.Service == nil {
				continue
			}
			svc := webhook.ClientConfig.Service
			// Get the service
			service, err := a.Client.GetClient().CoreV1().Services(svc.Namespace).Get(a.Context, svc.Name, v1.GetOptions{})
			if err != nil {
				// Only a NotFound means the service is missing. Any other error
				// (for example Forbidden) means it could not be checked.
				if !apierrors.IsNotFound(err) {
					continue
				}
				// If the service is not found, we can't check the pods
				failures = append(failures, common.Failure{
					Text:          fmt.Sprintf("Service %s not found as mapped to by Mutating Webhook %s", svc.Name, webhook.Name),
					KubernetesDoc: apiDoc.GetApiDocV2("webhooks.clientConfig.service"),
					Sensitive: []common.Sensitive{
						{
							Unmasked: webhookConfig.Namespace,
							Masked:   util.MaskString(webhookConfig.Namespace),
						},
						{
							Unmasked: svc.Name,
							Masked:   util.MaskString(svc.Name),
						},
					},
				})
				preAnalysis[webhookResultName(webhookConfig.Name, webhook.Name)] = common.PreAnalysis{
					MutatingWebhook: webhookConfig,
					FailureDetails:  failures,
				}
				AnalyzerErrorsMetric.WithLabelValues(kind, webhook.Name, webhookConfig.Namespace).Set(float64(len(failures)))
				continue
			}

			if failure := missingWebhookPort("Mutating Webhook", webhook.Name, svc, service); failure != nil {
				failure.KubernetesDoc = apiDoc.GetApiDocV2("webhooks.clientConfig.service.port")
				failures = append(failures, *failure)
				// Recorded here, since without a selector there are no pods to check. Findings about pods are added below.
				preAnalysis[webhookResultName(webhookConfig.Name, webhook.Name)] = common.PreAnalysis{
					MutatingWebhook: webhookConfig,
					FailureDetails:  failures,
				}
				AnalyzerErrorsMetric.WithLabelValues(kind, webhook.Name, webhookConfig.Namespace).Set(float64(len(failures)))
			}

			// When Service selectors are empty we defer to service analyser
			if len(service.Spec.Selector) == 0 {
				continue
			}
			// Get pods within service
			pods, err := a.Client.GetClient().CoreV1().Pods(svc.Namespace).List(a.Context, v1.ListOptions{
				LabelSelector: util.MapToString(service.Spec.Selector),
			})
			if err != nil {
				return nil, err
			}

			// A pod that ran to completion, such as a finished Job pod that
			// shares the selector, is never a Service endpoint and says nothing
			// about the webhook's receivers.
			var activePods []corev1.Pod
			for _, pod := range pods.Items {
				if pod.Status.Phase == corev1.PodSucceeded {
					continue
				}
				activePods = append(activePods, pod)
			}

			if len(activePods) == 0 {
				failures = append(failures, common.Failure{
					Text:          fmt.Sprintf("No active pods found within service %s as mapped to by Mutating Webhook %s", svc.Name, webhook.Name),
					KubernetesDoc: apiDoc.GetApiDocV2("webhooks.clientConfig.service"),
					Sensitive: []common.Sensitive{
						{
							Unmasked: webhookConfig.Namespace,
							Masked:   util.MaskString(webhookConfig.Namespace),
						},
					},
				})

			}
			for _, pod := range activePods {
				if pod.Status.Phase != "Running" {
					doc := apiDoc.GetApiDocV2("webhooks")
					failures = append(failures, common.Failure{
						Text: fmt.Sprintf(
							"Mutating Webhook (%s) is pointing to an inactive receiver pod (%s)",
							webhook.Name,
							pod.Name,
						),
						KubernetesDoc: doc,
						Sensitive: []common.Sensitive{
							{
								Unmasked: webhookConfig.Namespace,
								Masked:   util.MaskString(webhookConfig.Namespace),
							},
							{
								Unmasked: webhook.Name,
								Masked:   util.MaskString(webhook.Name),
							},
							{
								Unmasked: pod.Name,
								Masked:   util.MaskString(pod.Name),
							},
						},
					})
				}
			}
			if len(failures) > 0 {
				preAnalysis[webhookResultName(webhookConfig.Name, webhook.Name)] = common.PreAnalysis{
					MutatingWebhook: webhookConfig,
					FailureDetails:  failures,
				}
				AnalyzerErrorsMetric.WithLabelValues(kind, webhook.Name, webhookConfig.Namespace).Set(float64(len(failures)))
			}
		}
	}
	for key, value := range preAnalysis {
		var currentAnalysis = common.Result{
			Kind:  kind,
			Name:  key,
			Error: value.FailureDetails,
		}

		parent, found := util.GetParent(a.Client, value.MutatingWebhook.ObjectMeta)
		if found {
			currentAnalysis.ParentObject = parent
		}
		a.Results = append(a.Results, currentAnalysis)
	}

	return a.Results, nil
}

// webhookResultName keys a webhook finding by its configuration. These
// configurations are cluster-scoped, so ObjectMeta.Namespace is empty and
// webhook names only have to be unique inside one configuration.
func webhookResultName(configName, webhookName string) string {
	return configName + "/" + webhookName
}

// missingWebhookPort returns a failure if the Service of a webhook does not have the port that the API server calls.
// Then no call reaches the webhook, whatever the state of its pods.
func missingWebhookPort(webhookKind, webhookName string, ref *admissionregistrationv1.ServiceReference, service *corev1.Service) *common.Failure {
	// The API server uses the port of an ExternalName Service as it is. Only a headless Service can be without ports.
	if service.Spec.Type == corev1.ServiceTypeExternalName || len(service.Spec.Ports) == 0 {
		return nil
	}
	want := int32(443) // the default of the API server
	if ref.Port != nil {
		want = *ref.Port
	}
	if slices.ContainsFunc(service.Spec.Ports, func(port corev1.ServicePort) bool { return port.Port == want }) {
		return nil
	}
	return &common.Failure{
		Text: fmt.Sprintf("%s %s calls port %d of the service %s/%s, but the service %s",
			webhookKind, webhookName, want, ref.Namespace, ref.Name, describeServicePorts(service)),
		Sensitive: []common.Sensitive{
			{
				Unmasked: webhookName,
				Masked:   util.MaskString(webhookName),
			},
			{
				Unmasked: ref.Namespace,
				Masked:   util.MaskString(ref.Namespace),
			},
			{
				Unmasked: ref.Name,
				Masked:   util.MaskString(ref.Name),
			},
		},
	}
}
