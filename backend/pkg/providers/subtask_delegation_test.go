package providers

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"pentagi/pkg/providers/pconfig"
	"pentagi/pkg/providers/provider"
	"pentagi/pkg/providers/tester/mock"
	"pentagi/pkg/tools"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vxcontrol/langchaingo/llms"
)

func TestWithLedgerExpiry_WithoutALedgerReturnsParent(t *testing.T) {
	t.Parallel()

	parent := context.Background()
	ctx, stop := withLedgerExpiry(parent, nil)
	defer stop()

	assert.Equal(t, parent, ctx)
}

func TestWithLedgerExpiry_CancelsWhenTheLedgerExpires(t *testing.T) {
	t.Parallel()

	ledger := newSubtaskLedgerAt(time.Millisecond, 6, time.Now().Add(-time.Second))
	ctx, stop := withLedgerExpiry(context.Background(), ledger)
	defer stop()

	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("the derived context was not cancelled when the ledger expired")
	}
}

func TestWithLedgerExpiry_KeepsAHealthyLedgerAlive(t *testing.T) {
	t.Parallel()

	ledger := newSubtaskLedgerAt(time.Hour, 6, time.Now())
	ctx, stop := withLedgerExpiry(context.Background(), ledger)
	defer stop()

	select {
	case <-ctx.Done():
		t.Fatal("a healthy ledger must not cancel the delegation")
	case <-time.After(50 * time.Millisecond):
	}
}

func TestWithLedgerExpiry_DelegationsDoNotMultiplyTheWindow(t *testing.T) {
	t.Parallel()

	ledger := newSubtaskLedgerAt(time.Hour, 6, time.Now())
	deadline := ledger.Deadline()

	for range 5 {
		_, stop := withLedgerExpiry(context.Background(), ledger)
		stop()
	}

	assert.Equal(t, deadline, ledger.Deadline(), "each delegation shares the parent window instead of starting a new one")
	assert.Equal(t, time.Hour, ledger.Window())
}

// performerDelegationExecutor blocks until its context is cancelled and returns
// the cancellation, the way a nested agent chain does when the parent expires.
type performerDelegationExecutor struct {
	tools.ContextToolsExecutor
}

func (e *performerDelegationExecutor) Execute(
	ctx context.Context, _ int64, _, _, _, _ string, _ json.RawMessage,
) (string, error) {
	<-ctx.Done()

	return "", ctx.Err()
}

func TestPerformer_ExecToolCall_InterruptsADelegationWhenTheLedgerExpires(t *testing.T) {
	t.Parallel()

	fp := newFlowProvider()
	fp.Provider = mock.NewProvider(provider.ProviderOpenAI, "openai", "gpt-5.6-sol")
	ledger := newSubtaskLedgerAt(time.Millisecond, 6, time.Now().Add(-time.Second))
	ctx := withSubtaskLedger(context.Background(), ledger)

	result := &callResult{funcCalls: []llms.ToolCall{{
		ID:           "call_1",
		Type:         "function",
		FunctionCall: &llms.FunctionCall{Name: tools.PentesterToolName, Arguments: `{"question":"probe"}`},
	}}}

	response, err := fp.execToolCall(
		ctx, pconfig.OptionsTypePrimaryAgent, 1, 0, result,
		&executionMonitor{}, &repeatingDetector{}, &failureDetector{}, &closureDetector{}, nil,
		&performerDelegationExecutor{}, nil, nil, nil,
	)
	require.NoError(t, err)
	assert.Equal(t, ledgerDelegationInterruptedResponse, response)
}

func TestPerformer_ExecToolCall_KeepsAParentCancellationAsAnError(t *testing.T) {
	t.Parallel()

	fp := newFlowProvider()
	fp.Provider = mock.NewProvider(provider.ProviderOpenAI, "openai", "gpt-5.6-sol")
	ledger := newSubtaskLedgerAt(time.Hour, 6, time.Now())
	parent, cancel := context.WithCancel(withSubtaskLedger(context.Background(), ledger))
	cancel()

	result := &callResult{funcCalls: []llms.ToolCall{{
		ID:           "call_1",
		Type:         "function",
		FunctionCall: &llms.FunctionCall{Name: tools.PentesterToolName, Arguments: `{"question":"probe"}`},
	}}}

	_, err := fp.execToolCall(
		parent, pconfig.OptionsTypePrimaryAgent, 1, 0, result,
		&executionMonitor{}, &repeatingDetector{}, &failureDetector{}, &closureDetector{}, nil,
		&performerDelegationExecutor{}, nil, nil, nil,
	)
	require.ErrorIs(t, err, context.Canceled)
}
