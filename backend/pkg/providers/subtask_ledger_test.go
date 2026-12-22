package providers

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"pentagi/pkg/config"
	"pentagi/pkg/database"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type ledgerSubtaskQuerier struct {
	database.Querier
	subtask database.Subtask
}

func (q ledgerSubtaskQuerier) GetSubtask(context.Context, int64) (database.Subtask, error) {
	return q.subtask, nil
}

func TestSubtaskLedger_ExpiresWithoutProgressAndRearmsOnProgress(t *testing.T) {
	t.Parallel()

	start := time.Unix(1000, 0)
	ledger := newSubtaskLedgerAt(10*time.Second, 0, start)
	require.True(t, ledger.Enabled())

	assert.False(t, ledger.ExpiredAt(start.Add(9*time.Second)))
	assert.True(t, ledger.ExpiredAt(start.Add(11*time.Second)))

	now := start.Add(9 * time.Second)
	assert.True(t, ledger.observeToolResultAt("terminal", "uid=1000(alice)", now))
	assert.False(t, ledger.ExpiredAt(start.Add(18*time.Second)), "new output re-arms the window")
	assert.True(t, ledger.ExpiredAt(start.Add(20*time.Second)))
	assert.False(t, ledger.observeToolResultAt("terminal", "uid=1000(alice)", now.Add(time.Second)),
		"identical output is not progress")
	assert.Equal(t, 1, ledger.ProgressSignals())

	hard := newSubtaskLedgerAt(10*time.Second, 6, start)
	for i := 1; i <= 15; i++ {
		hard.observeToolResultAt("terminal", fmt.Sprintf("output-%d", i),
			start.Add(time.Duration(i)*5*time.Second))
	}
	assert.False(t, hard.ExpiredAt(start.Add(59*time.Second)), "progress keeps the window alive before the hard cap")
	assert.True(t, hard.ExpiredAt(start.Add(61*time.Second)), "the hard cap stops a progressing subtask")
}

func TestSubtaskLedger_RecordsCallsAndWorkers(t *testing.T) {
	t.Parallel()

	ledger := newSubtaskLedgerAt(10*time.Second, 0, time.Unix(1000, 0))
	ledger.RecordCall("primary_agent")
	ledger.RecordCall("coder")
	ledger.RecordCall("primary_agent")
	ledger.RecordMeta()

	assert.Equal(t, 3, ledger.Calls())
	assert.Equal(t, map[string]int{"primary_agent": 2, "coder": 1}, ledger.Workers())
}

func TestSubtaskLedger_DefaultsByTypeAndCoverage(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 300, defaultSubtaskBudgetSeconds("setup"))
	assert.Equal(t, 600, defaultSubtaskBudgetSeconds("enumeration"))
	assert.Equal(t, 900, defaultSubtaskBudgetSeconds("exploitation"))
	assert.Equal(t, defaultSubtaskBudgetFallbackSeconds, defaultSubtaskBudgetSeconds("unknown"))
	assert.True(t, subtaskBudgetTypeAllowed("*", "enumeration"))
	assert.False(t, subtaskBudgetTypeAllowed("setup,coding", "enumeration"))
}

func TestSubtaskLedger_FlowProviderAttachesALedgerFromTheSubtaskType(t *testing.T) {
	t.Parallel()

	fp := newFlowProvider()
	fp.cfg = &config.Config{
		SubtaskBudgetEnabled: true,
		SubtaskBudgetFactor:  3,
		SubtaskBudgetTypes:   "*",
	}
	fp.subtaskBudgetEnabled = true
	fp.subtaskBudgetFactor = 3
	fp.subtaskBudgetTypes = "*"
	fp.db = ledgerSubtaskQuerier{subtask: database.Subtask{
		ID:   5,
		Type: sql.NullString{String: "enumeration", Valid: true},
	}}
	subtaskID := int64(5)

	ctx := fp.withSubtaskLedger(context.Background(), &subtaskID)
	ledger := SubtaskLedgerFromContext(ctx)
	require.NotNil(t, ledger)
	assert.True(t, ledger.Enabled())
	assert.Equal(t, 3*600*time.Second, ledger.window, "a subtask without budget_seconds takes the type default")
	assert.Equal(t, ledger, SubtaskLedgerFromContext(ctx), "the ledger is carried by the context")

	// An explicit budget wins over the type default.
	fp.db = ledgerSubtaskQuerier{subtask: database.Subtask{
		ID:            5,
		Type:          sql.NullString{String: "enumeration", Valid: true},
		BudgetSeconds: database.Int64ToNullInt32(120),
	}}
	ledger = SubtaskLedgerFromContext(fp.withSubtaskLedger(context.Background(), &subtaskID))
	require.NotNil(t, ledger)
	assert.Equal(t, 3*120*time.Second, ledger.window)

	// A coding subtask uses the planned budget once, not the global factor.
	fp.db = ledgerSubtaskQuerier{subtask: database.Subtask{
		ID:            5,
		Type:          sql.NullString{String: "coding", Valid: true},
		BudgetSeconds: database.Int64ToNullInt32(900),
	}}
	ledger = SubtaskLedgerFromContext(fp.withSubtaskLedger(context.Background(), &subtaskID))
	require.NotNil(t, ledger)
	assert.Equal(t, 900*time.Second, ledger.window, "coding keeps budget_seconds without multiplying")

	// An uncovered type and a disabled budget attach nothing.
	fp.db = ledgerSubtaskQuerier{subtask: database.Subtask{
		ID:   5,
		Type: sql.NullString{String: "enumeration", Valid: true},
	}}
	fp.subtaskBudgetTypes = "setup"
	assert.Nil(t, SubtaskLedgerFromContext(fp.withSubtaskLedger(context.Background(), &subtaskID)))
	fp.subtaskBudgetTypes = "*"
	fp.subtaskBudgetEnabled = false
	assert.Nil(t, SubtaskLedgerFromContext(fp.withSubtaskLedger(context.Background(), &subtaskID)))
}
