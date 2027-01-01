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
	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// waitingConsumers finds the pod that a Pending claim with volumeBindingMode
// WaitForFirstConsumer is stuck on. The scheduler provisions such a claim for
// the node it picks, so a pod that already has spec.nodeName (set by hand or
// by another controller) and still waits for the claim never gets it. The
// pods of a namespace are listed once, and only when such a claim is found.
type waitingConsumers struct {
	a    common.Analyzer
	pods map[string][]v1.Pod
}

func newWaitingConsumers(a common.Analyzer) *waitingConsumers {
	return &waitingConsumers{a: a, pods: map[string][]v1.Pod{}}
}

// podFor returns a Pending pod with a node that mounts the claim, or nil. A
// failed pod list counts as no pod, so the analyzer still reports the rest.
func (w *waitingConsumers) podFor(pvc v1.PersistentVolumeClaim) *v1.Pod {
	pods, listed := w.pods[pvc.Namespace]
	if !listed {
		// not a.ListOptions(): the user's label and name filters are about the claim, not its pod
		list, err := w.a.Client.GetClient().CoreV1().Pods(pvc.Namespace).List(w.a.Context, metav1.ListOptions{})
		if err == nil {
			pods = list.Items
		}
		w.pods[pvc.Namespace] = pods
	}
	for i := range pods {
		pod := &pods[i]
		if pod.Spec.NodeName == "" || pod.Status.Phase != v1.PodPending {
			continue
		}
		if mountsClaim(pod, pvc) {
			return pod
		}
	}
	return nil
}

func mountsClaim(pod *v1.Pod, pvc v1.PersistentVolumeClaim) bool {
	for _, vol := range pod.Spec.Volumes {
		if vol.PersistentVolumeClaim != nil && vol.PersistentVolumeClaim.ClaimName == pvc.Name {
			return true
		}
		// a generic ephemeral volume makes a claim named <pod>-<volume>, owned by the pod
		if vol.Ephemeral != nil && pvc.Name == pod.Name+"-"+vol.Name {
			for _, owner := range pvc.OwnerReferences {
				if owner.Kind == "Pod" && owner.UID == pod.UID {
					return true
				}
			}
		}
	}
	return false
}
