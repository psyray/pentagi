package providers

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"pentagi/pkg/tools"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeProgressOutput_StripsVolatileTokens(t *testing.T) {
	t.Parallel()

	raw := "\x1b[32m2026-12-25T12:34:56Z\x1b[0m scan done in 1.2s pid=4821 csrf_token=abcdef123456\nuid=1000(user) gid=1000(user)"
	norm := normalizeProgressOutput(raw)
	assert.Contains(t, norm, "<ts>", "ISO timestamp is normalized")
	assert.Contains(t, norm, "<dur>", "duration is normalized")
	assert.Contains(t, norm, "<pid>", "PID is normalized")
	assert.Contains(t, norm, "csrf_token=<nonce>", "labeled nonce is normalized")
	assert.NotContains(t, norm, "\x1b[", "ANSI escapes are stripped")
	assert.Contains(t, norm, "uid=1000(user) gid=1000(user)", "the identity line is kept intact")
}

func TestOutputFingerprint_RepeatedLoopComparesEqual(t *testing.T) {
	t.Parallel()

	a := outputFingerprint("2026-12-25T10:00:00Z scan finished in 0.9s pid=100\nno findings")
	b := outputFingerprint("2026-12-25T10:01:30Z scan finished in 2.3s pid=200\nno findings")
	assert.Equal(t, a, b, "a loop that only differs by volatile tokens yields the same fingerprint")

	c := outputFingerprint("2026-12-25T10:01:30Z scan finished in 2.3s pid=200\nfound 2 ports")
	assert.NotEqual(t, a, c, "a genuinely different output still yields a different fingerprint")
}

func TestTargetFacts_ExtractsStableObservables(t *testing.T) {
	t.Parallel()

	out := "uid=0(root) gid=0(root)\n" +
		"10.129.4.200:8080\n" +
		"22/tcp  open  ssh\n" +
		"80/tcp  open  http\n" +
		"Server: Apache/2.4.49\n" +
		"password: Sup3rS3cret\n" +
		"user flag HTB{abc123def456}\n"

	facts := targetFacts(out)
	assert.Contains(t, facts, "uid:0:root")
	assert.Contains(t, facts, "hostport:10.129.4.200:8080")
	assert.Contains(t, facts, "service:22/tcp:ssh")
	assert.Contains(t, facts, "service:80/tcp:http")

	var sawBanner, sawSecret, sawFlag bool
	for _, f := range facts {
		switch {
		case len(f) > len("banner:") && f[:len("banner:")] == "banner:":
			sawBanner = true
		case len(f) > len("secret:") && f[:len("secret:")] == "secret:":
			sawSecret = true
		case len(f) > len("flag:") && f[:len("flag:")] == "flag:":
			sawFlag = true
		}
	}
	assert.True(t, sawBanner, "a Server header is a banner fact")
	assert.True(t, sawSecret, "a labeled secret is a fact")
	assert.True(t, sawFlag, "a flag-like token is a fact")

	// Secrets are keyed by digest, never stored raw.
	for _, f := range facts {
		assert.NotContains(t, f, "Sup3rS3cret", "the raw secret must not leak into the fact list")
		assert.NotContains(t, f, "abc123def456", "the raw flag must not leak into the fact list")
	}

	assert.Equal(t, facts, targetFacts(out), "identical output yields the same sorted facts")
	assert.Empty(t, targetFacts("  \n\t "))
}

func TestProgressWatchdog_ObserveEvidenceRearmsOnlyOnRealProof(t *testing.T) {
	t.Parallel()

	w := testWatchdog()
	w.stallCalls = 1000
	w.repeatLimit = 1000

	// Generic output and artifact signals are telemetry: they do not re-arm.
	require.False(t, w.observeEvidence(subtaskProgressSignal{Kind: progressSignalKindOutput, Fingerprint: "o-1"}, "some output"))
	require.False(t, w.observeEvidence(subtaskProgressSignal{Kind: progressSignalKindArtifact, Fingerprint: "a-1"}, "some output"))
	assert.Equal(t, 0, w.evidenceTotal)
	assert.Equal(t, 0, w.callsSinceEvidence, "observeEvidence alone did not increment; observe does")

	// Structured evidence with a positive class re-arms once per new fingerprint.
	require.True(t, w.observeEvidence(subtaskProgressSignal{Kind: progressSignalKindEvidence, Class: "flag", Fingerprint: "e-1"}, ""))
	require.False(t, w.observeEvidence(subtaskProgressSignal{Kind: progressSignalKindEvidence, Class: "flag", Fingerprint: "e-1"}, ""))
	require.True(t, w.observeEvidence(subtaskProgressSignal{Kind: progressSignalKindCredential, Class: "credential-evidence", Fingerprint: "c-1"}, ""))
	assert.Equal(t, 2, w.evidenceTotal)

	// Negative and generic evidence classes stay telemetry and never re-arm (P4.18).
	for _, class := range []string{
		"negative-result", "enumeration-negative-result", "recon-probe-output",
		"command output", "recon", "enumeration-report", "limitation_report", "report", "evidence",
	} {
		require.False(t, w.observeEvidence(subtaskProgressSignal{Kind: progressSignalKindEvidence, Class: class, Fingerprint: "noise-" + class}, ""), class)
	}
	assert.Equal(t, 2, w.evidenceTotal, "noise evidence classes must not count as evidence")

	// A new target fact re-arms and is deduplicated afterwards.
	require.True(t, w.observeEvidence(subtaskProgressSignal{TargetFacing: true}, "uid=0(root)"))
	require.False(t, w.observeEvidence(subtaskProgressSignal{TargetFacing: true}, "uid=0(root)"))
}

func TestIsProgressEvidenceClass(t *testing.T) {
	t.Parallel()

	for _, class := range []string{
		"flag", "shell", "credential-evidence", "session-evidence", "valid-access-evidence",
		"hash-cracking-evidence", "login-proof", "token-leak", "vulnerability", "injection-evidence",
		"privilege-escalation", "objective-achieved-evidence", "access", "foothold-and-flag", "file",
		"http-discovery-evidence", "network-discovery-evidence", "service-fingerprint-evidence",
	} {
		assert.True(t, isProgressEvidenceClass(class), class)
	}
	for _, class := range []string{
		"", "evidence", "negative-result", "enumeration-negative-result", "negative-finding",
		"recon-probe-output", "recon-probe-result", "command output", "command-output", "recon",
		"reconnaissance", "enumeration", "enumeration-result", "enumeration-report", "report",
		"limitation_report", "procedural-test", "analysis", "recon-inventory", "inconclusive",
	} {
		assert.False(t, isProgressEvidenceClass(class), class)
	}
}

func TestProgressWatchdog_EvidenceCadenceResetsOnProof(t *testing.T) {
	t.Parallel()

	w := testWatchdog()
	w.stallCalls = 1000
	w.repeatLimit = 1000

	// 29 evidence-free calls then a nudge at 30.
	for i := 0; i < 29; i++ {
		require.Equal(t, watchdogContinue, w.observe("terminal", localCallArgs(i), w.anchor.Add(time.Duration(i)*time.Second)))
	}
	require.Equal(t, watchdogNudge, w.observe("terminal", localCallArgs(29), w.anchor.Add(30*time.Second)))
	assert.Equal(t, 1, w.nudges)
	assert.Equal(t, "no_evidence", w.lastTriggerReason)

	// A new target fact re-arms the window: the counter is cleared back to 1
	// after the next observation and no second trigger happens at 60.
	w.observeEvidence(subtaskProgressSignal{TargetFacing: true}, "uid=0(root)")
	for i := 0; i < 29; i++ {
		require.Equal(t, watchdogContinue, w.observe("terminal", localCallArgs(100+i), w.anchor.Add(time.Duration(100+i)*time.Second)))
	}
	assert.Equal(t, 0, w.advisories, "the fresh evidence window restarted the cadence")
}

func TestProgressWatchdog_EvidenceThresholdsAreConfigurable(t *testing.T) {
	t.Parallel()

	w := testWatchdog()
	w.stallCalls = 1000
	w.repeatLimit = 1000
	w.evidenceNudgeCalls = 3
	w.evidenceAdvisoryCalls = 6
	w.evidenceDeadEndCalls = 9

	for i := 0; i < 2; i++ {
		require.Equal(t, watchdogContinue, w.observe("terminal", localCallArgs(i), w.anchor.Add(time.Duration(i)*time.Second)))
	}
	require.Equal(t, watchdogNudge, w.observe("terminal", localCallArgs(2), w.anchor.Add(3*time.Second)),
		"the configured nudge threshold fires")

	for i := 3; i < 5; i++ {
		require.Equal(t, watchdogContinue, w.observe("terminal", localCallArgs(i), w.anchor.Add(time.Duration(i)*time.Second)))
	}
	require.Equal(t, watchdogAdvisory, w.observe("terminal", localCallArgs(5), w.anchor.Add(6*time.Second)),
		"the configured advisory threshold fires")

	for i := 6; i < 8; i++ {
		require.Equal(t, watchdogContinue, w.observe("terminal", localCallArgs(i), w.anchor.Add(time.Duration(i)*time.Second)))
	}
	require.Equal(t, watchdogDeadEnd, w.observe("terminal", localCallArgs(8), w.anchor.Add(9*time.Second)),
		"the configured dead-end threshold fires")
}

func TestProgressWatchdog_NoEvidenceNudgeMessage(t *testing.T) {
	t.Parallel()

	w := testWatchdog()
	w.stallCalls = 1000
	w.repeatLimit = 1000
	for i := 0; i < 30; i++ {
		w.observe("terminal", localCallArgs(i), w.anchor.Add(time.Duration(i)*time.Second))
	}
	require.Equal(t, 1, w.nudges)
	require.Equal(t, "no_evidence", w.lastTriggerReason)

	msg := w.nudgeMessage(w.anchor.Add(30 * time.Second))
	assert.Contains(t, msg, "No new evidence")
	assert.Contains(t, msg, "current hypothesis")
	assert.Contains(t, msg, "single test that decides it")
	assert.Contains(t, msg, "dead end")

	facts := w.advisoryFacts(w.anchor.Add(30 * time.Second))
	assert.Contains(t, facts, "without new evidence")
	assert.Contains(t, facts, "rabbit hole")
}

func TestProgressWatchdog_RabbitHoleAdviserSignals(t *testing.T) {
	t.Parallel()

	assert.True(t, adviserSignalsRabbitHole("This is a rabbit hole. Verdict: ABORT"))
	assert.True(t, adviserSignalsRabbitHole("There is no new hypothesis to try. Verdict: PLAN"))
	assert.True(t, adviserSignalsRabbitHole("L'approche est un cul-de-sac. Verdict: EXEC"))
	assert.False(t, adviserSignalsRabbitHole("This is not a rabbit hole, keep going. Verdict: PLAN"),
		"a negated rabbit-hole mention must not close the subtask")
	assert.False(t, adviserSignalsRabbitHole("Verdict: EXEC"))
	assert.False(t, adviserSignalsRabbitHole(""))
}

func TestProgressWatchdog_ExtensionNeedsEvidenceSinceLastTrigger(t *testing.T) {
	t.Parallel()

	w := testWatchdog()
	w.stallCalls = 1000
	w.repeatLimit = 1000

	// Drive to the advisory threshold without any proof.
	for i := 0; i < 60; i++ {
		w.observe("terminal", localCallArgs(i), w.anchor.Add(time.Duration(i)*time.Second))
	}
	require.Equal(t, 1, w.advisories)
	require.Equal(t, 1, w.nudges)
	assert.False(t, w.grantExtension(false), "no extension without evidence or a new hypothesis")
	assert.Equal(t, 0, w.extensions)

	// A PLAN verdict names a new hypothesis: one bounded extension is granted, but
	// the escalation budget is not reset without proof.
	require.True(t, w.grantExtension(true))
	assert.Equal(t, watchdogMaxExtensions, w.extensions)
	assert.Equal(t, 1, w.nudges, "an unproven extension keeps the consumed nudge budget")
	assert.Equal(t, 1, w.advisories, "an unproven extension keeps the consumed advisory budget")
	assert.False(t, w.grantExtension(true), "extensions are bounded to watchdogMaxExtensions")
}

func TestProgressObserverState_RoundTripsEvidenceFields(t *testing.T) {
	t.Parallel()

	w := testWatchdog()
	w.observeEvidence(subtaskProgressSignal{TargetFacing: true}, "uid=0(root)")
	w.callsSinceEvidence = 42
	w.evidenceTotal = 3
	w.evidenceSinceTrigger = true
	w.triggerHadEvidence = true
	w.lastEvidenceFingerprint = "ev-42"

	state := w.snapshotState()
	assert.Equal(t, 42, state.CallsSinceEvidence)
	assert.Equal(t, 3, state.EvidenceTotal)
	assert.Equal(t, "ev-42", state.LastEvidenceFingerprint)
	assert.NotEmpty(t, state.SeenFacts)

	restored := &progressWatchdog{}
	restored.restoreState(state)
	assert.Equal(t, 42, restored.callsSinceEvidence)
	assert.Equal(t, 3, restored.evidenceTotal)
	assert.True(t, restored.evidenceSinceTrigger)
	assert.True(t, restored.triggerHadEvidence)
	assert.Equal(t, "ev-42", restored.lastEvidenceFingerprint)
	// The restored fact set deduplicates a repeated fact identically.
	require.False(t, restored.observeEvidence(subtaskProgressSignal{TargetFacing: true}, "uid=0(root)"))
}

func TestProgressWatchdog_InteractiveGUIProgressRearmsCadence(t *testing.T) {
	t.Parallel()

	args := json.RawMessage(`{"input":"export DISPLAY=:99; xdotool key Return; scrot -o /work/results/s2.png; tesseract /work/results/s2.png stdout"}`)
	signal, ok := toolProgressSignal(tools.TerminalToolName, args, "Sign in\nKioskUser0")
	require.True(t, ok)
	assert.Equal(t, progressSignalKindEvidence, signal.Kind, "GUI progress is a progress signal")
	assert.Equal(t, "interactive-session-progress", signal.Class)
	require.True(t, isProgressEvidenceClass(signal.Class))
	require.True(t, isWeakProgressEvidenceClass(signal.Class))

	w := testWatchdog()
	require.True(t, w.observeEvidence(signal, "Sign in\nKioskUser0"), "the first weak screen state re-arms")
	// The same screen state does not re-arm: a stuck loop still reaches the cadence.
	require.False(t, w.observeEvidence(signal, "Sign in\nKioskUser0"))
	assert.Equal(t, 0, w.evidenceTotal, "weak progress never counts as strong evidence")
	assert.Equal(t, 1, w.weakProgressRearms)
	assert.Equal(t, 1, w.weakProgressTotal)

	// A new screen state re-arms, but only up to the bounded re-arm cap.
	next, ok := toolProgressSignal(tools.TerminalToolName, args, "Desktop\nC:\\Users\\KioskUser0")
	require.True(t, ok)
	require.True(t, w.observeEvidence(next, "Desktop\nC:\\Users\\KioskUser0"))
	assert.Equal(t, 2, w.weakProgressRearms)
	assert.Equal(t, 2, w.weakProgressTotal)

	third, ok := toolProgressSignal(tools.TerminalToolName, args, "File Explorer\nWindow 3")
	require.True(t, ok)
	require.True(t, w.observeEvidence(third, "File Explorer\nWindow 3"))
	assert.Equal(t, watchdogMaxWeakProgressRearms, w.weakProgressRearms)

	fourth, ok := toolProgressSignal(tools.TerminalToolName, args, "Terminal\nWindow 4")
	require.True(t, ok)
	require.False(t, w.observeEvidence(fourth, "Terminal\nWindow 4"), "over the cap a weak screen state no longer re-arms")
	assert.Equal(t, watchdogMaxWeakProgressRearms, w.weakProgressRearms, "the re-arm counter is capped")
	assert.Equal(t, 4, w.weakProgressTotal, "weak observations keep being counted as telemetry")
	assert.Equal(t, 0, w.evidenceTotal)

	// A plain python import is not GUI progress.
	py := json.RawMessage(`{"input":"python3 -c \"import json; print(1)\""}`)
	pySignal, ok := toolProgressSignal(tools.TerminalToolName, py, "1")
	require.True(t, ok)
	assert.Equal(t, progressSignalKindOutput, pySignal.Kind)

	// An empty result is not progress either.
	_, ok = toolProgressSignal(tools.TerminalToolName, args, " ")
	require.False(t, ok)
}

func TestProgressWatchdog_InteractiveLoopEscalatesAfterWeakRearms(t *testing.T) {
	t.Parallel()

	// A long interactive loop with a new screen fingerprint on every call used to
	// reset the evidence budget on every call. With bounded weak re-arms the
	// escalation cadence still kicks in and reaches nudge then advisory.
	args := json.RawMessage(`{"input":"export DISPLAY=:99; xdotool key Return; scrot -o /work/results/s2.png; tesseract /work/results/s2.png stdout"}`)
	w := testWatchdog()
	w.stallCalls = 1000
	w.repeatLimit = 1000

	actions := make([]watchdogAction, 0, 100)
	for i := 0; i < 100; i++ {
		result := fmt.Sprintf("screen state %d with fresh content", i)
		signal, ok := toolProgressSignal(tools.TerminalToolName, args, result)
		require.True(t, ok)
		w.observeEvidence(signal, result)
		actions = append(actions, w.observe(tools.TerminalToolName, args, w.anchor.Add(time.Duration(i)*time.Second)))
	}

	assert.Equal(t, watchdogMaxWeakProgressRearms, w.weakProgressRearms, "only the bounded re-arms reset the window")
	assert.GreaterOrEqual(t, countActions(actions, watchdogNudge), 1, "a long interactive loop reaches a nudge")
	assert.GreaterOrEqual(t, countActions(actions, watchdogAdvisory), 1, "a long interactive loop reaches an advisory")
	assert.Equal(t, 0, w.evidenceTotal, "weak progress never counts as strong evidence")
}

func TestProgressWatchdog_TargetFactsNeedTargetFacingOutput(t *testing.T) {
	t.Parallel()

	w := testWatchdog()
	// A web search page that echoes a host, port or credential token is not a
	// target observation: its facts must never re-arm the evidence counter.
	require.False(t, w.observeEvidence(subtaskProgressSignal{Kind: progressSignalKindOutput, Tool: tools.WebSearchToolName},
		"10.129.107.69:8080 22/tcp open ssh password: LeakedPass"))
	assert.Equal(t, 0, w.evidenceTotal)

	// A local analysis output without a target mention is not a target
	// observation either.
	require.False(t, w.observeEvidence(subtaskProgressSignal{Kind: progressSignalKindOutput, Tool: tools.TerminalToolName},
		"uid=0(root) gid=0(root)"))
	assert.Equal(t, 0, w.evidenceTotal)

	// A target-facing terminal call contributes its facts once.
	require.True(t, w.observeEvidence(subtaskProgressSignal{Kind: progressSignalKindOutput, Tool: tools.TerminalToolName, TargetFacing: true},
		"uid=0(root) gid=0(root)"))
	require.False(t, w.observeEvidence(subtaskProgressSignal{Kind: progressSignalKindOutput, Tool: tools.TerminalToolName, TargetFacing: true},
		"uid=0(root) gid=0(root)"))
	assert.Equal(t, 1, w.evidenceTotal)

	// A generic wrapper whose output prints the target still contributes facts.
	require.True(t, w.observeEvidence(subtaskProgressSignal{Kind: progressSignalKindOutput, Tool: tools.TerminalToolName},
		"probe against 10.129.107.69:8080 returned 200"))
}

func TestProgressWatchdog_SessionCapabilityHintIsOneShot(t *testing.T) {
	t.Parallel()

	w := testWatchdog()
	assert.Empty(t, w.consumeCapabilityHint(), "no hint before a credential is observed")

	require.True(t, w.observeEvidence(subtaskProgressSignal{Kind: progressSignalKindCredential, Class: "credential-evidence", Fingerprint: "c-1"}, ""))
	first := w.consumeCapabilityHint()
	require.Contains(t, first, "<session_capability_hint>")
	require.Contains(t, first, "identities")
	require.Contains(t, first, "storage mappings")
	assert.Empty(t, w.consumeCapabilityHint(), "the hint is injected once per subtask")

	// A later credential evidence does not re-inject it.
	require.True(t, w.observeEvidence(subtaskProgressSignal{Kind: progressSignalKindCredential, Class: "session-evidence", Fingerprint: "c-2"}, ""))
	assert.Empty(t, w.consumeCapabilityHint())

	// A generic (non-credential) evidence does not trigger the hint.
	w2 := testWatchdog()
	require.True(t, w2.observeEvidence(subtaskProgressSignal{Kind: progressSignalKindEvidence, Class: "flag", Fingerprint: "e-1"}, ""))
	assert.Empty(t, w2.consumeCapabilityHint(), "a flag is not a session or credential")

	// The one-shot flag survives a state snapshot/restore.
	state := w.snapshotState()
	restored := &progressWatchdog{}
	restored.restoreState(state)
	assert.Empty(t, restored.consumeCapabilityHint())
}

func localCallArgs(index int) []byte {
	return []byte(`{"input":"sed -n '1,20p' /work/results/latex/gen` + itoa(index) + `.py"}`)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
