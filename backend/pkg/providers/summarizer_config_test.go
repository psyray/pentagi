package providers

import (
	"testing"

	"pentagi/pkg/config"
	"pentagi/pkg/providers/pconfig"
	"pentagi/pkg/providers/provider"
	"pentagi/pkg/providers/tester/mock"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vxcontrol/langchaingo/llms"
)

func summarizerTestProvider(window *int) *mock.Provider {
	prv := mock.NewProvider(provider.ProviderOpenAI, "openai", "test-model")
	prv.SetModels(pconfig.ModelsConfig{{Name: "test-model", ContextWindow: window}})
	prv.SetProviderConfig(&pconfig.ProviderConfig{
		PrimaryAgent: &pconfig.AgentConfig{Model: "test-model", MaxTokens: 32_768},
		Simple:       &pconfig.AgentConfig{Model: "test-model", MaxTokens: 32_768},
		Assistant:    &pconfig.AgentConfig{Model: "test-model", MaxTokens: 32_768},
	})

	return prv
}

func TestSummarizerConfig_AdaptiveSummarizerConfig_FollowsTheModelWindowAndItsMaxTokens(t *testing.T) {
	t.Parallel()

	window := 1_048_576
	fp := newFlowProvider()
	fp.Provider = summarizerTestProvider(&window)
	fp.cfg = &config.Config{
		SummarizerPreserveLast:   true,
		SummarizerUseQA:          true,
		SummarizerLastSecBytes:   51_200,
		SummarizerMaxBPBytes:     16_384,
		SummarizerMaxQASections:  10,
		SummarizerMaxQABytes:     65_536,
		SummarizerKeepQASections: 1,
		SummarizerBeta:           1.0,
	}

	cfg, ok := fp.adaptiveSummarizerConfig(pconfig.OptionsTypePrimaryAgent, 75_000)
	require.True(t, ok)

	assert.True(t, cfg.PreserveLast)
	assert.True(t, cfg.UseQA)
	assert.True(t, cfg.SkipWhenWithinBudget)
	assert.Equal(t, 1, cfg.KeepQASections)
	assert.Equal(t, 2_815_137, cfg.MaxQABytes)
	assert.Equal(t, 2_111_353, cfg.LastSecBytes)
	assert.Equal(t, 351_892, cfg.MaxBPBytes)
	assert.Equal(t, 32, cfg.MaxQASections)
}

func TestSummarizerConfig_AdaptiveSummarizerConfig_KeepsTheAssistantFlagsAndFallsBackForSmallModels(t *testing.T) {
	t.Parallel()

	window := 1_048_576
	fp := newFlowProvider()
	fp.Provider = summarizerTestProvider(&window)
	fp.cfg = &config.Config{
		AssistantSummarizerPreserveLast:   true,
		AssistantSummarizerLastSecBytes:   76_800,
		AssistantSummarizerMaxBPBytes:     16_384,
		AssistantSummarizerMaxQASections:  7,
		AssistantSummarizerMaxQABytes:     76_800,
		AssistantSummarizerKeepQASections: 3,
	}

	cfg, ok := fp.adaptiveSummarizerConfig(pconfig.OptionsTypeAssistant, 75_000)
	require.True(t, ok)
	assert.Equal(t, 3, cfg.KeepQASections)
	assert.False(t, cfg.SummHumanInQA)
	assert.Equal(t, 2_815_137, cfg.MaxQABytes)

	small := 65_536
	fpSmall := newFlowProvider()
	fpSmall.Provider = summarizerTestProvider(&small)
	_, ok = fpSmall.adaptiveSummarizerConfig(pconfig.OptionsTypePrimaryAgent, 75_000)
	assert.False(t, ok, "a model below 128k keeps its fixed configuration")

	fpUnknown := newFlowProvider()
	fpUnknown.Provider = summarizerTestProvider(nil)
	_, ok = fpUnknown.adaptiveSummarizerConfig(pconfig.OptionsTypePrimaryAgent, 75_000)
	assert.False(t, ok, "a model that publishes no window keeps its fixed configuration")
}

func TestSummarizerConfig_AdaptiveSummarizerConfig_AppliesTheBetaOverride(t *testing.T) {
	t.Parallel()

	window := 1_048_576
	fp := newFlowProvider()
	fp.Provider = summarizerTestProvider(&window)
	fp.cfg = &config.Config{
		SummarizerPreserveLast: true,
		SummarizerUseQA:        true,
		SummarizerBeta:         0.5,
	}

	cfg, ok := fp.adaptiveSummarizerConfig(pconfig.OptionsTypePrimaryAgent, 75_000)
	require.True(t, ok)
	assert.Equal(t, 1_407_569, cfg.MaxQABytes)
}

func TestSummarizerConfig_ForcedCompactionConfig_HalvesTheBudgetAndRestoresTheStrategies(t *testing.T) {
	t.Parallel()

	window := 1_048_576
	fp := newFlowProvider()
	fp.Provider = summarizerTestProvider(&window)
	fp.cfg = &config.Config{
		SummarizerPreserveLast: false,
		SummarizerUseQA:        false,
		SummarizerBeta:         1.0,
	}

	adaptive, ok := fp.adaptiveSummarizerConfig(pconfig.OptionsTypePrimaryAgent, 0)
	require.True(t, ok)

	cfg := fp.forcedCompactionConfig(pconfig.OptionsTypePrimaryAgent, nil, nil)
	assert.True(t, cfg.PreserveLast)
	assert.True(t, cfg.UseQA)
	assert.False(t, cfg.SkipWhenWithinBudget)
	assert.Equal(t, max(adaptive.MaxQABytes/2, 32*1024), cfg.MaxQABytes, "the forced budget is half the adaptive one")
}

func TestSummarizerConfig_SummarizerInputByteLimit_FollowsTheSummarizerModelWindow(t *testing.T) {
	t.Parallel()

	window := 1_048_576
	fp := newFlowProvider()
	fp.Provider = summarizerTestProvider(&window)

	limit := fp.summarizerInputByteLimit(len("summarizer system prompt"))
	assert.Greater(t, limit, 2_500_000, "a 1M summarizer model takes mebibyte-scale inputs")

	small := 65_536
	fpSmall := newFlowProvider()
	fpSmall.Provider = summarizerTestProvider(&small)
	assert.Zero(t, fpSmall.summarizerInputByteLimit(len("summarizer system prompt")),
		"a small model keeps the fixed truncation")
}

func TestSummarizerConfig_SummarizerFor_UsesTheAdaptiveConfigurationAndKeepsTheFallback(t *testing.T) {
	t.Parallel()

	window := 1_048_576
	fp := newFlowProvider()
	fp.cfg = &config.Config{SummarizerBeta: 1.0}
	fp.Provider = summarizerTestProvider(&window)
	assert.NotNil(t, fp.summarizerFor(pconfig.OptionsTypePrimaryAgent, nil, nil, nil))

	small := 65_536
	fpSmall := newFlowProvider()
	fpSmall.Provider = summarizerTestProvider(&small)
	assert.NotNil(t, fpSmall.summarizerFor(pconfig.OptionsTypePrimaryAgent, nil, nil, nil))
	assert.NotNil(t, fpSmall.summarizerFor(pconfig.OptionsTypePrimaryAgent, nil, []llms.Tool{}, nil))
}
