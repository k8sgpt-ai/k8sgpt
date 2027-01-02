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
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
)

func TestPodAnalyzer(t *testing.T) {
	tests := []struct {
		name         string
		config       common.Analyzer
		expectations []struct {
			name          string
			failuresCount int
		}
	}{
		{
			name: "Pending pods, namespace filtering and readiness probe failure",
			config: common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(
						&v1.Pod{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "Pod1",
								Namespace: "default",
							},
							Status: v1.PodStatus{
								Phase: v1.PodPending,
								Conditions: []v1.PodCondition{
									{
										// This condition will contribute to failures.
										Type:    v1.PodScheduled,
										Reason:  "Unschedulable",
										Message: "0/1 nodes are available: 1 node(s) had taint {node-role.kubernetes.io/master: }, that the pod didn't tolerate.",
									},
									{
										// This condition won't contribute to failures.
										Type:   v1.PodScheduled,
										Reason: "Unexpected failure",
									},
								},
							},
						},
						&v1.Pod{
							// This pod won't be selected because of namespace filtering.
							ObjectMeta: metav1.ObjectMeta{
								Name:      "Pod2",
								Namespace: "test",
							},
						},
						&v1.Pod{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "Pod3",
								Namespace: "default",
							},
							Status: v1.PodStatus{
								// When pod is Running but its ReadinessProbe fails
								Phase: v1.PodRunning,
								ContainerStatuses: []v1.ContainerStatus{
									{
										Ready: false,
									},
								},
							},
						},
						&v1.Event{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "Event1",
								Namespace: "default",
							},
							InvolvedObject: v1.ObjectReference{
								Kind:      "Pod",
								Name:      "Pod3",
								Namespace: "default",
							},
							Reason:  "Unhealthy",
							Message: "readiness probe failed: the detail reason here ...",
							Source:  v1.EventSource{Component: "eventTest"},
							Count:   1,
							Type:    v1.EventTypeWarning,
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
					name:          "default/Pod1",
					failuresCount: 1,
				},
				{
					name:          "default/Pod3",
					failuresCount: 1,
				},
			},
		},
		{
			name: "SchedulingGated pods with and without a message",
			config: common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(
						&v1.Pod{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "GatedPod1",
								Namespace: "default",
							},
							Status: v1.PodStatus{
								Phase: v1.PodPending,
								Conditions: []v1.PodCondition{
									{
										// A gated pod usually has an empty message;
										// a default message is generated instead.
										Type:   v1.PodScheduled,
										Status: v1.ConditionFalse,
										Reason: v1.PodReasonSchedulingGated,
									},
								},
							},
						},
						&v1.Pod{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "GatedPod2",
								Namespace: "default",
							},
							Status: v1.PodStatus{
								Phase: v1.PodPending,
								Conditions: []v1.PodCondition{
									{
										// When a message is present, it is surfaced as-is.
										Type:    v1.PodScheduled,
										Status:  v1.ConditionFalse,
										Reason:  v1.PodReasonSchedulingGated,
										Message: "Scheduling is blocked due to non-empty scheduling gates",
									},
								},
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
					name:          "default/GatedPod1",
					failuresCount: 1,
				},
				{
					name:          "default/GatedPod2",
					failuresCount: 1,
				},
			},
		},
		{
			name: "Evicted pod with message",
			config: common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(
						&v1.Pod{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "EvictedPod",
								Namespace: "default",
							},
							Status: v1.PodStatus{
								Reason:  "Evicted",
								Message: "Pod was rejected: The node had condition: [DiskPressure]. ",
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
					name:          "default/EvictedPod",
					failuresCount: 1,
				},
			},
		},
		{
			name: "Evicted pod without message",
			config: common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(
						&v1.Pod{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "EvictedPod",
								Namespace: "default",
							},
							Status: v1.PodStatus{
								Reason:  "Evicted",
								Message: "",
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
					name:          "default/EvictedPod",
					failuresCount: 1,
				},
			},
		},
		{
			name: "readiness probe failure without any event",
			config: common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(
						&v1.Pod{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "Pod1",
								Namespace: "default",
							},
							Status: v1.PodStatus{
								// When pod is Running but its ReadinessProbe fails
								// It won't contribute to any failures because
								// there's no event present.
								Phase: v1.PodRunning,
								ContainerStatuses: []v1.ContainerStatus{
									{
										Ready: false,
									},
								},
							},
						},
					),
				},
				Context:   context.Background(),
				Namespace: "default",
			},
		},
		{
			name: "Init container status state waiting",
			config: common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(
						&v1.Pod{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "Pod1",
								Namespace: "default",
							},
							Status: v1.PodStatus{
								Phase: v1.PodPending,
								InitContainerStatuses: []v1.ContainerStatus{
									{
										Ready: true,
										State: v1.ContainerState{
											Running: &v1.ContainerStateRunning{
												StartedAt: metav1.Now(),
											},
										},
									},
									{
										Ready: false,
										State: v1.ContainerState{
											Waiting: &v1.ContainerStateWaiting{
												// This represents a container that is still being created or blocked due to conditions such as OOMKilled
												Reason: "ContainerCreating",
											},
										},
									},
								},
							},
						},
						&v1.Event{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "Event1",
								Namespace: "default",
							},
							InvolvedObject: v1.ObjectReference{
								Kind:      "Pod",
								Name:      "Pod1",
								Namespace: "default",
							},
							Reason:  "FailedCreatePodSandBox",
							Message: "failed to create the pod sandbox ...",
							Type:    v1.EventTypeWarning,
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
					name:          "default/Pod1",
					failuresCount: 1,
				},
			},
		},
		{
			name: "Container status state waiting but no event reported",
			config: common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(
						&v1.Pod{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "Pod1",
								Namespace: "default",
							},
							Status: v1.PodStatus{
								Phase: v1.PodPending,
								ContainerStatuses: []v1.ContainerStatus{
									{
										Ready: false,
										State: v1.ContainerState{
											Waiting: &v1.ContainerStateWaiting{
												// This represents a container that is still being created or blocked due to conditions such as OOMKilled
												Reason: "ContainerCreating",
											},
										},
									},
								},
							},
						},
					),
				},
				Context:   context.Background(),
				Namespace: "default",
			},
		},
		{
			name: "Container status state waiting",
			config: common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(
						&v1.Pod{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "Pod1",
								Namespace: "default",
							},
							Status: v1.PodStatus{
								Phase: v1.PodPending,
								ContainerStatuses: []v1.ContainerStatus{
									{
										Name:  "Container1",
										Ready: false,
										State: v1.ContainerState{
											Waiting: &v1.ContainerStateWaiting{
												// This represents a container that is still being created or blocked due to conditions such as OOMKilled
												Reason: "ContainerCreating",
											},
										},
									},
									{
										Name:  "Container2",
										Ready: false,
										State: v1.ContainerState{
											Waiting: &v1.ContainerStateWaiting{
												// This represents container that is in CrashLoopBackOff state due to conditions such as OOMKilled
												Reason: "CrashLoopBackOff",
											},
										},
										LastTerminationState: v1.ContainerState{
											Terminated: &v1.ContainerStateTerminated{
												Reason: "test reason",
											},
										},
									},
									{
										Name:  "Container3",
										Ready: false,
										State: v1.ContainerState{
											Waiting: &v1.ContainerStateWaiting{
												// This won't contribute to failures.
												Reason:  "RandomReason",
												Message: "This container won't be present in the failures",
											},
										},
									},
									{
										Name:  "Container4",
										Ready: false,
										State: v1.ContainerState{
											Waiting: &v1.ContainerStateWaiting{
												// Valid error reason.
												Reason:  "PreStartHookError",
												Message: "Container4 encountered PreStartHookError",
											},
										},
									},
									{
										Name:  "Container5",
										Ready: false,
										State: v1.ContainerState{
											Waiting: &v1.ContainerStateWaiting{
												// Valid error reason.
												Reason:  "CrashLoopBackOff",
												Message: "Container4 encountered CrashLoopBackOff",
											},
										},
									},
								},
							},
						},
						&v1.Event{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "Event1",
								Namespace: "default",
							},
							InvolvedObject: v1.ObjectReference{
								Kind:      "Pod",
								Name:      "Pod1",
								Namespace: "default",
							},
							// This reason won't contribute to failures.
							Reason: "RandomEvent",
							Type:   v1.EventTypeWarning,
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
					name:          "default/Pod1",
					failuresCount: 3,
				},
			},
		},
		{
			name: "Terminated container with non-zero exit code",
			config: common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(
						&v1.Pod{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "Pod1",
								Namespace: "default",
							},
							Status: v1.PodStatus{
								Phase: v1.PodFailed,
								ContainerStatuses: []v1.ContainerStatus{
									{
										Name:  "Container1",
										Ready: false,
										State: v1.ContainerState{
											Terminated: &v1.ContainerStateTerminated{
												ExitCode: 1,
												Reason:   "Error",
											},
										},
									},
									{
										Name:  "Container2",
										Ready: false,
										State: v1.ContainerState{
											Terminated: &v1.ContainerStateTerminated{
												ExitCode: 2,
												Reason:   "",
											},
										},
									},
								},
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
					name:          "default/Pod1",
					failuresCount: 2,
				},
			},
		},
	}

	podAnalyzer := PodAnalyzer{}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			results, err := podAnalyzer.Analyze(tt.config)
			require.NoError(t, err)

			if tt.expectations == nil {
				require.Equal(t, 0, len(results))
			} else {
				sort.Slice(results, func(i, j int) bool {
					return results[i].Name < results[j].Name
				})

				require.Equal(t, len(tt.expectations), len(results))

				for i, result := range results {
					require.Equal(t, tt.expectations[i].name, result.Name)
					require.Equal(t, tt.expectations[i].failuresCount, len(result.Error))
				}
			}
		})
	}
}

func TestPodAnalyzerFailedMountInSameSecondAsScheduled(t *testing.T) {
	pod := &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default", UID: "pod-uid"},
		Status: v1.PodStatus{
			Phase: v1.PodPending,
			ContainerStatuses: []v1.ContainerStatus{{
				Name:  "app",
				State: v1.ContainerState{Waiting: &v1.ContainerStateWaiting{Reason: "ContainerCreating"}},
			}},
		},
	}
	ref := v1.ObjectReference{Kind: "Pod", Namespace: pod.Namespace, Name: pod.Name, UID: pod.UID}
	// On K3s the scheduler recorded microseconds, but kubelet only recorded whole seconds.
	at := time.Date(2026, 12, 19, 10, 1, 28, 0, time.UTC)
	scheduled := &v1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: "scheduled", Namespace: pod.Namespace},
		InvolvedObject: ref,
		Type:           v1.EventTypeNormal,
		Reason:         "Scheduled",
		EventTime:      metav1.NewMicroTime(at.Add(345662 * time.Microsecond)),
	}
	mount := &v1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: "mount", Namespace: pod.Namespace},
		InvolvedObject: ref,
		Type:           v1.EventTypeWarning,
		Reason:         "FailedMount",
		Message:        `MountVolume.SetUp failed for volume "cfg" : configmap "app-config" not found`,
		LastTimestamp:  metav1.NewTime(at),
	}

	results, err := PodAnalyzer{}.Analyze(common.Analyzer{
		Client:    &kubernetes.Client{Client: fake.NewSimpleClientset(pod, scheduled, mount)},
		Context:   t.Context(),
		Namespace: pod.Namespace,
	})
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Len(t, results[0].Error, 1)
	require.Equal(t, mount.Message, results[0].Error[0].Text)
}

func TestPodAnalyzerResolvedStartWarning(t *testing.T) {
	pod := &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default", UID: "pod-uid"},
		Status: v1.PodStatus{
			Phase: v1.PodPending,
			ContainerStatuses: []v1.ContainerStatus{{
				Name:  "app",
				State: v1.ContainerState{Waiting: &v1.ContainerStateWaiting{Reason: "ContainerCreating"}},
			}},
		},
	}
	event := func(eventType, reason string, second int64, uid types.UID) *v1.Event {
		return &v1.Event{
			ObjectMeta:     metav1.ObjectMeta{Name: fmt.Sprintf("%s-%d", strings.ToLower(reason), second), Namespace: pod.Namespace},
			InvolvedObject: v1.ObjectReference{Kind: "Pod", Namespace: pod.Namespace, Name: pod.Name, UID: uid},
			Type:           eventType,
			Reason:         reason,
			Message:        reason,
			LastTimestamp:  metav1.Unix(second, 0),
		}
	}
	warning := func(reason string, second int64) *v1.Event {
		return event(v1.EventTypeWarning, reason, second, pod.UID)
	}
	progress := func(reason string, second int64) *v1.Event {
		return event(v1.EventTypeNormal, reason, second, pod.UID)
	}

	tests := []struct {
		name   string
		events []runtime.Object
		want   string // text of the single failure; empty means no result
	}{
		{
			name:   "image pull after the mount",
			events: []runtime.Object{warning("FailedMount", 1), progress("Pulling", 30)},
		},
		{
			name:   "image already on the node",
			events: []runtime.Object{warning("FailedCreatePodSandBox", 1), progress("Pulled", 30)},
		},
		{
			name:   "image pull in the same second",
			events: []runtime.Object{warning("FailedMount", 1), progress("Pulling", 1)},
		},
		{
			name:   "mount fails again after the image pull",
			events: []runtime.Object{progress("Pulling", 1), warning("FailedMount", 30)},
			want:   "FailedMount",
		},
		{
			name:   "newer event says nothing about the mount",
			events: []runtime.Object{warning("FailedMount", 1), progress("Scheduled", 30)},
			want:   "FailedMount",
		},
		{
			name:   "image pull of an earlier pod with the same name",
			events: []runtime.Object{warning("FailedMount", 1), event(v1.EventTypeNormal, "Pulling", 1, "old-uid")},
			want:   "FailedMount",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			results, err := PodAnalyzer{}.Analyze(common.Analyzer{
				Client:    &kubernetes.Client{Client: fake.NewSimpleClientset(append(tt.events, pod)...)},
				Context:   t.Context(),
				Namespace: pod.Namespace,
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

func TestPodAnalyzerVolumeAttachFailures(t *testing.T) {
	const (
		multiAttach = `Multi-Attach error for volume "pvc-data" Volume is already used by pod(s) db-0`
		// Kubernetes 1.37, 1.36.4 and 1.35.9 changed the wording of the Multi-Attach error.
		waitDetach  = `Waiting for detach for volume "pvc-data" Volume is already used by pod(s) db-0`
		attachData  = `AttachVolume.Attach failed for volume "pvc-data" : rpc error: code = NotFound desc = volume not found`
		attachLogs  = `AttachVolume.Attach failed for volume "pvc-logs" : rpc error: code = NotFound desc = volume not found`
		attachedOK  = `AttachVolume.Attach succeeded for volume "pvc-data" `
		mountConfig = `MountVolume.SetUp failed for volume "cfg" : configmap "db-config" not found`
	)
	pod := &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "db-1", Namespace: "default", UID: "pod-uid"},
		Status: v1.PodStatus{
			Phase: v1.PodPending,
			ContainerStatuses: []v1.ContainerStatus{{
				Name:  "db",
				State: v1.ContainerState{Waiting: &v1.ContainerStateWaiting{Reason: "ContainerCreating"}},
			}},
		},
	}
	event := func(eventType, reason, message string, second int64) *v1.Event {
		return &v1.Event{
			ObjectMeta:     metav1.ObjectMeta{Name: fmt.Sprintf("%s-%d-%d", strings.ToLower(reason), second, len(message)), Namespace: pod.Namespace},
			InvolvedObject: v1.ObjectReference{Kind: "Pod", Namespace: pod.Namespace, Name: pod.Name, UID: pod.UID},
			Type:           eventType,
			Reason:         reason,
			Message:        message,
			LastTimestamp:  metav1.Unix(second, 0),
		}
	}
	attachFailed := func(message string, second int64) *v1.Event {
		return event(v1.EventTypeWarning, "FailedAttachVolume", message, second)
	}
	attached := func(second int64) *v1.Event {
		return event(v1.EventTypeNormal, "SuccessfulAttachVolume", attachedOK, second)
	}
	mountFailed := func(second int64) *v1.Event {
		return event(v1.EventTypeWarning, "FailedMount", mountConfig, second)
	}
	earlierPod := attachFailed(multiAttach, 1)
	earlierPod.InvolvedObject.UID = "old-uid"

	tests := []struct {
		name   string
		events []runtime.Object
		want   []string // failure texts in order; empty means no result
	}{
		{
			name:   "volume is still attached to another node",
			events: []runtime.Object{attachFailed(multiAttach, 1)},
			want:   []string{multiAttach},
		},
		{
			name:   "volume is still attached to another node, newer wording",
			events: []runtime.Object{attachFailed(waitDetach, 1), mountFailed(120)},
			want:   []string{waitDetach, mountConfig},
		},
		{
			name:   "volume attached since, newer wording",
			events: []runtime.Object{attachFailed(waitDetach, 1), attached(30)},
		},
		{
			name:   "attach failure behind a newer mount failure",
			events: []runtime.Object{attachFailed(multiAttach, 1), mountFailed(120)},
			want:   []string{multiAttach, mountConfig},
		},
		{
			name:   "newest failure of each volume",
			events: []runtime.Object{attachFailed(attachLogs, 5), attachFailed(multiAttach, 1), attachFailed(attachData, 30)},
			want:   []string{attachData, attachLogs},
		},
		{
			name:   "volume attached since",
			events: []runtime.Object{attachFailed(multiAttach, 1), attached(30)},
		},
		{
			name:   "volume attached in the same second",
			events: []runtime.Object{attached(1), attachFailed(multiAttach, 1)},
		},
		{
			name:   "one of two volumes attached since",
			events: []runtime.Object{attachFailed(multiAttach, 1), attachFailed(attachLogs, 1), attached(30)},
			want:   []string{attachLogs},
		},
		{
			name:   "attach event lost but the image is being pulled",
			events: []runtime.Object{attachFailed(multiAttach, 1), event(v1.EventTypeNormal, "Pulling", "Pulling image", 30)},
		},
		{
			name:   "earlier pod with the same name",
			events: []runtime.Object{earlierPod},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			results, err := PodAnalyzer{}.Analyze(common.Analyzer{
				Client:    &kubernetes.Client{Client: fake.NewSimpleClientset(append(tt.events, pod)...)},
				Context:   t.Context(),
				Namespace: pod.Namespace,
			})
			require.NoError(t, err)
			if len(tt.want) == 0 {
				require.Empty(t, results)
				return
			}
			require.Len(t, results, 1)
			var got []string
			for _, failure := range results[0].Error {
				got = append(got, failure.Text)
			}
			require.Equal(t, tt.want, got)
		})
	}
}

func TestPodAnalyzerStartingPodWithoutWarning(t *testing.T) {
	pod := &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default", UID: "pod-uid"},
		Status: v1.PodStatus{
			Phase: v1.PodPending,
			ContainerStatuses: []v1.ContainerStatus{{
				Name:  "web",
				State: v1.ContainerState{Waiting: &v1.ContainerStateWaiting{Reason: "ContainerCreating"}},
			}},
		},
	}
	client := fake.NewSimpleClientset(pod)
	results, err := PodAnalyzer{}.Analyze(common.Analyzer{
		Client:    &kubernetes.Client{Client: client},
		Context:   t.Context(),
		Namespace: pod.Namespace,
	})
	require.NoError(t, err)
	require.Empty(t, results)

	eventLists := 0
	for _, action := range client.Actions() {
		if action.Matches("list", "events") {
			eventLists++
		}
	}
	require.Equal(t, 1, eventLists, "a starting pod without a warning needs one request for events")
}

func TestPodAnalyzerProbeKills(t *testing.T) {
	probeEvent := func(name, container, message string, at time.Time) *v1.Event {
		return &v1.Event{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
			InvolvedObject: v1.ObjectReference{
				Kind:      "Pod",
				Name:      "web",
				Namespace: "default",
				FieldPath: "spec.containers{" + container + "}",
			},
			Reason:        "Unhealthy",
			Message:       message,
			Type:          v1.EventTypeWarning,
			LastTimestamp: metav1.NewTime(at),
		}
	}
	pod := func(status v1.ContainerStatus) *v1.Pod {
		return &v1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
			Status:     v1.PodStatus{Phase: v1.PodRunning, ContainerStatuses: []v1.ContainerStatus{status}},
		}
	}
	now := time.Now()
	killedAt := func(exitCode int32, at time.Time) v1.ContainerState {
		return v1.ContainerState{Terminated: &v1.ContainerStateTerminated{ExitCode: exitCode, Reason: "Error", FinishedAt: metav1.NewTime(at)}}
	}
	killed := func(exitCode int32) v1.ContainerState { return killedAt(exitCode, now) }
	firstSeen := func(evt *v1.Event, at time.Time) *v1.Event {
		evt.FirstTimestamp = metav1.NewTime(at)
		return evt
	}
	liveness := `Liveness probe failed: Get "http://10.244.0.14:9090/": dial tcp 10.244.0.14:9090: connect: connection refused`

	tests := []struct {
		name    string
		objects []runtime.Object
		want    []string // substrings of the single failure; nil means no result
	}{
		{
			name: "crash loop caused by a failing liveness probe names the probe",
			objects: []runtime.Object{
				pod(v1.ContainerStatus{
					Name:                 "web",
					RestartCount:         4,
					State:                v1.ContainerState{Waiting: &v1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
					LastTerminationState: killed(143),
				}),
				probeEvent("old", "web", "Liveness probe failed: HTTP probe failed with statuscode: 500", now.Add(-time.Minute)),
				probeEvent("new", "web", liveness, now),
			},
			want: []string{"its probe fails", liveness, "container=web"},
		},
		{
			name: "running container restarted by its liveness probe is reported",
			objects: []runtime.Object{
				pod(v1.ContainerStatus{
					Name:                 "web",
					Ready:                true,
					RestartCount:         2,
					State:                v1.ContainerState{Running: &v1.ContainerStateRunning{}},
					LastTerminationState: killed(137),
				}),
				probeEvent("new", "web", liveness, now),
			},
			want: []string{"restarted 2 times because its probe fails", liveness},
		},
		{
			name: "a crash with its own exit code is not blamed on an old probe failure",
			objects: []runtime.Object{
				pod(v1.ContainerStatus{
					Name:                 "web",
					RestartCount:         3,
					State:                v1.ContainerState{Waiting: &v1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
					LastTerminationState: killed(1),
				}),
				probeEvent("new", "web", liveness, now),
			},
			want: []string{"the last termination reason is Error"},
		},
		{
			name: "a probe failure of another container is ignored",
			objects: []runtime.Object{
				pod(v1.ContainerStatus{
					Name:                 "web",
					Ready:                true,
					RestartCount:         2,
					State:                v1.ContainerState{Running: &v1.ContainerStateRunning{}},
					LastTerminationState: killed(137),
				}),
				probeEvent("new", "sidecar", liveness, now),
			},
		},
		{
			name: "a probe failure of today is not blamed for a restart of last week",
			objects: []runtime.Object{
				pod(v1.ContainerStatus{
					Name:                 "web",
					Ready:                true,
					RestartCount:         1,
					State:                v1.ContainerState{Running: &v1.ContainerStateRunning{}},
					LastTerminationState: killedAt(143, now.Add(-7*24*time.Hour)),
				}),
				probeEvent("new", "web", liveness, now.Add(-5*time.Minute)),
			},
		},
		{
			name: "a failing readiness probe is reported for a container that was restarted last week",
			objects: []runtime.Object{
				pod(v1.ContainerStatus{
					Name:                 "web",
					RestartCount:         1,
					State:                v1.ContainerState{Running: &v1.ContainerStateRunning{}},
					LastTerminationState: killedAt(137, now.Add(-7*24*time.Hour)),
				}),
				probeEvent("old", "web", liveness, now.Add(-50*time.Minute)),
				probeEvent("new", "web", "Readiness probe failed: HTTP probe failed with statuscode: 503", now),
			},
			want: []string{"Readiness probe failed: HTTP probe failed with statuscode: 503"},
		},
		{
			name: "a probe that fails only since the restart is not blamed for it",
			objects: []runtime.Object{
				pod(v1.ContainerStatus{
					Name:                 "web",
					Ready:                true,
					RestartCount:         1,
					State:                v1.ContainerState{Running: &v1.ContainerStateRunning{}},
					LastTerminationState: killedAt(143, now.Add(-30*time.Minute)),
				}),
				firstSeen(probeEvent("new", "web", liveness, now.Add(-10*time.Minute)), now.Add(-10*time.Minute)),
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			results, err := PodAnalyzer{}.Analyze(common.Analyzer{
				Client:    &kubernetes.Client{Client: fake.NewSimpleClientset(tt.objects...)},
				Context:   context.Background(),
				Namespace: "default",
			})
			require.NoError(t, err)
			if tt.want == nil {
				require.Empty(t, results)
				return
			}
			require.Len(t, results, 1)
			require.Len(t, results[0].Error, 1)
			for _, s := range tt.want {
				require.Contains(t, results[0].Error[0].Text, s)
			}
			if tt.name == "a crash with its own exit code is not blamed on an old probe failure" {
				require.NotContains(t, results[0].Error[0].Text, "probe")
			}
		})
	}
}

func TestPodAnalyzerReadinessPerContainer(t *testing.T) {
	now := time.Now()
	event := func(name, container, reason, message string, at time.Time) *v1.Event {
		return &v1.Event{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
			InvolvedObject: v1.ObjectReference{
				Kind:      "Pod",
				Name:      "web",
				Namespace: "default",
				FieldPath: "spec.containers{" + container + "}",
			},
			Reason:        reason,
			Message:       message,
			Type:          v1.EventTypeWarning,
			LastTimestamp: metav1.NewTime(at),
		}
	}
	pod := func(appReady, cacheReady bool) *v1.Pod {
		running := v1.ContainerState{Running: &v1.ContainerStateRunning{}}
		return &v1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
			Status: v1.PodStatus{Phase: v1.PodRunning, ContainerStatuses: []v1.ContainerStatus{
				{Name: "app", Ready: appReady, State: running},
				{Name: "cache", Ready: cacheReady, State: running},
			}},
		}
	}
	appFailure := "Readiness probe failed: HTTP probe failed with statuscode: 503"
	cacheFailure := "Readiness probe failed: dial tcp 10.0.0.5:6379: connect: connection refused"

	tests := []struct {
		name    string
		objects []runtime.Object
		want    []string // the failure texts in order; nil means no result
	}{
		{
			name: "each container reports its own readiness failure",
			objects: []runtime.Object{
				pod(false, false),
				event("app", "app", "Unhealthy", appFailure, now.Add(-10*time.Second)),
				event("cache", "cache", "Unhealthy", cacheFailure, now),
			},
			want: []string{appFailure, cacheFailure},
		},
		{
			name: "a newer event of another container does not hide the failure",
			objects: []runtime.Object{
				pod(false, true),
				event("app", "app", "Unhealthy", appFailure, now.Add(-5*time.Second)),
				event("cache", "cache", "Started", "Started container cache", now),
			},
			want: []string{appFailure},
		},
		{
			name: "a readiness failure of another container is ignored",
			objects: []runtime.Object{
				pod(false, true),
				event("cache", "cache", "Unhealthy", cacheFailure, now),
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			results, err := PodAnalyzer{}.Analyze(common.Analyzer{
				Client:    &kubernetes.Client{Client: fake.NewSimpleClientset(tt.objects...)},
				Context:   context.Background(),
				Namespace: "default",
			})
			require.NoError(t, err)
			if tt.want == nil {
				require.Empty(t, results)
				return
			}
			require.Len(t, results, 1)
			var got []string
			for _, failure := range results[0].Error {
				got = append(got, failure.Text)
			}
			require.Equal(t, tt.want, got)
		})
	}
}

func TestPodAnalyzerInitContainerFailedMount(t *testing.T) {
	const failedMountMsg = `MountVolume.SetUp failed for volume "cfg" : configmap "app-config" not found`
	const sandboxMsg = "Failed to create pod sandbox: network plugin is not ready"

	podEvent := func(reason, message string) *v1.Event {
		return &v1.Event{
			ObjectMeta: metav1.ObjectMeta{Name: "evt-1", Namespace: "default"},
			InvolvedObject: v1.ObjectReference{
				Kind:      "Pod",
				Name:      "sample",
				Namespace: "default",
			},
			Reason:  reason,
			Message: message,
			Type:    v1.EventTypeWarning,
		}
	}

	tests := []struct {
		name    string
		objects []runtime.Object
		want    string // substring of the single failure; empty means no result
	}{
		{
			name: "pending pod with init container and FailedMount reports once",
			objects: []runtime.Object{
				&v1.Pod{
					ObjectMeta: metav1.ObjectMeta{Name: "sample", Namespace: "default"},
					Status: v1.PodStatus{
						Phase: v1.PodPending,
						InitContainerStatuses: []v1.ContainerStatus{
							{
								Name:  "prepare",
								State: v1.ContainerState{Waiting: &v1.ContainerStateWaiting{Reason: "PodInitializing"}},
							},
						},
						ContainerStatuses: []v1.ContainerStatus{
							{
								Name:  "app",
								State: v1.ContainerState{Waiting: &v1.ContainerStateWaiting{Reason: "PodInitializing"}},
							},
						},
					},
				},
				podEvent("FailedMount", failedMountMsg),
			},
			want: failedMountMsg,
		},
		{
			name: "pending pod with multiple init and app containers reports FailedCreatePodSandBox once",
			objects: []runtime.Object{
				&v1.Pod{
					ObjectMeta: metav1.ObjectMeta{Name: "sample", Namespace: "default"},
					Status: v1.PodStatus{
						Phase: v1.PodPending,
						InitContainerStatuses: []v1.ContainerStatus{
							{
								Name:  "init-1",
								State: v1.ContainerState{Waiting: &v1.ContainerStateWaiting{Reason: "PodInitializing"}},
							},
							{
								Name:  "init-2",
								State: v1.ContainerState{Waiting: &v1.ContainerStateWaiting{Reason: "ContainerCreating"}},
							},
						},
						ContainerStatuses: []v1.ContainerStatus{
							{
								Name:  "app-1",
								State: v1.ContainerState{Waiting: &v1.ContainerStateWaiting{Reason: "PodInitializing"}},
							},
							{
								Name:  "app-2",
								State: v1.ContainerState{Waiting: &v1.ContainerStateWaiting{Reason: "PodInitializing"}},
							},
						},
					},
				},
				podEvent("FailedCreatePodSandBox", sandboxMsg),
			},
			want: sandboxMsg,
		},
		{
			name: "pending pod with running init container and normal event reports no failure",
			objects: []runtime.Object{
				&v1.Pod{
					ObjectMeta: metav1.ObjectMeta{Name: "sample", Namespace: "default"},
					Status: v1.PodStatus{
						Phase: v1.PodPending,
						InitContainerStatuses: []v1.ContainerStatus{
							{
								Name:  "prepare",
								State: v1.ContainerState{Running: &v1.ContainerStateRunning{}},
							},
						},
						ContainerStatuses: []v1.ContainerStatus{
							{
								Name:  "app",
								State: v1.ContainerState{Waiting: &v1.ContainerStateWaiting{Reason: "PodInitializing"}},
							},
						},
					},
				},
				podEvent("Started", "Started container prepare"),
			},
		},
		{
			name: "pending pod with failed init container reports init container termination",
			objects: []runtime.Object{
				&v1.Pod{
					ObjectMeta: metav1.ObjectMeta{Name: "sample", Namespace: "default"},
					Status: v1.PodStatus{
						Phase: v1.PodPending,
						InitContainerStatuses: []v1.ContainerStatus{
							{
								Name: "prepare",
								State: v1.ContainerState{
									Terminated: &v1.ContainerStateTerminated{ExitCode: 1, Reason: "Error"},
								},
							},
						},
						ContainerStatuses: []v1.ContainerStatus{
							{
								Name:  "app",
								State: v1.ContainerState{Waiting: &v1.ContainerStateWaiting{Reason: "PodInitializing"}},
							},
						},
					},
				},
				podEvent("Created", "Created container prepare"),
			},
			want: "the termination reason is Error exitCode=1 container=prepare pod=sample",
		},
		{
			name: "pending pod with multiple ContainerCreating containers reports FailedMount once",
			objects: []runtime.Object{
				&v1.Pod{
					ObjectMeta: metav1.ObjectMeta{Name: "sample", Namespace: "default"},
					Status: v1.PodStatus{
						Phase: v1.PodPending,
						ContainerStatuses: []v1.ContainerStatus{
							{
								Name:  "app",
								State: v1.ContainerState{Waiting: &v1.ContainerStateWaiting{Reason: "ContainerCreating"}},
							},
							{
								Name:  "sidecar",
								State: v1.ContainerState{Waiting: &v1.ContainerStateWaiting{Reason: "ContainerCreating"}},
							},
						},
					},
				},
				podEvent("FailedMount", failedMountMsg),
			},
			want: failedMountMsg,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			results, err := PodAnalyzer{}.Analyze(common.Analyzer{
				Client:    &kubernetes.Client{Client: fake.NewSimpleClientset(tt.objects...)},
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
			require.Contains(t, results[0].Error[0].Text, tt.want)
		})
	}
}

// The restart count only grows, so without a limit every pod that was ever restarted costs one more request in each analysis.
func TestPodAnalyzerDoesNotLookUpEventsOfOldRestarts(t *testing.T) {
	clientset := fake.NewSimpleClientset(&v1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
		Status: v1.PodStatus{Phase: v1.PodRunning, ContainerStatuses: []v1.ContainerStatus{{
			Name:         "web",
			Ready:        true,
			RestartCount: 1,
			State:        v1.ContainerState{Running: &v1.ContainerStateRunning{}},
			LastTerminationState: v1.ContainerState{Terminated: &v1.ContainerStateTerminated{
				ExitCode:   143,
				FinishedAt: metav1.NewTime(time.Now().Add(-30 * 24 * time.Hour)),
			}},
		}}},
	})

	results, err := PodAnalyzer{}.Analyze(common.Analyzer{
		Client:    &kubernetes.Client{Client: clientset},
		Context:   t.Context(),
		Namespace: "default",
	})
	require.NoError(t, err)
	require.Empty(t, results)
	for _, action := range clientset.Actions() {
		require.NotEqual(t, "events", action.GetResource().Resource)
	}
}
