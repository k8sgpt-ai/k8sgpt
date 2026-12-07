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
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
)

// healthyScaledJob returns a ScaledJob with a valid jobTargetRef and one
// cron trigger, so it has no failures of its own.
func healthyScaledJob(name, namespace string) kedaSchema.ScaledJob {
	return kedaSchema.ScaledJob{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Spec: kedaSchema.ScaledJobSpec{
			JobTargetRef: &batchv1.JobSpec{
				Template: corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						Containers:    []corev1.Container{{Name: "worker", Image: "busybox:1.36"}},
						RestartPolicy: corev1.RestartPolicyNever,
					},
				},
			},
			Triggers: []kedaSchema.ScaleTriggers{{Type: "cron"}},
		},
	}
}

func scaledJobWith(mutate func(*kedaSchema.ScaledJob)) kedaSchema.ScaledJob {
	sj := healthyScaledJob("worker", "default")
	mutate(&sj)
	return sj
}

func scaledJobEvent(name, message string) *corev1.Event {
	return &corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: name + ".event", Namespace: "default"},
		InvolvedObject: corev1.ObjectReference{Kind: "ScaledJob", Name: name, Namespace: "default"},
		LastTimestamp:  metav1.Now(),
		Type:           "Warning",
		Message:        message,
	}
}

func scaledJobEventWithReason(name, reason, message string) *corev1.Event {
	e := scaledJobEvent(name, message)
	e.Reason = reason
	return e
}

func analyzeScaledJobs(t *testing.T, jobs []kedaSchema.ScaledJob, tas []kedaSchema.TriggerAuthentication,
	objects ...runtime.Object) []common.Result {
	t.Helper()
	srv := newKedaServerWithScaledJobs(t, nil, jobs, tas, nil)
	t.Cleanup(srv.Close)

	results, err := (&ScaledJobAnalyzer{}).Analyze(common.Analyzer{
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

func TestScaledJobAnalyzer(t *testing.T) {
	readyFalse := kedaSchema.Condition{
		Type:    kedaSchema.ConditionReady,
		Status:  metav1.ConditionFalse,
		Reason:  "ScaledJobCheckFailed",
		Message: "ScaledJob doesn't have correct triggers specification",
	}

	tests := []struct {
		name    string
		sj      kedaSchema.ScaledJob
		tas     []kedaSchema.TriggerAuthentication
		objects []runtime.Object
		want    []string
	}{
		{
			name: "healthy scaled job is not reported",
			sj:   healthyScaledJob("worker", "default"),
			want: nil,
		},
		{
			name: "missing jobTargetRef is reported",
			sj:   scaledJobWith(func(sj *kedaSchema.ScaledJob) { sj.Spec.JobTargetRef = nil }),
			want: []string{
				"ScaledJob default/worker has no jobTargetRef, so KEDA cannot create Jobs.",
			},
		},
		{
			name: "jobTargetRef without containers is reported",
			sj:   scaledJobWith(func(sj *kedaSchema.ScaledJob) { sj.Spec.JobTargetRef.Template.Spec.Containers = nil }),
			want: []string{
				"ScaledJob default/worker jobTargetRef has no containers, so Kubernetes rejects the Jobs KEDA creates.",
			},
		},
		{
			name: "container without image is reported",
			sj: scaledJobWith(func(sj *kedaSchema.ScaledJob) {
				sj.Spec.JobTargetRef.Template.Spec.Containers = append(sj.Spec.JobTargetRef.Template.Spec.Containers,
					corev1.Container{Name: "sidecar"})
			}),
			want: []string{
				`ScaledJob default/worker jobTargetRef container "sidecar" has no image, so Kubernetes rejects the Jobs KEDA creates.`,
			},
		},
		{
			name: "init container without image is reported",
			sj: scaledJobWith(func(sj *kedaSchema.ScaledJob) {
				sj.Spec.JobTargetRef.Template.Spec.InitContainers = []corev1.Container{{Name: "setup"}}
			}),
			want: []string{
				`ScaledJob default/worker jobTargetRef init container "setup" has no image, so Kubernetes rejects the Jobs KEDA creates.`,
			},
		},
		{
			name: "restartPolicy Always is reported",
			sj: scaledJobWith(func(sj *kedaSchema.ScaledJob) {
				sj.Spec.JobTargetRef.Template.Spec.RestartPolicy = corev1.RestartPolicyAlways
			}),
			want: []string{
				`ScaledJob default/worker jobTargetRef uses restartPolicy "Always"; Jobs only allow OnFailure or Never, so Kubernetes rejects the Jobs KEDA creates.`,
			},
		},
		{
			name: "empty restartPolicy is not reported because KEDA sets OnFailure",
			sj:   scaledJobWith(func(sj *kedaSchema.ScaledJob) { sj.Spec.JobTargetRef.Template.Spec.RestartPolicy = "" }),
			want: nil,
		},
		{
			name: "restartPolicy OnFailure is not reported",
			sj: scaledJobWith(func(sj *kedaSchema.ScaledJob) {
				sj.Spec.JobTargetRef.Template.Spec.RestartPolicy = corev1.RestartPolicyOnFailure
			}),
			want: nil,
		},
		{
			name: "min replicas greater than max replicas is reported",
			sj: scaledJobWith(func(sj *kedaSchema.ScaledJob) {
				sj.Spec.MinReplicaCount = int32Ptr(5)
				sj.Spec.MaxReplicaCount = int32Ptr(2)
			}),
			want: []string{
				"ScaledJob default/worker has minReplicaCount 5 greater than maxReplicaCount 2.",
			},
		},
		{
			name: "min replicas above the default max is reported",
			sj:   scaledJobWith(func(sj *kedaSchema.ScaledJob) { sj.Spec.MinReplicaCount = int32Ptr(101) }),
			want: []string{
				"ScaledJob default/worker has minReplicaCount 101 greater than maxReplicaCount 100.",
			},
		},
		{
			name: "min replicas equal to max replicas is not reported",
			sj: scaledJobWith(func(sj *kedaSchema.ScaledJob) {
				sj.Spec.MinReplicaCount = int32Ptr(3)
				sj.Spec.MaxReplicaCount = int32Ptr(3)
			}),
			want: nil,
		},
		{
			name: "ready false is reported",
			sj:   scaledJobWith(func(sj *kedaSchema.ScaledJob) { sj.Status.Conditions = kedaSchema.Conditions{readyFalse} }),
			want: []string{
				"ScaledJob default/worker is not ready (ScaledJobCheckFailed): ScaledJob doesn't have correct triggers specification",
			},
		},
		{
			name: "unknown ready condition is not reported",
			sj: scaledJobWith(func(sj *kedaSchema.ScaledJob) {
				sj.Status.Conditions = kedaSchema.Conditions{{Type: kedaSchema.ConditionReady, Status: metav1.ConditionUnknown}}
			}),
			want: nil,
		},
		{
			name:    "ready false and a warning event with the same message are reported once",
			sj:      scaledJobWith(func(sj *kedaSchema.ScaledJob) { sj.Status.Conditions = kedaSchema.Conditions{readyFalse} }),
			objects: []runtime.Object{scaledJobEvent("worker", readyFalse.Message)},
			want: []string{
				"ScaledJob default/worker is not ready (ScaledJobCheckFailed): ScaledJob doesn't have correct triggers specification",
			},
		},
		{
			name:    "a warning event with a different message is reported alongside ready false",
			sj:      scaledJobWith(func(sj *kedaSchema.ScaledJob) { sj.Status.Conditions = kedaSchema.Conditions{readyFalse} }),
			objects: []runtime.Object{scaledJobEvent("worker", "some other problem")},
			want: []string{
				"some other problem",
				"ScaledJob default/worker is not ready (ScaledJobCheckFailed): ScaledJob doesn't have correct triggers specification",
			},
		},
		{
			name:    "a normal event is not reported",
			sj:      healthyScaledJob("worker", "default"),
			objects: []runtime.Object{func() *corev1.Event { e := scaledJobEvent("worker", "Created 1 jobs"); e.Type = "Normal"; return e }()},
			want:    nil,
		},
		{
			name: "missing trigger authentication is reported",
			sj: scaledJobWith(func(sj *kedaSchema.ScaledJob) {
				sj.Spec.Triggers = []kedaSchema.ScaleTriggers{{Type: "kafka", AuthenticationRef: &kedaSchema.AuthenticationRef{Name: "kafka-auth"}}}
			}),
			want: []string{
				"ScaledJob default/worker trigger kafka references TriggerAuthentication default/kafka-auth which does not exist.",
			},
		},
		{
			name: "missing secret behind a trigger authentication is reported",
			sj: scaledJobWith(func(sj *kedaSchema.ScaledJob) {
				sj.Spec.Triggers = []kedaSchema.ScaleTriggers{{Type: "kafka", AuthenticationRef: &kedaSchema.AuthenticationRef{Name: "kafka-auth"}}}
			}),
			tas: []kedaSchema.TriggerAuthentication{triggerAuth("kafka-auth", "default", secretRef("password", "kafka-secret", "password"))},
			want: []string{
				"TriggerAuthentication default/kafka-auth used by ScaledJob default/worker references Secret default/kafka-secret which does not exist (parameters: password).",
			},
		},
		{
			name: "a jobTargetRef problem replaces KEDA's KEDAJobCreateFailed condition and event",
			sj: scaledJobWith(func(sj *kedaSchema.ScaledJob) {
				sj.Spec.JobTargetRef.Template.Spec.RestartPolicy = corev1.RestartPolicyAlways
				sj.Status.Conditions = kedaSchema.Conditions{{
					Type:    kedaSchema.ConditionReady,
					Status:  metav1.ConditionFalse,
					Reason:  "KEDAJobCreateFailed",
					Message: `Job.batch "worker-abc12" is invalid: spec.template.spec.restartPolicy: Required value`,
				}}
			}),
			objects: []runtime.Object{scaledJobEventWithReason("worker", "KEDAJobCreateFailed",
				`Failed to create job worker-: Job.batch "worker-xyz34" is invalid: spec.template.spec.restartPolicy: Required value`)},
			want: []string{
				`ScaledJob default/worker jobTargetRef uses restartPolicy "Always"; Jobs only allow OnFailure or Never, so Kubernetes rejects the Jobs KEDA creates.`,
			},
		},
		{
			name: "KEDAJobCreateFailed without a jobTargetRef problem is reported once",
			sj: scaledJobWith(func(sj *kedaSchema.ScaledJob) {
				sj.Status.Conditions = kedaSchema.Conditions{{
					Type:    kedaSchema.ConditionReady,
					Status:  metav1.ConditionFalse,
					Reason:  "KEDAJobCreateFailed",
					Message: "jobs.batch is forbidden: exceeded quota: compute",
				}}
			}),
			objects: []runtime.Object{scaledJobEventWithReason("worker", "KEDAJobCreateFailed",
				"Failed to create job worker-: jobs.batch is forbidden: exceeded quota: compute")},
			want: []string{
				"ScaledJob default/worker is not ready (KEDAJobCreateFailed): jobs.batch is forbidden: exceeded quota: compute",
			},
		},
		{
			name: "several problems on one scaled job are all reported",
			sj: scaledJobWith(func(sj *kedaSchema.ScaledJob) {
				sj.Spec.JobTargetRef.Template.Spec.RestartPolicy = corev1.RestartPolicyAlways
				sj.Spec.MinReplicaCount = int32Ptr(5)
				sj.Spec.MaxReplicaCount = int32Ptr(2)
				sj.Status.Conditions = kedaSchema.Conditions{readyFalse}
			}),
			want: []string{
				`ScaledJob default/worker jobTargetRef uses restartPolicy "Always"; Jobs only allow OnFailure or Never, so Kubernetes rejects the Jobs KEDA creates.`,
				"ScaledJob default/worker has minReplicaCount 5 greater than maxReplicaCount 2.",
				"ScaledJob default/worker is not ready (ScaledJobCheckFailed): ScaledJob doesn't have correct triggers specification",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			results := analyzeScaledJobs(t, []kedaSchema.ScaledJob{tt.sj}, tt.tas, tt.objects...)
			assert.Equal(t, tt.want, failureTexts(results))
		})
	}
}

func TestScaledJobAnalyzerResultShape(t *testing.T) {
	broken := scaledJobWith(func(sj *kedaSchema.ScaledJob) { sj.Spec.JobTargetRef.Template.Spec.Containers = nil })
	other := healthyScaledJob("other", "default")
	other.Spec.JobTargetRef = nil

	results := analyzeScaledJobs(t, []kedaSchema.ScaledJob{broken, healthyScaledJob("fine", "default"), other}, nil)

	if assert.Len(t, results, 2) {
		assert.Equal(t, "ScaledJob", results[0].Kind)
		assert.Equal(t, "default/worker", results[0].Name)
		assert.Equal(t, "ScaledJob", results[1].Kind)
		assert.Equal(t, "default/other", results[1].Name)
	}
}

func TestScaledJobAnalyzerNoScaledJobs(t *testing.T) {
	assert.Empty(t, analyzeScaledJobs(t, nil, nil))
}

func TestScaledJobFailuresMaskNames(t *testing.T) {
	sj := scaledJobWith(func(sj *kedaSchema.ScaledJob) {
		sj.Spec.JobTargetRef.Template.Spec.RestartPolicy = corev1.RestartPolicyAlways
		sj.Spec.MinReplicaCount = int32Ptr(5)
		sj.Spec.MaxReplicaCount = int32Ptr(2)
	})

	failures := append(jobTargetRefFailures(sj, kubernetes.K8sApiReference{}), scaledJobStatusFailures(sj, true, kubernetes.K8sApiReference{})...)

	if assert.Len(t, failures, 2) {
		for _, f := range failures {
			var unmasked []string
			for _, s := range f.Sensitive {
				unmasked = append(unmasked, s.Unmasked)
				assert.NotEmpty(t, s.Masked)
				assert.NotEqual(t, s.Unmasked, s.Masked)
			}
			assert.Contains(t, unmasked, "worker")
		}
	}
}
