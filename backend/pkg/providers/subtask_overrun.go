package providers

import (
	"context"
	"strings"
	"time"

	"github.com/sirupsen/logrus"
)

// subtaskOverrunFactor is the multiple of the planned budget beyond which an
// overrun is reported. Campaign 58 saw subtasks run at 3.5x to 9x their planned
// window without the harness knowing. Overrun is an alert and a metric, never a
// hard cut: a progressing exploitation must finish.
const subtaskOverrunFactor = 2

// plannedSubtaskBudgetSeconds returns the planned wall-clock budget of a subtask,
// explicit budget_seconds first, then the type default. It is independent of the
// enforcement allowlist so exploitation and reporting are measured too.
func (fp *flowProvider) plannedSubtaskBudgetSeconds(ctx context.Context, subtaskID *int64) int {
	if fp == nil || subtaskID == nil || fp.db == nil {
		return 0
	}

	subtask, err := fp.db.GetSubtask(ctx, *subtaskID)
	if err != nil {
		return 0
	}

	subtaskType := ""
	if subtask.Type.Valid {
		subtaskType = strings.ToLower(strings.TrimSpace(subtask.Type.String))
	}
	if subtask.BudgetSeconds.Valid && subtask.BudgetSeconds.Int32 > 0 {
		return int(subtask.BudgetSeconds.Int32)
	}

	return defaultSubtaskBudgetSeconds(subtaskType)
}

// observeSubtaskOverrun records when a subtask chain is first seen and emits one
// subtask_overrun harness event when elapsed execution time exceeds twice the
// planned budget. The wall clock starts at the ledger execution start, so time
// spent queued before the subtask actually runs is excluded. When the start is
// missing or in the future, the first observation is the fallback anchor. It
// records at most one event per subtask in the unified SubtaskLedger.
func (fp *flowProvider) observeSubtaskOverrun(
	ctx context.Context,
	taskID, subtaskID *int64,
	chainID int64,
	agentType string,
	plannedSeconds int,
) {
	fp.observeSubtaskOverrunAt(ctx, taskID, subtaskID, chainID, agentType, plannedSeconds, time.Now())
}

// subtaskCreatedAt returns the creation time of the subtask or the zero time
// when it is unavailable. Fail-open: a database error keeps the first
// observation as the anchor.
func (fp *flowProvider) subtaskCreatedAt(ctx context.Context, subtaskID int64) time.Time {
	if fp == nil || fp.db == nil {
		return time.Time{}
	}
	subtask, err := fp.db.GetSubtask(ctx, subtaskID)
	if err != nil || !subtask.CreatedAt.Valid {
		return time.Time{}
	}

	return subtask.CreatedAt.Time
}

func (fp *flowProvider) observeSubtaskOverrunAt(
	ctx context.Context,
	taskID, subtaskID *int64,
	chainID int64,
	agentType string,
	plannedSeconds int,
	now time.Time,
) {
	if fp == nil || subtaskID == nil || plannedSeconds <= 0 {
		return
	}

	ledger := SubtaskLedgerFromContext(ctx)
	if ledger == nil {
		return
	}
	if ledger.OverrunRecorded() {
		return
	}
	if ledger.OverrunStart().IsZero() {
		start := ledger.Started()
		if start.IsZero() || start.After(now) {
			start = now
		}
		ledger.SetOverrunStart(start)
	}

	start := ledger.OverrunStart()
	elapsed := now.Sub(start)
	planned := time.Duration(plannedSeconds) * time.Second
	if elapsed < planned*subtaskOverrunFactor {
		return
	}
	if !ledger.MarkOverrunRecorded() {
		return
	}

	createdAt := fp.subtaskCreatedAt(ctx, *subtaskID)
	startedAt := ledger.Started()
	queuedSeconds := 0
	if !createdAt.IsZero() && !startedAt.IsZero() && startedAt.After(createdAt) {
		queuedSeconds = int(startedAt.Sub(createdAt).Seconds())
	}

	ratio := float64(elapsed) / float64(planned)
	fields := logrus.Fields{
		"flow_id":         fp.flowID,
		"subtask_id":      *subtaskID,
		"elapsed_seconds": int(elapsed.Seconds()),
		"planned_seconds": plannedSeconds,
		"ratio":           ratio,
	}
	if !startedAt.IsZero() {
		fields["started_at"] = startedAt.UTC().Format(time.RFC3339)
	}
	if !createdAt.IsZero() {
		fields["created_at"] = createdAt.UTC().Format(time.RFC3339)
		fields["queued_seconds"] = queuedSeconds
	}
	logrus.WithContext(ctx).WithFields(fields).Warn("subtask overrun: elapsed wall clock exceeds twice the planned budget")

	detail := map[string]any{
		"subtask_id":      *subtaskID,
		"elapsed_seconds": int(elapsed.Seconds()),
		"planned_seconds": plannedSeconds,
		"ratio":           ratio,
	}
	if !startedAt.IsZero() {
		detail["started_at"] = startedAt.UTC().Format(time.RFC3339)
	}
	if !createdAt.IsZero() {
		detail["created_at"] = createdAt.UTC().Format(time.RFC3339)
		detail["queued_seconds"] = queuedSeconds
	}
	fp.recordHarnessEvent(ctx, taskID, subtaskID, chainID, agentType, harnessEventSubtaskOverrun, detail)
}
