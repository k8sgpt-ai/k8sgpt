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
	"context"
	"testing"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	kedaSchema "github.com/kedacore/keda/v2/apis/keda/v1alpha1"
	"github.com/stretchr/testify/assert"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
)

const triggerErrorMessage = "error establishing kafka client: kafka: client has run out of available brokers to talk to"

// healthyDeployment returns a Deployment whose container sets resource
// requests, so a cpu-triggered ScaledObject targeting it has no
// resource-related failure.
func healthyDeployment(name, namespace string) *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Spec: appsv1.DeploymentSpec{
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{{
						Name: "app",
						Resources: corev1.ResourceRequirements{
							Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m")},
						},
					}},
				},
			},
		},
	}
}

func withConditions(so kedaSchema.ScaledObject, conditions ...kedaSchema.Condition) kedaSchema.ScaledObject {
	so.Status.Conditions = conditions
	return so
}

func withTargetKind(so kedaSchema.ScaledObject, kind string) kedaSchema.ScaledObject {
	so.Spec.ScaleTargetRef.Kind = kind
	return so
}

func int32Ptr(v int32) *int32 { return &v }

func analyzeScaledObjects(t *testing.T, items []kedaSchema.ScaledObject, objects ...runtime.Object) []common.Result {
	t.Helper()
	srv := newScaledObjectServer(t, items)
	t.Cleanup(srv.Close)

	results, err := (&ScaledObjectAnalyzer{}).Analyze(common.Analyzer{
		Client: &kubernetes.Client{
			Client: fake.NewSimpleClientset(objects...),
			Config: &rest.Config{Host: srv.URL},
		},
		Context:   context.Background(),
		Namespace: "default",
	})
	assert.NoError(t, err)
	return results
}

func failureTexts(results []common.Result) []string {
	var texts []string
	for _, r := range results {
		for _, f := range r.Error {
			texts = append(texts, f.Text)
		}
	}
	return texts
}

func TestScaledObjectStatusChecks(t *testing.T) {
	readyFalse := kedaSchema.Condition{
		Type:    kedaSchema.ConditionReady,
		Status:  metav1.ConditionFalse,
		Reason:  "TriggerError",
		Message: triggerErrorMessage,
	}

	tests := []struct {
		name    string
		so      kedaSchema.ScaledObject
		objects []runtime.Object
		want    []string
	}{
		{
			name:    "ready false is reported without an event",
			so:      withConditions(cpuScaledObject("example", "default"), readyFalse),
			objects: []runtime.Object{healthyDeployment("example", "default")},
			want: []string{
				"ScaledObject default/example is not ready (TriggerError): " + triggerErrorMessage,
			},
		},
		{
			name: "ready false and a warning event with the same message are reported once",
			so:   withConditions(cpuScaledObject("example", "default"), readyFalse),
			objects: []runtime.Object{
				healthyDeployment("example", "default"),
				&corev1.Event{
					ObjectMeta:     metav1.ObjectMeta{Name: "example.event", Namespace: "default"},
					InvolvedObject: corev1.ObjectReference{Kind: "ScaledObject", Name: "example", Namespace: "default"},
					LastTimestamp:  metav1.Now(),
					Type:           "Warning",
					Message:        triggerErrorMessage,
				},
			},
			want: []string{
				"ScaledObject default/example is not ready (TriggerError): " + triggerErrorMessage,
			},
		},
		{
			name: "a warning event wrapped in the ready false message is reported once",
			so: withConditions(cpuScaledObject("example", "default"), kedaSchema.Condition{
				Type:    kedaSchema.ConditionReady,
				Status:  metav1.ConditionFalse,
				Reason:  "ScaledObjectCheckFailed",
				Message: "failed to ensure HPA is correctly created for ScaledObject: " + triggerErrorMessage,
			}),
			objects: []runtime.Object{
				healthyDeployment("example", "default"),
				&corev1.Event{
					ObjectMeta:     metav1.ObjectMeta{Name: "example.event", Namespace: "default"},
					InvolvedObject: corev1.ObjectReference{Kind: "ScaledObject", Name: "example", Namespace: "default"},
					LastTimestamp:  metav1.Now(),
					Type:           "Warning",
					Message:        triggerErrorMessage,
				},
			},
			want: []string{
				"ScaledObject default/example is not ready (ScaledObjectCheckFailed): failed to ensure HPA is correctly created for ScaledObject: " + triggerErrorMessage,
			},
		},
		{
			name: "a warning event with a different message is reported alongside ready false",
			so:   withConditions(cpuScaledObject("example", "default"), readyFalse),
			objects: []runtime.Object{
				healthyDeployment("example", "default"),
				&corev1.Event{
					ObjectMeta:     metav1.ObjectMeta{Name: "example.event", Namespace: "default"},
					InvolvedObject: corev1.ObjectReference{Kind: "ScaledObject", Name: "example", Namespace: "default"},
					LastTimestamp:  metav1.Now(),
					Type:           "Warning",
					Message:        "some other problem",
				},
			},
			want: []string{
				"some other problem",
				"ScaledObject default/example is not ready (TriggerError): " + triggerErrorMessage,
			},
		},
		{
			name: "a warning event that contains the ready false message is reported once",
			so:   withConditions(cpuScaledObject("example", "default"), readyFalse),
			objects: []runtime.Object{
				healthyDeployment("example", "default"),
				&corev1.Event{
					ObjectMeta:     metav1.ObjectMeta{Name: "example.event", Namespace: "default"},
					InvolvedObject: corev1.ObjectReference{Kind: "ScaledObject", Name: "example", Namespace: "default"},
					LastTimestamp:  metav1.Now(),
					Type:           "Warning",
					Message:        "scaler failed: " + triggerErrorMessage,
				},
			},
			want: []string{
				"ScaledObject default/example is not ready (TriggerError): " + triggerErrorMessage,
			},
		},
		{
			name: "fallback true is reported",
			so: withConditions(cpuScaledObject("example", "default"),
				kedaSchema.Condition{Type: kedaSchema.ConditionReady, Status: metav1.ConditionTrue},
				kedaSchema.Condition{
					Type:    kedaSchema.ConditionFallback,
					Status:  metav1.ConditionTrue,
					Reason:  "FallbackExists",
					Message: "At least one trigger is falling back on this scaled object",
				},
			),
			objects: []runtime.Object{healthyDeployment("example", "default")},
			want: []string{
				"ScaledObject default/example is running on fallback replicas because at least one trigger is failing (FallbackExists): At least one trigger is falling back on this scaled object",
			},
		},
		{
			name: "healthy conditions are not reported",
			so: withConditions(cpuScaledObject("example", "default"),
				kedaSchema.Condition{Type: kedaSchema.ConditionReady, Status: metav1.ConditionTrue},
				kedaSchema.Condition{Type: kedaSchema.ConditionFallback, Status: metav1.ConditionFalse},
			),
			objects: []runtime.Object{healthyDeployment("example", "default")},
			want:    nil,
		},
		{
			name:    "unknown ready condition is not reported",
			so:      withConditions(cpuScaledObject("example", "default"), kedaSchema.Condition{Type: kedaSchema.ConditionReady, Status: metav1.ConditionUnknown}),
			objects: []runtime.Object{healthyDeployment("example", "default")},
			want:    nil,
		},
		{
			name: "ready false on a missing target is reported only as the missing target",
			so: withConditions(cpuScaledObject("missing", "default"), kedaSchema.Condition{
				Type:    kedaSchema.ConditionReady,
				Status:  metav1.ConditionFalse,
				Reason:  "ScaledObjectCheckFailed",
				Message: "ScaledObject doesn't have correct scaleTargetRef specification",
			}),
			want: []string{
				"ScaledObject uses Deployment/missing as ScaleTargetRef which does not exist.",
			},
		},
		{
			name: "a target that is not looked up is not reported",
			so:   withTargetKind(cpuScaledObject("example", "default"), "Rollout"),
			want: nil,
		},
		{
			name: "ready false on a target that is not looked up is reported",
			so: withTargetKind(withConditions(cpuScaledObject("missing", "default"), kedaSchema.Condition{
				Type:    kedaSchema.ConditionReady,
				Status:  metav1.ConditionFalse,
				Reason:  "ScaledObjectCheckFailed",
				Message: "ScaledObject doesn't have correct scaleTargetRef specification",
			}), "Rollout"),
			want: []string{
				"ScaledObject default/missing is not ready (ScaledObjectCheckFailed): ScaledObject doesn't have correct scaleTargetRef specification",
			},
		},
		{
			name: "min replicas greater than max replicas is reported",
			so: func() kedaSchema.ScaledObject {
				so := cpuScaledObject("example", "default")
				so.Spec.MinReplicaCount = int32Ptr(5)
				so.Spec.MaxReplicaCount = int32Ptr(2)
				return so
			}(),
			objects: []runtime.Object{healthyDeployment("example", "default")},
			want: []string{
				"ScaledObject default/example has minReplicaCount 5 greater than maxReplicaCount 2.",
			},
		},
		{
			name: "min replicas above the default max is reported",
			so: func() kedaSchema.ScaledObject {
				so := cpuScaledObject("example", "default")
				so.Spec.MinReplicaCount = int32Ptr(150)
				return so
			}(),
			objects: []runtime.Object{healthyDeployment("example", "default")},
			want: []string{
				"ScaledObject default/example has minReplicaCount 150 greater than maxReplicaCount 100.",
			},
		},
		{
			name: "min replicas equal to max replicas is not reported",
			so: func() kedaSchema.ScaledObject {
				so := cpuScaledObject("example", "default")
				so.Spec.MinReplicaCount = int32Ptr(3)
				so.Spec.MaxReplicaCount = int32Ptr(3)
				return so
			}(),
			objects: []runtime.Object{healthyDeployment("example", "default")},
			want:    nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			results := analyzeScaledObjects(t, []kedaSchema.ScaledObject{tt.so}, tt.objects...)
			assert.Equal(t, tt.want, failureTexts(results))
		})
	}
}

// TestScaledObjectStatusFailuresMaskNames checks that the ScaledObject and
// target names are registered as sensitive, so --anonymize masks them in the
// condition messages sent to the AI backend.
func TestScaledObjectStatusFailuresMaskNames(t *testing.T) {
	so := withConditions(cpuScaledObject("example", "default"), kedaSchema.Condition{
		Type:    kedaSchema.ConditionReady,
		Status:  metav1.ConditionFalse,
		Reason:  "TriggerError",
		Message: triggerErrorMessage,
	})
	so.Spec.ScaleTargetRef.Name = "consumer"

	failures := scaledObjectStatusFailures(so, false, kubernetes.K8sApiReference{})
	assert.Len(t, failures, 1)

	var unmasked []string
	for _, s := range failures[0].Sensitive {
		unmasked = append(unmasked, s.Unmasked)
		assert.NotEqual(t, s.Unmasked, s.Masked)
	}
	assert.ElementsMatch(t, []string{"example", "consumer"}, unmasked)
}
