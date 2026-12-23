package providers

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"pentagi/pkg/database"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type harnessEventFakeSink struct {
	events []database.CreateHarnessEventParams
	err    error
}

func (s *harnessEventFakeSink) CreateHarnessEvent(_ context.Context, arg database.CreateHarnessEventParams) (database.HarnessEvent, error) {
	if s.err != nil {
		return database.HarnessEvent{}, s.err
	}
	s.events = append(s.events, arg)

	return database.HarnessEvent{
		ID:        int64(len(s.events)),
		FlowID:    arg.FlowID,
		TaskID:    arg.TaskID,
		SubtaskID: arg.SubtaskID,
		ChainID:   arg.ChainID,
		AgentType: arg.AgentType,
		EventType: arg.EventType,
		Detail:    arg.Detail,
		CreatedAt: time.Now(),
	}, nil
}

func TestRecordHarnessEvent_PersistsFieldsAndDetail(t *testing.T) {
	sink := &harnessEventFakeSink{}
	fp := &flowProvider{flowID: 42, harnessEvents: sink}
	taskID, subtaskID := int64(7), int64(9)

	fp.recordHarnessEvent(context.Background(), &taskID, &subtaskID, 123, "pentester", harnessEventClosureCritic, map[string]any{
		"outcome": "rejected",
		"reason":  "missing: proof",
	})

	require.Len(t, sink.events, 1)
	ev := sink.events[0]
	assert.Equal(t, int64(42), ev.FlowID)
	assert.Equal(t, taskID, ev.TaskID.Int64)
	assert.True(t, ev.TaskID.Valid)
	assert.Equal(t, subtaskID, ev.SubtaskID.Int64)
	assert.Equal(t, int64(123), ev.ChainID.Int64)
	assert.Equal(t, "pentester", ev.AgentType)
	assert.Equal(t, harnessEventClosureCritic, ev.EventType)

	var detail map[string]any
	require.NoError(t, json.Unmarshal(ev.Detail, &detail))
	assert.Equal(t, "rejected", detail["outcome"])
	assert.Equal(t, "missing: proof", detail["reason"])
}

func TestRecordHarnessEvent_NilSinkAndUnknownFlowAreNoOps(t *testing.T) {
	fp := &flowProvider{flowID: 42}
	fp.recordHarnessEvent(context.Background(), nil, nil, 0, "", harnessEventChainStart, nil)

	sink := &harnessEventFakeSink{}
	noFlow := &flowProvider{flowID: 0, harnessEvents: sink}
	noFlow.recordHarnessEvent(context.Background(), nil, nil, 0, "", harnessEventChainStart, nil)
	assert.Empty(t, sink.events)
}

func TestRecordHarnessEvent_FallsBackToEmptyDetailOnMarshalError(t *testing.T) {
	sink := &harnessEventFakeSink{}
	fp := &flowProvider{flowID: 42, harnessEvents: sink}
	fp.recordHarnessEvent(context.Background(), nil, nil, 0, "", harnessEventObserverNudge, map[string]any{"bad": make(chan int)})
	require.Len(t, sink.events, 1)
	assert.JSONEq(t, `{}`, string(sink.events[0].Detail))
}

func TestObserveClosureVerdict_UpdatesDetectorAndPersistsTransition(t *testing.T) {
	sink := &harnessEventFakeSink{}
	fp := &flowProvider{flowID: 42, harnessEvents: sink}
	cd := &closureDetector{enabled: true, closeThreshold: 2}
	subtask := int64(9)

	fp.observeClosureVerdict(context.Background(), cd, nil, &subtask, 55, "adviser", "watchdog", "## Verdict: CLOSE")
	assert.Equal(t, 1, cd.closeSignals)
	require.Len(t, sink.events, 1)
	var detail map[string]any
	require.NoError(t, json.Unmarshal(sink.events[0].Detail, &detail))
	assert.Equal(t, "close", detail["verdict"])
	assert.Equal(t, "watchdog", detail["source"])
	assert.Equal(t, float64(1), detail["close_signals"])

	fp.observeClosureVerdict(context.Background(), cd, nil, &subtask, 55, "adviser", "advice", "## Verdict: PLAN")
	assert.Equal(t, 0, cd.closeSignals)
	require.Len(t, sink.events, 2)
	require.NoError(t, json.Unmarshal(sink.events[1].Detail, &detail))
	assert.Equal(t, "plan", detail["verdict"])
	assert.Equal(t, "advice", detail["source"])
}

func TestObserveClosureVerdict_NilDetectorIsNoOp(t *testing.T) {
	fp := &flowProvider{flowID: 42, harnessEvents: &harnessEventFakeSink{}}
	fp.observeClosureVerdict(context.Background(), nil, nil, nil, 0, "", "advice", "## Verdict: CLOSE")
}

func TestObserveSubtaskOverrun_EmitsOnceAfterTwiceThePlannedBudget(t *testing.T) {
	sink := &harnessEventFakeSink{}
	fp := &flowProvider{flowID: 42, harnessEvents: sink}
	task, subtask := int64(7), int64(9)
	t0 := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

	fp.observeSubtaskOverrunAt(context.Background(), &task, &subtask, 123, "pentester", 900, t0)
	assert.Empty(t, sink.events, "recording the start emits nothing")

	fp.observeSubtaskOverrunAt(context.Background(), &task, &subtask, 123, "pentester", 900, t0.Add(1799*time.Second))
	assert.Empty(t, sink.events, "below twice the planned budget nothing is reported")

	fp.observeSubtaskOverrunAt(context.Background(), &task, &subtask, 123, "pentester", 900, t0.Add(1800*time.Second))
	require.Len(t, sink.events, 1)
	ev := sink.events[0]
	assert.Equal(t, harnessEventSubtaskOverrun, ev.EventType)
	assert.Equal(t, "pentester", ev.AgentType)
	var detail map[string]any
	require.NoError(t, json.Unmarshal(ev.Detail, &detail))
	assert.Equal(t, float64(1800), detail["elapsed_seconds"])
	assert.Equal(t, float64(900), detail["planned_seconds"])
	assert.Equal(t, float64(2), detail["ratio"])

	// One event per subtask, even much later.
	fp.observeSubtaskOverrunAt(context.Background(), &task, &subtask, 123, "pentester", 900, t0.Add(3000*time.Second))
	assert.Len(t, sink.events, 1, "overrun must be reported once per subtask")
}

func TestObserveSubtaskOverrun_IgnoresMissingSubtaskOrBudget(t *testing.T) {
	sink := &harnessEventFakeSink{}
	fp := &flowProvider{flowID: 42, harnessEvents: sink}
	task, subtask := int64(7), int64(9)
	now := time.Now()

	fp.observeSubtaskOverrunAt(context.Background(), &task, nil, 1, "pentester", 900, now)
	fp.observeSubtaskOverrunAt(context.Background(), &task, &subtask, 1, "pentester", 0, now)
	assert.Empty(t, sink.events)
}

func TestAgentChainDepthContext(t *testing.T) {
	ctx := context.Background()
	assert.Equal(t, 0, agentChainDepth(ctx))
	ctx = withAgentChainDepth(ctx, 2)
	assert.Equal(t, 2, agentChainDepth(ctx))
}
