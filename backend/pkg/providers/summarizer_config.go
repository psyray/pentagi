package providers

import (
	"context"

	"pentagi/pkg/config"
	"pentagi/pkg/csum"
	"pentagi/pkg/providers/pconfig"
	"pentagi/pkg/providers/provider"
	"pentagi/pkg/tools"

	"github.com/vxcontrol/langchaingo/llms"
)

const (
	summarizerDefaultBeta = 1.0
	// summarizerDefaultOutReserve is the answer room kept when a provider does
	// not configure max_tokens on the agent or the summarizer.
	summarizerDefaultOutReserve = 8192
)

func summarizerBeta(cfg *config.Config) float64 {
	if cfg == nil || cfg.SummarizerBeta <= 0 {
		return summarizerDefaultBeta
	}

	return cfg.SummarizerBeta
}

func summarizerMaxTokensFor(prv provider.Provider, opt pconfig.ProviderOptionsType) (agentMax, summarizerMax int) {
	agentMax, summarizerMax = summarizerDefaultOutReserve, summarizerDefaultOutReserve
	if prv == nil {
		return agentMax, summarizerMax
	}
	defer func() {
		if recover() != nil {
			agentMax, summarizerMax = summarizerDefaultOutReserve, summarizerDefaultOutReserve
		}
	}()

	pc := prv.GetProviderConfig()
	if pc == nil {
		return agentMax, summarizerMax
	}

	if ac := pc.AgentConfigForType(opt); ac != nil && ac.MaxTokens > 0 {
		agentMax = ac.MaxTokens
	}
	if sc := pc.AgentConfigForType(pconfig.OptionsTypeSimple); sc != nil && sc.MaxTokens > 0 {
		summarizerMax = sc.MaxTokens
	}

	return agentMax, summarizerMax
}

func modelLimitsFor(prv provider.Provider, opt pconfig.ProviderOptionsType) (limits provider.ModelLimits) {
	if prv == nil {
		return limits
	}
	defer func() {
		if recover() != nil {
			limits = provider.ModelLimits{}
		}
	}()

	return provider.ModelLimitsFor(prv, opt)
}

func (fp *flowProvider) baseSummarizerConfig(opt pconfig.ProviderOptionsType) csum.SummarizerConfig {
	cfg := &config.Config{}
	if fp != nil && fp.cfg != nil {
		cfg = fp.cfg
	}

	if opt == pconfig.OptionsTypeAssistant {
		return csum.SummarizerConfig{
			PreserveLast:   cfg.AssistantSummarizerPreserveLast,
			UseQA:          true,
			SummHumanInQA:  false,
			LastSecBytes:   cfg.AssistantSummarizerLastSecBytes,
			MaxBPBytes:     cfg.AssistantSummarizerMaxBPBytes,
			MaxQASections:  cfg.AssistantSummarizerMaxQASections,
			MaxQABytes:     cfg.AssistantSummarizerMaxQABytes,
			KeepQASections: cfg.AssistantSummarizerKeepQASections,
		}
	}

	return csum.SummarizerConfig{
		PreserveLast:   cfg.SummarizerPreserveLast,
		UseQA:          cfg.SummarizerUseQA,
		SummHumanInQA:  cfg.SummarizerSumHumanInQA,
		LastSecBytes:   cfg.SummarizerLastSecBytes,
		MaxBPBytes:     cfg.SummarizerMaxBPBytes,
		MaxQASections:  cfg.SummarizerMaxQASections,
		MaxQABytes:     cfg.SummarizerMaxQABytes,
		KeepQASections: cfg.SummarizerKeepQASections,
	}
}

// adaptiveSummarizerConfig derives the summarizer thresholds from the context
// window of the model that agent opt calls. The second result is false when the
// model publishes no window or sits below the adaptive threshold, in which case
// the caller keeps the fixed configuration.
func (fp *flowProvider) adaptiveSummarizerConfig(opt pconfig.ProviderOptionsType, sysAndToolsBytes int) (csum.SummarizerConfig, bool) {
	if fp == nil || fp.Provider == nil {
		return csum.SummarizerConfig{}, false
	}

	limits := modelLimitsFor(fp.Provider, opt)
	if limits.ContextWindow == nil || *limits.ContextWindow <= 0 {
		return csum.SummarizerConfig{}, false
	}

	agentMax, summarizerMax := summarizerMaxTokensFor(fp.Provider, opt)
	budget := provider.SummarizerBudgetFor(
		*limits.ContextWindow, agentMax, summarizerMax, sysAndToolsBytes, summarizerBeta(fp.cfg),
	)
	if !budget.Adaptive {
		return csum.SummarizerConfig{}, false
	}

	cfg := fp.baseSummarizerConfig(opt)
	cfg.LastSecBytes = budget.LastSecBytes
	cfg.MaxBPBytes = budget.MaxBPBytes
	cfg.MaxQASections = budget.MaxQASections
	cfg.MaxQABytes = budget.MaxQABytes
	cfg.SkipWhenWithinBudget = true

	return cfg, true
}

// summarizerFor returns the summarizer of a chain run by agent opt: adaptive to
// the model window when the model publishes one, else the provided fallback (or
// the fixed configuration of the agent when no fallback is given).
func (fp *flowProvider) summarizerFor(
	opt pconfig.ProviderOptionsType,
	chain []llms.MessageContent,
	tools []llms.Tool,
	fallback csum.Summarizer,
) csum.Summarizer {
	if cfg, ok := fp.adaptiveSummarizerConfig(opt, provider.SystemAndToolsBytes(chain, tools)); ok {
		return csum.NewSummarizer(cfg)
	}
	if fallback != nil {
		return fallback
	}

	return csum.NewSummarizer(fp.baseSummarizerConfig(opt))
}

// summarizerInputByteLimit returns the largest text the summarizer model can be
// asked to summarize beside its system prompt, leaving its answer room and
// safety margin. Zero means the model publishes no adaptive window.
func (fp *flowProvider) summarizerInputByteLimit(systemPromptBytes int) int {
	if fp == nil || fp.Provider == nil {
		return 0
	}

	opt := pconfig.OptionsTypeSimple
	limits := modelLimitsFor(fp.Provider, opt)
	if limits.ContextWindow == nil || *limits.ContextWindow <= 0 {
		return 0
	}

	agentMax, summarizerMax := summarizerMaxTokensFor(fp.Provider, opt)
	budget := provider.SummarizerBudgetFor(
		*limits.ContextWindow, agentMax, summarizerMax, systemPromptBytes, summarizerBeta(fp.cfg),
	)
	if !budget.Adaptive {
		return 0
	}

	return budget.MaxQABytes
}

// forcedCompactionConfig tightens the agent's summarizer configuration to
// recover a call the provider refused as too long for the context window.
func (fp *flowProvider) forcedCompactionConfig(
	opt pconfig.ProviderOptionsType,
	chain []llms.MessageContent,
	tools []llms.Tool,
) csum.SummarizerConfig {
	cfg, ok := fp.adaptiveSummarizerConfig(opt, provider.SystemAndToolsBytes(chain, tools))
	if !ok {
		cfg = fp.baseSummarizerConfig(opt)
		if cfg.MaxQABytes <= 0 {
			cfg.MaxQABytes = 64 * 1024
		}
		if cfg.LastSecBytes <= 0 {
			cfg.LastSecBytes = 50 * 1024
		}
		if cfg.MaxBPBytes <= 0 {
			cfg.MaxBPBytes = 16 * 1024
		}
		if cfg.MaxQASections <= 0 {
			cfg.MaxQASections = 10
		}
		if cfg.KeepQASections <= 0 {
			cfg.KeepQASections = 1
		}
	}

	cfg.PreserveLast = true
	cfg.UseQA = true
	cfg.SkipWhenWithinBudget = false
	cfg.MaxQABytes = max(cfg.MaxQABytes/2, 32*1024)
	cfg.LastSecBytes = max(cfg.LastSecBytes/2, 16*1024)
	cfg.MaxBPBytes = max(cfg.MaxBPBytes/2, 8*1024)
	cfg.MaxQASections = max(cfg.MaxQASections/2, 3)

	return cfg
}

func (fp *flowProvider) forceCompactChain(
	ctx context.Context,
	opt pconfig.ProviderOptionsType,
	chain []llms.MessageContent,
	tools []llms.Tool,
	handler tools.SummarizeHandler,
) ([]llms.MessageContent, bool) {
	cfg := fp.forcedCompactionConfig(opt, chain, tools)
	compacted, err := csum.NewSummarizer(cfg).SummarizeChain(ctx, handler, chain, fp.tcIDTemplate)
	if err != nil {
		return chain, false
	}
	if provider.MessagesBytes(compacted) >= provider.MessagesBytes(chain) {
		return chain, false
	}

	return compacted, true
}
