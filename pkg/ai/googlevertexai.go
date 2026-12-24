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

package ai

import (
	"context"
	"errors"
	"fmt"
	"os"

	"cloud.google.com/go/vertexai/genai"
	"github.com/fatih/color"
	"google.golang.org/api/option"
)

const googleVertexAIClientName = "googlevertexai"

type GoogleVertexAIClient struct {
	client *genai.Client

	model       string
	temperature float32
	topP        float32
	topK        int32
	maxTokens   int
}

// Vertex AI Gemini supported Regions
// https://docs.cloud.google.com/gemini/platform/resources/locations
const VERTEXAI_DEFAULT_REGION = "us-central1"

const (
	US_Central_1             = "us-central1"
	VertexAIUSEast1          = "us-east1"
	US_East_4                = "us-east4"
	US_East_5                = "us-east5"
	US_South_1               = "us-south1"
	US_West_1                = "us-west1"
	US_West_4                = "us-west4"
	North_America_Northeast1 = "northamerica-northeast1"
	South_America_East_1     = "southamerica-east1"
	Europe_Central_2         = "europe-central2"
	Europe_North_1           = "europe-north1"
	Europe_Southwest_1       = "europe-southwest1"
	Europe_West_1            = "europe-west1"
	Europe_West_2            = "europe-west2"
	Europe_West_3            = "europe-west3"
	Europe_West_4            = "europe-west4"
	Europe_West_6            = "europe-west6"
	Europe_West_8            = "europe-west8"
	Europe_West_9            = "europe-west9"
	Asia_East_1              = "asia-east1"
	Asia_East_2              = "asia-east2"
	Asia_Northeast_1         = "asia-northeast1"
	Asia_Northeast_3         = "asia-northeast3"
	Asia_South_1             = "asia-south1"
	Asia_Southeast_1         = "asia-southeast1"
	Australia_Southeast_1    = "australia-southeast1"

	// Locations that are not a single region.
	VertexAIGlobal        = "global"
	VertexAIMultiRegionUS = "us"
	VertexAIMultiRegionEU = "eu"
)

var VERTEXAI_SUPPORTED_REGION = []string{
	US_Central_1,
	VertexAIUSEast1,
	US_East_4,
	US_East_5,
	US_South_1,
	US_West_1,
	US_West_4,
	North_America_Northeast1,
	South_America_East_1,
	Europe_Central_2,
	Europe_North_1,
	Europe_Southwest_1,
	Europe_West_1,
	Europe_West_2,
	Europe_West_3,
	Europe_West_4,
	Europe_West_6,
	Europe_West_8,
	Europe_West_9,
	Asia_East_1,
	Asia_East_2,
	Asia_Northeast_1,
	Asia_Northeast_3,
	Asia_South_1,
	Asia_Southeast_1,
	Australia_Southeast_1,
	VertexAIGlobal,
	VertexAIMultiRegionUS,
	VertexAIMultiRegionEU,
}

const (
	ModelGeminiProV1         = "gemini-1.0-pro-001"    // Retired Model
	ModelGeminiFlashV3_8     = "gemini-3.8-flash"      // Latest Stable Model
	ModelGeminiFlashLiteV3_1 = "gemini-3.1-flash-lite" // Latest Stable Model
	ModelGeminiProV2_5       = "gemini-2.5-pro"        // Retired 2026-10-20
	ModelGeminiFlashV2_5     = "gemini-2.5-flash"      // Retired 2026-10-20
	ModelGeminiFlashV2       = "gemini-2.0-flash"      // Retired 2026-06-01
	ModelGeminiFlashLiteV2   = "gemini-2.0-flash-lite" // Retired 2026-06-01
	ModelGeminiProV1_5       = "gemini-1.5-pro-002"    // Retired 2025-09-24
	ModelGeminiFlashV1_5     = "gemini-1.5-flash-002"  // Retired 2025-09-24
)

var VERTEXAI_MODELS = []string{
	ModelGeminiFlashV3_8,
	ModelGeminiFlashLiteV3_1,
	ModelGeminiProV2_5,
	ModelGeminiFlashV2_5,
	ModelGeminiFlashV2,
	ModelGeminiFlashLiteV2,
	ModelGeminiProV1_5,
	ModelGeminiFlashV1_5,
	ModelGeminiProV1,
}

// GetModelOrDefault check config model
func GetVertexAIModelOrDefault(model string) string {

	// Check if the provided model is in the list
	for _, m := range VERTEXAI_MODELS {
		if m == model {
			return model // Return the provided model
		}
	}

	// Return the default model if the provided model is not in the list
	return VERTEXAI_MODELS[0]
}

// GetModelOrDefault check config region
func GetVertexAIRegionOrDefault(region string) string {

	// Check if the provided model is in the list
	for _, m := range VERTEXAI_SUPPORTED_REGION {
		if m == region {
			return region // Return the provided model
		}
	}

	// Return the default model if the provided model is not in the list
	return VERTEXAI_DEFAULT_REGION
}

// vertexAIClientOptions overrides the endpoint for the locations that are not a
// single region. The SDK always builds "<location>-aiplatform.googleapis.com",
// which is only correct for regions.
func vertexAIClientOptions(region string) []option.ClientOption {
	if endpoint := vertexAIEndpoint(region); endpoint != "" {
		return []option.ClientOption{option.WithEndpoint(endpoint)}
	}
	return nil
}

func vertexAIEndpoint(region string) string {
	switch region {
	case VertexAIGlobal:
		return "aiplatform.googleapis.com:443"
	case VertexAIMultiRegionUS, VertexAIMultiRegionEU:
		return fmt.Sprintf("aiplatform.%s.rep.googleapis.com:443", region)
	default:
		return ""
	}
}

func (g *GoogleVertexAIClient) Configure(config IAIConfig) error {
	ctx := context.Background()

	// Currently you can access VertexAI either by being authenticated via OAuth or Bearer token so we need to consider both
	projectId := config.GetProviderId()
	configuredRegion := config.GetProviderRegion()
	region := GetVertexAIRegionOrDefault(configuredRegion)
	if configuredRegion != "" && region != configuredRegion {
		// stderr, because stdout carries the json report and the MCP stdio protocol
		fmt.Fprintf(os.Stderr, "Warning: Vertex AI region %q is not supported, using %q instead.\n", configuredRegion, region)
	}

	client, err := genai.NewClient(ctx, projectId, region, vertexAIClientOptions(region)...)
	if err != nil {
		return fmt.Errorf("creating genai Google SDK client: %w", err)
	}

	g.client = client
	g.model = GetVertexAIModelOrDefault(config.GetModel())
	g.temperature = config.GetTemperature()
	g.topP = config.GetTopP()
	g.topK = config.GetTopK()
	g.maxTokens = maxTokensOrDefault(config.GetMaxTokens())

	return nil
}

func (g *GoogleVertexAIClient) GetCompletion(ctx context.Context, prompt string) (string, error) {

	model := g.client.GenerativeModel(g.model)
	model.SetTemperature(g.temperature)
	model.SetTopP(g.topP)
	model.SetTopK(g.topK)
	model.SetMaxOutputTokens(int32(g.maxTokens))

	// Google AI SDK is capable of different inputs than just text, for now set explicit text prompt type.
	// Similarly, we could stream the response. For now k8sgpt does not support streaming.
	resp, err := model.GenerateContent(ctx, genai.Text(prompt))
	if err != nil {
		return "", err
	}

	if len(resp.Candidates) == 0 {
		if resp.PromptFeedback.BlockReason > 0 {
			for _, r := range resp.PromptFeedback.SafetyRatings {
				if !r.Blocked {
					continue
				}
				return "", fmt.Errorf("completion blocked due to %v with probability %v", r.Category.String(), r.Probability.String())
			}
		}
		return "", errors.New("no completion returned; unknown reason")
	}

	// Format output.
	// TODO(bwplotka): Provider richer output in certain cases e.g. suddenly finished
	// completion based on finish reasons or safety rankings.
	got := resp.Candidates[0]
	output, err := vertexAICandidateText(got)
	if err != nil {
		return "", err
	}

	if got.CitationMetadata != nil && len(got.CitationMetadata.Citations) > 0 {
		output += "Citations:\n"
		for _, source := range got.CitationMetadata.Citations {
			// TODO(bwplotka): Give details around what exactly words could be attributed to the citation.
			output += fmt.Sprintf("* %s, %s\n", source.URI, source.License)
		}
	}
	return output, nil
}

// vertexAICandidateText returns the text parts of a candidate. Gemini sends a
// candidate without content when it stops generating before any text, e.g. on MAX_TOKENS
// (a thinking model can spend its whole budget first) or OTHER; the SDK already turns
// the blocked prompts and safety stops into errors before they get here.
func vertexAICandidateText(got *genai.Candidate) (string, error) {
	if got.Content == nil || len(got.Content.Parts) == 0 {
		return "", fmt.Errorf("completion returned no content; finish reason: %v, finish message: %q, safety ratings: %v",
			got.FinishReason.String(), got.FinishMessage, blockedVertexAIRatings(got.SafetyRatings))
	}

	var output string
	for _, part := range got.Content.Parts {
		switch o := part.(type) {
		case genai.Text:
			output += string(o)
			output += "\n"
		default:
			color.Yellow("found unsupported AI response part of type %T; ignoring", part)
		}
	}
	return output, nil
}

func blockedVertexAIRatings(ratings []*genai.SafetyRating) []string {
	var blocked []string
	for _, r := range ratings {
		if r.Blocked {
			blocked = append(blocked, fmt.Sprintf("%v (%v)", r.Category.String(), r.Probability.String()))
		}
	}
	return blocked
}

func (g *GoogleVertexAIClient) GetName() string {
	return googleVertexAIClientName
}

func (g *GoogleVertexAIClient) Close() {
	if err := g.client.Close(); err != nil {
		color.Red("googleai client close error: %v", err)
	}
}
