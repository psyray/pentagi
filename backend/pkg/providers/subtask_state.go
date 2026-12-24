package providers

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"pentagi/pkg/config"
	"pentagi/pkg/database"
	ledgerpkg "pentagi/pkg/ledger"
	"pentagi/pkg/providers/pconfig"
	"pentagi/pkg/tools"

	"github.com/sirupsen/logrus"
)

const subtaskStatePersistTimeout = 3 * time.Second

// withFlowLedger attaches the aggregated flow ledger to ctx when configured.
func (fp *flowProvider) withFlowLedger(ctx context.Context) context.Context {
	if fp == nil || fp.flowLedger == nil {
		return ctx
	}

	return ledgerpkg.WithFlow(ctx, fp.flowLedger)
}

// recordLedgerUsage accumulates one model call's tokens and cost in both the
// subtask ledger and the aggregated flow ledger.
func (fp *flowProvider) recordLedgerUsage(ctx context.Context, usage pconfig.CallUsage) {
	if usage.IsZero() {
		return
	}
	u := ledgerpkg.Usage{
		Input:      usage.Input,
		Output:     usage.Output,
		CacheRead:  usage.CacheRead,
		CacheWrite: usage.CacheWrite,
		CostInput:  usage.CostInput,
		CostOutput: usage.CostOutput,
	}
	if l := SubtaskLedgerFromContext(ctx); l != nil {
		l.RecordUsage(u)
	}
	if fl := ledgerpkg.FlowFromContext(ctx); fl != nil {
		fl.RecordUsage(u)
	}
}

// newFlowLedger builds the per-flow ledger from the configuration, using the
// exact same meta tool list as the legacy tools meta budget.
func newFlowLedger(cfg *config.Config) *ledgerpkg.Flow {
	if cfg == nil {
		return nil
	}

	return ledgerpkg.NewFlow(ledgerpkg.FlowConfig{
		MetaBudgetEnabled: cfg.MetaBudgetEnabled,
		MetaFlowLimit:     cfg.MetaFlowLimit,
		MetaToolLimits: map[string]int{
			tools.AdviceToolName:         cfg.MetaAdviceLimit,
			tools.SearchInMemoryToolName: cfg.MetaMemoryLimit,
			tools.GraphitiSearchToolName: cfg.MetaGraphitiLimit,
			tools.SearchGuideToolName:    cfg.MetaGuideLimit,
		},
		MetaFlowTools: tools.MetaFlowToolNames(),
	})
}

// FlowLedger returns the aggregated flow ledger exposed to the scheduler and
// capacity preflight.
func (fp *flowProvider) FlowLedger() *ledgerpkg.Flow {
	if fp == nil {
		return nil
	}

	return fp.flowLedger
}

// StartSubtaskLedger creates or restores the unified subtask ledger and
// attaches it (with the flow ledger) to the worker context. The state is
// always tracked; whether the budget window is enforced is decided by
// SUBTASK_BUDGET_ENABLED / SUBTASK_BUDGET_TYPES.
func (fp *flowProvider) StartSubtaskLedger(ctx context.Context, taskID, subtaskID int64) (context.Context, error) {
	if fp == nil || fp.db == nil {
		return ctx, nil
	}
	if fp.flowLedger != nil {
		ctx = ledgerpkg.WithFlow(ctx, fp.flowLedger)
	}
	if SubtaskLedgerFromContext(ctx) != nil {
		return ctx, nil
	}

	subtask, err := fp.db.GetSubtask(ctx, subtaskID)
	if err != nil {
		return ctx, fmt.Errorf("failed to get subtask %d for ledger: %w", subtaskID, err)
	}

	ledger := fp.buildSubtaskLedger(ctx, subtask, time.Now())
	ctx = withSubtaskLedger(ctx, ledger)
	fp.recordHarnessEvent(ctx, &taskID, &subtaskID, 0, "", harnessEventLedgerSnapshot, map[string]any{
		"phase":    "start",
		"snapshot": ledger.Snapshot(),
	})

	return ctx, nil
}

// SaveSubtaskLedger persists the unified subtask state and emits its final
// snapshot event. Persistence is best-effort and never breaks a stopped run.
func (fp *flowProvider) SaveSubtaskLedger(ctx context.Context, taskID, subtaskID int64) {
	if fp == nil {
		return
	}
	ledger := SubtaskLedgerFromContext(ctx)
	if ledger == nil {
		return
	}
	// The owning chain is ending: mark any still-running job of this subtask as
	// abandoned so the persisted state never reads as if it were still awaited.
	fp.syncSubtaskJobs(ledger, &taskID, &subtaskID, true)
	snapshot := ledger.Snapshot()
	if fp.db != nil {
		if data, err := json.Marshal(snapshot); err == nil {
			persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), subtaskStatePersistTimeout)
			defer cancel()
			if err := fp.upsertSubtaskStateSafe(persistCtx, subtaskID, json.RawMessage(data)); err != nil {
				logrus.WithContext(ctx).WithError(err).WithFields(logrus.Fields{
					"subtask_id": subtaskID,
				}).Warn("failed to persist subtask ledger state")
			}
		}
	}
	fp.recordHarnessEvent(ctx, &taskID, &subtaskID, 0, "", harnessEventLedgerSnapshot, map[string]any{
		"phase":    "finish",
		"snapshot": snapshot,
	})
}

// withSubtaskLedger attaches a ledger to ctx from the subtask row (historical
// entry point for unit tests and direct provider calls). Production workers use
// StartSubtaskLedger so the state can be loaded/persisted.
func (fp *flowProvider) withSubtaskLedger(ctx context.Context, subtaskID *int64) context.Context {
	if SubtaskLedgerFromContext(ctx) != nil || fp == nil || fp.db == nil || subtaskID == nil {
		return ctx
	}
	if fp.flowLedger != nil {
		ctx = ledgerpkg.WithFlow(ctx, fp.flowLedger)
	}

	subtask, err := fp.db.GetSubtask(ctx, *subtaskID)
	if err != nil {
		return ctx
	}

	return withSubtaskLedger(ctx, fp.buildSubtaskLedger(ctx, subtask, time.Now()))
}

func (fp *flowProvider) buildSubtaskLedger(ctx context.Context, subtask database.Subtask, now time.Time) *SubtaskLedger {
	subtaskType := ""
	if subtask.Type.Valid {
		subtaskType = subtask.Type.String
	}

	enabled := fp.subtaskBudgetEnabled && subtaskBudgetTypeAllowed(fp.subtaskBudgetTypes, subtaskType)
	budgetSeconds := defaultSubtaskBudgetSeconds(strings.ToLower(strings.TrimSpace(subtaskType)))
	if subtask.BudgetSeconds.Valid && subtask.BudgetSeconds.Int32 > 0 {
		budgetSeconds = int(subtask.BudgetSeconds.Int32)
	}
	window := subtaskBudgetWindow(budgetSeconds, subtaskBudgetFactorForType(fp.subtaskBudgetFactor, subtaskType))

	var ledger *SubtaskLedger
	if snapshot, ok := fp.loadSubtaskSnapshot(ctx, subtask.ID); ok {
		ledger = newSubtaskLedgerFromSnapshot(snapshot, nil)
		if enabled && !ledger.Enabled() && ledger.Window() > 0 {
			ledger.enabled = true
		}
	}
	if ledger == nil {
		ledger = newSubtaskLedgerForSubtask(window, subtaskHardCapFactor, enabled, now, nil)
	}
	// Give a resumed subtask a fresh progress window without relaxing the hard
	// cap or a recorded budget expiry.
	ledger.RearmWindow(now)
	if subtask.Unblocks.Valid && strings.TrimSpace(subtask.Unblocks.String) != "" {
		ledger.SetUnblocks(subtask.Unblocks.String)
	}

	return ledger
}

func (fp *flowProvider) loadSubtaskSnapshot(ctx context.Context, subtaskID int64) (SubtaskSnapshot, bool) {
	if fp == nil || fp.db == nil {
		return SubtaskSnapshot{}, false
	}

	row, err := fp.getSubtaskStateSafe(ctx, subtaskID)
	if err != nil {
		if err != sql.ErrNoRows {
			logrus.WithContext(ctx).WithError(err).WithField("subtask_id", subtaskID).
				Debug("subtask ledger state unavailable, starting fresh")
		}

		return SubtaskSnapshot{}, false
	}
	if len(row.State) == 0 {
		return SubtaskSnapshot{}, false
	}

	var snapshot SubtaskSnapshot
	if err := json.Unmarshal(row.State, &snapshot); err != nil {
		logrus.WithContext(ctx).WithError(err).WithField("subtask_id", subtaskID).
			Warn("corrupt persisted subtask ledger state, starting fresh")

		return SubtaskSnapshot{}, false
	}
	if snapshot.Version <= 0 || snapshot.Version > subtaskStateVersion {
		logrus.WithContext(ctx).WithFields(logrus.Fields{
			"subtask_id": subtaskID,
			"version":    snapshot.Version,
		}).Warn("unsupported subtask ledger state version, starting fresh")

		return SubtaskSnapshot{}, false
	}

	return snapshot, true
}

// getSubtaskStateSafe isolates the optional subtask_states read. Test doubles
// embed a nil database.Querier, so calling a method they do not implement would
// panic through the embedded interface; the recover treats that as no row.
func (fp *flowProvider) getSubtaskStateSafe(ctx context.Context, subtaskID int64) (row database.SubtaskState, err error) {
	if fp == nil || fp.db == nil {
		return database.SubtaskState{}, sql.ErrNoRows
	}
	defer func() {
		if recover() != nil {
			row = database.SubtaskState{}
			err = sql.ErrNoRows
		}
	}()

	return fp.db.GetSubtaskState(ctx, subtaskID)
}

// upsertSubtaskStateSafe isolates the optional subtask_states write from test
// doubles embedding a nil database.Querier.
func (fp *flowProvider) upsertSubtaskStateSafe(ctx context.Context, subtaskID int64, state json.RawMessage) (err error) {
	if fp == nil || fp.db == nil {
		return nil
	}
	defer func() {
		if recover() != nil {
			err = nil
		}
	}()

	_, err = fp.db.UpsertSubtaskState(ctx, database.UpsertSubtaskStateParams{
		SubtaskID: subtaskID,
		State:     state,
	})

	return err
}
