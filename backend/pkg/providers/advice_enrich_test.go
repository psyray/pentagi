package providers

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"pentagi/pkg/database"
	"pentagi/pkg/providers/provider"
	"pentagi/pkg/providers/tester/mock"
	"pentagi/pkg/templates"
	"pentagi/pkg/tools"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type adviceFlowQuerier struct{ database.Querier }

func (adviceFlowQuerier) GetFlowTasks(context.Context, int64) ([]database.Task, error) {
	return nil, nil
}

func (adviceFlowQuerier) CreateMsgChain(context.Context, database.CreateMsgChainParams) (database.Msgchain, error) {
	return database.Msgchain{}, nil
}

func newAdviceTestProvider(response string) *flowProvider {
	fp := newFlowProvider()
	fp.db = adviceFlowQuerier{}
	fp.prompter = templates.NewDefaultPrompter()
	prv := mock.NewProvider(provider.ProviderOpenAI, "openai", "advice-model")
	prv.SetDefaultResponse(response)
	fp.Provider = prv

	return fp
}

func TestAskAdviceHandler_AdviceSkipsTheEnricherUnlessExplicitlyRequested(t *testing.T) {
	fp := newAdviceTestProvider("advice answer")
	handler, err := fp.GetAskAdviceHandler(context.Background(), nil, nil)
	require.NoError(t, err)

	longQuestion := strings.Repeat("why ", 40)
	args := json.RawMessage(`{"question":"` + longQuestion + `","message":"ask"}`)
	got, err := handler(context.Background(), tools.AdviceToolName, args)
	require.NoError(t, err)
	assert.Equal(t, "advice answer", got)

	// A harness consultation never enriches, even when the payload asks for it.
	harnessCtx := withHarnessAdvice(context.Background())
	argsWithEnrich := json.RawMessage(`{"question":"` + longQuestion + `","enrich":true,"message":"ask"}`)
	got, err = handler(harnessCtx, tools.AdviceToolName, argsWithEnrich)
	require.NoError(t, err)
	assert.Equal(t, "advice answer", got)

	// A short question is not worth an enricher chain even when requested.
	shortArgs := json.RawMessage(`{"question":"short?","enrich":true,"message":"ask"}`)
	got, err = handler(context.Background(), tools.AdviceToolName, shortArgs)
	require.NoError(t, err)
	assert.Equal(t, "advice answer", got)
}

func TestEnricherGuard_CapsPerSubtaskAndPerFlow(t *testing.T) {
	fp := newFlowProvider()
	subtask := int64(7)
	longQuestion := strings.Repeat("q", enricherMinQuestionLength)

	ctx := withSubtaskLedger(context.Background(), newSubtaskLedgerAt(time.Hour, 0, time.Now()))
	assert.False(t, fp.allowEnricher(ctx, &subtask, "short"), "a short question is never enriched")
	assert.True(t, fp.allowEnricher(ctx, &subtask, longQuestion))
	assert.True(t, fp.allowEnricher(ctx, &subtask, longQuestion))
	assert.False(t, fp.allowEnricher(ctx, &subtask, longQuestion), "third enrichment of the same subtask is refused")

	other := int64(8)
	otherCtx := withSubtaskLedger(context.Background(), newSubtaskLedgerAt(time.Hour, 0, time.Now()))
	assert.True(t, fp.allowEnricher(otherCtx, &other, longQuestion))
	assert.True(t, fp.allowEnricher(ctx, nil, longQuestion))
	assert.True(t, fp.allowEnricher(ctx, nil, longQuestion))
	assert.True(t, fp.allowEnricher(ctx, nil, longQuestion))
	assert.False(t, fp.allowEnricher(ctx, nil, longQuestion), "the seventh enrichment of the flow is refused")
}

func TestEnricherGuard_HarnessAdviceMarker(t *testing.T) {
	assert.False(t, isHarnessAdvice(context.Background()))
	assert.True(t, isHarnessAdvice(withHarnessAdvice(context.Background())))
}
