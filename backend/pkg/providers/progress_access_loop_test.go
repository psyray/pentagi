package providers

import (
	"encoding/json"
	"testing"
	"time"

	"pentagi/pkg/tools"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProgressWatchdog_AccessWithoutFlagRecapAdvisory(t *testing.T) {
	t.Parallel()

	w := testWatchdog()
	w.stallCalls = 1000
	w.repeatLimit = 1000

	// A new shell identity fact is an access marker.
	require.True(t, w.observeEvidence(subtaskProgressSignal{
		Kind:         progressSignalKindOutput,
		Tool:         tools.TerminalToolName,
		TargetFacing: true,
	}, "uid=0(root) gid=0(root)"))
	require.True(t, w.accessObserved, "a new uid fact is an access")
	assert.False(t, w.accessAt.IsZero())
	assert.Equal(t, 0, w.callsSinceAccess)

	// 60 evidence-free calls without an objective proof reach the recap advisory.
	actions := make([]watchdogAction, 0, 60)
	for i := 0; i < 60; i++ {
		actions = append(actions, w.observe(tools.TerminalToolName, localCallArgs(i), w.anchor.Add(time.Duration(i)*time.Second)))
	}
	require.Equal(t, watchdogAdvisory, actions[len(actions)-1], "the 60th call fires the access recap advisory")
	assert.Equal(t, "access_without_flag", w.lastTriggerReason)
	assert.Equal(t, 1, w.advisories)
	assert.True(t, w.accessLoopAdvisorySent)
	assert.Equal(t, watchdogAccessLoopCalls, w.lastTriggerCalls)

	// The recap advisory fires once: further calls do not raise it again.
	for i := 0; i < 5; i++ {
		require.Equal(t, watchdogContinue,
			w.observe(tools.TerminalToolName, localCallArgs(200+i), w.anchor.Add(time.Duration(200+i)*time.Second)))
	}
	assert.Equal(t, 1, w.advisories)
}

func TestProgressWatchdog_AccessWithoutFlagSuppressedByFlagFact(t *testing.T) {
	t.Parallel()

	w := testWatchdog()
	w.stallCalls = 1000
	w.repeatLimit = 1000

	require.True(t, w.observeEvidence(subtaskProgressSignal{
		Kind:         progressSignalKindOutput,
		Tool:         tools.TerminalToolName,
		TargetFacing: true,
	}, "uid=1000(alpine) gid=1000(alpine)"))
	require.True(t, w.accessObserved)

	for i := 0; i < 40; i++ {
		w.observe(tools.TerminalToolName, localCallArgs(i), w.anchor.Add(time.Duration(i)*time.Second))
	}
	assert.Equal(t, 40, w.callsSinceAccess)

	// A flag fact is an objective proof: it clears the access loop counter and
	// suppresses the recap advisory.
	require.True(t, w.observeEvidence(subtaskProgressSignal{
		Kind:         progressSignalKindOutput,
		Tool:         tools.TerminalToolName,
		TargetFacing: true,
	}, "user flag HTB{abc123def456}"))
	assert.True(t, w.accessFlagSeen)
	assert.Equal(t, 0, w.callsSinceAccess)

	for i := 0; i < 80; i++ {
		w.observe(tools.TerminalToolName, localCallArgs(100+i), w.anchor.Add(time.Duration(100+i)*time.Second))
		require.NotEqual(t, "access_without_flag", w.lastTriggerReason, "call %d must not raise the access recap", i)
	}
	assert.False(t, w.accessLoopAdvisorySent, "a flag proof suppresses the access recap advisory")
}

func TestProgressWatchdog_AccessWithoutFlagFlagEvidenceClass(t *testing.T) {
	t.Parallel()

	w := testWatchdog()
	// A credential class marks access; a flag evidence class marks proof.
	require.True(t, w.observeEvidence(subtaskProgressSignal{Kind: progressSignalKindCredential, Class: "credential-evidence", Fingerprint: "c-1"}, ""))
	assert.True(t, w.accessObserved)
	require.True(t, w.observeEvidence(subtaskProgressSignal{Kind: progressSignalKindEvidence, Class: "user-flag", Fingerprint: "f-1"}, ""))
	assert.True(t, w.accessFlagSeen)
	assert.Equal(t, 0, w.callsSinceAccess)
}

func TestProgressWatchdog_AccessWithoutFlagTimeBranch(t *testing.T) {
	t.Parallel()

	w := testWatchdog()
	w.stallCalls = 1000
	w.repeatLimit = 1000
	w.accessObserved = true
	w.accessAt = time.Now().Add(-21 * time.Minute)
	w.accessFlagSeen = false

	action := w.observe(tools.TerminalToolName, localCallArgs(0), time.Now())
	require.Equal(t, watchdogAdvisory, action)
	assert.Equal(t, "access_without_flag", w.lastTriggerReason)
	assert.Equal(t, 1, w.advisories)
	assert.Equal(t, 1, w.callsSinceAccess)
	assert.True(t, w.accessLoopAdvisorySent)
}

func TestProgressWatchdog_AccessWithoutFlagRespectsAdvisoryBudget(t *testing.T) {
	t.Parallel()

	w := testWatchdog()
	w.stallCalls = 1000
	w.repeatLimit = 1000
	w.accessObserved = true
	w.accessAt = time.Now().Add(-21 * time.Minute)
	w.advisories = watchdogMaxAdvisories

	action := w.observe(tools.TerminalToolName, localCallArgs(0), time.Now())
	assert.Equal(t, watchdogContinue, action, "no advisory past the advisory budget")
	assert.False(t, w.accessLoopAdvisorySent)
	assert.Equal(t, watchdogMaxAdvisories, w.advisories)
}

func TestProgressWatchdog_WeakProgressDoesNotSetAccessObserved(t *testing.T) {
	t.Parallel()

	w := testWatchdog()
	args := json.RawMessage(`{"input":"export DISPLAY=:99; xdotool key Return; scrot -o /work/results/s2.png; tesseract /work/results/s2.png stdout"}`)
	signal, ok := toolProgressSignal(tools.TerminalToolName, args, "Sign in\nKioskUser0")
	require.True(t, ok)
	require.True(t, w.observeEvidence(signal, "Sign in\nKioskUser0"))
	assert.False(t, w.accessObserved, "a weak interactive signal is not an access")
	assert.Equal(t, 0, w.callsSinceAccess)
}

func TestProgressObserverState_RoundTripsAccessLoopAndWeakFields(t *testing.T) {
	t.Parallel()

	w := testWatchdog()
	w.weakProgressRearms = 2
	w.weakProgressTotal = 6
	w.accessObserved = true
	w.accessAt = time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)
	w.callsSinceAccess = 17
	w.accessFlagSeen = true
	w.accessLoopAdvisorySent = true

	state := w.snapshotState()
	assert.Equal(t, 2, state.WeakProgressRearms)
	assert.Equal(t, 6, state.WeakProgressTotal)
	assert.True(t, state.AccessObserved)
	assert.False(t, state.AccessAt.IsZero())
	assert.Equal(t, 17, state.CallsSinceAccess)
	assert.True(t, state.AccessFlagSeen)
	assert.True(t, state.AccessLoopAdvisorySent)

	restored := &progressWatchdog{}
	restored.restoreState(state)
	assert.Equal(t, 2, restored.weakProgressRearms)
	assert.Equal(t, 6, restored.weakProgressTotal)
	assert.True(t, restored.accessObserved)
	assert.True(t, restored.accessAt.Equal(w.accessAt))
	assert.Equal(t, 17, restored.callsSinceAccess)
	assert.True(t, restored.accessFlagSeen)
	assert.True(t, restored.accessLoopAdvisorySent)
	assert.Equal(t, state, restored.snapshotState())
}
