package providers

import (
	"context"
	"strings"
	"time"

	"github.com/sirupsen/logrus"
)

// subtaskOverrunFactor is the multiple of the planned budget beyond which an
// overrun is reported. Campaign 58 saw subtasks run at 3.5x to 9x their planned
// window (7477 52.6 min / 900 s, 7471 3079 s / 900 s) without the harness
// knowing: the enforcement only covered setup and coding. Overrun is an alert
// and a metric, never a hard cut: a progressing exploitation must finish.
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
// subtask_overrun harness event when elapsed wall clock exceeds twice the
// planned budget. The wall clock starts at subtask.CreatedAt when valid, so time
// spent queued before the first chain observation still counts; campaign 60 saw
// subtasks run at 3.3x and 3.9x their budget without the event because the clock
// only started at the first chain iteration. When CreatedAt is missing or zero,
// the first observation is the fallback anchor. It records at most one event per
// subtask.
func (fp *flowProvider) observeSubtaskOverrun(
	ctx context.Context,
	taskID, subtaskID *int64,
	chainID int64,
	agentType string,
	plannedSeconds int,
) {
	createdAt := time.Time{}
	if fp != nil && subtaskID != nil && fp.db != nil && !fp.subtaskOverrunSeen(*subtaskID) {
		createdAt = fp.subtaskCreatedAt(ctx, *subtaskID)
	}
	fp.observeSubtaskOverrunAt(ctx, taskID, subtaskID, chainID, agentType, plannedSeconds, createdAt, time.Now())
}

// subtaskOverrunSeen reports whether an anchor was already recorded for the
// subtask, avoiding a database read on every chain iteration.
func (fp *flowProvider) subtaskOverrunSeen(subtaskID int64) bool {
	fp.subtaskOverrunMx.Lock()
	defer fp.subtaskOverrunMx.Unlock()
	_, seen := fp.subtaskOverrunStart[subtaskID]

	return seen
}

// subtaskCreatedAt returns the creation time of the subtask or the zero time
// when it is unavailable. Fail-open: a database error keeps the first
// observation as the anchor.
func (fp *flowProvider) subtaskCreatedAt(ctx context.Context, subtaskID int64) time.Time {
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
	createdAt time.Time,
	now time.Time,
) {
	if fp == nil || subtaskID == nil || plannedSeconds <= 0 {
		return
	}

	fp.subtaskOverrunMx.Lock()
	if fp.subtaskOverrunStart == nil {
		fp.subtaskOverrunStart = map[int64]time.Time{}
	}
	start, seen := fp.subtaskOverrunStart[*subtaskID]
	if !seen {
		start = now
		if !createdAt.IsZero() && createdAt.Before(now) {
			start = createdAt
		}
		fp.subtaskOverrunStart[*subtaskID] = start
	}
	if fp.subtaskOverrunRecorded[*subtaskID] {
		fp.subtaskOverrunMx.Unlock()
		return
	}
	elapsed := now.Sub(start)
	planned := time.Duration(plannedSeconds) * time.Second
	if elapsed < planned*subtaskOverrunFactor {
		fp.subtaskOverrunMx.Unlock()
		return
	}
	if fp.subtaskOverrunRecorded == nil {
		fp.subtaskOverrunRecorded = map[int64]bool{}
	}
	fp.subtaskOverrunRecorded[*subtaskID] = true
	fp.subtaskOverrunMx.Unlock()

	ratio := float64(elapsed) / float64(planned)
	logrus.WithContext(ctx).WithFields(logrus.Fields{
		"flow_id":         fp.flowID,
		"subtask_id":      *subtaskID,
		"elapsed_seconds": int(elapsed.Seconds()),
		"planned_seconds": plannedSeconds,
		"ratio":           ratio,
	}).Warn("subtask overrun: elapsed wall clock exceeds twice the planned budget")

	fp.recordHarnessEvent(ctx, taskID, subtaskID, chainID, agentType, harnessEventSubtaskOverrun, map[string]any{
		"elapsed_seconds": int(elapsed.Seconds()),
		"planned_seconds": plannedSeconds,
		"ratio":           ratio,
	})
}
