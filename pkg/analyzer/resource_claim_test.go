/*
Copyright 2026 The K8sGPT Authors.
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
	"github.com/stretchr/testify/require"
	resourcev1 "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func TestResourceClaimAnalyzerReportsMissingDeviceClass(t *testing.T) {
	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: fake.NewSimpleClientset(
				&resourcev1.DeviceClass{
					ObjectMeta: metav1.ObjectMeta{Name: "gpu"},
				},
				&resourcev1.ResourceClaim{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "workload-devices",
						Namespace: "default",
					},
					Spec: resourcev1.ResourceClaimSpec{
						Devices: resourcev1.DeviceClaim{
							Requests: []resourcev1.DeviceRequest{
								{Name: "accelerator", Exactly: &resourcev1.ExactDeviceRequest{DeviceClassName: "gpu"}},
								{Name: "network", Exactly: &resourcev1.ExactDeviceRequest{DeviceClassName: "missing-class"}},
								{Name: "network-copy", Exactly: &resourcev1.ExactDeviceRequest{DeviceClassName: "missing-class"}},
							},
						},
					},
				},
				&resourcev1.ResourceClaim{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "no-device-requests",
						Namespace: "default",
					},
				},
			),
		},
		Context:   context.Background(),
		Namespace: "default",
	}

	results, err := (ResourceClaimAnalyzer{}).Analyze(config)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, "ResourceClaim", results[0].Kind)
	require.Equal(t, "default/workload-devices", results[0].Name)
	require.Len(t, results[0].Error, 1)
	require.Equal(t,
		"ResourceClaim workload-devices references DeviceClass missing-class which does not exist.",
		results[0].Error[0].Text,
	)
}

func TestResourceClaimAnalyzerReadsResourceV1(t *testing.T) {
	client := fake.NewSimpleClientset(
		&resourcev1.ResourceClaim{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "workload-devices",
				Namespace: "default",
			},
			Spec: resourcev1.ResourceClaimSpec{
				Devices: resourcev1.DeviceClaim{
					Requests: []resourcev1.DeviceRequest{
						{Name: "accelerator", Exactly: &resourcev1.ExactDeviceRequest{DeviceClassName: "missing-class"}},
					},
				},
			},
		},
	)
	// Like the API server of a default cluster, serve resource.k8s.io only at
	// v1 and answer the beta versions with NotFound.
	client.PrependReactor("*", "*", func(action k8stesting.Action) (bool, runtime.Object, error) {
		gvr := action.GetResource()
		if gvr.Group == resourcev1.GroupName && gvr.Version != resourcev1.SchemeGroupVersion.Version {
			return true, nil, apierrors.NewNotFound(gvr.GroupResource(), "")
		}
		return false, nil, nil
	})
	config := common.Analyzer{
		Client:    &kubernetes.Client{Client: client},
		Context:   context.Background(),
		Namespace: "default",
	}

	results, err := (ResourceClaimAnalyzer{}).Analyze(config)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, "default/workload-devices", results[0].Name)
}

func TestResourceClaimAnalyzerNeedsResourceV1(t *testing.T) {
	client := fake.NewSimpleClientset()
	// Like the API server before Kubernetes 1.34, answer resource.k8s.io/v1
	// with NotFound.
	client.PrependReactor("*", "*", func(action k8stesting.Action) (bool, runtime.Object, error) {
		gvr := action.GetResource()
		if gvr.GroupVersion() == resourcev1.SchemeGroupVersion {
			return true, nil, apierrors.NewNotFound(gvr.GroupResource(), "")
		}
		return false, nil, nil
	})
	config := common.Analyzer{
		Client:    &kubernetes.Client{Client: client},
		Context:   context.Background(),
		Namespace: "default",
	}

	_, err := (ResourceClaimAnalyzer{}).Analyze(config)
	require.ErrorContains(t, err, "the cluster does not serve resource.k8s.io/v1, this analyzer needs Kubernetes 1.34 or newer")
	require.True(t, apierrors.IsNotFound(err))
}

func TestResourceClaimAnalyzerChecksFirstAvailableSubRequests(t *testing.T) {
	tests := []struct {
		name           string
		requests       []resourcev1.DeviceRequest
		expectedErrors []string
	}{
		{
			name: "all subrequest device classes exist",
			requests: []resourcev1.DeviceRequest{
				{
					Name: "accelerator",
					FirstAvailable: []resourcev1.DeviceSubRequest{
						{Name: "large", DeviceClassName: "gpu"},
						{Name: "small", DeviceClassName: "gpu"},
					},
				},
			},
		},
		{
			name: "subrequest references missing device class",
			requests: []resourcev1.DeviceRequest{
				{
					Name: "accelerator",
					FirstAvailable: []resourcev1.DeviceSubRequest{
						{Name: "large", DeviceClassName: "gpu"},
						{Name: "small", DeviceClassName: "missing-class"},
					},
				},
			},
			expectedErrors: []string{
				"ResourceClaim workload-devices references DeviceClass missing-class which does not exist.",
			},
		},
		{
			name: "missing device class reported once across requests and subrequests",
			requests: []resourcev1.DeviceRequest{
				{Name: "network", Exactly: &resourcev1.ExactDeviceRequest{DeviceClassName: "missing-class"}},
				{
					Name: "accelerator",
					FirstAvailable: []resourcev1.DeviceSubRequest{
						{Name: "large", DeviceClassName: "missing-class"},
						{Name: "small", DeviceClassName: "other-missing-class"},
					},
				},
			},
			expectedErrors: []string{
				"ResourceClaim workload-devices references DeviceClass missing-class which does not exist.",
				"ResourceClaim workload-devices references DeviceClass other-missing-class which does not exist.",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(
						&resourcev1.DeviceClass{
							ObjectMeta: metav1.ObjectMeta{Name: "gpu"},
						},
						&resourcev1.ResourceClaim{
							ObjectMeta: metav1.ObjectMeta{
								Name:      "workload-devices",
								Namespace: "default",
							},
							Spec: resourcev1.ResourceClaimSpec{
								Devices: resourcev1.DeviceClaim{
									Requests: tt.requests,
								},
							},
						},
					),
				},
				Context:   context.Background(),
				Namespace: "default",
			}

			results, err := (ResourceClaimAnalyzer{}).Analyze(config)
			require.NoError(t, err)
			if len(tt.expectedErrors) == 0 {
				require.Empty(t, results)
				return
			}
			require.Len(t, results, 1)
			require.Equal(t, "default/workload-devices", results[0].Name)
			var errors []string
			for _, failure := range results[0].Error {
				errors = append(errors, failure.Text)
			}
			require.Equal(t, tt.expectedErrors, errors)
		})
	}
}

func TestResourceClaimAnalyzerAppliesClaimSelectorOnly(t *testing.T) {
	config := common.Analyzer{
		Client: &kubernetes.Client{
			Client: fake.NewSimpleClientset(
				&resourcev1.DeviceClass{
					ObjectMeta: metav1.ObjectMeta{
						Name:   "gpu",
						Labels: map[string]string{"tier": "platform"},
					},
				},
				&resourcev1.ResourceClaim{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "selected-claim",
						Namespace: "default",
						Labels:    map[string]string{"app": "selected"},
					},
					Spec: resourcev1.ResourceClaimSpec{
						Devices: resourcev1.DeviceClaim{
							Requests: []resourcev1.DeviceRequest{
								{Name: "accelerator", Exactly: &resourcev1.ExactDeviceRequest{DeviceClassName: "gpu"}},
							},
						},
					},
				},
				&resourcev1.ResourceClaim{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "unselected-claim",
						Namespace: "default",
						Labels:    map[string]string{"app": "other"},
					},
					Spec: resourcev1.ResourceClaimSpec{
						Devices: resourcev1.DeviceClaim{
							Requests: []resourcev1.DeviceRequest{
								{Name: "accelerator", Exactly: &resourcev1.ExactDeviceRequest{DeviceClassName: "missing-class"}},
							},
						},
					},
				},
			),
		},
		Context:       context.Background(),
		Namespace:     "default",
		LabelSelector: "app=selected",
	}

	results, err := (ResourceClaimAnalyzer{}).Analyze(config)
	require.NoError(t, err)
	require.Empty(t, results)
}

func TestResourceClaimAnalyzerAppliesResourceNameToClaimsOnly(t *testing.T) {
	claims := []resourcev1.ResourceClaim{
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "selected-claim",
				Namespace: "default",
				Labels:    map[string]string{"app": "selected"},
			},
			Spec: resourcev1.ResourceClaimSpec{
				Devices: resourcev1.DeviceClaim{
					Requests: []resourcev1.DeviceRequest{
						{Name: "accelerator", Exactly: &resourcev1.ExactDeviceRequest{DeviceClassName: "gpu"}},
					},
				},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "other-claim",
				Namespace: "default",
				Labels:    map[string]string{"app": "selected"},
			},
			Spec: resourcev1.ResourceClaimSpec{
				Devices: resourcev1.DeviceClaim{
					Requests: []resourcev1.DeviceRequest{
						{Name: "accelerator", Exactly: &resourcev1.ExactDeviceRequest{DeviceClassName: "missing-class"}},
					},
				},
			},
		},
	}
	client := fake.NewSimpleClientset(&resourcev1.DeviceClass{
		ObjectMeta: metav1.ObjectMeta{
			Name:   "gpu",
			Labels: map[string]string{"tier": "platform"},
		},
	})
	// The fake client ignores field selectors, so emulate API server filtering.
	client.PrependReactor("list", "resourceclaims", func(action k8stesting.Action) (bool, runtime.Object, error) {
		listAction, ok := action.(k8stesting.ListAction)
		if !ok {
			return false, nil, nil
		}
		fieldSelector := listAction.GetListRestrictions().Fields
		out := &resourcev1.ResourceClaimList{}
		for _, claim := range claims {
			if fieldSelector == nil || fieldSelector.Matches(fields.Set{"metadata.name": claim.Name}) {
				out.Items = append(out.Items, claim)
			}
		}
		return true, out, nil
	})
	config := common.Analyzer{
		Client:        &kubernetes.Client{Client: client},
		Context:       context.Background(),
		Namespace:     "default",
		LabelSelector: "app=selected",
		ResourceName:  "selected-claim",
	}

	results, err := (ResourceClaimAnalyzer{}).Analyze(config)
	require.NoError(t, err)
	require.Empty(t, results)

	restrictions := make(map[string]k8stesting.ListRestrictions)
	for _, action := range client.Actions() {
		if listAction, ok := action.(k8stesting.ListAction); ok {
			restrictions[action.GetResource().Resource] = listAction.GetListRestrictions()
		}
	}
	require.Contains(t, restrictions, "resourceclaims")
	require.Equal(t, "app=selected", restrictions["resourceclaims"].Labels.String())
	require.Equal(t, "metadata.name=selected-claim", restrictions["resourceclaims"].Fields.String())
	require.Contains(t, restrictions, "deviceclasses")
	require.True(t, restrictions["deviceclasses"].Labels.Empty())
	require.True(t, restrictions["deviceclasses"].Fields.Empty())
}
