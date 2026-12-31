/*
Copyright 2025 The K8sGPT Authors.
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
	"context"
	"fmt"
	"sort"
	"testing"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
)

func TestJobAnalyzer(t *testing.T) {
	tests := []struct {
		name         string
		config       common.Analyzer
		expectations []struct {
			name          string
			failuresCount int
		}
	}{
		{
			name: "Suspended Job",
			config: common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(
						&batchv1.Job{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "suspended-job",
								Namespace: "default",
							},
							Spec: batchv1.JobSpec{
								Suspend: boolPtr(true),
							},
						},
					),
				},
				Context:   context.Background(),
				Namespace: "default",
			},
			expectations: []struct {
				name          string
				failuresCount int
			}{
				{
					name:          "default/suspended-job",
					failuresCount: 1, // One failure for being suspended
				},
			},
		},

		{
			name: "Failed Job",
			config: common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(
						&batchv1.Job{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "failed-job",
								Namespace: "default",
							},
							Spec: batchv1.JobSpec{},
							Status: batchv1.JobStatus{
								Failed: 1,
							},
						},
					),
				},
				Context:   context.Background(),
				Namespace: "default",
			},
			expectations: []struct {
				name          string
				failuresCount int
			}{
				{
					name:          "default/failed-job",
					failuresCount: 1, // One failure for failed job
				},
			},
		},
		{
			name: "Valid Job",
			config: common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(
						&batchv1.Job{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "valid-job",
								Namespace: "default",
							},
							Spec: batchv1.JobSpec{},
						},
					),
				},
				Context:   context.Background(),
				Namespace: "default",
			},
			expectations: []struct {
				name          string
				failuresCount int
			}{
				// No expectations for valid job
			},
		},
		{
			name: "Multiple issues",
			config: common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(
						&batchv1.Job{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "multiple-issues",
								Namespace: "default",
							},
							Spec: batchv1.JobSpec{
								Suspend: boolPtr(true),
							},
							Status: batchv1.JobStatus{
								Failed: 1,
							},
						},
					),
				},
				Context:   context.Background(),
				Namespace: "default",
			},
			expectations: []struct {
				name          string
				failuresCount int
			}{
				{
					name:          "default/multiple-issues",
					failuresCount: 2, // Two failures: suspended and failed job
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			analyzer := JobAnalyzer{}
			results, err := analyzer.Analyze(tt.config)
			require.NoError(t, err)
			require.Len(t, results, len(tt.expectations))

			// Sort results by name for consistent comparison
			sort.Slice(results, func(i, j int) bool {
				return results[i].Name < results[j].Name
			})

			for i, expectation := range tt.expectations {
				require.Equal(t, expectation.name, results[i].Name)
				require.Len(t, results[i].Error, expectation.failuresCount)
			}
		})
	}
}

func TestJobAnalyzerEventFailure(t *testing.T) {
	tests := map[string]struct {
		config       common.Analyzer
		expectedText string
	}{
		"Failed Job with BackoffLimitExceeded Event": {
			config: common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(
						&batchv1.Job{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "backoff-job",
								Namespace: "default",
							},
							Spec: batchv1.JobSpec{},
							Status: batchv1.JobStatus{
								Failed: 1,
							},
						},
						&corev1.Event{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "backoff-event",
								Namespace: "default",
							},
							InvolvedObject: corev1.ObjectReference{
								Kind:      "Job",
								Name:      "backoff-job",
								Namespace: "default",
							},
							Reason:  "BackoffLimitExceeded",
							Message: "Job has reached the specified backoff limit",
						},
					),
				},
				Context:   context.Background(),
				Namespace: "default",
			},
			expectedText: "Job has reached the specified backoff limit",
		},
	}

	for testName, tt := range tests {
		t.Run(testName, func(t *testing.T) {
			analyzer := JobAnalyzer{}
			results, err := analyzer.Analyze(tt.config)
			require.NoError(t, err)
			require.Len(t, results, 1)
			require.Equal(t, "default/backoff-job", results[0].Name)
			require.Len(t, results[0].Error, 1)

			require.Contains(t, results[0].Error[0].Text, tt.expectedText)
		})
	}
}

func TestJobAnalyzerLabelSelector(t *testing.T) {
	clientSet := fake.NewSimpleClientset(
		&batchv1.Job{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "job-with-label",
				Namespace: "default",
				Labels: map[string]string{
					"app": "test",
				},
			},
			Spec: batchv1.JobSpec{},
			Status: batchv1.JobStatus{
				Failed: 1,
			},
		},
		&batchv1.Job{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "job-without-label",
				Namespace: "default",
			},
			Spec: batchv1.JobSpec{},
		},
	)

	// Test with label selector
	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: clientSet,
		},
		Context:       context.Background(),
		Namespace:     "default",
		LabelSelector: "app=test",
	}

	analyzer := JobAnalyzer{}
	results, err := analyzer.Analyze(config)
	require.NoError(t, err)
	require.Equal(t, 1, len(results))
	require.Equal(t, "default/job-with-label", results[0].Name)
}

func TestJobAnalyzerSucceededAfterRetries(t *testing.T) {
	// A Job that failed some pods but eventually completed successfully.
	// Status.Failed remains > 0 even though the Job succeeded (condition Complete=True).
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "retried-job",
			Namespace: "default",
		},
		Spec: batchv1.JobSpec{},
		Status: batchv1.JobStatus{
			Failed:    2,
			Succeeded: 1,
			Conditions: []batchv1.JobCondition{
				{
					Type:   batchv1.JobComplete,
					Status: corev1.ConditionTrue,
				},
			},
		},
	}

	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: fake.NewSimpleClientset(job),
		},
		Context:   context.Background(),
		Namespace: "default",
	}

	analyzer := JobAnalyzer{}
	results, err := analyzer.Analyze(config)
	require.NoError(t, err)
	require.Len(t, results, 0, "a Job that completed successfully after retries should not be reported as failed")
}

func TestJobAnalyzerFailedConditionOverridesRetries(t *testing.T) {
	// A Job that exhausted its backoff limit: Failed condition is True even
	// though some pods may have succeeded. Must still be reported.
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "failed-job",
			Namespace: "default",
		},
		Spec: batchv1.JobSpec{},
		Status: batchv1.JobStatus{
			Failed:    3,
			Succeeded: 1,
			Conditions: []batchv1.JobCondition{
				{
					Type:   batchv1.JobFailed,
					Status: corev1.ConditionTrue,
				},
			},
		},
	}

	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: fake.NewSimpleClientset(job),
		},
		Context:   context.Background(),
		Namespace: "default",
	}

	analyzer := JobAnalyzer{}
	results, err := analyzer.Analyze(config)
	require.NoError(t, err)
	require.Len(t, results, 1, "a Job with Failed condition should still be reported")
	require.Equal(t, "default/failed-job", results[0].Name)
}

func TestJobAnalyzerDeadlineExceededEvent(t *testing.T) {
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "deadline-job",
			Namespace: "default",
		},
		Spec: batchv1.JobSpec{},
		Status: batchv1.JobStatus{
			Failed: 1,
			Conditions: []batchv1.JobCondition{
				{
					Type:    batchv1.JobFailed,
					Status:  corev1.ConditionTrue,
					Reason:  "DeadlineExceeded",
					Message: "Job was active longer than specified deadline",
				},
			},
		},
	}
	evt := &corev1.Event{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "deadline-event",
			Namespace: "default",
		},
		InvolvedObject: corev1.ObjectReference{
			Kind:      "Job",
			Name:      "deadline-job",
			Namespace: "default",
		},
		Reason:  "DeadlineExceeded",
		Message: "Job was active longer than specified deadline",
	}

	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: fake.NewSimpleClientset(job, evt),
		},
		Context:   context.Background(),
		Namespace: "default",
	}

	analyzer := JobAnalyzer{}
	results, err := analyzer.Analyze(config)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, "default/deadline-job", results[0].Name)
	require.Len(t, results[0].Error, 1)
	require.Equal(t, "Job was active longer than specified deadline", results[0].Error[0].Text)
}

func TestJobAnalyzerFailedConditionZeroFailedCount(t *testing.T) {
	// A Job that timed out on pending pods has Failed condition=True,
	// but Status.Failed is 0 because no pod ever exited with failure.
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "timeout-pending-job",
			Namespace: "default",
		},
		Spec: batchv1.JobSpec{},
		Status: batchv1.JobStatus{
			Failed: 0,
			Conditions: []batchv1.JobCondition{
				{
					Type:    batchv1.JobFailed,
					Status:  corev1.ConditionTrue,
					Reason:  "DeadlineExceeded",
					Message: "Job was active longer than specified deadline",
				},
			},
		},
	}

	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: fake.NewSimpleClientset(job),
		},
		Context:   context.Background(),
		Namespace: "default",
	}

	analyzer := JobAnalyzer{}
	results, err := analyzer.Analyze(config)
	require.NoError(t, err)
	require.Len(t, results, 1, "a Job with Failed condition should be reported even if Status.Failed is 0")
	require.Equal(t, "default/timeout-pending-job", results[0].Name)
	require.Len(t, results[0].Error, 1)
	require.Equal(t, "Job was active longer than specified deadline", results[0].Error[0].Text)
}

func TestJobAnalyzerConditionMessageWhenEventsExpired(t *testing.T) {
	// When events are expired, the failure text should fall back to the
	// message from the Failed JobCondition if present.
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "expired-events-job",
			Namespace: "default",
		},
		Spec: batchv1.JobSpec{},
		Status: batchv1.JobStatus{
			Failed: 2,
			Conditions: []batchv1.JobCondition{
				{
					Type:    batchv1.JobFailed,
					Status:  corev1.ConditionTrue,
					Reason:  "BackoffLimitExceeded",
					Message: "Job has reached the specified backoff limit",
				},
			},
		},
	}

	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: fake.NewSimpleClientset(job),
		},
		Context:   context.Background(),
		Namespace: "default",
	}

	analyzer := JobAnalyzer{}
	results, err := analyzer.Analyze(config)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, "default/expired-events-job", results[0].Name)
	require.Len(t, results[0].Error, 1)
	require.Equal(t, "Job has reached the specified backoff limit", results[0].Error[0].Text)
}

func TestJobAnalyzerPodsCannotBeCreated(t *testing.T) {
	event := func(eventType, reason, message string, second int64) *corev1.Event {
		return &corev1.Event{
			ObjectMeta:     metav1.ObjectMeta{Name: fmt.Sprintf("evt-%d", second), Namespace: "default"},
			InvolvedObject: corev1.ObjectReference{Kind: "Job", Namespace: "default", Name: "backup", UID: "job-uid"},
			Type:           eventType,
			Reason:         reason,
			Message:        message,
			LastTimestamp:  metav1.Unix(second, 0),
		}
	}
	rejected := func(pod string, second int64) *corev1.Event {
		return event(corev1.EventTypeWarning, "FailedCreate", fmt.Sprintf(`Error creating: pods "%s" is forbidden: violates PodSecurity "restricted:latest"`, pod), second)
	}
	created := event(corev1.EventTypeNormal, "SuccessfulCreate", "Created pod: backup-aaaaa", 30)
	const want = `Job backup cannot create its pods: Error creating: pods is forbidden: violates PodSecurity "restricted:latest"`

	tests := []struct {
		name   string
		status batchv1.JobStatus
		events []runtime.Object
		want   string // text of the single failure; empty means no result
	}{
		{
			name:   "pods are rejected",
			events: []runtime.Object{rejected("backup-x7k2p", 1), rejected("backup-9d4fh", 20)},
			want:   want,
		},
		{
			name:   "event of many attempts",
			events: []runtime.Object{event(corev1.EventTypeWarning, "FailedCreate", `(combined from similar events): Error creating: pods "backup-qw3rt" is forbidden: violates PodSecurity "restricted:latest"`, 900)},
			want:   want,
		},
		{
			name:   "a pod is running",
			status: batchv1.JobStatus{Active: 1},
			events: []runtime.Object{rejected("backup-x7k2p", 1)},
		},
		{
			name:   "a pod was created since",
			events: []runtime.Object{rejected("backup-x7k2p", 1), created},
		},
		{
			name:   "Job is complete",
			status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}},
			events: []runtime.Object{rejected("backup-x7k2p", 1)},
		},
		{
			name: "no events",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			job := &batchv1.Job{
				ObjectMeta: metav1.ObjectMeta{Name: "backup", Namespace: "default", UID: "job-uid"},
				Status:     tt.status,
			}
			results, err := JobAnalyzer{}.Analyze(common.Analyzer{
				Client:    &kubernetes.Client{Client: fake.NewSimpleClientset(append(tt.events, job)...)},
				Context:   context.Background(),
				Namespace: "default",
			})
			require.NoError(t, err)
			if tt.want == "" {
				require.Empty(t, results)
				return
			}
			require.Len(t, results, 1)
			require.Len(t, results[0].Error, 1)
			require.Equal(t, tt.want, results[0].Error[0].Text)
		})
	}
}

// A CronJob starts a new Job on every run, so only the parent tells which
// CronJob the finding belongs to.
func TestCronJobIsTheParentOfItsJobAndPod(t *testing.T) {
	config := common.Analyzer{
		Client: &kubernetes.Client{Client: fake.NewSimpleClientset(
			&batchv1.CronJob{ObjectMeta: metav1.ObjectMeta{Name: "backup", Namespace: "default"}},
			&batchv1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:            "backup-29",
					Namespace:       "default",
					OwnerReferences: []metav1.OwnerReference{{Kind: "CronJob", Name: "backup"}},
				},
				Status: batchv1.JobStatus{Failed: 1},
			},
			&corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name:            "backup-29-x7k2p",
					Namespace:       "default",
					OwnerReferences: []metav1.OwnerReference{{Kind: "Job", Name: "backup-29"}},
				},
				Status: corev1.PodStatus{
					Phase: corev1.PodPending,
					ContainerStatuses: []corev1.ContainerStatus{{
						Name:  "backup",
						State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff", Message: "Back-off pulling image"}},
					}},
				},
			},
		)},
		Context:   context.Background(),
		Namespace: "default",
	}
	for _, analyzer := range []common.IAnalyzer{JobAnalyzer{}, PodAnalyzer{}} {
		results, err := analyzer.Analyze(config)
		require.NoError(t, err)
		require.Len(t, results, 1)
		require.Equal(t, "CronJob/backup", results[0].ParentObject, results[0].Kind)
	}
}
