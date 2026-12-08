//go:build unit

package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestImageModelAliasesFromEnv pins the deployment shape this option exists for:
// a comma-separated environment variable must populate the slice, because
// env-driven deployments (docker-compose) never carry a config.yaml key.
func TestImageModelAliasesFromEnv(t *testing.T) {
	t.Setenv("GATEWAY_IMAGE_MODEL_ALIASES", "qwen2.1-image,flux-dev")
	t.Setenv("JWT_SECRET", "test-secret-that-is-long-enough-for-validation")

	cfg, err := Load()
	require.NoError(t, err)
	require.Equal(t, []string{"qwen2.1-image", "flux-dev"}, cfg.Gateway.ImageModelAliases)
}

// TestImageModelAliasesDefaultEmpty keeps the endpoint closed by default.
func TestImageModelAliasesDefaultEmpty(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-that-is-long-enough-for-validation")

	cfg, err := Load()
	require.NoError(t, err)
	require.Empty(t, cfg.Gateway.ImageModelAliases)
}
