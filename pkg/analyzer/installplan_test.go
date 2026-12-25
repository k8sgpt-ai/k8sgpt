package analyzer

import (
	"context"
	"strings"
	"testing"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
)

func TestInstallPlanAnalyzer(t *testing.T) {
	ok := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "operators.coreos.com/v1alpha1",
			"kind":       "InstallPlan",
			"metadata": map[string]any{
				"name":      "ip-ok",
				"namespace": "ns1",
			},
			"status": map[string]any{"phase": "Complete"},
		},
	}

	bad := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "operators.coreos.com/v1alpha1",
			"kind":       "InstallPlan",
			"metadata": map[string]any{
				"name":      "ip-bad",
				"namespace": "ns1",
			},
			"status": map[string]any{
				"phase": "Failed",
				"conditions": []interface{}{
					map[string]any{
						"reason":  "ExecutionError",
						"message": "something went wrong",
					},
				},
			},
		},
	}

	listKinds := map[schema.GroupVersionResource]string{
		{Group: "operators.coreos.com", Version: "v1alpha1", Resource: "installplans"}: "InstallPlanList",
	}

	scheme := runtime.NewScheme()
	dc := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(scheme, listKinds, ok, bad)

	a := common.Analyzer{
		Context: context.TODO(),
		Client:  &kubernetes.Client{DynamicClient: dc},
	}

	res, err := (InstallPlanAnalyzer{}).Analyze(a)
	if err != nil {
		t.Fatalf("Analyze error: %v", err)
	}

	if len(res) != 1 {
		t.Fatalf("expected 1 result, got %d", len(res))
	}
	if res[0].Kind != "InstallPlan" || !strings.Contains(res[0].Name, "ns1/ip-bad") {
		t.Fatalf("unexpected result: %#v", res[0])
	}
	if len(res[0].Error) == 0 || !strings.Contains(res[0].Error[0].Text, "ExecutionError") {
		t.Fatalf("expected 'ExecutionError' in failure, got %#v", res[0].Error)
	}
}

func TestInstallPlanAnalyzerStatusMessage(t *testing.T) {
	tests := []struct {
		name         string
		status       map[string]any
		wantContains string
		wantAbsent   string
	}{
		{
			name: "installing and retrying surfaces status.message",
			status: map[string]any{
				"phase":   "Installing",
				"message": "retrying execution due to error: error validating existing CRs against new CRD's schema",
			},
			wantContains: `phase="Installing": retrying execution due to error: error validating existing CRs`,
			wantAbsent:   "approval/manual?",
		},
		{
			name:         "installing without a message keeps the generic hint",
			status:       map[string]any{"phase": "Installing"},
			wantContains: "approval/manual?",
		},
		{
			name: "condition reason and message take precedence",
			status: map[string]any{
				"phase":   "Failed",
				"message": "status message",
				"conditions": []interface{}{
					map[string]any{
						"type":    "Installed",
						"status":  "False",
						"reason":  "InstallComponentFailed",
						"message": "condition message",
					},
				},
			},
			wantContains: "InstallComponentFailed: condition message",
		},
	}

	listKinds := map[schema.GroupVersionResource]string{
		{Group: "operators.coreos.com", Version: "v1alpha1", Resource: "installplans"}: "InstallPlanList",
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ip := &unstructured.Unstructured{
				Object: map[string]any{
					"apiVersion": "operators.coreos.com/v1alpha1",
					"kind":       "InstallPlan",
					"metadata": map[string]any{
						"name":      "ip",
						"namespace": "ns1",
					},
					"status": tt.status,
				},
			}
			dc := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), listKinds, ip)
			a := common.Analyzer{
				Context: context.TODO(),
				Client:  &kubernetes.Client{DynamicClient: dc},
			}

			res, err := (InstallPlanAnalyzer{}).Analyze(a)
			if err != nil {
				t.Fatalf("Analyze error: %v", err)
			}
			if len(res) != 1 || len(res[0].Error) != 1 {
				t.Fatalf("expected 1 result with 1 failure, got %#v", res)
			}
			text := res[0].Error[0].Text
			if !strings.Contains(text, tt.wantContains) {
				t.Errorf("expected failure to contain %q, got %q", tt.wantContains, text)
			}
			if tt.wantAbsent != "" && strings.Contains(text, tt.wantAbsent) {
				t.Errorf("expected failure not to contain %q, got %q", tt.wantAbsent, text)
			}
		})
	}
}
