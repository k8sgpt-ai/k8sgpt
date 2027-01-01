package keda

import (
	"context"
	"errors"
	"fmt"
	"os"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	v1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/fatih/color"
	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	"github.com/k8sgpt-ai/k8sgpt/pkg/settings"
	"github.com/kedacore/keda/v2/pkg/generated/clientset/versioned/typed/keda/v1alpha1"
	helmclient "github.com/mittwald/go-helm-client"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/repo"
	"helm.sh/helm/v3/pkg/storage/driver"
	"k8s.io/client-go/rest"
)

var (
	Repo          = getEnv("KEDA_REPO", "https://kedacore.github.io/charts")
	Version       = getEnv("KEDA_VERSION", "2.11.2")
	ChartName     = getEnv("KEDA_CHART_NAME", "keda")
	RepoShortName = getEnv("KEDA_REPO_SHORT_NAME", "keda")
	ReleaseName   = getEnv("KEDA_RELEASE_NAME", "keda-k8sgpt")
)

type Keda struct {
	// helm, when set, is used for every namespace (see WithHelmClient).
	helm helmclient.Client
	// newHelm and listReleases replace the cluster-backed defaults in tests.
	newHelm      func(namespace string) (helmclient.Client, error)
	listReleases func() ([]*release.Release, error)
}

func getEnv(key, defaultValue string) string {
	value := os.Getenv(key)
	if value == "" {
		return defaultValue
	}
	return value
}

// NewKeda returns the KEDA integration. Its Helm client is created when it is
// needed, so it uses the --kubeconfig and --kubecontext flags, which are not
// parsed yet when the integration is registered.
func NewKeda() *Keda {
	return &Keda{}
}

// WithHelmClient overrides the helm client (useful for testing)
func (k *Keda) WithHelmClient(client helmclient.Client) *Keda {
	k.helm = client
	return k
}

// helmClient returns a Helm client for the given namespace on the cluster
// selected by --kubeconfig and --kubecontext. Helm stores the release record
// in that namespace, so it matches the namespace KEDA is installed into.
func (k *Keda) helmClient(namespace string) (helmclient.Client, error) {
	if k.helm != nil {
		return k.helm, nil
	}
	if k.newHelm != nil {
		return k.newHelm(namespace)
	}
	restConfig, err := kubeRestConfig()
	if err != nil {
		return nil, err
	}
	return helmclient.NewClientFromRestConf(&helmclient.RestConfClientOptions{
		Options:    &helmclient.Options{Namespace: namespace},
		RestConfig: restConfig,
	})
}

// kubeRestConfig returns the REST config for the cluster selected by
// --kubeconfig and --kubecontext.
func kubeRestConfig() (*rest.Config, error) {
	client, err := kubernetes.NewClient(settings.GetString("kubecontext"), settings.GetString("kubeconfig"))
	if err != nil {
		return nil, fmt.Errorf("initialising kubernetes client: %w", err)
	}
	return client.GetConfig(), nil
}

func (k *Keda) Deploy(namespace string) error {
	helm, err := k.helmClient(namespace)
	if err != nil {
		return err
	}

	// Add the repository
	chartRepo := repo.Entry{
		Name: RepoShortName,
		URL:  Repo,
	}
	// Add a chart-repository to the client.
	if err := helm.AddOrUpdateChartRepo(chartRepo); err != nil {
		return err
	}

	chartSpec := helmclient.ChartSpec{
		ReleaseName: ReleaseName,
		ChartName:   fmt.Sprintf("%s/%s", RepoShortName, ChartName),
		Namespace:   namespace,

		//TODO: All of this should be configurable
		UpgradeCRDs:     true,
		Wait:            false,
		Timeout:         300,
		CreateNamespace: true,
	}

	// Install a chart release. The Helm client stores the release record in
	// the same namespace (see helmClient).
	if _, err := helm.InstallOrUpgradeChart(context.Background(), &chartSpec, nil); err != nil {
		return err
	}

	return nil
}

func (k *Keda) UnDeploy(namespace string) error {
	kubecontext := settings.GetString("kubecontext")
	kubeconfig := settings.GetString("kubeconfig")
	client, err := kubernetes.NewClient(kubecontext, kubeconfig)
	if err != nil {
		return fmt.Errorf("initialising kubernetes client: %w", err)
	}

	kedaNamespace, err := k.GetNamespace()
	if status.Code(err) == codes.NotFound {
		// Not installed by K8sGPT, for example activated with --no-install.
		color.Yellow("Helm release %s not found, so nothing is deleted in the cluster.", ReleaseName)
		return nil
	}
	if err != nil {
		return fmt.Errorf("looking for Helm release %s: %w", ReleaseName, err)
	}
	color.Blue(fmt.Sprintf("Keda namespace: %s\n", kedaNamespace))

	kClient, err := v1alpha1.NewForConfig(client.Config)
	if err != nil {
		return fmt.Errorf("initialising KEDA client: %w", err)
	}

	if err := deleteKedaResources(kClient); err != nil {
		return err
	}

	return k.uninstallRelease(namespace, kedaNamespace, "")
}

// uninstallRelease uninstalls the release from every one of the given
// namespaces whose Helm storage holds it. UnDeploy passes the namespace it was
// given, the namespace KEDA was installed into, and "" for the kubeconfig's
// default namespace, where K8sGPT stored the release record before it passed
// the namespace to Helm. A cluster upgraded from such a version can hold a
// record in both places; both are removed.
//
// For "", go-helm-client takes the namespace from Helm's own environment
// (HELM_NAMESPACE, or the current context of the default kubeconfig), not from
// --kubeconfig or --kubecontext. Earlier versions resolved it the same way, so
// this finds their record as long as the default kubeconfig's namespace has
// not changed since KEDA was installed.
func (k *Keda) uninstallRelease(namespaces ...string) error {
	tried := map[string]bool{}
	uninstalled := false
	var notFound error
	for _, namespace := range namespaces {
		if tried[namespace] {
			continue
		}
		tried[namespace] = true

		helm, err := k.helmClient(namespace)
		if err != nil {
			return err
		}
		chartSpec := helmclient.ChartSpec{
			ReleaseName: ReleaseName,
			ChartName:   fmt.Sprintf("%s/%s", RepoShortName, ChartName),
			Namespace:   namespace,
			UpgradeCRDs: true,
			Wait:        false,
			Timeout:     300,
		}
		err = helm.UninstallRelease(&chartSpec)
		switch {
		case err == nil:
			uninstalled = true
		case errors.Is(err, driver.ErrReleaseNotFound):
			notFound = err
		default:
			return err
		}
	}
	if uninstalled {
		return nil
	}
	return notFound
}

func deleteKedaResources(kClient v1alpha1.KedaV1alpha1Interface) error {
	scaledObjectList, err := kClient.ScaledObjects("").List(context.Background(), v1.ListOptions{})
	if err != nil {
		return fmt.Errorf("listing scaledobjects: %w", err)
	}
	scaledJobList, err := kClient.ScaledJobs("").List(context.Background(), v1.ListOptions{})
	if err != nil {
		return fmt.Errorf("listing scaledjobs: %w", err)
	}
	triggerAuthenticationList, err := kClient.TriggerAuthentications("").List(context.Background(), v1.ListOptions{})
	if err != nil {
		return fmt.Errorf("listing triggerauthentications: %w", err)
	}
	clusterTriggerAuthenticationsList, err := kClient.ClusterTriggerAuthentications().List(context.Background(), v1.ListOptions{})
	if err != nil {
		return fmt.Errorf("listing clustertriggerauthentications: %w", err)
	}

	// Before uninstalling the Helm chart, we need to delete Keda resources
	for _, scaledObject := range scaledObjectList.Items {
		err := kClient.ScaledObjects(scaledObject.Namespace).Delete(context.Background(), scaledObject.Name, v1.DeleteOptions{})
		if err != nil {
			fmt.Printf("Error deleting scaledObject %s: %v\n", scaledObject.Name, err)
		} else {
			fmt.Printf("Deleted scaledObject %s in namespace %s\n", scaledObject.Name, scaledObject.Namespace)
		}
	}

	for _, scaledJob := range scaledJobList.Items {
		err := kClient.ScaledJobs(scaledJob.Namespace).Delete(context.Background(), scaledJob.Name, v1.DeleteOptions{})
		if err != nil {
			fmt.Printf("Error deleting scaledJob %s: %v\n", scaledJob.Name, err)
		} else {
			fmt.Printf("Deleted scaledJob %s in namespace %s\n", scaledJob.Name, scaledJob.Namespace)
		}
	}

	for _, triggerAuthentication := range triggerAuthenticationList.Items {
		err := kClient.TriggerAuthentications(triggerAuthentication.Namespace).Delete(context.Background(), triggerAuthentication.Name, v1.DeleteOptions{})
		if err != nil {
			fmt.Printf("Error deleting triggerAuthentication %s: %v\n", triggerAuthentication.Name, err)
		} else {
			fmt.Printf("Deleted triggerAuthentication %s in namespace %s\n", triggerAuthentication.Name, triggerAuthentication.Namespace)
		}
	}

	for _, clusterTriggerAuthentication := range clusterTriggerAuthenticationsList.Items {
		err := kClient.ClusterTriggerAuthentications().Delete(context.Background(), clusterTriggerAuthentication.Name, v1.DeleteOptions{})
		if err != nil {
			fmt.Printf("Error deleting clusterTriggerAuthentication %s: %v\n", clusterTriggerAuthentication.Name, err)
		} else {
			fmt.Printf("Deleted clusterTriggerAuthentication %s\n", clusterTriggerAuthentication.Name)
		}
	}

	return nil
}

func (k *Keda) AddAnalyzer(mergedMap *map[string]common.IAnalyzer) {
	(*mergedMap)["ScaledObject"] = &ScaledObjectAnalyzer{}
	(*mergedMap)["ScaledJob"] = &ScaledJobAnalyzer{}
}

func (k *Keda) GetAnalyzerName() []string {
	return []string{
		"ScaledObject",
		"ScaledJob",
	}
}

// GetNamespace returns the namespace KEDA was installed into. It looks in every
// namespace, as `helm list --all-namespaces` does, so it finds the release
// both where it is stored now and where older K8sGPT versions stored it.
func (k *Keda) GetNamespace() (string, error) {
	releases, err := k.installedReleases()
	if err != nil {
		return "", err
	}
	for _, rel := range releases {
		if rel.Name == ReleaseName {
			return rel.Namespace, nil
		}
	}
	return "", status.Error(codes.NotFound, "keda release not found")
}

// installedReleases lists the Helm releases in every namespace of the cluster
// selected by --kubeconfig and --kubecontext. A failed or interrupted
// installation counts too. An uninstalled release whose history was kept
// doesn't.
func (k *Keda) installedReleases() ([]*release.Release, error) {
	if k.helm != nil {
		return k.helm.ListDeployedReleases()
	}
	if k.listReleases != nil {
		return k.listReleases()
	}
	restConfig, err := kubeRestConfig()
	if err != nil {
		return nil, err
	}
	cfg := new(action.Configuration)
	getter := helmclient.NewRESTClientGetter("", nil, restConfig)
	if err := cfg.Init(getter, "", os.Getenv("HELM_DRIVER"), func(string, ...interface{}) {}); err != nil {
		return nil, err
	}
	list := action.NewList(cfg)
	list.AllNamespaces = true
	list.StateMask = action.ListAll &^ action.ListUninstalled
	return list.Run()
}

func (k *Keda) OwnsAnalyzer(analyzer string) bool {
	for _, a := range k.GetAnalyzerName() {
		if analyzer == a {
			return true
		}
	}
	return false
}

func (k *Keda) isFilterActive() bool {
	activeFilters := settings.GetStringSlice("active_filters")

	for _, filter := range k.GetAnalyzerName() {
		for _, af := range activeFilters {
			if af == filter {
				return true
			}
		}
	}

	return false
}

func (k *Keda) isDeployed() bool {
	kubecontext := settings.GetString("kubecontext")
	kubeconfig := settings.GetString("kubeconfig")
	client, err := kubernetes.NewClient(kubecontext, kubeconfig)
	if err != nil {
		color.Red("Error initialising kubernetes client: %v", err)
		return false
	}
	return kubernetes.HasAPIGroup(client.Client.Discovery(), "keda.sh")
}

func (k *Keda) IsActivate() bool {
	return k.isFilterActive() && k.isDeployed()
}
