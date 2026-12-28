package providers

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"pentagi/pkg/providers/pconfig"
	"pentagi/pkg/providers/provider"
	"pentagi/pkg/providers/tester/mock"
	"pentagi/pkg/tools"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vxcontrol/langchaingo/llms"
)

func TestExtractTargets(t *testing.T) {
	targets := extractTargets(
		"Penetration test HTB Topology 10.129.107.69 to retrieve user and root flags",
		"http://latex.topology.htb/equation.php and https://dev.topology.htb/",
		"package.json, index.php and /work/results/latex/generate_payloads.py are files",
		"10.129.107.69",
	)

	assert.Equal(t, []string{
		"10.129.107.69",
		"latex.topology.htb",
		"dev.topology.htb",
	}, targets)
}

func TestToolTouchesTarget(t *testing.T) {
	targets := []string{"10.129.107.69", "latex.topology.htb"}

	tests := []struct {
		name string
		tool string
		args string
		want bool
	}{
		{
			name: "terminal curl with resolve",
			tool: tools.TerminalToolName,
			args: `{"input":"curl -sS --resolve latex.topology.htb:80:10.129.107.69 http://latex.topology.htb/equation.php?eqn=x"}`,
			want: true,
		},
		{
			name: "terminal direct ip",
			tool: tools.TerminalToolName,
			args: `{"input":"nmap -sV -p 80 10.129.107.69"}`,
			want: true,
		},
		{
			name: "terminal local file read",
			tool: tools.TerminalToolName,
			args: `{"input":"sed -n '1,20p' /work/results/latex/generate_payloads.py"}`,
			want: false,
		},
		{
			name: "terminal heredoc cites the target",
			tool: tools.TerminalToolName,
			args: `{"input":"cat > gen.py <<'EOF'\n# latex.topology.htb\ndef main():\n    pass\nEOF"}`,
			want: false,
		},
		{
			name: "advice cites the target",
			tool: tools.AdviceToolName,
			args: `{"question":"How do I read files on latex.topology.htb?"}`,
			want: false,
		},
		{
			name: "browser on the target vhost",
			tool: tools.BrowserToolName,
			args: `{"url":"http://latex.topology.htb/equation.php"}`,
			want: true,
		},
		{
			name: "browser on another host",
			tool: tools.BrowserToolName,
			args: `{"url":"https://example.com/search?q=latex.topology.htb"}`,
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, toolTouchesTarget(tt.tool, []byte(tt.args), targets))
		})
	}
}

func TestLocalArtifactPath(t *testing.T) {
	tests := []struct {
		name string
		tool string
		args string
		want string
	}{
		{
			name: "relative script",
			tool: tools.TerminalToolName,
			args: `{"input":"cd /work/results/latex && sed -n '1,20p' generate_payloads.py"}`,
			want: "generate_payloads.py",
		},
		{
			name: "absolute work file",
			tool: tools.TerminalToolName,
			args: `{"input":"cat /work/results/latex/payload-plan.md"}`,
			want: "/work/results/latex/payload-plan.md",
		},
		{
			name: "work directory only",
			tool: tools.TerminalToolName,
			args: `{"input":"ls -la /work/results/latex"}`,
			want: "/work/results/latex",
		},
		{
			name: "meta tool is ignored",
			tool: tools.AdviceToolName,
			args: `{"question":"read /work/results/latex/generate_payloads.py"}`,
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, localArtifactPath(tt.tool, []byte(tt.args)))
		})
	}
}

func TestSubtaskExpectsTarget(t *testing.T) {
	targets := []string{"10.0.0.1"}
	assert.True(t, subtaskExpectsTarget("research", targets))
	assert.True(t, subtaskExpectsTarget("", targets))
	assert.True(t, subtaskExpectsTarget("exploitation", targets))
	assert.False(t, subtaskExpectsTarget("setup", targets))
	assert.False(t, subtaskExpectsTarget("reporting", targets))
	assert.False(t, subtaskExpectsTarget("coding", targets))
	assert.False(t, subtaskExpectsTarget("research", nil))
}

func TestStallThreshold(t *testing.T) {
	assert.Equal(t, 40, stallThreshold("research", 40))
	assert.Equal(t, 80, stallThreshold("exploitation", 40))
	assert.Equal(t, 80, stallThreshold("privilege-escalation", 40))
	assert.Equal(t, 40, stallThreshold("", 40))
	assert.Equal(t, 40, stallThreshold("research", 0))
}

func testWatchdog() *progressWatchdog {
	return &progressWatchdog{
		enabled:        true,
		adviserEnabled: true,
		title:          "Research LaTeX injection primitives",
		subtaskType:    "research",
		targets:        []string{"10.129.107.69", "latex.topology.htb"},
		stallCalls:     40,
		repeatLimit:    12,
		budgetFactor:   3,
		anchor:         time.Now(),
		toolCounts:     map[string]int{},
	}
}

func localCall(index int) (string, []byte) {
	return tools.TerminalToolName, []byte(fmt.Sprintf(`{"input":"sed -n '1,20p' /work/results/latex/gen%d.py"}`, index))
}

func targetCall() (string, []byte) {
	return tools.TerminalToolName, []byte(`{"input":"curl -sS http://latex.topology.htb/equation.php?eqn=x"}`)
}

func fire(t *testing.T, w *progressWatchdog, count int, start int) []watchdogAction {
	t.Helper()
	actions := make([]watchdogAction, 0, count)
	for i := 0; i < count; i++ {
		name, args := localCall(start + i)
		actions = append(actions, w.observe(name, args, w.anchor.Add(time.Duration(i)*time.Second)))
	}

	return actions
}

func countActions(actions []watchdogAction, want watchdogAction) int {
	n := 0
	for _, action := range actions {
		if action == want {
			n++
		}
	}

	return n
}

func TestProgressWatchdogObserve(t *testing.T) {
	// P4.1: a target subtask with no evidence is nudged at 30 evidence-free
	// calls, asked to the adviser at 60 and closed as a dead end at 90.
	w := testWatchdog()
	w.stallCalls = 1000
	w.repeatLimit = 1000

	actions := fire(t, w, 29, 0)
	assert.Equal(t, 0, countActions(actions, watchdogNudge), "no nudge before the evidence threshold")
	assert.Equal(t, 0, countActions(actions, watchdogAdvisory), "no advisory before the evidence threshold")

	actions = fire(t, w, 1, 29)
	require.Equal(t, watchdogNudge, actions[0], "the 30th evidence-free call must nudge")
	assert.Equal(t, "no_evidence", w.lastTriggerReason)
	assert.Equal(t, 1, w.nudges)

	actions = fire(t, w, 29, 30) // calls 31..59
	assert.Equal(t, 0, countActions(actions, watchdogAdvisory), "no advisory before the second threshold")
	actions = fire(t, w, 1, 59) // call 60
	require.Equal(t, watchdogAdvisory, actions[0], "the 60th evidence-free call must ask the adviser")
	assert.Equal(t, 1, w.advisories)

	actions = fire(t, w, 29, 60) // calls 61..89
	assert.Equal(t, 0, countActions(actions, watchdogDeadEnd), "no dead end before the third threshold")
	actions = fire(t, w, 1, 89) // call 90
	require.Equal(t, watchdogDeadEnd, actions[0], "the 90th evidence-free call must declare a dead end")

	// Plain target contact is not evidence: it resets only the local no-contact
	// window, so an unproductive target loop still reaches the dead end.
	w2 := testWatchdog()
	w2.stallCalls = 1000
	w2.repeatLimit = 1000
	fire(t, w2, 20, 0) // 20 evidence-free calls
	name, args := targetCall()
	require.Equal(t, watchdogContinue, w2.observe(name, args, w2.anchor.Add(21*time.Second)))
	assert.Equal(t, 0, w2.callsSinceContact, "contact resets the local no-contact window")
	assert.Equal(t, 21, w2.callsSinceEvidence, "contact does not clear the evidence counter")
	actions = fire(t, w2, 8, 21) // 29 evidence-free calls so far
	assert.Equal(t, 0, countActions(actions, watchdogNudge))
	actions = fire(t, w2, 1, 29) // the 30th evidence-free call
	require.Equal(t, watchdogNudge, actions[0], "contact did not re-arm the evidence window")
}

func TestProgressWatchdogLocalRepeat(t *testing.T) {
	w := testWatchdog()
	w.stallCalls = 1000

	name := tools.TerminalToolName
	args := []byte(`{"input":"sed -n '1,20p' /work/results/latex/generate_payloads.py"}`)
	for i := 0; i < 11; i++ {
		action := w.observe(name, args, w.anchor.Add(time.Duration(i)*time.Second))
		require.Equal(t, watchdogContinue, action, "call %d must not trigger", i+1)
	}

	assert.Equal(t, watchdogNudge, w.observe(name, args, w.anchor.Add(11*time.Second)),
		"the 12th call on the same local artifact must nudge")
	assert.Equal(t, "local_repeat", w.lastTriggerReason)
}

func TestProgressWatchdogBudgetFactor(t *testing.T) {
	w := testWatchdog()
	w.stallCalls = 1000
	w.budgetSeconds = 60
	w.budgetFactor = 3
	w.anchor = time.Now().Add(-10 * time.Minute)

	name, args := localCall(0)
	assert.Equal(t, watchdogNudge, w.observe(name, args, time.Now()), "the exceeded budget must trigger one review")
	assert.Equal(t, "budget", w.lastTriggerReason)

	name, args = localCall(1)
	assert.Equal(t, watchdogContinue, w.observe(name, args, time.Now()), "the budget trigger is one-shot")
}

func TestProgressWatchdogCaps(t *testing.T) {
	// Without evidence the evidence cadence reaches a dead end at 90 calls; the
	// nudge and advisory counts stay bounded by their caps.
	w := testWatchdog()
	w.stallCalls = 1000
	w.repeatLimit = 1000
	var actions []watchdogAction
	for i := 0; i < 120; i++ {
		actions = append(actions, fire(t, w, 1, i)...)
	}

	assert.LessOrEqual(t, countActions(actions, watchdogNudge), watchdogMaxNudges, "nudges are bounded")
	assert.LessOrEqual(t, countActions(actions, watchdogAdvisory), watchdogMaxAdvisories, "advisories are bounded")
	require.Equal(t, watchdogDeadEnd, actions[watchdogEvidenceDeadEndCalls-1],
		"the 90th evidence-free call must declare a dead end")
}

func TestProgressWatchdogCapsWithContinuousEvidence(t *testing.T) {
	// While evidence keeps arriving the counter never reaches a threshold: there
	// is no hard cap on a productive subtask (P4.3).
	w := testWatchdog()
	for i := 0; i < 200; i++ {
		name, args := localCall(i)
		w.observe(name, args, w.anchor.Add(time.Duration(i)*time.Second))
		// A new target fact (a fresh uid) on every call resets the counter.
		w.observeEvidence(subtaskProgressSignal{TargetFacing: true}, fmt.Sprintf("uid=%d(root)", i+1))
	}

	assert.Equal(t, 0, w.nudges, "a subtask that keeps producing evidence is never nudged")
	assert.Equal(t, 0, w.advisories)
	assert.Equal(t, 0, w.callsSinceEvidence, "evidence resets the counter")
}

func TestProgressWatchdog_RequiresTwoStallWindows(t *testing.T) {
	w := testWatchdog()
	w.stallCalls = 5
	w.requiredStallWindows = 2

	actions := fire(t, w, 5, 0)
	assert.Equal(t, 0, countActions(actions, watchdogNudge), "the first stall window only counts, it must not nudge")
	assert.Equal(t, 1, w.stallWindows)

	actions = fire(t, w, 4, 5)
	assert.Equal(t, 0, countActions(actions, watchdogNudge), "the second window is not complete yet")

	actions = fire(t, w, 1, 9)
	require.Equal(t, watchdogNudge, actions[0], "the second consecutive window must nudge")
	assert.Equal(t, 0, w.stallWindows, "a trigger starts a fresh window count")
}

func TestProgressWatchdog_PollingIsNotLocalRepeatOrSameTool(t *testing.T) {
	w := testWatchdog()
	w.stallCalls = 1000
	w.repeatLimit = 5
	w.sameToolLimit = 5
	args := []byte(`{"input":"tail -n 5 /work/results/scan.log"}`)

	// Polling is exempt from local_repeat and same_tool only up to the streak
	// threshold; within it, the calls still count toward the stall window.
	for i := 0; i < watchdogMaxPollingStreak; i++ {
		action := w.observe(tools.TerminalToolName, args, w.anchor.Add(time.Duration(i)*time.Second))
		require.Equal(t, watchdogContinue, action, "polling call %d must not trigger", i+1)
	}
	assert.Equal(t, watchdogMaxPollingStreak, w.callsSinceContact, "polling still counts toward the stall window")

	w2 := testWatchdog()
	w2.stallCalls = 1000
	w2.sameToolLimit = 5
	pidArgs := []byte(`{"input":"ps aux | grep ffuf | grep -v grep"}`)
	for i := 0; i < watchdogMaxPollingStreak; i++ {
		assert.Equal(t, watchdogContinue, w2.observe(tools.TerminalToolName, pidArgs, w2.anchor))
	}
}

func TestIsPollingCommand(t *testing.T) {
	assert.True(t, isPollingCommand(tools.TerminalToolName, []byte(`{"input":"tail -n 20 /work/scan.log"}`)))
	assert.True(t, isPollingCommand(tools.TerminalToolName, []byte(`{"input":"ps aux | grep ffuf"}`)))
	assert.True(t, isPollingCommand(tools.TerminalToolName, []byte(`{"input":"kill -0 1234 && echo running"}`)))
	assert.False(t, isPollingCommand(tools.TerminalToolName, []byte(`{"input":"nmap -p 80 10.0.0.1"}`)))
	assert.False(t, isPollingCommand(tools.AdviceToolName, []byte(`{"question":"ps"}`)))
}

func TestProgressWatchdogDisabled(t *testing.T) {
	var w *progressWatchdog
	name, args := localCall(0)
	assert.Equal(t, watchdogContinue, w.observe(name, args, time.Now()))

	w = testWatchdog()
	w.enabled = false
	assert.Equal(t, watchdogContinue, w.observe(name, args, time.Now()))
}

func TestParseAdviserVerdictAbort(t *testing.T) {
	assert.Equal(t, adviserVerdictAbort, parseAdviserVerdict("Verdict: ABORT"))
	assert.Equal(t, adviserVerdictClose, parseAdviserVerdict("Verdict: CLOSE"))
	assert.Equal(t, adviserVerdictPlan, parseAdviserVerdict("Verdict: PLAN"))
	assert.Equal(t, adviserVerdictExec, parseAdviserVerdict("Verdict: EXEC"))
	assert.Equal(t, adviserVerdictPlan, parseAdviserVerdict("Verdict: ABORT\nVerdict: PLAN"))
}

func TestClosureDetectorAbort(t *testing.T) {
	cd := &closureDetector{
		enabled:        true,
		closeThreshold: 2,
		minIdleCalls:   3,
		criticEnabled:  true,
		abortLimit:     2,
	}

	cd.observeVerdict("Verdict: ABORT")
	assert.Equal(t, closureContinue, cd.evaluate(), "one ABORT is not enough")

	cd.observeVerdict("Verdict: ABORT")
	assert.Equal(t, closureAbort, cd.evaluate(), "two consecutive ABORT verdicts force the blocked shutdown")

	cd.observeVerdict("Verdict: PLAN")
	assert.Equal(t, closureContinue, cd.evaluate(), "PLAN resets the abort counter")
}

func TestPerformer_ExecToolCall_InjectsTheWatchdogNudge(t *testing.T) {
	fp := newFlowProvider()
	fp.Provider = mock.NewProvider(provider.ProviderOpenAI, "openai", "gpt-5.6-sol")
	fp.progressWatchdogEnabled = true

	executor := &performerExecutor{}
	watchdog := testWatchdog()
	watchdog.adviserEnabled = false

	var response string
	for i := 0; i < 40; i++ {
		result := &callResult{funcCalls: []llms.ToolCall{{
			ID:           fmt.Sprintf("call_%d", i),
			Type:         "function",
			FunctionCall: &llms.FunctionCall{Name: tools.TerminalToolName, Arguments: fmt.Sprintf(`{"input":"sed -n '1,20p' /work/results/latex/gen%d.py"}`, i)},
		}}}

		var err error
		response, err = fp.execToolCall(
			context.Background(), pconfig.OptionsTypePentester, 1, 0, result,
			&executionMonitor{}, &repeatingDetector{}, &failureDetector{}, &closureDetector{}, watchdog,
			executor, nil, nil, nil,
		)
		require.NoError(t, err)
	}

	assert.Contains(t, response, "<progress_watchdog>", "the 40th local call must carry the nudge")
	assert.GreaterOrEqual(t, watchdog.nudges, 1, "the evidence nudge at 30 and the stall nudge at 40 both fire")
	assert.True(t, strings.HasPrefix(watchdog.lastTriggerReason, "stall"))
}

func TestProgressWatchdog_StallThresholdStaysReachableInsideTheChainCap(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 40, clampWatchdogStall(40, 100))
	assert.Equal(t, 10, clampWatchdogStall(40, 20), "a threshold above the limited cap would never fire")
	assert.Equal(t, 2, clampWatchdogStall(40, 4))
	assert.Equal(t, 40, clampWatchdogStall(40, 0))
}

func TestProgressWatchdog_DeadEndSeal(t *testing.T) {
	t.Parallel()

	assert.False(t, testWatchdog().deadEndSealed, "a fresh observer is not sealed")
	w := testWatchdog()
	w.markDeadEndPending()
	assert.True(t, w.deadEndSealed, "declaring a dead end seals the subtask")

	// The seal survives a snapshot/restore so a resumed chain cannot re-delegate.
	restored := &progressWatchdog{}
	restored.restoreState(w.snapshotState())
	assert.True(t, restored.deadEndSealed)
}

func TestIsDelegationToolName(t *testing.T) {
	t.Parallel()

	for _, name := range []string{
		tools.PentesterToolName, tools.CoderToolName, tools.MaintenanceToolName,
		tools.MemoristToolName, tools.SearchToolName,
	} {
		assert.True(t, isDelegationToolName(name), name)
	}
	for _, name := range []string{
		tools.AdviceToolName, tools.FinalyToolName, tools.TerminalToolName,
		tools.SubtaskPatchToolName, tools.HackResultToolName, "",
	} {
		assert.False(t, isDelegationToolName(name), name)
	}
}

func TestPerformer_ExecToolCall_RefusesDelegationAfterDeadEndSeal(t *testing.T) {
	fp := newFlowProvider()
	fp.Provider = mock.NewProvider(provider.ProviderOpenAI, "openai", "gpt-5.6-sol")
	fp.progressWatchdogEnabled = true

	executor := &performerExecutor{}
	watchdog := testWatchdog()
	watchdog.deadEndSealed = true

	result := &callResult{funcCalls: []llms.ToolCall{{
		ID:           "call_0",
		Type:         "function",
		FunctionCall: &llms.FunctionCall{Name: tools.PentesterToolName, Arguments: `{"message":"probe again","question":"q"}`},
	}}}

	response, err := fp.execToolCall(
		context.Background(), pconfig.OptionsTypePrimaryAgent, 1, 0, result,
		&executionMonitor{}, &repeatingDetector{}, &failureDetector{}, &closureDetector{}, watchdog,
		executor, nil, nil, nil,
	)
	require.NoError(t, err)
	assert.Contains(t, response, "sealed", "a sealed subtask must refuse further delegation")
	assert.True(t, watchdog.deadEndPending, "the refusal re-arms the graceful closure")
}
