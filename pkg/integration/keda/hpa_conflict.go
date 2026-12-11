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
	"strings"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/util"
	kedaSchema "github.com/kedacore/keda/v2/apis/keda/v1alpha1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// hpaConflictFailures reports HorizontalPodAutoscalers that KEDA does not own
// but that scale the same workload as the ScaledObject. KEDA scales through an
// HPA of its own. When two HPAs select the same Pods, the Kubernetes HPA
// controller disables both (ScalingActive=False, reason AmbiguousSelector), so
// the workload stops autoscaling; older Kubernetes versions let the two
// override each other's replica count instead.
// KEDA's admission webhook rejects a ScaledObject whose target already has an
// HPA, but it does not check HPAs created afterwards, and the webhook is
// optional.
//
// HPAs are skipped when KEDA owns them (an owner reference to a ScaledObject,
// or the name recorded in the ScaledObject's status) and when they carry
// KEDA's validations.keda.sh/hpa-ownership: "false" annotation, which tells
// KEDA the overlap is intended.
//
// A ScaledObject paused with autoscaling.keda.sh/paused or
// autoscaling.keda.sh/paused-replicas is not checked: KEDA stops its scale
// loop and deletes its own HPA, so nothing competes with the other HPA. The
// one-way pauses (paused-scale-in, paused-scale-out) keep KEDA's HPA and are
// still checked.
func hpaConflictFailures(so kedaSchema.ScaledObject, hpas []autoscalingv2.HorizontalPodAutoscaler) []common.Failure {
	target := so.Spec.ScaleTargetRef
	if target == nil || target.Name == "" || so.NeedToBePausedByAnnotation() {
		return nil
	}
	targetKind := target.Kind
	if targetKind == "" {
		targetKind = "Deployment"
	}

	var failures []common.Failure
	for _, hpa := range hpas {
		if hpa.Namespace != so.Namespace || ownedByKeda(hpa, so) {
			continue
		}
		if hpa.Annotations[kedaSchema.ValidationsHpaOwnershipAnnotation] == "false" {
			continue
		}
		ref := hpa.Spec.ScaleTargetRef
		if ref.Name != target.Name || !strings.EqualFold(ref.Kind, targetKind) ||
			!sameGroup(ref.APIVersion, scaleTargetAPIVersion(target.APIVersion, targetKind)) {
			continue
		}

		failures = append(failures, common.Failure{
			Text: fmt.Sprintf("ScaledObject %s/%s and HorizontalPodAutoscaler %s/%s both scale %s %s. Kubernetes stops two HPAs on the same Pods from scaling (AmbiguousSelector), so the workload is not autoscaled. "+
				"Delete the HorizontalPodAutoscaler, or let KEDA take it over: set spec.advanced.horizontalPodAutoscalerConfig.name to %s "+
				"and add the annotation %s: \"true\" to the ScaledObject.",
				so.Namespace, so.Name, hpa.Namespace, hpa.Name, targetKind, target.Name,
				hpa.Name, kedaSchema.ScaledObjectTransferHpaOwnershipAnnotation),
			Sensitive: []common.Sensitive{
				{Unmasked: so.Name, Masked: util.MaskString(so.Name)},
				{Unmasked: hpa.Name, Masked: util.MaskString(hpa.Name)},
				{Unmasked: target.Name, Masked: util.MaskString(target.Name)},
			},
		})
	}
	return failures
}

// ownedByKeda reports whether the HPA was created by KEDA, for this or any
// other ScaledObject.
func ownedByKeda(hpa autoscalingv2.HorizontalPodAutoscaler, so kedaSchema.ScaledObject) bool {
	if so.Status.HpaName != "" && hpa.Name == so.Status.HpaName {
		return true
	}
	for _, owner := range hpa.OwnerReferences {
		if owner.Kind == "ScaledObject" && strings.HasPrefix(owner.APIVersion, "keda.sh/") {
			return true
		}
	}
	return false
}

// scaleTargetAPIVersion returns the apiVersion of a ScaledObject's scale
// target. When it is not set, KEDA uses apps/v1 for the workload kinds it
// scales natively; for other kinds the group is unknown and "" is returned.
func scaleTargetAPIVersion(apiVersion, kind string) string {
	if apiVersion != "" {
		return apiVersion
	}
	switch strings.ToLower(kind) {
	case "deployment", "statefulset", "replicaset":
		return "apps/v1"
	case "replicationcontroller":
		return "v1"
	}
	return ""
}

// sameGroup compares the API groups of two apiVersions. An empty apiVersion
// (group not known) matches any group.
func sameGroup(a, b string) bool {
	if a == "" || b == "" {
		return true
	}
	ga, errA := schema.ParseGroupVersion(a)
	gb, errB := schema.ParseGroupVersion(b)
	if errA != nil || errB != nil {
		return a == b
	}
	return ga.Group == gb.Group
}
