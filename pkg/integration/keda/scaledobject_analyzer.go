package keda

import (
	"fmt"
	"strings"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	"github.com/k8sgpt-ai/k8sgpt/pkg/util"
	kedaSchema "github.com/kedacore/keda/v2/apis/keda/v1alpha1"
	"github.com/kedacore/keda/v2/pkg/generated/clientset/versioned/typed/keda/v1alpha1"
	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type ScaledObjectAnalyzer struct{}

func (s *ScaledObjectAnalyzer) Analyze(a common.Analyzer) ([]common.Result, error) {
	kClient, err := v1alpha1.NewForConfig(a.Client.GetConfig())
	if err != nil {
		return nil, err
	}
	kind := "ScaledObject"

	apiDoc := kubernetes.K8sApiReference{
		Kind:          kind,
		ApiVersion:    kedaSchema.GroupVersion,
		OpenapiSchema: a.OpenapiSchema,
	}

	list, err := kClient.ScaledObjects(a.Namespace).List(a.Context, a.ListOptions())
	if err != nil {
		return nil, err
	}

	// HPAs are listed once for the conflict check. If they cannot be listed
	// (for example, no RBAC permission), the check is skipped.
	var hpas []autoscalingv2.HorizontalPodAutoscaler
	if hpaList, err := a.Client.GetClient().AutoscalingV2().HorizontalPodAutoscalers(a.Namespace).List(a.Context, metav1.ListOptions{}); err == nil {
		hpas = hpaList.Items
	}

	var preAnalysis = map[string]common.PreAnalysis{}

	for _, so := range list.Items {
		var failures []common.Failure

		scaleTargetRef := so.Spec.ScaleTargetRef
		if scaleTargetRef.Kind == "" {
			scaleTargetRef.Kind = "Deployment"
		}

		var podInfo PodInfo
		var targetErr error
		supportedKind := true

		switch strings.ToLower(scaleTargetRef.Kind) {
		case "deployment":
			deployment, err := a.Client.GetClient().AppsV1().Deployments(so.Namespace).Get(a.Context, scaleTargetRef.Name, metav1.GetOptions{})
			targetErr = err
			if err == nil {
				podInfo = DeploymentInfo{deployment}
			}
		case "replicationcontroller":
			rc, err := a.Client.GetClient().CoreV1().ReplicationControllers(so.Namespace).Get(a.Context, scaleTargetRef.Name, metav1.GetOptions{})
			targetErr = err
			if err == nil {
				podInfo = ReplicationControllerInfo{rc}
			}
		case "replicaset":
			rs, err := a.Client.GetClient().AppsV1().ReplicaSets(so.Namespace).Get(a.Context, scaleTargetRef.Name, metav1.GetOptions{})
			targetErr = err
			if err == nil {
				podInfo = ReplicaSetInfo{rs}
			}
		case "statefulset":
			ss, err := a.Client.GetClient().AppsV1().StatefulSets(so.Namespace).Get(a.Context, scaleTargetRef.Name, metav1.GetOptions{})
			targetErr = err
			if err == nil {
				podInfo = StatefulSetInfo{ss}
			}
		default:
			// KEDA scales everything with a /scale subresource, for example an
			// Argo Rollout. Such a target is not looked up here. When something
			// is wrong with it, KEDA sets Ready=False, which is reported below.
			supportedKind = false
		}

		if podInfo == nil {
			// Only NotFound confirms that the target is missing. Other lookup
			// errors leave it unverified; independent findings still apply.
			if supportedKind && apierrors.IsNotFound(targetErr) {
				doc := apiDoc.GetApiDocV2("spec.scaleTargetRef")

				failures = append(failures, common.Failure{
					Text:          fmt.Sprintf("ScaledObject uses %s/%s as ScaleTargetRef which does not exist.", scaleTargetRef.Kind, scaleTargetRef.Name),
					KubernetesDoc: doc,
					Sensitive: []common.Sensitive{
						{
							Unmasked: scaleTargetRef.Name,
							Masked:   util.MaskString(scaleTargetRef.Name),
						},
					},
				})
			}
		} else {
			containers := len(podInfo.GetPodSpec().Containers)
			for _, container := range podInfo.GetPodSpec().Containers {
				for _, trigger := range so.Spec.Triggers {
					if trigger.Type == "cpu" || trigger.Type == "memory" {
						if len(container.Resources.Requests) == 0 {
							containers--
							break
						}
					}
				}
			}

			if containers <= 0 {
				doc := apiDoc.GetApiDocV2("spec.scaleTargetRef.kind")

				failures = append(failures, common.Failure{
					Text:          fmt.Sprintf("%s %s/%s does not have resource configured.", scaleTargetRef.Kind, so.Namespace, scaleTargetRef.Name),
					KubernetesDoc: doc,
					Sensitive: []common.Sensitive{
						{
							Unmasked: scaleTargetRef.Name,
							Masked:   util.MaskString(scaleTargetRef.Name),
						},
					},
				})
			}

			evt, err := util.FetchLatestEvent(a.Context, a.Client, corev1.ObjectReference{
				Kind:      kind,
				Namespace: so.Namespace,
				Name:      so.Name,
				UID:       so.UID,
			})
			// Skip an event whose message the Ready condition already carries:
			// the condition check below reports it, and reporting both duplicates it.
			if err == nil && evt != nil && evt.Type != "Normal" && !readyFalseRepeats(so.Status.Conditions, evt.Message) {
				failures = append(failures, common.Failure{
					Text: evt.Message,
					Sensitive: []common.Sensitive{
						{
							Unmasked: scaleTargetRef.Name,
							Masked:   util.MaskString(scaleTargetRef.Name),
						},
					},
				})
			}
		}

		targetMissing := supportedKind && podInfo == nil
		failures = append(failures, scaledObjectStatusFailures(so, targetMissing, apiDoc)...)
		if podInfo != nil {
			failures = append(failures, hpaConflictFailures(so, hpas)...)
		}
		failures = append(failures, triggerAuthFailures(a.Context, kClient, a.Client.GetClient(),
			triggerAuthOwner{Kind: kind, Namespace: so.Namespace, Name: so.Name}, so.Spec.Triggers)...)

		if len(failures) > 0 {
			preAnalysis[fmt.Sprintf("%s/%s", so.Namespace, so.Name)] = common.PreAnalysis{
				ScaledObject:   so,
				FailureDetails: failures,
			}
		}
	}

	for key, value := range preAnalysis {
		var currentAnalysis = common.Result{
			Kind:  kind,
			Name:  key,
			Error: value.FailureDetails,
		}

		parent, _ := util.GetParent(a.Client, value.ScaledObject.ObjectMeta)
		currentAnalysis.ParentObject = parent
		a.Results = append(a.Results, currentAnalysis)
	}

	return a.Results, nil
}

// scaledObjectStatusFailures reports problems that KEDA records on the
// ScaledObject itself, so they are found even after the related Events have
// expired. targetMissing is true when the lookup of the scale target failed;
// that is already reported with a more specific message, so the Ready=False
// condition KEDA sets for it is not reported again.
func scaledObjectStatusFailures(so kedaSchema.ScaledObject, targetMissing bool, apiDoc kubernetes.K8sApiReference) []common.Failure {
	var failures []common.Failure

	sensitive := []common.Sensitive{
		{Unmasked: so.Name, Masked: util.MaskString(so.Name)},
	}
	if so.Spec.ScaleTargetRef != nil && so.Spec.ScaleTargetRef.Name != "" {
		sensitive = append(sensitive, common.Sensitive{
			Unmasked: so.Spec.ScaleTargetRef.Name,
			Masked:   util.MaskString(so.Spec.ScaleTargetRef.Name),
		})
	}

	if so.Spec.MinReplicaCount != nil && *so.Spec.MinReplicaCount > so.GetHPAMaxReplicas() {
		failures = append(failures, common.Failure{
			Text: fmt.Sprintf("ScaledObject %s/%s has minReplicaCount %d greater than maxReplicaCount %d.",
				so.Namespace, so.Name, *so.Spec.MinReplicaCount, so.GetHPAMaxReplicas()),
			KubernetesDoc: apiDoc.GetApiDocV2("spec.minReplicaCount"),
			Sensitive:     sensitive,
		})
	}

	if ready := so.Status.Conditions.GetReadyCondition(); !targetMissing && ready.IsFalse() {
		failures = append(failures, common.Failure{
			Text:      fmt.Sprintf("ScaledObject %s/%s is not ready (%s): %s", so.Namespace, so.Name, ready.Reason, ready.Message),
			Sensitive: sensitive,
		})
	}

	if fallback := so.Status.Conditions.GetFallbackCondition(); fallback.IsTrue() {
		failures = append(failures, common.Failure{
			Text: fmt.Sprintf("ScaledObject %s/%s is running on fallback replicas because at least one trigger is failing (%s): %s",
				so.Namespace, so.Name, fallback.Reason, fallback.Message),
			Sensitive: sensitive,
		})
	}

	return failures
}

// readyFalseRepeats reports whether a ScaledObject's or ScaledJob's Ready
// condition is False and says the same as the given Event message, one
// containing the other. KEDA often wraps the scaler error in the condition,
// for example "failed to ensure HPA is correctly created for ScaledObject:
// <scaler error>", while the Warning Event carries only "<scaler error>"; for
// a failed Job it is the other way round ("Failed to create job <name>-:
// <error>" in the Event, "<error>" in the condition).
func readyFalseRepeats(conditions kedaSchema.Conditions, message string) bool {
	ready := conditions.GetReadyCondition()
	if !ready.IsFalse() || message == "" || ready.Message == "" {
		return false
	}
	return strings.Contains(ready.Message, message) || strings.Contains(message, ready.Message)
}

type PodInfo interface {
	GetPodSpec() corev1.PodSpec
}

type DeploymentInfo struct {
	*appsv1.Deployment
}

func (d DeploymentInfo) GetPodSpec() corev1.PodSpec {
	return d.Spec.Template.Spec
}

// define a structure for ReplicationController
type ReplicationControllerInfo struct {
	*corev1.ReplicationController
}

func (rc ReplicationControllerInfo) GetPodSpec() corev1.PodSpec {
	return rc.Spec.Template.Spec
}

// define a structure for ReplicaSet
type ReplicaSetInfo struct {
	*appsv1.ReplicaSet
}

func (rs ReplicaSetInfo) GetPodSpec() corev1.PodSpec {
	return rs.Spec.Template.Spec
}

// define a structure for StatefulSet
type StatefulSetInfo struct {
	*appsv1.StatefulSet
}

// implement PodInfo for StatefulSetInfo
func (ss StatefulSetInfo) GetPodSpec() corev1.PodSpec {
	return ss.Spec.Template.Spec
}
