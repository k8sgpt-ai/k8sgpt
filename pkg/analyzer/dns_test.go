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
	"strings"
	"testing"
	"time"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
)

func dnsService() *v1.Service {
	return &v1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "kube-dns", Namespace: "kube-system"},
		Spec:       v1.ServiceSpec{Selector: map[string]string{"k8s-app": "kube-dns"}},
	}
}

func dnsNode(name string) *v1.Node {
	return &v1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}}
}

type dnsPodOpt func(*v1.Pod)

func dnsPod(name, node string, ready bool, opts ...dnsPodOpt) *v1.Pod {
	status := v1.ConditionFalse
	phase := v1.PodPending
	if ready {
		status = v1.ConditionTrue
		phase = v1.PodRunning
	}
	pod := &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: "kube-system",
			Labels:    map[string]string{"k8s-app": "kube-dns"},
		},
		Spec: v1.PodSpec{
			NodeName:   node,
			Containers: []v1.Container{{Name: "coredns"}},
		},
		Status: v1.PodStatus{
			Phase:      phase,
			Conditions: []v1.PodCondition{{Type: v1.PodReady, Status: status}},
		},
	}
	for _, opt := range opts {
		opt(pod)
	}
	return pod
}

func withRestarts(n int32, reason string, exitCode int32) dnsPodOpt {
	return func(p *v1.Pod) {
		cs := v1.ContainerStatus{Name: "coredns", RestartCount: n}
		if reason != "" {
			cs.LastTerminationState = v1.ContainerState{
				Terminated: &v1.ContainerStateTerminated{
					Reason:     reason,
					ExitCode:   exitCode,
					FinishedAt: metav1.NewTime(time.Now().Add(-5 * time.Minute)),
				},
			}
		}
		p.Status.ContainerStatuses = []v1.ContainerStatus{cs}
	}
}

// withLastTerminationAt moves the container's last termination to a given age.
func withLastTerminationAt(age time.Duration) dnsPodOpt {
	return func(p *v1.Pod) {
		p.Status.ContainerStatuses[0].LastTerminationState.Terminated.FinishedAt = metav1.NewTime(time.Now().Add(-age))
	}
}

func withCrashLoopBackOff() dnsPodOpt {
	return func(p *v1.Pod) {
		p.Status.ContainerStatuses[0].State = v1.ContainerState{
			Waiting: &v1.ContainerStateWaiting{Reason: "CrashLoopBackOff"},
		}
	}
}

func withMemoryLimit(limit string) dnsPodOpt {
	return func(p *v1.Pod) {
		p.Spec.Containers[0].Resources.Limits = v1.ResourceList{v1.ResourceMemory: resource.MustParse(limit)}
	}
}

func nodeLocalDNS() *appsv1.DaemonSet {
	return &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "node-local-dns",
			Namespace: "kube-system",
			Labels:    map[string]string{"k8s-app": "node-local-dns"},
		},
	}
}

func runDNSAnalyzer(t *testing.T, namespace string, objects ...runtime.Object) map[string][]string {
	t.Helper()
	results, err := DNSAnalyzer{}.Analyze(common.Analyzer{
		Client:    &kubernetes.Client{Client: fake.NewSimpleClientset(objects...)},
		Context:   context.Background(),
		Namespace: namespace,
	})
	require.NoError(t, err)

	byName := map[string][]string{}
	for _, r := range results {
		require.Equal(t, "DNS", r.Kind)
		for _, f := range r.Error {
			byName[r.Name] = append(byName[r.Name], f.Text)
		}
	}
	return byName
}

func requireContains(t *testing.T, texts []string, substr string) {
	t.Helper()
	for _, text := range texts {
		if strings.Contains(text, substr) {
			return
		}
	}
	t.Fatalf("no failure contains %q in %q", substr, texts)
}

const svcKey = "kube-system/kube-dns"

func TestDNSAnalyzerHealthy(t *testing.T) {
	got := runDNSAnalyzer(t, "",
		dnsService(), dnsNode("n1"), dnsNode("n2"),
		dnsPod("coredns-a", "n1", true), dnsPod("coredns-b", "n2", true),
	)
	require.Empty(t, got)
}

func TestDNSAnalyzerNoService(t *testing.T) {
	got := runDNSAnalyzer(t, "", dnsNode("n1"), dnsPod("coredns-a", "n1", false))
	require.Empty(t, got)
}

func TestDNSAnalyzerOtherNamespaceSkipped(t *testing.T) {
	got := runDNSAnalyzer(t, "default", dnsService(), dnsNode("n1"))
	require.Empty(t, got)
}

func TestDNSAnalyzerKubeSystemNamespaceRuns(t *testing.T) {
	got := runDNSAnalyzer(t, "kube-system", dnsService(), dnsNode("n1"))
	requireContains(t, got[svcKey], "selects no pods")
}

func TestDNSAnalyzerNoPods(t *testing.T) {
	got := runDNSAnalyzer(t, "", dnsService(), dnsNode("n1"))
	require.Len(t, got[svcKey], 1)
	requireContains(t, got[svcKey], "selects no pods (selector k8s-app=kube-dns)")
}

func TestDNSAnalyzerUsesServiceSelector(t *testing.T) {
	svc := dnsService()
	svc.Spec.Selector = map[string]string{"app": "custom-dns"}
	// The pod carries the conventional label but not the Service's selector,
	// so the Service routes to nothing.
	got := runDNSAnalyzer(t, "", svc, dnsNode("n1"), dnsPod("coredns-a", "n1", true))
	requireContains(t, got[svcKey], "selects no pods (selector app=custom-dns)")
}

func TestDNSAnalyzerNoReadyPods(t *testing.T) {
	got := runDNSAnalyzer(t, "",
		dnsService(), dnsNode("n1"), dnsNode("n2"),
		dnsPod("coredns-a", "n1", false), dnsPod("coredns-b", "n2", false),
	)
	// A total outage is not "intermittent", so no cache hint.
	require.Len(t, got[svcKey], 1)
	requireContains(t, got[svcKey], "none of its 2 pods ready")
	requireContains(t, got["kube-system/coredns-a"], "is not ready (phase Pending)")
	requireContains(t, got["kube-system/coredns-b"], "is not ready (phase Pending)")
}

func TestDNSAnalyzerNodeLocalCachePresent(t *testing.T) {
	got := runDNSAnalyzer(t, "",
		dnsService(), nodeLocalDNS(), dnsNode("n1"), dnsNode("n2"),
		dnsPod("coredns-a", "n1", false), dnsPod("coredns-b", "n2", true),
	)
	requireContains(t, got["kube-system/coredns-a"], "is not ready")
	require.Len(t, got[svcKey], 1)
	for _, text := range got[svcKey] {
		require.NotContains(t, text, "NodeLocal")
	}
}

func TestDNSAnalyzerPartialOutageWithoutCache(t *testing.T) {
	got := runDNSAnalyzer(t, "",
		dnsService(), dnsNode("n1"), dnsNode("n2"),
		dnsPod("coredns-a", "n1", false), dnsPod("coredns-b", "n2", true),
	)
	requireContains(t, got["kube-system/coredns-a"], "is not ready")
	requireContains(t, got[svcKey], "only 1 ready pod across 2 schedulable nodes")
	requireContains(t, got[svcKey], "no NodeLocal DNSCache")
}

func TestDNSAnalyzerSingleReadyReplica(t *testing.T) {
	got := runDNSAnalyzer(t, "",
		dnsService(), dnsNode("n1"), dnsNode("n2"), dnsNode("n3"),
		dnsPod("coredns-a", "n1", true),
	)
	require.Len(t, got, 1)
	requireContains(t, got[svcKey], "only 1 ready pod across 3 schedulable nodes")
	// A spread problem alone is not degradation, so no cache hint.
	for _, text := range got[svcKey] {
		require.NotContains(t, text, "NodeLocal")
	}
}

func TestDNSAnalyzerSingleNodeClusterNotFlagged(t *testing.T) {
	got := runDNSAnalyzer(t, "", dnsService(), dnsNode("n1"), dnsPod("coredns-a", "n1", true))
	require.Empty(t, got)
}

func TestDNSAnalyzerUnschedulableNodesIgnored(t *testing.T) {
	cordoned := dnsNode("n2")
	cordoned.Spec.Unschedulable = true
	got := runDNSAnalyzer(t, "", dnsService(), dnsNode("n1"), cordoned, dnsPod("coredns-a", "n1", true))
	require.Empty(t, got)
}

func TestDNSAnalyzerAllReplicasOnOneNode(t *testing.T) {
	got := runDNSAnalyzer(t, "",
		dnsService(), dnsNode("n1"), dnsNode("n2"),
		dnsPod("coredns-a", "n1", true), dnsPod("coredns-b", "n1", true),
	)
	requireContains(t, got[svcKey], "all 2 ready pods of cluster DNS Service kube-system/kube-dns run on the same node n1")
}

func TestDNSAnalyzerOOMKilled(t *testing.T) {
	got := runDNSAnalyzer(t, "",
		dnsService(), dnsNode("n1"), dnsNode("n2"),
		dnsPod("coredns-a", "n1", true, withRestarts(7, "OOMKilled", 137), withMemoryLimit("64Mi")),
		dnsPod("coredns-b", "n2", true),
	)
	requireContains(t, got["kube-system/coredns-a"], "restarted 7 times and was last OOMKilled; its memory limit of 64Mi is too low, raise it to at least 170Mi, the limit the kubeadm CoreDNS manifest uses")
	requireContains(t, got[svcKey], "no NodeLocal DNSCache")
}

func TestDNSAnalyzerOOMKilledAboveReference(t *testing.T) {
	got := runDNSAnalyzer(t, "",
		dnsService(), dnsNode("n1"), dnsNode("n2"),
		dnsPod("coredns-a", "n1", true, withRestarts(3, "OOMKilled", 137), withMemoryLimit("512Mi")),
		dnsPod("coredns-b", "n2", true),
	)
	requireContains(t, got["kube-system/coredns-a"], "its memory limit of 512Mi is too low for the cluster's DNS load")
	for _, text := range got["kube-system/coredns-a"] {
		require.NotContains(t, text, "kubeadm")
	}
}

func TestDNSAnalyzerOOMKilledNoLimit(t *testing.T) {
	got := runDNSAnalyzer(t, "",
		dnsService(), dnsNode("n1"), dnsNode("n2"),
		dnsPod("coredns-a", "n1", true, withRestarts(3, "OOMKilled", 137)),
		dnsPod("coredns-b", "n2", true),
	)
	requireContains(t, got["kube-system/coredns-a"], "has restarted 3 times and was last OOMKilled")
	for _, text := range got["kube-system/coredns-a"] {
		require.NotContains(t, text, "memory limit")
	}
}

func TestDNSAnalyzerCrashRestarts(t *testing.T) {
	got := runDNSAnalyzer(t, "",
		dnsService(), dnsNode("n1"), dnsNode("n2"),
		dnsPod("coredns-a", "n1", true, withRestarts(4, "Error", 1)),
		dnsPod("coredns-b", "n2", true),
	)
	requireContains(t, got["kube-system/coredns-a"], "restarted 4 times, last exiting with code 1 (Error)")
}

func TestDNSAnalyzerFewRestartsIgnored(t *testing.T) {
	got := runDNSAnalyzer(t, "",
		dnsService(), dnsNode("n1"), dnsNode("n2"),
		dnsPod("coredns-a", "n1", true, withRestarts(2, "Error", 1)),
		dnsPod("coredns-b", "n2", true),
	)
	require.Empty(t, got)
}

func TestDNSAnalyzerOldRestartsIgnored(t *testing.T) {
	// A pod that restarted many times long ago and is healthy now must not be
	// reported, nor pull in the NodeLocal DNSCache finding.
	got := runDNSAnalyzer(t, "",
		dnsService(), dnsNode("n1"), dnsNode("n2"),
		dnsPod("coredns-a", "n1", true, withRestarts(9, "OOMKilled", 137), withMemoryLimit("64Mi"), withLastTerminationAt(90*24*time.Hour)),
		dnsPod("coredns-b", "n2", true),
	)
	require.Empty(t, got)
}

func TestDNSAnalyzerRestartsJustOutsideWindowIgnored(t *testing.T) {
	got := runDNSAnalyzer(t, "",
		dnsService(), dnsNode("n1"), dnsNode("n2"),
		dnsPod("coredns-a", "n1", true, withRestarts(4, "Error", 1), withLastTerminationAt(2*time.Hour)),
		dnsPod("coredns-b", "n2", true),
	)
	require.Empty(t, got)
}

func TestDNSAnalyzerCrashLoopBackOffCountsEvenIfLastExitOld(t *testing.T) {
	got := runDNSAnalyzer(t, "",
		dnsService(), dnsNode("n1"), dnsNode("n2"),
		dnsPod("coredns-a", "n1", false, withRestarts(5, "Error", 1), withLastTerminationAt(3*time.Hour), withCrashLoopBackOff()),
		dnsPod("coredns-b", "n2", true),
	)
	requireContains(t, got["kube-system/coredns-a"], "restarted 5 times, last exiting with code 1 (Error)")
}

func TestDNSAnalyzerRestartsWithoutTerminationTimeIgnored(t *testing.T) {
	got := runDNSAnalyzer(t, "",
		dnsService(), dnsNode("n1"), dnsNode("n2"),
		dnsPod("coredns-a", "n1", true, withRestarts(4, "", 0)),
		dnsPod("coredns-b", "n2", true),
	)
	require.Empty(t, got)
}

func TestDNSAnalyzerTerminatingPodIgnored(t *testing.T) {
	now := metav1.Now()
	terminating := dnsPod("coredns-old", "n1", false)
	terminating.DeletionTimestamp = &now
	terminating.Finalizers = []string{"test"}
	got := runDNSAnalyzer(t, "",
		dnsService(), dnsNode("n1"), dnsNode("n2"),
		terminating, dnsPod("coredns-a", "n1", true), dnsPod("coredns-b", "n2", true),
	)
	require.Empty(t, got)
}

func TestDNSAnalyzerEvictedPodIgnored(t *testing.T) {
	evicted := dnsPod("coredns-old", "n1", false)
	evicted.Status.Phase = v1.PodFailed
	evicted.Status.Reason = "Evicted"
	got := runDNSAnalyzer(t, "",
		dnsService(), dnsNode("n1"), dnsNode("n2"),
		evicted, dnsPod("coredns-a", "n1", true), dnsPod("coredns-b", "n2", true),
	)
	require.Empty(t, got)
}

func TestDNSAnalyzerOnlyEvictedPodLeft(t *testing.T) {
	evicted := dnsPod("coredns-old", "n1", false)
	evicted.Status.Phase = v1.PodFailed
	got := runDNSAnalyzer(t, "", dnsService(), dnsNode("n1"), evicted)
	require.Len(t, got, 1)
	requireContains(t, got["kube-system/kube-dns"], "has none of its 1 pods ready")
}
