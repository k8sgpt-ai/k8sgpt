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
	"strconv"
	"strings"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	"github.com/k8sgpt-ai/k8sgpt/pkg/util"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

type IngressAnalyzer struct{}

func (IngressAnalyzer) Analyze(a common.Analyzer) ([]common.Result, error) {

	kind := "Ingress"
	apiDoc := kubernetes.K8sApiReference{
		Kind: kind,
		ApiVersion: schema.GroupVersion{
			Group:   "networking",
			Version: "v1",
		},
		OpenapiSchema: a.OpenapiSchema,
	}

	AnalyzerErrorsMetric.DeletePartialMatch(map[string]string{
		"analyzer_name": kind,
	})

	list, err := a.Client.GetClient().NetworkingV1().Ingresses(a.Namespace).List(a.Context, a.ListOptions())
	if err != nil {
		return nil, err
	}

	var preAnalysis = map[string]common.PreAnalysis{}

	for _, ing := range list.Items {
		var failures []common.Failure

		// get ingressClassName
		ingressClassName := ing.Spec.IngressClassName
		if ingressClassName == nil {
			ingClassValue := ing.Annotations["kubernetes.io/ingress.class"]
			if ingClassValue == "" {
				doc := apiDoc.GetApiDocV2("spec.ingressClassName")

				failures = append(failures, common.Failure{
					Text:          fmt.Sprintf("Ingress %s/%s does not specify an Ingress class.", ing.Namespace, ing.Name),
					KubernetesDoc: doc,
					Sensitive: []common.Sensitive{
						{
							Unmasked: ing.Namespace,
							Masked:   util.MaskString(ing.Namespace),
						},
						{
							Unmasked: ing.Name,
							Masked:   util.MaskString(ing.Name),
						},
					},
				})
			} else {
				ingressClassName = &ingClassValue
			}
		}

		// check if ingressclass exist
		if ingressClassName != nil {
			// Skip validation for GKE built-in ingress classes that don't require
			// an IngressClass resource (they are recognized by the GKE ingress controller)
			if !isGKEBuiltInIngressClass(*ingressClassName) {
				_, err := a.Client.GetClient().NetworkingV1().IngressClasses().Get(a.Context, *ingressClassName, metav1.GetOptions{})
				if err != nil {
					doc := apiDoc.GetApiDocV2("spec.ingressClassName")

					failures = append(failures, common.Failure{
						Text:          fmt.Sprintf("Ingress uses the ingress class %s which does not exist.", *ingressClassName),
						KubernetesDoc: doc,
						Sensitive: []common.Sensitive{
							{
								Unmasked: *ingressClassName,
								Masked:   util.MaskString(*ingressClassName),
							},
						},
					})
				}
			}
		}

		// check default backend
		if ing.Spec.DefaultBackend != nil && ing.Spec.DefaultBackend.Service != nil && !isAnnotationBackend(ing.Spec.DefaultBackend.Service) {
			svc, err := a.Client.GetClient().CoreV1().Services(ing.Namespace).Get(a.Context, ing.Spec.DefaultBackend.Service.Name, metav1.GetOptions{})
			if err != nil {
				doc := apiDoc.GetApiDocV2("spec.defaultBackend.service")

				failures = append(failures, common.Failure{
					Text:          fmt.Sprintf("Ingress uses the default backend service %s/%s which does not exist.", ing.Namespace, ing.Spec.DefaultBackend.Service.Name),
					KubernetesDoc: doc,
					Sensitive: []common.Sensitive{
						{
							Unmasked: ing.Namespace,
							Masked:   util.MaskString(ing.Namespace),
						},
						{
							Unmasked: ing.Spec.DefaultBackend.Service.Name,
							Masked:   util.MaskString(ing.Spec.DefaultBackend.Service.Name),
						},
					},
				})
			}
			if err == nil && !serviceHasIngressPort(svc, ing.Spec.DefaultBackend.Service.Port) {
				doc := apiDoc.GetApiDocV2("spec.defaultBackend.service.port")
				failures = append(failures, missingServicePort(svc, ing.Spec.DefaultBackend.Service.Port, doc))
			}
		}

		// loop over rules
		for _, rule := range ing.Spec.Rules {
			// loop over HTTP paths
			if rule.HTTP != nil {
				for _, path := range rule.HTTP.Paths {
					// a path can point at a resource backend instead, in which case
					// there is no service to look up
					if path.Backend.Service == nil || isAnnotationBackend(path.Backend.Service) {
						continue
					}
					svc, err := a.Client.GetClient().CoreV1().Services(ing.Namespace).Get(a.Context, path.Backend.Service.Name, metav1.GetOptions{})
					if err != nil {
						doc := apiDoc.GetApiDocV2("spec.rules.http.paths.backend.service")

						failures = append(failures, common.Failure{
							Text:          fmt.Sprintf("Ingress uses the service %s/%s which does not exist.", ing.Namespace, path.Backend.Service.Name),
							KubernetesDoc: doc,
							Sensitive: []common.Sensitive{
								{
									Unmasked: ing.Namespace,
									Masked:   util.MaskString(ing.Namespace),
								},
								{
									Unmasked: path.Backend.Service.Name,
									Masked:   util.MaskString(path.Backend.Service.Name),
								},
							},
						})
					}
					if err == nil && !serviceHasIngressPort(svc, path.Backend.Service.Port) {
						doc := apiDoc.GetApiDocV2("spec.rules.http.paths.backend.service.port")
						failures = append(failures, missingServicePort(svc, path.Backend.Service.Port, doc))
					}
				}
			}
		}

		for _, tls := range ing.Spec.TLS {
			if tls.SecretName == "" {
				continue
			}
			_, err := a.Client.GetClient().CoreV1().Secrets(ing.Namespace).Get(a.Context, tls.SecretName, metav1.GetOptions{})
			if err != nil {
				doc := apiDoc.GetApiDocV2("spec.tls.secretName")

				failures = append(failures, common.Failure{
					Text:          fmt.Sprintf("Ingress uses the secret %s/%s as a TLS certificate which does not exist.", ing.Namespace, tls.SecretName),
					KubernetesDoc: doc,
					Sensitive: []common.Sensitive{
						{
							Unmasked: ing.Namespace,
							Masked:   util.MaskString(ing.Namespace),
						},
						{
							Unmasked: tls.SecretName,
							Masked:   util.MaskString(tls.SecretName),
						},
					},
				})
			}
		}
		if len(failures) > 0 {
			preAnalysis[fmt.Sprintf("%s/%s", ing.Namespace, ing.Name)] = common.PreAnalysis{
				Ingress:        ing,
				FailureDetails: failures,
			}
			AnalyzerErrorsMetric.WithLabelValues(kind, ing.Name, ing.Namespace).Set(float64(len(failures)))

		}

	}

	for key, value := range preAnalysis {
		var currentAnalysis = common.Result{
			Kind:  kind,
			Name:  key,
			Error: value.FailureDetails,
		}

		parent, found := util.GetParent(a.Client, value.Ingress.ObjectMeta)
		if found {
			currentAnalysis.ParentObject = parent
		}
		a.Results = append(a.Results, currentAnalysis)
	}

	return a.Results, nil
}

// isGKEBuiltInIngressClass returns true if the ingress class is a GKE built-in
// ingress class that does not require an IngressClass resource to be defined.
// GKE recognizes "gce" (external) and "gce-internal" (internal) as valid
// ingress classes without requiring explicit IngressClass resources.
func isGKEBuiltInIngressClass(className string) bool {
	return className == "gce" || className == "gce-internal"
}

// isAnnotationBackend reports whether the AWS Load Balancer Controller reads this backend from an annotation. The name
// is then that of an action, such as ssl-redirect, and there is usually no Service with that name.
// Any backend whose port is named use-annotation is skipped, whichever controller serves the Ingress.
func isAnnotationBackend(backend *networkingv1.IngressServiceBackend) bool {
	return backend.Port.Name == "use-annotation"
}

// serviceHasIngressPort reports whether an Ingress backend can use this port of the Service.
func serviceHasIngressPort(svc *corev1.Service, port networkingv1.ServiceBackendPort) bool {
	// ingress-nginx passes the port of an ExternalName Service on as it is.
	if svc.Spec.Type == corev1.ServiceTypeExternalName {
		return true
	}
	want := ingressPortString(port)
	for _, p := range svc.Spec.Ports {
		// Only name and port are correct, but ingress-nginx also accepts the targetPort, so such an Ingress can work.
		if p.Name == want || strconv.Itoa(int(p.Port)) == want || p.TargetPort.String() == want {
			return true
		}
	}
	return false
}

func missingServicePort(svc *corev1.Service, port networkingv1.ServiceBackendPort, doc string) common.Failure {
	ports := make([]string, 0, len(svc.Spec.Ports))
	for _, p := range svc.Spec.Ports {
		text := strconv.Itoa(int(p.Port))
		if p.Name != "" {
			text = fmt.Sprintf("%s (%s)", text, p.Name)
		}
		ports = append(ports, text)
	}
	has := "has no ports"
	if len(ports) > 0 {
		has = "only has " + strings.Join(ports, ", ")
	}
	return common.Failure{
		Text:          fmt.Sprintf("Ingress uses port %s of the service %s/%s, but the service %s.", ingressPortString(port), svc.Namespace, svc.Name, has),
		KubernetesDoc: doc,
		Sensitive: []common.Sensitive{
			{
				Unmasked: svc.Namespace,
				Masked:   util.MaskString(svc.Namespace),
			},
			{
				Unmasked: svc.Name,
				Masked:   util.MaskString(svc.Name),
			},
		},
	}
}

func ingressPortString(port networkingv1.ServiceBackendPort) string {
	if port.Name != "" {
		return port.Name
	}
	return strconv.Itoa(int(port.Number))
}
