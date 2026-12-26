package providers

import (
	"testing"
	"time"

	"pentagi/pkg/tools"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProgressWatchdog_DeadEndAfterNudgesAndAdvisories(t *testing.T) {
	t.Parallel()

	// With the adviser enabled, the budget is three nudges interleaved with
	// three advisories, then a dead end on the seventh trigger.
	w := testWatchdog()
	w.stallCalls = 5
	actions := fire(t, w, 7*5, 0)
	assert.Equal(t, 0, countActions(actions[:len(actions)-1], watchdogDeadEnd), "no dead end before the budget is exhausted")
	require.Equal(t, watchdogDeadEnd, actions[len(actions)-1], "the seventh trigger must be a dead end")
	assert.Equal(t, 3, w.nudges)
	assert.Equal(t, 3, w.advisories)
}

func TestProgressWatchdog_DeadEndWithoutAdviser(t *testing.T) {
	t.Parallel()

	w := testWatchdog()
	w.adviserEnabled = false
	w.stallCalls = 5

	actions := fire(t, w, 4*5, 0)
	assert.Equal(t, 0, countActions(actions[:len(actions)-1], watchdogDeadEnd), "no dead end before the nudges are exhausted")
	require.Equal(t, watchdogDeadEnd, actions[len(actions)-1], "the fourth trigger must be a dead end even without an adviser")
	assert.Equal(t, 3, w.nudges)
}

func TestProgressWatchdog_ProgressResetsNudges(t *testing.T) {
	t.Parallel()

	t.Run("target contact no longer resets the escalation budget", func(t *testing.T) {
		t.Parallel()
		w := testWatchdog()
		w.stallCalls = 5
		fire(t, w, 5, 0)
		require.Equal(t, 1, w.nudges)

		name, args := targetCall()
		require.Equal(t, watchdogContinue, w.observe(name, args, w.anchor.Add(10*time.Second)))
		assert.Equal(t, 1, w.nudges, "plain target contact is not evidence and must not reset the budget")
		assert.Equal(t, 0, w.callsSinceContact, "contact still resets the local no-contact window")
	})

	t.Run("new evidence resets the escalation budget", func(t *testing.T) {
		t.Parallel()
		w := testWatchdog()
		w.stallCalls = 5
		fire(t, w, 5, 0)
		require.Equal(t, 1, w.nudges)

		w.observeEvidence(subtaskProgressSignal{Kind: progressSignalKindEvidence, Class: "flag", Fingerprint: "ev-1"}, "")
		assert.Equal(t, 0, w.nudges, "real evidence resets the escalation budget")
		assert.Equal(t, 0, w.callsSinceEvidence)
		assert.Equal(t, 1, w.evidenceTotal)
	})

	t.Run("new target fact resets the escalation budget", func(t *testing.T) {
		t.Parallel()
		w := testWatchdog()
		w.stallCalls = 1000
		w.repeatLimit = 1000
		fire(t, w, 100, 0)
		require.Equal(t, 1, w.nudges)

		w.observeEvidence(subtaskProgressSignal{TargetFacing: true}, "uid=0(root) gid=0(root)")
		assert.Equal(t, 0, w.callsSinceEvidence, "a new target fact resets the counter")
		assert.Equal(t, 0, w.nudges, "a new target fact resets the escalation budget")

		// Repeating the same fact does not count again.
		w.callsSinceEvidence = 5
		w.observeEvidence(subtaskProgressSignal{TargetFacing: true}, "uid=0(root) gid=0(root)")
		assert.Equal(t, 5, w.callsSinceEvidence, "an already seen fact does not re-arm the window")
	})

	t.Run("new artifact", func(t *testing.T) {
		t.Parallel()
		w := testWatchdog()
		w.subtaskType = "setup"
		w.stallCalls = 5
		w.repeatLimit = 1000

		name, args := localCall(0)
		require.Equal(t, watchdogContinue, w.observe(name, args, w.anchor))
		for i := 0; i < 5; i++ {
			w.observe(name, args, w.anchor.Add(time.Duration(i+1)*time.Second))
		}
		require.Equal(t, 1, w.nudges, "repeating the same local artifact must escalate")

		newName, newArgs := localCall(1)
		require.Equal(t, watchdogContinue, w.observe(newName, newArgs, w.anchor.Add(6*time.Second)))
		assert.Equal(t, 0, w.nudges, "a new artifact resets the escalation budget")
	})

	t.Run("new output", func(t *testing.T) {
		t.Parallel()
		w := testWatchdog()
		w.subtaskType = "setup"
		w.nudges = 2
		w.advisories = 1
		w.callsSinceContact = 10

		w.observeResult(tools.TerminalToolName, "brand new output")
		assert.Equal(t, 0, w.nudges, "a new output fingerprint resets the escalation budget")
		assert.Equal(t, 0, w.advisories)
		assert.Equal(t, 0, w.callsSinceContact)
	})
}

func TestProgressWatchdog_GrantExtensionIsBoundedAndConditional(t *testing.T) {
	t.Parallel()

	// P4.2: an extension is bounded to watchdogMaxExtensions per subtask, needs
	// proof since the last escalation or a new hypothesis (PLAN), and never resets
	// the escalation budget without proof.
	w := testWatchdog()
	w.nudges = 3
	w.advisories = 2
	w.callsSinceEvidence = 90

	require.False(t, w.grantExtension(false), "no extension without evidence or a new hypothesis")
	assert.Equal(t, 0, w.extensions)

	require.True(t, w.grantExtension(true), "a PLAN verdict is a new hypothesis")
	assert.Equal(t, watchdogMaxExtensions, w.extensions)
	assert.Equal(t, 3, w.nudges, "an unproven extension must not reset the nudge budget")
	assert.Equal(t, 2, w.advisories, "an unproven extension must not reset the advisory budget")
	assert.Equal(t, 0, w.callsSinceEvidence, "the extension opens a fresh evidence window")

	assert.False(t, w.grantExtension(true), "extensions are bounded")
	assert.Equal(t, watchdogMaxExtensions, w.extensions)

	// With evidence since the last trigger the extension also resets the budget.
	w2 := testWatchdog()
	w2.nudges = 3
	w2.advisories = 2
	w2.triggerHadEvidence = true
	require.True(t, w2.grantExtension(false))
	assert.Equal(t, 0, w2.nudges, "a proven extension resets the nudge budget")
	assert.Equal(t, 0, w2.advisories, "a proven extension resets the advisory budget")
}

func TestProgressWatchdog_PollingStreakCountsTowardStall(t *testing.T) {
	t.Parallel()

	// Within the streak threshold polling stays exempt from local_repeat and
	// same_tool.
	within := testWatchdog()
	within.stallCalls = 1000
	within.repeatLimit = 5
	within.sameToolLimit = 5
	args := []byte(`{"input":"tail -n 5 /work/results/scan.log"}`)
	for i := 0; i < watchdogMaxPollingStreak; i++ {
		action := within.observe(tools.TerminalToolName, args, within.anchor.Add(time.Duration(i)*time.Second))
		require.Equal(t, watchdogContinue, action, "polling call %d is within the streak threshold", i+1)
	}

	// Past the streak threshold the same polling call is no longer exempt.
	over := testWatchdog()
	over.stallCalls = 1000
	over.repeatLimit = 5
	over.sameToolLimit = 5
	var triggered bool
	for i := 0; i < 4*watchdogMaxPollingStreak; i++ {
		action := over.observe(tools.TerminalToolName, args, over.anchor.Add(time.Duration(i)*time.Second))
		if action != watchdogContinue {
			require.Greater(t, i, watchdogMaxPollingStreak-1, "polling only escalates after the streak threshold")
			triggered = true
			break
		}
	}
	assert.True(t, triggered, "a polling streak past the threshold must escalate")
}

func TestProgressWatchdog_PollingStreakStallReason(t *testing.T) {
	t.Parallel()

	w := testWatchdog()
	w.stallCalls = 10
	w.repeatLimit = 1000
	args := []byte(`{"input":"ps aux | grep ffuf"}`)

	var actions []watchdogAction
	for i := 0; i < 10; i++ {
		actions = append(actions, w.observe(tools.TerminalToolName, args, w.anchor.Add(time.Duration(i)*time.Second)))
	}
	require.Equal(t, watchdogNudge, actions[len(actions)-1])
	assert.Equal(t, "polling", w.lastTriggerReason, "a stall caused by polling overrun is labelled polling")
}

func TestProgressWatchdog_DeadEndPendingFlag(t *testing.T) {
	t.Parallel()

	w := testWatchdog()
	assert.False(t, w.consumeDeadEndPending())
	w.markDeadEndPending()
	assert.True(t, w.consumeDeadEndPending())
	assert.False(t, w.consumeDeadEndPending(), "the pending flag is consumed once")
}
