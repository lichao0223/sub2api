//go:build unit

package routes

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

const configuredAliasImageModel = "qwen2.1-image"

// TestCompositeConfiguredImageAliasEndToEnd covers the path the original bug
// report actually took: an /v1/images/generations call on a composite group
// whose route maps the public model onto a self-hosted upstream name
// (qwen2.1-image) declared through gateway.image_model_aliases.
//
// Two things are asserted that no unit test can see:
//
//  1. The alias survives composite routing. The middleware writes
//     ResolvedTargetPlatform and rewrites the body model, so parsing happens
//     with the route's upstream model, not with the client's public name.
//  2. It reaches the API-key account and gets forwarded. The reported symptom
//     was an ops row with upstream status "-", i.e. 400 before the request left
//     the gateway, so forwarding is the real acceptance check.
//
// The second subtest states the contract the alias list must not break: with
// the list empty the same request is still rejected, so composite routing never
// becomes a way to smuggle arbitrary model names into the Images endpoint.
func TestCompositeConfiguredImageAliasEndToEnd(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, tc := range []struct {
		name    string
		aliases []string
		allowed bool
	}{
		{name: "alias configured", aliases: []string{configuredAliasImageModel}, allowed: true},
		{name: "alias not configured", aliases: nil, allowed: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const publicModel = "my-image"
			groupID := int64(101)
			price := 0.17
			group := &service.Group{
				ID: groupID, Platform: service.PlatformComposite, AllowImageGeneration: true,
				RateMultiplier: 1, ImagePrice1K: &price, ImagePrice2K: &price, ImagePrice4K: &price,
			}
			// The OAuth and setup-token accounts advertise the same mapped model and
			// outrank the API-key one, proving the capability fence (not priority)
			// decides which account the alias is sent to.
			modelMapping := map[string]any{configuredAliasImageModel: configuredAliasImageModel}
			accounts := []service.Account{
				{ID: 1, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth, Status: service.StatusActive, Schedulable: true, Priority: 0, Credentials: map[string]any{"access_token": "unused-native-token", "base_url": "https://compatible.example/v1", "model_mapping": modelMapping}},
				{ID: 2, Platform: service.PlatformOpenAI, Type: service.AccountTypeSetupToken, Status: service.StatusActive, Schedulable: true, Priority: 1, Credentials: map[string]any{"access_token": "unused-native-token", "base_url": "https://compatible.example/v1", "model_mapping": modelMapping}},
				{ID: 3, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Priority: 2, Credentials: map[string]any{"api_key": "fixture-key", "base_url": "https://compatible.example/v1", "model_mapping": modelMapping}},
			}
			cfg := &config.Config{
				RunMode: config.RunModeSimple,
				Gateway: config.GatewayConfig{ImageModelAliases: tc.aliases},
			}
			repo := compatibleImagesAccounts{accounts: accounts}
			upstream, usage := &compatibleImagesUpstream{}, &compatibleImagesUsage{}
			billingCache := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
			t.Cleanup(billingCache.Stop)
			gateway := service.NewOpenAIGatewayService(repo, usage, nil, nil, nil, nil, nil, cfg, nil, nil, service.NewBillingService(cfg, nil), nil, billingCache, upstream, &service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil, nil)
			imagesHandler := handler.NewOpenAIGatewayHandler(gateway, service.NewConcurrencyService(nil), billingCache, service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg), nil, nil, nil, nil, cfg)
			resolver := service.NewCompositeRouteResolver(compositeRouteRepoStub{routes: []service.CompositeModelRoute{{
				ID: 1, GroupID: groupID, PublicModel: publicModel,
				MatchType: service.CompositeRouteMatchExact, TargetPlatform: service.PlatformOpenAI,
				UpstreamModel: configuredAliasImageModel, Endpoint: service.CompositeRouteEndpointImages, Enabled: true,
			}}})
			router := gin.New()
			router.Use(func(c *gin.Context) {
				c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{ID: 202, GroupID: &groupID, Group: group, User: &service.User{ID: 303}})
				c.Set(string(servermiddleware.ContextKeyUser), servermiddleware.AuthSubject{UserID: 303})
				c.Next()
			})
			router.Use(compositeTargetPlatformMiddleware(resolver))
			router.POST("/v1/images/generations", imagesHandler.Images)

			body := []byte(fmt.Sprintf(`{"model":%q,"prompt":"draw","size":"1024x1024"}`, publicModel))
			req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			if !tc.allowed {
				require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
				require.Contains(t, rec.Body.String(), "images endpoint requires an image model")
				require.Empty(t, upstream.accountIDs, "an unlisted model must never reach an upstream")
				require.Empty(t, usage.logs)
				return
			}

			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Equal(t, []int64{3}, upstream.accountIDs,
				"a declared compatible image model may only be served by an API-key account")
			require.Contains(t, string(upstream.body), configuredAliasImageModel,
				"the route's upstream model must be what the self-hosted upstream receives")
			require.Len(t, usage.logs, 1, "the image must reach usage recording, not just return HTTP 200")
			require.Equal(t, 1, usage.logs[0].ImageCount)
			require.InDelta(t, price, usage.logs[0].ActualCost, 1e-9)
			require.Equal(t, publicModel, usage.logs[0].RequestedModel)
		})
	}
}

// TestCompositeConfiguredImageAliasDisabledGroupIsForbidden pins that the alias
// list only widens model recognition, not entitlement: a composite group with
// image generation turned off still refuses, and nothing is forwarded.
func TestCompositeConfiguredImageAliasDisabledGroupIsForbidden(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const publicModel = "my-image"
	groupID := int64(101)
	price := 0.17
	group := &service.Group{
		ID: groupID, Platform: service.PlatformComposite, AllowImageGeneration: false,
		RateMultiplier: 1, ImagePrice1K: &price, ImagePrice2K: &price, ImagePrice4K: &price,
	}
	modelMapping := map[string]any{configuredAliasImageModel: configuredAliasImageModel}
	accounts := []service.Account{
		{ID: 3, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Credentials: map[string]any{"api_key": "fixture-key", "base_url": "https://compatible.example/v1", "model_mapping": modelMapping}},
	}
	cfg := &config.Config{
		RunMode: config.RunModeSimple,
		Gateway: config.GatewayConfig{ImageModelAliases: []string{configuredAliasImageModel}},
	}
	repo := compatibleImagesAccounts{accounts: accounts}
	upstream, usage := &compatibleImagesUpstream{}, &compatibleImagesUsage{}
	billingCache := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billingCache.Stop)
	gateway := service.NewOpenAIGatewayService(repo, usage, nil, nil, nil, nil, nil, cfg, nil, nil, service.NewBillingService(cfg, nil), nil, billingCache, upstream, &service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil, nil)
	imagesHandler := handler.NewOpenAIGatewayHandler(gateway, service.NewConcurrencyService(nil), billingCache, service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg), nil, nil, nil, nil, cfg)
	resolver := service.NewCompositeRouteResolver(compositeRouteRepoStub{routes: []service.CompositeModelRoute{{
		ID: 1, GroupID: groupID, PublicModel: publicModel,
		MatchType: service.CompositeRouteMatchExact, TargetPlatform: service.PlatformOpenAI,
		UpstreamModel: configuredAliasImageModel, Endpoint: service.CompositeRouteEndpointImages, Enabled: true,
	}}})
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{ID: 202, GroupID: &groupID, Group: group, User: &service.User{ID: 303}})
		c.Set(string(servermiddleware.ContextKeyUser), servermiddleware.AuthSubject{UserID: 303})
		c.Next()
	})
	router.Use(compositeTargetPlatformMiddleware(resolver))
	router.POST("/v1/images/generations", imagesHandler.Images)

	body := []byte(fmt.Sprintf(`{"model":%q,"prompt":"draw","size":"1024x1024"}`, publicModel))
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	require.Empty(t, upstream.accountIDs)
	require.Empty(t, usage.logs)
}
