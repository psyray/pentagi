package providers

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"pentagi/pkg/database"

	"github.com/sirupsen/logrus"
)

const harnessEventInsertTimeout = 3 * time.Second

const (
	harnessEventChainStart         = "chain_start"
	harnessEventClosureVerdict     = "closure_verdict"
	harnessEventClosureCritic      = "closure_critic"
	harnessEventClosureAccepted    = "closure_accepted"
	harnessEventClosureForced      = "closure_forced"
	harnessEventAdviserConsult     = "adviser_consult"
	harnessEventObserverNudge      = "observer_nudge"
	harnessEventObserverAdvisory   = "observer_advisory"
	harnessEventSubtaskOverrun     = "subtask_overrun"
	harnessEventDeadEnd            = "dead_end"
	harnessEventBackgroundJobStart = "background_job_start"
	harnessEventBackgroundJobDone  = "background_job_done"
)

// harnessEventSink is the narrow database contract of the harness
// instrumentation. database.Querier satisfies it in production; unit tests can
// leave it nil (the recording is a no-op) or plug a fake.
type harnessEventSink interface {
	CreateHarnessEvent(ctx context.Context, arg database.CreateHarnessEventParams) (database.HarnessEvent, error)
}

type agentChainDepthKey struct{}

func withAgentChainDepth(ctx context.Context, depth int) context.Context {
	return context.WithValue(ctx, agentChainDepthKey{}, depth)
}

func agentChainDepth(ctx context.Context) int {
	if depth, ok := ctx.Value(agentChainDepthKey{}).(int); ok {
		return depth
	}

	return 0
}

// recordHarnessEvent persists one control-loop decision (closure verdict,
// critic outcome, observer escalation, adviser consultation, chain start) so the
// harness stays measurable after the container logs are gone. Failures are
// logged and swallowed: an instrumentation write must never break a chain.
func (fp *flowProvider) recordHarnessEvent(
	ctx context.Context,
	taskID, subtaskID *int64,
	chainID int64,
	agentType, eventType string,
	detail map[string]any,
) {
	if fp == nil || fp.harnessEvents == nil || fp.flowID <= 0 {
		return
	}
	if detail == nil {
		detail = map[string]any{}
	}
	payload, err := json.Marshal(detail)
	if err != nil {
		logrus.WithContext(ctx).WithError(err).WithField("event_type", eventType).
			Warn("failed to marshal harness event detail")
		payload = []byte("{}")
	}

	chain := sql.NullInt64{}
	if chainID > 0 {
		chain = sql.NullInt64{Int64: chainID, Valid: true}
	}

	insertCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), harnessEventInsertTimeout)
	defer cancel()

	if _, err := fp.harnessEvents.CreateHarnessEvent(insertCtx, database.CreateHarnessEventParams{
		FlowID:    fp.flowID,
		TaskID:    database.Int64ToNullInt64(taskID),
		SubtaskID: database.Int64ToNullInt64(subtaskID),
		ChainID:   chain,
		AgentType: agentType,
		EventType: eventType,
		Detail:    payload,
	}); err != nil {
		logrus.WithContext(ctx).WithError(err).WithField("event_type", eventType).
			Warn("failed to persist harness event")
	}
}

func adviserVerdictName(verdict adviserVerdict) string {
	switch verdict {
	case adviserVerdictPlan:
		return "plan"
	case adviserVerdictExec:
		return "exec"
	case adviserVerdictClose:
		return "close"
	case adviserVerdictAbort:
		return "abort"
	default:
		return "unknown"
	}
}

// observeClosureVerdict records an adviser verdict on the closure detector and
// persists the resulting state transition (PLAN/EXEC reset, CLOSE/ABORT
// increment). Keeping the observation and the event together guarantees the
// event reflects the counters the detector actually used.
func (fp *flowProvider) observeClosureVerdict(
	ctx context.Context,
	cd *closureDetector,
	taskID, subtaskID *int64,
	chainID int64,
	agentType, source, answer string,
) {
	if cd == nil {
		return
	}

	verdict := parseAdviserVerdict(answer)
	cd.observeVerdict(answer)

	fp.recordHarnessEvent(ctx, taskID, subtaskID, chainID, agentType, harnessEventClosureVerdict, map[string]any{
		"source":           source,
		"verdict":          adviserVerdictName(verdict),
		"close_signals":    cd.closeSignals,
		"abort_signals":    cd.abortSignals,
		"idle_calls":       cd.idleCalls,
		"critic_confirmed": cd.criticConfirmed,
		"critic_calls":     cd.criticCalls,
	})
}
