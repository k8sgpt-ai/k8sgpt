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
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestSecurityAnalyzer(t *testing.T) {
	tests := []struct {
		name            string
		namespace       string
		serviceAccounts []v1.ServiceAccount
		pods            []v1.Pod
		roles           []rbacv1.Role
		roleBindings    []rbacv1.RoleBinding
		expectedErrors  int
		expectedKinds   []string
	}{
		{
			name:      "default service account usage",
			namespace: "default",
			serviceAccounts: []v1.ServiceAccount{
				{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "default",
						Namespace: "default",
					},
				},
			},
			pods: []v1.Pod{
				{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "test-pod",
						Namespace: "default",
					},
					Spec: v1.PodSpec{
						ServiceAccountName: "default",
					},
				},
			},
			expectedErrors: 2,
			expectedKinds:  []string{"Security/ServiceAccount", "Security/Pod"},
		},
		{
			name:      "privileged container",
			namespace: "default",
			pods: []v1.Pod{
				{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "privileged-pod",
						Namespace: "default",
					},
					Spec: v1.PodSpec{
						Containers: []v1.Container{
							{
								Name: "privileged-container",
								SecurityContext: &v1.SecurityContext{
									Privileged: boolPtr(true),
								},
							},
						},
					},
				},
			},
			expectedErrors: 1,
			expectedKinds:  []string{"Security/Pod"},
		},
		{
			name:      "wildcard permissions in role",
			namespace: "default",
			roles: []rbacv1.Role{
				{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "wildcard-role",
						Namespace: "default",
					},
					Rules: []rbacv1.PolicyRule{
						{
							Verbs:     []string{"*"},
							Resources: []string{"pods"},
						},
					},
				},
			},
			roleBindings: []rbacv1.RoleBinding{
				{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "test-binding",
						Namespace: "default",
					},
					RoleRef: rbacv1.RoleRef{
						Kind: "Role",
						Name: "wildcard-role",
					},
				},
			},
			expectedErrors: 1,
			expectedKinds:  []string{"Security/RoleBinding"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := fake.NewSimpleClientset()

			// Create test resources
			for _, sa := range tt.serviceAccounts {
				_, err := client.CoreV1().ServiceAccounts(tt.namespace).Create(context.TODO(), &sa, metav1.CreateOptions{})
				assert.NoError(t, err)
			}

			for _, pod := range tt.pods {
				_, err := client.CoreV1().Pods(tt.namespace).Create(context.TODO(), &pod, metav1.CreateOptions{})
				assert.NoError(t, err)
			}

			for _, role := range tt.roles {
				_, err := client.RbacV1().Roles(tt.namespace).Create(context.TODO(), &role, metav1.CreateOptions{})
				assert.NoError(t, err)
			}

			for _, rb := range tt.roleBindings {
				_, err := client.RbacV1().RoleBindings(tt.namespace).Create(context.TODO(), &rb, metav1.CreateOptions{})
				assert.NoError(t, err)
			}

			analyzer := SecurityAnalyzer{}
			results, err := analyzer.Analyze(common.Analyzer{
				Client:    &kubernetes.Client{Client: client},
				Context:   context.TODO(),
				Namespace: tt.namespace,
			})

			assert.NoError(t, err)

			// Debug: Print all results
			t.Logf("Got %d results:", len(results))
			for _, result := range results {
				t.Logf("  Kind: %s, Name: %s", result.Kind, result.Name)
				for _, failure := range result.Error {
					t.Logf("    Failure: %s", failure.Text)
				}
			}

			// Count results by kind
			resultsByKind := make(map[string]int)
			for _, result := range results {
				resultsByKind[result.Kind]++
			}

			// Check that we have the expected number of results for each kind
			for _, expectedKind := range tt.expectedKinds {
				assert.Equal(t, 1, resultsByKind[expectedKind], "Expected 1 result of kind %s", expectedKind)
			}

			// Check total number of results matches expected kinds
			assert.Equal(t, len(tt.expectedKinds), len(results), "Expected %d total results", len(tt.expectedKinds))
		})
	}
}

func TestAnalyzePodSecurityContextsReportsPrivilegedInitContainers(t *testing.T) {
	pod := &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
		Spec: v1.PodSpec{
			SecurityContext: &v1.PodSecurityContext{},
			InitContainers: []v1.Container{
				{Name: "setup", SecurityContext: &v1.SecurityContext{Privileged: boolPtr(true)}},
			},
			Containers: []v1.Container{{Name: "app"}},
		},
	}
	a := common.Analyzer{
		Client:    &kubernetes.Client{Client: fake.NewSimpleClientset(pod)},
		Context:   context.Background(),
		Namespace: "default",
	}

	results, err := analyzePodSecurityContexts(a)

	assert.NoError(t, err)
	if assert.Len(t, results, 1) {
		assert.Equal(t, "Security/Pod", results[0].Kind)
		assert.Equal(t, "default/web", results[0].Name)
		assert.Equal(t, "Init container setup in pod web is running as privileged which poses security risks", results[0].Error[0].Text)
	}
}

func TestSecurityAnalyzerClearsStaleMetrics(t *testing.T) {
	ctx := context.Background()
	clientset := fake.NewSimpleClientset(
		&v1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: "stale-ns"}},
		&v1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "stale-pod", Namespace: "stale-ns"},
			Spec:       v1.PodSpec{ServiceAccountName: "default"},
		},
		&rbacv1.Role{
			ObjectMeta: metav1.ObjectMeta{Name: "wildcard", Namespace: "stale-ns"},
			Rules:      []rbacv1.PolicyRule{{Verbs: []string{"*"}, Resources: []string{"pods"}}},
		},
		&rbacv1.RoleBinding{
			ObjectMeta: metav1.ObjectMeta{Name: "stale-rb", Namespace: "stale-ns"},
			RoleRef:    rbacv1.RoleRef{Kind: "Role", Name: "wildcard"},
		},
	)
	config := common.Analyzer{
		Client:    &kubernetes.Client{Client: clientset},
		Context:   ctx,
		Namespace: "stale-ns",
	}

	_, err := SecurityAnalyzer{}.Analyze(config)
	require.NoError(t, err)
	require.Equal(t, 1.0, testutil.ToFloat64(AnalyzerErrorsMetric.WithLabelValues("Security/ServiceAccount", "default", "stale-ns")))
	require.Equal(t, 1.0, testutil.ToFloat64(AnalyzerErrorsMetric.WithLabelValues("Security/RoleBinding", "stale-rb", "stale-ns")))
	require.Equal(t, 1.0, testutil.ToFloat64(AnalyzerErrorsMetric.WithLabelValues("Security/Pod", "stale-pod", "stale-ns")))

	require.NoError(t, clientset.CoreV1().Pods("stale-ns").Delete(ctx, "stale-pod", metav1.DeleteOptions{}))
	require.NoError(t, clientset.RbacV1().RoleBindings("stale-ns").Delete(ctx, "stale-rb", metav1.DeleteOptions{}))

	results, err := SecurityAnalyzer{}.Analyze(config)
	require.NoError(t, err)
	require.Empty(t, results)

	// DeleteLabelValues reports whether the series still existed.
	require.False(t, AnalyzerErrorsMetric.DeleteLabelValues("Security/ServiceAccount", "default", "stale-ns"))
	require.False(t, AnalyzerErrorsMetric.DeleteLabelValues("Security/RoleBinding", "stale-rb", "stale-ns"))
	require.False(t, AnalyzerErrorsMetric.DeleteLabelValues("Security/Pod", "stale-pod", "stale-ns"))
}

func TestSecurityAnalyzerEphemeralContainers(t *testing.T) {
	privileged := &v1.SecurityContext{Privileged: boolPtr(true)}
	podContext := &v1.PodSecurityContext{}
	running := v1.ContainerStatus{Name: "debugger", State: v1.ContainerState{Running: &v1.ContainerStateRunning{}}}
	terminated := v1.ContainerStatus{Name: "debugger", State: v1.ContainerState{Terminated: &v1.ContainerStateTerminated{}}}
	const wantDebugger = "Ephemeral container debugger in pod web is running as privileged"

	for _, tc := range []struct {
		name                 string
		pod                  *v1.PodSecurityContext
		app, init, ephemeral *v1.SecurityContext
		statuses             []v1.ContainerStatus
		want                 string
	}{
		{
			name:      "privileged ephemeral container",
			pod:       podContext,
			ephemeral: privileged,
			statuses:  []v1.ContainerStatus{running},
			want:      wantDebugger,
		},
		{
			name:      "privileged ephemeral container takes precedence over missing pod security context",
			ephemeral: privileged,
			statuses:  []v1.ContainerStatus{running},
			want:      wantDebugger,
		},
		{
			name:      "privileged ephemeral container without status yet",
			pod:       podContext,
			ephemeral: privileged,
			want:      wantDebugger,
		},
		{
			name:      "terminated ephemeral container",
			pod:       podContext,
			ephemeral: privileged,
			statuses:  []v1.ContainerStatus{terminated},
		},
		{
			name:      "privileged explicitly disabled",
			pod:       podContext,
			ephemeral: &v1.SecurityContext{Privileged: boolPtr(false)},
		},
		{
			name:      "privileged unset",
			pod:       podContext,
			ephemeral: &v1.SecurityContext{},
		},
		{
			name: "no ephemeral security context",
			pod:  podContext,
		},
		{
			name: "missing pod security context without a privileged container",
			want: "Pod web does not have a security context defined",
		},
		{
			name:      "app container still takes precedence",
			pod:       podContext,
			app:       privileged,
			ephemeral: privileged,
			want:      "Container app in pod web is running as privileged",
		},
		{
			name:      "init container still takes precedence",
			pod:       podContext,
			init:      privileged,
			ephemeral: privileged,
			want:      "Init container setup in pod web is running as privileged",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pod := &v1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
				Spec: v1.PodSpec{
					SecurityContext: tc.pod,
					Containers:      []v1.Container{{Name: "app", SecurityContext: tc.app}},
					InitContainers:  []v1.Container{{Name: "setup", SecurityContext: tc.init}},
					EphemeralContainers: []v1.EphemeralContainer{{
						EphemeralContainerCommon: v1.EphemeralContainerCommon{
							Name:            "debugger",
							SecurityContext: tc.ephemeral,
						},
					}},
				},
				Status: v1.PodStatus{
					Phase:                      v1.PodRunning,
					EphemeralContainerStatuses: tc.statuses,
				},
			}

			results, err := (SecurityAnalyzer{}).Analyze(common.Analyzer{
				Client:    &kubernetes.Client{Client: fake.NewSimpleClientset(pod)},
				Context:   t.Context(),
				Namespace: pod.Namespace,
			})
			require.NoError(t, err)
			if tc.want == "" {
				require.Empty(t, results)
				return
			}
			require.Len(t, results, 1)
			require.Equal(t, "Security/Pod", results[0].Kind)
			require.Equal(t, "default/web", results[0].Name)
			require.Len(t, results[0].Error, 1)
			require.Contains(t, results[0].Error[0].Text, tc.want)
		})
	}
}
