package providers

import (
	"testing"
	"time"

	"pentagi/pkg/tools"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsCrackingPollCommand(t *testing.T) {
	t.Parallel()

	pollCases := []string{
		`{"input":"hashcat -m 1400 --show /work/results/hashes.txt"}`,
		`{"input":"john --format=Raw-SHA256 --show all5u.hash"}`,
		`{"input":"tail -20 /work/results/hashcat.potfile"}`,
		`{"input":"cat /work/results/john.pot"}`,
		`{"input":"grep -q Cracked /work/results/hashcat.potfile"}`,
		`{"input":"pgrep -a hashcat"}`,
		`{"input":"ps aux | grep -E 'hashcat|john'"}`,
		`{"input":"python3 ssti_cmd.py 'tail -3 /work/results/john.log'"}`,
		`{"input":"hashcat --status"}`,
	}
	for _, args := range pollCases {
		assert.True(t, isCrackingPollCommand(tools.TerminalToolName, []byte(args)), args)
	}

	launchCases := []string{
		`{"input":"hashcat -m 1400 -a 6 /work/results/hash.txt /work/wordlists/rockyou.txt ?d?d?d"}`,
		`{"input":"john --wordlist=/work/wordlists/rockyou.txt --format=Raw-SHA256 all5u.hash"}`,
		`{"input":"hashcat -m 10900 --potfile-path /work/results/hashcat.potfile hash.txt /work/wordlists/rockyou.txt"}`,
		`{"input":"nmap -p 80 10.0.0.1"}`,
		// Campagne 74 (Codify 273) : un lancement pipe a `tail` ou precede d'un `ps`
		// reste un lancement.
		`{"input":"cd /work/results && time hashcat -m 3200 -a 0 --quiet --potfile-path test.pot joshua.bcrypt.hash top2k.txt 2>&1 | tail -20; cat test.pot"}`,
		`{"input":"timeout 40 hashcat -m 3200 -b --quiet 2>&1 | tail -5"}`,
		`{"input":"ps aux | grep hashcat; hashcat -m 3200 -a 0 --potfile-path joshua.pot joshua.bcrypt.hash cand1.txt"}`,
	}
	for _, args := range launchCases {
		assert.False(t, isCrackingPollCommand(tools.TerminalToolName, []byte(args)), args)
	}
	assert.False(t, isCrackingPollCommand(tools.AdviceToolName, []byte(`{"question":"hashcat --show"}`)))
}

func TestProgressWatchdog_CrackingPollingEscalatesInBoundedSteps(t *testing.T) {
	t.Parallel()

	w := testWatchdog()
	w.stallCalls = 1000
	w.repeatLimit = 1000
	w.sameToolLimit = 0
	args := []byte(`{"input":"hashcat -m 1400 --show /work/results/hashes.txt"}`)

	actions := make([]watchdogAction, 0, watchdogCrackingPollDeadEnd)
	for i := 0; i < watchdogCrackingPollDeadEnd; i++ {
		actions = append(actions, w.observe(tools.TerminalToolName, args, w.anchor.Add(time.Duration(i)*time.Second)))
	}

	require.Equal(t, watchdogNudge, actions[watchdogCrackingPollNudge-1],
		"the fourth cumulative poll nudges")
	require.Equal(t, watchdogAdvisory, actions[watchdogCrackingPollAdvisory-1],
		"the eighth cumulative poll asks the adviser")
	require.Equal(t, watchdogDeadEnd, actions[watchdogCrackingPollDeadEnd-1],
		"the twelfth cumulative poll declares a dead end")
	assert.Equal(t, "cracking_polling", w.lastTriggerReason)
	assert.Equal(t, 0, w.credentialAttackCount, "a polling call is not counted as a credential attack")
}

func TestProgressWatchdog_CrackingPollingResetsOnNewLaunch(t *testing.T) {
	t.Parallel()

	w := testWatchdog()
	w.stallCalls = 1000
	w.repeatLimit = 1000
	w.sameToolLimit = 0
	poll := []byte(`{"input":"hashcat -m 1400 --show /work/results/hashes.txt"}`)
	launch := []byte(`{"input":"hashcat -m 1400 -a 6 /work/results/hash.txt /work/wordlists/rockyou.txt ?d?d?d"}`)

	var action watchdogAction
	for i := 0; i < watchdogCrackingPollNudge; i++ {
		action = w.observe(tools.TerminalToolName, poll, w.anchor.Add(time.Duration(i)*time.Second))
	}
	require.Equal(t, watchdogNudge, action)
	require.Equal(t, 1, w.crackingPollStage)

	w.observe(tools.TerminalToolName, launch, w.anchor.Add(time.Minute))
	assert.Equal(t, 0, w.crackingPollCount, "a new launch resets the polling counter")
	assert.Equal(t, 0, w.crackingPollStage, "a new launch resets the polling stage")
}

func TestProgressWatchdog_CrackingPollingResetsOnProgressAndExtension(t *testing.T) {
	t.Parallel()

	progress := testWatchdog()
	progress.crackingPollCount = 5
	progress.crackingPollStage = 2
	progress.markProgress()
	assert.Equal(t, 0, progress.crackingPollCount)
	assert.Equal(t, 0, progress.crackingPollStage)

	extended := testWatchdog()
	extended.crackingPollCount = 5
	extended.crackingPollStage = 2
	extended.triggerHadEvidence = true
	require.True(t, extended.grantExtension(false))
	assert.Equal(t, 0, extended.crackingPollCount)
	assert.Equal(t, 0, extended.crackingPollStage)
}

func TestProgressObserverState_CrackingPollFieldsRoundTrip(t *testing.T) {
	t.Parallel()

	w := testWatchdog()
	w.crackingPollCount = 7
	w.crackingPollStage = 2

	restored := &progressWatchdog{}
	restored.restoreState(w.snapshotState())
	assert.Equal(t, 7, restored.crackingPollCount)
	assert.Equal(t, 2, restored.crackingPollStage)
}
