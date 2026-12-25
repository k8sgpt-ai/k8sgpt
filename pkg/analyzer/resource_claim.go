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

package analyzer

import (
	"fmt"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	"github.com/k8sgpt-ai/k8sgpt/pkg/util"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// ResourceClaimAnalyzer reports ResourceClaims that reference missing
// DeviceClasses and therefore cannot be allocated by the DRA scheduler.
type ResourceClaimAnalyzer struct{}

func (ResourceClaimAnalyzer) Analyze(a common.Analyzer) ([]common.Result, error) {
	const kind = "ResourceClaim"

	AnalyzerErrorsMetric.DeletePartialMatch(map[string]string{
		"analyzer_name": kind,
	})

	apiDoc := kubernetes.K8sApiReference{
		Kind: kind,
		ApiVersion: schema.GroupVersion{
			Group:   "resource.k8s.io",
			Version: "v1",
		},
		OpenapiSchema: a.OpenapiSchema,
	}

	client := a.Client.GetClient().ResourceV1()

	// DeviceClass is cluster-scoped. Do not apply claim name or label selectors
	// here: they limit which claims are analyzed, but must not hide a referenced
	// DeviceClass and turn it into a false missing-reference finding.
	deviceClasses, err := client.DeviceClasses().List(a.Context, metav1.ListOptions{})
	if err != nil {
		// Clusters older than 1.34 serve DRA only at a beta version.
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("the cluster does not serve resource.k8s.io/v1, this analyzer needs Kubernetes 1.34 or newer: %w", err)
		}
		return nil, err
	}

	knownDeviceClasses := make(map[string]struct{}, len(deviceClasses.Items))
	for _, deviceClass := range deviceClasses.Items {
		knownDeviceClasses[deviceClass.Name] = struct{}{}
	}

	claims, err := client.ResourceClaims(a.Namespace).List(a.Context, a.ListOptions())
	if err != nil {
		return nil, err
	}

	var results []common.Result
	for _, claim := range claims.Items {
		var failures []common.Failure
		reportedDeviceClasses := make(map[string]struct{})

		// A request names its DeviceClass either in exactly or, when it uses a
		// prioritized list (firstAvailable), in each of its subrequests.
		type deviceClassReference struct {
			name  string
			field string
		}
		var references []deviceClassReference
		for _, request := range claim.Spec.Devices.Requests {
			if request.Exactly != nil {
				references = append(references, deviceClassReference{
					name:  request.Exactly.DeviceClassName,
					field: "spec.devices.requests.exactly.deviceClassName",
				})
			}
			for _, subRequest := range request.FirstAvailable {
				references = append(references, deviceClassReference{
					name:  subRequest.DeviceClassName,
					field: "spec.devices.requests.firstAvailable.deviceClassName",
				})
			}
		}

		for _, reference := range references {
			if reference.name == "" {
				continue
			}
			if _, ok := knownDeviceClasses[reference.name]; ok {
				continue
			}
			if _, ok := reportedDeviceClasses[reference.name]; ok {
				continue
			}
			reportedDeviceClasses[reference.name] = struct{}{}

			failures = append(failures, common.Failure{
				Text: fmt.Sprintf(
					"ResourceClaim %s references DeviceClass %s which does not exist.",
					claim.Name,
					reference.name,
				),
				KubernetesDoc: apiDoc.GetApiDocV2(reference.field),
				Sensitive: []common.Sensitive{
					{
						Unmasked: claim.Name,
						Masked:   util.MaskString(claim.Name),
					},
					{
						Unmasked: reference.name,
						Masked:   util.MaskString(reference.name),
					},
				},
			})
		}

		if len(failures) == 0 {
			continue
		}

		name := fmt.Sprintf("%s/%s", claim.Namespace, claim.Name)
		results = append(results, common.Result{
			Kind:  kind,
			Name:  name,
			Error: failures,
		})
		AnalyzerErrorsMetric.WithLabelValues(kind, claim.Name, claim.Namespace).Set(float64(len(failures)))
	}

	return results, nil
}
