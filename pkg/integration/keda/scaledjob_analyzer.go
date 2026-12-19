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
	"fmt"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	"github.com/k8sgpt-ai/k8sgpt/pkg/util"
	kedaSchema "github.com/kedacore/keda/v2/apis/keda/v1alpha1"
	"github.com/kedacore/keda/v2/pkg/generated/clientset/versioned/typed/keda/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// defaultScaledJobMaxReplicaCount is the maxReplicaCount KEDA uses for a
// ScaledJob that does not set one.
const defaultScaledJobMaxReplicaCount = 100

// jobCreateFailedReason is the Ready condition and Event reason newer KEDA
// releases use when the Kubernetes API rejects a Job created for a ScaledJob.
const jobCreateFailedReason = "KEDAJobCreateFailed"

type ScaledJobAnalyzer struct{}

func (s *ScaledJobAnalyzer) Analyze(a common.Analyzer) ([]common.Result, error) {
	kClient, _ := v1alpha1.NewForConfig(a.Client.GetConfig())
	kind := "ScaledJob"

	apiDoc := kubernetes.K8sApiReference{
		Kind:          kind,
		ApiVersion:    kedaSchema.GroupVersion,
		OpenapiSchema: a.OpenapiSchema,
	}

	list, err := kClient.ScaledJobs(a.Namespace).List(a.Context, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}

	for _, sj := range list.Items {
		var failures []common.Failure

		jobTargetFailures := jobTargetRefFailures(sj, apiDoc)
		failures = append(failures, jobTargetFailures...)
		jobTargetExplained := len(jobTargetFailures) > 0

		evt, err := util.FetchLatestEvent(a.Context, a.Client, corev1.ObjectReference{
			Kind:      kind,
			Namespace: sj.Namespace,
			Name:      sj.Name,
			UID:       sj.UID,
		})
		// Skip an event that repeats the Ready condition, which the check below
		// reports, and a failed Job creation that jobTargetRefFailures explains.
		if err == nil && evt != nil && evt.Type != "Normal" &&
			!readyFalseRepeats(sj.Status.Conditions, evt.Message) &&
			!repeatsJobCreateFailure(jobTargetExplained, evt.Reason) {
			failures = append(failures, common.Failure{
				Text:      evt.Message,
				Sensitive: scaledJobSensitive(sj),
			})
		}

		failures = append(failures, scaledJobStatusFailures(sj, jobTargetExplained, apiDoc)...)
		failures = append(failures, triggerAuthFailures(a.Context, kClient, a.Client.GetClient(),
			triggerAuthOwner{Kind: kind, Namespace: sj.Namespace, Name: sj.Name}, sj.Spec.Triggers)...)

		if len(failures) == 0 {
			continue
		}

		parent, _ := util.GetParent(a.Client, sj.ObjectMeta)
		a.Results = append(a.Results, common.Result{
			Kind:         kind,
			Name:         fmt.Sprintf("%s/%s", sj.Namespace, sj.Name),
			Error:        failures,
			ParentObject: parent,
		})
	}

	return a.Results, nil
}

// jobTargetRefFailures reports a jobTargetRef that Kubernetes will refuse
// when KEDA creates Jobs from it. KEDA's CRD accepts these specs. KEDA v2.17.3
// only logs the failed Job creation, so the ScaledJob stays Ready; newer
// releases also set Ready=False (KEDAJobCreateFailed) with the raw API error.
// Either way, this names the field to fix.
func jobTargetRefFailures(sj kedaSchema.ScaledJob, apiDoc kubernetes.K8sApiReference) []common.Failure {
	sensitive := scaledJobSensitive(sj)

	if sj.Spec.JobTargetRef == nil {
		return []common.Failure{{
			Text:          fmt.Sprintf("ScaledJob %s/%s has no jobTargetRef, so KEDA cannot create Jobs.", sj.Namespace, sj.Name),
			KubernetesDoc: apiDoc.GetApiDocV2("spec.jobTargetRef"),
			Sensitive:     sensitive,
		}}
	}

	var failures []common.Failure
	podSpec := sj.Spec.JobTargetRef.Template.Spec

	if len(podSpec.Containers) == 0 {
		failures = append(failures, common.Failure{
			Text:          fmt.Sprintf("ScaledJob %s/%s jobTargetRef has no containers, so Kubernetes rejects the Jobs KEDA creates.", sj.Namespace, sj.Name),
			KubernetesDoc: apiDoc.GetApiDocV2("spec.jobTargetRef.template.spec.containers"),
			Sensitive:     sensitive,
		})
	}

	for _, c := range podSpec.InitContainers {
		if c.Image == "" {
			failures = append(failures, common.Failure{
				Text: fmt.Sprintf("ScaledJob %s/%s jobTargetRef init container %q has no image, so Kubernetes rejects the Jobs KEDA creates.",
					sj.Namespace, sj.Name, c.Name),
				Sensitive: sensitive,
			})
		}
	}
	for _, c := range podSpec.Containers {
		if c.Image == "" {
			failures = append(failures, common.Failure{
				Text: fmt.Sprintf("ScaledJob %s/%s jobTargetRef container %q has no image, so Kubernetes rejects the Jobs KEDA creates.",
					sj.Namespace, sj.Name, c.Name),
				Sensitive: sensitive,
			})
		}
	}

	// KEDA sets an empty restartPolicy to OnFailure; any other value but
	// OnFailure or Never is invalid for a Job.
	switch podSpec.RestartPolicy {
	case "", corev1.RestartPolicyOnFailure, corev1.RestartPolicyNever:
	default:
		failures = append(failures, common.Failure{
			Text: fmt.Sprintf("ScaledJob %s/%s jobTargetRef uses restartPolicy %q; Jobs only allow OnFailure or Never, so Kubernetes rejects the Jobs KEDA creates.",
				sj.Namespace, sj.Name, podSpec.RestartPolicy),
			KubernetesDoc: apiDoc.GetApiDocV2("spec.jobTargetRef.template.spec.restartPolicy"),
			Sensitive:     sensitive,
		})
	}

	return failures
}

// scaledJobStatusFailures reports a minReplicaCount above maxReplicaCount and
// a Ready=False condition. ScaledJobs have no fallback, so there is no
// Fallback check as for ScaledObjects. jobTargetExplained is true when
// jobTargetRefFailures found a problem; a Ready=False condition for the
// failed Job creation it causes is then not reported again.
func scaledJobStatusFailures(sj kedaSchema.ScaledJob, jobTargetExplained bool, apiDoc kubernetes.K8sApiReference) []common.Failure {
	var failures []common.Failure
	sensitive := scaledJobSensitive(sj)

	maxReplicas := int32(defaultScaledJobMaxReplicaCount)
	if sj.Spec.MaxReplicaCount != nil {
		maxReplicas = *sj.Spec.MaxReplicaCount
	}
	if sj.Spec.MinReplicaCount != nil && *sj.Spec.MinReplicaCount > maxReplicas {
		failures = append(failures, common.Failure{
			Text: fmt.Sprintf("ScaledJob %s/%s has minReplicaCount %d greater than maxReplicaCount %d.",
				sj.Namespace, sj.Name, *sj.Spec.MinReplicaCount, maxReplicas),
			KubernetesDoc: apiDoc.GetApiDocV2("spec.minReplicaCount"),
			Sensitive:     sensitive,
		})
	}

	if ready := sj.Status.Conditions.GetReadyCondition(); ready.IsFalse() &&
		!repeatsJobCreateFailure(jobTargetExplained, ready.Reason) {
		failures = append(failures, common.Failure{
			Text:      fmt.Sprintf("ScaledJob %s/%s is not ready (%s): %s", sj.Namespace, sj.Name, ready.Reason, ready.Message),
			Sensitive: sensitive,
		})
	}

	return failures
}

// repeatsJobCreateFailure reports whether a condition or Event with the given
// reason is KEDA's report of a rejected Job that jobTargetRefFailures already
// explains.
func repeatsJobCreateFailure(jobTargetExplained bool, reason string) bool {
	return jobTargetExplained && reason == jobCreateFailedReason
}

func scaledJobSensitive(sj kedaSchema.ScaledJob) []common.Sensitive {
	return []common.Sensitive{
		{Unmasked: sj.Name, Masked: util.MaskString(sj.Name)},
	}
}
