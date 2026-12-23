package tools

import (
	"strings"
	"testing"
)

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
