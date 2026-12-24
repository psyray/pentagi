package providers

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"pentagi/pkg/config"
	"pentagi/pkg/database"
	"pentagi/pkg/providers/pconfig"
	"pentagi/pkg/tools"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type observerSubtaskQuerier struct {
	database.Querier
	subtask database.Subtask
}

func (q observerSubtaskQuerier) GetSubtask(context.Context, int64) (database.Subtask, error) {
	return q.subtask, nil
}

func newObserverFlowProvider(subtask database.Subtask) *flowProvider {
	fp := newFlowProvider()
	fp.db = observerSubtaskQuerier{subtask: subtask}
	fp.cfg = &config.Config{
		DataDir:                        "testdata",
		ExecutionMonitorEnabled:        true,
		ExecutionMonitorSameToolLimit:  20,
		ExecutionMonitorTotalToolLimit: 40,
	}
	fp.progressWatchdogEnabled = true
	fp.progressStallCalls = 40
	fp.progressLocalRepeatLimit = 12
	fp.progressBudgetFactor = 3
	fp.progressAdviserEnabled = false

	return fp
}

func newObserverLedgerContext() context.Context {
	return withSubtaskLedger(context.Background(), newSubtaskLedgerAt(time.Hour, 0, time.Now()))
}

func TestProgressObserver_PersistsPerSubtask(t *testing.T) {
	t.Parallel()

	fp := newObserverFlowProvider(database.Subtask{
		ID:          7,
		Title:       "Enumerate target",
		Description: "probe 10.0.0.5",
		Type:        sql.NullString{String: "enumeration", Valid: true},
	})
	id := int64(7)
	ctx := newObserverLedgerContext()

	first := fp.newProgressWatchdog(ctx, nil, &id)
	require.NotNil(t, first)
	second := fp.newProgressWatchdog(ctx, nil, &id)
	assert.Same(t, first, second, "the observer must persist across chains of the same subtask")

	other := int64(8)
	third := fp.newProgressWatchdog(newObserverLedgerContext(), nil, &other)
	require.NotNil(t, third)
	assert.NotSame(t, first, third, "a different subtask gets its own observer")

	for i := 0; i < 10; i++ {
		name, args := localCall(i)
		first.observe(name, args, first.anchor.Add(time.Duration(i)*time.Second))
	}
	assert.Equal(t, 10, second.callsSinceContact, "state is shared between chains of the subtask")
}

func TestProgressObserver_CoversNonTargetSubtasks(t *testing.T) {
	t.Parallel()

	fp := newObserverFlowProvider(database.Subtask{
		ID:          7,
		Title:       "Setup tooling",
		Description: "install the scripts",
		Type:        sql.NullString{String: "setup", Valid: true},
	})
	id := int64(7)

	w := fp.newProgressWatchdog(newObserverLedgerContext(), nil, &id)
	require.NotNil(t, w, "a setup subtask is observed through artifact progress")
	assert.False(t, w.expectsTarget())
	assert.Equal(t, 20, w.sameToolLimit, "the execution monitor threshold feeds the unified observer")
}

func TestAgentTargetCapable(t *testing.T) {
	t.Parallel()

	for _, agentType := range []pconfig.ProviderOptionsType{
		pconfig.OptionsTypePrimaryAgent,
		pconfig.OptionsTypePentester,
		pconfig.OptionsTypeCoder,
		pconfig.OptionsTypeInstaller,
	} {
		assert.True(t, agentTargetCapable(agentType), "%s is target-capable", agentType)
	}
	for _, agentType := range []pconfig.ProviderOptionsType{
		pconfig.OptionsTypeAssistant,
		pconfig.OptionsTypeSimple,
		pconfig.OptionsTypeSimpleJSON,
		pconfig.OptionsTypeAdviser,
		pconfig.OptionsTypeGenerator,
		pconfig.OptionsTypeRefiner,
		pconfig.OptionsTypeSearcher,
		pconfig.OptionsTypeEnricher,
		pconfig.OptionsTypeReflector,
		pconfig.OptionsTypeReporter,
	} {
		assert.False(t, agentTargetCapable(agentType), "%s cannot contact the target", agentType)
	}
}

func TestProgressObserver_SkipsTargetWatchdogForNonTargetCapableAgents(t *testing.T) {
	t.Parallel()

	fp := newObserverFlowProvider(database.Subtask{
		ID:          7,
		Title:       "Research the target",
		Description: "probe 10.0.0.5",
		Type:        sql.NullString{String: "research", Valid: true},
	})
	id := int64(7)
	ctx := newObserverLedgerContext()

	assert.Nil(t, fp.newProgressWatchdogForAgent(ctx, pconfig.OptionsTypeSearcher, nil, &id),
		"a searcher chain must not be watched for target contact")
	assert.Nil(t, fp.newProgressWatchdogForAgent(ctx, pconfig.OptionsTypeGenerator, nil, &id),
		"a generator chain must not be watched for target contact")

	w := fp.newProgressWatchdogForAgent(ctx, pconfig.OptionsTypePentester, nil, &id)
	require.NotNil(t, w, "a skipped chain must not prevent a later target-capable chain from building the observer")
	assert.True(t, w.expectsTarget())

	assert.Nil(t, fp.newProgressWatchdogForAgent(ctx, pconfig.OptionsTypeSearcher, nil, &id),
		"a limited chain of an already watched target subtask is skipped too")
	assert.Same(t, w, fp.newProgressWatchdogForAgent(ctx, pconfig.OptionsTypePrimaryAgent, nil, &id),
		"target-capable chains share the persistent observer")
}

func TestProgressObserver_KeepsArtifactWatchdogForLimitedAgentsOnNonTargetSubtasks(t *testing.T) {
	t.Parallel()

	fp := newObserverFlowProvider(database.Subtask{
		ID:          7,
		Title:       "Setup tooling",
		Description: "install the scripts",
		Type:        sql.NullString{String: "setup", Valid: true},
	})
	id := int64(7)

	w := fp.newProgressWatchdogForAgent(newObserverLedgerContext(), pconfig.OptionsTypeSearcher, nil, &id)
	require.NotNil(t, w, "a non-target subtask keeps the artifact/output observer for a limited agent")
	assert.False(t, w.expectsTarget())
}

func TestProgressObserver_BudgetAnchorStartsAtFirstObservation(t *testing.T) {
	t.Parallel()

	fp := newObserverFlowProvider(database.Subtask{
		ID:            7,
		Title:         "Research the target",
		Description:   "probe 10.0.0.5",
		Type:          sql.NullString{String: "research", Valid: true},
		BudgetSeconds: sql.NullInt32{Int32: 60, Valid: true},
		CreatedAt:     sql.NullTime{Time: time.Now().Add(-time.Hour), Valid: true},
	})
	id := int64(7)

	w := fp.newProgressWatchdogForAgent(newObserverLedgerContext(), pconfig.OptionsTypePentester, nil, &id)
	require.NotNil(t, w)
	require.WithinDuration(t, time.Now(), w.anchor, time.Minute,
		"the budget anchor is the first observation, not subtask creation")
	require.False(t, w.budgetFired)

	name, args := localCall(0)
	assert.Equal(t, watchdogContinue, w.observe(name, args, time.Now().Add(time.Second)),
		"a queue-waited subtask must not fire the budget trigger on its first call")
	assert.False(t, w.budgetFired)
}

func TestProgressObserver_NonTargetSubtaskProgressesOnNewArtifact(t *testing.T) {
	t.Parallel()

	w := testWatchdog()
	w.subtaskType = "setup"
	w.stallCalls = 5

	for i := 0; i < 20; i++ {
		name, args := localCall(i)
		assert.Equal(t, watchdogContinue, w.observe(name, args, w.anchor.Add(time.Duration(i)*time.Second)),
			"a new artifact must re-arm the window")
	}

	w2 := testWatchdog()
	w2.subtaskType = "setup"
	w2.stallCalls = 5
	w2.repeatLimit = 1000
	args := []byte(`{"question":"q"}`)
	for i := 0; i < 4; i++ {
		assert.Equal(t, watchdogContinue, w2.observe(tools.AdviceToolName, args, w2.anchor.Add(time.Duration(i)*time.Second)))
	}
	assert.Equal(t, watchdogNudge, w2.observe(tools.AdviceToolName, args, w2.anchor.Add(5*time.Second)),
		"no new artifact nor output stalls the non-target subtask")
}

func TestProgressObserver_NonTargetSubtaskOutputProgress(t *testing.T) {
	t.Parallel()

	w := testWatchdog()
	w.subtaskType = "coding"
	w.stallCalls = 6
	w.repeatLimit = 1000
	args := []byte(`{"question":"q"}`)

	w.observeResult(tools.AdviceToolName, "output-0")
	require.Equal(t, watchdogContinue, w.observe(tools.AdviceToolName, args, w.anchor))

	var actions []watchdogAction
	for i := 0; i < 5; i++ {
		w.observeResult(tools.AdviceToolName, "output-0")
		actions = append(actions, w.observe(tools.AdviceToolName, args, w.anchor.Add(time.Duration(i+1)*time.Second)))
	}
	assert.Equal(t, watchdogContinue, actions[3])
	assert.Equal(t, watchdogNudge, actions[4], "repeated identical output never resets the window")
}

func TestProgressObserver_SameToolTriggersOnlyWithoutProgress(t *testing.T) {
	t.Parallel()

	w := testWatchdog()
	w.stallCalls = 1000
	w.repeatLimit = 1000
	w.sameToolLimit = 5
	name, args := localCall(0)

	var actions []watchdogAction
	for i := 0; i < 5; i++ {
		actions = append(actions, w.observe(name, args, w.anchor.Add(time.Duration(i)*time.Second)))
	}
	assert.Equal(t, watchdogContinue, actions[3])
	assert.Equal(t, watchdogNudge, actions[4], "the same tool without target progress triggers a review")
	assert.Equal(t, "same_tool", w.lastTriggerReason)

	w2 := testWatchdog()
	w2.stallCalls = 1000
	w2.repeatLimit = 1000
	w2.sameToolLimit = 5
	localArgs := []byte(`{"input":"ls"}`)
	for i := 0; i < 4; i++ {
		w2.observe(tools.TerminalToolName, localArgs, w2.anchor)
	}
	contactName, contactArgs := targetCall()
	assert.Equal(t, watchdogContinue, w2.observe(contactName, contactArgs, w2.anchor))
	assert.Equal(t, 0, w2.sameToolCount, "a target contact resets the same-tool window")
	for i := 0; i < 4; i++ {
		assert.Equal(t, watchdogContinue, w2.observe(tools.TerminalToolName, localArgs, w2.anchor))
	}
}

func TestProgressObserver_ClampsStallToTheChainCap(t *testing.T) {
	t.Parallel()

	w := testWatchdog()
	w.stallCalls = 40
	w.callCap = 20
	w.adviserEnabled = false

	var actions []watchdogAction
	for i := 0; i < 10; i++ {
		name, args := localCall(i)
		actions = append(actions, w.observe(name, args, w.anchor.Add(time.Duration(i)*time.Second)))
	}
	assert.Equal(t, watchdogContinue, actions[8])
	assert.Equal(t, watchdogNudge, actions[9], "the clamped threshold is reachable inside the chain cap")
}
