package analyzer

import (
	"context"
	"testing"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	"github.com/stretchr/testify/assert"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestConfigMapAnalyzer_EphemeralContainerUsage(t *testing.T) {
	tests := []struct {
		name    string
		envFrom []v1.EnvFromSource
		env     []v1.EnvVar
	}{
		{
			name: "envFrom.configMapRef",
			envFrom: []v1.EnvFromSource{{
				ConfigMapRef: &v1.ConfigMapEnvSource{
					LocalObjectReference: v1.LocalObjectReference{Name: "debug-cm"},
				},
			}},
		},
		{
			name: "env.valueFrom.configMapKeyRef",
			env: []v1.EnvVar{{
				Name: "FROM_KEY",
				ValueFrom: &v1.EnvVarSource{
					ConfigMapKeyRef: &v1.ConfigMapKeySelector{
						LocalObjectReference: v1.LocalObjectReference{Name: "debug-cm"},
						Key:                  "sample",
					},
				},
			}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := fake.NewSimpleClientset(
				&v1.ConfigMap{
					ObjectMeta: metav1.ObjectMeta{Name: "debug-cm", Namespace: "default"},
					Data:       map[string]string{"sample": "value"},
				},
				&v1.Pod{
					ObjectMeta: metav1.ObjectMeta{Name: "sample", Namespace: "default"},
					Spec: v1.PodSpec{
						Containers: []v1.Container{{Name: "app"}},
						EphemeralContainers: []v1.EphemeralContainer{{
							EphemeralContainerCommon: v1.EphemeralContainerCommon{
								Name:    "debug",
								EnvFrom: tt.envFrom,
								Env:     tt.env,
							},
						}},
					},
				},
			)

			results, err := (ConfigMapAnalyzer{}).Analyze(common.Analyzer{
				Client:    &kubernetes.Client{Client: client},
				Context:   context.Background(),
				Namespace: "default",
			})
			assert.NoError(t, err)
			assert.Empty(t, results)
		})
	}
}
