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
	"regexp"
	"sort"
	"testing"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

func TestLogAnalyzer(t *testing.T) {
	oldPattern := errorPattern
	errorPattern = regexp.MustCompile(`(fake logs)`)
	t.Cleanup(func() {
		errorPattern = oldPattern
	})

	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: fake.NewSimpleClientset(
				&v1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "Pod1",
						Namespace: "default",
						Labels: map[string]string{
							"Name":      "Pod1",
							"Namespace": "default",
						},
					},
					Spec: v1.PodSpec{
						Containers: []v1.Container{
							{
								Name: "test-container1",
							},
							{
								Name: "test-container2",
							},
						},
					},
				},
				&v1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "Pod2",
						Namespace: "default",
						Labels: map[string]string{
							"Name":      "Pod1",
							"Namespace": "default",
						},
					},
				},
				&v1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "Pod3",
						Namespace: "test-namespace",
						Labels: map[string]string{
							"Name":      "Pod1",
							"Namespace": "test-namespace",
						},
					},
				},
				&v1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "Pod4",
						Namespace: "default",
						Labels: map[string]string{
							"Name":      "Pod4",
							"Namespace": "default",
						},
					},
					Spec: v1.PodSpec{
						Containers: []v1.Container{
							{
								Name: "test-container3",
							},
						},
					},
				},
			),
		},
		Context:   context.Background(),
		Namespace: "default",
	}

	logAnalyzer := LogAnalyzer{}
	results, err := logAnalyzer.Analyze(config)
	require.NoError(t, err)

	sort.Slice(results, func(i, j int) bool {
		return results[i].Name < results[j].Name
	})

	expectations := []string{"default/Pod1/test-container1", "default/Pod1/test-container2", "default/Pod4/test-container3"}

	for i, expectation := range expectations {
		require.Equal(t, expectation, results[i].Name)

		for _, failure := range results[i].Error {
			require.Equal(t, "fake logs", failure.Text)
		}
	}
}

func TestLogAnalyzerLabelSelectorFiltering(t *testing.T) {
	oldPattern := errorPattern
	errorPattern = regexp.MustCompile(`(fake logs)`)
	t.Cleanup(func() {
		errorPattern = oldPattern
	})

	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: fake.NewSimpleClientset(
				&v1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "Pod1",
						Namespace: "default",
						Labels: map[string]string{
							"app": "log",
						},
					},
					Spec: v1.PodSpec{
						Containers: []v1.Container{
							{
								Name: "test-container1",
							},
						},
					},
				},
				&v1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "Pod2",
						Namespace: "default",
					},
					Spec: v1.PodSpec{
						Containers: []v1.Container{
							{
								Name: "test-container2",
							},
						},
					},
				},
			),
		},
		Context:       context.Background(),
		Namespace:     "default",
		LabelSelector: "app=log",
	}

	logAnalyzer := LogAnalyzer{}
	results, err := logAnalyzer.Analyze(config)
	require.NoError(t, err)
	require.Equal(t, 1, len(results))
	require.Equal(t, "default/Pod1/test-container1", results[0].Name)
}

func TestLogAnalyzerReadsPreviousLogsForRestartedContainers(t *testing.T) {
	oldPattern := errorPattern
	errorPattern = regexp.MustCompile(`(fake logs)`)
	t.Cleanup(func() {
		errorPattern = oldPattern
	})

	clientSet := fake.NewSimpleClientset(
		&v1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "restarted-pod",
				Namespace: "default",
			},
			Spec: v1.PodSpec{
				Containers: []v1.Container{
					{
						Name: "app",
					},
				},
			},
			Status: v1.PodStatus{
				ContainerStatuses: []v1.ContainerStatus{
					{
						Name:         "app",
						RestartCount: 1,
					},
				},
			},
		},
	)

	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: clientSet,
		},
		Context:   context.Background(),
		Namespace: "default",
	}

	logAnalyzer := LogAnalyzer{}
	results, err := logAnalyzer.Analyze(config)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, "default/restarted-pod/app", results[0].Name)
	require.Len(t, results[0].Error, 2)
	require.Equal(t, "fake logs", results[0].Error[0].Text)
	require.Equal(t, "previous container logs: fake logs", results[0].Error[1].Text)

	var currentLogRequests int
	var previousLogRequests int
	for _, action := range clientSet.Actions() {
		if !action.Matches("get", "pods") || action.GetSubresource() != "log" {
			continue
		}
		genericAction, ok := action.(clienttesting.GenericAction)
		require.True(t, ok)
		logOptions, ok := genericAction.GetValue().(*v1.PodLogOptions)
		require.True(t, ok)
		if logOptions.Previous {
			previousLogRequests++
		} else {
			currentLogRequests++
		}
	}

	require.Equal(t, 1, currentLogRequests)
	require.Equal(t, 1, previousLogRequests)
}

func TestLogAnalyzer_Concurrent(t *testing.T) {
	oldPattern := errorPattern
	errorPattern = regexp.MustCompile(`(fake logs)`)
	t.Cleanup(func() {
		errorPattern = oldPattern
	})

	const numPods = 15
	objects := make([]runtime.Object, numPods)
	expectedNames := make([]string, 0, numPods*2)

	for i := 0; i < numPods; i++ {
		podName := fmt.Sprintf("concurrent-pod-%d", i)
		objects[i] = &v1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      podName,
				Namespace: "default",
			},
			Spec: v1.PodSpec{
				Containers: []v1.Container{
					{Name: "c1"},
					{Name: "c2"},
				},
			},
		}
		expectedNames = append(expectedNames,
			fmt.Sprintf("default/%s/c1", podName),
			fmt.Sprintf("default/%s/c2", podName),
		)
	}

	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: fake.NewSimpleClientset(objects...),
		},
		Context:   context.Background(),
		Namespace: "default",
	}

	analyzer := LogAnalyzer{}
	results, err := analyzer.Analyze(config)
	require.NoError(t, err)

	require.Len(t, results, len(expectedNames))

	actualNames := make([]string, len(results))
	for i, r := range results {
		actualNames[i] = r.Name
		require.NotEmpty(t, r.Error)
		require.Equal(t, "fake logs", r.Error[0].Text)
	}

	sort.Strings(expectedNames)
	sort.Strings(actualNames)
	require.Equal(t, expectedNames, actualNames)
}

func TestLogAnalyzerErrorMetricCountsAllContainersOfPod(t *testing.T) {
	clientSet := fake.NewSimpleClientset(
		&v1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
			Spec: v1.PodSpec{
				Containers: []v1.Container{{Name: "app"}, {Name: "sidecar"}},
			},
		},
		&v1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "busy", Namespace: "default"},
			Spec: v1.PodSpec{
				Containers: []v1.Container{{Name: "app"}, {Name: "worker"}},
			},
		},
	)
	logs := map[string]string{
		"app":     "error: connection refused",
		"worker":  "failed to read from the queue",
		"sidecar": "ready",
	}
	clientSet.PrependReactor("get", "pods", func(action clienttesting.Action) (bool, runtime.Object, error) {
		if action.GetSubresource() != "log" {
			return false, nil, nil
		}
		logOptions := action.(clienttesting.GenericAction).GetValue().(*v1.PodLogOptions)
		return true, &runtime.Unknown{Raw: []byte(logs[logOptions.Container])}, nil
	})

	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: clientSet,
		},
		Context:   context.Background(),
		Namespace: "default",
	}

	results, err := LogAnalyzer{}.Analyze(config)
	require.NoError(t, err)
	require.Len(t, results, 3)

	// The gauge has one series per pod, so it must count the failures of all
	// its containers, and a clean container must not reset it.
	require.Equal(t, 1.0, testutil.ToFloat64(AnalyzerErrorsMetric.WithLabelValues("Log", "web", "default")))
	require.Equal(t, 2.0, testutil.ToFloat64(AnalyzerErrorsMetric.WithLabelValues("Log", "busy", "default")))
}

func BenchmarkLogAnalyzer(b *testing.B) {
	oldPattern := errorPattern
	errorPattern = regexp.MustCompile(`(fake logs)`)
	b.Cleanup(func() {
		errorPattern = oldPattern
	})

	// Create 100 mock pods with 2 containers each to simulate a realistic cluster
	const numPods = 100
	objects := make([]v1.Pod, numPods)
	for i := 0; i < numPods; i++ {
		podName := fmt.Sprintf("pod-%d", i)
		objects[i] = v1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      podName,
				Namespace: "default",
			},
			Spec: v1.PodSpec{
				Containers: []v1.Container{
					{Name: "app"},
					{Name: "sidecar"},
				},
			},
			Status: v1.PodStatus{
				ContainerStatuses: []v1.ContainerStatus{
					{
						Name:         "app",
						RestartCount: int32(i % 2), // 50% restarted pods
					},
					{
						Name:         "sidecar",
						RestartCount: 0,
					},
				},
			},
		}
	}

	runtimeObjects := make([]runtime.Object, numPods)
	for i := range objects {
		runtimeObjects[i] = &objects[i]
	}

	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: fake.NewSimpleClientset(runtimeObjects...),
		},
		Context:   context.Background(),
		Namespace: "default",
	}

	analyzer := LogAnalyzer{}

	// Reset timer so setup time is not counted
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		_, err := analyzer.Analyze(config)
		if err != nil {
			b.Fatalf("Analyze failed: %v", err)
		}
	}
}

func TestLogAnalyzerSidecarContainers(t *testing.T) {
	oldPattern := errorPattern
	errorPattern = regexp.MustCompile(`(fake logs)`)
	t.Cleanup(func() {
		errorPattern = oldPattern
	})

	always := v1.ContainerRestartPolicyAlways
	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: fake.NewSimpleClientset(&v1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
				Spec: v1.PodSpec{
					InitContainers: []v1.Container{
						{Name: "setup"},
						{Name: "proxy", RestartPolicy: &always},
					},
					Containers: []v1.Container{{Name: "app"}},
				},
				Status: v1.PodStatus{
					InitContainerStatuses: []v1.ContainerStatus{{Name: "proxy", RestartCount: 2}},
				},
			}),
		},
		Context:   context.Background(),
		Namespace: "default",
	}

	results, err := LogAnalyzer{}.Analyze(config)
	require.NoError(t, err)

	failures := map[string]int{}
	for _, result := range results {
		failures[result.Name] = len(result.Error)
	}
	// The sidecar restarted, so its previous logs are read too. The plain init
	// container is left out.
	require.Equal(t, map[string]int{"default/web/app": 1, "default/web/proxy": 2}, failures)
}
