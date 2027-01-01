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
	"slices"
	"strings"
	"sync"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/util"
	v1 "k8s.io/api/core/v1"
)

var (
	errorPattern = regexp.MustCompile(`(error|exception|fail)`)
	tailLines    = int64(100)
)

type LogAnalyzer struct {
}

func (LogAnalyzer) Analyze(a common.Analyzer) ([]common.Result, error) {

	kind := "Log"

	AnalyzerErrorsMetric.DeletePartialMatch(map[string]string{
		"analyzer_name": kind,
	})

	// search all namespaces for pods that are not running
	list, err := a.Client.GetClient().CoreV1().Pods(a.Namespace).List(a.Context, a.ListOptions())
	if err != nil {
		return nil, err
	}
	var preAnalysis = map[string]common.PreAnalysis{}
	var mutex sync.Mutex

	// Bounded concurrency: max 10 concurrent pod log requests
	concurrency := 10
	semaphore := make(chan struct{}, concurrency)
	var wg sync.WaitGroup

	// Iterate through each pod

	for _, pod := range list.Items {
		wg.Add(1)
		semaphore <- struct{}{} // Claim a worker slot

		go func(pod v1.Pod) {
			defer func() {
				<-semaphore // Release the Worker slot
				wg.Done()   // Notify waitgroup this pod is finished
			}()
			// The error gauge has one series per pod, so it is set once with the
			// failures of all its containers. A clean pod is set to 0.
			podFailures := 0
			// Sidecars are init containers that keep running beside the app, so
			// their logs matter as much as those of the other containers.
			containers := slices.Clone(pod.Spec.Containers)
			for _, c := range pod.Spec.InitContainers {
				if c.RestartPolicy != nil && *c.RestartPolicy == v1.ContainerRestartPolicyAlways {
					containers = append(containers, c)
				}
			}
			statuses := slices.Concat(pod.Status.ContainerStatuses, pod.Status.InitContainerStatuses)
			for _, c := range containers {
				var failures []common.Failure
				failures = append(failures, analyzeLogs(a, pod, c.Name, false, true)...)
				if containerHasRestarted(statuses, c.Name) {
					failures = append(failures, analyzeLogs(a, pod, c.Name, true, false)...)
				}
				if len(failures) > 0 {
					key := fmt.Sprintf("%s/%s/%s", pod.Namespace, pod.Name, c.Name)
					mutex.Lock()
					preAnalysis[key] = common.PreAnalysis{
						FailureDetails: failures,
						Pod:            pod,
					}
					mutex.Unlock()
				}
				podFailures += len(failures)
			}
			AnalyzerErrorsMetric.WithLabelValues(kind, pod.Name, pod.Namespace).Set(float64(podFailures))
		}(pod)
	}
	wg.Wait()
	for key, value := range preAnalysis {
		currentAnalysis := common.Result{
			Kind:  "Pod",
			Name:  key,
			Error: value.FailureDetails,
		}
		parent, found := util.GetParent(a.Client, value.Pod.ObjectMeta)
		if found {
			currentAnalysis.ParentObject = parent
		}
		a.Results = append(a.Results, currentAnalysis)
	}

	return a.Results, nil
}

func analyzeLogs(a common.Analyzer, pod v1.Pod, containerName string, previous bool, reportLogErrors bool) []common.Failure {
	podLogOptions := v1.PodLogOptions{
		TailLines: &tailLines,
		Container: containerName,
		Previous:  previous,
	}
	podLogs, err := a.Client.Client.CoreV1().Pods(pod.Namespace).GetLogs(pod.Name, &podLogOptions).DoRaw(a.Context)
	if err != nil {
		if !reportLogErrors {
			return nil
		}
		return []common.Failure{
			{
				Text: fmt.Sprintf("Error %s from Pod %s", err.Error(), pod.Name),
				Sensitive: []common.Sensitive{
					{
						Unmasked: pod.Name,
						Masked:   util.MaskString(pod.Name),
					},
				},
			},
		}
	}

	rawlogs := string(podLogs)
	if !errorPattern.MatchString(strings.ToLower(rawlogs)) {
		return nil
	}

	failureText := printErrorLines(rawlogs, errorPattern)
	if previous {
		failureText = fmt.Sprintf("previous container logs: %s", failureText)
	}
	return []common.Failure{
		{
			Text: failureText,
			Sensitive: []common.Sensitive{
				{
					Unmasked: pod.Name,
					Masked:   util.MaskString(pod.Name),
				},
			},
		},
	}
}

func containerHasRestarted(statuses []v1.ContainerStatus, containerName string) bool {
	for _, status := range statuses {
		if status.Name == containerName && status.RestartCount > 0 {
			return true
		}
	}
	return false
}

func printErrorLines(logs string, errorPattern *regexp.Regexp) string {
	// Split the logs into lines
	logLines := strings.Split(logs, "\n")

	// Check each line for errors and print the lines containing errors
	for _, line := range logLines {
		if errorPattern.MatchString(strings.ToLower(line)) {
			return line
		}
	}
	return ""
}
