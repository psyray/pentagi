package providers

import (
	"strings"
	"unicode/utf8"

	"pentagi/pkg/database"
	ledgerpkg "pentagi/pkg/ledger"
	"pentagi/pkg/tools"
)

// seedTaskDeadEnds loads a task's failed subtasks into the flow ledger so the
// refiner can detect a re-added hypothesis without re-reading the database on
// every patch.
func seedTaskDeadEnds(flow *ledgerpkg.Flow, taskID int64, all []database.Subtask) {
	if flow == nil {
		return
	}

	entries := make([]ledgerpkg.DeadEndEntry, 0, len(all))
	for _, s := range all {
		if s.Status != database.SubtaskStatusFailed {
			continue
		}
		entries = append(entries, ledgerpkg.DeadEndEntry{Title: s.Title, Description: s.Description})
		if strings.EqualFold(strings.TrimSpace(s.Type.String), "credential-access") &&
			strings.TrimSpace(s.Unblocks.String) != "" {
			entries = append(entries, ledgerpkg.DeadEndEntry{
				Title:       credentialUnblocksDeadEndTitle(s.Unblocks.String),
				Description: "credential-access unblocks already tried",
			})
		}
	}

	flow.SeedDeadEnds(taskID, entries)
}

// findDuplicateFailedAddInFlow reports whether the patch adds a subtask whose
// normalized title and description match a dead end already recorded for the
// task. It returns the stored title for the refusal message.
func findDuplicateFailedAddInFlow(flow *ledgerpkg.Flow, taskID int64, patch tools.SubtaskPatch) (string, bool) {
	if flow == nil {
		return "", false
	}

	for _, op := range patch.Operations {
		if op.Op != tools.SubtaskOpAdd {
			continue
		}
		if title, ok := flow.FindDeadEnd(taskID, op.Title, op.Description); ok {
			return title, true
		}
	}

	return "", false
}

// minDuplicateFailedTitleRunes avoids matching titles short enough to collide
// across unrelated subtasks.
const minDuplicateFailedTitleRunes = 8

// credentialUnblocksDeadEndTitle builds the dead-end title used to remember a
// credential hypothesis: the unblocks value names the blocked track the past
// credential-access subtask meant to unlock.
func credentialUnblocksDeadEndTitle(unblocks string) string {
	return "credential unblocks: " + normalizeSubtaskText(unblocks)
}

// findRepeatedCredentialUnblocks reports whether the patch adds a
// credential-access/cracking subtask whose unblocks repeats the unblocks of a
// credential-access subtask that already failed. It returns the trimmed
// unblocks value for the refusal message.
func findRepeatedCredentialUnblocks(flow *ledgerpkg.Flow, taskID int64, patch tools.SubtaskPatch) (string, bool) {
	if flow == nil {
		return "", false
	}

	for _, op := range patch.Operations {
		if op.Op != tools.SubtaskOpAdd || !op.IsCredentialAccessOp() || !op.StatesUnblocks() {
			continue
		}
		if _, ok := flow.FindDeadEnd(taskID, credentialUnblocksDeadEndTitle(op.Unblocks), "credential-access unblocks already tried"); ok {
			return strings.TrimSpace(op.Unblocks), true
		}
	}

	return "", false
}

func normalizeSubtaskText(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

// normalizeSubtaskFingerprint lowercases, trims and collapses whitespace so two
// spellings of the same hypothesis compare equal.
func normalizeSubtaskFingerprint(title, description string) string {
	return normalizeSubtaskText(title) + "\n" + normalizeSubtaskText(description)
}

// findDuplicateFailedAdd reports whether the patch adds a subtask whose
// normalized title and description both match a subtask that already failed in
// the task (same hypothesis). It returns the existing title for the refusal
// message. Only add operations are considered, modify/remove/reorder are
// ignored.
func findDuplicateFailedAdd(all []database.Subtask, patch tools.SubtaskPatch) (string, bool) {
	if len(all) == 0 {
		return "", false
	}

	failed := make(map[string]string, len(all))
	for _, s := range all {
		if s.Status != database.SubtaskStatusFailed {
			continue
		}
		if utf8.RuneCountInString(strings.TrimSpace(s.Title)) < minDuplicateFailedTitleRunes {
			continue
		}
		failed[normalizeSubtaskFingerprint(s.Title, s.Description)] = s.Title
	}
	if len(failed) == 0 {
		return "", false
	}

	for _, op := range patch.Operations {
		if op.Op != tools.SubtaskOpAdd {
			continue
		}
		if utf8.RuneCountInString(strings.TrimSpace(op.Title)) < minDuplicateFailedTitleRunes {
			continue
		}
		if title, ok := failed[normalizeSubtaskFingerprint(op.Title, op.Description)]; ok {
			return title, true
		}
	}

	return "", false
}
