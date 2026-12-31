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
	"fmt"
	"sort"
	"time"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/util"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
)

const (
	// dnsNamespace and dnsServiceName are where kubeadm, EKS, GKE, AKS, k3s
	// and kind all expose cluster DNS, whether CoreDNS or kube-dns serves it.
	dnsNamespace   = "kube-system"
	dnsServiceName = "kube-dns"
	// dnsFallbackSelector is used when the Service has no selector of its own.
	dnsFallbackSelector = "k8s-app=kube-dns"
	// nodeLocalDNSSelector matches the NodeLocal DNSCache DaemonSet as the
	// upstream manifest and the managed offerings label it.
	nodeLocalDNSSelector = "k8s-app=node-local-dns"
	// dnsRestartThreshold is how many restarts of a DNS container are worth
	// reporting: every pod in the cluster depends on these, so a few is enough.
	dnsRestartThreshold = 3
	// recentRestartWindow bounds how long ago a container's last termination
	// may be for its restarts to count. RestartCount only grows over a pod's
	// life, so old restarts alone say nothing about the pod today.
	recentRestartWindow = time.Hour
)

// dnsReferenceMemoryLimit is the CoreDNS memory limit in the kubeadm addon
// manifest, a known-good baseline to point at when a lower limit OOMKills.
var dnsReferenceMemoryLimit = resource.MustParse("170Mi")

// DNSAnalyzer reports problems with the cluster DNS service. A DNS outage
// rarely looks like one from inside an application: it surfaces as "could not
// connect to database", EAI_AGAIN or "temporary failure in name resolution",
// so this analyzer looks at DNS directly.
//
// It always inspects kube-system, so it runs only when --namespace is unset or
// is kube-system.
type DNSAnalyzer struct{}

func (DNSAnalyzer) Analyze(a common.Analyzer) ([]common.Result, error) {
	kind := "DNS"

	AnalyzerErrorsMetric.DeletePartialMatch(map[string]string{
		"analyzer_name": kind,
	})

	if a.Namespace != "" && a.Namespace != dnsNamespace {
		return a.Results, nil
	}

	client := a.Client.GetClient()

	svc, err := client.CoreV1().Services(dnsNamespace).Get(a.Context, dnsServiceName, metav1.GetOptions{})
	if err != nil {
		// No kube-dns Service means the cluster runs DNS some other way;
		// there is nothing here this analyzer knows how to judge.
		if apierrors.IsNotFound(err) {
			return a.Results, nil
		}
		return nil, err
	}

	selector := dnsFallbackSelector
	if len(svc.Spec.Selector) > 0 {
		selector = labels.SelectorFromSet(svc.Spec.Selector).String()
	}

	pods, err := client.CoreV1().Pods(dnsNamespace).List(a.Context, metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		return nil, err
	}

	nodes, err := client.CoreV1().Nodes().List(a.Context, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	schedulableNodes := 0
	for _, node := range nodes.Items {
		if !node.Spec.Unschedulable {
			schedulableNodes++
		}
	}

	serviceKey := fmt.Sprintf("%s/%s", dnsNamespace, dnsServiceName)
	preAnalysis := map[string]common.PreAnalysis{}
	var serviceFailures []common.Failure
	degraded := false

	readyPods := 0
	readyNodes := map[string]struct{}{}
	for _, pod := range pods.Items {
		// An evicted or completed pod is a leftover: another pod has replaced it, and it never gets ready again.
		if pod.DeletionTimestamp != nil || pod.Status.Phase == v1.PodFailed || pod.Status.Phase == v1.PodSucceeded {
			continue
		}
		ready := dnsIsPodReady(pod)
		if ready {
			readyPods++
			if pod.Spec.NodeName != "" {
				readyNodes[pod.Spec.NodeName] = struct{}{}
			}
		}

		podFailures := dnsPodFailures(pod, ready)
		if len(podFailures) > 0 {
			degraded = true
			preAnalysis[fmt.Sprintf("%s/%s", pod.Namespace, pod.Name)] = common.PreAnalysis{
				Pod:            pod,
				FailureDetails: podFailures,
			}
		}
	}

	switch {
	case len(pods.Items) == 0:
		degraded = true
		serviceFailures = append(serviceFailures, common.Failure{
			Text: fmt.Sprintf("cluster DNS Service %s selects no pods (selector %s), so every DNS lookup in the cluster fails", serviceKey, selector),
		})
	case readyPods == 0:
		degraded = true
		serviceFailures = append(serviceFailures, common.Failure{
			Text: fmt.Sprintf("cluster DNS Service %s has none of its %d pods ready, so every DNS lookup in the cluster fails", serviceKey, len(pods.Items)),
		})
	case readyPods == 1 && schedulableNodes > 1:
		serviceFailures = append(serviceFailures, common.Failure{
			Text: fmt.Sprintf("cluster DNS Service %s has only 1 ready pod across %d schedulable nodes, so losing that pod or its node stops DNS for the whole cluster", serviceKey, schedulableNodes),
		})
	case len(readyNodes) == 1 && schedulableNodes > 1:
		node := dnsOnlyKey(readyNodes)
		serviceFailures = append(serviceFailures, common.Failure{
			Text: fmt.Sprintf("all %d ready pods of cluster DNS Service %s run on the same node %s, so losing that node stops DNS for the whole cluster", readyPods, serviceKey, node),
			Sensitive: []common.Sensitive{
				{Unmasked: node, Masked: util.MaskString(node)},
			},
		})
	}

	// When DNS is struggling but still partly serving, say whether there is a
	// node-local cache to absorb lookups: without one, every pod queries the
	// DNS pods directly and their trouble reaches applications as intermittent
	// lookup failures. A total outage is already reported above as such.
	if degraded && readyPods > 0 {
		caches, err := client.AppsV1().DaemonSets(metav1.NamespaceAll).List(a.Context, metav1.ListOptions{LabelSelector: nodeLocalDNSSelector})
		if err != nil {
			return nil, err
		}
		if len(caches.Items) == 0 {
			serviceFailures = append(serviceFailures, common.Failure{
				Text: "cluster DNS is degraded and no NodeLocal DNSCache DaemonSet was found, so every pod sends its lookups straight to the DNS pods; applications see this as intermittent EAI_AGAIN or 'temporary failure in name resolution' errors rather than as a DNS outage",
			})
		}
	}

	if len(serviceFailures) > 0 {
		preAnalysis[serviceKey] = common.PreAnalysis{FailureDetails: serviceFailures}
	}

	keys := make([]string, 0, len(preAnalysis))
	for key := range preAnalysis {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	for _, key := range keys {
		value := preAnalysis[key]
		result := common.Result{
			Kind:  kind,
			Name:  key,
			Error: value.FailureDetails,
		}
		if key != serviceKey {
			if parent, found := util.GetParent(a.Client, value.Pod.ObjectMeta); found {
				result.ParentObject = parent
			}
			AnalyzerErrorsMetric.WithLabelValues(kind, value.Pod.Name, value.Pod.Namespace).Set(float64(len(value.FailureDetails)))
		} else {
			AnalyzerErrorsMetric.WithLabelValues(kind, dnsServiceName, dnsNamespace).Set(float64(len(value.FailureDetails)))
		}
		a.Results = append(a.Results, result)
	}

	return a.Results, nil
}

// dnsPodFailures reports why one DNS pod is not serving reliably.
func dnsPodFailures(pod v1.Pod, ready bool) []common.Failure {
	var failures []common.Failure
	podSensitive := common.Sensitive{Unmasked: pod.Name, Masked: util.MaskString(pod.Name)}

	if !ready {
		failures = append(failures, common.Failure{
			Text:      fmt.Sprintf("DNS pod %s is not ready (phase %s), so it is not answering DNS queries", pod.Name, pod.Status.Phase),
			Sensitive: []common.Sensitive{podSensitive},
		})
	}

	limits := map[string]resource.Quantity{}
	for _, c := range pod.Spec.Containers {
		if mem, ok := c.Resources.Limits[v1.ResourceMemory]; ok {
			limits[c.Name] = mem
		}
	}

	for _, cs := range pod.Status.ContainerStatuses {
		if cs.RestartCount < dnsRestartThreshold || !restartsAreRecent(cs) {
			continue
		}
		last := cs.LastTerminationState.Terminated
		switch {
		case last != nil && last.Reason == "OOMKilled":
			text := fmt.Sprintf("DNS container %s in pod %s has restarted %d times and was last OOMKilled", cs.Name, pod.Name, cs.RestartCount)
			if limit, ok := limits[cs.Name]; ok {
				if limit.Cmp(dnsReferenceMemoryLimit) < 0 {
					text += fmt.Sprintf("; its memory limit of %s is too low, raise it to at least %s, the limit the kubeadm CoreDNS manifest uses", limit.String(), dnsReferenceMemoryLimit.String())
				} else {
					text += fmt.Sprintf("; its memory limit of %s is too low for the cluster's DNS load", limit.String())
				}
			}
			failures = append(failures, common.Failure{Text: text, Sensitive: []common.Sensitive{podSensitive}})
		case last != nil:
			failures = append(failures, common.Failure{
				Text:      fmt.Sprintf("DNS container %s in pod %s has restarted %d times, last exiting with code %d (%s); lookups fail while it restarts", cs.Name, pod.Name, cs.RestartCount, last.ExitCode, last.Reason),
				Sensitive: []common.Sensitive{podSensitive},
			})
		default:
			failures = append(failures, common.Failure{
				Text:      fmt.Sprintf("DNS container %s in pod %s has restarted %d times; lookups fail while it restarts", cs.Name, pod.Name, cs.RestartCount),
				Sensitive: []common.Sensitive{podSensitive},
			})
		}
	}

	return failures
}

// restartsAreRecent reports whether a container's restarts reflect a
// current problem: it is crash-looping now, or last terminated within
// recentRestartWindow.
func restartsAreRecent(cs v1.ContainerStatus) bool {
	if w := cs.State.Waiting; w != nil && w.Reason == "CrashLoopBackOff" {
		return true
	}
	if last := cs.LastTerminationState.Terminated; last != nil && !last.FinishedAt.IsZero() {
		return time.Since(last.FinishedAt.Time) <= recentRestartWindow
	}
	return false
}

func dnsIsPodReady(pod v1.Pod) bool {
	for _, cond := range pod.Status.Conditions {
		if cond.Type == v1.PodReady {
			return cond.Status == v1.ConditionTrue
		}
	}
	return false
}

func dnsOnlyKey(m map[string]struct{}) string {
	for k := range m {
		return k
	}
	return ""
}
