package providers

import (
	"testing"

	"pentagi/pkg/database"
	ledgerpkg "pentagi/pkg/ledger"
	"pentagi/pkg/tools"

	"github.com/stretchr/testify/assert"
)

func TestNormalizeSubtaskFingerprint(t *testing.T) {
	t.Parallel()

	assert.Equal(t,
		normalizeSubtaskFingerprint("Enumerate  HTTP\tServices ", "  Run   nmap\non  the target "),
		normalizeSubtaskFingerprint("enumerate http services", "run nmap on the target"),
		"case, whitespace and newlines must not distinguish two hypotheses")
	assert.NotEqual(t,
		normalizeSubtaskFingerprint("Enumerate HTTP services", "run nmap"),
		normalizeSubtaskFingerprint("Enumerate HTTP services", "run ffuf"),
		"a different description is a different hypothesis")
}

func TestFindDuplicateFailedAdd(t *testing.T) {
	t.Parallel()

	const (
		title = "Enumerate HTTP services on target"
		desc  = "Run an nmap service scan against the target and record the open ports."
	)

	failed := database.Subtask{
		ID:          1,
		Status:      database.SubtaskStatusFailed,
		Title:       title,
		Description: desc,
	}
	finished := database.Subtask{
		ID:          2,
		Status:      database.SubtaskStatusFinished,
		Title:       "Extract the user flag",
		Description: "Read user.txt from the target host.",
	}

	addPatch := func(t, d string) tools.SubtaskPatch {
		return tools.SubtaskPatch{Operations: tools.SubtaskOperations{
			{Op: tools.SubtaskOpAdd, Title: t, Description: d},
		}}
	}

	t.Run("same title and description flagged", func(t *testing.T) {
		t.Parallel()
		got, dup := findDuplicateFailedAdd([]database.Subtask{failed}, addPatch("  Enumerate HTTP services on target ", "run an nmap service scan against the target and record the open ports."))
		assert.True(t, dup)
		assert.Equal(t, title, got)
	})

	t.Run("different description allowed", func(t *testing.T) {
		t.Parallel()
		_, dup := findDuplicateFailedAdd([]database.Subtask{failed}, addPatch(title, "Use ffuf for vhost discovery instead."))
		assert.False(t, dup)
	})

	t.Run("finished subtask ignored", func(t *testing.T) {
		t.Parallel()
		_, dup := findDuplicateFailedAdd([]database.Subtask{finished}, addPatch(finished.Title, finished.Description))
		assert.False(t, dup)
	})

	t.Run("short titles ignored", func(t *testing.T) {
		t.Parallel()
		short := database.Subtask{Status: database.SubtaskStatusFailed, Title: "scan", Description: "d"}
		_, dup := findDuplicateFailedAdd([]database.Subtask{short}, addPatch("scan", "d"))
		assert.False(t, dup)
	})

	t.Run("non-add operations ignored", func(t *testing.T) {
		t.Parallel()
		id := int64(1)
		patch := tools.SubtaskPatch{Operations: tools.SubtaskOperations{
			{Op: tools.SubtaskOpModify, ID: &id, Title: title, Description: desc},
			{Op: tools.SubtaskOpRemove, ID: &id},
		}}
		_, dup := findDuplicateFailedAdd([]database.Subtask{failed}, patch)
		assert.False(t, dup)
	})
}

func TestSeedTaskDeadEndsAndFindInFlow(t *testing.T) {
	t.Parallel()

	const (
		title = "Enumerate HTTP services on target"
		desc  = "Run an nmap service scan against the target and record the open ports."
	)

	flow := ledgerpkg.NewFlow(ledgerpkg.FlowConfig{})
	addOp := func(t, d string) tools.SubtaskPatch {
		return tools.SubtaskPatch{Operations: tools.SubtaskOperations{
			{Op: tools.SubtaskOpAdd, Title: t, Description: d},
		}}
	}
	all := []database.Subtask{
		{ID: 1, Status: database.SubtaskStatusFailed, Title: title, Description: desc},
		{ID: 2, Status: database.SubtaskStatusFinished, Title: "Web enumeration", Description: "ffuf vhost scan"},
	}
	seedTaskDeadEnds(flow, 7, all)

	if matched, dup := findDuplicateFailedAddInFlow(flow, 7, addOp(title, desc)); assert.True(t, dup) {
		assert.Equal(t, title, matched)
	}
	_, dup := findDuplicateFailedAddInFlow(flow, 7, addOp("Use ffuf for vhost discovery instead", "a new hypothesis"))
	assert.False(t, dup, "a different hypothesis is not a dead end")

	_, dup = findDuplicateFailedAddInFlow(flow, 8, addOp(title, desc))
	assert.False(t, dup, "the registry is scoped per task")

	var nilFlow *ledgerpkg.Flow
	assert.Nil(t, nilFlow)
	_, dup = findDuplicateFailedAddInFlow(nilFlow, 7, addOp(title, desc))
	assert.False(t, dup, "a nil flow ledger is safe")
}
