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

func TestSubscriptionAnalyzer(t *testing.T) {
	ok := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "operators.coreos.com/v1alpha1",
			"kind":       "Subscription",
			"metadata": map[string]any{
				"name":      "ok-sub",
				"namespace": "ns1",
			},
			"status": map[string]any{
				"state": "AtLatestKnown",
			},
		},
	}

	bad := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "operators.coreos.com/v1alpha1",
			"kind":       "Subscription",
			"metadata": map[string]any{
				"name":      "upgrade-sub",
				"namespace": "ns1",
			},
			"status": map[string]any{
				"state": "UpgradeAvailable",
				"conditions": []interface{}{
					map[string]any{
						"status":  "True",
						"reason":  "CatalogSourcesUnhealthy",
						"message": "not reachable",
					},
				},
			},
		},
	}

	listKinds := map[schema.GroupVersionResource]string{
		{Group: "operators.coreos.com", Version: "v1alpha1", Resource: "subscriptions"}: "SubscriptionList",
	}

	scheme := runtime.NewScheme()
	dc := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(scheme, listKinds, ok, bad)

	a := common.Analyzer{
		Context: context.TODO(),
		Client:  &kubernetes.Client{DynamicClient: dc},
	}

	res, err := (SubscriptionAnalyzer{}).Analyze(a)
	if err != nil {
		t.Fatalf("Analyze error: %v", err)
	}

	if len(res) != 1 {
		t.Fatalf("expected 1 result, got %d", len(res))
	}
	if res[0].Kind != "Subscription" || !strings.Contains(res[0].Name, "ns1/upgrade-sub") {
		t.Fatalf("unexpected result: %#v", res[0])
	}
	if len(res[0].Error) == 0 || !strings.Contains(res[0].Error[0].Text, "CatalogSourcesUnhealthy") {
		t.Fatalf("expected 'CatalogSourcesUnhealthy' in failure, got %#v", res[0].Error)
	}
}

func TestSubscriptionAnalyzerReportsTrueCondition(t *testing.T) {
	sub := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "operators.coreos.com/v1alpha1",
			"kind":       "Subscription",
			"metadata": map[string]any{
				"name":      "etcd",
				"namespace": "ns1",
			},
			"status": map[string]any{
				"conditions": []interface{}{
					map[string]any{
						"type":    "CatalogSourcesUnhealthy",
						"status":  "False",
						"reason":  "AllCatalogSourcesHealthy",
						"message": "all available catalogsources are healthy",
					},
					map[string]any{
						"type":    "ResolutionFailed",
						"status":  "True",
						"reason":  "ConstraintsNotSatisfiable",
						"message": "no operators found in package etcd in the catalog referenced by subscription etcd",
					},
				},
			},
		},
	}

	listKinds := map[schema.GroupVersionResource]string{
		{Group: "operators.coreos.com", Version: "v1alpha1", Resource: "subscriptions"}: "SubscriptionList",
	}
	dc := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), listKinds, sub)

	a := common.Analyzer{
		Context: context.TODO(),
		Client:  &kubernetes.Client{DynamicClient: dc},
	}

	res, err := (SubscriptionAnalyzer{}).Analyze(a)
	if err != nil {
		t.Fatalf("Analyze error: %v", err)
	}
	if len(res) != 1 || len(res[0].Error) != 1 {
		t.Fatalf("expected 1 result with 1 failure, got %#v", res)
	}
	want := `state="": subscription not at latest; ConstraintsNotSatisfiable: no operators found in package etcd in the catalog referenced by subscription etcd`
	if got := res[0].Error[0].Text; got != want {
		t.Fatalf("failure text = %q, want %q", got, want)
	}
}

func TestSubscriptionAnalyzerReportsUpgradeFailed(t *testing.T) {
	sub := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "operators.coreos.com/v1alpha1",
			"kind":       "Subscription",
			"metadata": map[string]any{
				"name":      "etcd",
				"namespace": "ns1",
			},
			"status": map[string]any{
				"state": "UpgradeFailed",
				"conditions": []interface{}{
					map[string]any{
						"type":    "InstallPlanFailed",
						"status":  "True",
						"reason":  "InstallComponentFailed",
						"message": "install strategy failed: deployment etcd-operator not ready before timeout",
					},
				},
			},
		},
	}

	listKinds := map[schema.GroupVersionResource]string{
		{Group: "operators.coreos.com", Version: "v1alpha1", Resource: "subscriptions"}: "SubscriptionList",
	}
	dc := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), listKinds, sub)

	a := common.Analyzer{
		Context: context.TODO(),
		Client:  &kubernetes.Client{DynamicClient: dc},
	}

	res, err := (SubscriptionAnalyzer{}).Analyze(a)
	if err != nil {
		t.Fatalf("Analyze error: %v", err)
	}
	if len(res) != 1 || len(res[0].Error) != 1 {
		t.Fatalf("expected 1 result with 1 failure, got %#v", res)
	}
	want := `state="UpgradeFailed": subscription upgrade failed; InstallComponentFailed: install strategy failed: deployment etcd-operator not ready before timeout`
	if got := res[0].Error[0].Text; got != want {
		t.Fatalf("failure text = %q, want %q", got, want)
	}
}
