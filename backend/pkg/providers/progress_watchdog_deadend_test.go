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

	t.Run("target contact", func(t *testing.T) {
		t.Parallel()
		w := testWatchdog()
		w.stallCalls = 5
		fire(t, w, 5, 0)
		require.Equal(t, 1, w.nudges)

		name, args := targetCall()
		require.Equal(t, watchdogContinue, w.observe(name, args, w.anchor.Add(10*time.Second)))
		assert.Equal(t, 0, w.nudges, "target contact resets the escalation budget")
		assert.Equal(t, 0, w.callsSinceContact)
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

func TestProgressWatchdog_GrantExtensionResetsAndIsBounded(t *testing.T) {
	t.Parallel()

	w := testWatchdog()
	w.nudges = 3
	w.advisories = 3

	require.True(t, w.grantExtension())
	assert.Equal(t, 1, w.extensions)
	assert.Equal(t, 0, w.nudges)
	assert.Equal(t, 0, w.advisories)

	require.True(t, w.grantExtension())
	assert.Equal(t, 2, w.extensions)
	assert.Equal(t, watchdogMaxExtensions, w.extensions)

	assert.False(t, w.grantExtension(), "extensions are bounded")
	assert.Equal(t, watchdogMaxExtensions, w.extensions)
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
