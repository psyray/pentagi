package tools

import (
	"strings"
	"testing"
)

func TestArgs_SubtaskPatch_CredentialOperationStats(t *testing.T) {
	t.Parallel()

	id := func(v int64) *int64 { return &v }
	tests := []struct {
		name             string
		patch            SubtaskPatch
		wantOps          int
		wantWithUnblocks int
		wantMissing      int
	}{
		{
			name:  "an empty patch counts nothing",
			patch: SubtaskPatch{},
		},
		{
			name: "non-credential operations are ignored",
			patch: SubtaskPatch{Operations: SubtaskOperations{
				{Op: SubtaskOpAdd, Title: "Scan ports", Description: "map the surface", Type: "enumeration"},
				{Op: SubtaskOpModify, ID: id(3), Title: "Scan again"},
			}},
		},
		{
			name: "a credential-access add with unblocks counts as present",
			patch: SubtaskPatch{Operations: SubtaskOperations{
				{Op: SubtaskOpAdd, Title: "Crack", Description: "recover the password", Type: "credential-access", Unblocks: "root via SSH"},
			}},
			wantOps: 1, wantWithUnblocks: 1,
		},
		{
			name: "a credential-access add without unblocks counts as missing",
			patch: SubtaskPatch{Operations: SubtaskOperations{
				{Op: SubtaskOpAdd, Title: "Crack", Description: "recover the password", Type: "credential-access"},
			}},
			wantOps: 1, wantMissing: 1,
		},
		{
			name: "a cracking keyword without unblocks counts as missing",
			patch: SubtaskPatch{Operations: SubtaskOperations{
				{Op: SubtaskOpAdd, Title: "Run hashcat", Description: "attack the NTLM hash"},
			}},
			wantOps: 1, wantMissing: 1,
		},
		{
			name: "the none sentinel counts as missing",
			patch: SubtaskPatch{Operations: SubtaskOperations{
				{Op: SubtaskOpAdd, Title: "Crack", Description: "hashcat attack", Type: "credential-access", Unblocks: SubtaskMetadataNone},
			}},
			wantOps: 1, wantMissing: 1,
		},
		{
			name: "a modify stating unblocks counts as present",
			patch: SubtaskPatch{Operations: SubtaskOperations{
				{Op: SubtaskOpModify, ID: id(7), Type: "credential-access", Unblocks: "lateral movement to host B"},
			}},
			wantOps: 1, wantWithUnblocks: 1,
		},
		{
			name: "remove and reorder operations are ignored",
			patch: SubtaskPatch{Operations: SubtaskOperations{
				{Op: SubtaskOpRemove, ID: id(1), Title: "hashcat"},
				{Op: SubtaskOpReorder, ID: id(2), Title: "john"},
			}},
		},
		{
			name: "a mixed patch counts present and missing separately",
			patch: SubtaskPatch{Operations: SubtaskOperations{
				{Op: SubtaskOpAdd, Title: "Crack", Description: "recover the password", Type: "credential-access", Unblocks: "root via SSH"},
				{Op: SubtaskOpAdd, Title: "Spray", Description: "hydra against SSH", Type: "credential-access"},
			}},
			wantOps: 2, wantWithUnblocks: 1, wantMissing: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ops, withUnblocks, missing := tt.patch.CredentialOperationStats()
			if ops != tt.wantOps || withUnblocks != tt.wantWithUnblocks || missing != tt.wantMissing {
				t.Fatalf("CredentialOperationStats() = (%d, %d, %d), want (%d, %d, %d)",
					ops, withUnblocks, missing, tt.wantOps, tt.wantWithUnblocks, tt.wantMissing)
			}
		})
	}
}

func TestArgs_SubtaskPatch_RefinerRequiresUnblocksForCredentialAndCracking(t *testing.T) {
	t.Parallel()

	add := func(op SubtaskOperation) SubtaskPatch {
		return SubtaskPatch{Operations: SubtaskOperations{op}, Message: "m"}
	}

	tests := []struct {
		name     string
		patch    SubtaskPatch
		wantErr  bool
		wantPart string
		wantOpen bool
	}{
		{
			name:     "credential-access add without unblocks is refused",
			patch:    add(SubtaskOperation{Op: SubtaskOpAdd, Title: "Crack the hash", Description: "recover the password", Type: "credential-access"}),
			wantErr:  true,
			wantPart: "unblocks",
			wantOpen: true,
		},
		{
			name:    "credential-access add with unblocks is accepted",
			patch:   add(SubtaskOperation{Op: SubtaskOpAdd, Title: "Crack the hash", Description: "recover the password", Type: "credential-access", Unblocks: "root access via SSH"}),
			wantErr: false,
		},
		{
			name:     "cracking keyword add without unblocks is refused",
			patch:    add(SubtaskOperation{Op: SubtaskOpAdd, Title: "Run hashcat", Description: "attack the NTLM hash"}),
			wantErr:  true,
			wantPart: "unblocks",
			wantOpen: true,
		},
		{
			name:    "john keyword add without unblocks is refused",
			patch:   add(SubtaskOperation{Op: SubtaskOpAdd, Title: "John the Ripper", Description: "crack the NTLM hash"}),
			wantErr: true,
		},
		{
			name:    "non-credential add is unaffected",
			patch:   add(SubtaskOperation{Op: SubtaskOpAdd, Title: "Scan ports", Description: "map the surface", Type: "enumeration"}),
			wantErr: false,
		},
		{
			name:     "modify setting type credential-access without unblocks is refused",
			patch:    add(SubtaskOperation{Op: SubtaskOpModify, ID: func() *int64 { v := int64(7); return &v }(), Type: "credential-access"}),
			wantErr:  true,
			wantPart: "unblocks",
			wantOpen: true,
		},
		{
			name:     "unblocks none sentinel is treated as missing",
			patch:    add(SubtaskOperation{Op: SubtaskOpAdd, Title: "Crack", Description: "hashcat attack", Type: "credential-access", Unblocks: SubtaskMetadataNone}),
			wantErr:  true,
			wantPart: "unblocks",
			wantOpen: true,
		},
		{
			name:    "modify that only sets unblocks is accepted",
			patch:   add(SubtaskOperation{Op: SubtaskOpModify, ID: func() *int64 { v := int64(7); return &v }(), Unblocks: "lateral movement to host B"}),
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := tt.patch.ValidateRefiner()
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ValidateRefiner() = nil, want refusal")
				}
				if tt.wantPart != "" && !strings.Contains(err.Error(), tt.wantPart) {
					t.Fatalf("ValidateRefiner() = %v, want mention of %q", err, tt.wantPart)
				}
			} else if err != nil {
				t.Fatalf("ValidateRefiner() = %v, want nil", err)
			}
			if tt.wantOpen {
				if verr := tt.patch.Validate(); verr != nil {
					t.Fatalf("Validate() must stay open for non-refiner patches: %v", verr)
				}
			}
		})
	}
}
