package analyzer

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime/pkg/client"
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	gtwapi "sigs.k8s.io/gateway-api/apis/v1"
)

func BuildRouteGateway(namespace, name, fromNamespaceref string) gtwapi.Gateway {
	routeNamespace := &gtwapi.RouteNamespaces{}
	switch fromNamespaceref {
	case "Same":
		fromSame := gtwapi.NamespacesFromSame
		routeNamespace.From = &fromSame
	case "Selector":
		fromSelector := gtwapi.NamespacesFromSelector
		routeNamespace.From = &fromSelector
		routeNamespace.Selector = &metav1.LabelSelector{}
		routeNamespace.Selector.MatchLabels = map[string]string{"foo": "bar"}

	default:
		fromAll := gtwapi.NamespacesFromAll
		routeNamespace.From = &fromAll
	}
	Gateway := gtwapi.Gateway{}
	Gateway.Name = name
	Gateway.Namespace = namespace
	Gateway.Spec.GatewayClassName = "fooclassName"
	Gateway.Spec.Listeners = []gtwapi.Listener{
		{
			Name:     "proxy",
			Port:     80,
			Protocol: gtwapi.HTTPProtocolType,
			AllowedRoutes: &gtwapi.AllowedRoutes{
				Namespaces: routeNamespace,
			},
		},
	}
	Condition := metav1.Condition{
		Type:    "Accepted",
		Status:  "True",
		Message: "An expected message",
		Reason:  "Test",
	}
	Gateway.Status.Conditions = []metav1.Condition{Condition}

	return Gateway
}

func BuildHTTPRoute(backendName, gtwName gtwapi.ObjectName, gtwNamespace gtwapi.Namespace, svcPort *gtwapi.PortNumber, namespace string) gtwapi.HTTPRoute {
	HTTPRoute := gtwapi.HTTPRoute{}
	HTTPRoute.Name = "foohttproute"
	HTTPRoute.Namespace = namespace
	HTTPRoute.Spec.ParentRefs = []gtwapi.ParentReference{
		{
			Name:      gtwName,
			Namespace: &gtwNamespace,
		},
	}
	HTTPRoute.Spec.Rules = []gtwapi.HTTPRouteRule{
		{
			BackendRefs: []gtwapi.HTTPBackendRef{
				{
					BackendRef: gtwapi.BackendRef{
						BackendObjectReference: gtwapi.BackendObjectReference{
							Name: backendName,
							Port: svcPort,
						},
					},
				},
			},
		},
	}
	return HTTPRoute
}

/*
	Testing different cases

1. Gateway doesn't exist or at least doesn't exist in the same namespace
2. Gateway exists in different namespace, is configured in httproute's spec
and Gateway's configuration is allowing only from its same namespace
3. Gateway exists in the same namespace but its selector does not match the namespace labels
4. BackendRef is pointing to a non existent Service
5. BackendRef's port and Service Port are different
*/
func TestGWMissiningHTTRouteAnalyzer(t *testing.T) {
	backendName := gtwapi.ObjectName("foobackend")
	gtwName := gtwapi.ObjectName("non-existent")
	gtwNamespace := gtwapi.Namespace("non-existent")
	svcPort := gtwapi.PortNumber(1027)
	httpRouteNamespace := "default"

	HTTPRoute := BuildHTTPRoute(backendName, gtwName, gtwNamespace, &svcPort, httpRouteNamespace)
	// Create a Gateway Analyzer instance with the fake client
	scheme := scheme.Scheme
	err := gtwapi.Install(scheme)
	if err != nil {
		t.Error(err)
	}
	err = apiextensionsv1.AddToScheme(scheme)
	if err != nil {
		t.Error(err)
	}
	objects := []runtime.Object{
		&HTTPRoute,
	}

	fakeClient := fakeclient.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(objects...).Build()

	analyzerInstance := HTTPRouteAnalyzer{}
	config := common.Analyzer{
		Client: &kubernetes.Client{
			CtrlClient: fakeClient,
		},
		Context:   context.Background(),
		Namespace: "default",
	}
	analysisResults, err := analyzerInstance.Analyze(config)
	if err != nil {
		t.Error(err)
	}

	var errorFound bool
	want := "HTTPRoute uses the Gateway 'non-existent/non-existent' which does not exist in the same namespace."
	for _, analysis := range analysisResults {
		for _, got := range analysis.Error {
			if want == got.Text {
				errorFound = true
			}
		}
		if errorFound {
			break
		}
	}

	if !errorFound {
		t.Errorf("Expected message, <%s> , not found in HTTPRoute's analysis results", want)
	}

}

func TestGWConfigSameHTTRouteAnalyzer(t *testing.T) {
	backendName := gtwapi.ObjectName("foobackend")
	gtwName := gtwapi.ObjectName("gatewayname")
	gtwNamespace := gtwapi.Namespace("differentnamespace")
	svcPort := gtwapi.PortNumber(1027)
	httpRouteNamespace := "default"

	HTTPRoute := BuildHTTPRoute(backendName, gtwName, gtwNamespace, &svcPort, httpRouteNamespace)

	Gateway := BuildRouteGateway("differentnamespace", "gatewayname", "Same")
	// Create a Gateway Analyzer instance with the fake client
	scheme := scheme.Scheme
	err := gtwapi.Install(scheme)
	if err != nil {
		t.Error(err)
	}
	err = apiextensionsv1.AddToScheme(scheme)
	if err != nil {
		t.Error(err)
	}
	objects := []runtime.Object{
		&HTTPRoute,
		&Gateway,
	}

	fakeClient := fakeclient.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(objects...).Build()

	analyzerInstance := HTTPRouteAnalyzer{}
	config := common.Analyzer{
		Client: &kubernetes.Client{
			CtrlClient: fakeClient,
		},
		Context:   context.Background(),
		Namespace: "default",
	}
	analysisResults, err := analyzerInstance.Analyze(config)
	if err != nil {
		t.Error(err)
	}

	var errorFound bool
	want := "HTTPRoute 'default/foohttproute' is deployed in a different namespace from Gateway 'differentnamespace/gatewayname' which only allows HTTPRoutes from its namespace."
	for _, analysis := range analysisResults {
		for _, got := range analysis.Error {
			if want == got.Text {
				errorFound = true
			}
		}
		if errorFound {
			break
		}
	}

	if !errorFound {
		t.Errorf("Expected message, <%s> , not found in HTTPRoute's analysis results", want)
	}
}

func TestSvcNilPortHTTRouteAnalyzer(t *testing.T) {
	// Service the backendRef points to, so analysis reaches the port-match loop.
	Service := corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "foobackend",
			Namespace: "default",
		},
		Spec: corev1.ServiceSpec{
			Selector: map[string]string{
				"app": "example-app",
			},
			Ports: []corev1.ServicePort{
				{
					Name:       "http",
					Protocol:   "TCP",
					Port:       80,
					TargetPort: intstr.FromInt(8080),
				},
			},
			Type: corev1.ServiceTypeClusterIP,
		},
	}
	backendName := gtwapi.ObjectName("foobackend")
	gtwName := gtwapi.ObjectName("gatewayname")
	gtwNamespace := gtwapi.Namespace("default")
	httpRouteNamespace := "default"

	// backendRef with no Port set. Port is optional on BackendObjectReference,
	// so a nil port must not panic the analyze run.
	HTTPRoute := BuildHTTPRoute(backendName, gtwName, gtwNamespace, nil, httpRouteNamespace)

	Gateway := BuildRouteGateway("default", "gatewayname", "Same")
	// Create a Gateway Analyzer instance with the fake client
	scheme := scheme.Scheme
	err := gtwapi.Install(scheme)
	if err != nil {
		t.Error(err)
	}
	err = apiextensionsv1.AddToScheme(scheme)
	if err != nil {
		t.Error(err)
	}
	objects := []runtime.Object{
		&HTTPRoute,
		&Gateway,
		&Service,
	}

	fakeClient := fakeclient.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(objects...).Build()

	analyzerInstance := HTTPRouteAnalyzer{}
	config := common.Analyzer{
		Client: &kubernetes.Client{
			CtrlClient: fakeClient,
		},
		Context:   context.Background(),
		Namespace: "default",
	}
	// A backendRef without a port must be skipped for the port check rather
	// than dereferencing a nil pointer, so Analyze returns without panicking.
	_, err = analyzerInstance.Analyze(config)
	if err != nil {
		t.Error(err)
	}
}

func TestGWConfigSelectorHTTRouteAnalyzer(t *testing.T) {
	backendName := gtwapi.ObjectName("foobackend")
	gtwName := gtwapi.ObjectName("gatewayname")
	gtwNamespace := gtwapi.Namespace("default")
	svcPort := gtwapi.PortNumber(1027)
	httpRouteNamespace := "default"

	HTTPRoute := BuildHTTPRoute(backendName, gtwName, gtwNamespace, &svcPort, httpRouteNamespace)

	Gateway := BuildRouteGateway("default", "gatewayname", "Selector")
	// Create a Gateway Analyzer instance with the fake client
	scheme := scheme.Scheme
	err := gtwapi.Install(scheme)
	if err != nil {
		t.Error(err)
	}
	err = apiextensionsv1.AddToScheme(scheme)
	if err != nil {
		t.Error(err)
	}
	objects := []runtime.Object{
		&HTTPRoute,
		&Gateway,
	}

	fakeClient := fakeclient.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(objects...).Build()

	analyzerInstance := HTTPRouteAnalyzer{}
	config := common.Analyzer{
		Client: &kubernetes.Client{
			CtrlClient: fakeClient,
		},
		Context:   context.Background(),
		Namespace: "default",
	}
	analysisResults, err := analyzerInstance.Analyze(config)
	if err != nil {
		t.Error(err)
	}

	var errorFound bool
	want := "HTTPRoute 'default/foohttproute' can't be attached on Gateway 'default/gatewayname', namespace default labels do not match the listener selector."
	for _, analysis := range analysisResults {
		for _, got := range analysis.Error {
			if want == got.Text {
				errorFound = true
			}
		}
		if errorFound {
			break
		}
	}

	if !errorFound {
		t.Errorf("Expected message, <%s> , not found in HTTPRoute's analysis results", want)
	}
}

func TestSvcMissingHTTRouteAnalyzer(t *testing.T) {
	backendName := gtwapi.ObjectName("foobackend")
	gtwName := gtwapi.ObjectName("gatewayname")
	gtwNamespace := gtwapi.Namespace("default")
	svcPort := gtwapi.PortNumber(1027)
	httpRouteNamespace := "default"

	HTTPRoute := BuildHTTPRoute(backendName, gtwName, gtwNamespace, &svcPort, httpRouteNamespace)

	Gateway := BuildRouteGateway("default", "gatewayname", "Same")
	// Create a Gateway Analyzer instance with the fake client
	scheme := scheme.Scheme
	err := gtwapi.Install(scheme)
	if err != nil {
		t.Error(err)
	}
	err = apiextensionsv1.AddToScheme(scheme)
	if err != nil {
		t.Error(err)
	}
	objects := []runtime.Object{
		&HTTPRoute,
		&Gateway,
	}

	fakeClient := fakeclient.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(objects...).Build()

	analyzerInstance := HTTPRouteAnalyzer{}
	config := common.Analyzer{
		Client: &kubernetes.Client{
			CtrlClient: fakeClient,
		},
		Context:   context.Background(),
		Namespace: "default",
	}
	analysisResults, err := analyzerInstance.Analyze(config)
	if err != nil {
		t.Error(err)
	}

	var errorFound bool
	want := "HTTPRoute uses the Service 'default/foobackend' which does not exist."
	for _, analysis := range analysisResults {
		for _, got := range analysis.Error {
			if want == got.Text {
				errorFound = true
			}
		}
		if errorFound {
			break
		}
	}

	if !errorFound {
		t.Errorf("Expected message, <%s> , not found in HTTPRoute's analysis results", want)
	}
}
func TestSvcDifferentPortHTTRouteAnalyzer(t *testing.T) {
	//Add a Service Object
	Service := corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "foobackend",
			Namespace: "default",
		},
		Spec: corev1.ServiceSpec{
			Selector: map[string]string{
				"app": "example-app",
			},
			Ports: []corev1.ServicePort{
				{
					Name:       "http",
					Protocol:   "TCP",
					Port:       80,
					TargetPort: intstr.FromInt(8080),
				},
			},
			Type: corev1.ServiceTypeClusterIP,
		},
	}
	backendName := gtwapi.ObjectName("foobackend")
	gtwName := gtwapi.ObjectName("gatewayname")
	gtwNamespace := gtwapi.Namespace("default")
	// different port
	svcPort := gtwapi.PortNumber(1027)
	httpRouteNamespace := "default"

	HTTPRoute := BuildHTTPRoute(backendName, gtwName, gtwNamespace, &svcPort, httpRouteNamespace)

	Gateway := BuildRouteGateway("default", "gatewayname", "Same")
	// Create a Gateway Analyzer instance with the fake client
	scheme := scheme.Scheme
	err := gtwapi.Install(scheme)
	if err != nil {
		t.Error(err)
	}
	err = apiextensionsv1.AddToScheme(scheme)
	if err != nil {
		t.Error(err)
	}
	objects := []runtime.Object{
		&HTTPRoute,
		&Gateway,
		&Service,
	}

	fakeClient := fakeclient.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(objects...).Build()

	analyzerInstance := HTTPRouteAnalyzer{}
	config := common.Analyzer{
		Client: &kubernetes.Client{
			CtrlClient: fakeClient,
		},
		Context:   context.Background(),
		Namespace: "default",
	}
	analysisResults, err := analyzerInstance.Analyze(config)
	if err != nil {
		t.Error(err)
	}

	var errorFound bool
	want := "HTTPRoute's backend service 'foobackend' is using port '1027' but the corresponding K8s service 'default/foobackend' isn't configured with the same port."
	for _, analysis := range analysisResults {
		for _, got := range analysis.Error {
			if want == got.Text {
				errorFound = true
				if !hasMaskedSensitive(got.Sensitive, "default") {
					t.Errorf("namespace is not masked in Sensitive values: %+v", got.Sensitive)
				}
			}
		}
		if errorFound {
			break
		}
	}

	if !errorFound {
		t.Errorf("Expected message, <%s> , not found in HTTPRoute's analysis results", want)
	}
}

func TestHTTPRouteSelectorUsesNamespaceLabels(t *testing.T) {
	backendName := gtwapi.ObjectName("foobackend")
	gtwName := gtwapi.ObjectName("gatewayname")
	gtwNamespace := gtwapi.Namespace("default")
	svcPort := gtwapi.PortNumber(1027)

	route := BuildHTTPRoute(backendName, gtwName, gtwNamespace, &svcPort, "default")
	route.Labels = map[string]string{"app": "web"}
	gateway := BuildRouteGateway("default", "gatewayname", "Selector")
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name:   "default",
		Labels: map[string]string{"foo": "bar"},
	}}

	scheme := scheme.Scheme
	if err := gtwapi.Install(scheme); err != nil {
		t.Fatal(err)
	}
	if err := apiextensionsv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	fakeClient := fakeclient.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(&route, &gateway, namespace).Build()

	results, err := HTTPRouteAnalyzer{}.Analyze(common.Analyzer{
		Client:    &kubernetes.Client{CtrlClient: fakeClient},
		Context:   context.Background(),
		Namespace: "default",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, result := range results {
		for _, failure := range result.Error {
			if failure.Text == "HTTPRoute 'default/foohttproute' can't be attached on Gateway 'default/gatewayname', selector labels do not match HTTProute's labels." ||
				failure.Text == "HTTPRoute 'default/foohttproute' can't be attached on Gateway 'default/gatewayname', namespace default labels do not match the listener selector." {
				t.Fatalf("namespace labels match the selector, got %q", failure.Text)
			}
		}
	}
}

func TestHTTPRouteSelectorDoesNotUseRouteLabels(t *testing.T) {
	backendName := gtwapi.ObjectName("foobackend")
	gtwName := gtwapi.ObjectName("gatewayname")
	gtwNamespace := gtwapi.Namespace("default")
	svcPort := gtwapi.PortNumber(1027)

	route := BuildHTTPRoute(backendName, gtwName, gtwNamespace, &svcPort, "default")
	route.Labels = map[string]string{"foo": "bar"}
	gateway := BuildRouteGateway("default", "gatewayname", "Selector")
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "default"}}

	scheme := scheme.Scheme
	if err := gtwapi.Install(scheme); err != nil {
		t.Fatal(err)
	}
	if err := apiextensionsv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	fakeClient := fakeclient.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(&route, &gateway, namespace).Build()

	results, err := HTTPRouteAnalyzer{}.Analyze(common.Analyzer{
		Client:    &kubernetes.Client{CtrlClient: fakeClient},
		Context:   context.Background(),
		Namespace: "default",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "HTTPRoute 'default/foohttproute' can't be attached on Gateway 'default/gatewayname', namespace default labels do not match the listener selector."
	for _, result := range results {
		for _, failure := range result.Error {
			if failure.Text == want {
				return
			}
		}
	}
	t.Fatalf("expected %q", want)
}

func TestHTTPRouteNilAllowedRoutesFromDoesNotPanic(t *testing.T) {
	backendName := gtwapi.ObjectName("foobackend")
	gtwName := gtwapi.ObjectName("gatewayname")
	gtwNamespace := gtwapi.Namespace("default")
	svcPort := gtwapi.PortNumber(1027)

	route := BuildHTTPRoute(backendName, gtwName, gtwNamespace, &svcPort, "default")
	gateway := BuildRouteGateway("default", "gatewayname", "Same")
	gateway.Spec.Listeners[0].AllowedRoutes.Namespaces.From = nil

	scheme := scheme.Scheme
	if err := gtwapi.Install(scheme); err != nil {
		t.Fatal(err)
	}
	if err := apiextensionsv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	fakeClient := fakeclient.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(&route, &gateway).Build()

	results, err := HTTPRouteAnalyzer{}.Analyze(common.Analyzer{
		Client:    &kubernetes.Client{CtrlClient: fakeClient},
		Context:   context.Background(),
		Namespace: "default",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, result := range results {
		for _, failure := range result.Error {
			if failure.Text == "HTTPRoute 'default/foohttproute' is deployed in a different namespace from Gateway 'default/gatewayname' which only allows HTTPRoutes from its namespace." {
				t.Fatalf("nil From defaults to Same, got %q", failure.Text)
			}
		}
	}
}

func TestHTTPRouteAnalyzerNamespaceFilter(t *testing.T) {
	backendName := gtwapi.ObjectName("foobackend")
	gtwName := gtwapi.ObjectName("missing")
	svcPort := gtwapi.PortNumber(1027)
	inNamespace := BuildHTTPRoute(backendName, gtwName, "default", &svcPort, "default")
	other := BuildHTTPRoute(backendName, gtwName, "other", &svcPort, "other")
	other.Name = "otherroute"

	scheme := scheme.Scheme
	if err := gtwapi.Install(scheme); err != nil {
		t.Fatal(err)
	}
	if err := apiextensionsv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	fakeClient := fakeclient.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(&inNamespace, &other).Build()

	results, err := HTTPRouteAnalyzer{}.Analyze(common.Analyzer{
		Client:    &kubernetes.Client{CtrlClient: fakeClient},
		Context:   context.Background(),
		Namespace: "default",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].Name != "default/foohttproute" {
		names := make([]string, 0, len(results))
		for _, result := range results {
			names = append(names, result.Name)
		}
		t.Fatalf("expected only default/foohttproute, got %v", names)
	}
}

// The names in a failure's text must be listed in its Sensitive values,
// otherwise --anonymize sends them to the AI backend unmasked.
func TestHTTPRouteMissingReferencesAreSensitive(t *testing.T) {
	svcPort := gtwapi.PortNumber(1027)
	route := BuildHTTPRoute("missing-svc", "missing-gw", "gw-ns", &svcPort, "default")

	s := scheme.Scheme
	if err := gtwapi.Install(s); err != nil {
		t.Fatal(err)
	}
	fakeClient := fakeclient.NewClientBuilder().WithScheme(s).WithRuntimeObjects(&route).Build()

	config := common.Analyzer{
		Client: &kubernetes.Client{
			CtrlClient: fakeClient,
		},
		Context:   context.Background(),
		Namespace: "default",
	}
	results, err := HTTPRouteAnalyzer{}.Analyze(config)
	if err != nil {
		t.Fatal(err)
	}

	want := map[string][]string{
		"HTTPRoute uses the Gateway 'gw-ns/missing-gw' which does not exist in the same namespace.": {"gw-ns", "missing-gw"},
		"HTTPRoute uses the Service 'default/missing-svc' which does not exist.":                    {"default", "missing-svc"},
	}
	found := 0
	for _, result := range results {
		for _, failure := range result.Error {
			names, ok := want[failure.Text]
			if !ok {
				continue
			}
			found++
			for _, name := range names {
				if !hasMaskedSensitive(failure.Sensitive, name) {
					t.Errorf("failure %q: %q is not in its masked Sensitive values: %+v", failure.Text, name, failure.Sensitive)
				}
			}
		}
	}
	if found != len(want) {
		t.Fatalf("expected %d failures, found %d: %+v", len(want), found, results)
	}
}

func hasMaskedSensitive(sensitive []common.Sensitive, value string) bool {
	for _, s := range sensitive {
		if s.Unmasked == value && s.Masked != "" && s.Masked != value {
			return true
		}
	}
	return false
}

// A backendRef's namespace names where the Service lives; only an unset
// namespace means the route's own. The Service must be looked up there, not
// in the route's namespace.
func TestHTTPRouteBackendRefNamespace(t *testing.T) {
	namespace := func(s string) *gtwapi.Namespace {
		ns := gtwapi.Namespace(s)
		return &ns
	}
	service := func(ns string, port int32) *corev1.Service {
		return &corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Name: "foobackend", Namespace: ns},
			Spec:       corev1.ServiceSpec{Ports: []corev1.ServicePort{{Name: "http", Port: port}}},
		}
	}
	tests := []struct {
		name             string
		backendNamespace *gtwapi.Namespace
		port             gtwapi.PortNumber
		services         []runtime.Object
		want             []string
	}{
		{
			name:             "service exists in the backendRef namespace",
			backendNamespace: namespace("backend"),
			port:             80,
			services:         []runtime.Object{service("backend", 80)},
		},
		{
			name:             "service only exists in the route namespace",
			backendNamespace: namespace("backend"),
			port:             80,
			services:         []runtime.Object{service("default", 80)},
			want:             []string{"HTTPRoute uses the Service 'backend/foobackend' which does not exist."},
		},
		{
			name:             "port is checked against the service in the backendRef namespace",
			backendNamespace: namespace("backend"),
			port:             1027,
			services:         []runtime.Object{service("backend", 80), service("default", 1027)},
			want:             []string{"HTTPRoute's backend service 'foobackend' is using port '1027' but the corresponding K8s service 'backend/foobackend' isn't configured with the same port."},
		},
		{
			name:     "unset namespace means the route namespace",
			port:     80,
			services: []runtime.Object{service("default", 80)},
		},
		{
			name:             "empty namespace means the route namespace",
			backendNamespace: namespace(""),
			port:             80,
			services:         []runtime.Object{service("default", 80)},
		},
	}

	s := scheme.Scheme
	if err := gtwapi.Install(s); err != nil {
		t.Fatal(err)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			port := tt.port
			route := BuildHTTPRoute("foobackend", "gatewayname", "default", &port, "default")
			route.Spec.Rules[0].BackendRefs[0].Namespace = tt.backendNamespace
			gateway := BuildRouteGateway("default", "gatewayname", "Same")
			objects := append([]runtime.Object{&route, &gateway}, tt.services...)
			fakeClient := fakeclient.NewClientBuilder().WithScheme(s).WithRuntimeObjects(objects...).Build()

			results, err := HTTPRouteAnalyzer{}.Analyze(common.Analyzer{
				Client:    &kubernetes.Client{CtrlClient: fakeClient},
				Context:   context.Background(),
				Namespace: "default",
			})
			if err != nil {
				t.Fatal(err)
			}

			var got []string
			for _, result := range results {
				for _, failure := range result.Error {
					got = append(got, failure.Text)
				}
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("failures = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestHTTPRouteBackendGetErrorIsNotCheckedAgainstPreviousService(t *testing.T) {
	s := scheme.Scheme
	if err := gtwapi.Install(s); err != nil {
		t.Fatal(err)
	}
	port := gtwapi.PortNumber(80)
	route := BuildHTTPRoute("foobackend", "gatewayname", "default", &port, "default")
	// A second backend in a namespace the user's RBAC doesn't cover, on a port
	// the first backend's Service doesn't expose.
	otherNamespace := gtwapi.Namespace("backend")
	otherPort := gtwapi.PortNumber(1027)
	otherBackend := route.Spec.Rules[0].BackendRefs[0].DeepCopy()
	otherBackend.Namespace = &otherNamespace
	otherBackend.Port = &otherPort
	route.Spec.Rules[0].BackendRefs = append(route.Spec.Rules[0].BackendRefs, *otherBackend)
	gateway := BuildRouteGateway("default", "gatewayname", "Same")
	service := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "foobackend", Namespace: "default"},
		Spec:       corev1.ServiceSpec{Ports: []corev1.ServicePort{{Name: "http", Port: 80}}},
	}
	fakeClient := fakeclient.NewClientBuilder().
		WithScheme(s).
		WithRuntimeObjects(&route, &gateway, service).
		WithInterceptorFuncs(interceptor.Funcs{
			Get: func(ctx context.Context, c ctrl.WithWatch, key ctrl.ObjectKey, obj ctrl.Object, opts ...ctrl.GetOption) error {
				if _, ok := obj.(*corev1.Service); ok && key.Namespace == "backend" {
					return apierrors.NewForbidden(schema.GroupResource{Resource: "services"}, key.Name, nil)
				}
				return c.Get(ctx, key, obj, opts...)
			},
		}).
		Build()

	results, err := HTTPRouteAnalyzer{}.Analyze(common.Analyzer{
		Client:    &kubernetes.Client{CtrlClient: fakeClient},
		Context:   context.Background(),
		Namespace: "default",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 0 {
		t.Fatalf("results = %+v, want none", results)
	}
}

func TestHTTPRouteParentRefGroupKind(t *testing.T) {
	group := func(s string) *gtwapi.Group {
		g := gtwapi.Group(s)
		return &g
	}
	kind := func(s string) *gtwapi.Kind {
		k := gtwapi.Kind(s)
		return &k
	}
	tests := []struct {
		name  string
		group *gtwapi.Group
		kind  *gtwapi.Kind
		want  []string
	}{
		{
			name: "unset group and kind default to a Gateway",
			want: []string{"HTTPRoute uses the Gateway 'default/mesh-svc' which does not exist in the same namespace."},
		},
		{
			name:  "explicit Gateway is checked",
			group: group(gtwapi.GroupName),
			kind:  kind("Gateway"),
			want:  []string{"HTTPRoute uses the Gateway 'default/mesh-svc' which does not exist in the same namespace."},
		},
		{
			name:  "GAMMA Service parent is not looked up as a Gateway",
			group: group(""),
			kind:  kind("Service"),
		},
		{
			name:  "Gateway kind in another group is not looked up as a Gateway",
			group: group("example.com"),
			kind:  kind("Gateway"),
		},
	}

	s := scheme.Scheme
	if err := gtwapi.Install(s); err != nil {
		t.Fatal(err)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			port := gtwapi.PortNumber(80)
			route := BuildHTTPRoute("foobackend", "mesh-svc", "default", &port, "default")
			route.Spec.ParentRefs[0].Group = tt.group
			route.Spec.ParentRefs[0].Kind = tt.kind
			objects := []runtime.Object{
				&route,
				// The parent Service of a GAMMA route, which is also the backend.
				&corev1.Service{
					ObjectMeta: metav1.ObjectMeta{Name: "mesh-svc", Namespace: "default"},
					Spec:       corev1.ServiceSpec{Ports: []corev1.ServicePort{{Name: "http", Port: 80}}},
				},
				&corev1.Service{
					ObjectMeta: metav1.ObjectMeta{Name: "foobackend", Namespace: "default"},
					Spec:       corev1.ServiceSpec{Ports: []corev1.ServicePort{{Name: "http", Port: 80}}},
				},
			}
			fakeClient := fakeclient.NewClientBuilder().WithScheme(s).WithRuntimeObjects(objects...).Build()

			results, err := HTTPRouteAnalyzer{}.Analyze(common.Analyzer{
				Client:    &kubernetes.Client{CtrlClient: fakeClient},
				Context:   context.Background(),
				Namespace: "default",
			})
			if err != nil {
				t.Fatal(err)
			}

			var got []string
			for _, result := range results {
				for _, failure := range result.Error {
					got = append(got, failure.Text)
				}
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("failures = %q, want %q", got, tt.want)
			}
		})
	}
}

// Only core Services are checked as backendRefs. A ref to another Group/Kind,
// such as Envoy Gateway's gateway.envoyproxy.io/Backend, must not be reported
// as a missing Service, while a missing core Service still is.
func TestHTTPRouteBackendRefGroupKind(t *testing.T) {
	ptr := func(s string) *string { return &s }
	tests := []struct {
		name        string
		group       *string
		kind        *string
		wantMissing bool
	}{
		{name: "envoy gateway Backend", group: ptr("gateway.envoyproxy.io"), kind: ptr("Backend"), wantMissing: false},
		{name: "non-core group with Service kind", group: ptr("example.com"), kind: ptr("Service"), wantMissing: false},
		{name: "core group with other kind", group: ptr(""), kind: ptr("ServiceImport"), wantMissing: false},
		{name: "unset group and kind default to Service", wantMissing: true},
		{name: "explicit core Service", group: ptr(""), kind: ptr("Service"), wantMissing: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			route := BuildHTTPRoute("missing-backend", "gatewayname", "default", nil, "default")
			ref := &route.Spec.Rules[0].BackendRefs[0].BackendObjectReference
			if tt.group != nil {
				group := gtwapi.Group(*tt.group)
				ref.Group = &group
			}
			if tt.kind != nil {
				kind := gtwapi.Kind(*tt.kind)
				ref.Kind = &kind
			}
			gateway := BuildRouteGateway("default", "gatewayname", "All")

			scheme := scheme.Scheme
			if err := gtwapi.Install(scheme); err != nil {
				t.Fatal(err)
			}
			if err := apiextensionsv1.AddToScheme(scheme); err != nil {
				t.Fatal(err)
			}
			fakeClient := fakeclient.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(&route, &gateway).Build()

			results, err := HTTPRouteAnalyzer{}.Analyze(common.Analyzer{
				Client:    &kubernetes.Client{CtrlClient: fakeClient},
				Context:   context.Background(),
				Namespace: "default",
			})
			if err != nil {
				t.Fatal(err)
			}

			gotMissing := false
			for _, result := range results {
				for _, failure := range result.Error {
					if strings.Contains(failure.Text, "uses the Service 'default/missing-backend' which does not exist") {
						gotMissing = true
					}
				}
			}
			if gotMissing != tt.wantMissing {
				t.Fatalf("missing-Service failure reported = %v, want %v", gotMissing, tt.wantMissing)
			}
		})
	}
}

func TestHTTPRouteGatewayGetErrorIsNotCheckedAgainstPreviousGateway(t *testing.T) {
	s := scheme.Scheme
	if err := gtwapi.Install(s); err != nil {
		t.Fatal(err)
	}
	port := gtwapi.PortNumber(80)
	// The first parent Gateway only admits routes from its own namespace, so
	// the route is rightly reported once for it.
	route := BuildHTTPRoute("foobackend", "gatewayname", "differentnamespace", &port, "default")
	// The second parent Gateway lives in a namespace the user's RBAC doesn't
	// cover, so it can't be read and must not be checked at all.
	restricted := gtwapi.Namespace("restricted")
	route.Spec.ParentRefs = append(route.Spec.ParentRefs, gtwapi.ParentReference{
		Name:      "gatewayname",
		Namespace: &restricted,
	})
	gateway := BuildRouteGateway("differentnamespace", "gatewayname", "Same")
	service := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "foobackend", Namespace: "default"},
		Spec:       corev1.ServiceSpec{Ports: []corev1.ServicePort{{Name: "http", Port: 80}}},
	}
	fakeClient := fakeclient.NewClientBuilder().
		WithScheme(s).
		WithRuntimeObjects(&route, &gateway, service).
		WithInterceptorFuncs(interceptor.Funcs{
			Get: func(ctx context.Context, c ctrl.WithWatch, key ctrl.ObjectKey, obj ctrl.Object, opts ...ctrl.GetOption) error {
				if _, ok := obj.(*gtwapi.Gateway); ok && key.Namespace == "restricted" {
					return apierrors.NewForbidden(schema.GroupResource{Group: gtwapi.GroupName, Resource: "gateways"}, key.Name, nil)
				}
				return c.Get(ctx, key, obj, opts...)
			},
		}).
		Build()

	results, err := HTTPRouteAnalyzer{}.Analyze(common.Analyzer{
		Client:    &kubernetes.Client{CtrlClient: fakeClient},
		Context:   context.Background(),
		Namespace: "default",
	})
	if err != nil {
		t.Fatal(err)
	}

	var got []string
	for _, result := range results {
		for _, failure := range result.Error {
			got = append(got, failure.Text)
		}
	}
	want := []string{
		"HTTPRoute 'default/foohttproute' is deployed in a different namespace from Gateway 'differentnamespace/gatewayname' which only allows HTTPRoutes from its namespace.",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("failures = %q, want %q", got, want)
	}
}

func TestHTTPRouteSelectorNamespaceGetErrors(t *testing.T) {
	s := scheme.Scheme
	if err := gtwapi.Install(s); err != nil {
		t.Fatal(err)
	}
	mismatchFailure := "HTTPRoute 'default/foohttproute' can't be attached on Gateway 'default/gatewayname', namespace default labels do not match the listener selector."
	tests := []struct {
		name      string
		namespace *corev1.Namespace
		getErr    error
		want      []string
	}{
		{
			name:   "403 Forbidden on Namespace Get produces no false positive",
			getErr: apierrors.NewForbidden(schema.GroupResource{Resource: "namespaces"}, "default", nil),
		},
		{
			name:   "503 ServiceUnavailable on Namespace Get produces no false positive",
			getErr: apierrors.NewServiceUnavailable("apiserver unavailable"),
		},
		{
			name: "404 NotFound on Namespace Get still reports mismatch",
			want: []string{mismatchFailure},
		},
		{
			name: "readable Namespace with non-matching labels still reports mismatch",
			namespace: &corev1.Namespace{
				ObjectMeta: metav1.ObjectMeta{
					Name:   "default",
					Labels: map[string]string{"foo": "other"},
				},
			},
			want: []string{mismatchFailure},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			port := gtwapi.PortNumber(80)
			route := BuildHTTPRoute("foobackend", "gatewayname", "default", &port, "default")
			gateway := BuildRouteGateway("default", "gatewayname", "Selector")
			service := &corev1.Service{
				ObjectMeta: metav1.ObjectMeta{Name: "foobackend", Namespace: "default"},
				Spec:       corev1.ServiceSpec{Ports: []corev1.ServicePort{{Name: "http", Port: 80}}},
			}
			objects := []runtime.Object{&route, &gateway, service}
			if tt.namespace != nil {
				objects = append(objects, tt.namespace)
			}

			builder := fakeclient.NewClientBuilder().WithScheme(s).WithRuntimeObjects(objects...)
			if tt.getErr != nil {
				getErr := tt.getErr
				builder = builder.WithInterceptorFuncs(interceptor.Funcs{
					Get: func(ctx context.Context, c ctrl.WithWatch, key ctrl.ObjectKey, obj ctrl.Object, opts ...ctrl.GetOption) error {
						if _, ok := obj.(*corev1.Namespace); ok && key.Name == "default" {
							return getErr
						}
						return c.Get(ctx, key, obj, opts...)
					},
				})
			}

			results, err := HTTPRouteAnalyzer{}.Analyze(common.Analyzer{
				Client:    &kubernetes.Client{CtrlClient: builder.Build()},
				Context:   context.Background(),
				Namespace: "default",
			})
			if err != nil {
				t.Fatal(err)
			}

			var got []string
			for _, result := range results {
				for _, failure := range result.Error {
					got = append(got, failure.Text)
				}
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("failures = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestHTTPRouteParentRefListenerSelection(t *testing.T) {
	sectionName := func(s string) *gtwapi.SectionName {
		n := gtwapi.SectionName(s)
		return &n
	}
	portNumber := func(p int32) *gtwapi.PortNumber {
		n := gtwapi.PortNumber(p)
		return &n
	}
	fromSame := gtwapi.NamespacesFromSame
	fromAll := gtwapi.NamespacesFromAll
	fromSelector := gtwapi.NamespacesFromSelector
	sameListener := gtwapi.Listener{
		Name:          "internal",
		Port:          80,
		Protocol:      gtwapi.HTTPProtocolType,
		AllowedRoutes: &gtwapi.AllowedRoutes{Namespaces: &gtwapi.RouteNamespaces{From: &fromSame}},
	}
	allListener := gtwapi.Listener{
		Name:          "public",
		Port:          8080,
		Protocol:      gtwapi.HTTPProtocolType,
		AllowedRoutes: &gtwapi.AllowedRoutes{Namespaces: &gtwapi.RouteNamespaces{From: &fromAll}},
	}
	selectorListener := gtwapi.Listener{
		Name:     "partners",
		Port:     8443,
		Protocol: gtwapi.HTTPProtocolType,
		AllowedRoutes: &gtwapi.AllowedRoutes{Namespaces: &gtwapi.RouteNamespaces{
			From:     &fromSelector,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"foo": "bar"}},
		}},
	}
	sameFailure := "HTTPRoute 'default/foohttproute' is deployed in a different namespace from Gateway 'differentnamespace/gatewayname' which only allows HTTPRoutes from its namespace."
	selectorFailure := "HTTPRoute 'default/foohttproute' can't be attached on Gateway 'differentnamespace/gatewayname', namespace default labels do not match the listener selector."
	noListenerFailure := "HTTPRoute 'default/foohttproute' can't be attached on Gateway 'differentnamespace/gatewayname', which has no listener with "

	tests := []struct {
		name        string
		listeners   []gtwapi.Listener
		sectionName *gtwapi.SectionName
		port        *gtwapi.PortNumber
		want        []string
	}{
		{
			name:      "whole Gateway is attached when one listener accepts the route",
			listeners: []gtwapi.Listener{sameListener, allListener},
		},
		{
			name:      "whole Gateway is reported when no listener accepts the route",
			listeners: []gtwapi.Listener{sameListener, selectorListener},
			want:      []string{sameFailure, selectorFailure},
		},
		{
			name:        "sectionName selects the accepting listener",
			listeners:   []gtwapi.Listener{sameListener, allListener},
			sectionName: sectionName("public"),
		},
		{
			name:        "sectionName selects the rejecting listener",
			listeners:   []gtwapi.Listener{sameListener, allListener},
			sectionName: sectionName("internal"),
			want:        []string{sameFailure},
		},
		{
			name:        "sectionName leaves out the other rejecting listener",
			listeners:   []gtwapi.Listener{sameListener, selectorListener},
			sectionName: sectionName("partners"),
			want:        []string{selectorFailure},
		},
		{
			name:      "port selects the accepting listener",
			listeners: []gtwapi.Listener{sameListener, allListener},
			port:      portNumber(8080),
		},
		{
			name:      "port selects the rejecting listener",
			listeners: []gtwapi.Listener{sameListener, allListener},
			port:      portNumber(80),
			want:      []string{sameFailure},
		},
		{
			name:        "sectionName matches no listener",
			listeners:   []gtwapi.Listener{sameListener, allListener},
			sectionName: sectionName("missing"),
			want:        []string{noListenerFailure + "name 'missing'."},
		},
		{
			name:      "port matches no listener",
			listeners: []gtwapi.Listener{sameListener, allListener},
			port:      portNumber(9090),
			want:      []string{noListenerFailure + "port 9090."},
		},
		{
			name:        "sectionName and port match different listeners",
			listeners:   []gtwapi.Listener{sameListener, allListener},
			sectionName: sectionName("public"),
			port:        portNumber(80),
			want:        []string{noListenerFailure + "name 'public' and port 80."},
		},
		{
			name: "whole Gateway without listeners is not reported",
		},
	}

	s := scheme.Scheme
	if err := gtwapi.Install(s); err != nil {
		t.Fatal(err)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			port := gtwapi.PortNumber(80)
			route := BuildHTTPRoute("foobackend", "gatewayname", "differentnamespace", &port, "default")
			route.Spec.ParentRefs[0].SectionName = tt.sectionName
			route.Spec.ParentRefs[0].Port = tt.port
			gateway := BuildRouteGateway("differentnamespace", "gatewayname", "Same")
			gateway.Spec.Listeners = tt.listeners
			objects := []runtime.Object{
				&route,
				&gateway,
				&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "default"}},
				&corev1.Service{
					ObjectMeta: metav1.ObjectMeta{Name: "foobackend", Namespace: "default"},
					Spec:       corev1.ServiceSpec{Ports: []corev1.ServicePort{{Name: "http", Port: 80}}},
				},
			}
			fakeClient := fakeclient.NewClientBuilder().WithScheme(s).WithRuntimeObjects(objects...).Build()

			results, err := HTTPRouteAnalyzer{}.Analyze(common.Analyzer{
				Client:    &kubernetes.Client{CtrlClient: fakeClient},
				Context:   context.Background(),
				Namespace: "default",
			})
			if err != nil {
				t.Fatal(err)
			}

			var got []string
			for _, result := range results {
				for _, failure := range result.Error {
					got = append(got, failure.Text)
				}
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("failures = %q, want %q", got, tt.want)
			}
		})
	}
}
