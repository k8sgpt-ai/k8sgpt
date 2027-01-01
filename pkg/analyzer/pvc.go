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

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/util"
	appsv1 "k8s.io/api/core/v1"
)

type PvcAnalyzer struct{}

func (PvcAnalyzer) Analyze(a common.Analyzer) ([]common.Result, error) {

	kind := "PersistentVolumeClaim"

	AnalyzerErrorsMetric.DeletePartialMatch(map[string]string{
		"analyzer_name": kind,
	})

	// search all namespaces for pods that are not running
	list, err := a.Client.GetClient().CoreV1().PersistentVolumeClaims(a.Namespace).List(a.Context, a.ListOptions())
	if err != nil {
		return nil, err
	}

	var preAnalysis = map[string]common.PreAnalysis{}
	consumers := newWaitingConsumers(a)

	for _, pvc := range list.Items {
		var failures []common.Failure

		// Check for Pending PVCs
		if pvc.Status.Phase == appsv1.ClaimPending {

			// parse the event log and append details. While a claim is pending, the
			// PV controller keeps sending ExternalProvisioning events, so the
			// failure is often not the latest event of the claim. When a newer
			// WaitForFirstConsumer follows the failure, the claim only waits for
			// its first pod.
			evt, err := util.FetchLatestEvent(a.Context, a.Client, appsv1.ObjectReference{
				Kind:      kind,
				Namespace: pvc.Namespace,
				Name:      pvc.Name,
				UID:       pvc.UID,
			}, "ProvisioningFailed", "FailedBinding", "WaitForFirstConsumer")
			if err != nil || evt == nil {
				continue
			}
			if evt.Reason != "WaitForFirstConsumer" && evt.Message != "" {
				failures = append(failures, common.Failure{
					Text:      evt.Message,
					Sensitive: []common.Sensitive{},
				})
			}
			// The event says the claim waits for its first pod, which is wrong
			// once a pod with a node waits for it, so say that instead.
			if evt.Reason == "WaitForFirstConsumer" {
				if pod := consumers.podFor(pvc); pod != nil {
					failures = append(failures, common.Failure{
						Text: fmt.Sprintf("PersistentVolumeClaim %s is still Pending although pod %s, already assigned to a node, mounts it: a claim with volumeBindingMode WaitForFirstConsumer is only provisioned for a pod that the scheduler places", pvc.Name, pod.Name),
						Sensitive: []common.Sensitive{
							{
								Unmasked: pvc.Name,
								Masked:   util.MaskString(pvc.Name),
							},
							{
								Unmasked: pod.Name,
								Masked:   util.MaskString(pod.Name),
							},
						},
					})
				}
			}
		}

		// A bound claim turns Lost when its PersistentVolume is deleted or bound
		// to another claim. Report it from the phase alone, since events expire
		// while the claim stays Lost.
		if pvc.Status.Phase == appsv1.ClaimLost {
			failures = append(failures, common.Failure{
				Text: fmt.Sprintf("PersistentVolumeClaim %s is in Lost state: its PersistentVolume %s no longer exists or is bound to another claim", pvc.Name, pvc.Spec.VolumeName),
				Sensitive: []common.Sensitive{
					{
						Unmasked: pvc.Name,
						Masked:   util.MaskString(pvc.Name),
					},
					{
						Unmasked: pvc.Spec.VolumeName,
						Masked:   util.MaskString(pvc.Spec.VolumeName),
					},
				},
			})
		}
		if len(failures) > 0 {
			preAnalysis[fmt.Sprintf("%s/%s", pvc.Namespace, pvc.Name)] = common.PreAnalysis{
				PersistentVolumeClaim: pvc,
				FailureDetails:        failures,
			}
			AnalyzerErrorsMetric.WithLabelValues(kind, pvc.Name, pvc.Namespace).Set(float64(len(failures)))
		}
	}

	for key, value := range preAnalysis {
		var currentAnalysis = common.Result{
			Kind:  kind,
			Name:  key,
			Error: value.FailureDetails,
		}

		parent, found := util.GetParent(a.Client, value.PersistentVolumeClaim.ObjectMeta)
		if found {
			currentAnalysis.ParentObject = parent
		}
		a.Results = append(a.Results, currentAnalysis)
	}

	return a.Results, nil
}
