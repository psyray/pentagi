package providers

import (
	"context"

	"pentagi/pkg/csum"
	"pentagi/pkg/providers/pconfig"
	"pentagi/pkg/providers/provider"
	"pentagi/pkg/tools"

	"github.com/vxcontrol/langchaingo/llms"
)

func compactChainForWindow(
	ctx context.Context,
	prv provider.Provider,
	opt pconfig.ProviderOptionsType,
	chain []llms.MessageContent,
	schemas []llms.Tool,
	handler tools.SummarizeHandler,
	tcIDTemplate string,
) ([]llms.MessageContent, bool) {
	return compactChainForWindowWithBeta(ctx, prv, opt, chain, schemas, handler, tcIDTemplate, 1.0)
}

func compactChainForWindowWithBeta(
	ctx context.Context,
	prv provider.Provider,
	opt pconfig.ProviderOptionsType,
	chain []llms.MessageContent,
	schemas []llms.Tool,
	handler tools.SummarizeHandler,
	tcIDTemplate string,
	beta float64,
) ([]llms.MessageContent, bool) {
	window := modelLimitsFor(prv, opt).ContextWindow
	if window == nil || *window <= 0 {
		return chain, false
	}

	if *window >= provider.AdaptiveSummarizerMinWindow {
		agentMax, summarizerMax := summarizerMaxTokensFor(prv, opt)
		budget := provider.SummarizerBudgetFor(
			*window, agentMax, summarizerMax, provider.SystemAndToolsBytes(chain, schemas), beta,
		)
		if budget.Adaptive {
			if !provider.PromptExceedsReserve(chain, schemas, *window, budget.OutReserve, budget.Delta) {
				return chain, false
			}

			compacted, err := csum.NewSummarizer(csum.SummarizerConfig{
				PreserveLast:         true,
				UseQA:                true,
				LastSecBytes:         budget.LastSecBytes,
				MaxBPBytes:           budget.MaxBPBytes,
				MaxQASections:        budget.MaxQASections,
				MaxQABytes:           budget.MaxQABytes,
				KeepQASections:       1,
				SkipWhenWithinBudget: true,
			}).SummarizeChain(ctx, handler, chain, tcIDTemplate)
			if err != nil || provider.MessagesBytes(compacted) >= provider.MessagesBytes(chain) {
				return chain, false
			}

			return compacted, true
		}
	}

	if provider.ChainFitsWindow(chain, schemas, *window) {
		return chain, false
	}

	budget := provider.ChainByteBudget(*window, schemas)
	if budget <= 0 {
		return chain, false
	}

	compacted, err := csum.NewSummarizer(csum.SummarizerConfig{
		PreserveLast:   true,
		UseQA:          true,
		LastSecBytes:   budget / 2,
		MaxBPBytes:     budget / 4,
		MaxQABytes:     budget,
		KeepQASections: 1,
	}).SummarizeChain(ctx, handler, chain, tcIDTemplate)
	if err != nil {
		return chain, false
	}

	return compacted, true
}
