package providers

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func fullProgressWatchdog() *progressWatchdog {
	return &progressWatchdog{
		enabled:                true,
		adviserEnabled:         true,
		title:                  "Enumerate the target",
		subtaskType:            "enumeration",
		targets:                []string{"10.129.0.5", "app.example.test"},
		stallCalls:             40,
		repeatLimit:            12,
		budgetFactor:           3,
		budgetSeconds:          600,
		credentialAttackLimit:  12,
		anchor:                 time.Date(2026, 12, 24, 10, 30, 0, 123456789, time.UTC),
		callCap:                500,
		sameToolLimit:          7,
		callsTotal:             111,
		callsSinceContact:      22,
		stallWindows:           3,
		requiredStallWindows:   2,
		nudges:                 1,
		advisories:             2,
		extensions:             1,
		pollingStreak:          4,
		deadEndPending:         true,
		toolCounts:             map[string]int{"terminal": 30, "file": 12, "advice": 1},
		lastPath:               "/work/notes.txt",
		pathRepeats:            5,
		lastToolName:           "terminal",
		sameToolCount:          9,
		lastOutputFingerprint:  "0123456789abcdef",
		lastTriggerCalls:       200,
		lastTriggerPath:        "/work/scan.log",
		lastTriggerRepeats:     6,
		lastTriggerReason:      "local repetition",
		budgetFired:            true,
		contactSeen:            true,
		credentialAttackCount:  5,
		weakProgressRearms:     2,
		weakProgressTotal:      5,
		accessObserved:         true,
		accessAt:               time.Date(2026, 12, 24, 10, 40, 0, 0, time.UTC),
		callsSinceAccess:       17,
		accessFlagSeen:         true,
		accessLoopAdvisorySent: true,
	}
}

func TestProgressObserverState_SnapshotCoversEveryField(t *testing.T) {
	t.Parallel()

	watchdog := fullProgressWatchdog()
	expected := progressObserverState{
		Enabled:                true,
		AdviserEnabled:         true,
		Title:                  "Enumerate the target",
		SubtaskType:            "enumeration",
		Targets:                []string{"10.129.0.5", "app.example.test"},
		StallCalls:             40,
		RepeatLimit:            12,
		BudgetFactor:           3,
		BudgetSeconds:          600,
		CredentialAttackLimit:  12,
		Anchor:                 time.Date(2026, 12, 24, 10, 30, 0, 123456789, time.UTC),
		CallCap:                500,
		SameToolLimit:          7,
		CallsTotal:             111,
		CallsSinceContact:      22,
		StallWindows:           3,
		RequiredStallWindows:   2,
		Nudges:                 1,
		Advisories:             2,
		Extensions:             1,
		PollingStreak:          4,
		DeadEndPending:         true,
		ToolCounts:             map[string]int{"terminal": 30, "file": 12, "advice": 1},
		LastPath:               "/work/notes.txt",
		PathRepeats:            5,
		LastToolName:           "terminal",
		SameToolCount:          9,
		LastOutputFingerprint:  "0123456789abcdef",
		LastTriggerCalls:       200,
		LastTriggerPath:        "/work/scan.log",
		LastTriggerRepeats:     6,
		LastTriggerReason:      "local repetition",
		BudgetFired:            true,
		ContactSeen:            true,
		CredentialAttackCount:  5,
		WeakProgressRearms:     2,
		WeakProgressTotal:      5,
		AccessObserved:         true,
		AccessAt:               time.Date(2026, 12, 24, 10, 40, 0, 0, time.UTC),
		CallsSinceAccess:       17,
		AccessFlagSeen:         true,
		AccessLoopAdvisorySent: true,
	}

	assert.Equal(t, expected, watchdog.snapshotState())
}

func TestProgressObserverState_JSONRoundTripPreservesEveryField(t *testing.T) {
	t.Parallel()

	watchdog := fullProgressWatchdog()
	snapshot := watchdog.snapshotState()

	raw, err := json.Marshal(snapshot)
	require.NoError(t, err)

	var decoded progressObserverState
	require.NoError(t, json.Unmarshal(raw, &decoded))
	assert.Equal(t, snapshot, decoded, "the JSON round trip preserves every field")
	assert.True(t, decoded.Anchor.Equal(snapshot.Anchor), "the anchor instant survives the JSON round trip")
	assert.Equal(t, snapshot.Anchor.Nanosecond(), decoded.Anchor.Nanosecond(), "the anchor nanoseconds survive the JSON round trip")

	restored := newProgressWatchdogFromState(decoded)
	require.NotNil(t, restored)
	assert.Equal(t, snapshot, restored.snapshotState(), "the rebuilt watchdog carries the whole state")

	restoredInPlace := &progressWatchdog{}
	restoredInPlace.restoreState(decoded)
	assert.Equal(t, snapshot, restoredInPlace.snapshotState(), "restoreState replaces every field")
}

func TestProgressObserverState_SnapshotAndRestoreCopyCollections(t *testing.T) {
	t.Parallel()

	watchdog := fullProgressWatchdog()
	snapshot := watchdog.snapshotState()

	snapshot.Targets[0] = "mutated"
	snapshot.ToolCounts["terminal"] = 999
	snapshot.ToolCounts["new_tool"] = 1
	assert.Equal(t, "10.129.0.5", watchdog.targets[0], "mutating the snapshot must not touch the watchdog")
	assert.Equal(t, 30, watchdog.toolCounts["terminal"])
	assert.NotContains(t, watchdog.toolCounts, "new_tool")

	state := watchdog.snapshotState()
	restored := newProgressWatchdogFromState(state)
	require.NotNil(t, restored)
	state.Targets[0] = "changed"
	state.ToolCounts["terminal"] = 888
	assert.Equal(t, "10.129.0.5", restored.targets[0], "mutating the input state must not touch the restored watchdog")
	assert.Equal(t, 30, restored.toolCounts["terminal"])

	restoredSnapshot := restored.snapshotState()
	restored.targets[0] = "changed-on-watchdog"
	restored.toolCounts["terminal"] = 777
	assert.Equal(t, "10.129.0.5", restoredSnapshot.Targets[0], "a snapshot must not alias the live watchdog")
	assert.Equal(t, 30, restoredSnapshot.ToolCounts["terminal"])

	restoredInPlace := &progressWatchdog{}
	restoredInPlace.restoreState(state)
	state.Targets[0] = "after-restore"
	state.ToolCounts["brand_new"] = 4
	assert.Equal(t, "changed", restoredInPlace.targets[0])
	assert.Equal(t, 888, restoredInPlace.toolCounts["terminal"])
	assert.NotContains(t, restoredInPlace.toolCounts, "brand_new", "restoreState copies the map")
}

func TestNewProgressWatchdogFromState_ZeroOrDisabledIsNil(t *testing.T) {
	t.Parallel()

	assert.Nil(t, newProgressWatchdogFromState(progressObserverState{}), "a zero state yields no watchdog")

	disabled := fullProgressWatchdog().snapshotState()
	disabled.Enabled = false
	assert.Nil(t, newProgressWatchdogFromState(disabled), "a disabled state yields no watchdog")

	var nilWatchdog *progressWatchdog
	assert.Equal(t, progressObserverState{}, nilWatchdog.snapshotState())
	assert.NotPanics(t, func() { nilWatchdog.restoreState(disabled) })

	enabled := fullProgressWatchdog().snapshotState()
	watchdog := newProgressWatchdogFromState(enabled)
	require.NotNil(t, watchdog)
	assert.Equal(t, enabled, watchdog.snapshotState())
}

func TestProgressObserverState_JSONRoundTripPreservesNilAndEmptyCollections(t *testing.T) {
	t.Parallel()

	state := progressObserverState{
		Enabled:    true,
		Targets:    []string{},
		ToolCounts: map[string]int{},
	}
	raw, err := json.Marshal(state)
	require.NoError(t, err)

	var decoded progressObserverState
	require.NoError(t, json.Unmarshal(raw, &decoded))
	require.NotNil(t, decoded.Targets, "an empty slice stays empty, not nil")
	assert.Empty(t, decoded.Targets)
	require.NotNil(t, decoded.ToolCounts, "an empty map stays empty, not nil")
	assert.Empty(t, decoded.ToolCounts)

	restored := newProgressWatchdogFromState(decoded)
	require.NotNil(t, restored)
	require.NotNil(t, restored.targets)
	require.NotNil(t, restored.toolCounts)

	nilState := progressObserverState{Enabled: true}
	raw, err = json.Marshal(nilState)
	require.NoError(t, err)
	decoded = progressObserverState{}
	require.NoError(t, json.Unmarshal(raw, &decoded))
	assert.Nil(t, decoded.Targets)
	assert.Nil(t, decoded.ToolCounts)

	restored = newProgressWatchdogFromState(decoded)
	require.NotNil(t, restored)
	assert.Nil(t, restored.targets)
	assert.Nil(t, restored.toolCounts)
}
