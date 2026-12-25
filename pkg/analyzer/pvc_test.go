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
	"sort"
	"testing"
	"time"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
)

func TestPersistentVolumeClaimAnalyzer(t *testing.T) {
	tests := []struct {
		name         string
		config       common.Analyzer
		expectations []string
	}{
		{
			name: "PVC1, PVC3 and PVC5 report failures",
			config: common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(
						&appsv1.Event{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "Event1",
								Namespace: "default",
							},
							InvolvedObject: appsv1.ObjectReference{
								Kind:      "PersistentVolumeClaim",
								Name:      "PVC1",
								Namespace: "default",
							},
							LastTimestamp: metav1.Time{
								Time: time.Date(2024, 3, 15, 10, 0, 0, 0, time.UTC),
							},
							Reason:  "ProvisioningFailed",
							Message: "PVC Event1 provisioning failed",
						},
						&appsv1.Event{
							ObjectMeta: metav1.ObjectMeta{
								// This event won't get selected.
								Name:      "Event2",
								Namespace: "test",
							},
						},
						&appsv1.Event{
							// This is the latest event.
							ObjectMeta: metav1.ObjectMeta{
								Name:      "Event3",
								Namespace: "default",
							},
							InvolvedObject: appsv1.ObjectReference{
								Kind:      "PersistentVolumeClaim",
								Name:      "PVC5",
								Namespace: "default",
							},
							LastTimestamp: metav1.Time{
								Time: time.Date(2024, 4, 15, 10, 0, 0, 0, time.UTC),
							},
							Reason:  "ProvisioningFailed",
							Message: "PVC Event3 provisioning failed",
						},
						&appsv1.PersistentVolumeClaim{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "PVC1",
								Namespace: "default",
							},
							Status: appsv1.PersistentVolumeClaimStatus{
								Phase: appsv1.ClaimPending,
							},
						},
						&appsv1.PersistentVolumeClaim{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "PVC2",
								Namespace: "default",
							},
							Status: appsv1.PersistentVolumeClaimStatus{
								// Won't contribute to failures.
								Phase: appsv1.ClaimBound,
							},
						},
						&appsv1.PersistentVolumeClaim{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "PVC3",
								Namespace: "default",
							},
							Status: appsv1.PersistentVolumeClaimStatus{
								// A Lost claim is reported without any event.
								Phase: appsv1.ClaimLost,
							},
						},
						&appsv1.PersistentVolumeClaim{
							// PVCs in namespace other than "default" won't be discovered.
							ObjectMeta: metav1.ObjectMeta{
								Name:      "PVC4",
								Namespace: "test",
							},
							Status: appsv1.PersistentVolumeClaimStatus{
								Phase: appsv1.ClaimLost,
							},
						},
						&appsv1.PersistentVolumeClaim{
							// PVCs in namespace other than "default" won't be discovered.
							ObjectMeta: metav1.ObjectMeta{
								Name:      "PVC5",
								Namespace: "default",
							},
							Status: appsv1.PersistentVolumeClaimStatus{
								Phase: appsv1.ClaimPending,
							},
						},
					),
				},
				Context:   context.Background(),
				Namespace: "default",
			},
			expectations: []string{
				"default/PVC1",
				"default/PVC3",
				"default/PVC5",
			},
		},
		{
			name: "no event",
			config: common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(
						&appsv1.PersistentVolumeClaim{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "PVC1",
								Namespace: "default",
							},
							Status: appsv1.PersistentVolumeClaimStatus{
								Phase: appsv1.ClaimPending,
							},
						},
					),
				},
				Context:   context.Background(),
				Namespace: "default",
			},
		},
		{
			name: "event other than provision failure",
			config: common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(
						&appsv1.Event{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "Event1",
								Namespace: "default",
							},
							InvolvedObject: appsv1.ObjectReference{
								Kind:      "PersistentVolumeClaim",
								Name:      "PVC1",
								Namespace: "default",
							},
							// Any reason other than ProvisioningFailed won't result in failure.
							Reason: "UnknownReason",
						},
						&appsv1.PersistentVolumeClaim{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "PVC1",
								Namespace: "default",
							},
							Status: appsv1.PersistentVolumeClaimStatus{
								Phase: appsv1.ClaimPending,
							},
						},
					),
				},
				Context:   context.Background(),
				Namespace: "default",
			},
		},
		{
			name: "event without error message",
			config: common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(
						&appsv1.Event{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "Event1",
								Namespace: "default",
							},
							InvolvedObject: appsv1.ObjectReference{
								Kind:      "PersistentVolumeClaim",
								Name:      "PVC1",
								Namespace: "default",
							},
							// Event without any error message won't result in failure.
							Reason: "ProvisioningFailed",
						},
						&appsv1.PersistentVolumeClaim{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "PVC1",
								Namespace: "default",
							},
							Status: appsv1.PersistentVolumeClaimStatus{
								Phase: appsv1.ClaimPending,
							},
						},
					),
				},
				Context:   context.Background(),
				Namespace: "default",
			},
		},
		{
			name: "event with FailedBinding reports failure",
			config: common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(
						&appsv1.Event{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "Event-FailedBinding",
								Namespace: "default",
							},
							InvolvedObject: appsv1.ObjectReference{
								Kind:      "PersistentVolumeClaim",
								Name:      "PVC1",
								Namespace: "default",
							},
							Reason:  "FailedBinding",
							Message: "no persistent volumes available for this claim and no storage class is set",
						},
						&appsv1.PersistentVolumeClaim{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "PVC1",
								Namespace: "default",
							},
							Status: appsv1.PersistentVolumeClaimStatus{
								Phase: appsv1.ClaimPending,
							},
						},
					),
				},
				Context:   context.Background(),
				Namespace: "default",
			},
			expectations: []string{
				"default/PVC1",
			},
		},
	}

	pvcAnalyzer := PvcAnalyzer{}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			results, err := pvcAnalyzer.Analyze(tt.config)
			require.NoError(t, err)

			if tt.expectations == nil {
				require.Equal(t, 0, len(results))
			} else {
				sort.Slice(results, func(i, j int) bool {
					return results[i].Name < results[j].Name
				})

				require.Equal(t, len(tt.expectations), len(results))

				for i, expectation := range tt.expectations {
					require.Equal(t, expectation, results[i].Name)
				}
			}
		})
	}
}

func TestPvcAnalyzerLatestRelevantEvent(t *testing.T) {
	pvc := &appsv1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "data", Namespace: "default", UID: "pvc-uid"},
		Status:     appsv1.PersistentVolumeClaimStatus{Phase: appsv1.ClaimPending},
	}
	event := func(eventType, reason, message string, second int64) *appsv1.Event {
		return &appsv1.Event{
			ObjectMeta: metav1.ObjectMeta{Name: message, Namespace: pvc.Namespace},
			InvolvedObject: appsv1.ObjectReference{
				Kind: "PersistentVolumeClaim", Namespace: pvc.Namespace, Name: pvc.Name, UID: pvc.UID,
			},
			Type:          eventType,
			Reason:        reason,
			Message:       message,
			LastTimestamp: metav1.Unix(second, 0),
		}
	}

	tests := []struct {
		name   string
		events []runtime.Object
		want   []string
	}{
		{
			name: "failure behind newer normal events",
			events: []runtime.Object{
				event(appsv1.EventTypeWarning, "ProvisioningFailed", "first-failure", 1),
				event(appsv1.EventTypeWarning, "ProvisioningFailed", "second-failure", 2),
				event(appsv1.EventTypeNormal, "Provisioning", "provisioning", 3),
				event(appsv1.EventTypeNormal, "ExternalProvisioning", "waiting", 4),
			},
			want: []string{"second-failure"},
		},
		{
			name: "resolved failure, now waiting for the first pod",
			events: []runtime.Object{
				event(appsv1.EventTypeWarning, "ProvisioningFailed", "storage-class-not-found", 1),
				event(appsv1.EventTypeNormal, "WaitForFirstConsumer", "waiting-for-first-consumer", 2),
			},
		},
		{
			name: "failure after waiting for the first pod",
			events: []runtime.Object{
				event(appsv1.EventTypeNormal, "WaitForFirstConsumer", "waiting-for-first-consumer", 1),
				event(appsv1.EventTypeWarning, "ProvisioningFailed", "failure", 2),
				event(appsv1.EventTypeNormal, "ExternalProvisioning", "waiting", 3),
			},
			want: []string{"failure"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			results, err := PvcAnalyzer{}.Analyze(common.Analyzer{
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

func TestPvcAnalyzerLabelSelectorFiltering(t *testing.T) {
	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: fake.NewSimpleClientset(
				&appsv1.Event{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "Event1",
						Namespace: "default",
					},
					InvolvedObject: appsv1.ObjectReference{
						Kind:      "PersistentVolumeClaim",
						Name:      "PVC1",
						Namespace: "default",
					},
					LastTimestamp: metav1.Time{
						Time: time.Date(2024, 3, 15, 10, 0, 0, 0, time.UTC),
					},
					Reason:  "ProvisioningFailed",
					Message: "PVC Event1 provisioning failed",
				},
				&appsv1.PersistentVolumeClaim{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "PVC1",
						Namespace: "default",
						Labels: map[string]string{
							"app": "pvc",
						},
					},
					Status: appsv1.PersistentVolumeClaimStatus{
						Phase: appsv1.ClaimPending,
					},
				},
				&appsv1.PersistentVolumeClaim{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "PVC2",
						Namespace: "default",
					},
					Status: appsv1.PersistentVolumeClaimStatus{
						Phase: appsv1.ClaimPending,
					},
				},
			),
		},
		Context:       context.Background(),
		Namespace:     "default",
		LabelSelector: "app=pvc",
	}

	pvcAnalyzer := PvcAnalyzer{}
	results, err := pvcAnalyzer.Analyze(config)
	require.NoError(t, err)
	require.Equal(t, 1, len(results))
	require.Equal(t, "default/PVC1", results[0].Name)
}

func TestPersistentVolumeClaimAnalyzer_FailedBinding(t *testing.T) {
	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: fake.NewSimpleClientset(
				&appsv1.Event{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "Event-FailedBinding",
						Namespace: "default",
					},
					InvolvedObject: appsv1.ObjectReference{
						Kind:      "PersistentVolumeClaim",
						Name:      "pvc-unbound",
						Namespace: "default",
					},
					Reason:  "FailedBinding",
					Message: "no persistent volumes available for this claim and no storage class is set",
				},
				&appsv1.PersistentVolumeClaim{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "pvc-unbound",
						Namespace: "default",
					},
					Status: appsv1.PersistentVolumeClaimStatus{
						Phase: appsv1.ClaimPending,
					},
				},
			),
		},
		Context:   context.Background(),
		Namespace: "default",
	}

	pvcAnalyzer := PvcAnalyzer{}
	results, err := pvcAnalyzer.Analyze(config)
	require.NoError(t, err)
	require.Equal(t, 1, len(results))
	require.Equal(t, "default/pvc-unbound", results[0].Name)
	require.Equal(t, "no persistent volumes available for this claim and no storage class is set", results[0].Error[0].Text)
}

func TestPersistentVolumeClaimAnalyzerReportsLostClaim(t *testing.T) {
	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: fake.NewSimpleClientset(
				&appsv1.PersistentVolumeClaim{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "data-db-0",
						Namespace: "default",
					},
					Spec: appsv1.PersistentVolumeClaimSpec{
						VolumeName: "pv-data-db-0",
					},
					Status: appsv1.PersistentVolumeClaimStatus{
						Phase: appsv1.ClaimLost,
					},
				},
			),
		},
		Context:   context.Background(),
		Namespace: "default",
	}

	pvcAnalyzer := PvcAnalyzer{}
	results, err := pvcAnalyzer.Analyze(config)
	require.NoError(t, err)
	require.Equal(t, 1, len(results))
	require.Equal(t, "default/data-db-0", results[0].Name)
	require.Equal(t, 1, len(results[0].Error))
	require.Equal(t, "PersistentVolumeClaim data-db-0 is in Lost state: its PersistentVolume pv-data-db-0 no longer exists or is bound to another claim", results[0].Error[0].Text)
}
