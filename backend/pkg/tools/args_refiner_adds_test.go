package tools

import (
	"strings"
	"testing"
)

func TestArgs_SubtaskPatch_RefusesTooManyAdds(t *testing.T) {
	t.Parallel()

	patch := SubtaskPatch{Operations: SubtaskOperations{
		{Op: SubtaskOpAdd, Title: "a", Description: "d", Type: "enumeration"},
		{Op: SubtaskOpAdd, Title: "b", Description: "d", Type: "web-testing"},
		{Op: SubtaskOpAdd, Title: "c", Description: "d", Type: "analysis"},
	}, Message: "m"}
	err := patch.ValidateRefiner()
	if err == nil || !strings.Contains(err.Error(), "new subtasks per refinement round") {
		t.Fatalf("ValidateRefiner() = %v, want an adds-limit refusal", err)
	}

	two := SubtaskPatch{Operations: SubtaskOperations{
		{Op: SubtaskOpAdd, Title: "a", Description: "d", Type: "enumeration"},
		{Op: SubtaskOpAdd, Title: "b", Description: "d", Type: "web-testing"},
	}, Message: "m"}
	if err := two.ValidateRefiner(); err != nil {
		t.Fatalf("ValidateRefiner() with two adds = %v, want nil", err)
	}
}

func TestArgs_SubtaskPatch_CredentialAddCountIgnoresModify(t *testing.T) {
	t.Parallel()

	id := int64(5)
	patch := SubtaskPatch{Operations: SubtaskOperations{
		{Op: SubtaskOpAdd, Title: "Cred", Description: "test default password", Type: "credential-access", Unblocks: "admin panel"},
		{Op: SubtaskOpModify, ID: &id, Title: "Existing", Description: "update", Type: "credential-access", Unblocks: "new hypothesis"},
	}}

	if got := patch.CredentialAddCount(); got != 1 {
		t.Fatalf("CredentialAddCount() = %d, want 1 (a modify is not an addition)", got)
	}
	ops, with, missing := patch.CredentialOperationStats()
	if ops != 2 || with != 2 || missing != 0 {
		t.Fatalf("CredentialOperationStats() = %d/%d/%d, want 2/2/0", ops, with, missing)
	}
}
