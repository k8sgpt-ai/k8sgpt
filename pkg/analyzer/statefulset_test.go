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
	"strings"
	"testing"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	"github.com/k8sgpt-ai/k8sgpt/pkg/util"
	"github.com/magiconair/properties/assert"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

// spec.serviceName is optional, so a StatefulSet without one has no
// governing Service to look up and must not be reported as missing it.
func TestStatefulSetAnalyzer(t *testing.T) {
	clientset := fake.NewSimpleClientset(
		&appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "example",
				Namespace: "default",
			},
		})
	statefulSetAnalyzer := StatefulSetAnalyzer{}

	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: clientset,
		},
		Context:   context.Background(),
		Namespace: "default",
	}
	analysisResults, err := statefulSetAnalyzer.Analyze(config)
	if err != nil {
		t.Error(err)
	}
	for _, analysis := range analysisResults {
		for _, got := range analysis.Error {
			t.Errorf("unexpected failure for %s: %s", analysis.Name, got.Text)
		}
	}
}

func TestStatefulSetAnalyzerWithoutService(t *testing.T) {
	clientset := fake.NewSimpleClientset(
		&appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "example",
				Namespace: "default",
			},
			Spec: appsv1.StatefulSetSpec{
				ServiceName: "example-svc",
			},
		})
	statefulSetAnalyzer := StatefulSetAnalyzer{}

	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: clientset,
		},
		Context:   context.Background(),
		Namespace: "default",
	}
	analysisResults, err := statefulSetAnalyzer.Analyze(config)
	if err != nil {
		t.Error(err)
	}
	var errorFound bool
	want := "StatefulSet uses the service default/example-svc which does not exist."

	for _, analysis := range analysisResults {
		for _, got := range analysis.Error {
			if want == got.Text {
				errorFound = true
			}
		}
		if errorFound {
			break
		}
	}
	if !errorFound {
		t.Errorf("Error expected: '%v', not found in StatefulSet's analysis results", want)
	}
}

func TestStatefulSetAnalyzerMissingStorageClass(t *testing.T) {
	storageClassName := "example-sc"
	clientset := fake.NewSimpleClientset(
		&appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "example",
				Namespace: "default",
			},
			Spec: appsv1.StatefulSetSpec{
				ServiceName: "example-svc",
				VolumeClaimTemplates: []corev1.PersistentVolumeClaim{
					{
						TypeMeta: metav1.TypeMeta{
							Kind:       "PersistentVolumeClaim",
							APIVersion: "v1",
						},
						ObjectMeta: metav1.ObjectMeta{
							Name: "pvc-example",
						},
						Spec: corev1.PersistentVolumeClaimSpec{
							StorageClassName: &storageClassName,
							AccessModes: []corev1.PersistentVolumeAccessMode{
								"ReadWriteOnce",
							},
							Resources: corev1.VolumeResourceRequirements{
								Requests: corev1.ResourceList{
									corev1.ResourceStorage: resource.MustParse("1Gi"),
								},
							},
						},
					},
				},
			},
		})
	statefulSetAnalyzer := StatefulSetAnalyzer{}

	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: clientset,
		},
		Context:   context.Background(),
		Namespace: "default",
	}
	analysisResults, err := statefulSetAnalyzer.Analyze(config)
	if err != nil {
		t.Error(err)
	}
	var errorFound bool
	want := "StatefulSet uses the storage class example-sc which does not exist."

	for _, analysis := range analysisResults {
		for _, got := range analysis.Error {
			if want == got.Text {
				errorFound = true
			}
		}
		if errorFound {
			break
		}
	}
	if !errorFound {
		t.Errorf("Error expected: '%v', not found in StatefulSet's analysis results", want)
	}

}

func TestStatefulSetAnalyzerEmptyStorageClassName(t *testing.T) {
	storageClassName := ""
	clientset := fake.NewSimpleClientset(
		&corev1.Service{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "example-svc",
				Namespace: "default",
			},
		},
		&appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "example",
				Namespace: "default",
			},
			Spec: appsv1.StatefulSetSpec{
				ServiceName: "example-svc",
				VolumeClaimTemplates: []corev1.PersistentVolumeClaim{
					{
						ObjectMeta: metav1.ObjectMeta{
							Name: "pvc-example",
						},
						Spec: corev1.PersistentVolumeClaimSpec{
							StorageClassName: &storageClassName,
						},
					},
				},
			},
		})
	statefulSetAnalyzer := StatefulSetAnalyzer{}

	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: clientset,
		},
		Context:   context.Background(),
		Namespace: "default",
	}
	analysisResults, err := statefulSetAnalyzer.Analyze(config)
	if err != nil {
		t.Error(err)
	}
	for _, analysis := range analysisResults {
		for _, got := range analysis.Error {
			t.Errorf("unexpected failure for %s: %s", analysis.Name, got.Text)
		}
	}
}

func TestStatefulSetAnalyzerNamespaceFiltering(t *testing.T) {
	clientset := fake.NewSimpleClientset(
		&appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "example",
				Namespace: "default",
			},
			Spec: appsv1.StatefulSetSpec{
				ServiceName: "example-svc",
			},
		},
		&appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "example",
				Namespace: "other-namespace",
			},
			Spec: appsv1.StatefulSetSpec{
				ServiceName: "example-svc",
			},
		})
	statefulSetAnalyzer := StatefulSetAnalyzer{}

	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: clientset,
		},
		Context:   context.Background(),
		Namespace: "default",
	}
	analysisResults, err := statefulSetAnalyzer.Analyze(config)
	if err != nil {
		t.Error(err)
	}
	assert.Equal(t, len(analysisResults), 1)
}

func TestStatefulSetAnalyzerLabelSelectorFiltering(t *testing.T) {
	clientSet := fake.NewSimpleClientset(
		&appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "example1",
				Namespace: "default",
				Labels: map[string]string{
					"app":     "statefulset",
					"part-of": "test",
				},
			},
			Spec: appsv1.StatefulSetSpec{
				ServiceName: "example-svc",
			},
		},
		&appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "example2",
				Namespace: "default",
			},
			Spec: appsv1.StatefulSetSpec{
				ServiceName: "example-svc",
			},
		},
	)
	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: clientSet,
		},
		Context:       context.Background(),
		Namespace:     "default",
		LabelSelector: "app=statefulset",
	}
	statefulSetAnalyzer := StatefulSetAnalyzer{}
	results, err := statefulSetAnalyzer.Analyze(config)
	if err != nil {
		t.Error(err)
	}
	assert.Equal(t, 1, len(results))
	assert.Equal(t, "default/example1", results[0].Name)

	config = common.Analyzer{
		Client: &kubernetes.Client{
			Client: clientSet,
		},
		Context:       context.Background(),
		Namespace:     "default",
		LabelSelector: "app=statefulset,part-of=test",
	}
	statefulSetAnalyzer = StatefulSetAnalyzer{}
	results, err = statefulSetAnalyzer.Analyze(config)
	if err != nil {
		t.Error(err)
	}
	assert.Equal(t, 1, len(results))
	assert.Equal(t, "default/example1", results[0].Name)
}

func TestStatefulSetAnalyzerReplica(t *testing.T) {
	replicas := int32(3)
	pods := []*corev1.Pod{
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "example-0",
				Namespace: "default",
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "example-1",
				Namespace: "default",
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "example-2",
				Namespace: "default",
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
			},
		},
	}
	clientset := fake.NewSimpleClientset(
		&appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "example",
				Namespace: "default",
			},
			Spec: appsv1.StatefulSetSpec{
				ServiceName: "example-svc",
				Replicas:    &replicas,
			},
			Status: appsv1.StatefulSetStatus{
				AvailableReplicas: 3,
			},
		},
		pods[0], pods[1], pods[2],
	)
	statefulSetAnalyzer := StatefulSetAnalyzer{}

	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: clientset,
		},
		Context:   context.Background(),
		Namespace: "default",
	}
	analysisResults, err := statefulSetAnalyzer.Analyze(config)
	if err != nil {
		t.Error(err)
	}
	assert.Equal(t, len(analysisResults), 1)
}

func TestStatefulSetAnalyzerUnavailableReplicas(t *testing.T) {
	replicas := int32(3)
	clientset := fake.NewSimpleClientset(
		&appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "example",
				Namespace: "default",
			},
			Spec: appsv1.StatefulSetSpec{
				ServiceName: "example-svc",
				Replicas:    &replicas,
			},
			Status: appsv1.StatefulSetStatus{
				AvailableReplicas: 0,
			},
		})
	statefulSetAnalyzer := StatefulSetAnalyzer{}

	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: clientset,
		},
		Context:   context.Background(),
		Namespace: "default",
	}
	analysisResults, err := statefulSetAnalyzer.Analyze(config)
	if err != nil {
		t.Error(err)
	}
	assert.Equal(t, len(analysisResults), 1)
}

func TestStatefulSetAnalyzerUnavailableReplicaWithPodInitialized(t *testing.T) {
	replicas := int32(3)
	pods := []*corev1.Pod{
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "example-0",
				Namespace: "default",
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "example-1",
				Namespace: "default",
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodPending,
			},
		},
	}
	clientset := fake.NewSimpleClientset(
		&appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "example",
				Namespace: "default",
			},
			Spec: appsv1.StatefulSetSpec{
				Replicas: &replicas,
			},
			Status: appsv1.StatefulSetStatus{
				AvailableReplicas: 1,
			},
		},
		pods[0], pods[1],
	)
	statefulSetAnalyzer := StatefulSetAnalyzer{}

	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: clientset,
		},
		Context:   context.Background(),
		Namespace: "default",
	}
	analysisResults, err := statefulSetAnalyzer.Analyze(config)
	if err != nil {
		t.Error(err)
	}

	var errorFound bool
	want := "Statefulset pod example-1 in the namespace default is not in running state."

	for _, analysis := range analysisResults {
		for _, got := range analysis.Error {
			if want == got.Text {
				errorFound = true
			}
		}
		if errorFound {
			break
		}
	}
	if !errorFound {
		t.Errorf("Error expected: '%v', not found in StatefulSet's analysis results", want)
	}
}

func TestStatefulSetAnalyzerNotRunningPodSensitiveMasking(t *testing.T) {
	replicas := int32(3)
	clientset := fake.NewSimpleClientset(
		&appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "example",
				Namespace: "default",
			},
			Spec: appsv1.StatefulSetSpec{
				ServiceName: "example-svc",
				Replicas:    &replicas,
			},
			Status: appsv1.StatefulSetStatus{
				AvailableReplicas: 0,
			},
		},
		&corev1.Service{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "example-svc",
				Namespace: "default",
			},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "example-0",
				Namespace: "default",
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodPending,
			},
		},
	)
	statefulSetAnalyzer := StatefulSetAnalyzer{}

	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: clientset,
		},
		Context:   context.Background(),
		Namespace: "default",
	}
	analysisResults, err := statefulSetAnalyzer.Analyze(config)
	if err != nil {
		t.Error(err)
	}

	want := "Statefulset pod example-0 in the namespace default is not in running state."

	var failure *common.Failure
	for i := range analysisResults {
		for j := range analysisResults[i].Error {
			if analysisResults[i].Error[j].Text == want {
				failure = &analysisResults[i].Error[j]
			}
		}
	}
	if failure == nil {
		t.Fatalf("Error expected: '%v', not found in StatefulSet's analysis results", want)
	}

	// Every Sensitive.Unmasked must be present in the failure text, otherwise it is
	// never masked and the real value leaks to the LLM when --anonymize is used.
	// Apply the same masking as analysis.GetAIResults and assert the raw pod name
	// and namespace no longer appear.
	masked := failure.Text
	for _, s := range failure.Sensitive {
		masked = util.ReplaceIfMatch(masked, s.Unmasked, s.Masked)
	}
	if strings.Contains(masked, "example-0") {
		t.Errorf("pod name leaked after masking: %q still contains %q", masked, "example-0")
	}
	if strings.Contains(masked, "namespace default") {
		t.Errorf("pod namespace leaked after masking: %q still contains %q", masked, "namespace default")
	}
}

// A failed lookup that is not NotFound (e.g. Forbidden) must not be
// reported as the Service or StorageClass not existing.
func TestStatefulSetAnalyzerLookupErrorIsNotMissing(t *testing.T) {
	storageClassName := "fast"
	clientset := fake.NewSimpleClientset(
		&appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "example",
				Namespace: "default",
			},
			Spec: appsv1.StatefulSetSpec{
				ServiceName: "example-svc",
				VolumeClaimTemplates: []corev1.PersistentVolumeClaim{
					{
						ObjectMeta: metav1.ObjectMeta{Name: "pvc-example"},
						Spec: corev1.PersistentVolumeClaimSpec{
							StorageClassName: &storageClassName,
						},
					},
				},
			},
		})
	for _, resource := range []string{"services", "storageclasses"} {
		clientset.PrependReactor("get", resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, errors.NewForbidden(schema.GroupResource{Resource: resource}, "x", nil)
		})
	}
	config := common.Analyzer{
		Client:    &kubernetes.Client{Client: clientset},
		Context:   context.Background(),
		Namespace: "default",
	}
	analysisResults, err := StatefulSetAnalyzer{}.Analyze(config)
	if err != nil {
		t.Error(err)
	}
	for _, analysis := range analysisResults {
		for _, got := range analysis.Error {
			t.Errorf("unexpected failure for %s: %s", analysis.Name, got.Text)
		}
	}
}

// The controller can fail to create a pod while pods with lower ordinals are running.
func TestStatefulSetAnalyzerLaterPodCreateEvent(t *testing.T) {
	tests := []struct {
		name    string
		evtType string
		reason  string
		message string
		created bool // example-1 exists
		want    []string
	}{
		{
			name:    "rejected by a quota",
			evtType: corev1.EventTypeWarning,
			reason:  "FailedCreate",
			message: `create Pod example-1 in StatefulSet example failed error: pods "example-1" is forbidden: exceeded quota: pods, requested: pods=1, used: pods=1, limited: pods=1`,
			want: []string{
				`create Pod example-1 in StatefulSet example failed error: pods "example-1" is forbidden: exceeded quota: pods, requested: pods=1, used: pods=1, limited: pods=1`,
			},
		},
		{
			name:    "not created yet",
			evtType: corev1.EventTypeNormal,
			reason:  "SuccessfulCreate",
			message: "create Pod example-0 in StatefulSet example successful",
		},
		{
			name:    "created since the last failure",
			evtType: corev1.EventTypeWarning,
			reason:  "FailedCreate",
			message: `create Pod example-1 in StatefulSet example failed error: pods "example-1" is forbidden: exceeded quota: pods, requested: pods=1, used: pods=1, limited: pods=1`,
			created: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			replicas := int32(3)
			clientset := fake.NewSimpleClientset(
				&appsv1.StatefulSet{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "example",
						Namespace: "default",
						UID:       "example-uid",
					},
					Spec: appsv1.StatefulSetSpec{
						Replicas: &replicas,
					},
					Status: appsv1.StatefulSetStatus{
						Replicas:          1,
						AvailableReplicas: 1,
					},
				},
				&corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "example-0",
						Namespace: "default",
					},
					Status: corev1.PodStatus{
						Phase: corev1.PodRunning,
					},
				},
				&corev1.Event{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "example.1",
						Namespace: "default",
					},
					InvolvedObject: corev1.ObjectReference{
						Kind:      "StatefulSet",
						Namespace: "default",
						Name:      "example",
						UID:       "example-uid",
					},
					Type:          tt.evtType,
					Reason:        tt.reason,
					Message:       tt.message,
					LastTimestamp: metav1.Now(),
				},
			)
			if tt.created {
				_, err := clientset.CoreV1().Pods("default").Create(context.Background(), &corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{Name: "example-1", Namespace: "default"},
					Status:     corev1.PodStatus{Phase: corev1.PodRunning},
				}, metav1.CreateOptions{})
				if err != nil {
					t.Fatal(err)
				}
			}
			analysisResults, err := StatefulSetAnalyzer{}.Analyze(common.Analyzer{
				Client:    &kubernetes.Client{Client: clientset},
				Context:   context.Background(),
				Namespace: "default",
			})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, analysis := range analysisResults {
				for _, failure := range analysis.Error {
					got = append(got, failure.Text)
				}
			}
			assert.Equal(t, got, tt.want)
		})
	}
}
