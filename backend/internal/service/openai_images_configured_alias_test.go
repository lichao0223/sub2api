//go:build unit

package service

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// newImageAliasService builds a gateway service carrying only the alias list.
// ParseOpenAIImagesRequest reads nothing else from cfg.
func newImageAliasService(aliases ...string) *OpenAIGatewayService {
	return &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{ImageModelAliases: aliases}}}
}

func parseImagesBody(t *testing.T, svc *OpenAIGatewayService, model string) (*OpenAIImagesRequest, error) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	body := []byte(fmt.Sprintf(`{"model":%q,"prompt":"draw"}`, model))
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, bytes.NewReader(body))
	return svc.ParseOpenAIImagesRequest(c, body)
}

// TestConfiguredImageModelAliasesAreAccepted covers the deployment this list
// exists for: a self-hosted upstream whose image model carries a name no prefix
// rule can recognize (qwen2.1-image). Such a model must parse, and it must be
// fenced to the API-key Images path, because the ChatGPT/Codex OAuth pipeline
// only serves OpenAI's own image models.
func TestConfiguredImageModelAliasesAreAccepted(t *testing.T) {
	svc := newImageAliasService("qwen2.1-image", "flux-dev")
	for _, model := range []string{"qwen2.1-image", "flux-dev", "FLUX-DEV", "  qwen2.1-image  "} {
		t.Run(model, func(t *testing.T) {
			parsed, err := parseImagesBody(t, svc, model)
			require.NoError(t, err)
			require.Equal(t, OpenAIImagesCapabilityAPIKey, parsed.RequiredCapability,
				"configured image aliases can only be served by API-key accounts")
			require.Equal(t, OpenAIImagesCapabilityAPIKey, svc.RequiredCapabilityForUpstreamModel(parsed, model))
			// The alias must stay out of the native GPT image predicate: that
			// predicate also drives Responses tool conversion and OpenAI pricing.
			require.False(t, isOpenAIImageGenerationModel(model))
		})
	}
}

// TestUnconfiguredImageModelsStillRejected pins the closed-by-default contract.
// Without the alias list, nothing new is admitted: the endpoint keeps rejecting
// both text models and unknown -image suffixed names.
func TestUnconfiguredImageModelsStillRejected(t *testing.T) {
	svc := newImageAliasService()
	for _, model := range []string{"qwen2.1-image", "flux-dev", "unknown-image", "gpt-5.5", "dall-e-3"} {
		t.Run(model, func(t *testing.T) {
			_, err := parseImagesBody(t, svc, model)
			require.ErrorContains(t, err, "images endpoint requires an image model")
		})
	}
}

// TestConfiguredImageModelAliasListIsExact guards against a trailing separator
// or an empty entry silently widening the list into a wildcard.
func TestConfiguredImageModelAliasListIsExact(t *testing.T) {
	svc := newImageAliasService("qwen2.1-image", "", "   ")
	_, err := parseImagesBody(t, svc, "qwen2.1-image-vision")
	require.ErrorContains(t, err, "images endpoint requires an image model")

	// Blank entries must not match an arbitrary name either. An empty model is
	// not the test for this: applyOpenAIImagesDefaults fills it with gpt-image-2
	// before validation, so assert the matcher directly.
	require.False(t, isConfiguredImageModel("", svc.configuredImageModelAliases()))
	require.False(t, isConfiguredImageModel("   ", svc.configuredImageModelAliases()))
	require.True(t, isConfiguredImageModel("qwen2.1-image", svc.configuredImageModelAliases()))
}

// TestConfiguredImageModelAliasReachesUpstream is the end-to-end check: the
// declared alias is forwarded to the account's Base URL instead of being
// rejected before the request leaves the gateway. The reported upstream status
// in ops ("-") is what the original report showed, so this asserts the request
// actually reaches the upstream recorder.
func TestConfiguredImageModelAliasReachesUpstream(t *testing.T) {
	svc := newImageAliasService("qwen2.1-image")
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: 200,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"data":[{"b64_json":"aW1hZ2U="}]}`)),
	}}
	svc.httpUpstream = upstream

	const model = "qwen2.1-image"
	parsed, err := parseImagesBody(t, svc, model)
	require.NoError(t, err)

	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	body := []byte(fmt.Sprintf(`{"model":%q,"prompt":"draw"}`, model))
	c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, bytes.NewReader(body))

	account := &Account{
		ID:       1,
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "alias-key",
			"base_url": "https://self-hosted.example/v1",
		},
	}
	_, err = svc.ForwardImages(c.Request.Context(), c, account, body, parsed, "")
	require.NoError(t, err)
	require.Len(t, upstream.requests, 1, "configured alias must reach the upstream instead of failing validation")
	require.Equal(t, "https://self-hosted.example/v1/images/generations", upstream.lastReq.URL.String())
}

// TestConfiguredImageModelAliasesRejectedOnOAuthPath documents the deliberate
// asymmetry: the OAuth/Codex forwarder still refuses aliases. Selection already
// prevents these accounts from being chosen, and admitting them here would send
// a model ChatGPT cannot serve into a guaranteed upstream 400.
func TestConfiguredImageModelAliasesRejectedOnOAuthPath(t *testing.T) {
	svc := newImageAliasService("qwen2.1-image")
	upstream := &httpUpstreamRecorder{}
	svc.httpUpstream = upstream

	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, openAIImagesGenerationsEndpoint, nil)

	account := &Account{
		ID:          2,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Credentials: map[string]any{"access_token": "unused"},
	}
	_, err := svc.ForwardImages(c.Request.Context(), c, account, nil, &OpenAIImagesRequest{Model: "qwen2.1-image"}, "")
	require.ErrorContains(t, err, "images endpoint requires an image model")
	require.Empty(t, upstream.requests)
}

// TestNativeImageModelsUnaffectedByAliasList makes sure adding aliases does not
// disturb the existing GPT/Grok classification or its Basic capability tier.
func TestNativeImageModelsUnaffectedByAliasList(t *testing.T) {
	svc := newImageAliasService("qwen2.1-image")
	for _, model := range []string{"gpt-image-2", "gpt-image-1.5", "grok-imagine"} {
		t.Run(model, func(t *testing.T) {
			parsed, err := parseImagesBody(t, svc, model)
			require.NoError(t, err)
			require.True(t, isOpenAIImageGenerationModel(model))
			require.NotEqual(t, OpenAIImagesCapabilityAPIKey, parsed.RequiredCapability,
				"native models keep their own capability tier")
		})
	}
}
