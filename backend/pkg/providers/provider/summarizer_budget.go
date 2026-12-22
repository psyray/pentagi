package provider

import (
	"encoding/json"
	"errors"
	"math"
	"strings"

	"pentagi/pkg/cast"

	"github.com/vxcontrol/langchaingo/llms"
)

const (
	// SummarizerBytesPerToken converts a token allowance into the bytes the
	// summarizer measures a chain in. The measured conversation runs at about
	// 3.1 bytes per token; 3.0 keeps the converted budget slightly conservative.
	SummarizerBytesPerToken = 3.0

	// AdaptiveSummarizerMinWindow is the smallest context window whose summarizer
	// thresholds are derived from the window. Smaller models keep the fixed
	// defaults so their behaviour does not regress.
	AdaptiveSummarizerMinWindow = 128 * 1024

	summarizerMinDeltaTokens    = 8192
	summarizerDeltaFraction     = 0.05
	summarizerMarginFraction    = 5 // a margin never asks for more than a fifth of a small window
	summarizerDefaultOutReserve = 8192
	summarizerMinBodyPairBytes  = 16 * 1024
	summarizerMaxBodyPairBytes  = 512 * 1024
	summarizerMinQASections     = 10
	summarizerMaxQASections     = 32
	summarizerQASectionByteUnit = 64 * 1024
	summarizerBodyPairDivisor   = 8
	summarizerLastSectionRatio  = 0.75
)

// SummarizerWindowBudget is what a model context window leaves to the chain
// summarizer, in tokens and in the bytes the summarizer counts sections in.
type SummarizerWindowBudget struct {
	Adaptive        bool
	Window          int
	OutReserve      int
	SysAndTools     int
	Delta           int
	ConversationTok int
	MaxQABytes      int
	LastSecBytes    int
	MaxBPBytes      int
	MaxQASections   int
}

// ContextSafetyMargin is the empty room a call keeps beside its answer so the
// provider never answers with a context overflow. It is 5% of the window with
// an 8k floor, clamped to a fifth of very small windows.
func ContextSafetyMargin(window int) int {
	if window <= 0 {
		return 0
	}

	delta := max(summarizerMinDeltaTokens, int(math.Round(summarizerDeltaFraction*float64(window))))
	if limit := window / summarizerMarginFraction; limit > 0 && delta > limit {
		delta = limit
	}

	return delta
}

// SummarizerBudgetFor derives the summarizer thresholds for a model window.
// It returns Adaptive=false when the window is unpublished or below the
// adaptive threshold, so the caller keeps its fixed configuration. beta scales
// the conversation budget; a value <= 0 means the full budget.
func SummarizerBudgetFor(window, agentMaxTokens, summarizerMaxTokens, sysAndToolsBytes int, beta float64) SummarizerWindowBudget {
	if window <= 0 || window < AdaptiveSummarizerMinWindow {
		return SummarizerWindowBudget{}
	}
	if beta <= 0 || math.IsNaN(beta) || math.IsInf(beta, 0) {
		beta = 1.0
	}
	if agentMaxTokens <= 0 {
		agentMaxTokens = summarizerDefaultOutReserve
	}
	if summarizerMaxTokens <= 0 {
		summarizerMaxTokens = summarizerDefaultOutReserve
	}

	outReserve := max(agentMaxTokens, summarizerMaxTokens)
	sysTokens := int(math.Ceil(float64(max(sysAndToolsBytes, 0)) / SummarizerBytesPerToken))
	delta := ContextSafetyMargin(window)
	usable := window - outReserve - sysTokens - delta
	if usable <= 0 {
		return SummarizerWindowBudget{}
	}

	budget := SummarizerWindowBudget{
		Adaptive:        true,
		Window:          window,
		OutReserve:      outReserve,
		SysAndTools:     sysTokens,
		Delta:           delta,
		ConversationTok: usable,
	}
	budget.MaxQABytes = max(int(math.Round(float64(usable)*SummarizerBytesPerToken*beta)), 1)
	budget.LastSecBytes = max(int(math.Round(summarizerLastSectionRatio*float64(budget.MaxQABytes))), 1)
	budget.MaxBPBytes = max(min(budget.MaxQABytes/summarizerBodyPairDivisor, summarizerMaxBodyPairBytes), summarizerMinBodyPairBytes)
	sections := int(math.Round(10 * float64(budget.MaxQABytes) / float64(summarizerQASectionByteUnit)))
	budget.MaxQASections = max(min(sections, summarizerMaxQASections), summarizerMinQASections)

	return budget
}

// MessagesBytes returns the byte size of messages as the summarizer counts it.
func MessagesBytes(messages []llms.MessageContent) int {
	size := 0
	for idx := range messages {
		size += cast.CalculateMessageSize(&messages[idx])
	}

	return size
}

// SystemAndToolsBytes returns the fixed part of a call: the system prompt and
// the JSON tool schemas carried beside the conversation.
func SystemAndToolsBytes(messages []llms.MessageContent, tools []llms.Tool) int {
	size := 0
	for idx := range messages {
		if messages[idx].Role == llms.ChatMessageTypeSystem {
			size += cast.CalculateMessageSize(&messages[idx])
		}
	}

	return size + toolSchemasBytes(tools)
}

// SystemTextAndToolsBytes returns the fixed part of a call whose system prompt
// is a string rather than messages, as when a stored chain is restored.
func SystemTextAndToolsBytes(systemPrompt string, tools []llms.Tool) int {
	return len(systemPrompt) + toolSchemasBytes(tools)
}

func toolSchemasBytes(tools []llms.Tool) int {
	if len(tools) == 0 {
		return 0
	}

	schemas, err := json.Marshal(tools)
	if err != nil {
		return 0
	}

	return len(schemas)
}

// EstimatePromptTokens estimates the tokens a call carries, tools included, at
// the conservative summarizer ratio.
func EstimatePromptTokens(messages []llms.MessageContent, tools []llms.Tool) int {
	size := MessagesBytes(messages) + toolSchemasBytes(tools)

	return int(math.Ceil(float64(size) / SummarizerBytesPerToken))
}

// PromptExceedsReserve reports whether the estimated prompt plus the answer
// room and safety margin no longer fits the model window.
func PromptExceedsReserve(messages []llms.MessageContent, tools []llms.Tool, window, outReserve, delta int) bool {
	if window <= 0 {
		return false
	}

	return EstimatePromptTokens(messages, tools)+outReserve+delta > window
}

var contextOverflowMarkers = []string{
	"context_length_exceeded",
	"contextwindowexceeded",
	"context window",
	"maximum context length",
	"context length",
	"context limit",
	"maximum context",
	"prompt is too long",
	"input is too long",
	"too many tokens",
	"maximum number of tokens",
	"reduce the length of the messages",
}

// IsContextOverflowError reports whether the provider refused a call because
// its prompt did not fit the context window. Compacting the chain and asking
// once more can recover it, unlike the other 4xx refusals.
func IsContextOverflowError(err error) bool {
	if err == nil {
		return false
	}

	var windowErr *ContextWindowError
	if errors.As(err, &windowErr) {
		return true
	}

	message := strings.ToLower(err.Error())
	for _, marker := range contextOverflowMarkers {
		if strings.Contains(message, marker) {
			return true
		}
	}

	return false
}
