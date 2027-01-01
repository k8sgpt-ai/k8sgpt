package prometheus

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/util"
	promconfig "github.com/prometheus/prometheus/config"
	yaml "gopkg.in/yaml.v2"
	corev1 "k8s.io/api/core/v1"
	v1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

const (
	prometheusContainerName     = "prometheus"
	configReloaderContainerName = "config-reloader"
	prometheusConfigFlag        = "--config.file="
	configReloaderConfigFlag    = "--config-file="
)

// prometheusPodLabels are the label selectors used to find Prometheus pods.
// Prometheus Operator labels PrometheusAgent pods
// app.kubernetes.io/name=prometheus-agent.
var prometheusPodLabels = []map[string]string{
	{"app": "prometheus"},
	{"app.kubernetes.io/name": "prometheus"},
	{"app.kubernetes.io/name": "prometheus-agent"},
}

type ConfigAnalyzer struct {
}

// podConfig groups a specific pod with the Prometheus configuration and any
// other state used for informing the common.Result.
type podConfig struct {
	b   []byte
	pod *corev1.Pod
}

func (c *ConfigAnalyzer) Analyze(a common.Analyzer) ([]common.Result, error) {
	ctx := a.Context
	client := a.Client.GetClient()
	namespace := a.Namespace
	kind := ConfigValidate

	podConfigs, err := findPrometheusPodConfigs(ctx, client, namespace)
	if err != nil {
		return nil, err
	}

	var preAnalysis = map[string]common.PreAnalysis{}
	for _, pc := range podConfigs {
		var failures []common.Failure
		pod := pc.pod

		// Check upstream validation.
		// The Prometheus configuration structs do not generally have validation
		// methods and embed their validation logic in the UnmarshalYAML methods.
		config, err := unmarshalPromConfigBytes(pc.b)
		if err != nil {
			failures = append(failures, common.Failure{
				Text: fmt.Sprintf("error validating Prometheus YAML configuration: %s", err),
			})
		}
		_, err = yaml.Marshal(config)
		if err != nil {
			failures = append(failures, common.Failure{
				Text: fmt.Sprintf("error validating Prometheus struct configuration: %s", err),
			})
		}

		// Check for empty scrape config.
		if len(config.ScrapeConfigs) == 0 && len(config.ScrapeConfigFiles) == 0 {
			failures = append(failures, common.Failure{
				Text: "no scrape configurations. Prometheus will not scrape any metrics.",
			})
		}

		if len(failures) > 0 {
			preAnalysis[fmt.Sprintf("%s/%s", pod.Namespace, pod.Name)] = common.PreAnalysis{
				Pod:            *pod,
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
		parent, _ := util.GetParent(a.Client, value.Pod.ObjectMeta)
		currentAnalysis.ParentObject = parent
		a.Results = append(a.Results, currentAnalysis)
	}

	return a.Results, nil
}

func configKey(namespace string, volume *corev1.Volume) (string, error) {
	if volume.ConfigMap != nil {
		return fmt.Sprintf("configmap/%s/%s", namespace, volume.ConfigMap.Name), nil
	} else if volume.Secret != nil {
		return fmt.Sprintf("secret/%s/%s", namespace, volume.Secret.SecretName), nil
	} else {
		return "", errors.New("volume format must be ConfigMap or Secret")
	}
}

func findPrometheusPodConfigs(ctx context.Context, client kubernetes.Interface, namespace string) ([]podConfig, error) {
	var configs []podConfig
	pods, err := findPrometheusPods(ctx, client, namespace)
	if err != nil {
		return nil, err
	}
	var configCache = make(map[string]bool)
	// The first error for a server pod whose config could not be located.
	var configErr error

	for _, pod := range pods {
		// Every pod here is a Prometheus server (findPrometheusPods returns only pods with a config flag). If its
		// config cannot be located (for example a projected volume, or a volume that is neither a ConfigMap nor a
		// Secret), remember the error and return it below if no config is found at all, so that a Prometheus we
		// cannot read is not reported as healthy.
		volume, key, err := findPrometheusConfigVolumeAndKey(ctx, client, &pod)
		if err != nil {
			if configErr == nil {
				configErr = err
			}
			continue
		}

		// See if we processed it already; if so, don't process again.
		ck, err := configKey(pod.Namespace, volume)
		if err != nil {
			if configErr == nil {
				configErr = err
			}
			continue
		}
		_, ok := configCache[ck]
		if ok {
			continue
		}
		configCache[ck] = true

		// Extract Prometheus config bytes from volume.
		b, err := extractPrometheusConfigFromVolume(ctx, client, volume, pod.Namespace, key)
		if err != nil {
			return nil, err
		}
		configs = append(configs, podConfig{
			pod: &pod,
			b:   b,
		})
	}

	if len(configs) == 0 && configErr != nil {
		return nil, configErr
	}
	return configs, nil
}

func findPrometheusPods(ctx context.Context, client kubernetes.Interface, namespace string) ([]corev1.Pod, error) {
	// A pod is a Prometheus server only if one of its containers has a Prometheus config flag. A pod matched by
	// label without one (for example a node-exporter labeled app=prometheus by older Helm charts) is not a server,
	// so it is not returned and the container-name fallback still runs when only such pods carry the label.
	isServer := func(pod *corev1.Pod) bool {
		_, err := findPrometheusConfigPath(ctx, client, pod)
		return err == nil
	}

	var proms []corev1.Pod
	for _, labels := range prometheusPodLabels {
		pods, err := util.GetPodListByLabels(client, namespace, labels)
		if err != nil {
			return nil, err
		}
		for i := range pods.Items {
			if isServer(&pods.Items[i]) {
				proms = append(proms, pods.Items[i])
			}
		}
	}

	// If no Prometheus server was found by label, make a last-ditch effort to scrape the namespace for a pod with a
	// "prometheus" container that has a config flag.
	if len(proms) == 0 {
		pods, err := client.CoreV1().Pods(namespace).List(ctx, v1.ListOptions{})
		if err != nil {
			return nil, err
		}
		for i := range pods.Items {
			for _, c := range pods.Items[i].Spec.Containers {
				if c.Name == prometheusContainerName && isServer(&pods.Items[i]) {
					proms = append(proms, pods.Items[i])
					break
				}
			}
		}
	}
	return proms, nil
}

func findPrometheusConfigPath(ctx context.Context, client kubernetes.Interface, pod *corev1.Pod) (string, error) {
	var path string
	var err error
	for _, container := range pod.Spec.Containers {
		for _, arg := range container.Args {
			// Prefer the config-reloader container config file as it normally
			// references the ConfigMap or Secret volume mount.
			// Fallback to the prometheus container if that's not found.
			if strings.HasPrefix(arg, prometheusConfigFlag) {
				path = strings.TrimPrefix(arg, prometheusConfigFlag)
			}
			if strings.HasPrefix(arg, configReloaderConfigFlag) {
				path = strings.TrimPrefix(arg, configReloaderConfigFlag)
			}
		}
		if container.Name == configReloaderContainerName {
			return path, nil
		}
	}
	if path == "" {
		err = fmt.Errorf("prometheus config path not found in pod: %s", pod.Name)
	}
	return path, err
}

func findPrometheusConfigVolumeAndKey(ctx context.Context, client kubernetes.Interface, pod *corev1.Pod) (*corev1.Volume, string, error) {
	path, err := findPrometheusConfigPath(ctx, client, pod)
	if err != nil {
		return nil, "", err
	}

	// Find the volumeMount the config path is pointing to.
	var volumeName = ""
	for _, container := range pod.Spec.Containers {
		for _, vm := range container.VolumeMounts {
			if strings.HasPrefix(path, vm.MountPath) {
				volumeName = vm.Name
				break
			}
		}
	}

	// Get the actual Volume from the name.
	for _, volume := range pod.Spec.Volumes {
		if volume.Name == volumeName {
			return &volume, filepath.Base(path), nil
		}
	}

	return nil, "", errors.New("volume for Prometheus config not found")
}

func extractPrometheusConfigFromVolume(ctx context.Context, client kubernetes.Interface, volume *corev1.Volume, namespace, key string) ([]byte, error) {
	var b []byte
	var ok bool
	// Check for Secret volume.
	if vs := volume.Secret; vs != nil {
		s, err := client.CoreV1().Secrets(namespace).Get(ctx, vs.SecretName, v1.GetOptions{})
		if err != nil {
			return nil, err
		}
		b, ok = s.Data[key]
		if !ok {
			return nil, fmt.Errorf("unable to find file key in secret: %s", key)
		}
	}
	// Check for ConfigMap volume.
	if vcm := volume.ConfigMap; vcm != nil {
		cm, err := client.CoreV1().ConfigMaps(namespace).Get(ctx, vcm.Name, v1.GetOptions{})
		if err != nil {
			return nil, err
		}
		s, ok := cm.Data[key]
		b = []byte(s)
		if !ok {
			return nil, fmt.Errorf("unable to find file key in configmap: %s", key)
		}
	}
	return b, nil
}

func unmarshalPromConfigBytes(b []byte) (*promconfig.Config, error) {
	var config promconfig.Config
	// Unmarshal the data into a Prometheus config.
	if err := yaml.Unmarshal(b, &config); err == nil {
		return &config, nil
		// If there were errors, try gunziping the data.
	} else if content := http.DetectContentType(b); content == "application/x-gzip" {
		r, err := gzip.NewReader(bytes.NewBuffer(b))
		if err != nil {
			return &config, err
		}
		gunzipBytes, err := io.ReadAll(r)
		if err != nil {
			return &config, err
		}
		err = yaml.Unmarshal(gunzipBytes, &config)
		if err != nil {
			return &config, err
		}
		return &config, nil
	} else {
		return &config, err
	}
}
