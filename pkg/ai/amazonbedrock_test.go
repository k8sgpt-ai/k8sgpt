package ai

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/k8sgpt-ai/k8sgpt/pkg/ai/bedrock_support"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Test models for unit testing
var testModels = []bedrock_support.BedrockModel{
	{
		Name:       "anthropic.claude-3-5-sonnet-20240620-v1:0",
		Completion: &bedrock_support.CohereMessagesCompletion{},
		Response:   &bedrock_support.CohereMessagesResponse{},
		Config: bedrock_support.BedrockModelConfig{
			MaxTokens:   100,
			Temperature: 0.5,
			TopP:        0.9,
			ModelName:   "anthropic.claude-3-5-sonnet-20240620-v1:0",
		},
	},
	{
		Name:       "anthropic.claude-3-5-sonnet-20241022-v2:0",
		Completion: &bedrock_support.CohereCompletion{},
		Response:   &bedrock_support.CohereResponse{},
		Config: bedrock_support.BedrockModelConfig{
			MaxTokens:   100,
			Temperature: 0.5,
			TopP:        0.9,
			ModelName:   "anthropic.claude-3-5-sonnet-20241022-v2:0",
		},
	},
	{
		Name:       "anthropic.claude-3-7-sonnet-20250219-v1:0",
		Completion: &bedrock_support.CohereCompletion{},
		Response:   &bedrock_support.CohereResponse{},
		Config: bedrock_support.BedrockModelConfig{
			MaxTokens:   100,
			Temperature: 0.5,
			TopP:        0.9,
			ModelName:   "anthropic.claude-3-7-sonnet-20250219-v1:0",
		},
	},
}

func TestBedrockModelConfig(t *testing.T) {
	client := &AmazonBedRockClient{models: testModels}

	// Should return error for ARN input (no exact match)
	_, err := client.getModelFromString("arn:aws:bedrock:us-east-1:*:inference-policy/anthropic.claude-3-5-sonnet-20240620-v1:0")
	assert.NotNil(t, err, "Should return error for ARN input")
}

func TestBedrockInvalidModel(t *testing.T) {
	client := &AmazonBedRockClient{models: testModels}

	// Should return error for invalid model name
	_, err := client.getModelFromString("arn:aws:s3:us-east-1:*:inference-policy/anthropic.claude-3-5-sonnet-20240620-v1:0")
	assert.NotNil(t, err, "Should return error for invalid model name")
}

func TestBedrockInferenceProfileARN(t *testing.T) {
	// Create a mock client with test models
	client := &AmazonBedRockClient{models: testModels}

	// Test with a valid inference profile ARN
	inferenceProfileARN := "arn:aws:bedrock:us-east-1:123456789012:inference-profile/my-profile"
	config := AIProvider{
		Model:          inferenceProfileARN,
		ProviderRegion: "us-east-1",
	}

	// This will fail in a real environment without mocks, but we're just testing the validation logic
	err := client.Configure(&config)
	// We expect an error since we can't actually call AWS in tests
	assert.NotNil(t, err, "Error should not be nil without AWS mocks")

	// Test with a valid application inference profile ARN
	appInferenceProfileARN := "arn:aws:bedrock:us-east-1:123456789012:application-inference-profile/my-profile"
	config = AIProvider{
		Model:          appInferenceProfileARN,
		ProviderRegion: "us-east-1",
	}

	// This will fail in a real environment without mocks, but we're just testing the validation logic
	err = client.Configure(&config)
	// We expect an error since we can't actually call AWS in tests
	assert.NotNil(t, err, "Error should not be nil without AWS mocks")

	// Test with an invalid inference profile ARN format
	invalidARN := "arn:aws:bedrock:us-east-1:123456789012:invalid-resource/my-profile"
	config = AIProvider{
		Model:          invalidARN,
		ProviderRegion: "us-east-1",
	}

	err = client.Configure(&config)
	assert.NotNil(t, err, "Error should not be nil for invalid inference profile ARN format")
}

func TestBedrockGetCompletionInferenceProfile(t *testing.T) {
	modelName := "arn:aws:bedrock:us-east-1:*:inference-policy/anthropic.claude-3-5-sonnet-20240620-v1:0"
	var inferenceModelModels = []bedrock_support.BedrockModel{
		{
			Name:       "anthropic.claude-3-5-sonnet-20240620-v1:0",
			Completion: &bedrock_support.CohereMessagesCompletion{},
			Response:   &bedrock_support.CohereMessagesResponse{},
			Config: bedrock_support.BedrockModelConfig{
				MaxTokens:   100,
				Temperature: 0.5,
				TopP:        0.9,
				ModelName:   modelName,
			},
		},
	}
	client := &AmazonBedRockClient{models: inferenceModelModels}

	config := AIProvider{
		Model: modelName,
	}
	err := client.Configure(&config)
	assert.Nil(t, err, "Error should be nil")
	assert.Equal(t, modelName, client.model.Config.ModelName, "Model name should match")
}

func TestGetModelFromString(t *testing.T) {
	client := &AmazonBedRockClient{models: testModels}

	tests := []struct {
		name      string
		model     string
		wantModel string
		wantErr   bool
	}{
		{
			name:      "exact model name match",
			model:     "anthropic.claude-3-5-sonnet-20240620-v1:0",
			wantModel: "anthropic.claude-3-5-sonnet-20240620-v1:0",
			wantErr:   false,
		},
		{
			name:      "partial model name match",
			model:     "claude-3-5-sonnet",
			wantModel: "anthropic.claude-3-5-sonnet-20240620-v1:0",
			wantErr:   true,
		},
		{
			name:      "model name with different version",
			model:     "anthropic.claude-3-5-sonnet-20241022-v2:0",
			wantModel: "anthropic.claude-3-5-sonnet-20241022-v2:0",
			wantErr:   false,
		},
		{
			name:      "non-existent model",
			model:     "non-existent-model",
			wantModel: "",
			wantErr:   true,
		},
		{
			name:      "empty model name",
			model:     "",
			wantModel: "",
			wantErr:   true,
		},
		{
			name:      "model name with extra spaces",
			model:     "  anthropic.claude-3-5-sonnet-20240620-v1:0  ",
			wantModel: "anthropic.claude-3-5-sonnet-20240620-v1:0",
			wantErr:   false,
		},
		{
			name:      "case insensitive match",
			model:     "ANTHROPIC.CLAUDE-3-5-SONNET-20240620-V1:0",
			wantModel: "anthropic.claude-3-5-sonnet-20240620-v1:0",
			wantErr:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotModel, err := client.getModelFromString(tt.model)
			if (err != nil) != tt.wantErr {
				t.Errorf("getModelFromString() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if !tt.wantErr && gotModel.Name != tt.wantModel {
				t.Errorf("getModelFromString() = %v, want %v", gotModel.Name, tt.wantModel)
			}
		})
	}
}

// TestDefaultModels tests that the client works with default models
func TestDefaultModels(t *testing.T) {
	client := &AmazonBedRockClient{}

	// Configure should initialize default models
	err := client.Configure(&AIProvider{
		Model: "anthropic.claude-v2",
	})

	assert.NoError(t, err, "Configure should not return an error")
	assert.NotNil(t, client.models, "Models should be initialized")
	assert.NotEmpty(t, client.models, "Models should not be empty")

	// Test finding a default model
	model, err := client.getModelFromString("anthropic.claude-v2")
	assert.NoError(t, err, "Should find the model")
	assert.Equal(t, "anthropic.claude-v2", model.Name, "Should find the correct model")

	for _, name := range []string{
		"anthropic.claude-opus-5",
		"us.anthropic.claude-opus-5",
		"global.anthropic.claude-opus-5",
		"anthropic.claude-sonnet-5-5",
		"us.anthropic.claude-sonnet-5-5",
		"global.anthropic.claude-sonnet-5-5",
		"anthropic.claude-opus-5-5",
		"us.anthropic.claude-opus-5-5",
		"global.anthropic.claude-opus-5-5",
		"anthropic.claude-sonnet-4-5-20250929-v1:0",
		"us.anthropic.claude-sonnet-4-5-20250929-v1:0",
		"eu.anthropic.claude-sonnet-4-5-20250929-v1:0",
		"au.anthropic.claude-sonnet-4-5-20250929-v1:0",
		"jp.anthropic.claude-sonnet-4-5-20250929-v1:0",
		"global.anthropic.claude-sonnet-4-5-20250929-v1:0",
		"anthropic.claude-haiku-4-5-20251001-v1:0",
		"us.anthropic.claude-haiku-4-5-20251001-v1:0",
		"eu.anthropic.claude-haiku-4-5-20251001-v1:0",
		"au.anthropic.claude-haiku-4-5-20251001-v1:0",
		"jp.anthropic.claude-haiku-4-5-20251001-v1:0",
		"in.anthropic.claude-haiku-4-5-20251001-v1:0",
		"global.anthropic.claude-haiku-4-5-20251001-v1:0",
		"anthropic.claude-opus-4-5-20251101-v1:0",
		"us.anthropic.claude-opus-4-5-20251101-v1:0",
		"eu.anthropic.claude-opus-4-5-20251101-v1:0",
		"global.anthropic.claude-opus-4-5-20251101-v1:0",
	} {
		_, err := client.getModelFromString(name)
		assert.NoError(t, err)
	}
}

func TestClaude5ModelsSendNoSamplingParameters(t *testing.T) {
	client := &AmazonBedRockClient{}
	assert.NoError(t, client.Configure(&AIProvider{Model: "anthropic.claude-v2"}))

	for _, name := range []string{
		"anthropic.claude-opus-5",
		"us.anthropic.claude-opus-5",
		"global.anthropic.claude-opus-5",
		"anthropic.claude-sonnet-5-5",
		"us.anthropic.claude-sonnet-5-5",
		"global.anthropic.claude-sonnet-5-5",
		"anthropic.claude-opus-5-5",
		"us.anthropic.claude-opus-5-5",
		"global.anthropic.claude-opus-5-5",
	} {
		model, err := client.getModelFromString(name)
		assert.NoError(t, err)
		assert.IsType(t, &bedrock_support.CohereMessagesNoSamplingCompletion{}, model.Completion, name)
	}
}

func TestValidateInferenceProfileArn(t *testing.T) {
	tests := []struct {
		name  string
		arn   string
		valid bool
	}{
		{
			name:  "valid inference profile ARN",
			arn:   "arn:aws:bedrock:us-east-1:123456789012:inference-profile/my-profile",
			valid: true,
		},
		{
			name:  "valid application inference profile ARN",
			arn:   "arn:aws:bedrock:us-east-1:123456789012:application-inference-profile/my-profile",
			valid: true,
		},
		{
			name:  "invalid service in ARN",
			arn:   "arn:aws:s3:us-east-1:123456789012:inference-profile/my-profile",
			valid: false,
		},
		{
			name:  "invalid resource type in ARN",
			arn:   "arn:aws:bedrock:us-east-1:123456789012:model/my-profile",
			valid: false,
		},
		{
			name:  "malformed ARN",
			arn:   "arn:aws:bedrock:us-east-1:inference-profile/my-profile",
			valid: false,
		},
		{
			name:  "not an ARN",
			arn:   "not-an-arn",
			valid: false,
		},
		{
			name:  "empty string",
			arn:   "",
			valid: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := validateInferenceProfileArn(tt.arn)
			assert.Equal(t, tt.valid, result, "validateInferenceProfileArn() result should match expected")
		})
	}
}

func TestGetRegionOrDefault(t *testing.T) {
	tests := []struct {
		name   string
		env    string
		region string
		want   string
	}{
		{name: "configured region is used", region: "eu-west-1", want: "eu-west-1"},
		{name: "AWS_DEFAULT_REGION wins over the configured region", env: "eu-west-3", region: "us-east-1", want: "eu-west-3"},
		{name: "default without any region", want: BEDROCK_DEFAULT_REGION},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("AWS_DEFAULT_REGION", tt.env)
			assert.Equal(t, tt.want, GetRegionOrDefault(tt.region))
		})
	}
}

// The ARN of an inference profile contains its region. Neither the configured
// region nor AWS_DEFAULT_REGION replaces it.
func TestInferenceProfileKeepsRegionOfARN(t *testing.T) {
	var authorization string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"models":[{"modelArn":"arn:aws:bedrock:eu-west-1::foundation-model/anthropic.claude-haiku-4-5-20251001-v1:0"}]}`))
	}))
	defer server.Close()
	t.Setenv("AWS_ENDPOINT_URL_BEDROCK", server.URL)
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	t.Setenv("AWS_DEFAULT_REGION", "eu-west-3")

	err := NewAmazonBedRockClient(nil).Configure(&AIProvider{
		Model:          "arn:aws:bedrock:eu-west-1:123456789012:inference-profile/my-profile",
		ProviderRegion: "us-west-2",
	})

	require.NoError(t, err)
	assert.Contains(t, authorization, "/eu-west-1/bedrock/")
}
