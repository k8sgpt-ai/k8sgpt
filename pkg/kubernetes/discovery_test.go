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

package kubernetes

import (
	"errors"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"

	"github.com/stretchr/testify/require"
)

type discoveryWithGroups struct {
	discovery.DiscoveryInterface
	groups []*metav1.APIGroup
	err    error
}

func (d discoveryWithGroups) ServerGroupsAndResources() ([]*metav1.APIGroup, []*metav1.APIResourceList, error) {
	return d.groups, nil, d.err
}

func partialDiscoveryError(group string) error {
	return &discovery.ErrGroupDiscoveryFailed{Groups: map[schema.GroupVersion]error{
		{Group: group, Version: "v1"}: errors.New("stale GroupVersion discovery"),
	}}
}

func TestHasAPIGroup(t *testing.T) {
	tests := []struct {
		name   string
		target string
		groups []*metav1.APIGroup
		err    error
		want   bool
	}{
		{
			name:   "unrelated partial failure does not hide KEDA",
			target: "keda.sh",
			groups: []*metav1.APIGroup{{Name: "keda.sh"}},
			err:    partialDiscoveryError("external.metrics.k8s.io"),
			want:   true,
		},
		{
			name:   "unrelated partial failure does not hide Kyverno",
			target: "kyverno.io",
			groups: []*metav1.APIGroup{{Name: "kyverno.io"}},
			err:    partialDiscoveryError("external.metrics.k8s.io"),
			want:   true,
		},
		{
			name:   "target partial failure with returned group remains available",
			target: "keda.sh",
			groups: []*metav1.APIGroup{{Name: "keda.sh"}},
			err:    partialDiscoveryError("keda.sh"),
			want:   true,
		},
		{
			name:   "target partial failure without returned group is unavailable",
			target: "keda.sh",
			groups: []*metav1.APIGroup{{Name: "apps"}},
			err:    partialDiscoveryError("keda.sh"),
			want:   false,
		},
		{
			name:   "complete discovery error is unavailable",
			target: "keda.sh",
			groups: []*metav1.APIGroup{{Name: "keda.sh"}},
			err:    errors.New("discovery unavailable"),
			want:   false,
		},
		{
			name:   "missing target is unavailable",
			target: "keda.sh",
			groups: []*metav1.APIGroup{{Name: "apps"}},
			want:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := discoveryWithGroups{groups: tt.groups, err: tt.err}
			require.Equal(t, tt.want, HasAPIGroup(client, tt.target))
		})
	}

}
