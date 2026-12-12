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
	"strings"
	"testing"

	kedaSchema "github.com/kedacore/keda/v2/apis/keda/v1alpha1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func hpaFor(name, namespace, kind, apiVersion, target string) autoscalingv2.HorizontalPodAutoscaler {
	return autoscalingv2.HorizontalPodAutoscaler{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Spec: autoscalingv2.HorizontalPodAutoscalerSpec{
			ScaleTargetRef: autoscalingv2.CrossVersionObjectReference{Kind: kind, APIVersion: apiVersion, Name: target},
			MaxReplicas:    5,
		},
	}
}

func withAnnotations(so kedaSchema.ScaledObject, annotations map[string]string) kedaSchema.ScaledObject {
	so.Annotations = annotations
	return so
}

func kedaOwnedHPA(soName, target string) autoscalingv2.HorizontalPodAutoscaler {
	hpa := hpaFor("keda-hpa-"+soName, "default", "Deployment", "apps/v1", target)
	hpa.OwnerReferences = []metav1.OwnerReference{{APIVersion: "keda.sh/v1alpha1", Kind: "ScaledObject", Name: soName}}
	return hpa
}

func TestHPAConflictFailures(t *testing.T) {
	so := cpuScaledObject("orders", "default")
	so.Status.HpaName = "keda-hpa-orders"

	optedOut := hpaFor("manual", "default", "Deployment", "apps/v1", "orders")
	optedOut.Annotations = map[string]string{kedaSchema.ValidationsHpaOwnershipAnnotation: "false"}

	namedInStatus := hpaFor("keda-hpa-orders", "default", "Deployment", "apps/v1", "orders")

	tests := []struct {
		name      string
		so        kedaSchema.ScaledObject
		hpas      []autoscalingv2.HorizontalPodAutoscaler
		conflicts []string
	}{
		{"user HPA on the same Deployment", so,
			[]autoscalingv2.HorizontalPodAutoscaler{kedaOwnedHPA("orders", "orders"), hpaFor("orders-cpu", "default", "Deployment", "apps/v1", "orders")},
			[]string{"orders-cpu"}},
		{"kind compared case-insensitively", so,
			[]autoscalingv2.HorizontalPodAutoscaler{hpaFor("orders-cpu", "default", "deployment", "apps/v1", "orders")},
			[]string{"orders-cpu"}},
		{"ScaledObject kind defaults to Deployment",
			func() kedaSchema.ScaledObject {
				s := so
				s.Spec.ScaleTargetRef = &kedaSchema.ScaleTarget{Name: "orders"}
				return s
			}(),
			[]autoscalingv2.HorizontalPodAutoscaler{hpaFor("orders-cpu", "default", "Deployment", "apps/v1", "orders")},
			[]string{"orders-cpu"}},
		{"KEDA's own HPA (owner reference)", so,
			[]autoscalingv2.HorizontalPodAutoscaler{kedaOwnedHPA("orders", "orders")}, nil},
		{"KEDA's own HPA (name in status)", so,
			[]autoscalingv2.HorizontalPodAutoscaler{namedInStatus}, nil},
		{"HPA owned by another ScaledObject", so,
			[]autoscalingv2.HorizontalPodAutoscaler{kedaOwnedHPA("orders-2", "orders")}, nil},
		{"overlap allowed by annotation", so,
			[]autoscalingv2.HorizontalPodAutoscaler{optedOut}, nil},
		{"different workload", so,
			[]autoscalingv2.HorizontalPodAutoscaler{hpaFor("payments-cpu", "default", "Deployment", "apps/v1", "payments")}, nil},
		{"same name, different kind", so,
			[]autoscalingv2.HorizontalPodAutoscaler{hpaFor("orders-sts", "default", "StatefulSet", "apps/v1", "orders")}, nil},
		{"same name, different group", so,
			[]autoscalingv2.HorizontalPodAutoscaler{hpaFor("orders-custom", "default", "Deployment", "example.com/v1", "orders")}, nil},
		{"same name, different group, explicit apiVersion",
			func() kedaSchema.ScaledObject {
				s := so
				s.Spec.ScaleTargetRef = &kedaSchema.ScaleTarget{Name: "orders", Kind: "Deployment", APIVersion: "apps/v1"}
				return s
			}(),
			[]autoscalingv2.HorizontalPodAutoscaler{hpaFor("orders-custom", "default", "Deployment", "example.com/v1", "orders")}, nil},
		{"ReplicationController in the core group",
			func() kedaSchema.ScaledObject {
				s := so
				s.Spec.ScaleTargetRef = &kedaSchema.ScaleTarget{Name: "orders", Kind: "ReplicationController"}
				return s
			}(),
			[]autoscalingv2.HorizontalPodAutoscaler{hpaFor("orders-rc", "default", "ReplicationController", "v1", "orders")},
			[]string{"orders-rc"}},
		{"paused ScaledObject", withAnnotations(so, map[string]string{kedaSchema.PausedAnnotation: "true"}),
			[]autoscalingv2.HorizontalPodAutoscaler{hpaFor("orders-cpu", "default", "Deployment", "apps/v1", "orders")}, nil},
		{"ScaledObject paused at a replica count", withAnnotations(so, map[string]string{kedaSchema.PausedReplicasAnnotation: "2"}),
			[]autoscalingv2.HorizontalPodAutoscaler{hpaFor("orders-cpu", "default", "Deployment", "apps/v1", "orders")}, nil},
		{"pause annotation set to false", withAnnotations(so, map[string]string{kedaSchema.PausedAnnotation: "false"}),
			[]autoscalingv2.HorizontalPodAutoscaler{hpaFor("orders-cpu", "default", "Deployment", "apps/v1", "orders")},
			[]string{"orders-cpu"}},
		{"only scale-in paused: KEDA keeps its HPA", withAnnotations(so, map[string]string{kedaSchema.PausedScaleInAnnotation: "true"}),
			[]autoscalingv2.HorizontalPodAutoscaler{hpaFor("orders-cpu", "default", "Deployment", "apps/v1", "orders")},
			[]string{"orders-cpu"}},
		{"different namespace", so,
			[]autoscalingv2.HorizontalPodAutoscaler{hpaFor("orders-cpu", "other", "Deployment", "apps/v1", "orders")}, nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			failures := hpaConflictFailures(tt.so, tt.hpas)
			require.Len(t, failures, len(tt.conflicts))
			for i, hpa := range tt.conflicts {
				assert.Contains(t, failures[i].Text, "HorizontalPodAutoscaler default/"+hpa+" both scale ")
			}
		})
	}
}

func TestHPAConflictFailureTextAndMasking(t *testing.T) {
	so := cpuScaledObject("orders", "default")
	failures := hpaConflictFailures(so, []autoscalingv2.HorizontalPodAutoscaler{hpaFor("orders-cpu", "default", "Deployment", "apps/v1", "orders")})

	require.Len(t, failures, 1)
	assert.Equal(t, "ScaledObject default/orders and HorizontalPodAutoscaler default/orders-cpu both scale Deployment orders. "+
		"Kubernetes stops two HPAs on the same Pods from scaling (AmbiguousSelector), so the workload is not autoscaled. "+
		"Delete the HorizontalPodAutoscaler, or let KEDA take it over: "+
		"set spec.advanced.horizontalPodAutoscalerConfig.name to orders-cpu and add the annotation "+
		"scaledobject.keda.sh/transfer-hpa-ownership: \"true\" to the ScaledObject.", failures[0].Text)

	var masked []string
	for _, s := range failures[0].Sensitive {
		masked = append(masked, s.Unmasked)
	}
	assert.ElementsMatch(t, []string{"orders", "orders-cpu", "orders"}, masked)
}

func TestScaledObjectAnalyzerReportsHPAConflict(t *testing.T) {
	user := hpaFor("orders-cpu", "default", "Deployment", "apps/v1", "orders")
	keda := kedaOwnedHPA("orders", "orders")

	results := analyzeScaledObjects(t, []kedaSchema.ScaledObject{cpuScaledObject("orders", "default")},
		healthyDeployment("orders", "default"), &user, &keda)

	require.Len(t, results, 1)
	assert.Equal(t, "default/orders", results[0].Name)
	texts := failureTexts(results)
	require.Len(t, texts, 1)
	assert.True(t, strings.Contains(texts[0], "HorizontalPodAutoscaler default/orders-cpu"), texts[0])
}

func TestScaledObjectAnalyzerNoHPAConflictForMissingTarget(t *testing.T) {
	user := hpaFor("orders-cpu", "default", "Deployment", "apps/v1", "orders")

	results := analyzeScaledObjects(t, []kedaSchema.ScaledObject{cpuScaledObject("orders", "default")}, &user)

	for _, text := range failureTexts(results) {
		assert.NotContains(t, text, "HorizontalPodAutoscaler")
	}
}
