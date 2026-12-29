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

package analysis

import (
	"context"
	"encoding/base64"
	"testing"

	"github.com/k8sgpt-ai/k8sgpt/pkg/ai"
	"github.com/k8sgpt-ai/k8sgpt/pkg/analyzer"
	"github.com/k8sgpt-ai/k8sgpt/pkg/cache"
	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	"github.com/k8sgpt-ai/k8sgpt/pkg/util"
	"github.com/stretchr/testify/require"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
)

// recordingAIClient captures the prompt it is handed, so a test can assert on
// what would actually leave the machine for the provider.
type recordingAIClient struct {
	ai.NoOpAIClient
	prompt string
	calls  int
}

func (c *recordingAIClient) GetCompletion(ctx context.Context, prompt string) (string, error) {
	c.prompt = prompt
	c.calls++
	return c.NoOpAIClient.GetCompletion(ctx, prompt)
}

func newDisabledCache() cache.ICache {
	c := cache.New("disabled-cache")
	c.DisableCache()
	return c
}

// TestGetAIResultsAnonymizesResourceIdentity covers issue #560: analyzers copy
// Kubernetes event messages straight into Failure.Text with an empty
// Failure.Sensitive, so under --anonymize the resource names inside those
// messages were still sent to the AI provider verbatim.
func TestGetAIResultsAnonymizesResourceIdentity(t *testing.T) {
	client := &recordingAIClient{}
	a := Analysis{
		AIClient: client,
		Cache:    newDisabledCache(),
		Results: []common.Result{
			{
				Kind: "Pod",
				Name: "prod-payments/checkout-worker-7d9f",
				Error: []common.Failure{
					{
						// The shape every event-derived failure has today.
						Text:      "Readiness probe failed for pod checkout-worker-7d9f in namespace prod-payments: connection refused",
						Sensitive: []common.Sensitive{},
					},
				},
			},
		},
	}

	require.NoError(t, a.GetAIResults("json", true))

	require.NotContains(t, client.prompt, "checkout-worker-7d9f",
		"pod name was sent to the AI provider despite --anonymize")
	require.NotContains(t, client.prompt, "prod-payments",
		"namespace was sent to the AI provider despite --anonymize")

	// Masking is reversed on the way back, so the user still reads real names.
	require.Contains(t, a.Results[0].Details, "checkout-worker-7d9f")
	require.Contains(t, a.Results[0].Details, "prod-payments")
}

// Analyzers that already declare their own Sensitive entries must keep working
// alongside the derived ones.
func TestGetAIResultsCombinesDeclaredAndDerivedSensitive(t *testing.T) {
	client := &recordingAIClient{}
	a := Analysis{
		AIClient: client,
		Cache:    newDisabledCache(),
		Results: []common.Result{
			{
				Kind: "StatefulSet",
				Name: "default/example",
				Error: []common.Failure{
					{
						Text: "pod example-0 in namespace default is not running, node worker.internal",
						Sensitive: []common.Sensitive{
							{Unmasked: "example-0", Masked: "MASKED-POD"},
						},
					},
				},
			},
		},
	}

	require.NoError(t, a.GetAIResults("json", true))

	require.NotContains(t, client.prompt, "example-0", "declared value leaked")
	require.NotContains(t, client.prompt, "default", "derived namespace leaked")

	require.Contains(t, a.Results[0].Details, "example-0")
	require.Contains(t, a.Results[0].Details, "default")
}

// Derived identifiers overlap each other: a pod named after its own namespace
// contains it as a suffix. Masking the namespace first would consume that
// suffix and leave the "api-" stem of the pod name in the prompt.
func TestGetAIResultsAnonymizesOverlappingNamespaceAndResource(t *testing.T) {
	client := &recordingAIClient{}
	a := Analysis{
		AIClient: client,
		Cache:    newDisabledCache(),
		Results: []common.Result{
			{
				Kind: "Pod",
				Name: "prod/api-prod",
				Error: []common.Failure{
					{
						Text:      "Back-off restarting failed container of pod api-prod in namespace prod",
						Sensitive: []common.Sensitive{},
					},
				},
			},
		},
	}

	require.NoError(t, a.GetAIResults("json", true))

	require.NotContains(t, client.prompt, "api-prod", "pod name leaked")
	require.NotContains(t, client.prompt, "api-", "pod name was masked in pieces")
	require.NotContains(t, client.prompt, "prod", "namespace leaked")

	require.Contains(t, a.Results[0].Details, "pod api-prod")
	require.Contains(t, a.Results[0].Details, "namespace prod")
}

// A declared value can contain a derived one just as well: an analyzer points
// at another resource, here a backend service named after the namespace it
// lives in. Masking the namespace out of it first leaves the "billing" stem in
// the prompt, since nothing else covers it.
func TestGetAIResultsAnonymizesDeclaredValueContainingDerivedOne(t *testing.T) {
	client := &recordingAIClient{}
	a := Analysis{
		AIClient: client,
		Cache:    newDisabledCache(),
		Results: []common.Result{
			{
				Kind: "Ingress",
				Name: "prod/api",
				Error: []common.Failure{
					{
						Text: "Ingress uses the service billing-prod which does not exist in namespace prod",
						Sensitive: []common.Sensitive{
							{Unmasked: "billing-prod", Masked: "MASKED-SVC"},
						},
					},
				},
			},
		},
	}

	require.NoError(t, a.GetAIResults("json", true))

	require.NotContains(t, client.prompt, "billing-prod", "declared value leaked")
	require.NotContains(t, client.prompt, "billing", "declared value was masked in pieces")
	require.NotContains(t, client.prompt, "prod", "derived namespace leaked")

	require.Contains(t, a.Results[0].Details, "service billing-prod")
	require.Contains(t, a.Results[0].Details, "namespace prod")
}

// The two ways overlapping values used to go wrong, at the level of the
// replacement itself: the shorter value eating the tail of the longer one and
// leaving its stem in the prompt, or eating its head and splitting one
// identifier across two masks.
func TestMaskTextReplacesCompleteLongestMatch(t *testing.T) {
	for name, tc := range map[string]struct {
		pod      string
		text     string
		expected string
	}{
		"shorter value is a suffix": {
			"api-prod",
			"pod api-prod in namespace prod",
			"pod POD in namespace NS",
		},
		"shorter value is a prefix": {
			"prod-api",
			"pod prod-api in namespace prod",
			"pod POD in namespace NS",
		},
	} {
		t.Run(name, func(t *testing.T) {
			mapping := sensitiveMapping(
				// Declared first, and deliberately the shorter value, so the
				// order the pairs arrive in cannot be what makes this pass.
				[]common.Sensitive{{Unmasked: "prod", Masked: "NS"}},
				[]common.Sensitive{{Unmasked: tc.pod, Masked: "POD"}},
			)

			require.Equal(t, tc.expected, maskText(tc.text, mapping))
			require.Equal(t, tc.text, unmaskText(maskText(tc.text, mapping), mapping))
		})
	}
}

// The mapping is what makes the overlapping cases above resolve: one entry per
// unmasked value, longest first.
func TestSensitiveMapping(t *testing.T) {
	declared := []common.Sensitive{
		{Unmasked: "checkout-prod", Masked: "DECLARED"},
		{Unmasked: "", Masked: "EMPTY-VALUE"},
		{Unmasked: "no-mask", Masked: ""},
	}
	derived := []common.Sensitive{
		{Unmasked: "prod", Masked: "DERIVED-NS"},
		// Already declared above: the analyzer's own mask must win, and the
		// value must not appear twice.
		{Unmasked: "checkout-prod", Masked: "DERIVED-DUPLICATE"},
	}

	mapping := sensitiveMapping(declared, derived)

	require.Equal(t, []common.Sensitive{
		{Unmasked: "checkout-prod", Masked: "DECLARED"},
		{Unmasked: "prod", Masked: "DERIVED-NS"},
	}, mapping)
}

// A cluster-scoped result has a bare name with no "/" separator, and a name
// with a leading separator must not produce an empty mask: masking the empty
// string matches everywhere and would shred the text in both directions.
func TestResourceSensitive(t *testing.T) {
	for name, tc := range map[string]struct {
		resource string
		expected []string
	}{
		"namespaced":     {"prod/api-server", []string{"prod", "api-server"}},
		"cluster scoped": {"ip-10-0-1-2.ec2.internal", []string{"ip-10-0-1-2.ec2.internal"}},
		"container":      {"prod/api-server/sidecar", []string{"prod", "api-server", "sidecar"}},
		"empty segments": {"/api-server/", []string{"api-server"}},
		"empty name":     {"", nil},
	} {
		t.Run(name, func(t *testing.T) {
			sensitive := resourceSensitive(tc.resource)

			require.Len(t, sensitive, len(tc.expected))
			for i, want := range tc.expected {
				require.Equal(t, want, sensitive[i].Unmasked)
				require.NotEmpty(t, sensitive[i].Masked)
				require.NotEqual(t, want, sensitive[i].Masked)
			}
		})
	}
}

// memoryCache keeps the answers in a map, so that a test leaves no files behind.
type memoryCache struct {
	cache.FileBasedCache
	answers map[string]string
}

func (c *memoryCache) Exists(key string) bool {
	_, ok := c.answers[key]
	return ok
}

func (c *memoryCache) Load(key string) (string, error) { return c.answers[key], nil }

func (c *memoryCache) Store(key string, data string) error {
	c.answers[key] = data
	return nil
}

func (c *memoryCache) IsCacheDisabled() bool { return false }

// The analyzers make new random masks in every analysis. An unchanged finding
// must still be answered from the cache, and the answer must show real names.
func TestGetAIResultsUsesCacheWithAnonymize(t *testing.T) {
	client := &recordingAIClient{}
	answers := &memoryCache{answers: map[string]string{}}
	analyze := func() string {
		a := Analysis{
			AIClient: client,
			Cache:    answers,
			Results: []common.Result{
				{
					Kind: "Service",
					Name: "shop/web",
					Error: []common.Failure{
						{
							Text: "Service has no endpoints, expected label app=frontend",
							Sensitive: []common.Sensitive{
								{Unmasked: "app", Masked: util.MaskString("app")},
								{Unmasked: "frontend", Masked: util.MaskString("frontend")},
							},
						},
					},
				},
			},
		}
		require.NoError(t, a.GetAIResults("json", true))
		return a.Results[0].Details
	}

	first := analyze()
	require.Contains(t, first, "app=frontend")
	require.Equal(t, first, analyze())
	require.Equal(t, 1, client.calls, "the second analysis asked the AI provider again")

	require.Len(t, answers.answers, 1)
	for _, answer := range answers.answers {
		stored, err := base64.StdEncoding.DecodeString(answer)
		require.NoError(t, err)
		require.NotContains(t, string(stored), "frontend", "real name in the cache despite --anonymize")
	}
}

// A finding can name objects other than the one it is reported on. Those names
// are not part of the result's identity, so the analyzer has to declare them.
func TestGetAIResultsAnonymizesReferencedNames(t *testing.T) {
	webhookService := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "payments-webhook", Namespace: "prod"},
		Spec:       corev1.ServiceSpec{Selector: map[string]string{"app": "webhook"}},
	}
	clientConfig := admissionregistrationv1.WebhookClientConfig{
		Service: &admissionregistrationv1.ServiceReference{Name: "payments-webhook", Namespace: "prod"},
	}

	tests := []struct {
		name     string
		analyzer common.IAnalyzer
		objects  []runtime.Object
		names    []string
	}{
		{
			name:     "not ready pods of a Service",
			analyzer: analyzer.ServiceAnalyzer{},
			objects: []runtime.Object{
				&corev1.Endpoints{
					ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "prod"},
					Subsets: []corev1.EndpointSubset{{
						NotReadyAddresses: []corev1.EndpointAddress{
							{TargetRef: &corev1.ObjectReference{Kind: "Pod", Name: "checkout-7d9f"}},
							{TargetRef: &corev1.ObjectReference{Kind: "Pod", Name: "checkout-x2k4"}},
						},
					}},
				},
			},
			names: []string{"checkout-7d9f", "checkout-x2k4"},
		},
		{
			name:     "pods that use the default ServiceAccount",
			analyzer: analyzer.SecurityAnalyzer{},
			objects: []runtime.Object{
				&corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: "prod"}},
				&corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{Name: "checkout-7d9f", Namespace: "prod"},
					Spec: corev1.PodSpec{
						ServiceAccountName: "default",
						SecurityContext:    &corev1.PodSecurityContext{},
					},
				},
			},
			names: []string{"checkout-7d9f"},
		},
		{
			name:     "Role of a RoleBinding",
			analyzer: analyzer.SecurityAnalyzer{},
			objects: []runtime.Object{
				&rbacv1.Role{
					ObjectMeta: metav1.ObjectMeta{Name: "payments-admin", Namespace: "prod"},
					Rules:      []rbacv1.PolicyRule{{Verbs: []string{"*"}, Resources: []string{"pods"}}},
				},
				&rbacv1.RoleBinding{
					ObjectMeta: metav1.ObjectMeta{Name: "ops", Namespace: "prod"},
					RoleRef:    rbacv1.RoleRef{Kind: "Role", Name: "payments-admin"},
				},
			},
			names: []string{"payments-admin"},
		},
		{
			name:     "Service of a mutating webhook",
			analyzer: analyzer.MutatingWebhookAnalyzer{},
			objects: []runtime.Object{
				webhookService,
				&admissionregistrationv1.MutatingWebhookConfiguration{
					ObjectMeta: metav1.ObjectMeta{Name: "config"},
					Webhooks:   []admissionregistrationv1.MutatingWebhook{{Name: "check.example.com", ClientConfig: clientConfig}},
				},
			},
			names: []string{"payments-webhook"},
		},
		{
			name:     "Service of a validating webhook",
			analyzer: analyzer.ValidatingWebhookAnalyzer{},
			objects: []runtime.Object{
				webhookService,
				&admissionregistrationv1.ValidatingWebhookConfiguration{
					ObjectMeta: metav1.ObjectMeta{Name: "config"},
					Webhooks:   []admissionregistrationv1.ValidatingWebhook{{Name: "check.example.com", ClientConfig: clientConfig}},
				},
			},
			names: []string{"payments-webhook"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			results, err := tt.analyzer.Analyze(common.Analyzer{
				Client:  &kubernetes.Client{Client: fake.NewSimpleClientset(tt.objects...)},
				Context: context.Background(),
			})
			require.NoError(t, err)
			require.Len(t, results, 1)

			client := &recordingAIClient{}
			a := Analysis{AIClient: client, Cache: newDisabledCache(), Results: results}
			require.NoError(t, a.GetAIResults("json", true))

			for _, name := range tt.names {
				require.NotContains(t, client.prompt, name)
				require.Contains(t, a.Results[0].Details, name)
			}
		})
	}
}
