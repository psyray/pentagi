package providers

import (
	"strings"
	"unicode/utf8"

	"pentagi/pkg/database"
	"pentagi/pkg/tools"
)

// minDuplicateFailedTitleRunes avoids matching titles short enough to collide
// across unrelated subtasks.
const minDuplicateFailedTitleRunes = 8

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
