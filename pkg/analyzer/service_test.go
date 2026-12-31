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
	"os"
	"sort"
	"testing"

	"github.com/fatih/color"
	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	"github.com/k8sgpt-ai/k8sgpt/pkg/util"
	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func TestServiceAnalyzer(t *testing.T) {
	tests := []struct {
		name         string
		config       common.Analyzer
		expectations []struct {
			name          string
			failuresCount int
		}
	}{
		{
			name: "Service with no endpoints",
			config: common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(
						&v1.Endpoints{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "test-service",
								Namespace: "default",
							},
							Subsets: []v1.EndpointSubset{}, // Empty subsets
						},
						&v1.Service{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "test-service",
								Namespace: "default",
							},
							Spec: v1.ServiceSpec{
								Selector: map[string]string{
									"app": "test",
								},
							},
						},
					),
				},
				Namespace: "default",
			},
			expectations: []struct {
				name          string
				failuresCount int
			}{
				{
					name:          "default/test-service",
					failuresCount: 1, // One failure for no endpoints
				},
			},
		},
		{
			name: "Service with not ready endpoints",
			config: common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(
						&v1.Endpoints{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "test-service",
								Namespace: "default",
							},
							Subsets: []v1.EndpointSubset{
								{
									NotReadyAddresses: []v1.EndpointAddress{
										{
											TargetRef: &v1.ObjectReference{
												Kind: "Pod",
												Name: "test-pod",
											},
										},
									},
								},
							},
						},
						&v1.Service{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "test-service",
								Namespace: "default",
							},
							Spec: v1.ServiceSpec{
								Selector: map[string]string{
									"app": "test",
								},
							},
						},
					),
				},
				Namespace: "default",
			},
			expectations: []struct {
				name          string
				failuresCount int
			}{
				{
					name:          "default/test-service",
					failuresCount: 1, // One failure for not ready endpoints
				},
			},
		},
		{
			name: "Service with not ready endpoints with nil TargetRef",
			config: common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(
						&v1.Endpoints{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "test-service",
								Namespace: "default",
							},
							Subsets: []v1.EndpointSubset{
								{
									// Not-ready address with no TargetRef (bare-IP /
									// manually-created Endpoints, not backed by a Pod).
									NotReadyAddresses: []v1.EndpointAddress{
										{
											IP: "10.0.0.1",
										},
									},
								},
							},
						},
						&v1.Service{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "test-service",
								Namespace: "default",
							},
							Spec: v1.ServiceSpec{
								Selector: map[string]string{
									"app": "test",
								},
							},
						},
					),
				},
				Namespace: "default",
			},
			expectations: []struct {
				name          string
				failuresCount int
			}{
				{
					name:          "default/test-service",
					failuresCount: 1, // One failure for not ready endpoints
				},
			},
		},
		{
			name: "Service with warning events",
			config: common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(
						&v1.Endpoints{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "test-service",
								Namespace: "default",
							},
							Subsets: []v1.EndpointSubset{}, // Empty subsets
						},
						&v1.Service{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "test-service",
								Namespace: "default",
							},
							Spec: v1.ServiceSpec{
								Selector: map[string]string{
									"app": "test",
								},
							},
						},
						&v1.Event{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "test-event",
								Namespace: "default",
							},
							InvolvedObject: v1.ObjectReference{
								Kind:      "Service",
								Name:      "test-service",
								Namespace: "default",
							},
							Type:    "Warning",
							Reason:  "TestReason",
							Message: "Test warning message",
						},
					),
				},
				Namespace: "default",
			},
			expectations: []struct {
				name          string
				failuresCount int
			}{
				{
					name:          "default/test-service",
					failuresCount: 2, // One failure for no endpoints, one for warning event
				},
			},
		},
		{
			name: "Service with leader election annotation",
			config: common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(
						&v1.Endpoints{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "test-service",
								Namespace: "default",
								Annotations: map[string]string{
									"control-plane.alpha.kubernetes.io/leader": "test-leader",
								},
							},
							Subsets: []v1.EndpointSubset{}, // Empty subsets
						},
						&v1.Service{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "test-service",
								Namespace: "default",
							},
							Spec: v1.ServiceSpec{
								Selector: map[string]string{
									"app": "test",
								},
							},
						},
					),
				},
				Namespace: "default",
			},
			expectations: []struct {
				name          string
				failuresCount int
			}{
				// No expectations for leader election endpoints
			},
		},
		{
			name: "Service with non-existent service",
			config: common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(
						&v1.Endpoints{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "test-service",
								Namespace: "default",
							},
							Subsets: []v1.EndpointSubset{}, // Empty subsets
						},
					),
				},
				Namespace: "default",
			},
			expectations: []struct {
				name          string
				failuresCount int
			}{
				// No expectations for non-existent service
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			analyzer := ServiceAnalyzer{}
			var results []common.Result
			var err error
			// color prints to the stdout it saw at start-up, so point it at the capture
			old := color.Output
			defer func() { color.Output = old }()
			output := util.CaptureOutput(func() {
				color.Output = os.Stdout
				results, err = analyzer.Analyze(tt.config)
			})
			require.Empty(t, output, "stdout carries only the report")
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

func TestServiceAnalyzer_EventKindFiltering(t *testing.T) {
	// Create a clientset with reactor to properly emulate API server field selector behavior
	cs := fake.NewSimpleClientset()

	// Create test objects
	testEndpoint := &v1.Endpoints{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "ollama",
			Namespace: "k8sgpt",
		},
		Subsets: []v1.EndpointSubset{
			{
				Addresses: []v1.EndpointAddress{
					{
						IP: "10.0.0.1",
						TargetRef: &v1.ObjectReference{
							Kind: "Pod",
							Name: "ollama-pod",
						},
					},
				},
			},
		},
	}

	testService := &v1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "ollama",
			Namespace: "k8sgpt",
		},
		Spec: v1.ServiceSpec{
			Selector: map[string]string{
				"app": "k8sgpt",
			},
		},
	}

	// Event on the K8sGPT CR (wrong kind - should NOT be attributed to Service)
	k8sgptCREvent := &v1.Event{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "k8sgpt-cr-event",
			Namespace: "k8sgpt",
		},
		InvolvedObject: v1.ObjectReference{
			Kind:      "K8sGPT",
			Name:      "ollama",
			Namespace: "k8sgpt",
		},
		Type:    "Warning",
		Reason:  "AnalysisFailed",
		Message: "failed to call Analyze RPC: rpc error: code = Unavailable desc = error reading from server: EOF",
	}

	// Event on the Service itself (correct kind - SHOULD be attributed)
	serviceEvent := &v1.Event{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "service-event",
			Namespace: "k8sgpt",
		},
		InvolvedObject: v1.ObjectReference{
			Kind:      "Service",
			Name:      "ollama",
			Namespace: "k8sgpt",
		},
		Type:    "Warning",
		Reason:  "ServiceIssue",
		Message: "actual service warning",
	}

	_, err := cs.CoreV1().Endpoints("k8sgpt").Create(context.Background(), testEndpoint, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = cs.CoreV1().Services("k8sgpt").Create(context.Background(), testService, metav1.CreateOptions{})
	require.NoError(t, err)

	// Capture the field selector sent to the API
	capturedFieldSelector := ""

	// Add reactor to emulate API server field selector behavior
	// The fake clientset does NOT filter by field selector, so we must do it manually
	cs.PrependReactor("list", "events", func(action k8stesting.Action) (bool, runtime.Object, error) {
		listAction, ok := action.(k8stesting.ListAction)
		if !ok {
			return false, nil, nil
		}

		fieldSel := listAction.GetListRestrictions().Fields
		capturedFieldSelector = fieldSel.String()

		// Manually filter events based on field selector
		allEvents := &v1.EventList{}
		allEvents.Items = append(allEvents.Items, *k8sgptCREvent, *serviceEvent)

		filteredEvents := &v1.EventList{}
		for _, event := range allEvents.Items {
			match := true

			// Check involvedObject.kind
			if kindVal, found := fieldSel.RequiresExactMatch("involvedObject.kind"); found {
				if event.InvolvedObject.Kind != kindVal {
					match = false
				}
			}

			// Check involvedObject.name
			if nameVal, found := fieldSel.RequiresExactMatch("involvedObject.name"); found {
				if event.InvolvedObject.Name != nameVal {
					match = false
				}
			}

			if match {
				filteredEvents.Items = append(filteredEvents.Items, event)
			}
		}

		return true, filteredEvents, nil
	})

	// Run the analyzer
	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: cs,
		},
		Context:   context.Background(),
		Namespace: "k8sgpt",
	}

	analyzer := ServiceAnalyzer{}
	results, err := analyzer.Analyze(config)
	require.NoError(t, err)

	// Verify the field selector includes kind filter
	require.Contains(t, capturedFieldSelector, "involvedObject.kind=Service",
		"Field selector should filter by involvedObject.kind=Service")
	require.Contains(t, capturedFieldSelector, "involvedObject.name=ollama",
		"Field selector should filter by involvedObject.name")

	// Should have exactly 1 result (Service with 1 failure from the Service event only)
	require.Len(t, results, 1, "Should have 1 result for the Service")
	require.Equal(t, "k8sgpt/ollama", results[0].Name)

	// Should have exactly 1 failure (the Service event, not the K8sGPT CR event)
	require.Len(t, results[0].Error, 1, "Should have 1 failure from the Service event only")
	require.Contains(t, results[0].Error[0].Text, "actual service warning",
		"Failure should be from the Service event, not the K8sGPT CR event")
	require.NotContains(t, results[0].Error[0].Text, "failed to call Analyze RPC",
		"Should not include the K8sGPT CR event")
}

func TestServiceAnalyzerScopesEventsToEndpointNamespace(t *testing.T) {
	clientSet := fake.NewSimpleClientset(
		&v1.Endpoints{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "api",
				Namespace: "team-a",
			},
			Subsets: []v1.EndpointSubset{{
				Addresses: []v1.EndpointAddress{{IP: "10.0.0.1"}},
			}},
		},
		&v1.Event{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "team-a-warning",
				Namespace: "team-a",
			},
			InvolvedObject: v1.ObjectReference{
				Kind:      "Service",
				Name:      "api",
				Namespace: "team-a",
			},
			Type:    "Warning",
			Message: "team-a warning",
		},
		&v1.Event{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "team-b-warning",
				Namespace: "team-b",
			},
			InvolvedObject: v1.ObjectReference{
				Kind:      "Service",
				Name:      "api",
				Namespace: "team-b",
			},
			Type:    "Warning",
			Message: "team-b warning",
		},
	)

	results, err := (ServiceAnalyzer{}).Analyze(common.Analyzer{
		Client:  &kubernetes.Client{Client: clientSet},
		Context: context.Background(),
	})
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, "team-a/api", results[0].Name)
	require.Len(t, results[0].Error, 1)
	require.Contains(t, results[0].Error[0].Text, "team-a warning")
	require.NotContains(t, results[0].Error[0].Text, "team-b warning")
}

func TestServiceAnalyzerLabelSelectorFiltering(t *testing.T) {
	clientSet :=
		fake.NewSimpleClientset(
			&v1.Endpoints{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "Endpoint1",
					Namespace: "default",
					Labels: map[string]string{
						"app":     "service",
						"part-of": "test",
					},
				},
				// Endpoint with non-zero subsets.
				Subsets: []v1.EndpointSubset{
					{
						// These not ready end points will contribute to failures.
						NotReadyAddresses: []v1.EndpointAddress{
							{
								TargetRef: &v1.ObjectReference{
									Kind: "test-reference",
									Name: "reference1",
								},
							},
							{
								TargetRef: &v1.ObjectReference{
									Kind: "test-reference",
									Name: "reference2",
								},
							},
						},
					},
					{
						// These not ready end points will contribute to failures.
						NotReadyAddresses: []v1.EndpointAddress{
							{
								TargetRef: &v1.ObjectReference{
									Kind: "test-reference",
									Name: "reference3",
								},
							},
						},
					},
				},
			},
			&v1.Service{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "Service1",
					Namespace: "default",
					Labels: map[string]string{
						"app": "service",
					},
				},
				Spec: v1.ServiceSpec{
					Selector: map[string]string{
						"app1": "test-app1",
						"app2": "test-app2",
					},
				},
			},
			&v1.Service{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "Service2",
					Namespace: "default",
				},
				Spec: v1.ServiceSpec{
					Selector: map[string]string{
						"app1": "test-app1",
						"app2": "test-app2",
					},
				},
			},
		)
	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: clientSet,
		},
		Context:       context.Background(),
		Namespace:     "default",
		LabelSelector: "app=service",
	}

	sAnalyzer := ServiceAnalyzer{}
	results, err := sAnalyzer.Analyze(config)
	require.NoError(t, err)
	require.Equal(t, 1, len(results))
	require.Equal(t, "default/Endpoint1", results[0].Name)

	config = common.Analyzer{
		Client: &kubernetes.Client{
			Client: clientSet,
		},
		Context:       context.Background(),
		Namespace:     "default",
		LabelSelector: "app=service,part-of=test",
	}

	sAnalyzer = ServiceAnalyzer{}
	results, err = sAnalyzer.Analyze(config)
	require.NoError(t, err)
	require.Equal(t, 1, len(results))
	require.Equal(t, "default/Endpoint1", results[0].Name)
}

func TestServiceAnalyzerReportsSelectorLabelsInFixedOrder(t *testing.T) {
	config := common.Analyzer{
		Client: &kubernetes.Client{Client: fake.NewSimpleClientset(
			&v1.Endpoints{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"}}, //nolint:staticcheck // the analyzer still reads Endpoints
			&v1.Service{
				ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
				Spec:       v1.ServiceSpec{Selector: map[string]string{"d": "4", "b": "2", "a": "1", "c": "3"}},
			},
		)},
		Context: context.Background(),
	}

	// Go starts every loop over a map at a random entry, so one run proves nothing.
	for range 20 {
		results, err := (ServiceAnalyzer{}).Analyze(config)
		require.NoError(t, err)
		require.Len(t, results, 1)

		var texts []string
		for _, failure := range results[0].Error {
			texts = append(texts, failure.Text)
		}
		require.Equal(t, []string{
			"Service has no endpoints, expected label a=1",
			"Service has no endpoints, expected label b=2",
			"Service has no endpoints, expected label c=3",
			"Service has no endpoints, expected label d=4",
		}, texts)
	}
}

func TestServiceAnalyzerMissingTargetPort(t *testing.T) {
	always := v1.ContainerRestartPolicyAlways
	servicePort := func(name string, port int32, target intstr.IntOrString) v1.ServicePort {
		return v1.ServicePort{Name: name, Port: port, TargetPort: target, Protocol: v1.ProtocolTCP}
	}
	containerPort := func(name string, number int32, protocol v1.Protocol) v1.Container {
		return v1.Container{Name: name, Ports: []v1.ContainerPort{{Name: name, ContainerPort: number, Protocol: protocol}}}
	}
	pod := func(phase v1.PodPhase, containers ...v1.Container) *v1.Pod {
		return &v1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "web-1", Namespace: "default", Labels: map[string]string{"app": "web"}},
			Spec:       v1.PodSpec{Containers: containers},
			Status:     v1.PodStatus{Phase: phase},
		}
	}
	sidecar := pod(v1.PodRunning, containerPort("http", 8080, v1.ProtocolTCP))
	sidecar.Spec.InitContainers = []v1.Container{containerPort("prom", 9090, v1.ProtocolTCP)}
	sidecar.Spec.InitContainers[0].RestartPolicy = &always
	initOnly := sidecar.DeepCopy()
	initOnly.Spec.InitContainers[0].RestartPolicy = nil

	http := servicePort("http", 80, intstr.FromString("http"))
	metrics := servicePort("metrics", 9090, intstr.FromString("prom"))
	selector := map[string]string{"app": "web"}
	const wantMetrics = "Service port 9090 has no endpoints, expected a container port named prom (TCP), but the pods only have http (TCP)"

	tests := []struct {
		name      string
		ports     []v1.ServicePort
		selector  map[string]string
		headless  bool
		endpoints []string // names of the ports that have endpoints
		pod       *v1.Pod
		want      []string // failure texts in order; empty means no result
	}{
		{
			name:      "one of two ports is missing",
			ports:     []v1.ServicePort{http, metrics},
			selector:  selector,
			endpoints: []string{"http"},
			pod:       pod(v1.PodRunning, containerPort("http", 8080, v1.ProtocolTCP)),
			want:      []string{wantMetrics},
		},
		{
			name:     "the only port is missing",
			ports:    []v1.ServicePort{metrics},
			selector: selector,
			pod:      pod(v1.PodRunning, containerPort("http", 8080, v1.ProtocolTCP)),
			want:     []string{wantMetrics},
		},
		{
			name:     "one port is missing and the other waits for a pending pod",
			ports:    []v1.ServicePort{http, metrics},
			selector: selector,
			pod:      pod(v1.PodPending, containerPort("http", 8080, v1.ProtocolTCP)),
			want:     []string{wantMetrics, "Service has no endpoints, expected label app=web"},
		},
		{
			name:     "both ports are missing",
			ports:    []v1.ServicePort{metrics, servicePort("admin", 9091, intstr.FromString("admin"))},
			selector: selector,
			pod:      pod(v1.PodRunning, containerPort("http", 8080, v1.ProtocolTCP)),
			want: []string{
				wantMetrics,
				"Service port 9091 has no endpoints, expected a container port named admin (TCP), but the pods only have http (TCP)",
			},
		},
		{
			name:     "same name with another protocol",
			ports:    []v1.ServicePort{http},
			selector: selector,
			pod:      pod(v1.PodRunning, containerPort("http", 8080, v1.ProtocolUDP)),
			want:     []string{"Service port 80 has no endpoints, expected a container port named http (TCP), but the pods only have http (UDP)"},
		},
		{
			name:     "containers without named ports",
			ports:    []v1.ServicePort{http},
			selector: selector,
			pod:      pod(v1.PodRunning, containerPort("", 8080, v1.ProtocolTCP)),
			want:     []string{"Service port 80 has no endpoints, expected a container port named http (TCP), but the pods have no named ports"},
		},
		{
			name:      "port of an init container that ends",
			ports:     []v1.ServicePort{http, metrics},
			selector:  selector,
			endpoints: []string{"http"},
			pod:       initOnly,
			want:      []string{wantMetrics},
		},
		{
			name:      "port of a sidecar",
			ports:     []v1.ServicePort{http, metrics},
			selector:  selector,
			endpoints: []string{"http"},
			pod:       sidecar,
		},
		{
			name:      "headless service with addresses",
			ports:     []v1.ServicePort{http, metrics},
			selector:  selector,
			headless:  true,
			endpoints: []string{"http"},
			pod:       pod(v1.PodRunning, containerPort("http", 8080, v1.ProtocolTCP)),
		},
		{
			name:     "headless service without addresses",
			ports:    []v1.ServicePort{metrics},
			selector: selector,
			headless: true,
			pod:      pod(v1.PodRunning, containerPort("http", 8080, v1.ProtocolTCP)),
			want:     []string{wantMetrics},
		},
		{
			name:      "all ports have endpoints",
			ports:     []v1.ServicePort{http, metrics},
			selector:  selector,
			endpoints: []string{"http", "metrics"},
			pod:       pod(v1.PodRunning, containerPort("http", 8080, v1.ProtocolTCP)),
		},
		{
			name:     "only a finished pod has the labels",
			ports:    []v1.ServicePort{metrics},
			selector: selector,
			pod:      pod(v1.PodSucceeded, containerPort("http", 8080, v1.ProtocolTCP)),
			want:     []string{"Service has no endpoints, expected label app=web"},
		},
		{
			name:     "no pod has the labels",
			ports:    []v1.ServicePort{metrics},
			selector: map[string]string{"app": "shop"},
			pod:      pod(v1.PodRunning, containerPort("http", 8080, v1.ProtocolTCP)),
			want:     []string{"Service has no endpoints, expected label app=shop"},
		},
		{
			name:      "endpoints that do not come from pods",
			ports:     []v1.ServicePort{http, metrics},
			endpoints: []string{"http"},
			pod:       pod(v1.PodRunning, containerPort("http", 8080, v1.ProtocolTCP)),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			endpoints := &v1.Endpoints{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"}} //nolint:staticcheck // the analyzer still reads Endpoints
			if len(tt.endpoints) > 0 {
				subset := v1.EndpointSubset{Addresses: []v1.EndpointAddress{{IP: "10.0.0.1"}}} //nolint:staticcheck // the analyzer still reads Endpoints
				for _, name := range tt.endpoints {
					subset.Ports = append(subset.Ports, v1.EndpointPort{Name: name, Port: 8080, Protocol: v1.ProtocolTCP})
				}
				endpoints.Subsets = []v1.EndpointSubset{subset} //nolint:staticcheck // the analyzer still reads Endpoints
			}
			svc := &v1.Service{
				ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
				Spec:       v1.ServiceSpec{Selector: tt.selector, Ports: tt.ports},
			}
			if tt.headless {
				svc.Spec.ClusterIP = v1.ClusterIPNone
			}
			results, err := ServiceAnalyzer{}.Analyze(common.Analyzer{
				Client:    &kubernetes.Client{Client: fake.NewSimpleClientset(endpoints, tt.pod, svc)},
				Context:   context.Background(),
				Namespace: "default",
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

// The target port check is the only one that lists Services and pods, so without that access the other findings stay.
func TestServiceAnalyzerKeepsFindingsWithoutTargetPortCheck(t *testing.T) {
	object := func(name string) metav1.ObjectMeta { return metav1.ObjectMeta{Name: name, Namespace: "default"} }
	spec := v1.ServiceSpec{
		Selector: map[string]string{"app": "web"},
		Ports: []v1.ServicePort{
			{Name: "http", Port: 80, TargetPort: intstr.FromString("http"), Protocol: v1.ProtocolTCP},
			{Name: "metrics", Port: 9090, TargetPort: intstr.FromString("prom"), Protocol: v1.ProtocolTCP},
		},
	}
	for _, resource := range []string{"services", "pods"} {
		t.Run(resource, func(t *testing.T) {
			client := fake.NewSimpleClientset(
				&v1.Endpoints{ObjectMeta: object("empty")}, //nolint:staticcheck // the analyzer still reads Endpoints
				&v1.Service{ObjectMeta: object("empty"), Spec: spec},
				&v1.Endpoints{ //nolint:staticcheck // the analyzer still reads Endpoints
					ObjectMeta: object("not-ready"),
					Subsets: []v1.EndpointSubset{{ //nolint:staticcheck // the analyzer still reads Endpoints
						NotReadyAddresses: []v1.EndpointAddress{{IP: "10.0.0.1", TargetRef: &v1.ObjectReference{Kind: "Pod", Name: "web-1"}}},
						Ports:             []v1.EndpointPort{{Name: "http", Port: 8080, Protocol: v1.ProtocolTCP}},
					}},
				},
				&v1.Service{ObjectMeta: object("not-ready"), Spec: spec},
			)
			client.PrependReactor("list", resource, func(k8stesting.Action) (bool, runtime.Object, error) {
				return true, nil, apierrors.NewForbidden(v1.Resource(resource), "", nil)
			})

			results, err := ServiceAnalyzer{}.Analyze(common.Analyzer{
				Client:    &kubernetes.Client{Client: client},
				Context:   context.Background(),
				Namespace: "default",
			})
			require.NoError(t, err)
			got := map[string][]string{}
			for _, result := range results {
				for _, failure := range result.Error {
					got[result.Name] = append(got[result.Name], failure.Text)
				}
			}
			require.Equal(t, map[string][]string{
				"default/empty":     {"Service has no endpoints, expected label app=web"},
				"default/not-ready": {"Service has not ready endpoints, pods: [Pod/web-1], expected 1"},
			}, got)
		})
	}
}
