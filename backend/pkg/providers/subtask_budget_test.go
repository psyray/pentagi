package providers

import (
	"testing"
	"time"
)

func TestSubtaskBudgetWindow(t *testing.T) {
	cases := []struct {
		name     string
		budget   int
		factor   int
		expected time.Duration
	}{
		{"no budget", 0, 2, 0},
		{"negative budget", -5, 2, 0},
		{"default factor when zero", 300, 0, 900 * time.Second},
		{"factor two", 300, 2, 600 * time.Second},
		{"factor one", 300, 1, 300 * time.Second},
		{"factor three", 900, 3, 2700 * time.Second},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := subtaskBudgetWindow(c.budget, c.factor)
			if got != c.expected {
				t.Fatalf("subtaskBudgetWindow(%d, %d) = %v, want %v", c.budget, c.factor, got, c.expected)
			}
		})
	}
}

func TestSubtaskBudgetFactorForType(t *testing.T) {
	if got := subtaskBudgetFactorForType(3, "coding"); got != 1 {
		t.Fatalf("coding factor = %d, want 1", got)
	}
	if got := subtaskBudgetFactorForType(3, "Coding"); got != 1 {
		t.Fatalf("coding factor (case) = %d, want 1", got)
	}
	if got := subtaskBudgetFactorForType(3, "enumeration"); got != 3 {
		t.Fatalf("enumeration factor = %d, want 3", got)
	}
	if got := subtaskBudgetFactorForType(3, ""); got != 3 {
		t.Fatalf("empty-type factor = %d, want 3", got)
	}
}

func TestSubtaskBudgetTypeAllowed(t *testing.T) {
	cases := []struct {
		name    string
		types   string
		subtask string
		want    bool
	}{
		{"empty list is fail-safe", "", "setup", false},
		{"star allows all", "*", "exploitation", true},
		{"default list allows setup", "setup,coding", "setup", true},
		{"default list allows coding", "setup,coding", "coding", true},
		{"default list rejects recon", "setup,coding", "recon", false},
		{"default list rejects exploitation", "setup,coding", "exploitation", false},
		{"case insensitive", "Setup, Coding", "SETUP", true},
		{"spaces are trimmed", " setup , coding ", "coding", true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := subtaskBudgetTypeAllowed(c.types, c.subtask); got != c.want {
				t.Fatalf("subtaskBudgetTypeAllowed(%q, %q) = %v, want %v", c.types, c.subtask, got, c.want)
			}
		})
	}
}
