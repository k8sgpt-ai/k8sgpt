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
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/fatih/color"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/tools/leaderelection/resourcelock"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	"github.com/k8sgpt-ai/k8sgpt/pkg/util"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

type ServiceAnalyzer struct{}

func (ServiceAnalyzer) Analyze(a common.Analyzer) ([]common.Result, error) {

	kind := "Service"
	apiDoc := kubernetes.K8sApiReference{
		Kind: kind,
		ApiVersion: schema.GroupVersion{
			Group:   "",
			Version: "v1",
		},
		OpenapiSchema: a.OpenapiSchema,
	}

	AnalyzerErrorsMetric.DeletePartialMatch(map[string]string{
		"analyzer_name": kind,
	})

	// search all namespaces for pods that are not running
	list, err := a.Client.GetClient().CoreV1().Endpoints(a.Namespace).List(a.Context, a.ListOptions())
	if err != nil {
		return nil, err
	}

	// Only the check for missing target ports needs these, so without them the other findings still count.
	services := map[string]*v1.Service{}
	serviceList, err := a.Client.GetClient().CoreV1().Services(a.Namespace).List(a.Context, a.ListOptions())
	if err != nil {
		fmt.Fprintln(os.Stderr, color.YellowString("Skipping the target ports of Services that have endpoints: %v", err))
	} else {
		for i := range serviceList.Items {
			svc := &serviceList.Items[i]
			services[svc.Namespace+"/"+svc.Name] = svc
		}
	}

	var preAnalysis = map[string]common.PreAnalysis{}

	for _, ep := range list.Items {
		var failures []common.Failure

		// Check for empty service
		if len(ep.Subsets) == 0 {
			if _, ok := ep.Annotations[resourcelock.LeaderElectionRecordAnnotationKey]; ok {
				continue
			}

			svc, err := a.Client.GetClient().CoreV1().Services(ep.Namespace).Get(a.Context, ep.Name, metav1.GetOptions{})
			if err != nil {
				fmt.Fprintln(os.Stderr, color.YellowString("Service %s/%s does not exist", ep.Namespace, ep.Name))
				continue
			}

			portFailures := missingTargetPorts(a, svc, nil)
			failures = append(failures, portFailures...)
			selector := svc.Spec.Selector
			if len(portFailures) > 0 && len(portFailures) == len(svc.Spec.Ports) {
				selector = nil // the pods have the labels, and the wrong ports explain why there are no endpoints
			}

			// Sorted, so that the same finding reads the same in every analysis.
			// The AI cache and the Results of the operator depend on it.
			for _, k := range slices.Sorted(maps.Keys(selector)) {
				v := selector[k]
				doc := apiDoc.GetApiDocV2("spec.selector")

				failures = append(failures, common.Failure{
					Text:          fmt.Sprintf("Service has no endpoints, expected label %s=%s", k, v),
					KubernetesDoc: doc,
					Sensitive: []common.Sensitive{
						{
							Unmasked: k,
							Masked:   util.MaskString(k),
						},
						{
							Unmasked: v,
							Masked:   util.MaskString(v),
						},
					},
				})
			}
		} else {
			count := 0
			pods := []string{}
			ports := map[string]bool{} // names of the Service ports that have endpoints

			// Check through container status to check for crashes
			for _, epSubset := range ep.Subsets {
				apiDoc.Kind = "Endpoints"
				for _, port := range epSubset.Ports {
					ports[port.Name] = true
				}

				if len(epSubset.NotReadyAddresses) > 0 {
					for _, addresses := range epSubset.NotReadyAddresses {
						count++
						if addresses.TargetRef != nil {
							pods = append(pods, addresses.TargetRef.Kind+"/"+addresses.TargetRef.Name)
						}
					}
				}
			}

			if count > 0 {
				doc := apiDoc.GetApiDocV2("subsets.notReadyAddresses")

				failures = append(failures, common.Failure{
					Text:          fmt.Sprintf("Service has not ready endpoints, pods: %s, expected %d", pods, count),
					KubernetesDoc: doc,
					Sensitive:     []common.Sensitive{},
				})
			}

			if svc, ok := services[ep.Namespace+"/"+ep.Name]; ok {
				failures = append(failures, missingTargetPorts(a, svc, ports)...)
			}
		}
		// fetch event
		events, err := a.Client.GetClient().CoreV1().Events(ep.Namespace).List(a.Context,
			metav1.ListOptions{
				FieldSelector: fmt.Sprintf("involvedObject.kind=%s,involvedObject.name=%s", kind, ep.Name),
			})

		if err != nil {
			return nil, err
		}
		for _, event := range events.Items {
			if event.Type != "Normal" {
				failures = append(failures, common.Failure{
					Text: fmt.Sprintf("Service %s/%s has event %s", ep.Namespace, ep.Name, event.Message),
				})
			}
		}
		if len(failures) > 0 {
			preAnalysis[fmt.Sprintf("%s/%s", ep.Namespace, ep.Name)] = common.PreAnalysis{
				Endpoint:       ep,
				FailureDetails: failures,
			}
			AnalyzerErrorsMetric.WithLabelValues(kind, ep.Name, ep.Namespace).Set(float64(len(failures)))
		}
	}

	for key, value := range preAnalysis {
		var currentAnalysis = common.Result{
			Kind:  kind,
			Name:  key,
			Error: value.FailureDetails,
		}

		parent, found := util.GetParent(a.Client, value.Endpoint.ObjectMeta)
		if found {
			currentAnalysis.ParentObject = parent
		}
		a.Results = append(a.Results, currentAnalysis)
	}
	return a.Results, nil
}

// missingTargetPorts returns a failure for each port of the Service with a named targetPort that none of its pods has.
// Kubernetes leaves such a port out of the endpoints and sends no event about it, so connections to it fail.
// If the pods cannot be listed, it returns none, so that the other findings of the Service still count.
func missingTargetPorts(a common.Analyzer, svc *v1.Service, withEndpoints map[string]bool) []common.Failure {
	// A headless Service with addresses is skipped on purpose, because its clients can connect to the pods directly.
	// A ServiceMonitor still goes by the port name in the endpoints, so Prometheus has no target for such a port.
	if svc.Spec.ClusterIP == v1.ClusterIPNone && len(withEndpoints) > 0 {
		return nil
	}
	var missing []v1.ServicePort
	for _, port := range svc.Spec.Ports {
		if port.TargetPort.Type == intstr.String && !withEndpoints[port.Name] {
			missing = append(missing, port)
		}
	}
	// Without a selector, the endpoints do not come from the pods.
	if len(missing) == 0 || len(svc.Spec.Selector) == 0 {
		return nil
	}

	pods, err := a.Client.GetClient().CoreV1().Pods(svc.Namespace).List(a.Context, metav1.ListOptions{
		LabelSelector: labels.SelectorFromSet(svc.Spec.Selector).String(),
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, color.YellowString("Skipping the target ports of Service %s/%s: %v", svc.Namespace, svc.Name, err))
		return nil
	}
	podPorts := map[string]bool{} // like "http (TCP)"
	activePods := 0
	for _, pod := range pods.Items {
		if pod.DeletionTimestamp != nil || pod.Status.Phase == v1.PodSucceeded || pod.Status.Phase == v1.PodFailed {
			continue
		}
		activePods++
		containers := slices.Clone(pod.Spec.Containers)
		for _, c := range pod.Spec.InitContainers {
			if c.RestartPolicy != nil && *c.RestartPolicy == v1.ContainerRestartPolicyAlways {
				containers = append(containers, c)
			}
		}
		for _, c := range containers {
			for _, p := range c.Ports {
				if p.Name != "" {
					podPorts[fmt.Sprintf("%s (%s)", p.Name, p.Protocol)] = true
				}
			}
		}
	}
	if activePods == 0 {
		return nil
	}

	has := "have no named ports"
	if len(podPorts) > 0 {
		has = "only have " + strings.Join(slices.Sorted(maps.Keys(podPorts)), ", ")
	}
	apiDoc := kubernetes.K8sApiReference{
		Kind:          "Service",
		ApiVersion:    schema.GroupVersion{Group: "", Version: "v1"},
		OpenapiSchema: a.OpenapiSchema,
	}
	var failures []common.Failure
	for _, port := range missing {
		want := fmt.Sprintf("%s (%s)", port.TargetPort.StrVal, port.Protocol)
		if podPorts[want] {
			continue
		}
		failures = append(failures, common.Failure{
			Text:          fmt.Sprintf("Service port %d has no endpoints, expected a container port named %s, but the pods %s", port.Port, want, has),
			KubernetesDoc: apiDoc.GetApiDocV2("spec.ports.targetPort"),
			Sensitive:     []common.Sensitive{},
		})
	}
	return failures
}
