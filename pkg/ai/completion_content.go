package ai

import (
	"errors"
	"fmt"
	"strings"
)

// ErrEmptyCompletion is returned when a provider answered with blank content.
var ErrEmptyCompletion = errors.New("received an empty completion from the AI provider")

// checkCompletionContent returns ErrEmptyCompletion when a provider answered with blank
// content, so callers do not treat an empty completion as a successful analysis.
func checkCompletionContent(content, finishReason string) error {
	if strings.TrimSpace(content) == "" {
		return fmt.Errorf("%w (finish reason: %s)", ErrEmptyCompletion, finishReason)
	}
	return nil
}
