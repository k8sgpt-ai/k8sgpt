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

package analysis

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fatih/color"
	openapi_v2 "github.com/google/gnostic/openapiv2"
	"github.com/k8sgpt-ai/k8sgpt/pkg/ai"
	"github.com/k8sgpt-ai/k8sgpt/pkg/analyzer"
	"github.com/k8sgpt-ai/k8sgpt/pkg/cache"
	"github.com/k8sgpt-ai/k8sgpt/pkg/common"
	"github.com/k8sgpt-ai/k8sgpt/pkg/custom"
	"github.com/k8sgpt-ai/k8sgpt/pkg/kubernetes"
	"github.com/k8sgpt-ai/k8sgpt/pkg/settings"
	"github.com/k8sgpt-ai/k8sgpt/pkg/util"
	"github.com/schollz/progressbar/v3"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type Analysis struct {
	Context            context.Context
	Filters            []string
	Client             *kubernetes.Client
	Language           string
	AIClient           ai.IAI
	Results            []common.Result
	Errors             []string
	Namespace          string
	LabelSelector      string
	ResourceName       string
	Cache              cache.ICache
	Explain            bool
	MaxConcurrency     int
	AnalysisAIProvider string // The name of the AI Provider used for this analysis
	AIModel            string // The model of the AI Provider, part of the cache key
	WithDoc            bool
	WithStats          bool
	Stats              []common.AnalysisStats
	Excluded           int // failures muted by the exclusions config (issue #372)
}

type (
	AnalysisStatus string
	AnalysisErrors []string
)

const (
	StateOK              AnalysisStatus = "OK"
	StateProblemDetected AnalysisStatus = "ProblemDetected"
)

type JsonOutput struct {
	Provider string          `json:"provider"`
	Errors   AnalysisErrors  `json:"errors"`
	Status   AnalysisStatus  `json:"status"`
	Problems int             `json:"problems"`
	Excluded int             `json:"excluded,omitempty"`
	Results  []common.Result `json:"results"`
}

func NewAnalysis(
	backend string,
	language string,
	filters []string,
	namespace string,
	labelSelector string,
	noCache bool,
	explain bool,
	maxConcurrency int,
	withDoc bool,
	interactiveMode bool,
	httpHeaders []string,
	withStats bool,
	qps float64,
	burst int,
) (*Analysis, error) {
	// Get kubernetes client from viper.
	kubecontext := settings.GetString("kubecontext")
	kubeconfig := settings.GetString("kubeconfig")
	verbose := settings.GetBool("verbose")
	client, err := kubernetes.NewClient(kubecontext, kubeconfig, kubernetes.WithRateLimits(float32(qps), burst))
	if verbose {
		fmt.Fprintln(os.Stderr, "Debug: Checking kubernetes client initialization.")
	}
	if err != nil {
		return nil, fmt.Errorf("initialising kubernetes client: %w", err)
	}
	if verbose {
		fmt.Fprintf(os.Stderr, "Debug: Kubernetes client initialized, server=%s.\n", client.Config.Host)
	}

	// Load remote cache if it is configured.
	cache, err := cache.GetCacheConfiguration()
	if verbose {
		fmt.Fprintln(os.Stderr, "Debug: Checking cache configuration.")
	}
	if err != nil {
		return nil, err
	}
	if verbose {
		fmt.Fprintf(os.Stderr, "Debug: Cache configuration loaded, type=%s.\n", cache.GetName())
	}

	if noCache {
		cache.DisableCache()
		if verbose {
			fmt.Fprintln(os.Stderr, "Debug: Cache disabled.")
		}
	}

	a := &Analysis{
		Context:        context.Background(),
		Filters:        filters,
		Client:         client,
		Language:       language,
		Namespace:      namespace,
		LabelSelector:  labelSelector,
		Cache:          cache,
		Explain:        explain,
		MaxConcurrency: maxConcurrency,
		WithDoc:        withDoc,
		WithStats:      withStats,
	}
	if verbose {
		fmt.Fprint(os.Stderr, "Debug: Analysis configuration loaded, ")
		fmt.Fprintf(os.Stderr, "filters=%v, language=%s, ", filters, language)
		if namespace == "" {
			fmt.Fprintf(os.Stderr, "namespace=none, ")
		} else {
			fmt.Fprintf(os.Stderr, "namespace=%s, ", namespace)
		}
		if labelSelector == "" {
			fmt.Fprintf(os.Stderr, "labelSelector=none, ")
		} else {
			fmt.Fprintf(os.Stderr, "labelSelector=%s, ", labelSelector)
		}
		fmt.Fprintf(os.Stderr, "explain=%t, maxConcurrency=%d, ", explain, maxConcurrency)
		fmt.Fprintf(os.Stderr, "withDoc=%t, withStats=%t.\n", withDoc, withStats)
	}
	if !explain {
		// Return early if AI use was not requested.
		return a, nil
	}

	var configAI ai.AIConfiguration
	if verbose {
		fmt.Fprintln(os.Stderr, "Debug: Checking AI configuration.")
	}
	if err := settings.UnmarshalKey("ai", &configAI); err != nil {
		return nil, err
	}

	if len(configAI.Providers) == 0 {
		return nil, errors.New("AI provider not specified in configuration. Please run k8sgpt auth")
	}

	// Backend string will have high priority than a default provider
	// Hence, use the default provider only if the backend is not specified by the user.
	if configAI.DefaultProvider != "" && backend == "" {
		backend = configAI.DefaultProvider
		if verbose {
			fmt.Fprintf(os.Stderr, "Debug: Using default AI provider %s.\n", backend)
		}
	}

	if backend == "" {
		backend = "openai"
		if verbose {
			fmt.Fprintf(os.Stderr, "Debug: Using default AI provider %s.\n", backend)
		}
	}

	var aiProvider ai.AIProvider
	for _, provider := range configAI.Providers {
		if backend == provider.Name {
			aiProvider = provider
			break
		}
	}

	if aiProvider.Name == "" {
		return nil, fmt.Errorf("AI provider %s not specified in configuration. Please run k8sgpt auth", backend)
	}

	if verbose {
		fmt.Fprintf(os.Stderr, "Debug: AI configuration loaded, provider=%s, ", backend)
		fmt.Fprintf(os.Stderr, "baseUrl=%s, model=%s.\n", aiProvider.BaseURL, aiProvider.Model)
	}

	aiClient := ai.NewClient(aiProvider.Name)

	customHeaders := util.NewHeaders(httpHeaders)

	// Merge CLI and config headers, with CLI headers having higher priority
	var cliHeaderKeys []string
	for _, header := range customHeaders {
		for key := range header {
			cliHeaderKeys = append(cliHeaderKeys, http.CanonicalHeaderKey(key))
		}
	}

	for _, header := range aiProvider.CustomHeaders {
		filteredCopy := header.Clone()
		for key := range header {
			if slices.Contains(cliHeaderKeys, http.CanonicalHeaderKey(key)) {
				delete(filteredCopy, key)
			}
		}
		if len(filteredCopy) > 0 {
			customHeaders = append(customHeaders, filteredCopy)
		}
	}

	aiProvider.CustomHeaders = customHeaders
	if verbose {
		fmt.Fprintln(os.Stderr, "Debug: Checking AI client initialization.")
	}
	if err := aiClient.Configure(&aiProvider); err != nil {
		return nil, err
	}
	if verbose {
		fmt.Fprintln(os.Stderr, "Debug: AI client initialized.")
	}
	a.AIClient = aiClient
	a.AnalysisAIProvider = aiProvider.Name
	a.AIModel = aiProvider.Model
	return a, nil
}

func (a *Analysis) CustomAnalyzersAreAvailable() bool {
	var customAnalyzers []custom.CustomAnalyzer
	if err := settings.UnmarshalKey("custom_analyzers", &customAnalyzers); err != nil {
		return false
	}
	return len(customAnalyzers) > 0
}

// CoreFiltersAfterCustom removes filters already claimed by custom analyzers.
func CoreFiltersAfterCustom(filters, matchedCustomFilters []string) []string {
	if len(matchedCustomFilters) == 0 {
		return filters
	}
	customFilterSet := make(map[string]struct{}, len(matchedCustomFilters))
	for _, filter := range matchedCustomFilters {
		customFilterSet[filter] = struct{}{}
	}
	coreFilters := make([]string, 0, len(filters))
	for _, filter := range filters {
		if _, isCustom := customFilterSet[filter]; !isCustom {
			coreFilters = append(coreFilters, filter)
		}
	}
	return coreFilters
}

func (a *Analysis) RunCustomAnalysis() []string {
	// Validate namespace if specified, consistent with built-in filter behavior.
	// Only abort on a confirmed NotFound, as RunAnalysis does: a Forbidden (or
	// any other) error from Get does not mean the namespace is missing.
	if a.Namespace != "" && a.Client != nil {
		_, err := a.Client.Client.CoreV1().Namespaces().Get(a.Context, a.Namespace, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			a.Errors = append(a.Errors, fmt.Sprintf("namespace %q not found: %s", a.Namespace, err))
			return nil
		}
	}

	var customAnalyzers []custom.CustomAnalyzer
	if err := settings.UnmarshalKey("custom_analyzers", &customAnalyzers); err != nil {
		a.Errors = append(a.Errors, err.Error())
		return nil
	}

	filterSet := make(map[string]struct{}, len(a.Filters))
	for _, filter := range a.Filters {
		filterSet[filter] = struct{}{}
	}
	selected := make([]custom.CustomAnalyzer, 0, len(customAnalyzers))
	matchedFilters := make([]string, 0, len(customAnalyzers))
	for _, customAnalyzer := range customAnalyzers {
		if _, ok := filterSet[customAnalyzer.Name]; ok {
			selected = append(selected, customAnalyzer)
			matchedFilters = append(matchedFilters, customAnalyzer.Name)
		}
	}
	if len(matchedFilters) > 0 {
		customAnalyzers = selected
	}

	// Set a reasonable maximum for concurrency to prevent excessive memory allocation
	const maxAllowedConcurrency = 100
	concurrency := a.MaxConcurrency
	if concurrency <= 0 {
		concurrency = 10 // Default value if not set
	} else if concurrency > maxAllowedConcurrency {
		concurrency = maxAllowedConcurrency // Cap at a reasonable maximum
	}

	semaphore := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	var mutex sync.Mutex
	verbose := settings.GetBool("verbose")
	if verbose {
		if len(customAnalyzers) == 0 {
			fmt.Fprintln(os.Stderr, "Debug: No custom analyzers found.")
		} else {
			cAnalyzerNames := make([]string, len(customAnalyzers))
			for i, cAnalyzer := range customAnalyzers {
				cAnalyzerNames[i] = cAnalyzer.Name
			}
			fmt.Fprintf(os.Stderr, "Debug: Found custom analyzers %v.\n", cAnalyzerNames)
		}
	}
	for _, cAnalyzer := range customAnalyzers {
		wg.Add(1)
		semaphore <- struct{}{}
		go func(analyzer custom.CustomAnalyzer, wg *sync.WaitGroup, semaphore chan struct{}) {
			defer wg.Done()
			defer func() { <-semaphore }()
			canClient, err := custom.NewClient(cAnalyzer.Connection)
			if err != nil {
				mutex.Lock()
				a.Errors = append(a.Errors, fmt.Sprintf("Client creation error for %s analyzer", cAnalyzer.Name))
				mutex.Unlock()
				return
			}
			defer func() {
				if cerr := canClient.Close(); cerr != nil {
					mutex.Lock()
					a.Errors = append(a.Errors, fmt.Sprintf("Client close error for %s analyzer", cAnalyzer.Name))
					mutex.Unlock()
				}
			}()
			if verbose {
				fmt.Fprintf(os.Stderr, "Debug: %s launched.\n", cAnalyzer.Name)
			}

			result, err := canClient.Run()
			if err == nil && result.Name == "" && len(result.Error) == 0 {
				// The analyzer returned RunResponse.Result == nil, i.e. "I ran and found nothing".
				// custom.Client.Run() only populates its result when Result != nil, so what we hold
				// here is the zero value: no Name, no Error.
				//
				// Appending it produces a result no consumer can use, and it is actively harmful to
				// k8sgpt-operator: MapResults derives Result.metadata.name from result.Name, so an
				// empty Name yields an object that fails CRD validation ("metadata.name: Required
				// value, spec.error: Required value"). processRawResults returns on the first such
				// failure, so ONE analyzer with no findings aborts the reconcile before the
				// remaining results are written — and because it ranges over a map, the subset that
				// survives differs every cycle.
				//
				// Skipping it is also what the CLI already implies: a custom analyzer with nothing
				// to report should contribute nothing, not an empty entry.
				if verbose {
					fmt.Fprintf(os.Stderr, "Debug: %s completed with no findings.\n", cAnalyzer.Name)
				}
				return
			}
			if result.Kind == "" {
				// for custom analyzer name, we must use a lowercase RFC 1123 subdomain must consist of lower case alphanumeric characters, '-' or '.',
				//and must start and end with an alphanumeric character (e.g. 'example.com',
				//regex used for validation is '[a-z0-9]([-a-z0-9]*[a-z0-9])?(\\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*')
				result.Kind = cAnalyzer.Name
			}
			if err != nil {
				mutex.Lock()
				a.Errors = append(a.Errors, fmt.Sprintf("[%s] %s", cAnalyzer.Name, err))
				mutex.Unlock()
				if verbose {
					fmt.Fprintf(os.Stderr, "Debug: %s completed with errors.\n", cAnalyzer.Name)
				}
			} else {
				mutex.Lock()
				a.Results = append(a.Results, result)
				mutex.Unlock()
				if verbose {
					fmt.Fprintf(os.Stderr, "Debug: %s completed without errors.\n", cAnalyzer.Name)
				}
			}
		}(cAnalyzer, &wg, semaphore)
	}
	wg.Wait()
	return matchedFilters
}

func (a *Analysis) RunAnalysis() {
	// Validate namespace if specified; otherwise a typo'd namespace silently
	// yields empty results from every analyzer, misreporting a clean cluster.
	// Only abort on a confirmed NotFound: a service account scoped to a single
	// namespace often cannot Get the Namespace object itself, and that
	// Forbidden (or any other transient) error must not block an analysis
	// that would otherwise succeed.
	if a.Namespace != "" && a.Client != nil {
		_, err := a.Client.Client.CoreV1().Namespaces().Get(a.Context, a.Namespace, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			a.Errors = append(a.Errors, fmt.Sprintf("namespace %q not found: %s", a.Namespace, err))
			return
		}
	}

	activeFilters := settings.GetStringSlice("active_filters")
	verbose := settings.GetBool("verbose")

	coreAnalyzerMap, analyzerMap := analyzer.GetAnalyzerMap()

	// we get the openapi schema from the server only if required by the flag "with-doc"
	openapiSchema := &openapi_v2.Document{}
	if a.WithDoc {
		var openApiErr error

		if verbose {
			fmt.Fprintln(os.Stderr, "Debug: Fetching Kubernetes docs.")
		}
		openapiSchema, openApiErr = a.Client.Client.Discovery().OpenAPISchema()
		if verbose {
			fmt.Fprintln(os.Stderr, "Debug: Checking Kubernetes docs.")
		}
		if openApiErr != nil {
			a.Errors = append(a.Errors, fmt.Sprintf("[KubernetesDoc] %s", openApiErr))
		}
	}

	analyzerConfig := common.Analyzer{
		Client:        a.Client,
		Context:       a.Context,
		Namespace:     a.Namespace,
		LabelSelector: a.LabelSelector,
		ResourceName:  a.ResourceName,
		AIClient:      a.AIClient,
		OpenapiSchema: openapiSchema,
	}

	// Set a reasonable maximum for concurrency to prevent excessive memory allocation
	const maxAllowedConcurrency = 100
	concurrency := a.MaxConcurrency
	if concurrency <= 0 {
		concurrency = 10 // Default value if not set
	} else if concurrency > maxAllowedConcurrency {
		concurrency = maxAllowedConcurrency // Cap at a reasonable maximum
	}

	semaphore := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	var mutex sync.Mutex
	// if there are no filters selected and no active_filters then run coreAnalyzer
	if len(a.Filters) == 0 && len(activeFilters) == 0 {
		if verbose {
			fmt.Fprintln(os.Stderr, "Debug: No filters selected and no active filters found, run all core analyzers.")
		}
		for name, analyzer := range coreAnalyzerMap {
			wg.Add(1)
			semaphore <- struct{}{}
			go a.executeAnalyzer(analyzer, name, analyzerConfig, semaphore, &wg, &mutex)

		}
		wg.Wait()
		return
	}
	// if the filters flag is specified
	if len(a.Filters) != 0 {
		if verbose {
			fmt.Fprintf(os.Stderr, "Debug: Filter flags %v specified, run selected core analyzers.\n", a.Filters)
		}
		for _, filter := range a.Filters {
			if analyzer, ok := analyzerMap[filter]; ok {
				semaphore <- struct{}{}
				wg.Add(1)
				go a.executeAnalyzer(analyzer, filter, analyzerConfig, semaphore, &wg, &mutex)
			} else {
				a.Errors = append(a.Errors, fmt.Sprintf("\"%s\" filter does not exist. Please run k8sgpt filters list.", filter))
			}
		}
		wg.Wait()
		return
	}

	// use active_filters
	if len(activeFilters) > 0 && verbose {
		fmt.Fprintf(os.Stderr, "Debug: Found active filters %v, run selected core analyzers.\n", activeFilters)
	}
	for _, filter := range activeFilters {
		if analyzer, ok := analyzerMap[filter]; ok {
			semaphore <- struct{}{}
			wg.Add(1)
			go a.executeAnalyzer(analyzer, filter, analyzerConfig, semaphore, &wg, &mutex)
		}
	}
	wg.Wait()
}

func (a *Analysis) executeAnalyzer(selected common.IAnalyzer, filter string, analyzerConfig common.Analyzer, semaphore chan struct{}, wg *sync.WaitGroup, mutex *sync.Mutex) {
	defer wg.Done()

	// Start the timer. Every run is timed so the Prometheus histogram is
	// populated whether or not --with-stat was requested.
	startTime := time.Now()

	// Run the analyzer
	verbose := settings.GetBool("verbose")
	if verbose {
		fmt.Fprintf(os.Stderr, "Debug: %s launched.\n", reflect.TypeOf(selected).Name())
	}
	results, err := selected.Analyze(analyzerConfig)
	if err != nil {
		// stdout carries the report (json output must stay parseable)
		fmt.Fprintln(os.Stderr, err)
	}
	// Measure the time taken
	elapsedTime := time.Since(startTime)
	analyzer.AnalyzerDurationMetric.WithLabelValues(filter).Observe(elapsedTime.Seconds())
	stat := common.AnalysisStats{
		Analyzer:     filter,
		DurationTime: elapsedTime,
	}

	mutex.Lock()
	defer mutex.Unlock()

	if err != nil {
		if a.WithStats {
			a.Stats = append(a.Stats, stat)
		}
		a.Errors = append(a.Errors, fmt.Sprintf("[%s] %s", filter, err))
		if verbose {
			fmt.Fprintf(os.Stderr, "Debug: %s completed with errors.\n", reflect.TypeOf(selected).Name())
		}
	} else {
		if a.WithStats {
			a.Stats = append(a.Stats, stat)
		}
		a.Results = append(a.Results, results...)
		if verbose {
			fmt.Fprintf(os.Stderr, "Debug: %s completed without errors.\n", reflect.TypeOf(selected).Name())
		}
	}
	<-semaphore
}

// resourceSensitive derives masking pairs from a result's own identity.
//
// Result.Name is the path the analyzer keyed the resource on: "namespace/name"
// for namespaced resources, "namespace/pod/container" for the container-level
// analyzers, and a bare name for cluster-scoped ones such as Node. Those
// segments are exactly the identifiers that appear verbatim inside Kubernetes
// event messages and status conditions, which analyzers copy straight into
// Failure.Text with an empty Failure.Sensitive, so they reach the AI provider
// unmasked even under --anonymize (issue #560).
//
// Deriving them here covers every analyzer at once, including the ones that
// never populated Sensitive and any added later. Analyzers that do declare
// their own entries keep working: the two sets compose.
func resourceSensitive(name string) []common.Sensitive {
	var sensitive []common.Sensitive
	for _, segment := range strings.Split(name, "/") {
		// Masking the empty string would match everywhere and shred the text
		// in both directions.
		if segment == "" {
			continue
		}
		sensitive = append(sensitive, common.Sensitive{
			Unmasked: segment,
			Masked:   util.MaskString(segment),
		})
	}
	return sensitive
}

// sensitiveMapping merges the pairs the analyzers declared with the ones
// derived from the result's identity into a single deduplicated set, ordered
// longest unmasked value first.
//
// The values overlap. A result named "prod/api-prod" derives both "prod" and
// "api-prod", and a declared value can contain a derived one the same way.
// Applying the pairs one at a time in declaration order masks the "prod"
// suffix inside the pod name first, after which "api-prod" no longer matches
// and "api-" is left in the prompt. Ordering longest first and replacing in a
// single pass (see maskText) matches the complete identifier instead.
//
// Deduplicating on the unmasked value also keeps one identifier from having
// two different masks, which would only be reversed by whichever pair the
// unmasking happened to reach first.
func sensitiveMapping(sets ...[]common.Sensitive) []common.Sensitive {
	seen := make(map[string]bool)
	var mapping []common.Sensitive
	for _, set := range sets {
		for _, s := range set {
			// An empty value matches at every position and would shred the
			// text in either direction.
			if s.Unmasked == "" || s.Masked == "" || seen[s.Unmasked] {
				continue
			}
			seen[s.Unmasked] = true
			mapping = append(mapping, s)
		}
	}
	sort.SliceStable(mapping, func(i, j int) bool {
		return len(mapping[i].Unmasked) > len(mapping[j].Unmasked)
	})
	return mapping
}

// replaceLongestFirst rewrites every needle in one left-to-right pass, so a
// replacement it just wrote is never itself rewritten by a later pair.
//
// Go's regexp prefers the earliest alternative that matches at a position, so
// listing the needles longest first is what makes a complete identifier win
// over a shorter one nested in it. The needles are literal values, not
// patterns, hence QuoteMeta: node names are routinely FQDNs whose "." would
// otherwise match any character, and masks are base64 that can contain "+"
// and "/".
func replaceLongestFirst(text string, needles []string, replacement map[string]string, suffix string) string {
	if len(needles) == 0 {
		return text
	}
	alternatives := make([]string, 0, len(needles))
	for _, needle := range needles {
		alternatives = append(alternatives, regexp.QuoteMeta(needle))
	}
	re := regexp.MustCompile(`(?:` + strings.Join(alternatives, "|") + `)` + suffix)
	return re.ReplaceAllStringFunc(text, func(match string) string {
		return replacement[match]
	})
}

func maskText(text string, mapping []common.Sensitive) string {
	needles := make([]string, 0, len(mapping))
	masked := make(map[string]string, len(mapping))
	for _, s := range mapping {
		needles = append(needles, s.Unmasked)
		masked[s.Unmasked] = s.Masked
	}
	// The trailing boundary preserves the behaviour of util.ReplaceIfMatch: a
	// value is redacted where it ends a word, not in the middle of a longer
	// identifier that merely starts with it.
	return replaceLongestFirst(text, needles, masked, `\b`)
}

func unmaskText(text string, mapping []common.Sensitive) string {
	ordered := make([]common.Sensitive, len(mapping))
	copy(ordered, mapping)
	// Longest first again, this time on the masks, since an analyzer is free
	// to declare a mask that contains another one.
	sort.SliceStable(ordered, func(i, j int) bool {
		return len(ordered[i].Masked) > len(ordered[j].Masked)
	})

	needles := make([]string, 0, len(ordered))
	unmasked := make(map[string]string, len(ordered))
	for _, s := range ordered {
		needles = append(needles, s.Masked)
		unmasked[s.Masked] = s.Unmasked
	}
	// No boundary on the way back: base64 masks can end in "=".
	return replaceLongestFirst(text, needles, unmasked, "")
}

func (a *Analysis) GetAIResults(output string, anonymize bool) error {
	if len(a.Results) == 0 {
		return nil
	}

	verbose := settings.GetBool("verbose")
	if verbose {
		fmt.Fprintln(os.Stderr, "Debug: Generating AI analysis.")
	}

	var bar *progressbar.ProgressBar
	if output != "json" {
		bar = progressbar.Default(int64(len(a.Results)))
	}

	for index, analysis := range a.Results {
		var texts []string

		// Analyzers only mask what they explicitly declare in Failure.Sensitive,
		// and most declare nothing for event-derived failures, so mask the
		// resource's own identity as well. See resourceSensitive. One mapping
		// covers the whole result in both directions, so overlapping values
		// resolve the same way going out and coming back.
		var mapping []common.Sensitive
		if anonymize {
			sets := make([][]common.Sensitive, 0, len(analysis.Error)+1)
			for _, failure := range analysis.Error {
				sets = append(sets, failure.Sensitive)
			}
			mapping = sensitiveMapping(append(sets, resourceSensitive(analysis.Name))...)
			// Numbered masks instead of the random ones: an unchanged finding
			// must give the same prompt in every analysis, because the cache
			// key is built from it. In capitals and with an underscore, so that
			// a model has no reason to capitalize, translate or hyphenate them.
			for i := range mapping {
				mapping[i].Masked = fmt.Sprintf("MASKED_%d", i+1)
			}
		}

		if bar != nil && verbose {
			bar.Describe(fmt.Sprintf("Analyzing %s", analysis.Kind))
		}

		for _, failure := range analysis.Error {
			if anonymize {
				failure.Text = maskText(failure.Text, mapping)
			}
			texts = append(texts, failure.Text)
		}

		promptTemplate := ai.PromptMap["default"]
		// If the resource `Kind` comes from an "integration plugin",
		// maybe a customized prompt template will be involved.
		if prompt, ok := ai.PromptMap[analysis.Kind]; ok {
			promptTemplate = prompt
		}
		result, err := a.getAIResultForSanitizedFailures(texts, promptTemplate)
		if errors.Is(err, ai.ErrEmptyCompletion) {
			// One blank answer must not hide the other findings: report it and go on.
			a.Errors = append(a.Errors, fmt.Sprintf("[%s %s] %v", analysis.Kind, analysis.Name, err))
			result, err = "", nil
		}
		if err != nil {
			// FIXME: can we avoid checking if output is json multiple times?
			//   maybe implement the progress bar better?
			if output != "json" {
				_ = bar.Exit()
			}

			// Check for exhaustion.
			if strings.Contains(err.Error(), "status code: 429") {
				return fmt.Errorf("exhausted API quota for AI provider %s: %v", a.AIClient.GetName(), err)
			}
			return fmt.Errorf("failed while calling AI provider %s: %v", a.AIClient.GetName(), err)
		}

		if anonymize {
			result = unmaskText(result, mapping)
		}

		analysis.Details = result
		if output != "json" {
			_ = bar.Add(1)
		}
		a.Results[index] = analysis
	}
	return nil
}

func (a *Analysis) getAIResultForSanitizedFailures(texts []string, promptTmpl string) (string, error) {
	inputKey := strings.Join(texts, " ")
	// Check for cached data.
	cacheKey := util.GetCacheKey(a.AIClient.GetName(), a.AIModel, a.Language, promptTmpl+inputKey)

	if !a.Cache.IsCacheDisabled() && a.Cache.Exists(cacheKey) {
		response, err := a.Cache.Load(cacheKey)
		if err != nil {
			return "", err
		}

		if response != "" {
			output, err := base64.StdEncoding.DecodeString(response)
			if err != nil {
				fmt.Fprintln(os.Stderr, color.RedString("error decoding cached data; ignoring cache item: %v", err))
			} else if strings.TrimSpace(string(output)) != "" {
				return string(output), nil
			} else {
				fmt.Fprintln(os.Stderr, color.RedString("cached data is empty; ignoring cache item"))
			}
		}
	}

	// Process template.
	prompt := fmt.Sprintf(strings.TrimSpace(promptTmpl), a.Language, inputKey)
	if a.AIClient.GetName() == ai.CustomRestClientName {
		// Use proper JSON marshaling to handle special characters in error messages
		// This fixes issues with quotes, newlines, and other special chars in inputKey
		customRestPrompt := struct {
			Language string `json:"language"`
			Message  string `json:"message"`
			Prompt   string `json:"prompt"`
		}{
			Language: a.Language,
			Message:  inputKey,
			Prompt:   prompt,
		}
		promptBytes, err := json.Marshal(customRestPrompt)
		if err != nil {
			return "", fmt.Errorf("failed to marshal customrest prompt: %w", err)
		}
		prompt = string(promptBytes)
	}
	response, err := a.AIClient.GetCompletion(a.Context, prompt)
	if err != nil {
		return "", err
	}

	if err = a.Cache.Store(cacheKey, base64.StdEncoding.EncodeToString([]byte(response))); err != nil {
		fmt.Fprintln(os.Stderr, color.RedString("error storing value to cache; value won't be cached: %v", err))
	}
	return response, nil
}

func (a *Analysis) Close() {
	if a.AIClient == nil {
		return
	}
	a.AIClient.Close()
}
