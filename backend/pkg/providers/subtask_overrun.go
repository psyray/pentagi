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

// observeSubtaskOverrun records the first time a subtask chain is seen and emits
// one subtask_overrun harness event when elapsed wall-clock exceeds twice the
// planned budget. It records at most one event per subtask.
func (fp *flowProvider) observeSubtaskOverrun(
	ctx context.Context,
	taskID, subtaskID *int64,
	chainID int64,
	agentType string,
	plannedSeconds int,
) {
	fp.observeSubtaskOverrunAt(ctx, taskID, subtaskID, chainID, agentType, plannedSeconds, time.Now())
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

	fp.subtaskOverrunMx.Lock()
	if fp.subtaskOverrunStart == nil {
		fp.subtaskOverrunStart = map[int64]time.Time{}
	}
	start, seen := fp.subtaskOverrunStart[*subtaskID]
	if !seen {
		start = now
		fp.subtaskOverrunStart[*subtaskID] = now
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
