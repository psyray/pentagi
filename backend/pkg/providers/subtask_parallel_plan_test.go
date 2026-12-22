package providers

import (
	"database/sql"
	"testing"

	"pentagi/pkg/database"
	"pentagi/pkg/tools"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSubtaskParallelPlan_AddAndModifyDependenciesAndGroups(t *testing.T) {
	planned := []database.Subtask{{
		ID:    1,
		Title: "Recon",
		Type:  sql.NullString{String: "recon", Valid: true},
	}}
	patch := tools.SubtaskPatch{Operations: []tools.SubtaskOperation{
		{
			Op: tools.SubtaskOpAdd, AfterID: subtaskPatchID(1), Title: "Enum", Description: "enumerate hosts",
			Type: "enumeration", DependsOn: []int64{1}, ParallelGroup: "recon-hosts",
		},
		{
			Op: tools.SubtaskOpModify, ID: subtaskPatchID(1),
			ParallelGroup: "recon-hosts", DependsOn: []int64{},
		},
	}}

	got, err := applySubtaskOperations(planned, patch, false, 0, subtaskPatchLogger())
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, []int64{1}, got[1].DependsOn)
	assert.Equal(t, "recon-hosts", got[1].ParallelGroup)
	assert.Equal(t, []int64{}, got[0].DependsOn)
	assert.Equal(t, "recon-hosts", got[0].ParallelGroup)

	cleared, err := applySubtaskOperations(planned, tools.SubtaskPatch{Operations: []tools.SubtaskOperation{{
		Op: tools.SubtaskOpModify, ID: subtaskPatchID(1), ParallelGroup: tools.SubtaskMetadataNone,
	}}}, false, 0, subtaskPatchLogger())
	require.NoError(t, err)
	require.Len(t, cleared, 1)
	assert.Empty(t, cleared[0].ParallelGroup)
}
