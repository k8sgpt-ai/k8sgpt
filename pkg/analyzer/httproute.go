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

package analyzer

import (
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/fields"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/util"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	ctrl "sigs.k8s.io/controller-runtime/pkg/client"
	gtwapi "sigs.k8s.io/gateway-api/apis/v1"
)

type HTTPRouteAnalyzer struct{}

// Gateway analyser will analyse all different Kinds and search for missing object dependencies
func (HTTPRouteAnalyzer) Analyze(a common.Analyzer) ([]common.Result, error) {

	kind := "HTTPRoute"
	AnalyzerErrorsMetric.DeletePartialMatch(map[string]string{
		"analyzer_name": kind,
	})

	routeList := &gtwapi.HTTPRouteList{}
	gtw := &gtwapi.Gateway{}
	service := &corev1.Service{}
	client := a.Client.CtrlClient

	labelSelector, err := util.LabelStrToSelector(a.LabelSelector)
	if err != nil {
		return nil, err
	}
	listOpts := &ctrl.ListOptions{LabelSelector: labelSelector}
	// Same push-down as the typed analyzers: the CtrlClient is a direct
	// (uncached) client, so a field selector is served by the API server.
	if a.ResourceName != "" {
		listOpts.FieldSelector = fields.OneTermEqualSelector("metadata.name", a.ResourceName)
	}
	if a.Namespace != "" {
		listOpts.Namespace = a.Namespace
	}
	if err := client.List(a.Context, routeList, listOpts); err != nil {
		return nil, err
	}
	var preAnalysis = map[string]common.PreAnalysis{}

	// Find all unhealthy gateway Classes
	for _, route := range routeList.Items {
		var failures []common.Failure

		// Check if Gateways exists in the same or designated namespace
		// TODO: when meshes and ClusterIp options are adopted we can add more checks
		// e.g Service Port matching
		for _, gtwref := range route.Spec.ParentRefs {
			// Only Gateway parents are checked here. A parentRef can also
			// point to a Service (GAMMA, service mesh routing), which must
			// not be looked up as a Gateway.
			if !isGatewayParentRef(gtwref) {
				continue
			}
			namespace := route.Namespace
			if gtwref.Namespace != nil {
				namespace = string(*gtwref.Namespace)
			}
			err := client.Get(a.Context, ctrl.ObjectKey{Namespace: namespace, Name: string(gtwref.Name)}, gtw, &ctrl.GetOptions{})
			if errors.IsNotFound(err) {
				failures = append(failures, common.Failure{
					Text: fmt.Sprintf(
						"HTTPRoute uses the Gateway '%s/%s' which does not exist in the same namespace.",
						namespace,
						gtwref.Name,
					),
					Sensitive: []common.Sensitive{
						{
							Unmasked: namespace,
							Masked:   util.MaskString(namespace),
						},
						{
							Unmasked: string(gtwref.Name),
							Masked:   util.MaskString(string(gtwref.Name)),
						},
					},
				})
			} else if err != nil {
				// Any other error (e.g. Forbidden when RBAC doesn't cover the
				// Gateway's namespace) leaves `gtw` holding the previously read
				// Gateway, so there are no listeners to check the route against.
				continue
			} else {
				// Check if the aforementioned Gateway allows the HTTPRoutes from the route's namespace.
				// Only the listeners the parentRef selects count, and the route is
				// attached as soon as one of them accepts it, so their failures are
				// reported only when none does.
				var listenerFailures []common.Failure
				selected := false
				accepted := false
				for _, listener := range gtw.Spec.Listeners {
					if !parentRefSelectsListener(gtwref, listener) {
						continue
					}
					selected = true
					rejections := len(listenerFailures)
					if listener.AllowedRoutes != nil && listener.AllowedRoutes.Namespaces != nil {
						// From defaults to Same. A nil pointer here is an object
						// the API server did not default, not a reason to panic.
						from := gtwapi.NamespacesFromSame
						if listener.AllowedRoutes.Namespaces.From != nil {
							from = *listener.AllowedRoutes.Namespaces.From
						}
						switch from {
						case gtwapi.NamespacesFromSame:
							// check if Gateway is in the same namespace
							if route.Namespace != gtw.Namespace {
								listenerFailures = append(listenerFailures, common.Failure{
									Text: fmt.Sprintf("HTTPRoute '%s/%s' is deployed in a different namespace from Gateway '%s/%s' which only allows HTTPRoutes from its namespace.",
										route.Namespace,
										route.Name,
										gtw.Namespace,
										gtw.Name,
									),
									Sensitive: []common.Sensitive{
										{
											Unmasked: route.Namespace,
											Masked:   util.MaskString(route.Namespace),
										},
										{
											Unmasked: route.Name,
											Masked:   util.MaskString(route.Name),
										},
										{
											Unmasked: gtw.Namespace,
											Masked:   util.MaskString(gtw.Namespace),
										},
										{
											Unmasked: gtw.Name,
											Masked:   util.MaskString(gtw.Name),
										},
									},
								})
							}
						case gtwapi.NamespacesFromSelector:
							// The selector matches the route's namespace, not the route.
							if !httpRouteNamespaceMatchesSelector(a, client, route.Namespace, listener.AllowedRoutes.Namespaces.Selector) {
								listenerFailures = append(listenerFailures, common.Failure{
									Text: fmt.Sprintf(
										"HTTPRoute '%s/%s' can't be attached on Gateway '%s/%s', namespace %s labels do not match the listener selector.",
										route.Namespace,
										route.Name,
										gtw.Namespace,
										gtw.Name,
										route.Namespace,
									),
									Sensitive: []common.Sensitive{
										{
											Unmasked: route.Namespace,
											Masked:   util.MaskString(route.Namespace),
										},
										{
											Unmasked: route.Name,
											Masked:   util.MaskString(route.Name),
										},
										{
											Unmasked: gtw.Namespace,
											Masked:   util.MaskString(gtw.Namespace),
										},
										{
											Unmasked: gtw.Name,
											Masked:   util.MaskString(gtw.Name),
										},
									},
								})

							}

						}
					}
					if len(listenerFailures) == rejections {
						accepted = true
					}
				}
				if target := parentRefListenerTarget(gtwref); !selected && target != "" {
					failures = append(failures, common.Failure{
						Text: fmt.Sprintf(
							"HTTPRoute '%s/%s' can't be attached on Gateway '%s/%s', which has no listener with %s.",
							route.Namespace,
							route.Name,
							gtw.Namespace,
							gtw.Name,
							target,
						),
						Sensitive: []common.Sensitive{
							{
								Unmasked: route.Namespace,
								Masked:   util.MaskString(route.Namespace),
							},
							{
								Unmasked: route.Name,
								Masked:   util.MaskString(route.Name),
							},
							{
								Unmasked: gtw.Namespace,
								Masked:   util.MaskString(gtw.Namespace),
							},
							{
								Unmasked: gtw.Name,
								Masked:   util.MaskString(gtw.Name),
							},
						},
					})
				} else if !accepted {
					failures = append(failures, listenerFailures...)
				}
			}

		}
		// Check if the Backends are valid services and ports are matching with services Ports
		for _, rule := range route.Spec.Rules {
			for _, backend := range rule.BackendRefs {
				// Only core Kubernetes Services are validated here. Backends that
				// reference a different Group/Kind (e.g. Envoy Gateway's
				// gateway.envoyproxy.io/Backend) are not Services and must be
				// skipped, otherwise they are falsely reported as missing Services.
				if (backend.Group != nil && *backend.Group != "") ||
					(backend.Kind != nil && *backend.Kind != "Service") {
					continue
				}
				// A backendRef may name a Service in another namespace (allowed by a
				// ReferenceGrant there); only an unset namespace means the route's own.
				backendNamespace := route.Namespace
				if backend.Namespace != nil && *backend.Namespace != "" {
					backendNamespace = string(*backend.Namespace)
				}
				err := client.Get(a.Context, ctrl.ObjectKey{Namespace: backendNamespace, Name: string(backend.Name)}, service, &ctrl.GetOptions{})
				if errors.IsNotFound(err) {
					failures = append(failures, common.Failure{
						Text: fmt.Sprintf(
							"HTTPRoute uses the Service '%s/%s' which does not exist.",
							backendNamespace,
							backend.Name,
						),
						Sensitive: []common.Sensitive{
							{
								Unmasked: backendNamespace,
								Masked:   util.MaskString(backendNamespace),
							},
							{
								Unmasked: string(backend.Name),
								Masked:   util.MaskString(string(backend.Name)),
							},
						},
					})
				} else if err != nil {
					// Any other error (e.g. Forbidden when RBAC doesn't cover the
					// backend's namespace) leaves `service` holding the previous
					// backend's Service, so there is nothing to check the port against.
					continue
				} else {
					// Port is optional on a backendRef; skip the port check when
					// it is unset rather than dereferencing a nil pointer.
					if backend.Port == nil {
						continue
					}
					portMatch := false
					for _, svcPort := range service.Spec.Ports {
						if int32(*backend.Port) == svcPort.Port {
							portMatch = true
						}
					}
					if !portMatch {
						failures = append(failures, common.Failure{
							Text: fmt.Sprintf(
								"HTTPRoute's backend service '%s' is using port '%d' but the corresponding K8s service '%s/%s' isn't configured with the same port.",
								backend.Name,
								int32(*backend.Port),
								service.Namespace,
								service.Name,
							),
							Sensitive: []common.Sensitive{
								{
									Unmasked: string(backend.Name),
									Masked:   util.MaskString(string(backend.Name)),
								},
								{
									Unmasked: service.Name,
									Masked:   util.MaskString(service.Name),
								},
								{
									Unmasked: service.Namespace,
									Masked:   util.MaskString(service.Namespace),
								},
							},
						})
					}
				}
			}
		}
		if len(failures) > 0 {
			preAnalysis[fmt.Sprintf("%s/%s", route.Namespace, route.Name)] = common.PreAnalysis{
				HTTPRoute:      route,
				FailureDetails: failures,
			}
			AnalyzerErrorsMetric.WithLabelValues(kind, route.Name, route.Namespace).Set(float64(len(failures)))
		}
	}
	for key, value := range preAnalysis {
		var currentAnalysis = common.Result{
			Kind:  kind,
			Name:  key,
			Error: value.FailureDetails,
		}
		a.Results = append(a.Results, currentAnalysis)
	}
	return a.Results, nil

}

// isGatewayParentRef reports whether ref points to a Gateway. Group and Kind
// default to gateway.networking.k8s.io and Gateway when unset.
func isGatewayParentRef(ref gtwapi.ParentReference) bool {
	if ref.Group != nil && string(*ref.Group) != gtwapi.GroupName {
		return false
	}
	if ref.Kind != nil && string(*ref.Kind) != "Gateway" {
		return false
	}
	return true
}

// parentRefSelectsListener reports whether a Gateway parentRef targets
// listener. sectionName is the listener name and port the listener port; an
// unset field selects every listener, and when both are set the listener has
// to match both.
func parentRefSelectsListener(ref gtwapi.ParentReference, listener gtwapi.Listener) bool {
	if ref.SectionName != nil && *ref.SectionName != "" && *ref.SectionName != listener.Name {
		return false
	}
	if ref.Port != nil && *ref.Port != listener.Port {
		return false
	}
	return true
}

// parentRefListenerTarget describes the sectionName and port a Gateway
// parentRef sets, or returns "" when it sets neither and so refers to the whole
// Gateway.
func parentRefListenerTarget(ref gtwapi.ParentReference) string {
	var target []string
	if ref.SectionName != nil && *ref.SectionName != "" {
		target = append(target, fmt.Sprintf("name '%s'", *ref.SectionName))
	}
	if ref.Port != nil {
		target = append(target, fmt.Sprintf("port %d", *ref.Port))
	}
	return strings.Join(target, " and ")
}

// httpRouteNamespaceMatchesSelector reports whether namespaceName's labels
// satisfy selector. A nil or invalid selector or a confirmed NotFound namespace
// does not match. Any other lookup error (such as Forbidden under
// namespace-scoped RBAC or a transient API server error) leaves the namespace
// labels unreadable, so it returns true to avoid a false-positive mismatch.
func httpRouteNamespaceMatchesSelector(a common.Analyzer, client ctrl.Client, namespaceName string, selector *metav1.LabelSelector) bool {
	if selector == nil {
		return false
	}
	sel, err := metav1.LabelSelectorAsSelector(selector)
	if err != nil {
		return false
	}
	ns := &corev1.Namespace{}
	if err := client.Get(a.Context, ctrl.ObjectKey{Name: namespaceName}, ns); err != nil {
		return !errors.IsNotFound(err)
	}
	return sel.Matches(labels.Set(ns.Labels))
}
