package tools

import (
	"strings"
	"testing"
)

func TestArgs_SubtaskPatch_RefusesSeveralCredentialAdds(t *testing.T) {
	t.Parallel()

	twoCredentialTypes := SubtaskPatch{Operations: SubtaskOperations{
		{Op: SubtaskOpAdd, Title: "Crack admin hash", Description: "recover the password", Type: "credential-access", Unblocks: "root via SSH"},
		{Op: SubtaskOpAdd, Title: "Spray SSH", Description: "hydra against SSH", Type: "credential-access", Unblocks: "lateral movement to host B"},
	}, Message: "m"}
	if err := twoCredentialTypes.ValidateRefiner(); err == nil || !strings.Contains(err.Error(), "credential-access/cracking subtasks") {
		t.Fatalf("ValidateRefiner() = %v, want a credential-access/cracking refusal", err)
	}

	twoCrackingTitles := SubtaskPatch{Operations: SubtaskOperations{
		{Op: SubtaskOpAdd, Title: "Run hashcat on NTLM", Description: "attack the captured hash", Unblocks: "root via SSH"},
		{Op: SubtaskOpAdd, Title: "Run john on the hash", Description: "crack the hash", Unblocks: "lateral movement"},
	}, Message: "m"}
	if err := twoCrackingTitles.ValidateRefiner(); err == nil || !strings.Contains(err.Error(), "credential-access/cracking subtasks") {
		t.Fatalf("ValidateRefiner() = %v, want a credential-access/cracking refusal for cracking titles", err)
	}

	oneCredential := SubtaskPatch{Operations: SubtaskOperations{
		{Op: SubtaskOpAdd, Title: "Crack admin hash", Description: "recover the password", Type: "credential-access", Unblocks: "root via SSH"},
		{Op: SubtaskOpAdd, Title: "Crawl the web app", Description: "map the web surface", Type: "enumeration"},
	}, Message: "m"}
	if err := oneCredential.ValidateRefiner(); err != nil {
		t.Fatalf("ValidateRefiner() = %v, want a single credential add plus enumeration allowed", err)
	}
}
