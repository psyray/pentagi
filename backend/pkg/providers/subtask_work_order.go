package providers

import (
	"fmt"
	"strings"

	"pentagi/pkg/database"
	"pentagi/pkg/tools"
)

// subtaskTypeString returns the normalized plan step type of a subtask, or an
// empty string when none is set.
func subtaskTypeString(subtask database.Subtask) string {
	if !subtask.Type.Valid {
		return ""
	}

	return tools.NormalizeSubtaskMetadata(subtask.Type.String)
}

// effectiveSubtaskBudgetSeconds returns the budget the harness uses for a
// subtask: the planned value when present, otherwise the default for its type
// (fallback 600s). A missing optional field never disables the budget.
func effectiveSubtaskBudgetSeconds(subtask database.Subtask) int {
	if subtask.BudgetSeconds.Valid && subtask.BudgetSeconds.Int32 > 0 {
		return int(subtask.BudgetSeconds.Int32)
	}

	return defaultSubtaskBudgetSeconds(strings.ToLower(strings.TrimSpace(subtaskTypeString(subtask))))
}

// effectiveSubtaskBudgetSecondsForInfo is the same computation for a plan-side
// SubtaskInfo (generator/refiner metadata).
func effectiveSubtaskBudgetSecondsForInfo(subtask tools.SubtaskInfo) int {
	if subtask.BudgetSeconds > 0 {
		return int(subtask.BudgetSeconds)
	}

	return defaultSubtaskBudgetSeconds(strings.ToLower(strings.TrimSpace(tools.NormalizeSubtaskMetadata(subtask.Type))))
}

// subtaskWorkOrderText renders the deterministic work order metadata of a
// subtask: type, expected evidence, effective budget and recommended tools.
// It is shown to the worker and used in the planner/refiner context so the
// execution sees the same planning metadata the generator and refiner wrote.
func subtaskWorkOrderText(subtask database.Subtask) string {
	subtaskType := subtaskTypeString(subtask)
	lines := make([]string, 0, 4)
	if subtaskType != "" {
		lines = append(lines, "type: "+subtaskType)
	}
	if len(subtask.Evidence) > 0 {
		lines = append(lines, "evidence: "+strings.Join(subtask.Evidence, ", "))
	}
	if budget := effectiveSubtaskBudgetSeconds(subtask); budget > 0 {
		suffix := ""
		if !subtask.BudgetSeconds.Valid || subtask.BudgetSeconds.Int32 <= 0 {
			suffix = " (default)"
		}
		lines = append(lines, fmt.Sprintf("budget: %ds%s", budget, suffix))
	}
	if recommended := tools.RecommendedToolsLine(subtaskType); recommended != "" {
		lines = append(lines, "recommended tools: "+recommended)
	}
	if len(lines) == 0 {
		return ""
	}

	return strings.Join(lines, "\n")
}

// subtaskWorkOrderBlock appends the deterministic work order to an execution
// context when it does not already carry one. The marker keeps the append
// idempotent across repeated context reads.
func subtaskWorkOrderBlock(executionContext string, subtask database.Subtask) string {
	workOrder := subtaskWorkOrderText(subtask)
	if workOrder == "" || strings.Contains(executionContext, "<work_order>") {
		return executionContext
	}

	block := "<work_order>\n" + workOrder + "\n</work_order>"
	if strings.TrimSpace(executionContext) == "" {
		return block
	}

	return strings.TrimRight(executionContext, "\n") + "\n" + block
}

// subtaskWorkOrderFor is the nil-safe variant used by template data maps.
func subtaskWorkOrderFor(subtask *database.Subtask) string {
	if subtask == nil {
		return ""
	}

	return subtaskWorkOrderText(*subtask)
}

// refinerSubtaskViews enriches the planned and completed subtasks with the
// effective budget and the recommended tools the subtasks_refiner template
// renders for each plan entry.
func refinerSubtaskViews(subtasks []database.Subtask) []tools.SubtaskWorkOrderView {
	views := make([]tools.SubtaskWorkOrderView, 0, len(subtasks))
	for _, st := range subtasks {
		views = append(views, tools.NewSubtaskWorkOrderView(st, effectiveSubtaskBudgetSeconds(st)))
	}

	return views
}
