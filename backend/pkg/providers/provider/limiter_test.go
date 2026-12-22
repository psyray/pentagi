package provider

import (
	"context"
	"errors"
	"testing"
	"time"

	"pentagi/pkg/providers/pconfig"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vxcontrol/langchaingo/llms"
	"github.com/vxcontrol/langchaingo/llms/streaming"
)

type limiterProbeProvider struct {
	Provider

	entered chan struct{}
	release chan struct{}
	err     error
}

func (p *limiterProbeProvider) CallWithTools(
	ctx context.Context,
	_ pconfig.ProviderOptionsType,
	_ []llms.MessageContent,
	_ []llms.Tool,
	_ streaming.Callback,
) (*llms.ContentResponse, error) {
	if p.entered != nil {
		select {
		case p.entered <- struct{}{}:
		default:
		}
	}
	if p.release != nil {
		select {
		case <-p.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if p.err != nil {
		return nil, p.err
	}

	return &llms.ContentResponse{Choices: []*llms.ContentChoice{{Content: "ok"}}}, nil
}

func TestAdaptiveLimiter_AcquireWaitsAndHonorsTheContext(t *testing.T) {
	t.Parallel()

	limiter := NewAdaptiveLimiter(1, 1)
	require.NoError(t, limiter.Acquire(context.Background()))
	require.Equal(t, 1, limiter.InFlight())

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	assert.ErrorIs(t, limiter.Acquire(ctx), context.DeadlineExceeded)

	limiter.Release()
	assert.Equal(t, 0, limiter.InFlight())
	require.NoError(t, limiter.Acquire(context.Background()))
	limiter.Release()
}

func TestAdaptiveLimiter_AIMD_HalvesOnRateLimitAndRecovers(t *testing.T) {
	t.Parallel()

	limiter := NewAdaptiveLimiter(4, 4)
	assert.Equal(t, 4, limiter.Limit())

	limiter.OnRateLimit(time.Minute)
	assert.Equal(t, 2, limiter.Limit(), "a rate limit halves the limit")
	limiter.OnRateLimit(time.Minute)
	assert.Equal(t, 1, limiter.Limit())
	limiter.OnRateLimit(time.Minute)
	assert.Equal(t, 1, limiter.Limit(), "the limit never drops below one")

	limiter.mu.Lock()
	limiter.cooldownUntil = time.Now().Add(-time.Second)
	limiter.mu.Unlock()

	for i := 0; i < 40 && limiter.Limit() < 4; i++ {
		limiter.OnSuccess()
	}
	assert.Equal(t, 4, limiter.Limit(), "successes raise the limit back to the maximum")
}

func TestAdaptiveLimiter_SuccessDuringCooldownDoesNotRaise(t *testing.T) {
	t.Parallel()

	limiter := NewAdaptiveLimiter(4, 4)
	limiter.OnRateLimit(time.Hour)
	reduced := limiter.Limit()
	for i := 0; i < 100; i++ {
		limiter.OnSuccess()
	}
	assert.Equal(t, reduced, limiter.Limit(), "the cooldown holds the reduced limit")
}

func TestAdaptiveLimiter_AcquireContextCancelsWhileWaiting(t *testing.T) {
	t.Parallel()

	limiter := NewAdaptiveLimiter(1, 1)
	require.NoError(t, limiter.Acquire(context.Background()))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	assert.ErrorIs(t, limiter.Acquire(ctx), context.Canceled)

	released := make(chan error, 1)
	go func() {
		ctx2, cancel2 := context.WithTimeout(context.Background(), time.Second)
		defer cancel2()
		err := limiter.Acquire(ctx2)
		if err == nil {
			limiter.Release()
		}
		released <- err
	}()
	time.Sleep(10 * time.Millisecond)
	limiter.Release()
	require.NoError(t, <-released)
}

func TestWithConcurrencyLimit_BlocksBeyondTheLimit(t *testing.T) {
	t.Parallel()

	limiter := NewAdaptiveLimiter(1, 1)
	probe := &limiterProbeProvider{entered: make(chan struct{}, 1), release: make(chan struct{})}
	prv := WithConcurrencyLimit(probe, limiter)

	go func() {
		_, _ = prv.CallWithTools(context.Background(), pconfig.OptionsTypeSimple, nil, nil, nil)
	}()
	<-probe.entered

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	_, err := prv.CallWithTools(ctx, pconfig.OptionsTypeSimple, nil, nil, nil)
	require.ErrorIs(t, err, context.DeadlineExceeded, "the second call must wait for the slot")

	close(probe.release)
	require.Eventually(t, func() bool { return limiter.InFlight() == 0 }, time.Second, 10*time.Millisecond)
	assert.Equal(t, 1, limiter.Limit())
}

func TestWithConcurrencyLimit_ReleasesOnErrorAndFeedsRateLimit(t *testing.T) {
	t.Parallel()

	limiter := NewAdaptiveLimiter(4, 4)
	probe := &limiterProbeProvider{err: errors.New("status code: 429")}
	prv := WithConcurrencyLimit(probe, limiter)

	_, err := prv.CallWithTools(context.Background(), pconfig.OptionsTypeSimple, nil, nil, nil)
	require.Error(t, err)

	assert.Equal(t, 0, limiter.InFlight(), "the slot is released on error")
	assert.Equal(t, 2, limiter.Limit(), "a rate-limit error halves the limit")
}

func TestKnownConcurrencyLimit_ClassifiesProviders(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 8, KnownConcurrencyLimit(ProviderOllama))
	assert.Equal(t, 8, KnownConcurrencyLimit(ProviderCustom))
	assert.Equal(t, 8, KnownConcurrencyLimit(ProviderOpenAI))
	assert.Equal(t, 8, KnownConcurrencyLimit(ProviderAnthropic))
}

func TestKnownConcurrencyLimitForModels_AppliesLocalReservation(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 8, KnownConcurrencyLimitForModels(ProviderCustom, []string{"deepseek-v4.1-flash"}))
	assert.Equal(t, 5, KnownConcurrencyLimitForModels(ProviderCustom, []string{"qwen4-35b-a3b"}))
	assert.Equal(t, 4, KnownConcurrencyLimitForModels(ProviderCustom, []string{"qwen38-hyper"}))
	assert.Equal(t, 5, KnownConcurrencyLimitForModels(ProviderCustom, []string{"qwen4-35b-a3b", "deepseek-v4.1-flash"}))
}

func TestWithConcurrencyLimit_NilInputsAreNoop(t *testing.T) {
	t.Parallel()

	assert.Nil(t, WithConcurrencyLimit(nil, NewAdaptiveLimiter(1, 1)))
	probe := &limiterProbeProvider{}
	assert.Equal(t, Provider(probe), WithConcurrencyLimit(probe, nil))
}
