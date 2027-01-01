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

package util

import (
	"context"
	"encoding/base64"
	"fmt"
	"io/fs"
	"testing"
	"time"

	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	"github.com/stretchr/testify/require"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	v1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func TestFetchLatestEventScopesToObjectIdentity(t *testing.T) {
	clientset := fake.NewSimpleClientset(
		&v1.Event{
			ObjectMeta: metav1.ObjectMeta{Name: "job-event", Namespace: "default"},
			InvolvedObject: v1.ObjectReference{
				Kind:      "Job",
				Namespace: "default",
				Name:      "worker",
				UID:       types.UID("job-uid"),
			},
			Reason:        "BackoffLimitExceeded",
			LastTimestamp: metav1.NewTime(time.Unix(1, 0)),
		},
		&v1.Event{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-event", Namespace: "default"},
			InvolvedObject: v1.ObjectReference{
				Kind:      "Pod",
				Namespace: "default",
				Name:      "worker",
				UID:       types.UID("pod-uid"),
			},
			Reason:        "FailedMount",
			LastTimestamp: metav1.NewTime(time.Unix(2, 0)),
		},
		&v1.Event{
			ObjectMeta: metav1.ObjectMeta{Name: "stale-job-event", Namespace: "default"},
			InvolvedObject: v1.ObjectReference{
				Kind:      "Job",
				Namespace: "default",
				Name:      "worker",
				UID:       types.UID("old-job-uid"),
			},
			Reason:        "BackoffLimitExceeded",
			LastTimestamp: metav1.NewTime(time.Unix(3, 0)),
		},
	)
	kubeClient := &kubernetes.Client{Client: clientset}

	event, err := FetchLatestEvent(context.Background(), kubeClient, v1.ObjectReference{
		Kind:      "Job",
		Namespace: "default",
		Name:      "worker",
		UID:       types.UID("job-uid"),
	})

	require.NoError(t, err)
	require.NotNil(t, event)
	require.Equal(t, "job-event", event.Name)
	require.Len(t, clientset.Actions(), 1)
	listAction, ok := clientset.Actions()[0].(interface {
		GetListRestrictions() k8stesting.ListRestrictions
	})
	require.True(t, ok)
	require.Equal(t,
		"involvedObject.kind=Job,involvedObject.name=worker,involvedObject.uid=job-uid",
		listAction.GetListRestrictions().Fields.String(),
	)
}

func TestFetchLatestWarningEvent(t *testing.T) {
	pod := v1.ObjectReference{Kind: "Pod", Namespace: "default", Name: "web", UID: "current"}
	event := func(name, eventType string, second int64) *v1.Event {
		return &v1.Event{
			ObjectMeta:     metav1.ObjectMeta{Name: name, Namespace: pod.Namespace},
			InvolvedObject: pod,
			Type:           eventType,
			LastTimestamp:  metav1.NewTime(time.Unix(second, 0)),
		}
	}
	normal := event("scheduled", v1.EventTypeNormal, 3)
	stale := event("stale", v1.EventTypeWarning, 4)
	stale.InvolvedObject.UID = "previous"
	client := &kubernetes.Client{Client: fake.NewSimpleClientset(
		event("warning-1", v1.EventTypeWarning, 1),
		event("warning-2", v1.EventTypeWarning, 2),
		normal, stale,
	)}

	warning, err := FetchLatestWarningEvent(t.Context(), client, pod)
	require.NoError(t, err)
	require.NotNil(t, warning)
	require.Equal(t, "warning-2", warning.Name)

	latest, err := FetchLatestEvent(t.Context(), client, pod)
	require.NoError(t, err)
	require.NotNil(t, latest)
	require.Equal(t, "scheduled", latest.Name)

	client = &kubernetes.Client{Client: fake.NewSimpleClientset(normal, stale)}
	warning, err = FetchLatestWarningEvent(t.Context(), client, pod)
	require.NoError(t, err)
	require.Nil(t, warning)
}

func TestFetchLatestEventUsesEventTimeAndSeries(t *testing.T) {
	pod := v1.ObjectReference{Kind: "Pod", Namespace: "default", Name: "web"}
	legacy := &v1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: "legacy", Namespace: "default"},
		InvolvedObject: pod,
		Reason:         "Scheduled",
		FirstTimestamp: metav1.NewTime(time.Unix(100, 0)),
		LastTimestamp:  metav1.NewTime(time.Unix(100, 0)),
	}
	tests := []struct {
		name  string
		event *v1.Event
	}{
		{
			// Events written through the events.k8s.io API set only eventTime.
			name: "eventTime only",
			event: &v1.Event{
				ObjectMeta:     metav1.ObjectMeta{Name: "newer", Namespace: "default"},
				InvolvedObject: pod,
				Reason:         "FailedMount",
				EventTime:      metav1.NewMicroTime(time.Unix(200, 0)),
			},
		},
		{
			// A repeated events.k8s.io event keeps its first eventTime and records the latest occurrence in series.
			name: "series lastObservedTime",
			event: &v1.Event{
				ObjectMeta:     metav1.ObjectMeta{Name: "newer", Namespace: "default"},
				InvolvedObject: pod,
				Reason:         "FailedMount",
				EventTime:      metav1.NewMicroTime(time.Unix(50, 0)),
				Series:         &v1.EventSeries{Count: 3, LastObservedTime: metav1.NewMicroTime(time.Unix(200, 0))},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			kubeClient := &kubernetes.Client{Client: fake.NewSimpleClientset(legacy.DeepCopy(), tt.event)}

			event, err := FetchLatestEvent(context.Background(), kubeClient, pod)

			require.NoError(t, err)
			require.NotNil(t, event)
			require.Equal(t, "newer", event.Name)
		})
	}
}

func TestGetParent(t *testing.T) {
	ownerName := "test-name"
	namespace := "test"
	clientset := fake.NewSimpleClientset(
		&appsv1.ReplicaSet{
			ObjectMeta: metav1.ObjectMeta{
				Name:      ownerName,
				Namespace: namespace,
			},
		},
		&appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{
				Name:      ownerName,
				Namespace: namespace,
			},
		},
		&appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{
				Name:      ownerName,
				Namespace: namespace,
			},
		},
		&appsv1.DaemonSet{
			ObjectMeta: metav1.ObjectMeta{
				Name:      ownerName,
				Namespace: namespace,
			},
		},
		&batchv1.Job{
			ObjectMeta: metav1.ObjectMeta{
				Name:      ownerName,
				Namespace: namespace,
			},
		},
		&batchv1.CronJob{
			ObjectMeta: metav1.ObjectMeta{
				Name:      ownerName,
				Namespace: namespace,
			},
		},
		&networkingv1.Ingress{
			ObjectMeta: metav1.ObjectMeta{
				Name:      ownerName,
				Namespace: namespace,
			},
		},
		&admissionregistrationv1.MutatingWebhookConfiguration{
			ObjectMeta: metav1.ObjectMeta{
				Name: ownerName,
			},
		},
		&admissionregistrationv1.ValidatingWebhookConfiguration{
			ObjectMeta: metav1.ObjectMeta{
				Name: ownerName,
			},
		},
	)
	kubeClient := kubernetes.Client{
		Client: clientset,
	}

	tests := []struct {
		name           string
		kind           string
		expectedOutput string
	}{
		{
			kind:           "Unknown",
			expectedOutput: "",
		},
		{
			kind: "ReplicaSet",
		},
		{
			kind:           "ReplicaSet",
			name:           ownerName,
			expectedOutput: "ReplicaSet/test-name",
		},
		{
			kind: "Deployment",
		},
		{
			kind:           "Deployment",
			name:           ownerName,
			expectedOutput: "Deployment/test-name",
		},
		{
			kind: "StatefulSet",
		},
		{
			kind:           "StatefulSet",
			name:           ownerName,
			expectedOutput: "StatefulSet/test-name",
		},
		{
			kind: "DaemonSet",
		},
		{
			kind:           "DaemonSet",
			name:           ownerName,
			expectedOutput: "DaemonSet/test-name",
		},
		{
			kind: "Job",
		},
		{
			kind:           "Job",
			name:           ownerName,
			expectedOutput: "Job/test-name",
		},
		{
			kind: "CronJob",
		},
		{
			kind:           "CronJob",
			name:           ownerName,
			expectedOutput: "CronJob/test-name",
		},
		{
			kind: "Ingress",
		},
		{
			kind:           "Ingress",
			name:           ownerName,
			expectedOutput: "Ingress/test-name",
		},
		{
			kind: "MutatingWebhookConfiguration",
		},
		{
			kind:           "MutatingWebhookConfiguration",
			name:           ownerName,
			expectedOutput: "MutatingWebhook/test-name",
		},
		{
			kind: "ValidatingWebhookConfiguration",
		},
		{
			kind:           "ValidatingWebhookConfiguration",
			name:           ownerName,
			expectedOutput: "ValidatingWebhook/test-name",
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.kind, func(t *testing.T) {
			meta := metav1.ObjectMeta{
				Namespace: namespace,
				Name:      ownerName,
				OwnerReferences: []metav1.OwnerReference{
					{
						Kind: tt.kind,
						Name: tt.name,
					},
				},
			}
			output, ok := GetParent(&kubeClient, meta)
			if meta.OwnerReferences[0].Name != "" {
				require.Equal(t, true, ok)
			} else {
				require.Equal(t, false, ok)
			}
			require.Equal(t, tt.expectedOutput, output)
		})
	}
}

func TestGetParentStopsAtUnknownOwner(t *testing.T) {
	namespace := "test"
	clientset := fake.NewSimpleClientset(
		&appsv1.ReplicaSet{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "web-6d4b8",
				Namespace: namespace,
				OwnerReferences: []metav1.OwnerReference{
					{Kind: "Deployment", Name: "web"},
				},
			},
		},
		&appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "web",
				Namespace: namespace,
				OwnerReferences: []metav1.OwnerReference{
					{Kind: "WebApp", Name: "web"},
				},
			},
		},
		&appsv1.ReplicaSet{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "canary-7f9c2",
				Namespace: namespace,
				OwnerReferences: []metav1.OwnerReference{
					{Kind: "Rollout", Name: "canary"},
				},
			},
		},
		&appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "db",
				Namespace: namespace,
				OwnerReferences: []metav1.OwnerReference{
					{Kind: "PostgresCluster", Name: "db"},
				},
			},
		},
		&appsv1.DaemonSet{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "agent",
				Namespace: namespace,
				OwnerReferences: []metav1.OwnerReference{
					{Kind: "Agent", Name: "agent"},
				},
			},
		},
		&networkingv1.Ingress{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "web",
				Namespace: namespace,
				OwnerReferences: []metav1.OwnerReference{
					{Kind: "WebApp", Name: "web"},
				},
			},
		},
		&admissionregistrationv1.MutatingWebhookConfiguration{
			ObjectMeta: metav1.ObjectMeta{
				Name: "injector",
				OwnerReferences: []metav1.OwnerReference{
					{Kind: "Mesh", Name: "default"},
				},
			},
		},
		&admissionregistrationv1.ValidatingWebhookConfiguration{
			ObjectMeta: metav1.ObjectMeta{
				Name: "policy",
				OwnerReferences: []metav1.OwnerReference{
					{Kind: "Mesh", Name: "default"},
				},
			},
		},
	)
	kubeClient := kubernetes.Client{
		Client: clientset,
	}

	tests := []struct {
		name           string
		owner          metav1.OwnerReference
		expectedOutput string
	}{
		{
			name:           "deployment owned by a custom resource",
			owner:          metav1.OwnerReference{Kind: "ReplicaSet", Name: "web-6d4b8"},
			expectedOutput: "Deployment/web",
		},
		{
			name:           "replicaset owned by a custom resource",
			owner:          metav1.OwnerReference{Kind: "ReplicaSet", Name: "canary-7f9c2"},
			expectedOutput: "ReplicaSet/canary-7f9c2",
		},
		{
			name:           "statefulset owned by a custom resource",
			owner:          metav1.OwnerReference{Kind: "StatefulSet", Name: "db"},
			expectedOutput: "StatefulSet/db",
		},
		{
			name:           "daemonset owned by a custom resource",
			owner:          metav1.OwnerReference{Kind: "DaemonSet", Name: "agent"},
			expectedOutput: "DaemonSet/agent",
		},
		{
			name:           "ingress owned by a custom resource",
			owner:          metav1.OwnerReference{Kind: "Ingress", Name: "web"},
			expectedOutput: "Ingress/web",
		},
		{
			name:           "mutating webhook configuration owned by a custom resource",
			owner:          metav1.OwnerReference{Kind: "MutatingWebhookConfiguration", Name: "injector"},
			expectedOutput: "MutatingWebhook/injector",
		},
		{
			name:           "validating webhook configuration owned by a custom resource",
			owner:          metav1.OwnerReference{Kind: "ValidatingWebhookConfiguration", Name: "policy"},
			expectedOutput: "ValidatingWebhook/policy",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			meta := metav1.ObjectMeta{
				Namespace:       namespace,
				Name:            "pod",
				OwnerReferences: []metav1.OwnerReference{tt.owner},
			}
			output, ok := GetParent(&kubeClient, meta)
			require.True(t, ok)
			require.Equal(t, tt.expectedOutput, output)
		})
	}
}

func TestGetParentFollowsKnownOwners(t *testing.T) {
	namespace := "test"
	// Each object is owned by the next kind GetParent handles, so every kind
	// has to return the parent it resolved through its own owner.
	clientset := fake.NewSimpleClientset(
		&appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "app",
				Namespace: namespace,
				OwnerReferences: []metav1.OwnerReference{
					{Kind: "StatefulSet", Name: "app"},
				},
			},
		},
		&appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "app",
				Namespace: namespace,
				OwnerReferences: []metav1.OwnerReference{
					{Kind: "DaemonSet", Name: "app"},
				},
			},
		},
		&appsv1.DaemonSet{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "app",
				Namespace: namespace,
				OwnerReferences: []metav1.OwnerReference{
					{Kind: "Job", Name: "app"},
				},
			},
		},
		&batchv1.Job{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "app",
				Namespace: namespace,
				OwnerReferences: []metav1.OwnerReference{
					{Kind: "CronJob", Name: "app"},
				},
			},
		},
		&batchv1.CronJob{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "app",
				Namespace: namespace,
				OwnerReferences: []metav1.OwnerReference{
					{Kind: "Ingress", Name: "app"},
				},
			},
		},
		&networkingv1.Ingress{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "app",
				Namespace: namespace,
				OwnerReferences: []metav1.OwnerReference{
					{Kind: "MutatingWebhookConfiguration", Name: "app"},
				},
			},
		},
		&admissionregistrationv1.MutatingWebhookConfiguration{
			ObjectMeta: metav1.ObjectMeta{
				Name: "app",
				OwnerReferences: []metav1.OwnerReference{
					{Kind: "ValidatingWebhookConfiguration", Name: "app"},
				},
			},
		},
		&admissionregistrationv1.ValidatingWebhookConfiguration{
			ObjectMeta: metav1.ObjectMeta{
				Name: "app",
				OwnerReferences: []metav1.OwnerReference{
					{Kind: "ReplicaSet", Name: "app"},
				},
			},
		},
		&appsv1.ReplicaSet{
			ObjectMeta: metav1.ObjectMeta{
				Name: "app",
			},
		},
	)
	kubeClient := kubernetes.Client{
		Client: clientset,
	}

	for _, kind := range []string{
		"Deployment",
		"StatefulSet",
		"DaemonSet",
		"Job",
		"CronJob",
		"Ingress",
		"MutatingWebhookConfiguration",
		"ValidatingWebhookConfiguration",
	} {
		t.Run(kind, func(t *testing.T) {
			meta := metav1.ObjectMeta{
				Namespace:       namespace,
				Name:            "pod",
				OwnerReferences: []metav1.OwnerReference{{Kind: kind, Name: "app"}},
			}
			output, ok := GetParent(&kubeClient, meta)
			require.True(t, ok)
			require.Equal(t, "ReplicaSet/app", output)
		})
	}
}

func TestRemoveDuplicates(t *testing.T) {
	tests := []struct {
		name               string
		slice              []string
		expectedDuplicates []string
	}{
		{
			name:               "all empty",
			expectedDuplicates: []string{},
		},
		{
			name:               "all unique",
			slice:              []string{"temp", "value"},
			expectedDuplicates: []string{},
		},
		{
			name:               "slice not unique",
			slice:              []string{"temp", "mango", "mango"},
			expectedDuplicates: []string{"mango"},
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			_, duplicates := RemoveDuplicates(tt.slice)
			require.Equal(t, tt.expectedDuplicates, duplicates)
		})
	}
}

func TestSliceDiff(t *testing.T) {
	tests := []struct {
		name         string
		source       []string
		dest         []string
		expectedDiff []string
	}{
		{
			name: "all empty",
		},
		{
			name:         "non empty",
			source:       []string{"temp"},
			dest:         []string{"random"},
			expectedDiff: []string{"temp"},
		},
		{
			name:   "no diff",
			source: []string{"temp", "random"},
			dest:   []string{"random", "temp"},
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.expectedDiff, SliceDiff(tt.source, tt.dest))
		})
	}
}

func TestReplaceIfMatch(t *testing.T) {
	tests := []struct {
		text           string
		pattern        string
		replacement    string
		expectedOutput string
	}{
		{
			text:           "",
			expectedOutput: "",
		},
		{
			text:           "some value",
			pattern:        "new",
			replacement:    "latest",
			expectedOutput: "some value",
		},
		{
			text:           "new value",
			pattern:        "value",
			replacement:    "day",
			expectedOutput: "new day",
		},
		{
			// An empty pattern compiles to `(\b)`, which matches at every word
			// boundary and would rewrite the whole text.
			text:           "new value",
			pattern:        "",
			replacement:    "X",
			expectedOutput: "new value",
		},
		{
			// The pattern is a literal to redact, not a regex: "." must not
			// match an arbitrary character.
			text:           "abc",
			pattern:        "a.c",
			replacement:    "X",
			expectedOutput: "abc",
		},
		{
			text:           "a.c",
			pattern:        "a.c",
			replacement:    "X",
			expectedOutput: "X",
		},
		{
			// Node names are routinely FQDNs; the dots must be literal.
			text:           "node ip-10-0-1-2.ec2.internal is NotReady",
			pattern:        "ip-10-0-1-2.ec2.internal",
			replacement:    "MASKED",
			expectedOutput: "node MASKED is NotReady",
		},
		{
			// An unescaped "[" is an invalid regex and would panic MustCompile.
			text:           "a[b value",
			pattern:        "a[b",
			replacement:    "X",
			expectedOutput: "X value",
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.text, func(t *testing.T) {
			require.Equal(t, tt.expectedOutput, ReplaceIfMatch(tt.text, tt.pattern, tt.replacement))
		})
	}
}

func TestGetCacheKey(t *testing.T) {
	tests := []struct {
		name           string
		provider       string
		model          string
		language       string
		sEnc           string
		expectedOutput string
	}{
		{
			name:           "empty",
			expectedOutput: "cb3f91d54eee30e53e35b2b99905f70f169ed549fd78909d3dac2defc9ed8d3b",
		},
		{
			name:           "no model",
			provider:       "provider",
			language:       "english",
			sEnc:           "encoding",
			expectedOutput: "7199e40af698e974ea8cfda8522e90d6663f80d4dda74eb2dbfa7898711ce727",
		},
		{
			name:           "with model",
			provider:       "provider",
			model:          "gpt-4o",
			language:       "english",
			sEnc:           "encoding",
			expectedOutput: "2e5b3bd7e8df4e07000c396055d46c1730da09dbf25ba1abccd2303f83628840",
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.expectedOutput, GetCacheKey(tt.provider, tt.model, tt.language, tt.sEnc))
		})
	}
}

func TestGetCacheKeyDependsOnModel(t *testing.T) {
	require.NotEqual(t,
		GetCacheKey("openai", "gpt-4o", "english", "same input"),
		GetCacheKey("openai", "gpt-4o-mini", "english", "same input"))
}

func TestGetPodListByLabels(t *testing.T) {
	namespace1 := "test1"
	namespace2 := "test2"
	clientset := fake.NewSimpleClientset(
		&v1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "Pod1",
				Namespace: namespace1,
				Labels: map[string]string{
					"Name":      "Pod1",
					"Namespace": namespace1,
				},
			},
		},
		&v1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "Pod2",
				Namespace: namespace2,
				Labels: map[string]string{
					"Name":      "Pod2",
					"Namespace": namespace2,
				},
			},
		},
		&v1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "Pod3",
				Namespace: namespace1,
				Labels: map[string]string{
					"Name":      "Pod3",
					"Namespace": namespace1,
				},
			},
		},
		&v1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "Pod4",
				Namespace: namespace2,
				Labels: map[string]string{
					"Name":      "Pod4",
					"Namespace": namespace2,
				},
			},
		},
	)

	tests := []struct {
		name        string
		namespace   string
		labels      map[string]string
		expectedLen int
		expectedErr string
	}{
		{
			name:      "Name is Pod1",
			namespace: namespace1,
			labels: map[string]string{
				"Name": "Pod1",
			},
			expectedLen: 1,
		},
		{
			name:      "Name is Pod2 in namespace1",
			namespace: namespace1,
			labels: map[string]string{
				"Name": "Pod2",
			},
			expectedLen: 0,
		},
		{
			name:      "Name is Pod2 in namespace 2",
			namespace: namespace2,
			labels: map[string]string{
				"Name": "Pod2",
			},
			expectedLen: 1,
		},
		{
			name:      "All pods with namespace2 label in namespace1",
			namespace: namespace1,
			labels: map[string]string{
				"Namespace": namespace2,
			},
			expectedLen: 0,
		},
		{
			name:      "All pods with namespace2 label in namespace2",
			namespace: namespace2,
			labels: map[string]string{
				"Namespace": namespace2,
			},
			expectedLen: 2,
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			pl, err := GetPodListByLabels(clientset, tt.namespace, tt.labels)
			if tt.expectedErr == "" {
				require.NoError(t, err)
				require.Equal(t, tt.expectedLen, len(pl.Items))
			} else {
				require.ErrorContains(t, err, tt.expectedErr)
				require.Nil(t, pl)
			}
		})
	}
}

func TestFileExists(t *testing.T) {
	tests := []struct {
		filePath  string
		isPresent bool
		err       string
	}{
		{
			filePath:  "",
			isPresent: false,
		},
		{
			filePath:  "./util.go",
			isPresent: true,
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.filePath, func(t *testing.T) {
			isPresent, err := FileExists(tt.filePath)
			if tt.err == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tt.err)
			}
			require.Equal(t, tt.isPresent, isPresent)
		})
	}
}

func TestEnsureDirExists(t *testing.T) {
	t.Run("empty dir", func(t *testing.T) {
		// An empty name cannot be turned into a directory. Assert the failure
		// itself rather than the surrounding wording: mkdir says "no such file
		// or directory" on Unix and "The system cannot find the path specified."
		// on Windows, so matching on the text only ever passed on one platform.
		err := EnsureDirExists("")
		require.Error(t, err)
		require.ErrorIs(t, err, fs.ErrNotExist, "an empty name reports a missing path on every platform")
	})

	t.Run("./", func(t *testing.T) {
		require.NoError(t, EnsureDirExists("./"))
	})
}

func TestMapToString(t *testing.T) {
	tests := []struct {
		name   string
		m      map[string]string
		output string
	}{
		{
			name: "empty map",
			m:    map[string]string{},
		},
		{
			name: "non-empty map",
			m: map[string]string{
				"key": "value",
			},
			output: "key=value",
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.output, MapToString(tt.m))
		})
	}
}

func TestLabelsIncludeAny(t *testing.T) {
	tests := []struct {
		name string
		m    map[string]string
		p    map[string]string
		ok   bool
	}{
		{
			name: "empty map",
			m:    map[string]string{},
			p:    map[string]string{},
			ok:   false,
		},
		{
			name: "non-empty map",
			m: map[string]string{
				"key": "value",
			},
			p: map[string]string{
				"key": "value",
			},
			ok: true,
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.ok, LabelsIncludeAny(tt.p, tt.m))
		})
	}
}

func TestMaskString(t *testing.T) {
	input := "mysecret"
	masked := MaskString(input)
	// decode base64 to compare properties
	decoded, err := base64.StdEncoding.DecodeString(masked)
	require.NoError(t, err)
	require.Len(t, decoded, len(input))
	// ensure it is not equal to input
	require.NotEqual(t, input, string(decoded))
	// ensure all runes are from anonymizePattern
	allowed := make(map[rune]struct{})
	for _, r := range anonymizePattern {
		allowed[r] = struct{}{}
	}
	for _, r := range string(decoded) {
		_, ok := allowed[r]
		require.True(t, ok, "unexpected rune: %q", r)
	}
}

func TestNewHeaders(t *testing.T) {
	input := []string{
		"X-Test: foo",
		"X-Test: bar",
		"Content-Type: application/json",
		"InvalidHeader", // should be ignored
	}
	hs := NewHeaders(input)
	// flatten to a map for easier assertions
	got := map[string][]string{}
	for _, h := range hs {
		for k, v := range h {
			got[k] = append(got[k], v...)
		}
	}
	// expected values
	require.Contains(t, got, "X-Test")
	require.Contains(t, got, "Content-Type")
	// order of values is not guaranteed
	require.ElementsMatch(t, []string{"foo", "bar"}, got["X-Test"])
	require.ElementsMatch(t, []string{"application/json"}, got["Content-Type"])
}

func TestLabelStrToSelector(t *testing.T) {
	// empty case returns nil
	sel, err := LabelStrToSelector("")
	require.NoError(t, err)
	require.Nil(t, sel)

	sel, err = LabelStrToSelector("key=value,foo=bar")
	require.NoError(t, err)
	require.NotNil(t, sel)

	// matches exact set
	m := map[string]string{"key": "value", "foo": "bar"}
	require.True(t, sel.Matches(labels.Set(m)))

	// does not match different values
	m2 := map[string]string{"key": "other", "foo": "bar"}
	require.False(t, sel.Matches(labels.Set(m2)))
}

func TestLabelStrToSelectorOperators(t *testing.T) {
	web := labels.Set{"app": "web", "tier": "frontend"}
	db := labels.Set{"app": "db"}

	tests := []struct {
		selector string
		matchWeb bool
		matchDB  bool
	}{
		{selector: "app==web", matchWeb: true, matchDB: false},
		{selector: "app!=web", matchWeb: false, matchDB: true},
		{selector: "app = web", matchWeb: true, matchDB: false},
		{selector: "app in (web,api)", matchWeb: true, matchDB: false},
		{selector: "app notin (web)", matchWeb: false, matchDB: true},
		{selector: "tier", matchWeb: true, matchDB: false},
		{selector: "!tier", matchWeb: false, matchDB: true},
	}
	for _, tt := range tests {
		t.Run(tt.selector, func(t *testing.T) {
			sel, err := LabelStrToSelector(tt.selector)
			require.NoError(t, err)
			require.Equal(t, tt.matchWeb, sel.Matches(web))
			require.Equal(t, tt.matchDB, sel.Matches(db))
		})
	}

	_, err := LabelStrToSelector("app in (web")
	require.Error(t, err)
}

func TestCaptureOutput(t *testing.T) {
	out := CaptureOutput(func() {
		fmt.Print("hello world")
	})
	require.Equal(t, "hello world", out)
}

func TestContains(t *testing.T) {
	require.True(t, Contains("abcdef", "bcd"))
	require.False(t, Contains("abcdef", "xyz"))
}
