package tools

import (
	"strings"

	"pentagi/pkg/database"
)

// subtaskTypeRecommendedTools maps each plan step type to the specialists and
// tools that usually complete it. The list is advisory: it is rendered into the
// subtask work order (worker execution context and refiner context) so the
// planner chooses an accurate type and the worker knows the intended path. It
// never restricts the executor tool set.
var subtaskTypeRecommendedTools = map[string][]string{
	"setup": {
		TerminalToolName,
		FileToolName,
		MaintenanceToolName,
		SearchGuideToolName,
		ListSkillsToolName,
		SearchSkillsToolName,
		ReadSkillToolName,
	},
	"coding": {
		CoderToolName,
		TerminalToolName,
		FileToolName,
		CodeResultToolName,
		SearchCodeToolName,
		StoreCodeToolName,
		GraphitiSearchToolName,
		SearchSkillsToolName,
		ReadSkillToolName,
	},
	"recon": {
		PentesterToolName,
		BrowserToolName,
		WebSearchToolName,
		TerminalToolName,
		FileToolName,
		SearchGuideToolName,
		GraphitiSearchToolName,
		ListSkillsToolName,
		SearchSkillsToolName,
		ReadSkillToolName,
	},
	"enumeration": {
		PentesterToolName,
		BrowserToolName,
		WebSearchToolName,
		TerminalToolName,
		FileToolName,
		SearchGuideToolName,
		GraphitiSearchToolName,
		ListSkillsToolName,
		SearchSkillsToolName,
		ReadSkillToolName,
	},
	"vulnerability-analysis": {
		PentesterToolName,
		BrowserToolName,
		WebSearchToolName,
		SearchExploitChainToolName,
		TerminalToolName,
		FileToolName,
		SearchGuideToolName,
		GraphitiSearchToolName,
		SearchSkillsToolName,
		ReadSkillToolName,
	},
	"web-testing": {
		PentesterToolName,
		BrowserToolName,
		WebSearchToolName,
		SearchExploitChainToolName,
		CoderToolName,
		TerminalToolName,
		FileToolName,
		SearchCodeToolName,
		StoreCodeToolName,
		GraphitiSearchToolName,
		SearchSkillsToolName,
		ReadSkillToolName,
	},
	"exploitation": {
		PentesterToolName,
		BrowserToolName,
		WebSearchToolName,
		SearchExploitChainToolName,
		CoderToolName,
		MaintenanceToolName,
		TerminalToolName,
		FileToolName,
		StoreGuideToolName,
		GraphitiSearchToolName,
		SearchSkillsToolName,
		ReadSkillToolName,
	},
	"credential-access": {
		PentesterToolName,
		CoderToolName,
		TerminalToolName,
		FileToolName,
		SearchExploitChainToolName,
		GraphitiSearchToolName,
		SearchSkillsToolName,
		ReadSkillToolName,
	},
	"privilege-escalation": {
		PentesterToolName,
		BrowserToolName,
		WebSearchToolName,
		SearchExploitChainToolName,
		CoderToolName,
		TerminalToolName,
		FileToolName,
		GraphitiSearchToolName,
		SearchSkillsToolName,
		ReadSkillToolName,
	},
	"lateral-movement": {
		PentesterToolName,
		CoderToolName,
		TerminalToolName,
		FileToolName,
		SearchExploitChainToolName,
		GraphitiSearchToolName,
		SearchSkillsToolName,
		ReadSkillToolName,
	},
	"collection": {
		MemoristToolName,
		TerminalToolName,
		FileToolName,
		GraphitiSearchToolName,
	},
	"exfiltration": {
		PentesterToolName,
		CoderToolName,
		TerminalToolName,
		FileToolName,
		GraphitiSearchToolName,
		SearchSkillsToolName,
		ReadSkillToolName,
	},
	"persistence": {
		PentesterToolName,
		CoderToolName,
		MaintenanceToolName,
		TerminalToolName,
		FileToolName,
		GraphitiSearchToolName,
		SearchSkillsToolName,
		ReadSkillToolName,
	},
	"research": {
		SearchToolName,
		BrowserToolName,
		WebSearchToolName,
		SearchGuideToolName,
		GraphitiSearchToolName,
		ListSkillsToolName,
		SearchSkillsToolName,
		ReadSkillToolName,
	},
	"analysis": {
		MemoristToolName,
		GraphitiSearchToolName,
		SearchGuideToolName,
		TerminalToolName,
		FileToolName,
		SearchSkillsToolName,
		ReadSkillToolName,
	},
	"verification": {
		TerminalToolName,
		FileToolName,
		BrowserToolName,
		MemoristToolName,
		SearchGuideToolName,
		GraphitiSearchToolName,
	},
	"reporting": {
		MemoristToolName,
		GraphitiSearchToolName,
		TerminalToolName,
		FileToolName,
		SearchGuideToolName,
	},
}

// RecommendedToolsForSubtaskType returns a copy of the advisory tool list for
// the subtask type. Unknown, empty or sentinel values return nil: the work
// order simply omits the recommendation instead of inventing one.
func RecommendedToolsForSubtaskType(subtaskType string) []string {
	key := strings.ToLower(strings.TrimSpace(subtaskType))
	if key == SubtaskMetadataNone {
		return nil
	}
	recommended := subtaskTypeRecommendedTools[key]
	if len(recommended) == 0 {
		return nil
	}

	out := make([]string, len(recommended))
	copy(out, recommended)

	return out
}

// RecommendedToolsLine renders the advisory tools for a subtask type as a
// comma-separated line, or an empty string when the type is unknown.
func RecommendedToolsLine(subtaskType string) string {
	return strings.Join(RecommendedToolsForSubtaskType(subtaskType), ", ")
}

// SubtaskWorkOrderView enriches a subtask with the deterministic work-order
// fields rendered by the refiner template. The embedded database.Subtask keeps
// every existing template field available.
type SubtaskWorkOrderView struct {
	database.Subtask
	BudgetEffective  int
	RecommendedTools string
}

// NewSubtaskWorkOrderView builds the refiner view of a subtask from its
// persisted row and effective wall-clock budget.
func NewSubtaskWorkOrderView(subtask database.Subtask, budgetEffective int) SubtaskWorkOrderView {
	subtaskType := ""
	if subtask.Type.Valid {
		subtaskType = strings.ToLower(strings.TrimSpace(NormalizeSubtaskMetadata(subtask.Type.String)))
	}

	return SubtaskWorkOrderView{
		Subtask:          subtask,
		BudgetEffective:  budgetEffective,
		RecommendedTools: RecommendedToolsLine(subtaskType),
	}
}
