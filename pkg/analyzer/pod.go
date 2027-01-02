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
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/util"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
)

// attachVolumeName finds the volume that an attach event of a pod is about, as in
// `Multi-Attach error for volume "pvc-1" Volume is already used by pod(s) web-0`.
var attachVolumeName = regexp.MustCompile(`for volume "([^"]+)"`)

type PodAnalyzer struct {
}

func (PodAnalyzer) Analyze(a common.Analyzer) ([]common.Result, error) {

	kind := "Pod"

	AnalyzerErrorsMetric.DeletePartialMatch(map[string]string{
		"analyzer_name": kind,
	})

	// search all namespaces for pods that are not running
	list, err := a.Client.GetClient().CoreV1().Pods(a.Namespace).List(a.Context, a.ListOptions())
	if err != nil {
		return nil, err
	}
	var preAnalysis = map[string]common.PreAnalysis{}

	for _, pod := range list.Items {
		var failures []common.Failure
		podReference := v1.ObjectReference{
			Kind:      kind,
			Namespace: pod.Namespace,
			Name:      pod.Name,
			UID:       pod.UID,
		}

		// Check for pending pods
		if pod.Status.Phase == "Pending" {
			// Check through container status to check for crashes
			for _, containerStatus := range pod.Status.Conditions {
				if containerStatus.Type == v1.PodScheduled && containerStatus.Reason == "Unschedulable" {
					if containerStatus.Message != "" {
						failures = append(failures, common.Failure{
							Text:      containerStatus.Message,
							Sensitive: []common.Sensitive{},
						})
					}
				}
				if containerStatus.Type == v1.PodScheduled && containerStatus.Reason == v1.PodReasonSchedulingGated {
					text := containerStatus.Message
					if text == "" {
						text = fmt.Sprintf("Pod %s/%s is in a SchedulingGated state and is blocked from scheduling due to non-empty scheduling gates", pod.Namespace, pod.Name)
					}
					failures = append(failures, common.Failure{
						Text:      text,
						Sensitive: []common.Sensitive{},
					})
				}
			}

			if hasContainerStarting(pod.Status.InitContainerStatuses) || hasContainerStarting(pod.Status.ContainerStatuses) {
				// A Scheduled event with subsecond precision can sort after a FailedMount in the same second.
				evt, err := util.FetchLatestWarningEvent(a.Context, a.Client, podReference)
				if err == nil && evt != nil {
					// FailedAttachVolume is a warning too, so a pod without any warning needs no second request.
					failures = append(failures, volumeAttachFailures(a, podReference)...)

					if isEvtErrorReason(evt.Reason) && evt.Message != "" && !isResolvedStartWarning(a, podReference, evt) {
						failures = append(failures, common.Failure{
							Text:      evt.Message,
							Sensitive: []common.Sensitive{},
						})
					}
				}
			}
		}

		// Check for evicted pods
		if pod.Status.Reason == "Evicted" {
			failure := common.Failure{
				Text:      fmt.Sprintf("Pod %s has been evicted", pod.Name),
				Sensitive: []common.Sensitive{},
			}

			if pod.Status.Message != "" {
				failure.Text = pod.Status.Message
			}

			failures = append(failures, failure)
		}

		// Check for errors in the init containers.
		failures = append(failures, analyzeContainerStatusFailures(a, pod.Status.InitContainerStatuses, podReference, string(pod.Status.Phase))...)

		// Check for errors in containers.
		failures = append(failures, analyzeContainerStatusFailures(a, pod.Status.ContainerStatuses, podReference, string(pod.Status.Phase))...)

		if len(failures) > 0 {
			preAnalysis[fmt.Sprintf("%s/%s", pod.Namespace, pod.Name)] = common.PreAnalysis{
				Pod:            pod,
				FailureDetails: failures,
			}
			AnalyzerErrorsMetric.WithLabelValues(kind, pod.Name, pod.Namespace).Set(float64(len(failures)))
		}
	}

	for key, value := range preAnalysis {
		var currentAnalysis = common.Result{
			Kind:  kind,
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

func analyzeContainerStatusFailures(a common.Analyzer, statuses []v1.ContainerStatus, pod v1.ObjectReference, statusPhase string) []common.Failure {
	var failures []common.Failure

	// Check through container status to check for crashes or unready
	for _, containerStatus := range statuses {
		if containerStatus.State.Waiting != nil {
			if containerStatus.State.Waiting.Reason == "CrashLoopBackOff" && containerStatus.LastTerminationState.Terminated != nil {
				// This represents container that is in CrashLoopBackOff state due to conditions such as OOMKilled
				text := fmt.Sprintf("the last termination reason is %s container=%s pod=%s", containerStatus.LastTerminationState.Terminated.Reason, containerStatus.Name, pod.Name)
				if msg := probeKillMessage(a, pod, containerStatus); msg != "" {
					text = fmt.Sprintf("the container is restarted because its probe fails: %s container=%s pod=%s", msg, containerStatus.Name, pod.Name)
				}
				failures = append(failures, common.Failure{
					Text:      text,
					Sensitive: []common.Sensitive{},
				})
			} else if isErrorReason(containerStatus.State.Waiting.Reason) && containerStatus.State.Waiting.Message != "" {
				failures = append(failures, common.Failure{
					Text:      containerStatus.State.Waiting.Message,
					Sensitive: []common.Sensitive{},
				})
			}
		} else if containerStatus.State.Terminated != nil {
			if containerStatus.State.Terminated.ExitCode != 0 {
				// This represents a container that is terminated abnormally
				// https://kubernetes.io/docs/concepts/workloads/pods/pod-lifecycle/#container-state-terminated
				exitCode := containerStatus.State.Terminated.ExitCode
				reason := containerStatus.State.Terminated.Reason
				if reason == "" {
					reason = "Unknown"
				}
				failures = append(failures, common.Failure{
					Text:      fmt.Sprintf("the termination reason is %s exitCode=%d container=%s pod=%s", reason, exitCode, containerStatus.Name, pod.Name),
					Sensitive: []common.Sensitive{},
				})
			}
		} else {
			// when the container runs again after the kubelet killed it for failing its liveness or startup probe
			if msg := probeKillMessage(a, pod, containerStatus); msg != "" && containerStatus.State.Running != nil {
				failures = append(failures, common.Failure{
					Text:      fmt.Sprintf("the container was restarted %d times because its probe fails: %s container=%s pod=%s", containerStatus.RestartCount, msg, containerStatus.Name, pod.Name),
					Sensitive: []common.Sensitive{},
				})
				continue
			}
			// when pod is Running but its ReadinessProbe fails
			if !containerStatus.Ready && statusPhase == "Running" {
				if msg := unhealthyMessage(a, pod, containerStatus); msg != "" {
					failures = append(failures, common.Failure{
						Text:      msg,
						Sensitive: []common.Sensitive{},
					})
				}
			}
		}
	}

	return failures
}

// probeKillMessage returns the newest liveness or startup probe failure reported for a container that the kubelet
// has since restarted. A container killed for a failing probe exits on SIGTERM or SIGKILL, so its termination reason
// ("Error", exit code 143 or 137) does not say why it keeps restarting; the probe's Unhealthy event does.
func probeKillMessage(a common.Analyzer, pod v1.ObjectReference, status v1.ContainerStatus) string {
	last := status.LastTerminationState.Terminated
	if status.RestartCount == 0 || last == nil || last.Reason == "OOMKilled" || (last.ExitCode != 137 && last.ExitCode != 143) {
		return ""
	}
	// RestartCount never goes back, and a probe that fails now does not explain a restart of last week.
	if !restartsAreRecent(status) {
		return ""
	}
	selector := fields.Set{"involvedObject.kind": pod.Kind, "involvedObject.name": pod.Name}
	events, err := a.Client.GetClient().CoreV1().Events(pod.Namespace).List(a.Context,
		metav1.ListOptions{FieldSelector: selector.AsSelector().String()})
	if err != nil {
		return ""
	}
	var newest *v1.Event
	for i := range events.Items {
		evt := &events.Items[i]
		if evt.InvolvedObject.Kind != pod.Kind || evt.InvolvedObject.Name != pod.Name ||
			(pod.UID != "" && evt.InvolvedObject.UID != "" && evt.InvolvedObject.UID != pod.UID) || evt.Reason != "Unhealthy" {
			continue
		}
		msg := strings.ToLower(evt.Message)
		if !strings.HasPrefix(msg, "liveness probe failed") && !strings.HasPrefix(msg, "startup probe failed") {
			continue
		}
		// The kubelet sets fieldPath to spec.containers{name} for container events.
		if fp := evt.InvolvedObject.FieldPath; fp != "" && !strings.Contains(fp, "{"+status.Name+"}") {
			continue
		}
		// A probe that fails only since the restart is not the reason for it.
		if !last.FinishedAt.IsZero() && evt.FirstTimestamp.After(last.FinishedAt.Time) {
			continue
		}
		if newest == nil || util.EventTime(evt).After(util.EventTime(newest)) {
			newest = evt
		}
	}
	if newest == nil {
		return ""
	}
	return newest.Message
}

// unhealthyMessage returns the newest probe failure reported for a container. Other events of the pod,
// or probe failures of its other containers, say nothing about why this container is not ready.
func unhealthyMessage(a common.Analyzer, pod v1.ObjectReference, status v1.ContainerStatus) string {
	selector := fields.Set{"involvedObject.kind": pod.Kind, "involvedObject.name": pod.Name}
	events, err := a.Client.GetClient().CoreV1().Events(pod.Namespace).List(a.Context,
		metav1.ListOptions{FieldSelector: selector.AsSelector().String()})
	if err != nil {
		return ""
	}
	var newest *v1.Event
	for i := range events.Items {
		evt := &events.Items[i]
		if evt.InvolvedObject.Kind != pod.Kind || evt.InvolvedObject.Name != pod.Name ||
			(pod.UID != "" && evt.InvolvedObject.UID != "" && evt.InvolvedObject.UID != pod.UID) ||
			evt.Reason != "Unhealthy" || evt.Message == "" {
			continue
		}
		if fp := evt.InvolvedObject.FieldPath; fp != "" && !strings.Contains(fp, "{"+status.Name+"}") {
			continue
		}
		if newest == nil || util.EventTime(evt).After(util.EventTime(newest)) {
			newest = evt
		}
	}
	if newest == nil {
		return ""
	}
	return newest.Message
}

// isResolvedStartWarning reports whether the kubelet got past a mount or sandbox warning of a pod that is still
// starting. It pulls images and creates containers only after the volumes are mounted and the sandbox is up, so any
// such event since the warning means that it no longer applies. The kubelet records whole seconds, so an event from
// the same second counts too.
func isResolvedStartWarning(a common.Analyzer, pod v1.ObjectReference, warning *v1.Event) bool {
	selector := fields.Set{"involvedObject.kind": pod.Kind, "involvedObject.name": pod.Name}
	events, err := a.Client.GetClient().CoreV1().Events(pod.Namespace).List(a.Context,
		metav1.ListOptions{FieldSelector: selector.AsSelector().String()})
	if err != nil {
		return false
	}
	for i := range events.Items {
		evt := &events.Items[i]
		if evt.InvolvedObject.Kind != pod.Kind || evt.InvolvedObject.Name != pod.Name || evt.InvolvedObject.UID != warning.InvolvedObject.UID {
			continue
		}
		switch evt.Reason {
		case "Pulling", "Pulled", "Created":
			if !util.EventTime(evt).Before(util.EventTime(warning)) {
				return true
			}
		}
	}
	return false
}

// volumeAttachFailures returns, for each volume of a starting pod, why it could not be attached to the node, unless it
// has been attached since. The latest warning alone is not enough: the attach/detach controller reports a Multi-Attach
// error only once per volume, so another volume's event or a FailedMount can be newer while this one is still stuck.
func volumeAttachFailures(a common.Analyzer, pod v1.ObjectReference) []common.Failure {
	selector := fields.Set{"involvedObject.kind": pod.Kind, "involvedObject.name": pod.Name}
	events, err := a.Client.GetClient().CoreV1().Events(pod.Namespace).List(a.Context,
		metav1.ListOptions{FieldSelector: selector.AsSelector().String()})
	if err != nil {
		return nil
	}

	latest := map[string]*v1.Event{}
	var volumesReady time.Time
	for i := range events.Items {
		evt := &events.Items[i]
		if evt.InvolvedObject.Kind != pod.Kind || evt.InvolvedObject.Name != pod.Name || evt.InvolvedObject.UID != pod.UID {
			continue
		}
		at := util.EventTime(evt)
		switch evt.Reason {
		case "FailedAttachVolume", "SuccessfulAttachVolume":
			match := attachVolumeName.FindStringSubmatch(evt.Message)
			if match == nil {
				continue
			}
			prev, seen := latest[match[1]]
			// Events have whole seconds. A volume is attached after its failures, so success wins a tie.
			if !seen || at.After(util.EventTime(prev)) ||
				(at.Equal(util.EventTime(prev)) && evt.Reason == "SuccessfulAttachVolume") {
				latest[match[1]] = evt
			}
		case "Pulling", "Pulled", "Created":
			// The kubelet gets here only after every volume is attached and mounted.
			if at.After(volumesReady) {
				volumesReady = at
			}
		}
	}

	var failures []common.Failure
	// Sorted, so that the same finding reads the same in every analysis.
	for _, volume := range slices.Sorted(maps.Keys(latest)) {
		evt := latest[volume]
		if evt.Reason != "FailedAttachVolume" || !util.EventTime(evt).After(volumesReady) {
			continue
		}
		failures = append(failures, common.Failure{
			Text: strings.TrimSpace(evt.Message),
			Sensitive: []common.Sensitive{
				{
					Unmasked: volume,
					Masked:   util.MaskString(volume),
				},
			},
		})
	}
	return failures
}

func isErrorReason(reason string) bool {
	failureReasons := []string{
		"CrashLoopBackOff", "ImagePullBackOff", "CreateContainerConfigError", "PreCreateHookError", "CreateContainerError",
		"PreStartHookError", "RunContainerError", "ImageInspectError", "ErrImagePull", "ErrImageNeverPull", "InvalidImageName",
	}

	for _, r := range failureReasons {
		if r == reason {
			return true
		}
	}
	return false
}

func hasContainerStarting(statuses []v1.ContainerStatus) bool {
	for _, containerStatus := range statuses {
		if containerStatus.State.Waiting != nil &&
			(containerStatus.State.Waiting.Reason == "ContainerCreating" || containerStatus.State.Waiting.Reason == "PodInitializing") {
			return true
		}
	}
	return false
}

func isEvtErrorReason(reason string) bool {
	failureReasons := []string{
		"FailedCreatePodSandBox", "FailedMount",
	}

	for _, r := range failureReasons {
		if r == reason {
			return true
		}
	}
	return false
}
