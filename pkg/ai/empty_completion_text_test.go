package ai

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	vertexgenai "cloud.google.com/go/vertexai/genai"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
	googlegenai "github.com/google/generative-ai-go/genai"
	"github.com/stretchr/testify/require"
)

// These backends notice an answer without text on their own. It has to be the
// same error, so that one blank answer does not end the analysis.
func TestAnswersWithoutTextAreEmptyCompletions(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"1","type":"message","role":"assistant","model":"test-model","content":[],"stop_reason":"max_tokens","usage":{"input_tokens":1,"output_tokens":1}}`))
	}))
	t.Cleanup(server.Close)

	tests := map[string]func() error{
		"anthropic": func() error {
			client := &AnthropicClient{}
			require.NoError(t, client.Configure(&AIProvider{Model: "test-model", Password: "test-key", BaseURL: server.URL, MaxTokens: 512}))
			_, err := client.GetCompletion(context.Background(), "why is my pod crashing?")
			return err
		},
		"amazonbedrockconverse": func() error {
			_, err := extractTextFromConverseOutput(&types.ConverseOutputMemberMessage{}, "test-model")
			return err
		},
		"google": func() error {
			_, err := googleAICandidateText(&googlegenai.Candidate{FinishReason: googlegenai.FinishReasonMaxTokens})
			return err
		},
		"googlevertexai": func() error {
			_, err := vertexAICandidateText(&vertexgenai.Candidate{FinishReason: vertexgenai.FinishReasonMaxTokens})
			return err
		},
	}
	for name, answer := range tests {
		t.Run(name, func(t *testing.T) {
			require.ErrorIs(t, answer(), ErrEmptyCompletion)
		})
	}
}
