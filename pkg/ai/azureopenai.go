package ai

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/sashabaranov/go-openai"
)

const azureAIClientName = "azureopenai"

type AzureAIClient struct {
	nopCloser

	client      *openai.Client
	model       string
	temperature float32
	topP        float32
	maxTokens   int
	// organizationId string
}

type customHeaderRoundTripper struct {
	headers []http.Header
	rt      http.RoundTripper
}

func (c *customHeaderRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clonedReq := req.Clone(req.Context())
	for _, header := range c.headers {
		for key, values := range header {
			for _, value := range values {
				clonedReq.Header.Add(key, value)
			}
		}
	}
	return c.rt.RoundTrip(clonedReq)
}

func (c *AzureAIClient) Configure(config IAIConfig) error {
	token := config.GetPassword()
	baseURL := config.GetBaseURL()
	engine := config.GetEngine()
	proxyEndpoint := config.GetProxyEndpoint()
	defaultConfig := openai.DefaultAzureConfig(token, baseURL)
	orgId := config.GetOrganizationId()
	azureAPIType := config.GetAzureAPIType()
	azureAPIVersion := config.GetAzureAPIVersion()

	if engine != "" {
		defaultConfig.AzureModelMapperFunc = func(model string) string {
			return engine
		}
	}

	customHeaders := config.GetCustomHeaders()
	if len(customHeaders) > 0 || proxyEndpoint != "" {
		transport := &http.Transport{
			Proxy: http.ProxyFromEnvironment,
		}
		if proxyEndpoint != "" {
			proxyUrl, err := url.Parse(proxyEndpoint)
			if err != nil {
				return err
			}
			transport.Proxy = http.ProxyURL(proxyUrl)
		}
		var rt http.RoundTripper = transport
		if len(customHeaders) > 0 {
			rt = &customHeaderRoundTripper{
				headers: customHeaders,
				rt:      transport,
			}
		}
		defaultConfig.HTTPClient = &http.Client{
			Timeout:   defaultHTTPTimeout,
			Transport: rt,
		}
	}
	if orgId != "" {
		defaultConfig.OrgID = orgId
	}
	if azureAPIVersion != "" {
		defaultConfig.APIVersion = azureAPIVersion
	}

	switch azureAPIType {
	case string(openai.APITypeAzure):
		defaultConfig.APIType = openai.APITypeAzure
	case string(openai.APITypeAzureAD):
		defaultConfig.APIType = openai.APITypeAzureAD
	case string(openai.APITypeCloudflareAzure):
		defaultConfig.APIType = openai.APITypeCloudflareAzure
	}

	client := openai.NewClientWithConfig(defaultConfig)
	if client == nil {
		return errors.New("error creating Azure OpenAI client")
	}
	c.client = client
	c.model = config.GetModel()
	c.temperature = config.GetTemperature()
	c.topP = config.GetTopP()
	// Sent as max_completion_tokens (like the openai backend): reasoning
	// deployments reject max_tokens. Omitted from the request when unset.
	c.maxTokens = config.GetMaxTokens()
	return nil
}

func (c *AzureAIClient) GetCompletion(ctx context.Context, prompt string) (string, error) {
	// Create a completion request
	req := openai.ChatCompletionRequest{
		Model: c.model,
		Messages: []openai.ChatCompletionMessage{
			{
				Role:    openai.ChatMessageRoleUser,
				Content: prompt,
			},
		},
		Temperature:         c.temperature,
		TopP:                c.topP,
		MaxCompletionTokens: c.maxTokens,
	}
	resp, err := c.client.CreateChatCompletion(ctx, req)
	if err != nil && c.maxTokens > 0 {
		// Which token-limit field a deployment accepts depends on its model and
		// api-version: reasoning models reject max_tokens, and older api-versions
		// reject max_completion_tokens. Retry once with the other field.
		switch rejectedParam(err) {
		case "max_completion_tokens":
			req.MaxCompletionTokens, req.MaxTokens = 0, c.maxTokens
			resp, err = c.client.CreateChatCompletion(ctx, req)
		case "max_tokens":
			req.MaxCompletionTokens, req.MaxTokens = c.maxTokens, 0
			resp, err = c.client.CreateChatCompletion(ctx, req)
		}
	}
	if err != nil && rejectsSamplingParams(err) {
		// Reasoning deployments only accept the default sampling values: retry
		// once without them, as the openai backend does.
		req.Temperature, req.TopP = 0, 0
		resp, err = c.client.CreateChatCompletion(ctx, req)
	}
	if err != nil {
		return "", err
	}
	if len(resp.Choices) == 0 {
		return "", errors.New("no completion choices returned")
	}
	if err := checkCompletionContent(resp.Choices[0].Message.Content, string(resp.Choices[0].FinishReason)); err != nil {
		return "", err
	}
	return resp.Choices[0].Message.Content, nil
}

// rejectedParam returns the request parameter named by a 400 response, or "".
func rejectedParam(err error) string {
	var apiErr *openai.APIError
	if !errors.As(err, &apiErr) || apiErr.HTTPStatusCode != http.StatusBadRequest {
		return ""
	}
	if apiErr.Param != nil {
		return *apiErr.Param
	}
	// An api-version that does not know a parameter leaves param null and
	// names the parameter only in the message.
	name, found := strings.CutPrefix(apiErr.Message, "Unrecognized request argument supplied: ")
	if !found {
		return ""
	}
	return name
}

func (c *AzureAIClient) GetName() string {
	return azureAIClientName
}
