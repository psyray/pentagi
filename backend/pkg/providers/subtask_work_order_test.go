package providers

import (
	"database/sql"
	"testing"

	"pentagi/pkg/database"
	"pentagi/pkg/templates"
	"pentagi/pkg/tools"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEffectiveSubtaskBudgetSeconds(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 300, effectiveSubtaskBudgetSeconds(database.Subtask{
		Type: sql.NullString{String: "setup", Valid: true},
	}))
	assert.Equal(t, 600, effectiveSubtaskBudgetSeconds(database.Subtask{
		Type: sql.NullString{String: "enumeration", Valid: true},
	}))
	assert.Equal(t, 900, effectiveSubtaskBudgetSeconds(database.Subtask{
		Type: sql.NullString{String: "coding", Valid: true},
	}))
	assert.Equal(t, 600, effectiveSubtaskBudgetSeconds(database.Subtask{}))
	assert.Equal(t, 777, effectiveSubtaskBudgetSeconds(database.Subtask{
		Type:          sql.NullString{String: "setup", Valid: true},
		BudgetSeconds: sql.NullInt32{Int32: 777, Valid: true},
	}))
}

func TestSubtaskWorkOrderText(t *testing.T) {
	t.Parallel()

	subtask := database.Subtask{
		ID:            17,
		Title:         "Prepare VPN",
		Description:   "Install OpenVPN",
		Type:          sql.NullString{String: "setup", Valid: true},
		Evidence:      []string{"http-discovery-evidence"},
		BudgetSeconds: sql.NullInt32{},
	}

	text := subtaskWorkOrderText(subtask)
	assert.Contains(t, text, "type: setup")
	assert.Contains(t, text, "evidence: http-discovery-evidence")
	assert.Contains(t, text, "budget: 300s (default)")
	assert.Contains(t, text, "recommended tools: "+tools.RecommendedToolsLine("setup"))

	subtask.BudgetSeconds = sql.NullInt32{Int32: 120, Valid: true}
	text = subtaskWorkOrderText(subtask)
	assert.Contains(t, text, "budget: 120s")
	assert.NotContains(t, text, "(default)")
}

func TestSubtaskWorkOrderText_UnknownTypeOmitsTypeAndRecommendedTools(t *testing.T) {
	t.Parallel()

	text := subtaskWorkOrderText(database.Subtask{
		Type: sql.NullString{String: "none", Valid: true},
	})
	assert.NotContains(t, text, "type:")
	assert.NotContains(t, text, "recommended tools:")
	assert.Contains(t, text, "budget: 600s (default)")
}

func TestSubtaskWorkOrderBlock_IsIdempotent(t *testing.T) {
	t.Parallel()

	subtask := database.Subtask{Type: sql.NullString{String: "coding", Valid: true}}
	once := subtaskWorkOrderBlock("base context", subtask)
	assert.Contains(t, once, "<work_order>")
	assert.Contains(t, once, "budget: 900s (default)")
	assert.Contains(t, once, "recommended tools: "+tools.RecommendedToolsLine("coding"))
	assert.Equal(t, once, subtaskWorkOrderBlock(once, subtask))
}

func TestSubtaskMetadataLine_ShowsDefaultsAndRecommendedTools(t *testing.T) {
	t.Parallel()

	line := subtaskMetadataLine(tools.SubtaskInfo{Type: "coding"})
	assert.Contains(t, line, "Type: coding")
	assert.Contains(t, line, "Budget: 900s (default)")
	assert.Contains(t, line, "Recommended tools: "+tools.RecommendedToolsLine("coding"))

	line = subtaskMetadataLine(tools.SubtaskInfo{Type: "setup", BudgetSeconds: 180})
	assert.Contains(t, line, "Budget: 180s")
	assert.NotContains(t, line, "(default)")
}

func TestRefinerSubtaskViews_CarryBudgetAndRecommendedTools(t *testing.T) {
	t.Parallel()

	subtasks := []database.Subtask{
		{ID: 1, Type: sql.NullString{String: "setup", Valid: true}},
		{ID: 2, Type: sql.NullString{String: "coding", Valid: true}, BudgetSeconds: sql.NullInt32{Int32: 200, Valid: true}},
	}

	views := refinerSubtaskViews(subtasks)
	require.Len(t, views, 2)
	assert.Equal(t, 300, views[0].BudgetEffective)
	assert.Equal(t, tools.RecommendedToolsLine("setup"), views[0].RecommendedTools)
	assert.Equal(t, 200, views[1].BudgetEffective)
	assert.Equal(t, tools.RecommendedToolsLine("coding"), views[1].RecommendedTools)
	assert.Equal(t, int64(1), views[0].ID, "the embedded subtask keeps its fields available to templates")
}

func TestShortExecutionContextTemplate_ShowsWorkOrder(t *testing.T) {
	t.Parallel()

	prompter := templates.NewDefaultPrompter()
	subtask := database.Subtask{
		ID:          7,
		Title:       "Prepare VPN",
		Description: "Install OpenVPN in the container",
		Type:        sql.NullString{String: "setup", Valid: true},
	}
	rendered, err := prompter.RenderTemplate(templates.PromptTypeShortExecutionContext, map[string]any{
		"Subtask":          &subtask,
		"SubtaskWorkOrder": subtaskWorkOrderText(subtask),
	})
	require.NoError(t, err)
	assert.Contains(t, rendered, "<work_order>")
	assert.Contains(t, rendered, "type: setup")
	assert.Contains(t, rendered, "recommended tools: "+tools.RecommendedToolsLine("setup"))
}

func TestSubtasksRefinerTemplate_ShowsEffectiveBudgetAndRecommendedTools(t *testing.T) {
	t.Parallel()

	prompter := templates.NewDefaultPrompter()
	subtask := database.Subtask{
		ID:          11,
		Title:       "Setup",
		Description: "Prepare the environment",
		Type:        sql.NullString{String: "setup", Valid: true},
	}
	planned := []database.Subtask{subtask}
	rendered, err := prompter.RenderTemplate(templates.PromptTypeSubtasksRefiner, map[string]any{
		"Task":            database.Task{Input: "assess the target"},
		"PlannedSubtasks": refinerSubtaskViews(planned),
	})
	require.NoError(t, err)
	assert.Contains(t, rendered, "<budget_seconds>300</budget_seconds>")
	assert.Contains(t, rendered, "<recommended_tools>"+tools.RecommendedToolsLine("setup")+"</recommended_tools>")
}
