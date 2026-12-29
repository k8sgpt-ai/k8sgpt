package analyzer

import (
	"context"
	"testing"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// TestConfigMapAnalyzer_LiteralNameUsage covers controllers that receive the name
// of their ConfigMap as an argument or a plain environment value and read it
// through the Kubernetes API.
func TestConfigMapAnalyzer_LiteralNameUsage(t *testing.T) {
	tests := []struct {
		name          string
		configMapName string
		podNamespace  string
		command       []string
		args          []string
		env           []v1.EnvVar
		unused        bool
	}{
		{
			name:          "argument in the --flag=name form",
			configMapName: "cnpg-controller-manager-config",
			args:          []string{"controller", "--config-map-name=cnpg-controller-manager-config"},
		},
		{
			name:          "argument holding the whole name",
			configMapName: "workflow-controller-configmap",
			args:          []string{"--configmap", "workflow-controller-configmap"},
		},
		{
			name:          "command in the --flag=name form",
			configMapName: "controller-config",
			command:       []string{"/manager", "--config=controller-config"},
		},
		{
			name:          "command holding the whole name",
			configMapName: "controller-config",
			command:       []string{"/manager", "--config", "controller-config"},
		},
		{
			name:          "environment value",
			configMapName: "kyverno-metrics",
			env:           []v1.EnvVar{{Name: "METRICS_CONFIG", Value: "kyverno-metrics"}},
		},
		{
			name:          "name is only part of longer values",
			configMapName: "kyverno",
			command:       []string{"/kyverno"},
			args:          []string{"--serviceName=kyverno-svc", "--image=ghcr.io/kyverno/kyverno", "kyverno-config"},
			env: []v1.EnvVar{
				{Name: "METRICS_CONFIG", Value: "kyverno-metrics"},
				{Name: "KYVERNO_DEPLOYMENT", Value: "kyverno-admission-controller"},
			},
			unused: true,
		},
		{
			name:          "name after = outside a flag",
			configMapName: "controller-config",
			args:          []string{"config=controller-config"},
			env:           []v1.EnvVar{{Name: "OPTIONS", Value: "--config=controller-config"}},
			unused:        true,
		},
		{
			name:          "name used by a pod in another namespace",
			configMapName: "controller-config",
			podNamespace:  "other",
			args:          []string{"--config=controller-config"},
			unused:        true,
		},
	}

	containerTypes := map[string]func(command, args []string, env []v1.EnvVar) v1.PodSpec{
		"container": func(command, args []string, env []v1.EnvVar) v1.PodSpec {
			return v1.PodSpec{
				Containers: []v1.Container{{Name: "app", Command: command, Args: args, Env: env}},
			}
		},
		"init container": func(command, args []string, env []v1.EnvVar) v1.PodSpec {
			return v1.PodSpec{
				InitContainers: []v1.Container{{Name: "init", Command: command, Args: args, Env: env}},
				Containers:     []v1.Container{{Name: "app"}},
			}
		},
		"ephemeral container": func(command, args []string, env []v1.EnvVar) v1.PodSpec {
			return v1.PodSpec{
				Containers: []v1.Container{{Name: "app"}},
				EphemeralContainers: []v1.EphemeralContainer{{
					EphemeralContainerCommon: v1.EphemeralContainerCommon{
						Name: "debug", Command: command, Args: args, Env: env,
					},
				}},
			}
		},
	}

	for _, tt := range tests {
		for containerType, podSpec := range containerTypes {
			t.Run(tt.name+"/"+containerType, func(t *testing.T) {
				podNamespace := tt.podNamespace
				if podNamespace == "" {
					podNamespace = "default"
				}
				client := fake.NewSimpleClientset(
					&v1.ConfigMap{
						ObjectMeta: metav1.ObjectMeta{Name: tt.configMapName, Namespace: "default"},
						Data:       map[string]string{"sample": "value"},
					},
					&v1.Pod{
						ObjectMeta: metav1.ObjectMeta{Name: "controller", Namespace: podNamespace},
						Spec:       podSpec(tt.command, tt.args, tt.env),
					},
				)

				// All namespaces, so that the pod of another namespace is listed too.
				results, err := (ConfigMapAnalyzer{}).Analyze(common.Analyzer{
					Client:  &kubernetes.Client{Client: client},
					Context: context.Background(),
				})
				require.NoError(t, err)

				if !tt.unused {
					assert.Empty(t, results)
					return
				}
				require.Len(t, results, 1)
				require.Len(t, results[0].Error, 1)
				assert.Equal(t, "ConfigMap "+tt.configMapName+" is not used by any pods in the namespace", results[0].Error[0].Text)
			})
		}
	}
}
