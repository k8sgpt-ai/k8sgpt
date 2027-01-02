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
	"regexp"
	"strings"
	"time"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	"github.com/k8sgpt-ai/k8sgpt/pkg/util"
	cron "github.com/robfig/cron/v3"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// generatedJobName matches the Job name in messages like `jobs.batch "backup-29000000" is forbidden` and
// `Job.batch "backup-29000000" is invalid`.
var generatedJobName = regexp.MustCompile(`\b([Jj]obs?\.batch) "[^"]+"`)

type CronJobAnalyzer struct{}

func (analyzer CronJobAnalyzer) Analyze(a common.Analyzer) ([]common.Result, error) {

	kind := "CronJob"
	apiDoc := kubernetes.K8sApiReference{
		Kind: kind,
		ApiVersion: schema.GroupVersion{
			Group:   "batch",
			Version: "v1",
		},
		OpenapiSchema: a.OpenapiSchema,
	}

	AnalyzerErrorsMetric.DeletePartialMatch(map[string]string{
		"analyzer_name": kind,
	})

	cronJobList, err := a.Client.GetClient().BatchV1().CronJobs(a.Namespace).List(a.Context, a.ListOptions())
	if err != nil {
		return nil, err
	}

	var preAnalysis = map[string]common.PreAnalysis{}

	for _, cronJob := range cronJobList.Items {
		var failures []common.Failure
		if cronJob.Spec.Suspend != nil && *cronJob.Spec.Suspend {
			doc := apiDoc.GetApiDocV2("spec.suspend")

			failures = append(failures, common.Failure{
				Text:          fmt.Sprintf("CronJob %s is suspended", cronJob.Name),
				KubernetesDoc: doc,
				Sensitive: []common.Sensitive{
					{
						Unmasked: cronJob.Namespace,
						Masked:   util.MaskString(cronJob.Namespace),
					},
					{
						Unmasked: cronJob.Name,
						Masked:   util.MaskString(cronJob.Name),
					},
				},
			})
		} else {
			// check the schedule format
			if _, err := CheckCronScheduleIsValid(cronJob.Spec.Schedule); err != nil {
				doc := apiDoc.GetApiDocV2("spec.schedule")

				failures = append(failures, common.Failure{
					Text:          fmt.Sprintf("CronJob %s has an invalid schedule: %s", cronJob.Name, err.Error()),
					KubernetesDoc: doc,
					Sensitive: []common.Sensitive{
						{
							Unmasked: cronJob.Namespace,
							Masked:   util.MaskString(cronJob.Namespace),
						},
						{
							Unmasked: cronJob.Name,
							Masked:   util.MaskString(cronJob.Name),
						},
					},
				})
			}

			// check the starting deadline
			if cronJob.Spec.StartingDeadlineSeconds != nil {
				if *cronJob.Spec.StartingDeadlineSeconds < 0 {
					doc := apiDoc.GetApiDocV2("spec.startingDeadlineSeconds")

					failures = append(failures, common.Failure{
						Text:          fmt.Sprintf("CronJob %s has a negative starting deadline", cronJob.Name),
						KubernetesDoc: doc,
						Sensitive: []common.Sensitive{
							{
								Unmasked: cronJob.Namespace,
								Masked:   util.MaskString(cronJob.Namespace),
							},
							{
								Unmasked: cronJob.Name,
								Masked:   util.MaskString(cronJob.Name),
							},
						},
					})

				}
			}

			// A CronJob whose Jobs are rejected by a quota or an admission policy
			// gets no Job, so the Job analyzer has nothing to look at. Only its
			// events tell. They are only read when a run is due that the
			// controller did not start, so a healthy CronJob costs no request.
			if cronJobMissedRun(cronJob, time.Now()) {
				evt, err := util.FetchLatestEvent(a.Context, a.Client, corev1.ObjectReference{
					Kind:      kind,
					Namespace: cronJob.Namespace,
					Name:      cronJob.Name,
					UID:       cronJob.UID,
				}, "FailedCreate", "SuccessfulCreate")
				if err == nil && evt != nil && evt.Reason == "FailedCreate" && evt.Message != "" {
					// Every run has a new Job name, and repeated events get a prefix.
					// Leave both out, so that the same finding reads the same in every
					// analysis.
					reason := strings.TrimPrefix(evt.Message, "(combined from similar events): ")
					reason = generatedJobName.ReplaceAllString(reason, "$1")
					failures = append(failures, common.Failure{
						Text:          fmt.Sprintf("CronJob %s cannot create its Jobs: %s", cronJob.Name, reason),
						KubernetesDoc: apiDoc.GetApiDocV2("spec.jobTemplate"),
						Sensitive: []common.Sensitive{
							{
								Unmasked: cronJob.Namespace,
								Masked:   util.MaskString(cronJob.Namespace),
							},
							{
								Unmasked: cronJob.Name,
								Masked:   util.MaskString(cronJob.Name),
							},
						},
					})
				}
			}
		}

		if len(failures) > 0 {
			preAnalysis[fmt.Sprintf("%s/%s", cronJob.Namespace, cronJob.Name)] = common.PreAnalysis{
				FailureDetails: failures,
			}
			AnalyzerErrorsMetric.WithLabelValues(kind, cronJob.Name, cronJob.Namespace).Set(float64(len(failures)))

		}
	}

	for key, value := range preAnalysis {
		currentAnalysis := common.Result{
			Kind:  kind,
			Name:  key,
			Error: value.FailureDetails,
		}
		a.Results = append(a.Results, currentAnalysis)
	}

	return a.Results, nil
}

// cronJobMissedRun reports whether a run of the CronJob is due that the controller did not start. The
// controller moves status.lastScheduleTime only after it created the Job of a run, so a run scheduled after
// it, or after the creation of a CronJob that never ran, has no Job. The schedule is read in the time zone
// of the CronJob like the controller does, and in UTC without one, which is the local time of the
// kube-controller-manager images. When it cannot be read here, a run counts as missed, so that the caller
// looks at the events rather than miss a failure.
func cronJobMissedRun(cronJob batchv1.CronJob, now time.Time) bool {
	spec := cronJob.Spec.Schedule
	if !strings.Contains(spec, "TZ") {
		timeZone := "UTC"
		if cronJob.Spec.TimeZone != nil {
			timeZone = *cronJob.Spec.TimeZone
		}
		spec = fmt.Sprintf("TZ=%s %s", timeZone, spec)
	}
	schedule, err := cron.ParseStandard(spec)
	if err != nil {
		return true
	}
	last := cronJob.CreationTimestamp.Time
	if cronJob.Status.LastScheduleTime != nil {
		last = cronJob.Status.LastScheduleTime.Time
	}
	return !schedule.Next(last).After(now)
}

// Check CRON schedule format
func CheckCronScheduleIsValid(schedule string) (bool, error) {
	_, err := cron.ParseStandard(schedule)
	if err != nil {
		return false, err
	}

	return true, nil
}
