package ai

import (
	"strings"
	"testing"
)

func TestDefaultModelsExcludeAnnouncedEOLClaudeModels(t *testing.T) {
	retiredFragments := []string{
		"claude-sonnet-4-20250514",
		"claude-3-7-sonnet-20250219",
		"claude-3-5-sonnet-20240620",
		"claude-3-5-sonnet-20241022",
		"anthropic.claude-v1",
		"anthropic.claude-v2",
		"anthropic.claude-instant-v1",
		"claude-3-haiku-20240307",
	}

	for _, model := range defaultModels {
		for _, fragment := range retiredFragments {
			if strings.Contains(model.Name, fragment) {
				t.Errorf("defaultModels still contains retired model %q (matched %q)", model.Name, fragment)
			}
		}
	}

	activeSuccessors := []string{
		"anthropic.claude-sonnet-4-5-20250929-v1:0",
		"anthropic.claude-haiku-4-5-20251001-v1:0",
		"anthropic.claude-sonnet-5-5",
	}
	names := make(map[string]bool, len(defaultModels))
	for _, model := range defaultModels {
		names[model.Name] = true
	}
	for _, name := range activeSuccessors {
		if !names[name] {
			t.Errorf("defaultModels is missing current successor %q", name)
		}
	}
}
