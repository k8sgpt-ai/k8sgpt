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

package keda

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	kedaSchema "github.com/kedacore/keda/v2/apis/keda/v1alpha1"
	"github.com/kedacore/keda/v2/pkg/generated/clientset/versioned/typed/keda/v1alpha1"
	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"
)

const kedaAPIPrefix = "/apis/keda.sh/v1alpha1/"

// newKedaServer serves a ScaledObject list plus GETs for TriggerAuthentications
// and ClusterTriggerAuthentications, and answers 404 NotFound for anything
// it does not hold.
func newKedaServer(t *testing.T, scaledObjects []kedaSchema.ScaledObject,
	triggerAuths []kedaSchema.TriggerAuthentication, clusterTriggerAuths []kedaSchema.ClusterTriggerAuthentication) *httptest.Server {
	t.Helper()
	return newKedaServerWithScaledJobs(t, scaledObjects, nil, triggerAuths, clusterTriggerAuths)
}

// newKedaServerWithScaledJobs is newKedaServer that also serves a ScaledJob list.
func newKedaServerWithScaledJobs(t *testing.T, scaledObjects []kedaSchema.ScaledObject, scaledJobs []kedaSchema.ScaledJob,
	triggerAuths []kedaSchema.TriggerAuthentication, clusterTriggerAuths []kedaSchema.ClusterTriggerAuthentication) *httptest.Server {
	t.Helper()

	tas := map[string]kedaSchema.TriggerAuthentication{}
	for _, ta := range triggerAuths {
		ta.TypeMeta = metav1.TypeMeta{Kind: "TriggerAuthentication", APIVersion: "keda.sh/v1alpha1"}
		tas[ta.Namespace+"/"+ta.Name] = ta
	}
	ctas := map[string]kedaSchema.ClusterTriggerAuthentication{}
	for _, cta := range clusterTriggerAuths {
		cta.TypeMeta = metav1.TypeMeta{Kind: "ClusterTriggerAuthentication", APIVersion: "keda.sh/v1alpha1"}
		ctas[cta.Name] = cta
	}
	soList := kedaSchema.ScaledObjectList{
		TypeMeta: metav1.TypeMeta{Kind: "ScaledObjectList", APIVersion: "keda.sh/v1alpha1"},
		Items:    scaledObjects,
	}
	sjList := kedaSchema.ScaledJobList{
		TypeMeta: metav1.TypeMeta{Kind: "ScaledJobList", APIVersion: "keda.sh/v1alpha1"},
		Items:    scaledJobs,
	}

	write := func(w http.ResponseWriter, code int, body any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		if err := json.NewEncoder(w).Encode(body); err != nil {
			t.Errorf("encoding response: %v", err)
		}
	}
	notFound := func(w http.ResponseWriter, resource, name string) {
		write(w, http.StatusNotFound, metav1.Status{
			TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"},
			Status:   metav1.StatusFailure,
			Reason:   metav1.StatusReasonNotFound,
			Code:     http.StatusNotFound,
			Message:  resource + " \"" + name + "\" not found",
			Details:  &metav1.StatusDetails{Name: name, Group: "keda.sh", Kind: resource},
		})
	}

	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, kedaAPIPrefix), "/")
		switch {
		case len(parts) == 4 && parts[0] == "namespaces" && parts[2] == "triggerauthentications":
			if ta, ok := tas[parts[1]+"/"+parts[3]]; ok {
				write(w, http.StatusOK, ta)
				return
			}
			notFound(w, "triggerauthentications", parts[3])
		case len(parts) == 2 && parts[0] == "clustertriggerauthentications":
			if cta, ok := ctas[parts[1]]; ok {
				write(w, http.StatusOK, cta)
				return
			}
			notFound(w, "clustertriggerauthentications", parts[1])
		case parts[len(parts)-1] == "scaledobjects":
			write(w, http.StatusOK, soList)
		case parts[len(parts)-1] == "scaledjobs":
			write(w, http.StatusOK, sjList)
		default:
			notFound(w, "unknown", r.URL.Path)
		}
	}))
}

func kafkaScaledObject(name, namespace string, refs ...*kedaSchema.AuthenticationRef) kedaSchema.ScaledObject {
	so := kedaSchema.ScaledObject{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Spec: kedaSchema.ScaledObjectSpec{
			ScaleTargetRef: &kedaSchema.ScaleTarget{Name: name, Kind: "Deployment"},
		},
	}
	for _, ref := range refs {
		so.Spec.Triggers = append(so.Spec.Triggers, kedaSchema.ScaleTriggers{Type: "kafka", AuthenticationRef: ref})
	}
	return so
}

func triggerAuth(name, namespace string, refs ...kedaSchema.AuthSecretTargetRef) kedaSchema.TriggerAuthentication {
	return kedaSchema.TriggerAuthentication{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Spec:       kedaSchema.TriggerAuthenticationSpec{SecretTargetRef: refs},
	}
}

func secretRef(parameter, name, key string) kedaSchema.AuthSecretTargetRef {
	return kedaSchema.AuthSecretTargetRef{Parameter: parameter, Name: name, Key: key}
}

func secret(name, namespace string, keys ...string) *corev1.Secret {
	s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}, Data: map[string][]byte{}}
	for _, k := range keys {
		s.Data[k] = []byte("value")
	}
	return s
}

func TestScaledObjectTriggerAuthChecks(t *testing.T) {
	taRef := &kedaSchema.AuthenticationRef{Name: "kafka-auth"}
	ctaRef := &kedaSchema.AuthenticationRef{Name: "shared-auth", Kind: "ClusterTriggerAuthentication"}

	tests := []struct {
		name    string
		so      kedaSchema.ScaledObject
		tas     []kedaSchema.TriggerAuthentication
		ctas    []kedaSchema.ClusterTriggerAuthentication
		objects []runtime.Object
		want    []string
	}{
		{
			name: "trigger without authenticationRef is not checked",
			so:   kafkaScaledObject("consumer", "default", nil),
			want: nil,
		},
		{
			name:    "existing trigger authentication with existing secret and key is not reported",
			so:      kafkaScaledObject("consumer", "default", taRef),
			tas:     []kedaSchema.TriggerAuthentication{triggerAuth("kafka-auth", "default", secretRef("password", "kafka-secret", "password"))},
			objects: []runtime.Object{secret("kafka-secret", "default", "password")},
			want:    nil,
		},
		{
			name: "missing trigger authentication is reported",
			so:   kafkaScaledObject("consumer", "default", taRef),
			want: []string{
				"ScaledObject default/consumer trigger kafka references TriggerAuthentication default/kafka-auth which does not exist.",
			},
		},
		{
			name: "explicit TriggerAuthentication kind is treated like the default",
			so:   kafkaScaledObject("consumer", "default", &kedaSchema.AuthenticationRef{Name: "kafka-auth", Kind: "TriggerAuthentication"}),
			want: []string{
				"ScaledObject default/consumer trigger kafka references TriggerAuthentication default/kafka-auth which does not exist.",
			},
		},
		{
			name: "missing cluster trigger authentication is reported",
			so:   kafkaScaledObject("consumer", "default", ctaRef),
			want: []string{
				"ScaledObject default/consumer trigger kafka references ClusterTriggerAuthentication shared-auth which does not exist.",
			},
		},
		{
			name: "existing cluster trigger authentication is not reported",
			so:   kafkaScaledObject("consumer", "default", ctaRef),
			ctas: []kedaSchema.ClusterTriggerAuthentication{{ObjectMeta: metav1.ObjectMeta{Name: "shared-auth"}}},
			want: nil,
		},
		{
			name: "unsupported authenticationRef kind is reported",
			so:   kafkaScaledObject("consumer", "default", &kedaSchema.AuthenticationRef{Name: "kafka-auth", Kind: "Secret"}),
			want: []string{
				`ScaledObject default/consumer trigger kafka uses authenticationRef kind "Secret"; KEDA only supports TriggerAuthentication and ClusterTriggerAuthentication.`,
			},
		},
		{
			name: "missing secret is reported once with every parameter that uses it",
			so:   kafkaScaledObject("consumer", "default", taRef),
			tas: []kedaSchema.TriggerAuthentication{triggerAuth("kafka-auth", "default",
				secretRef("username", "kafka-secret", "username"),
				secretRef("password", "kafka-secret", "password"))},
			want: []string{
				"TriggerAuthentication default/kafka-auth used by ScaledObject default/consumer references Secret default/kafka-secret which does not exist (parameters: username, password).",
			},
		},
		{
			name:    "missing key in an existing secret is reported",
			so:      kafkaScaledObject("consumer", "default", taRef),
			tas:     []kedaSchema.TriggerAuthentication{triggerAuth("kafka-auth", "default", secretRef("password", "kafka-secret", "password"))},
			objects: []runtime.Object{secret("kafka-secret", "default", "username")},
			want: []string{
				`TriggerAuthentication default/kafka-auth used by ScaledObject default/consumer references key "password" in Secret default/kafka-secret for parameter "password", which does not exist.`,
			},
		},
		{
			name:    "secret in another namespace does not count",
			so:      kafkaScaledObject("consumer", "default", taRef),
			tas:     []kedaSchema.TriggerAuthentication{triggerAuth("kafka-auth", "default", secretRef("password", "kafka-secret", "password"))},
			objects: []runtime.Object{secret("kafka-secret", "other", "password")},
			want: []string{
				"TriggerAuthentication default/kafka-auth used by ScaledObject default/consumer references Secret default/kafka-secret which does not exist (parameters: password).",
			},
		},
		{
			name: "two triggers sharing a missing trigger authentication are reported once",
			so:   kafkaScaledObject("consumer", "default", taRef, &kedaSchema.AuthenticationRef{Name: "kafka-auth"}),
			want: []string{
				"ScaledObject default/consumer trigger kafka references TriggerAuthentication default/kafka-auth which does not exist.",
			},
		},
		{
			name: "named trigger is identified by name and type",
			so: func() kedaSchema.ScaledObject {
				so := kafkaScaledObject("consumer", "default", taRef)
				so.Spec.Triggers[0].Name = "orders-lag"
				return so
			}(),
			want: []string{
				`ScaledObject default/consumer trigger "orders-lag" (kafka) references TriggerAuthentication default/kafka-auth which does not exist.`,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newKedaServer(t, []kedaSchema.ScaledObject{tt.so}, tt.tas, tt.ctas)
			t.Cleanup(srv.Close)

			objects := append([]runtime.Object{healthyDeployment(tt.so.Name, tt.so.Namespace)}, tt.objects...)
			results, err := (&ScaledObjectAnalyzer{}).Analyze(common.Analyzer{
				Client: &kubernetes.Client{
					Client: fake.NewSimpleClientset(objects...),
					Config: &rest.Config{Host: srv.URL},
				},
				Context:   context.Background(),
				Namespace: "default",
			})
			assert.NoError(t, err)
			assert.Equal(t, tt.want, failureTexts(results))
		})
	}
}

// TestTriggerAuthSecretErrorsOtherThanNotFoundAreSkipped checks that a Secret
// the analyzer cannot read (for example because of RBAC) is not reported as
// missing.
func TestTriggerAuthSecretErrorsOtherThanNotFoundAreSkipped(t *testing.T) {
	so := kafkaScaledObject("consumer", "default", &kedaSchema.AuthenticationRef{Name: "kafka-auth"})
	srv := newKedaServer(t, []kedaSchema.ScaledObject{so},
		[]kedaSchema.TriggerAuthentication{triggerAuth("kafka-auth", "default", secretRef("password", "kafka-secret", "password"))}, nil)
	t.Cleanup(srv.Close)

	clientset := fake.NewSimpleClientset(healthyDeployment("consumer", "default"))
	clientset.PrependReactor("get", "secrets", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, k8serrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "kafka-secret", nil)
	})

	results, err := (&ScaledObjectAnalyzer{}).Analyze(common.Analyzer{
		Client:    &kubernetes.Client{Client: clientset, Config: &rest.Config{Host: srv.URL}},
		Context:   context.Background(),
		Namespace: "default",
	})
	assert.NoError(t, err)
	assert.Empty(t, failureTexts(results))
}

// TestTriggerAuthFailuresMaskNames checks that the ScaledObject,
// TriggerAuthentication and Secret names are registered as sensitive.
func TestTriggerAuthFailuresMaskNames(t *testing.T) {
	so := kafkaScaledObject("consumer", "default", &kedaSchema.AuthenticationRef{Name: "kafka-auth"})
	srv := newKedaServer(t, []kedaSchema.ScaledObject{so},
		[]kedaSchema.TriggerAuthentication{triggerAuth("kafka-auth", "default", secretRef("password", "kafka-secret", "password"))}, nil)
	t.Cleanup(srv.Close)

	client := &kubernetes.Client{Client: fake.NewSimpleClientset(), Config: &rest.Config{Host: srv.URL}}
	failures := triggerAuthFailures(context.Background(), kedaClientFor(t, client), client.GetClient(),
		triggerAuthOwner{Kind: "ScaledObject", Namespace: "default", Name: "consumer"}, so.Spec.Triggers)
	assert.Len(t, failures, 1)

	var unmasked []string
	for _, s := range failures[0].Sensitive {
		unmasked = append(unmasked, s.Unmasked)
		assert.NotEqual(t, s.Unmasked, s.Masked)
	}
	assert.ElementsMatch(t, []string{"consumer", "kafka-auth", "kafka-secret"}, unmasked)
}

func kedaClientFor(t *testing.T, client *kubernetes.Client) *v1alpha1.KedaV1alpha1Client {
	t.Helper()
	kClient, err := v1alpha1.NewForConfig(client.GetConfig())
	assert.NoError(t, err)
	return kClient
}
