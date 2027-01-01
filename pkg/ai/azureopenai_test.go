package ai

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// azureMockConfig implements IAIConfig for Azure OpenAI tests.
type azureMockConfig struct {
	baseURL         string
	azureAPIType    string
	azureAPIVersion string
	customHeaders   []http.Header
	engine          string
	proxyEndpoint   string
	organizationId  string
}

func (m *azureMockConfig) GetPassword() string             { return "test-token" }
func (m *azureMockConfig) GetModel() string                { return "gpt-4" }
func (m *azureMockConfig) GetBaseURL() string              { return m.baseURL }
func (m *azureMockConfig) GetProxyEndpoint() string        { return m.proxyEndpoint }
func (m *azureMockConfig) GetEndpointName() string         { return "" }
func (m *azureMockConfig) GetEngine() string               { return m.engine }
func (m *azureMockConfig) GetTemperature() float32         { return 0.0 }
func (m *azureMockConfig) GetProviderRegion() string       { return "" }
func (m *azureMockConfig) GetTopP() float32                { return 0.0 }
func (m *azureMockConfig) GetTopK() int32                  { return 0 }
func (m *azureMockConfig) GetMaxTokens() int               { return 0 }
func (m *azureMockConfig) GetStopSequences() []string      { return nil }
func (m *azureMockConfig) GetProviderId() string           { return "" }
func (m *azureMockConfig) GetCompartmentId() string        { return "" }
func (m *azureMockConfig) GetOrganizationId() string       { return m.organizationId }
func (m *azureMockConfig) GetAzureAPIType() string         { return m.azureAPIType }
func (m *azureMockConfig) GetAzureAPIVersion() string      { return m.azureAPIVersion }
func (m *azureMockConfig) GetCustomHeaders() []http.Header { return m.customHeaders }

// ---------------------------------------------------------------------------
// customHeaderRoundTripper tests
// ---------------------------------------------------------------------------

func TestCustomHeaderRoundTripper_InjectsHeaders(t *testing.T) {
	var receivedHeaders http.Header

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedHeaders = r.Header
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	rt := &customHeaderRoundTripper{
		headers: []http.Header{
			{"X-Custom-One": []string{"ValueA"}},
		},
		rt: http.DefaultTransport,
	}

	req, err := http.NewRequest(http.MethodGet, server.URL, nil)
	require.NoError(t, err)

	resp, err := rt.RoundTrip(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, "ValueA", receivedHeaders.Get("X-Custom-One"))
}

func TestCustomHeaderRoundTripper_MultipleHeaders(t *testing.T) {
	var receivedHeaders http.Header

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedHeaders = r.Header
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	rt := &customHeaderRoundTripper{
		headers: []http.Header{
			{"X-First": []string{"1"}},
			{"X-Second": []string{"2a", "2b"}},
		},
		rt: http.DefaultTransport,
	}

	req, err := http.NewRequest(http.MethodGet, server.URL, nil)
	require.NoError(t, err)

	resp, err := rt.RoundTrip(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, "1", receivedHeaders.Get("X-First"))
	assert.ElementsMatch(t, []string{"2a", "2b"}, receivedHeaders.Values("X-Second"))
}

func TestCustomHeaderRoundTripper_PreservesExistingHeaders(t *testing.T) {
	var receivedHeaders http.Header

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedHeaders = r.Header
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	rt := &customHeaderRoundTripper{
		headers: []http.Header{
			{"X-Injected": []string{"injected-value"}},
		},
		rt: http.DefaultTransport,
	}

	req, err := http.NewRequest(http.MethodGet, server.URL, nil)
	require.NoError(t, err)
	req.Header.Set("X-Existing", "existing-value")

	resp, err := rt.RoundTrip(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, "existing-value", receivedHeaders.Get("X-Existing"))
	assert.Equal(t, "injected-value", receivedHeaders.Get("X-Injected"))
}

// ---------------------------------------------------------------------------
// AzureAIClient.Configure() tests
// ---------------------------------------------------------------------------

func TestAzureAIClient_Configure_Success(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	config := &azureMockConfig{
		baseURL: server.URL,
		engine:  "gpt-4",
	}

	client := &AzureAIClient{}
	err := client.Configure(config)
	assert.NoError(t, err)
	assert.Equal(t, "gpt-4", client.model)
}

func TestAzureAIClient_Configure_APIType(t *testing.T) {
	tests := []struct {
		name         string
		azureAPIType string
	}{
		{"empty string keeps default", ""},
		{"AZURE type", "AZURE"},
		{"AZURE_AD type", "AZURE_AD"},
		{"CLOUDFLARE_AZURE type", "CLOUDFLARE_AZURE"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
			}))
			defer server.Close()

			config := &azureMockConfig{
				baseURL:      server.URL,
				engine:       "gpt-4",
				azureAPIType: tt.azureAPIType,
			}

			client := &AzureAIClient{}
			err := client.Configure(config)
			assert.NoError(t, err)
		})
	}
}

func TestAzureAIClient_GetCompletion_UsesConfiguredAPIVersion(t *testing.T) {
	requestReceived := make(chan *http.Request, 1)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestReceived <- r
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"choices": [{"message": {"content": "versioned response"}}]}`))
	}))
	defer server.Close()

	config := &azureMockConfig{
		baseURL:         server.URL,
		engine:          "k8sgpt-deployment",
		azureAPIVersion: "2024-02-15-preview",
	}

	client := &AzureAIClient{}
	err := client.Configure(config)
	require.NoError(t, err)

	result, err := client.GetCompletion(context.Background(), "test prompt")
	require.NoError(t, err)
	assert.Equal(t, "versioned response", result)

	request := <-requestReceived
	assert.Equal(t, "2024-02-15-preview", request.URL.Query().Get("api-version"))
	assert.Contains(t, request.URL.Path, "/openai/deployments/k8sgpt-deployment/chat/completions")
}

func TestAzureAIClient_Configure_CustomHeaders(t *testing.T) {
	headerReceived := make(chan http.Header, 1)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headerReceived <- r.Header
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"choices": [{"message": {"content": "test response"}}]}`))
	}))
	defer server.Close()

	config := &azureMockConfig{
		baseURL: server.URL,
		engine:  "gpt-4",
		customHeaders: []http.Header{
			{"X-Custom-Auth": []string{"bearer-token-123"}},
			{"X-Request-Source": []string{"k8sgpt"}},
		},
	}

	client := &AzureAIClient{}
	err := client.Configure(config)
	require.NoError(t, err)

	_, _ = client.GetCompletion(context.Background(), "test prompt")

	received := <-headerReceived
	assert.Equal(t, "bearer-token-123", received.Get("X-Custom-Auth"))
	assert.Equal(t, "k8sgpt", received.Get("X-Request-Source"))
}

func TestAzureAIClient_Configure_NoCustomHeaders_NoProxy(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	config := &azureMockConfig{
		baseURL: server.URL,
		engine:  "gpt-4",
	}

	client := &AzureAIClient{}
	err := client.Configure(config)
	assert.NoError(t, err)
}

func TestAzureAIClient_Configure_WithOrganizationId(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	config := &azureMockConfig{
		baseURL:        server.URL,
		engine:         "gpt-4",
		organizationId: "org-12345",
	}

	client := &AzureAIClient{}
	err := client.Configure(config)
	assert.NoError(t, err)
}

// ---------------------------------------------------------------------------
// AzureAIClient.GetCompletion() end-to-end tests
// ---------------------------------------------------------------------------

func TestAzureAIClient_GetCompletion_WithCustomHeaders(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Verify custom headers are present
		assert.Equal(t, "Value1", r.Header.Get("X-Custom-Header-1"))
		assert.ElementsMatch(t, []string{"Value2", "Value3"}, r.Header.Values("X-Custom-Header-2"))

		w.WriteHeader(http.StatusOK)
		mockResponse := `{"choices": [{"message": {"content": "azure test response"}}]}`
		_, _ = w.Write([]byte(mockResponse))
	}))
	defer server.Close()

	config := &azureMockConfig{
		baseURL: server.URL,
		engine:  "gpt-4",
		customHeaders: []http.Header{
			{"X-Custom-Header-1": []string{"Value1"}},
			{"X-Custom-Header-2": []string{"Value2", "Value3"}},
		},
	}

	client := &AzureAIClient{}
	err := client.Configure(config)
	require.NoError(t, err)

	result, err := client.GetCompletion(context.Background(), "test prompt")
	require.NoError(t, err)
	assert.Equal(t, "azure test response", result)
}

func TestAzureAIClient_GetCompletion_WithoutCustomHeaders(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		mockResponse := `{"choices": [{"message": {"content": "plain response"}}]}`
		_, _ = w.Write([]byte(mockResponse))
	}))
	defer server.Close()

	config := &azureMockConfig{
		baseURL: server.URL,
		engine:  "gpt-4",
	}

	client := &AzureAIClient{}
	err := client.Configure(config)
	require.NoError(t, err)

	result, err := client.GetCompletion(context.Background(), "test prompt")
	require.NoError(t, err)
	assert.Equal(t, "plain response", result)
}

func TestAzureAIClient_GetName(t *testing.T) {
	client := &AzureAIClient{}
	assert.Equal(t, "azureopenai", client.GetName())
}

// ---------------------------------------------------------------------------
// Microsoft Entra ID
// ---------------------------------------------------------------------------

// fakeCredential hands out a new token each time, as Entra ID does when the old one expires.
type fakeCredential struct {
	scopes []string
	err    error
}

func (f *fakeCredential) GetToken(_ context.Context, options policy.TokenRequestOptions) (azcore.AccessToken, error) {
	f.scopes = append(f.scopes, options.Scopes...)
	return azcore.AccessToken{Token: fmt.Sprintf("entra-%d", len(f.scopes))}, f.err
}

func useCredential(t *testing.T, credential azcore.TokenCredential) {
	t.Setenv("AZURE_FEDERATED_TOKEN_FILE", "/var/run/secrets/azure/tokens/azure-identity-token")
	original := azureCredential
	azureCredential = func() (azcore.TokenCredential, error) { return credential, nil }
	t.Cleanup(func() { azureCredential = original })
}

func TestAzureAIClient_GetCompletion_EntraID(t *testing.T) {
	tests := []struct {
		name          string
		apiType       string
		password      string
		noIdentity    bool
		authorization []string // of two completions
		apiKey        string
	}{
		{name: "AZURE_AD without a token", apiType: "AZURE_AD", authorization: []string{"Bearer entra-1", "Bearer entra-2"}},
		{name: "AZURE_AD without a token and without workload identity", apiType: "AZURE_AD", noIdentity: true, authorization: []string{"", ""}},
		{name: "AZURE_AD with a token", apiType: "AZURE_AD", password: "my-token", authorization: []string{"Bearer my-token", "Bearer my-token"}},
		{name: "AZURE with a key", apiType: "AZURE", password: "my-key", authorization: []string{"", ""}, apiKey: "my-key"},
		{name: "AZURE without a key", apiType: "AZURE", authorization: []string{"", ""}},
		{name: "CLOUDFLARE_AZURE without a key", apiType: "CLOUDFLARE_AZURE", authorization: []string{"", ""}},
		{name: "no type and no key", authorization: []string{"", ""}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useCredential(t, &fakeCredential{})
			if tt.noIdentity {
				t.Setenv("AZURE_FEDERATED_TOKEN_FILE", "")
			}
			var authorization []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				authorization = append(authorization, r.Header.Get("Authorization"))
				assert.Equal(t, tt.apiKey, r.Header.Get("api-key"))
				assert.Equal(t, "shop", r.Header.Get("X-Team"))
				_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`))
			}))
			defer server.Close()

			client := &AzureAIClient{}
			require.NoError(t, client.Configure(&AIProvider{
				BaseURL:       server.URL,
				Model:         "gpt-4",
				Password:      tt.password,
				AzureAPIType:  tt.apiType,
				CustomHeaders: []http.Header{{"X-Team": []string{"shop"}}},
			}))
			for range 2 {
				_, err := client.GetCompletion(t.Context(), "hello")
				require.NoError(t, err)
			}
			assert.Equal(t, tt.authorization, authorization)
		})
	}
}

func TestAzureAIClient_GetCompletion_EntraIDRefuses(t *testing.T) {
	useCredential(t, &fakeCredential{err: errors.New("AADSTS70021: no matching federated identity record found")})
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("the request was sent without a token")
	}))
	defer server.Close()

	client := &AzureAIClient{}
	require.NoError(t, client.Configure(&AIProvider{BaseURL: server.URL, Model: "gpt-4", AzureAPIType: "AZURE_AD"}))
	_, err := client.GetCompletion(t.Context(), "hello")
	require.ErrorContains(t, err, "AADSTS70021")
}

// The server takes the place of the proxy, so that the base URL can be one of Azure Government.
func TestAzureAIClient_GetCompletion_EntraIDScope(t *testing.T) {
	credential := &fakeCredential{}
	useCredential(t, credential)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "k8sgpt.openai.azure.us", r.Host)
		assert.Equal(t, "Bearer entra-1", r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`))
	}))
	defer server.Close()

	client := &AzureAIClient{}
	require.NoError(t, client.Configure(&AIProvider{BaseURL: "http://k8sgpt.openai.azure.us", ProxyEndpoint: server.URL, Model: "gpt-4", AzureAPIType: "AZURE_AD"}))
	_, err := client.GetCompletion(t.Context(), "hello")
	require.NoError(t, err)
	assert.Equal(t, []string{"https://cognitiveservices.azure.us/.default"}, credential.scopes)
}

func TestAzureTokenScope(t *testing.T) {
	for baseURL, scope := range map[string]string{
		"https://k8sgpt.openai.azure.com/":               "https://cognitiveservices.azure.com/.default",
		"https://k8sgpt.openai.azure.us/":                "https://cognitiveservices.azure.us/.default",
		"https://k8sgpt.cognitiveservices.azure.us:443/": "https://cognitiveservices.azure.us/.default",
		"https://ai.example.com/k8sgpt.openai.azure.us":  "https://cognitiveservices.azure.com/.default",
	} {
		assert.Equal(t, scope, azureTokenScope(baseURL), baseURL)
	}
}
