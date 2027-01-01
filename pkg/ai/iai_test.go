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

import "testing"

func TestAIProviderGetAzureAPIVersion(t *testing.T) {
	provider := AIProvider{AzureAPIVersion: "2024-02-15-preview"}

	if got := provider.GetAzureAPIVersion(); got != "2024-02-15-preview" {
		t.Fatalf("expected Azure API version to be returned, got %q", got)
	}
}

func TestDefaultModel(t *testing.T) {
	// The other backends have no model that is always there, so the user has to choose one.
	want := map[string]string{
		"openai": "gpt-4o", "azureopenai": "gpt-4o", "localai": "gpt-4o", "amazonsagemaker": "gpt-4o",
		"customrest": "gpt-4o", "litellm": "gpt-4o", "gpt2giga": "gpt-4o", "noopai": "gpt-4o",
		"anthropic": anthropicDefaultModel, "googlevertexai": VERTEXAI_MODELS[0], "ollama": "llama3",
	}

	for _, backend := range Backends {
		if got := DefaultModel(backend); got != want[backend] {
			t.Errorf("DefaultModel(%q) = %q, want %q", backend, got, want[backend])
		}
	}
}
