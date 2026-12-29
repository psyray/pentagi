package providers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"pentagi/pkg/database"
	"pentagi/pkg/tools"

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
	ctx := withSubtaskLedger(context.Background(), newSubtaskLedgerAt(time.Hour, 0, t0))

	fp.observeSubtaskOverrunAt(ctx, &task, &subtask, 123, "pentester", 900, t0)
	assert.Empty(t, sink.events, "recording the start emits nothing")

	fp.observeSubtaskOverrunAt(ctx, &task, &subtask, 123, "pentester", 900, t0.Add(1799*time.Second))
	assert.Empty(t, sink.events, "below twice the planned budget nothing is reported")

	fp.observeSubtaskOverrunAt(ctx, &task, &subtask, 123, "pentester", 900, t0.Add(1800*time.Second))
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
	fp.observeSubtaskOverrunAt(ctx, &task, &subtask, 123, "pentester", 900, t0.Add(3000*time.Second))
	assert.Len(t, sink.events, 1, "overrun must be reported once per subtask")
}

func TestObserveSubtaskOverrun_IgnoresCreatedAtQueueWait(t *testing.T) {
	sink := &harnessEventFakeSink{}
	fp := &flowProvider{flowID: 42, harnessEvents: sink}
	task, subtask := int64(7), int64(9)
	start := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	ctx := withSubtaskLedger(context.Background(), newSubtaskLedgerAt(time.Hour, 0, start))

	fp.observeSubtaskOverrunAt(ctx, &task, &subtask, 123, "pentester", 900, start)
	assert.Empty(t, sink.events, "queue wait must not count as an overrun")

	fp.observeSubtaskOverrunAt(ctx, &task, &subtask, 123, "pentester", 900, start.Add(1800*time.Second))
	require.Len(t, sink.events, 1)
	var detail map[string]any
	require.NoError(t, json.Unmarshal(sink.events[0].Detail, &detail))
	assert.Equal(t, float64(1800), detail["elapsed_seconds"])
	assert.Equal(t, float64(2), detail["ratio"])
}

func TestObserveSubtaskOverrun_FutureStartFallsBackToNow(t *testing.T) {
	sink := &harnessEventFakeSink{}
	fp := &flowProvider{flowID: 42, harnessEvents: sink}
	task, subtask := int64(7), int64(9)
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	ctx := withSubtaskLedger(context.Background(), newSubtaskLedgerAt(time.Hour, 0, now.Add(time.Hour)))

	fp.observeSubtaskOverrunAt(ctx, &task, &subtask, 123, "pentester", 900, now)
	assert.Empty(t, sink.events, "a start time in the future falls back to the current observation")
}

func TestObserveSubtaskOverrun_DoesNotUseCreatedAtFromSubtask(t *testing.T) {
	sink := &harnessEventFakeSink{}
	created := time.Now().Add(-time.Hour)
	fp := &flowProvider{
		flowID:        42,
		harnessEvents: sink,
		db: observerSubtaskQuerier{subtask: database.Subtask{
			ID:        9,
			CreatedAt: sql.NullTime{Time: created, Valid: true},
		}},
	}
	task, subtask := int64(7), int64(9)
	ctx := withSubtaskLedger(context.Background(), newSubtaskLedgerAt(time.Hour, 0, time.Now()))

	fp.observeSubtaskOverrun(ctx, &task, &subtask, 123, "pentester", 900)
	assert.Empty(t, sink.events, "a subtask created long before its real start must not emit at once")
}

func TestObserveSubtaskOverrun_DetailCarriesSubtaskAndQueue(t *testing.T) {
	sink := &harnessEventFakeSink{}
	start := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	created := start.Add(-time.Hour)
	fp := &flowProvider{
		flowID:        42,
		harnessEvents: sink,
		db: observerSubtaskQuerier{subtask: database.Subtask{
			ID:        9,
			CreatedAt: sql.NullTime{Time: created, Valid: true},
		}},
	}
	task, subtask := int64(7), int64(9)
	ctx := withSubtaskLedger(context.Background(), newSubtaskLedgerAt(time.Hour, 0, start))

	fp.observeSubtaskOverrunAt(ctx, &task, &subtask, 123, "pentester", 900, start.Add(1800*time.Second))
	require.Len(t, sink.events, 1)
	var detail map[string]any
	require.NoError(t, json.Unmarshal(sink.events[0].Detail, &detail))
	assert.Equal(t, float64(9), detail["subtask_id"])
	assert.Equal(t, float64(1800), detail["elapsed_seconds"])
	assert.Equal(t, start.UTC().Format(time.RFC3339), detail["started_at"])
	assert.Equal(t, created.UTC().Format(time.RFC3339), detail["created_at"])
	assert.Equal(t, float64(3600), detail["queued_seconds"])
}

func TestObserveSubtaskOverrun_IgnoresMissingSubtaskOrBudget(t *testing.T) {
	sink := &harnessEventFakeSink{}
	fp := &flowProvider{flowID: 42, harnessEvents: sink}
	task, subtask := int64(7), int64(9)
	now := time.Now()
	ctx := withSubtaskLedger(context.Background(), newSubtaskLedgerAt(time.Hour, 0, now))

	fp.observeSubtaskOverrunAt(ctx, &task, nil, 1, "pentester", 900, now)
	fp.observeSubtaskOverrunAt(ctx, &task, &subtask, 1, "pentester", 0, now)
	assert.Empty(t, sink.events)
}

func TestAgentChainDepthContext(t *testing.T) {
	ctx := context.Background()
	assert.Equal(t, 0, agentChainDepth(ctx))
	ctx = withAgentChainDepth(ctx, 2)
	assert.Equal(t, 2, agentChainDepth(ctx))
}

func TestRefinerPatchRejectReason_ClassifiesFailureModes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error
		want string
	}{
		{name: "nil error is ok", err: nil, want: "ok"},
		{
			name: "missing unblocks",
			err:  errors.New("operation 0: credential-access/cracking subtasks must state in unblocks the blocked track they unlock"),
			want: "unblocks_missing",
		},
		{
			name: "coding adds limit",
			err:  errors.New("patch adds 2 coding/setup subtasks, maximum is 1; add one small artifact per refinement round"),
			want: "coding_adds_limit",
		},
		{
			name: "credential adds limit",
			err:  errors.New("patch adds 2 credential-access/cracking subtasks, maximum is 1; add one bounded credential hypothesis per refinement round and pivot to another discovery vector"),
			want: "credential_adds_limit",
		},
		{
			name: "adds limit",
			err:  errors.New("patch adds 3 subtasks, maximum is 2; add at most 2 new subtasks per refinement round and split the changes"),
			want: "adds_limit",
		},
		{
			name: "operations limit",
			err:  errors.New("patch has 13 operations, maximum is 12; split the changes across refinement rounds"),
			want: "operations_limit",
		},
		{
			name: "empty modify",
			err:  errors.New("operation 1: modify requires at least one field to change (title, description, type, evidence, budget_seconds, depends_on, parallel_group or unblocks)"),
			want: "empty_modify",
		},
		{
			name: "other validation error",
			err:  errors.New("operation 2: add requires title"),
			want: "invalid_patch",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, refinerPatchRejectReason(tt.err))
		})
	}
}

func TestRefinerPatchDetail_BuildsSchemaAndCountsCredentialOps(t *testing.T) {
	t.Parallel()

	patch := tools.SubtaskPatch{Operations: tools.SubtaskOperations{
		{Op: tools.SubtaskOpAdd, Title: "Crack", Description: "recover the password", Type: "credential-access", Unblocks: "root via SSH"},
		{Op: tools.SubtaskOpAdd, Title: "Crawl", Description: "map the web surface", Type: "enumeration"},
	}}

	detail := refinerPatchDetail(patch, true, "ok", nil)
	assert.Equal(t, true, detail["accepted"])
	assert.Equal(t, "ok", detail["reason"])
	assert.Equal(t, 2, detail["operations"])
	assert.Equal(t, 1, detail["credential_adds"])
	assert.Equal(t, true, detail["unblocks_present"])
	assert.Equal(t, 0, detail["unblocks_missing"])
	assert.NotContains(t, detail, "error", "an accepted patch carries no error text")

	missing := tools.SubtaskPatch{Operations: tools.SubtaskOperations{
		{Op: tools.SubtaskOpAdd, Title: "Crack", Description: "hashcat attack", Type: "credential-access"},
	}}
	detail = refinerPatchDetail(missing, false, "unblocks_missing", errors.New("operation 0: must state in unblocks"))
	assert.Equal(t, false, detail["accepted"])
	assert.Equal(t, "unblocks_missing", detail["reason"])
	assert.Equal(t, 1, detail["credential_adds"])
	assert.Equal(t, false, detail["unblocks_present"])
	assert.Equal(t, 1, detail["unblocks_missing"])
	assert.Equal(t, "operation 0: must state in unblocks", detail["error"])
}

func TestRefinerPatchDetail_CredentialAddsCountsAddsOnly(t *testing.T) {
	t.Parallel()

	id := int64(9)
	patch := tools.SubtaskPatch{Operations: tools.SubtaskOperations{
		{Op: tools.SubtaskOpAdd, Title: "Cred", Description: "recover the password", Type: "credential-access", Unblocks: "root via SSH"},
		{Op: tools.SubtaskOpModify, ID: &id, Title: "Existing", Description: "update", Type: "credential-access", Unblocks: "new hypothesis"},
	}}

	detail := refinerPatchDetail(patch, true, "ok", nil)
	assert.Equal(t, 2, detail["operations"])
	assert.Equal(t, 1, detail["credential_adds"], "a modify is not an addition")
	assert.Equal(t, true, detail["unblocks_present"])
	assert.Equal(t, 0, detail["unblocks_missing"])
}

func TestRefinerPatchDetail_TruncatesLongErrorText(t *testing.T) {
	t.Parallel()

	detail := refinerPatchDetail(tools.SubtaskPatch{}, false, "parse_error", errors.New(strings.Repeat("x", maxRefinerPatchErrorRunes+50)))
	msg, ok := detail["error"].(string)
	require.True(t, ok)
	assert.Len(t, msg, maxRefinerPatchErrorRunes+3, "the error text is capped and suffixed with an ellipsis")
	assert.True(t, strings.HasSuffix(msg, "..."))
}

func TestRecordHarnessEvent_RefinerPatchPersistsDetail(t *testing.T) {
	sink := &harnessEventFakeSink{}
	fp := &flowProvider{flowID: 42, harnessEvents: sink}
	taskID := int64(7)
	patch := tools.SubtaskPatch{Operations: tools.SubtaskOperations{
		{Op: tools.SubtaskOpAdd, Title: "Crack", Description: "recover the password", Type: "credential-access", Unblocks: "root via SSH"},
	}}

	fp.recordHarnessEvent(context.Background(), &taskID, nil, 0, "refiner", harnessEventRefinerPatch,
		refinerPatchDetail(patch, true, "ok", nil))

	require.Len(t, sink.events, 1)
	ev := sink.events[0]
	assert.Equal(t, harnessEventRefinerPatch, ev.EventType)
	assert.Equal(t, "refiner", ev.AgentType)
	assert.True(t, ev.TaskID.Valid)
	assert.Equal(t, taskID, ev.TaskID.Int64)
	assert.False(t, ev.SubtaskID.Valid, "a refiner patch is task-scoped, not subtask-scoped")

	var detail map[string]any
	require.NoError(t, json.Unmarshal(ev.Detail, &detail))
	assert.Equal(t, true, detail["accepted"])
	assert.Equal(t, "ok", detail["reason"])
	assert.Equal(t, float64(1), detail["operations"])
	assert.Equal(t, float64(1), detail["credential_adds"])
	assert.Equal(t, true, detail["unblocks_present"])
	assert.Equal(t, float64(0), detail["unblocks_missing"])
}
