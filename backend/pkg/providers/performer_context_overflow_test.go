package providers

import (
	"context"
	"errors"
	"testing"

	"pentagi/pkg/providers/pconfig"
	"pentagi/pkg/providers/provider"
	"pentagi/pkg/providers/tester/mock"
	"pentagi/pkg/templates"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vxcontrol/langchaingo/llms"
	"github.com/vxcontrol/langchaingo/llms/streaming"
)

// performerContextOverflowProvider refuses the first call with a context
// overflow, then answers with a barrier tool call so the chain ends cleanly.
type performerContextOverflowProvider struct {
	*mock.Provider

	calls     int
	sentBytes []int
}

func (p *performerContextOverflowProvider) CallWithTools(
	_ context.Context, _ pconfig.ProviderOptionsType, chain []llms.MessageContent, _ []llms.Tool, _ streaming.Callback,
) (*llms.ContentResponse, error) {
	p.calls++
	p.sentBytes = append(p.sentBytes, windowCompactionBytes(chain))
	if p.calls == 1 {
		return nil, errors.New(
			"API returned unexpected status code: 400: too many tokens in the request",
		)
	}

	return &llms.ContentResponse{Choices: []*llms.ContentChoice{{ToolCalls: []llms.ToolCall{{
		ID: "call_1", Type: "function", FunctionCall: &llms.FunctionCall{Name: "report", Arguments: "{}"},
	}}}}}, nil
}

func TestPerformer_PerformAgentChain_RecoversFromAContextOverflowByCompactingOnce(t *testing.T) {
	window := 131_072
	prv := &performerContextOverflowProvider{
		Provider: mock.NewProvider(provider.ProviderOpenAI, "openai", "small-model"),
	}
	prv.SetModels(pconfig.ModelsConfig{{Name: "small-model", ContextWindow: &window}})
	prv.SetProviderConfig(&pconfig.ProviderConfig{
		Pentester: &pconfig.AgentConfig{Model: "small-model", MaxTokens: 16_384},
		Simple:    &pconfig.AgentConfig{Model: "small-model", MaxTokens: 16_384},
	})
	prv.SetDefaultResponse("short summary")

	db := &performerChainQuerier{}
	fp := newFlowProvider()
	fp.db = db
	fp.Provider = prv
	fp.prompter = templates.NewDefaultPrompter()
	fp.tcIDTemplate = "call_{r:24:x}"

	chain := windowCompactionChain(5, 40_000)
	executor := performerBarrierExecutor{barrier: "report"}

	err := fp.performAgentChain(
		context.Background(), pconfig.OptionsTypePentester, 1, nil, nil, chain, executor, nil,
	)
	require.NoError(t, err)

	require.Equal(t, 2, prv.calls, "the overflow is retried once after compaction")
	assert.Less(t, prv.sentBytes[1], prv.sentBytes[0], "the retried chain is compacted")
	assert.Positive(t, db.chainWrites, "the compacted chain replaces the stored one")
}
