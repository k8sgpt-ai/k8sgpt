/*
Copyright 2024 The K8sGPT Authors.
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
	"testing"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func TestStorageAnalyzer(t *testing.T) {
	tests := []struct {
		name           string
		namespace      string
		storageClasses []storagev1.StorageClass
		pvs            []v1.PersistentVolume
		pvcs           []v1.PersistentVolumeClaim
		expectedErrors int
	}{
		{
			name:      "Local StorageClass with no-provisioner",
			namespace: "default",
			storageClasses: []storagev1.StorageClass{
				{
					ObjectMeta: metav1.ObjectMeta{
						Name: "local-sc",
					},
					Provisioner: "kubernetes.io/no-provisioner",
				},
			},
			expectedErrors: 0,
		},
		{
			name:      "Multiple Default StorageClasses",
			namespace: "default",
			storageClasses: []storagev1.StorageClass{
				{
					ObjectMeta: metav1.ObjectMeta{
						Name: "default-sc1",
						Annotations: map[string]string{
							"storageclass.kubernetes.io/is-default-class": "true",
						},
					},
					Provisioner: "kubernetes.io/gce-pd",
				},
				{
					ObjectMeta: metav1.ObjectMeta{
						Name: "default-sc2",
						Annotations: map[string]string{
							"storageclass.kubernetes.io/is-default-class": "true",
						},
					},
					Provisioner: "kubernetes.io/aws-ebs",
				},
			},
			expectedErrors: 2,
		},
		{
			name:      "Released PV",
			namespace: "default",
			pvs: []v1.PersistentVolume{
				{
					ObjectMeta: metav1.ObjectMeta{
						Name: "released-pv",
					},
					Status: v1.PersistentVolumeStatus{
						Phase: v1.VolumeReleased,
					},
				},
			},
			expectedErrors: 1,
		},
		{
			name:      "Failed PV",
			namespace: "default",
			pvs: []v1.PersistentVolume{
				{
					ObjectMeta: metav1.ObjectMeta{
						Name: "failed-pv",
					},
					Status: v1.PersistentVolumeStatus{
						Phase: v1.VolumeFailed,
					},
				},
			},
			expectedErrors: 1,
		},
		{
			name:      "Small PV",
			namespace: "default",
			pvs: []v1.PersistentVolume{
				{
					ObjectMeta: metav1.ObjectMeta{
						Name: "small-pv",
					},
					Spec: v1.PersistentVolumeSpec{
						Capacity: v1.ResourceList{
							v1.ResourceStorage: resource.MustParse("500Mi"),
						},
					},
				},
			},
			expectedErrors: 1,
		},
		{
			name:      "Pending PVC",
			namespace: "default",
			pvcs: []v1.PersistentVolumeClaim{
				{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "pending-pvc",
						Namespace: "default",
					},
					Status: v1.PersistentVolumeClaimStatus{
						Phase: v1.ClaimPending,
					},
				},
			},
			expectedErrors: 1,
		},
		{
			name:      "Lost PVC",
			namespace: "default",
			pvcs: []v1.PersistentVolumeClaim{
				{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "lost-pvc",
						Namespace: "default",
					},
					Status: v1.PersistentVolumeClaimStatus{
						Phase: v1.ClaimLost,
					},
				},
			},
			expectedErrors: 1,
		},
		{
			name:      "Small PVC",
			namespace: "default",
			pvcs: []v1.PersistentVolumeClaim{
				{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "small-pvc",
						Namespace: "default",
					},
					Spec: v1.PersistentVolumeClaimSpec{
						Resources: v1.VolumeResourceRequirements{
							Requests: v1.ResourceList{
								v1.ResourceStorage: resource.MustParse("500Mi"),
							},
						},
					},
				},
			},
			expectedErrors: 1,
		},
		{
			name:      "PVC without StorageClass",
			namespace: "default",
			pvcs: []v1.PersistentVolumeClaim{
				{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "no-sc-pvc",
						Namespace: "default",
					},
					Spec: v1.PersistentVolumeClaimSpec{
						Resources: v1.VolumeResourceRequirements{
							Requests: v1.ResourceList{
								v1.ResourceStorage: resource.MustParse("1Gi"),
							},
						},
					},
				},
			},
			expectedErrors: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create fake client
			client := fake.NewSimpleClientset()

			// Create test resources
			for _, sc := range tt.storageClasses {
				_, err := client.StorageV1().StorageClasses().Create(context.TODO(), &sc, metav1.CreateOptions{})
				if err != nil {
					t.Fatalf("Failed to create StorageClass: %v", err)
				}
			}

			for _, pv := range tt.pvs {
				_, err := client.CoreV1().PersistentVolumes().Create(context.TODO(), &pv, metav1.CreateOptions{})
				if err != nil {
					t.Fatalf("Failed to create PV: %v", err)
				}
			}

			for _, pvc := range tt.pvcs {
				_, err := client.CoreV1().PersistentVolumeClaims(tt.namespace).Create(context.TODO(), &pvc, metav1.CreateOptions{})
				if err != nil {
					t.Fatalf("Failed to create PVC: %v", err)
				}
			}

			// Create analyzer
			analyzer := StorageAnalyzer{}

			// Create analyzer config
			config := common.Analyzer{
				Client: &kubernetes.Client{
					Client: client,
				},
				Context:   context.TODO(),
				Namespace: tt.namespace,
			}

			// Run analysis
			results, err := analyzer.Analyze(config)
			if err != nil {
				t.Fatalf("Failed to run analysis: %v", err)
			}

			// Count total errors
			totalErrors := 0
			for _, result := range results {
				totalErrors += len(result.Error)
			}

			// Check error count
			if totalErrors != tt.expectedErrors {
				t.Errorf("Expected %d errors, got %d", tt.expectedErrors, totalErrors)
			}
		})
	}
}

func TestStorageAnalyzerPendingClaimEvents(t *testing.T) {
	pvc := &v1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "data", Namespace: "default", UID: "claim-uid"},
		Status:     v1.PersistentVolumeClaimStatus{Phase: v1.ClaimPending},
	}
	event := func(eventType, reason string, second int64) *v1.Event {
		return &v1.Event{
			ObjectMeta: metav1.ObjectMeta{Name: reason, Namespace: pvc.Namespace},
			InvolvedObject: v1.ObjectReference{
				Kind:      "PersistentVolumeClaim",
				Namespace: pvc.Namespace,
				Name:      pvc.Name,
				UID:       pvc.UID,
			},
			Type:          eventType,
			Reason:        reason,
			LastTimestamp: metav1.Unix(second, 0),
		}
	}
	pending := []string{"PersistentVolumeClaim data is in Pending state"}

	tests := []struct {
		name   string
		events []runtime.Object
		want   []string
	}{
		{
			name: "no events",
			want: pending,
		},
		{
			name:   "waiting for the first pod",
			events: []runtime.Object{event(v1.EventTypeNormal, "WaitForFirstConsumer", 1)},
		},
		{
			name: "resolved failure, now waiting for the first pod",
			events: []runtime.Object{
				event(v1.EventTypeWarning, "ProvisioningFailed", 1),
				event(v1.EventTypeNormal, "WaitForFirstConsumer", 2),
			},
		},
		{
			name: "pod using the claim cannot be scheduled",
			events: []runtime.Object{
				event(v1.EventTypeNormal, "WaitForFirstConsumer", 1),
				event(v1.EventTypeNormal, "WaitForPodScheduled", 2),
			},
			want: pending,
		},
		{
			name: "provisioning failed after the first pod came",
			events: []runtime.Object{
				event(v1.EventTypeNormal, "WaitForFirstConsumer", 1),
				event(v1.EventTypeWarning, "ProvisioningFailed", 2),
			},
			want: pending,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			results, err := StorageAnalyzer{}.Analyze(common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(append([]runtime.Object{pvc}, tt.events...)...),
				},
				Context:   context.Background(),
				Namespace: pvc.Namespace,
			})
			require.NoError(t, err)

			var got []string
			for _, result := range results {
				for _, failure := range result.Error {
					got = append(got, failure.Text)
				}
			}
			require.Equal(t, tt.want, got)
		})
	}
}

func TestStorageAnalyzerLabelSelector(t *testing.T) {
	clientSet := fake.NewSimpleClientset(
		&storagev1.StorageClass{
			ObjectMeta: metav1.ObjectMeta{
				Name:        "sc-selected",
				Labels:      map[string]string{"app": "test"},
				Annotations: map[string]string{"storageclass.kubernetes.io/is-default-class": "true"},
			},
		},
		&storagev1.StorageClass{
			ObjectMeta: metav1.ObjectMeta{
				Name:        "sc-other",
				Annotations: map[string]string{"storageclass.kubernetes.io/is-default-class": "true"},
			},
		},
		&v1.PersistentVolume{
			ObjectMeta: metav1.ObjectMeta{Name: "pv-selected", Labels: map[string]string{"app": "test"}},
			Status:     v1.PersistentVolumeStatus{Phase: v1.VolumeFailed},
		},
		&v1.PersistentVolume{
			ObjectMeta: metav1.ObjectMeta{Name: "pv-other"},
			Status:     v1.PersistentVolumeStatus{Phase: v1.VolumeFailed},
		},
	)

	config := common.Analyzer{
		Client:        &kubernetes.Client{Client: clientSet},
		Context:       context.Background(),
		LabelSelector: "app=test",
	}

	results, err := StorageAnalyzer{}.Analyze(config)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// sc-selected is one of two defaults, although the selector leaves out the
	// other one.
	want := map[string]bool{"sc-selected": true, "pv-selected": true}
	for _, r := range results {
		if !want[r.Name] {
			t.Errorf("result %s/%s should have been filtered out by the label selector", r.Kind, r.Name)
		}
	}
	if len(results) != len(want) {
		t.Errorf("expected 2 results (sc-selected, pv-selected), got %d", len(results))
	}
}

// Whether a default StorageClass is one of several depends on the classes that
// --resource leaves out.
func TestStorageAnalyzerMultipleDefaultsWithResourceName(t *testing.T) {
	storageClass := func(name, isDefault string) storagev1.StorageClass {
		return storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Annotations: map[string]string{"storageclass.kubernetes.io/is-default-class": isDefault},
		}}
	}

	tests := []struct {
		name         string
		classes      []storagev1.StorageClass
		resourceName string
		want         []string
	}{
		{
			name:         "one of two defaults",
			classes:      []storagev1.StorageClass{storageClass("fast", "true"), storageClass("slow", "true")},
			resourceName: "fast",
			want:         []string{"fast: Multiple default StorageClasses found (2), which can cause confusion"},
		},
		{
			name:         "the only default",
			classes:      []storagev1.StorageClass{storageClass("fast", "true"), storageClass("slow", "false")},
			resourceName: "fast",
		},
		{
			name:         "not a default itself",
			classes:      []storagev1.StorageClass{storageClass("fast", "true"), storageClass("slow", "true"), storageClass("cold", "false")},
			resourceName: "cold",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clientSet := fake.NewSimpleClientset()
			// The fake client ignores field selectors, so apply metadata.name here.
			clientSet.PrependReactor("list", "storageclasses", func(action k8stesting.Action) (bool, runtime.Object, error) {
				selector := action.(k8stesting.ListAction).GetListRestrictions().Fields
				list := &storagev1.StorageClassList{}
				for _, sc := range tt.classes {
					if selector.Matches(fields.Set{"metadata.name": sc.Name}) {
						list.Items = append(list.Items, sc)
					}
				}
				return true, list, nil
			})

			results, err := StorageAnalyzer{}.Analyze(common.Analyzer{
				Client:       &kubernetes.Client{Client: clientSet},
				Context:      context.Background(),
				ResourceName: tt.resourceName,
			})
			require.NoError(t, err)

			var got []string
			for _, r := range results {
				for _, f := range r.Error {
					got = append(got, r.Name+": "+f.Text)
				}
			}
			require.Equal(t, tt.want, got)
		})
	}
}

func TestStorageAnalyzerMultipleDefaultsWithBetaAnnotation(t *testing.T) {
	clientSet := fake.NewSimpleClientset(
		&storagev1.StorageClass{
			ObjectMeta: metav1.ObjectMeta{
				Name:        "sc-ga",
				Annotations: map[string]string{"storageclass.kubernetes.io/is-default-class": "true"},
			},
		},
		&storagev1.StorageClass{
			ObjectMeta: metav1.ObjectMeta{
				Name:        "sc-beta",
				Annotations: map[string]string{"storageclass.beta.kubernetes.io/is-default-class": "true"},
			},
		},
		&storagev1.StorageClass{
			ObjectMeta: metav1.ObjectMeta{Name: "sc-not-default"},
		},
	)

	config := common.Analyzer{
		Client:  &kubernetes.Client{Client: clientSet},
		Context: context.Background(),
	}

	results, err := StorageAnalyzer{}.Analyze(config)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	reported := map[string]bool{}
	for _, r := range results {
		reported[r.Name] = true
	}
	for _, name := range []string{"sc-ga", "sc-beta"} {
		if !reported[name] {
			t.Errorf("expected StorageClass %s to be reported as one of multiple defaults", name)
		}
	}
	if reported["sc-not-default"] {
		t.Errorf("StorageClass sc-not-default is not a default and should not be reported")
	}
	if len(results) != 2 {
		t.Errorf("expected 2 results, got %d", len(results))
	}
}

func TestStorageAnalyzerClearsStaleMetrics(t *testing.T) {
	ctx := context.Background()
	defaultClass := map[string]string{"storageclass.kubernetes.io/is-default-class": "true"}
	clientset := fake.NewSimpleClientset(
		&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "stale-sc-a", Annotations: defaultClass}},
		&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "stale-sc-b", Annotations: defaultClass}},
		&v1.PersistentVolume{
			ObjectMeta: metav1.ObjectMeta{Name: "stale-pv"},
			Status:     v1.PersistentVolumeStatus{Phase: v1.VolumeFailed},
		},
		&v1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Name: "stale-pvc", Namespace: "default"},
			Status:     v1.PersistentVolumeClaimStatus{Phase: v1.ClaimLost},
		},
	)
	config := common.Analyzer{
		Client:    &kubernetes.Client{Client: clientset},
		Context:   ctx,
		Namespace: "default",
	}

	_, err := StorageAnalyzer{}.Analyze(config)
	require.NoError(t, err)
	require.Equal(t, 1.0, testutil.ToFloat64(AnalyzerErrorsMetric.WithLabelValues("Storage/StorageClass", "stale-sc-a", "")))
	require.Equal(t, 1.0, testutil.ToFloat64(AnalyzerErrorsMetric.WithLabelValues("Storage/PersistentVolume", "stale-pv", "")))
	require.Equal(t, 1.0, testutil.ToFloat64(AnalyzerErrorsMetric.WithLabelValues("Storage/PersistentVolumeClaim", "stale-pvc", "default")))

	require.NoError(t, clientset.StorageV1().StorageClasses().Delete(ctx, "stale-sc-a", metav1.DeleteOptions{}))
	require.NoError(t, clientset.CoreV1().PersistentVolumes().Delete(ctx, "stale-pv", metav1.DeleteOptions{}))
	require.NoError(t, clientset.CoreV1().PersistentVolumeClaims("default").Delete(ctx, "stale-pvc", metav1.DeleteOptions{}))

	results, err := StorageAnalyzer{}.Analyze(config)
	require.NoError(t, err)
	require.Empty(t, results)

	// DeleteLabelValues reports whether the series still existed.
	require.False(t, AnalyzerErrorsMetric.DeleteLabelValues("Storage/StorageClass", "stale-sc-a", ""))
	require.False(t, AnalyzerErrorsMetric.DeleteLabelValues("Storage/PersistentVolume", "stale-pv", ""))
	require.False(t, AnalyzerErrorsMetric.DeleteLabelValues("Storage/PersistentVolumeClaim", "stale-pvc", "default"))
}
