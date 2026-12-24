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

func (q ledgerSubtaskQuerier) GetSubtaskState(context.Context, int64) (database.SubtaskState, error) {
	return database.SubtaskState{}, sql.ErrNoRows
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

	// An uncovered type still gets the unified state with enforcement disabled,
	// and a disabled budget attaches a ledger with Enabled false.
	fp.db = ledgerSubtaskQuerier{subtask: database.Subtask{
		ID:   5,
		Type: sql.NullString{String: "enumeration", Valid: true},
	}}
	fp.subtaskBudgetTypes = "setup"
	ledger = SubtaskLedgerFromContext(fp.withSubtaskLedger(context.Background(), &subtaskID))
	require.NotNil(t, ledger)
	assert.False(t, ledger.Enabled())
	fp.subtaskBudgetTypes = "*"
	fp.subtaskBudgetEnabled = false
	ledger = SubtaskLedgerFromContext(fp.withSubtaskLedger(context.Background(), &subtaskID))
	require.NotNil(t, ledger)
	assert.False(t, ledger.Enabled())
}

func TestSubtaskLedger_RearmWindowRespectsHardCapAndExpiry(t *testing.T) {
	t.Parallel()

	start := time.Unix(1000, 0)
	ledger := newSubtaskLedgerAt(10*time.Second, 0, start)

	// A stale lastProgress would expire on resume; rearming gives a fresh window.
	resume := start.Add(5 * time.Minute)
	require.True(t, ledger.WindowExpiredAt(resume))
	require.True(t, ledger.HardExpiredAt(resume), "the hard cap is still passed")
	ledger.RearmWindow(resume)
	assert.True(t, ledger.HardExpiredAt(resume), "rearming never relaxes the hard cap")

	// Within the hard cap, rearming restores the window.
	inCap := start.Add(30 * time.Second)
	ledger2 := newSubtaskLedgerAt(10*time.Second, 0, start)
	require.True(t, ledger2.WindowExpiredAt(inCap))
	ledger2.RearmWindow(inCap)
	assert.False(t, ledger2.WindowExpiredAt(inCap.Add(time.Second)))
	assert.True(t, ledger2.WindowExpiredAt(inCap.Add(11*time.Second)))

	// A recorded budget expiry is never rearmed.
	ledger2.MarkBudgetExpired()
	ledger2.RearmWindow(inCap.Add(20 * time.Second))
	assert.True(t, ledger2.BudgetExpired())
	assert.True(t, ledger2.WindowExpiredAt(inCap.Add(20*time.Second)))
}

func TestSubtaskLedger_SnapshotRoundTripsJobs(t *testing.T) {
	t.Parallel()

	ledger := newSubtaskLedgerAt(10*time.Second, 0, time.Unix(1000, 0))
	ledger.RecordCall("pentester")
	ledger.RecordMeta()
	ledger.SetJobs([]SubtaskJobSnapshot{
		{
			ID:         "bg-1",
			Kind:       "scan",
			Command:    "nmap -p- 10.0.0.1",
			OutputFile: "/work/jobs/bg-1.log",
			TTL:        time.Minute,
			StartedAt:  time.Unix(1000, 0),
			Finished:   true,
			Succeeded:  true,
			State:      "done",
		},
		{
			ID:        "bg-2",
			Kind:      "cracking",
			StartedAt: time.Unix(1000, 0),
			Expired:   true,
			State:     "expired",
		},
		{
			ID:        "bg-3",
			Kind:      "scan",
			StartedAt: time.Unix(1000, 0),
			State:     "abandoned",
		},
	})
	ledger.SetUnblocks("user.txt needs admin")
	ledger.AddDeadEnd("password spray failed")

	snapshot := ledger.Snapshot()
	restored := newSubtaskLedgerFromSnapshot(snapshot, nil)

	require.NotNil(t, restored)
	assert.Equal(t, 1, restored.Calls())
	assert.Equal(t, 1, restored.Meta())
	assert.Equal(t, "user.txt needs admin", restored.Unblocks())
	assert.Equal(t, []string{"password spray failed"}, restored.DeadEnds())

	jobs := restored.Jobs()
	require.Len(t, jobs, 3)
	assert.Equal(t, "done", jobs[0].State)
	assert.True(t, jobs[0].Finished)
	assert.Equal(t, "expired", jobs[1].State)
	assert.True(t, jobs[1].Expired)
	assert.Equal(t, "abandoned", jobs[2].State)
	assert.False(t, jobs[2].Finished)
}
