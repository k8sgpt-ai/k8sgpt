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
	"fmt"
	"strings"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type ConfigMapAnalyzer struct{}

func (ConfigMapAnalyzer) Analyze(a common.Analyzer) ([]common.Result, error) {
	kind := "ConfigMap"

	AnalyzerErrorsMetric.DeletePartialMatch(map[string]string{
		"analyzer_name": kind,
	})

	// Get all ConfigMaps in the namespace
	configMaps, err := a.Client.GetClient().CoreV1().ConfigMaps(a.Namespace).List(a.Context, a.ListOptions())
	if err != nil {
		return nil, err
	}

	// Get all Pods to check ConfigMap usage
	pods, err := a.Client.GetClient().CoreV1().Pods(a.Namespace).List(a.Context, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}

	var results []common.Result

	// Track which ConfigMaps are used (keyed by "namespace/name")
	usedConfigMaps := make(map[string]bool)
	configMapUsage := make(map[string][]string) // maps "namespace/name" to list of pods using it

	// Analyze ConfigMap usage in Pods
	for _, pod := range pods.Items {
		markUsedIn := func(namespace, cmName string) {
			if namespace == "" || cmName == "" {
				return
			}
			key := fmt.Sprintf("%s/%s", namespace, cmName)
			usedConfigMaps[key] = true
			configMapUsage[key] = append(configMapUsage[key], pod.Name)
		}
		markUsed := func(cmName string) {
			markUsedIn(pod.Namespace, cmName)
		}

		// Check volume mounts, including projected ConfigMap sources.
		for _, volume := range pod.Spec.Volumes {
			if volume.ConfigMap != nil {
				markUsed(volume.ConfigMap.Name)
			}
			if volume.Projected == nil {
				continue
			}
			for _, source := range volume.Projected.Sources {
				if source.ConfigMap != nil {
					markUsed(source.ConfigMap.Name)
				}
			}
		}

		// Controllers often receive the name of their ConfigMap as an argument or a
		// plain environment value, then read it through the Kubernetes API. Only
		// exact names count, so a short name is not hidden by a longer value.
		markArgument := func(value string) {
			markUsed(value)
			// my-namespace/my-config or $(POD_NAMESPACE)/my-config, as ingress controllers write it
			if namespace, name, found := strings.Cut(value, "/"); found {
				if strings.HasPrefix(namespace, "$(") && strings.HasSuffix(namespace, ")") {
					namespace = pod.Namespace
				}
				markUsedIn(namespace, name)
			}
		}
		markContainerConfigMaps := func(command, args []string, envFrom []v1.EnvFromSource, env []v1.EnvVar) {
			for _, values := range [][]string{command, args} {
				for _, value := range values {
					markArgument(value)
					// --config-map-name=my-config
					if flag, name, found := strings.Cut(value, "="); found && strings.HasPrefix(flag, "-") {
						markArgument(name)
					}
				}
			}
			for _, source := range envFrom {
				if source.ConfigMapRef != nil {
					markUsed(source.ConfigMapRef.Name)
				}
			}
			for _, variable := range env {
				markUsed(variable.Value)
				if variable.ValueFrom != nil && variable.ValueFrom.ConfigMapKeyRef != nil {
					markUsed(variable.ValueFrom.ConfigMapKeyRef.Name)
				}
			}
		}

		for _, container := range pod.Spec.InitContainers {
			markContainerConfigMaps(container.Command, container.Args, container.EnvFrom, container.Env)
		}
		for _, container := range pod.Spec.Containers {
			markContainerConfigMaps(container.Command, container.Args, container.EnvFrom, container.Env)
		}
		for _, container := range pod.Spec.EphemeralContainers {
			markContainerConfigMaps(container.Command, container.Args, container.EnvFrom, container.Env)
		}
	}

	// Analyze each ConfigMap
	for _, cm := range configMaps.Items {
		var failures []common.Failure
		cmKey := fmt.Sprintf("%s/%s", cm.Namespace, cm.Name)

		// Check if ConfigMap is dynamically loaded by sidecars
		if isKnownSidecarPattern(cm) {
			usedConfigMaps[cmKey] = true
			continue
		}

		// Check if usage check should be skipped
		if shouldSkipUsageCheck(cm) {
			continue
		}

		// Check for unused ConfigMaps
		if !usedConfigMaps[cmKey] && !isRootCAConfigMap(cm) {
			failures = append(failures, common.Failure{
				Text:      fmt.Sprintf("ConfigMap %s is not used by any pods in the namespace", cm.Name),
				Sensitive: []common.Sensitive{},
			})
		}

		// Check for empty ConfigMaps
		if len(cm.Data) == 0 && len(cm.BinaryData) == 0 {
			failures = append(failures, common.Failure{
				Text:      fmt.Sprintf("ConfigMap %s is empty", cm.Name),
				Sensitive: []common.Sensitive{},
			})
		}

		// Check for large ConfigMaps (over 1MB)
		totalSize := 0
		for _, value := range cm.Data {
			totalSize += len(value)
		}
		for _, value := range cm.BinaryData {
			totalSize += len(value)
		}
		if totalSize > 1024*1024 { // 1MB
			failures = append(failures, common.Failure{
				Text:      fmt.Sprintf("ConfigMap %s is larger than 1MB (%d bytes)", cm.Name, totalSize),
				Sensitive: []common.Sensitive{},
			})
		}

		if len(failures) > 0 {
			results = append(results, common.Result{
				Kind:  kind,
				Name:  fmt.Sprintf("%s/%s", cm.Namespace, cm.Name),
				Error: failures,
			})
			AnalyzerErrorsMetric.WithLabelValues(kind, cm.Name, cm.Namespace).Set(float64(len(failures)))
		}
	}

	return results, nil
}

// isKnownSidecarPattern detects ConfigMaps that are dynamically loaded by sidecar containers
// These ConfigMaps are not directly referenced in Pod specs but are watched via Kubernetes API
func isKnownSidecarPattern(cm v1.ConfigMap) bool {
	// Common sidecar patterns
	knownLabels := []string{
		"grafana_dashboard",  // Grafana sidecar dashboard loader
		"grafana_datasource", // Grafana sidecar datasource loader
		"prometheus_rule",    // Prometheus operator rule loader
		"fluentd_config",     // Fluentd config reloader
	}

	for _, label := range knownLabels {
		if _, exists := cm.Labels[label]; exists {
			return true
		}
	}

	// User-defined marker for dynamically loaded ConfigMaps
	if cm.Labels["k8sgpt.ai/dynamically-loaded"] == "true" {
		return true
	}

	return false
}

// isRootCAConfigMap detects the kube-root-ca.crt ConfigMap that the
// kube-controller-manager publishes into every namespace for the projected
// service account volume. It exists even in namespaces without pods (such as
// kube-public and kube-node-lease) and is recreated when deleted, so reporting
// it as unused is never actionable.
func isRootCAConfigMap(cm v1.ConfigMap) bool {
	return cm.Name == "kube-root-ca.crt"
}

// shouldSkipUsageCheck allows users to opt-out of usage checking
func shouldSkipUsageCheck(cm v1.ConfigMap) bool {
	return cm.Annotations["k8sgpt.ai/skip-usage-check"] == "true"
}
