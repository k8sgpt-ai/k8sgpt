/*
Copyright 2026 The K8sGPT Authors.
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

package keda

import (
	"context"
	"fmt"
	"strings"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/util"
	kedaSchema "github.com/kedacore/keda/v2/apis/keda/v1alpha1"
	"github.com/kedacore/keda/v2/pkg/generated/clientset/versioned/typed/keda/v1alpha1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8s "k8s.io/client-go/kubernetes"
)

const (
	triggerAuthenticationKind        = "TriggerAuthentication"
	clusterTriggerAuthenticationKind = "ClusterTriggerAuthentication"
)

// triggerAuthOwner identifies the KEDA object (ScaledObject, later ScaledJob)
// whose triggers are being checked.
type triggerAuthOwner struct {
	Kind      string
	Namespace string
	Name      string
}

func (o triggerAuthOwner) String() string {
	return fmt.Sprintf("%s %s/%s", o.Kind, o.Namespace, o.Name)
}

// triggerAuthFailures checks the authenticationRef of every trigger:
//   - the referenced TriggerAuthentication or ClusterTriggerAuthentication exists
//   - the authenticationRef kind is one KEDA supports
//   - for a TriggerAuthentication, every secretTargetRef points to an existing
//     Secret and key
//
// KEDA does not fail on a missing Secret or key: it logs the error and passes an
// empty value to the scaler, which then fails with an unrelated-looking
// authentication error. Reporting the broken reference directly names the cause.
//
// Only "not found" is reported. Any other error (for example missing RBAC on
// Secrets) is skipped, so the check never reports a problem it could not see.
// Secret values are never read into results; only the presence of the key is
// checked.
//
// secretTargetRefs of a ClusterTriggerAuthentication are not checked: they
// resolve in KEDA's cluster object namespace, which depends on how KEDA was
// installed.
func triggerAuthFailures(ctx context.Context, kedaClient v1alpha1.KedaV1alpha1Interface, kubeClient k8s.Interface,
	owner triggerAuthOwner, triggers []kedaSchema.ScaleTriggers) []common.Failure {
	if kedaClient == nil {
		return nil
	}

	var failures []common.Failure
	seen := map[string]bool{}

	for _, trigger := range triggers {
		ref := trigger.AuthenticationRef
		if ref == nil || ref.Name == "" {
			continue
		}
		kind := ref.Kind
		if kind == "" {
			kind = triggerAuthenticationKind
		}
		if seen[kind+"/"+ref.Name] {
			continue
		}
		seen[kind+"/"+ref.Name] = true

		sensitive := []common.Sensitive{
			{Unmasked: owner.Name, Masked: util.MaskString(owner.Name)},
			{Unmasked: ref.Name, Masked: util.MaskString(ref.Name)},
		}

		switch kind {
		case triggerAuthenticationKind:
			ta, err := kedaClient.TriggerAuthentications(owner.Namespace).Get(ctx, ref.Name, metav1.GetOptions{})
			if k8serrors.IsNotFound(err) {
				failures = append(failures, common.Failure{
					Text: fmt.Sprintf("%s trigger %s references TriggerAuthentication %s/%s which does not exist.",
						owner, triggerLabel(trigger), owner.Namespace, ref.Name),
					Sensitive: sensitive,
				})
				continue
			}
			if err != nil || ta == nil {
				continue
			}
			failures = append(failures, secretTargetRefFailures(ctx, kubeClient, owner, ta, sensitive)...)
		case clusterTriggerAuthenticationKind:
			_, err := kedaClient.ClusterTriggerAuthentications().Get(ctx, ref.Name, metav1.GetOptions{})
			if k8serrors.IsNotFound(err) {
				failures = append(failures, common.Failure{
					Text: fmt.Sprintf("%s trigger %s references ClusterTriggerAuthentication %s which does not exist.",
						owner, triggerLabel(trigger), ref.Name),
					Sensitive: sensitive,
				})
			}
		default:
			failures = append(failures, common.Failure{
				Text: fmt.Sprintf("%s trigger %s uses authenticationRef kind %q; KEDA only supports %s and %s.",
					owner, triggerLabel(trigger), ref.Kind, triggerAuthenticationKind, clusterTriggerAuthenticationKind),
				Sensitive: sensitive,
			})
		}
	}

	return failures
}

// secretTargetRefFailures reports secretTargetRefs of a TriggerAuthentication
// whose Secret or key does not exist. A missing Secret is reported once, with
// every parameter that uses it.
func secretTargetRefFailures(ctx context.Context, kubeClient k8s.Interface, owner triggerAuthOwner,
	ta *kedaSchema.TriggerAuthentication, ownerSensitive []common.Sensitive) []common.Failure {
	if kubeClient == nil {
		return nil
	}

	type secretState struct {
		data    map[string][]byte
		missing bool
		skip    bool
		params  []string
	}
	secrets := map[string]*secretState{}
	var order []string
	var failures []common.Failure

	for _, ref := range ta.Spec.SecretTargetRef {
		if ref.Name == "" || ref.Key == "" {
			continue
		}
		state, ok := secrets[ref.Name]
		if !ok {
			state = &secretState{}
			secret, err := kubeClient.CoreV1().Secrets(ta.Namespace).Get(ctx, ref.Name, metav1.GetOptions{})
			switch {
			case k8serrors.IsNotFound(err):
				state.missing = true
			case err != nil || secret == nil:
				state.skip = true
			default:
				state.data = secret.Data
			}
			secrets[ref.Name] = state
			order = append(order, ref.Name)
		}

		if state.skip {
			continue
		}
		if state.missing {
			state.params = append(state.params, ref.Parameter)
			continue
		}
		if _, found := state.data[ref.Key]; !found {
			failures = append(failures, common.Failure{
				Text: fmt.Sprintf("TriggerAuthentication %s/%s used by %s references key %q in Secret %s/%s for parameter %q, which does not exist.",
					ta.Namespace, ta.Name, owner, ref.Key, ta.Namespace, ref.Name, ref.Parameter),
				Sensitive: withSecretName(ownerSensitive, ref.Name),
			})
		}
	}

	for _, name := range order {
		state := secrets[name]
		if !state.missing {
			continue
		}
		failures = append(failures, common.Failure{
			Text: fmt.Sprintf("TriggerAuthentication %s/%s used by %s references Secret %s/%s which does not exist (parameters: %s).",
				ta.Namespace, ta.Name, owner, ta.Namespace, name, strings.Join(state.params, ", ")),
			Sensitive: withSecretName(ownerSensitive, name),
		})
	}

	return failures
}

func withSecretName(sensitive []common.Sensitive, secretName string) []common.Sensitive {
	out := make([]common.Sensitive, 0, len(sensitive)+1)
	out = append(out, sensitive...)
	return append(out, common.Sensitive{Unmasked: secretName, Masked: util.MaskString(secretName)})
}

// triggerLabel names a trigger by its optional name, falling back to its type.
func triggerLabel(trigger kedaSchema.ScaleTriggers) string {
	if trigger.Name != "" {
		return fmt.Sprintf("%q (%s)", trigger.Name, trigger.Type)
	}
	return trigger.Type
}
