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
	"errors"
	"testing"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func waitingClaim(name, namespace string, owners ...metav1.OwnerReference) []runtime.Object {
	pvc := &v1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, UID: types.UID(name + "-uid"), OwnerReferences: owners},
		Status:     v1.PersistentVolumeClaimStatus{Phase: v1.ClaimPending},
	}
	evt := &v1.Event{
		ObjectMeta: metav1.ObjectMeta{Name: name + "-wait", Namespace: namespace},
		InvolvedObject: v1.ObjectReference{
			Kind: "PersistentVolumeClaim", Namespace: namespace, Name: name, UID: pvc.UID,
		},
		Type:          v1.EventTypeNormal,
		Reason:        "WaitForFirstConsumer",
		Message:       "waiting for first consumer to be created before binding",
		LastTimestamp: metav1.Unix(1, 0),
	}
	return []runtime.Object{pvc, evt}
}

func podWith(name, namespace, node string, phase v1.PodPhase, volumes ...v1.Volume) *v1.Pod {
	return &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, UID: types.UID(name + "-uid")},
		Spec:       v1.PodSpec{NodeName: node, Volumes: volumes},
		Status:     v1.PodStatus{Phase: phase},
	}
}

func claimVolume(claim string) v1.Volume {
	return v1.Volume{Name: "data", VolumeSource: v1.VolumeSource{
		PersistentVolumeClaim: &v1.PersistentVolumeClaimVolumeSource{ClaimName: claim},
	}}
}

func ephemeralVolume(name string) v1.Volume {
	return v1.Volume{Name: name, VolumeSource: v1.VolumeSource{Ephemeral: &v1.EphemeralVolumeSource{}}}
}

func ownedBy(pod string) metav1.OwnerReference {
	return metav1.OwnerReference{Kind: "Pod", Name: pod, UID: types.UID(pod + "-uid")}
}

func failureTexts(results []common.Result) []string {
	var got []string
	for _, result := range results {
		for _, failure := range result.Error {
			got = append(got, failure.Text)
		}
	}
	return got
}

func TestPendingClaimWithAScheduledConsumer(t *testing.T) {
	const pvcText = "PersistentVolumeClaim data is still Pending although pod web, already assigned to a node, mounts it: a claim with volumeBindingMode WaitForFirstConsumer is only provisioned for a pod that the scheduler places"
	const storageText = "PersistentVolumeClaim data is in Pending state"

	tests := []struct {
		name    string
		objects []runtime.Object
		report  bool
	}{
		{
			name:    "a pending pod with a node mounts the claim",
			objects: append(waitingClaim("data", "default"), podWith("web", "default", "node-1", v1.PodPending, claimVolume("data"))),
			report:  true,
		},
		{
			name:    "no pod mounts the claim",
			objects: waitingClaim("data", "default"),
		},
		{
			name:    "the pod has no node yet, the scheduler will place it",
			objects: append(waitingClaim("data", "default"), podWith("web", "default", "", v1.PodPending, claimVolume("data"))),
		},
		{
			name:    "the pod has finished",
			objects: append(waitingClaim("data", "default"), podWith("web", "default", "node-1", v1.PodSucceeded, claimVolume("data"))),
		},
		{
			name:    "the pod is in another namespace",
			objects: append(waitingClaim("data", "default"), podWith("web", "other", "node-1", v1.PodPending, claimVolume("data"))),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := common.Analyzer{
				Client:    &kubernetes.Client{Client: fake.NewSimpleClientset(tt.objects...)},
				Context:   context.Background(),
				Namespace: "default",
			}
			pvcResults, err := PvcAnalyzer{}.Analyze(a)
			require.NoError(t, err)
			storageResults, err := StorageAnalyzer{}.Analyze(a)
			require.NoError(t, err)
			if !tt.report {
				require.Empty(t, failureTexts(pvcResults))
				require.Empty(t, failureTexts(storageResults))
				return
			}
			require.Equal(t, []string{pvcText}, failureTexts(pvcResults))
			require.Equal(t, []common.Sensitive{
				{Unmasked: "data", Masked: pvcResults[0].Error[0].Sensitive[0].Masked},
				{Unmasked: "web", Masked: pvcResults[0].Error[0].Sensitive[1].Masked},
			}, pvcResults[0].Error[0].Sensitive)
			require.NotEqual(t, "data", pvcResults[0].Error[0].Sensitive[0].Masked)
			require.Equal(t, []string{storageText}, failureTexts(storageResults))
		})
	}
}

func TestPendingClaimOfAnEphemeralVolume(t *testing.T) {
	// the claim of volume "data" of pod "web" is called "web-data" and is owned by the pod
	objects := append(waitingClaim("web-data", "default", ownedBy("web")), podWith("web", "default", "node-1", v1.PodPending, ephemeralVolume("data")))
	a := common.Analyzer{
		Client:    &kubernetes.Client{Client: fake.NewSimpleClientset(objects...)},
		Context:   context.Background(),
		Namespace: "default",
	}
	results, err := PvcAnalyzer{}.Analyze(a)
	require.NoError(t, err)
	require.Len(t, failureTexts(results), 1)
	results, err = StorageAnalyzer{}.Analyze(a)
	require.NoError(t, err)
	require.Equal(t, []string{"PersistentVolumeClaim web-data is in Pending state"}, failureTexts(results))

	// the same name, but left over from an earlier pod called web: the new pod does not use it
	older := append(waitingClaim("web-data", "default", metav1.OwnerReference{Kind: "Pod", Name: "web", UID: "older-web-uid"}),
		podWith("web", "default", "node-1", v1.PodPending, ephemeralVolume("data")))
	a.Client = &kubernetes.Client{Client: fake.NewSimpleClientset(older...)}
	results, err = PvcAnalyzer{}.Analyze(a)
	require.NoError(t, err)
	require.Empty(t, failureTexts(results))

	// the same name, but owned by nobody: a claim of its own that the pod does not use
	notOwned := append(waitingClaim("web-data", "default"), podWith("web", "default", "node-1", v1.PodPending, ephemeralVolume("data")))
	a.Client = &kubernetes.Client{Client: fake.NewSimpleClientset(notOwned...)}
	results, err = PvcAnalyzer{}.Analyze(a)
	require.NoError(t, err)
	require.Empty(t, failureTexts(results))
}

func TestPendingClaimPodsListedOnceAndOnlyWhenNeeded(t *testing.T) {
	podLists := func(client *fake.Clientset) int {
		n := 0
		for _, action := range client.Actions() {
			if action.GetVerb() == "list" && action.GetResource().Resource == "pods" {
				n++
			}
		}
		return n
	}
	lost := &v1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "gone", Namespace: "default"},
		Spec:       v1.PersistentVolumeClaimSpec{VolumeName: "pv-gone"},
		Status:     v1.PersistentVolumeClaimStatus{Phase: v1.ClaimLost},
	}

	client := fake.NewSimpleClientset(lost)
	_, err := PvcAnalyzer{}.Analyze(common.Analyzer{Client: &kubernetes.Client{Client: client}, Context: context.Background(), Namespace: "default"})
	require.NoError(t, err)
	require.Zero(t, podLists(client), "no claim waits for its first pod")

	objects := append(waitingClaim("one", "default"), waitingClaim("two", "default")...)
	client = fake.NewSimpleClientset(objects...)
	_, err = PvcAnalyzer{}.Analyze(common.Analyzer{Client: &kubernetes.Client{Client: client}, Context: context.Background(), Namespace: "default"})
	require.NoError(t, err)
	require.Equal(t, 1, podLists(client), "two waiting claims in one namespace")
}

func TestPendingClaimFilterIsNotAppliedToItsPod(t *testing.T) {
	objects := append(waitingClaim("data", "default"), podWith("web", "default", "node-1", v1.PodPending, claimVolume("data")))
	objects[0].(*v1.PersistentVolumeClaim).Labels = map[string]string{"app": "db"}
	client := fake.NewSimpleClientset(objects...)
	a := common.Analyzer{
		Client:        &kubernetes.Client{Client: client},
		Context:       context.Background(),
		Namespace:     "default",
		LabelSelector: "app=db",
		ResourceName:  "data",
	}

	results, err := PvcAnalyzer{}.Analyze(a)
	require.NoError(t, err)
	require.Len(t, failureTexts(results), 1, "the pod has no such label")
	results, err = StorageAnalyzer{}.Analyze(a)
	require.NoError(t, err)
	require.Equal(t, []string{"PersistentVolumeClaim data is in Pending state"}, failureTexts(results))

	// the fake client ignores field selectors, so look at what was asked for
	for _, action := range client.Actions() {
		if list, ok := action.(k8stesting.ListAction); ok && action.GetResource().Resource == "pods" {
			require.True(t, list.GetListRestrictions().Fields.Empty(), "the claim's name is not the pod's name")
		}
	}
}

func TestPendingClaimFailedPodListHidesNothingElse(t *testing.T) {
	lost := &v1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "gone", Namespace: "default"},
		Spec:       v1.PersistentVolumeClaimSpec{VolumeName: "pv-gone"},
		Status:     v1.PersistentVolumeClaimStatus{Phase: v1.ClaimLost},
	}
	objects := append(waitingClaim("data", "default"), lost, podWith("web", "default", "node-1", v1.PodPending, claimVolume("data")))
	client := fake.NewSimpleClientset(objects...)
	client.PrependReactor("list", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("forbidden")
	})
	a := common.Analyzer{Client: &kubernetes.Client{Client: client}, Context: context.Background(), Namespace: "default"}

	results, err := PvcAnalyzer{}.Analyze(a)
	require.NoError(t, err)
	require.Equal(t, []string{"PersistentVolumeClaim gone is in Lost state: its PersistentVolume pv-gone no longer exists or is bound to another claim"}, failureTexts(results))

	results, err = StorageAnalyzer{}.Analyze(a)
	require.NoError(t, err)
	require.Contains(t, failureTexts(results), "PersistentVolumeClaim gone is in Lost state")
	require.NotContains(t, failureTexts(results), "PersistentVolumeClaim data is in Pending state")
}
