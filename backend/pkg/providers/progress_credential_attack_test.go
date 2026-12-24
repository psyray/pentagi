package providers

import (
	"testing"
	"time"

	"pentagi/pkg/tools"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProgressWatchdog_CredentialAttackTriggersPivotNudge(t *testing.T) {
	t.Parallel()

	w := &progressWatchdog{
		enabled:               true,
		adviserEnabled:        false,
		title:                 "Gain initial access to 10.0.0.5",
		subtaskType:           "exploitation",
		targets:               []string{"10.0.0.5"},
		stallCalls:            100,
		repeatLimit:           100,
		budgetFactor:          3,
		anchor:                time.Now(),
		credentialAttackLimit: 3,
		requiredStallWindows:  2,
		toolCounts:            map[string]int{},
	}

	name := tools.TerminalToolName
	args := []byte(`{"input":"hydra -l admin -P /work/wordlist.txt 10.0.0.5 ssh"}`)
	now := w.anchor

	require.Equal(t, watchdogContinue, w.observe(name, args, now.Add(time.Second)))
	assert.Equal(t, 1, w.credentialAttackCount, "a credential attack increments the streak")
	assert.True(t, toolTouchesTarget(name, args, w.targets),
		"the command really targets the declared host; contact must not reset the streak")

	assert.Equal(t, watchdogContinue, w.observe(name, args, now.Add(2*time.Second)))
	assert.Equal(t, 2, w.credentialAttackCount, "contact with the target must not reset the credential-attack streak")

	assert.Equal(t, watchdogNudge, w.observe(name, args, now.Add(3*time.Second)))
	assert.Equal(t, "credential_attack", w.lastTriggerReason)
	assert.Equal(t, 0, w.credentialAttackCount, "the trigger clears the streak so it cannot retrigger immediately")

	message := w.nudgeMessage(now.Add(3 * time.Second))
	assert.Contains(t, message, "pivot to discovery")
	assert.Contains(t, message, "Brute-forcing")
	assert.Contains(t, message, "background job")
}

func TestProgressWatchdog_CredentialAttackDetectorIsConservative(t *testing.T) {
	t.Parallel()

	attacks := []string{
		`{"input":"hydra -l admin -P /work/wordlist.txt 10.0.0.5 ssh"}`,
		`{"input":"medusa -h 10.0.0.5 -u admin -P /work/pass.txt -M ssh"}`,
		`{"input":"ncrack -p 22 --user admin --pass /work/pass.txt 10.0.0.5"}`,
		`{"input":"kerbrute passwordspray -d lab.local users.txt Passw0rd"}`,
		`{"input":"hashcat -m 1000 -a 0 /work/hashes.txt /work/wordlist.txt"}`,
		`{"input":"john --wordlist=/work/wordlist.txt /work/hashes.txt"}`,
	}
	for _, args := range attacks {
		assert.True(t, isCredentialAttackCommand(tools.TerminalToolName, []byte(args)),
			"credential attack must be detected: %s", args)
	}

	discovery := []string{
		`{"input":"ffuf -w /work/wordlist.txt -u http://10.0.0.5/FUZZ"}`,
		`{"input":"gobuster dir -w /work/wordlist.txt -u http://10.0.0.5"}`,
		`{"input":"wfuzz -w /work/wordlist.txt http://10.0.0.5/FUZZ"}`,
		`{"input":"curl -sS http://10.0.0.5/robots.txt"}`,
	}
	for _, args := range discovery {
		assert.False(t, isCredentialAttackCommand(tools.TerminalToolName, []byte(args)),
			"content discovery is not a credential attack: %s", args)
	}

	assert.False(t, isCredentialAttackCommand(tools.BrowserToolName,
		[]byte(`{"url":"http://10.0.0.5/"}`)), "only terminal calls are matched")
}
