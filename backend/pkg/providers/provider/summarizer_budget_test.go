package provider

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vxcontrol/langchaingo/llms"
)

func TestSummarizerBudget_SummarizerBudgetFor_DerivesTheBudgetFromTheContextWindow(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		window         int
		agentMax       int
		summarizerMax  int
		sysAndTools    int
		beta           float64
		wantAdaptive   bool
		wantOutReserve int
		wantDelta      int
		wantConvTok    int
		wantMaxQA      int
		wantLastSec    int
		wantMaxBP      int
		wantSections   int
	}{
		{
			name:   "a 1M window with a 32k answer and a 77 KB system prompt",
			window: 1_048_576, agentMax: 32_768, summarizerMax: 32_768, sysAndTools: 75_000,
			wantAdaptive: true, wantOutReserve: 32_768, wantDelta: 52_429, wantConvTok: 938_379,
			wantMaxQA: 2_815_137, wantLastSec: 2_111_353, wantMaxBP: 351_892, wantSections: 32,
		},
		{
			name:   "a 1M window whose agent asks for a 64k answer",
			window: 1_048_576, agentMax: 65_536, summarizerMax: 32_768, sysAndTools: 75_000,
			wantAdaptive: true, wantOutReserve: 65_536, wantDelta: 52_429, wantConvTok: 905_611,
			wantMaxQA: 2_716_833, wantLastSec: 2_037_625, wantMaxBP: 339_604, wantSections: 32,
		},
		{
			name:   "a 520k local window",
			window: 520_064, agentMax: 32_768, summarizerMax: 32_768, sysAndTools: 75_000,
			wantAdaptive: true, wantOutReserve: 32_768, wantDelta: 26_003, wantConvTok: 436_293,
			wantMaxQA: 1_308_879, wantLastSec: 981_659, wantMaxBP: 163_609, wantSections: 32,
		},
		{
			name:   "a 262k local window",
			window: 262_136, agentMax: 32_768, summarizerMax: 32_768, sysAndTools: 75_000,
			wantAdaptive: true, wantOutReserve: 32_768, wantDelta: 13_107, wantConvTok: 191_261,
			wantMaxQA: 573_783, wantLastSec: 430_337, wantMaxBP: 71_722, wantSections: 32,
		},
		{
			name:   "the smallest adaptive window keeps the 8k delta floor",
			window: 131_072, agentMax: 16_384, summarizerMax: 16_384, sysAndTools: 75_000,
			wantAdaptive: true, wantOutReserve: 16_384, wantDelta: 8_192, wantConvTok: 81_496,
			wantMaxQA: 244_488, wantLastSec: 183_366, wantMaxBP: 30_561, wantSections: 32,
		},
		{
			name:   "an unpublished answer room falls back to 8k",
			window: 1_048_576, agentMax: 0, summarizerMax: 0, sysAndTools: 0,
			wantAdaptive: true, wantOutReserve: 8_192, wantDelta: 52_429, wantConvTok: 987_955,
			wantMaxQA: 2_963_865, wantLastSec: 2_222_899, wantMaxBP: 370_483, wantSections: 32,
		},
		{
			name:   "half the budget scales every size limit",
			window: 1_048_576, agentMax: 32_768, summarizerMax: 32_768, sysAndTools: 75_000, beta: 0.5,
			wantAdaptive: true, wantOutReserve: 32_768, wantDelta: 52_429, wantConvTok: 938_379,
			wantMaxQA: 1_407_569, wantLastSec: 1_055_677, wantMaxBP: 175_946, wantSections: 32,
		},
		{
			name:   "a quarter budget clamps the QA sections to the floor of ten",
			window: 131_072, agentMax: 16_384, summarizerMax: 16_384, sysAndTools: 75_000, beta: 0.25,
			wantAdaptive: true, wantOutReserve: 16_384, wantDelta: 8_192, wantConvTok: 81_496,
			wantMaxQA: 61_122, wantLastSec: 45_842, wantMaxBP: 16_384, wantSections: 10,
		},
		{
			name:   "a model below 128k keeps its fixed configuration",
			window: 65_536, agentMax: 16_384, summarizerMax: 16_384, sysAndTools: 0,
		},
		{
			name:   "an unknown window keeps its fixed configuration",
			window: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := SummarizerBudgetFor(tt.window, tt.agentMax, tt.summarizerMax, tt.sysAndTools, tt.beta)
			require.Equal(t, tt.wantAdaptive, got.Adaptive)
			if !tt.wantAdaptive {
				assert.Zero(t, got.MaxQABytes)
				return
			}
			assert.Equal(t, tt.window, got.Window)
			assert.Equal(t, tt.wantOutReserve, got.OutReserve)
			assert.Equal(t, tt.wantDelta, got.Delta)
			assert.Equal(t, tt.wantConvTok, got.ConversationTok)
			assert.Equal(t, tt.wantMaxQA, got.MaxQABytes)
			assert.Equal(t, tt.wantLastSec, got.LastSecBytes)
			assert.Equal(t, tt.wantMaxBP, got.MaxBPBytes)
			assert.Equal(t, tt.wantSections, got.MaxQASections)
		})
	}
}

func TestSummarizerBudget_ContextSafetyMargin_StaysLightAndNeverEatsASmallWindow(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 0, ContextSafetyMargin(0))
	assert.Equal(t, 1_600, ContextSafetyMargin(8_000), "a margin never asks for more than a fifth of a small window")
	assert.Equal(t, 8_192, ContextSafetyMargin(131_072))
	assert.Equal(t, 13_107, ContextSafetyMargin(262_136))
	assert.Equal(t, 26_003, ContextSafetyMargin(520_064))
	assert.Equal(t, 52_429, ContextSafetyMargin(1_048_576))
}

func TestSummarizerBudget_PromptExceedsReserve_ChargesTheToolsAndTheMargin(t *testing.T) {
	t.Parallel()

	chain := []llms.MessageContent{llms.TextParts(llms.ChatMessageTypeSystem, "system")}
	noTools := []llms.Tool{}
	tools := []llms.Tool{{
		Type: "function",
		Function: &llms.FunctionDefinition{
			Name:        "terminal",
			Description: string(make([]byte, 6_000)),
		},
	}}

	assert.False(t, PromptExceedsReserve(chain, noTools, 1_000_000, 32_768, 52_429))
	assert.False(t, PromptExceedsReserve(chain, tools, 1_000_000, 32_768, 52_429))
	assert.True(t, PromptExceedsReserve(chain, noTools, 80_000, 32_768, 52_429), "the reserve no longer fits")
	assert.True(t, PromptExceedsReserve(chain, tools, 8_000, 1_000, 1_000), "the tools are charged beside the chain")
}

func TestSummarizerBudget_SystemAndToolsBytes_CountsTheSystemPromptAndTheSchemas(t *testing.T) {
	t.Parallel()

	messages := []llms.MessageContent{
		llms.TextParts(llms.ChatMessageTypeSystem, "system prompt"),
		llms.TextParts(llms.ChatMessageTypeHuman, "a question that is not part of the fixed cost"),
	}
	tools := []llms.Tool{{
		Type: "function",
		Function: &llms.FunctionDefinition{
			Name:        "terminal",
			Description: "run a command",
		},
	}}

	withTools := SystemAndToolsBytes(messages, tools)
	withoutTools := SystemAndToolsBytes(messages, nil)

	assert.Equal(t, len("system prompt"), withoutTools)
	assert.Greater(t, withTools, withoutTools)
	assert.Equal(t, withTools, SystemAndToolsBytes(
		[]llms.MessageContent{llms.TextParts(llms.ChatMessageTypeSystem, "system prompt")}, tools,
	))
	assert.Equal(t, SystemAndToolsBytes(
		[]llms.MessageContent{llms.TextParts(llms.ChatMessageTypeSystem, "restored prompt")}, tools,
	), SystemTextAndToolsBytes("restored prompt", tools))
}

func TestSummarizerBudget_IsContextOverflowError_TellsAnOverflowFromOtherRefusals(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"the local window estimate refused the call", &ContextWindowError{Model: "m", Window: 100, Estimated: 100}, true},
		{"a vendor maximum context length", errors.New("API returned unexpected status code: 400: This model's maximum context length is 1048576 tokens"), true},
		{"a vendor context_length_exceeded code", errors.New("API returned unexpected status code: 400: context_length_exceeded"), true},
		{"a vendor too long prompt", errors.New("API returned unexpected status code: 400: prompt is too long: 200000 tokens > 128000"), true},
		{"an invalid request", errors.New("API returned unexpected status code: 400: invalid request"), false},
		{"a rate limit", errors.New("API returned unexpected status code: 429: rate limit exceeded"), false},
		{"a context canceled", errors.New("context canceled"), false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, IsContextOverflowError(tc.err))
		})
	}
}
