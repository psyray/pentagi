package providers

import (
	"database/sql"
	"testing"

	"pentagi/pkg/database"
	"pentagi/pkg/tools"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsSetupLikeType(t *testing.T) {
	for _, typ := range []string{"setup", "coding", "verification", "Setup", " CODING "} {
		assert.True(t, isSetupLikeType(typ), "expected %q to be setup-like", typ)
	}
	for _, typ := range []string{"recon", "exploitation", "web-testing", "reporting", "", "analysis"} {
		assert.False(t, isSetupLikeType(typ), "expected %q not to be setup-like", typ)
	}
}

func TestSubtaskProgressionRule_AllowsASecondSetupAttemptThenStops(t *testing.T) {
	finishedSetup := database.Subtask{Status: database.SubtaskStatusFinished, Type: sql.NullString{String: "setup", Valid: true}}
	finishedRecon := database.Subtask{Status: database.SubtaskStatusFinished, Type: sql.NullString{String: "recon", Valid: true}}
	failedCoding := database.Subtask{Status: database.SubtaskStatusFailed, Type: sql.NullString{String: "coding", Valid: true}}

	assert.False(t, setupRunsExhausted(nil))
	assert.False(t, setupRunsExhausted([]database.Subtask{finishedSetup}), "one setup may be followed by a second attempt")
	assert.False(t, setupRunsExhausted([]database.Subtask{finishedSetup, finishedRecon}))
	assert.True(t, setupRunsExhausted([]database.Subtask{finishedSetup, failedCoding}), "two setup-like runs exhaust the attempts")
}

func TestSubtaskProgressionRule(t *testing.T) {
	add := func(typ string) tools.SubtaskPatch {
		return tools.SubtaskPatch{Operations: []tools.SubtaskOperation{
			{Op: tools.SubtaskOpAdd, Title: "More setup", Description: "do more", Type: typ},
		}}
	}

	t.Run("blocking refuses a setup-like add", func(t *testing.T) {
		for _, typ := range []string{"setup", "coding", "verification"} {
			got, err := applySubtaskOperations(nil, add(typ), true, 0, subtaskPatchLogger())
			require.NoError(t, err)
			assert.Empty(t, got, "type %q must be refused once a setup has run", typ)
		}
	})

	t.Run("blocking still allows a non-setup add", func(t *testing.T) {
		got, err := applySubtaskOperations(nil, add("recon"), true, 0, subtaskPatchLogger())
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "recon", got[0].Type)
	})

	t.Run("no blocking allows a setup-like add", func(t *testing.T) {
		got, err := applySubtaskOperations(nil, add("setup"), false, 0, subtaskPatchLogger())
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "setup", got[0].Type)
	})

	t.Run("blocking refuses to retype a planned subtask as setup-like", func(t *testing.T) {
		planned := []database.Subtask{{
			ID:    1,
			Title: "Recon",
			Type:  sql.NullString{String: "recon", Valid: true},
		}}
		got, err := applySubtaskOperations(planned, tools.SubtaskPatch{Operations: []tools.SubtaskOperation{
			{Op: tools.SubtaskOpModify, ID: subtaskPatchID(1), Type: "setup"},
		}}, true, 0, subtaskPatchLogger())
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "recon", got[0].Type, "the recon subtask must not become a setup subtask")
	})
}
