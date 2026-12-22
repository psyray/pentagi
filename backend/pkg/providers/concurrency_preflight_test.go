package providers

import (
	"testing"

	"pentagi/pkg/config"
	"pentagi/pkg/providers/provider"
	"pentagi/pkg/providers/tester/mock"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProviderController_WithConcurrencyLimit_AutoModeUsesPreflightTable(t *testing.T) {
	t.Parallel()

	pc := &providerController{cfg: &config.Config{LLMConcurrencyLimit: -1}}
	ollama := mock.NewProvider(provider.ProviderOllama, "ollama-ai", "model")

	limited := pc.withConcurrencyLimit(ollama)

	require.NotSame(t, ollama, limited)
	require.Len(t, pc.limiters, 1)
	assert.Equal(t, provider.KnownConcurrencyLimit(provider.ProviderOllama), pc.limiters[ollama.Name()].Limit())
}

func TestProviderController_WithConcurrencyLimit_AppliesModelCapacity(t *testing.T) {
	t.Parallel()

	pc := &providerController{cfg: &config.Config{LLMConcurrencyLimit: -1}}
	qwen := mock.NewProvider(provider.ProviderCustom, "qwen4-35b-a3b", "qwen4-35b-a3b")
	pc.withConcurrencyLimit(qwen)
	require.Len(t, pc.limiters, 1)
	assert.Equal(t, 5, pc.limiters[qwen.Name()].Limit(), "qwen4 keeps 3 of its 8 slots for Graphiti")

	cloud := mock.NewProvider(provider.ProviderCustom, "cloud", "deepseek-v4.1-flash")
	pc.withConcurrencyLimit(cloud)
	assert.Equal(t, 8, pc.limiters[cloud.Name()].Limit())
}

func TestProviderController_WithConcurrencyLimit_ExplicitAndDisabled(t *testing.T) {
	t.Parallel()

	custom := mock.NewProvider(provider.ProviderCustom, "custom-ai", "model")

	disabled := &providerController{cfg: &config.Config{LLMConcurrencyLimit: 0}}
	assert.Same(t, custom, disabled.withConcurrencyLimit(custom))
	assert.Empty(t, disabled.limiters)

	explicit := &providerController{cfg: &config.Config{LLMConcurrencyLimit: 6}}
	limited := explicit.withConcurrencyLimit(custom)
	require.NotSame(t, custom, limited)
	require.Len(t, explicit.limiters, 1)
	assert.Equal(t, 6, explicit.limiters[custom.Name()].Limit())
}
