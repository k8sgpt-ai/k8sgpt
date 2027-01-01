package kubernetes

import (
	"testing"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

func TestWithRateLimits(t *testing.T) {
	config := &rest.Config{QPS: 5, Burst: 10}

	WithRateLimits(50, 100)(config)

	if config.QPS != 50 {
		t.Errorf("QPS = %v, want 50", config.QPS)
	}
	if config.Burst != 100 {
		t.Errorf("Burst = %d, want 100", config.Burst)
	}
}

func TestWithRateLimitsKeepsDefaultsWhenUnset(t *testing.T) {
	config := &rest.Config{QPS: 5, Burst: 10}

	WithRateLimits(0, 0)(config)

	if config.QPS != 5 || config.Burst != 10 {
		t.Errorf("config = %v/%d, want the client-go defaults 5/10", config.QPS, config.Burst)
	}
}

func TestWithRateLimitsQPSOnly(t *testing.T) {
	config := &rest.Config{}

	WithRateLimits(50, 0)(config)

	if _, err := kubernetes.NewForConfig(config); err != nil {
		t.Fatalf("NewForConfig: %v", err)
	}
	if config.QPS != 50 || config.Burst != rest.DefaultBurst {
		t.Errorf("config = %v/%d, want 50/%d", config.QPS, config.Burst, rest.DefaultBurst)
	}
}
