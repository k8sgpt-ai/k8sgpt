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
	"strings"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	"github.com/k8sgpt-ai/k8sgpt/pkg/util"
	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// scalingLimitedTooFewReplicas is the reason the HPA controller sets on the
// ScalingLimited condition when the raw replica calculation is below
// spec.minReplicas. Kubernetes does not export these reason strings, so the
// value is mirrored here.
const scalingLimitedTooFewReplicas = "TooFewReplicas"

// scalingActiveScalingDisabled is the reason the HPA controller sets on the
// ScalingActive condition when the scale target was set to zero replicas.
const scalingActiveScalingDisabled = "ScalingDisabled"

type HpaAnalyzer struct{}

func (HpaAnalyzer) Analyze(a common.Analyzer) ([]common.Result, error) {

	kind := "HorizontalPodAutoscaler"
	apiDoc := kubernetes.K8sApiReference{
		Kind: kind,
		ApiVersion: schema.GroupVersion{
			Group:   "autoscaling",
			Version: "v2",
		},
		OpenapiSchema: a.OpenapiSchema,
	}

	AnalyzerErrorsMetric.DeletePartialMatch(map[string]string{
		"analyzer_name": kind,
	})

	list, err := a.Client.GetClient().AutoscalingV2().HorizontalPodAutoscalers(a.Namespace).List(a.Context, a.ListOptions())
	if err != nil {
		return nil, err
	}

	var preAnalysis = map[string]common.PreAnalysis{}

	for _, hpa := range list.Items {
		var failures []common.Failure

		//check the error from status field
		conditions := hpa.Status.Conditions
		for _, condition := range conditions {
			// https://kubernetes.io/docs/tasks/run-application/horizontal-pod-autoscale-walkthrough/#appendix-horizontal-pod-autoscaler-status-conditions
			switch condition.Type {
			case autoscalingv2.ScalingLimited:
				if condition.Status != corev1.ConditionTrue {
					break
				}
				// An HPA sitting at its minimum replica count always reports
				// ScalingLimited=True with reason TooFewReplicas. That is the
				// replica floor working as designed, not a fault.
				atMinReplicas := hpa.Spec.MinReplicas != nil &&
					hpa.Status.DesiredReplicas == *hpa.Spec.MinReplicas
				if condition.Reason == scalingLimitedTooFewReplicas && atMinReplicas {
					break
				}
				failures = append(failures, common.Failure{
					Text:      condition.Message,
					Sensitive: []common.Sensitive{},
				})
			case autoscalingv2.ScaledToZero:
				// ScaledToZero only says whether the HPA controller scaled the
				// target to zero. With the HPAScaleToZero feature gate, on by
				// default since Kubernetes 1.37, it is set on every rescale and
				// False is the normal state, so neither value is a fault.
			default:
				// Setting the target to zero replicas is the documented way to
				// pause an HPA, and KEDA scales idle workloads to zero.
				scalingDisabled := condition.Type == autoscalingv2.ScalingActive &&
					condition.Reason == scalingActiveScalingDisabled
				if condition.Status == corev1.ConditionFalse && !scalingDisabled {
					failures = append(failures, common.Failure{
						Text:      condition.Message,
						Sensitive: []common.Sensitive{},
					})
				}
			}
		}

		// check ScaleTargetRef exist
		scaleTargetRef := hpa.Spec.ScaleTargetRef
		var podInfo PodInfo
		var targetErr error
		supportedKind := true

		switch strings.ToLower(scaleTargetRef.Kind) {
		case "deployment":
			deployment, err := a.Client.GetClient().AppsV1().Deployments(hpa.Namespace).Get(a.Context, scaleTargetRef.Name, metav1.GetOptions{})
			targetErr = err
			if err == nil {
				podInfo = DeploymentInfo{deployment}
			}
		case "replicationcontroller":
			rc, err := a.Client.GetClient().CoreV1().ReplicationControllers(hpa.Namespace).Get(a.Context, scaleTargetRef.Name, metav1.GetOptions{})
			targetErr = err
			if err == nil {
				podInfo = ReplicationControllerInfo{rc}
			}
		case "replicaset":
			rs, err := a.Client.GetClient().AppsV1().ReplicaSets(hpa.Namespace).Get(a.Context, scaleTargetRef.Name, metav1.GetOptions{})
			targetErr = err
			if err == nil {
				podInfo = ReplicaSetInfo{rs}
			}
		case "statefulset":
			ss, err := a.Client.GetClient().AppsV1().StatefulSets(hpa.Namespace).Get(a.Context, scaleTargetRef.Name, metav1.GetOptions{})
			targetErr = err
			if err == nil {
				podInfo = StatefulSetInfo{ss}
			}
		default:
			supportedKind = false
			failures = append(failures, common.Failure{
				Text:      fmt.Sprintf("HorizontalPodAutoscaler uses %s as ScaleTargetRef which is not an option.", scaleTargetRef.Kind),
				Sensitive: []common.Sensitive{},
			})
		}

		if podInfo == nil {
			// Only NotFound confirms that the target is missing. Other lookup
			// errors leave it unverified; independent HPA findings still apply.
			if supportedKind && apierrors.IsNotFound(targetErr) {
				doc := apiDoc.GetApiDocV2("spec.scaleTargetRef")

				failures = append(failures, common.Failure{
					Text:          fmt.Sprintf("HorizontalPodAutoscaler uses %s/%s as ScaleTargetRef which does not exist.", scaleTargetRef.Kind, scaleTargetRef.Name),
					KubernetesDoc: doc,
					Sensitive: []common.Sensitive{
						{
							Unmasked: scaleTargetRef.Name,
							Masked:   util.MaskString(scaleTargetRef.Name),
						},
					},
				})
			}
		} else if hpaUsesResourceUtilization(hpa.Spec) {
			containers := len(podInfo.GetPodSpec().Containers)
			for _, container := range podInfo.GetPodSpec().Containers {
				if len(container.Resources.Requests) == 0 {
					containers--
				}
			}

			if containers <= 0 {
				doc := apiDoc.GetApiDocV2("spec.scaleTargetRef.kind")

				failures = append(failures, common.Failure{
					Text:          fmt.Sprintf("%s %s/%s does not have resource configured.", scaleTargetRef.Kind, hpa.Namespace, scaleTargetRef.Name),
					KubernetesDoc: doc,
					Sensitive: []common.Sensitive{
						{
							Unmasked: scaleTargetRef.Name,
							Masked:   util.MaskString(scaleTargetRef.Name),
						},
					},
				})
			}

		}

		if len(failures) > 0 {
			preAnalysis[fmt.Sprintf("%s/%s", hpa.Namespace, hpa.Name)] = common.PreAnalysis{
				HorizontalPodAutoscalers: hpa,
				FailureDetails:           failures,
			}
			AnalyzerErrorsMetric.WithLabelValues(kind, hpa.Name, hpa.Namespace).Set(float64(len(failures)))
		}

	}

	for key, value := range preAnalysis {
		var currentAnalysis = common.Result{
			Kind:  kind,
			Name:  key,
			Error: value.FailureDetails,
		}

		parent, found := util.GetParent(a.Client, value.HorizontalPodAutoscalers.ObjectMeta)
		if found {
			currentAnalysis.ParentObject = parent
		}
		a.Results = append(a.Results, currentAnalysis)
	}

	return a.Results, nil
}

// hpaUsesResourceUtilization reports whether the HPA scales on a resource
// utilization target, the only kind of metric the HPA controller computes as
// a percentage of container requests. Pods, Object and External metrics, and
// resource metrics with an AverageValue target, do not need requests. An HPA
// with no metrics is defaulted by the API server to 80% CPU utilization.
func hpaUsesResourceUtilization(spec autoscalingv2.HorizontalPodAutoscalerSpec) bool {
	if len(spec.Metrics) == 0 {
		return true
	}
	for _, metric := range spec.Metrics {
		switch metric.Type {
		case autoscalingv2.ResourceMetricSourceType:
			if metric.Resource != nil && metric.Resource.Target.Type == autoscalingv2.UtilizationMetricType {
				return true
			}
		case autoscalingv2.ContainerResourceMetricSourceType:
			if metric.ContainerResource != nil && metric.ContainerResource.Target.Type == autoscalingv2.UtilizationMetricType {
				return true
			}
		}
	}
	return false
}

type PodInfo interface {
	GetPodSpec() corev1.PodSpec
}

type DeploymentInfo struct {
	*appsv1.Deployment
}

func (d DeploymentInfo) GetPodSpec() corev1.PodSpec {
	return d.Spec.Template.Spec
}

// define a structure for ReplicationController
type ReplicationControllerInfo struct {
	*corev1.ReplicationController
}

func (rc ReplicationControllerInfo) GetPodSpec() corev1.PodSpec {
	return rc.Spec.Template.Spec
}

// define a structure for ReplicaSet
type ReplicaSetInfo struct {
	*appsv1.ReplicaSet
}

func (rs ReplicaSetInfo) GetPodSpec() corev1.PodSpec {
	return rs.Spec.Template.Spec
}

// define a structure for StatefulSet
type StatefulSetInfo struct {
	*appsv1.StatefulSet
}

// implement PodInfo for StatefulSetInfo
func (ss StatefulSetInfo) GetPodSpec() corev1.PodSpec {
	return ss.Spec.Template.Spec
}
