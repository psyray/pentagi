package provider

import (
	"context"
	"strings"
	"sync"
	"time"

	"pentagi/pkg/providers/pconfig"

	"github.com/vxcontrol/langchaingo/llms"
	"github.com/vxcontrol/langchaingo/llms/streaming"
)

const defaultRateLimitCooldown = 30 * time.Second

// KnownConcurrencyLimit is the conservative preflight capacity of a provider
// type when no explicit limit is configured (no network probe, no cost):
// Ollama Cloud / a custom door (LiteLLM, llama-swap, vLLM) answered 10
// concurrent requests without 429 in the 2026-12-21 probe (latency x1.6 at 12,
// x8.5 at 30, queueing), so 8 keeps a margin; hosted APIs get the same default.
// A negative LLM_CONCURRENCY_LIMIT selects this preflight table; 0 keeps the
// limiter off.
func KnownConcurrencyLimit(prvType ProviderType) int {
	switch prvType {
	case ProviderOllama, ProviderCustom:
		return 8
	default:
		return 8
	}
}

// graphitiLocalReserveSlots is the capacity Graphiti extraction keeps on the
// GPU shared with flows (3 workers x semaphore 1).
const graphitiLocalReserveSlots = 3

// localModelSlots lists the slots published by the local serving stack and the
// slots reserved for other consumers on the same GPU.
var localModelSlots = map[string]struct {
	slots   int
	reserve int
}{
	"qwen4-35b-a3b": {slots: 8, reserve: graphitiLocalReserveSlots},
	"qwen38-hyper":  {slots: 4, reserve: 0},
}

// KnownConcurrencyLimitForModels returns the minimum of the provider table and
// the local-model capacity after its reservation, so a provider whose pentester
// runs on qwen4 does not oversubscribe the GPU shared with Graphiti.
func KnownConcurrencyLimitForModels(prvType ProviderType, models []string) int {
	limit := KnownConcurrencyLimit(prvType)
	for _, model := range models {
		entry, ok := localModelSlots[strings.TrimSpace(model)]
		if !ok {
			continue
		}
		if capacity := entry.slots - entry.reserve; capacity > 0 && capacity < limit {
			limit = capacity
		}
	}

	return limit
}

// AdaptiveLimiter bounds the number of concurrent model calls. It follows an
// additive-increase / multiplicative-decrease (AIMD) policy: a rate-limit
// response halves the limit (floor 1) and starts a cooldown; successes outside
// the cooldown raise the limit back up to the configured maximum.
type AdaptiveLimiter struct {
	mu sync.Mutex

	limit    int
	max      int
	inFlight int

	waiters chan struct{}

	cooldownUntil    time.Time
	successes        int
	successesPerStep int
}

// NewAdaptiveLimiter builds a limiter starting at limit and never exceeding max.
func NewAdaptiveLimiter(limit, max int) *AdaptiveLimiter {
	if limit <= 0 {
		limit = 1
	}
	if max <= 0 {
		max = limit
	}
	if limit > max {
		limit = max
	}

	return &AdaptiveLimiter{
		limit:            limit,
		max:              max,
		waiters:          make(chan struct{}),
		successesPerStep: limit,
	}
}

// Limit returns the current concurrency limit.
func (l *AdaptiveLimiter) Limit() int {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.limit
}

// InFlight returns the number of calls currently holding a slot.
func (l *AdaptiveLimiter) InFlight() int {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.inFlight
}

// Acquire waits until a slot is available or the context is cancelled.
func (l *AdaptiveLimiter) Acquire(ctx context.Context) error {
	for {
		l.mu.Lock()
		if l.inFlight < l.limit {
			l.inFlight++
			l.mu.Unlock()

			return nil
		}
		wait := l.waiters
		l.mu.Unlock()

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wait:
		}
	}
}

// Release frees a slot and wakes the waiters.
func (l *AdaptiveLimiter) Release() {
	l.mu.Lock()
	if l.inFlight > 0 {
		l.inFlight--
	}
	l.wakeLocked()
	l.mu.Unlock()
}

// OnRateLimit halves the limit (floor 1) and starts a cooldown during which
// successes do not raise it.
func (l *AdaptiveLimiter) OnRateLimit(retryAfter time.Duration) {
	if retryAfter <= 0 {
		retryAfter = defaultRateLimitCooldown
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if l.limit > 1 {
		l.limit /= 2
		if l.limit < 1 {
			l.limit = 1
		}
	}
	l.successes = 0
	l.successesPerStep = l.limit
	if until := time.Now().Add(retryAfter); until.After(l.cooldownUntil) {
		l.cooldownUntil = until
	}
}

// OnSuccess raises the limit additively once the current limit's worth of
// successes has been observed outside a cooldown.
func (l *AdaptiveLimiter) OnSuccess() {
	l.mu.Lock()
	defer l.mu.Unlock()

	if time.Now().Before(l.cooldownUntil) || l.limit >= l.max {
		return
	}
	l.successes++
	if l.successes < l.successesPerStep {
		return
	}
	l.successes = 0
	l.limit++
	if l.limit > l.max {
		l.limit = l.max
	}
	l.successesPerStep = l.limit
	l.wakeLocked()
}

func (l *AdaptiveLimiter) wakeLocked() {
	close(l.waiters)
	l.waiters = make(chan struct{})
}

type limitedProvider struct {
	Provider

	limiter *AdaptiveLimiter
}

// WithConcurrencyLimit wraps prv so every model call acquires a slot from the
// shared limiter. A nil provider or limiter is returned unchanged.
func WithConcurrencyLimit(prv Provider, limiter *AdaptiveLimiter) Provider {
	if prv == nil || limiter == nil {
		return prv
	}

	return &limitedProvider{Provider: prv, limiter: limiter}
}

func (l *limitedProvider) feedback(err error) {
	if err != nil {
		if isTooManyRequestsError(err) {
			l.limiter.OnRateLimit(0)
		}

		return
	}
	l.limiter.OnSuccess()
}

func (l *limitedProvider) Call(
	ctx context.Context, opt pconfig.ProviderOptionsType, prompt string,
) (string, error) {
	if err := l.limiter.Acquire(ctx); err != nil {
		return "", err
	}
	defer l.limiter.Release()

	result, err := l.Provider.Call(ctx, opt, prompt)
	l.feedback(err)

	return result, err
}

func (l *limitedProvider) CallEx(
	ctx context.Context,
	opt pconfig.ProviderOptionsType,
	chain []llms.MessageContent,
	streamCb streaming.Callback,
) (*llms.ContentResponse, error) {
	if err := l.limiter.Acquire(ctx); err != nil {
		return nil, err
	}
	defer l.limiter.Release()

	resp, err := l.Provider.CallEx(ctx, opt, chain, streamCb)
	l.feedback(err)

	return resp, err
}

func (l *limitedProvider) CallWithTools(
	ctx context.Context,
	opt pconfig.ProviderOptionsType,
	chain []llms.MessageContent,
	tools []llms.Tool,
	streamCb streaming.Callback,
) (*llms.ContentResponse, error) {
	if err := l.limiter.Acquire(ctx); err != nil {
		return nil, err
	}
	defer l.limiter.Release()

	resp, err := l.Provider.CallWithTools(ctx, opt, chain, tools, streamCb)
	l.feedback(err)

	return resp, err
}

func (l *limitedProvider) CallWithExtraOptions(
	ctx context.Context,
	opt pconfig.ProviderOptionsType,
	chain []llms.MessageContent,
	tools []llms.Tool,
	streamCb streaming.Callback,
	extra ...llms.CallOption,
) (*llms.ContentResponse, error) {
	if err := l.limiter.Acquire(ctx); err != nil {
		return nil, err
	}
	defer l.limiter.Release()

	resp, err := l.Provider.CallWithExtraOptions(ctx, opt, chain, tools, streamCb, extra...)
	l.feedback(err)

	return resp, err
}
