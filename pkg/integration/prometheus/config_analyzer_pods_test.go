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

package prometheus

import (
	"context"
	"testing"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
)

const (
	podsTestNamespace = "monitoring"
	validConfig       = "scrape_configs:\n- job_name: web\n  static_configs:\n  - targets: ['web:80']\n"
	noScrapeConfig    = "global:\n  scrape_interval: 15s\n"
)

// operatorPod returns a pod laid out like the ones Prometheus Operator creates
// (a config-reloader reading the config from a mounted ConfigMap) and that
// ConfigMap holding config.
func operatorPod(name string, labels map[string]string, config string) (*corev1.Pod, *corev1.ConfigMap) {
	cmName := name + "-config"
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: podsTestNamespace, Labels: labels},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{
				{Name: prometheusContainerName, Args: []string{prometheusConfigFlag + "/etc/prometheus/config_out/prometheus.env.yaml"}},
				{
					Name:         configReloaderContainerName,
					Args:         []string{configReloaderConfigFlag + "/etc/prometheus/config/prometheus.yaml"},
					VolumeMounts: []corev1.VolumeMount{{Name: "config", MountPath: "/etc/prometheus/config"}},
				},
			},
			Volumes: []corev1.Volume{{
				Name: "config",
				VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
					LocalObjectReference: corev1.LocalObjectReference{Name: cmName},
				}},
			}},
		},
	}
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: cmName, Namespace: podsTestNamespace},
		Data:       map[string]string{"prometheus.yaml": config},
	}
	return pod, cm
}

func analyzeConfigs(t *testing.T, objects ...runtime.Object) []common.Result {
	t.Helper()
	results, err := (&ConfigAnalyzer{}).Analyze(common.Analyzer{
		Client:    &kubernetes.Client{Client: fake.NewSimpleClientset(objects...)},
		Context:   context.Background(),
		Namespace: podsTestNamespace,
	})
	require.NoError(t, err)
	return results
}

func resultNames(results []common.Result) []string {
	var names []string
	for _, r := range results {
		names = append(names, r.Name)
	}
	return names
}

// A PrometheusAgent pod is analyzed even when a Prometheus server pod runs in
// the same namespace. Before, agents were only reached by the container-name
// fallback, which runs only when no other Prometheus pod is found.
func TestConfigAnalyzerFindsAgentNextToServer(t *testing.T) {
	server, serverCM := operatorPod("prometheus-main-0", map[string]string{"app.kubernetes.io/name": "prometheus"}, validConfig)
	agent, agentCM := operatorPod("prom-agent-agent-0", map[string]string{"app.kubernetes.io/name": "prometheus-agent"}, noScrapeConfig)

	results := analyzeConfigs(t, server, serverCM, agent, agentCM)

	require.Equal(t, []string{podsTestNamespace + "/prom-agent-agent-0"}, resultNames(results))
	require.Contains(t, results[0].Error[0].Text, "no scrape configurations")
}

// A pod labeled app=prometheus that is not a Prometheus server (older Helm
// charts label every component that way) is skipped. Before, it made the
// analyzer return an error and hid the findings for the real Prometheus pod.
func TestConfigAnalyzerSkipsNonServerPods(t *testing.T) {
	server, serverCM := operatorPod("prometheus-empty-0", map[string]string{"app.kubernetes.io/name": "prometheus"}, noScrapeConfig)
	exporter := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "node-exporter",
			Namespace: podsTestNamespace,
			Labels:    map[string]string{"app": "prometheus", "component": "node-exporter"},
		},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "node-exporter"}}},
	}

	results := analyzeConfigs(t, server, serverCM, exporter)

	require.Equal(t, []string{podsTestNamespace + "/prometheus-empty-0"}, resultNames(results))
}

// Discovery used by `k8sgpt integration activate prometheus` skips the same
// pods, so activation no longer fails because of them.
func TestFindPrometheusPodConfigsSkipsNonServerPods(t *testing.T) {
	server, serverCM := operatorPod("prometheus-main-0", map[string]string{"app": "prometheus"}, validConfig)
	exporter := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "pushgateway", Namespace: podsTestNamespace, Labels: map[string]string{"app": "prometheus"}},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "pushgateway"}}},
	}

	configs, err := findPrometheusPodConfigs(context.Background(), fake.NewSimpleClientset(server, serverCM, exporter), podsTestNamespace)
	require.NoError(t, err)
	require.Len(t, configs, 1)
	require.Equal(t, "prometheus-main-0", configs[0].pod.Name)
}

// A pod whose config path points at a volume that is neither a ConfigMap nor a
// Secret (here an emptyDir) is skipped as well, instead of failing discovery.
func TestFindPrometheusPodConfigsSkipsUnsupportedConfigVolume(t *testing.T) {
	server, serverCM := operatorPod("prometheus-main-0", map[string]string{"app": "prometheus"}, validConfig)
	other := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "prometheus-scratch", Namespace: podsTestNamespace, Labels: map[string]string{"app": "prometheus"}},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{
				Name:         prometheusContainerName,
				Args:         []string{prometheusConfigFlag + "/etc/prometheus/prometheus.yml"},
				VolumeMounts: []corev1.VolumeMount{{Name: "scratch", MountPath: "/etc/prometheus"}},
			}},
			Volumes: []corev1.Volume{{Name: "scratch", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}}},
		},
	}

	configs, err := findPrometheusPodConfigs(context.Background(), fake.NewSimpleClientset(server, serverCM, other), podsTestNamespace)
	require.NoError(t, err)
	require.Len(t, configs, 1)
	require.Equal(t, "prometheus-main-0", configs[0].pod.Name)
}

// A pod with a Prometheus config flag whose config volume is missing is a real
// Prometheus that cannot be read. On its own it must still give an error, not
// look healthy.
func TestFindPrometheusPodConfigsReportsUnreadableServer(t *testing.T) {
	missing := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "prometheus-0", Namespace: podsTestNamespace, Labels: map[string]string{"app": "prometheus"}},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{
				Name: prometheusContainerName,
				Args: []string{prometheusConfigFlag + "/etc/prometheus/prometheus.yml"},
			}},
		},
	}
	unsupported := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "prometheus-1", Namespace: podsTestNamespace, Labels: map[string]string{"app": "prometheus"}},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{
				Name:         prometheusContainerName,
				Args:         []string{prometheusConfigFlag + "/etc/prometheus/prometheus.yml"},
				VolumeMounts: []corev1.VolumeMount{{Name: "scratch", MountPath: "/etc/prometheus"}},
			}},
			Volumes: []corev1.Volume{{Name: "scratch", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}}},
		},
	}

	for _, pod := range []*corev1.Pod{missing, unsupported} {
		t.Run(pod.Name, func(t *testing.T) {
			_, err := findPrometheusPodConfigs(context.Background(), fake.NewSimpleClientset(pod), podsTestNamespace)
			require.Error(t, err)
		})
	}
}

// When only a non-server pod carries the app=prometheus label and the real server has other labels, the label search
// finds just the exporter; the server must still be found by the container-name fallback. (reported on #2045)
func TestFindPrometheusPodConfigsFindsServerWhenOnlyExporterHasLabel(t *testing.T) {
	server, serverCM := operatorPod("prometheus-server-0", map[string]string{"app.kubernetes.io/component": "server"}, validConfig)
	exporter := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "node-exporter", Namespace: podsTestNamespace, Labels: map[string]string{"app": "prometheus"}},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "node-exporter"}}},
	}

	configs, err := findPrometheusPodConfigs(context.Background(), fake.NewSimpleClientset(server, serverCM, exporter), podsTestNamespace)
	require.NoError(t, err)
	require.Len(t, configs, 1)
	require.Equal(t, "prometheus-server-0", configs[0].pod.Name)
}
