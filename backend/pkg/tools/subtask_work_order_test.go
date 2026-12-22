package tools

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRecommendedToolsForSubtaskType_CoversKnownTypes(t *testing.T) {
	for _, subtaskType := range KnownSubtaskTypes {
		recommended := RecommendedToolsForSubtaskType(subtaskType)
		assert.NotEmpty(t, recommended, "subtask type %q has no recommended tools", subtaskType)
	}
}

func TestRecommendedToolsForSubtaskType_NormalizesAndFailsOpen(t *testing.T) {
	assert.Empty(t, RecommendedToolsForSubtaskType(""))
	assert.Empty(t, RecommendedToolsForSubtaskType("  "))
	assert.Empty(t, RecommendedToolsForSubtaskType(SubtaskMetadataNone))
	assert.Empty(t, RecommendedToolsForSubtaskType("not-a-type"))

	assert.Equal(t, RecommendedToolsForSubtaskType("setup"), RecommendedToolsForSubtaskType(" SETUP "))
	assert.Contains(t, RecommendedToolsForSubtaskType("setup"), ReadSkillToolName)
	assert.NotContains(t, RecommendedToolsForSubtaskType("setup"), BrowserToolName)
	assert.Contains(t, RecommendedToolsForSubtaskType("coding"), CoderToolName)
	assert.NotContains(t, RecommendedToolsForSubtaskType("coding"), BrowserToolName)
	assert.Contains(t, RecommendedToolsForSubtaskType("exploitation"), BrowserToolName)
	assert.Contains(t, RecommendedToolsForSubtaskType("exploitation"), SearchExploitChainToolName)
}

func TestRecommendedToolsForSubtaskType_ReturnsCopy(t *testing.T) {
	recommended := RecommendedToolsForSubtaskType("setup")
	if len(recommended) == 0 {
		t.Fatal("setup has no recommended tools")
	}
	original := recommended[0]
	recommended[0] = "mutated"
	assert.Equal(t, original, RecommendedToolsForSubtaskType("setup")[0])
}

func TestRecommendedToolsLine(t *testing.T) {
	assert.Empty(t, RecommendedToolsLine(""))
	assert.Contains(t, RecommendedToolsLine("coding"), TerminalToolName)
	assert.Contains(t, RecommendedToolsLine("coding"), CodeResultToolName)
}
