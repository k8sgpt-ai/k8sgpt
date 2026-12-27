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

package analyze

import (
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/fatih/color"
	"github.com/k8sgpt-ai/k8sgpt/pkg/ai/interactive"
	"github.com/k8sgpt-ai/k8sgpt/pkg/analysis"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

var (
	explain         bool
	backend         string
	output          string
	filters         []string
	language        string
	nocache         bool
	namespace       string
	labelSelector   string
	resource        string
	anonymize       bool
	maxConcurrency  int
	withDoc         bool
	interactiveMode bool
	customAnalysis  bool
	customHeaders   []string
	withStats       bool
	kubeQPS         float64
	kubeBurst       int
)

// AnalyzeCmd represents the problems command
var AnalyzeCmd = &cobra.Command{
	Use:     "analyze",
	Aliases: []string{"analyse"},
	Short:   "This command will find problems within your Kubernetes cluster",
	Long: `This command will find problems within your Kubernetes cluster and
	provide you with a list of issues that need to be resolved`,
	Run: func(cmd *cobra.Command, args []string) {
		selectedFilters, resourceName, err := resolveResourceSelection(resource, filters)
		if err != nil {
			color.Red("Error: %v", err)
			os.Exit(1)
		}
		filters = selectedFilters

		// Create analysis configuration first.
		config, err := analysis.NewAnalysis(
			backend,
			language,
			filters,
			namespace,
			labelSelector,
			nocache,
			explain,
			maxConcurrency,
			withDoc,
			interactiveMode,
			customHeaders,
			withStats,
			kubeQPS,
			kubeBurst,
		)
		// Set after construction so NewAnalysis keeps its signature and the server
		// and MCP callers are untouched by this change.
		if config != nil {
			config.ResourceName = resourceName
		}

		verbose := viper.GetBool("verbose")
		if verbose {
			fmt.Fprintln(os.Stderr, "Debug: Checking analysis configuration.")
		}
		if err != nil {
			color.Red("Error: %v", err)
			os.Exit(1)
		}
		if verbose {
			fmt.Fprintln(os.Stderr, "Debug: Analysis initialized.")
		}
		defer config.Close()

		matchedCustomFilters := []string(nil)
		if customAnalysis {
			matchedCustomFilters = config.RunCustomAnalysis()
			if verbose {
				fmt.Fprintln(os.Stderr, "Debug: All custom analyzers completed.")
			}
		}

		coreFilters := analysis.CoreFiltersAfterCustom(config.Filters, matchedCustomFilters)

		if len(matchedCustomFilters) == 0 || len(coreFilters) > 0 {
			config.Filters = coreFilters
			config.RunAnalysis()
			if verbose {
				fmt.Fprintln(os.Stderr, "Debug: All core analyzers completed.")
			}
		}
		config.ApplyExclusions()

		if explain {
			err := config.GetAIResults(output, anonymize)
			if verbose {
				fmt.Fprintln(os.Stderr, "Debug: Checking AI results.")
			}
			if err != nil {
				color.Red("Error: %v", err)
				os.Exit(1)
			}
		}
		// print results
		output_data, err := config.PrintOutput(output)
		if verbose {
			fmt.Fprintln(os.Stderr, "Debug: Checking output.")
		}
		if err != nil {
			color.Red("Error: %v", err)
			os.Exit(1)
		}

		if withStats {
			statsData := config.PrintStats()
			fmt.Println(string(statsData))
		}

		fmt.Println(string(output_data))

		if interactiveMode && explain {
			if output == "json" {
				color.Yellow("Caution: interactive mode using --json enabled may use additional tokens.")
			}
			sigs := make(chan os.Signal, 1)
			signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
			interactiveClient := interactive.NewInteractionRunner(config, output_data)

			go interactiveClient.StartInteraction()
			for {
				select {
				case res := <-sigs:
					switch res {
					default:
						os.Exit(0)
					}
				case res := <-interactiveClient.State:
					switch res {
					case interactive.E_EXITED:
						os.Exit(0)
					}
				}
			}
		}
	},
}

// resolveResourceSelection reconciles --resource with --filter and returns the
// filters to run plus the resource name to select on.
//
// --resource Kind/Name narrows the analysis to a single object: the kind half
// picks the analyzer (the mechanism --filter already provides) and the name half
// becomes a field selector on the list call.
//
// The two flags must agree. The resource name is handed to every analyzer that
// runs, so allowing an unrelated --filter alongside --resource would make those
// analyzers query metadata.name for a kind the user never asked about - e.g.
// `--resource Deployment/foo --filter Deployment,Service` would also report a
// Service named "foo". Rather than silently discarding the user's --filter, a
// contradictory combination is rejected.
func resolveResourceSelection(resource string, filters []string) ([]string, string, error) {
	if resource == "" {
		return filters, "", nil
	}
	kind, name, found := strings.Cut(resource, "/")
	if !found || kind == "" || name == "" {
		return nil, "", fmt.Errorf("--resource must be in Kind/Name format (e.g. Deployment/my-app)")
	}
	if len(filters) == 0 {
		return []string{kind}, name, nil
	}
	for _, f := range filters {
		if !strings.EqualFold(strings.TrimSpace(f), kind) {
			return nil, "", fmt.Errorf(
				"--resource %s selects only %s, but --filter also requests %q; drop --filter or set it to %s",
				resource, kind, strings.TrimSpace(f), kind)
		}
	}
	return []string{kind}, name, nil
}

func init() {
	// namespace flag
	AnalyzeCmd.Flags().StringVarP(&namespace, "namespace", "n", "", "Namespace to analyze")
	// no cache flag
	AnalyzeCmd.Flags().BoolVarP(&nocache, "no-cache", "c", false, "Do not use cached data")
	// anonymize flag
	AnalyzeCmd.Flags().BoolVarP(&anonymize, "anonymize", "a", false, "Anonymize data before sending it to the AI backend. This flag masks sensitive data, such as Kubernetes object names and labels, by replacing it with a key. However, please note that this flag does not currently apply to events.")
	// array of strings flag
	AnalyzeCmd.Flags().StringSliceVarP(&filters, "filter", "f", []string{}, "Filter for these analyzers (e.g. Pod, PersistentVolumeClaim, Service, ReplicaSet)")
	// explain flag
	AnalyzeCmd.Flags().BoolVarP(&explain, "explain", "e", false, "Explain the problem to me")
	// add flag for backend
	AnalyzeCmd.Flags().StringVarP(&backend, "backend", "b", "", "Backend AI provider")
	// output as json
	AnalyzeCmd.Flags().StringVarP(&output, "output", "o", "text", "Output format (text, json)")
	// add language options for output
	AnalyzeCmd.Flags().StringVarP(&language, "language", "l", "english", "Languages to use for AI (e.g. 'English', 'Spanish', 'French', 'German', 'Italian', 'Portuguese', 'Dutch', 'Russian', 'Chinese', 'Japanese', 'Korean')")
	// add max concurrency
	AnalyzeCmd.Flags().IntVarP(&maxConcurrency, "max-concurrency", "m", 10, "Maximum number of concurrent requests to the Kubernetes API server")
	// kubernetes doc flag
	AnalyzeCmd.Flags().BoolVarP(&withDoc, "with-doc", "d", false, "Give me the official documentation of the involved field")
	// interactive mode flag
	AnalyzeCmd.Flags().BoolVarP(&interactiveMode, "interactive", "i", false, "Enable interactive mode that allows further conversation with LLM about the problem. Works only with --explain flag")
	// custom analysis flag
	AnalyzeCmd.Flags().BoolVarP(&customAnalysis, "custom-analysis", "z", false, "Enable custom analyzers")
	// add custom headers flag
	AnalyzeCmd.Flags().StringSliceVarP(&customHeaders, "custom-headers", "r", []string{}, "Custom Headers, <key>:<value> (e.g CustomHeaderKey:CustomHeaderValue AnotherHeader:AnotherValue)")
	// label selector flag
	AnalyzeCmd.Flags().StringVarP(&labelSelector, "selector", "L", "", "Label selector (label query) to filter on, supports '=', '==', and '!='. (e.g. -L key1=value1,key2=value2). Matching objects must satisfy all of the specified label constraints.")
	// resource flag
	AnalyzeCmd.Flags().StringVar(&resource, "resource", "", "Analyze a single resource in Kind/Name format (e.g. Deployment/my-app). Combine with -n to scope the namespace.")
	// print stats
	AnalyzeCmd.Flags().BoolVarP(&withStats, "with-stat", "s", false, "Print analysis stats (time taken per analyzer) in addition to the normal output.")
	// client-side rate limits for the Kubernetes API
	AnalyzeCmd.Flags().Float64Var(&kubeQPS, "kube-client-qps", 0, "Client-side QPS for the Kubernetes API server (0 keeps the client-go default of 5; negative values are ignored)")
	AnalyzeCmd.Flags().IntVar(&kubeBurst, "kube-client-burst", 0, "Client-side burst for the Kubernetes API server (0 keeps the client-go default of 10; negative values are ignored)")
}
