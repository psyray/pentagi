package providers

import (
	"context"
	"testing"

	"pentagi/pkg/config"
	"pentagi/pkg/database"
	"pentagi/pkg/providers/pconfig"
	"pentagi/pkg/providers/provider"
	"pentagi/pkg/providers/tester/mock"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vxcontrol/langchaingo/llms"
)

type freshChainQuerier struct {
	database.Querier

	lastChain database.Msgchain
	getCalls  int
	created   []database.CreateMsgChainParams
}

func (q *freshChainQuerier) GetFlowTaskTypeLastMsgChain(
	context.Context, database.GetFlowTaskTypeLastMsgChainParams,
) (database.Msgchain, error) {
	q.getCalls++

	return q.lastChain, nil
}

func (q *freshChainQuerier) CreateMsgChain(
	_ context.Context, arg database.CreateMsgChainParams,
) (database.Msgchain, error) {
	q.created = append(q.created, arg)

	return database.Msgchain{ID: int64(len(q.created))}, nil
}

func TestFreshChain_WorkerStartsWithWorkOrder(t *testing.T) {
	t.Parallel()

	oldChain := `[{"role":"system","parts":[{"type":"text","text":"old system"}]},` +
		`{"role":"human","parts":[{"type":"text","text":"old task"}]}]`
	db := &freshChainQuerier{lastChain: database.Msgchain{ID: 7, Chain: []byte(oldChain)}}
	fp := newFlowProvider()
	fp.db = db
	fp.Provider = mock.NewProvider(provider.ProviderOpenAI, "openai", "test-model")
	fp.cfg = &config.Config{WorkerFreshChain: true}
	fp.tcIDTemplate = "call_{r:24:x}"

	id, chain, err := fp.restoreChain(
		context.Background(), nil, nil, pconfig.OptionsTypeCoder,
		database.MsgchainTypeCoder, "new system", "new work order",
	)
	require.NoError(t, err)
	assert.Equal(t, int64(1), id, "a fresh worker creates a new chain")
	assert.Zero(t, db.getCalls, "the old (flow, task, type) chain is not read")
	require.Len(t, chain, 2)
	assert.Equal(t, "new system", chain[0].Parts[0].(llms.TextContent).Text)
	assert.Equal(t, "new work order", chain[1].Parts[0].(llms.TextContent).Text)
}

func TestFreshChain_AssistantKeepsItsPersistentChain(t *testing.T) {
	t.Parallel()

	oldChain := `[{"role":"system","parts":[{"type":"text","text":"old system"}]},` +
		`{"role":"human","parts":[{"type":"text","text":"old task"}]}]`
	db := &freshChainQuerier{lastChain: database.Msgchain{ID: 7, Chain: []byte(oldChain)}}
	fp := newFlowProvider()
	fp.db = db
	fp.Provider = mock.NewProvider(provider.ProviderOpenAI, "openai", "test-model")
	fp.cfg = &config.Config{WorkerFreshChain: true}
	fp.tcIDTemplate = "call_{r:24:x}"

	_, chain, err := fp.restoreChain(
		context.Background(), nil, nil, pconfig.OptionsTypeAssistant,
		database.MsgchainTypeAssistant, "new system", "new message",
	)
	require.NoError(t, err)
	assert.Equal(t, 1, db.getCalls, "the assistant restores its persistent chain")
	require.NotEmpty(t, chain)
	assert.Equal(t, "new system", chain[0].Parts[0].(llms.TextContent).Text)
}

func TestFreshChain_CoversPrimaryAndWorkersOnly(t *testing.T) {
	t.Parallel()

	for _, chainType := range []database.MsgchainType{
		database.MsgchainTypePrimaryAgent,
		database.MsgchainTypeCoder,
		database.MsgchainTypeInstaller,
		database.MsgchainTypePentester,
		database.MsgchainTypeSearcher,
		database.MsgchainTypeEnricher,
		database.MsgchainTypeMemorist,
	} {
		assert.True(t, isFreshWorkerChainType(chainType), "%s should start fresh", chainType)
	}
	for _, chainType := range []database.MsgchainType{
		database.MsgchainTypeAssistant,
		database.MsgchainTypeGenerator,
		database.MsgchainTypeRefiner,
		database.MsgchainTypeAdviser,
		database.MsgchainTypeSummarizer,
	} {
		assert.False(t, isFreshWorkerChainType(chainType), "%s should keep its persistent chain", chainType)
	}
}
