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
	"context"
	"fmt"
	"math"
	"sort"
	"testing"
	"time"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/utils/ptr"
)

func TestCronJobAnalyzer(t *testing.T) {
	tests := []struct {
		name         string
		config       common.Analyzer
		expectations []struct {
			name          string
			failuresCount int
		}
	}{
		{
			name: "Suspended CronJob",
			config: common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(
						&batchv1.CronJob{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "suspended-job",
								Namespace: "default",
							},
							Spec: batchv1.CronJobSpec{
								Schedule: "*/5 * * * *",
								Suspend:  boolPtr(true),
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
			name: "Invalid schedule format",
			config: common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(
						&batchv1.CronJob{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "invalid-schedule",
								Namespace: "default",
							},
							Spec: batchv1.CronJobSpec{
								Schedule: "invalid-cron", // Invalid cron format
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
					name:          "default/invalid-schedule",
					failuresCount: 1, // One failure for invalid schedule
				},
			},
		},
		{
			name: "Negative starting deadline",
			config: common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(
						&batchv1.CronJob{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "negative-deadline",
								Namespace: "default",
							},
							Spec: batchv1.CronJobSpec{
								Schedule:                "*/5 * * * *",
								StartingDeadlineSeconds: int64Ptr(-60), // Negative deadline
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
					name:          "default/negative-deadline",
					failuresCount: 1, // One failure for negative deadline
				},
			},
		},
		{
			name: "Valid CronJob",
			config: common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(
						&batchv1.CronJob{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "valid-job",
								Namespace: "default",
							},
							Spec: batchv1.CronJobSpec{
								Schedule: "*/5 * * * *", // Valid cron format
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
				// No expectations for valid job
			},
		},
		{
			name: "Multiple issues",
			config: common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(
						&batchv1.CronJob{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "multiple-issues",
								Namespace: "default",
							},
							Spec: batchv1.CronJobSpec{
								Schedule:                "invalid-cron",
								StartingDeadlineSeconds: int64Ptr(-60),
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
					failuresCount: 2, // Two failures: invalid schedule and negative deadline
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			analyzer := CronJobAnalyzer{}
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

func TestCronJobAnalyzerStartingDeadlineSeconds(t *testing.T) {
	tests := []struct {
		name        string
		deadline    *int64
		wantFailure bool
	}{
		{name: "unset"},
		{name: "zero", deadline: int64Ptr(0)},
		{name: "positive", deadline: int64Ptr(60)},
		{name: "maximum duration seconds", deadline: int64Ptr(math.MaxInt64 / int64(time.Second))},
		{name: "duration overflow", deadline: int64Ptr(math.MaxInt64/int64(time.Second) + 1)},
		{name: "maximum seconds", deadline: int64Ptr(math.MaxInt64)},
		{name: "negative", deadline: int64Ptr(-1), wantFailure: true},
		{name: "minimum seconds", deadline: int64Ptr(math.MinInt64), wantFailure: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(&batchv1.CronJob{
						ObjectMeta: metav1.ObjectMeta{Name: "deadline-job", Namespace: "default"},
						Spec: batchv1.CronJobSpec{
							Schedule:                "*/5 * * * *",
							StartingDeadlineSeconds: tt.deadline,
						},
					}),
				},
				Context:   context.Background(),
				Namespace: "default",
			}

			results, err := (CronJobAnalyzer{}).Analyze(config)
			require.NoError(t, err)
			if !tt.wantFailure {
				require.Empty(t, results)
				return
			}
			require.Len(t, results, 1)
			require.Equal(t, "default/deadline-job", results[0].Name)
			require.Len(t, results[0].Error, 1)
			require.Equal(t, "CronJob deadline-job has a negative starting deadline", results[0].Error[0].Text)
		})
	}
}

func TestCronJobAnalyzerLabelSelector(t *testing.T) {
	clientSet := fake.NewSimpleClientset(
		&batchv1.CronJob{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "job-with-label",
				Namespace: "default",
				Labels: map[string]string{
					"app": "test",
				},
			},
			Spec: batchv1.CronJobSpec{
				Schedule: "invalid-cron", // This should trigger a failure
			},
		},
		&batchv1.CronJob{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "job-without-label",
				Namespace: "default",
			},
			Spec: batchv1.CronJobSpec{
				Schedule: "invalid-cron", // This should trigger a failure
			},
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

	analyzer := CronJobAnalyzer{}
	results, err := analyzer.Analyze(config)
	require.NoError(t, err)
	require.Equal(t, 1, len(results))
	require.Equal(t, "default/job-with-label", results[0].Name)
}

func TestCronJobAnalyzerJobsCannotBeCreated(t *testing.T) {
	event := func(eventType, reason, message string, second int64) *corev1.Event {
		return &corev1.Event{
			ObjectMeta:     metav1.ObjectMeta{Name: fmt.Sprintf("evt-%d", second), Namespace: "default"},
			InvolvedObject: corev1.ObjectReference{Kind: "CronJob", Namespace: "default", Name: "backup", UID: "cronjob-uid"},
			Type:           eventType,
			Reason:         reason,
			Message:        message,
			LastTimestamp:  metav1.Unix(second, 0),
		}
	}
	rejected := func(job string, second int64) *corev1.Event {
		return event(corev1.EventTypeWarning, "FailedCreate", fmt.Sprintf(`Error creating job: jobs.batch "%s" is forbidden: exceeded quota: jobs, requested: count/jobs.batch=1, used: count/jobs.batch=2, limited: count/jobs.batch=2`, job), second)
	}
	created := func(second int64) *corev1.Event {
		return event(corev1.EventTypeNormal, "SuccessfulCreate", "Created job backup-29000000", second)
	}
	const want = `CronJob backup cannot create its Jobs: Error creating job: jobs.batch is forbidden: exceeded quota: jobs, requested: count/jobs.batch=1, used: count/jobs.batch=2, limited: count/jobs.batch=2`
	lastRun := metav1.Now()

	tests := []struct {
		name    string
		suspend bool
		status  batchv1.CronJobStatus
		events  []runtime.Object
		want    string // text of the single failure; empty means no result
	}{
		{
			name:   "Jobs are rejected",
			events: []runtime.Object{rejected("backup-29000000", 1), rejected("backup-29001440", 20)},
			want:   want,
		},
		{
			name:   "event of many runs",
			events: []runtime.Object{event(corev1.EventTypeWarning, "FailedCreate", `(combined from similar events): Error creating job: jobs.batch "backup-29002880" is forbidden: exceeded quota: jobs, requested: count/jobs.batch=1, used: count/jobs.batch=2, limited: count/jobs.batch=2`, 900)},
			want:   want,
		},
		{
			name:   "Jobs are denied by a webhook",
			events: []runtime.Object{event(corev1.EventTypeWarning, "FailedCreate", `Error creating job: admission webhook "validation.gatekeeper.sh" denied the request: [must-have-team] you must provide labels: {"team"}`, 1)},
			want:   `CronJob backup cannot create its Jobs: Error creating job: admission webhook "validation.gatekeeper.sh" denied the request: [must-have-team] you must provide labels: {"team"}`,
		},
		{
			name:   "Jobs are invalid",
			events: []runtime.Object{event(corev1.EventTypeWarning, "FailedCreate", `Error creating job: Job.batch "backup-29000000" is invalid: spec.template.spec.restartPolicy: Required value`, 1)},
			want:   `CronJob backup cannot create its Jobs: Error creating job: Job.batch is invalid: spec.template.spec.restartPolicy: Required value`,
		},
		{
			name:   "a Job was created since",
			events: []runtime.Object{rejected("backup-29001440", 1), created(30)},
		},
		{
			name:   "a Job was created before",
			events: []runtime.Object{created(1), rejected("backup-29001440", 30)},
			want:   want,
		},
		{
			name:   "a newer event has another reason",
			events: []runtime.Object{rejected("backup-29001440", 1), event(corev1.EventTypeWarning, "UnexpectedJob", "Saw a job that the controller did not create or forgot: backup-manual", 30)},
			want:   want,
		},
		{
			name:   "no run is due since the last one",
			status: batchv1.CronJobStatus{LastScheduleTime: &lastRun},
			events: []runtime.Object{rejected("backup-29001440", 1)},
		},
		{
			name:    "CronJob is suspended",
			suspend: true,
			events:  []runtime.Object{rejected("backup-29001440", 1)},
			want:    "CronJob backup is suspended",
		},
		{
			name: "no events",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cronJob := &batchv1.CronJob{
				ObjectMeta: metav1.ObjectMeta{
					Name:              "backup",
					Namespace:         "default",
					UID:               "cronjob-uid",
					CreationTimestamp: metav1.NewTime(time.Now().Add(-48 * time.Hour)),
				},
				Spec:   batchv1.CronJobSpec{Schedule: "0 2 * * *", Suspend: boolPtr(tt.suspend)},
				Status: tt.status,
			}
			results, err := CronJobAnalyzer{}.Analyze(common.Analyzer{
				Client:    &kubernetes.Client{Client: fake.NewSimpleClientset(append(tt.events, cronJob)...)},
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

func TestCronJobMissedRun(t *testing.T) {
	now := time.Date(2027, 1, 2, 18, 30, 0, 0, time.UTC)
	at := func(day, hour int) *metav1.Time {
		ts := metav1.NewTime(time.Date(2027, 1, day, hour, 0, 0, 0, time.UTC))
		return &ts
	}

	tests := []struct {
		name     string
		schedule string
		timeZone *string
		created  *metav1.Time
		last     *metav1.Time
		want     bool
	}{
		{name: "ran at its last time", schedule: "0 2 * * *", created: at(1, 0), last: at(2, 2)},
		{name: "run of today is missing", schedule: "0 2 * * *", created: at(1, 0), last: at(1, 2), want: true},
		{name: "first run is due", schedule: "0 2 * * *", created: at(2, 1), want: true},
		{name: "first run is not due yet", schedule: "0 20 * * *", created: at(2, 1)},
		// 02:00 in Tokyo is 17:00 UTC of the day before, so the run at 03:00 in Tokyo was due at 18:00 UTC. Read in
		// UTC, the next run would only be at 02:00 UTC.
		{name: "run is due in the time zone of the CronJob", schedule: "0 2,3 * * *", timeZone: ptr.To("Asia/Tokyo"), created: at(1, 0), last: at(2, 17), want: true},
		{name: "ran in the time zone of the CronJob", schedule: "0 2,3 * * *", timeZone: ptr.To("Asia/Tokyo"), created: at(1, 0), last: at(2, 18)},
		{name: "time zone is unknown", schedule: "0 2 * * *", timeZone: ptr.To("Mars/Olympus_Mons"), created: at(1, 0), last: at(2, 2), want: true},
		{name: "schedule cannot be read", schedule: "invalid-cron", created: at(1, 0), last: at(2, 2), want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cronJob := batchv1.CronJob{
				ObjectMeta: metav1.ObjectMeta{Name: "backup", Namespace: "default", CreationTimestamp: *tt.created},
				Spec:       batchv1.CronJobSpec{Schedule: tt.schedule, TimeZone: tt.timeZone},
				Status:     batchv1.CronJobStatus{LastScheduleTime: tt.last},
			}
			require.Equal(t, tt.want, cronJobMissedRun(cronJob, now))
		})
	}
}

func TestCheckCronScheduleIsValid(t *testing.T) {
	tests := []struct {
		name     string
		schedule string
		wantErr  bool
	}{
		{
			name:     "Valid schedule - every 5 minutes",
			schedule: "*/5 * * * *",
			wantErr:  false,
		},
		{
			name:     "Valid schedule - specific time",
			schedule: "0 2 * * *",
			wantErr:  false,
		},
		{
			name:     "Valid schedule - complex",
			schedule: "0 0 1,15 * 3",
			wantErr:  false,
		},
		{
			name:     "Invalid schedule - wrong format",
			schedule: "invalid-cron",
			wantErr:  true,
		},
		{
			name:     "Invalid schedule - too many fields",
			schedule: "* * * * * *",
			wantErr:  true,
		},
		{
			name:     "Invalid schedule - empty string",
			schedule: "",
			wantErr:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := CheckCronScheduleIsValid(tt.schedule)
			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}
