package providers

import (
	"sort"
	"time"
)

// progressObserverState is the JSON-serializable snapshot of a watchdog. It
// carries every field of progressWatchdog so a persisted observer can be
// restored across chains without losing counters, flags, maps or the budget
// anchor.
type progressObserverState struct {
	Enabled               bool           `json:"enabled"`
	AdviserEnabled        bool           `json:"adviser_enabled"`
	Title                 string         `json:"title"`
	SubtaskType           string         `json:"subtask_type"`
	Targets               []string       `json:"targets"`
	StallCalls            int            `json:"stall_calls"`
	RepeatLimit           int            `json:"repeat_limit"`
	BudgetFactor          int            `json:"budget_factor"`
	CredentialAttackLimit int            `json:"credential_attack_limit"`
	BudgetSeconds         int            `json:"budget_seconds"`
	Anchor                time.Time      `json:"anchor"`
	CallCap               int            `json:"call_cap"`
	SameToolLimit         int            `json:"same_tool_limit"`
	CallsTotal            int            `json:"calls_total"`
	CallsSinceContact     int            `json:"calls_since_contact"`
	StallWindows          int            `json:"stall_windows"`
	RequiredStallWindows  int            `json:"required_stall_windows"`
	Nudges                int            `json:"nudges"`
	Advisories            int            `json:"advisories"`
	Extensions            int            `json:"extensions"`
	PollingStreak         int            `json:"polling_streak"`
	CrackingPollCount     int            `json:"cracking_poll_count"`
	CrackingPollStage     int            `json:"cracking_poll_stage"`
	DeadEndPending        bool           `json:"dead_end_pending"`
	DeadEndSealed         bool           `json:"dead_end_sealed"`
	ToolCounts            map[string]int `json:"tool_counts"`
	LastPath              string         `json:"last_path"`
	PathRepeats           int            `json:"path_repeats"`
	LastToolName          string         `json:"last_tool_name"`
	SameToolCount         int            `json:"same_tool_count"`
	LastOutputFingerprint string         `json:"last_output_fingerprint"`
	LastTriggerCalls      int            `json:"last_trigger_calls"`
	LastTriggerPath       string         `json:"last_trigger_path"`
	LastTriggerRepeats    int            `json:"last_trigger_repeats"`
	LastTriggerReason     string         `json:"last_trigger_reason"`
	BudgetFired           bool           `json:"budget_fired"`
	ContactSeen           bool           `json:"contact_seen"`
	CredentialAttackCount int            `json:"credential_attack_count"`

	CallsSinceEvidence      int      `json:"calls_since_evidence"`
	EvidenceTotal           int      `json:"evidence_total"`
	EvidenceSinceTrigger    bool     `json:"evidence_since_trigger"`
	TriggerHadEvidence      bool     `json:"trigger_had_evidence"`
	LastEvidenceFingerprint string   `json:"last_evidence_fingerprint"`
	SeenFacts               []string `json:"seen_facts,omitempty"`
	EvidenceNudgeCalls      int      `json:"evidence_nudge_calls,omitempty"`
	EvidenceAdvisoryCalls   int      `json:"evidence_advisory_calls,omitempty"`
	EvidenceDeadEndCalls    int      `json:"evidence_dead_end_calls,omitempty"`
	CapabilityHintPending   bool     `json:"capability_hint_pending,omitempty"`
	CapabilityHintSent      bool     `json:"capability_hint_sent,omitempty"`

	WeakProgressRearms     int       `json:"weak_progress_rearms,omitempty"`
	WeakProgressTotal      int       `json:"weak_progress_total,omitempty"`
	AccessObserved         bool      `json:"access_observed,omitempty"`
	AccessAt               time.Time `json:"access_at,omitempty"`
	CallsSinceAccess       int       `json:"calls_since_access,omitempty"`
	AccessFlagSeen         bool      `json:"access_flag_seen,omitempty"`
	AccessLoopAdvisorySent bool      `json:"access_loop_advisory_sent,omitempty"`
}

// snapshotState captures a deep copy of the watchdog. A nil watchdog yields a
// zero state. The returned maps and slices are copies, so mutating the snapshot
// cannot alter the live watchdog.
func (w *progressWatchdog) snapshotState() progressObserverState {
	if w == nil {
		return progressObserverState{}
	}

	return progressObserverState{
		Enabled:                 w.enabled,
		AdviserEnabled:          w.adviserEnabled,
		Title:                   w.title,
		SubtaskType:             w.subtaskType,
		Targets:                 cloneProgressTargets(w.targets),
		StallCalls:              w.stallCalls,
		RepeatLimit:             w.repeatLimit,
		BudgetFactor:            w.budgetFactor,
		CredentialAttackLimit:   w.credentialAttackLimit,
		BudgetSeconds:           w.budgetSeconds,
		Anchor:                  w.anchor,
		CallCap:                 w.callCap,
		SameToolLimit:           w.sameToolLimit,
		CallsTotal:              w.callsTotal,
		CallsSinceContact:       w.callsSinceContact,
		StallWindows:            w.stallWindows,
		RequiredStallWindows:    w.requiredStallWindows,
		Nudges:                  w.nudges,
		Advisories:              w.advisories,
		Extensions:              w.extensions,
		PollingStreak:           w.pollingStreak,
		CrackingPollCount:       w.crackingPollCount,
		CrackingPollStage:       w.crackingPollStage,
		DeadEndPending:          w.deadEndPending,
		DeadEndSealed:           w.deadEndSealed,
		ToolCounts:              cloneProgressToolCounts(w.toolCounts),
		LastPath:                w.lastPath,
		PathRepeats:             w.pathRepeats,
		LastToolName:            w.lastToolName,
		SameToolCount:           w.sameToolCount,
		LastOutputFingerprint:   w.lastOutputFingerprint,
		LastTriggerCalls:        w.lastTriggerCalls,
		LastTriggerPath:         w.lastTriggerPath,
		LastTriggerRepeats:      w.lastTriggerRepeats,
		LastTriggerReason:       w.lastTriggerReason,
		BudgetFired:             w.budgetFired,
		ContactSeen:             w.contactSeen,
		CredentialAttackCount:   w.credentialAttackCount,
		CallsSinceEvidence:      w.callsSinceEvidence,
		EvidenceTotal:           w.evidenceTotal,
		EvidenceSinceTrigger:    w.evidenceSinceTrigger,
		TriggerHadEvidence:      w.triggerHadEvidence,
		LastEvidenceFingerprint: w.lastEvidenceFingerprint,
		SeenFacts:               cloneProgressFacts(w.seenFacts),
		EvidenceNudgeCalls:      w.evidenceNudgeCalls,
		EvidenceAdvisoryCalls:   w.evidenceAdvisoryCalls,
		EvidenceDeadEndCalls:    w.evidenceDeadEndCalls,
		CapabilityHintPending:   w.capabilityHintPending,
		CapabilityHintSent:      w.capabilityHintSent,
		WeakProgressRearms:      w.weakProgressRearms,
		WeakProgressTotal:       w.weakProgressTotal,
		AccessObserved:          w.accessObserved,
		AccessAt:                w.accessAt,
		CallsSinceAccess:        w.callsSinceAccess,
		AccessFlagSeen:          w.accessFlagSeen,
		AccessLoopAdvisorySent:  w.accessLoopAdvisorySent,
	}
}

// restoreState replaces every field of the watchdog with a deep copy of the
// state. A nil watchdog is a no-op. The maps and slices are copied so neither
// side shares storage with the input.
func (w *progressWatchdog) restoreState(state progressObserverState) {
	if w == nil {
		return
	}

	w.enabled = state.Enabled
	w.adviserEnabled = state.AdviserEnabled
	w.title = state.Title
	w.subtaskType = state.SubtaskType
	w.targets = cloneProgressTargets(state.Targets)
	w.stallCalls = state.StallCalls
	w.repeatLimit = state.RepeatLimit
	w.budgetFactor = state.BudgetFactor
	w.credentialAttackLimit = state.CredentialAttackLimit
	w.budgetSeconds = state.BudgetSeconds
	w.anchor = state.Anchor
	w.callCap = state.CallCap
	w.sameToolLimit = state.SameToolLimit
	w.callsTotal = state.CallsTotal
	w.callsSinceContact = state.CallsSinceContact
	w.stallWindows = state.StallWindows
	w.requiredStallWindows = state.RequiredStallWindows
	w.nudges = state.Nudges
	w.advisories = state.Advisories
	w.extensions = state.Extensions
	w.pollingStreak = state.PollingStreak
	w.crackingPollCount = state.CrackingPollCount
	w.crackingPollStage = state.CrackingPollStage
	w.deadEndPending = state.DeadEndPending
	w.deadEndSealed = state.DeadEndSealed
	w.toolCounts = cloneProgressToolCounts(state.ToolCounts)
	w.lastPath = state.LastPath
	w.pathRepeats = state.PathRepeats
	w.lastToolName = state.LastToolName
	w.sameToolCount = state.SameToolCount
	w.lastOutputFingerprint = state.LastOutputFingerprint
	w.lastTriggerCalls = state.LastTriggerCalls
	w.lastTriggerPath = state.LastTriggerPath
	w.lastTriggerRepeats = state.LastTriggerRepeats
	w.lastTriggerReason = state.LastTriggerReason
	w.budgetFired = state.BudgetFired
	w.contactSeen = state.ContactSeen
	w.credentialAttackCount = state.CredentialAttackCount
	w.callsSinceEvidence = state.CallsSinceEvidence
	w.evidenceTotal = state.EvidenceTotal
	w.evidenceSinceTrigger = state.EvidenceSinceTrigger
	w.triggerHadEvidence = state.TriggerHadEvidence
	w.lastEvidenceFingerprint = state.LastEvidenceFingerprint
	w.seenFacts = cloneProgressFactsSlice(state.SeenFacts)
	w.evidenceNudgeCalls = state.EvidenceNudgeCalls
	w.evidenceAdvisoryCalls = state.EvidenceAdvisoryCalls
	w.evidenceDeadEndCalls = state.EvidenceDeadEndCalls
	w.capabilityHintPending = state.CapabilityHintPending
	w.capabilityHintSent = state.CapabilityHintSent
	w.weakProgressRearms = state.WeakProgressRearms
	w.weakProgressTotal = state.WeakProgressTotal
	w.accessObserved = state.AccessObserved
	w.accessAt = state.AccessAt
	w.callsSinceAccess = state.CallsSinceAccess
	w.accessFlagSeen = state.AccessFlagSeen
	w.accessLoopAdvisorySent = state.AccessLoopAdvisorySent
}

// newProgressWatchdogFromState rebuilds a watchdog from a persisted snapshot.
// A zero or disabled state returns nil: no observer is created for a state that
// would not watch anything. When Enabled is true the watchdog is fully restored
// from a deep copy of the state.
func newProgressWatchdogFromState(state progressObserverState) *progressWatchdog {
	if !state.Enabled {
		return nil
	}

	watchdog := &progressWatchdog{}
	watchdog.restoreState(state)

	return watchdog
}

func cloneProgressTargets(targets []string) []string {
	if targets == nil {
		return nil
	}

	out := make([]string, len(targets))
	copy(out, targets)

	return out
}

func cloneProgressToolCounts(counts map[string]int) map[string]int {
	if counts == nil {
		return nil
	}

	out := make(map[string]int, len(counts))
	for name, count := range counts {
		out[name] = count
	}

	return out
}

// cloneProgressFacts flattens the seen-facts set into a sorted slice so the
// snapshot is deterministic and independent of the live map.
func cloneProgressFacts(facts map[string]struct{}) []string {
	if len(facts) == 0 {
		return nil
	}
	out := make([]string, 0, len(facts))
	for fact := range facts {
		out = append(out, fact)
	}
	sort.Strings(out)

	return out
}

// cloneProgressFactsSlice rebuilds the seen-facts set from a snapshot slice.
func cloneProgressFactsSlice(facts []string) map[string]struct{} {
	if len(facts) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(facts))
	for _, fact := range facts {
		out[fact] = struct{}{}
	}

	return out
}
